# jogcost

Prices a GitHub repo's real Actions history on GitHub-hosted runners, [Jog](https://usejog.com) and Blacksmith. Jog's own cost page is a calculator where you type the job times in; this reads them from the repo.

![jogcost running](demo.gif)

Replay of a real run with the waiting time cut. [Video with pause](demo.mp4).

An independent project, not made by Jog.

```
go build -o jogcost .
jogcost owner/repo
jogcost -days 7 -runs 400 owner/repo
jogcost refresh-prices        # re-read the vendors' price pages
```

Uses your `gh` login or `GITHUB_TOKEN`, and only reads.

## Result

One week of each repo scaled to 30 days, run 2027-01-01. These repos are public, so GitHub charges them nothing today: the figures are what the same jobs would cost in a private repo at list price. Full output is in `proof/`.

| repo | sample | GitHub, all jobs | part Jog can run: GitHub -> Jog |
|---|---|---|---|
| gohugoio/hugo | 239 runs | $248.76 | $156.70 -> $30.70 |
| denoland/deno | 173 runs | $4,445.83 | $180.98 -> $31.39 |
| prometheus/prometheus | 500 of 1,266 runs, 1.8 days | $1,720.67 | $1,483.44 -> $269.04 |

Deno is the useful row. The saving per minute is the same, but nearly all of its bill is macOS and Windows, which have no published Jog price. So the tool compares only the jobs Jog can run and shows the rest as n/a, and it lists the workflows that cost most.

The 80% itself follows from the two price lists. What the tool adds is how much of a given repo's bill it applies to.

## How it counts

- **GitHub:** each job rounded up to a whole minute, at the rate for its OS and size.
- **Jog:** by the second, rounded up to a millionth of a dollar per job, as its pricing page describes.
- **Blacksmith:** its rounding is not published, so the table assumes per second and a footnote gives the per-minute figure.
- **Jobs:** every finished attempt, including re-runs. Skipped and unfinished jobs are left out and reported.
- **Unknown labels:** larger runners and custom names are listed but not priced, because the name does not say the size.

`proof/handcheck.py` recounts from the raw API without using the Go code. Jobs, minutes and dollars match for hugo; jobs and billed minutes match for deno.

## Limits

- It is an estimate from one week, not an invoice. Under 7 days it prints a warning.
- Public repos run on 4 vCPU machines and the private price is for 2 vCPU, so real private minutes would be higher.
- Free minutes, cache and storage are not counted.
- It compares price, not speed.
- Jog runs Ubuntu 24.04 x64 only, so check a job runs there before moving it.
