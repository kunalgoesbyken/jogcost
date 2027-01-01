package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

const monthDays = 30

type tally struct {
	jobs      int
	secs      int64
	billedMin int64
	micro     [nVendors]int64
	partial   [nVendors]bool
	like      [nVendors]int64
}

func (t *tally) add(p *Prices, c *Class, secs int64) {
	t.jobs++
	t.secs += secs
	gh, ghOK := p.cost(vGitHub, c, secs)
	if ghOK {
		t.billedMin += ceilDiv(secs, 60)
	}
	for v := 0; v < nVendors; v++ {
		cost, ok := p.cost(v, c, secs)
		if !ok {
			t.partial[v] = true
			continue
		}
		t.micro[v] += cost
		if ghOK {
			t.like[v] += gh
		}
	}
}

func (t *tally) cell(v int, factor float64) string {
	if t.micro[v] == 0 && t.partial[v] {
		return "n/a"
	}
	s := dollars(float64(t.micro[v]) / 1e6 * factor)
	if t.partial[v] {
		s += "*"
	}
	return s
}

func dollars(x float64) string {
	s := fmt.Sprintf("%.2f", x)
	whole, frac, _ := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return "$" + whole + "." + frac
}

type skips struct{ skipped, unfinished, noTime, rerun, dup int }

type report struct {
	classes   map[string]*tally
	workflows map[string]*tally
	other     map[string]int64
	skips     skips
}

func classify(p *Prices, labels []string) (key string, c *Class) {
	lower := make([]string, len(labels))
	for i, l := range labels {
		lower[i] = strings.ToLower(l)
		if lower[i] == "self-hosted" {
			return "self-hosted", nil
		}
	}
	for _, l := range lower {
		if k, ok := p.Labels[l]; ok {
			cl := p.Classes[k]
			return k, &cl
		}
	}
	return "other", nil
}

func analyse(p *Prices, jobs []job) *report {
	r := &report{classes: map[string]*tally{}, workflows: map[string]*tally{}, other: map[string]int64{}}
	seen := map[int64]bool{}
	for _, j := range jobs {
		switch {
		case seen[j.ID]:
			r.skips.dup++
			continue
		case j.Conclusion == "skipped":
			r.skips.skipped++
			continue
		case j.Status != "completed" || j.StartedAt == nil || j.CompletedAt == nil:
			r.skips.unfinished++
			continue
		}
		seen[j.ID] = true
		secs := int64(j.CompletedAt.Sub(*j.StartedAt).Seconds())
		if secs <= 0 || j.RunnerName == "" {
			r.skips.noTime++
			continue
		}
		if j.RunAttempt > 1 {
			r.skips.rerun++
		}
		key, c := classify(p, j.Labels)
		if key == "other" && len(j.Labels) > 0 {
			r.other[strings.ToLower(j.Labels[0])] += secs
		}
		for _, g := range []struct {
			m map[string]*tally
			k string
		}{{r.classes, key}, {r.workflows, j.WorkflowName}} {
			if g.m[g.k] == nil {
				g.m[g.k] = &tally{}
			}
			g.m[g.k].add(p, c, secs)
		}
	}
	return r
}

func topLabels(m map[string]int64, n int) string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return m[names[i]] > m[names[j]] })
	if len(names) > n {
		names = names[:n]
	}
	return strings.Join(names, ", ")
}

func sortedKeys(m map[string]*tally) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]].micro[vGitHub] != m[keys[j]].micro[vGitHub] {
			return m[keys[i]].micro[vGitHub] > m[keys[j]].micro[vGitHub]
		}
		return m[keys[i]].secs > m[keys[j]].secs
	})
	return keys
}

type sample struct {
	repo                  string
	private               bool
	start, end            time.Time
	runs, totalRuns, jobs int
	failedRuns            int
	rateLimited           bool
}

