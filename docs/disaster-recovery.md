# Disaster recovery runbook

This runbook covers a combined installation from the first backup to a rebuilt
cluster. It tells you what to keep outside the cluster, which loss needs which
procedure, and the order to rebuild in. The deeper procedures stay in their own
documents, and this page links to them at the step where you need them:

- [Panel recovery](panel-recovery.md): database outage, database loss, the
  standalone management key and the PostgreSQL physical recovery drill.
- [Backup, restore and wipe ownership](operator-operations.md): what a game
  backup captures, consistency, retention, and backup archives.
- [Resource reservations and management placement](production-placement.md):
  recovering volumes after a worker pool is lost.

Three kinds of state are involved, and none of them can rebuild another:

| Domain | Where it lives | What protects it |
| --- | --- | --- |
| Panel state: users, password hashes, roles and grants, sessions, share links, settings, audit history | The API database. SQLite on the `gameplane-api-data` PVC by default, or your PostgreSQL server | A verified SQL backup with an independently retained access checkpoint. The bundled PostgreSQL backup also needs a copy outside the cluster. |
| Kubernetes desired state: GameServers, GameTemplates, Modules, ModuleSources, Backups, BackupSchedules, Clusters, Secrets | The cluster's etcd | Your cluster backup, or the same objects kept as files (for example in Git) |
| Game data: worlds, configs and mods | The game PVCs | Gameplane backups to a restic repository, CSI volume snapshots, or downloaded backup archives |

