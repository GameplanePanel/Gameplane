# Scalability

How the panel itself behaves as the number of game servers grows: measured
results, the limits they show, and how to repeat the test. For what the games
need, see [Sizing](sizing.md).

These figures are about the operator, the API and the Kubernetes API server.
The game pods were simulated, so this page says nothing about how many real
games a node can run. That is the subject of
[#975](https://github.com/GameplanePanel/Gameplane/issues/975).

## Summary

With chart defaults, on the test machine described below:

- **Up to 250 running servers** the panel kept up. At 250 the operator used a
  quarter of a CPU and a new server reached `Running` in 21 s.
- **At 500** the operator ran at its 500m CPU limit, and after a restart its
  process memory was sampled at up to 242 MiB, against a 256Mi limit. A new
  server took 36 s, at worst 99 s.
- **Going from 500 to 1000** the operator was killed for exceeding its memory
  limit once about 930 servers were running, and kept restarting.

With limits of 2 CPU and 1Gi for the operator and the API:

- **At 500** the panel kept up, and a new server took 22 s.
- **At 1000** all servers ran, but the operator fell behind: all 8 of its
  workers were busy and a new server took about 3 minutes.

Before [#1370](https://github.com/GameplanePanel/Gameplane/pull/1370) the
operator fell behind between 100 and 250 servers whatever its limits. The
[earlier results](#before-1370) are kept below for comparison.

## Results with chart defaults

Operator and API: one replica each, limits 500m CPU and 256Mi memory.

| Servers | Workers busy, of 8 | Operator CPU / memory | One new server to `Running`, median | Operator restart until caught up |
| --- | --- | --- | --- | --- |
| 10 | 0.03 | 0.01 / 83 MiB | 21 s | 21 s |
| 50 | 0.2 | 0.05 / 89 MiB | 21 s | 20 s |
| 100 | 0.4 | 0.09 / 97 MiB | 21 s | 22 s |
| 250 | 1.3 | 0.23 / 121 MiB | 21 s | 38 s |
| 500 | 7.7 | 0.48 / 186 MiB | 36 s | 107 s |

"Workers busy" is how many of the GameServer controller's 8 workers were
working on average. Of the 21 s, 20 s is the wait for the agent's first
heartbeat. After the restart at 500 the operator's memory peaked at 242 MiB.

Memory figures on this page are the process memory that the operator and the
API report about themselves, sampled every 2 to 10 s. The container limit
counts a little more than that, and a short peak between two samples is
missed.

| Servers | Server list, p50 / p95 | Server list size | One server's page, p50 / p95 | API CPU / memory |
| --- | --- | --- | --- | --- |
| 10 | 13 / 17 ms | 0.05 MB | 6 / 7 ms | 0.02 / 256 MiB |
| 50 | 35 / 45 ms | 0.26 MB | 6 / 8 ms | 0.05 / 89 MiB |
| 100 | 67 / 144 ms | 0.53 MB | 5 / 14 ms | 0.08 / 100 MiB |
| 250 | 274 / 449 ms | 1.3 MB | 5 / 55 ms | 0.19 / 122 MiB |
| 500 | 816 / 2868 ms | 2.6 MB | 16 / 278 ms | 0.38 / 174 MiB |

Five users had the dashboard open. It asks for the whole server list every
5 s. No request failed at any size measured. The API's 256 MiB at 10 servers
follows the sign-ins at the start of the run, because hashing a password
takes about 64 MiB. It is not a cost per server.

Adding many servers at once ran at 1.2 to 1.9 servers per second from 10 to
500. From 500 to 1000, 430 of the 500 new servers were `Running` after 20
minutes, and the operator had been killed 6 times.

## With 2 CPU and 1Gi

The same test with those limits for the operator and the API:

| Servers | Workers busy, of 8 | Operator CPU / memory | One new server, median | Operator restart until caught up | Server list p95 |
| --- | --- | --- | --- | --- | --- |
| 100 | 0.3 | 0.09 / 96 MiB | 21 s | 23 s | 86 ms |
| 250 | 1.1 | 0.21 / 121 MiB | 21 s | 26 s | 228 ms |
| 500 | 3.3 | 0.46 / 172 MiB | 22 s | 44 s | 422 ms |
| 1000 | 8.0 | 0.90 / 304 MiB | 169 s | not within 5 min | 1631 ms |

After the restart at 500 the operator's memory peaked at 275 MiB, more than
the default limit. Adding many servers at once ran at 2.2 to 2.5 servers per
second, and going from 500 to 1000 took 3.6 minutes. The 1000 row comes from a
separate run that created all 1000 servers at once, in 5.3 minutes. After the
restart at 1000 the operator's memory peaked at 513 MiB.

## What limits the operator now

1. **Its CPU and memory limits.** With chart defaults the operator reaches
   its CPU limit at about 500 servers and its memory limit before 1000.
2. **Live reads.** Each pass still makes about 14 single reads from the
   Kubernetes API, one list of the server's own data-wipe pods, one update of
   the StatefulSet and one status update. A server's first pass after an
   operator restart lists every pod in the namespace instead, and so does
   every pass while a data-wipe pod from an older release still exists. Every running server's heartbeat,
   each 20 s, starts a pass, so 1000 servers need 50 passes per second.
   At 1000 a pass took 0.4 s, which is more than 8 workers can serve, and
   up to 842 servers waited in the queue. The operator used 0.9 of its 2
   CPUs, so more CPU for the operator alone would not have helped. At that
   size the Kubernetes API server, the operator and the API together used
   3.2 of the test machine's 4 CPUs, so part of this limit is the machine's.

## What to do today

- Up to about 250 running servers, chart defaults are enough for the panel.
- From there, raise `operator.resources.limits` and `api.resources.limits`.
  2 CPU and 1Gi each kept up with 500 servers on the test machine.
- Watch `workqueue_depth{name="gameserver"}` on the operator. A value that
  never returns to zero means that the operator has fallen behind. The
  `GameplaneOperatorWorkqueueBacklog` alert in the chart covers this. See
  [monitoring](monitoring.md).

Sleeping servers send no heartbeats. The benchmark does not measure them.

## Before #1370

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

Going from 500 to 1000 with chart defaults, 313 of the 500 new servers were
`Running` after 30 minutes, and the operator was killed twice for exceeding
its memory limit.

## How it was measured

| | |
| --- | --- |
| Date and version | 2026-12-23, master at `de80673d` with the changes of #1370, after v0.6.4 |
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

Its [README](../test/e2e/cmd/scale-bench/README.md) explains the options and how
to read the output. CI compiles the tool and tests its calculations, but never runs
the benchmark.
