import json, math, subprocess, sys, datetime as dt, urllib.request

repo = sys.argv[1]
days = float(sys.argv[2])
outdir = sys.argv[3]

def gh(path):
    r = subprocess.run(["gh", "api", path], capture_output=True, text=True, encoding="utf8")
    if r.returncode:
        raise SystemExit(r.stderr)
    return json.loads(r.stdout)

md = urllib.request.urlopen(urllib.request.Request(
    "https://docs.github.com/api/article/body?pathname=/en/billing/reference/actions-runner-pricing",
    headers={"User-Agent": "handcheck"})).read().decode()
rate = {}
for line in md.splitlines():
    c = [x.strip() for x in line.strip().strip("|").split("|")]
    if len(c) == 3 and c[1].startswith("`") and c[2].startswith("$"):
        rate[c[1].strip("`")] = float(c[2][1:])

def sku(labels):
    l = [x.lower() for x in labels]
    if "self-hosted" in l:
        return None
    for x in l:
        if x.startswith("ubuntu-") and x.endswith("-arm"):
            return "actions_linux_arm"
        if x in ("ubuntu-latest", "ubuntu-24.04", "ubuntu-22.04", "ubuntu-26.04"):
            return "actions_linux"
        if x in ("windows-latest", "windows-2025", "windows-2022", "windows-2025-vs2026"):
            return "actions_windows"
        if x in ("macos-latest", "macos-15", "macos-26", "macos-15-intel", "macos-26-intel"):
            return "actions_macos"
    return None

now = dt.datetime.now(dt.timezone.utc)
since = (now - dt.timedelta(days=days)).strftime("%Y-%m-%dT%H:%M:%SZ")
runs, page = [], 1
while True:
    r = gh(f"repos/{repo}/actions/runs?per_page=100&page={page}&created=%3E%3D{since}")["workflow_runs"]
    runs += r
    if len(r) < 100:
        break
    page += 1

jobs = {}
for run in runs:
    p = 1
    while True:
        r = gh(f"repos/{repo}/actions/runs/{run['id']}/jobs?filter=all&per_page=50&page={p}")["jobs"]
        for j in r:
            jobs[j["id"]] = j
        if len(r) < 50:
            break
        p += 1

json.dump({"runs": runs, "jobs": list(jobs.values())}, open(outdir + "/raw.json", "w"))

by = {}
skipped = unfinished = zero = 0
for j in jobs.values():
    if j["conclusion"] == "skipped":
        skipped += 1
        continue
    if j["status"] != "completed" or not j["started_at"] or not j["completed_at"]:
        unfinished += 1
        continue
    s = (dt.datetime.fromisoformat(j["completed_at"].replace("Z", "+00:00")) - dt.datetime.fromisoformat(j["started_at"].replace("Z", "+00:00"))).total_seconds()
    if s <= 0:
        zero += 1
        continue
    k = sku(j["labels"]) or "unpriced:" + ",".join(j["labels"])
    a = by.setdefault(k, [0, 0.0, 0])
    a[0] += 1
    a[1] += s
    a[2] += math.ceil(s / 60)

print(f"window start {since}  runs {len(runs)}  jobs {len(jobs)}  skipped {skipped}  unfinished {unfinished}  zero {zero}")
tot = 0
for k, (n, s, m) in sorted(by.items()):
    usd = m * rate.get(k, 0)
    tot += usd
    print(f"{k:28s} jobs {n:5d}  run min {s/60:8.0f}  billed min {m:6d}  sample GitHub ${usd:9.4f}")
print(f"sample GitHub total ${tot:.4f}")
