# Flux CD delivery of a Gameplane installation

Flux installs the chart through the Helm SDK, so it runs the chart's hooks. The default installation therefore works under Flux as it does under `helm upgrade --install`: the `crds.autoApply` hook installs and updates the CRDs, and a second hook applies the ModuleSources. See [Helm CRD caveat](install.md#helm-crd-caveat).

CI does not exercise Flux. The [Argo CD guide](argocd.md) describes the GitOps layout that the upgrade job qualifies.

## Default: the chart's hook owns the CRDs

One `OCIRepository` and one `HelmRelease` are enough. Replace `<version>` with a released chart version.

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: gameplane
  namespace: gameplane-system
spec:
  interval: 1h
  url: oci://ghcr.io/gameplanepanel/charts/gameplane
  layerSelector:
    mediaType: application/vnd.cncf.helm.chart.content.v1.tar+gzip
    operation: copy
  ref:
    tag: <version>
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: gameplane
  namespace: gameplane-system
spec:
  interval: 1h
  chartRef:
    kind: OCIRepository
    name: gameplane
  values: {}
```

Leave `crds.autoApply.enabled` at its default. The hook Job pulls `crds.autoApply.image` on every install and upgrade, so an air-gapped cluster mirrors that image.

`spec.install.crds` and `spec.upgrade.crds` have no effect on this chart from 0.5.0: it carries no `crds/` directory.

## Upgrading a Flux release from 0.4.x or earlier

Up to 0.4.x the chart bundled its CRDs, and a common Flux setup was `crds: CreateReplace` on the HelmRelease together with `crds.autoApply.enabled: false`. From 0.5.0 that combination installs no CRDs: Flux finds none in the chart and the hook is off. The upgrade then succeeds while the cluster keeps the old CRDs, and the new operator runs against schemas that lack its fields.

Before moving such a release to 0.5.0 or later, pick one of these:

- Remove `crds.autoApply.enabled: false` from the values. The hook takes over. The `crds:` policies can stay or go.
- Keep the hook off and add the separate CRD release below.

## A separate CRD release

Use this layout when the cluster must not run the hook's `kubectl` Job, or when you want the CRDs in a release of their own. The CRDs are published as `oci://ghcr.io/gameplanepanel/charts/gameplane-crds`, with the definitions in the chart's `crds/` directory.

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: gameplane-crds
  namespace: gameplane-system
spec:
  interval: 1h
  url: oci://ghcr.io/gameplanepanel/charts/gameplane-crds
  layerSelector:
    mediaType: application/vnd.cncf.helm.chart.content.v1.tar+gzip
    operation: copy
  ref:
    tag: <version>
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: gameplane-crds
  namespace: gameplane-system
spec:
  interval: 1h
  chartRef:
    kind: OCIRepository
    name: gameplane-crds
  install:
    crds: CreateReplace
  upgrade:
    crds: CreateReplace
```

In the workload HelmRelease, wait for the CRD release and turn the hook off:

```yaml
spec:
  dependsOn:
    - name: gameplane-crds
  values:
    crds:
      autoApply:
        enabled: false
```

With the hook off, the ModuleSources render as ordinary release objects, so the CRDs must exist before the workload release installs. `dependsOn` gives that order.

Helm never deletes CRDs that come from a `crds/` directory, so removing the `gameplane-crds` HelmRelease leaves the CRDs and every GameServer in place.

## Upgrades and rollback

Preserve the installed database driver, storage, connection Secret and key,
TLS settings and any bundled PostgreSQL version in the workload HelmRelease.
The empty `values: {}` example above is for a new installation.

For the first upgrade to per-server access, including from v0.6.2 to v0.6.5,
follow the [fenced cutover](upgrades/per-server-access.md). Use two separately
reviewed workload revisions. Suspend automatic reconciliation before changing
versions and prevent automatic rollback across the access boundary.

1. Fence ingress and writers, stop the old API and retain verified backups.
   Reconcile the maintenance revision with `spec.values.api.accessMaintenance`
   set to `true` and `spec.values.api.accessResetCheckpoint` set to `""`.
   If you use the separate CRD release, reconcile that release first and
   wait for the target CRDs to be Established before updating the workload.
   Otherwise the chart's hook applies them before the operator.
2. Confirm the API is at zero, the reset protocol is `pending` and all API
   Pods have exited. Complete the cutover backup, fenced inventory, activation and
   checkpoint checks in the cutover guide. Reconcile the workload again with
   maintenance off and the verified `policy` digest in
   `spec.values.api.accessResetCheckpoint`. Resume normal reconciliation
   only after verifying the panel behind the fence.

Keep the workload and CRD `ref.tag` values at the same target version. On an
already activated panel, apply the target CRDs before starting the new operator.
Never roll back a panel binary across the access boundary. Use the
[fenced recovery procedure](upgrades/per-server-access.md#restore-under-a-fence).

Roll the operator back only together with its CRDs. From 0.5.0 an older operator cannot update scheduled Backups under the newer Backup CRD, and its retention selects Backups by schedule label alone. Read [Scheduled backup retention and provenance](operator-operations.md#scheduled-backup-retention-and-provenance) before such a rollback.

## Modules with important release notes

A Module without `spec.version` waits before a version whose release notes are
marked as important. Read the notes on the **Modules** page, then set
`spec.acceptedVersion` in the file that Flux applies. Confirming in the dashboard
sets the same field on the cluster. If your file has another value, Flux puts
that one back, which never undoes an update that is already installed. See
[Important release notes](template-rollouts.md#important-release-notes).

## Add-ons

Each [add-on](addons.md) is one `OCIRepository` and one `HelmRelease` in the namespace of the `gameplane` release. `releaseName` must be the chart name, and `dependsOn` gives the order:

```yaml
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: gameplane-sftp
  namespace: gameplane-system
spec:
  interval: 1h
  releaseName: gameplane-sftp
  dependsOn:
    - name: gameplane
  chartRef:
    kind: OCIRepository
    name: gameplane-sftp
  values:
    publicAddress: sftp.example.com
```

Moving from a release where the feature was a setting of the main chart: [upgrade guide](upgrades/split-charts.md#flux).

## Protecting game data from pruning

A GameServer owns its data volumes: deleting the GameServer deletes its world. If a Flux `Kustomization` with `prune: true` manages GameServer manifests, removing or renaming a manifest in Git deletes that server. Annotate the GameServers you want to keep through such a change:

```yaml
metadata:
  annotations:
    kustomize.toolkit.fluxcd.io/prune: disabled
```

The same annotation on the release Namespace keeps a pruned Kustomization from deleting the namespace and the claims inside it.

## Verifying the chart signature

The charts are signed with the project's cosign key, [`signing/cosign.pub`](../signing/cosign.pub). To have Flux refuse an unsigned chart, store that key in a Secret under a key ending in `.pub` and reference it from each `OCIRepository`:

```yaml
spec:
  verify:
    provider: cosign
    secretRef:
      name: gameplane-cosign-pub
```

See [Verifying image signatures](install.md#verifying-image-signatures).
