#!/usr/bin/env python3
"""Qualify simultaneous joins to existing sleeping GameServers in a staging cluster."""

import argparse
import concurrent.futures
import contextlib
import datetime
import json
import math
import re
import secrets
import shutil
import subprocess
import sys
import threading
import time
from urllib.parse import urlencode


SLEEP = "gameplane.local/idle-asleep-since"
REQUEST = "gameplane.local/idle-wake-requested"
ACK = "gameplane.local/idle-wake-completed"
OWNER = "operations.gameplane.local/owner"
NODE = "gameplane.local/hostport-node"
NODE_UID = "gameplane.local/hostport-node-uid"
DNS_LABEL = re.compile(r"[a-z0-9](?:[-a-z0-9]*[a-z0-9])?")


def validate(targets):
    if not isinstance(targets, list) or not 2 <= len(targets) <= 64:
        raise ValueError("supply 2–64 distinct sleepers")
    servers, endpoints = set(), set()
    for t in targets:
        fields = {"namespace", "name", "game", "addr", "protocol", "path", "adapter",
                  "clients", "objectiveSeconds", "deadlineSeconds", "attemptSeconds", "retrySeconds"}
        if set(t) - fields:
            raise ValueError("unrecognized target fields")
        for key in ("namespace", "name", "game"):
            if not DNS_LABEL.fullmatch(t[key]) or len(t[key]) > 63:
                raise ValueError(f"invalid {key}")
        key = (t["namespace"], t["name"])
        if key in servers or t["addr"] in endpoints or not t["addr"]:
            raise ValueError("each sleeper needs a distinct server and endpoint")
        servers.add(key)
        endpoints.add(t["addr"])
        if t["path"] not in ("Service", "Hostport") or t["protocol"] not in ("tcp", "udp"):
            raise ValueError("invalid endpoint path or protocol")
        if not t.get("adapter") and (t["protocol"] != "tcp" or t["game"] not in ("minecraft-java", "terraria")):
            raise ValueError("this game/protocol requires an entitled join client adapter")
        for field in ("clients", "objectiveSeconds", "deadlineSeconds", "attemptSeconds", "retrySeconds"):
            if type(t[field]) is not int or not 1 <= t[field] <= 1800:
                raise ValueError(f"invalid {field} for {key}")
        if max(t["objectiveSeconds"], t["attemptSeconds"]) > t["deadlineSeconds"]:
            raise ValueError("objective and attempt limit must fit the trial deadline")
    if sum(t["clients"] for t in targets) > 64:
        raise ValueError("at most 64 simultaneous clients")


def verdict(exit_code, output):
    records = [line for line in output.splitlines() if line.startswith("VERDICT\t")]
    if len(records) != 1:
        return False, "no single verdict"
    parts = records[0].split("\t", 3)
    if len(parts) != 4 or not parts[3].strip():
        return False, "missing evidence"
    if exit_code == 0 and parts[1:3] == ["PASS", "JOINED"]:
        return True, parts[3][:512]
    return False, " ".join(parts[1:3])[:80]


def measure_client(t, user, client, start, release):
    if not release.wait(timeout=t["deadlineSeconds"]):
        return {"joined": False, "elapsedMs": t["deadlineSeconds"] * 1000, "attempts": []}
    began = start[0]
    deadline = began + t["deadlineSeconds"]
    attempts = []
    while time.monotonic() < deadline:
        remaining = deadline - time.monotonic()
        timeout = min(t["attemptSeconds"], remaining)
        if timeout <= 0:
            break
        before = round((time.monotonic() - began) * 1000)
        # An adapter is a trusted staging executable. There is no shell. Its
        # credentials stay in its local environment, outside the plan/report.
        argv = [t.get("adapter") or client, "-game", t["game"], "-addr", t["addr"],
                "-user", user, "-deadline", f"{max(1, int(timeout * 1000))}ms"]
        try:
            proc = subprocess.run(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                  text=True, timeout=timeout, check=False)
            joined, detail = verdict(proc.returncode, proc.stdout)
        except subprocess.TimeoutExpired:
            joined, detail = False, "attempt timed out"
        elapsed = round((time.monotonic() - began) * 1000)
        attempts.append({"startMs": before, "endMs": elapsed, "evidence": detail})
        if joined:
            return {"joined": True, "elapsedMs": elapsed, "attempts": attempts}
        time.sleep(max(0, min(t["retrySeconds"], deadline - time.monotonic())))
    return {"joined": False, "elapsedMs": round((time.monotonic() - began) * 1000), "attempts": attempts}


