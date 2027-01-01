#!/usr/bin/env python3
"""Propose long tests that fit this machine, or a named cluster, and run them.

It reads the free CPU, memory and disk, leaves out what does not fit, and runs
as many tests at the same time as there is room for. The times are estimates:
most come from CI runs on 4 CPUs, the others are guesses.

  make test-hardware                        show the plan, choose, run
  make test-hardware RUN=games,database     run these groups without questions
  make test-hardware RUN=all
  make test-hardware PLAN=1                 only show the plan
  make test-hardware RESUME=<folder>        the same choice again, without what passed
                                            with the same code, machine and settings

By default everything runs on kind clusters on this machine. A cluster that
exists is named by REMOTE_KUBECONFIG and REMOTE_CONTEXT (deploy/kind/target.sh)
and must be a disposable one. This file only plans: the tests are the scripts
all.sh, run.sh, cmd/scale-bench/run.sh and cmd/db-soak/run.sh.
"""
import argparse
import hashlib
import heapq
import json
import os
import platform
import re
import shutil
import signal
import subprocess
import sys
import time
from dataclasses import dataclass, field, replace
from datetime import datetime
from functools import lru_cache
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
GIB = 1024 ** 3

# suite of all.sh: (minutes, CPUs, GiB of memory, things only one test can hold).
# Minutes: a CI run on 4 CPUs. CPUs and memory: estimates from the cluster's size.
SUITES = {
    "monitoring": (10, 3, 6), "network-isolation": (13, 3, 6),
    "operator": (14, 4, 6, "addresses"), "wake-hostport": (4, 2, 5),
    "management-placement": (10, 3, 6), "backup-preparation": (7, 3, 6),
    "backup-archives": (7, 2, 5), "api-auth": (5, 2, 5), "api-roles": (4, 2, 5),
    "api-rbac": (4, 2, 5), "api-agent": (6, 2, 5), "api-mods": (4, 2, 5),
    "telemetry": (24, 2, 5), "optional-components": (8, 2, 5), "recovery": (4, 2, 5),
    "standalone": (4, 2, 5), "restricted-workloads": (15, 2, 5), "sftp": (4, 2, 5),
    "themes": (4, 2, 5), "dns": (7, 2, 6, "addresses"), "bundled-db": (36, 4, 9),
    "bundled-db-single": (4, 2, 6), "features-servers": (6, 3, 7),
    "features-content": (15, 2, 6), "features-network": (17, 3, 6, "addresses"),
    "features-alerts": (11, 2, 6), "features-access": (9, 3, 7),
    "features-clusters": (8, 4, 9, "port 8080"), "features-storage": (5, 2, 5),
    "multicluster": (18, 4, 9), "upgrade": (7, 2, 5), "upgrade-split": (15, 2, 6),
    "upgrade-first-release": (10, 2, 6),
    "addons": (30, 3, 6),
    "postgres": (25, 3, 7), "capture-overhead": (13, 4, 6),
    "web-live": (21, 3, 7, "dashboard"), "dr-drill": (9, 3, 8),
    "compose": (7, 2, 3, "port 8080"), "helm-lint": (2, 1, 1),
    "telemetry-default": (1, 1, 1), "dev-loop": (20, 3, 7, "dashboard", "port 8080"),
}
SUITE_DEFAULT = (15, 2, 6)
CLUSTER_MEM, CLUSTER_DISK = 3, 12  # GiB of an empty test cluster with the images
GAME_MINUTES = {
    "TestColdWakeFleet_ConcurrentJoins": 10, "TestGameServer_FactorioBot_Joined": 8,
    "TestGameServer_GarrysModBot_Joined": 15, "TestGameServer_MinecraftJavaBot_Joined": 10,
    "TestGameServer_ProjectZomboidBot_Joined": 9, "TestGameServer_TerrariaBot_Joined": 8,
}
# A game test that needs an account, and the setting that holds it.
GAME_ACCOUNT = {"TestGameServer_UnturnedBot_Query": "GAMEPLANE_E2E_UNTURNED_GSLT"}
GAMES_BY_HAND = ["TestGameServer_Modpack_FTBInstall"]  # in no bucket of buckets.sh
GROUPS = {
    "features": "every feature of FEATURES.md, as in a full CI run",
    "games": "game servers with a real client, also the big games CI leaves out",
    "scale": "response times of the panel with more and more servers",
    "stability": "hours of load, console sessions and restarts",
    "database": "a day of failures of the 3-copy PostgreSQL database",
}


