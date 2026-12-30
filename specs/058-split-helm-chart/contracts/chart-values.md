# Contract: settings that move (spec 058)

## Old settings

An upgrade on a live cluster moves the feature of each of these that is true to its add-on ([migration.md](migration.md)). Where that is not possible the main chart of the split release fails the render, with one message that lists every one found, the add-on to install and the upgrade guide.

| Old setting in `gameplane` | Add-on | Same settings in the add-on |
|---|---|---|
| `dns.enabled` | `gameplane-dns` | `dns.clusterID` becomes `clusterID`; `dns.image` becomes `managerImage`, because `image` is the block every add-on has; `dns.hub`, `dns.managers`, `dns.panelSubjects` and the placement keys keep their names at the top level. New: `offlineCertificates` (default false), without which a render that cannot read the cluster is refused, as `argoCD.enabled` was |
| `sftp.enabled` | `gameplane-sftp` | Every key under `sftp.` moves to the top level with the same name, except `sftp.image`, a full image reference, which becomes `imageRef`: `image` is the common block |
| `mcpServer.enabled` | `gameplane-mcp-server` | Every key under `mcpServer.` moves to the top level |
| `api.audit.webhook.syslogBridge.enabled` | `gameplane-audit-syslog-bridge` | Every key under `syslogBridge.` moves to the top level. `authSecretRef` is new there: a Secret of your own is named in both charts |
| `api.telemetry.receiver.enabled` | `gameplane-telemetry-receiver` | Every key under `receiver.` moves to the top level |
| `grafanaDashboards.enabled` | `gameplane-monitoring` | `dashboards.enabled` (default true), `dashboards.labels` |
| `prometheusRules.enabled` | `gameplane-monitoring` | `rules.enabled` (default true), `rules.labels` |
| `serviceMonitors.enabled` | `gameplane-monitoring` | `serviceMonitors.enabled` (default true), `labels`, `scrapeNamespaceSelector`, `externallyManagedPolicy` |
| `capture.nodeDiagnostics.enabled` | `gameplane-node-diagnostics` | `namespace`, `storageClass`, `maxCaptures`, `storageQuota` |

The upgrade guide carries this table with one worked example per row: the old values file block and the add-on command with the same values.

The alerts and monitors of SFTP and DNS leave `gameplane-monitoring` for those features' own `serviceMonitor.*` and `prometheusRule.*`. Until each has its chart, the main chart takes them as `<feature>.serviceMonitor` and `<feature>.prometheusRule`; they move to the top level with the rest.

## Settings that stay in the main chart

`api.audit.webhook.url`, `api.telemetry.enabled`, `api.telemetry.endpoint`, `api.telemetry.interval`, `api.telemetry.authSecretRef`, `capture.enabled` and its limits, `files.*`, `gateway.*`, `clusterOps.*`, `nativeRBAC.*`, `networkPolicies.*`, `api.postgresHA.*` (OD-1, OD-2).

## Settings every add-on has

`image.*`, `main.*` (only for offline renders), `serviceMonitor.enabled`, `prometheusRule.enabled`, and the placement keys the feature has today (`nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName`, `resources`).

## A stale old setting that is false

`--reuse-values` keeps `dns.enabled: false` and the like in the stored values of every upgraded panel. The main chart ignores them; they are not an error.