A standalone panel also stores cluster registrations and encrypted remote
credentials in SQL, protected by a separate key file. Follow
[standalone storage and recovery](standalone-panel.md#storage-and-recovery)
for that key.

## Before anything fails

Keep these outside the cluster they describe. A copy that lives only on the
failed cluster is not a backup.

1. **The Helm values file.** Keep the complete file you install with under
   version control and upgrade with `-f`. Record the chart version next to it.
   The chart, images, CRDs and database schema of one release belong together.
   Keep the values file of each [add-on](addons.md) you installed too.
2. **A panel database backup, on a schedule.** See
   [Back up the panel database](#back-up-the-panel-database) below.
   Keep a matching authorization inventory separately. Retain the original
   registration, namespace and server UIDs, owner annotations, immutable template
   and permission history ConfigMaps, module provenance and credential revocations.
   The portable export in step 6 discards identities and cannot prove access.
3. **Every backup repository Secret.** A Backup reads its restic repository
   address from the key `repo` and its password from the key `password` of the
   Secret named in `spec.repoRef` (an `sftp:` repository also logs in with
   the keys `ssh-privatekey` and `known_hosts`). Without the password the
   repository cannot be read by anyone.
4. **The other Secrets you created yourself.** For example the OIDC client
   secret, the PostgreSQL DSN Secret, the TLS Secret `gameplane-tls`, registry
   pull Secrets, mod registry keys and tunnel credentials. Credentials typed
   into the dashboard (notification channels, mod registries, sign-in
   providers, remote clusters) live in their own namespace,
   `gameplane-system-credentials` (or `api.credentialsNamespace`). DNS provider
   credentials live in the `gameplane-system-credentials-dns` and
   `gameplane-system-credentials-dns-<provider>` namespaces. The command below
   saves the game namespace and dashboard credential Secrets, without the ones
   Gameplane creates again itself. Save the Secrets in the release namespace
   yourself, and the DNS ones as in step 8:

   <!-- drill:export-secrets -->
   ```sh
   for ns in gameplane-games gameplane-system-credentials; do
     kubectl -n "$ns" get secrets -o json
   done | jq -s '{apiVersion: "v1", kind: "List",
       items: [.[].items[] | select(.metadata.ownerReferences == null)
               | del(.metadata.uid, .metadata.resourceVersion,
                     .metadata.creationTimestamp, .metadata.managedFields)]}' \
     > gameplane-secrets.json
   ```

   The file holds passwords in readable form. Encrypt it before you store it.
5. **Game data backups that leave the cluster.** Give every server you care
   about a BackupSchedule that writes to a repository on other hardware. CSI
   volume snapshots stay inside the storage system, so they do not survive the
   loss of that storage.
6. **An export of the Gameplane objects.** This is the simplest protection
   against cluster loss when you have no etcd backup. Run it on a schedule: a
   Backup that is missing from the export is much harder to restore.

   <!-- drill:export-objects -->
   ```sh
   CLEAN='del(.metadata.uid, .metadata.resourceVersion, .metadata.generation,
              .metadata.creationTimestamp, .metadata.managedFields,
              .metadata.ownerReferences, .metadata.finalizers,
              .metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"],
              .metadata.annotations["gameplane.local/effective-template-revision"],
              .metadata.annotations["gameplane.local/node"])'

   kubectl get gameservers,backupschedules,modules,modulesources,clusters,dnszones,dnsrecordsets \
     --all-namespaces -o json \
     | jq ".items |= map(select(.metadata.ownerReferences == null) | $CLEAN | del(.status))" \
     > gameplane-objects.json

   kubectl get backups --all-namespaces -o json \
     | jq ".items |= map(select(.status.phase == \"Succeeded\" and .status.snapshotID != null) | $CLEAN
           | .metadata.annotations |= with_entries(select(.key
               | test(\"^(backup|restore|operations)[.]gameplane[.]local/\") | not)))" \
     > gameplane-backups.json
   ```

   The first file holds each object's `spec` without the fields that only make
   sense in the old cluster. Do not keep the annotation
   `gameplane.local/effective-template-revision`: it names a ConfigMap of the
   old server, and a server applied with it can stay `Failed` with
   `read pinned template snapshot: ... not found`. If you already have an
   export that contains it, remove it with
   `kubectl annotate gameserver <name> gameplane.local/effective-template-revision-`.
Keep access history and owner evidence in the separate workload backup.
Before applying a portable export to replacement servers, review the old UID
annotations, template history and any pending operations. A history page belongs
to the original server UID. Never copy a page to another owner or turn an
old name or numeric account ID into an unreviewed assignment.
   GameTemplates are left out on purpose: the operator creates them again from
   the Modules. Export a GameTemplate you created without a Module yourself.

   The second file keeps the `status` of each finished restic backup, because
   that is where its snapshot ID and volume list live.
7. **Recovery targets.** Decide how much panel and game state you can lose
   (RPO) and how long recovery may take (RTO), then check them with a drill.
   Chart defaults are not a promise for either.
8. **The DNS identity and credentials, if you use the
   [DNS record managers](dns.md).** Every record Gameplane creates at a provider
   is marked with an identity of the cluster. By default that is the UID of the
   `kube-system` namespace, which a new cluster does not have. Read the identity
   in use, and set it as `clusterID` in your `gameplane-dns` values file:

   ```sh
   kubectl -n gameplane-system get configmap gameplane-dns-identity \
     -o jsonpath='{.data.clusterID}{"\n"}'
   ```

   The provider credentials and TSIG keys carry one label, so one command saves
   them all. Encrypt this file too:

   ```sh
   kubectl get secrets --all-namespaces -l gameplane.io/dns-credentials -o json \
     | jq '.items |= map(del(.metadata.uid, .metadata.resourceVersion,
             .metadata.creationTimestamp, .metadata.managedFields))' \
     > gameplane-dns-secrets.json
   ```

   The zones and the records you added by hand are in the export of step 6. The
   operator makes the records of each server again.

For worlds that must survive the loss of both the cluster and the backup
repository, also download a [backup archive](operator-operations.md#backup-archives-download-and-upload)
from time to time and store it elsewhere. An archive is one unencrypted
`.tar.gz` or `.zip` file that holds every server file, including configs that
may contain passwords.

### Back up the panel database

These steps use a combined, reset-aware release. Use the matching release's
runbook to recover an older installation behind a fence. Complete the
[per-server access upgrade](upgrades/per-server-access.md#fence-and-activate)
before opening an older database with a new API.

#### Stop the API and verify maintenance

Close ingress, drain clients, pause automated sync and stop all other readers,
writers and bootstrap jobs. Keep that fence through verification. Use the
recorded chart package (`CHART`), release name, namespace and complete values
in every Helm command below. Keep the database and storage settings unchanged.
Run these examples in Bash with a private working directory.

```sh
set -euo pipefail
umask 077
kubectl -n gameplane-system scale deployment/gameplane-api --replicas=0
helm upgrade gameplane "${CHART:?set the recorded chart path}" \
  -n gameplane-system -f values.yaml \
  --set api.accessMaintenance=true --set-string api.accessResetCheckpoint=
```

Check the live Deployment after every maintenance install or upgrade, including
on a replacement cluster. Wait for terminating Pods. Stop if any check fails
or a writer could restart.

<!-- drill:check-fence -->
```sh
set -euo pipefail
kubectl -n gameplane-system rollout status deployment/gameplane-api --timeout=300s
kubectl -n gameplane-system wait --for=delete pod -l app.kubernetes.io/name=gameplane-api --timeout=300s
kubectl -n gameplane-system get deployment gameplane-api -o json |
  jq -e '.metadata.annotations["gameplane.local/access-reset-protocol"] == "pending"
    and .status.observedGeneration == .metadata.generation and .spec.replicas == 0
    and (.status.replicas // 0) == 0 and (.status.terminatingReplicas // 0) == 0'
kubectl -n gameplane-system get pods -l app.kubernetes.io/name=gameplane-api -o json |
  jq -e '.items | length == 0'
```

#### Copy the stopped SQLite database

On the trusted installation, take a [current checkpoint](upgrades/per-server-access.md#refresh-the-recovery-checkpoint)
and a matching workload backup under the fence. Use the deployed database,
namespace and registration settings in a [private maintenance Pod](upgrades/per-server-access.md#prepare-the-inventory).
Check the inventory for unknown scopes. Release its volume mount before starting
the copy Pod. Keep the audit head and checkpoint independently of the archive.

Set `PANEL_CLAIM` to the expected claim name, normally `gameplane-api-data`.
For `api.storage.existingClaim`, use the configured claim. The same helper
works on a new, empty recovery volume. Run just the copy Pod block when
restoring, then return to the restore instructions.

<!-- drill:copy-pod -->
```sh
set -euo pipefail
claim=$(kubectl -n gameplane-system get deployment gameplane-api -o json |
  jq -er '.spec.template.spec.volumes[] | select(.name == "data") |
    .persistentVolumeClaim.claimName | select(length > 0)')
test "$claim" = "${PANEL_CLAIM:?check the expected SQLite claim}"
kubectl -n gameplane-system create -f - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: panel-db-copy
spec:
  automountServiceAccountToken: false
  restartPolicy: Never
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    fsGroup: 65532
    seccompProfile: { type: RuntimeDefault }
  containers:
    - name: copy
      image: busybox:1.38.0
      command: ["sleep", "3600"]
      securityContext:
        allowPrivilegeEscalation: false
        capabilities: { drop: [ALL] }
      volumeMounts:
        - { name: data, mountPath: /data }
  volumes:
    - name: data
      persistentVolumeClaim: { claimName: "$claim" }
EOF
kubectl -n gameplane-system wait --for=condition=Ready pod/panel-db-copy --timeout=300s
```

Include the write-ahead log and shared memory files if present. Keep the
archive encrypted off-cluster. Store its digest and the per-file checksums
separately with the independent evidence. These examples assume the default
SQLite path in a dedicated data directory.

<!-- drill:backup-panel -->
```sh
set -euo pipefail
umask 077
archive=panel-data-$(date -u +%Y%m%dT%H%M%SZ).tar
kubectl -n gameplane-system exec panel-db-copy -- sh -ec '
  cd /data
  test -s gameplane.db
  for file in gameplane.db*; do
    test -f "$file" && test ! -L "$file" || exit 1
    case "$file" in gameplane.db|gameplane.db-wal|gameplane.db-shm) ;; *) exit 1 ;; esac
  done
  tar -cf - gameplane.db*
' > "$archive"
kubectl -n gameplane-system exec panel-db-copy -- sh -ec 'cd /data && sha256sum gameplane.db*' > "$archive.files"
sha256sum "$archive" > "$archive.sha256"
kubectl -n gameplane-system delete pod panel-db-copy
```

Test the archive in isolation. Verify the checkpoint again on the trusted
installation. After a routine backup, use the [Helm reopen step](#reopen-with-a-verified-policy)
with that verified policy and the original values. Games can keep running
during a panel-only backup.

**PostgreSQL.** Pair each verified SQL recovery point with the same evidence.
For external PostgreSQL, schedule base backups with WAL retention and test
[physical recovery](panel-recovery.md#postgresql-physical-recovery). For the
bundled database, keep the [exact off-cluster snapshot](panel-recovery.md#what-is-backed-up-and-where)
and its password separately.

**The bundled database** (`api.db.driver=postgres` with no connection of its
own) backs itself up every day, but to a volume in the same cluster: a lost
cluster loses those backups. Set `api.db.bundled.backup.s3.existingSecret` and
keep that Secret's `RESTIC_PASSWORD` outside the cluster, as
[Bundled database: backup and restore](panel-recovery.md#bundled-database-backup-and-restore)
describes.

## Choose the procedure

```mermaid
flowchart TD
  start["Something is lost"] --> what{"What failed?"}
  what -- "One server's data is wrong or gone" --> world["Restore one server"]
  what -- "A server was deleted, or its volume is gone" --> gone["Recreate the server, then restore"]
  what -- "Panel database unreachable, lost or corrupt" --> panel["Panel recovery runbook"]
  what -- "A node was destroyed" --> dead["Replace the volumes that lived on it"]
  what -- "A worker pool changed, its nodes still run" --> node["Recover volumes from the former pool"]
  what -- "The backup repository" --> repo["Start a new repository and back up at once"]
  what -- "The whole cluster" --> rebuild["Rebuild in dependency order"]
```

| Loss | Procedure |
| --- | --- |
| One server's data | [Restore one server](#restore-one-server) |
| Panel database or management key | [Panel recovery](panel-recovery.md) |
| The bundled panel database (`gameplane-db`) | [Bundled database: backup and restore](panel-recovery.md#bundled-database-backup-and-restore) |
| A deleted server or a lost volume | [Restore a deleted server or a lost volume](#restore-a-deleted-server-or-a-lost-volume) |
| A destroyed node | [Replace what a destroyed node held](#replace-what-a-destroyed-node-held) |
| A game worker pool whose nodes still run | [Recovering volumes on a former game worker pool](production-placement.md#recovering-volumes-on-a-former-game-worker-pool) |
| The backup repository | [Loss of the backup repository](#loss-of-the-backup-repository) |
| The whole cluster | [Rebuild after cluster loss](#rebuild-after-cluster-loss) |

## Restore one server

Use this when the cluster and the panel work and one server's files are
damaged, deleted or need to go back in time.

1. In the dashboard open the server's **Backups** tab, or the **Backups** page.
2. Pick a finished backup and choose **Restore**. For a restic backup the
   server is stopped, its data is replaced, and files created after the
   snapshot are removed. For a CSI volume snapshot the restore creates a new
   server and never touches the original.
3. Wait for the restore to finish, start the server, and check the world in
   the game before telling players.

The same restore with `kubectl`:

```yaml
apiVersion: gameplane.local/v1alpha1
kind: Restore
metadata:
  name: my-game-restore-1
  namespace: gameplane-games
spec:
  backupRef: { name: my-game-backup-1 }
  serverRef: { name: my-game }
```

The Backup must be in the same namespace, in phase `Succeeded`, with a
snapshot ID. Follow it with
`kubectl -n gameplane-games get restore my-game-restore-1 -w`.

Before an overwrite, Gameplane normally saves the target's current data in a
Restic recovery point. Allow extra time and storage, and make sure the
recovery repository is writable. The Restore records the snapshot ID and
repository Secret in `status.preRestoreSnapshot`. Look for the
`gameplane-pre-restore` tag in that repository.

- For a **panel restore from a stored Restic backup**, the source repository
  supplies the files to restore. The recovery point goes to the target's
  approved backup destination. Without a target policy, the panel selects the
  first usable labelled destination by name in the target namespace. If the
  panel cannot verify that choice or its Secret UID changes, the operator
  refuses the overwrite while recovery points are enabled.
- For a **Restore created directly in Kubernetes** without panel approvals,
  the operator still writes the recovery point to the source repository.
  Check that the repository is an appropriate recipient for the target's
  current data, especially when restoring to a different server.
- An **uploaded archive** uses the server's repository or an available
  namespace destination. Without either, the upload can proceed and the
  `RecoveryPoint` condition records why. A lost or changed policy pin stops
  the operation. A **CSI restore** creates a server and needs no recovery point.

If the recovery Job fails, the operator leaves the target stopped and does
not start the overwrite. Check the destination, permissions and available
space before retrying.

Gameplane forgets a recovery point from the repository 7 days after it was
taken (Helm value `backups.preRestoreRecoveryPoint.keepDays`; `0` keeps them
all), also when the Restore was deleted earlier. Each one waits as a suspended
Job, `recovery-point-forget-<restore UID>`, in the server's namespace: delete
that Job to keep the recovery point for good. If removing it fails (the
repository is locked by a long backup or restore, or cannot be reached),
Gameplane records a Warning event and tries again later, up to 8 times over
about three days, as `recovery-point-forget-<restore UID>-<attempt>`; after
that the failed Job stays and the snapshot stays in the repository. One case
is not covered: if you delete a Restore while its recovery point is still
being taken, a snapshot restic already wrote is never removed by Gameplane;
find it with `restic snapshots --tag restore-uid-<restore UID>`. To restore
without a recovery point, set `backups.preRestoreRecoveryPoint.enabled` to
`false`.

If the final copy fails, data may be partly replaced. Leave the server
stopped and read the Restore's message. Recover the named snapshot with
Restic from the recorded recovery repository. Check the data before starting
the server again.

Once a restic restore has pinned its snapshot, deleting the backup it came from
no longer cancels it: the restore keeps the repository reference and snapshot ID
it needs and never reads the backup again. Restores that had already started
before you upgraded keep the earlier behaviour and still stop if their backup
is deleted.

A backup that finished is not always a consistent recovery point. Read
[backup consistency and volume coverage](operator-operations.md#backup-consistency-and-volume-coverage)
before you rely on live backups of a game that keeps several volumes or a
database-style save.

## Restore a deleted server or a lost volume

Deleting a server also deletes its volumes, but not its Backups or their
snapshots. A lost volume is easy to miss: the operator creates a new empty one
and the game starts on an empty world with every status green. If a world is
suddenly empty, stop the server and pause its schedule before retention
removes the good backups.

1. List the server's backups with
   `kubectl -n gameplane-games get backups`. Do **not** delete any of them:
   deleting a Backup also erases its snapshot from the repository.
2. For a lost volume, a backup of the primary volume can be restored at once.
   A backup of all volumes is refused on the same server with
   `original claim ... was replaced`. Copy anything you still need from the
   server's other volumes, save the server with the export command
   from [Before anything fails](#before-anything-fails), delete it, and go on.
3. Create the server again with the same name and template, from the dashboard
   or from the export. If it stays `Pending` with `DataClaimNotOwned` and
   `kubectl -n gameplane-games describe pvc <server>-data` shows the claim as
   `Terminating`, the Pods listed under `Used By` still hold it. Finished
   backup and restore Jobs are removed about ten minutes after they end, and
   the new server then starts by itself. In v0.6.4 and earlier they stay.
   Delete those Jobs, not the Backups, there or when you cannot wait:
   `kubectl -n gameplane-games delete job <backup name>`.
4. Wait until the new server is `Running` or `Suspended`. A Restore created
   earlier fails with `statefulsets.apps "<server>" not found`; create a new
   one.
5. Restore as in [Restore one server](#restore-one-server).

A restore that fails with `permission denied` means the restore worker may not
write the game's files. This happens with games whose module names no user, on
storage that does not apply `fsGroup`, such as the default `local-path` storage
of k3s. Set `spec.security.runAsUser` and `runAsGroup` of the server to the
owner of the files (845 for Factorio), start it once, and restore again. See
[backup consistency and volume coverage](operator-operations.md#backup-consistency-and-volume-coverage).

## Replace what a destroyed node held

With network storage, confirm the volumes survived before moving Pods.
For node-local storage (`local-path` and similar), fence the failed machine
against a return. Record the affected PVC and PV identities and preserve
any recoverable data.

If the node holds the panel's SQLite storage, close ingress and pause
other writers and automation **before** removing the node. Use the first
[maintenance block](#stop-the-api-and-verify-maintenance) to install
maintenance mode and scale the API to zero. Before waiting for the rollout,
check that the Deployment requests zero replicas and its
`gameplane.local/access-reset-protocol` annotation is `pending`. Only then
remove the fenced node. Once the stranded Pods clear, finish all rollout
and drain checks in the maintenance block. For PostgreSQL, follow the
[panel recovery procedure](panel-recovery.md#database-loss-and-recovery-order).

1. Once the machine cannot return, remove it with `kubectl delete node <node>`.
   Wait for its Pods to disappear. If every volume survived, verify the
   replacements and stop here.
2. Recover the panel database first, while the original GameServer identities
   still exist. For a lost SQLite volume, follow the next section. For
   PostgreSQL, follow [panel recovery](panel-recovery.md#database-loss-and-recovery-order).
3. A server whose new Pod stays `Pending` with
   `didn't match PersistentVolume's node affinity` may have lost its volume.
   Confirm the loss before [replacing a game volume](#restore-a-deleted-server-or-a-lost-volume).
   Review access on the replacement UID. Retain the old claims and volumes
   until you have verified recovery and reviewed the storage reclaim policy.

### Replace a lost SQLite volume

Verify that the archive, its independent checksum, current checkpoint, audit
head and workload inventory are available. Stop if the evidence is incomplete.
[Stop the API and verify maintenance](#stop-the-api-and-verify-maintenance).
A normal Helm upgrade from zero replicas is fenced. Keep the old claim, even
if its node is gone.

For the chart's default claim, confirm its retention annotation and create
a separate, empty claim. Check that the StorageClass provisions on a surviving
node. Use a different available class if necessary. For an external claim,
have the storage owner provision an empty replacement instead.

<!-- drill:recovery-claim -->
```sh
set -euo pipefail
kubectl -n gameplane-system get pvc gameplane-api-data -o json |
  jq -e 'select(.metadata.annotations["helm.sh/resource-policy"] == "keep")
    | {apiVersion:"v1", kind:"PersistentVolumeClaim",
       metadata:{name:"gameplane-api-recovery"},
       spec:(.spec | {accessModes, resources, storageClassName, volumeMode})}' |
  kubectl -n gameplane-system create -f -
```

Save `api.storage.existingClaim: gameplane-api-recovery` in the release values
using the actual replacement name. Keep this setting on every later upgrade
and in GitOps. Do not wait for a delayed-binding claim before mounting it.

```sh
export PANEL_CLAIM=gameplane-api-recovery
helm upgrade gameplane "${CHART:?set the recorded chart path}" \
  -n gameplane-system -f values.yaml --set-string api.storage.existingClaim="$PANEL_CLAIM" \
  --set api.accessMaintenance=true --set-string api.accessResetCheckpoint=
```

Repeat the [maintenance checks](#stop-the-api-and-verify-maintenance), then
[restore SQLite](#3-restore-the-panel-database) and go directly to
[check access](#5-check-access-before-opening-the-panel). Leave surviving
GameServers and their volumes in place. If an operation fails, leave the
API in maintenance and preserve both claims.

## Loss of the backup repository

Existing Backup objects still exist in the cluster but their snapshots are
gone, so every restore from them fails. Game data on the PVCs is not affected.

1. Create a new repository and update the repository Secret, or add a new
   backup destination and point the schedules at it.
2. Run one backup and wait until it succeeds, then back up every other
   important server. Until that is done there is no recovery point. In
   v0.6.4 and earlier, two backups that start at the same moment in a new, empty
   repository can break it for good: every later backup then fails with
   `repository already contains keys`. If that happens, delete the repository's
   files, which hold no backup yet, and start this step again.
3. Delete the Backup objects that pointed at the lost repository, so nobody
   picks one for a restore.

A repository can also be damaged without being lost. Gameplane does not check
for that: new backups still succeed, and the damage shows when a restore names
the file it could not read. Run `restic check --read-data-subset=5%` against
each repository on a schedule of your own.

## Rebuild after cluster loss

Rebuild in this order. Each step depends on the one before it.

```mermaid
flowchart TD
  a["1. New cluster that meets the prerequisites"] --> b["2. The same Gameplane release with the saved values, and its Secrets"]
  b --> c["3. Panel database"]
  c --> d["4. Templates, module sources and servers"]
  d --> e["5. Check access before opening the panel"]
  e --> f["6. Worlds"]
  f --> g["7. Verify, reopen, take fresh backups"]
```

### 1. Prepare the cluster

Bring up a cluster that meets the [install prerequisites](install.md#prerequisites):
a supported Kubernetes version, a default StorageClass, and the same ingress
and TLS setup. Check that it can reach the backup repository.

### 2. Install the same release

Isolate the old cluster and fence all readers and writers, including any
external database clients and automated sync. Verify the recovery set.
Create the release namespace and the Secrets the panel needs at startup
(for example the PostgreSQL DSN, the OIDC client secret and `gameplane-tls`).
For [bundled PostgreSQL](panel-recovery.md#restore), install CloudNativePG
first and use the bundled maintenance procedure. Otherwise install the
recorded chart package with the saved values in maintenance mode. Provision
any external SQLite claim first.

```sh
set -euo pipefail
helm install gameplane "${CHART:?set the recorded chart path}" \
  --namespace gameplane-system --create-namespace -f values.yaml \
  --set api.accessMaintenance=true --set-string api.accessResetCheckpoint=
```

The chart creates the games namespace itself, so do not create
`gameplane-games` by hand first. After the install, bring back the Secrets that
live there and the credentials entered in the dashboard. Also install each
[add-on](addons.md) you used, at the same version and with its saved values.
First run the
[maintenance checks](#stop-the-api-and-verify-maintenance) and verify the
export against the inventory of current credentials and revocations.

<!-- drill:restore-secrets -->
```sh
kubectl apply -f gameplane-secrets.json
```

If the cluster published DNS records, `clusterID` in the `gameplane-dns` values
file must hold the old identity **before** you install that add-on. With another identity Gameplane
leaves the existing records alone and cannot update them. If you did not save
it, read it at the DNS provider: it is the `cluster=` value of a
`_gameplane-owner.<hostname>` TXT record. The add-on creates the DNS namespaces,
so bring their Secrets back after you install it. It creates a provider's
namespace only while that provider's manager is enabled. If the file also holds
Secrets of a provider you had turned off, create that namespace first with
`kubectl create namespace <release namespace>-credentials-dns-<provider>`:

```sh
kubectl apply -f gameplane-dns-secrets.json
```

If the add-on was already installed with another identity, set `clusterID`
to the old one, delete the ConfigMap `gameplane-dns-identity`, and upgrade the
add-on.

Do not upgrade during a recovery. Restore first, verify, and upgrade later as
a separate change.

### 3. Restore the panel database

**SQLite.** Keep the API in maintenance. Set `PANEL_CLAIM` to the expected
empty claim and start the [copy Pod](#copy-the-stopped-sqlite-database).
Use the trusted, tested archive and set `PANEL_ARCHIVE` to its filename and
`PANEL_SHA256` to the digest from independent custody. Place the trusted file
checksums alongside the archive as `$PANEL_ARCHIVE.files`. For an older copy
without that manifest, hash the files from the independently verified archive
in isolation. Refuse a nonempty database destination. If extraction or the
byte comparison fails, isolate the partial copy.

<!-- drill:restore-panel -->
```sh
set -euo pipefail
test "$(sha256sum "${PANEL_ARCHIVE:?select the archive}" | cut -d' ' -f1)" = \
  "${PANEL_SHA256:?supply the independently recorded digest}"
test -s "$PANEL_ARCHIVE.files"
kubectl -n gameplane-system exec -i panel-db-copy -- sh -ec '
  cd /data
  for file in gameplane.db*; do
    test ! -e "$file" && test ! -L "$file" || exit 1
  done
  tar -xkf -
  test -s gameplane.db
' < "$PANEL_ARCHIVE"
kubectl -n gameplane-system exec panel-db-copy -- sh -ec 'cd /data && sha256sum gameplane.db*' |
  cmp "$PANEL_ARCHIVE.files" -
kubectl -n gameplane-system delete pod panel-db-copy
```

Verify database integrity on the working copy. Keep the API stopped until
step 5.

**PostgreSQL.** Restore the database on your platform, fence the old primary,
and keep every API replica stopped. Follow
[PostgreSQL physical recovery](panel-recovery.md#postgresql-physical-recovery).

**The bundled database.** Install CloudNativePG first. Follow
[Restore](panel-recovery.md#restore) to install the release in maintenance
and choose the exact S3 snapshot matching the retained checkpoint.
The volume `gameplane-db-backups` went with the cluster. You need the S3
copy, the full snapshot ID and its `RESTIC_PASSWORD`.

If there is no trusted database backup, stop here. Rebuilding identities and
revoking every outstanding credential requires a separate recovery plan.
Never bootstrap an account to make an unverified restore pass. For SSO
lockout on a trusted installation, see [bootstrap recovery](security.md#lockout-guard-and-break-glass).

### 4. Restore the Gameplane objects

With an etcd or cluster backup, restore the Gameplane objects and Secrets
through that tool. Without one, apply the export from
[Before anything fails](#before-anything-fails):

<!-- drill:restore-objects -->
```sh
jq '(.items[] | select(.kind == "GameServer" or .kind == "BackupSchedule")
     | .spec.suspend) = true' gameplane-objects.json | kubectl apply -f -
kubectl wait gameservers --all --all-namespaces \
  --for=jsonpath='{.status.phase}'=Suspended --timeout=600s
```

This keeps every server stopped, so players do not join an empty world, and
every schedule paused, so no empty world is backed up. The default module
source is recreated by the chart. The servers show `Failed` until their Module
is ready and its GameTemplate exists (`kubectl get modules,gametemplates`).

Then bring back the finished backups. The operator must be stopped while you do
this: it starts a real backup for every Backup that has no status yet.

<!-- drill:restore-backups -->
```sh
kubectl -n gameplane-system scale deployment gameplane-operator --replicas=0
kubectl -n gameplane-system wait --for=delete pod \
  -l app.kubernetes.io/name=gameplane-operator --timeout=120s
kubectl create -f gameplane-backups.json
jq -c '.items[]' gameplane-backups.json | while read -r backup; do
  kubectl patch backup "$(echo "$backup" | jq -r .metadata.name)" \
    -n "$(echo "$backup" | jq -r .metadata.namespace)" \
    --subresource=status --type=merge -p "$(echo "$backup" | jq -c '{status}')"
done
kubectl -n gameplane-system scale deployment gameplane-operator --replicas=1
kubectl -n gameplane-system rollout status deployment/gameplane-operator
```

If a patch fails, repeat it before you start the operator again. Schedules do
not prune these backups later. Delete them yourself when you no longer need
them, which also removes their snapshots.

A recreated GameServer gets a new empty volume
and a new UID, unless a claim named `<server>-data` still exists. The operator
never adopts such a claim on its own: the server stays `Pending` with
`Ready=False` (reason `DataClaimNotOwned`) and the claim is left untouched. To
reuse the retained data, annotate the claim with the server's name (see
[Re-attach retained data](operator-operations.md#re-attach-retained-data));
to start empty, delete or rename the old claim.

### 5. Check access before opening the panel

Before changing any account or credential on an activated database, run
[verify-recovery under the fence](upgrades/per-server-access.md#restore-under-a-fence)
in the private maintenance Pod with the independently retained checkpoint.
Check the live inventory against the recorded identities. A pre-cutover
backup requires the full fenced activation procedure first.

Stop before changing any account or credential if verification fails,
the evidence is stale, or a surviving identity does not match. For a
rebuilt cluster, use only the new-UID procedure below and complete its
full reconciliation before making those changes.

A cluster rebuilt from portable exports has new registration, namespace
and GameServer UIDs. The old checkpoint will fail. Keep access closed.
Recover matching identities from a trusted cluster backup where possible.
Otherwise verify the SQL archive independently and reconcile **every**
changed identity, grant, Block, owner, revocation and template history
against the external records. Require primary administrator review of
replacement assignments. If any difference remains unexplained, stop.
A checkpoint generated from an unchecked restore cannot establish trust.

On the verified working copy, follow steps 3 and 4 of
[database loss and recovery order](panel-recovery.md#database-loss-and-recovery-order)
to reconcile later changes and invalidate restored bearer credentials.
Keep the original evidence. With writers still stopped, record a new
[checkpoint and matching backup](upgrades/per-server-access.md#refresh-the-recovery-checkpoint).
Verify that checkpoint before reopening.

#### Reopen with a verified policy

Run the following verification in the private maintenance environment, using
a protected primary administrator credential. This example uses the [existing local administrator option](upgrades/per-server-access.md#restore-under-a-fence).
Transfer only the verified policy digest to the Helm shell. Keep the full
checkpoint private.

```sh
set -eu
umask 077
/api access-reset verify-recovery --local-admin recovery-admin \
  --checkpoint-file=checkpoint-v2.json < /run/secrets/recovery-admin-password > verified.json
jq -er 'select(.version == 2) | .policy | select(test("^[0-9a-f]{64}$"))' verified.json
```

Release the maintenance mounts. Set `VERIFIED_POLICY` to that digest. Keep the current claim name in
`values.yaml`. Never use `fresh` or scale the Deployment up by hand to leave
maintenance. Keep external traffic fenced through the remaining checks.

```sh
set -euo pipefail
helm upgrade gameplane "${CHART:?set the recorded chart path}" \
  -n gameplane-system -f values.yaml --set api.accessMaintenance=false \
  --set-string "api.accessResetCheckpoint=${VERIFIED_POLICY:?verify recovery first}"
kubectl -n gameplane-system rollout status deployment/gameplane-api --timeout=300s
```

Verify the restored administrator, restricted accounts, denied old credentials,
audit history and each workload's access by UID. For a panel-only loss, finish
[verification](panel-recovery.md#database-loss-and-recovery-order) and reopen
after these checks. For a cluster rebuild, keep ingress closed until step 7.

### 6. Restore the worlds

Which path applies depends on what survived:

- **The Backup objects are back with their status,** from step 4 or from your
  cluster backup. Each Backup still names its snapshot, so use
  [Restore one server](#restore-one-server). This is the only path that brings
  back all volumes of an all-data backup.
- **You kept backup archives.** On the server's Backups tab choose **Upload
  backup** and pick the file. A Gameplane archive is checked against the
  server's game and volumes before anything is replaced.
- **Only the restic repository survived.** Gameplane has no action that adopts
  an existing snapshot. Read the snapshot with the restic CLI on a machine that can reach
  the repository, then upload the result as a plain archive:

  ```sh
  export RESTIC_REPOSITORY=<value of the repo key>
  export RESTIC_PASSWORD=<value of the password key>
  restic snapshots --tag gameplane
  restic restore <snapshot ID> --target ./restored
  tar -C ./restored/data -czf my-game.tar.gz .
  ```

  Gameplane tags its snapshots `gameplane` and sets the snapshot host to
  `gameplane-<old server UID>`. Tags you set on the Backup are kept as well,
  and they are the easiest way to tell servers apart once the old UIDs are
  gone. A primary-only backup stores the data under `/data`. An all-data
  backup stores each volume under `/volumes`. A plain archive restores onto
  the server's primary data volume only, so extra volumes of an all-data
  backup have to be copied back by hand. Uploads are limited by
  `backups.maxUploadSize` (default `20Gi`).

Tag every Backup or schedule with the server's name. It costs nothing and it
is what makes the last path practical.

### 7. Verify and reopen

1. Sign in as an administrator and as a restricted user. Check one allowed and
   one denied action.
2. Start each server (`spec.suspend: false`) and check the world in the game.
   Then resume its schedule.
3. Check that module sources sync, backup destinations are reachable, and
   audit sinks receive events.
4. Run a new backup of every server. Old Backup objects that no longer match
   a snapshot can be deleted.
5. Save a new matching recovery set and reopen ingress. Resume automation
   with the verified Helm values. Record the recovery point and elapsed time
   and compare them with your targets.

## Drills

A runbook that was never run is a guess. At least twice a year, rebuild into a
separate cluster from your real backups and follow this page from step 1.

CI already exercises parts of it on every relevant change, which tells you the
mechanisms work but not that your backups do:

- `TestRestore_RoundTrip` writes a marker to a server volume, backs it up to a
  restic repository, wipes the volume, restores it and compares the bytes.
- `TestPanel_OfflineRecovery` restores a SQLite panel database while a game
  keeps running, and records the recovery time. See
  [automated CI drill](panel-recovery.md#automated-ci-drill-and-measured-results).
- `TestPanel_PostgresPointInTimeRecovery` restores PostgreSQL to a named WAL
  restore point. `TestPanel_PostgresActiveActiveFailover` covers a two-replica
  API across a node loss and a database outage.

`make dr-drill` uses Docker, kind, kubectl, Helm, jq, curl, sha256sum, cmp
and openssl. First it verifies a replacement SQLite claim against the original
checkpoint with the old volume still intact. It then rebuilds the cluster
using the commands on this page, checks the archived bytes and confirms the old
checkpoint fails for the new UIDs. It compares the synthetic administrator,
inventory and audit position before verifying the new checkpoint and reopening
through Helm. The final check compares every restored world file. This fixture
has one administrator, no delegated grants and no sign-ins before recovery.
CI does not run it. It only runs on kind clusters that it creates, because it
deletes a whole cluster. Settings are listed at the top of
[`disaster-recovery-drill.sh`](../deploy/kind/disaster-recovery-drill.sh), and
the times go to `disaster-recovery-report.json`.

A manual drill in December 2026 with v0.6.4 on two and three kind nodes with
node-local storage gave these times. The worlds were about 500 MB or smaller,
so plan for more time with yours.

| Loss | Result | Time to a running server or panel |
|---|---|---|
| Deleted server | world identical | 75 s |
| Lost data volume | world identical | about 60 s |
| Destroyed node, Factorio server | save intact | 73 s |
| Lost panel database | sign-in works | 40 s |
| Whole cluster, rebuilt with this page | panel, both games and extra volumes back | 3 min 24 s |
| Lost backup repository | restore fails, live data untouched | not applicable |
| Damaged backup repository | restore fails and names the file; new backups still report success | not applicable |

None of these covers the loss of a storage system, a particular game's save
format, or a complete rebuild of your cluster. Those are what your own drill
is for.