@dataclass
class Capacity:
    cpu: float
    mem: float  # GiB
    disk: float  # GiB
    where: str = ""
    clusters: int = 1000  # kind clusters at the same time
    amd64: bool = True
    nodes: list = field(default_factory=list)  # free (CPU, GiB) of each node of a named cluster
    notes: list = field(default_factory=list)
    target: str = ""  # which machine or cluster this is, and its size


@dataclass
class Job:
    name: str
    group: str
    minutes: float
    cpu: float
    mem: float
    disk: float
    command: list = field(default_factory=list)
    env: dict = field(default_factory=dict)
    locks: frozenset = frozenset()
    fixed: bool = False  # lasts as long as asked, also on a slow machine
    alone: bool = False  # measures speed, so nothing may run beside it
    cleanup: list = field(default_factory=list)  # after a stop: the command could not do it
    tested: dict = field(default_factory=dict)  # what a result of this job is about


# ---- what is free ----

def output(*command, env=None):
    done = subprocess.run(command, capture_output=True, text=True, timeout=120, env=env)
    if done.returncode:
        raise SystemExit(f"{' '.join(command[:4])} failed: {done.stderr.strip()[-400:]}")
    return done.stdout


def read_number(path):
    try:
        return int(Path(path).read_text().split()[0])
    except (OSError, ValueError, IndexError):
        return None


def free_memory():
    """GiB this machine can still give to programs, or None when it does not say."""
    try:
        found = re.search(r"^MemAvailable:\s+(\d+) kB", Path("/proc/meminfo").read_text(), re.M)
    except OSError:
        return None
    return int(found[1]) / 1024 ** 2 if found else None


def local_capacity():
    info = json.loads(output("docker", "info", "--format", "{{json .}}"))
    cpus, mem, notes = info["NCPU"], info["MemTotal"] / GIB, []
    total = mem
    # With Docker Desktop, Docker's own machine is the limit, not this one.
    same_machine = free_memory() is not None and info.get("Name") == platform.node()
    if same_machine:
        mem = min(mem, free_memory())
        cpus = max(1, cpus - round(os.getloadavg()[1]))
    root = Path(info.get("DockerRootDir", "/"))
    while not root.exists():
        root = root.parent
    disk = shutil.disk_usage(root if same_machine else REPO).free / GIB
    clusters = 1000
    limit = read_number("/proc/sys/fs/inotify/max_user_instances")
    if same_machine and limit is not None and limit < 512:
        clusters = 2
        notes.append(
            f"Linux allows {limit} file watchers, enough for 2 clusters at a time. For more:\n"
            "  sudo sysctl fs.inotify.max_user_instances=1024 fs.inotify.max_user_watches=1048576")
    return Capacity(
        cpu=cpus, mem=usable(mem), disk=usable(disk), clusters=clusters, notes=notes,
        amd64=info.get("Architecture") in ("x86_64", "amd64"),
        target=f"{info.get('Name')} {info.get('ID', '')}: {info['NCPU']} CPUs, {total:.0f} GiB, {info.get('Architecture')}",
        where=f"this machine: {cpus} of {info['NCPU']} CPUs, {mem:.0f} of {total:.0f} GiB memory "
              f"and {disk:.0f} GiB disk are free")


def usable(amount):
    """Keep a tenth, and at least 2 GiB, for everything else."""
    return max(0, amount - max(2, amount / 10))


UNITS = {"": 1, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "m": 1e-3,
         "Ki": 2 ** 10, "Mi": 2 ** 20, "Gi": 2 ** 30, "Ti": 2 ** 40}


def quantity(text):
    number, unit = re.fullmatch(r"([\d.]+)([a-zA-Z]*)", str(text)).groups()
    return float(number) * UNITS[unit]


def requests(pod, kind):
    """What a Pod reserves: its containers together, or its largest init container."""
    def asked(container):
        return quantity(container.get("resources", {}).get("requests", {}).get(kind, 0))
    spec = pod["spec"]
    first = spec.get("initContainers", [])
    always = sum(asked(c) for c in first if c.get("restartPolicy") == "Always")
    return max(always + sum(asked(c) for c in spec["containers"]), max(map(asked, first), default=0))


