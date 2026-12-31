#!/usr/bin/env python3
"""Which features of FEATURES.md the tests prove, and what a run said about each.

  feature_report.py verify
      Check test/e2e/features.json: every feature that is not planned has tests,
      and every test it names exists and runs in CI.
  feature_report.py run <run id> [--repo owner/name] [--full]
      Report each feature from the job logs of a CI run. With --full, fail when
      a feature has no result.
  feature_report.py logs <folder> [--full]
      The same from the logs that `make test-all` keeps: go-*.log is the output
      of `go test -v`, web-*.log of Playwright and job-*.log of another check,
      whose last line is "result: passed" or "result: failed".
"""

import argparse
import json
import os
import re
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from release_report import ANSI, STAMP, gh, gh_list, outcome

ROOT = Path(__file__).resolve().parent.parent
CATALOG = "FEATURES.md"
REGISTRY = "test/e2e/features.json"
SPECS = "web/e2e/specs"
WORKFLOW = ".github/workflows/ci.yaml"
KINDS = ("go", "web", "jobs")
# Buckets that no CI job runs; test/e2e/buckets.sh says why.
NOT_IN_CI = {"bot-heavy"}
RESULT = re.compile(r"^\s*--- (PASS|FAIL|SKIP): (\S+) \(")
TOTALS = re.compile(r"^\s+\d+ (passed|failed|flaky|skipped|did not run|interrupted)\b")
SPEC = re.compile(r"› (?:e2e/)?(?:specs/)?(?:live/)?(\S+?\.spec\.ts):\d+")
E2E_JOBS = re.compile(r"^e2e (?!bucket coverage)")
WORST = ["failed", "passed", "skipped"]
WORDS = {"passed": "passed", "failed": "**failed**", "partly": "partly run", "skipped": "skipped",
         "none": "not run"}


# --- The list --------------------------------------------------------------------

def catalog(text):
    """Return {feature: maturity} from the capability tables of FEATURES.md."""
    rows, table = {}, False
    for line in text.splitlines():
        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if not line.startswith("|"):
            table = False
        elif cells[:2] == ["Capability", "Maturity"]:
            table = True
        elif table and not set(cells[0]) <= set("-: "):
            rows[cells[0]] = cells[1]
    return rows


def load(root):
    return json.loads((root / REGISTRY).read_text(encoding="utf-8"))


def ci_tests(root):
    """Return the Go e2e tests that a CI bucket runs, and those that none does."""
    def buckets(*args):
        done = subprocess.run(["bash", "test/e2e/buckets.sh", *args], cwd=root, check=True,
                              capture_output=True, text=True)
        return done.stdout.split()

    inside, outside = set(), set()
    for name in buckets("buckets"):
        (outside if name in NOT_IN_CI else inside).update(buckets("list", name))
    return inside, outside


def spec_files(root):
    """Return the Playwright files that run on a real cluster, as features.json names them."""
    base = root / SPECS
    return {str(path.relative_to(base / folder if folder == "live" else base))
            for folder in ("live", "features") for path in (base / folder).glob("*.spec.ts")}


def problems(features, registry, inside, outside, specs, workflow):
    """Return what is wrong with features.json, one line each."""
    found = []
    wanted = {name for name, maturity in features.items() if maturity != "planned"}
    found += [f"{REGISTRY}: no entry for the feature \"{name}\"" for name in sorted(wanted - set(registry))]
    found += [f"{REGISTRY}: \"{name}\" is not a feature of {CATALOG}, or is only planned"
              for name in sorted(set(registry) - wanted)]
    for name, entry in registry.items():
        unknown = set(entry) - {*KINDS, "open"}
        if unknown:
            found.append(f"\"{name}\": unknown keys {', '.join(sorted(unknown))}")
        for test in entry.get("go", []):
            top = test.split("/")[0]
            if top in outside:
                found.append(f"\"{name}\": {top} is in a bucket that CI never runs")
            elif top not in inside:
                found.append(f"\"{name}\": no e2e bucket has the test {top}")
        found += [f"\"{name}\": no live Playwright file {spec}" for spec in entry.get("web", [])
                  if spec not in specs]
        found += [f"\"{name}\": no job named {job} in {WORKFLOW}" for job in entry.get("jobs", [])
                  if f"name: {job}" not in workflow]
        if not any(entry.get(kind) for kind in KINDS) and not entry.get("open"):
            found.append(f"\"{name}\": no test, and no reason under \"open\"")
    return found


