"""Behavioral coverage for the plan of make test-hardware (run in CI)."""

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "test/e2e"))

import hardware  # noqa: E402
from hardware import Capacity, Job, catalog, choose, fits_nodes, next_job, simulate  # noqa: E402


def job(name, minutes=60, cpu=1, mem=1, **more):
    return Job(name, "games", minutes, cpu, mem, 1, **more)


def plan(capacity, *argv, remote=("", "")):
    with patch.dict("os.environ", {"REMOTE_KUBECONFIG": "", "REMOTE_CONTEXT": "", "GAMEPLANE_E2E_UNTURNED_GSLT": ""}), \
            patch.object(hardware, "published_commit", return_value="abcdef1"):
        args = hardware.parse(list(argv))
        args.kubeconfig, args.context = remote
        return catalog(capacity, args)


class Estimate(unittest.TestCase):
    def test_twice_the_cpus_take_half_the_time(self):
        jobs = [job(f"t{n}") for n in range(10)]
        self.assertEqual(simulate(jobs, Capacity(1, 99, 99)), 600)
        self.assertEqual(simulate(jobs, Capacity(2, 99, 99)), 300)

    def test_a_job_that_wants_more_cpus_takes_longer(self):
        self.assertEqual(simulate([job("a", cpu=4)], Capacity(1, 99, 99)), 240)
        self.assertEqual(simulate([job("a", cpu=4, fixed=True)], Capacity(1, 99, 99)), 60)

    def test_memory_limits_what_runs_side_by_side(self):
        self.assertEqual(simulate([job("a", mem=6), job("b", mem=6)], Capacity(8, 10, 99)), 120)

    def test_every_job_runs_alone_when_it_must(self):
        jobs = [job("speed", alone=True), job("a"), job("b", minutes=30)]
        self.assertEqual(simulate(jobs, Capacity(8, 99, 99)), 120)


class Order(unittest.TestCase):
    def test_a_shared_name_is_held_by_one_job(self):
        first, second = job("a", locks=frozenset({"port"})), job("b", locks=frozenset({"port"}))
        self.assertIsNone(next_job([second], [first], Capacity(8, 99, 99)))
        self.assertEqual(next_job([second, job("c")], [first], Capacity(8, 99, 99)).name, "c")

    def test_nothing_starts_beside_a_speed_test(self):
        self.assertIsNone(next_job([job("a")], [job("speed", alone=True)], Capacity(8, 99, 99)))

    def test_the_cluster_limit_holds(self):
        self.assertIsNone(next_job([job("a")], [job("b"), job("c")], Capacity(8, 99, 99, clusters=2)))

    def test_each_need_goes_on_one_node(self):
        self.assertTrue(fits_nodes([(1, 6), (1, 6)], [(4, 8), (4, 8)]))
        self.assertFalse(fits_nodes([(1, 6), (1, 6)], [(8, 11)]))
        self.assertFalse(fits_nodes([(1, 12)], [(4, 8), (4, 8)]))


class Catalog(unittest.TestCase):
    def test_a_strong_machine_gets_every_suite_and_game(self):
        jobs, left_out = plan(Capacity(32, 128, 2000))
        names = {j.name for j in jobs}
        suites = set(hardware.output(str(ROOT / "test/e2e/all.sh"), "list").split()) - {"games"}
        self.assertLessEqual(suites, names)
        self.assertEqual(suites, set(hardware.SUITES), "give each suite of all.sh its time and size")
        self.assertLessEqual(set(hardware.bucket("bot-heavy")) - {"TestGameServer_UnturnedBot_Query"}, names)
        self.assertEqual([name for name, _ in left_out], ["TestGameServer_UnturnedBot_Query"])

    def test_big_games_are_left_out_of_a_small_machine(self):
        jobs, left_out = plan(Capacity(4, 12, 100))
        self.assertIn("needs", dict(left_out)["TestGameServer_ArkBot_Query"])
        self.assertIn("TestGameServer_TerrariaBot_Joined", {j.name for j in jobs})
        self.assertTrue(all(j.mem <= 12 and j.disk <= 100 for j in jobs))

    def test_a_named_cluster_shares_one_install(self):
        nodes = [(10, 30)] * 3
        jobs, _ = plan(Capacity(30, 90, 900, nodes=nodes), remote=("/x", "lab"))
        self.assertEqual({j.group for j in jobs}, set(hardware.GROUPS))
        games = next(j for j in jobs if j.group == "games")
        self.assertGreater(int(games.env["JOIN_JOBS"]), 1)
        for j in jobs:
            self.assertEqual(j.env["REMOTE_CONTEXT"], "lab")
            self.assertEqual(bool(j.locks), j.group != "database")
            self.assertTrue(j.cleanup)

    def test_groups_are_chosen_by_number_or_name(self):
        self.assertEqual(choose("2, database"), ["games", "database"])
        self.assertEqual(choose(""), list(hardware.GROUPS))
        with self.assertRaises(ValueError):
            choose("9")


