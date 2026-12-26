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
| Panel state: users, password hashes, roles and grants, sessions, share links, settings, audit history | The API database. SQLite on the `gameplane-api-data` PVC by default, or your PostgreSQL server | A database backup you take yourself. Gameplane does not back up its own database. |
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
2. **A panel database backup, on a schedule.** See
   [Back up the panel database](#back-up-the-panel-database) below.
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
   old server, and a server applied with it stays `Failed` with
   `read pinned template snapshot: ... not found`. If you already have an
   export that contains it, remove it with
   `kubectl annotate gameserver <name> gameplane.local/effective-template-revision-`.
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
   in use, and set it as `dns.clusterID` in your values file:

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

**SQLite (default).** The API is the only writer and its image has no shell,
so stop the API and copy the files from a helper Pod. Never copy only a live
`.db` file: the write-ahead log holds recent changes.

<!-- drill:backup-panel -->
```sh
kubectl -n gameplane-system scale deployment gameplane-api --replicas=0
kubectl -n gameplane-system wait --for=delete pod \
  -l app.kubernetes.io/name=gameplane-api --timeout=120s

kubectl -n gameplane-system apply -f - <<'EOF'
apiVersion: v1
kind: Pod
metadata:
  name: panel-db-copy
spec:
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
      persistentVolumeClaim: { claimName: gameplane-api-data }
EOF
kubectl -n gameplane-system wait --for=condition=Ready pod/panel-db-copy --timeout=120s

kubectl -n gameplane-system exec panel-db-copy -- \
  tar -C /data -cf - . > panel-data-$(date -u +%Y%m%dT%H%M%SZ).tar
kubectl -n gameplane-system delete pod panel-db-copy
kubectl -n gameplane-system scale deployment gameplane-api --replicas=1
```

The archive holds `gameplane.db` and its `-wal` and `-shm` files. The panel is
unavailable while the API is stopped. Running games and the operator are not
affected. If you set `api.storage.existingClaim`, use that claim name. A
storage-level snapshot of the PVC taken while the API is stopped is an equally
valid backup.

**PostgreSQL.** Backup, point-in-time recovery and failover belong to your
database platform. Schedule base backups with WAL retention and test them. See
[PostgreSQL physical recovery](panel-recovery.md#postgresql-physical-recovery).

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

Before a restic restore writes to the server's volume, Gameplane takes a restic
snapshot of the data that is there now and waits for it to finish. This
recovery point goes into the same repository as the backup and is tagged
`gameplane-pre-restore`; its ID is in the Restore's `status.preRestoreSnapshot`.
Expect the restore to take longer and the repository to grow by that snapshot.
The repository credentials must allow writing: a restore from a repository you
can only read (an imported repository, a read-only key) stops at the recovery
point. If the recovery point fails, the restore does not start, nothing is
changed and the server stays stopped. A restore from an uploaded archive takes a recovery point
too: into the server's own backup repository when its backup policy names one
(`spec.backupPolicy.repoRef`, a Secret with `repo` and `password`), else into
the namespace's backup destination. With neither it runs without one, and the
Restore's `RecoveryPoint` condition says so. CSI volume snapshot restores never take one: they create a new server.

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

A restore that fails during the final copy can still leave the data partly
replaced. The server then stays stopped and the Restore's message names the
recovery point, so you can restore that snapshot with restic from the same
repository. Check the data before you start the server.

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

With node-local storage (`local-path` and similar) a destroyed node takes its
volumes with it. With network storage the volumes survive and the Pods move
once the old node is removed, so stop after step 1.

1. Make sure the machine will not come back, then remove it:
   `kubectl delete node <node>`. Pods that ran there are removed within a few
   minutes. Until then the panel can still show their servers as starting.
2. A server whose new Pod stays `Pending` with
   `didn't match PersistentVolume's node affinity` has lost its volume. Save it
   with the export command, delete it, and follow
   [Restore a deleted server or a lost volume](#restore-a-deleted-server-or-a-lost-volume).
   The old PersistentVolumes stay `Released` because their node can no longer
   clean them; delete them with `kubectl delete pv <name>`.
3. If the panel database was on that node, stop the API, wait until its old Pod
   is gone, and only then replace the claim. Helm does not recreate a claim
   that is still `Terminating`:

   ```sh
   kubectl -n gameplane-system scale deployment gameplane-api --replicas=0
   kubectl -n gameplane-system wait --for=delete pod \
     -l app.kubernetes.io/name=gameplane-api --timeout=300s
   kubectl -n gameplane-system delete pvc gameplane-api-data
   ```

   Run the same `helm upgrade` you installed with to create the claim again,
   then [restore the panel database](#3-restore-the-panel-database).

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

Create the release namespace and the Secrets the panel needs at startup (for
example the PostgreSQL DSN, the OIDC client secret and `gameplane-tls`). Then
install the **same chart version** with the saved values file:

```sh
helm upgrade --install gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version <the version you recorded> \
  --namespace gameplane-system --create-namespace \
  -f values.yaml
```

The chart creates the games namespace itself, so do not create
`gameplane-games` by hand first. After the install, bring back the Secrets that
live there and the credentials entered in the dashboard:

<!-- drill:restore-secrets -->
```sh
kubectl apply -f gameplane-secrets.json
```

If the cluster published DNS records, `dns.clusterID` in the values file must
hold the old identity **before** this install. With another identity Gameplane
leaves the existing records alone and cannot update them. If you did not save
it, read it at the DNS provider: it is the `cluster=` value of a
`_gameplane-owner.<hostname>` TXT record. The chart creates the DNS namespaces,
so bring their Secrets back after the install:

```sh
kubectl apply -f gameplane-dns-secrets.json
```

If the release was already installed with another identity, set `dns.clusterID`
to the old one, delete the ConfigMap `gameplane-dns-identity`, and run the
install again.

Do not upgrade during a recovery. Restore first, verify, and upgrade later as
a separate change.

### 3. Restore the panel database

**SQLite.** A fresh install has created an empty database. Stop the API, start
the helper Pod from [Back up the panel database](#back-up-the-panel-database),
and replace the files:

<!-- drill:restore-panel -->
```sh
kubectl -n gameplane-system scale deployment gameplane-api --replicas=0
# start the panel-db-copy Pod as shown above, then:
kubectl -n gameplane-system exec panel-db-copy -- \
  sh -c 'rm -f /data/gameplane.db /data/gameplane.db-wal /data/gameplane.db-shm'
kubectl -n gameplane-system exec -i panel-db-copy -- \
  tar -C /data -xf - < panel-data-<timestamp>.tar
kubectl -n gameplane-system delete pod panel-db-copy
```

Keep the API stopped until step 5.

**PostgreSQL.** Restore the database on your platform, fence the old primary,
and keep every API replica stopped. Follow
[PostgreSQL physical recovery](panel-recovery.md#postgresql-physical-recovery).

**The bundled database.** Install CloudNativePG first, then the release, and
follow [Restore](panel-recovery.md#restore) with `BACKUP=s3:latest`. The
backups on the volume `gameplane-db-backups` went with the cluster, so this
needs the S3 copy and its `RESTIC_PASSWORD`.

If you have no database backup, skip this step and create a new administrator
with `bootstrap-admin` as in [first-time setup](install.md#first-time-setup).
Users, roles, share links and audit history are then lost, and server owners
must be assigned again.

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

An old database backup brings back users, grants and sessions that were
removed after it was taken. Before the API serves traffic, follow steps 3 and
4 of [database loss and recovery order](panel-recovery.md#database-loss-and-recovery-order):
remove stale accounts and grants, and invalidate restored sessions and share
links. Then start the API:

```sh
kubectl -n gameplane-system scale deployment gameplane-api --replicas=1
kubectl -n gameplane-system rollout status deployment/gameplane-api
```

The panel links servers to owners and collaborators by user ID. Check each
server's owner in the dashboard after the objects and the database are both
back.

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
5. Record the recovery point you reached and the time it took, and compare
   them with your targets.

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

`make dr-drill` rehearses the loss of a whole cluster on your machine. It needs
Docker, kind, kubectl, Helm, jq, curl and openssl. It builds a kind cluster with a test
world, runs the commands of this page to protect it, deletes the cluster,
rebuilds from what was kept outside, and compares every restored file. The
commands come from this page itself, so the drill fails when a step here no
longer works. CI does not run it. Settings are listed at the top of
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
