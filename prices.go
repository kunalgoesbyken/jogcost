package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed prices.json
var pricesJSON []byte

const (
	vGitHub = iota
	vJog
	vBlacksmith
	vBlacksmithRounded
	nVendors
)

type Class struct {
	Name  string `json:"name"`
	SKU   string `json:"sku"`
	Arch  string `json:"arch"`
	VCPUs int    `json:"vcpus"`
}

type Prices struct {
	Checked                string                       `json:"checked"`
	Sources                map[string]string            `json:"sources"`
	GitHub                 map[string]string            `json:"github"`
	Jog                    map[string]string            `json:"jog"`
	Blacksmith             map[string]map[string]string `json:"blacksmith"`
	BlacksmithSpeedupClaim string                       `json:"blacksmith_speedup_claim"`
	Classes                map[string]Class             `json:"classes"`
	Labels                 map[string]string            `json:"labels"`
}

func loadPrices(raw []byte) (*Prices, error) {
	p := &Prices{}
	if err := json.Unmarshal(raw, p); err != nil {
		return nil, err
	}
	return p, nil
}

func micro(s string) (int64, error) {
	whole, frac, _ := strings.Cut(strings.TrimSpace(s), ".")
	if len(frac) > 6 {
		return 0, fmt.Errorf("price %q has more than 6 decimals", s)
	}
	frac += strings.Repeat("0", 6-len(frac))
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("price %q: %w", s, err)
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("price %q: %w", s, err)
	}
	return w*1_000_000 + f, nil
}

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

func (p *Prices) rate(v int, c *Class) (int64, bool) {
	var s string
	var ok bool
	switch v {
	case vGitHub:
		s, ok = p.GitHub[c.SKU]
	case vJog:
		if c.Arch == "linux_x64" {
			s, ok = p.Jog[strconv.Itoa(c.VCPUs)]
		}
	default:
		s, ok = p.Blacksmith[c.Arch][strconv.Itoa(c.VCPUs)]
	}
	if !ok {
		return 0, false
	}
	r, err := micro(s)
	return r, err == nil
}

func (p *Prices) cost(v int, c *Class, secs int64) (int64, bool) {
	if c == nil {
		return 0, false
	}
	r, ok := p.rate(v, c)
	if !ok {
		return 0, false
	}
	if v == vGitHub || v == vBlacksmithRounded {
		return ceilDiv(secs, 60) * r, true
	}
	return ceilDiv(secs*r, 60), true
}

func fetchText(url string) (string, error) {
	c := &http.Client{Timeout: 30 * time.Second}
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		var body string
		if body, err = fetchOnce(c, url); err == nil {
			return body, nil
		}
	}
	return "", err
}

func fetchOnce(c *http.Client, url string) (string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "jogcost/0.1")
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s: %s", url, resp.Status)
	}
	return string(b), nil
}

func tableRows(md string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		rows = append(rows, cells)
	}
	return rows
}

func parseGitHub(md string) (map[string]string, error) {
	out := map[string]string{}
	for _, r := range tableRows(md) {
		if len(r) < 3 || !strings.HasPrefix(r[1], "`") || !strings.HasPrefix(r[2], "$") {
			continue
		}
		out[strings.Trim(r[1], "`")] = strings.TrimPrefix(r[2], "$")
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no GitHub rates found")
	}
	return out, nil
}

func parseJog(md string) (map[string]string, error) {
	out := map[string]string{}
	for _, r := range tableRows(md) {
		if len(r) < 4 || !strings.HasPrefix(r[3], "$") {
			continue
		}
		if r[0] != "jog" && r[0] != "jog-"+r[1]+"vcpu" {
			continue
		}
		price := strings.TrimPrefix(r[3], "$")
		if old, seen := out[r[1]]; seen && old != price {
			return nil, fmt.Errorf("Jog price for %s vCPU differs between tables: %s vs %s", r[1], old, price)
		}
		out[r[1]] = price
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no Jog rates found")
	}
	if regexp.MustCompile(`\d+(\.\d+)?x faster`).MatchString(md) {
		return nil, fmt.Errorf("Jog now seems to publish a speed claim; update jogcost to show it")
	}
	return out, nil
}

var blacksmithRow = regexp.MustCompile(`data-u64="\s*\$([0-9.]+)"\s+data-arm="\s*\$([0-9.]+)"\s+data-win="\s*\$([0-9.]+)"[^>]*class="vcpu_switch simple"><div class="vcpu_switch_check[^"]*"></div><div class="[^"]*">(\d+)</div>`)

var blacksmithClaim = regexp.MustCompile(`(\d+)x faster than GitHub`)

func parseBlacksmith(html string) (map[string]map[string]string, string, error) {
	out := map[string]map[string]string{"linux_x64": {}, "linux_arm": {}, "windows_x64": {}}
	rows := blacksmithRow.FindAllStringSubmatch(html, -1)
	if len(rows) < 5 {
		return nil, "", fmt.Errorf("Blacksmith page shape changed: found %d size rows, want 5", len(rows))
	}
	for _, m := range rows {
		out["linux_x64"][m[4]] = m[1]
		out["linux_arm"][m[4]] = m[2]
		out["windows_x64"][m[4]] = m[3]
	}
	claim := blacksmithClaim.FindStringSubmatch(html)
	if claim == nil {
		return nil, "", fmt.Errorf("Blacksmith speed claim not found on its pricing page")
	}
	return out, claim[1], nil
}

func refreshPrices(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	p, err := loadPrices(raw)
	if err != nil {
		return err
	}
	gh, err := fetchText("https://docs.github.com/api/article/body?pathname=/en/billing/reference/actions-runner-pricing")
	if err != nil {
		return err
	}
	jog, err := fetchText(p.Sources["jog"])
	if err != nil {
		return err
	}
	bs, err := fetchText(p.Sources["blacksmith"])
	if err != nil {
		return err
	}
	if p.GitHub, err = parseGitHub(gh); err != nil {
		return err
	}
	if p.Jog, err = parseJog(jog); err != nil {
		return err
	}
	if p.Blacksmith, p.BlacksmithSpeedupClaim, err = parseBlacksmith(bs); err != nil {
		return err
	}
	for k, c := range p.Classes {
		if _, ok := p.GitHub[c.SKU]; !ok {
			return fmt.Errorf("class %s: GitHub page has no SKU %s", k, c.SKU)
		}
	}
	p.Checked = time.Now().UTC().Format("2006-01-02")
	out, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}
