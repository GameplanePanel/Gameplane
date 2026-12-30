"""Release qualification report, built from real CI results.

Reads the GitHub Actions runs of one commit (jobs, steps and logs) and writes what
was tested, with which versions, and what was not. Nothing in the report is typed by
hand: a result the script cannot read is reported as missing, never as passed.
Needs the `gh` CLI with read access to Actions. Python stdlib only.

  release_report.py --release v1.2.3 --out DIR   writes qualification-report.md,
                                                 qualification-report.json, summary.md
  release_report.py --from-json FILE --out DIR   renders saved evidence again
"""

import argparse
import datetime
import json
import os
import re
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent
CI = ".github/workflows/ci.yaml"
RELEASE = ".github/workflows/release.yaml"
WEEKLY = {"race-weekly.yaml": "Go tests with the race detector",
          "vuln-weekly.yaml": "Known vulnerabilities in Go code"}
# Checks a person runs. Each is listed as not run while no workflow mentions its command.
MANUAL = [
    # A stability run (--soak) uses the same tool and is no benchmark.
    ("Panel scalability benchmark", r"scale-bench(?:/run\.sh)? run\b(?![^\n]*--soak)", "docs/scalability.md"),
    ("Disaster recovery drill", r"make dr-drill|disaster-recovery-drill\.sh", "docs/disaster-recovery.md"),
]
# Checks with a workflow of their own that runs once a month and by hand. Only a run on the released
# commit counts: without one the check is listed as not run, and the workflow file alone proves
# nothing. A check that MANUAL lists too is left to it while its workflow does not exist.
ON_DEMAND = {"stability.yaml": ("Long-running stability test", "docs/stability.md"),
             "scalability.yaml": ("Panel scalability benchmark (up to 100 servers)", "docs/scalability.md")}
# Jobs whose logs hold facts the report uses.
LOG_JOBS = re.compile(r"^e2e (?!bucket coverage)|^ingress-nginx|^web e2e|^api \(postgres\)|^vuln \(images\)"
                      r"|^go \((operator|api) /|^build & push images|verify published chart")
# The end of the release run: this report and the page it is attached to.
OWN_JOBS = re.compile(r"qualification report|^publish GitHub release")
VERSION = re.compile(r"^v?(\d+)\.(\d+)\.(\d+)$")

STAMP = re.compile(r"^\ufeff?\d{4}-\d\d-\d\dT[\d:.]+Z ?")
ANSI = re.compile(r"\x1b\[[0-9;]*m")
RESULT = re.compile(r"^(\s*)--- (PASS|FAIL|SKIP): (\S+) \(")
# go test -v names the test whose output follows, also when parallel tests alternate.
SPEAKER = re.compile(r"^=== (?:RUN|CONT|NAME)\s+(\S+)")
REASON = re.compile(r"^\s+\S+_test\.go:\d+: (.*)")
BROWSER = re.compile(r"^\s+(\d+) (passed|failed|flaky|skipped|did not run)\b")
SCAN = re.compile(r"^([✓✗]) (\S+?)(?: \((linux/\S+)\))?$")
FACTS = {
    "kubernetes": re.compile(r"Ensuring node image \(kindest/node:v([\w.]+)"),
    "envtest": re.compile(r"setup-envtest\"? use ([\d.]+)"),
    "network": re.compile(r"^\s+GAMEPLANE_E2E_CNI: (\w+)"),
    "postgres": re.compile(r"docker pull \S*/postgres:([\w.]+)"),
    "helm": re.compile(r"Helm tool version 'v([\d.]+)'"),
    "kind": re.compile(r"^kind v([\d.]+) "),
    "upgrade_from": re.compile(r"^installing PUBLISHED chart \S+, version (\S+)"),
}


# --- Reading CI ------------------------------------------------------------------

ESCAPES_FLAG = "--allow-escape-sequences"


