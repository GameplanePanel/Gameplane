# Monitoring games and relays

Gameplane exports the existing agent CPU, process memory, disk and player gauges,
optional game performance measurements, and relay health. Prometheus and Grafana
are optional. A monitor resource alone does not prove discovery or network access.

The monitors, alert rules and dashboards are the add-on chart
`gameplane-monitoring`, installed next to the main chart; they form this pipeline.
Agent and tunnel metrics are scraped by PodMonitors; the operator and API are
scraped by ServiceMonitors. Every metrics port speaks HTTPS and answers only to
the monitoring certificate, see [Encrypted scrapes](#encrypted-scrapes). The telemetry receiver, the SFTP
endpoint and the DNS hub have `serviceMonitor` and `prometheusRule` settings of
their own. Each ServiceMonitor and PodMonitor sets a
`gameplane_component` target label.

```mermaid
flowchart LR
  agent["Agent sidecar :9090 metrics (mTLS)"] --> pma["PodMonitor gameplane-agent"]
  tunnel["Tunnel relay :9092 metrics (mTLS)"] --> pmt["PodMonitor gameplane-tunnel"]
  op["Operator :8080 metrics (mTLS)"] --> smo["ServiceMonitor gameplane-operator"]
  api["API :9090 metrics (mTLS)"] --> sma["ServiceMonitor gameplane-api"]
  pma --> prom["Prometheus"]
  pmt --> prom
  smo --> prom
  sma --> prom
  sftp["SFTP :9102 metrics (mTLS, optional)"] --> smf["ServiceMonitor gameplane-sftp"]
  dns["DNS hub :8443 metrics (mTLS, optional)"] --> smd["ServiceMonitor gameplane-dns-hub"]
  smf --> prom
  smd --> prom
  prom --> rules["PrometheusRule alerts (API, operator, backups, servers, scrape, relay, workload)"]
  cm["Dashboard ConfigMap (label grafana_dashboard=1)"] --> graf["Grafana sidecar"]
  graf -- "queries" --> prom
```

## Complete setup

The quickest path is kube-prometheus-stack with
[`examples/monitoring/kube-prometheus-stack-values.yaml`](examples/monitoring/kube-prometheus-stack-values.yaml).
From the repository root, with your installed release as `<version>` (the chart in
the checkout would switch your images to `edge`):

```sh
helm upgrade --install monitoring \
  oci://ghcr.io/prometheus-community/charts/kube-prometheus-stack \
  --namespace monitoring --create-namespace \
  -f docs/examples/monitoring/kube-prometheus-stack-values.yaml
helm install gameplane-monitoring \
  oci://ghcr.io/gameplanepanel/charts/gameplane-monitoring \
  --version <version> --namespace gameplane-system \
  -f docs/examples/monitoring/gameplane-monitoring-values.yaml
```

The add-on needs that release name, the namespace of the Gameplane release and the
version of the main chart; anything else stops with the right command. It reads the
game namespaces and the shape of the panel when it renders: after you change
`operator.gameNamespaces`, `networkPolicies.enabled` or `api.db.bundled` in the main
chart, run `helm upgrade` on the add-on again. A render without a cluster
(`helm template`, Argo CD) takes them from `main.*`, which repeats the ConfigMap
`gameplane-install`.

For any other setup, install the Prometheus Operator and its CRDs first. Apply
[`examples/monitoring/gameplane-monitoring-values.yaml`](examples/monitoring/gameplane-monitoring-values.yaml)
to the add-on and deploy
[`examples/monitoring/prometheus.yaml`](examples/monitoring/prometheus.yaml), or
copy that resource's selectors into your existing Prometheus configuration.

The examples agree on the `monitoring: gameplane` monitor/rule label, discover
both `gameplane-system` and `gameplane-games`, and place Prometheus in `monitoring`.
Change all three files/settings together when renaming namespaces. With
kube-prometheus-stack, configure `prometheus.prometheusSpec.serviceMonitorSelector`,
`podMonitorSelector`, their namespace selectors and `ruleSelector` to match the
example. Do not leave the chart's default release-label selector pointing at a
different Helm release. The Grafana sidecar must watch ConfigMaps labeled
`grafana_dashboard: "1"` in the Gameplane release namespace.

The add-on installs monitors, rules and dashboards unless you turn one off
(`serviceMonitors.enabled`, `rules.enabled`, `dashboards.enabled`). Check Prometheus **Status → Targets** for agent and tunnel targets with `up=1`,
then query `gameplane_agent_players_online` and `gameplane_tunnel_ready`.
Unknown player counts are absent even when scraping works.

The agent and tunnel PodMonitors live in the namespace of the Gameplane release,
beside the certificate they name. Their target lists include the primary games
namespace and every entry in `operator.gameNamespaces`.
Ensure Prometheus honors PodMonitor namespace selectors and can list and watch
pods in each target namespace. Provision the same approved scraper ingress in
additional namespaces that enforce default deny, and allow Prometheus egress.
Workload alerts select the same explicit list of namespaces.

For installations using `networkPolicies.tenantIsolation: true`, the add-on
installs the approved scraper ingress in every managed game namespace. Tenant
operators should query a tenant-scoped Prometheus endpoint or a datasource
that enforces their namespace. A Grafana variable filters a view and grants no
authorization. Keep the fleet-wide Prometheus credentials with operators.

`GameplaneScrapeUnavailable` fires when a discovered endpoint stays down.
`GameplaneScrapeTargetMissing` compares discovered targets with running
agent/tunnel containers on Gameplane-labeled pods. Enable kube-state-metrics
pod label collection for `app.kubernetes.io/name` (for example
`--metric-labels-allowlist=pods=[app.kubernetes.io/name]`) and scrape its
container-running and pod-label metrics to enable that comparison.

With the operator and its NetworkPolicies enabled, the add-on requires a nonempty
`serviceMonitors.scrapeNamespaceSelector`. Missing configuration fails with a
message naming the setting. If another system owns the policies, set
`serviceMonitors.externallyManagedPolicy: true`; that flag opens no traffic.
Supply your own ingress policies selecting `app.kubernetes.io/name: gameplane-game`
on TCP 9090 and `app.kubernetes.io/name: gameplane-tunnel` on TCP 9092, with a
namespace selector for the scraper. Restricted Prometheus egress policies must
also allow those destinations, DNS and API discovery.

For enforced isolation, configure `networkPolicies.strict: true` with the
actual kubelet and API endpoints. With per-server probe ingress enabled,
leave `networkPolicies.probePorts: []`. Each game receives its own probe ports.
Every explicit shared port grants kubelets access to that port on **all** game
pods. If you disable per-server probe ingress, list the shared ports explicitly:
an empty list in that legacy mode opens every game-pod port to the kubelet CIDRs.
Use the dedicated scrape policies for metrics. The CI monitoring bucket
uses Cilium and actual node/API addresses, tests a scraper in a separate
namespace, revokes/restores the scrape policy, and checks an unapproved namespace
cannot reach agent metrics.

## Encrypted scrapes

Every metrics port asks for a client certificate of the install's own authority
that names the part `monitoring`. No other certificate opens a metrics port, and
this one opens nothing else: not the API, not a console, not a file.

With the add-on there is nothing to set up. It asks for the certificate, the
issuer writes it to the Secret `gameplane-pki-monitoring` in the release namespace
and renews it, and every monitor names that Secret. The Prometheus Operator reads
the Secret through the Kubernetes API, so its service account must be allowed to
read Secrets in the release namespace; its own manifests and kube-prometheus-stack
allow that.

A server that already ran when you upgraded to this version keeps its old agent,
with its old plain metrics port, until its next restart. Prometheus does not scrape
it until then. A relay is replaced during the upgrade.

### Your own scrape settings

Without the add-on, ask the issuer for the certificate yourself. It writes the
Secret within a minute:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: gameplane-pki-parts-own-monitoring
  namespace: gameplane-system
  labels:
    gameplane.local/pki-parts: "true"
data:
  parts.json: '[{"role":"monitoring","calls":true}]'
```

Then give each scrape job the three files of the Secret and the name in the
certificate of its target:

| Target | Port | `server_name` |
|---|---|---|
| Operator | 8080 | `gameplane-operator.<release-namespace>.svc` |
| API | 9090 | `gameplane-api.<release-namespace>.svc` |
| Agent of a server | 9090 | `agent.metrics.gameplane.internal` |
| Relay of a server | 9092 | `tunnel.metrics.gameplane.internal` |
| SFTP endpoint, with `serviceMonitor.enabled` | 9102 | `gameplane-sftp-metrics.<release-namespace>.svc` |
| DNS hub | 8443 | `gameplane-dns-hub` |
| Telemetry receiver | 9090 | `gameplane-telemetry-receiver.<release-namespace>.svc` |

`<release-namespace>` is the namespace of the `gameplane` release; these examples use
`gameplane-system`.

```yaml
scrape_configs:
  - job_name: gameplane-agents
    scheme: https
    tls_config:
      ca_file: /etc/prometheus/gameplane/ca.crt
      cert_file: /etc/prometheus/gameplane/tls.crt
      key_file: /etc/prometheus/gameplane/tls.key
      server_name: agent.metrics.gameplane.internal
    kubernetes_sd_configs:
      - role: pod
        namespaces: { names: [gameplane-games] }
    relabel_configs:
      - source_labels: [__meta_kubernetes_pod_container_port_name]
        regex: metrics-tls
        action: keep
      - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_name]
        regex: gameplane-game
        action: keep
