# Scalability

How the panel itself behaves as the number of game servers grows: measured
results, the limits they show, and how to repeat the test. For what the games
need, see [Sizing](sizing.md).

These figures are about the operator, the API and the Kubernetes API server.
The game pods were simulated, so this page says nothing about how many real
games a node can run. That is the subject of
[#975](https://github.com/GameplanePanel/Gameplane/issues/975).

## Summary

The 250 to 1000 server measurements predate [per-server access](#per-server-access).
Use them as a baseline when you repeat the test. The [v0.6.4 operator](#v064)
handled one server at a time. It kept up at 100 servers and fell behind
at 250. At 500 a new server had yet to reach `Running` after five minutes,
even with 2 CPU and 1Gi.

With chart defaults, on the test machine described below:

- **Up to 500 running servers** the panel kept up. At 500 the operator used
  0.18 of a CPU and 161 MiB, and a new server reached `Running` in 21 s.
- **At 1000** the operator still kept up, with 0.32 of a CPU and 240 MiB
  against its 256Mi limit. The API did not: it was killed once for exceeding
  its 256Mi memory limit, and dashboard requests failed or took several
  seconds.

With limits of 2 CPU and 1Gi for the operator and the API:

- **At 1000** the panel kept up. A new server took 24 s, and after a restart
  the operator had caught up in 44 s. On average 7.4 of the operator's 8
  workers were busy, so 1000 is close to what this setup can serve.

## Results with chart defaults

Operator and API: one replica each, limits 500m CPU and 256Mi memory.

| Servers | Workers busy, of 8 | Operator CPU / memory | One new server to `Running`, median | Operator restart until caught up |
| --- | --- | --- | --- | --- |
| 250 | 0.9 | 0.11 / 122 MiB | 21 s | 22 s |
| 500 | 2.4 | 0.18 / 161 MiB | 21 s | 28 s |
| 1000 | 7.3 | 0.32 / 240 MiB | 23 s | 41 s |

"Workers busy" is how many of the GameServer controller's 8 workers were
working on average. Of the 21 s, 20 s is the wait for the agent's first
heartbeat. After the restart the operator's memory peaked at 119, 159 and
246 MiB.

Memory figures on this page are the process memory that the operator and the
API report about themselves, sampled every 2 to 10 s. The container limit
counts a little more than that, and a short peak between two samples is
missed.

| Servers | Server list, p50 / p95 | Server list size | One server's page, p50 / p95 | API CPU / memory |
| --- | --- | --- | --- | --- |
| 250 | 149 / 219 ms | 1.3 MB | 3 / 36 ms | 0.14 / 120 MiB |
| 500 | 691 / 1068 ms | 2.6 MB | 3 / 51 ms | 0.24 / 173 MiB |
| 1000 | 8.8 / 11.8 s | 5.3 MB | 606 / 1736 ms | 0.50 / 270 MiB |

Five users had the dashboard open. It asks for the whole server list every
5 s. No request failed at 250 and 500. At 1000 the API was killed once for
exceeding its memory limit: 10 of 93 server list requests failed, and some
answers left out servers while the API started again.

Adding many servers at once ran at 2.5 to 3.0 servers per second. Sizes of 10
to 100 are measured in the [monthly run](#monthly-run).

## With 2 CPU and 1Gi

One run with those limits for the operator and the API, creating all 1000
servers at once, in 4.6 minutes:

| Servers | Workers busy, of 8 | Operator CPU / memory | One new server, median | Operator restart until caught up | Server list p95 |
| --- | --- | --- | --- | --- | --- |
| 1000 | 7.4 | 0.36 / 243 MiB | 24 s | 44 s | 995 ms |

After the restart the operator's memory peaked at 240 MiB. No request failed.

## What limits the panel now

1. **The API's memory limit.** In the test with chart defaults the API
   stayed below 256Mi at 500 servers and exceeded it at 1000.
2. **Live reads in the operator.** Each pass still makes about 14 single
   reads from the Kubernetes API, one list of the server's own data-wipe
   pods, one update of the StatefulSet and one status update. Every running
   server's heartbeat, each 20 s, starts a pass, so 1000 servers need 50
   passes per second. At 1000 a pass took 0.15 s, which keeps 7.4 of the 8
   workers busy. At that size the Kubernetes API server alone used 1.8 of
   the test machine's 4 CPUs, so part of this limit is the machine's.
3. **The operator's memory limit.** At 1000 servers the operator's memory
   was sampled at up to 246 MiB, against a default limit of 256Mi.

After a restart, the operator lists every pod of a namespace once. While a
data-wipe pod from an older release still exists, that pod's server lists
every pod on each pass.

## Per-server access

When you [repeat the test](#run-it-yourself), check the response body as
well as latency. `GET /fleet/servers` can return HTTP 200 with `partial: true`.
Compare the visible server UIDs with the expected inventory for that user.
A missing row in a partial list cannot establish that access was revoked.
Check that server directly with its current UID.

The panel verifies multiple server UIDs in batches. Each distinct pinned
template snapshot still needs a separate Kubernetes read. With the
[default client limits](../api/specs.md#rest-surface-domain-level), a user
who can see 2,000 such servers in one namespace needs at least 9.5 seconds
for the reads alone, even with the initial burst of 100 and 200 reads per
second after that. The five-second deadline for one scope expires first.
Raising CPU or memory limits alone cannot close that gap.

Test the largest namespace with the expected number of dashboard users,
pinned revisions and remote clusters. The [monthly run](#monthly-run) stops
at 100 simulated servers.

Server role, Block and template reviews cover everyone affected by a change,
including people with access to other servers. For multiple servers in one
namespace the panel makes two paginated list passes. The first records names
and UIDs and the second supplies current objects. A single server needs one
list and one get. Within a pass, servers using the same catalog entry share
its template and proof reads. Each pinned snapshot still needs a separate
read. Template reviews also scan installations without running servers.

For each matching server the API reads the current approvals, role
contributions and proposed approval history once. It also computes the installed command
definitions once. Each person's account, assignments, inherited roles and
Blocks still need verification. A large review can therefore take longer
when more people have access. Saving starts a fresh review to catch changes
made since the preview.

## What to do today

On v0.6.4, stay near 100 running servers per panel. For newer releases,
size the panel against your busiest workload.

- Start with chart defaults and check [per-server access](#per-server-access)
  under load before relying on the figures above.
- Raise `api.resources.limits` and `operator.resources.limits` as the panel
  approaches those limits. The earlier 1000-server test used 2 CPU and 1Gi
  each.
- Watch `workqueue_depth{name="gameserver"}` on the operator. A value that
  never returns to zero means that the operator has fallen behind. The
  `GameplaneOperatorWorkqueueBacklog` alert of the `gameplane-monitoring`
  add-on covers this. See [monitoring](monitoring.md).

Sleeping servers send no heartbeats. The benchmark does not measure them.

## v0.6.4

Until [#1370](https://github.com/GameplanePanel/Gameplane/pull/1370) the
GameServer controller handled one server at a time, and each pass listed
every pod in the namespace. Measured on 2026-12-22 on the same machine, at
`af4bfb7f`:

| Servers | Limits | Operator busy | One new server, median |
| --- | --- | --- | --- |
| 100 | defaults | 39% | 21 s |
| 250 | defaults | 100% | 119 s |
| 500 | defaults | 100% | not within 5 min |
| 250 | 2 CPU, 1Gi | 100% | 104 s |
| 500 | 2 CPU, 1Gi | 100% | not within 5 min |

## Monthly run

Once a month the `scalability` workflow measures 10, 50 and 100 servers on
`master` with chart defaults, on a GitHub-hosted runner, and opens a pull
request that updates this section. The runner is not the machine behind the
other results on this page, so compare these numbers only with earlier monthly
runs, which are in this file's history. The columns are explained
[above](#results-with-chart-defaults). The API's memory at 10 servers follows
the sign-ins at the start of the run, because hashing a password takes about
64 MiB. It is not a cost per server.

<!-- monthly-run:start -->
Last run: 2026-12-25, commit `44cb5c03`, Kubernetes v1.37.0, 4 CPUs and 16 GB memory ([run](https://github.com/GameplanePanel/Gameplane/actions/runs/51813573151)).

| Servers | Workers busy, of 8 | Operator CPU / memory | One new server to `Running`, median | Operator restart until caught up |
| --- | --- | --- | --- | --- |
| 10 | 0.02 | 0.01 / 83 MiB | 21 s | 19 s |
| 50 | 0.16 | 0.03 / 90 MiB | 21 s | 19 s |
| 100 | 0.34 | 0.07 / 98 MiB | 21 s | 22 s |

| Servers | Server list, p50 / p95 | One server's page, p50 / p95 | API CPU / memory |
| --- | --- | --- | --- |
| 10 | 9 / 14 ms | 4 / 4 ms | 0.01 / 260 MiB |
| 50 | 30 / 40 ms | 4 / 4 ms | 0.04 / 93 MiB |
| 100 | 88 / 156 ms | 4 / 6 ms | 0.09 / 102 MiB |
<!-- monthly-run:end -->

## How it was measured

The [monthly run](#monthly-run) names its own date, version and machine. For
the other results:

| | |
| --- | --- |
| Date and version | 2026-12-23, `de80673d` with the changes of [#1370](https://github.com/GameplanePanel/Gameplane/pull/1370) and [#1384](https://github.com/GameplanePanel/Gameplane/pull/1384), after v0.6.4 |
| Machine | Cloud VM, 4 vCPU (Intel Xeon 2.30 GHz), 16 GB memory, everything on it |
| Cluster | kind, Kubernetes v1.34.3, one real node, SQLite database |
| Game pods | Simulated by [KWOK](https://kwok.sigs.k8s.io/); the tool sends the agents' heartbeats |
| Volumes | Bound in advance, no storage provisioner |
| Load | 5 dashboard users, polling as the web dashboard does |
| Steady state | 2 minutes per size, after 1 minute to settle |

Each configuration ran once, so small differences between runs mean little. The
test tool shares the machine with the cluster. Its heartbeats were never late,
so it was not the limit. The operator and API images were built from the same
sources and flags as the release Dockerfiles, outside Docker.

## Run it yourself

The tool is `test/e2e/cmd/scale-bench`. It needs a disposable cluster, and
`run.sh` makes one with kind:

```sh
cd test/e2e/cmd/scale-bench
./run.sh up
./run.sh run --label defaults --steps 10,50,100,250
./run.sh down
```

`make scale-bench STEPS=10,50,100,250` does the first two steps from the
repository root. Both forms also run on a disposable cluster you name, see
[test clusters](contributing.md#test-clusters).

Its [README](../test/e2e/cmd/scale-bench/README.md) explains the options and how
to read the output. CI on a pull request compiles the tool and tests its
calculations. The benchmark itself runs [once a month](#monthly-run), or on demand:
`gh workflow run scalability.yaml --ref master`.