# --- Results ---------------------------------------------------------------------

def worse(old, new):
    return new if old is None else min(old, new, key=WORST.index)


def lines_of(text):
    for raw in text.splitlines():
        stamped = STAMP.match(raw)
        yield ANSI.sub("", raw[stamped.end():] if stamped else raw).rstrip()


def go_results(text):
    """Return {test or subtest: passed, failed or skipped} from `go test -v` output."""
    words = {"PASS": "passed", "FAIL": "failed", "SKIP": "skipped"}
    results = {}
    for line in lines_of(text):
        if found := RESULT.match(line):
            results[found[2]] = worse(results.get(found[2]), words[found[1]])
    return results


def web_results(text, specs):
    """Return {spec file: passed or failed} from Playwright output.

    The closing summary lists the tests under each total, so a file is failed
    when it stands under "failed", "interrupted" or "did not run". Output with
    no summary is a run that never finished: it says nothing.
    """
    section, bad, finished = "", set(), False
    listed = []
    for line in lines_of(text):
        if found := TOTALS.match(line):
            section, finished = found[1], True
        elif found := SPEC.search(line):
            listed.append((section, found[1]))
        elif section and not line.strip():
            section = ""
    if not finished:
        return {}
    bad = {spec for part, spec in listed if part in ("failed", "interrupted", "did not run")}
    return {spec: "failed" if spec in bad else "passed" for spec in specs}


def merge(into, results):
    for name, result in results.items():
        into[name] = worse(into.get(name), result)


def read_run(repo, run_id, specs):
    """Return {"go": results, "web": results, "jobs": results} of a CI run."""
    results = {kind: {} for kind in KINDS}
    jobs = gh_list(f"repos/{repo}/actions/runs/{run_id}/jobs", "jobs")

    def log(job):
        if not E2E_JOBS.match(job["name"]) or outcome(job) in ("skipped", "in_progress", "queued"):
            return ""
        try:
            return gh(f"repos/{repo}/actions/jobs/{job['id']}/logs")
        except RuntimeError as error:
            print(f"::warning::no log for {job['name']}: {error}", file=sys.stderr)
            return ""

    with ThreadPoolExecutor(8) as pool:
        logs = list(pool.map(log, jobs))
    for job, text in zip(jobs, logs):
        ended = outcome(job)
        if ended != "skipped":
            merge(results["jobs"], {job["name"]: "passed" if ended == "success" else "failed"})
        merge(results["go"], go_results(text))
        if job["name"].startswith("e2e web live"):
            merge(results["web"], web_results(text, specs))
    return results


def read_logs(folder, specs):
    results = {kind: {} for kind in KINDS}
    for path in sorted(Path(folder).glob("*.log")):
        text = path.read_text(encoding="utf-8", errors="replace")
        kind, _, name = path.stem.partition("-")
        if kind == "go":
            merge(results["go"], go_results(text))
        elif kind == "web":
            merge(results["web"], web_results(text, specs))
        elif kind == "job":
            ended = re.findall(r"^result: (passed|failed)$", text, re.MULTILINE)
            merge(results["jobs"], {name.replace("_", " "): ended[-1] if ended else "failed"})
    return results