```

Prometheus can mount a Secret only from its own namespace. When it runs in another
one, copy the Secret there with a tool that keeps the copy up to date: a copy made
once stops working when the certificate ends. Prometheus reads the files again by
itself. Keep the Secret as closed as your metrics.

## Dashboards

- **Overview:** API and operator health, fleet state, players, firing alerts and the
  time left on each certificate between Gameplane's parts.
- **API:** traffic, errors, latency, sign-ins, database, audit, notifications and SFTP.
- **Game Servers:** phase, players, CPU, memory, disk and network per server.
- **Backups:** backup and restore phases and the state of each schedule.
- **Operator:** reconcile errors, latency and work queues.
- **Workloads:** scrape health, relays, game performance and container pressure.

## Alerts

The `gameplane-platform` rule holds the alerts below, and `gameplane-certificates`
those on certificates. An alert for an optional
component is in a rule of its own (`gameplane-sftp`, `gameplane-dns`,
`gameplane-telemetry-receiver`) and needs that component's `prometheusRule.enabled`
and `serviceMonitor.enabled`. The other `...Down` alerts need
`serviceMonitors.enabled`.
A standalone panel (`api.standalone`) gets its ServiceMonitor and API dashboard,
but no alert rules except those of the bundled database.

### GameplaneAPIDown

No healthy API target for 5 minutes (critical).
Check the gameplane-api pods and logs, then Prometheus targets.
Fix the crashing pod, or the monitor selector or NetworkPolicy.

### GameplaneOperatorDown

No healthy operator target for 5 minutes (critical).
Check the gameplane-operator pods and logs, then Prometheus targets.
Fix the crashing pod, or the monitor selector or NetworkPolicy.

### GameplaneSFTPDown

No healthy SFTP metrics target for 5 minutes.
Check the gameplane-sftp pods and logs, then Prometheus targets.
Fix the pod, or allow the scraper in `serviceMonitor.scrapeNamespaceSelector` of the `gameplane-sftp` chart.

### GameplaneDNSHubDown

No healthy DNS hub target for 5 minutes. DNS records are not updated while the hub is down.
Check the gameplane-dns-hub pods, its TLS Secret and Prometheus targets.
Fix the pod, certificate or scraper policy.

### GameplaneTelemetryReceiverDown

No healthy telemetry receiver target for 5 minutes. Reports wait in the panels meanwhile.
Check the gameplane-telemetry-receiver pod and logs.
Fix the pod, or allow the scraper in `serviceMonitor.scrapeNamespaceSelector` of that add-on.

### GameplaneAPIErrorRate

More than 5% of requests return 5xx for 10 minutes, at 0.05 errors/s or more.
Find the failing route on the API dashboard and read the API logs.
Usually the database or the Kubernetes API is unavailable.

### GameplaneAPISlow

The p99 latency of all routes is above 2.5s for 15 minutes.
Look at the slowest routes, database waits and CPU throttling.
Give the API more CPU, or fix slow storage or a slow Kubernetes API.

### GameplaneDatabaseBusy

On average more than one request waits for a database connection.
Check database latency and disk, and which routes are busy.
Use faster storage. SQLite has a single connection.

### GameplaneAuditWriteFailed

An audit record was not written (critical). The action has no audit trail.
Check the database, its free space and the API logs.
Restore the database, then note the gap for your auditors. Records that only had to wait for the writer are written late and do not raise this alert.

### GameplaneAuditDeliveryFailed

The webhook or S3 sink lost events, or one of them failed every retry for 15 minutes. The database keeps the events until audit retention removes them. A failed S3 upload of stored events is retried and they wait; a single failure does not alert. An event whose database write failed has no stored copy: if S3 refuses it too, it is lost and counts as `dropped`. A receiver that answers 400 or 413 to every event, or redirects the POST, also shows as failing retries, and no event is skipped meanwhile.
Check the `sink` label, the receiver, its credentials and the API logs.
Fix the receiver. The webhook and S3 sinks resend the stored events that wait; lost ones must be exported if the database still has them.

### GameplaneNotificationFailed

A notification of this `kind` was not delivered.
Check the sink URL and Secret, and send a test from the dashboard.
Update the Secret or endpoint.

### GameplaneLoginFailures

More than 30 rejected logins in 10 minutes.
Check the audit log for source addresses and accounts.
Block the source at the ingress, or fix a client with an old password.

### GameplaneOperatorNoLeader

No replica holds the leader lease for 5 minutes. Nothing is reconciled.
Check operator logs and the Lease in the release namespace.
Fix API server access or RBAC, then restart the operator.

### GameplaneKubernetesAPIErrors

More than 5% of operator requests to the API server fail or are throttled.
Check API server health and the operator logs.
Fix the API server or reduce the load on it.

### GameplaneGameServerStuck

A server stays Pending, Starting or Stopping for 30 minutes.
Run `kubectl describe` on the GameServer and its pod.
Fix scheduling, the volume, the image pull or a hanging shutdown.

### GameplaneRestoreFailed

A new Restore entered Failed.
Run `kubectl get restores -A`, then read `status.message` of the failed Restore: it keeps the exit code of the worker. Events and Job logs help only soon after the failure, see below.
Fix the repository or the volume, then restore again.

### GameplaneBackupScheduleStale

The newest backup of the schedule has not succeeded for 6 hours.
Read `status.message` of the latest Backup of the schedule: it keeps the exit code of the worker.
Fix repository credentials, space or connectivity, then run a backup.

A finished backup or restore Job is deleted with its logs after 10 minutes, and Kubernetes keeps events for about an hour by default. By the time this alert fires, only the status is sure to be left. To see the full log, start a new backup and follow its Job.

Exit codes of the `restic` and `restic-init` containers:

| Code | Meaning |
|---|---|
| 1 | Any other failure, such as refused storage credentials, no network or no repository |
| 3 | Some game files could not be read |
| 10 | The repository does not exist (restores only) |
| 11 | The repository stayed locked |
| 12 | Wrong repository password |

### GameplaneBackupScheduleOverdue

The next run is more than 15 minutes late.
Check the BackupSchedule status and the operator logs.
Restore the operator, or correct the schedule.

### GameplaneClusterUnhealthy

A registered cluster is Unhealthy for 10 minutes.
Check the Cluster conditions, its kubeconfig and the network.
Renew the kubeconfig or restore connectivity.

### GameplaneDiskNearlyFull

A game volume is over 90% full for 15 minutes.
See which files grow in the server file browser.
Delete old data or grow the PersistentVolumeClaim.
The alert needs a known capacity: a CephFS quota, or kubelet volume statistics,
which most CSI drivers provide. `hostPath` and k3s `local-path` volumes share the
node's disk and report none; there the Game Servers dashboard compares use with the
requested size, and `GameplaneNodePressure` covers the node.

### GameplaneCertificateExpiring

A certificate between Gameplane's own parts has less than 14 days left (critical).
The issuer renews each one long before that, so renewal has failed for weeks. When
the certificate ends, the part it belongs to cannot be reached.
Check the logs of the `gameplane-pki` Pod and
`kubectl -n gameplane-system get configmap gameplane-pki-status -o yaml`, which names the last problem.
Fix that cause; the issuer tries again by itself. With `pki.renewBefore` set below
14 days this alert fires on healthy certificates: silence it.

### GameplaneServerCertificateExpiring

A certificate of one game server has less than 14 days left (critical). `role` names
the part: `agent`, `capture` or `tunnel`. When it ends, the panel cannot reach that
part; the game itself keeps running.
The operator renews these long before that. Check its logs for the server's name, and
the server's conditions and events. With `pki.renewBefore` set below 14 days this alert
fires on healthy certificates: silence it.

### GameplaneCAExpiring

The certificate authority of the install has less than 180 days left. When it ends,
no part of Gameplane trusts another one.
Replace it in good time: [Replace the CA](certificates.md#replace-the-ca) has the steps.

### GameplaneCallersRefused

One part turned away more than 10 connections in 15 minutes because of the caller's
certificate, for 15 minutes in a row. The `reason` label says why:
`no_certificate`, `unknown_authority`, `expired` or `role_not_allowed`.
Check the log of the Pod in the alert: it names the caller and its address.
After an upgrade, upgrade the add-ons too. If the caller is none of your parts,
something in the cluster is trying Gameplane's ports: find that Pod.

### GameplaneOldCertificateAuthority

Parts have used a certificate from before the upgrade to one authority for over 7 days.
Read `kubectl -n gameplane-system get configmap gameplane-pki-legacy -o yaml`: it names them.
Restart those game servers before you upgrade again, because a later release no
longer accepts these certificates.

### GameplaneDatabaseCopiesMissing

Fewer copies of the bundled panel database answer than `api.db.bundled.instances`
asks for, for 15 minutes. This alert and the next two are in the rule
`gameplane-database`, which a standalone panel gets too; the first two need
`serviceMonitors.enabled` and the namespace of Prometheus in
`serviceMonitors.scrapeNamespaceSelector` (or your own scrape policies with
`serviceMonitors.externallyManagedPolicy`): without it the metrics port of the
database stays closed and these two alerts are not installed.
Check `kubectl -n gameplane-system get clusters.postgresql.cnpg.io,pods -l cnpg.io/cluster=gameplane-db`,
the nodes and volumes of the missing copies, and that CloudNativePG runs.
Bring the node back or free its disk; CloudNativePG builds a lost copy again by itself.

### GameplaneDatabaseNoConfirmingCopy

For 5 minutes no copy of the bundled database is known to confirm changes
(critical). The main copy counts the copies that it waits for before it
confirms a change, with the query in the ConfigMap `gameplane-db-monitoring`
(metric `cnpg_gameplane_replication_confirming`). The alert fires when that
count is zero, and also when no main copy reports it: the main copy is down,
a new one is not chosen yet, or its metrics are not read. A copy that follows
the main copy but lags or is not waited for does not count. With three or more
copies the panel cannot save changes while the count is zero; with two it
saves them on one copy only. The alert does not exist with one copy.
It works the same with CloudNativePG 1.30 and 1.31.
Check the same Pods and the CloudNativePG logs, and the network between the nodes.
Restore the copies; if none can come back, [restore the last backup](panel-recovery.md#restore).

### GameplaneDatabaseBackupStale

The last good scheduled run of the backup job of the bundled database is
older than 36 hours, or kube-state-metrics does not know the CronJob
`gameplane-db-backup` at all. The alert reads when the CronJob last ran
well, not the backup files themselves. A run is good when it wrote a backup, read it back to its end and,
with S3 set, sent it there. A run on an install that never had a user is good
too, without a file: nothing exists to back up. A run fails, on purpose, while
the database is empty and the volume or S3 holds earlier backups: the database
was created again and [must be restored](panel-recovery.md#restore).
The alert needs kube-state-metrics; without it nothing fires. It does not
prove that a backup can be restored into your panel: test a restore from time
to time.
Check `kubectl -n gameplane-system get jobs` and the logs of the newest
`gameplane-db-backup` job, the free space on the volume `gameplane-db-backups`
(the log lists it), and the S3 Secret when one is set.
Fix the cause, then [take a backup by hand](panel-recovery.md#what-is-backed-up-and-where).
A backup taken by hand is a good backup, but it is a job of its own and the
CronJob does not count it: the alert stays until the next scheduled run ends
well, at most a day later. Until then the log of your job, which ends with
`backup written`, is the proof. In the other direction, the alert does not
notice a backup file that is damaged or removed after a good run.

### Other alerts

| Alert | Meaning |
|---|---|
| `GameplaneOperatorReconcileErrors` | A controller keeps failing to reconcile |
| `GameplaneOperatorWorkqueueBacklog` | A work queue holds more than 50 items |
| `GameplaneOperatorReconcileStuck` | One reconcile runs for over 5 minutes |
| `GameplaneGameServerFailed` | A server is in the Failed phase |
| `GameplaneBackupFailed` | A Backup is in the Failed phase |
| `GameplaneScrapeTargetMissing` | A running agent or relay is not discovered |
| `GameplaneScrapeUnavailable` | An agent or relay target cannot be scraped |
| `GameplaneRelayUnavailable` | A relay connection or forward is down |
| `GameplaneRelayHealthUnknown` | Relay health cannot be confirmed |
| `GameplaneRelaySaturated` | A relay rejects flows or drops UDP packets |
| `GameplanePerformanceUnknown` | A declared game measurement is missing |
| `GameplanePerformanceDegraded` | A measurement crossed its threshold |
| `GameplaneCPUThrottled` | Game CPU is throttled in over 25% of periods |
| `GameplaneMemoryPressure` | Game memory is over 90% of its limit |
| `GameplaneContainerOOM` | A container restarted after an OOM kill |
| `GameplanePodPending` | A pod is Pending for 10 minutes |
| `GameplaneNodePressure` | A node with Gameplane pods reports pressure |

## Platform metrics

| Metric | Meaning |
|---|---|
| `gameplane_api_http_requests_total{method,route,code}` | API requests; websockets have code 101 |
| `gameplane_api_http_request_duration_seconds{method,route}` | Latency histogram, long streams excluded |
| `gameplane_api_http_requests_in_flight`, `gameplane_api_open_streams` | Current requests and streams |
| `go_sql_*{db_name="gameplane"}` | Database connection pool |
| `gameplane_api_ratelimit_buckets{budget}` | Callers each rate limit currently holds in memory |
| `gameplane_api_ratelimit_bucket_evictions_total{budget}` | Least recently used callers forgotten because a rate limit held its maximum (100,000). Not refused requests: a forgotten caller starts again with a full allowance |
| `gameplane_api_build_info{version}`, `gameplane_operator_build_info{version}` | Running versions |
| `gameplane_gameserver_phase{server_namespace,server,template,phase}` | Current phase of each server |
| `gameplane_restores{phase}`, `gameplane_clusters{phase}` | Restore and cluster counts |
| `gameplane_backup_schedule_{last_run,last_success,next_run}_timestamp_seconds` | Schedule times; absent when unset |
| `gameplane_restore_last_failure_timestamp_seconds{server_namespace,server}` | When a restore of the server last failed |
| `gameplane_backup_schedule_last_run_succeeded` | 1 when the newest backup of the schedule succeeded |
| `gameplane_backup_schedule_suspended` | 1 when the schedule is suspended |
| `gameplane_pki_certificate_not_after_seconds{role,secret}`, `gameplane_pki_ca_not_after_seconds` | When a certificate, or the authority, ends |
| `gameplane_pki_server_certificate_not_after_seconds{server_namespace,server,role}` | When a certificate of a game server ends |
| `gameplane_pki_legacy_dependents{role}` | Parts still on a certificate from before the upgrade |
| `gameplane_tls_refused_callers_total{reason}` | Connections refused because of the caller's certificate |

Schedule metrics carry `server_namespace`, `schedule` and `server`.

## Declaring numeric game measurements

Reuse a module's existing `capabilities.status.metrics[]` entry. This opt-in
example describes an output such as `TPS: 19.5`:

```yaml
capabilities:
  status:
    metrics:
      - id: tps
        displayName: TPS
        command: stats
        regex: 'TPS: (?P<value>[0-9.]+)'
        unit: TPS                 # presentation only
        performance:
          signal: tick_rate
          unit: per_second        # machine-readable input unit
          degradedThreshold: "18"
