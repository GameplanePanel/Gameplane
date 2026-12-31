"""Behavioral coverage for the release qualification report (run in CI)."""

import copy
import json
import re
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import release_report
from release_report import (collect, main, not_tested, parse_log, pick_ci_run, previous_release, report,
                            suite_tests, summary, test_results as go_results, upgrades)


STAMP = "2026-12-22T16:21:18.2552826Z "
SHA = "93cd56bac7101706fc724e2d0bf69d380c846127"
LOG = f"""\ufeff{STAMP}Current runner version: '2.338.2'
{STAMP}Helm tool version 'v4.3.3' has been cached at /opt/helm
{STAMP}kind v0.33.0 go1.26.7 linux/amd64
{STAMP}  GAMEPLANE_E2E_CNI: cilium
{STAMP} • Ensuring node image (kindest/node:v1.37.0) 🖼️  ...
{STAMP} \x1b[32m✓\x1b[0m Ensuring node image (kindest/node:v1.37.0) 🖼️
{STAMP}installing PUBLISHED chart oci://ghcr.io/example/charts/gameplane@sha256:abc, version 0.5.0
{STAMP}=== CONT  TestDNS_Hetzner
{STAMP}    dns_test.go:66: hetzner: set TOKEN to run
{STAMP}=== CONT  TestUpgrade_One
{STAMP}    upgrade_test.go:9: upgrading
{STAMP}--- SKIP: TestDNS_Hetzner (0.00s)
{STAMP}--- PASS: TestUpgrade_One (2.00s)
{STAMP}    --- PASS: TestUpgrade_One/ArgoCD (1.00s)
{STAMP}    --- SKIP: TestUpgrade_One/arm (0.00s)
{STAMP}--- FAIL: TestBroken (2.00s)
{STAMP}--- PASS: TestBroken (2.00s)
{STAMP}✓ ghcr.io/example/api@sha256:abc (linux/amd64)
{STAMP}✗ ghcr.io/example/api@sha256:abc (linux/arm64)
{STAMP}✓ 2 scan(s) clean
{STAMP}  84 skipped
{STAMP}  61 passed (5.3m)
{STAMP}##[notice]  84 skipped
  61 passed (5.3m)
"""


def job(name, result="success", facts=None, **steps):
    entry = {"name": name, "result": result, "url": f"https://ci.example/{name.replace(' ', '-')}",
             "minutes": 3, "steps": {}}
    if facts is not None:
        entry["facts"] = facts
    entry["steps"].update(steps)
    return entry


def evidence():
    """A release whose every check passed."""
    image = job("build & push images (api)", facts={"scans": [
        {"image": "ghcr.io/example/api@sha256:abc", "platform": "linux/amd64", "clean": True}]})
    image["steps"] = {"scan pushed image": "success", "verify signature & check published key": "success"}
    run = {"event": "push", "result": "success", "attempt": 1, "url": "https://ci.example/run",
           "date": "2026-12-22", "commit": SHA}
    return {
        "schema": 1, "repository": "example/gameplane", "release": "v1.2.0", "commit": SHA,
        "generated": "2026-12-22 16:00 UTC", "previous_release": "v1.1.0", "kubernetes_minimum": "1.30",
        "ci": {**run, "name": "ci", "jobs": [
            job("e2e operator / amd64 (kind)", facts={"kubernetes": ["1.30.4"], "tests": {"TestA": "PASS"}}),
            job("e2e upgrade / arm64 (kind)", facts={"kubernetes": ["1.30.4"], "upgrade_from": ["1.1.0"],
                                                     "tests": {"TestUpgrade_One": "PASS"}})]},
        "release_run": {**run, "name": "release", "jobs": [
            image, job("consumer / verify published chart and images", facts={})]},
        "other_runs": [], "weekly": [{**run, "name": "race"}], "manual": [],
        "suite": {"TestA": "operator", "TestUpgrade_One": "upgrade"},
    }