def gh(path, attempts=5):
    """GET an API path. Large Actions listings answer 502 now and then, so retry."""
    command = ["gh", "api", path]
    for attempt in range(1, attempts + 1):
        done = subprocess.run(command, capture_output=True, check=False)
        if done.returncode == 0:
            return done.stdout.decode("utf-8", "replace")
        error = done.stderr.decode("utf-8", "replace").strip()
        if "HTTP 404" in error or "HTTP 410" in error:
            break
        if ESCAPES_FLAG in error and ESCAPES_FLAG not in command:
            command.append(ESCAPES_FLAG)  # newer gh refuses the colours in a job log
        elif attempt < attempts:
            time.sleep(attempt * 2)
    raise RuntimeError(f"GET {path}: {error}")


def gh_list(path, key, size=30):
    items, page = [], 1
    while True:
        joint = "&" if "?" in path else "?"
        batch = json.loads(gh(f"{path}{joint}per_page={size}&page={page}"))
        batch = batch[key] if key else batch
        items += batch
        if len(batch) < size:
            return items
        page += 1


def parse_log(text):
    """Return the facts one job log states: versions, test results and scans."""
    facts = {name: [] for name in FACTS}
    tests, skipped, scans, browser, said, speaker = {}, {}, [], {}, {}, ""
    for raw in text.splitlines():
        stamped = STAMP.match(raw)
        line = ANSI.sub("", raw[stamped.end():] if stamped else raw).rstrip()
        for name, pattern in FACTS.items():
            found = pattern.search(line)
            if found and found[1] not in facts[name]:
                facts[name].append(found[1])
        if found := RESULT.match(line):
            indent, outcome, test = found.groups()
            if not indent:
                # A test that ran twice keeps its worst result.
                order = ["FAIL", "PASS", "SKIP"]
                tests[test] = min(outcome, tests.get(test, outcome), key=order.index)
            if outcome == "SKIP":
                skipped[test] = said.get(test, "")
        elif found := SPEAKER.match(line):
            speaker = found[1]
        elif found := REASON.match(line):
            said[speaker] = found[1]
        elif found := SCAN.match(line):
            scans.append({"image": found[2], "platform": found[3] or "", "clean": found[1] == "✓"})
        # Playwright repeats its totals in an annotation without a timestamp.
        elif stamped and (found := BROWSER.match(line)):
            browser[found[2]] = browser.get(found[2], 0) + int(found[1])
    facts = {name: values for name, values in facts.items() if values}
    for name, value in (("tests", tests), ("skipped", skipped), ("scans", scans), ("browser", browser)):
        if value:
            facts[name] = value
    return facts


def outcome(item):
    """Conclusion of a finished run or job, its state otherwise."""
    return item.get("conclusion") or item.get("status") or "unknown"


def minutes(job):
    try:
        start, end = (datetime.datetime.fromisoformat(job[key].replace("Z", "+00:00"))
                      for key in ("started_at", "completed_at"))
    except (KeyError, AttributeError, TypeError, ValueError):
        return None
    return max(0, round((end - start).total_seconds() / 60))


def read_jobs(repo, run_id):
    listed = gh_list(f"repos/{repo}/actions/runs/{run_id}/jobs", "jobs")

    def read(job):
        entry = {"name": job["name"], "result": outcome(job), "url": job["html_url"], "minutes": minutes(job),
                 "steps": {step["name"]: outcome(step) for step in job.get("steps") or []}}
        if LOG_JOBS.search(job["name"]) and job["status"] == "completed" and outcome(job) != "skipped":
            try:
                entry["facts"] = parse_log(gh(f"repos/{repo}/actions/jobs/{job['id']}/logs"))
            except RuntimeError as error:
                print(f"::warning::no log for {job['name']}: {error}", file=sys.stderr)
                entry["facts"] = None
        return entry

    with ThreadPoolExecutor(8) as pool:
        return sorted(pool.map(read, listed), key=lambda job: job["name"])


def runs_at(repo, sha):
    return gh_list(f"repos/{repo}/actions/runs?head_sha={sha}", "workflow_runs")


