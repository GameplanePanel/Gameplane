"""Behavioral coverage for the monthly scalability table (run in CI)."""

import copy
import json
import tempfile
import unittest
from pathlib import Path

from scalability_docs import END, ROOT, START, main, render, replace


COMMIT = "93cd56bac7101706fc724e2d0bf69d380c846127"
URL = "https://ci.example/run"
STEP = {
    "n": 100, "failed": False,
    "metrics": {"operator": {"cpuCores": 0.094, "maxRSSBytes": 97 << 20},
                "api": {"cpuCores": 0.08, "maxRSSBytes": 100 << 20},
                "controllers": [{"name": "backup", "busyShare": 9}, {"name": "gameserver", "busyShare": 0.41}]},
    "routes": [{"route": "GET /fleet/servers", "ms": {"p50": 67.2, "p95": 143.9}},
               {"route": "GET /servers/{name}", "ms": {"p50": 5, "p95": 14}}],
    "singleOps": {"createToRunningSeconds": {"p50": 20.9}},
    "restart": {"drained": True, "drainSeconds": 22.01},
}
RESULT = {"date": "2026-12-25T13:00:00Z", "kubernetesVersion": "v1.37.0",
          "nodes": [{"cpu": "4", "memory": "16373148Ki"}], "steps": [STEP]}


class RenderTest(unittest.TestCase):
    def test_shows_the_measurements(self):
        text = render(RESULT, COMMIT, URL)
        self.assertIn("Last run: 2026-12-25, commit `93cd56ba`, Kubernetes v1.37.0, 4 CPUs and 16 GB memory "
                      f"([run]({URL})).", text)
        self.assertIn("| 100 | 0.41 | 0.09 / 97 MiB | 21 s | 22 s |", text)
        self.assertIn("| 100 | 67 / 144 ms | 5 / 14 ms | 0.08 / 100 MiB |", text)

    def test_reads_every_memory_unit(self):
        for memory in ("16777216Ki", "16384Mi", "16Gi"):
            with self.subTest(memory):
                self.assertIn("4 CPUs and 16 GB memory",
                              render({**RESULT, "nodes": [{"cpu": "4", "memory": memory}]}, COMMIT, URL))

    def test_refuses_a_run_that_is_not_clean(self):
        for change in ({"failed": True}, {"errors": ["create: refused"]}, {"restart": {"drained": False}},
                       {"restart": None}, {"routes": []}):
            result = copy.deepcopy(RESULT)
            result["steps"][0].update(change)
            with self.subTest(change), self.assertRaises(ValueError):
                render(result, COMMIT, URL)
        for change in ({"steps": []}, {"errors": ["describe nodes"]}):
            with self.subTest(change), self.assertRaises(ValueError):
                render({**RESULT, **change}, COMMIT, URL)


class PageTest(unittest.TestCase):
    def test_replaces_only_the_marked_part(self):
        self.assertEqual(replace(f"before\n{START}\nold\n{END}\nafter\n", r"new \1"),
                         f"before\n{START}\nnew \\1\n{END}\nafter\n")

    def test_refuses_a_page_without_the_markers(self):
        with self.assertRaises(ValueError):
            replace("before\nafter\n", "new")

    def test_updates_the_real_page_and_again_without_change(self):
        with tempfile.TemporaryDirectory() as scratch:
            result, doc = Path(scratch, "result.json"), Path(scratch, "page.md")
            result.write_text(json.dumps(RESULT), encoding="utf-8")
            doc.write_text((ROOT / "docs/scalability.md").read_text(encoding="utf-8"), encoding="utf-8")
            args = [str(result), "--commit", COMMIT, "--run-url", URL, "--doc", str(doc)]
            main(args)
            first = doc.read_text(encoding="utf-8")
            self.assertIn("commit `93cd56ba`", first)
            main(args)
            self.assertEqual(doc.read_text(encoding="utf-8"), first)


if __name__ == "__main__":
    unittest.main()