```

`signal` is one of `tick_rate`, `tick_duration`, or `frame_rate`. Rates require
`per_second`; durations accept `seconds` or `milliseconds`. Values and thresholds
are converted to hertz or seconds. The optional threshold is a finite nonnegative
decimal string, up to nine integer and six fractional digits, for portable CRD
handling. Rates below the threshold or durations above it trigger the degradation
rule after five minutes. No default threshold or game-specific tick rate is
invented. Modules must choose a read-only command and a meaningful threshold.

The source polls immediately and then 30 seconds after each completed cycle.
There are at most 16 declared entries, 16 distinct commands per cycle, 1024 bytes
per command, 4096 bytes per regex and 64 KiB of accepted response text. Identical
commands are executed once and parsed for each reading. Each command waits at
most three seconds and the whole cycle at most ten seconds. The legacy RCON
interface cannot cancel every protocol operation: one outstanding call may
finish later, but it blocks further background calls until it returns, its late
result is discarded, and no queue or growing set of workers is created.
Underlying transports retain their own deadlines and response limits. Source
RCON bounds dialing to five seconds, authentication to ten seconds (including
all preamble packets), and a command exchange to 30 seconds after authentication,
including continuously arriving fragments, and accepts at most 8 MiB of
aggregate response text for large administrative commands. Its 400-ms fragment
idle window never extends the absolute exchange deadline. Exceeding either
bound discards the incomplete response and closes the connection. This transport
cap is separate from the status collector's smaller 64-KiB acceptance limit.

Both protected `/status` routes and Prometheus share the same source. Templates
with valid performance declarations use the interval cache for all their status
readouts; templates without them retain the five-second on-demand cache. Scrapes
never execute RCON or wait on an RCON command. Samples expire 75 seconds after
the command completed. Failed queries, invalid/negative/nonfinite values and
stale samples have no numeric value series. A genuine zero is retained.

The metric families are `gameplane_agent_performance_value`,
`gameplane_agent_performance_available`,
`gameplane_agent_performance_sample_timestamp_seconds`, and optional
`gameplane_agent_performance_degraded_threshold`. Labels are the bounded metric
ID, closed signal and base unit; threshold adds `direction=below|above`.
PodMonitor adds namespace, Pod, server and component identity. Display strings,
commands, responses and errors never become labels. Unsupported declarations
produce no performance series. Failed supported declarations emit availability
zero; value and timestamp remain absent.

## Relays and infrastructure

Tunnel gauges read the same snapshot as readiness: `gameplane_tunnel_ready`,
`gameplane_tunnel_connection_supported`, `gameplane_tunnel_connection_known`, `gameplane_tunnel_connected`,
`gameplane_tunnel_forwards_registered`, `gameplane_tunnel_endpoint_assigned`,
and `gameplane_tunnel_observation_timestamp_seconds`. `connected` and observation
timestamp are absent when their evidence is unknown or stale. Readiness and
registration flags mean *confirmed*, so zero does not invent a disconnected
provider. The rules distinguish an unavailable relay from unknown health.
Pinned Playit cannot confirm live connectivity: its support gauge is zero and
the informational unknown-health alert excludes it. Its known/connected metrics
still represent unknown evidence, without claiming a healthy relay. Supported
providers raise the info alert when their observations become unknown or stale;
an observed tsnet failure is unavailable and raises the warning-level outage
alert. Between Tailscale attempts and while a replacement joins, the supervisor
knows that no forwarding attempt is serving, so that unavailable state remains
known throughout backoff. It carries no provider observation timestamp. Fresh
observations resume when forwarding is established and retain their normal
staleness limit. See [relay-health.md](relay-health.md).
Tailscale, frp and Playit all use the same metrics path. Metrics contain no
credentials, login URLs, proxy names or provider error messages.

`GameplaneRelaySaturated` fires on an increase in a supervisor flow-rejection
or UDP queue-drop counter over five minutes. The dashboard shows both rates
by namespace and Pod. The embedded Tailscale forwarder supplies these counters.
For frp and Playit the support gauge is zero and the counters are absent.
Use provider-side measurements for those paths.

Container CPU throttling and working-set pressure require kubelet/cAdvisor
scrapes. The memory limit comes from cAdvisor, or from kube-state-metrics where
cAdvisor's `container_spec_*` series are dropped, as kube-prometheus-stack does. OOM/restart, Pending Pod and node pressure rules require kube-state-metrics.
Install/configure those collectors (kube-prometheus-stack normally provides
them); the minimal Prometheus example demonstrates Gameplane discovery and
does not deploy them or Grafana. A missing upstream collector leaves those
series absent; it does not mean zero pressure. Agent process RSS is not total
container memory. These rules filter the explicitly managed game namespaces and use `max` to
deduplicate replicated sources. The existing fleet rules likewise collapse
duplicate operator replicas instead of adding their cache-derived counts.

In operator-managed games the RSS series sums the game processes in the shared
PID namespace. cAdvisor reports the game container's working set independently.
Distinguish sustained growth from allocator churn by correlating both with an
engine profiler, such as JVM allocation and GC events from Java Flight Recorder
on a compatible Minecraft JVM. Allocation rate can rise while RSS stays flat.
Native engine heap or frame profiles require that engine's profiling tools.

Among the official modules, only Palworld declares a numeric game measurement.
Minecraft Java, ARK Survival Ascended, Project Zomboid, CS2 and the others have
no numeric tick or frame declarations. Minecraft Java's `seed` readout is
display-only. The
[Palworld module](https://github.com/GameplanePanel/module/pull/60)
declares instantaneous server FPS from the authenticated REST metrics
endpoint. Its [engine fixture](https://github.com/GameplanePanel/module/blob/54e9a11a694c10b0dc2550391782b95bf1a883de/palworld/samples/metrics.json)
records 59 FPS on Steam build 25247047. Its average FPS and frame time are
separate fields. Use a module version that contains the declaration. Missing
or malformed responses leave the numeric series absent. A server tick-rate
setting describes a configured target, while this series describes observed
frames.

The Workloads dashboard shows scrape health, relay readiness/known state,
supported game measurements, container pressure, restarts and Pending Pods.
Missing measurements remain gaps. CI renders and evaluates the shipped alert
rules with promtool, including outage/recovery, supported zero versus unknown,
pressure, throttling, OOM, Pending/node pressure and duplicate operator readings.
