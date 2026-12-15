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
   pull Secrets, mod registry keys and tunnel credentials.
5. **Game data backups that leave the cluster.** Give every server you care
   about a BackupSchedule that writes to a repository on other hardware. CSI
   volume snapshots stay inside the storage system, so they do not survive the
   loss of that storage.
6. **An export of the Gameplane objects.** This is the simplest protection
   against cluster loss when you have no etcd backup:

   ```sh
   kubectl get gameservers,backupschedules,modules,modulesources \
     --all-namespaces -o json \
     | jq 'del(.items[].status,
               .items[].metadata.uid,
               .items[].metadata.resourceVersion,
               .items[].metadata.generation,
               .items[].metadata.creationTimestamp,
               .items[].metadata.managedFields,
               .items[].metadata.ownerReferences)' \
     > gameplane-objects.json
   ```

   The export holds each object's `spec` without the fields that only make
   sense in the old cluster. GameTemplates are left out on purpose: the
   operator creates them again from the Modules. A Backup's snapshot ID lives
   in its status, which `kubectl apply` does not restore (see
   [Restore the worlds](#6-restore-the-worlds)).
7. **Recovery targets.** Decide how much panel and game state you can lose
   (RPO) and how long recovery may take (RTO), then check them with a drill.
   Chart defaults are not a promise for either.

For worlds that must survive the loss of both the cluster and the backup
repository, also download a [backup archive](operator-operations.md#backup-archives-download-and-upload)
from time to time and store it elsewhere. An archive is one unencrypted
`.tar.gz` or `.zip` file that holds every server file, including configs that
may contain passwords.

### Back up the panel database

**SQLite (default).** The API is the only writer and its image has no shell,
so stop the API and copy the files from a helper Pod. Never copy only a live
`.db` file: the write-ahead log holds recent changes.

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

## Choose the procedure

```mermaid
flowchart TD
  start["Something is lost"] --> what{"What failed?"}
  what -- "One server's data is wrong or gone" --> world["Restore one server"]
  what -- "Panel database unreachable, lost or corrupt" --> panel["Panel recovery runbook"]
  what -- "A game worker node or pool" --> node["Recover volumes from the former pool"]
  what -- "The backup repository" --> repo["Start a new repository and back up at once"]
  what -- "The whole cluster" --> rebuild["Rebuild in dependency order"]
```

| Loss | Procedure |
| --- | --- |
| One server's data | [Restore one server](#restore-one-server) |
| Panel database or management key | [Panel recovery](panel-recovery.md) |
| A game worker node or pool | [Recovering volumes on a former game worker pool](production-placement.md#recovering-volumes-on-a-former-game-worker-pool) |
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

## Loss of the backup repository

Existing Backup objects still exist in the cluster but their snapshots are
gone, so every restore from them fails. Game data on the PVCs is not affected.

1. Create a new repository and update the repository Secret, or add a new
   backup destination and point the schedules at it.
2. Run a backup of every important server at once. Until it finishes there is
   no recovery point.
3. Delete the Backup objects that pointed at the lost repository, so nobody
   picks one for a restore.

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
`gameplane-games` by hand first. After the install, recreate the Secrets that
live there, such as the backup repository Secrets.

Do not upgrade during a recovery. Restore first, verify, and upgrade later as
a separate change.

### 3. Restore the panel database

**SQLite.** A fresh install has created an empty database. Stop the API, start
the helper Pod from [Back up the panel database](#back-up-the-panel-database),
and replace the files:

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

If you have no database backup, skip this step and create a new administrator
with `bootstrap-admin` as in [first-time setup](install.md#first-time-setup).
Users, roles, share links and audit history are then lost, and server owners
must be assigned again.

If SSO group synchronization demotes the last primary administrator, use a trusted operator session on the API pod and run `/api bootstrap-admin --enable-local-login --username recovery-admin --force --password-stdin` with a new password on protected stdin. This restores local sign-in, clears suspension for that account and invalidates its old sessions. Verify local administration and repair the group mapping before the next SSO login. During an access cutover, follow the [fenced recovery procedure](upgrades/per-server-access.md#before-the-window).

### 4. Restore the Gameplane objects

With an etcd or cluster backup, restore the Gameplane objects and Secrets
through that tool. Without one, apply the export from
[Before anything fails](#before-anything-fails):

```sh
kubectl apply -f gameplane-objects.json
```

The default module source is recreated by the chart. Wait until every Module
is ready and its GameTemplate exists (`kubectl get modules,gametemplates`)
before you rely on the servers. A recreated GameServer gets a new empty volume
and a new UID, unless a claim named `<server>-data` still exists. The operator
never adopts such a claim on its own: the server stays `Pending` with
`Ready=False` (reason `DataClaimNotOwned`) and the claim is left untouched. To
reuse the retained data, annotate the claim with the server's name (see
[Re-attach retained data](operator-operations.md#re-attach-retained-data));
to start empty, delete or rename the old claim. Keep the servers stopped
(`spec.suspend: true`) until their worlds are back, so players do not join an
empty world.

### 5. Check access before opening the panel

An old database backup brings back users, grants and sessions that were
removed after it was taken. Before the API serves traffic, follow steps 3 and
4 of [database loss and recovery order](panel-recovery.md#database-loss-and-recovery-order):
remove stale accounts and grants, and invalidate restored sessions and share
links. On reset-aware releases, verify the independently retained access
checkpoint while ingress is fenced. Reapply the reset if the backup predates
activation. [Access recovery procedure](upgrades/per-server-access.md#restore-under-a-fence)

Start the reset-aware API behind the fence:

```sh
kubectl -n gameplane-system scale deployment gameplane-api --replicas=1
kubectl -n gameplane-system rollout status deployment/gameplane-api
```

Check each server's owner and memberships against the recorded account and
server UIDs in the dashboard. Reconcile any subsequent Blocks, revocations
and template decisions before opening ingress.

### 6. Restore the worlds

Which path applies depends on what survived:

- **The cluster backup restored the Backup objects with their status.** Each
  Backup still names its snapshot, so use [Restore one server](#restore-one-server).
- **You kept backup archives.** On the server's Backups tab choose **Upload
  backup** and pick the file. A Gameplane archive is checked against the
  server's game and volumes before anything is replaced.
- **Only the restic repository survived.** `kubectl apply` cannot bring back a
  Backup's snapshot ID, and Gameplane has no action that adopts an existing
  snapshot. Read the snapshot with the restic CLI on a machine that can reach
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
2. Start each server and check the world in the game.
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

None of these covers the loss of a storage system, a particular game's save
format, or a complete rebuild of your cluster. Those are what your own drill
is for.