class ParseLogTest(unittest.TestCase):
    def test_reads_versions_results_and_scans(self):
        facts = parse_log(LOG)
        self.assertEqual(facts["kubernetes"], ["1.37.0"])
        self.assertEqual(facts["helm"], ["4.3.3"])
        self.assertEqual(facts["kind"], ["0.33.0"])
        self.assertEqual(facts["network"], ["cilium"])
        self.assertEqual(facts["upgrade_from"], ["0.5.0"])
        self.assertEqual([scan["clean"] for scan in facts["scans"]], [True, False])

    def test_a_failure_outlives_a_later_pass_and_subtests_are_not_counted(self):
        self.assertEqual(parse_log(LOG)["tests"],
                         {"TestDNS_Hetzner": "SKIP", "TestUpgrade_One": "PASS", "TestBroken": "FAIL"})

    def test_skips_keep_their_own_reason(self):
        self.assertEqual(parse_log(LOG)["skipped"],
                         {"TestDNS_Hetzner": "hetzner: set TOKEN to run", "TestUpgrade_One/arm": ""})

    def test_browser_totals_are_not_counted_twice(self):
        self.assertEqual(parse_log(LOG)["browser"], {"skipped": 84, "passed": 61})

    def test_an_unrelated_log_states_nothing(self):
        self.assertEqual(parse_log(f"{STAMP}hello\n"), {})


class NotTestedTest(unittest.TestCase):
    def gaps(self, change=lambda data: None):
        data = copy.deepcopy(evidence())
        change(data)
        return "\n".join(not_tested(data))

    def test_a_complete_release_lists_only_the_kind_limit(self):
        self.assertEqual(len(not_tested(evidence())), 1)
        self.assertIn("Any other kind of cluster", self.gaps())

    def test_missing_runs_are_gaps(self):
        gaps = self.gaps(lambda data: data.update(ci=None, release_run=None))
        self.assertIn("The CI suite", gaps)
        self.assertIn("The published artifacts", gaps)
        self.assertIn("The upgrade from v1.1.0", gaps)
        self.assertIn("`TestA`", gaps)

    def test_a_pull_request_run_is_not_the_full_suite(self):
        self.assertIn("The full CI suite", self.gaps(lambda data: data["ci"].update(event="pull_request")))

    def test_unfinished_and_cancelled_jobs_are_gaps(self):
        def change(data):
            data["ci"]["jobs"] += [job("lint (api)", "in_progress"), job("lint (web)", "cancelled")]
        gaps = self.gaps(change)
        self.assertIn("lint (api)](https://ci.example/lint-(api))**: **not finished**", gaps)
        self.assertIn("**cancelled**", gaps)

    def test_an_unreadable_log_is_a_gap_and_never_a_pass(self):
        def change(data):
            data["ci"]["jobs"][1]["facts"] = None
        gaps = self.gaps(change)
        self.assertIn("could not be read", gaps)
        self.assertIn("The upgrade from v1.1.0", gaps)
        self.assertIn("`TestUpgrade_One`", gaps)

    def test_untested_minimum_kubernetes_is_a_gap(self):
        self.assertIn("**Kubernetes 1.3**", self.gaps(lambda data: data.update(kubernetes_minimum="1.3")))

    def test_skipped_tests_and_manual_checks_are_gaps(self):
        def change(data):
            data["ci"]["jobs"][0]["facts"]["skipped"] = {"TestA/x": "no account"}
            data["manual"] = [{"name": "Drill", "doc": "docs/drill.md"}, {"name": "Bench", "doc": None}]
        gaps = self.gaps(change)
        self.assertIn("**`TestA/x`** was skipped: no account.", gaps)
        self.assertIn(f"blob/{SHA}/docs/drill.md", gaps)
        self.assertIn("**Bench.** A person runs it, CI does not.", gaps)


