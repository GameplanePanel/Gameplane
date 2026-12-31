"""Release qualification report, built from real CI results.

Reads the GitHub Actions runs of one commit (jobs, steps and logs) and writes what
was tested, with which versions, and what was not. Nothing in the report is typed by
hand: a result the script cannot read is reported as missing, never as passed.
Needs the `gh` CLI with read access to Actions. Python stdlib only.

A pull request runs only the tests its change selects, so its run is no proof for a
release. The report uses a full CI run of the commit, or of another commit with exactly
the same files (the merge commit of the pull request that was tagged). --start-ci starts
one when there is none; that needs write access to Actions.

  release_report.py --release v1.2.3 --out DIR   writes qualification-report.md,
                                                 qualification-report.json, summary.md
  release_report.py --from-json FILE --out DIR   renders saved evidence again
  release_report.py --start-ci v1.2.3            starts a full CI run on the tag if none counts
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
                      r"|^go \(|^web$|^build & push images|verify published chart")
# Jobs that a full CI run never skips. A run that skipped one of them only qualified a published
# release or ran a few chosen suites.
ALWAYS_RUN = {"detect changes", "web"}
# Workflows that run on a tag and test nothing: their failure says nothing about the release.
HOUSEKEEPING = {"screenshot refresh"}
# Buckets that no CI job runs, and why (test/e2e/buckets.sh).
NOT_IN_CI = {"bot-heavy": "These game servers are too big for the disk and time of a CI machine, so no CI job "
                          "runs them"}
# Minutes to wait for workflows other than CI, such as a stability run that takes hours.
WAIT_OTHERS = 60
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
    "coverage": re.compile(r"^(?:Total test coverage: |All files +\|(?:[^|]+\|){3} +)([\d.]+)"),
    "coverage_minimum": re.compile(r"^Total coverage threshold \(([\d.]+)%\)"),
    "unit_tests": re.compile(r"^ +Tests +(\d+) passed"),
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


def gh_list(path, key, size=30, pages=None):
    items, page = [], 1
    while True:
        joint = "&" if "?" in path else "?"
        batch = json.loads(gh(f"{path}{joint}per_page={size}&page={page}"))
        batch = batch[key] if key else batch
        items += batch
        if len(batch) < size or page == pages:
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


def list_jobs(repo, run_id):
    return gh_list(f"repos/{repo}/actions/runs/{run_id}/jobs", "jobs")


def telling_steps(job):
    """The steps of a job that say something: all of an image build, else the ones that went wrong."""
    steps = {step["name"]: outcome(step) for step in job.get("steps") or []}
    if job["name"].startswith("build & push images"):
        return steps
    return {name: result for name, result in steps.items() if result not in ("success", "skipped")}


def read_jobs(repo, run_id):
    def read(job):
        entry = {"name": job["name"], "result": outcome(job), "url": job["html_url"], "minutes": minutes(job),
                 "steps": telling_steps(job)}
        if LOG_JOBS.search(job["name"]) and job["status"] == "completed" and outcome(job) != "skipped":
            try:
                entry["facts"] = parse_log(gh(f"repos/{repo}/actions/jobs/{job['id']}/logs"))
            except RuntimeError as error:
                print(f"::warning::no log for {job['name']}: {error}", file=sys.stderr)
                entry["facts"] = None
        return entry

    with ThreadPoolExecutor(8) as pool:
        return sorted(pool.map(read, list_jobs(repo, run_id)), key=lambda job: job["name"])


def tree_of(run):
    """Git's id for the complete content of the commit a run belongs to."""
    return (run.get("head_commit") or {}).get("tree_id")


