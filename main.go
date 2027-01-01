package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

func main() {
	days := flag.Float64("days", 7, "days of runs to sample")
	limit := flag.Int("runs", 300, "maximum runs to sample")
	pricesPath := flag.String("prices", "prices.json", "prices file for refresh-prices")
	flag.Parse()
	if flag.Arg(0) == "refresh-prices" {
		if err := refreshPrices(*pricesPath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("prices updated in", *pricesPath, "; rebuild to embed them")
		return
	}
	repo := flag.Arg(0)
	if strings.Count(repo, "/") != 1 {
		fmt.Fprintln(os.Stderr, "usage: jogcost [-days 7] [-runs 300] owner/repo | jogcost refresh-prices")
		os.Exit(2)
	}
	if err := execute(repo, *days, *limit); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute(repo string, days float64, limit int) error {
	p, err := loadPrices(pricesJSON)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	private, err := c.isPrivate(repo)
	if err != nil {
		return err
	}
	end := time.Now().UTC()
	start := end.Add(-time.Duration(days * 24 * float64(time.Hour)))
	runs, total, err := c.runs(repo, start, limit)
	if err != nil && len(runs) == 0 {
		return err
	}
	if len(runs) == 0 {
		fmt.Printf("%s: no workflow runs in the last %.1f days.\n", repo, days)
		return nil
	}
	jobs, done, failed, stopped := c.allJobs(repo, runs, 6)
	stopped = stopped || err != nil
	if len(done) == 0 {
		return fmt.Errorf("could not fetch any jobs: %w", errRateLimited)
	}
	if len(done) < total {
		start = done[0].CreatedAt
		for _, r := range done {
			if r.CreatedAt.Before(start) {
				start = r.CreatedAt
			}
		}
	}
	printReport(p, sample{repo: repo, private: private, start: start, end: end, runs: len(done), totalRuns: total,
		jobs: len(jobs), failedRuns: failed, rateLimited: stopped}, analyse(p, jobs))
	fmt.Printf("\nGitHub API: %d requests, rate limit remaining %d.\n", c.requests.Load(), c.remaining.Load())
	return nil
}
