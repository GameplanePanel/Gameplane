# Install

**Upgrading an existing panel to per-server access?** Follow the
[fenced upgrade procedure](upgrades/per-server-access.md) before starting
the new API. Back up the policy and workload metadata, enter maintenance,
activate the reset and record the checkpoint before reopening the panel.

When rendering the API offline with `helm template`, a client-side dry run
or Argo CD, declare the database state explicitly. Use
`--set-string api.accessResetCheckpoint=fresh` only for an empty database.
For an activated database use the policy digest from `access-reset checkpoint`.
During the cutover use `--set api.accessMaintenance=true` with no checkpoint.
Such a render also stops until `api.db.driver` names the
[database](#database). A live Helm install can inspect the cluster and needs
neither flag for a new installation.

For a central dashboard/API on a host without Kubernetes, use the
[standalone panel guide](standalone-panel.md), including Docker Compose and a
panel-only Helm profile. The instructions below describe the default combined
installation, with an operator and a local game cluster.

For an offline Helm renderer, see the [Argo CD delivery guide](argocd.md). For Flux, see the [Flux CD delivery guide](flux.md).

For an install that other people depend on, follow the
[production install](production.md): it goes from an empty cluster to a checked,
monitored and backed-up panel. For a single machine at home, the
[homelab install](homelab.md) is the short path. For hosting other people's
servers, read
[hardened multi-tenant hosting](hardened-multi-tenant.md) as well. Supported
versions are listed in [version compatibility](compatibility.md).

## Prerequisites

- Kubernetes 1.30+ with ValidatingAdmissionPolicy and PodSecurity admission enabled
- Helm 3.13+
- A default StorageClass (any RWO CSI driver works)
- CloudNativePG 1.30 or newer, which runs the panel's PostgreSQL database.
  Not needed with SQLite or a PostgreSQL server of your own. See
  [Database](#database)
- Optional: an ingress controller and cert-manager for TLS. The chart's
  annotations are written for ingress-nginx, which its project retired in March
  2026. See [ingress controller](production.md#ingress-controller) for a
  maintained one that reads the same annotations

## One-shot install

The chart and its images are published to the GitHub Container Registry (GHCR)
as OCI artifacts — no `helm repo add` needed. Install a tagged release straight
from the registry (replace `<version>` with a release, e.g. `0.7.0`).
CloudNativePG comes first, once per cluster, because it runs the panel's
[database](#database):

```sh
helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version 0.30.0 \
  --namespace cnpg-system --create-namespace --wait

helm upgrade --install gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version <version> \
  --namespace gameplane-system --create-namespace \
  --set ingress.host=gameplane.your-domain.test
```

The chart's `appVersion` pins matching component images under
`ghcr.io/gameplanepanel/gameplane/<name>:<version>`, so no image overrides are
needed for a released version. A default install pulls four of them:
`operator`, `api`, `web`, and `agent` (the last is pulled per-GameServer, on
demand). The remaining twelve — `audit-syslog-bridge`, `telemetry-receiver`,
`sentinel`, `tunnel-frp`, `tunnel-tailscale`, `tunnel-playit`, `mcp-server`,
`capture-sidecar`, `sftp`, `dns-hub`, `dns-manager`, and `addon-installer` — are only pulled when the optional component they
belong to is enabled (and, for `sentinel` and `capture-sidecar`, only for
GameServers that opt in). See each component's values block for its enable
flag.

The chart's default install renders the following objects, and each optional
branch depends on the values shown:

```mermaid
flowchart TD
  release["helm install or upgrade gameplane"] --> opq{"operator.enabled"}
  release --> apiq{"api.enabled"}
  opq -- "true (default)" --> op["Operator Deployment, RBAC and NetworkPolicies"]
  opq -- "true (default)" --> vap["Admission policies"]
  apiq -- "true (default)" --> api["API Deployment, Service and data PVC"]
  apiq -- "web.enabled (default)" --> web["Web dashboard"]
  apiq -- "ingress.enabled" --> ing["Ingress"]
  release -- "not api.standalone and crds.autoApply.enabled" --> hook["CRD apply hook Job: CRDs, then the default ModuleSource"]
  addon["helm install of an add-on chart"] --> parts["DNS, SFTP, monitoring and other optional parts"]
```

### Edge channel (latest edge build)

When an image's inputs change on `master`, CI publishes that component under
the rolling `:edge` tag. To try the edge images with a released chart, run:

```sh
helm upgrade --install gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version <version> --set image.tag=edge \
  --namespace gameplane-system --create-namespace \
  --set ingress.host=gameplane.your-domain.test
```

Only rebuilt components receive a `sha-<short>` tag for that commit. For a
complete set of images from one revision, follow the checkout instructions below.

### Verifying image signatures

Every published image (tagged releases and `:edge`), the Helm chart, and the
official module bundles are signed with the project's cosign key,
[`signing/cosign.pub`](../signing/cosign.pub), and recorded in the public
Sigstore Rekor transparency log:

```sh
cosign verify --key signing/cosign.pub \
  ghcr.io/gameplanepanel/gameplane/operator:<version>
```

Releases v0.2.0-beta.8 through v0.5.0 were signed with the ECDSA key retired in <!-- doc-versions: historical -->
December 2026: verify those with `signing/2026-12-03-cosign-legacy.pub`. Pre-rotation releases
(v0.2.0-beta.7 and earlier) used the retired Ed25519 key and lack transparency log entries — <!-- doc-versions: historical -->
verify those with `signing/2026-07-24-cosign-legacy.pub` and
`--insecure-ignore-tlog=true`. See [`key-rotation.md`](key-rotation.md) for the
trust continuity proof. Module bundles are verified the same way; the chart
carries the key, so bundle verification is just a values flip — see
[`module-authoring.md`](module-authoring.md#signing-official-bundles).

### Install from a source checkout

With `image.tag` empty, the checkout chart uses the rolling `:edge` images
and pulls them on each container start. This fallback matches only current
`master` after its edge images have been published. For a checkout of a
release tag, pass `--set-string image.tag=<release-tag>`. For any other
pinned commit, set `image.tag` to a complete set of images built from that
commit.

To publish images for a pinned commit, build for your workers' Linux
architecture and choose a registry your cluster can pull from. This example
uses the Git commit as the tag and assumes the build host and workers share
an architecture.

```sh
registry=registry.example.com/gameplane  # replace with your registry and repository prefix
tag=checkout-$(git rev-parse HEAD)
make images REGISTRY="$registry" TAG="$tag"
make dev-push REGISTRY="$registry" TAG="$tag"

helm upgrade --install gameplane ./charts/gameplane \
  --namespace gameplane-system --create-namespace \
  --set-string "image.registry=$registry" --set-string "image.tag=$tag"
kubectl -n gameplane-system rollout status deployment/gameplane-operator --timeout=5m
kubectl -n gameplane-system rollout status deployment/gameplane-api --timeout=5m
```

When upgrading between pinned checkouts, pass the new image tag even when using
`--reuse-values`. For a local kind cluster, follow the
[development quickstart](../README.md#quickstart-local-dev) to initialize the
submodules and build and load the checkout images with `make dev-up`.
To use published release images,
install the OCI chart at the matching release version as shown above.

> **Note:** The published images and charts are public. For a private mirror or
> fork, create a `kubernetes.io/dockerconfigjson` pull secret and set
> `image.pullSecrets`.

## First-time setup

On a new installation, seed an initial admin user. Read a password of at least
12 characters from protected storage into `ADMIN_PASSWORD` and pipe it on stdin.

```sh
printf '%s' "$ADMIN_PASSWORD" | kubectl -n gameplane-system exec -i deploy/gameplane-api -- \
  /api bootstrap-admin --username admin --password-stdin
```

For an existing account, verify the identity before using `--force` to rotate
the password, promote the user to `admin` and end their sessions. The upgraded
command refuses pending invitations and databases awaiting activation. For a
cutover, prepare [local recovery on the deployed release](upgrades/per-server-access.md#prepare-the-inventory)
before stopping the old API.

Open `https://<ingress.host>` and log in.

## Database

The panel keeps its users, roles, sessions, settings and audit log in one
database. Choose it before the first install:

| Setting | Where the data lives | Choose it when |
|---|---|---|
| Nothing, or `api.db.driver=postgres` | A PostgreSQL database the chart creates, with 3 copies, run by CloudNativePG | The default. The panel's data survives the loss of a node |
| `api.db.driver=sqlite` | One file on a volume next to the API | You want nothing else to run, or your Kubernetes version has no supported CloudNativePG |
| `api.db.driver=postgres` with `api.db.existingSecret` or `api.db.dsn` | Your own PostgreSQL server | You already run one |

**The choice is for good for now.** Gameplane cannot move a panel from SQLite to
PostgreSQL yet, so an existing SQLite panel stays on SQLite. Docker Compose
installs use SQLite.

**With `api.db.driver` empty, Helm keeps what is there.** It looks for the
SQLite volume and for the bundled database in the release namespace:

| What Helm finds | What happens |
|---|---|
| A SQLite volume | The panel stays on SQLite, and the install notes say so |
| The bundled PostgreSQL database | The panel stays on it |
| Neither | A new PostgreSQL database |
| Both, or a panel on a PostgreSQL server the values no longer name | Helm stops and says what to set |
| Nothing at all, because the render cannot see the cluster (Argo CD, `helm template`) | The render stops until you set `api.db.driver` |

A stop happens before anything changes, and the panel keeps running. The
account that runs Helm must be allowed to read volume claims in the release
namespace.

**Writing the driver down is safer than relying on the lookup.** Put
`api.db.driver: sqlite` or `postgres` in your values file. You need it there
when you restore on a new cluster, and when you go back to an older chart: see
[Going back to an older chart](#going-back-to-an-older-chart). Keep
`postgres` together with its connection: without one it selects the bundled
database.

### Going back to an older chart

Charts before v0.7.2 use SQLite when no driver is set. <!-- doc-versions: historical --> If your panel runs on the
bundled database and your values do not name it, `helm upgrade` to such a chart
starts an empty SQLite panel. Set `api.db.driver=postgres` first. The bundled
database needs v0.6.5 or newer; an older chart needs a server of your own. <!-- doc-versions: historical -->
The PostgreSQL data is still there, so naming the driver again brings the panel back.
`helm rollback` replays the earlier release and does not have this problem.

A panel on SQLite needs nothing: `sqlite` is what an older chart uses anyway.

### Bundled PostgreSQL database

The chart does not install CloudNativePG. Install it first, once per cluster:

```sh
helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version 0.30.0 \
  --namespace cnpg-system --create-namespace --wait
```

That chart version installs CloudNativePG 1.31.0, the version the project
tests with. CloudNativePG 1.30 and newer are supported. The chart never
installs, upgrades or removes CloudNativePG: you keep it up to date. Each
CloudNativePG release supports a range of Kubernetes versions, listed in its
[supported releases](https://cloudnative-pg.io/documentation/current/supported_releases/).
On a Kubernetes version that no supported CloudNativePG release covers, such
as 1.30, use SQLite or your own PostgreSQL server.

Then install Gameplane as in [One-shot install](#one-shot-install). Nothing
else is needed. For one machine, add `--set api.db.bundled.instances=1`.

If CloudNativePG is missing or older than 1.30, the install stops before it
creates anything and tells you so. It never falls back to SQLite on its own.

What you get in the release namespace:

- A CloudNativePG `Cluster` named `gameplane-db` with 3 copies of the
  database, each on its own volume, and on its own node when the cluster has
  3 schedulable nodes. With fewer nodes the copies share nodes and the install
  notes say so.
- A change is confirmed only after a second copy has it (`synchronous`,
  `any 1`, required). When the main copy or its node is lost, another copy
  takes over without losing a confirmed change. With two of three copies gone
  the panel cannot save changes until one is back.
- The API connects over TLS and checks the database's certificate
  (`sslmode=verify-full`) against the CA that CloudNativePG keeps in the
  Secret `gameplane-db-ca`. CloudNativePG renews that CA on its own, and the
  API picks the new one up without a restart.
- A NetworkPolicy `gameplane-db` that lets only the API, the other copies and
  CloudNativePG reach the database, on clusters whose network plugin enforces
  NetworkPolicy.

Settings, all under `api.db.bundled`:

| Value | Default | Meaning |
|---|---|---|
| `instances` | `3` | Copies of the database. `1` for a single-node homelab: no failover, and no second copy confirms a change. `2`: a second copy confirms when it is there. |
| `postgresVersion` | `""` | PostgreSQL major version, `17` or `18`. Empty uses the chart's default for a new database and keeps the version of an existing one. |
| `storage.size` | `4Gi` | Volume size per copy. |
| `storage.storageClassName` | `""` | StorageClass of the volumes; empty uses the cluster default. |
| `resources` | small requests | Requests and limits per copy. |
| `nodeSelector`, `tolerations` | none | Where the copies may run. |
| `operatorNamespace` | `cnpg-system` | Namespace CloudNativePG runs in. Where NetworkPolicy is enforced, only its Pods there may reach the database besides the panel, so set it when CloudNativePG is installed elsewhere. |

`api.postgresHA.enabled` (more than one API replica) works with the bundled
database as it does with your own server.

The bundled database is backed up every day to a volume of its own in the same
cluster, and files older than 7 days are removed. **A lost cluster loses these
backups too**: set `backup.s3.existingSecret` to also send each one to
S3-compatible storage. Taking a backup by hand, the S3 Secret and the restore
procedure are in [panel recovery](panel-recovery.md#bundled-database-backup-and-restore).

| Value under `api.db.bundled.backup` | Default | Meaning |
|---|---|---|
| `enabled` | `true` | `false` removes the backup and restore jobs; back the database up yourself. |
| `schedule` | `17 3 * * *` | When the daily backup runs (cron, cluster time zone). |
| `keepDays` | `7` | Backups older than this are removed, never the newest. |
| `storage.size` | `2Gi` | Size of the backup volume. |
| `storage.storageClassName` | `""` | StorageClass of the backup volume; empty uses the cluster default. |
| `s3.existingSecret` | `""` | Secret of a restic repository that also receives every backup. |

The monitoring add-on (`gameplane-monitoring`) also scrapes the copies and has
three alerts for the database, described in
[monitoring](monitoring.md#gameplanedatabasecopiesmissing).

### Upgrading the bundled database

**A new image of the same PostgreSQL version** comes with a chart upgrade.
CloudNativePG replaces the copies one by one and then switches the main copy
over; with three copies the panel does not save changes for a few seconds. With
one copy the database restarts once.

**A new PostgreSQL major version** comes only when you ask for it. A chart
upgrade keeps the version the database runs, whatever the chart's default for
new databases is. A render that cannot see the cluster (`helm template`,
Argo CD) cannot know that version, so an admission policy refuses a change of
major version that `postgresVersion` did not ask for: set
`api.db.bundled.postgresVersion` to the running version in such a setup. To move:

1. Record the running major version and the release settings. Fence ingress
   and other writers, pause automatic reconciliation and stop all API replicas.
   Keep the current major version and upgrade with `api.accessMaintenance=true`
   and `api.accessResetCheckpoint=""`. Confirm the API Deployment reports zero
   replicas, the access protocol is `pending` and no API Pods remain.
2. Use the [bundled maintenance environment](upgrades/per-server-access.md#bundled-postgresql)
   to [record the access checkpoint](upgrades/per-server-access.md#refresh-the-recovery-checkpoint).
   [Take a manual backup](panel-recovery.md#what-is-backed-up-and-where) and
   verify the checkpoint again. Keep the exact dump name, SHA-256, checkpoint
   and audit head outside the cluster with the backup. For a standalone
   panel, protect the matching management key separately.
3. Keep maintenance on, set `api.db.bundled.postgresVersion` to the new
   version and upgrade. The database is stopped while it moves, about two
   minutes for a small panel. Game servers keep running.
4. Wait for all database instances to become healthy. Rebuild the planner
   statistics, which PostgreSQL does not carry over.

   ```sh
   kubectl -n gameplane-system exec "$(kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db,cnpg.io/instanceRole=primary -o name)" -c postgres -- \
     psql -d gameplane -c "ANALYZE"
   ```

5. Run `access-reset verify-recovery` against the independent checkpoint from
   step 2 before starting the API. On success, upgrade with
   `api.accessMaintenance=false` and set `api.accessResetCheckpoint` to the
   verified policy digest. Keep the chosen PostgreSQL version. Verify sign-in
   and the panel data before reopening traffic or resuming reconciliation.

PostgreSQL cannot go back to a lower major version, and the chart stops an
upgrade that asks for one. If the move fails before the new version runs,
confirm the data is still on the old version, set that version again under
maintenance and repeat the verification. Once the new version has run, going
back requires a replacement database. The old version cannot read a backup
made on the new one.

1. Reinstate the fence from step 1 on the running version. Confirm there are
   zero API replicas. Preserve a separate backup and checkpoint for the newer
   database. Verify the original dump's SHA-256 and confirm you can restore
   it on the old version in isolation. Account for every change since that
   backup, including revocations. Stop if evidence is missing.
2. Prefer a separate recovery environment so you can keep the current
   database intact. If you deliberately replace it in place, verify the
   cluster identity first. [Deleting the database](#removing-the-bundled-database)
   destroys its data volumes. Keep the release, backup volume and panel
   key. Recreate the database on the old major with maintenance still on
   and the checkpoint value empty. Confirm the API remains at zero.
3. Follow the [restore procedure](panel-recovery.md#restore) using the exact
   pre-move dump or snapshot. Keep the Helm maintenance fence throughout,
   skipping manual replica changes. Verify the old checkpoint before
   credential cleanup. Reconcile later changes under the fence and retain
   a new matching backup and checkpoint. Use the verified digest to reopen
   through Helm as in step 5 above. Never use `fresh` for this recovery.

**CloudNativePG itself** is upgraded with its own Helm command, the one from
the install with a newer `--version`. It then restarts the copies of every
database it runs, one by one, the main copy last after a switchover; a single
copy restarts once. Upgrade it one minor version at a time, and before a
Gameplane upgrade whose notes ask for a newer one.

### Removing the bundled database

`helm uninstall` keeps the `Cluster`, its volumes and its Secrets, so that an
uninstall never deletes the panel's data. A later install under the same
release name and namespace uses them again. To delete the database on
purpose, after the uninstall:

```sh
kubectl -n gameplane-system delete clusters.postgresql.cnpg.io gameplane-db
```

CloudNativePG then deletes the copies and their volumes. This cannot be
undone.

## Upgrading native API credentials

The native API now reads dashboard OIDC client secrets, registry keys, notification
credentials, remote kubeconfigs and gateway client credentials from a dedicated
namespace. The release namespace holds the operator identity, the agent signer and
the Secrets referenced by pod volumes or environment variables (including Helm's
OIDC client secret). Backup repositories and tunnel credentials belong to their
game namespace. Standalone panels continue to use their encrypted SQL store.

For an existing native installation:

1. Schedule a panel maintenance window and keep cluster-admin access and a tested
   local panel login available. Freeze credential edits. Before running Helm's
   privileged pre-upgrade hooks, delete the old `<release>-api-uploads`
   RoleBinding and Role from the release namespace if present. This revokes
   the old API's access to release Secrets and upload ConfigMaps during cutover.
   Helm recreates the narrower grants. Check for additional grants with
   `kubectl auth can-i get secret/gameplane-ca -n gameplane-system --as=system:serviceaccount:gameplane-system:gameplane-api`;
   the answer must be `no`, also for `secret/gameplane-agent-ca` on an upgraded install. Substitute your release namespace and signer name.
2. Inventory long-lived tokens with
   `kubectl get secrets -A --field-selector type=kubernetes.io/service-account-token -o custom-columns=NAMESPACE:.metadata.namespace,SECRET:.metadata.name`.
   Replace consumers with projected or TokenRequest credentials, then delete each
   old token Secret in the release, credential, signer, module and managed game
   namespaces. Admission prevents new token Secrets and updates to existing ones.
   If the old API credential was compromised, rotate previously readable
   credentials, including the agent CA and its issued certificates.
3. Inventory the five feature labels in the old API namespace. For a standard
   release, these commands show the names without printing credential values:

   ```sh
   for feature in auth-provider mod-registry notification-sink cluster-kubeconfig agent-gateway-credentials; do
     kubectl -n gameplane-system get secret -l "gameplane.local/$feature=true" -o name
   done
   ```

   Also inventory uploaded bundles with
   `kubectl -n gameplane-system get configmap -l gameplane.local/module-upload=true -o name`.
   If the release already runs an operator, check its current
   `--control-plane-namespace` for cluster kubeconfigs and
   `--module-configmap-namespace` for uploaded bundles and locale maps.
   The latter defaults to `--module-namespace`. On a v0.3 install both
   locations are the release namespace. Check these sources even when enabling
   the API for the first time on an operator-only release.
   If you have objects to move, pre-create a dedicated namespace, set
   `api.credentialsNamespace` to its name, and keep that value on future
   upgrades. Provision each reviewed Secret there with the same name, type,
   data, `immutable` setting, feature labels and `gameplane.local/managed-by`
   label. Review individually any Secret also used by a pod. Keep signing keys,
   unrelated credentials, Helm release history, workloads and privileged
   ServiceAccounts outside this namespace. Copy uploaded ConfigMaps with their original names, labels,
   `data`, `binaryData` and `immutable` setting. Module locale ConfigMaps
   (`<template>-locales`, owned by a GameTemplate) also belong in the new
   namespace. Preserve their owner reference when copying to keep translations
   available during cutover.
   Live Helm upgrades compare credentials, uploaded bundles and locale maps before
   applying the chart. With GitOps or `helm template`, verify copies before sync.
4. For each private HTTP or Git ModuleSource, annotate its credential Secret
   in `operator.moduleNamespace` with the exact configured source URL. Use
   `gameplane.local/http-source-url` for HTTP archives and
   `gameplane.local/git-source-url` for Git repositories. For an authenticated
   Git source, use the final repository URL in both the Secret and ModuleSource.
   See [module source credentials](module-authoring.md#module-source-credentials).
5. Prepare compatible game images with a positive UID and fsGroup, verify PVC
   ownership and use Service-backed exposure. Add both
   `pod-security.kubernetes.io/enforce=restricted` and
   `pod-security.kubernetes.io/enforce-version=v1.34` (or your tested
   `podSecurity.version`) to each externally managed game namespace. With
   `podSecurity.enforceRestricted=auto`, use `baseline` instead of `restricted`,
   or games that set no user cannot start there. Enable
   PodSecurity and ValidatingAdmissionPolicy admission without exemptions for
   these workloads. Set `podSecurity.enforceRestricted` explicitly on
   upgrades that reuse older values: `true` for this strict profile. Keep
   `clusterOps.enabled` false and the add-on chart `gameplane-node-diagnostics`
   out for untrusted workloads.
6. Upgrade the chart and its matching API/operator images together. If this
   also crosses the access boundary, perform this step through the
   [fenced cutover](upgrades/per-server-access.md). Confirm the
   API cannot read the signer or create token Secrets, a privileged or hostPath
   Pod fails admission in each managed game namespace, and an ordinary game
   reports fresh heartbeats. Test dashboard OIDC login, remote-cluster health,
   uploaded bundles, translations and any registry or notification integrations.
   After verification, remove the old copies that have no remaining consumer. For rollback, account
   for credential changes since cutover and the old chart's broader permissions.

## Upgrading the operator Secret boundary

The operator now reads Secrets only in an explicit namespace set: `gamesNamespace`,
`operator.gameNamespaces`, and the configured control-plane, CA, and module
namespaces. The chart creates matching namespace Roles and removes Secret access
from the operator ClusterRole. Normal single-namespace installations need no
value changes. This narrows the operator's authority on upgrade; custom installs
that previously relied on cluster-wide Secret reads must list their namespaces.

To add a managed namespace, create it, add it to `operator.gameNamespaces`, and
run the normal Helm upgrade. Include your existing values file so its other
settings remain in effect. The namespace Roles and changed operator arguments
are applied together, and the Deployment restarts to rebuild its Secret caches.
For example:

```yaml
gamesNamespace: gameplane-games
operator:
  gameNamespaces: [games-eu, games-us]
```

These additional namespaces receive operator workload RBAC. Provision their
Pod Security admission label (`baseline` with `podSecurity.enforceRestricted=auto`,
`restricted` with `true`) and any required API/gateway access before use.
The [tenant network profile](security.md#tenant-network-profile) installs the
chart's baseline NetworkPolicies in every managed namespace. With the compatibility
defaults, the chart installs only the control-plane access rules there
(`allow-api-to-agent`, `allow-api-to-files`, `allow-api-to-archive-workers`, and the
capture and Prometheus rules when those are enabled), so the dashboard, SFTP and backups
reach the servers; provision any default-deny or egress policy for those namespaces
separately. For dashboard and SFTP access to an additional namespace, also list it in
`nativeRBAC.additionalAPIGameNamespaces` (see [Native Kubernetes permissions](native-rbac.md)). Registering a
remote cluster does not add local namespaces or extend Secret authority: remote
health checks use discovery only, while each remote operator has its own scope.

For a manifest-based development install, apply `operator/config/rbac/` including
`role_secrets.yaml`. Duplicate `role_namespace.yaml` into each managed game
namespace, set `--game-namespaces` to the same comma-separated list, and restart
the operator. Duplicate the read-only Role/RoleBinding in `role_secrets.yaml`
into any distinct `--control-plane-namespace`, `--agent-ca-secret-namespace`, or
`--module-namespace`. Keep the RoleBinding subject in the actual operator
ServiceAccount's namespace. Do not add Secrets back to the ClusterRole.

All listed namespaces must exist; empty namespace entries, wildcards and malformed
names fail startup instead of opening an all-namespace informer. Namespace changes
take effect on restart. Before removing a namespace, migrate its managed workloads
and credentials, then remove its configuration and matching Roles. Extra custom
RoleBindings can still widen access and must be removed separately.

## Values reference

Top-level knobs (see `values.yaml` for the full list):

- `image.registry` / `image.tag` — container image pinning
- `operator.enabled` — enable the workload operator and the chart's ModuleSources (default `true`). Set to `false` for a standalone central panel. The CRDs come from the `crds.autoApply` hook (see [Helm CRD caveat](#helm-crd-caveat)).
- `api.enabled` — enable the central API and dashboard (default `true`). Set to `false` on a remote operator/gateway installation.
- `api.standalone` — store management records and encrypted credentials in SQL without a local cluster (default `false`). Requires `operator.enabled=false` and one API replica. The standalone profile omits native CRDs and the CRD apply hook/RBAC without an additional CLI flag. See the [standalone guide](standalone-panel.md).
- `operator.replicas` — leader-elected, safe at 2+
- `operator.gameNamespaces` — additional managed game namespaces beyond `gamesNamespace`; each must already exist. The chart grants namespace-local workload permissions there and adds their Secrets to the operator cache.
- `api.credentialsNamespace` — an existing, dedicated namespace for native API management Secrets. By default Helm creates `<release namespace>-credentials` and retains it on uninstall. Names longer than 63 characters are shortened and include a hash of the release namespace. An existing `operator.controlPlaneNamespace` override selects an external credentials namespace for both components. If both values are set they must match.
- `operator.agentCASecretNamespace` and `operator.moduleNamespace` — namespaces for signing CA and module credential reads. Both default to the release namespace. Provision referenced Secrets before using a custom namespace. On operator-only installs, `operator.controlPlaneNamespace` also defaults to the release namespace.
- `operator.configInitImage` / `operator.resticImage` — the two images the operator
  injects into workloads it creates: the config-init container on game pods
  (`busybox`) and the backup/restore Jobs (`restic/restic`). Both default to the
  upstream pins; retag them to a private registry mirror for air-gapped clusters
  where Docker Hub is unreachable. They map to the operator's
  `--config-init-image` / `--restic-image` flags, mirroring `operator.agentImage`
- `operator.backupJobBackoffLimit` / `operator.backupJobActiveDeadlineSeconds` — retry limit (default `2`, must be >= 0) and wall-clock deadline in seconds (default `86400`, must be > 0) for the restic backup/restore Jobs. They map to the operator's `--backup-job-backoff-limit` / `--backup-job-active-deadline-seconds` flags. Negative or non-integer values fail the render; an unset key (e.g. `helm upgrade --reuse-values` from an older release) or a `0` deadline uses the default, while an explicit `0` backoff is honoured.
- `operator.gameDataStorage.storageClassName` — install-time default storage class
  for game server data volumes (since v0.3.0) (default `""`). Empty string uses the cluster's <!-- doc-versions: historical -->
  default StorageClass. Applies to all GameServers where neither the GameTemplate
  nor GameServer-level override specifies a class. **Precedence**: GameServer
  override > GameTemplate default > install-time default > cluster default.
  **Immutability**: Changing this value affects only new PVCs — existing volumes
  persist unchanged (PVCs are immutable by Kubernetes design). **Error handling**:
  If the named StorageClass doesn't exist, PVC provisioning fails and the
  GameServer enters Pending with a `PVCProvisioningFailed` condition (visible in
  the dashboard); no pod starts until resolved. Example:
  `--set operator.gameDataStorage.storageClassName=fast-nvme`
- `api.db.driver` — `postgres`, `sqlite`, or empty (default). Empty keeps the database an install already has and gives a new one PostgreSQL; a render that cannot see the cluster stops until it is set (see [Database](#database)). With `postgres` and neither `api.db.existingSecret` nor a PostgreSQL `api.db.dsn`, the chart creates the database itself (`api.db.bundled.*`, see [Database](#database)). The API image includes both drivers. Native PostgreSQL deployments can opt into multiple API replicas after the HA-capable image completes its singleton rollout. The two `api (postgres)` CI jobs and the `postgres-availability`, `postgres-pitr` and `postgres-ha` E2E suites exercise this configuration.
- `api.db.dsn` — connection string of your own server. With SQLite it can stay empty: the file is on the PVC `gameplane-api-data`
- `api.db.existingSecret` and `api.db.secretKey` — name of a pre-provisioned Secret in the release namespace and the key holding the complete DSN (default key `dsn`). A Secret reference takes precedence over the literal DSN for both the API and `bootstrap-admin`. A missing Secret or key prevents the API container from starting.
- `api.storage.existingClaim` — pre-existing PVC for the API's SQLite database (default `""`). PostgreSQL standalone deployments create no local database PVC or mount. The chart annotates `gameplane-api-data` with `helm.sh/resource-policy: keep` so switching to an existing claim preserves the previous PVC.
- `api.panelKey.storage.existingClaim` — pre-existing key-only PVC for generated standalone encryption keys; independent of database storage. `api.panelKey.storage.size` and `storageClassName` configure a new key PVC when no existing claim is selected.
- `api.panelKey.existingSecret` — mount an externally provisioned standalone key read-only instead of a key PVC. `api.panelKey.secretKey` selects the Secret entry (default `panel.key`); `api.panelKey.fileName` selects its mounted filename. Back up the database and matching key separately under different access policies. See [key custody](standalone-panel.md#central-panel-on-kubernetes).
- `api.trustedCA.configMapName` — name of a ConfigMap in the release namespace
  whose keys hold PEM CA certificates (default `""` = system roots only). The
  API adds them to its system roots for outbound https, for an OIDC issuer,
  notification sink or S3 audit endpoint whose certificate comes from a private
  CA (an in-cluster Keycloak, ntfy or MinIO). TLS verification is never
  skipped. Create the ConfigMap before `helm upgrade`: the API pod does not
  start while it is missing. The API reads the certificates once at start,
  so restart it after you change them
  (`kubectl rollout restart deploy/gameplane-api -n <namespace>`).
- `api.oidc.enabled` + the following settings — wire OIDC login from Helm (shows
  up as the read-only `helm` provider). Providers can also be added at runtime
  under **Admin Settings → Authentication** — no Helm values or restart needed;
  see [security](security.md#dashboard-managed-providers). Settings:
  - Core connection: `issuer` / `clientID` / `clientSecretRef` / `redirectURL` /
    `displayName` — OIDC provider credentials and endpoints. Per-IdP walkthroughs
    (Keycloak, Authentik, Google) live in [oidc.md](oidc.md). `issuer` must be
    an `https://` URL: an `http://` issuer fails the chart render (see
    [URLs that carry credentials](security.md#urls-that-carry-credentials))
  - `autoRedirect` (default `true`): when one SSO provider is the only way to
    sign in, skip the login page and go straight to it. It also applies to a
    provider added in the dashboard, with `api.oidc.enabled` left `false`. See
    [Skipping the login page](oidc.md#skipping-the-login-page).
  - `roleRules`: ordered list of `{group, role}` rules (default `[]`). The first
    rule whose group the user is in decides the role; `role` is any built-in or
    custom role. Prefer it to the per-role `roleMappings` below; setting both
    fails the chart render. See [SSO group role rules](oidc.md#sso-group-role-rules).
  - Role mapping (new, seeded at install time) (since v0.3.0): <!-- doc-versions: historical -->
    - `groupsClaim` — OIDC claim name containing group memberships (default `""`).
      Typically `"groups"` or `"roles"` depending on your IdP. Empty/omitted =
      read the `"groups"` claim. This only chooses which claim is read; it does
      not turn group-based role mapping on or off (`roleRules` or `roleMappings` do).
      Example: `--set api.oidc.groupsClaim=roles`
    - `roleMappings.admin`, `roleMappings.operator`, `roleMappings.viewer` — arrays
      of IdP group names mapping to each dashboard role (default `[]`). Example:
      `roleMappings.admin: ["gameplane-admins", "ops-team"]` means users in either
      group receive the `admin` role. **These Helm values seed the mappings at
      install/upgrade time.** After install, admins can override any role's groups
      from the dashboard (**Admin Settings → Authentication**) without restarting;
      a dashboard override survives future `helm upgrade`s that change the Helm
      value. Per-role precedence: dashboard override (if present) > Helm seed. No
      admin account or `bootstrap-admin` run needed for OIDC-only installs.
    - `defaultRole` — Seeded from Helm; an admin can also override it from the dashboard. Default role when a
      user's IdP groups don't match any `roleMappings` entry (default `""`).
      Accepted values: `""` (treat as `"viewer"`), `"deny"` (reject login), or the
      name of any role, built-in or custom (checked at sign-in; a missing role
      refuses the login). With no role mappings or rules, `""` refuses new
      users, and a role name is given to every account of the provider. Example: `--set api.oidc.defaultRole=viewer`
  **Backward compatibility**: Group-based mapping is active whenever `roleRules`
  or at least one `roleMappings` list is non-empty, or an admin has set a mapping override
  in the dashboard, whatever `groupsClaim` says. Otherwise, and with a
  dashboard override whose rule list is empty, mapping is off: new OIDC users
  are refused unless `defaultRole` names a role, and existing users keep signing in with the role they have
- `api.invitations.publicURL` / `api.invitations.smtpSecretName`: setup links and
  email for invitations (default empty). See
  [enabling setup links](standalone-panel.md#enabling-setup-links).
- `ingress.host` — dashboard hostname
- `ingress.annotations.nginx\.ingress\.kubernetes\.io/proxy-body-size` —
  defaults to `512m`, matching the dashboard nginx and API mod-upload
  request limit. The complete multipart request, including framing, must
  fit; the agent defaults to 256 MiB per mod file. When upgrading with
  reused values or custom annotations, replace an existing `64m` limit
  with `512m` to permit those uploads. Other ingress controllers need
  their equivalent body-size setting. Dashboard file uploads
  (`/servers/<name>/files/stream`) follow `files.maxUploadSize` instead: the
  dashboard nginx and a separate `gameplane-files-stream` Ingress raise the
  limit for that route only. Backup archive uploads (`/restores:upload`)
  likewise follow `backups.maxUploadSize`, through the dashboard nginx and a
  separate `gameplane-backups-upload` Ingress; both stream the body to the
  API without buffering it. Other ingress controllers need an equivalent
  per-route body-size setting, with request buffering off.
- `ingress.serviceAnnotations` — annotations for the Service behind the Ingress.
  The dashboard serves HTTPS to the Ingress controller; ingress-nginx needs
  nothing here, other controllers may. See
  [networking.md](networking.md#https-between-the-ingress-controller-and-the-dashboard)
- `ingress.shareLinks.disableAccessLog` — default `true`. Share links carry
  their token in the URL path (`/share/<token>`, `/shares/<token>`), so an
  ingress access log would hold working tokens. The chart routes those two
  paths through a second Ingress, `gameplane-share`, annotated
  `nginx.ingress.kubernetes.io/enable-access-log: "false"`. The dashboard's
  own nginx leaves the same requests out of its log, and share pages send no
  `Referer`. Other ingress controllers ignore that annotation: put their
  per-route log switch in `ingress.shareLinks.annotations`, or filter
  `/share` and `/shares` paths out of the controller's access log. If your
  log pipeline collects ingress-nginx's error log at `info` or more, filter
  those paths there too.
- `gamesNamespace` — namespace where GameServers are created (default `gameplane-games`)
- `networkPolicies.enabled` — default-deny in games namespace (recommended on)
  - `networkPolicies.kubeletCIDRs` — CIDRs for kubelet liveness/readiness probes (defaults to RFC1918 + link-local)
  - `networkPolicies.probeIngress.enabled` — operator-managed per-server probe policy admitting kubelet probes to each server's probe ports only (default `true`)
  - `networkPolicies.probePorts` — extra ports to allow on every game pod for kubelet probes; with `probeIngress.enabled: false`, an empty list means any port
  - `networkPolicies.gameIngress` — control ingress to game pods from external sources (players)
    - `gameIngress.enabled` — toggle player-ingress allowance (default `true`)
    - `gameIngress.fromCIDRs` — CIDRs from which player traffic is allowed (default `[0.0.0.0/0]`)
    - `gameIngress.peerSelectors` — gateway Pods in the cluster that forward players, by namespace and Pod label (default none). Needed on [Cilium](networking.md#cilium)
  - `networkPolicies.ciliumPolicies` — add CiliumNetworkPolicies for the Kubernetes API server: `auto` (default, when the cluster has them), `always` or `never`
  - `networkPolicies.apiServerCIDRs` — CIDRs allowed for agent heartbeat to kube-apiserver (defaults to all RFC1918 and link-local addresses plus the `kubernetes` Service endpoints detected at install/upgrade time, on TCP 443/6443; offline renders such as `helm template` or Argo CD cannot detect endpoints, so set this when the API endpoint is public; customize to narrow to specific API endpoint(s))
  - `networkPolicies.gameEgress` — control public-internet egress for game pods (downloads, mod registries)
    - `gameEgress.enabled` — toggle public-egress allowance (default `true`)
    - `gameEgress.ports` — TCP ports for downloads (default 80, 443)
    - `gameEgress.privateCIDRs` — exclude private ranges from public-egress (anti-SSRF)
  - `networkPolicies.backupEgress` — control egress from Backup/Restore restic Job pods to their configured repository
    - `backupEgress.enabled` — toggle backup/restore-egress allowance (default `true`)
    - `backupEgress.ports` — TCP ports for repository connections (default 443, 22); unlike `gameEgress` there is no private-range exclusion, since the destination is an admin-configured repository Secret rather than an attacker-influenced URL, and is often itself private
    - `backupEgress.peerSelectors` — repository Pods in the cluster, by namespace and Pod label (default none). Needed on [Cilium](networking.md#cilium)
- `clusterOps.enabled` — credential-minting cluster operations (Add node, Download kubeconfig) in the dashboard's Cluster page (default off; grants powerful kube-system + CSR-approval RBAC)
  - `clusterOps.externalAddress` — external (node-routable) API server address, e.g. `1.2.3.4:6443` or `https://k8s.example.com:6443`, used in the join command and downloaded kubeconfig instead of the in-cluster ClusterIP; leave empty only when the in-cluster address is itself reachable from outside the cluster
- The strictly read-only MCP (Model Context Protocol) server [optional], with
  which AI assistants read cluster state and propose fixes, is the add-on chart
  `gameplane-mcp-server`, not a setting of this chart; see
  [mcp-server/README.md](https://github.com/GameplanePanel/mcp/blob/master/README.md)
- The SFTP endpoint for game server files is the add-on chart `gameplane-sftp`,
  not a setting of this chart; see [sftp.md](sftp.md#turn-it-on)
- DNS record managers (spec 046) are the add-on chart `gameplane-dns`, not a
  setting of this chart; see [dns.md](dns.md#turn-it-on). On a remote
  operator-only install (`api.enabled=false`), set its `panelSubjects` to the
  subjects of the central panel's kubeconfig for this cluster. They get what the
  API needs to manage zones here; empty grants nothing.
- `updates.channel` — informational release-channel label (e.g., `stable`, `edge`) shown read-only in the dashboard's Admin Settings → Updates section; purely informational (Gameplane upgrades via Helm, not auto-update)
- `image.digests` — optional map of image name to `sha256:` digest. A listed image is pulled by digest instead of by tag. Each GitHub release carries a ready-made `image-digests.yaml`; pass it with `-f`. See [Released images](security.md#released-images-digests-sbom-and-provenance) and the [hardened hosting profile](security.md#hardened-hosting-profile).
- `podSecurity.enforceRestricted` — `auto` (default), `true` or `false`. `auto` runs every game that sets a user under the Restricted profile (it then also needs a positive `fsGroup`), runs a game that sets none as its image's default user (often root in the container), and enforces the `baseline` level on the game namespace. `true` refuses the games that set no user and enforces `restricted`: templates then require positive `security.runAsUser` and `security.fsGroup`; verify image compatibility and migrate existing file ownership before upgrading. Changing from `false` to `auto` or `true` rolls existing Pods once. An upgrade with `--reuse-values` keeps the value of the old release, which was `true` by default before `auto` existed. See [pod security](security.md#pod-security).
  - `podSecurity.version` — pinned PSA minor, default `v1.34`; administrator override for a tested cluster version.
  - `operator.agentTokenExpirationSeconds` — projected agent-only token lifetime, 600–3600 seconds (default 3600); rotation is handled by client-go.
  - Captures on Restricted games need the add-on chart `gameplane-node-diagnostics` and `capture.enabled=true` here. The add-on creates a separate privileged namespace and bounded diagnostic storage. An administrator must additionally opt each server in through `:capture-node-enable`. Linux/containerd only; no capture-related game restart. Read the [host-privilege and cleanup requirements](security.md#network-capture-security-exception) before deployment.
- `defaultModuleSource.*` — the official game catalog shipped with the chart (enabled by default)
  - `defaultModuleSource.enabled` — whether to create the default `ModuleSource` (default `true`; disable when managing sources via GitOps)
  - `defaultModuleSource.name` — name of the `ModuleSource` resource (default `default`)
  - `defaultModuleSource.refreshInterval` — how often the catalog is re-indexed (default `1h`)
  - `defaultModuleSource.type` — source type: `oci` (default, pulls pre-built bundles from a registry) or `git` (index the public `GameplanePanel/module` repo)
  - `defaultModuleSource.git.*` — git configuration (when `type: git`)
    - `git.url` — repository URL (default `https://github.com/GameplanePanel/module.git`)
    - `git.ref` — git branch/tag (defaults to a pinned module-repo release tag, see `defaultModuleSource.git.ref` in `values.yaml`; set `master` to track the bleeding edge, but then a module bump on `master` can stop serving the version installed Modules pin, which leaves them `Failed`/`VersionUnavailable`)
    - `git.subPath` — module subdirectory within the repository (default `""`, empty means root)
  - `defaultModuleSource.oci.*` — OCI registry configuration (when `type: oci`)
    - `oci.url` — OCI registry URL (e.g., `ghcr.io/gameplanepanel/gameplane-modules`)
    - `oci.insecure` — use plain HTTP (no TLS) for local registries such as kind/k3d; TLS verification is never skipped
    - `oci.modules` — which modules to pull from the registry
    - `oci.pullSecretName` — optional kubernetes.io/dockerconfigjson Secret for private registries
    - `oci.verify.enabled` — cosign signature verification for official bundles (default on; set `false` only for a registry that holds unsigned bundles, such as a mirror copied without its signatures)
    - `oci.verify.cosignPublicKey` — cosign public key for verification (official key shipped in values.yaml)
- `uploadModuleSource.enabled` — the `uploads` source backing dashboard bundle uploads (default on)
  - `uploadModuleSource.name` — name of the upload `ModuleSource` (default `uploads`)
  - `uploadModuleSource.refreshInterval` — re-index interval for uploaded modules (default `1h`)
- `operator.localModules.{enabled,hostPath,existingClaim,mountPath}` — mount a
  directory of module bundles into the operator for `local`-type sources
- Prometheus and Grafana integration is the add-on chart `gameplane-monitoring`
  (see [Observability](#observability))
- `operator.sentinelImage` — the optional sentinel [optional] component for wake-on-connect (default
  `ghcr.io/gameplanepanel/gameplane/sentinel:<version>`). The sentinel holds
  advertised ports while a GameServer is asleep and wakes it on a genuine
  connection attempt; opt-in per server via `spec.idle.wakeOnConnect` (default
  false). Runs as a small 1-replica Deployment per armed server; costs one pod
  per sleeping server, so disabled by default. See `docs/roadmap.md` for design
  details, caveats (Hostport asymmetry), and why only Minecraft and Terraria get
  real handshake parsing (other games use a generic packets-in-window heuristic).
- `operator.addressManager` — which load-balancer address manager runs in this
  cluster, so the operator knows how to express a GameServer's
  `spec.networking.addressPool` / `spec.networking.address` preference. One of:
  - `metallb` — Service annotations `metallb.io/address-pool` and
    `metallb.io/loadBalancerIPs`. The operator looks up a requested
    `IPAddressPool` in the namespace `operator.metalLBNamespace` (default
    `metallb-system`). Set it when MetalLB runs in another namespace, or an
    existing pool is reported as `PoolNotFound`.
  - `cilium` — Service label `gameplane.local/lb-pool` plus annotation
    `lbipam.cilium.io/ips`. The label is a Gameplane convention, not something
    Cilium recognises on its own: mirror it in your
    `CiliumLoadBalancerIPPool`'s `spec.serviceSelector` or the pool preference
    selects nothing.
  - `none` (default) — no Service is mutated. A pool/address preference is
    reported on the GameServer's `AddressAssignment` condition as unhonored
    rather than silently falling back to the cluster's default pool.

  Any other value fails the operator at startup. The operator never writes the
  deprecated `service.spec.loadBalancerIP`.
- `operator.portPools` — port pools: ranges of ports on one shared public
  endpoint, each with the templates whose servers draw from it
  (`[{name: edge, ports: "2456-2499", templates: [valheim, factorio]}]`).
  Each server gets a contiguous block, kept for its life. Use it when servers
  are reached through a relay or an edge that forwards ports, as games whose
  clients send no hostname must be. See [Networking](networking.md#port-pools).
- `operator.templateHostnames` — default player hostnames keyed by GameTemplate
  name for NodePort and LoadBalancer servers. Each server can override its
  template default in Networking settings. See [Default player hostname per game template](networking.md#default-player-hostname-per-game-template).
- `capture.enabled` enables packet capture at the cluster level (default
  `false`). Each server starts with capture off. Authorize the recorder's
  metadata view and the operation separately. Node diagnostics also require
  explicit opt-in. See [capture permissions](network-capture.md#permissions).
  - `capture.defaultRetentionSeconds` — how long a completed capture is kept before
    automatic deletion (default `86400` = 24 hours).
  - `capture.maxRetentionSeconds` — cluster-wide maximum retention, clamping per-server
    overrides (default `604800` = 7 days). Reflects a GDPR Art. 5(1)(e) storage-limitation
    engineering default, not a legal requirement.
  - `capture.defaultMaxDurationSeconds` — default maximum runtime per capture in seconds
    (default `300` = 5 minutes); captures stop automatically when the duration is reached.
  - `capture.defaultMaxSizeBytes` — default maximum file size per capture in bytes
    (default `943718400` = 900 MiB, kept under the 1 GiB `emptyDir` limit backing
    the capture volume); captures stop automatically when the size limit is reached.
  - `capture.image` — sidecar container image (defaults to `{image.registry}/capture-sidecar:{image.tag}`).

  With Restricted game pods (the default), captures also need the
  [add-on](addons.md) `gameplane-node-diagnostics` and a per-server opt-in. See
  [Network capture](network-capture.md).

## Observability

The operator, API, and in-pod agent sidecars expose Prometheus metrics on
`/metrics` (operator `:8080`, API and agent `:9090`), each on a listener of its
own, never on the public port of the API or the control port of the agent.
These listeners speak HTTPS and answer only to the monitoring certificate of
the install. That certificate opens nothing else: a Prometheus scraper never
gets one that unlocks console, files or RCON. The add-on chart
`gameplane-monitoring` wires these into a Prometheus-Operator stack (e.g.
kube-prometheus-stack); [monitoring.md](monitoring.md#complete-setup)
has the install command. Its three parts are on by default:

- `serviceMonitors.enabled` — `ServiceMonitor`s so Prometheus scrapes the
  operator and API, plus a `PodMonitor`
  that scrapes per-GameServer agent metrics from game pods in
  `gamesNamespace` on their containerPort `metrics-tls` (`9090`). The control
  port `8090` is never scraped. The monitors present the
  [monitoring certificate](monitoring.md#encrypted-scrapes), which the add-on
  asks for.
- `serviceMonitors.scrapeNamespaceSelector` — set this to your Prometheus's
  namespace (e.g. `{matchLabels: {kubernetes.io/metadata.name: monitoring}}`)
  whenever `networkPolicies.enabled` of the main chart is `true`; the add-on
  refuses to install without it, because the games-namespace default-deny
  policy admits agent metrics port `9090` from no namespace by default.
- `rules.enabled` — `PrometheusRule` objects with the alerts below.
- `dashboards.enabled` — the Grafana dashboards as `ConfigMap`s the Grafana
  sidecar auto-imports (relabel via `dashboards.labels` if your sidecar
  watches a different label).

All three have `labels:` you can set so a Prometheus/Grafana selector picks the
objects up. The telemetry receiver, DNS and SFTP add-ons have `serviceMonitor` settings
of their own.

### Metrics

**Operator fleet gauges** (computed at scrape time from the operator's cache):

| Metric | Labels | Meaning |
|---|---|---|
| `gameplane_gameservers` | `phase` | GameServers per lifecycle phase (Pending/Starting/Running/Stopping/Stopped/Suspended/Failed) |
| `gameplane_backups` | `phase` | Backups per phase (Pending/Running/Succeeded/Failed) |

Every phase is always present (0 when empty). With 2+ operator replicas each
replica reports the same cache-derived counts, so aggregate with
`max by (phase) (...)` (the bundled dashboard and alerts already do).
Per-server, restore, schedule, cluster and API request metrics are listed in
[Platform metrics](monitoring.md#platform-metrics).

**Agent per-server metrics** (scraped over mTLS from the port `metrics-tls`, 9090, in each game pod when
the monitoring add-on is installed):

| Metric | Labels | Meaning |
|---|---|---|
| `gameplane_agent_cpu_millicores` | `server`, `namespace`, `template`, `game` | Game process CPU usage (millicores, read from `/proc`). Emitted only when readable. |
| `gameplane_agent_cpu_limit_millicores` | `server`, `namespace`, `template`, `game` | CPU limit for the game container (millicores). Emitted only when readable. |
| `gameplane_agent_memory_bytes` | `server`, `namespace`, `template`, `game` | Game process memory usage (bytes, read from `/proc`). Emitted only when readable. |
| `gameplane_agent_memory_limit_bytes` | `server`, `namespace`, `template`, `game` | Memory limit for the game container (bytes). Emitted only when readable. |
| `gameplane_agent_disk_used_bytes` | `server`, `namespace`, `template`, `game` | Disk used in the server's data directory (bytes). Emitted only when readable. |
| `gameplane_agent_disk_total_bytes` | `server`, `namespace`, `template`, `game` | Total disk capacity of the server's data directory (bytes). Emitted only when readable. |
| `gameplane_agent_players_online` | `server`, `namespace`, `template`, `game` | Number of players currently online. Emitted only when the game RCON succeeded. |
| `gameplane_agent_players_max` | `server`, `namespace`, `template`, `game` | Maximum player capacity: -1 for unlimited, positive value for a known limit. Emitted only when the capacity is known; absent when unknown or RCON fails. |

**Example PromQL queries for right-sizing servers:**

```
# Peak CPU over the past week per server
max_over_time(gameplane_agent_cpu_millicores[7d])

# Average memory utilization (as a percentage of limit) over 7 days
avg_over_time(gameplane_agent_memory_bytes[7d]) / gameplane_agent_memory_limit_bytes * 100

# 95th percentile disk usage per template
quantile_over_time(0.95, gameplane_agent_disk_used_bytes[7d])
```

### Alerts

With the operator enabled, the monitoring add-on has the alerts below (group `gameplane.operator` unless noted) and a `gameplane.workloads` group of 12 workload alerts (for example `GameplaneCPUThrottled`, `GameplaneRelayUnavailable` and `GameplaneScrapeTargetMissing`). The platform alerts (API down, API errors, stale backup schedules, failed restores, full disks and more) and what to do about each are in [monitoring.md](monitoring.md#alerts):

- `GameplaneOperatorReconcileErrors` — a controller failing reconciles for 10m.
- `GameplaneOperatorWorkqueueBacklog` — a workqueue over 50 items for 15m.
- `GameplaneOperatorReconcileStuck` — a single reconcile running over 5m.
- `GameplaneGameServerFailed` *(group `gameplane.fleet`)* — any GameServer in
  the Failed phase for 10m.
- `GameplaneBackupFailed` *(group `gameplane.fleet`)* — any Backup in the Failed
  phase for 15m (a failed backup is a data-loss risk until superseded or pruned).

### Notifications

Prometheus alerts cover operators watching a dashboard; for pushing events to
where a game-server admin actually lives — Discord, Slack, email, or any
webhook receiver — configure notification sinks under **Admin Settings →
Notifications**. No Helm values are involved: sinks are runtime config, with
credentials in labelled Secrets. Event types, Secret shapes, and the
test-send endpoint are documented in [notifications.md](notifications.md);
delivery health is visible at `/metrics` as
`gameplane_notify_deliveries_total`.

### Audit log

Open **Audit log** in the dashboard. With `audit:read`, you can inspect the panel
trail at `GET /admin/audit`, verify its chain and download CSV or JSON at
`GET /admin/audit/export`. The [CSV download](security.md#audit-log-integrity) marks
possible spreadsheet formulas with `[text] `. For the original field
values, request `GET /admin/audit/export?format=json`.

To review one workload, assign `audit:scope:read` in **Cluster → Roles & permissions**.
Choose the cluster or namespace under **Audit scope**. The event list and total
come from `GET /scope-audit`. For example,
`GET /scope-audit?cluster=eu&namespace=staging` shows only events attributed to
that registration and the current Staging namespace. For the whole cluster, use
`namespace=*` with a cluster-wide grant.

A scoped reviewer can see the operation, affected resource, method, result and time.
The view leaves out actors, IP addresses and raw request paths. Use **Older** and
**Newer** to turn pages or **Refresh** to return to the newest events. A reviewer
with both grants can switch to **Entire panel**. If access changes, select an
available scope to resume the review.

- `api.audit.retentionDays` — `0` keeps all events. A positive value enables a daily
  sweep in event ID order. It stops at the first timestamp at or after the cutoff
  or one it cannot parse. Older events with later IDs can therefore stay longer.
  See [audit log integrity](security.md#audit-log-integrity) before investigating a stalled sweep.
- `api.audit.retentionKeepUndelivered` — set `true` so retention never deletes
  an event the audit webhook or the S3 sink has not delivered yet, however old.
  A long outage then grows the audit table instead of losing events; they are
  counted as `retained`. An event the webhook skipped after a `400` or `413`
  answer counts as handled by the webhook. Off by default; no effect without a
  webhook or S3 sink.
- `api.audit.stdout` — also emit each event as a structured JSON log line, for a
  cluster log aggregator (Loki/ELK/CloudWatch) scraping the pod's stdout.
- `api.audit.webhook.url` — POST each event as JSON to an HTTPS receiver (a log
  aggregator's push endpoint, a SIEM, or your own collector). The URL must be
  `https://`: an `http://` URL fails the chart render (for a private CA, set
  `api.trustedCA.configMapName`). Events are
  delivered in order from the audit table and retried until the receiver
  accepts them, so an outage or an API restart delays events instead of
  losing them. An event answered with `400` or `413` is skipped and counted as
  `rejected` only once the receiver accepts a later event; while it refuses
  everything, events wait and are retried. A `301`, `302` or `303` redirect also
  counts as a failed try, so fix the webhook URL. An event can arrive twice after
  a restart: each carries its row `id` and `hash` (also sent as the `Idempotency-Key` header) so the
  receiver can drop repeats. Watch
  `gameplane_audit_webhook_events_total{result="sent|failed|rejected|dropped|retained"}` on
  `/metrics`: a growing `failed` count means the receiver is refusing or
  unreachable and events are waiting, `rejected` counts single events skipped
  after a `400` or `413` answer while others were accepted (a receiver that
  refuses everything shows as growing `failed` instead), `dropped` counts events that
  `api.audit.retentionDays` removed before the receiver took them, and
  `retained` counts events a retention sweep kept for the receiver because
  `api.audit.retentionKeepUndelivered` is on.
- `api.audit.webhook.authSecretRef` — optional `Authorization` header for the
  webhook, sourced from a Secret (never a flag — see [security](security.md)).
- To forward audit events to a **syslog** collector, install the add-on chart
  `gameplane-audit-syslog-bridge`
  ([audit-syslog-bridge [optional]](https://github.com/GameplanePanel/audit-syslog-bridge/blob/master/README.md)).
  The API sends events to it, without a restart, for as long as it is installed
  and `api.audit.webhook.url` is empty. Set `syslog.addr` to your collector
  `host:port` (required), and optionally `syslog.network` (`tcp`/`udp`),
  `syslog.tls` (`true` or `false`), `facility`, and `severity`. Events recorded
  while the bridge is uninstalled wait in the database, within the audit
  retention, and are sent once it is back.
  The API and the bridge always share a token: the chart generates one in the
  Secret `gameplane-audit-syslog-bridge-token` (kept on uninstall). To use your
  own Secret, name it both in the add-on's `authSecretRef` and in
  `api.audit.webhook.authSecretRef` here.

  ```sh
  helm install gameplane-audit-syslog-bridge \
    oci://ghcr.io/gameplanepanel/charts/gameplane-audit-syslog-bridge \
    --version <Gameplane version> --namespace gameplane-system \
    --set syslog.addr=syslog.example:514
  ```

- `api.audit.s3.*` — native S3-compatible sink for batching audit events as
  NDJSON objects. Events are read in order from the audit table and uploaded
  when ANY of three thresholds are hit: 100 events, 1 MiB, or 5 seconds. They
  wait in the table until S3 accepted them, so an API restart, an S3 outage,
  wrong credentials or a missing bucket delay events instead of losing them. A
  failed upload (S3 `PutObject`) is retried with a pause that grows from 1 to 30
  seconds, and later events wait behind it. Turning the sink on for the first time does not
  upload the history already stored: delivery starts with the first event
  recorded after it was enabled. A sink that was on before and is turned on
  again continues where it stopped, so it also uploads the events recorded
  while it was off that are still stored. With several API replicas only one uploads at a time. On
  shutdown the API makes one last upload attempt of about 2 seconds, and what is
  left goes out after the next start. Two kinds of event can still miss S3: an event
  whose database write failed, which is sent from memory with 3 tries, and an
  event that `api.audit.retentionDays` removes before S3 took it while
  `api.audit.retentionKeepUndelivered` is off.

  Objects are named
  `<prefix>/<YYYY>/<MM>/<DD>/<HHMMSS>-<firstID>-<lastID>-<count>.ndjson`, with the date
  and time (UTC) of the first event in the object, the audit row ids of its
  first and last event, and the number of events in it.
  Delivery is at-least-once: uploading the same batch again overwrites the same
  object, but after a crash the same events can appear in two objects. Each line
  carries the row `id` and `hash` so a consumer can drop repeats.

  Watch `gameplane_audit_s3_events_total` on `/metrics` for delivery health: a
  growing `failed` count means uploads are failing and stored events are
  waiting, `dropped` counts lost events: those that `api.audit.retentionDays`
  removed before S3 took them, and those without a database row that S3
  refused, and `retained` counts events a retention sweep kept because
  `api.audit.retentionKeepUndelivered` is on. Works with AWS S3, MinIO,
  Backblaze, Wasabi, or any S3-compatible endpoint.
  - `api.audit.s3.endpoint` — S3 endpoint `host:port` (e.g.,
    `minio:9000` for a local MinIO, `s3.amazonaws.com` for AWS). The API
    always connects over https with verified TLS; for a private CA, set
    `api.trustedCA.configMapName`.
  - `api.audit.s3.bucket` — bucket name (required when endpoint is set).
  - `api.audit.s3.prefix` — optional object key prefix (e.g.,
    `gameplane-audit`; empty = root).
  - `api.audit.s3.region` — S3 region (e.g., `us-east-1`; empty defaults to
    `us-east-1`).
  - `api.audit.s3.insecure` — removed. Plain HTTP to the S3 endpoint is
    refused, and setting it to `true` fails the chart render (see
    [URLs that carry credentials](security.md#urls-that-carry-credentials)).
  - `api.audit.s3.credentialsSecretRef` — reference to a Secret holding S3
    credentials (see [security](security.md)); leave `name` empty to disable S3.

  **MinIO homelab example**:

  ```sh
  # Create a Secret with MinIO credentials (user must have read/write on the bucket).
  kubectl create secret generic gameplane-s3-creds \
    -n gameplane-system \
    --from-literal=access-key=minioadmin \
    --from-literal=secret-key=minioadmin

  # MinIO must serve TLS. If its certificate comes from your own CA, put the
  # CA certificate in a ConfigMap and let the API trust it.
  kubectl create configmap gameplane-trusted-ca -n gameplane-system \
    --from-file=ca.crt=./my-ca.crt

  # Enable S3 sink pointing at local MinIO.
  helm upgrade ... \
    --set api.trustedCA.configMapName=gameplane-trusted-ca \
    --set api.audit.s3.endpoint="minio.gameplane-system:9000" \
    --set api.audit.s3.bucket="gameplane-audit" \
    --set api.audit.s3.prefix="events" \
    --set api.audit.s3.credentialsSecretRef.name=gameplane-s3-creds \
    --set api.audit.s3.credentialsSecretRef.accessKeyKey=access-key \
    --set api.audit.s3.credentialsSecretRef.secretKeyKey=secret-key
  ```

### Telemetry

Gameplane can send two tiers of usage reports, about once a day. Both are
described below, so you can decide before you install.

**What is sent**

- **Basic** — exactly three fields: `version` (the Gameplane version),
  `servers` (how many GameServers exist) and `templates` (how many
  GameTemplates exist), summed over the local cluster, when there is one,
  and every registered cluster the panel can reach. No names, namespaces,
  hostnames, or addresses.
- **Extended** — the basic fields plus the following, and nothing else:
  - a random **install ID** (a UUID generated on your install; it is not
    derived from your cluster, host, network, or users)
  - environment, over every cluster the panel can reach: the Kubernetes
    minor versions (for example `1.31`), the distribution categories
    (`k3s`, `rke2`, `k0s`, `eks`, `gke`, `aks`, `openshift`, `microk8s`,
    `minikube`, `kind`, `doks`, `talos` or `other`), node CPU
    architectures, a node-count band over all their nodes (`1`, `2-3`,
    `4-10`, `11-50`, `51+`), and whether the panel runs on a cluster or
    standalone (`cluster` or `standalone`)
  - game usage: a server count for each module from the official catalog,
    plus one combined `custom` count for every other module (custom
    module names are never sent)
  - feature adoption: wake-on-connect (yes/no), relay tunnel types in use
    (`frp`, `tailscale`, `playit`), packet capture enabled (yes/no),
    backups configured on any server (yes/no), single sign-on (yes/no),
    audit forwarding (yes/no), a registered-cluster band (`1`, `2-3`,
    `4-10`, `11+`), the database kind (`sqlite` or `postgres`) and the UI
    language
  - the install's public signing key and the time the report was sent

Every extended value comes from a fixed set of categories or bands, or is
a number, the install ID, the public key or the send time. A value that
doesn't fit is sent as `other`. Extended reports are signed with a key
derived from a random secret that never leaves your install combined with
the install ID, so nobody can report under your ID with a different key.
Signing proves which key sent a report; it does not prove the install is
real. The install ID is pseudonymous: it lets the receiver tell that two
reports came from the same install, and it is deleted when you turn
extended off. See [Security](security.md#telemetry) for the threat model.

**Defaults**

| Install | Basic | Extended |
|---|---|---|
| New install with a destination in effect | on | on |
| Existing install that saved a basic choice | keeps that choice | off |
| Existing install that never saved a choice | off | off |

On a new install, the first admin to sign in sees a notice that lists both
tiers and names the destination. No report is sent until an admin has seen
the notice. After that, **Admin Settings → Telemetry** shows the
destination, a preview of the exact next report (including the install
ID), the last attempt, separate basic and extended toggles, and an
install-ID reset. Turning basic off turns extended off with it. The
operator's install-time `api.telemetry.enabled=false` always wins over the
toggles.

The project's data-handling statement, including how long the project
keeps data (daily aggregates for 24 months; per-install activity records
expire after 90 days without a report) is at
<https://gameplane.net/telemetry/>.

> **Upgrading?** Installs that already had **Send anonymous usage
> metrics** switched on, while no destination was configured, saved that
> choice but it had no effect. After upgrading to the release that adds
> the project's default receiver (`telemetry.gameplane.net`), those installs
> start sending **basic** reports to it. Extended stays off until an admin turns it on. If you do
> not want that, set `api.telemetry.enabled=false` before you upgrade, or
> turn the toggle off in Admin Settings. Installs that already pointed at
> a custom `api.telemetry.endpoint` or the bundled receiver keep sending
> only there, never to the project's default receiver. Installs that
> never saved a choice stay off.

**Where reports go, and how to change it**

- `api.telemetry.enabled` — set to `false` for a hard off: the API never
  sends telemetry, whatever the admin toggles say, and no first-login
  notice is shown. Use this for air-gapped and privacy-sensitive
  clusters.

  ```sh
  helm upgrade ... --set api.telemetry.enabled=false
  ```

- `api.telemetry.endpoint` — when empty (the default), reports go to the
  project's default receiver, `https://telemetry.gameplane.net/ingest`. Set a
  URL to send them to your own receiver instead (e.g.
  `https://telemetry.example.com/ingest`); it replaces the default and never
  also sends to it. The URL must be `https://`: an `http://` endpoint fails
  the chart render (the bundled receiver below needs no endpoint).
- The [telemetry receiver](../telemetry-receiver/README.md) is the add-on chart
  `gameplane-telemetry-receiver`. While it is installed and `endpoint` is
  empty, the API sends its reports there. It stores daily aggregates in a PVC
  (`persistence.enabled`, default `true`, 1Gi; the chart runs a single replica
  while persistence is on). It serves aggregate figures on a private dashboard
  and, optionally, a public summary; see the next options. To run a receiver
  for other installs, see the [provider runbook](telemetry-provider.md). These
  are settings of the add-on:
  - `dashboard.tokenSecretRef` — name a Secret (key `token` by default)
    holding the dashboard token. With a token set, the receiver starts a
    dashboard listener on port `8444` that you reach by `kubectl port-forward`
    (or from peers listed in `dashboard.ingressFrom`). Without a token there is
    no dashboard. The port serves HTTPS with a certificate of the install's own
    authority. `/metrics` is on port `9090` and needs the monitoring
    certificate, not this token.
  - `publicSummary.enabled` — set `true` to enable `GET /v1/summary`, an
    unauthenticated endpoint on the same port that returns only five headline
    counts. Off by default.
  - `retentionDays` (default `730`, minimum `365`) and `activityExpiryDays`
    (default `90`, minimum `31`) — how long the receiver keeps daily aggregates
    and per-install activity records. Lower values fail rendering.
- `api.telemetry.authSecretRef` — optional shared ingest token, sourced
  from a Secret. The API sends it verbatim as the `Authorization` header
  and the receiver add-on requires it when its own `authSecretRef` names the
  same Secret. Recommended with the add-on, since its Service is reachable by
  other in-cluster pods. The receiver also checks the API's certificate, so other
  pods are turned away without a token too.

  ```sh
  kubectl -n gameplane-system create secret generic telemetry-ingest \
    --from-literal=token='Bearer some-long-random-string'
  kubectl -n gameplane-system create secret generic telemetry-dashboard \
    --from-literal=token="$(openssl rand -base64 32)"
  helm upgrade ... --set api.telemetry.authSecretRef.name=telemetry-ingest
  helm install gameplane-telemetry-receiver \
    oci://ghcr.io/gameplanepanel/charts/gameplane-telemetry-receiver \
    --version <version> --namespace gameplane-system \
    --set authSecretRef.name=telemetry-ingest \
    --set dashboard.tokenSecretRef.name=telemetry-dashboard
  kubectl -n gameplane-system port-forward svc/gameplane-telemetry-receiver 8444:8444
  ```

  Then open `https://localhost:8444` and sign in with the dashboard token. Your
  browser warns once, because the certificate comes from the install's own
  authority.

## Steam display names (optional)

Nuclear Option and other Steam-ID games report only Steam IDs in their player
lists. With a Steam Web API key set, the API server looks up each player's
public display name (`ISteamUser/GetPlayerSummaries/v2`) and shows it next to
the ID. The lookup runs only in the API, never in game pods, and is off by
default. Without a key, player lists show raw Steam IDs and nothing is sent to
Steam.

Get a key at <https://steamcommunity.com/dev/apikey> (sign in with Steam; the
domain field on that form is not used by Gameplane). Store it in a Secret in
the release namespace and point the chart at it:

```sh
kubectl -n gameplane-system create secret generic steam-api \
  --from-literal=api-key='<your Steam Web API key>'
helm upgrade ... \
  --set api.steam.apiKeySecretRef.name=steam-api
```

- `api.steam.apiKeySecretRef.name` — the Secret holding the key; empty (the
  default) turns the lookup off.
- `api.steam.apiKeySecretRef.key` — the key within that Secret (default
  `api-key`).
- `api.steam.cache.*` — optional tuning of the in-memory name cache, with
  defaults shown: `maxEntries: 10000` (LRU bound on cached Steam IDs),
  `ttl: 12h` (lifetime of a resolved name), `negativeTTL: 15m` (lifetime of an
  ID Steam does not return), `timeout: 2s` (per Steam call).

The key is read from the Secret into the API's environment
(`GAMEPLANE_STEAM_API_KEY`), never a flag. It is never logged and never sent to
the browser. The cache lives in process memory only and is rebuilt after each
API restart; no database table, Redis or shared cache is involved. A failed
Steam call is not cached, so the next request retries. If Steam is slow or
unreachable, a player list waits at most about 1.5 seconds and then falls back
to the raw Steam ID for any name it does not have. Names are display-only;
kick, ban and unban continue to use Steam IDs. See
[security](security.md#steam-display-name-lookup) for the egress and threat
model.

## Installing a module

The chart ships two `ModuleSource`s: `default` (pulls pre-built bundles from the
official registry) and `uploads` (dashboard bundle uploads). The default uses
`type: oci` for zero-configuration access to versioned, optionally signed bundles;
`type: git` is available to track an unreleased branch directly from the
`GameplanePanel/module` repository. Install games from the dashboard's **Modules** page,
or add more sources — git repositories, http archives, a local directory — under
**Modules → Manage sources** (requires `modules:manage` on that cluster) or by applying `ModuleSource` CRs. Standalone panels require a selected remote cluster for these operations. See
`docs/module-authoring.md` for the source types and the bundle format.

## Registering an additional cluster

Gameplane can manage game servers across multiple Kubernetes clusters
through a federation model. Each target cluster runs its own operator
instance; the central API dispatches requests to the
target cluster via a `?cluster=<name>` parameter. See
[architecture.md](architecture.md#multi-cluster-federation) for the
design details.

### Prerequisites

Before registering a target cluster, ensure it has:

- Kubernetes 1.30+ with ValidatingAdmissionPolicy and PodSecurity admission enabled
- Gameplane operator and agent images accessible (same registry as the control-plane)
- A valid kubeconfig scoped to the intended Gameplane operations and namespaces

Servers pinned to an admitted template revision also require `get` on core
`configmaps` in each allowed game namespace. The API verifies the snapshot's
ownership, immutability and content before using its password schema. If a
snapshot is missing, invalid or inaccessible, all non-empty config values are
redacted; the API never substitutes the latest catalog schema for a pin. The
chart grants this read permission to the local API. Update custom remote
kubeconfigs and extra namespace Roles with the same permission.

### Pod logs and PTY console permissions

The central API must reach the target Kubernetes API (including streaming/SPDY
upgrades). Remote Pod logs and PTY attach need no cross-cluster Pod networking or
agent mTLS. In each allowed game namespace the registered kubeconfig needs:

| API group | Resources | Verbs | Purpose |
|---|---|---|---|
| `gameplane.local` | `gameservers` | `get` | Resolve the selected server |
| `apps` | `statefulsets` | `get` | Verify its controller ownership |
| core | `pods` | `get` | Verify ownership and startup status |
| core | `pods/log` | `get` | Stream init and game container logs |
| core | `pods/attach` | `create` | Interactive PTY input/output over SPDY |

These Kubernetes rights cover streaming. Bind them only in the intended
game namespaces. The chart grants the local API the StatefulSet read.
Update existing remote credentials too.

For the person using the panel, check `server.view` on the selected server.
Interactive console input needs `console.send` and `logs.live`. Live-only
readers start at the end. Earlier output and log downloads have separate
permissions. See [everyday server tasks](server-tasks.md#who-can-do-what).

For either registration path, grant the remote kubeconfig identity [`get` on each managed Namespace by name](gateway-install.md#remote-workload-identity). A cluster can report healthy while its workloads remain hidden if the API cannot verify their namespace UIDs. Include namespaced Service reads to verify LoadBalancer addresses on personal share links.


### Optional remote agent access

Add a [private gateway in the target cluster](gateway-install.md) and
[register its endpoint and credentials](multicluster-agent-gateway.md) to enable
supported RCON, game-file logs, file/player operations, module actions, live
status and agent-based mods. This requires the updated operator and UID-aware
agents; old agents fail closed on the versioned protocol. The gateway has no
separate user database, and the central API still needs direct access to the
target Kubernetes API. Existing local installations retain direct agent access.

Remote capture downloads and cleanup require an upgraded gateway and capture
sidecar with persisted GameServer and NetworkCapture identity. Historical files
without those bindings are unavailable remotely. Modpack and ID-list configuration
use the selected Kubernetes client and template; provider credentials stay central.
The existing `Cluster` health status reports Kubernetes connectivity, not gateway
readiness or complete interactive feature coverage.

### Path 1: kubectl apply

This path applies to a combined installation with a central Kubernetes cluster.
A standalone panel uses the dashboard or API in Path 2 and stores registrations
in its database.

1. Create a `kubeconfig` Secret in the API credentials namespace (normally `gameplane-system-credentials`).
   The Secret **must** be labelled `gameplane.local/cluster-kubeconfig=true`:

   ```yaml
   apiVersion: v1
   kind: Secret
   metadata:
     name: my-cluster-kubeconfig
     namespace: gameplane-system-credentials
     labels:
       gameplane.local/cluster-kubeconfig: "true"
   type: Opaque
   data:
     kubeconfig: <base64-encoded kubeconfig for the target cluster>
   ```

   To base64-encode your kubeconfig:

   ```sh
   cat /path/to/target-cluster-kubeconfig.yaml | base64 -w0
   ```

2. Create the `Cluster` CRD referencing the Secret:

   ```yaml
   apiVersion: gameplane.local/v1alpha1
   kind: Cluster
   metadata:
     name: my-cluster
   spec:
     displayName: My Cluster
     kubeconfigSecret:
       name: my-cluster-kubeconfig
       # key is optional; defaults to "kubeconfig" if omitted
       key: kubeconfig
   ```

   **Cluster spec fields:**
   - `displayName` (optional): Human-readable name shown in the dashboard
   - `kubeconfigSecret.name` (required): Name of the Secret containing the kubeconfig
   - `kubeconfigSecret.key` (optional): Data key within the Secret; defaults to `"kubeconfig"`
   - `agentGateway` (optional): HTTPS gateway and labeled TLS Secret reference for [remote agent access](multicluster-agent-gateway.md)
   - `controlPlaneNamespace` (optional): the namespace of that cluster's Gameplane install, where the API reads its security settings; defaults to `"gameplane"`, so set it for an install in `gameplane-system`

3. Apply both to the control-plane cluster:

   ```sh
   kubectl apply -f secret.yaml -f cluster.yaml
   ```

4. Verify the cluster status:

   ```sh
   kubectl get clusters
   kubectl describe cluster my-cluster
   ```

The operator on the control-plane will reconcile the `Cluster` and
update `status.phase` (Unknown → Healthy/Unhealthy). When `Healthy`,
the API can dispatch requests to that cluster.

Removing a cluster registered this way (from the dashboard or with
`DELETE /clusters/{name}`) deletes the `Cluster` but leaves your Secret
in place. Delete the Secret with kubectl when you no longer need it.

### Path 2: Dashboard API

In either installation mode, use **Clusters → Register cluster**, or POST to
`/clusters` with `cluster:manage`. Supply a self-contained kubeconfig as a raw
YAML string in JSON. The following example uses `jq` to encode it correctly.
`PANEL_URL` is the HTTPS dashboard origin, `cookies.txt` holds your authenticated
`gameplane_session` and `gameplane_csrf` cookies, and `CSRF_TOKEN` is the latter
cookie's value:

```sh
jq -n --rawfile kubeconfig remote-kubeconfig.yaml \
  '{name:"my-cluster",kubeconfig:$kubeconfig}' |
  curl --fail-with-body --cookie cookies.txt \
    --header "Content-Type: application/json" \
    --header "X-Gameplane-CSRF: $CSRF_TOKEN" \
    --data-binary @- "$PANEL_URL/clusters"
```

Combined installations store the kubeconfig in a labelled Secret and create a
`Cluster` resource. Standalone panels store the registration and encrypted
credential in SQL. The API never returns or logs the kubeconfig. Removing an
API-created registration also removes its managed credentials; it leaves the
remote workloads running. Keep cookie jars and kubeconfig files private.

### Helm CRD caveat

This section applies to combined and remote workload installations. A standalone
central Helm release uses `api.standalone=true`, which skips the CRD apply hook
and its RBAC, and `operator.enabled=false`, which leaves out the operator and
its ModuleSources. No `--skip-crds` argument is needed; follow its
[panel profile](standalone-panel.md#central-panel-on-kubernetes).

**The chart installs its CRDs with a hook, not Helm's `crds/` phase.** Helm
never updates `crds/` files on `helm upgrade`, and carrying them in the chart
as well as in the hook doubled its packaged size. So `crds.autoApply`
(enabled by default) ships a **pre-install/pre-upgrade hook Job** that runs
`kubectl apply --server-side --field-manager=helm` over
`charts/gameplane/crd-manifests/` on every `helm install` and `helm upgrade`.
That copy keeps only the first sentence of each field description, to keep
the chart small enough to embed in a k3s `HelmChart`: `kubectl explain` then
shows a one-sentence text for each field. The separately published
`gameplane-crds` chart keeps the full descriptions, and applying it
afterwards brings them back.
The `Cluster` CRD, and every other Gameplane CRD, stays in step with the chart
automatically. **No manual `kubectl apply` step is needed.** Every install
and upgrade pulls the hook's `kubectl` image, so mirror
`crds.autoApply.image` on an air-gapped cluster.

Helm checks every release object's kind before it runs pre-install hooks, and
a ModuleSource can't be created before its CRD exists. So once the CRDs are
Established, a second hook Job (`<release>-module-sources`) server-side applies the chart's ModuleSources
(`defaultModuleSource`, `uploadModuleSource`) with the annotation
`helm.sh/resource-policy: keep`. They are not release objects: `helm
uninstall` leaves them in place, and turning `defaultModuleSource.enabled` off
later does not delete the existing one (`kubectl delete modulesource default`
does). On the first upgrade from a release that still owned the ModuleSource,
the Job sets that annotation before Helm compares the releases, so Helm keeps
the ModuleSource and its Modules instead of deleting them.

CRDs are never owned or deleted by Helm here, so `helm uninstall` leaves your
GameServers intact.

You only need to apply CRDs by hand if you have deliberately disabled the
hook, for example in the [Argo CD profile](argocd.md). Then the ModuleSources
render as ordinary release objects, so the CRDs must exist before the release
is installed:

```sh
# only when crds.autoApply.enabled=false
kubectl apply --server-side --field-manager=helm -f charts/gameplane/crd-manifests/
```

The same CRDs are published on their own as the
`oci://ghcr.io/gameplanepanel/charts/gameplane-crds` chart. The
[Flux CD delivery guide](flux.md#a-separate-crd-release) uses it.

```mermaid
flowchart TD
  start["helm install or helm upgrade"] --> hook["pre-install/pre-upgrade hooks"]
  hook --> crds["crd-apply Job: kubectl apply --server-side crd-manifests/"]
  crds --> wait["module-sources Job: kubectl wait for CRDs Established"]
  wait --> ms["kubectl apply --server-side the chart's ModuleSources (resource-policy keep)"]
  ms --> rel["Helm installs or upgrades the release objects"]
```

Releases up to and including `0.2.0-beta.8` applied CRDs under kubectl's <!-- doc-versions: historical -->
default manager (`kubectl`). The hook takes those fields over with
`--force-conflicts`.

### RBAC and permissions

The built-in primary panel administrator can reach newly registered clusters.
To grant someone else workload access, open the cluster's **Roles & Permissions** tab.
Choose the whole cluster for inventory, module and template permissions or a
game namespace for narrower access. Select a role, preview the assignment and
confirm it. The user's current session picks up the change on its next request.
The API periodically rechecks open console and log streams and closes them
if the user loses access.

Remote roles cannot contain central administration permissions or the built-in
admin wildcard. Keep the user's primary panel role when adding remote grants.
The [standalone guide](standalone-panel.md#grant-workload-access) lists the
permissions and dashboard steps.

Separately, the registered kubeconfig needs Kubernetes RBAC for the operations
the API performs on that target. Kubernetes RoleBindings grant access to that
credential's identity; they do not create Gameplane user grants.

## Upgrading

**Crossing from the old access model?** Follow the [fenced upgrade procedure](upgrades/per-server-access.md)
before using a routine upgrade command. This includes v0.6.2, v0.6.4 and v0.6.5. <!-- doc-versions: historical -->
Use the same database values for the maintenance release and the verified
restart. A pending or scaled-to-zero API needs the checkpoint from the
trusted, activated database before it can reopen. Never use `fresh` to reopen it.

For Compose and panel-only Helm releases, use [standalone upgrades](standalone-panel.md#upgrading).
When crossing the native API namespace change, first follow the
[credential migration](#upgrading-native-api-credentials).

For a running, activated combined installation, set `VERSION` to the target
chart version and `RELEASE_VALUES` to your existing values file. Repeat `-f`
for each additional file, including database and HA settings, and carry over
any command-line overrides. Update pinned image references to the target release.

```sh
helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version "${VERSION:?set the target chart version}" \
  --namespace gameplane-system \
  -f "${RELEASE_VALUES:?set the path to your release values}"
```

Then upgrade each [add-on](addons.md#upgrade) to the same version. An upgrade
from before the add-ons moves the optional features you use by itself, or stops and
says what to do. See the [upgrade guide of the split](upgrades/split-charts.md).

CRDs are brought up to date automatically by the chart's pre-install/pre-upgrade hook —
see [Helm CRD caveat](#helm-crd-caveat).

**Running game servers restart once after an upgrade.** Each release brings a new
agent image, and the agent runs in every game Pod. The world on the volume is
kept. Servers whose GameTemplate pins `spec.agent.image` keep their agent and
restart only when something else in their Pod changes.

**A caution on `--reuse-values`:** it replays your previous values *and skips
the new chart's defaults*, so any value key introduced since your last upgrade
arrives unset rather than defaulted. If an upgrade fails with a nil/missing
value, re-run it with `--reset-then-reuse-values`, or pass your values file
explicitly with `-f`. Keeping a values file under version control and using
`-f` is the sturdier habit.

### Upgrading agents for per-server disk usage

Older agents report usage and capacity for the whole filesystem, even in a
fresh heartbeat. When multiple servers share a filesystem, each can show the
same disk usage. If a GameTemplate pins `spec.agent.image`, update the pin to
an agent release with per-server disk measurement or remove it to inherit the
operator's updated `--agent-image`. Let each affected server adopt the template
and roll out the new agent before relying on per-server readings.

### What upgrades are tested

When selected, CI installs published charts and images in fresh clusters and
upgrades to the chart under review. The starting points differ by database.

| Database | Published starting versions | Runner |
| --- | --- | --- |
| SQLite | v0.3.0 <!-- doc-versions: historical --> | amd64 |
| SQLite | v0.6.2 and v0.6.5 <!-- doc-versions: historical --> | arm64 |
| SQLite | v0.2.0-beta.3, the first public release, with stops at v0.6.5 and v0.7.0 <!-- doc-versions: historical --> | amd64 |
| External PostgreSQL | v0.6.2 and v0.6.5 <!-- doc-versions: historical --> | amd64 |

Both [SQLite](../test/e2e/upgrade_e2e_test.go) and [PostgreSQL](../test/e2e/postgres_upgrade_e2e_test.go)
exercise the [fenced reset](../test/e2e/upgrade_access_reset_test.go) with
a populated database, a backup, a dry run, activation, an idempotent retry
and checkpoint verification. The SQLite fixture also checks the workload.

- The pre-upgrade hook updates the CRD schema.
- The GameServer survives and the bytes on its volume are unchanged.
- The pre-upgrade administrator can still sign in.

The release workflow also pulls the signed chart and release images from GHCR
on a fresh amd64 runner using anonymous access and the public signing key.
It checks the repository and digest in the signed payload. For each image
index, it verifies that the amd64 and arm64 configs name
the release version and the commit referenced by the Git tag. It installs the
chart in a clean Kind cluster, then runs the populated upgrade fixture in a
second cluster. It verifies the previous chart in its original registry and
checks the running API, operator, and seeded game agent against the previous
release before upgrading. Both clusters use a private kubeconfig. The job
summary records the Git commit, chart digest, image index and platform digests,
and running image IDs.

To qualify an already published candidate from a review branch, run the CI
workflow on that branch with its `published_release` input set to the actual
version tag. With `REVIEW_REF` set to the branch under review
and `TAG` set to the published tag, run
`gh workflow run ci.yaml --ref "$REVIEW_REF" -f published_release="$TAG"`. This runs only the read-only
consumer, which uses the tagged publisher's component list and reports chart and image digests
in its Actions summary. Omit `published_release` to run the ordinary full CI suite.

Upgrade one release at a time unless your exact path has been qualified.
The `postgres-upgrade` bucket checks the external connection Secret and the
surviving accounts, roles and configuration. The `postgres-availability` bucket tests a
PostgreSQL combined-install deployment-strategy change and outage recovery
using the working-tree chart. The [bundled PostgreSQL major upgrade](#bundled-postgresql-database)
uses a separate fixture. `TestUpgrade_KeepsSQLiteByDefault` upgrades a panel that
never named its database, with every way Helm treats earlier values, and checks
that it stays on SQLite with the same data.
Take a backup before upgrading production either way.

### SQLite database adoption (Kestrel → Gameplane)

Installations that predate the Kestrel → Gameplane rename (v0.2.0-beta.2, June 2026) <!-- doc-versions: historical -->
and use the SQLite database driver will have their legacy `kestrel.db` file
automatically adopted on the first start of the new API. The adoption is
one-time and atomic: the file is renamed to `gameplane.db` in place, and a
WARN-level log entry records the event. If a `gameplane.db` already exists
(e.g., if this is not a fresh upgrade), the legacy file is left untouched
and the existing database is used instead — no data loss.

Nothing else needs to happen; the upgrade proceeds normally.

### API rollout and PostgreSQL availability

The default API deployment runs one Pod and uses `Recreate`. The old Pod
terminates before its replacement starts. Plan a brief panel outage during a
singleton upgrade. Existing games and their operator continue independently.
SQLite requires one writer. Standalone installations also require one API:
the panel encryption key defaults to a private file on its retained PVC, and
standalone remote-cluster operation has only been qualified with one process.

Upgrading an older combined PostgreSQL release now changes its default
RollingUpdate strategy to Recreate. The existing pre-upgrade CRD hook also
migrates that Deployment, removing the stale `rollingUpdate` field before Helm
applies the new strategy. Keep `crds.autoApply.enabled=true`. If you manage
CRDs and upgrade hooks externally, apply this atomic patch before upgrading:

```sh
kubectl --namespace gameplane-system patch deployment gameplane-api --type=merge \
  --patch '{"spec":{"strategy":{"type":"Recreate","rollingUpdate":null}}}'
```

Recreate controls normal Kubernetes rollouts; it does not fence a writer on a
partitioned node after forced Pod deletion. Stop or fence that old process
before allowing a replacement to access the database.

For the native API, use a shared writable PostgreSQL endpoint through
`api.db.existingSecret` or the bundled database. Supply at least as many
eligible worker nodes as API replicas. Back up PostgreSQL and test recovery
before changing writers. Keep the existing writer configuration during the
[access cutover](upgrades/per-server-access.md). To enable HA on a singleton,
complete the two stages separately.

1. Deploy the HA-capable chart and API image with `api.replicas=1` and
   `api.postgresHA.enabled=false`. Wait for `kubectl -n gameplane-system
   rollout status deployment/gameplane-api`. Check that the running Pod's
   readiness probe is `/readyz/postgres-ha` and that the Pod is Ready. This
   stage serializes the transition from an older single-writer binary. Helm
   checks the live deployment during the second upgrade. Offline GitOps
   renderers must enforce the two syncs and wait for health between them.
2. Set `api.postgresHA.enabled=true` and `api.replicas=2` or higher. The
   scheduler places each writer on a different hostname. A rolling upgrade
   replaces one Pod at a time and needs no surge capacity. The API disruption
   budget allows one unavailable replica. Keep a spare eligible worker if a
   failed node must be replaced before it returns.

Inspect `kubectl -n gameplane-system get pods -l app.kubernetes.io/name=gameplane-api
-o wide` to confirm the node assignments. A database outage removes the API
Pods from ready endpoints; liveness remains independent so they can reconnect
when PostgreSQL returns. Replicating the API still requires a separate
PostgreSQL failover and point-in-time recovery plan. To return to a single
writer, first deploy the same HA-capable binary with `api.replicas=1` and
`api.postgresHA.enabled=false`, then wait for the singleton rollout before
changing the application version. HA Pods pass `--postgres-ha-protocol=1`;
older images exit at flag parsing before connecting to the database. A Helm
rollback reapplies the target revision's recorded manifests, including its own
strategy and arguments. Complete the singleton transition and confirm all old
HA Pods have terminated before any compatible rollback to a chart that predates
the HA flag. Never roll back to a pre-cutover API on an activated database.
Follow [recovery under a fence](upgrades/per-server-access.md#restore-under-a-fence)
if the target release cannot read the current schema or authorization state.

### Moving a PostgreSQL DSN into a Secret

Provision an Opaque Secret in the API release namespace through your secret
manager. Store the complete connection string under the key `dsn`. Apply
these Helm values with the rest of the installation's configuration:

```yaml
api:
  db:
    driver: postgres
    existingSecret: gameplane-postgres
    secretKey: dsn
```

When migrating a literal DSN, remove the password-bearing `api.db.dsn` from
your values files and supply the full sanitized configuration with
`helm upgrade --reset-values`. Reusing old values can copy the old credential
into the next release record. Historical Helm revisions retain earlier
credentials. Rotate those credentials and restrict access to retained history.
After changing the Secret contents, restart the API Deployment so serve and
exec subcommands pick up the new environment. Check readiness and a database
login before revoking the previous credential.

### API database readiness

Both checks are on the API's health port, `8081`. It is the one plain port,
because the kubelet has no certificate: it answers `ok` or `not ok` and nothing
else, and no Service leads to it. The reason of a failed check is in the API's
log. `/healthz` reports process liveness. `/readyz` pings the database with a
two-second deadline and returns 503 when it cannot obtain a connection or
complete the ping. Only one ping can be in flight; concurrent checks fail
without queueing more work in SQLite's one-connection pool. Neither endpoint
returns database addresses, credentials or account details.

The chart checks readiness every five seconds, allows three seconds per probe,
and marks the Pod unready after three consecutive failures (normally within
about seventeen seconds of a database outage, plus Kubernetes endpoint
propagation). This tolerates brief SQLite connection contention. Liveness
stays on `/healthz`, so an external outage does not restart a healthy API.
Readiness recovers after the database becomes reachable again. Session-store
errors return a generic 503 without clearing the session; invalid or expired
sessions remain 401. Clients can retry after recovery using the same cookie.
