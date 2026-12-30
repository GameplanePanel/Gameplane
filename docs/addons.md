# Add-ons

Gameplane's optional features are Helm charts of their own. You install each one next to the main chart, with one command, when you want it. The main chart stays small, and an add-on can be installed, upgraded and removed without touching the panel.

Moving from a release where these features were settings of the main chart? With Helm or Flux the upgrade installs the add-ons you need by itself. See the [upgrade guide](upgrades/split-charts.md).

## The seven add-ons

| Add-on | Chart and release name | What it does | Guide |
| --- | --- | --- | --- |
| DNS | `gameplane-dns` | Publishes server addresses as DNS records, through a provider or a hosted zone | [dns.md](dns.md) |
| SFTP | `gameplane-sftp` | Lets people open their server files with an SFTP client | [sftp.md](sftp.md) |
| MCP server | `gameplane-mcp-server` | Lets an AI assistant read the cluster state. It cannot change anything | [mcp README](https://github.com/GameplanePanel/mcp/blob/master/README.md) |
| Syslog bridge | `gameplane-audit-syslog-bridge` | Forwards audit events to a syslog or SIEM collector | [install.md](install.md) |
| Telemetry receiver | `gameplane-telemetry-receiver` | Collects the usage reports of your own panels | [telemetry-provider.md](telemetry-provider.md) |
| Monitoring | `gameplane-monitoring` | Prometheus monitors, alert rules and Grafana dashboards | [monitoring.md](monitoring.md) |
| Node diagnostics | `gameplane-node-diagnostics` | Takes network captures on the node, in a separate privileged namespace | [security.md](security.md) |

## Install one

```sh
helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
  --version <version> --namespace gameplane-system \
  --set publicAddress=sftp.example.com
```

The same three rules hold for every add-on:

- **The release name is the chart name.** Another name is refused.
- **The namespace is the one of the `gameplane` release.** Another namespace is refused.
- **The version is the version of the main chart.** A different minor version is refused, and so is an add-on that is newer than the main chart: upgrade the main chart first.

The add-on reads the rest from the main install: image registry, tag and pull secrets, namespaces, and whether network policies are on. The panel notices the add-on within two minutes, without a restart.

**Admin settings, Add-ons** lists the seven with their version, and has the command to copy for each one that is missing or needs an upgrade.

## Install from the panel

The main admin can also install and upgrade add-ons in **Admin settings, Add-ons**. This is off by default. Turn it on in the main chart:

```sh
helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version <version> --namespace gameplane-system --reuse-values \
  --set addonInstaller.enabled=true
```

It adds one Pod, `gameplane-addon-installer`, which runs Helm. **That Pod's account is close to cluster admin**, because add-ons create namespaces and cluster roles. The panel itself gets none of those rights: it can only ask for one of the seven official add-ons, at the panel's version. Read [the security notes](security.md#installing-add-ons-from-the-panel-optional) before you turn it on.

The panel does not interfere with another Helm command. If one was cut off, the page names the Secret to delete before you try again.

- **Who:** only the main admin. Everyone else who sees the page still gets the command to copy.
- **Settings:** a short form asks what the add-on needs and one or two common settings. For any other setting, use `helm upgrade` afterwards.
- **Upgrades** keep the add-on's settings.
- **The result is a normal Helm release.** `helm list`, `helm upgrade` and `helm uninstall` work on it. Removing an add-on stays a command.
- **Argo CD and Flux:** an add-on they manage is shown as managed there, and the panel does not touch it.
- **Audit log:** every request and its result are recorded with the name of who asked.
- **Remote clusters and standalone panels:** use the command.

If a run fails, the page shows Helm's reason and a button to try again. An add-on whose Pod does not get ready within five minutes counts as failed.

## Settings an add-on needs

Most add-ons install with no setting at all. These do not:

| Add-on | Required | Often set |
| --- | --- | --- |
| `gameplane-dns` | One manager: `managers.cloudflare.enabled`, `ovh`, `hetzner`, `rfc2136` or `zone` | `managers.zone.serviceType`, `clusterID` |
| `gameplane-sftp` | `apiURL` and `serviceTokenSecret` on a remote cluster | `publicAddress`, `serviceType` |
| `gameplane-audit-syslog-bridge` | `syslog.addr` | `syslog.network`, `syslog.tls`, `authSecretRef` |
| `gameplane-telemetry-receiver` | | `persistence.size`, `retentionDays`, `dashboard.tokenSecretRef.name` |
| `gameplane-monitoring` | `serviceMonitors.scrapeNamespaceSelector` when the main chart's network policies are on | `rules.labels`, `dashboards.labels` |
| `gameplane-mcp-server` | | `resources` |
| `gameplane-node-diagnostics` | `capture.enabled=true` in the **main** chart | `storageClass`, `storageQuota` |

`helm show values oci://ghcr.io/gameplanepanel/charts/<chart> --version <version>` prints every setting with its explanation.

## Upgrade

Upgrade the main chart first, then each add-on to the same version:

```sh
helm upgrade gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
  --version <version> --namespace gameplane-system --reuse-values
```

After an upgrade, the main chart's install notes list the add-ons that are still at another version, and so does the Add-ons page.

Run `helm upgrade` on `gameplane-monitoring` also after you change `operator.gameNamespaces` in the main chart. It reads the list only when it is installed or upgraded.

## Remove

```sh
helm uninstall gameplane-sftp --namespace gameplane-system
```

The panel stops offering the feature within two minutes. What an add-on leaves behind, so that a later install continues where it stopped:

| Add-on | Kept | Deleted |
| --- | --- | --- |
| `gameplane-dns` | The cluster's DNS identity and the credential namespaces. Records at your provider are not touched | The Service of the zone manager, and with it its address |
| `gameplane-sftp` | The host key and the service token | The Service, and with it its address |
| `gameplane-audit-syslog-bridge` | The generated token | |
| `gameplane-telemetry-receiver` | The volume with the collected reports | |
| `gameplane-node-diagnostics` | Nothing | **The diagnostics namespace with every capture file in it** |

The other two store nothing.

## Renders without a cluster

`helm template` and Argo CD cannot read the main install, so an add-on asks for the facts it needs under `main.*` and stops with the names of the missing ones. The main chart writes them down in a ConfigMap, under the same names:

```sh
kubectl -n gameplane-system get configmap gameplane-install -o yaml
```

For a default install they are:

```yaml
main:
  version: "0.7.1"                  # the version of the main chart
  gamesNamespaces: gameplane-games  # comma-separated when there are several
  networkPolicies: true
  apiEnabled: true
  operatorEnabled: true
  standalone: false
  # captureEnabled: true            # node diagnostics only, which needs capture.enabled in the main chart
```

Create generated Secrets yourself and name them in the add-on's values: without a cluster, every render would write new ones.

[Flux](flux.md) runs Helm in the cluster and needs none of this. Use one `HelmRelease` per add-on, with `releaseName` set to the chart name.
