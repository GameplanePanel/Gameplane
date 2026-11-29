"""Exercise rollout decisions independently of cluster scheduling and registry access."""
import unittest
from copy import deepcopy
from types import SimpleNamespace
from unittest.mock import patch

from canary import Cluster, Halt, Journal, run_phase, selected_image, validate_module, validate_restore, verify_writer


def metadata(name):
    return {"name": name, "namespace": "games", "uid": name+"-uid", "generation": 1}


class Fleet:
    def __init__(self, mode):
        self.plan = {"source": "source", "canary": {"name": "clone"}, "targets": [{"name": n} for n in ("source", "other")],
                     "module": "game", "backup": "bk", "restore": "restore", "rollback": mode,
                     "baseline": {"revision": "a"*64, "image": "old"}, "candidate": {"revision": "b"*64, "image": "new"}}
        self.names = ["source", "clone", "other"]
        self.running = {n: self.plan["baseline"]["revision"] for n in self.names}
        self.requested = {}
        self.generation = {n: 1 for n in self.names}
        self.suspend = {n: False for n in self.names}
        self.world = {n: 1 for n in self.names}
        self.uid = {n: n+"-uid" for n in self.names}
        self.lane = "baseline"
        self.fail_join = ""
        self.admissions = []
        self.power_writes = []
        self.restores = []
        self.volume_suffix = ""
        self.writers = {lane: {"image": self.plan[lane]["image"], "imageID": "cri:"+lane, "gameBuild": "marker:"+lane}
                        for lane in ("baseline", "candidate")}
        self.captured = dict(self.writers["baseline"])
        self.overrides = {}

    def server(self, name):
        return {"metadata": {**metadata(name), "uid": self.uid[name], "generation": self.generation[name]},
                "spec": {"suspend": self.suspend[name], "templateRef": {"name": "game"},
                         "templateRollout": {"policy": "OnRequest", "requestedRevision": self.requested.get(name)}},
                "status": {"templateRevision": {"effective": self.running[name], "running": None if self.suspend[name] else self.running[name],
                                                 "desired": self.plan[self.lane]["revision"]}}}

    def claims(self, gs):
        name = gs["metadata"]["name"]
        return {name+"-"+v: name+"-"+v+"-uid"+self.volume_suffix for v in ("data", "extra", "mods")}

    def inventory(self):
        return dict(self.uid)

    def get(self, kind, name):
        def coverage(server):
            return [{"logicalName": v, "claimName": server+"-"+v, "claimUID": server+"-"+v+"-uid",
                     "included": v != "mods", "classification": "rebuildable" if v == "mods" else "data"}
                    for v in ("data", "extra", "mods")]
        if kind == "backup":
            return {"metadata": metadata(name), "spec": {"serverRef": {"name": "source"}},
                    "status": {"phase": "Succeeded", "snapshotID": "snapshot", "captureManifest": {
                        "formatVersion": 2, "volumePolicy": "all-data", "serverUID": "source-uid",
                        "quiesceOutcome": "already-stopped", "templateRevision": "a"*64, "volumes": coverage("source"),
                        "runtime": dict(self.captured)}}}
        return {"metadata": metadata(name), "spec": {"serverRef": {"name": "clone"}, "backupRef": {"name": "bk"}},
                "status": {"phase": "Succeeded", "snapshotID": "snapshot", "recoveryPlan": {"backupUID": "bk-uid",
                           "targetUID": "clone-uid", "templateRevision": "a"*64, "manifestDigest": "manifest",
                           "volumes": coverage("clone"), "runtimeCompatibility": "Unknown"}}}

    def pins(self, lane):
        if lane != self.lane:
            raise Halt("wrong installed signed module")
        return {"image": self.plan[lane]["image"]}

    def patch(self, gs, fields):
        name = gs["metadata"]["name"]
        before = (self.suspend[name], self.requested.get(name))
        if "/spec/suspend" in fields:
            self.suspend[name] = fields["/spec/suspend"]
            self.power_writes.append((name, self.suspend[name]))
        if "/spec/templateRollout/requestedRevision" in fields:
            revision = fields["/spec/templateRollout/requestedRevision"]
            self.requested[name] = revision
            if self.running[name] != revision:
                self.running[name] = revision
                self.admissions.append((name, self.lane))
                if self.lane == "candidate" and self.plan["rollback"] == "restore-required":
                    self.world[name] = 2
        if before != (self.suspend[name], self.requested.get(name)):
            self.generation[name] += 1

    def wait_server(self, name, uid, revision, suspended=False):
        assert self.uid[name] == uid and self.running[name] == revision and self.suspend[name] == suspended
        return self.server(name)

    def verify_running_writer(self, gs, pins, expected):
        lane = "baseline" if pins == self.plan["baseline"] else "candidate"
        writer = self.overrides.get((gs["metadata"]["name"], lane), self.writers[lane])
        return verify_writer(writer, pins["image"], expected)

    def probe(self, target, gs, pins, expected=None):
        name = target["name"]
        if name == self.fail_join:
            raise Halt("registration reached PARTIAL only")
        if pins == self.plan["baseline"] and self.world[name] != 1:
            raise Halt("older engine cannot load format 2")
        lane = "baseline" if pins == self.plan["baseline"] else "candidate"
        writer = verify_writer(self.writers[lane], pins["image"], expected)
        return {"serverUID": self.uid[name], "pvcs": self.claims(gs), "runtime": writer, "join": "JOINED", "save": "ack"}

    def restore(self, name, backup, restore_name):
        assert self.suspend[name]
        self.world[name] = 1
        self.restores.append(name)
        return self.get("restore", restore_name)