def summary(results, objective):
    elapsed = sorted(r["elapsedMs"] for r in results if r["joined"])
    def percentile(p):
        return elapsed[math.ceil(p * len(elapsed)) - 1] if elapsed else None
    return {"clients": len(results), "joined": len(elapsed),
            "withinObjective": sum(ms <= objective * 1000 for ms in elapsed),
            "retries": sum(max(0, len(r["attempts"]) - 1) for r in results),
            "firstSuccessfulJoinMs": elapsed[0] if elapsed else None,
            "p95JoinedMs": percentile(.95), "p99JoinedMs": percentile(.99)}


class Cluster:
    def __init__(self, context, kind_node=None):
        self.prefix = ["kubectl", "--context", context, "--request-timeout=15s"]
        self.kind_node = kind_node
        if kind_node:
            label = subprocess.check_output(["docker", "inspect", "--format",
                '{{index .Config.Labels "io.x-k8s.kind.cluster"}}', kind_node], text=True).strip()
            if not label or context != "kind-" + label:
                raise ValueError("pressure sampler requires a node container from the selected kind cluster")

    def text(self, *args, timeout=20):
        return subprocess.run([*self.prefix, *args], check=True, capture_output=True,
                              text=True, timeout=timeout).stdout

    def get(self, t, kind, name):
        return json.loads(self.text("get", kind, name, "-n", t["namespace"], "-o", "json"))

    def pods_url(self, target, **query):
        query["fieldSelector"] = "metadata.name=" + target["name"] + "-0"
        return f"/api/v1/namespaces/{target['namespace']}/pods?{urlencode(query)}"

    def pod_list(self, target):
        # kubectl get -o json can synthesize a List with an empty resourceVersion.
        pods = json.loads(self.text("get", "--raw", self.pods_url(target)))
        if not pods["metadata"].get("resourceVersion"):
            raise ValueError("Pod list has no resourceVersion for the wake watch")
        return pods

    def watch_pods(self, target, base, finished):
        cursor, events = base["podRV"], []
        while True:
            final = finished.is_set()
            # Even when no game Pod exists for a long time, advance the watch
            # past this list after replay, before the old cursor expires.
            boundary = self.pod_list(target)["metadata"]["resourceVersion"]
            raw = self.text("get", "--raw", self.pods_url(target, watch="true",
                            timeoutSeconds=1 if final else 8, resourceVersion=cursor))
            batch = [json.loads(line) for line in raw.splitlines()]
            if any(e["type"] not in ("ADDED", "MODIFIED", "DELETED", "BOOKMARK") for e in batch):
                raise ValueError("incomplete Kubernetes Pod watch")
            events.extend(batch)
            if final:
                return events
            cursor = batch[-1]["object"]["metadata"]["resourceVersion"] if batch else boundary

    def wait_ready(self, targets, seconds=60):
        """Wait until every target's game Pod is Ready, or the time is up."""
        deadline = time.monotonic() + seconds
        waiting = list(targets)
        while True:
            waiting = [t for t in waiting if not any(
                cond["type"] == "Ready" and cond["status"] == "True"
                for pod in self.pod_list(t)["items"]
                for cond in pod.get("status", {}).get("conditions", []))]
            if not waiting or time.monotonic() >= deadline:
                return
            time.sleep(1)

    def baseline(self, t):
        gs = self.get(t, "gameserver", t["name"])
        annotations = gs["metadata"].get("annotations", {})
        spec = gs["spec"]
        if (not annotations.get(SLEEP) or spec.get("suspend") or annotations.get(OWNER)
                or annotations.get(REQUEST) != annotations.get(ACK)
                or not spec.get("idle", {}).get("wakeOnConnect")):
            raise ValueError(f"{t['name']} is not an unowned, armed sleeper")
        hostport = spec.get("networking", {}).get("expose") == "Hostport"
        if hostport != (t["path"] == "Hostport"):
            raise ValueError(f"{t['name']} endpoint path disagrees with spec")
        node = None
        if hostport:
            node = {"name": annotations[NODE], "uid": annotations[NODE_UID]}
            if self.get(t, "node", node["name"])["metadata"]["uid"] != node["uid"]:
                raise ValueError("Hostport node identity changed before trial")
        sts = self.get(t, "statefulset", t["name"])
        waker = self.get(t, "deployment", t["name"] + "-waker")
        for child in (sts, waker):
            if not any(ref.get("controller") and ref["uid"] == gs["metadata"]["uid"]
                       for ref in child["metadata"].get("ownerReferences", [])):
                raise ValueError(f"{t['name']} workload belongs to a different GameServer")
        pods = self.pod_list(t)
        if (sts["spec"].get("replicas") != 0 or pods["items"] or
                waker.get("status", {}).get("readyReplicas", 0) != 1):
            raise ValueError(f"{t['name']} requires zero game Pods and one ready sentinel")
        return {"gameUID": gs["metadata"]["uid"], "statefulSetUID": sts["metadata"]["uid"],
                "previousWake": annotations.get(REQUEST), "podRV": pods["metadata"]["resourceVersion"],
                "hostportNode": node}

    def observation(self, target, base):
        gs = self.get(target, "gameserver", target["name"])
        annotations = gs["metadata"].get("annotations", {})
        token = annotations.get(REQUEST)
        return {"wakeRequested": bool(token and token != base["previousWake"]),
                "wakeAcknowledged": bool(token and token != base["previousWake"] and token == annotations.get(ACK)),
                "phase": gs.get("status", {}).get("phase"),
                "idleReason": (gs.get("status", {}).get("idle") or {}).get("reason"),
                "asleep": bool(annotations.get(SLEEP))}

    def recovery(self, target, base, events, expect_withdrawal=False, expected_exit=None):
        gs = self.get(target, "gameserver", target["name"])
        ann = gs["metadata"].get("annotations", {})
        pods = {}
        for event in events:
            typ, pod = event["type"], event["object"]
            if typ == "BOOKMARK":
                continue
            if typ not in ("ADDED", "MODIFIED", "DELETED"):
                raise ValueError("incomplete Kubernetes Pod watch")
            if not any(ref["uid"] == base["statefulSetUID"] and ref.get("controller")
                       for ref in pod["metadata"].get("ownerReferences", [])):
                raise ValueError("game Pod owner changed")
            uid = pod["metadata"]["uid"]
            container = next((c for c in pod.get("status", {}).get("containerStatuses", []) if c["name"] == "game"), {})
            seen = pods.setdefault(uid, {"node": None, "restarts": 0, "previousExitCode": None,
                                         "unschedulable": False, "parkingGate": False, "firstReadyAt": None})
            seen["parkingGate"] |= any(gate["name"] == "gameplane.local/wake-start-withdrawing"
                                       for gate in pod["spec"].get("schedulingGates", []))
            seen["node"] = seen["node"] or pod["spec"].get("nodeName")
            seen["restarts"] = max(container.get("restartCount", 0), seen["restarts"])
            if exited := container.get("lastState", {}).get("terminated"):
                seen["previousExitCode"] = exited["exitCode"]
            seen["deleted"] = typ == "DELETED"
            seen["terminating"] = bool(pod["metadata"].get("deletionTimestamp"))
            for cond in pod.get("status", {}).get("conditions", []):
                if cond["type"] == "PodScheduled" and cond["status"] == "False" and cond.get("reason") == "Unschedulable":
                    seen["unschedulable"] = True
                if cond["type"] == "Ready" and cond["status"] == "True" and not seen["firstReadyAt"]:
                    seen["firstReadyAt"] = cond["lastTransitionTime"]
        withdrawn = {uid for uid, p in pods.items() if p["deleted"] and (p["unschedulable"] or p["parkingGate"]) and
                     not p["node"] and not p["firstReadyAt"] and not p["restarts"]}
        retained = [p for uid, p in pods.items() if uid not in withdrawn]
        good = (gs["metadata"]["uid"] == base["gameUID"] and not gs["spec"].get("suspend")
                and not ann.get(OWNER) and not ann.get(SLEEP) and ann.get(REQUEST)
                and ann[REQUEST] != base["previousWake"] and ann[REQUEST] == ann.get(ACK)
                and bool(withdrawn) == expect_withdrawal
                and sum(pods[uid]["unschedulable"] for uid in withdrawn) == int(expect_withdrawal) and len(retained) == 1
                and all(p["restarts"] == int(expected_exit is not None) and p["previousExitCode"] == expected_exit
                        and not p["deleted"] and not p["terminating"] for p in retained))
        if node := base.get("hostportNode"):
            good = (good and ann.get(NODE) == node["name"] and ann.get(NODE_UID) == node["uid"]
                    and self.get(target, "node", node["name"])["metadata"]["uid"] == node["uid"]
                    and all(p["node"] == node["name"] for p in retained))
        return {"acknowledged": ann.get(ACK), "requested": ann.get(REQUEST), "owner": bool(ann.get(OWNER)),
                "phase": gs.get("status", {}).get("phase"), "pods": pods, "withdrawnPodUIDs": sorted(withdrawn),
                "firstPodReadyAt": retained[0]["firstReadyAt"] if len(retained) == 1 else None, "passed": bool(good)}

    def sample(self):
        at = datetime.datetime.now(datetime.timezone.utc).isoformat()
        sample = {"at": at}
        if self.kind_node:
            probe = "for f in cpu.stat memory.current io.stat cpu.pressure memory.pressure io.pressure; do echo \"[$f]\"; cat /sys/fs/cgroup/$f || exit 1; done"
            sample["kindNodeCgroup"] = subprocess.check_output(
                ["docker", "exec", self.kind_node, "sh", "-ec", probe], text=True, timeout=5)
        try:
            nodes = json.loads(self.text("get", "--raw", "/apis/metrics.k8s.io/v1beta1/nodes"))
            sample["usage"] = [{"name": n["metadata"]["name"], "at": n["timestamp"],
                                "window": n["window"], "usage": n["usage"]} for n in nodes["items"]]
        except (subprocess.SubprocessError, ValueError, KeyError):
            sample["usageUnavailable"] = True
        try:
            nodes = json.loads(self.text("get", "nodes", "-o", "json"))
            sample["pressure"] = {n["metadata"]["name"]: {c["type"]: c["status"] for c in
                                  n["status"]["conditions"] if c["type"].endswith("Pressure")}
                                  for n in nodes["items"]}
        except (subprocess.SubprocessError, ValueError, KeyError):
            sample["pressureUnavailable"] = True
        return sample


