# Relay readiness and registration identity

The frp/Playit wrapper's process health and its provider connection are separate.
On Pod TCP port 8091, `/healthz` reports that the wrapper's HTTP server is alive,
`/readyz` returns 200 only when the provider connection and configured forwards
are confirmed. Both answer `ok` or `not ok` and nothing else; the state behind
the answer is in the metrics on port 9092, which ask for the
[monitoring certificate](monitoring.md#encrypted-scrapes). The operator installs a startup probe on `/healthz` and
a readiness probe on `/readyz` for frp. Playit uses `/healthz` for Pod readiness
because its pinned provider cannot supply live connection evidence. An external relay outage does not trigger a
liveness restart of the wrapper.

Provider checks run every two seconds with a two-second query deadline. Local
observations expire after ten seconds, and child exit immediately clears them.
The operator also requires the current Deployment generation, updated replicas
and the expected readiness probe; an old Pod without the probe cannot satisfy
the new readiness contract. Configured addresses remain visible while the
connection is unconfirmed, but `TunnelReady` is not true. The flow below shows how the probes depend on the provider's evidence:

```mermaid
flowchart TD
    C["Provider check every 2 s, 2 s deadline (frp: frpc status API on 127.0.0.1:7400)"] --> O["Local observation, expires after 10 s"]
    O --> Q{"Connection and every forward confirmed?"}
    Q -- yes --> OK["/readyz 200: Pod Ready, TunnelReady can be True"]
    Q -- no --> NR["/readyz 503: Pod NotReady, TunnelReady not True"]
    O -. "Playit only" .-> PH["Pod readiness via /healthz; TunnelReady is AwaitingAddress until an address<br/>is assigned, then RelayConnectionUnknown"]
```

## frp

The generated frpc TOML sets `user` to the immutable GameServer UID. The wire
registration is `<UID>.<advertised-port-name>`; the GameTemplate's port names and
`remotePorts[].name` do not change. Pod and container restarts reuse the UID.
Deleting and recreating a GameServer creates a new identity, including when its
namespace and name are reused. Distinct clusters' UIDs also separate their
registrations on a shared frps.

frpc's authenticated status API listens only on `127.0.0.1:7400`. It uses the
mounted token as its local admin password; it is never exposed by a Service or
forwarded from the public relay. The wrapper does not use an environment HTTP
proxy or follow redirects for this request. Every configured TCP/UDP proxy must
appear with the matching name and protocol, a `running` status and no error.
Authentication failure, an occupied registration, absent proxy or unavailable
local API cannot produce readiness. This confirms the relay registrations, not
the health of a sleeping game backend.

Application heartbeat settings are five seconds between requests and fifteen
seconds before a silent control connection is closed; TCP multiplex keepalive
also uses five seconds. Allow the provider detection interval, local check and
Kubernetes probe/reconcile intervals for an outage to reach the dashboard.

### Upgrade and replacement

Upgrade the operator and tunnel image together. The new image requires
`GAMESERVER_UID`, so a mixed old-operator/new-image installation fails closed.
The upgraded operator reconciles existing tunnel Deployments in place, replaces
their Pod templates with the UID environment variable and current probes, and
uses Recreate to retire the old client before starting its replacement. No
manual Deployment environment edit is required; upgrade the operator first or
together with its configured tunnel image.
Existing unprefixed proxy names change to UID-prefixed names. Stop the old
client, wait for frps to unregister its old proxies and release their public
ports, or remove those registrations using the frps administrator's normal
procedure. Readiness stays false while a port is still occupied. Do not remove
an unrelated GameServer's registration to make an upgrade succeed.

The operator uses one replica and the Recreate strategy for relay Deployments.
It never deliberately rolls out two clients with the same provider identity.
Replacement has a short forwarding interruption while the old connection
closes and the new one registers. When a deleted old Pod's node is unreachable,
wait for frps to expire its old session before expecting the replacement ready.
Do not manually scale a relay Deployment above one replica.

## Playit connection evidence

The pinned Playit v1.0.10 IPC v2 contract exposes lifecycle and address
assignment, but no authenticated relay heartbeat or connection timestamp.
Its daemon caches `Running` after a successful API refresh and leaves that
cache unchanged when later refreshes fail. Receiving another `get_state`
response therefore cannot prove that a relay is connected or refresh a health
lease. Process age and the presence of an assigned address do not prove it
either.

Gameplane keeps reporting assigned addresses, but Playit's relay `/readyz` returns
503 and `TunnelReady` reports `RelayConnectionUnknown`; before assignment it
reports `AwaitingAddress`. Its Kubernetes readiness probe uses `/healthz`, so a
running wrapper can become Pod Ready while its connection evidence remains
unknown. The child keeps running and forwarding when it can, and Kubernetes does
not restart it solely for this unknown connection state. The JSON status distinguishes known assignment from
unknown connection. This is a deliberate limitation of the pinned provider,
not a claim that every Playit tunnel is disconnected.

Positive Playit readiness requires a future provider interface that exposes
fresh, authenticated relay connection evidence, or a separately designed
end-to-end probe. The relevant upstream definitions are
[the IPC model](https://github.com/playit-cloud/playit-agent/blob/v1.0.10/packages/playit-ipc/src/model.rs)
and [the daemon's cached lifecycle publisher](https://github.com/playit-cloud/playit-agent/blob/v1.0.10/packages/playitd/src/daemon.rs).

## Retry and resource policy

The restart delay grows after each unexpected exit and resets only after a healthy minute:

```mermaid
stateDiagram-v2
    [*] --> Running
    Running --> Backoff: child exits, clean or not
    Backoff --> Running: wait 1, 2, 4, 8 s ... capped at 300 s
    Running --> Healthy: readiness confirmed
    Healthy --> Running: failed or stale observation
    Healthy --> Backoff: child exits
    Healthy --> Reset: one uninterrupted minute
    Reset --> Running: delay reset
```

Unexpected child exits, including clean exits, wait 1, 2, 4, 8 seconds and so on,
up to 300 seconds, before another attempt. Cancellation interrupts the wait.
There is no jitter, as requested by the maintainer. Retry escalation resets only
after one uninterrupted minute of confirmed provider readiness. A failed or
stale observation breaks that interval. A long-lived disconnected process does
not reset it. Playit's unsupported connection evidence cannot reset it either.
The embedded Tailscale loop uses the same interval, fed by confirmed online
tailnet status and active forwarding listeners rather than process lifetime.

Resources use the existing `operator.tunnelResources` Helm value and
`--tunnel-resources` operator flag from the workload-resource policy. Omitted or
null configuration defaults to requests of 25m CPU and 64Mi memory, with no
limits. A non-null empty object explicitly clears defaults; supplied requests
and limits replace them. These are scheduling reservations, not a fleet
capacity guarantee. Readiness and replacement changes preserve this contract.

## Forwarding capacity

The embedded Tailscale relay exports the following series on port 9092 at
`/metrics`. A Ready relay can have full queues. Readiness measures the
connection and listeners, while these series measure the local forwarding path.

| Series | Meaning |
| --- | --- |
| `gameplane_tunnel_forward_metrics_supported` | 1 for Tailscale, 0 for frp and Playit. Those child processes own their data paths, so their forwarding series are absent. |
| `gameplane_tunnel_active_flows{protocol}` | Admitted TCP connections or UDP peer sessions, including upstream dial time. Protocol is `tcp` or `udp`. |
| `gameplane_tunnel_flow_rejections_total{protocol}` | TCP accepts closed at the shared limit, or incoming UDP datagrams from a peer for which no slot was available. A retry from the same UDP peer counts again. |
| `gameplane_tunnel_udp_queue_drops_total` | Datagrams discarded on arrival at an existing full peer queue. |
| `gameplane_tunnel_udp_forwarded_packets_total{direction}` | Successful datagram writes. Use `rate(...[1m])` for packets per second. Directions are `to_backend` and `to_client`. |
| `gameplane_tunnel_udp_forward_duration_seconds{direction}` | Histogram from local receipt through successful write, including the queue wait toward the backend. The echo client measures round-trip time. |

Counters span listener retries and reset on process restart. A successful UDP
write records handoff to the local socket. A datagram can still be lost
downstream, during dialing, or when a session ends.

The Helm values `operator.tailscaleMaxSessions` (default 128, range 1–256)
and `operator.tailscaleUDPQueue` (default 4, range 1–16) apply to every
Tailscale relay. Sessions × (queue + 1) must be at most 640. This keeps
queued datagrams and per-session receive buffers within the default worst-case
payload budget of about 40 MiB. The relay also needs memory for listeners,
socket buffers, workers, tsnet and the Go runtime. Changing the values replaces
the affected relay Pods. frp and Playit retain their provider-managed limits.

## Comparing direct and relayed UDP

Build `./cmd/relay-load` in the `tunnel` module and run its echo endpoint on
an isolated test backend. Expose the same UDP port through both the direct and
provider routes. Run the driver on one client host with access to both paths.

```sh
relay-load -echo 0.0.0.0:9000 -echo-tcp 0.0.0.0:9000 -bytes 256
# On the client, substituting the addresses reachable from that host:
relay-load -clients 32 -hz 128 -bytes 256 -seconds 30 direct.example:9000 relay.example:9000
relay-load -network tcp -clients 32 -hz 128 -bytes 256 -seconds 30 direct.example:9000 relay.example:9000
```

With `-network tcp`, each client holds one TCP connection and sends
fixed-size messages on the same schedule. A message still unanswered at the
end of the drain counts as lost, which over TCP means a stalled stream rather
than a dropped packet. The TCP echo needs the same `-bytes` as the client.

Each target gets the same number of sockets, send schedule and payload size.
The driver emits a JSON object per target with scheduled sends, actual sends,
unique echoes within a one-second drain, late generator ticks, observed send
rate, loss percentage, and p95/p99 RTT and jitter in milliseconds. Jitter is
the absolute RTT difference for consecutive received sequence numbers on one
socket. Absent percentiles are null. Compare actual sends with the offered
rate before attributing a shortfall to the relay.

For a saturation trial, set the session limit below the number of clients.
Capture counter deltas between scrapes and compare UDP rejections and queue
drops with the client's missing echoes. Repeat both target orders at increasing
load on the same hardware. Record image digest, provider/route (including
direct tailnet or DERP), CPU and memory limits, relay CPU seconds during each
trial, offered and achieved packet rates, loss, jitter and RTT percentiles.
The sustainable rate is the highest repeated load meeting the game's declared
loss and latency limits with the generator keeping pace.

The amd64 tunnel CI job runs the driver against direct loopback echo and the
local Tailscale forwarding code. Its profile step prints CPU and allocation
hot spots under 32 clients at 128 Hz. It bypasses tsnet transport. Hosted
Tailscale direct/DERP and Playit rates require separate provider runs.

### Isolated FRP capacity qualification

On November 11, 2026, the actual frpc and frps processes forwarded UDP over a
loopback TCP connection on a Core i9-13900K Linux/WSL2 runner (kernel
6.18.54.1). The generator and echo process each had one logical CPU. Both FRP
processes shared a third. This topology measures software forwarding with a
finite relay CPU budget. WAN latency, cross-node CNI and hosted FRP capacity
remain unqualified.

Build the driver in `tunnel` with `go build -o /tmp/relay-load ./cmd/relay-load`.
Build frpc using the pinned Go module in `tunnel/frpc` and take frps from the
upstream FRP 0.71.0 Linux/amd64 archive (SHA-256
`84f27e39f11169f7adcef8e8b70c9329de17747b1f14dad9fb95eef5682ea716`).
On a Linux host with Python 3.11+, `taskset` and three available CPUs:

Run these from a Gameplane checkout with the tunnel submodule initialised (`hack/submodules.sh init`).

```sh
(cd tunnel/frpc && CGO_ENABLED=0 GOWORK=off go build -trimpath -mod=readonly -tags frpc,noweb -o /tmp/frpc github.com/fatedier/frp/cmd/frpc)
python3 tunnel/bench/frp_udp.py --relay-load /tmp/relay-load --frpc /tmp/frpc --frps /tmp/frps --clients 8 32 64 128 --seconds 10
```

Each client sent a 256-byte datagram at 128 Hz. Two series each ran both
route orders. The second series also sampled the FRP dashboard's per-proxy
payload byte counters. Columns give the worst measurement across four trials
per route and rate. CPU is the largest combined frpc + frps CPU-seconds delta
per ten-second trial, including the driver's final one-second receive window.

The [first series](https://github.com/GameplanePanel/tunnel/blob/master/bench/results/frp-loopback-series-1.jsonl) and
[counter-instrumented series](https://github.com/GameplanePanel/tunnel/blob/master/bench/results/frp-loopback-series-2.jsonl)
contain all 32 direct and relayed trial records, the runner kernel and the
SHA-256 digest of each executable.

| Offered packets/s | Route | Minimum sent/s | Loss % | RTT p95/p99 ms | Jitter p95/p99 ms | Relay CPU s |
|---:|---|---:|---:|---:|---:|---:|
| 1,024 | Direct | 1,024 | 0 | 0.14 / 0.19 | 0.07 / 0.13 | 0.00 |
| 1,024 | FRP | 1,021.7 | 0 | 0.61 / 1.13 | 0.32 / 1.20 | 2.71 |
| 4,096 | Direct | 4,050.8 | 0 | 0.13 / 0.18 | 0.10 / 0.17 | 0.00 |
| 4,096 | FRP | 4,093.4 | 0 | 0.96 / 4.79 | 1.24 / 6.14 | 5.70 |
| 8,192 | Direct | 8,045.5 | 0 | 0.18 / 3.00 | 0.21 / 3.62 | 0.01 |
| 8,192 | FRP | 8,189 | 0.22 | 1.06 / 8.98 | 1.41 / 7.88 | 9.16 |
| 16,384 | Direct | 16,384 | 1.32 | 0.13 / 0.28 | 0.13 / 0.30 | 0.01 |
| 16,384 | FRP | 16,364.5 | 0.57 | 32.39 / 98.87 | 7.48 / 14.12 | 10.01 |

For a budget of at least 99% of offered sends, at most 0.1% loss and at most
5 ms each for p99 RTT and jitter, 1,024 offered packets/s passed all four FRP
trials. At 8,192 packets/s one instrumented trial sent 81,920 datagrams. The
server counted 81,738 datagrams' worth of payload in each direction and the
client received 81,738. The direct route left the FRP counters unchanged. One
high-load direct trial also lost packets, so the host contributes variability.
Report the individual trials when repeating this procedure on a deployment.

### Cross-namespace FRP UDP and TCP comparison

On December 18, 2026, `tunnel/bench/frp_netns.py` ran each role in its own
Docker network namespace on one bridge: frps; the echo endpoint with frpc
beside it; and each client. Every packet crossed veth pairs and a Linux
bridge, the same path as between pods on a bridged CNI. Each role had one CPU
on a 4-vCPU Xeon 2.1 GHz Firecracker VM (kernel 6.18.44, cgroup v1, Docker
29.9.3, FRP 0.71.0). Every client sent a 256-byte message at 128 Hz, for
10 seconds per trial. Two series each ran both route orders, so every row is
the worst of four trials. Relay CPU is the combined frpc and frps
CPU-seconds per trial.

```sh
python3 tunnel/bench/frp_netns.py --image <image with /bin/frpc, /bin/frps, /bin/relay-load> --output series.jsonl
```

The [first series](https://github.com/GameplanePanel/tunnel/blob/master/bench/results/frp-netns-series-1.jsonl) and
[second series](https://github.com/GameplanePanel/tunnel/blob/master/bench/results/frp-netns-series-2.jsonl)
hold all 64 trial records.

| Offered packets/s | Protocol | Route | Minimum sent/s | Loss % | RTT p95/p99 ms | Jitter p95/p99 ms | Relay CPU s |
|---:|---|---|---:|---:|---:|---:|---:|
| 1,024 | UDP | Direct | 1,024 | 0 | 0.26 / 0.47 | 0.17 / 0.67 | 0.00 |
| 1,024 | UDP | FRP | 1,024 | 0 | 0.82 / 1.17 | 0.34 / 1.09 | 6.65 |
| 4,096 | UDP | Direct | 4,095.8 | 0 | 0.25 / 0.77 | 0.22 / 1.17 | 0.01 |
| 4,096 | UDP | FRP | 4,096 | 0 | 0.76 / 1.12 | 0.37 / 0.92 | 15.77 |
| 8,192 | UDP | Direct | 8,190.9 | 0 | 0.24 / 0.48 | 0.19 / 0.79 | 0.00 |
| 8,192 | UDP | FRP | 8,192 | 0.01 | 6.21 / 11.74 | 5.97 / 10.47 | 18.44 |
| 16,384 | UDP | Direct | 16,384 | 0 | 0.23 / 0.39 | 0.19 / 0.53 | 0.01 |
| 16,384 | UDP | FRP | 16,384 | 8.60 | 24.29 / 29.14 | 20.41 / 26.36 | 18.59 |
| 1,024 | TCP | Direct | 1,024 | 0 | 0.25 / 0.37 | 0.15 / 0.54 | 0.00 |
| 1,024 | TCP | FRP | 1,024 | 0 | 1.03 / 2.69 | 1.23 / 2.86 | 5.09 |
| 4,096 | TCP | Direct | 4,095.8 | 0 | 0.27 / 0.54 | 0.20 / 0.91 | 0.01 |
| 4,096 | TCP | FRP | 4,096 | 0 | 0.51 / 0.71 | 0.29 / 0.61 | 13.79 |
| 8,192 | TCP | Direct | 8,192 | 0 | 0.26 / 0.42 | 0.20 / 0.58 | 0.00 |
| 8,192 | TCP | FRP | 8,192 | 0 | 0.72 / 1.12 | 0.46 / 1.02 | 17.43 |
| 16,384 | TCP | Direct | 16,370.2 | 0 | 0.26 / 0.40 | 0.21 / 0.51 | 0.01 |
| 16,384 | TCP | FRP | 16,384 | 0 | 18.23 / 24.65 | 15.47 / 23.16 | 18.08 |

Under the same budget as above (at least 99% of offered sends, at most 0.1%
loss, at most 5 ms each for p99 RTT and jitter), FRP passed all four trials
up to 4,096 packets/s for UDP and up to 8,192 packets/s for TCP. Direct
passed at every rate. At the first failing rate frpc and frps together used
about 1.8 of their 2 CPUs. Relay CPU sets the limit, so give the relay more
CPU before adding players to a game near that rate. TCP lost nothing
because every leg is a TCP stream that retransmits: overload shows as delay,
not loss.
UDP over FRP rides the same TCP work connection, so overload first shows as
delay and then as loss.

### Tailscale relay on a private Headscale

On December 20, 2026, `tunnel/bench/tailscale_headscale.py` ran the real
`tunnel` binary in Tailscale mode against a self-hosted Headscale v0.29.8 with
its embedded DERP region (tsnet reads the control server from
`TS_CONTROL_URL`). Each role had its own Docker network namespace and one CPU:
Headscale, the echo endpoint, the relay, and eight tailnet peers running
`tailscaled` with a TUN device. Four peers used the direct WireGuard path. The
other four set `TS_DEBUG_ALWAYS_USE_DERP=true`, and `tailscale ping` confirmed
they went through the DERP server. The relay kept its defaults (128 sessions,
UDP queue 4). Every socket sent a 256-byte message at 128 Hz for 10 seconds.
After each UDP relay trial the script waited 32 seconds, so the relay's
30-second UDP sessions expired before the next trial. The
[result file](https://github.com/GameplanePanel/tunnel/blob/master/bench/results/tailscale-headscale-series-1.jsonl)
holds the routes each peer took, the per-peer results, and the relay CPU,
DERP CPU and relay counter deltas for every trial.

**One peer.** A tailnet address may hold a quarter of the session budget (32
of 128), shared by UDP and TCP. When one peer drove 64 UDP sockets, 50% of its
datagrams were lost; with 128 sockets, 75%. In both cases the
`gameplane_tunnel_flow_rejections_total{protocol="udp"}` delta matched the
missing datagrams exactly (40,960 and 122,880). Refused TCP connections are
closed, so over TCP the client's achieved rate stalls at about 4,100 sends/s
instead of showing loss. A peer that has just used its share for UDP is also
refused TCP until those UDP sessions go idle.

**Four peers.** Here the load is split so that no peer exceeds its share. Each
row is the worse of two trials, one in each of two series that reversed the
route order, and each trial combines the four peers. Relay CPU is CPU-seconds per 11-second trial, with a 1-CPU limit.

| Offered packets/s | Protocol | Route | Loss % | RTT p95/p99 ms | Jitter p95/p99 ms | Relay CPU s |
|---:|---|---|---:|---:|---:|---:|
| 1,024 | UDP | Direct | 0 | 0.34 / 0.66 | 0.25 / 0.96 | 0.02 |
| 1,024 | UDP | Tailscale direct | 0 | 1.06 / 1.69 | 0.49 / 1.52 | 4.04 |
| 1,024 | UDP | Tailscale DERP | 0 | 1.49 / 2.36 | 0.70 / 1.83 | 3.92 |
| 4,096 | UDP | Direct | 0 | 0.26 / 0.53 | 0.22 / 1.03 | 0.02 |
| 4,096 | UDP | Tailscale direct | 0 | 1.13 / 2.21 | 0.85 / 2.44 | 7.51 |
| 4,096 | UDP | Tailscale DERP | 0 | 2.32 / 4.13 | 1.68 / 3.56 | 6.86 |
| 8,192 | UDP | Direct | 0 | 0.28 / 0.59 | 0.25 / 0.93 | 0.03 |
| 8,192 | UDP | Tailscale direct | 0 | 3.15 / 5.73 | 2.50 / 4.83 | 8.73 |
| 8,192 | UDP | Tailscale DERP | 0.65 | 6.70 / 15.50 | 4.49 / 8.13 | 7.61 |
| 16,384 | UDP | Direct | 0 | 0.35 / 0.81 | 0.34 / 1.20 | 0.02 |
| 16,384 | UDP | Tailscale direct | 0.25 | 19.24 / 36.71 | 7.73 / 14.26 | 9.62 |
| 16,384 | UDP | Tailscale DERP | 5.64 | 24.75 / 51.57 | 8.00 / 13.80 | 8.75 |
| 1,024 | TCP | Direct | 0 | 0.36 / 0.67 | 0.25 / 0.89 | 0.02 |
| 1,024 | TCP | Tailscale direct | 0 | 1.30 / 1.87 | 0.71 / 1.52 | 4.71 |
| 1,024 | TCP | Tailscale DERP | 0 | 1.70 / 2.48 | 0.89 / 1.85 | 4.50 |
| 4,096 | TCP | Direct | 0 | 0.27 / 0.43 | 0.21 / 0.49 | 0.02 |
| 4,096 | TCP | Tailscale direct | 0 | 2.67 / 5.01 | 2.10 / 4.24 | 8.43 |
| 4,096 | TCP | Tailscale DERP | 0 | 3.90 / 58.00 | 2.85 / 7.86 | 7.26 |
| 8,192 | TCP | Direct | 0 | 0.31 / 0.56 | 0.27 / 0.87 | 0.03 |
| 8,192 | TCP | Tailscale direct | 0 | 5.62 / 9.76 | 4.22 / 7.45 | 9.61 |
| 8,192 | TCP | Tailscale DERP | 0 | 261.69 / 592.58 | 8.59 / 199.25 | 8.67 |
| 16,384 | TCP | Direct | 0 | 0.37 / 0.57 | 0.32 / 0.60 | 0.02 |
| 16,384 | TCP | Tailscale direct | 0 | 1,039.18 / 1,586.62 | 27.16 / 198.77 | 10.24 |
| 16,384 | TCP | Tailscale DERP | 0.27 | 2,575.28 / 4,232.19 | 23.66 / 205.70 | 10.15 |

Against the budget above, the relay with one CPU passed UDP up to 4,096
packets/s on both routes, and TCP up to 1,024 packets/s. From 8,192 packets/s
the relay used its whole CPU limit. Its UDP queue-drop counter stayed at zero:
overload showed first as delay. On DERP, loss appeared before it did on the
direct path. The DERP server was 1 ms away, so these rows show forwarding
cost, not WAN latency. Up to 14 containers shared the 4-vCPU host (the same VM
as the FRP comparison above), so rows above 4,096 packets/s include host
contention. More relay CPU raises throughput, but it does not change the
per-address share, which is a quarter of the sessions (at least two). The
share is keyed by tailnet source address, so players behind an ordinary NAT
still count separately. When one tailnet address, such as a subnet router
that forwards for many clients, needs more flows, raise
`operator.tailscaleMaxSessions` and lower `operator.tailscaleUDPQueue` so that
sessions × (queue + 1) stays at most 640. With the default queue of 4, at most
128 sessions are accepted.

### Routes not yet measured

All of these results come from one host. Real nodes over a CNI, a WAN path,
the hosted Tailscale coordination and DERP service, and Playit remain open in
[#976](https://github.com/GameplanePanel/Gameplane/issues/976). Repeat these
procedures with the client, relay and endpoint on separate nodes, record the
route actually taken, and add each provider's result here.

## Regression coverage

The CI optional-components lifecycle test runs two GameServers from the same
TCP/UDP echo template against one real frps, with different remote ports. An
independent client Pod checks replies identify the intended backend through
both protocols. It also covers registration rejection, replacement isolation,
invalid credentials, a shared relay outage and recovery, and credential-free
logs. Unit tests cover UID validation/stability, namespace/recreation identity,
status decoding, stale expiry, bounded retries/cancellation, healthy-interval
reset, old-deployment readiness, Playit's cached-running limitation, and
resource override removal. These regression tests are executed in CI.