def remote_capacity(kubeconfig, context):
    if not (kubeconfig and context):
        raise SystemExit("name the cluster with both REMOTE_KUBECONFIG and REMOTE_CONTEXT")
    if not Path(kubeconfig).is_file():
        raise SystemExit(f"no such kubeconfig: {kubeconfig}")
    kubectl = ["kubectl", "--kubeconfig", kubeconfig, "--context", context]
    nodes = json.loads(output(*kubectl, "get", "nodes", "-o", "json"))["items"]
    pods = json.loads(output(*kubectl, "get", "pods", "--all-namespaces", "-o", "json"))["items"]
    free, disk, notes, amd64, target = [], 0, [], True, []
    for node in nodes:
        name = node["metadata"]["name"]
        ready = any(c["type"] == "Ready" and c["status"] == "True" for c in node["status"]["conditions"])
        closed = node["spec"].get("unschedulable") or any(
            t["effect"] != "PreferNoSchedule" for t in node["spec"].get("taints", []))
        if closed or not ready or node["metadata"].get("labels", {}).get("type") == "kwok":
            continue
        amd64 = amd64 and node["status"]["nodeInfo"]["architecture"] == "amd64"
        size = node["status"]["allocatable"]
        target.append(f"{name} {node['metadata'].get('uid', '')}: {quantity(size['cpu']):g} CPUs, "
                      f"{quantity(size['memory']) / GIB:.0f} GiB")
        mine = [p for p in pods if p["spec"].get("nodeName") == name
                and p["status"].get("phase") not in ("Succeeded", "Failed")]
        cpu = quantity(node["status"]["allocatable"]["cpu"]) - sum(requests(p, "cpu") for p in mine)
        mem = quantity(node["status"]["allocatable"]["memory"]) - sum(requests(p, "memory") for p in mine)
        try:
            real = json.loads(output(*kubectl, "get", "--raw", f"/api/v1/nodes/{name}/proxy/stats/summary"))["node"]
            mem = min(mem, real["memory"]["availableBytes"])
            disk += real["fs"]["availableBytes"] / GIB
        except (SystemExit, KeyError):
            notes.append(f"node {name} does not tell its real use; the plan uses what its Pods reserve")
            disk += quantity(node["status"]["allocatable"].get("ephemeral-storage", 0)) / GIB
        free.append((max(0, cpu), usable(mem / GIB)))
    if not free:
        raise SystemExit(f"no node of {context} takes new Pods")
    notes.append("disk is counted on the nodes; storage on a server of its own is not seen")
    return Capacity(
        cpu=sum(c for c, _ in free), mem=sum(m for _, m in free), disk=usable(disk),
        nodes=free, notes=notes, amd64=amd64, target="; ".join(sorted(target)),
        where=f"cluster {context}: {len(free)} nodes with {sum(c for c, _ in free):.0f} CPUs, "
              f"{sum(m for _, m in free):.0f} GiB memory and {disk:.0f} GiB disk free")


# ---- what can run ----

def game_tests():
    """Each game test of the suite: its game and what its server needs."""
    needs, tests = {}, {}
    for path in sorted(HERE.glob("*_test.go")):
        text = path.read_text(encoding="utf-8")
        found = re.findall(r'^func (Test\w+)\(t \*testing\.T\) \{\n(?:(?!^\}).*\n)*?\s*skipUnlessGameInScope\(t, "([^"]+)"\)',
                           text, re.M)
        values = {key: re.search(key + r':\s*"([^"]+)"', text)
                  for key in ("ReqCPU", "ReqMem", "LimMem", "StorageSize")}
        need = None
        if all(values.values()):
            cpu, request, limit, storage = (quantity(values[k][1]) for k in values)
            # Between what the server reserves and the most it may take.
            need = (cpu, min(limit, request * 1.5) / GIB, storage / GIB)
        for test, game in found:
            tests[test] = (game, need)
            if need:
                needs[game] = tuple(map(max, need, needs.get(game, need)))
    return {test: (game, need or needs.get(game, (2, 6, 20))) for test, (game, need) in tests.items()}


@lru_cache(None)
def bucket(name):
    text = output(str(HERE / "buckets.sh"), "regex", name).strip()
    return text[2:-2].split("|")


def game_minutes(test, storage):
    # Unmeasured games: ten minutes to start and join, one for each GiB to download.
    return GAME_MINUTES.get(test, 5 if test in bucket("bot-fast") else 10 + storage)


def fits_nodes(needs, nodes):
    """Put every need on one node, the largest first."""
    room = [list(node) for node in nodes]
    for cpu, mem in sorted(needs, key=lambda n: -n[1]):
        spot = next((node for node in room if node[0] >= cpu and node[1] >= mem), None)
        if spot is None:
            return False
        spot[0] -= cpu
        spot[1] -= mem
    return True


def scale_steps(capacity):
    if capacity.cpu >= 8 and capacity.mem >= 24:
        return "10,50,100,250,500"
    return "10,50,100" if capacity.cpu >= 4 else "10,50"


def duration_minutes(text):
    found = re.fullmatch(r"(?:(\d+)h)?(?:(\d+)m)?", text)
    if not text or not found:
        raise SystemExit(f"write a duration like 4h or 90m, not {text}")
    return int(found[1] or 0) * 60 + int(found[2] or 0)


