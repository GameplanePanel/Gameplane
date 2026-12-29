# Contract: the charts (spec 058)

Every chart lives in `charts/` of the Gameplane repository, carries the Gameplane version, and is published at `oci://ghcr.io/gameplanepanel/charts/<chart>`.

| Chart and fixed release name | Feature | Old setting | Installs where |
|---|---|---|---|
| `gameplane` | The panel (main chart) | | Control-plane namespace |
| `gameplane-crds` | CRDs only, unchanged | | |
| `gameplane-dns` | DNS hub and record managers | `dns.enabled`, `dns.managers.*` | Each cluster that publishes records |
| `gameplane-sftp` | SFTP endpoint | `sftp.enabled` | Panel cluster, or a remote cluster with `apiURL` |
| `gameplane-mcp-server` | Read-only MCP server | `mcpServer.enabled` | Panel cluster; refused on a standalone panel, as today |
| `gameplane-audit-syslog-bridge` | Audit events to syslog | `api.audit.webhook.syslogBridge.enabled` | Panel cluster |
| `gameplane-telemetry-receiver` | Own telemetry receiver | `api.telemetry.receiver.enabled` | Panel cluster |
| `gameplane-monitoring` | Dashboards, alert rules, scraping | `grafanaDashboards.enabled`, `prometheusRules.enabled`, `serviceMonitors.enabled` | Every cluster with Gameplane parts |
| `gameplane-node-diagnostics` | Node capture worker | `capture.nodeDiagnostics.enabled` | Each cluster that uses it |
| `gameplane-lib` | Shared templates (library chart) | | Never installed or published; vendored into the add-ons |

## Rules every add-on chart follows

1. **One command.** `helm install <chart> oci://ghcr.io/gameplanepanel/charts/<chart> --version <Gameplane version> -n <control-plane namespace>` with the feature's settings. The release name is the chart name.
2. **Fixed name and namespace.** Any other release name, or a namespace other than the one in the install record, stops the render with a message that gives the right command.
3. **Preflight.** The chart reads the install record. It stops when the record is missing, when the main install's minor version differs from its own, when the chart is newer than the main install, or when the feature cannot run on that kind of install. An offline render uses the `main.*` values instead and stops when a required one is missing.
4. **Presence record.** The chart renders `gameplane-addon-<name>` ([addon-presence.md](addon-presence.md)). It is an ordinary release object: it goes with `helm uninstall`.
5. **Same behaviour.** Object names, labels, ports, permissions and defaults of the feature are the ones the main chart renders today, so that hand-over finds them and docs, alerts and dashboards keep matching.
6. **Network rules.** When the install record says network rules are on, the chart renders the rules for its own Pods and the rules that let its traffic into or out of main parts (for example SFTP endpoint to API). When they are off it renders none.
7. **Images.** Default image is `<registry>/<component>:<chart appVersion>`; `image.registry`, a full `image` override and `image.digests` work as in the main chart and default to what the install record says.
8. **Own monitoring.** `serviceMonitor.enabled` and `prometheusRule.enabled` (default off) cover the add-on's own parts. The bridge, the MCP server and node diagnostics serve no metrics, so their charts have neither setting.
9. **Kept on uninstall.** The chart's own templates carry `helm.sh/resource-policy: keep` on these objects: on uninstall Helm reads that annotation from the release, not from the cluster, so the mark the hand-over step sets on the live object is not enough (measured, research R12). What survives turning the feature off today survives `helm uninstall`: SFTP host key and service token, bridge token, DNS namespaces, identity and credentials, and from now on the telemetry receiver's volume.
10. **Size.** Under 196,608 bytes packaged.

## What the main chart gains

- `templates/install-record.yaml`: the install record.
- A hand-over step in the pre-upgrade hook ([handover.md](handover.md)).
- One refusal check in `templates/validate.yaml` ([chart-values.md](chart-values.md)).
- Optional volumes that mount the presence records: all seven in the API, `dns`, `sftp` and `node-diagnostics` in the operator.
- Install notes that list add-ons at another version.
