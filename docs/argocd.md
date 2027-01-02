# Argo CD delivery of a native Gameplane installation

Use the chart’s Argo CD values for a combined API and operator installation. The render holds no certificate or key: the Pod `gameplane-pki` and the operator issue them in the cluster. The profile requires discovery of the GA admission policy and binding APIs. It also gives the games Namespace and chart-managed SQLite claim, if there is one, explicit Argo CD retention annotations.

## One owner for each resource

Pin both Applications to the same Gameplane release, or the same Git commit. Sync the CRD Application first and wait for its definitions to be Established before syncing the workload Application.

| Application | Source | Settings |
| --- | --- | --- |
| CRDs | Helm chart `oci://ghcr.io/gameplanepanel/charts/gameplane-crds`, at the same version as the workload chart. Or the plain directory `charts/gameplane/charts/gameplane-crds/crds`. | Use `ServerSideApply=true`: the GameServer and GameTemplate schemas are each about 100 KiB as JSON, and a client-side apply copies the whole definition into an annotation that is limited to 262144 bytes. Keep automated pruning off and sync this Application without prune. For Application deletion, preserve its resources by using non-cascading deletion. |
| Workload | Helm chart `charts/gameplane` | Set `spec.source.helm.skipCrds: true` and include `examples/argocd-values.yaml` in `spec.source.helm.valueFiles`. The profile disables the CRD apply hook. Set the release name to `gameplane` and the destination namespace to `gameplane-system`. |

From 0.5.0 the workload chart carries no `crds/` directory, so `skipCrds` has nothing to skip there. It still matters for 0.4.x and earlier, where the chart bundled the CRDs, and it is harmless afterwards.

Deleting a CRD deletes every object of its kind, and a GameServer owns its data volumes. This is why the CRD Application never prunes.

## Name the database

Argo CD renders the chart without seeing the cluster, so the chart cannot tell a new install from one that already has data. The sync stops until `api.db.driver` is set, and the running panel is not touched.

