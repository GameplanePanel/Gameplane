# scale-bench

An opt-in load test. It measures how the Gameplane operator, the API and the
kube-apiserver behave as the number of GameServers grows, or, with `--soak`,
whether they stay healthy at one size for hours. No pull request runs it. Once
a month `.github/workflows/scalability.yaml` runs it with up to 100 servers and
`.github/workflows/stability.yaml` runs the 4-hour stability test.

**Use a disposable cluster only.** It creates many cluster-scoped objects and
fake nodes, restarts the operator, and creates and deletes user accounts.
`--context` is required so that it never runs against your current context by
accident. KWOK must already be installed.

## What it measures, per step

- Bring-up: seconds from creating a GameServer to a ready pod and to
  `Running`, servers/s, and the load on the operator meanwhile.
- A steady window: CPU and memory of operator, API and apiserver; reconcile
  rates, times and errors; workqueue depth and wait; API server request rates.
- API latency and errors while simulated dashboard users poll and stream.
- One create and one delete at a time at that size.
- Operator restart: time to Ready and to an empty GameServer queue.
- At the end: how long deleting all the servers takes.

## What is simulated

- Game pods run on fake KWOK nodes. No container runs and no agent exists.
- The tool sends each ready server's agent heartbeat itself, every 20 s.
- Volumes are hostPath PVs bound in advance. No storage is provisioned.

So the results say nothing about kubelet, image pull, storage, networking or
agent cost. The load generator shares the host with a kind cluster: heartbeat
errors or late heartbeats mean that the numbers are suspect.

## Running it

You need docker, kind, kubectl, helm, curl and Go.

    ./run.sh up      # disposable kind cluster, images, KWOK, Gameplane
    ./run.sh run --label defaults --steps 10,50,100
    ./run.sh down

To use an existing disposable cluster instead of kind, set `REMOTE_KUBECONFIG`
and `REMOTE_CONTEXT` for all three commands
([test clusters](../../../../docs/contributing.md#test-clusters)). This machine
must reach port 30080 of a node, or set `SCALE_BENCH_API_URL`. `down` then
removes what `up` installed and leaves the cluster.

`up` installs the chart with its default resources. `SCALE_BENCH_VALUES`
names an extra values file, for example to give the operator more CPU; run
`up` again to apply it to the same cluster. The top of `run.sh` lists the other
variables. `run` passes its flags on; `go run . -h` lists them.

A step takes about 8 minutes, and longer once the operator is overloaded.
Ctrl-C cleans up; press it twice to stop at once. `--cleanup-only` removes
what an interrupted run left behind, and `--keep` leaves everything in place.

## Stability run

`--soak` runs a different test: one fixed size for hours, to find what only
shows with time, such as leaked memory, connections that are never closed,
objects left behind, or work that piles up.

    ./run.sh up
    ./run.sh run --label defaults --soak 24h
    ./run.sh down

It keeps `--soak-servers` simulated servers (25) and `--real-servers` servers
with a real pod and the real agent (2) running. Each `--soak-cycle` (10 min) has
two parts:

1. **Load.** The simulated dashboard users poll and stream. One server after
   another is created and deleted, and another is stopped and started with the
   dashboard's buttons. On the real servers a console is opened, a command is
   typed and its output awaited, and the live log, the event stream and the file
   list are opened and closed, over and over. Every second console and log
   connection is cut without a closing handshake, like a laptop that went to sleep.
2. **Quiet** (`--soak-quiet`, 150 s). All load stops, and the tool reads how
   many goroutines, open files and how much memory the operator, the API and each
   agent hold, and how many objects of each kind the cluster stores. It takes the
   lowest of four readings.

Something that leaks makes these idle readings rise from cycle to cycle. At the
end the tool fits a line through them, leaving out the first quarter of the run
as warm-up, and marks a reading `GROWING` when the rise is above its limit
(`limits` in `checkpoint.go`), is clearly a trend and not noise, and was still
going on in the later half of the run. One step up to a new level is not a leak.
A verdict needs 5 checkpoints after the warm-up, so 7 cycles in all. The
limits are set for runs of a few hours to a day. A leak slower than a limit per
run stays unnoticed, so look at the "per hour" column too.

After the last cycle it restarts, under load, the Kubernetes API server (twice,
by killing its process), the Gameplane API and the operator. For each it times
how long the dashboard and a live log took to work again with the same sign-in,
how long until every server was `Running` with nothing queued (and stayed so
for a minute), and creates one more server. `--skip-restart` leaves this part out. Killing the API server needs
a privileged pod on the control plane node, so it only works on kind and similar
clusters. On a named cluster without a `kube-apiserver` Pod, such as k3s,
`run.sh` adds `--skip-restart` by itself.

Last, it deletes everything and compares the number of stored objects of every
kind with the numbers from before the run.

The result is `soak.md` and `soak.json`, rewritten after each cycle. The run
fails, with a line under Problems, when a request, connection or server
operation fails, a process restarts by itself, a server leaves `Running`, a real
agent's heartbeat is older than a minute, a reading keeps growing, a restart is
not recovered from, or an object is left behind.

What the simulation cannot show applies here too. In addition, a fake node's
pods are marked unready when the Kubernetes API is down for longer than about
40 s, and unlike a kubelet nothing marks them ready again. The tool does that
itself and counts those pods in the recovery table.

## Reading the result

Results go to `tmp/scale-bench` in the repository, or to `SCALE_BENCH_OUT`.
`result.md` holds the tables, `result.json` all of the data. Both are written
after each phase. Start with the status column and the Problems section: a
step marked `ERRORS` or `FAILED` is not a clean measurement. Then compare how
each column grows with N.

- Busy share is reconcile seconds per second; above 1 means parallel workers.
- Histogram percentiles are estimates limited by the bucket bounds. The queue
  wait has power-of-ten buckets, so only the bound is shown.
- `Running` includes 20 s of waiting: the agent sends its first heartbeat one
  interval after it starts.
- `GET /events` shows the time to the first event, because the API sends no
  headers before it.
- Restart Ready time includes the readiness probe's initial delay.
- With several apiservers, only the one that answers each scrape is seen.
- Heartbeat p95 and "late" describe the generator and the apiserver together.