class ResultsTest(unittest.TestCase):
    def test_one_failing_architecture_fails_the_test(self):
        results, _ = go_results([job("a", facts={"tests": {"TestA": "PASS", "TestB": "SKIP"}}),
                                 job("b", facts={"tests": {"TestA": "FAIL", "TestB": "PASS"}}), job("c")],
                                {"TestA": "operator", "TestB": "operator"})
        self.assertEqual(results, {"TestA": "FAIL", "TestB": "PASS"})

    def test_unit_tests_are_not_end_to_end_results(self):
        results, reasons = go_results([job("go (api / amd64)", "failure", facts={
            "tests": {"TestUnit": "FAIL"}, "skipped": {"TestUnit/x": "why"}})], {"TestA": "operator"})
        self.assertEqual((results, reasons), ({}, {}))

    def test_an_upgrade_job_without_a_test_result_did_not_pass(self):
        data = evidence()
        data["ci"]["jobs"][1]["facts"]["tests"] = {}
        self.assertEqual([row[3] for row in upgrades(data)], ["**no result**"])

    def test_previous_release_ignores_newer_versions_and_pre_releases(self):
        tags = ["v0.10.0", "v0.9.0", "v0.10.1", "v0.11.0-beta.1", "v0.11.0"]
        self.assertEqual(previous_release(tags, "v0.10.1"), "v0.10.0")
        self.assertEqual(previous_release(tags, "v0.11.0-beta.2"), "v0.10.1")
        self.assertIsNone(previous_release(tags, "v0.9.0"))
        self.assertEqual(previous_release(tags, "preview"), "v0.11.0")


class PickCIRunTest(unittest.TestCase):
    def pick(self, *runs, skipped=()):
        jobs = {number: [job("detect changes", "skipped" if number in skipped else "success")]
                for number, _ in runs}
        listed = [{"id": number, "event": event, "path": release_report.CI} for number, event in runs]
        with patch.object(release_report, "read_jobs", lambda repo, run_id: jobs[run_id]):
            run, _ = pick_ci_run("example/gameplane", listed)
        return run and run["id"]

    def test_newest_full_run_wins_over_a_newer_pull_request_run(self):
        self.assertEqual(self.pick((1, "push"), (2, "workflow_dispatch"), (3, "pull_request")), 2)

    def test_a_run_that_only_qualified_a_release_is_no_suite_run(self):
        self.assertEqual(self.pick((1, "push"), (2, "workflow_dispatch"), skipped={2}), 1)

    def test_pull_request_run_is_the_last_resort(self):
        self.assertEqual(self.pick((3, "pull_request")), 3)
        self.assertIsNone(self.pick())


