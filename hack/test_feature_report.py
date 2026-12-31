"""Behavioral coverage for the feature report (run in CI)."""

import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import feature_report
from feature_report import catalog, go_results, judge, main, problems, read_logs, read_run, report, web_results

STAMP = "2026-12-29T01:21:18.2552826Z "
FEATURES = """# Features
## Servers
| Capability | Maturity | Default | Description | Docs |
|---|---|---|---|---|
| Start a server | stable | on | Text. | x |
| Clone a server | beta | on | Text. | x |
| Fly a server | planned | n/a | Text. | x |

| Other | Table |
|---|---|
| not | a feature |
"""
GO = f"""{STAMP}=== RUN   TestStart
{STAMP}    --- PASS: TestStart/from_the_API (1.00s)
{STAMP}    --- FAIL: TestStart/from_the_page (1.00s)
{STAMP}--- FAIL: TestStart (2.00s)
{STAMP}--- PASS: TestClone (2.00s)
{STAMP}--- SKIP: TestKey (0.00s)
"""
WEB = """
  1) [chromium] › e2e/specs/features/a.spec.ts:12:3 › the page › works
    Error: no

  1 failed
    [chromium] › e2e/specs/features/a.spec.ts:12:3 › the page › works
  1 flaky
    [chromium] › e2e/specs/live/b.spec.ts:4:3 › the list
  7 passed (3.0m)
"""
SPECS = {"features/a.spec.ts", "b.spec.ts"}


class CatalogTests(unittest.TestCase):
    def test_reads_only_capability_tables(self):
        self.assertEqual(catalog(FEATURES), {"Start a server": "stable", "Clone a server": "beta",
                                             "Fly a server": "planned"})

    def check(self, registry):
        return problems(catalog(FEATURES), registry, {"TestStart", "TestClone"}, {"TestHeavy"}, SPECS,
                        "jobs:\n  a:\n    name: helm lint\n")

    def test_a_complete_list_has_no_problem(self):
        self.assertEqual(self.check({
            "Start a server": {"go": ["TestStart/from_the_API"], "jobs": ["helm lint"]},
            "Clone a server": {"web": ["b.spec.ts"], "open": ["over the sea: needs a boat"]}}), [])

    def test_reports_every_kind_of_gap(self):
        found = "\n".join(self.check({
            "Start a server": {"go": ["TestGone", "TestHeavy"], "web": ["c.spec.ts"], "jobs": ["none"]},
            "Fly a server": {"go": ["TestStart"], "typo": []}}))
        for text in ('no entry for the feature "Clone a server"', '"Fly a server" is not a feature',
                     "no e2e bucket has the test TestGone", "TestHeavy is in a bucket that CI never runs",
                     "no live Playwright file c.spec.ts", "no job named none", "unknown keys typo"):
            self.assertIn(text, found)

    def test_a_feature_without_a_test_needs_a_reason(self):
        found = self.check({"Start a server": {}, "Clone a server": {"open": ["all of it: needs a key"]}})
        self.assertEqual(found, ['"Start a server": no test, and no reason under "open"'])