def shell(*steps, always=""):
    """One command that runs the steps, then `always`, and keeps the first failure."""
    status = "status=$?; " + (f"{always} || exit $((status ? status : 1)); " if always else "")
    return ["bash", "-c", f"({' && '.join(steps)}); {status}exit $status"]


def catalog(capacity, args):
    """Every job, and the tests that cannot run here with the reason."""
    jobs, left_out = [], []
    remote = bool(capacity.nodes)
    env = {"REMOTE_KUBECONFIG": args.kubeconfig, "REMOTE_CONTEXT": args.context}
    e2e_down = "deploy/kind/e2e.sh down"
    out = "$HARDWARE_OUT"
    held = frozenset({"install"}) if remote else frozenset()  # one Gameplane for each cluster

    if remote:
        jobs.append(Job("features", "features", 130, 2, 4, CLUSTER_DISK, env=env, locks=held,
                        command=shell("test/e2e/run.sh suite", always=e2e_down), cleanup=e2e_down.split()))
    else:
        for suite in output(str(HERE / "all.sh"), "list").split():
            if suite == "games":
                continue  # each game is a job of its own
            minutes, cpu, mem, *locks = SUITES.get(suite, SUITE_DEFAULT)
            disk = CLUSTER_DISK * (2 if mem >= 8 else 1) if mem > 1 else 1
            jobs.append(Job(suite, "features", minutes, cpu, mem, disk, locks=frozenset(locks),
                            command=["test/e2e/all.sh", suite]))

    known = game_tests()
    wanted = bucket("bot-fast") + bucket("bot-heavy") + GAMES_BY_HAND
    if remote:  # run.sh knows the join tests only
        wanted = [t for t in wanted if t in known and re.search(r"^TestGameServer_.*Bot_(Joined|Query)$", t)]
    games = []
    for test in wanted:
        game, (cpu, mem, storage) = known.get(test, ("minecraft-java", (1, 3, 4)))
        reason = None
        if not capacity.amd64:
            reason = "the game images are tested on amd64 only"
        elif test in GAME_ACCOUNT and not os.environ.get(GAME_ACCOUNT[test]):
            reason = f"needs an account in {GAME_ACCOUNT[test]}"
        elif remote and not fits_nodes([(cpu, mem)], capacity.nodes):
            reason = f"needs {cpu:g} CPUs and {mem:.0f} GiB memory on one node"
        if reason:
            left_out.append((test, reason))
            continue
        # A cluster of its own on kind, the shared one otherwise.
        extra = (0, 0, 2) if remote else (1, CLUSTER_MEM, CLUSTER_DISK)
        games.append((game, Job(test, "games", game_minutes(test, storage), cpu + extra[0], mem + extra[1],
                                storage + extra[2], command=["test/e2e/all.sh", f"test:{test}"])))
    if remote:
        jobs += remote_games(games, capacity, env, held, e2e_down, left_out)
    else:
        jobs += [job for _, job in games]

    bench = "test/e2e/cmd/scale-bench/run.sh"
    steps = args.steps or scale_steps(capacity)
    count = len(steps.split(","))
    jobs.append(Job(
        "scale", "scale", 20 + 10 * count + int(steps.split(",")[-1]) / 20, 4, 6, CLUSTER_DISK,
        env={**env, "SCALE_BENCH_CLUSTER": "gameplane-hw-scale", "SCALE_BENCH_OUT": f"{out}/scale"},
        command=shell(f"{bench} up", f"{bench} run --label hardware --steps {steps}", always=f"{bench} down"),
        locks=held, alone=True, cleanup=[bench, "down"]))
    big = capacity.cpu >= 8 and capacity.mem >= 24
    servers, real = (100, 8) if big else (25, 2)
    jobs.append(Job(
        f"stability-{args.stability}", "stability", duration_minutes(args.stability) + 20, 4, 6, CLUSTER_DISK,
        env={**env, "SCALE_BENCH_CLUSTER": "gameplane-hw-stability", "SCALE_BENCH_OUT": f"{out}/stability"},
        command=shell(f"{bench} up",
                      f"{bench} run --label hardware --soak {args.stability} "
                      f"--soak-servers {servers} --real-servers {real}", always=f"{bench} down"),
        locks=held, fixed=True, cleanup=[bench, "down"]))
    soak = "test/e2e/cmd/db-soak/run.sh"
    if args.database_commit:
        jobs.append(Job(
            f"database-{args.database}", "database", duration_minutes(args.database) + 20, 2, 6, 25,
            env={**env, "DB_SOAK_CLUSTER": "gameplane-hw-database"},
            command=shell(f"{soak} start {args.database} {args.database_commit}", f"{soak} wait",
                          always=f"{soak} down"), fixed=True, cleanup=[soak, "down"]))
    else:
        left_out.append(("database", "found no commit of master in this checkout: git fetch origin master"))

    fitting = []
    for job in jobs:
        lacks = [f"{need:.0f} GiB {what}" for need, have, what in
                 ((job.mem, capacity.mem, "memory"), (job.disk, capacity.disk, "disk")) if need > have]
        if lacks:
            left_out.append((job.name, "needs " + " and ".join(lacks)))
        else:
            fitting.append(job)
    return fitting, left_out


