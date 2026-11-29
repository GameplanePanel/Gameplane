import json
from copy import deepcopy
import unittest
from unittest.mock import Mock

from wake_burst import ACK, OWNER, REQUEST, SLEEP, Cluster, summary, validate, verdict


def target(name):
    return {"name": name, "namespace": "games", "game": "minecraft-java", "path": "Service",
            "protocol": "tcp", "addr": f"{name}:25565", "clients": 2, "attemptSeconds": 10,
            "retrySeconds": 1, "objectiveSeconds": 30, "deadlineSeconds": 60}


class WakeBurstTests(unittest.TestCase):
    def test_only_positive_join_counts(self):
        for code, line in [(0, "VERDICT\tPASS\tQUERY\tping"), (2, "VERDICT\tPASS\tJOINED\tworld"),
                           (0, "VERDICT\tFAIL_WRONG_DEPTH\tJOINED\tworld"), (0, "VERDICT\tPASS\tJOINED\t ")]:
            self.assertFalse(verdict(code, line)[0])
        self.assertTrue(verdict(0, "VERDICT\tPASS\tJOINED\tWorldData frame")[0])

    def test_partial_and_timeout_are_retained_in_denominator(self):
        results = [{"joined": ok, "elapsedMs": ms, "attempts": [None] * count}
                   for ok, ms, count in [(True, 100, 1), (True, 2000, 2), (False, 3000, 3)]]
        got = summary(results, 1)
        self.assertEqual((got["joined"], got["clients"], got["withinObjective"], got["retries"]), (2, 3, 1, 3))
        self.assertEqual(got["p99JoinedMs"], 2000)
        self.assertEqual(got["firstSuccessfulJoinMs"], 100)
        self.assertIsNone(summary(results[2:], 1)["firstSuccessfulJoinMs"])
        self.assertIsNone(summary(results[2:], 1)["p95JoinedMs"])

    def test_unsupported_udp_requires_real_adapter(self):
        one, two = target("one"), target("two")
        validate([one, two])
        two.update(game="factorio", protocol="udp")
        with self.assertRaises(ValueError):
            validate([one, two])
        two["adapter"] = "/staging/factorio-join"
        validate([one, two])
        with self.assertRaises(ValueError):
            validate([one, one])

    def test_recovery_rejects_duplicate_boot_restart_owner_and_missed_wake(self):
        cluster = Cluster("test")
        state = {"metadata": {"uid": "gs", "annotations": {REQUEST: "new", ACK: "new"}}, "spec": {}}
        cluster.get = Mock(return_value=state)
        base = {"gameUID": "gs", "statefulSetUID": "sts", "previousWake": "old", "podRV": "123"}
        pod = {"metadata": {"uid": "p1", "ownerReferences": [{"controller": True, "uid": "sts"}]},
               "spec": {"nodeName": "worker"}, "status": {"containerStatuses": [{"name": "game", "restartCount": 0}]}}
        def event():
            return {"type": "ADDED", "object": deepcopy(pod)}
        self.assertTrue(cluster.recovery(target("one"), base, [event()])["passed"])
        for field, value in [(SLEEP, "timestamp"), (ACK, "old"), (OWNER, "backup")]:
            annotations = state["metadata"]["annotations"]
            original = annotations.copy()
            annotations[field] = value
            self.assertFalse(cluster.recovery(target("one"), base, [event()])["passed"])
            state["metadata"]["annotations"] = original
        first = event()
        pod["metadata"]["uid"] = "p2"
        self.assertFalse(cluster.recovery(target("one"), base, [first, event()])["passed"])
        pod["status"]["containerStatuses"][0]["restartCount"] = 1
        pod["status"]["containerStatuses"][0]["lastState"] = {"terminated": {"exitCode": 42}}
        self.assertFalse(cluster.recovery(target("one"), base, [event()])["passed"])
        self.assertTrue(cluster.recovery(target("one"), base, [event()], expected_exit=42)["passed"])
        self.assertFalse(cluster.recovery(target("one"), base, [event()], expected_exit=1)["passed"])
        pod["status"]["containerStatuses"][0]["restartCount"] = 2
        self.assertFalse(cluster.recovery(target("one"), base, [event()], expected_exit=42)["passed"])
        with self.assertRaises(ValueError):
            cluster.recovery(target("one"), base, [{"type": "ERROR", "object": {"code": 410}}])

    def test_watch_preserves_and_advances_the_server_list_version(self):
        cluster = Cluster("test")
        cluster.text = Mock(side_effect=[
            json.dumps({"metadata": {"resourceVersion": "100"}, "items": []}), "",
            json.dumps({"metadata": {"resourceVersion": "120"}, "items": []}),
            json.dumps({"type": "DELETED", "object": {"metadata": {"resourceVersion": "118"}}}),
        ])
        finished = Mock()
        finished.is_set.side_effect = [False, True]
        events = cluster.watch_pods(target("one"), {"podRV": "90"}, finished)
        self.assertEqual(events[0]["type"], "DELETED")
        self.assertIn("resourceVersion=90", cluster.text.call_args_list[1].args[-1])
        self.assertIn("resourceVersion=100", cluster.text.call_args_list[3].args[-1])
        cluster.text = Mock(return_value=json.dumps({"metadata": {"resourceVersion": ""}, "items": []}))
        with self.assertRaises(ValueError):
            cluster.pod_list(target("one"))

    def test_required_withdrawal_and_pod_readiness_are_separate_from_client_evidence(self):
        cluster = Cluster("test")
        cluster.get = Mock(return_value={"metadata": {"uid": "gs", "annotations": {REQUEST: "new", ACK: "new"}}, "spec": {}})
        base = {"gameUID": "gs", "statefulSetUID": "sts", "previousWake": None, "podRV": "1"}
        def event(kind, uid, node, conditions):
            return {"type": kind, "object": {
                "metadata": {"uid": uid, "ownerReferences": [{"uid": "sts", "controller": True}]},
                "spec": {"nodeName": node}, "status": {"conditions": conditions}}}
        waiting = [{"type": "PodScheduled", "status": "False", "reason": "Unschedulable"}]
        ready_at = "2026-01-01T12:00:05Z"
        ready = event("MODIFIED", "replacement", "worker", [{"type": "Ready", "status": "True", "lastTransitionTime": ready_at}])
        old = event("DELETED", "blocked", "", waiting)
        result = cluster.recovery(target("one"), base, [old, ready], expect_withdrawal=True)
        self.assertTrue(result["passed"])
        self.assertEqual((result["firstPodReadyAt"], result["withdrawnPodUIDs"]), (ready_at, ["blocked"]))
        self.assertFalse(cluster.recovery(target("one"), base, [old, ready])["passed"])
        bound = event("ADDED", "blocked", "worker", [])
        self.assertFalse(cluster.recovery(target("one"), base, [bound, old, ready], expect_withdrawal=True)["passed"])
        gated = event("DELETED", "gated", "", [])
        gated["object"]["spec"]["schedulingGates"] = [{"name": "gameplane.local/wake-start-withdrawing"}]
        self.assertTrue(cluster.recovery(target("one"), base, [old, gated, ready], expect_withdrawal=True)["passed"])
        self.assertFalse(cluster.recovery(target("one"), base, [gated, ready], expect_withdrawal=True)["passed"])