class ResultTests(unittest.TestCase):
    def test_go_results_keep_subtests_and_the_worst_result(self):
        results = go_results(GO + f"{STAMP}--- FAIL: TestClone (2.00s)\n")
        self.assertEqual(results["TestStart/from_the_API"], "passed")
        self.assertEqual(results["TestStart/from_the_page"], "failed")
        self.assertEqual(results["TestClone"], "failed")
        self.assertEqual(results["TestKey"], "skipped")

    def test_web_results_fail_only_the_files_listed_as_failed(self):
        self.assertEqual(web_results(WEB, SPECS), {"features/a.spec.ts": "failed", "b.spec.ts": "passed"})

    def test_an_unfinished_web_run_says_nothing(self):
        self.assertEqual(web_results("Running 8 tests using 1 worker\n", SPECS), {})

    def test_a_feature_is_only_passed_when_every_test_passed(self):
        results = {"go": go_results(GO), "web": {}, "jobs": {"helm lint": "passed", "e2e upgrade / amd64 (kind)": "failed"}}
        self.assertEqual(judge({"go": ["TestStart/from_the_API"], "jobs": ["helm lint"]}, results)[0], "passed")
        self.assertEqual(judge({"go": ["TestClone", "TestStart"]}, results)[0], "failed")
        self.assertEqual(judge({"go": ["TestClone", "TestOther"]}, results)[0], "partly")
        self.assertEqual(judge({"go": ["TestKey"]}, results)[0], "skipped")
        self.assertEqual(judge({"web": ["b.spec.ts"]}, results)[0], "none")
        self.assertEqual(judge({"jobs": ["e2e upgrade"]}, results)[0], "failed")

    def test_the_report_names_what_did_not_pass_and_what_is_open(self):
        registry = {"Start | stop": {"go": ["TestStart"], "open": ["by phone: needs a phone"]}, "Clone": {"go": ["TestClone"]}}
        text, states = report(registry, {"go": go_results(GO), "web": {}, "jobs": {}})
        self.assertEqual(states, {"Start | stop": "failed", "Clone": "passed"})
        self.assertIn("2 features: 1 passed, 1 failed.", text)
        self.assertIn("| Start \\| stop | **failed** | TestStart (failed) |", text)
        self.assertIn("| Start \\| stop | by phone: needs a phone |", text)
        self.assertIn("- Clone\n", text)


class RunTests(unittest.TestCase):
    def test_reads_the_logs_of_the_e2e_jobs_only(self):
        def job(number, name, conclusion):
            return {"id": number, "name": name, "conclusion": conclusion, "status": "completed"}

        logs = {"repos/o/r/actions/jobs/1/logs": GO, "repos/o/r/actions/jobs/2/logs": WEB}
        jobs = [job(1, "e2e operator / amd64 (kind)", "failure"), job(2, "e2e web live / amd64 (kind)", "failure"),
                job(3, "helm lint", "success"), job(4, "e2e dns / amd64 (kind)", "skipped")]
        with patch.object(feature_report, "gh_list", return_value=jobs), \
                patch.object(feature_report, "gh", side_effect=lambda path: logs[path]):
            results = read_run("o/r", "9", SPECS)
        self.assertEqual(results["go"]["TestClone"], "passed")
        self.assertEqual(results["web"]["features/a.spec.ts"], "failed")
        self.assertEqual(results["jobs"]["helm lint"], "passed")
        self.assertNotIn("e2e dns / amd64 (kind)", results["jobs"])

    def test_a_full_run_fails_when_a_feature_was_never_tried(self):
        registry = {"Start": {"go": ["TestClone"]}, "Fly": {"go": ["TestFly"]}, "Edge": {"open": ["all: no way"]}}
        results = {"go": go_results(GO), "web": {}, "jobs": {}}
        with patch.object(feature_report, "load", return_value=registry), \
                patch.object(feature_report, "read_run", return_value=results), \
                patch.dict("os.environ", {"GITHUB_STEP_SUMMARY": ""}):
            self.assertEqual(main(["run", "9"]), 0)
            self.assertEqual(main(["run", "9", "--full"]), 1)
            del registry["Fly"]
            self.assertEqual(main(["run", "9", "--full"]), 0)

    def test_reads_the_logs_of_the_script(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "go-operator.log").write_text(GO.replace(STAMP, ""), encoding="utf-8")
            Path(folder, "web-live.log").write_text(WEB, encoding="utf-8")
            Path(folder, "job-helm_lint.log").write_text("text\nresult: passed\n", encoding="utf-8")
            Path(folder, "job-e2e_upgrade.log").write_text("it stopped\n", encoding="utf-8")
            results = read_logs(folder, SPECS)
        self.assertEqual(results["go"]["TestStart"], "failed")
        self.assertEqual(results["web"]["b.spec.ts"], "passed")
        self.assertEqual(results["jobs"], {"helm lint": "passed", "e2e upgrade": "failed"})


if __name__ == "__main__":
    unittest.main()