def wait_for_runs(repo, sha, own_run, limit):
    """Return the runs of a commit once all have finished, or as they are after limit minutes."""
    deadline = time.monotonic() + limit * 60
    while True:
        runs = runs_at(repo, sha)
        waiting = [run["name"] for run in runs
                   if run["status"] != "completed" and run["id"] != own_run and run["path"] != RELEASE]
        if not waiting or time.monotonic() >= deadline:
            return runs
        print(f"waiting for {', '.join(sorted(waiting))}", file=sys.stderr)
        time.sleep(60)


def pick_ci_run(repo, runs):
    """The newest full CI run of the commit, else its newest pull request run.

    A run that only qualified a published release skips `detect changes`: it is no suite run.
    The newest run counts even when it has not finished and an older one has: a second run
    was started for a reason, and hiding its open jobs behind the older result would mislead.
    """
    found = sorted((run for run in runs if run["path"] == CI), key=lambda run: run["id"], reverse=True)
    found.sort(key=lambda run: run["event"] == "pull_request")
    for run in found:
        jobs = read_jobs(repo, run["id"])
        if not any(job["name"] == "detect changes" and job["result"] == "skipped" for job in jobs):
            return run, jobs
    return None, []


def previous_release(tags, release):
    """The highest published version below release (pre-releases do not count).

    A preview has no version yet, so its predecessor is the highest one of all.
    """
    base = re.match(r"^v?(\d+)\.(\d+)\.(\d+)", release)
    versions = [(tuple(map(int, match.groups())), tag) for tag in tags if (match := VERSION.match(tag))]
    older = [item for item in versions if not base or item[0] < tuple(map(int, base.groups()))]
    return max(older)[1] if older else None


def suite_tests(root):
    """Return {end-to-end test: bucket}, from the test files and buckets.sh."""
    suite = {}
    for path in sorted((root / "test/e2e").glob("*_test.go")):
        for test in re.findall(r"^func (Test\w+)", path.read_text(encoding="utf-8"), re.M):
            if test != "TestMain":
                suite[test] = "no bucket"

    def ask(*args):
        return subprocess.run(["bash", str(root / "test/e2e/buckets.sh"), *args], check=True,
                              capture_output=True, text=True).stdout.split()

    for bucket in ask("buckets"):
        for test in ask("list", bucket):
            suite[test] = bucket
    return suite


def brief(run):
    return {"name": run["name"], "event": run["event"], "result": outcome(run), "attempt": run["run_attempt"],
            "url": run["html_url"], "date": run["created_at"][:10], "commit": run["head_sha"]}


def on_demand(root, runs, path, title, doc):
    """The newest finished run of one on-demand workflow among the runs of the commit, if any."""
    found = sorted((run for run in runs if run["path"] == f".github/workflows/{path}"
                    and run["status"] == "completed"), key=lambda run: run["id"])
    return {"name": title, "doc": doc if (root / doc).exists() else None,
            "run": brief(found[-1]) if found else None}


def collect(root, repo, release, sha, own_run, wait):
    runs = wait_for_runs(repo, sha, own_run, wait)
    ci_run, ci_jobs = pick_ci_run(repo, runs)
    releases = sorted((run for run in runs if run["path"] == RELEASE), key=lambda run: run["id"])
    release_run = next((run for run in releases if run["id"] == own_run), releases[-1] if releases else None)
    release_jobs = read_jobs(repo, release_run["id"]) if release_run else []
    weekly = []
    for path, title in WEEKLY.items():
        latest = json.loads(gh(f"repos/{repo}/actions/workflows/{path}/runs?status=completed&per_page=1"))
        for run in latest["workflow_runs"]:
            weekly.append({**brief(run), "name": title})
    tags = [item["tag_name"] for item in gh_list(f"repos/{repo}/releases", None)
            if not item["prerelease"] and not item["draft"]]
    workflows = "\n".join(path.read_text(encoding="utf-8")
                          for path in sorted((root / ".github/workflows").glob("*.yaml")))
    chart = (root / "charts/gameplane/Chart.yaml").read_text(encoding="utf-8")
    supported = re.search(r'^kubeVersion: "?>=(\d+\.\d+)', chart, re.M)
    return {
        "schema": 1, "repository": repo, "release": release, "commit": sha,
        "generated": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M UTC"),
        "previous_release": previous_release(tags, release),
        "kubernetes_minimum": supported[1] if supported else None,
        "ci": {**brief(ci_run), "jobs": ci_jobs} if ci_run else None,
        "release_run": {**brief(release_run), "jobs": [
            job for job in release_jobs if not OWN_JOBS.search(job["name"])]} if release_run else None,
        "other_runs": [brief(run) for run in sorted(runs, key=lambda run: run["name"])
                       if run["path"] not in (CI, RELEASE) and run["event"] != "pull_request" and run["id"] != own_run],
        "weekly": weekly,
        "suite": suite_tests(root),
        "on_demand": [on_demand(root, runs, path, title, doc) for path, (title, doc) in ON_DEMAND.items()
                      if (root / ".github/workflows" / path).exists() or doc not in {row[2] for row in MANUAL}],
        "manual": [{"name": name, "doc": doc if (root / doc).exists() else None} for name, command, doc in MANUAL
                   if not re.search(command, workflows)],
    }