class CollectTest(unittest.TestCase):
    """One pass over a fake GitHub: what is read, and what is left out."""

    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        files = {
            "charts/gameplane/Chart.yaml": 'kubeVersion: ">=1.30.0-0"\n',
            ".github/workflows/ci.yaml": "run: make dr-drill\n",
            "docs/scalability.md": "x\n",
            "test/e2e/a_test.go": "func TestMain(m *testing.M) {}\nfunc TestA(t *testing.T) {}\n"
                                  "func TestLoose(t *testing.T) {}\n",
            "test/e2e/buckets.sh": 'if [ "$1" = buckets ]; then echo operator; else echo TestA; fi\n',
        }
        for name, text in files.items():
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text, encoding="utf-8")

    def fake(self, path, attempts=5):
        def run(number, workflow, **extra):
            return {"id": number, "name": workflow, "path": f".github/workflows/{workflow}.yaml", "event": "push",
                    "status": "completed", "conclusion": "success", "run_attempt": 1, "head_sha": SHA,
                    "html_url": "https://ci.example", "created_at": "2026-12-22T16:00:00Z", **extra}

        def listed(number, name, status="completed", conclusion="success"):
            return {"id": number, "name": name, "status": status, "conclusion": conclusion, "steps": [],
                    "html_url": "https://ci.example", "started_at": "2026-12-22T16:00:00Z",
                    "completed_at": "2026-12-22T16:05:00Z"}
        if "head_sha=" in path:
            return json.dumps({"workflow_runs": [
                run(1, "ci"), run(2, "release", status="in_progress", conclusion=None), run(3, "portable-paths")]})
        if "/workflows/" in path:
            return json.dumps({"workflow_runs": [run(9, "race-weekly")]})
        if "/runs/1/jobs" in path:
            return json.dumps({"jobs": [listed(11, "e2e dns / amd64 (kind)"), listed(12, "e2e sftp / amd64 (kind)")]})
        if "/runs/2/jobs" in path:
            return json.dumps({"jobs": [listed(21, "package Helm chart"),
                                        listed(22, "report / qualification report", "in_progress", None)]})
        if "/jobs/11/logs" in path:
            return LOG
        if "/jobs/12/logs" in path:
            raise RuntimeError("gone")
        if "/releases" in path:
            return json.dumps([{"tag_name": "v1.1.0", "prerelease": False, "draft": False},
                               {"tag_name": "v1.1.9", "prerelease": True, "draft": False}])
        raise AssertionError(path)

    def test_collects_and_renders(self):
        with patch.object(release_report, "gh", self.fake):
            data = collect(self.root, "example/gameplane", "v1.2.0", SHA, 2, 0)
        self.assertEqual([entry["name"] for entry in data["release_run"]["jobs"]], ["package Helm chart"])
        self.assertEqual([entry["facts"] is None for entry in data["ci"]["jobs"]], [False, True])
        self.assertEqual(data["ci"]["jobs"][0]["minutes"], 5)
        self.assertEqual(data["previous_release"], "v1.1.0")
        self.assertEqual(data["kubernetes_minimum"], "1.30")
        self.assertEqual(data["suite"], {"TestA": "operator", "TestLoose": "no bucket"})
        self.assertEqual([run["name"] for run in data["other_runs"]], ["portable-paths"])
        # The drill runs in this fake CI, so only the benchmark is left to a person.
        self.assertEqual(data["manual"], [{"name": "Panel scalability benchmark", "doc": "docs/scalability.md"}])

    def test_stability_workflow_does_not_hide_the_benchmark(self):
        workflow = self.root / ".github/workflows/stability.yaml"
        workflow.write_text("steps:\n  - run: ./test/e2e/cmd/scale-bench/run.sh up\n"
                            "  - run: ./test/e2e/cmd/scale-bench/run.sh run --label x --soak 4h\n", encoding="utf-8")
        with patch.object(release_report, "gh", self.fake):
            data = collect(self.root, "example/gameplane", "v1.2.0", SHA, 2, 0)
        self.assertEqual(data["manual"], [{"name": "Panel scalability benchmark", "doc": "docs/scalability.md"}])
        self.assertEqual(data["on_demand"], [{"name": "Long-running stability test", "doc": None, "run": None}])
        workflow.write_text("steps:\n  - run: ./test/e2e/cmd/scale-bench/run.sh run --label x\n", encoding="utf-8")
        with patch.object(release_report, "gh", self.fake):
            self.assertEqual(collect(self.root, "example/gameplane", "v1.2.0", SHA, 2, 0)["manual"], [])

    def test_benchmark_workflow_moves_the_benchmark_to_the_on_demand_checks(self):
        workflow = self.root / ".github/workflows/scalability.yaml"
        workflow.write_text("steps:\n  - run: ./test/e2e/cmd/scale-bench/run.sh run --label x --steps 10\n",
                            encoding="utf-8")
        with patch.object(release_report, "gh", self.fake):
            data = collect(self.root, "example/gameplane", "v1.2.0", SHA, 2, 0)
        self.assertEqual(data["manual"], [])
        self.assertIn({"name": "Panel scalability benchmark (up to 100 servers)", "doc": "docs/scalability.md",
                       "run": None}, data["on_demand"])

    def test_stability_is_listed_without_its_workflow(self):
        with patch.object(release_report, "gh", self.fake):
            data = collect(self.root, "example/gameplane", "v1.2.0", SHA, 2, 0)
        self.assertEqual([check["name"] for check in data["on_demand"]], ["Long-running stability test"])

    def test_stability_counts_only_with_a_run_on_the_commit(self):
        ran = {"id": 4, "name": "stability", "path": ".github/workflows/stability.yaml", "event": "workflow_dispatch",
               "status": "completed", "conclusion": "success", "run_attempt": 1, "head_sha": SHA,
               "html_url": "https://ci.example/stability", "created_at": "2026-12-22T16:00:00Z"}
        other = {**ran, "id": 5, "status": "in_progress", "conclusion": None}
        check = release_report.on_demand(self.root, [ran, other], "stability.yaml", "Stability", "docs/none.md")
        self.assertEqual(check["run"]["url"], "https://ci.example/stability")
        self.assertIsNone(release_report.on_demand(self.root, [other], "stability.yaml", "Stability", "x.md")["run"])
        data = evidence()
        data["on_demand"] = [{"name": "Stability", "doc": "docs/stability.md", "run": None}]
        self.assertIn("**Stability.** Not run on this commit.", "\n".join(not_tested(data)))
        self.assertIn("| Stability | **not run** |", "\n".join(report(data)))
        data["on_demand"][0]["run"] = check["run"]
        self.assertNotIn("Stability", "\n".join(not_tested(data)))
        self.assertIn("| Stability | passed ([run](https://ci.example/stability)) |", "\n".join(report(data)))
        data["on_demand"][0]["run"] = {**check["run"], "result": "failure"}
        self.assertIn("**Stability**: [", "\n".join(not_tested(data)))

    def test_from_json_renders_the_same_report(self):
        data, out = evidence(), self.root / "out"
        saved = self.root / "saved.json"
        saved.write_text(json.dumps(data), encoding="utf-8")
        main(["--from-json", str(saved), "--out", str(out)])
        self.assertEqual((out / "qualification-report.md").read_text(encoding="utf-8"), "\n".join(report(data)))
        self.assertEqual((out / "summary.md").read_text(encoding="utf-8"), "\n".join(summary(data)))
        self.assertEqual(json.loads((out / "qualification-report.json").read_text(encoding="utf-8")), data)