| Install | `spec.source.helm.valuesObject.api.db` |
| --- | --- |
| Already runs on SQLite (every install that never set a driver) | `driver: sqlite`, in the same commit that raises the chart version or before it |
| Already runs on a PostgreSQL server of your own | `driver: postgres` with your `existingSecret`, as today |
| New | `driver: postgres`. Sync [CloudNativePG](install.md#bundled-postgresql-database) first |

`examples/argocd-values.yaml` leaves the driver empty, so the choice is always yours. Do not set `postgres` on an install that runs on SQLite: the panel would start on a new, empty database. The SQLite volume would stay, and `driver: sqlite` would bring the panel back.

Before you return to a chart before v0.7.2, make sure the driver is still written down: [Going back to an older chart](install.md#going-back-to-an-older-chart).

## Upgrades and rollback

Change the version of both Applications in one commit. The operator expects the CRDs of its own release. The workload chart renders offline. The example assumes an empty database. For **every existing installation**, override that default in `spec.source.helm.valuesObject.api` before syncing.

- For a new installation with an empty database, the example sets `accessResetCheckpoint: "fresh"`. After bootstrap, replace it with the `policy` digest from `/api access-reset checkpoint`.
- For an installation already using per-server access, supply that 64-character digest as `accessResetCheckpoint`. Keep the full checkpoint private.
- When crossing from the old access model, pause automated sync and self-healing before changing either Application. Follow the [fenced cutover](upgrades/per-server-access.md). With ingress and writers fenced, sync the CRDs first, then the workload with `accessMaintenance: true` and `accessResetCheckpoint: ""`. Omitting the override would inherit `fresh` from the example. Confirm all API pods have stopped. After activation, sync again with `accessMaintenance: false` and the new policy digest in `accessResetCheckpoint`. Resume automation only after verifying the API behind the fence.

Roll the operator back only together with its CRDs. From 0.5.0 an older operator cannot update scheduled Backups under the newer Backup CRD, and its retention selects Backups by schedule label alone. Read [Scheduled backup retention and provenance](operator-operations.md#scheduled-backup-retention-and-provenance) before such a rollback.

If the workload Application tracks current `master`, leaving `image.tag` empty
uses rolling `:edge` images with pull policy `Always`. This fallback matches
only current `master` after its edge images have been published. For a Git
release tag, set the Helm parameter `image.tag` to that release tag. For an
older commit, set `image.registry` and `image.tag` to a complete build from
that commit, and update them when you change revisions.
[Source checkout instructions](install.md#install-from-a-source-checkout)

The two Applications share one commit, and the CRD Application must finish first:

```mermaid
flowchart TD
  commit["One pinned Gameplane commit"] --> crdapp["CRD Application: crds/ directory, ServerSideApply, no prune"]
  commit --> wlapp["Workload Application: charts/gameplane with skipCrds and argocd-values.yaml"]
  crdapp --> est["Wait until the CRDs are Established"]
  est --> wlapp
  caps["Destination serves ValidatingAdmissionPolicy and Binding v1"] --> wlapp
  wlapp --> live["Release gameplane in gameplane-system"]
```

Provision the release namespace before syncing, and keep its ownership outside the workload Application. The Pod `gameplane-pki` creates the CA `gameplane-ca` and one certificate per part after the first sync. Argo CD does not track these Secrets, so it neither compares nor prunes them. Back up `gameplane-ca`: a lost CA means new certificates for every part.

To use a CA of your own, create a Secret with `ca.crt` and `ca.key` in the release namespace and set `pki.caSecretRef.name`. An install that already names one in `api.agentMTLS.caSecretRef.name` keeps using it as the CA for all certificates. Its client Secret (`api.agentMTLS.clientCertRef.name`) is only needed until `legacyDependentsTotal` in the ConfigMap `gameplane-pki-legacy` is `0`. An empty value means that the operator could not find out.

[Add-ons](addons.md) are one Application each, with `helm.releaseName` set to the chart name. Before the upgrade that moves an optional feature to an add-on, read [how to keep its data under pruning](upgrades/split-charts.md#argo-cd).

If you install the SFTP add-on `gameplane-sftp`, also create the SFTP host key and service token Secrets yourself and set its `hostKeySecret` and `serviceTokenSecret`. Otherwise every render generates new ones, and SFTP logins stop working after a sync. [SFTP with Argo CD and offline renders](sftp.md#argo-cd-and-offline-renders) has the commands.

Do not let Argo CD manage the [DNS add-on](dns.md) `gameplane-dns`: it renders the chart without a cluster, so every sync would generate new DNS certificates and restart every DNS Pod. Install it with `helm install` instead.

Carry the installation's `nativeRBAC` settings, additional game namespaces, and credentials namespace into the workload Application. For a single-cluster panel where GitOps owns catalogs, configure the reduced Kubernetes permissions described in the [native RBAC guide](native-rbac.md).

Argo CD ordinarily passes the destination cluster’s API capabilities to Helm. Verify that both `admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy` and `admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding` are served and that admission is enabled. For an offline comparison, set `registry`, `tag`, `checkpoint` and `driver` to the values from the workload Application and pass the discovered capabilities and destination Kubernetes version. This example assumes both kinds on Kubernetes 1.34 and an API outside maintenance.

```sh
for run in 1 2; do
  helm template gameplane charts/gameplane -n gameplane-system \
    --set-string "image.registry=$registry" --set-string "image.tag=$tag" \
    --set-string "api.accessResetCheckpoint=$checkpoint" --set "api.db.driver=$driver" \
    -f charts/gameplane/examples/argocd-values.yaml --kube-version 1.34.0 \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding \
    > "gameplane-$run.yaml"
done
cmp gameplane-1.yaml gameplane-2.yaml
```

The chart fails the profile render if either kind is missing. Supplying a capability flag locally does not install that API on the destination. See the [Argo CD Helm source parameters](https://argo-cd.readthedocs.io/en/stable/user-guide/application-specification/) and [Helm hook mapping](https://argo-cd.readthedocs.io/en/stable/user-guide/helm/#helm-hooks).

## Adopting a populated installation

1. Back up the database and game data. Record the API and game claim UIDs, the current CA public certificate fingerprint, and each Gameplane CRD’s UID and `status.storedVersions`. Verify each stored version appears in the target CRD’s `spec.versions`. A removed stored version needs a storage-version migration first.
2. Keep the Secrets `gameplane-agent-ca` and `gameplane-agent-client` (or the ones `api.agentMTLS` names). Servers that have not moved to the new CA need them, and the operator moves each server by itself once its agent runs the new image. If the prior delivery owner made them, disable that owner first so it cannot delete them.
3. Check both Deployments’ live update strategy before handoff. Offline rendering cannot detect an old server-defaulted `spec.strategy.rollingUpdate`. When the desired strategy is `Recreate`, migrate the live Deployment through the existing Helm upgrade path or a controlled merge patch that sets `type: Recreate` and `rollingUpdate: null` together.
4. Sync with pruning disabled. On SQLite, keep the claim name and size from the populated release and set `api.db.driver: sqlite`. After the first sync, verify the live games Namespace and the live API PVC both carry `argocd.argoproj.io/sync-options: Prune=false,Delete=false`. If switching to `api.storage.existingClaim`, verify retention on the **old live claim before** the sync that removes its manifest. Point the API at that same populated PVC, or migrate and verify the data separately first.
5. Review the workload prune preview. Compare the UIDs and CA fingerprint from step 1, log in with a pre-upgrade account, read a persisted game marker and make an authenticated call to the running game’s agent. On a wake-enabled test GameServer, impersonate its waker ServiceAccount for server-side dry-run patches. Its wake annotation should succeed and a spec mutation should be denied by the wake policy. Verify the policy and binding names and denial reason.
6. Enable workload pruning after reviewing the retained objects. Argo CD may report retained resources as OutOfSync. `Prune=false` preserves an object removed from Git during sync. `Delete=false` preserves it on Application deletion. Helm’s `helm.sh/resource-policy: keep` maps to deletion protection in Argo CD. Deleting a containing namespace can still remove its claims. See [Argo CD sync options](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/).

## Rotating a CA of your own

Gameplane renews every certificate by itself, 30 days before it ends. Only a CA that you supply is yours to rotate. Do it in three commits to the source of that Secret, as in [Replace a CA of your own](certificates.md#replace-a-ca-of-your-own): no call between parts fails and no game server restarts.

Finish by checking that `installCAFingerprint` in the ConfigMap `gameplane-pki-status` is the new one and that `problem` is empty, and open the console of a running game. A stopped game gets its new certificate too.

## CI qualification

The amd64 upgrade job installs Argo CD Core v3.6.1 on a disposable kind cluster. Two Applications sync the PR commit from a read-only Git endpoint on the kind bridge. After adoption, the workload Application switches to the previously populated database claim and prunes a tracked dashboard. A second sync replaces the CA. At each stage the fixture verifies the claim and CRD identities, validates stored versions, authenticates with the original account and reads a saved world marker through the agent. Server-side dry runs check the waker's allowed annotation and denied spec mutation. [Populated upgrade fixture](../test/e2e/argocd_upgrade_e2e_test.go)