# --- Writing the report ----------------------------------------------------------

WORDS = {"success": "passed", "failure": "**failed**", "cancelled": "**cancelled**", "timed_out": "**timed out**",
         "skipped": "not run", "in_progress": "**not finished**", "queued": "**not finished**"}


def word(result):
    return WORDS.get(result, f"**{result.replace('_', ' ')}**")


def count(number, noun):
    return f"{number} {noun}{'' if number == 1 else 's'}"


def link(item):
    return f"[{item['name']}]({item['url']})"


def table(head, rows):
    cells = [head, ["---"] * len(head), *rows]
    return ["| " + " | ".join(str(cell).replace("|", "\\|") for cell in row) + " |" for row in cells]


def jobs_of(run):
    return run["jobs"] if run else []


def facts_of(job):
    return job.get("facts") or {}


def gather(jobs, name):
    return sorted({value for job in jobs for value in facts_of(job).get(name, [])})


def architecture(job):
    return "arm64" if "arm64" in job["name"] else "amd64"


def test_results(jobs, suite):
    """Worst result of every end-to-end test over all jobs, and why the others skipped.

    Logs of Go unit test jobs name failed tests too. Those are not in suite and do not count.
    """
    results, reasons = {}, {}
    for job in jobs:
        for test, result in facts_of(job).get("tests", {}).items():
            if test in suite:
                results.setdefault(test, set()).add(result)
        reasons.update({test: reason for test, reason in facts_of(job).get("skipped", {}).items()
                        if test.partition("/")[0] in suite})
    worst = {test: next(result for result in ("FAIL", "PASS", "SKIP") if result in seen)
             for test, seen in results.items()}
    return worst, reasons


def upgrades(data):
    rows = []
    for run, target in (("ci", "images built from the commit"), ("release_run", "the published chart and images")):
        for job in jobs_of(data[run]):
            for version in facts_of(job).get("upgrade_from", []):
                results = [result for test, result in facts_of(job).get("tests", {}).items()
                           if test.startswith("TestUpgrade")]
                if job["result"] != "success":
                    state = word(job["result"])
                else:
                    state = "passed" if results and set(results) == {"PASS"} else "**no result**"
                rows.append((f"v{version.removeprefix('v')}", target, architecture(job), state, job))
    return rows


def images(data):
    """One row per image of the release run: platforms scanned, scan and signature."""
    rows = []
    for job in jobs_of(data["release_run"]):
        name = re.match(r"build & push images \(([\w-]+)", job["name"])
        if not name:
            continue
        scans, steps = facts_of(job).get("scans", []), job["steps"]
        rows.append({
            "name": name[1], "job": job,
            "digest": next((scan["image"].partition("@")[2] for scan in scans), ""),
            "platforms": sorted(scan["platform"] for scan in scans if scan["clean"]),
            "scan": steps.get("scan pushed image", "missing"),
            "signature": steps.get("verify signature & check published key", "missing"),
        })
    return rows


