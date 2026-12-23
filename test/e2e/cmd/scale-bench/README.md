# scale-bench

An opt-in load test. It measures how the Gameplane operator, the API and the
kube-apiserver behave as the number of GameServers grows. CI does not run it.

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

You need docker, kind, kubectl, helm and Go.

    ./run.sh up      # disposable kind cluster, images, KWOK, Gameplane
    ./run.sh run --label defaults --steps 10,50,100
    ./run.sh down

`up` installs the chart with its default resources. `SCALE_BENCH_VALUES`
names an extra values file, for example to give the operator more CPU; run
`up` again to apply it to the same cluster. The top of `run.sh` lists the other
variables. `run` passes its flags on; `go run . -h` lists them.

A step takes about 8 minutes, and longer once the operator is overloaded.
Ctrl-C cleans up; press it twice to stop at once. `--cleanup-only` removes
what an interrupted run left behind, and `--keep` leaves everything in place.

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