def runs_at(repo, sha):
    """The runs of a commit, and the full CI runs of other commits with exactly the same files.

    Merging a pull request that is up to date makes a merge commit whose files equal those of the
    branch. CI runs in full on that one, while a tag on the branch only has the partial run.
    """
    runs = gh_list(f"repos/{repo}/actions/runs?head_sha={sha}", "workflow_runs")
    known, trees = {run["id"] for run in runs}, {tree_of(run) for run in runs if run["head_sha"] == sha} - {None}
    for event in ("push", "workflow_dispatch"):
        recent = gh_list(f"repos/{repo}/actions/workflows/{Path(CI).name}/runs?event={event}", "workflow_runs", pages=3)
        runs += [run for run in recent if run["path"] == CI and tree_of(run) in trees and run["id"] not in known]
    return runs


def wait_for_runs(repo, sha, own_run, limit):
    """Return the runs of a commit once all have finished, or as they are after limit minutes.

    CI may take the whole limit. Other workflows get at most WAIT_OTHERS minutes of it.
    """
    start = time.monotonic()
    while True:
        runs = runs_at(repo, sha)
        waited = (time.monotonic() - start) / 60
        waiting = [run["name"] for run in runs
                   if run["status"] != "completed" and run["id"] != own_run and run["path"] != RELEASE
                   and waited < (limit if run["path"] == CI else min(limit, WAIT_OTHERS))]
        if not waiting:
            return runs
        print(f"waiting for {', '.join(sorted(waiting))}", file=sys.stderr)
        time.sleep(60)


def is_suite_run(jobs):
    return not any(job["name"] in ALWAYS_RUN and "skipped" in (job.get("result"), job.get("conclusion"))
                   for job in jobs)


def pick_ci_run(repo, runs):
    """The newest full CI run of the commit's files, else its newest pull request run.

    The newest run counts even when it has not finished and an older one has: a second run
    was started for a reason, and hiding its open jobs behind the older result would mislead.
    Only a cancelled run gives way to an older one, because a newer push cancels it.
    """
    found = sorted((run for run in runs if run["path"] == CI), key=lambda run: run["id"], reverse=True)
    found.sort(key=lambda run: (run["event"] == "pull_request", run.get("conclusion") == "cancelled"))
    for run in found:
        jobs = read_jobs(repo, run["id"])
        if run["event"] == "pull_request" or is_suite_run(jobs):
            return run, jobs
    return None, []


