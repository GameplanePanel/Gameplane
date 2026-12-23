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

- **Up to 100 running servers** the panel kept up. The operator was busy 39% of
  the time and a new server reached `Running` in 21 s.
- **At 250** the operator could not keep up. It was busy all the time, and a new
  server took about 2 minutes. The dashboard still answered every request.
- **At 500** a new server was not `Running` after 5 minutes. Servers that were
  already running stayed up.
- **Going from 500 to 1000** the operator was killed twice for exceeding its
  256Mi memory limit, and 313 of the 500 new servers were `Running` after 30
  minutes.

The limit lies between 100 and 250. No size in between was measured.

## Results with chart defaults

Operator and API: one replica each, limits 500m CPU and 256Mi memory.

| Servers | Operator busy | Operator CPU / memory | One new server to `Running`, median | Operator restart until caught up |
| --- | --- | --- | --- | --- |
| 10 | 3% | 0.01 / 79 MiB | 21 s | 18 s |
| 50 | 14% | 0.05 / 85 MiB | 21 s | 21 s |
| 100 | 39% | 0.16 / 93 MiB | 21 s | 28 s |
| 250 | 100% | 0.45 / 132 MiB | 119 s | not within 5 min |
| 500 | 100% | 0.47 / 196 MiB | not within 5 min | not within 5 min |

"Operator busy" is the share of time its GameServer controller spent working.
Of the 21 s, 20 s is the wait for the agent's first heartbeat.

| Servers | Server list, p50 / p95 | Server list size | One server's page, p50 / p95 | API CPU / memory |
| --- | --- | --- | --- | --- |
| 10 | 12 / 15 ms | 0.05 MB | 5 / 7 ms | 0.02 / 247 MiB |
| 50 | 29 / 39 ms | 0.26 MB | 5 / 7 ms | 0.04 / 80 MiB |
| 100 | 87 / 230 ms | 0.53 MB | 6 / 11 ms | 0.08 / 91 MiB |
| 250 | 313 / 636 ms | 1.3 MB | 11 / 118 ms | 0.20 / 118 MiB |
| 500 | 736 / 1847 ms | 2.6 MB | 35 / 256 ms | 0.36 / 185 MiB |

Five users had the dashboard open. It asks for the whole server list every
5 s. No request failed at any size measured. The API's 247 MiB at 10 servers
follows the sign-ins at the start of the run, because hashing a password
takes about 64 MiB. It is not a cost per server.

Adding many servers at once ran at 0.3 to 0.7 servers per second up to 250, and
0.4 per second from 250 to 500.

## Does more CPU help?

The same test with limits of 2 CPU and 1Gi for both:

| Servers | Operator busy | Operator CPU | One new server, median | Server list p95 |
| --- | --- | --- | --- | --- |
| 100 | 36% | 0.15 | 21 s | 96 ms |
| 250 | 100% | 0.49 | 104 s | 243 ms |
| 500 | 100% | 0.71 | not within 5 min | 631 ms |

It helps the API: the list of 500 servers arrived three times faster. It does
not help the operator, which left most of its CPU unused.

## What limits the operator

1. **One worker.** The GameServer controller handles one server at a time.
   Every running server's heartbeat, each 20 s, puts that server in the same
   queue as new servers and changes.
2. **Live reads.** Each pass makes about 14 single reads from the Kubernetes API
   and one list of every pod in the namespace. That list grows with the number of
   servers, so a pass took 53 ms at 10 servers and 238 ms at 500. During the
   500-server run below, the pod list took 135 ms on average, about half of
   the time spent on the reads that were compared.

An experimental build with 8 workers, not part of any release, shows how much
the first point matters (2 CPU and 1Gi limits):

| Servers | Queue backlog | Workers busy, of 8 | One new server, median | Operator memory |
| --- | --- | --- | --- | --- |
| 100 | none | 0.5 | 21 s | 106 MiB |
| 250 | none | 2.5 | 22 s | 151 MiB |
| 500 | up to 384 | 8.0 | 134 s | 288 MiB |

Eight workers remove the backlog at 250 but not at 500, where the pod list
dominates. That build also needed more memory than the default limit at 500.
Running several workers has not been reviewed for safety.

## What to do today

- Up to about 100 running servers, chart defaults are enough for the panel.
- Above that, raise `api.resources.limits.cpu` if the server list feels slow, and
  raise `operator.resources.limits.memory` well before 1000 servers.
- Watch `workqueue_depth{name="gameserver"}` on the operator. A value that
  never returns to zero means that the operator has fallen behind. The
  `GameplaneOperatorWorkqueueBacklog` alert in the chart covers this. See
  [monitoring](monitoring.md).

Sleeping servers send no heartbeats. The benchmark does not measure them.

## How it was measured

| | |
| --- | --- |
| Date and version | 2026-12-22, master at `af4bfb7f`, after v0.6.4 |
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