def result_of(kind, name, results):
    """Return the result of one check of a feature, or None when it did not run."""
    if kind != "jobs":
        return results[kind].get(name)
    # A matrix job reports as "<name> / amd64 (kind)" and so on.
    found = None
    for job, result in results["jobs"].items():
        if job == name or job.startswith(name + " /"):
            found = worse(found, result)
    return found


def judge(entry, results):
    """Return (state, checks): state is a key of WORDS, checks maps each test to its result."""
    checks = {name: result_of(kind, name, results) for kind in KINDS for name in entry.get(kind, [])}
    seen = set(checks.values())
    if "failed" in seen:
        return "failed", checks
    if seen == {"passed"}:
        return "passed", checks
    if "passed" in seen:
        return "partly", checks
    return ("skipped" if "skipped" in seen else "none"), checks


def cell(text):
    return text.replace("|", "\\|").replace("\n", " ")


def report(registry, results):
    """Return (markdown, states)."""
    states = {name: judge(entry, results) for name, entry in registry.items()}
    totals = {word: sum(1 for state, _ in states.values() if state == word) for word in WORDS}
    lines = ["## Feature report", "",
             f"{len(registry)} features: " + ", ".join(
                 f"{number} {WORDS[word].strip('*')}" for word, number in totals.items() if number) + ".", ""]
    rows = []
    for name, (state, checks) in states.items():
        if state == "passed":
            continue
        rest = [f"{test} ({result or 'not run'})" for test, result in checks.items() if result != "passed"]
        rows.append((list(WORDS).index(state), f"| {cell(name)} | {WORDS[state]} | "
                     f"{cell(', '.join(rest[:4]))}{' and more' if len(rest) > 4 else ''} |"))
    if rows:
        lines += ["| Feature | Result | Tests that did not pass |", "|---|---|---|",
                  *(row for _, row in sorted(rows, key=lambda row: row[0] != 1)), ""]
    passed = [name for name, (state, _) in states.items() if state == "passed"]
    if passed:
        lines += [f"<details><summary>{len(passed)} features passed</summary>", "",
                  *(f"- {cell(name)}" for name in passed), "", "</details>", ""]
    gaps = [(name, gap) for name, entry in registry.items() for gap in entry.get("open", [])]
    if gaps:
        lines += [f"<details><summary>{len(gaps)} claims no test here can prove</summary>", "",
                  "| Feature | Claim and reason |", "|---|---|",
                  *(f"| {cell(name)} | {cell(gap)} |" for name, gap in gaps), "", "</details>", ""]
    return "\n".join(lines) + "\n", {name: state for name, (state, _) in states.items()}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("mode", choices=("verify", "run", "logs"))
    parser.add_argument("source", nargs="?", default="")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "GameplanePanel/Gameplane"))
    parser.add_argument("--full", action="store_true")
    args = parser.parse_args(argv)
    registry = load(ROOT)
    if args.mode == "verify":
        found = problems(catalog((ROOT / CATALOG).read_text(encoding="utf-8")), registry, *ci_tests(ROOT),
                         spec_files(ROOT), (ROOT / WORKFLOW).read_text(encoding="utf-8"))
        for line in found:
            print(f"::error::{line}")
        if found:
            return 1
        print(f"feature tests OK: {len(registry)} features")
        return 0
    if not args.source:
        parser.error(f"{args.mode} needs a run id or a folder")
    specs = spec_files(ROOT)
    results = read_run(args.repo, args.source, specs) if args.mode == "run" else read_logs(args.source, specs)
    text, states = report(registry, results)
    print(text)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
            summary.write(text)
    # A failed test already fails its own job. What only this report can see is
    # a feature that a full run never tried.
    untried = [name for name, state in states.items() if state in ("none", "skipped") and
               any(registry[name].get(kind) for kind in KINDS)]
    if args.full and untried:
        for name in untried:
            print(f"::error::no test of \"{name}\" ran in this full run")
        return 1
    return 1 if args.mode == "logs" and "failed" in states.values() else 0


if __name__ == "__main__":
    sys.exit(main())