def not_tested(data):
    """Everything this release has no passing result for, one bullet each."""
    items, ci, published = [], data["ci"], data["release_run"]
    if not ci:
        items.append("**The CI suite.** No CI run was found for this commit.")
    elif ci["event"] == "pull_request":
        items.append("**The full CI suite.** This commit only has a pull request run, which tests the commit merged "
                     "with its base branch and runs only the suites the change selects.")
    if not published:
        items.append("**The published artifacts.** No release run was found for this commit, so no image, chart or "
                     "signature check is included.")
    for run in (ci, published):
        for job in jobs_of(run):
            if job["result"] not in ("success", "skipped"):
                items.append(f"**{link(job)}**: {word(job['result'])}.")
    for run in (ci, published):
        lost = [link(job) for job in jobs_of(run) if "facts" in job and job["facts"] is None]
        if lost:
            items.append(f"**Details of {count(len(lost), 'job')}**, because the log could not be read: "
                         f"{', '.join(lost)}.")

    versions = gather(jobs_of(ci) + jobs_of(published), "kubernetes")
    minimum = data["kubernetes_minimum"]
    if minimum and not any(version == minimum or version.startswith(minimum + ".") for version in versions):
        items.append(f"**Kubernetes {minimum}**, the oldest version the chart accepts. The clusters ran "
                     f"{', '.join(versions) or 'no recorded version'}.")
    if versions:
        items.append("**Any other kind of cluster.** Every cluster was a disposable [kind](https://kind.sigs.k8s.io/) "
                     "cluster on one CI machine. No k3s, managed cloud or multi-machine cluster was used.")
    previous = data["previous_release"]
    if previous and not any(row[0] == previous and row[3] == "passed" for row in upgrades(data)):
        items.append(f"**The upgrade from {previous}**, the previous release. See [Upgrades](#upgrades) for the "
                     "versions that were tested.")

    results, reasons = test_results(jobs_of(ci), data["suite"])
    missing = {}
    for test, bucket in data["suite"].items():
        if test not in results:
            missing.setdefault(bucket, []).append(test)
    for bucket, tests in sorted(missing.items()):
        total = sum(1 for other in data["suite"].values() if other == bucket)
        share = f"all {total}" if len(tests) == total else f"{len(tests)} of {total}"
        items.append(f"**{count(len(tests), 'end-to-end test')} in `{bucket}`** ({share}) without a result: "
                     f"{', '.join(f'`{test}`' for test in sorted(tests))}.")
    for test, reason in sorted(reasons.items()):
        items.append(f"**`{test}`** was skipped{': ' + reason.rstrip('.') if reason else ''}.")
    for check in data.get("on_demand", []):
        address = f"https://github.com/{data['repository']}/blob/{data['commit']}/{check['doc']}"
        see = f" See [{check['doc']}]({address})." if check["doc"] else ""
        if not check["run"]:
            items.append(f"**{check['name']}.** Not run on this commit. It runs once a month "
                         "and when a person starts it." + see)
        elif check["run"]["result"] != "success":
            items.append(f"**{check['name']}**: [{word(check['run']['result'])}]({check['run']['url']}).")
    for check in data["manual"]:
        address = f"https://github.com/{data['repository']}/blob/{data['commit']}/{check['doc']}"
        items.append(f"**{check['name']}.** A person runs it, CI does not."
                     + (f" See [{check['doc']}]({address})." if check["doc"] else ""))
    return items


def suite_line(run):
    if not run:
        return "**no run found**"
    tally = {}
    for job in run["jobs"]:
        tally[job["result"]] = tally.get(job["result"], 0) + 1
    parts = [f"{number} {word(result).strip('*')}" for result, number in
             sorted(tally.items(), key=lambda item: -item[1])]
    return f"{word(run['result'])} ([{count(len(run['jobs']), 'job')}]({run['url']}): {', '.join(parts)})"