class Tests(unittest.TestCase):
    def setup_fleet(self, mode="compatible"):
        fleet = Fleet(mode)
        journal = SimpleNamespace(data={"plan": "1234567890", "receipts": {}}, write=lambda: None)
        run_phase(fleet, journal, "preflight")
        fleet.lane = "candidate"
        return fleet, journal

    def prepared_restore_rollback(self, *, matching_build=True):
        fleet, journal = self.setup_fleet("restore-required")
        if matching_build:
            fleet.writers["candidate"]["gameBuild"] = fleet.captured["gameBuild"]
        run_phase(fleet, journal, "canary")
        fleet.lane = "baseline"
        return fleet, journal

    def test_bad_canary_never_admits_a_fleet_member(self):
        fleet, journal = self.setup_fleet()
        fleet.fail_join = "clone"
        with self.assertRaises(Halt):
            run_phase(fleet, journal, "canary")
        with self.assertRaises(Halt):
            run_phase(fleet, journal, "promote")
        self.assertEqual(fleet.admissions, [])
        fleet.fail_join = ""
        run_phase(fleet, journal, "canary")
        self.assertEqual(fleet.admissions, [("clone", "candidate")])

    def test_bad_image_after_admission_halts_before_fleet(self):
        fleet, journal = self.setup_fleet()
        original_probe = fleet.probe
        def check(target, gs, pins, expected=None):
            if pins == fleet.plan["candidate"]:
                raise Halt("candidate image cannot boot")
            return original_probe(target, gs, pins, expected)
        fleet.probe = check
        with self.assertRaisesRegex(Halt, "cannot boot"):
            run_phase(fleet, journal, "canary")
        self.assertEqual(fleet.admissions, [("clone", "candidate")])
        self.assertNotIn("candidate-canary", journal.data["receipts"])

    def test_both_rollback_classes_and_per_target_halt(self):
        for mode in ("compatible", "restore-required"):
            with self.subTest(mode=mode):
                fleet, journal = self.setup_fleet(mode)
                if mode == "restore-required":
                    # The candidate wrapper can migrate world data without
                    # installing a different game build on the primary claim.
                    fleet.writers["candidate"]["gameBuild"] = fleet.captured["gameBuild"]
                run_phase(fleet, journal, "canary")
                fleet.lane = "baseline"
                run_phase(fleet, journal, "rollback")
                self.assertEqual(fleet.restores, ["clone"] if mode == "restore-required" else [])
                fleet.lane = "candidate"
                fleet.fail_join = "source"
                with self.assertRaises(Halt):
                    run_phase(fleet, journal, "promote")
                self.assertNotIn(("other", "candidate"), fleet.admissions)
                fleet.fail_join = ""
                run_phase(fleet, journal, "promote")
                self.assertTrue(journal.data["complete"])
                self.assertEqual(journal.data["receipts"]["fleet/other"]["from"], "a"*64)

    def test_restore_required_build_mismatch_leaves_candidate_running(self):
        fleet, journal = self.prepared_restore_rollback(matching_build=False)
        writes = []
        journal.write = lambda: writes.append(deepcopy(journal.data))
        for _ in range(2):
            with self.assertRaises(Halt):
                run_phase(fleet, journal, "rollback")
            self.assertNotIn("active", journal.data)
            self.assertTrue(all("active" not in entry for entry in writes))
            self.assertEqual(fleet.admissions, [("clone", "candidate")])
            self.assertEqual(fleet.running["clone"], fleet.plan["candidate"]["revision"])
            self.assertFalse(fleet.suspend["clone"])
            self.assertFalse(fleet.power_writes or fleet.restores)
            self.assertNotIn("rollback-canary", journal.data["receipts"])

    def test_restore_required_preflight_reads_the_live_build_before_admission(self):
        fleet, journal = self.prepared_restore_rollback()
        fleet.overrides[("clone", "candidate")] = {**fleet.writers["candidate"], "gameBuild": "marker:updated"}
        with self.assertRaises(Halt):
            run_phase(fleet, journal, "rollback")
        self.assertNotIn("active", journal.data)
        self.assertFalse(fleet.power_writes or fleet.restores)

    def test_restore_failure_after_possible_write_keeps_clone_stopped(self):
        fleet, journal = self.prepared_restore_rollback()
        def interrupted(name, backup, restore_name):
            self.assertTrue(fleet.suspend[name])
            fleet.world[name] = "partial"
            raise Halt("lost contact after worker started")
        with patch.object(fleet, "restore", side_effect=interrupted):
            with self.assertRaisesRegex(Halt, "lost contact"):
                run_phase(fleet, journal, "rollback")
        self.assertTrue(fleet.suspend["clone"])
        self.assertEqual(fleet.world["source"], 1)
        self.assertEqual(journal.data["active"]["serverUID"], fleet.uid["clone"])
        self.assertNotIn("rollbackRestoreUID", journal.data["active"])
        self.assertNotIn("rollback-canary", journal.data["receipts"])

    def test_restored_clone_retries_qualification_without_suspending_or_copying_again(self):
        for changed in ("", "restore UID", "restored claim"):
            with self.subTest(changed=changed):
                fleet, journal = self.prepared_restore_rollback()
                fleet.fail_join = "clone"
                persisted = []
                journal.write = lambda: persisted.append((deepcopy(journal.data), fleet.suspend["clone"]))
                with self.assertRaisesRegex(Halt, "PARTIAL"):
                    run_phase(fleet, journal, "rollback")
                active = journal.data["active"]
                self.assertTrue(any(stopped and d.get("active", {}).get("rollbackRestoreUID") == active["rollbackRestoreUID"]
                                    and d["active"]["rollbackSuspendGeneration"] == fleet.generation["clone"] - 1
                                    for d, stopped in persisted))
                self.assertNotIn("rollback-canary", journal.data["receipts"])
                self.assertEqual(fleet.power_writes, [("clone", True), ("clone", False)])
                get = fleet.get
                def reread(kind, name):
                    obj = get(kind, name)
                    if name.startswith("gp-rollback-"):
                        if changed == "restore UID":
                            obj["metadata"]["uid"] = "replacement"
                        elif changed == "restored claim":
                            obj["status"]["recoveryPlan"]["volumes"][0]["claimUID"] = "another-claim"
                    return obj
                fleet.get, fleet.fail_join = reread, ""
                if changed:
                    with self.assertRaises(Halt):
                        run_phase(fleet, journal, "rollback")
                    self.assertNotIn("rollback-canary", journal.data["receipts"])
                else:
                    run_phase(fleet, journal, "rollback")
                    self.assertNotIn("active", journal.data)
                    self.assertIn("rollback-canary", journal.data["receipts"])
                self.assertEqual(fleet.power_writes, [("clone", True), ("clone", False)])
                self.assertEqual(fleet.restores, ["clone"])

    def test_crash_before_resume_does_not_copy_again_or_override_later_power_request(self):
        for manual_stop in (False, True):
            with self.subTest(manual_stop=manual_stop):
                fleet, journal = self.prepared_restore_rollback()
                apply = fleet.patch
                def crash_before_resume(gs, fields):
                    if fields.get("/spec/suspend") is False:
                        raise Halt("interrupted before resume")
                    apply(gs, fields)
                with patch.object(fleet, "patch", side_effect=crash_before_resume):
                    with self.assertRaisesRegex(Halt, "interrupted before resume"):
                        run_phase(fleet, journal, "rollback")
                self.assertTrue(fleet.suspend["clone"])
                self.assertEqual(journal.data["active"]["rollbackSuspendGeneration"], fleet.generation["clone"])
                if manual_stop:
                    apply(fleet.server("clone"), {"/spec/suspend": False})
                    apply(fleet.server("clone"), {"/spec/suspend": True})
                    with self.assertRaises(Halt):
                        run_phase(fleet, journal, "rollback")
                    self.assertTrue(fleet.suspend["clone"])
                    self.assertNotIn("rollback-canary", journal.data["receipts"])
                else:
                    run_phase(fleet, journal, "rollback")
                    self.assertEqual(fleet.power_writes, [("clone", True), ("clone", False)])
                    self.assertIn("rollback-canary", journal.data["receipts"])
                self.assertEqual(fleet.restores, ["clone"])

    def test_changed_or_omitted_claims_refuse_admission(self):
        fleet, journal = self.setup_fleet()
        fleet.volume_suffix = "-replaced"
        with self.assertRaisesRegex(Halt, "claims were replaced"):
            run_phase(fleet, journal, "canary")
        backup, restore = fleet.get("backup", "bk"), fleet.get("restore", "restore")
        backup["status"]["captureManifest"]["volumes"][-1]["classification"] = "unclassified"
        with self.assertRaises(Halt):
            validate_restore(backup, restore, fleet.server("source"), fleet.server("clone"))

    def test_unobserved_backup_or_different_restored_writer_halts_before_admission(self):
        fleet = Fleet("compatible")
        backup, restore = fleet.get("backup", "bk"), fleet.get("restore", "restore")
        for key in ("imageID", "gameBuild"):
            changed = deepcopy(backup)
            del changed["status"]["captureManifest"]["runtime"][key]
            with self.assertRaisesRegex(Halt, "unknown"):
                validate_restore(changed, restore, fleet.server("source"), fleet.server("clone"))
        fleet, journal = self.setup_fleet()
        fleet.writers["baseline"]["imageID"] = "another-image"
        with self.assertRaisesRegex(Halt, "imageID"):
            run_phase(fleet, journal, "canary")
        self.assertFalse(fleet.admissions)

    def test_registry_pin_and_cri_id_are_compared_independently(self):
        pin = "game@sha256:"+"a"*64
        writer = {"image": pin, "imageID": "docker-pullable://registry/game@sha256:"+"b"*64, "gameBuild": "marker:a"}
        for image_id in ("registry/game@sha256:"+"b"*64, "containerd://sha256:"+"c"*64):
            verify_writer({**writer, "imageID": image_id}, pin, writer)
        with self.assertRaisesRegex(Halt, "imageID"):
            verify_writer({**writer, "imageID": "registry/game@sha256:"+"d"*64}, pin, writer)

    def test_stopped_capture_keeps_an_immutable_pin_after_the_pod_disappears(self):
        pin = "registry/game@sha256:"+"a"*64
        fleet = Fleet("compatible")
        fleet.plan["baseline"]["image"] = pin
        fleet.writers["baseline"]["image"] = pin
        fleet.captured = {"image": pin, "gameBuild": "marker:baseline"}
        journal = SimpleNamespace(data={"plan": "1234567890", "receipts": {}}, write=lambda: None)
        run_phase(fleet, journal, "preflight")
        fleet.lane = "candidate"
        run_phase(fleet, journal, "canary")
        self.assertEqual(journal.data["origin"]["runtime"], fleet.captured)
        self.assertTrue(journal.data["receipts"]["restored-baseline"]["runtime"]["imageID"])
        with self.assertRaisesRegex(Halt, "unknown"):
            verify_writer(fleet.captured, pin)

    def test_live_writer_is_read_from_the_agents_primary_mount(self):
        cluster = object.__new__(Cluster)
        cluster.k = ["kubectl"]
        pod = {"metadata": metadata("clone-0"), "spec": {"containers": [
            {"name": "game", "image": "game:1"}, {"name": "agent", "volumeMounts": [
                {"name": "agent-tls", "mountPath": "/tls"}, {"name": "data", "mountPath": "/palworld"}]}]},
            "status": {"containerStatuses": [{"name": "game", "imageID": "cri://x"}]}}
        with patch("canary.command", return_value="steam:123:456") as execute:
            self.assertEqual(cluster.writer(pod), {"image": "game:1", "imageID": "cri://x", "gameBuild": "steam:123:456"})
        execute.assert_called_once_with(["kubectl", "exec", "pod/clone-0", "-c", "agent", "--",
                                         "/agent", "recovery-build", "/palworld"])

    def test_same_wrapper_different_build_cannot_certify_rollback(self):
        for mode in ("compatible", "restore-required"):
            with self.subTest(mode=mode):
                fleet, journal = self.setup_fleet(mode)
                if mode == "restore-required":
                    fleet.writers["candidate"]["gameBuild"] = fleet.captured["gameBuild"]
                run_phase(fleet, journal, "canary")
                fleet.lane = "baseline"
                fleet.writers["baseline"]["gameBuild"] = "marker:new-install"
                with self.assertRaisesRegex(Halt, "gameBuild"):
                    run_phase(fleet, journal, "rollback")
                self.assertNotIn("rollback-canary", journal.data["receipts"])
                self.assertEqual({name for name, _ in fleet.admissions}, {"clone"})

    def test_candidate_requalification_and_resumption_use_the_qualified_build(self):
        fleet, journal = self.setup_fleet()
        run_phase(fleet, journal, "canary")
        fleet.lane = "baseline"
        run_phase(fleet, journal, "rollback")
        fleet.lane = "candidate"
        fleet.writers["candidate"]["gameBuild"] = "marker:changed"
        with self.assertRaisesRegex(Halt, "gameBuild"):
            run_phase(fleet, journal, "promote")
        self.assertNotIn("requalified-canary", journal.data["receipts"])
        fleet.writers["candidate"]["gameBuild"] = "marker:candidate"
        fleet.fail_join = "source"
        with self.assertRaisesRegex(Halt, "PARTIAL"):
            run_phase(fleet, journal, "promote")
        fleet.writers["candidate"]["gameBuild"] = "marker:changed-again"
        with self.assertRaisesRegex(Halt, "gameBuild"):
            run_phase(fleet, journal, "promote")
        self.assertNotIn(("other", "candidate"), fleet.admissions)
        del journal.data["receipts"]["rollback-canary"]["runtime"]
        with self.assertRaisesRegex(Halt, "unknown"):
            run_phase(fleet, journal, "promote")

    def test_drifted_source_stays_on_its_old_revision(self):
        fleet, journal = self.setup_fleet()
        run_phase(fleet, journal, "canary")
        fleet.lane = "baseline"
        run_phase(fleet, journal, "rollback")
        fleet.lane = "candidate"
        fleet.overrides[("source", "baseline")] = {**fleet.captured, "gameBuild": "marker:another-world-writer"}
        with self.assertRaisesRegex(Halt, "gameBuild"):
            run_phase(fleet, journal, "promote")
        self.assertNotIn(("source", "candidate"), fleet.admissions)
        self.assertNotIn(("other", "candidate"), fleet.admissions)

    def test_signed_digest_and_version_fail_closed(self):
        digest = "sha256:"+"a"*64
        module = {"metadata": metadata("module"), "spec": {"version": "1.0.0", "digest": digest},
                  "status": {"phase": "Ready", "appliedVersion": "1.0.0", "observedGeneration": 1,
                             "verifyPolicy": "keyed", "appliedDigest": digest, "verifiedDigest": digest}}
        validate_module(module, digest)
        for field in ("verifiedDigest", "appliedDigest", "verifyPolicy", "observedGeneration"):
            changed = deepcopy(module)
            del changed["status"][field]
            with self.assertRaises(Halt):
                validate_module(changed, digest)
        with self.assertRaises(Halt):
            selected_image({"versions": [{"id": "a", "image": "x"}]}, {"spec": {"version": "unknown"}})

    def test_held_journal_cannot_be_taken_implicitly(self):
        cm = '{"data":{"progress":"{\\"owner\\":\\"existing\\",\\"plan\\":\\"abc\\"}"}}'
        cluster = SimpleNamespace(k=["kubectl"], plan={"module": "game"})
        with patch("canary.command", return_value=cm):
            with self.assertRaisesRegex(Halt, "held"):
                Journal(cluster, "abc", None)

    def test_udp_joins_only_the_declared_port_on_the_qualified_pod(self):
        cluster = object.__new__(Cluster)
        cluster.plan = {"protocol": "UDP", "port": 8303}
        cluster.client_join = lambda address: address
        for ip, endpoint in (("10.0.3.19", "10.0.3.19:8303"), ("fd00::19", "[fd00::19]:8303")):
            port = {"containerPort": 8303, "protocol": "UDP"}
            pod = {"status": {"podIP": ip},
                   "spec": {"containers": [{"name": "game", "ports": [port]}]}}
            self.assertEqual(cluster.join(pod), endpoint)
            port["protocol"] = "TCP"
            with self.assertRaisesRegex(Halt, "protocol absent"):
                cluster.join(pod)

    def test_save_and_join_are_tied_to_same_owned_instance(self):
        cluster = object.__new__(Cluster)
        cluster.k, cluster.timeout = ["kubectl"], 60
        cluster.plan = {"save": {"argv": ["save"], "expected": "ok"}}
        gs = {"metadata": metadata("clone")}
        target = {"name": "clone", "checks": [{"claim": "clone-data", "argv": ["read"], "expected": "ok"}]}
        cluster.claims = lambda _: {"clone-data": "uid"}
        cluster.join = lambda _: "login success"
        cluster.server = lambda _: gs
        status = {"containerStatuses": [{"name": "game", "imageID": "image", "containerID": "container"}]}
        pods = iter([{"metadata": metadata("first"), "status": status}, {"metadata": metadata("replacement"), "status": status}])
        cluster.pod = lambda *_: next(pods)
        cluster.writer = lambda _: {"image": "image", "imageID": "image", "gameBuild": "marker:fixture"}
        with patch("canary.command", return_value="ok"):
            with self.assertRaisesRegex(Halt, "identity changed"):
                cluster.probe(target, gs, {"revision": "a"*64, "image": "image"})
