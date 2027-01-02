# Backup, restore and wipe ownership

## Backup consistency and volume coverage

A successful copy is not necessarily a complete recovery point. Defaults remain
`powerPolicy: preserve` and `volumePolicy: primary-only`: only `<server>-data`
is captured, using the existing quiesce behavior. Explicit opt-in is available on
Backup, BackupSchedule and GameServer's inline backupPolicy through the CRD/API:

```yaml
spec:
  serverRef: {name: my-game}
  repoRef: {name: restic-credentials, key: repo}
  strategy: restic-snapshot
  powerPolicy: stop-copy-restart
  volumePolicy: all-data
  quiesce: true
```

Each Backup resolves to one of these outcomes, with the two policies applied
independently:

```mermaid
flowchart TD
  req["Backup request"] --> strat{"strategy"}
  strat -- "volume-snapshot (CSI)" --> csi["Primary PVC only; stopped and all-data are rejected"]
  strat -- "restic-snapshot" --> pp{"powerPolicy"}
  pp -- "preserve (default)" --> vp{"volumePolicy"}
  pp -- "stop-copy-restart" --> stop["Drain workers, copy, then resume only current intent"]
  vp -- "primary-only (default)" --> prim["Primary data, quiesced if quiesce is true"]
  vp -- "all-data" --> multi["One snapshot of all data roots"]
  multi --> cons{"Source stopped and fully drained?"}
  cons -- yes --> ok["Consistency across included roots"]
  cons -- no --> live["Consistency=False, LiveMultiVolumeCopy"]
  stop --> ok
```

The two policies are independent. CSI (`volume-snapshot`) rejects stopped or
all-data policies; it remains primary-only and offers no cross-volume atomicity.
A preserve/all-data Restic copy captures one snapshot but reports
`Consistency=False/LiveMultiVolumeCopy`, even when primary-game quiesce succeeds.
Only a stopped, fully drained source supports consistency across included roots.
`captureManifest.quiesceOutcome` distinguishes a pod-bound `verified-freeze`
from `flush-only` (writes continue), `unsupported`, and historical hook
success without proof of a freeze. An incomplete or negative checkpoint
reply aborts the capture. Use stopped all-data recovery points for unknown
engines, SQLite saves and multi-volume worlds. The verified live adapter is
Minecraft Java's save-off, save-all flush and save-on sequence qualified
against the 1.21.4 vanilla server in the real-client backup/restore job.
`Completed`/phase and snapshot ID report copy success separately from consistency.

`stop-copy-restart` acquires shared lifecycle ownership, persists original intent
and process identity, requests the existing graceful stop, and waits for zero
replicas, observed workload generation and all selected-claim users to drain.
It never changes `spec.suspend`. The source's planned stop precedes worker binding;
replacements after that binding invalidate the copy. Existing persisted preparation
and copy deadlines remain in force across controller restart. Failed stop/copy or
cancellation revokes authorization and drains workers before release. A grace
backstop may force Kubernetes shutdown; timeout alone is never proof of drainage.
After cleanup, only current allowed power intent resumes: manual suspension,
idle markers and pending restart/wake requests are preserved. A force-deleted
Backup leaves its stop debt on the GameServer; autonomous reconciliation drains
orphan workers and continues the original stop before releasing ownership.
`RecoveryIntervention=True` retains the fence when provenance is missing or a
workload was replaced. Inspect those identities and resolve the conflicting
workload/worker before recovery; deleting an owner marker does not prove safety.
The condition clears after cleanup releases lifecycle ownership and its guards.

`all-data` includes primary data, explicitly classified `data` extra volumes and
active separate loader/mod volumes. Every observed or declared required claim
must be classified and have a stable identity. Unknown or retained unmounted
claims reject admission rather than silently reporting a complete backup.
Declare genuinely reconstructible extra volumes `backupRole: rebuildable`;
these are excluded and reported as recovery prerequisites. Optional excluded
claims may be absent on the target; recovery never mounts or overwrites them.
Reconstruction remains an administrator/module responsibility and is not verified
by copy success. Suspend a recovery target until its prerequisites are prepared
if starting the game would otherwise be unsafe.