def remote_games(games, capacity, env, held, down, left_out):
    """One job for all games of a named cluster: they share its Gameplane."""
    chosen = []
    for game, job in games:
        if job.disk > capacity.disk:
            left_out.append((job.name, f"needs {job.disk:.0f} GiB disk"))
        else:
            chosen.append((game, job))
    if not chosen:
        return []
    # As many at a time as fit when the largest ones meet.
    largest = sorted((job for _, job in chosen), key=lambda j: -j.mem)
    disks = sorted((job.disk for _, job in chosen), reverse=True)
    lanes = 1
    while lanes < min(len(chosen), 12) and sum(disks[:lanes + 1]) <= capacity.disk and fits_nodes(
            [(j.cpu, j.mem) for j in largest[:lanes + 1]], capacity.nodes):
        lanes += 1
    minutes = simulate([replace(j, cpu=1, mem=0, disk=0) for _, j in chosen], Capacity(lanes, 1, 1))
    names = ",".join(sorted({game for game, _ in chosen}))
    return [Job(f"games ({len(chosen)} tests, {lanes} at a time)", "games", minutes + 15,
                min(capacity.cpu, sum(j.cpu for j in largest[:lanes])),
                min(capacity.mem, sum(j.mem for j in largest[:lanes])), sum(disks[:lanes]),
                env={**env, "JOIN_JOBS": str(lanes), "JOIN_QUERY": "1", "JOIN_OUT": "$HARDWARE_OUT/games"},
                locks=held, command=shell(f"test/e2e/run.sh join {names}", always=down), cleanup=down.split())]


# ---- in which order, and how long ----

def ordered(jobs):
    """What needs the machine for itself first, then the longest."""
    return sorted(jobs, key=lambda j: (not j.alone, -j.minutes, j.name))


def next_job(waiting, running, capacity):
    """The first waiting job that has room beside the running ones."""
    if any(job.alone for job in running):
        return None
    for job in waiting:
        if not running:
            return job
        if job.alone or len(running) >= capacity.clusters:
            continue
        if any(job.locks & other.locks for other in running):
            continue
        if all(getattr(job, k) + sum(getattr(r, k) for r in running) <= getattr(capacity, k)
               for k in ("cpu", "mem", "disk")):
            return job
    return None


def minutes_on(job, capacity):
    """With fewer CPUs than it wants, a job takes longer in proportion."""
    return job.minutes if job.fixed else job.minutes * max(1, job.cpu / capacity.cpu)


def simulate(jobs, capacity):
    """Minutes that all jobs take together, by the rule the real run follows."""
    waiting, running, now = ordered(jobs), [], 0
    while waiting or running:
        job = next_job(waiting, [r[2] for r in running], capacity)
        if job:
            waiting.remove(job)
            heapq.heappush(running, (now + minutes_on(job, capacity), job.name, job))
        else:
            now = heapq.heappop(running)[0]
    return now


def human(minutes):
    if minutes < 90:
        return f"{max(5, round(minutes / 5) * 5)} min"
    return f"{minutes / 60:.1f} h".replace(".0 h", " h")


def clock(minutes):
    """A measured time, such as 0:07 or 4:20 (hours and minutes)."""
    return f"{int(minutes // 60)}:{int(minutes % 60):02d}"


def cpu_table(jobs, capacity):
    """The estimate with other numbers of CPUs, and with everything doubled."""
    counts = [n for n in (1, 2, 4, 8, 16, 32, 64) if n < capacity.cpu]
    rows = [(f"{n} CPU{'s' if n > 1 else ''}", simulate(jobs, replace(capacity, cpu=n))) for n in counts]
    rows.append((f"{capacity.cpu:.0f} CPUs, as now", simulate(jobs, capacity)))
    rows.append(("twice the CPUs, memory and disk", simulate(jobs, replace(
        capacity, cpu=capacity.cpu * 2, mem=capacity.mem * 2, disk=capacity.disk * 2))))
    return rows