class Measure(unittest.TestCase):
    def test_a_named_cluster_counts_what_is_not_reserved(self):
        def node(name, **spec):
            return {"metadata": {"name": name}, "spec": spec, "status": {
                "allocatable": {"cpu": "8", "memory": "32Gi", "ephemeral-storage": str(100 * 2 ** 30)},
                "conditions": [{"type": "Ready", "status": "True"}], "nodeInfo": {"architecture": "amd64"}}}
        pod = {"spec": {"nodeName": "one", "containers": [
            {"resources": {"requests": {"cpu": "1500m", "memory": "4Gi"}}}]}, "status": {"phase": "Running"}}

        def answer(*command):
            if "nodes" in command:
                return json.dumps({"items": [node("one"), node("two", unschedulable=True)]})
            if "pods" in command:
                return json.dumps({"items": [pod]})
            raise SystemExit("no stats")
        with tempfile.NamedTemporaryFile() as config, patch.object(hardware, "output", side_effect=answer):
            capacity = hardware.remote_capacity(config.name, "lab")
        self.assertEqual(len(capacity.nodes), 1)
        self.assertEqual(capacity.cpu, 6.5)
        self.assertAlmostEqual(capacity.mem, 28 - 2.8)


class Run(unittest.TestCase):
    def test_a_failure_does_not_stop_the_rest_and_is_reported(self):
        jobs = [job("good", command=["true"]), job("bad", command=["false"])]
        with tempfile.TemporaryDirectory() as folder, patch.object(hardware.time, "sleep"):
            out, results = Path(folder), {}
            hardware.run(jobs, Capacity(1, 9, 9), out, results, False)
            hardware.report(out, results)
            self.assertEqual({n: r["result"] for n, r in results.items()}, {"good": "passed", "bad": "failed"})
            self.assertEqual(json.loads((out / "results.json").read_text()), results)
            self.assertIn("| bad | games | failed |", (out / "report.md").read_text())


class Resume(unittest.TestCase):
    def resume(self, *argv, code="one", target="lab", before=("--steps", "10,50,100")):
        """What is left to run, and which results still count, after everything passed."""
        capacity = Capacity(32, 128, 2000)
        jobs, _ = plan(capacity, *before)
        hardware.describe(jobs, "one", "lab")
        results = {j.name: {"group": j.group, "result": "passed", "tested": j.tested} for j in jobs}
        results = json.loads(json.dumps(results))
        jobs, _ = plan(capacity, *argv)
        hardware.describe(jobs, code, target)
        valid = hardware.still_valid(results, jobs, code, target)
        return {j.name for j in jobs} - set(valid), valid

    def test_the_same_choice_skips_what_passed(self):
        left, valid = self.resume("--steps", "10,50,100")
        self.assertEqual(left, set())
        self.assertIn("scale", valid)

    def test_more_servers_run_the_scale_test_again(self):
        left, valid = self.resume("--steps", "10,50,100,250,500")
        self.assertEqual(left, {"scale"})
        self.assertNotIn("scale", valid)

    def test_other_code_or_another_machine_runs_everything_again(self):
        for change in ({"code": "two"}, {"target": "other"}):
            with self.subTest(change):
                self.assertEqual(self.resume("--steps", "10,50,100", **change)[1], {})

    def test_a_result_that_does_not_say_what_it_tested_does_not_count(self):
        old = {"scale": {"group": "scale", "result": "passed"}}
        self.assertEqual(hardware.still_valid(old, [], "one", "lab"), {})

    def test_a_setting_from_the_environment_or_its_file_counts(self):
        with tempfile.TemporaryDirectory() as folder:
            values, seen = Path(folder) / "values.yaml", []
            for path, text in (("", "a"), (str(values), "a"), (str(values), "b")):
                values.write_text(text)
                with patch.dict("os.environ", {"SCALE_BENCH_VALUES": path}):
                    seen.append(hardware.inherited())
            self.assertEqual(len(set(seen)), 3)

    def test_a_new_file_in_a_submodule_changes_the_checkout(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(hardware, "REPO", Path(folder)):
            inner = Path(folder) / "part"
            inner.mkdir()
            for where in (inner, Path(folder)):
                (where / "a").write_text("1")
                for command in (["init"], ["add", "."], ["commit", "-m", "a"]):
                    subprocess.run(["git", "-C", str(where), "-c", "user.name=t", "-c", "user.email=t@example.com",
                                    "-c", "commit.gpgsign=false", *command], check=True, capture_output=True)
            before = hardware.checkout()
            self.assertNotIn("changes", before)
            (inner / "new").write_text("1")
            self.assertIn("changes", hardware.checkout())

    def test_the_checkout_changes_with_its_files(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(hardware, "REPO", Path(folder)):
            def git(*command):
                subprocess.run(["git", "-C", folder, "-c", "user.name=t", "-c", "user.email=t@example.com",
                                "-c", "commit.gpgsign=false", *command], check=True, capture_output=True)
            git("init")
            (Path(folder) / "a").write_text("1")
            git("add", "a")
            git("commit", "-m", "a")
            seen = [hardware.checkout()]
            self.assertNotIn("changes", seen[0])
            (Path(folder) / "a").write_text("2")
            seen.append(hardware.checkout())
            (Path(folder) / "new").write_text("1")
            seen.append(hardware.checkout())
            (Path(folder) / "new").write_text("2")
            seen.append(hardware.checkout())
            self.assertEqual(len(set(seen)), 4)
            self.assertEqual(seen[3], hardware.checkout())


if __name__ == "__main__":
    unittest.main()
