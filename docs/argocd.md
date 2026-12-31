# Argo CD delivery of a native Gameplane installation

Use the chart’s Argo CD values for a combined API and operator installation. The profile uses two externally managed mTLS Secrets and requires discovery of the GA admission policy and binding APIs. It also gives the games Namespace and chart-managed SQLite claim explicit Argo CD retention annotations.

## One owner for each resource

Pin both Applications to the same Gameplane release, or the same Git commit. Sync the CRD Application first and wait for its definitions to be Established before syncing the workload Application.

| Application | Source | Settings |
| --- | --- | --- |
| CRDs | Helm chart `oci://ghcr.io/gameplanepanel/charts/gameplane-crds`, at the same version as the workload chart. Or the plain directory `charts/gameplane/charts/gameplane-crds/crds`. | Use `ServerSideApply=true`: the GameServer and GameTemplate schemas are each about 100 KiB as JSON, and a client-side apply copies the whole definition into an annotation that is limited to 262144 bytes. Keep automated pruning off and sync this Application without prune. For Application deletion, preserve its resources by using non-cascading deletion. |
| Workload | Helm chart `charts/gameplane` | Set `spec.source.helm.skipCrds: true` and include `examples/argocd-values.yaml` in `spec.source.helm.valueFiles`. The profile disables the CRD apply hook. Set the release name to `gameplane` and the destination namespace to `gameplane-system`. |

From 0.5.0 the workload chart carries no `crds/` directory, so `skipCrds` has nothing to skip there. It still matters for 0.4.x and earlier, where the chart bundled the CRDs, and it is harmless afterwards.

Deleting a CRD deletes every object of its kind, and a GameServer owns its data volumes. This is why the CRD Application never prunes.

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
  sec["External CA and client Secrets, pre-created and versioned"] --> wlapp
  caps["Destination serves ValidatingAdmissionPolicy and Binding v1"] --> wlapp
  wlapp --> live["Release gameplane in gameplane-system"]
```

Provision the release namespace, CA and client Secret before syncing. Keep ownership of the release namespace and external Secrets outside the workload Application. The example expects `gameplane-external-ca-v1` with `ca.crt` and `ca.key`, and a different Secret named `gameplane-external-client-v1` with `tls.crt` and `tls.key`. Use immutable, versioned Secret names. The operator signs per-game serving certificates with this CA, and the API and operator present the client certificate to the agents.

[Add-ons](addons.md) are one Application each, with `helm.releaseName` set to the chart name. Before the upgrade that moves an optional feature to an add-on, read [how to keep its data under pruning](upgrades/split-charts.md#argo-cd).

If you install the SFTP add-on `gameplane-sftp`, also create the SFTP host key and service token Secrets yourself and set its `hostKeySecret` and `serviceTokenSecret`. Otherwise every render generates new ones, and SFTP logins stop working after a sync. [SFTP with Argo CD and offline renders](sftp.md#argo-cd-and-offline-renders) has the commands.

Do not let Argo CD manage the [DNS add-on](dns.md) `gameplane-dns`: it renders the chart without a cluster, so every sync would generate new DNS certificates and restart every DNS Pod. Install it with `helm install` instead.

Carry the installation's `nativeRBAC` settings, additional game namespaces, and credentials namespace into the workload Application. For a single-cluster panel where GitOps owns catalogs, configure the reduced Kubernetes permissions described in the [native RBAC guide](native-rbac.md).

Argo CD ordinarily passes the destination cluster’s API capabilities to Helm. Verify that both `admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy` and `admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding` are served and that admission is enabled. For an offline comparison, set `registry`, `tag` and `checkpoint` to the values from the workload Application and pass the discovered capabilities and destination Kubernetes version. This example assumes both kinds on Kubernetes 1.34 and an API outside maintenance.

```sh
for run in 1 2; do
  helm template gameplane charts/gameplane -n gameplane-system \
    --set-string "image.registry=$registry" --set-string "image.tag=$tag" \
    --set-string "api.accessResetCheckpoint=$checkpoint" \
    -f charts/gameplane/examples/argocd-values.yaml --kube-version 1.34.0 \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding \
    > "gameplane-$run.yaml"