def show_plan(jobs, left_out, capacity):
    print(f"\nFree on {capacity.where}.")
    for note in capacity.notes:
        print(f"Note: {note}")
    print(f"\n   {'group':<10} {'tests':>5}  {'time':>7}  what it is")
    for number, (group, text) in enumerate(GROUPS.items(), 1):
        mine = [job for job in jobs if job.group == group]
        time_text = human(simulate(mine, capacity)) if mine else "-"
        print(f"{number}. {group:<10} {len(mine):>5}  {time_text:>7}  {text}")
    if left_out:
        print("\nNot possible here:")
        for name, reason in left_out:
            print(f"  {name}: {reason}")


def show_time(jobs, capacity):
    print("\nAbout how long the choice takes. This is theory: it adds up estimates, building\n"
          "the images comes on top, and downloads depend on your connection.")
    work = [job for job in jobs if not job.fixed]
    both = bool(work) and len(work) < len(jobs)
    short = cpu_table(work, capacity) if both else []
    if both:
        fixed = " and ".join(job.name for job in jobs if job.fixed)
        print(f"  {'':<32} {'all':>8}  without {fixed}")
    for row, (label, minutes) in enumerate(cpu_table(jobs, capacity)):
        print(f"  {label:<32} {human(minutes):>8}" + (f"  {human(short[row][1])}" if both else ""))


def choose(text):
    groups = list(GROUPS)
    if text in ("", "all"):
        return groups
    chosen = []
    for part in re.split(r"[,\s]+", text.strip(" ,")):
        name = groups[int(part) - 1] if part.isdigit() and 1 <= int(part) <= len(groups) else part
        if name not in groups:
            raise ValueError(f"no group {part}. Groups: {', '.join(groups)}")
        chosen.append(name)
    return chosen


# ---- what a result is worth ----

def file_hash(path):
    return hashlib.sha256(path.read_bytes()).digest() if os.path.isfile(path) else b""


def inherited():
    """A hash of the settings the tests read from the environment, and of the files they name.

    Only a hash, because some of them are account tokens."""
    settings = hashlib.sha256()
    for name, value in sorted(os.environ.items()):
        if name.startswith(("GAMEPLANE_", "SCALE_BENCH_", "DB_SOAK_", "DR_", "JOIN_")):
            settings.update(f"{name}={value}\0".encode("utf-8", "surrogateescape") + file_hash(REPO / value))
    return settings.hexdigest()


def checkout():
    """The commit, and a hash of what differs from it."""
    def git(*command, folder=REPO):
        return subprocess.run(["git", "-C", str(folder), *command], capture_output=True, check=True).stdout

    def names(*command, folder=REPO):
        return [os.fsdecode(name) for name in git("ls-files", "-z", *command, folder=folder).split(b"\0") if name]
    commit = git("rev-parse", "HEAD").decode().strip()
    changes = hashlib.sha256(git("diff", "HEAD", "--binary", "--no-ext-diff", "--submodule=diff"))
    # The diff has no new files, neither here nor in a submodule (mode 160000).
    submodules = [REPO / entry.split("\t", 1)[1] for entry in names("--stage") if entry.startswith("160000 ")]
    for folder in [REPO, *(path for path in submodules if (path / ".git").exists())]:
        for name in names("--others", "--exclude-standard", folder=folder):
            path = folder / name
            changes.update(os.fsencode(path.relative_to(REPO)) + b"\0" + file_hash(path))
    clean = changes.digest() == hashlib.sha256().digest()
    return commit if clean else f"{commit} with changes {changes.hexdigest()[:12]}"


def describe(jobs, code, target):
    """Write on each job what its result will be about."""
    settings = inherited()
    for job in jobs:
        job.tested = {"code": code, "target": target, "command": job.command, "env": job.env,
                      "inherited": settings}


def still_valid(results, jobs, code, target):
    """The earlier results that speak of this code, this machine and these settings."""
    now = {job.name: job.tested for job in jobs}
    valid = {}
    for name, result in results.items():
        tested = result.get("tested", {})
        if tested.get("code") != code:
            reason = "the code changed"
        elif tested.get("target") != target:
            reason = "the machine or cluster changed"
        elif tested != now.get(name, tested):
            reason = "the settings changed"
        else:
            valid[name] = result
            continue
        print(f"The earlier result of {name} does not count: {reason}.")
    return valid


# ---- run it ----

def start(job, number, out):
    folder = out / re.sub(r"[^\w.-]+", "-", job.name).strip("-")
    # A second try gets a new folder: all.sh does not mix the logs of two runs.
    attempt = 1
    while folder.exists():
        attempt += 1
        folder = folder.with_name(f"{folder.name.split('.try')[0]}.try{attempt}")
    folder.mkdir()
    env = job_env(job, number, folder)
    with open(folder / "output.log", "w", encoding="utf-8") as log:
        return folder, env, subprocess.Popen(job.command, cwd=REPO, env=env, stdin=subprocess.DEVNULL,
                                             stdout=log, stderr=subprocess.STDOUT, start_new_session=True)