def run(args, targets):
    validate(targets)
    for exe in {t.get("adapter") or args.client for t in targets}:
        if not shutil.which(exe):
            raise ValueError(f"missing executable: {exe}")
    cluster = Cluster(args.context, args.kind_node)
    bases = [cluster.baseline(t) for t in targets]
    names = {f"{t['namespace']}/{t['name']}" for t in targets}
    if args.lead_target and args.lead_target not in names:
        raise ValueError("lead target must be in the plan")
    if (args.expect_withdrawal or args.expect_lead_exit_code is not None) and not args.lead_target:
        raise ValueError("expected withdrawal or process restart requires a lead target")
    if args.expect_lead_exit_code is not None and not 1 <= args.expect_lead_exit_code <= 255:
        raise ValueError("expected game exit code must be between 1 and 255")
    restart = args.restart_operator.split("/") if args.restart_operator else None
    if restart and (len(restart) != 2 or not all(DNS_LABEL.fullmatch(s) for s in restart)):
        raise ValueError("operator must be namespace/deployment")
    report = {"context": args.context, "started": datetime.datetime.now(datetime.timezone.utc).isoformat(),
              "operatorRestart": "pending" if restart else "not requested",
              "nodeMetrics": [cluster.sample()], "targets": [], "errors": []}
    history = [[] for t in targets]
    release, followers, start = threading.Event(), threading.Event(), []
    clients = sum(t["clients"] for t in targets)
    prefix = "gp" + secrets.token_hex(4)
    finished = threading.Event()
    with concurrent.futures.ThreadPoolExecutor(max_workers=len(targets)) as watchers, contextlib.ExitStack() as cleanup, \
            concurrent.futures.ThreadPoolExecutor(max_workers=clients) as pool:
        cleanup.callback(finished.set)
        watches = [watchers.submit(cluster.watch_pods, t, b, finished) for t, b in zip(targets, bases)]
        groups = [[pool.submit(measure_client, t, f"{prefix}{i:02x}{j:02x}", args.client, start,
                               release if not args.lead_target or f"{t['namespace']}/{t['name']}" == args.lead_target else followers)
                   for j in range(t["clients"])] for i, t in enumerate(targets)]
        futures = [f for group in groups for f in group]
        report["releasedAt"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
        start.append(time.monotonic())
        release.set()
        while not all(f.done() for f in futures):
            waking = False
            for t, b, timeline in zip(targets, bases, history):
                try:
                    state = cluster.observation(t, b)
                    if not timeline or timeline[-1]["state"] != state:
                        timeline.append({"observedMs": round((time.monotonic() - start[0]) * 1000), "state": state})
                    waking |= state["wakeRequested"]
                    if not followers.is_set() and args.lead_target == f"{t['namespace']}/{t['name']}" and state["wakeAcknowledged"]:
                        if cluster.get(t, "statefulset", t["name"])["spec"].get("replicas") == 1:
                            followers.set()
                            report["followersReleasedMs"] = round((time.monotonic() - start[0]) * 1000)
                except (ValueError, subprocess.SubprocessError) as err:
                    report["errors"].append(f"{t['name']} observation: {err}")
            if (restart and report["operatorRestart"] == "pending" and waking and
                    (not args.lead_target or followers.is_set()) and not all(f.done() for f in futures)):
                try:
                    cluster.text("rollout", "restart", "deployment/" + restart[1], "-n", restart[0])
                    report["operatorRestart"] = {"deployment": args.restart_operator,
                                                 "requestedMs": round((time.monotonic() - start[0]) * 1000)}
                except subprocess.SubprocessError as err:
                    report["operatorRestart"] = "failed"
                    report["errors"].append(f"operator restart: {err}")
            concurrent.futures.wait(futures, timeout=2)
            report["nodeMetrics"].append(cluster.sample())
        if restart and isinstance(report["operatorRestart"], dict):
            try:
                cluster.text("--request-timeout=125s", "rollout", "status", "deployment/" + restart[1],
                             "-n", restart[0], "--timeout=120s", timeout=130)
            except subprocess.SubprocessError as err:
                report["errors"].append(f"operator recovery: {err}")
        # A game can accept players before its readiness probe passes. Keep the
        # watches open a little longer so they still record that transition.
        try:
            cluster.wait_ready(targets)
        except (subprocess.SubprocessError, ValueError, KeyError) as err:
            report["errors"].append(f"Pod readiness: {err}")
        finished.set()
        cohorts = {}
        for target, base, group, timeline, watch in zip(targets, bases, groups, history, watches):
            results = [f.result() for f in group]
            key = (target["game"], target["path"], target["protocol"], target["objectiveSeconds"])
            cohorts.setdefault(key, []).extend(results)
            try:
                lead = args.lead_target == f"{target['namespace']}/{target['name']}"
                recovery = cluster.recovery(target, base, watch.result(), expect_withdrawal=lead and args.expect_withdrawal,
                                            expected_exit=args.expect_lead_exit_code if lead else None)
                ready_at = recovery["firstPodReadyAt"]
                if ready_at:
                    ready = datetime.datetime.fromisoformat(ready_at.replace("Z", "+00:00"))
                    released = datetime.datetime.fromisoformat(report["releasedAt"])
                    recovery["firstPodReadyMs"] = round((ready - released).total_seconds() * 1000)
            except (subprocess.SubprocessError, ValueError, KeyError) as err:
                recovery = {"passed": False, "error": str(err)}
            report["targets"].append({"target": {k: v for k, v in target.items() if k != "adapter"},
                                      "baseline": base, "summary": summary(results, target["objectiveSeconds"]),
                                      "clients": results, "observations": timeline, "recovery": recovery})
            if not recovery.get("firstPodReadyAt"):
                report["errors"].append(f"{target['name']} has no recorded Pod Ready transition")
        report["cohorts"] = [{"game": g, "path": path, "protocol": proto, "objectiveSeconds": limit,
                              **summary(results, limit)} for (g, path, proto, limit), results in cohorts.items()]
    report["joinAndRecoveryPassed"] = (not report["errors"] and all(t["summary"]["withinObjective"] == t["summary"]["clients"] and
                            t["recovery"]["passed"] for t in report["targets"])
                        and (not restart or isinstance(report["operatorRestart"], dict)))
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--context", required=True)
    parser.add_argument("--plan", required=True)
    parser.add_argument("--client", default="join-once")
    parser.add_argument("--lead-target", metavar="NAMESPACE/GAME",
                        help="release the other clients after this game's first acknowledged scale-up")
    parser.add_argument("--expect-withdrawal", action="store_true",
                        help="require a deleted unscheduled attempt for the lead target")
    parser.add_argument("--expect-lead-exit-code", type=int, metavar="CODE",
                        help="require precisely one intentional game-container restart with this exit code on the lead target")
    parser.add_argument("--kind-node", help="collect CPU, memory and I/O counters and PSI from this disposable kind node")
    parser.add_argument("--restart-operator", metavar="NAMESPACE/DEPLOYMENT",
                        help="restart this operator after a wake arrives while clients are still joining")
    args = parser.parse_args()
    with open(args.plan, encoding="utf-8") as plan:
        report = run(args, json.load(plan))
    print(json.dumps(report, indent=2))
    return 0 if report["joinAndRecoveryPassed"] else 1


if __name__ == "__main__":
    sys.exit(main())
