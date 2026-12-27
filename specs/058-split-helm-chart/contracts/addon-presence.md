# Contract: presence records and the install record (spec 058)

## The presence record

One ConfigMap per installed add-on, in the control-plane namespace, rendered by the add-on chart.

- Name: `gameplane-addon-<name>`, where `<name>` is one of `dns`, `sftp`, `mcp-server`, `audit-syslog-bridge`, `telemetry-receiver`, `monitoring`, `node-diagnostics`.
- Label: `gameplane.local/addon: <name>`.
- Data, all strings:

| Key | In | Meaning |
|---|---|---|
| `version` | all | The add-on chart's version |
| `schema` | all | `1`. A reader ignores a record whose schema it does not know and reports the add-on as "unreadable" |
| `publicAddress`, `port`, `hostKeySecret`, `serviceTokenSecret`, `local` | `sftp` | What the API shows on the SFTP cards, and the Secrets it reads for that: the host key and the local service token. `local` is `true` when the endpoint logs in to this cluster's API with the local service token; `serviceTokenSecret` is empty otherwise. The operator reads `hostKeySecret` to keep that Secret away from game servers |
| `nodePortService` | `sftp` | Only with `serviceType: NodePort` and no fixed `nodePort`: the Service whose node port, picked by Kubernetes, the API shows instead of `port` |
| `webhookURL` | `audit-syslog-bridge` | Where the API posts audit events |
| `ingestURL` | `telemetry-receiver` | Where the API sends reports when no other endpoint is set |
| `namespace`, `storageClass` | `node-diagnostics` | What the operator needs for node captures |

`dns`, `mcp-server` and `monitoring` carry no key of their own: for DNS, being present is the switch.

## Readers

- The API reads all seven; the operator reads `dns`, `sftp` and `node-diagnostics`.
- The API also mounts one key of one Secret as an optional volume: `token` of `gameplane-audit-syslog-bridge-token`, at `/etc/gameplane/addon-secrets/audit-syslog-bridge/`. It is the token the bridge add-on generated, which a record must never hold. `api.audit.webhook.authSecretRef` wins over it.
- The main chart mounts each record into those Pods as an optional ConfigMap volume, at `/etc/gameplane/addons/<name>/` with one file per key. A reader therefore needs no access to Kubernetes and no permission on ConfigMaps. This is what lets a standalone panel see add-ons: its API has no Kubernetes access on purpose (settled by the maintainer on 2026-12-25; the first plan read the records by name through the Kubernetes API and missed that case).
- A reader looks at the mounted files every 30 seconds and applies a change without a restart. The kubelet syncs the volume about once a minute, so a record that appears, changes or disappears takes effect within 2 minutes (FR-008). Measured on Kubernetes 1.34: 92 s to appear, 67 s to change, 77 s to go.
- An empty or missing folder means the add-on is not installed.
- A failed read keeps the last known state and is logged; it never turns a feature off.
- The reader is one piece of code for both parts: `addon.Reader` in the shared Go module `addon/`.
- An admin setting that already overrides a bundled part keeps winning: `api.audit.webhook.url` over the bridge's `webhookURL`, `api.telemetry.endpoint` over the receiver's `ingestURL`, as the main chart does today.
- A remote cluster with the operator and no API: the operator reads the records of that cluster.

## API route

`GET /api/v1/admin/addons`, admin only. Returns the panel's own version (`panelVersion`) and, for each of the seven names: `installed`, `version`, `state` (`ok`, `behind`, `ahead`, `unreadable`), the install command (`installCommand`) for the ones not installed and the upgrade command (`upgradeCommand`, with `--reuse-values`) for the ones that are `behind`. A setting the chart cannot install without stands in the install command as a placeholder in angle brackets, unquoted, so a shell refuses the command until it is filled in. A panel built without a release version (`dev`, `edge`) cannot compare versions and reports a readable record as `ok`. Nothing about add-ons is shown before sign-in (rule 3). With `addonInstaller.enabled` the answer also says what can be installed or upgraded from the panel ([panel-install.md](panel-install.md)).

## The install record

One ConfigMap, `gameplane-install`, in the control-plane namespace, rendered by the main chart.

| Key | Meaning | Add-on value for offline renders |
|---|---|---|
| `version` | Main chart version | `main.version` |
| `gamesNamespaces` | Comma-separated game namespaces | `main.gamesNamespaces` |
| `protectedNamespaces` | Comma-separated: every namespace the operator may keep something in. `gameplane-node-diagnostics` refuses each of them | `main.protectedNamespaces` |
| `networkPolicies` | `true` or `false` | `main.networkPolicies` |
| `apiEnabled`, `operatorEnabled`, `standalone` | The shape of the install | `main.apiEnabled`, `main.operatorEnabled`, `main.standalone` |
| `captureEnabled` | `capture.enabled` of the main install; `gameplane-node-diagnostics` needs it | `main.captureEnabled` |
| `imageRegistry`, `imageTag` | Defaults for add-on images | `image.registry`, `image.tag` |
| `imagePullSecrets` | Comma-separated names of the pull secrets an add-on without its own uses | `image.pullSecrets` |
| `podSecurityVersion` | Pinned admission version | `main.podSecurityVersion` |
| `controlPlaneNamespace` | Namespace of the shared cluster credentials; the DNS Secret namespaces are named after it | `main.controlPlaneNamespace` |
| `apiServerCIDRs`, `kubeletCIDRs`, `privateCIDRs`, `ciliumPolicies` | The main chart's network policy settings, so an add-on's own policies match them | `main.` plus the same name |
| `clusterID` | `gateway.clusterID`, when the main install sets one | `clusterID` in `gameplane-dns` |
| `databaseInstances`, `databaseBackup` | Copies of the bundled panel database of spec 055 (`0` without one) and whether its daily backup is on; read by `gameplane-monitoring` | `main.databaseInstances`, `main.databaseBackup` |

The record holds no secret. It is read by add-on charts at render time and by nothing at run time.
