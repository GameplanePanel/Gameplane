# Stability

Whether the panel stays healthy when it runs for a long time under steady use:
what was tested, what was measured, and how to repeat it. For how the panel
behaves as the number of servers grows, see [Scalability](scalability.md).

These results are about the operator, the API and the agent. Most game pods
were simulated, so this page says nothing about how a game behaves over days.

## Summary

- **Nothing leaked and nothing failed in 4 hours of constant use.** The idle
  goroutines, open files and memory of the operator, the API and the agents
  stayed level, all 87,000 connections and 1,900 server operations succeeded,
  no process restarted by itself, and after cleanup no object was left in the
  cluster.
- **The bundled PostgreSQL database lost nothing in two runs of 24
  hours.** In each, its main copy was stopped 47 times, and every confirmed
  write was still there. See [Bundled database](#bundled-database).
- **Four hours is the longest run of the whole panel so far.** It catches a
  leak per connection or per server operation, and growth by the hour. It does
  not catch what takes days to show. The
  [`stability` workflow](#run-it-yourself) repeats the run.
- **After a Kubernetes API outage the operator can be away for a minute or
  more.** It exits when it cannot renew its leader lease, as designed, and
  Kubernetes waits longer before each further restart. Running servers and the
  dashboard are not affected, and it catches up by itself.

## What the test does

A fixed fleet runs for the whole test: 25 servers whose pods are simulated, and 2
servers with a real pod and the real agent. The test repeats one cycle:

1. **Load.** Five dashboard users poll and follow the event stream as the web
   dashboard does. Servers are created and deleted, and stopped and started with
   the dashboard's buttons, one after another. On the two real servers a console
   is opened, a command is typed and its output awaited, and the live log, the
   event stream and the file list are opened and closed, over and over. Every
   second console and log connection is cut without a goodbye, like a laptop
   that goes to sleep.
2. **Quiet.** All load stops. The test then reads how many goroutines and open
   files and how much memory each process holds, and how many objects of every
   kind the cluster stores.

A leak shows as idle readings that rise from cycle to cycle. The test fits a
trend through them, leaving out the first quarter of the run as warm-up, and
fails when a reading keeps growing by more than its limit.

After the last cycle it restarts, under load, the Kubernetes API server (twice,
by killing its process), then the API, then the operator, and times the
recovery. Last, it deletes everything and compares what the cluster stores with
what it stored before the test.

## Results

Chart defaults: one operator and one API, limits 500m CPU and 256Mi memory,
SQLite. A GitHub-hosted runner with 4 CPUs and 16 GB, Kubernetes 1.37 in kind,
on 2026-12-23. 23 cycles of 7.5 minutes of load and 2.5 minutes of quiet, 3.9
hours in all.

### Idle readings

The first quarter of the run is warm-up. The table shows the first reading
after it and the last one, 3 hours apart.

| Process | Goroutines | Open files | Go heap | Memory |
| --- | --- | --- | --- | --- |
| Operator | 431 and 431 | 10 and 10 | 21.4 and 23.8 MiB | 86.1 and 86.4 MiB |
| API | 61 and 61 | 15 and 15 | 12.9 and 12.8 MiB | 89.1 and 93.2 MiB |
| Agent, first server | 14 and 14 | 11 and 11 | 4.6 and 3.7 MiB | 25.8 and 26.4 MiB |
| Agent, second server | 14 and 14 | 11 and 11 | 4.4 and 4.0 MiB | 25.9 and 26.2 MiB |

Goroutines and open files of the operator and the agents did not move by one
in any cycle; the API's moved between 61 and 63 goroutines and 15 and 16 files
and came back. The fitted trend of memory was under 1 MiB per hour for every
process (API 0.6, operator 0.5, agents 0.1 to 0.3), inside the limit of the
test, and the Go heap did not grow at all. The operator's work queues were
empty at every reading. No kind of stored object grew.

### Work done without a failure

| What | Times | Failed |
| --- | --- | --- |
| Console opened, command answered, closed | 40,549 | 0 |
| Live log opened, first line read, closed | 19,154 | 0 |
| Event stream opened and dropped | 13,680 | 0 |
| File list read through the agent | 13,680 | 0 |
| Dashboard requests | 27,076 | 0 |
| Server created, then deleted | 483 | 0 |
| Server stopped, then started | 460 | 0 |

A new server was `Running` after 21 s in every cycle (20 s of that is the wait
for the agent's first heartbeat), a stop took 0.4 s and a start 0.6 s. None of
these times changed over the run: the slowest create of the first cycle took
21.1 s and of the last 21.2 s.

Two shorter runs on another machine before this one, of 35 and 30 minutes,
showed the same: 21,800 connections and 462 server operations without a
failure, and level readings.

### Recovery from restarts

| Restart | Dashboard and live log work again | Everything settled | A new server afterwards |
| --- | --- | --- | --- |
| Kubernetes API server, first | 4 s | 8 s | 21 s |
| Kubernetes API server, second | 14 s | 32 s | 21 s |
| Gameplane API | 7 s | 7 s | 21 s |
| Operator | 12 s | 18 s | 21 s |

"Settled" means that every server is `Running`, the operator has no work
queued, and both stayed so for a minute. The same dashboard sign-in kept
working through all four restarts. The API and the agents survived both
Kubernetes API outages, and their idle readings afterwards were the same as
before.

The operator survived the first outage and not the second. With leader election
on, which is the default, it must renew a lease every few seconds and exits
when it cannot for 10 s. In shorter trial runs, where the Kubernetes API was
away for a minute or two, the operator was restarted up to five times and came
back 60 to 75 s after the API server did, because Kubernetes waits longer
before each restart of a container that keeps exiting. Nothing is lost: running
servers keep running, the dashboard keeps answering, and the operator handles
what it missed when it is back. Changes made in that time wait.

### Small things seen

- Each deleted server makes the operator log one `Reconciler error` that ends
  in `not found`. It is noise from a last pass on an object that is already
  gone. It also counts in `controller_runtime_reconcile_errors_total`, so
  expect that counter to rise with deletions.

## Bundled database

A separate run looks only at the panel and its
[bundled PostgreSQL database](install.md#bundled-postgresql-database). It
creates an account every 5 seconds and signs in once a minute. Every 30 minutes
it deletes the Pod of the main database copy without warning, and later looks
for every account the panel had confirmed.

It passed twice, each time after 24 hours with 3 database copies:

| What | Before v0.6.5, 2026-12-26 | v0.7.0, 2026-12-30 |
| --- | --- | --- |
| Main copy lost | 47 times | 47 times |
| Confirmed writes | 17,268, none lost | 17,276, none lost |
| Longest time without a working write | 20 s | 6 s |
| Losses that interrupted writes | 8 of 47 | 5 of 47 |
| Failed requests, all within 2 minutes after a loss | 32 of 18,721 | 24 of 18,720 |
| Open database connections of the API, first and last third of the run (median) | 3 and 3 | 3 and 3 |
| API restarts | 0 | 0 |
| Scheduled backup during the run | failed | succeeded |

The backup failed in the first run because some clusters, such as k3s, take a
moment to let a new Pod through a network policy, and the job gave up at the
first refused connection. The chart waits up to 5 minutes from v0.6.5 on.

Both ran on the same lab cluster with chart defaults plus
`api.db.driver=postgres`, CloudNativePG 1.31.0 and PostgreSQL 18.7. The panel
was at `1d2af960` in the first run and at `ab767f4e` in the second. The
[README of the tool](../test/e2e/cmd/db-soak/README.md) says how to repeat it.

## Limits of these results

- Four hours, and 24 hours for the bundled database. Growth that takes days to
  show was not tested.
- One long run of the whole panel and two of the database. Small differences
  mean nothing.
- 27 servers. Stability at several hundred servers was not tested.
- Backups, restores, mods, SFTP, tunnels and sleeping servers were not part of
  the load.
- The 4-hour run used SQLite. The 24-hour runs on PostgreSQL had one light
  client and no game servers.
- Simulated pods have no kubelet. When a fake node misses its heartbeat during
  an outage, the test itself marks its pods ready again. That did not happen in
  this run.

## How it was measured

| | |
| --- | --- |
| Date and version | 2026-12-23, `9f6e6d34` (master at `543d4005` plus the fix to the test's setup), after v0.6.4 |
| Machine | GitHub-hosted runner, 4 CPUs, 16 GB memory, everything on it ([run 51400507125](https://github.com/GameplanePanel/Gameplane/actions/runs/51400507125)) |
| Cluster | kind, Kubernetes v1.37.0, one real node, SQLite database |
| Fleet | 25 servers simulated by [KWOK](https://kwok.sigs.k8s.io/), 2 with a real pod and agent |
| Load | 5 dashboard users, and the connections and server operations listed above |

## Run it yourself

The test is the `--soak` mode of `test/e2e/cmd/scale-bench`. It needs a
disposable cluster, and `run.sh` makes one with kind:

```sh
cd test/e2e/cmd/scale-bench
./run.sh up
./run.sh run --label defaults --soak 24h
./run.sh down
```

`make scale-stability DURATION=4h` does the first two steps from the repository
root. Both forms also run on a disposable cluster you name, see
[test clusters](contributing.md#test-clusters).

The result is `tmp/scale-bench/soak.md` in the repository, rewritten after
every cycle. It starts with the verdict and the list of problems. The
[README](../test/e2e/cmd/scale-bench/README.md) explains the options and what
counts as a problem.

On GitHub, the `stability` workflow does the same on a hosted runner: Actions,
then **stability**, then **Run workflow**, with a duration of up to about 5
hours (`gh workflow run stability.yaml --ref master -f duration=4h`). The
result is the job summary and the `stability` artifact. It also runs by itself on
`master` for 4 hours on the 1st of each month. No pull request runs it.

A run always tests the commit it was started on, and writes that commit into
the summary and into `commit.txt` in the artifact. The
[release qualification report](contributing.md) lists the stability test as
**not run** unless a run exists for the released commit itself, so for a
release, start the workflow on the commit that will be tagged.