def job_env(job, number, folder):
    env = {**os.environ, **{k: v.replace("$HARDWARE_OUT", str(folder)) for k, v in job.env.items()},
           "ALL_OUT": str(folder / "suite"), "ALL_NAME": f"gameplane-hw-{number}", "ALL_PREPARED": "1",
           # A kubeconfig of its own: no test selects a cluster in the user's.
           "KUBECONFIG": str(folder / "kubeconfig")}
    env.pop("GAMES", None)
    return env


def stop(job, process, env):
    """Ask the test to stop, insist after five minutes, and remove what it installed."""
    for sign, wait in ((signal.SIGTERM, 300), (signal.SIGKILL, 10)):
        try:
            os.killpg(process.pid, sign)
            process.wait(wait)
            break
        except ProcessLookupError:
            break
        except subprocess.TimeoutExpired:
            continue
    if job.cleanup:
        subprocess.run(job.cleanup, cwd=REPO, env=env, stdin=subprocess.DEVNULL, capture_output=True, check=False)


def run(jobs, capacity, out, results, watch_memory):
    waiting, running, number = ordered(jobs), {}, 0
    begin = time.monotonic()

    def note(text):
        print(f"[{clock((time.monotonic() - begin) / 60):>6}] {text}", flush=True)

    try:
        while waiting or running:
            job = next_job(waiting, [r[0] for r in running.values()], capacity)
            free = free_memory() if watch_memory and running else None
            if job and (free is None or free >= job.mem):
                waiting.remove(job)
                number += 1
                folder, env, process = start(job, number, out)
                limit = job.minutes + 120 if job.fixed else minutes_on(job, capacity) * 4 + 120
                running[process.pid] = (job, process, env, folder, time.monotonic(), limit)
                note(f"started {job.name}, {len(running)} running, {len(waiting)} waiting")
                continue
            time.sleep(5)
            for pid, (job, process, env, folder, since, limit) in list(running.items()):
                minutes = (time.monotonic() - since) / 60
                late = process.poll() is None and minutes > limit
                if late:
                    stop(job, process, env)
                if process.poll() is None:
                    continue
                del running[pid]
                state = "too long" if late else "passed" if process.returncode == 0 else "failed"
                results[job.name] = {"group": job.group, "result": state, "minutes": round(minutes, 1),
                                     "estimate": round(job.minutes, 1), "logs": str(folder), "tested": job.tested}
                save(out, results)
                note(f"{state}: {job.name} after {clock(minutes)}" + ("" if state == "passed" else f" ({folder})"))
    finally:
        if running:
            print(f"stopping {len(running)} tests and removing their clusters", flush=True)
            for _, process, *_ in running.values():
                try:
                    os.killpg(process.pid, signal.SIGTERM)
                except ProcessLookupError:
                    pass
            for job, process, env, *_ in running.values():
                stop(job, process, env)


def save(out, results):
    temporary = out / "results.json.new"
    temporary.write_text(json.dumps(results, indent=2) + "\n", encoding="utf-8")
    temporary.replace(out / "results.json")


def report(out, results):
    """report.md: one line for each job, then the result of every feature."""
    lines = ["# Tests on real hardware", "", "| Test | Group | Result | Time | Estimate |", "|---|---|---|---|---|"]
    for name, r in sorted(results.items(), key=lambda item: (item[1]["result"] == "passed", item[0])):
        lines.append(f"| {name} | {r['group']} | {r['result']} | {clock(r['minutes'])} | {human(r['estimate'])} |")
    merged = out / "feature-logs"
    shutil.rmtree(merged, ignore_errors=True)
    merged.mkdir()
    for r in results.values():
        folder = Path(r["logs"])
        for log in folder.glob("suite/*.log"):
            shutil.copy(log, merged / log.name)
        if r["group"] in ("features", "games") and not (folder / "suite").exists():  # a named cluster
            for log in [folder / "output.log", *folder.glob("games/*.log")]:
                shutil.copy(log, merged / f"go-{folder.name}-{log.name}")
    if any(r["group"] == "features" for r in results.values()) and list(merged.iterdir()):
        done = subprocess.run([sys.executable, str(REPO / "hack/feature_report.py"), "logs", str(merged)],
                              capture_output=True, text=True, check=False)
        lines += ["", done.stdout or done.stderr]
    (out / "report.md").write_text("\n".join(lines) + "\n", encoding="utf-8")