done
cmp gameplane-1.yaml gameplane-2.yaml
```

The chart fails the profile render if either kind is missing. Supplying a capability flag locally does not install that API on the destination. See the [Argo CD Helm source parameters](https://argo-cd.readthedocs.io/en/stable/user-guide/application-specification/) and [Helm hook mapping](https://argo-cd.readthedocs.io/en/stable/user-guide/helm/#helm-hooks).

A Module without `spec.version` waits before a version with important release
notes. Set `spec.acceptedVersion` in Git to let it go on, see
[Modules with important release notes](flux.md#modules-with-important-release-notes).

## Adopting a populated installation

1. Back up the database and game data. Record the API and game claim UIDs, the current CA public certificate fingerprint, and each Gameplane CRD’s UID and `status.storedVersions`. Verify each stored version appears in the target CRD’s `spec.versions`. A removed stored version needs a storage-version migration first.
2. Copy the current CA and client material into the two external Secrets through your secret manager. Compare the CA’s public certificate digest and test the client against a live agent. Keep the existing trust pair for the initial handoff. Disable the prior delivery owner so it cannot concurrently change these resources.
3. Check both Deployments’ live update strategy before handoff. Offline rendering cannot detect an old server-defaulted `spec.strategy.rollingUpdate`. When the desired strategy is `Recreate`, migrate the live Deployment through the existing Helm upgrade path or a controlled merge patch that sets `type: Recreate` and `rollingUpdate: null` together.
4. Sync with pruning disabled. Keep the SQLite claim name and size from the populated release. After the first sync, verify the live games Namespace and the live API PVC both carry `argocd.argoproj.io/sync-options: Prune=false,Delete=false`. If switching to `api.storage.existingClaim`, verify retention on the **old live claim before** the sync that removes its manifest. Point the API at that same populated PVC, or migrate and verify the data separately first.
5. Review the workload prune preview. Compare the UIDs and CA fingerprint from step 1, log in with a pre-upgrade account, read a persisted game marker and make an authenticated call to the running game’s agent. On a wake-enabled test GameServer, impersonate its waker ServiceAccount for server-side dry-run patches. Its wake annotation should succeed and a spec mutation should be denied by the wake policy. Verify the policy and binding names and denial reason.
6. Enable workload pruning after reviewing the retained objects. Argo CD may report retained resources as OutOfSync. `Prune=false` preserves an object removed from Git during sync. `Delete=false` preserves it on Application deletion. Helm’s `helm.sh/resource-policy: keep` maps to deletion protection in Argo CD. Deleting a containing namespace can still remove its claims. See [Argo CD sync options](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/).

## Rotating external certificates

For a client renewal under the same CA, stage a new immutable client Secret and change its reference in Git. For a CA rollover, schedule a maintenance window, stage a new CA and matching client Secret, then change both references in one revision. The reference change rolls the API and operator. The operator reissues each GameServer’s agent TLS Secret against the active CA. Kubelet projection and the next TLS handshake determine when each agent starts using the new trust.

Finish the rollout by checking the new CA fingerprint on each `<server>-agent-tls` Secret and making a fresh authenticated agent call for every running game. A stopped game needs that check on its next start. Retain the previous Secret pair until the checks finish. If rolling back the CA, restore both references together and repeat the per-agent checks while certificates are reissued.

## CI qualification

The amd64 upgrade job installs Argo CD Core v3.6.1 on a disposable kind cluster. Two Applications sync the PR commit from a read-only Git endpoint on the kind bridge. After adoption, the workload Application renews the client, switches to the previously populated database claim and prunes a tracked dashboard. A second sync replaces the CA and client together. At each stage the fixture verifies the claim and CRD identities, validates stored versions, authenticates with the original account and reads a saved world marker through the agent. Server-side dry runs check the waker's allowed annotation and denied spec mutation. [Populated upgrade fixture](../test/e2e/argocd_upgrade_e2e_test.go)
