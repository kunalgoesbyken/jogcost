package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRateWait = 90 * time.Second
	jobsPerPage = 50
)

var errRateLimited = errors.New("GitHub API rate limit reached")

type client struct {
	token     string
	http      *http.Client
	requests  atomic.Int64
	remaining atomic.Int64
	mu        sync.Mutex
}

type run struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

type job struct {
	ID           int64      `json:"id"`
	RunAttempt   int        `json:"run_attempt"`
	WorkflowName string     `json:"workflow_name"`
	Name         string     `json:"name"`
	Status       string     `json:"status"`
	Conclusion   string     `json:"conclusion"`
	RunnerName   string     `json:"runner_name"`
	StartedAt    *time.Time `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at"`
	Labels       []string   `json:"labels"`
}

func newClient() (*client, error) {
	tok := os.Getenv("GITHUB_TOKEN")
	if tok == "" {
		out, err := exec.Command("gh", "auth", "token").Output()
		if err != nil {
			return nil, fmt.Errorf("set GITHUB_TOKEN or log in with gh: %w", err)
		}
		tok = strings.TrimSpace(string(out))
	}
	c := &client{token: tok, http: &http.Client{Timeout: 30 * time.Second}}
	c.remaining.Store(-1)
	return c, nil
}

func limitWait(h http.Header) (time.Duration, bool) {
	if s := h.Get("Retry-After"); s != "" {
		n, err := strconv.Atoi(s)
		return time.Duration(n+1) * time.Second, err == nil
	}
	if h.Get("X-RateLimit-Remaining") == "0" {
		reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
		return time.Until(time.Unix(reset+1, 0)), err == nil
	}
	return 0, false
}

func (c *client) get(path string, out any) error {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest("GET", "https://api.github.com"+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		c.requests.Add(1)
		if n, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Remaining"), 10, 64); err == nil {
			c.remaining.Store(n)
		}
		if resp.StatusCode == 403 || resp.StatusCode == 429 {
			if wait, ok := limitWait(resp.Header); ok {
				if attempt > 0 || wait > maxRateWait {
					return errRateLimited
				}
				time.Sleep(wait)
				continue
			}
		}
		if resp.StatusCode >= 500 && attempt < 3 {
			time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
			continue
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("GET %s: %s", path, resp.Status)
		}
		return json.Unmarshal(body, out)
	}
}

func (c *client) isPrivate(repo string) (bool, error) {
	var r struct {
		Private bool `json:"private"`
	}
	err := c.get("/repos/"+repo, &r)
	return r.Private, err
}

func (c *client) runs(repo string, since time.Time, limit int) ([]run, int, error) {
	var all []run
	total := 0
	for page := 1; len(all) < limit; page++ {
		q := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}, "created": {">=" + since.Format(time.RFC3339)}}
		var r struct {
			Total int   `json:"total_count"`
			Runs  []run `json:"workflow_runs"`
		}
		if err := c.get("/repos/"+repo+"/actions/runs?"+q.Encode(), &r); err != nil {
			return all, total, err
		}
		total = r.Total
		all = append(all, r.Runs...)
		if len(r.Runs) < 100 {
			break
		}
	}
	if len(all) > limit {
		all = all[:limit]
	}
	return all, total, nil
}

func (c *client) jobs(repo string, runID int64) ([]job, error) {
	var all []job
	for page := 1; ; page++ {
		var r struct {
			Jobs []job `json:"jobs"`
		}
		path := fmt.Sprintf("/repos/%s/actions/runs/%d/jobs?filter=all&per_page=%d&page=%d", repo, runID, jobsPerPage, page)
		if err := c.get(path, &r); err != nil {
			return all, err
		}
		all = append(all, r.Jobs...)
		if len(r.Jobs) < jobsPerPage {
			return all, nil
		}
	}
}

func (c *client) allJobs(repo string, runs []run, workers int) ([]job, []run, int, bool) {
	var (
		wg      sync.WaitGroup
		stopped atomic.Bool
		failed  atomic.Int64
		out     []job
		done    []run
	)
	queue := make(chan run)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range queue {
				if stopped.Load() {
					continue
				}
				js, err := c.jobs(repo, r.ID)
				if err != nil {
					fmt.Fprintln(os.Stderr, "jobs fetch failed:", err)
					if errors.Is(err, errRateLimited) {
						stopped.Store(true)
					} else {
						failed.Add(1)
					}
					continue
				}
				c.mu.Lock()
				out = append(out, js...)
				done = append(done, r)
				c.mu.Unlock()
			}
		}()
	}
	for _, r := range runs {
		queue <- r
	}
	close(queue)
	wg.Wait()
	return out, done, int(failed.Load()), stopped.Load()
}
