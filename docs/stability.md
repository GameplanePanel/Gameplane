# Stability

Whether the panel stays healthy when it runs for a long time under steady use:
what was tested, what was measured, and how to repeat it. For how the panel
behaves as the number of servers grows, see [Scalability](scalability.md).

These results are about the operator, the API and the agent. Most game pods
were simulated, so this page says nothing about how a game behaves over days.

## Summary

- **Nothing leaked and nothing failed in the runs so far.** Under constant use,
  the idle goroutines, open files and memory of the operator, the API and the
  agents stayed level, all 10,000 connections and 216 server operations
  succeeded, no process restarted by itself, and after cleanup no object was
  left in the cluster.
- **The longest run so far lasted 35 minutes.** That is enough to catch a leak
  per connection or per server operation, because thousands of them fit in it.
  It is not enough to catch what grows by the hour. The
  [`stability` workflow](#run-it-yourself) does the same run for hours and has
  not been run yet.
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
SQLite. Seven cycles of 3 minutes of load and 2 minutes of quiet.

### Idle readings

The first two cycles are warm-up. The table shows cycles 3 and 7.

| Process | Goroutines | Open files | Go heap | Memory |
| --- | --- | --- | --- | --- |
| Operator | 424 and 424 | 11 and 11 | 20.2 and 19.5 MiB | 79.8 and 80.3 MiB |
| API | 61 and 61 | 16 and 16 | 12.0 and 13.1 MiB | 75.2 and 75.6 MiB |
| Agent, first server | 14 and 14 | 12 and 12 | 4.3 and 4.6 MiB | 24.8 and 24.9 MiB |
| Agent, second server | 14 and 14 | 12 and 12 | 4.5 and 3.3 MiB | 24.4 and 25.1 MiB |

Goroutines and open files did not move by one in any cycle. Heap and memory
moved by about 1 MiB in both directions, with no trend. The operator's work
queues were empty at every reading. No kind of stored object grew.

### Work done without a failure

| What | Times | Failed |
| --- | --- | --- |
| Console opened, command answered, closed | 4,678 | 0 |
| Live log opened, first line read, closed | 2,297 | 0 |
| Event stream opened and dropped | 1,663 | 0 |
| File list read through the agent | 1,663 | 0 |
| Dashboard requests | 3,294 | 0 |
| Server created, then deleted | 57 | 0 |
| Server stopped, then started | 51 | 0 |

A new server was `Running` after 21 s in every cycle (20 s of that is the wait
for the agent's first heartbeat), a stop took 0.6 s and a start 0.6 s. None of
these times changed over the run.

An earlier run with 10-minute cycles was cut short in its fourth cycle when the
test machine restarted. Its three complete cycles showed the same: 11,500
connections and 246 server operations without a failure, and level readings.

### Recovery from restarts

| Restart | Dashboard and live log work again | Everything settled | A new server afterwards |
| --- | --- | --- | --- |
| Kubernetes API server, first | 7 s | 15 s | 21 s |
| Kubernetes API server, second | 16 s | 40 s | 21 s |
| Gameplane API | 10 s | 10 s | 21 s |
| Operator | 14 s | 22 s | 21 s |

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

## Limits of these results

- 35 minutes is a short run. The readings prove little about slow growth.
- One machine, one run. Small differences mean nothing.
- 27 servers. Stability at several hundred servers was not tested.
- Backups, restores, mods, SFTP, tunnels and sleeping servers were not part of
  the load.
- SQLite only. PostgreSQL was not tested.
- Simulated pods have no kubelet. When a fake node misses its heartbeat during
  an outage, the test itself marks its pods ready again. That did not happen in
  this run.

## How it was measured

| | |
| --- | --- |
| Date and version | 2026-12-23, master at `de80673d`, after v0.6.4 |
| Machine | Cloud VM, 4 vCPU, 16 GB memory, everything on it |
| Cluster | kind, Kubernetes v1.34.3, one real node, SQLite database |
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

The result is `tmp/scale-bench/soak.md` in the repository, rewritten after
every cycle. It starts with the verdict and the list of problems. The
[README](../test/e2e/cmd/scale-bench/README.md) explains the options and what
counts as a problem.

On GitHub, the `stability` workflow does the same on a hosted runner: Actions,
then **stability**, then **Run workflow**, with a duration of up to about 5
hours (`gh workflow run stability.yaml --ref master -f duration=4h`). The
result is the job summary and the `stability` artifact. No pull request and no
schedule runs it.

A run always tests the commit it was started on, and writes that commit into
the summary and into `commit.txt` in the artifact. The
[release qualification report](contributing.md) lists the stability test as
**not run** unless a run exists for the released commit itself, so for a
release, start the workflow on the commit that will be tagged.