class RenderTest(unittest.TestCase):
    def test_report_names_the_evidence(self):
        text = "\n".join(report(evidence()))
        for part in ("# Gameplane v1.2.0 qualification report", "1 of 1 passed the vulnerability scan",
                     "from v1.1.0 (arm64)", "`sha256:abc`", "linux/amd64", "(this release)"):
            self.assertIn(part, text)

    def test_report_without_any_run_claims_nothing(self):
        data = {**evidence(), "ci": None, "release_run": None, "weekly": []}
        text = "\n".join(report(data))
        self.assertIn("**no run found**", text)
        self.assertIn("**not checked**", text)
        self.assertNotIn("| passed", text)

    def test_summary_links_the_full_report(self):
        self.assertIn("releases/download/v1.2.0/qualification-report.md", "\n".join(summary(evidence())))


class FullCITest(unittest.TestCase):
    """The report describes a full run, also when only another commit with the same files has one."""

    def run_of(self, number, event="push", sha=SHA, tree="tree-a", path=release_report.CI, conclusion="success"):
        return {"id": number, "name": "ci", "event": event, "path": path, "head_sha": sha, "conclusion": conclusion,
                "status": "completed", "head_commit": {"tree_id": tree}, "html_url": f"https://ci.example/{number}"}

    def fake(self, own, others, jobs=()):
        def gh(path, attempts=5):
            if "head_sha=" in path:
                return json.dumps({"workflow_runs": own})
            if "/workflows/ci.yaml/runs" in path:
                return json.dumps({"workflow_runs": [run for run in others if f"event={run['event']}&" in path]})
            if "/jobs" in path:
                return json.dumps({"jobs": [{"name": name, "status": "completed", "conclusion": result}
                                            for name, result in dict(jobs).items()]})
            raise AssertionError(path)
        return patch.object(release_report, "gh", gh)

    def test_a_run_of_another_commit_counts_only_with_the_same_files(self):
        own = [self.run_of(1, "pull_request")]
        others = [self.run_of(2, sha="merge"), self.run_of(3, sha="other", tree="tree-b")]
        with self.fake(own, others):
            self.assertEqual([run["id"] for run in release_report.runs_at("example/gameplane", SHA)], [1, 2])

    def start(self, own, others=(), jobs=()):
        with self.fake(own, others, jobs), patch.object(release_report.subprocess, "run") as called:
            found = release_report.start_full_ci("example/gameplane", SHA, "v1.2.0")
        return found, called

    def test_a_partial_or_cancelled_run_starts_a_full_one(self):
        for own in ([self.run_of(1, "pull_request")], [self.run_of(1, conclusion="cancelled")]):
            found, called = self.start(own)
            self.assertIsNone(found)
            self.assertIn("ref=v1.2.0", called.call_args.args[0])

    def test_a_run_of_chosen_suites_starts_a_full_one(self):
        found, called = self.start([self.run_of(1, "workflow_dispatch")], jobs={"web": "skipped"})
        self.assertIsNone(found)
        called.assert_called_once()

    def test_an_existing_full_run_is_not_repeated_even_when_it_failed(self):
        found, called = self.start([self.run_of(1, "pull_request")], [self.run_of(2, sha="m", conclusion="failure")],
                                   {"web": "success"})
        self.assertEqual(found, "https://ci.example/2")
        called.assert_not_called()

    def test_a_cancelled_run_gives_way_to_an_older_one(self):
        runs = [self.run_of(1), self.run_of(2, conclusion="cancelled")]
        with patch.object(release_report, "read_jobs", lambda repo, run_id: []):
            self.assertEqual(pick_ci_run("example/gameplane", runs)[0]["id"], 1)

    def test_other_workflows_are_not_waited_for_as_long_as_ci(self):
        stability = {**self.run_of(5, path=".github/workflows/stability.yaml"), "status": "in_progress"}
        minutes = iter([0, 0, release_report.WAIT_OTHERS * 60 + 1])
        with patch.object(release_report, "runs_at", lambda repo, sha: [stability]), \
                patch.object(release_report.time, "monotonic", lambda: next(minutes)), \
                patch.object(release_report.time, "sleep") as slept:
            self.assertEqual(release_report.wait_for_runs("example/gameplane", SHA, 0, 240), [stability])
        slept.assert_called_once()


