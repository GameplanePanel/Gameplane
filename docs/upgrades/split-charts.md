# Upgrade from 0.7.0 to 0.7.1: the split charts

In 0.7.1, seven optional features leave the main chart and become [add-on charts](../addons.md): DNS, SFTP, the MCP server, the syslog bridge, the telemetry receiver, monitoring and node diagnostics. For most people the upgrade is one command, as always. This page says what it does, what to check and what to do when it does not work.

| Your setup | What to do |
| --- | --- |
| None of the seven features is on | Upgrade as always. Nothing else on this page applies to you |
| Helm | [Upgrade as always](#upgrade-with-helm). Your features move by themselves |
| Flux | [Change the version](#flux). Your features move by themselves, then you add them to Git |
| Argo CD | [Move by hand](#argo-cd), and read the section before you sync |
| Helm, but no job with near-admin rights is allowed | [Move by hand](#move-by-hand-with-helm) |
| Several clusters | The panel's cluster first, then [each remote cluster](#remote-clusters) |
| Docker Compose | Nothing. It does not use the charts |
| A version before 0.7.0 | Upgrade to 0.7.0 first, with [its own guide](per-server-access.md). Come back here when that panel works |

## What happens to your features

**Kept, as the same objects:** the telemetry history, the SFTP host key and service token, the DNS identity, certificates and credentials, the syslog bridge token, node captures, and the addresses of the SFTP and DNS zone Services. SFTP clients see no new host key.

**Off for a moment:** each feature stops when the main chart is upgraded and starts again with its add-on, usually within a minute when it moves by itself. Open SFTP sessions are cut. The panel can take two more minutes to notice an add-on.

**Not touched by the move:** game servers, their files and backups, and DNS records that are already published.

**Different afterwards:** each feature is a Helm release of its own, with its own values and its own upgrade command. **Admin settings, Add-ons** lists them all.

## Before you start

1. See what would move. This changes nothing:

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version 0.7.1 --namespace gameplane-system -f values.yaml --dry-run=server
   ```

   The end of the output names the add-ons. If it names none, no feature moves.
2. Back up the panel's database: [SQLite](../disaster-recovery.md#back-up-the-panel-database) or [the bundled PostgreSQL](../panel-recovery.md#what-is-backed-up-and-where). You need this backup to [go back](#going-back).
3. Save the values you use today. You need them to go back too:

   ```sh
   helm get values gameplane -n gameplane-system -o yaml > old-values.yaml
   ```

4. If your cluster pulls from a private registry, mirror one new image, `addon-installer`, next to the others. If you pin images by digest, add it to `image.digests`.

## Upgrade with Helm

1. Upgrade with the values you have, old settings included. Leave `--timeout` at its default of five minutes or set it higher.

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version 0.7.1 --namespace gameplane-system -f values.yaml
   ```

2. [Check the result](#check-the-result).
3. Take the old settings out of your values file. They have no effect any more. From now on you change a feature in its own release, for example with `helm upgrade gameplane-sftp`, under [its new names](#your-settings-feature-by-feature).

### What the upgrade does

1. A job checks your old settings and that the new image can be pulled. If not, the upgrade stops here and nothing has changed.
2. A second job marks the data, keys and addresses, so that Helm keeps them.
3. The main chart is upgraded, and the features stop.
4. A third job installs the add-on of each feature you had, with its settings and data.

**The rights it uses:** the account of the third job is close to cluster admin, because add-ons create namespaces and cluster roles. It exists only while the job runs, at most five minutes, and is deleted also when something fails. To do without it, set `addonMigration.enabled=false` and [move by hand](#move-by-hand-with-helm).

## Check the result

```sh
helm list -n gameplane-system
kubectl -n gameplane-system get pods
```

Each feature you use is a release with the status `deployed` and the version 0.7.1. **Admin settings, Add-ons** shows the same within two minutes. Then check what matters to you:

| Feature | Check |
| --- | --- |
| SFTP | A client connects to the same address without a host key warning |
| DNS | Your zones still list their records |
| Telemetry receiver | The dashboard shows the old history |
| Syslog bridge | A sign-in to the panel arrives at your collector |
| Monitoring | Prometheus lists the Gameplane targets as up |
| Node diagnostics | The captures you had are still listed |
| MCP server | Your client connects |

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The upgrade stops at `gameplane-addon-migration-check` | The image `addon-installer` cannot be pulled, or a setting cannot be read. Nothing has changed. `kubectl -n gameplane-system describe job gameplane-addon-migration-check` and its Pod say which. Correct it and upgrade again |
| The upgrade stops with "ships optional features as separate add-on charts" | The move is turned off, or the chart is rendered without your cluster. Nothing has changed. [Move by hand](#move-by-hand-with-helm) |
| The upgrade succeeds, but an add-on is missing or `failed` | Its data is kept and the rest runs. The Add-ons page shows the reason. Correct it, then run the same upgrade once more with the old settings still in your values. Installing that add-on yourself works too |
| Helm ends with a timeout | The job may still be at work. Wait five minutes, look at `helm list`, then run the same upgrade once more. It continues with what is left |
| An add-on is `deployed`, but its Pod does not start | The move is done. Look at that Pod as at any other: `kubectl -n gameplane-system describe pod <pod>` |

The job's log says what it did for each add-on. It is kept for an hour:

```sh
kubectl -n gameplane-system logs job/gameplane-addon-migration
```

## Your settings, feature by feature

Use this section to change a feature after the move, or to write the values files for a move by hand. The settings keep their names. Only the prefix goes away, with the exceptions named below.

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

With `addonMigration.enabled=false` the upgrade stops as long as an old setting is on, and names what to remove:

```text
This release of Gameplane ships optional features as separate add-on charts, and these
settings no longer exist in the main chart:

  sftp.enabled=true
    helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp --version 0.7.1 -n gameplane-system

Nothing was changed.
```

1. Do the steps under [Before you start](#before-you-start).
2. Write a values file for each feature you use, from [the section above](#your-settings-feature-by-feature).
3. Take the old settings out of your values file. With `--reuse-values`, turn each one off instead, for example `--set sftp.enabled=false`.
4. Upgrade the main chart. A short job marks the kept objects before Helm removes the features.

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version 0.7.1 --namespace gameplane-system -f values.yaml
   ```

5. Install each add-on with its values file:

   ```sh
   helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
     --version 0.7.1 --namespace gameplane-system -f sftp-values.yaml
   ```

6. [Check the result](#check-the-result).

The features are off from step 4 until step 5, so have the values files ready.

## Remote clusters

Each cluster has its own `gameplane` release and its own add-ons, and each upgrade moves the features of its own cluster. Finish one cluster before you start the next:

1. The cluster of the panel.
2. Each remote cluster.

If you move by hand, a remote SFTP add-on needs the same `apiURL`, `serviceTokenSecret` and `apiCASecret` as before.

## Argo CD

Argo CD does not run Helm upgrades, so nothing moves by itself. It compares what the chart renders with what is in the cluster, and with pruning on it **deletes** what is no longer rendered. So the kept objects must be marked before the sync that removes a feature.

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
3. Check that the kept objects are still there: `kubectl -n gameplane-system get pvc,secret,service`. Then **wait until the Deployments of the removed features are gone** from `kubectl -n gameplane-system get deployments`. Argo CD deletes them in the background, usually within a minute. An add-on installed before that loses its workloads again, although the install reports success. If that happened, repeat the install of that add-on.
4. Add one Application for each add-on you use except DNS, with `helm.releaseName` set to the chart name and the same destination namespace. An add-on cannot read the main install in a render, so give it the facts under [`main.*`](../addons.md#renders-without-a-cluster).
5. If you use DNS (which the main chart never allowed together with `argoCD.enabled: true`), install it with Helm instead, because [Argo CD must not manage it](../argocd.md). Helm 4 takes over what Argo CD had applied, with the two flags at the end:

   ```sh
   helm install gameplane-dns oci://ghcr.io/gameplanepanel/charts/gameplane-dns \
     --version 0.7.1 --namespace gameplane-system -f dns-values.yaml \
     --take-ownership --force-conflicts
   ```

   Without `--take-ownership`, Helm refuses the kept objects. Without `--force-conflicts`, the API server does.
6. Turn automated sync on again.

Argo CD cannot read a generated Secret back, so an add-on would write a new one over it. Name the existing Secrets in the add-on's values: `hostKeySecret` and `serviceTokenSecret` for SFTP, `authSecretRef` for the syslog bridge, with the same Secret in `api.audit.webhook.authSecretRef` of the main chart.

## Flux

Flux runs Helm in the cluster, so your features move by themselves:

1. Do steps 2 to 4 of [Before you start](#before-you-start).
2. Change the version of the `gameplane` HelmRelease to 0.7.1. Leave the old settings in. Wait until it is ready.
3. [Check the result](#check-the-result). The add-ons run, but they are not in Git yet.
4. Add one HelmRelease per add-on, as in [the Flux guide](../flux.md#add-ons): `releaseName` is the chart name, `dependsOn` names `gameplane`, and the values have [their new names](#your-settings-feature-by-feature). Flux takes the existing release over and applies your values.
5. Take the old settings out of the `gameplane` HelmRelease.

Write every setting you had into the add-on's values in step 4. Flux replaces the values the move had filled in with the ones in Git.

To have everything in Git from the start, set `addonMigration.enabled: false`, change the version and remove the old settings in one commit, wait until `gameplane` is ready, and add the HelmReleases then. The features are off in between.

## Going back

You can return to 0.7.0, but **not without the backup you made before the upgrade**. 0.7.1 changes the panel's database, and the panel of 0.7.0 refuses to start on it. What was changed in the panel since the backup is lost. Files of game servers and their backups are not affected.

If only one add-on is the problem, you do not need to go back: uninstall that add-on, and the rest keeps running.

1. Uninstall the add-ons, for example `helm uninstall gameplane-sftp -n gameplane-system`. **`gameplane-node-diagnostics` deletes its captures**, so copy the ones you need first. If you had it, wait until its namespace is gone:

   ```sh
   kubectl wait --for=delete namespace/gameplane-diagnostics --timeout=5m
   ```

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

3. Install 0.7.0 with the values you saved. Use `helm upgrade`, not `helm rollback`: older Helm 3 versions refuse a rollback over objects that exist.

   ```sh
   helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
     --version 0.7.0 --namespace gameplane-system -f old-values.yaml
   ```

4. Restore the panel's database from the backup. Until then the panel does not start.
   - **SQLite:** the restore needs an empty volume, and the current one holds the 0.7.1 database. Follow [Replace a lost SQLite volume](../disaster-recovery.md#replace-a-lost-sqlite-volume) with the 0.7.0 chart and `old-values.yaml`. It creates the empty volume, and leads you through the restore. Keep the old volume until the panel works.
   - **Bundled PostgreSQL:** follow [Restore](../panel-recovery.md#restore).

The SFTP and DNS zone Services are created again, so a cloud load balancer can give them another address. The DNS certificates are new too. They are used only between Gameplane's own parts.