def published_commit(given):
    """The database test installs published images, so it needs a commit of master."""
    if given:
        return given
    done = subprocess.run(["git", "-C", str(REPO), "merge-base", "HEAD", "origin/master"],
                          capture_output=True, text=True, check=False)
    return done.stdout.strip()


def parse(argv):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--run", metavar="GROUPS", help="all, or groups such as games,database; asks nothing")
    parser.add_argument("--plan", action="store_true", help="only show the plan")
    parser.add_argument("--stability", default="4h", help="length of the stability test (default 4h)")
    parser.add_argument("--database", default="24h", help="length of the database test, 45m at least (default 24h)")
    parser.add_argument("--steps", default="", help="server counts of the scale test, such as 10,50,100")
    parser.add_argument("--commit", default="", help="commit of master for the database test")
    parser.add_argument("--resume", metavar="FOLDER", help="folder of an earlier run: skip what passed there with the same code, machine and settings")
    args = parser.parse_args(argv)
    if args.steps and not re.fullmatch(r"\d+(,\d+)*", args.steps):
        parser.error("--steps must look like 10,50,100")
    if args.commit and not re.fullmatch(r"[0-9a-f]{7,40}", args.commit):
        parser.error("--commit must be a commit id")
    if duration_minutes(args.stability) < 10 or duration_minutes(args.database) < 45:
        parser.error("the stability test takes at least 10m, the database test at least 45m")
    named = os.environ.get("REMOTE_KUBECONFIG", "")
    args.kubeconfig = str(Path(named).expanduser().resolve()) if named else ""
    args.context = os.environ.get("REMOTE_CONTEXT", "")
    args.database_commit = published_commit(args.commit)
    return args


def main(argv):
    args = parse(argv)
    remote = bool(args.kubeconfig or args.context)
    capacity = remote_capacity(args.kubeconfig, args.context) if remote else local_capacity()
    jobs, left_out = catalog(capacity, args)
    out = Path(args.resume).resolve() if args.resume else (
        REPO / "tmp/hardware-tests" / datetime.now().strftime("%Y%m%d-%H%M%S"))
    results, groups, code = {}, None, checkout()
    describe(jobs, code, capacity.target)
    if args.resume:
        results = still_valid(json.loads((out / "results.json").read_text(encoding="utf-8")),
                              jobs, code, capacity.target)
        groups = json.loads((out / "choice.json").read_text(encoding="utf-8"))
        jobs = [job for job in jobs if results.get(job.name, {}).get("result") != "passed"]
    show_plan(jobs, left_out, capacity)
    if args.run is not None:
        groups = choose(args.run)
    asks = groups is None and not args.plan and sys.stdin.isatty()
    while asks and groups is None:
        try:
            groups = choose(input("\nWhich groups? Numbers or names, Enter for all: ").strip())
        except ValueError as error:
            print(error)
    chosen = [job for job in jobs if job.group in (groups or GROUPS)]
    if not chosen:
        print("\nNothing to run.")
        return 0 if results and all(r["result"] == "passed" for r in results.values()) else 1
    show_time(chosen, capacity)
    if args.plan or groups is None:
        print("\nStart it with: make test-hardware RUN=all")
        return 0
    if asks and input("\nStart now? [y/N] ").strip().lower() not in ("y", "yes"):
        return 0

    out.mkdir(parents=True, exist_ok=True)
    (out / "choice.json").write_text(json.dumps(groups), encoding="utf-8")
    save(out, results)
    print(f"\nLogs and results: {out}", flush=True)
    if not remote:
        fixed = r"gameplane-(hw-.*|e2e|postgres-ha|dev|dr-old|dr-new)" if "features" in groups else r"gameplane-hw-.*"
        taken = [c for c in output("kind", "get", "clusters").split() if re.fullmatch(fixed, c)]
        if taken:
            raise SystemExit("these kind clusters are in the way: " + " ".join(taken)
                             + "\nremove each with: kind delete cluster --name <name>")
        if any(job.command[0].endswith("all.sh") for job in chosen):
            print("building the images", flush=True)
            subprocess.run(["test/e2e/all.sh", "prepare"], cwd=REPO, check=True)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    status = 0
    try:
        run(chosen, capacity, out, results, not remote and free_memory() is not None)
    except KeyboardInterrupt:
        status = 130
    report(out, results)
    bad = [name for name, r in results.items() if r["result"] != "passed"]
    print(f"\n{len(results) - len(bad)} of {len(results)} passed. Report: {out / 'report.md'}")
    for name in bad:
        print(f"  {results[name]['result']}: {name}")
    if bad or status:
        print(f"Run the rest again with: make test-hardware RESUME={out}")
    return status or (1 if bad else 0)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