def start_full_ci(repo, sha, ref):
    """Start a full CI run on ref, unless one exists that was not cancelled. Return the one that counts.

    A failed run counts too: the report shows it, and running it again would only hide a flaky test.
    """
    for run in sorted(runs_at(repo, sha), key=lambda run: run["id"], reverse=True):
        if run["path"] == CI and run["event"] != "pull_request" and outcome(run) != "cancelled" \
                and is_suite_run(list_jobs(repo, run["id"])):
            return run["html_url"]
    subprocess.run(["gh", "api", "--method", "POST", f"repos/{repo}/actions/workflows/{Path(CI).name}/dispatches",
                    "-f", f"ref={ref}"], check=True)
    return None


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
    data = {
        "schema": 2, "repository": repo, "release": release, "commit": sha,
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
    head = ("schema", "repository", "release", "commit", "generated")
    return {**{key: data[key] for key in head}, "results": digest(data), **data}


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


class Links:
    """Numbered link targets, printed once at the end so that the raw text of a table stays readable."""

    def __init__(self):
        self.urls = {}

    def to(self, text, url):
        return f"[{text}][{self.urls.setdefault(url, len(self.urls) + 1)}]"

    def targets(self):
        return [f"[{number}]: {url}" for url, number in self.urls.items()]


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


def did_not_pass(data):
    """Every check that ran, or should have finished, without passing. One bullet each."""
    items = [f"**{link(job)}**: {word(job['result'])}." for run in (data["ci"], data["release_run"])
             for job in jobs_of(run) if job["result"] not in ("success", "skipped")]
    items += [f"**{check['name']}**: [{word(check['run']['result'])}]({check['run']['url']})."
              for check in data.get("on_demand", []) if check["run"] and check["run"]["result"] != "success"]
    items += [f"**{link(run)}**: {word(run['result'])}." for run in data["other_runs"]
              if run["result"] not in ("success", "skipped") and run["name"] not in HOUSEKEEPING
              and not any(check["run"] and check["run"]["url"] == run["url"] for check in data.get("on_demand", []))]
    for run in data["weekly"]:
        if run["result"] not in ("success", "skipped"):
            where = "this commit" if run["commit"] == data["commit"] else f"commit `{run['commit'][:12]}` of `master`"
            items.append(f"**{link(run)}**: {word(run['result'])} in the weekly run of {run['date']}, on {where}.")
    return items


def without_result(data):
    """Return {bucket: end-to-end tests that CI has no result for}."""
    results, _ = test_results(jobs_of(data["ci"]), data["suite"])
    missing = {}
    for test, bucket in data["suite"].items():
        if test not in results:
            missing.setdefault(bucket, []).append(test)
    return {bucket: sorted(tests) for bucket, tests in sorted(missing.items())}


def untested(data):
    """Everything no check of this release covers, one bullet each."""
    items, ci, published = [], data["ci"], data["release_run"]
    if not ci:
        items.append("**The CI suite.** No CI run was found for this commit.")
    elif ci["event"] == "pull_request":
        left = [job["name"] for job in ci["jobs"] if job["result"] == "skipped"]
        items.append("**The full CI suite.** This commit only has a pull request run, which tests the commit merged "
                     "with its base branch and runs only the suites the change selects."
                     + (f" It left out: {', '.join(left)}." if left else ""))
    if not published:
        items.append("**The published artifacts.** No release run was found for this commit, so no image, chart or "
                     "signature check is included.")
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

    for bucket, tests in without_result(data).items():
        total = sum(1 for other in data["suite"].values() if other == bucket)
        share = f"all {total}" if len(tests) == total else f"{len(tests)} of {total}"
        where = "that belong to no CI job" if bucket == "no bucket" else f"in `{bucket}`"
        why = f" {NOT_IN_CI[bucket]}." if bucket in NOT_IN_CI else ""
        names = ": " + ", ".join(f"`{test}`" for test in tests) if len(tests) <= 5 else \
            ", [listed below](#end-to-end-tests-without-a-result)"
        items.append(f"**{count(len(tests), 'end-to-end test')} {where}** ({share}) without a result{names}.{why}")
    _, reasons = test_results(jobs_of(ci), data["suite"])
    for test, reason in sorted(reasons.items()):
        items.append(f"**`{test}`** was skipped{': ' + reason.rstrip('.') if reason else ''}.")
    for check in data.get("on_demand", []):
        address = f"https://github.com/{data['repository']}/blob/{data['commit']}/{check['doc']}"
        see = f" See [{check['doc']}]({address})." if check["doc"] else ""
        if not check["run"]:
            items.append(f"**{check['name']}.** Not run on this commit. It runs once a month "
                         "and when a person starts it." + see)
    for check in data["manual"]:
        address = f"https://github.com/{data['repository']}/blob/{data['commit']}/{check['doc']}"
        items.append(f"**{check['name']}.** A person runs it, CI does not."
                     + (f" See [{check['doc']}]({address})." if check["doc"] else ""))
    return items


def not_tested(data):
    """Everything this release has no passing result for, one bullet each."""
    return did_not_pass(data) + untested(data)


def scope(data):
    """How much of CI the run in this report covers: full, partial or none."""
    return "none" if not data["ci"] else "partial" if data["ci"]["event"] == "pull_request" else "full"


def plain(text):
    """A bullet without its Markdown, for the JSON file."""
    text = text.replace(", [listed below](#end-to-end-tests-without-a-result)", "")
    return re.sub(r"\[([^]]+)\]\([^)\s]+\)", r"\1", text).replace("**", "").replace("`", "")


def digest(data):
    """The results in short, for programs that read the JSON file. The evidence follows it in the file."""
    ci = jobs_of(data["ci"])
    results, reasons = test_results(ci, data["suite"])
    ran_in = {}
    for job in ci:
        for test in facts_of(job).get("tests", {}):
            ran_in.setdefault(test, []).append(job["name"])
    words = {"PASS": "passed", "FAIL": "failed", "SKIP": "skipped"}
    return {
        "ci_scope": scope(data),
        "did_not_pass": [plain(item) for item in did_not_pass(data)],
        "not_tested": [plain(item) for item in untested(data)],
        "end_to_end_tests": {test: {
            "result": words.get(results.get(test), "no result"), "bucket": bucket, "jobs": ran_in.get(test, []),
            **({"reason": reasons[test]} if reasons.get(test) else {})}
            for test, bucket in sorted(data["suite"].items())},
        "upgrades": [{"from": version, "to": target, "architecture": arch, "result": state.strip("*")}
                     for version, target, arch, state, _ in upgrades(data)],
        "images": [{"name": image["name"], "digest": image["digest"], "platforms": image["platforms"],
                    **{key: word(image[key]).strip("*") for key in ("scan", "signature")}} for image in images(data)],
    }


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
    rows = [["Full CI suite" if scope(data) == "full" else "CI suite (**partial**)" if data["ci"] else "CI suite",
             suite_line(data["ci"])],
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


# The areas of the job tables, in order. A job belongs to the first one that matches.
AREAS = [
    ("Games", r"^e2e game bot", "Each test runs a real game server on its own Kubernetes cluster."),
    ("End-to-end tests", r"^e2e (?!bucket coverage)|\(kind", "Each suite runs on its own Kubernetes cluster. A "
     "browser suite skips the tests that belong to another browser job."),
    ("Unit and integration tests", r"^go \(|^api \(postgres\)|^web$|^web e2e", "Coverage is the share of lines or "
     "statements the tests run, with the minimum CI accepts where the log states it."),
    ("Security", r"^vuln|^dependency review|CAP_NET_RAW", ""),
    ("Code style", r"^lint|^workflow lint", ""),
    ("Builds, charts and repository checks", r"", ""),
]
ARCH = re.compile(r"\s*/ (amd64|arm64)\b|(?<=[^(]) \((?:amd64|arm64)\)|\s*\(kind[^)]*\)")


def tests_cell(job):
    """What the log of a job says about its tests, in a few words."""
    facts, parts = facts_of(job), []
    if tests := list(facts.get("tests", {}).values()):
        if re.search(r"^e2e|\(kind", job["name"]):
            parts.append(", ".join(f"{tests.count(key)} {name}" for key, name in
                                   (("PASS", "passed"), ("FAIL", "failed"), ("SKIP", "skipped"))
                                   if tests.count(key)))
    if browser := facts.get("browser"):
        parts.append("browser: " + ", ".join(f"{number} {name}" for name, number in browser.items()))
    if "unit_tests" in facts:
        parts.append(f"{facts['unit_tests'][0]} passed")
    if "coverage" in facts:
        minimum = f" (minimum {facts['coverage_minimum'][0]}%)" if "coverage_minimum" in facts else ""
        parts.append(f"{facts['coverage'][0]}% covered{minimum}")
    return "; ".join(parts)


def result_cell(job, links):
    linked = links.to(word(job["result"]).strip("*"), job["url"])
    if job["result"] not in ("success", "skipped"):
        linked = f"**{linked}**"
    return linked + (f", {job['minutes']} min" if job["minutes"] and job["result"] != "skipped" else "")


def job_tables(run, links):
    """Every job of a run, one table per area and one row per check, with a column per architecture."""
    left, lines = list(jobs_of(run)), []
    for title, pattern, note in AREAS:
        rows, area = {}, [job for job in left if re.search(pattern, job["name"])]
        left = [job for job in left if job not in area]
        for job in area:
            name = ARCH.sub("", job["name"]).strip().removeprefix("e2e game bot / ")
            row = rows.setdefault(name.replace("go (", "Go (") if title.startswith("Unit") else name, {})
            row.setdefault(architecture(job), []).append(job)
        if not rows:
            continue
        both = any("arm64" in row for row in rows.values())
        counted = any(tests_cell(job) for job in area)
        head = ["Check", *(("amd64", "arm64") if both else ("Result",)), *(["Tests"] if counted else [])]
        cells = []
        for name, row in sorted(rows.items(), key=lambda item: item[0].lower()):
            line = [name]
            for arch in ("amd64", "arm64") if both else ("amd64",):
                line.append(", ".join(result_cell(job, links) for job in row.get(arch, [])) or "-")
            if counted:
                said = {arch: "; ".join(filter(None, map(tests_cell, jobs))) for arch, jobs in row.items()}
                if len(set(said.values())) == 1:
                    line.append(next(iter(said.values())))
                else:
                    line.append("<br>".join(f"{arch}: {text}" for arch, text in sorted(said.items()) if text))
            cells.append(line)
        lines += ["", f"### {title}", "", *([note, ""] if note else []), *table(head, cells)]
    return lines


def summary(data):
    """Short version for the release notes."""
    address = f"https://github.com/{data['repository']}/releases/download/{data['release']}/qualification-report.md"
    gaps = len(not_tested(data))
    return ["## Qualification", "",
            f"What CI tested for this release. The [full report]({address}) has the versions, every job and "
            f"{count(gaps, 'gap')} in testing.", "", *glance(data), ""]


def verdict(data):
    """The answer in two or three sentences."""
    bad, gaps = did_not_pass(data), untested(data)
    if not data["ci"]:
        first = "**CI did not test this release.**"
    elif bad:
        first = f"**{count(len(bad), 'check')} did not pass.** See [Did not pass](#did-not-pass)."
    else:
        first = "**Every check that ran has passed.**"
    ran = sum(1 for run in (data["ci"], data["release_run"]) for job in jobs_of(run) if job["result"] != "skipped")
    covered = {"full": "The whole CI suite ran", "partial": "**Only a part of the CI suite ran**",
               "none": "No CI suite ran"}[scope(data)]
    return (f"{first} {covered}: this report covers {count(ran, 'job')}. "
            f"[Not tested](#not-tested) lists {count(len(gaps), 'gap')}.")


def report(data):
    links = Links()
    page = f"https://github.com/{data['repository']}"
    lines = [f"# Gameplane {data['release']} qualification report", "", verdict(data), "",
             f"Commit [`{data['commit'][:12]}`]({page}/commit/{data['commit']}), {data['generated']}. "
             "`hack/release_report.py` reads every result from GitHub Actions, none was entered by hand. Results that "
             "arrived later are not included. The same results for programs are in `qualification-report.json`."]
    if data["ci"] and data["ci"]["commit"] != data["commit"]:
        lines += ["", f"CI ran on commit [`{data['ci']['commit'][:12]}`]({page}/commit/{data['ci']['commit']}), which "
                  "has exactly the same files as the released commit."]
    lines += ["", "## At a glance", "", *glance(data), "", "## Did not pass", ""]
    lines += [f"- {item}" for item in did_not_pass(data)] or ["Nothing."]
    lines += ["", "## Not tested", ""]
    lines += [f"- {item}" for item in untested(data)] or ["Nothing is known to be missing."]
    lines += ["", "## Upgrades", ""]
    rows = [[version, target, arch, f"{state} ({links.to('job', job['url'])})"]
            for version, target, arch, state, job in upgrades(data)]
    lines += table(["From", "To", "Architecture", "Result"], rows) if rows else ["No upgrade was tested."]
    lines += ["", "## Versions used", "", *versions_table(data), "", "## Every CI job", ""]
    if data["ci"]:
        lines.append(f"{links.to('The CI run', data['ci']['url'])} of {data['ci']['date']}. Jobs that name no "
                     "architecture ran on amd64." + (" The jobs that did not run only apply to pull requests or to an "
                                                     "already published release." if scope(data) == "full" else ""))
        lines += job_tables(data["ci"], links)
    else:
        lines.append("No run was found.")
    lines += ["", "## Published images", ""]
    built = images(data)
    if built:
        lines += ["The scan fails on a high or critical vulnerability that has a fix. It does not report the ones "
                  "without a fix.", "",
                  *table(["Image", "Scan", "Signature", "Platforms", "Digest"],
                         [[links.to(image["name"], image["job"]["url"]), word(image["scan"]), word(image["signature"]),
                           ", ".join(image["platforms"]) or "not recorded",
                           f"`{image['digest']}`" if image["digest"] else "not recorded"] for image in built])]
    else:
        lines += ["No image was checked."]
    lines += ["", "## Every release job", ""]
    # The image jobs are in the table above.
    others = [job for job in jobs_of(data["release_run"]) if not job["name"].startswith("build & push images")]
    lines += table(["Job", "Result", "Minutes"],
                   [[links.to(job["name"], job["url"]), word(job["result"]),
                     "" if job["minutes"] is None or job["result"] == "skipped" else job["minutes"]]
                    for job in others]) if others else ["No other job."] if built else ["No run was found."]
    lines += ["", "## Other workflows on this commit", ""]
    lines += table(["Workflow", "Result"],
                   [[links.to(run["name"], run["url"]),
                     word(run["result"]) + (" (tests nothing)" if run["name"] in HOUSEKEEPING else "")]
                    for run in data["other_runs"]]) if data["other_runs"] else ["None."]
    lines += ["", "## Weekly checks", "", "The latest finished run of each. They test `master`, so the commit can "
              "differ from the release.", ""]
    lines += table(["Check", "Date", "Commit", "Result"],
                   [[links.to(run["name"], run["url"]), run["date"],
                     f"`{run['commit'][:12]}`" + (" (this release)" if run["commit"] == data["commit"] else ""),
                     word(run["result"])] for run in data["weekly"]]) if data["weekly"] else ["None."]
    long = {bucket: tests for bucket, tests in without_result(data).items() if len(tests) > 5}
    if long:
        lines += ["", "## End-to-end tests without a result", ""]
        for bucket, tests in long.items():
            lines += [f"`{bucket}`:", "", *(f"- `{test}`" for test in tests), ""]
    return [*lines, "", *links.targets(), ""]


def head_commit(root):
    return subprocess.run(["git", "rev-parse", "HEAD"], cwd=root, check=True,
                          capture_output=True, text=True).stdout.strip()


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--release", help="tag of the release, or any name for a preview")
    parser.add_argument("--from-json", type=Path, help="render this saved evidence, read nothing from GitHub")
    parser.add_argument("--start-ci", metavar="TAG", help="start a full CI run on this tag if none counts, then stop")
    parser.add_argument("--out", type=Path, help="folder for the report")
    parser.add_argument("--root", type=Path, default=ROOT, help="checkout of the released commit")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "GameplanePanel/Gameplane"))
    parser.add_argument("--run-id", type=int, default=0, help="the workflow run this report is made in")
    parser.add_argument("--wait", type=int, default=0, help="minutes to wait for unfinished CI runs of the commit")
    args = parser.parse_args(argv)
    if args.start_ci:
        found = start_full_ci(args.repo, head_commit(args.root), args.start_ci)
        print(f"full CI run: {found}" if found else f"started a full CI run on {args.start_ci}")
        return
    if not args.out:
        parser.error("give --out")
    if args.from_json:
        data = json.loads(args.from_json.read_text(encoding="utf-8"))
    elif args.release:
        data = collect(args.root, args.repo, args.release, head_commit(args.root), args.run_id, args.wait)
    else:
        parser.error("give --release or --from-json")
    args.out.mkdir(parents=True, exist_ok=True)
    for name, text in (("qualification-report.json", json.dumps(data, indent=1, ensure_ascii=False) + "\n"),
                       ("qualification-report.md", "\n".join(report(data))),
                       ("summary.md", "\n".join(summary(data)))):
        (args.out / name).write_text(text, encoding="utf-8")


if __name__ == "__main__":
    main()