def glance(data):
    ci, published = jobs_of(data["ci"]), jobs_of(data["release_run"])
    results, _ = test_results(ci, data["suite"])
    tally = {name: sum(1 for result in results.values() if result == name) for name in ("PASS", "FAIL", "SKIP")}
    missing = sum(1 for test in data["suite"] if test not in results)
    rows = [["CI suite", suite_line(data["ci"])],
            ["End-to-end tests", f"{tally['PASS']} passed, {tally['FAIL']} failed, {tally['SKIP']} skipped, "
                                 f"{missing} without a result"]]
    consumer = next((job for job in published if "verify published chart" in job["name"]), None)
    rows.append(["Install and upgrade of the published chart",
                 f"{word(consumer['result'])} ([job]({consumer['url']}))" if consumer else "**not run**"])
    built = images(data)
    clean = sum(1 for image in built if image["scan"] == "success")
    signed = sum(1 for image in built if image["signature"] == "success")
    rows.append(["Published images", f"{clean} of {len(built)} passed the vulnerability scan, {signed} of "
                                     f"{len(built)} have a verified signature" if built else "**not checked**"])
    passed = sorted({(row[0], row[2]) for row in upgrades(data) if row[3] == "passed"})
    rows.append(["Upgrades that passed", ", ".join(f"from {version} ({arch})" for version, arch in passed)
                 or "**none**"])
    rows.append(["Kubernetes", ", ".join(gather(ci + published, "kubernetes")) or "**not recorded**"])
    for check in data.get("on_demand", []):
        rows.append([check["name"], f"{word(check['run']['result'])} ([run]({check['run']['url']}))"
                     if check["run"] else "**not run**"])
    return table(["Check", "Result"], rows)


def versions_table(data):
    ci, published = jobs_of(data["ci"]), jobs_of(data["release_run"])
    clusters = [job for job in ci + published if facts_of(job).get("kubernetes")]
    rows = []
    for version in gather(clusters, "kubernetes"):
        used = [job for job in clusters if version in job["facts"]["kubernetes"]]
        arches = sorted({architecture(job) for job in used})
        rows.append(["Kubernetes (kind clusters)", version, f"{count(len(used), 'job')} on {' and '.join(arches)}"])
    for name, title, note in (
            ("envtest", "Kubernetes control plane (no nodes)", "Go tests of the operator and the API"),
            ("network", "Network plugin selected", "{}"), ("postgres", "PostgreSQL", "Go tests of the API"),
            ("helm", "Helm", "{}"), ("kind", "kind", "{}")):
        for version in gather(ci + published, name):
            used = sum(1 for job in ci + published if version in facts_of(job).get(name, []))
            rows.append([title, version, note.format(count(used, "job"))])
    return table(["Component", "Version", "Used by"], rows) if rows else ["No version was recorded."]


def suites_table(jobs):
    rows = []
    for job in jobs:
        facts = facts_of(job)
        if not re.search(r"\(kind|e2e", job["name"]) or not (facts.get("tests") or facts.get("browser")):
            continue
        for kind, tests in (("Go", list(facts.get("tests", {}).values())), ("browser", facts.get("browser"))):
            if not tests:
                continue
            if kind == "Go":
                number = {name: tests.count(name) for name in ("PASS", "FAIL", "SKIP")}
            else:
                number = {"PASS": tests.get("passed", 0) + tests.get("flaky", 0), "FAIL": tests.get("failed", 0),
                          "SKIP": tests.get("skipped", 0) + tests.get("did not run", 0)}
            rows.append([link(job), kind, number["PASS"], number["FAIL"], number["SKIP"], word(job["result"])])
    return table(["Job", "Tests", "Passed", "Failed", "Skipped", "Job result"], rows) if rows else ["No result."]


def summary(data):
    """Short version for the release notes."""
    address = f"https://github.com/{data['repository']}/releases/download/{data['release']}/qualification-report.md"
    gaps = len(not_tested(data))
    return ["## Qualification", "",
            f"What CI tested for this release. The [full report]({address}) has the versions, every job and "
            f"{count(gaps, 'gap')} in testing.", "", *glance(data), ""]