class LayoutTest(unittest.TestCase):
    def text(self, change=lambda data: None):
        data = evidence()
        change(data)
        return "\n".join(report(data))

    def test_opens_with_the_verdict(self):
        self.assertIn("**Every check that ran has passed.** The whole CI suite ran", self.text())
        text = self.text(lambda data: data["ci"]["jobs"].append(job("lint (api)", "failure")))
        self.assertIn("**1 check did not pass.**", text)
        self.assertIn("**Only a part of the CI suite ran**",
                      self.text(lambda data: data["ci"].update(event="pull_request")))

    def test_names_the_commit_ci_ran_on_when_it_is_another_one(self):
        self.assertNotIn("exactly the same files", self.text())
        self.assertIn("exactly the same files", self.text(lambda data: data["ci"].update(commit="f" * 40)))

    def test_a_partial_run_names_the_jobs_it_left_out(self):
        def change(data):
            data["ci"]["event"] = "pull_request"
            data["ci"]["jobs"].append(job("helm lint", "skipped"))
        self.assertIn("It left out: helm lint.", self.text(change))

    def test_failed_weekly_and_other_runs_did_not_pass(self):
        def change(data):
            run = {**data["weekly"][0], "result": "failure"}
            data["weekly"] = [{**run, "commit": "e" * 40}]
            data["other_runs"] = [{**run, "name": "portable paths"}, {**run, "name": "screenshot refresh"}]
        part = self.text(change).split("## Did not pass")[1].split("## Not tested")[0]
        self.assertIn("commit `eeeeeeeeeeee` of `master`", part)
        self.assertIn("portable paths", part)
        self.assertNotIn("screenshot refresh", part)

    def test_architectures_share_a_row_and_every_link_has_a_target(self):
        def change(data):
            data["ci"]["jobs"] += [job(f"go (api / {arch})", facts={"coverage": ["87.1"], "coverage_minimum": ["80"]})
                                   for arch in ("amd64", "arm64")]
        text = self.text(change)
        self.assertRegex(text, r"\| Go \(api\) \| \[passed\]\[\d+\], 3 min \| \[passed\]\[\d+\], 3 min "
                               r"\| 87\.1% covered \(minimum 80%\) \|")
        used, targets = set(re.findall(r"\]\[(\d+)\]", text)), set(re.findall(r"^\[(\d+)\]: ", text, re.M))
        self.assertEqual(used, targets)

    def test_every_job_is_in_a_table(self):
        names = ["helm lint", "vuln (go)", "lint (api)", "e2e game bot / TestX (kind)", "something new"]
        text = self.text(lambda data: data["ci"]["jobs"].extend(job(name) for name in names))
        for name in ("helm lint", "vuln (go)", "lint (api)", "TestX", "something new"):
            self.assertIn(f"\n| {name} | [passed]", text)

    def test_a_long_list_of_tests_moves_to_the_end(self):
        def change(data):
            data["suite"].update({f"TestBig{number}": "bot-heavy" for number in range(6)})
        gaps, _, end = self.text(change).partition("## Upgrades")
        self.assertIn("**6 end-to-end tests in `bot-heavy`** (all 6)", gaps)
        self.assertNotIn("TestBig3", gaps)
        self.assertIn("- `TestBig3`", end)

    def test_coverage_and_unit_test_counts_are_read(self):
        facts = parse_log(f"{STAMP}Total coverage threshold (80%) satisfied:\tPASS\n"
                          f"{STAMP}Total test coverage: 87.1% (37302/42821)\n")
        self.assertEqual((facts["coverage"], facts["coverage_minimum"]), (["87.1"], ["80"]))
        facts = parse_log(f"{STAMP}\x1b[2m      Tests \x1b[22m \x1b[1m\x1b[32m5188 passed\x1b[39m (5188)\n"
                          f"{STAMP}All files          |   93.76 |    90.53 |   93.13 |   96.07 |\n")
        self.assertEqual((facts["coverage"], facts["unit_tests"]), (["96.07"], ["5188"]))

    def test_json_results_answer_without_the_evidence(self):
        data = evidence()
        data["ci"]["jobs"].append(job("helm lint", "failure"))
        results = release_report.digest(data)
        self.assertEqual(results["ci_scope"], "full")
        self.assertEqual(results["did_not_pass"], ["helm lint: failed."])
        self.assertEqual(results["end_to_end_tests"]["TestA"],
                         {"result": "passed", "bucket": "operator", "jobs": ["e2e operator / amd64 (kind)"]})
        self.assertEqual(results["images"][0]["signature"], "passed")


class RepositoryTest(unittest.TestCase):
    """The names the report looks for must exist in the workflows it reads."""

    def test_release_workflow_still_has_the_steps_and_jobs(self):
        text = (release_report.ROOT / release_report.RELEASE).read_text(encoding="utf-8")
        for name in ("build & push images", "scan pushed image", "verify signature & check published key",
                     "publish GitHub release"):
            self.assertIn(f"name: {name}\n", text)

    def test_ci_still_has_the_jobs_that_a_full_run_never_skips(self):
        jobs = (release_report.ROOT / release_report.CI).read_text(encoding="utf-8")
        for name in release_report.ALWAYS_RUN:
            self.assertRegex(jobs, rf"(?m)^    name: {name}$|^  {name}:$")

    def test_every_bucket_test_is_known(self):
        suite = suite_tests(release_report.ROOT)
        self.assertEqual(suite["TestUpgrade_FromPreviousRelease"], "upgrade")
        self.assertNotIn("TestMain", suite)


if __name__ == "__main__":
    unittest.main()