A v2 `status.captureManifest` pins template digest/name, selected game version,
claim names/UIDs, logical identities, original paths and exact disjoint
`/volumes/<logical-name>` archive roots. A single Restic invocation receives an
explicit argument per included root, mounted read-only; nested game mounts never
alias one another in the archive. The API and existing coverage rows expose
included/excluded volumes, roots and prerequisites. Captures keep that metadata
across later template changes.

For an all-data backup, inspect `status.captureManifest.runtime` alongside the
volume list. `image` is the game container's image reference and `imageID` is
the identifier reported by the container runtime. The operator retains the
last observed writer for a stopped server. If the Pod disappears before the
operator can confirm which game container terminated, a stopped backup keeps
only a matching immutable image pin. A mutable image remains unknown in that
case. A newly installed operator may have no observation for a server that
was already stopped. `gameBuild` identifies
the installed game when the primary volume provides build evidence.
[Module build evidence](module-authoring.md#installed-game-build)

Restore reports `status.recoveryPlan.runtimeCompatibility`. A known image or
game-build mismatch stops the copy before it writes. `Verified` requires
matching image evidence and matching installed builds. `Unknown` means that
evidence is incomplete, as with older backups, a blank clone, or a mutable
image tag on a stopped target. Such restores can still copy files. An installer
can also change the build at the next boot. Use the restored-world canary
to check the build that actually opens the world before approving a rollout.
[Restored-world canary](template-rollouts.md)

To reproduce a build, retain the pinned image and the exact server artifact or
Steam depot manifests the installer supports, together with its configuration.
Disable updates on boot before starting the recovered server. If the installer
only serves the latest build, keep the source suspended and retain its backup
and PVCs. Restore onto a dedicated, suspended GameServer with newly provisioned
claims. Take a copy of that clone before testing a newer build, and record the
observed build, save/load results and migration decision before directing
players to it. A blank clone can receive data while compatibility is unknown.

V2 restore preflights the saved manifest against an existing target before
stopping it or creating a writer. Same-server recovery requires original claim
UIDs; another existing server must match the exact logical layout, template digest
and selected version, and its target claim UIDs are pinned. Missing/replaced
included claims, changed paths, duplicate/traversing roots or missing/downgraded
all-data metadata fail visibly without suspension or destructive work. A prepared
restore Pod mounts only validated included roots; after readiness the operator
revalidates the mapping, claim UIDs and PVC protection before issuing a Pod-bound,
expiring authorization. Retries need their own authorization. Only those explicit
roots receive `--delete`/`--include`; excluded roots are untouched. V2 restore
uses the lifecycle guard to stop without changing user suspend intent. Success
releases the guard and preserves current suspend/idle/restart intent; failed or
cancelled writes leave the target suspended for inspection.

Restic backup and restore workers run as the server's applied user and group.
With no applied user (image default) or root, they run as UID and GID 65532,
even when the server has a group. A user without a group gets its own UID as
primary group. Their filesystem group is the one the server last applied. A
server that never started uses its override, else the template's
`security.fsGroup`. A server created before these settings were recorded uses
the template's current value, so a template change can alter it. With no
filesystem group they use 65532. Source files must be readable by that
identity; restore requires writable existing files and writable/searchable
parent directories on every included claim. A successful backup does not prove
that an in-place restore can overwrite existing files. Configure ownership,
group permissions or ACLs for the worker before recovery. `fsGroup` relies on the
storage driver applying ownership; hostPath-based provisioners may not do so.
For example, a root-owned mode-0644 file remains unwritable to this worker even
when its parent directory is writable. Game containers may use other UIDs when
their storage permissions provide the required access. Permission failures are
reported as failed restores and leave the target suspended; recovery does not
elevate worker privileges or bypass filesystem permissions.

Legacy primary-only snapshots retain `/data` restore semantics. Missing historical
metadata or `LegacyUnknown` never receives fabricated coverage. All-data archives
cannot downgrade into that legacy path. Inspect original module/server settings
and recover uncovered volumes separately before using an old primary-only copy.

## Shared operation ownership

Gameplane serializes these operations per GameServer. All backups participate,
including backups with `quiesce: false` and CSI VolumeSnapshots. A held operation
also defers idle sleep/wake, restart, and pod-template rollout. Requests remain
pending and reconciliation resumes after the operation's cleanup completes.

Initial source admission waits within the prepared worker's persisted preparation
budget. CSI captures and older Jobs use a separate two-minute startup deadline,
recorded only after lifecycle ownership when the workload or its live source Pod
is unavailable. Queue time does not spend either budget, and operator restarts do
not extend them. Expiry fails the Backup and runs normal cleanup to release its
owner and workload fence. Prepared source identity and outstanding worker or
save-on obligations retain their existing safety checks.

Only one backup or recovery-point Job at a time prepares a given repository, in
any namespace. Two `restic init` runs against one empty repository can damage it.
A Backup that waits shows "waiting for another backup to finish preparing the
same repository" on its `CaptureReady` condition; a Restore shows it on
`RecoveryPoint`. Repositories are matched by the Secret's `repo` value.

The GameServer annotation `operations.gameplane.local/owner` identifies the
operation kind, name, UID, admitted generation and target UID. A wipe is identified
by the GameServer UID and its request token. The existing backup, restore and wipe
owner annotations remain compatibility markers. A `recovery` array identifies
older owners whose workers or quiesce obligations must be cleaned up first.

Deleting an operation requests cleanup. The operator cancels Restic Jobs with
foreground deletion and waits for live and terminating worker pods to drain.
If a live Backup with `powerPolicy: preserve` disappears while autosave is paused,
the GameServer continues recovery on its own, including after an operator restart.
It uses the deleted Backup's UID to revoke worker authorization and drain its
workers. It then retries save-on for the original game process until the agent
confirms the resume or the operator verifies that the process exited.

The GameServer reports unresolved cleanup in its `RecoveryIntervention`
condition. If the agent is unreachable, restoring connectivity lets the operator
retry save-on. The GameServer keeps the workload fence and current power intent
even after the Backup's ten-minute deletion retry expires.

CSI cancellation or expiry first invalidates the capture, then allows save-on
independently of driver reclamation. A late-ready aborted capture remains unrestorable.

If an operation waits unexpectedly, inspect the referenced Backup/Restore, its
conditions, Jobs and worker pods. Resolve terminating workers, repository failures
or agent connectivity before retrying. Removing owner annotations or force-removing
finalizers cannot establish that a worker has stopped. A failed or canceled restore
leaves its target suspended for inspection.

Finished backup, restore and recovery-point Jobs are deleted ten minutes after
the operator has recorded the result, so their pods stop holding the data volume
claim. Read worker pod logs before then. Backup and Restore status is kept.

Before upgrading from agents with only the v1 backup endpoint, let active live
backups finish and check their `Unquiesced` condition. The new operator checks
for v2 support before starting a new pause. If an upgrade interrupts an existing
pause, the operator retains the owner until it receives a verified resume or
observes the original process exit. An older agent cannot supply that acknowledgment.

Upgrades recognize existing owner annotations and import backup recovery lineage.
If that legacy record lacks the original Pod UID, cleanup cannot safely address
save-on to a running Pod. Its owner remains held until an uncached read proves
the game Pod absent or terminal and not terminating. An available agent or a
replacement Pod does not establish this proof; no unbound save-on is sent.
Already-running legacy quiesced copies continue being observed until their workers
finish and cleanup succeeds. Legacy raw workers also block new admission. Conflicting
legacy guards fail closed until their existing operations finish cleanup. Keep a
single active operator version during upgrade; older binaries do not honor the
shared owner. CSI abort reclamation adds cluster-scoped delete permission for
VolumeSnapshotContents; runtime checks restrict it to recorded, UID-verified
contents with `Delete` policy.

CSI restores create a new target and reserve it for the Restore. Initial startup
is allowed under that reservation so storage using WaitForFirstConsumer can bind.
Choose a target whose `<server>-data` PVC name is free. If a PVC already uses
that name, the Restore reports the claim name and UID and leaves it untouched.
Successful restores record the bound PVC's UID, volume and source snapshot in
the Restore's Completed condition.
Other operations wait until the restore completes. Existing data-PVC restores
continue to require an observed stopped workload and drained writers.

For panel restores, the requesting account owns the new CSI server. Select an
unused name and check the intended template, content, schedule and destination
at the new placement. The source's memberships, capture opt-in, pending pack
backup and schedule approvals do not transfer. If the source still uses raw
mod environment overrides, migrate its selections before restoring. Inspect
the Restore status and the new server's data before enabling capture.


If initial startup fails or the Restore is deleted, cleanup first retires its
startup permission and suspends the target. The operation remains held until the
StatefulSet has observed zero replicas and every live or terminating game/PVC
writer has drained. Recovery of a force-deleted Restore applies the same check
before a successor can proceed, preserving the existing pod template while
requesting zero replicas. A successful Restore leaves its initial workload running.

Stopped-source proof, bounded copy preparation and CSI invalidation build on this
ownership boundary. For staged template adoption, see
[Adopting template updates](template-rollouts.md).

A live Restic backup with `quiesce: true` runs in this order. The worker is
prepared before saving is disabled, and save-on is sent only after the worker drains:

```mermaid
sequenceDiagram
  participant Op as Operator
  participant Wk as Restic worker Job
  participant Ag as Agent in game pod
  participant Repo as Restic repository
  Op->>Wk: Create Job, schedule, pull image, mount source, validate repository
  Wk-->>Op: Ready
  Op->>Ag: Pod-bound quiesce (save-off, save-all flush)
  Ag-->>Op: Quiesced
  Wk->>Repo: Copy included /volumes roots (expiring, pod-bound authorization)
  Wk-->>Op: Copy finished, worker drained
  Op->>Ag: Unquiesce (save-on)
```

## Backup preparation and capture budgets

Restic workers now schedule, pull their image, mount the source and validate the
repository before the agent is asked to disable saving. A Ready worker waits for
an expiring authorization bound to its pod UID, Backup UID and observed source.
The preferred node is the game's current node; `operator.backupHardSameNode: true`
makes that placement mandatory. Source tolerations and `operator.backupResources`
apply to preparation and copy containers. Stopped sources leave node selection
to the scheduler and volume affinity.

When the source StatefulSet requests a running workload, initial preparation
waits for its owned pod to be created and assigned a node before binding the
worker to that source. This wait uses the preparation budget and does not disable
saving. A pod or node replacement after binding still fails the copy. Raw backups
of intentionally stopped workloads remain eligible without a source pod.

Temporary Kubernetes source-read failures allow retries within the backup's
existing deadline. An unsuccessful source/readiness check revokes the start
token until the operator can verify the source again. Revocation can take time
to reach a worker and does not stop an already running copy, so lifecycle
ownership and save-on obligations remain until worker drain is confirmed.

The install settings are `operator.backupPreparationTimeout: 10m`,
`operator.backupQuiesceTimeout: 5m`, and `operator.backupCSICaptureTimeout: 10m`.
Equivalent operator flags use kebab-case names. The recorded deadlines remain
fixed across restarts or later configuration edits. The Restic copy budget
starts when the operator submits the Job. Restic uses the remaining
Job time for raw and already-stopped copies, for an acknowledged flush-only
checkpoint, and when the first pause attempt explicitly reports unsupported.
If saving is paused or the pause acknowledgement is lost, the shorter freeze
limit also applies. Copies already authorized before upgrading keep their
original cutoff.

Preparation failure leaves saving enabled. Quiesce expiry marks the copy failed,
revokes authorization and cancels its Job. Saving is restored only after all
live or terminating workers have stopped. The worker itself also stops Restic
at the token deadline (TERM, then KILL after five seconds), including when the
operator is unavailable. This bounds copying; save-on still requires the operator
and agent to recover. `CaptureReady` describes preparation/authorization or a
pending drain. Resolve stuck mounts, node failures or terminating workers before
retrying; removing owner annotations is not proof that copying stopped.

Custom Restic images must provide the restic CLI (including `snapshots --retry-lock`),
POSIX `/bin/sh`, `date +%s`, `cat`, `touch`, `sleep`, and `timeout -s TERM -k 5`.
The pinned `restic/restic:0.20.0` release uses Alpine/BusyBox and supports this
contract. The gate runs under the existing non-root, read-only-root-filesystem
security context. Node/operator clocks must be synchronized for absolute token
expiry. No worker receives Kubernetes API credentials.

CSI expiry and Backup deletion invalidate an incomplete capture before save-on.
The `snapshot-aborted` marker is terminal even if a delayed driver later reports
readiness. Normal restore and new raw GameServer PVC references reject such
captures. `SnapshotCleaned` reports reclamation progress and records snapshot
and content names/UIDs; `Retain` content and unverified replacements require
administrator action. A slow driver can keep Backup deletion pending for storage
cleanup after saving and game ownership have already been restored. Inspect the
condition/event identities before deleting retained storage manually. Existing
PVCs remain usable after source Backup retention; administrator-managed external
snapshots keep their direct-CRD behavior.

## Scheduled backup retention and provenance

A `BackupSchedule` only prunes Backups it can prove it created for the server
that exists now. When it fires, it records the schedule's UID and the
GameServer's UID in the Backup's immutable `spec.origin`. Retention and
`concurrencyPolicy: Replace` act only on Backups whose origin matches the live
schedule and server. Deleting a server or schedule and creating a new one with
the same name therefore never deletes, forgets or cancels the old one's
Backups.

Retention counts a Backup only once it is a usable restore point: `Succeeded`
with a `status.completionTime` and a `status.snapshotID` (and, for CSI
snapshots, a bound `status.volumeSnapshotContentName`). A Backup missing any of
these, such as one still waiting for its Restic summary, does not take a keep
slot, so the previous usable snapshot stays until a newer one has its ID. A
scheduled Backup whose server was replaced before its capture started fails
instead of capturing the new server.

Backups created before this change, manual Backups and a predecessor's Backups
have no matching origin and are never pruned automatically. To find them:

```sh
# Backups of one schedule
kubectl get backups -n <namespace> -l gameplane.local/backup-schedule=<schedule> \
  -o custom-columns=NAME:.metadata.name,SCHEDULE_UID:.spec.origin.scheduleUID,SERVER_UID:.spec.origin.serverUID,SNAPSHOT:.status.snapshotID,DONE:.status.completionTime
# Every Backup in the namespace, including manual ones without the schedule label
kubectl get backups -n <namespace> \
  -o custom-columns=NAME:.metadata.name,SCHEDULE:.metadata.labels.gameplane\.local/backup-schedule,SCHEDULE_UID:.spec.origin.scheduleUID,SERVER_UID:.spec.origin.serverUID,SNAPSHOT:.status.snapshotID,DONE:.status.completionTime
kubectl get backupschedule <schedule> -n <namespace> -o jsonpath='{.metadata.uid}{"\n"}'
kubectl get gameserver <server> -n <namespace> -o jsonpath='{.metadata.uid}{"\n"}'
```

Rows with an empty or different `SCHEDULE_UID` or `SERVER_UID` are outside
automatic retention. Check that the snapshot is one you no longer need (for
example with `restic snapshots` against the Backup's repository) and that no
Restore references it, then retire it with `kubectl delete backup <name> -n
<namespace>`. Deleting a restic Backup also forgets its snapshot in the
repository the Backup itself names.

Rolling the operator back to a release without `spec.origin` brings back the
old name-based behaviour: its retention and `concurrencyPolicy: Replace` select
Backups by the schedule label alone and can delete, and forget the snapshots
of, a predecessor's Backups. Before such a rollback, use the listings above to
find Backups whose origin does not match the live schedule and server, and
note their snapshot IDs or move the ones you must keep out of the schedule's
reach (for example by removing their `gameplane.local/backup-schedule` label).
Roll the operator back together with its CRDs: an older operator does not
know `spec.origin`, so its updates to a scheduled Backup would drop the field
and the apiserver would refuse them, leaving such a Backup unable to finish
deletion.

## Backup archives: download and upload

Spec 041 (`specs/041-downloadable-backup-archives/`) lets a user take a finished
restic backup out of Gameplane as one file, and restore a server from a file.
Restic stays the only store: no archive is kept in the cluster, and an upload is
written straight into the server, not saved as a backup.

**Download.** On the server's Backups tab or the Backups page, choose
**Download** on a finished backup, then `.tar.gz` (the default) or `.zip`. The archive holds every
captured volume under its own folder and a `gameplane-backup.json` manifest
(server, namespace, template and revision, game version, capture time, restic
snapshot ID, Gameplane version). The archive is a plain, unencrypted file and
holds every server file, including configs that may contain passwords.
Download requires `backups.view` and `backups.download` on the source server UID.
The historical `backups:read` grant retains its covered archive access. Snapshot (CSI) backups
cannot be downloaded; they stay inside the storage system.

The download streams from a worker Pod that the operator starts for each
download (a `BackupExport`). The panel never holds the archive in memory. At most
`backups.maxConcurrentExports` (default 3) run per namespace, and each lasts at
most `backups.exportTTL` (default 1h). If a backup is deleted or pruned during a
download, or the worker fails, the browser gets a broken transfer rather than a
file that looks complete.

**Upload and restore.** On the Backups tab choose **Upload backup** and pick a
`.tar.gz` or `.zip` file. Staging requires `restores.view` and `restores.upload` on
the destination server UID. A Gameplane archive is checked
against the server: the game and template must match, and every volume the
server uses must be present. A plain archive (for example a world copied from
another host) needs you to confirm the game, and Gameplane then cannot check its
contents beyond the safety checks. When every file of a plain archive sits in
one folder (a zipped `world` folder, for example), the review step names that
folder and asks where the files go: keep the folder on the data volume, or use
only its contents. Nothing is chosen for you. Warnings (an older game version, or zip file
permissions reset to the server's defaults) appear before you confirm.

The API waits up to two minutes for a ready receiver before sending the file.
During `Receiving`, an empty `status.upload.receiverService` means there is
no ready upload route yet. Check the staging claim, the `<restore>-receive`
pod and its Service selector. Failure at this stage does not stop the server.

The file is received onto a temporary staging volume and unpacked there. Nothing
on the server changes until the checks pass and a user with `restores.view`
and `restores.applyExisting` confirms the reviewed Restore UID and generation.
A different operator can perform this step. Confirmation must
come within 30 minutes of the upload, or the restore fails. Only then is the
server stopped and its data replaced from the staging volume. The staging volume
is deleted when the restore ends, on success or failure, unless it holds the
only copy of the server's old data (see below).

Operator notes:

- The staging PVC uses `backups.uploadStagingStorageClass`. Empty uses the
  cluster's default StorageClass. With neither, uploads are refused before the
  server stops, and the message names this value.
- `backups.maxUploadSize` (default `20Gi`) caps an upload. Larger files are
  refused as soon as the upload starts, and nothing is stored.
- With recovery points enabled, an archive restore first uses the server's
  backup policy, then a usable namespace destination for an unpinned server.
  If neither is available, the upload can continue and the `RecoveryPoint`
  condition records the omission. A missing or replaced pinned repository
  stops the restore. [Restoring one server](disaster-recovery.md#restore-one-server)
  explains how the destination differs for stored Restic backups.
- The upload workers run as the server's user, so that the copy also works on
  storage that ignores `fsGroup`. If that user changes between the upload and
  the copy, the restore fails without changing data; upload the archive again.
- Before the final copy changes any server volume, the copy worker copies every
  volume's current files onto the staging volume (`/safety/volumes/<name>`,
  with a journal in `/safety/journal.json`). If the copy then fails, it puts
  the old files back on every volume it touched; the restore ends Failed with
  "the server's data was put back as it was" and the server stays stopped. If
  the copy Pod itself dies, the operator starts `<restore>-rollback-<n>` Pods,
  up to 3, 2 minutes apart, that do the same from the journal.
- The staging volume is therefore sized for the archive plus twice the server
  volumes' capacity (the unpacked archive and the safety copy), and a restore
  takes about twice as long as a plain copy. A storage quota that refuses that
  claim refuses the upload before the server stops.
- A server whose volumes hold a file or folder the server's own user cannot
  read cannot be restored from an upload: the safety copy would be incomplete,
  so the restore fails before any change and names the entry. Fix its
  permissions and upload again. Named pipes on a volume are kept; Unix sockets
  are not copied, since they mean nothing without the process that opened them.
- If putting the old data back fails 3 times, the restore ends Failed, the
  server stays stopped, the message says its volumes may be partly replaced,
  and the staging claim is kept with the old data: it loses its owner, gets the
  label `restore.gameplane.local/safety-copy-kept=true`, and is deleted after
  `backups.preRestoreRecoveryPoint.keepDays` (annotation
  `restore.gameplane.local/safety-copy-keep-until`; `0` keeps it until you
  delete it). To recover by hand, keep the server stopped and mount the claim
  in a Pod with the server's volumes. In `/safety/journal.json`, the volumes
  marked `Replacing`, `Replaced` or `Restoring` may be changed; check that each
  has its folder `/safety/volumes/<name>`, empty the volume (keep
  `lost+found`), then copy the folder back with modes and times kept (for
  example `cp -a /safety/volumes/<name>/. /volume/`). Volumes marked `Saved`
  were not changed and need no copy. Deleting the Restore while
  its copy is running waits until the copy, or putting the old data back,
  ends; the Restore goes after that. The message names the recovery point
  too, if one was taken.
- Unsafe archives are rejected with a plain reason, and nothing is written to a
  server. The checks refuse absolute paths, `..` names, links that point outside
  the data folder, device files, truncated or oversized content, and archives
  whose manifest format is newer than this Gameplane. An archive downloaded from
  Gameplane keeps the absolute links its server had; in any other archive an
  absolute link is refused.

Helm values: `backups.maxUploadSize`, `backups.uploadStagingStorageClass`,
`backups.maxConcurrentExports`, `backups.exportTTL`,
`backups.preRestoreRecoveryPoint.enabled` (default `true`),
`backups.preRestoreRecoveryPoint.keepDays` (default `7`, `0` keeps them).
Operator flags: `--backup-upload-staging-storage-class`, `--backup-export-ttl`,
`--backup-pre-restore-recovery-point`,
`--backup-pre-restore-recovery-point-keep-days`. The BackupExport
CRD is `backupexports.gameplane.local` (short name `bkx`); see
`operator/specs.md` and `api/specs.md` for the contracts.

## Re-attach retained data

A GameServer controls its `<server>-data` claim, and deleting the server lets
Kubernetes garbage-collect that claim. A claim that survives (the server was
deleted with `--cascade=orphan`, the claim was created by hand, or a tool
restored it) has no controller. The operator does not adopt it silently,
because adoption would make the claim disappear with the server.

When you create a GameServer named `smp` and an unowned `smp-data` already
exists, the server stays `Pending`. Its `Ready` condition is `False` with
reason `DataClaimNotOwned`, a Warning event of the same reason names the
claim, and the operator leaves the claim unchanged. Choose one:

- Reuse the data. Annotate the claim with the exact server name, then wait up
  to 15 seconds:

  ```sh
  kubectl annotate pvc smp-data gameplane.local/reattach-to=smp
  ```

  The operator makes the server the claim's controller and emits a
  `DataClaimReattached` event. From then on the claim is deleted with the
  server again. A value that names another server is refused; so is a claim
  controlled by another owner or already being deleted.
- Start empty. Delete or rename the old claim.

The claim keeps its original size and storage class; the server's
`spec.storage` is not applied to an existing claim. Servers created by a
volume-snapshot Restore are unaffected: they follow the Restore's own claim
checks.