def report(data):
    lines = [f"# Gameplane {data['release']} qualification report", "",
             f"Built from the GitHub Actions results of commit "
             f"[`{data['commit'][:12]}`](https://github.com/{data['repository']}/commit/{data['commit']}) on "
             f"{data['generated']} by `hack/release_report.py`. No result was entered by hand. Results that arrived "
             "later are not included.", "", "## At a glance", "", *glance(data), "", "## Not tested or not passed", ""]
    lines += [f"- {item}" for item in not_tested(data)]
    lines += ["", "## Versions", "", *versions_table(data), "", "## Upgrades", ""]
    rows = [[version, target, arch, f"{state} ([job]({job['url']}))"]
            for version, target, arch, state, job in upgrades(data)]
    lines += table(["From", "To", "Architecture", "Result"], rows) if rows else ["No upgrade was tested."]
    lines += ["", "## End-to-end suites", "",
              "A browser job skips the tests that belong to the other browser job.", "",
              *suites_table(jobs_of(data["ci"]))]
    lines += ["", "## Published images", ""]
    built = images(data)
    if built:
        lines += ["The scan fails on a high or critical vulnerability that has a fix. It does not report the ones "
                  "without a fix.", "",
                  *table(["Image", "Digest", "Scanned", "Scan", "Signature"],
                         [[f"[{image['name']}]({image['job']['url']})",
                           f"`{image['digest']}`" if image["digest"] else "not recorded",
                           ", ".join(image["platforms"]) or "not recorded",
                           word(image["scan"]), word(image["signature"])] for image in built])]
    else:
        lines += ["No image was checked."]
    for title, run in (("CI", data["ci"]), ("Release", data["release_run"])):
        lines += ["", f"## Every {title} job", ""]
        lines += table(["Job", "Result", "Minutes"],
                       [[link(job), word(job["result"]),
                         "" if job["minutes"] is None or job["result"] == "skipped" else job["minutes"]]
                        for job in jobs_of(run)]) if run else ["No run was found."]
    lines += ["", "## Other workflows on this commit", ""]
    lines += table(["Workflow", "Result"], [[link(run), word(run["result"])] for run in data["other_runs"]]) \
        if data["other_runs"] else ["None."]
    lines += ["", "## Weekly checks", "", "The latest finished run of each. They test `master`, so the commit can "
              "differ from the release.", ""]
    lines += table(["Check", "Date", "Commit", "Result"],
                   [[link(run), run["date"],
                     f"`{run['commit'][:12]}`" + (" (this release)" if run["commit"] == data["commit"] else ""),
                     word(run["result"])] for run in data["weekly"]]) if data["weekly"] else ["None."]
    return [*lines, ""]


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--release", help="tag of the release, or any name for a preview")
    parser.add_argument("--from-json", type=Path, help="render this saved evidence, read nothing from GitHub")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--root", type=Path, default=ROOT, help="checkout of the released commit")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "GameplanePanel/Gameplane"))
    parser.add_argument("--run-id", type=int, default=0, help="the workflow run this report is made in")
    parser.add_argument("--wait", type=int, default=0, help="minutes to wait for unfinished runs of the commit")
    args = parser.parse_args(argv)
    if args.from_json:
        data = json.loads(args.from_json.read_text(encoding="utf-8"))
    elif args.release:
        sha = subprocess.run(["git", "rev-parse", "HEAD"], cwd=args.root, check=True,
                             capture_output=True, text=True).stdout.strip()
        data = collect(args.root, args.repo, args.release, sha, args.run_id, args.wait)
    else:
        parser.error("give --release or --from-json")
    args.out.mkdir(parents=True, exist_ok=True)
    for name, text in (("qualification-report.json", json.dumps(data, indent=1, ensure_ascii=False) + "\n"),
                       ("qualification-report.md", "\n".join(report(data))),
                       ("summary.md", "\n".join(summary(data)))):
        (args.out / name).write_text(text, encoding="utf-8")


if __name__ == "__main__":
    main()