func printReport(p *Prices, in sample, r *report) {
	window := in.end.Sub(in.start)
	factor := float64(monthDays*24*time.Hour) / float64(window)
	fmt.Printf("jogcost  %s  (%s repo)\n", in.repo, map[bool]string{true: "private", false: "public"}[in.private])
	fmt.Printf("Sample: %s to %s UTC, %.1f days, %d of %d runs, %d jobs. ESTIMATE: sample x %.1f to reach %d days.\n",
		in.start.Format("2006-01-02 15:04"), in.end.Format("2006-01-02 15:04"), window.Hours()/24, in.runs, in.totalRuns, in.jobs, factor, monthDays)
	if !in.private {
		fmt.Println("PUBLIC REPO: GitHub standard runners are free here. Every dollar figure below is the private-repo equivalent at list price.")
		fmt.Println("Public repos get 4 vCPU Linux and Windows runners; the private 2 vCPU equivalent priced here would run slower, so private minutes would be higher.")
	}
	if window < 7*24*time.Hour {
		fmt.Println("WARNING: sample is under 7 days, so the weekday/weekend mix can skew the monthly figure.")
	}
	if in.rateLimited {
		fmt.Println("WARNING: GitHub rate limit stopped the fetch early. Sample covers fewer runs than asked for.")
	}
	if in.failedRuns > 0 {
		fmt.Printf("WARNING: %d runs were skipped after GitHub API errors (printed above), so the sample is a little smaller.\n", in.failedRuns)
	}
	fmt.Printf("\nMonthly cost at list price, before free minutes (prices checked %s)\n", p.Checked)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "runner\tjobs\trun min\tGitHub-billed min\tGitHub\tJog\tBlacksmith\t")
	var all tally
	for _, k := range sortedKeys(r.classes) {
		t := r.classes[k]
		name := map[string]string{"self-hosted": "self-hosted (not billed by GitHub)", "other": "other labels: " + topLabels(r.other, 3)}[k]
		if c, ok := p.Classes[k]; ok {
			name = c.Name
		}
		fmt.Fprintf(tw, "%s\t%d\t%.0f\t%d\t%s\t%s\t%s\t\n", name, t.jobs, float64(t.secs)/60, t.billedMin,
			t.cell(vGitHub, factor), t.cell(vJog, factor), t.cell(vBlacksmith, factor))
		all.jobs += t.jobs
		all.secs += t.secs
		all.billedMin += t.billedMin
		for v := 0; v < nVendors; v++ {
			all.micro[v] += t.micro[v]
			all.like[v] += t.like[v]
			all.partial[v] = all.partial[v] || t.partial[v]
		}
	}
	fmt.Fprintf(tw, "total\t%d\t%.0f\t%d\t%s\t%s\t%s\t\n", all.jobs, float64(all.secs)/60, all.billedMin,
		all.cell(vGitHub, factor), all.cell(vJog, factor), all.cell(vBlacksmith, factor))
	tw.Flush()
	fmt.Println("n/a = no runner of that size is published by that vendor, or GitHub does not bill it. * = excludes jobs on runners that vendor does not price.")
	for _, v := range []int{vJog, vBlacksmith} {
		name := map[int]string{vJog: "Jog", vBlacksmith: "Blacksmith"}[v]
		if all.like[v] == 0 {
			fmt.Printf("Like for like, %s: no matching runners in this sample.\n", name)
			continue
		}
		fmt.Printf("Like for like, %s: on the runners it prices, GitHub costs %s a month and %s costs %s (%.0f%% less).\n",
			name, dollars(float64(all.like[v])/1e6*factor), name, dollars(float64(all.micro[v])/1e6*factor),
			100*(1-float64(all.micro[v])/float64(all.like[v])))
	}
	fmt.Printf("Blacksmith billing rounding is not published. Above assumes per-second billing; if it rounds each job up to a whole minute it would be %s.\n",
		all.cell(vBlacksmithRounded, factor))

	fmt.Println("\nWorkflows that cost most (monthly, GitHub list price)")
	tw = tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "workflow\tjobs\trun min\tGitHub\tJog\tBlacksmith\t")
	for i, k := range sortedKeys(r.workflows) {
		if i == 5 {
			break
		}
		t := r.workflows[k]
		fmt.Fprintf(tw, "%s\t%d\t%.0f\t%s\t%s\t%s\t\n", k, t.jobs, float64(t.secs)/60, t.cell(vGitHub, factor), t.cell(vJog, factor), t.cell(vBlacksmith, factor))
	}
	tw.Flush()

	s := r.skips
	fmt.Printf("\nLeft out: %d skipped jobs, %d unfinished (queued or running), %d that never ran, %d repeat rows. Counted: %d jobs from re-run attempts (GitHub bills them).\n",
		s.skipped, s.unfinished, s.noTime, s.dup, s.rerun)
	fmt.Println("Rounding: GitHub rounds each job up to a whole minute; Jog bills each job by the second, price rounded up to a millionth of a dollar.")
	fmt.Printf("Speed, vendor claims only: Blacksmith says %sx faster than GitHub's runners (its own estimate, %s). Jog publishes no speed figure.\n",
		p.BlacksmithSpeedupClaim, p.Sources["blacksmith"])
	fmt.Println("Not included: free minutes, cache and storage, larger-runner labels jogcost cannot identify, Jog Max.")
}
