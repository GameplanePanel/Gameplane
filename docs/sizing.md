# Sizing

This page collects what Gameplane reserves by default, what a game asks for,
what has actually been measured, and how to turn that into a node count. It
does not give a tested "N servers on this hardware" figure, because that
qualification is not finished. The open work is tracked in
[#975](https://github.com/GameplanePanel/Gameplane/issues/975) (a 100-game
tier under worker loss, cold starts and backup load) and
[#976](https://github.com/GameplanePanel/Gameplane/issues/976) (relay loss and
latency on real routes). Treat every number here as an input to your own test.

## What the panel itself needs

Chart defaults for a combined install, one replica each:

| Component | CPU request | Memory request | CPU limit | Memory limit |
| --- | --- | --- | --- | --- |
| Operator | 100m | 64Mi | 500m | 256Mi |
| API | 100m | 64Mi | 500m | 256Mi |
| Web | 10m | 16Mi | 500m | 128Mi |
| Certificate issuer (`gameplane-pki`) | 5m | 48Mi | 100m | 128Mi |
| Panel database, **each** of its 3 copies | 100m | 128Mi | none | 512Mi |

Each database copy has a volume of 4Gi, and the daily backups one of 2Gi. With
`api.db.driver=sqlite` there are no copies, only a 2Gi volume for the API. The
database also needs CloudNativePG, one Pod per cluster that reserves nothing.

On a new homelab install (one k3s node, one database copy, no servers) the
database copy used about 70 MiB of memory, CloudNativePG 27 MiB, and the other
four parts together about 60 to 130 MiB. The database took 82 MB of its volume
and a backup less than 0.1 MB. A panel in use needs more.

These requests were chosen as safe floors. In a benchmark with simulated game
pods the defaults kept up with 500 running servers. At 1000 the API exceeded
its memory limit, and limits of 2 CPU and 1Gi for the operator and the API
kept up. See [Scalability](scalability.md) for the
figures. Watch the operator and API with `kubectl top` as your server count
grows and raise `operator.resources` and `api.resources` when they come close
to their limits.

## What each server adds

Every running server is one Pod with the game container and the agent, plus
optional helpers. The helpers reserve the following and set no limits:

| Container | CPU request | Memory request |
| --- | --- | --- |
| Agent and config initializer | 25m | 64Mi |
| Wake sentinel (servers that use wake-on-connect) | 25m | 32Mi |
| Tunnel, every provider | 25m | 64Mi |
| Restic backup, repository initializer and restore (only while they run) | 100m | 128Mi |

How to change them: [resource reservations](production-placement.md#overrides-and-upgrades).

The game container's requests and limits come from its module and can be
changed per server. Current defaults of some official modules, to show the
spread:

| Module | CPU request | Memory request | CPU limit | Memory limit |
| --- | --- | --- | --- | --- |
| Terraria | 200m | 512Mi | 1 | 2Gi |
| Minecraft Java | 500m | 2Gi | 2 | 4Gi |
| Factorio | 500m | 1Gi | 2 | 4Gi |
| Valheim | 500m | 2Gi | 2 | 6Gi |
| Rust | 1 | 4Gi | 4 | 8Gi |
| Palworld | 1 | 4Gi | 4 | 12Gi |
| ARK: Survival Ascended | 2 | 10Gi | 6 | 20Gi |

These are module authors' starting points, not measurements. The real need
depends on player count, world size and mods. Check a module's current values
in its `template.yaml` in the
[module repository](https://github.com/GameplanePanel/module).

## A first estimate

1. List the servers you expect to run **at the same time**, with each one's
   memory limit and CPU request. A sleeping server does not run its game container.
2. Add 64Mi and 25m per running server for the agent.
3. Memory: the sum of memory **limits** of the games on a node should fit in
   that node's allocatable memory. A game that reaches its limit is killed, and
   a node that runs out of memory evicts Pods.
4. CPU: the sum of CPU **requests** must fit. Leave room for bursts, because
   most game servers are limited by one or two threads at peak.
5. Keep enough free capacity for the largest server to start on another node
   when one worker is lost, and for the backups that run at the same time.
6. Storage: each server claims the volume size its module asks for. Add the
   backup repository, which lives outside the cluster.

Then enforce the result with a namespace quota and, on shared clusters, game
worker bounds. See [tenant namespace quotas](production-placement.md#tenant-namespace-quotas).

Worked example, three Minecraft Java servers and one Valheim server on module
defaults: memory limits 3 x 4Gi + 6Gi = 18Gi, plus 4 x 64Mi for agents; CPU
requests 4 x 500m + 4 x 25m = 2.1 cores, plus 210m and 144Mi for the panel
itself. A single node with 4 cores and 24 GiB of allocatable memory holds
this, with no room to move a server elsewhere if that node fails.

## What has been measured

Unless noted, each of these is a small fixture in CI. They prove a mechanism and give you a
method to repeat. None of them is a capacity claim.

| Area | What the fixture measures | Where |
| --- | --- | --- |
| Noisy neighbor and backup load | One Minecraft Java 1.21.4 flat world next to a tenant Pod that runs out of memory and a restic worker, on the one remaining eligible node. Budget for that run: tick p95 100 ms, p99 250 ms. | [Sizing and controlled-drain checks](production-placement.md#sizing-and-controlled-drain-checks) |
| Cold starts | A burst of clients joining sleeping servers, with join time and retries per target. | [Wake qualification](wake-qualification.md) |
| Relay throughput | frp UDP over a loopback route: 1,024 packets per second met a budget of 0.1% loss and 5 ms p99 round trip and jitter. Cross-node, WAN and hosted routes are not measured. | [Relay health](relay-health.md) |
| Panel load by server count | Operator, API and Kubernetes API load, and dashboard response times, at 10 to 1000 servers with simulated game pods. CI repeats it up to 100 servers once a month; larger sizes are run by hand. | [Scalability](scalability.md) |
| Panel stability over time | Idle goroutines, open files and memory of the operator, API and agents under repeated connections and server operations, and recovery from restarts of the Kubernetes API server, the API and the operator. Runs for 4 hours once a month and by hand, not on pull requests. | [Stability](stability.md) |
| Panel recovery time | Time to restore a SQLite panel database and pass the acceptance checks, recorded per CI run. | [Panel recovery](panel-recovery.md#automated-ci-drill-and-measured-results) |

## Qualify your own tier

Before you promise a tier to anyone, run it on the node type and storage class
you will sell, and record:

- the number of servers running at once and their game;
- tick or query latency p95 and p99 at steady state;
- CPU throttling and memory working set per container
  (`kubectl top pods --containers`, and the metrics in [monitoring](monitoring.md));
- the same figures while a neighbor fills its memory limit, a sleeping server
  wakes, and the expected number of backups run;
- what happens when you cordon and drain one game worker: where servers land,
  how long volumes take to attach, how long players are out.

The full procedure is in
[sizing and controlled-drain checks](production-placement.md#sizing-and-controlled-drain-checks).
If your storage is node-local, a server cannot move to another node with its
data. Record that as a recovery boundary and plan restores from backup
instead. See [disaster recovery](disaster-recovery.md).
