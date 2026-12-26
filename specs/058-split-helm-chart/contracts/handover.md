# Contract: the hand-over step (spec 058)

Runs in the main chart of the split release as a pre-upgrade hook, before Helm compares the old and the new release. It does not run on install. It needs no setting and runs whether or not CRD auto-apply is on.

## What it does to each object on the list, if the object exists and still belongs to the main release

1. Sets `helm.sh/resource-policy: keep`, so the upgrade that follows does not delete it.
2. Sets `meta.helm.sh/release-name` to the add-on's fixed release name and keeps `meta.helm.sh/release-namespace` and `app.kubernetes.io/managed-by: Helm`, so the add-on's install adopts it.
3. Sets `argocd.argoproj.io/sync-options: Prune=false` and removes the old application's tracking mark, so Argo CD neither prunes it nor reports it as shared.
4. Sets `gameplane.local/handed-over-to: <add-on>`.

An object that is absent, or already marked for an add-on, is skipped. The step is safe to run on every upgrade and changes nothing after the first.

## Argo CD

Argo CD renders offline and never as an upgrade, so the step above does not exist there ([R12](../research.md#r12-measured-and-not-measured-yet), item 5). With `argoCD.enabled` the main chart renders a PreSync Job instead, on every sync. For each listed object it sets `argocd.argoproj.io/sync-options: Prune=false` and removes `argocd.argoproj.io/tracking-id`. An absent object is skipped, and so is one whose `app.kubernetes.io/instance` label already names the add-on. The Helm ownership marks do not matter to Argo CD and are left alone.

The Job looks for the diagnostics namespace under its default name, `gameplane-diagnostics`. A panel managed by Argo CD without `argoCD.enabled`, or with another diagnostics namespace, sets the mark by hand; the upgrade guide has the command.

## The list

| Add-on | Objects |
|---|---|
| `gameplane-dns` | ConfigMap `gameplane-dns-identity`; the DNS CA Secret and each certificate Secret of `dns-tls.yaml`; the DNS credential namespaces (named after the control-plane namespace, which the list writes as `$controlPlaneNamespace`); Service `gameplane-dns-zone-dns` |
| `gameplane-sftp` | Secrets `gameplane-sftp-host-key`, `gameplane-sftp-service-token`; Service `gameplane-sftp` |
| `gameplane-audit-syslog-bridge` | Secret `gameplane-audit-syslog-bridge-token` |
| `gameplane-telemetry-receiver` | PersistentVolumeClaim `gameplane-telemetry-receiver-data` |
| `gameplane-node-diagnostics` | The diagnostics namespace and its capture storage |
| `gameplane-mcp-server`, `gameplane-monitoring` | Nothing: they store nothing |

Not on the list, on purpose: Deployments, ServiceAccounts, roles, network rules, in-cluster Services, ServiceMonitors, rules and dashboards. Helm deletes them in the main upgrade and the add-on creates them again. DNSZone and DNSRecordSet objects are not release objects and are not touched; nothing reconciles them while the DNS hub is absent, so published records stay as they are (SC-003).

## Guarantees

- The step never deletes anything.
- If the step fails, the upgrade stops before any change.
- After the main upgrade and before the add-on install, every listed object exists with its data unchanged.
- An add-on installed on a panel that never had the feature finds none of them and creates its own.

## The way back

The upgrade guide gives one command per add-on that returns ownership of its listed objects to the main release, to be run after `helm uninstall <add-on>` and before `helm upgrade` of the main release to the version before the split. `helm rollback` is not used: Helm 3.13 refuses it over existing objects ([R12](../research.md#r12-measured-and-not-measured-yet), item 8).
