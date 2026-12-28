# Upgrading to the split charts

From this release on, seven optional features are [add-on charts](../addons.md) and no longer settings of the main chart. If you use none of them, upgrade as always: nothing here applies to you.

If you use one, upgrade as always too: with Helm or Flux the upgrade [moves it by itself](#the-automatic-move). With Argo CD, or if you turn the automatic move off, the upgrade stops before it changes anything and you [move by hand](#before-you-start).

**What is kept:** the telemetry history, the SFTP host key and service token, the DNS identity, certificates and credentials, the syslog bridge token, node captures, and the addresses of the SFTP and DNS zone Services. The main upgrade hands them over and the add-on takes them over as they are.

**What pauses:** each feature is off from the main upgrade until its add-on runs, usually less than a minute with the automatic move. Game servers and the panel are not affected by the move itself. Published DNS records stay as they are.

## The automatic move

1. Back up the panel, as before any upgrade. See [disaster recovery](../disaster-recovery.md).
2. Upgrade with the values you have. Leave `--timeout` at its default of five minutes or set it higher.

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version <version> --namespace gameplane-system -f values.yaml
   ```

   A job in the cluster installs the add-on of each feature you use, with the settings and data it had. It needs the image `gameplane/addon-installer`, so mirror that one too if you use a private registry.
3. Open **Admin settings, Add-ons**, or run `helm list -n gameplane-system`. Each feature is now a Helm release of its own.
4. Take the old settings out of your values file. They have no effect any more. From now on you change a feature in its own release, for example with `helm upgrade gameplane-sftp`, under [the new names](#your-settings-feature-by-feature).

**The rights it uses:** the job's account is close to cluster admin, because add-ons create namespaces and cluster roles. It exists only while the job runs, at most five minutes, and is deleted also when something fails. If that is not acceptable, set `addonMigration.enabled=false` and move by hand.

**If an add-on cannot be installed,** the upgrade still succeeds, the other features run, and the data of the missing one is kept. The Add-ons page shows the reason. Fix it, then run the same upgrade once more, with the old settings still in your values. Installing that add-on yourself works too.

**Remote clusters** have their own release, and the same upgrade moves their features. Upgrade the cluster of the panel first.

## Before you start

The rest of this page is for a move by hand: with Argo CD, or with `addonMigration.enabled=false`. The upgrade then stops and tells you which settings to remove:

```text
This release of Gameplane ships optional features as separate add-on charts, and these
settings no longer exist in the main chart:

  sftp.enabled=true
    helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp --version <version> -n gameplane-system

Nothing was changed.
```

The move has three steps: remove the old settings, upgrade the main chart, install the add-ons.

1. Back up the panel, as before any upgrade. See [disaster recovery](../disaster-recovery.md).
2. Write down the values you use today: `helm get values gameplane -n gameplane-system -o yaml > old-values.yaml`.
3. Read the row of each feature you use in the next section and write its add-on values file.

Using Argo CD? Read [its section](#argo-cd) first. The order of the steps matters more there.

## Your settings, feature by feature

The settings keep their names. Only the prefix goes away, with the exceptions named below.

### DNS

| Before, in `gameplane` | After, in `gameplane-dns` |
| --- | --- |
| `dns.managers.*`, `dns.hub.*`, `dns.panelSubjects` | The same without `dns.` |
| `dns.clusterID` | `clusterID` |
| `dns.image` | `managerImage` |

Before, in the values of `gameplane`:

```yaml
dns:
  enabled: true
  managers:
    cloudflare: {enabled: true}
```

After, in `dns-values.yaml`:

```yaml
managers:
  cloudflare: {enabled: true}
```

### SFTP

| Before | After, in `gameplane-sftp` |
| --- | --- |
| `sftp.*` | The same without `sftp.` |
| `sftp.image` | `imageRef` |

Before:

```yaml
sftp:
  enabled: true
  publicAddress: sftp.example.com
  serviceType: LoadBalancer
```

After, in `sftp-values.yaml`:

```yaml
publicAddress: sftp.example.com
serviceType: LoadBalancer
```

### MCP server

`mcpServer.*` becomes the same without the prefix, in `gameplane-mcp-server`. With default settings it needs no values file.

### Syslog bridge

| Before | After, in `gameplane-audit-syslog-bridge` |
| --- | --- |
| `api.audit.webhook.syslogBridge.*` | The same without the prefix |
| `api.audit.webhook.authSecretRef` | Stays in the main chart. If you set it, set the add-on's `authSecretRef` to the same Secret |

Before:

```yaml
api:
  audit:
    webhook:
      syslogBridge:
        enabled: true
        syslog: {addr: "syslog.example.com:514"}
```

After, in `syslog-values.yaml`:

```yaml
syslog: {addr: "syslog.example.com:514"}
```

### Telemetry receiver

`api.telemetry.receiver.*` becomes the same without the prefix, in `gameplane-telemetry-receiver`. Keep `persistence.size` and `persistence.storageClassName` as they were: the volume is the same one. `api.telemetry.enabled` stays in the main chart.

### Monitoring

| Before | After, in `gameplane-monitoring` |
| --- | --- |
| `serviceMonitors.*` | `serviceMonitors.*`, on by default |
| `prometheusRules.*` | `rules.*`, on by default |
| `grafanaDashboards.*` | `dashboards.*`, on by default |

The monitors and alerts of DNS, SFTP and the telemetry receiver moved to those add-ons, as `serviceMonitor` and `prometheusRule`. Turn them on there if you want them.

If you used only one or two of the three, turn the others off, for example `--set dashboards.enabled=false`.

### Node diagnostics

`capture.nodeDiagnostics.*` becomes the same without the prefix, in `gameplane-node-diagnostics`. `capture.enabled` stays in the main chart. If you had set `namespace`, set the same one.

## Move by hand with Helm

1. Take the settings above out of your values file. With `--reuse-values`, turn each one off instead, for example `--set sftp.enabled=false`.
2. Upgrade the main chart. A short job marks the kept objects before Helm removes the features.

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version <version> --namespace gameplane-system -f values.yaml
   ```

3. Install each add-on with its values file:

   ```sh
   helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
     --version <version> --namespace gameplane-system -f sftp-values.yaml
   ```

4. Open **Admin settings, Add-ons**. Each add-on shows as installed within two minutes.

Check what matters to you: an SFTP client connects without a host key warning, the telemetry dashboard shows the old history, a DNS zone still lists its records.

## Remote clusters

Each cluster has its own `gameplane` release, and its own add-ons. Move one cluster at a time:

1. The cluster of the panel: main chart, then its add-ons.
2. Each remote cluster: main chart, then its add-ons.

Finish a cluster before you start the next one. A remote SFTP add-on needs the same `apiURL`, `serviceTokenSecret` and `apiCASecret` as before.

## Argo CD

Argo CD does not run Helm upgrades. It compares what the chart renders with what is in the cluster, and with pruning on it **deletes** what is no longer rendered. So the kept objects must be marked before the sync that removes a feature.

- **With `argoCD.enabled: true`** ([the Argo CD profile](../argocd.md)) the main chart does this itself. A PreSync job marks the objects before every sync.
- **Without it, or if you had set another namespace for node diagnostics**, mark them yourself before you sync. A missing object gives a "not found" line, which you can ignore:

  ```sh
  kubectl -n gameplane-system annotate --overwrite \
    pvc/gameplane-telemetry-receiver-data \
    configmap/gameplane-dns-identity secret/gameplane-dns-ca secret/gameplane-dns-hub-tls secret/gameplane-dns-zone-tls \
    service/gameplane-dns-zone-dns service/gameplane-sftp \
    secret/gameplane-sftp-host-key secret/gameplane-sftp-service-token \
    secret/gameplane-audit-syslog-bridge-token \
    argocd.argoproj.io/sync-options=Prune=false argocd.argoproj.io/tracking-id-
  kubectl annotate --overwrite namespace gameplane-diagnostics \
    argocd.argoproj.io/sync-options=Prune=false argocd.argoproj.io/tracking-id-
  ```

  Do the same for each `gameplane-dns-<provider>-tls` Secret, and for the namespaces of the DNS credentials (`kubectl get namespaces | grep credentials-dns`).

Then:

1. Pause automated sync on the Gameplane Application.
2. Change its version and remove the old settings in one commit. Sync, and look at the preview: only workloads, roles and network rules may be listed for deletion.
3. Check that the kept objects are still there: `kubectl -n gameplane-system get pvc,secret,service`.
4. Add one Application per add-on, with `helm.releaseName` set to the chart name and the same destination namespace.
5. Turn automated sync on again.

Argo CD cannot read a generated Secret back, so an add-on would write a new one over it. Name the existing Secrets in the add-on's values: `hostKeySecret` and `serviceTokenSecret` for SFTP, `authSecretRef` for the syslog bridge, with the same Secret in `api.audit.webhook.authSecretRef` of the main chart.

## Flux

Flux runs Helm in the cluster, so the [automatic move](#the-automatic-move) works: change the version of the `gameplane` HelmRelease and wait until it is ready. The add-ons it installed are not in Git yet. Add one HelmRelease per add-on, with `releaseName` set to the chart name, the values under [their new names](#your-settings-feature-by-feature) and `dependsOn` naming `gameplane`. Flux takes the existing release over. Then remove the old settings from the `gameplane` HelmRelease.

To have everything in Git from the start, set `addonMigration.enabled: false`, change the version and remove the old settings in one commit, wait until `gameplane` is ready, and add the HelmReleases then.

## Going back

You can return to the release before the split. First read what else that release changes: a newer database cannot always be opened by an older panel, so restore the backup you made if the older panel refuses to start.

1. Uninstall the add-ons. **`gameplane-node-diagnostics` deletes its captures**, so copy the ones you need first.
2. Give the kept objects back to the main release. Run the commands of the add-ons you had.

   Telemetry receiver:

   ```sh
   kubectl -n gameplane-system annotate --overwrite pvc/gameplane-telemetry-receiver-data \
     meta.helm.sh/release-name=gameplane gameplane.local/handed-over-to- argocd.argoproj.io/sync-options-
   ```

   SFTP:

   ```sh
   kubectl -n gameplane-system annotate --overwrite \
     secret/gameplane-sftp-host-key secret/gameplane-sftp-service-token \
     meta.helm.sh/release-name=gameplane gameplane.local/handed-over-to- argocd.argoproj.io/sync-options-
   ```

   Syslog bridge:

   ```sh
   kubectl -n gameplane-system annotate --overwrite secret/gameplane-audit-syslog-bridge-token \
     meta.helm.sh/release-name=gameplane gameplane.local/handed-over-to- argocd.argoproj.io/sync-options-
   ```

   DNS:

   ```sh
   kubectl -n gameplane-system annotate --overwrite configmap/gameplane-dns-identity \
     meta.helm.sh/release-name=gameplane gameplane.local/handed-over-to- argocd.argoproj.io/sync-options-
   for namespace in $(kubectl get namespaces -o name | grep -- "-dns"); do
     owner=$(kubectl get "$namespace" -o jsonpath='{.metadata.annotations.meta\.helm\.sh/release-name}')
     if [ "$owner" = gameplane-dns ]; then
       kubectl annotate --overwrite "$namespace" \
         meta.helm.sh/release-name=gameplane gameplane.local/handed-over-to- argocd.argoproj.io/sync-options-
     fi
   done
   ```

3. Install the older version with the values you saved. Use `helm upgrade`, not `helm rollback`: older Helm 3 versions refuse a rollback over objects that exist.

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version <older version> --namespace gameplane-system -f old-values.yaml
   ```

The SFTP and DNS zone Services are created again, so a cloud load balancer can give them another address.
