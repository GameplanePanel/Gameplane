# Research: 048 safe multi-volume restore

Planned against master `44cb5c030` (2026-12-25). Code facts are from that commit. Re-checked on master `391a914c` (2026-12-31, after specs 039 and 058 merged, T001): the agent archive worker is unchanged; in `restore_upload.go` the copy Pod's `PodFailed` branch moved to ~line 834, `buildUploadCopyPod` to ~1190 (read-only staging mount at ~1199), the staging size call to `ensureUploadReceiver` ~990, and child objects are now created and deleted through `ensureArchiveChild`/`deleteArchiveChild` (`archive_worker_ownership.go`), which only touch objects this Restore solely controls; the dialog keys `failed_subtitle`, `failed_hint` and `replaces_partial` are unchanged. The open spec 057 stack touches `restore_upload.go` (certificate install only), `operator/cmd/main.go`, `agent/specs.md` and `operator/specs.md` lightly; 048 is built on master.

## Where things stand on master

- **Agent copy worker** (`agent/internal/archive/copy.go`, mode `copy`): `copyVolumes` opens every staged volume and target (`openVolume`), runs `preflightVolumes` for all of them (total-size check, then a per-filesystem replay of usable space from `statfs` `f_bavail`/`f_ffree` plus what clearing each target frees), then calls `replace()` per volume in order: `clearDir` (keeps `lost+found`) and a root-scoped walk that recreates directories, regular files and symlinks. It stops at the first error and returns the names already copied. The F10 preflight half (thread "Fix findings from security re-review", #1211, #4581a1d56, #dd25a608d) is merged. Nothing keeps the old data.
- **Operator** (`operator/internal/controller/restore_upload.go`): `uploadCopy` waits for the fence, takes the spec 049 recovery point when `PreRestoreRecoveryPoint` is on (`reconcileRecoveryPoint`, 049 merged in #1212), moves to `Running`, creates the copy Pod `<restore>-copy` once, and reads its result. On `PodFailed` the Restore fails with "copy failed partway: data on <server> may be partly replaced; the server stays stopped" (`restore_upload.go` ~783) and `failUpload` deletes every upload object, staging claim included (`deleteUploadResources`).
- **Staging claim** `<restore>-staging`: created at receive time with `uploadStagingSize(declaredBytes, sumCapacity(target volumes))` (archive + unpacked content, whole Gi, 1 Gi floor), owned by the Restore (`ensureUploadObject` sets a controller reference), mounted **read-only** at `/staging` in the copy Pod (`buildUploadCopyPod`). The copy Pod mounts each target at `/targets/<logicalName>`, runs as the server's applied user (#836df1066) and is pinned to the targets' node (`targetNodeSelector`).
- **Spec 049 cleanup** (`restore_recovery_point_cleanup.go`): a suspended Job per recovery point, not owned by the Restore, released after `backups.preRestoreRecoveryPoint.keepDays` (flag `--backup-pre-restore-recovery-point-keep-days`, default 7, 0 keeps for good) by `RecoveryPointCleanupReconciler`.
- **Dashboard**: `web/src/components/backups/UploadBackupDialog.tsx` shows `replaces_partial` ("If the copy fails partway, data may be partly replaced and the server stays stopped.") before confirming, and `failed_subtitle` / `failed_hint` after a failed copy (keys in `i18n/locales/en/app.json` ~2439-2523).
- **Audit**: the API audits the upload and the confirmation (`api/internal/handlers/backup_archives_upload.go`). The restore's end is not an audit entry: it reaches users as the `restore.failed` / `restore.succeeded` notification (`api/internal/notify/events.go`) built from the Restore status message.
- **Spec 039** (Baylem, Gameplane #1237, unmerged, 2 512 files): touches `restore_upload.go` (receiver readiness, `ensureUploadObject` drops `controllerutil`), `UploadBackupDialog.tsx` (203 lines) and `i18n/locales/en/app.json`. It does not touch `agent/internal/archive/` or `restore_types.go`.

## R1. The safety copy is taken by the copy worker, inside the same Pod

**Decision**: the copy worker, after `preflightVolumes` and before the first `clearDir`, copies every target's current tree to `/staging/safety/volumes/<name>` with the same root-scoped walk (`replace()`'s walk, run target → staging), then replaces the volumes. One Pod does safety copy, replace and, on an error it can see, the roll-back.

**Why**: the copy Pod is already the only workload on the fenced volumes, already on their node, already the server's user, and already holds both mounts. A separate Job per step would add Pods that each need the fence check and node pinning, for no gain.

**Rejected**: a separate "snapshot" Pod before the copy Pod (more Pods, same mounts); CSI VolumeSnapshots (not on every cluster, OD-1 chose the staging volume).

## R2. A journal on the staging volume makes every step resumable

**Decision**: the worker keeps `/staging/safety/journal.json` (written to a temp file, `fsync`, `rename`, `fsync` of the directory). States per volume: `saving` → `saved` → `replacing` → `replaced`, and on roll-back `restoring` → `restored`. A volume is marked `replacing` before its `clearDir`. The run as a whole is `taking`, `copying`, `rolling-back`, `rolled-back`, `done`.

Roll-back covers every volume in `replacing` or `replaced`; volumes still `saved` were never touched and are skipped. A volume whose safety copy is not `saved` can never be `replacing`, so roll-back never reads a partial safety copy.

**Why**: FR-005 needs a new Pod (or an operator restart) to continue; the Pod's memory is gone after a node loss, the staging volume is not. The termination message stays the outcome report; the journal is the truth when there is no termination message.

## R3. Roll-back when the copy Pod dies

**Decision**: when the copy Pod ends `Failed` without a termination message that says `rolledBack`, or disappears, or its node is gone (Pod `Unknown`/deleted), the operator creates a roll-back Pod `<restore>-rollback-<n>` in a new worker mode `rollback`. It mounts the same volumes, reads the journal and restores every touched volume. Attempts: at most 3, 2 minutes apart (OD-2 A: "a few minutes"), counted in `status.upload.safetyCopy.rollbackAttempts`. The copy Pod itself also rolls back in place when it sees the error (the common case: no new Pod needed).

**When all attempts fail** (OD-2 A): the Restore ends `Failed`, the server stays suspended, the staging claim is **kept**: its owner reference is removed, it gets label `restore.gameplane.local/safety-copy-kept=true` and annotation `restore.gameplane.local/safety-copy-keep-until` (RFC 3339), and the status names it. A new `SafetyCopyCleanupReconciler` (same shape as `RecoveryPointCleanupReconciler`, watching labelled claims) deletes it once that time passes.

**Keep window**: the same setting as spec 049, `backups.preRestoreRecoveryPoint.keepDays` (default 7; 0 keeps the claim until an admin deletes it). OD-2 A names "spec 049's cleanup window", so one setting covers both copies of the old data.

## R4. Staging size

**Decision**: `uploadStagingSize(declared, targets)` becomes `declared + 2 × sum(target capacity)`: the archive, its unpacked content, and the safety copy. Capacity is the upper bound of used data and is all the operator knows at receive time.

The worker also checks, before the safety copy starts, that the staging filesystem's usable blocks and inodes hold the measured used size of every target (the existing `measureTarget` gives allocated blocks and entries). A shortfall fails the restore before any server volume changes (FR-002) with "the temporary upload volume has no room for a safety copy of <volume>".

**Cost**: a server with a 50 Gi data claim now asks for about 100 Gi + archive of staging for the length of the restore. Clusters with tight quotas may refuse the claim; the existing "no storage" error path already covers a claim that cannot be provisioned. The quickstart and docs say so.

## R5. Files the worker cannot read

The copy Pod runs as the server's user. A target file it cannot read (another owner and no read bit, or a directory it cannot list) would make the safety copy incomplete. **Decision**: refuse the restore before any change, naming the first such path (FR-002, spec edge case "never silently skip"). Today such a server restores (removal needs only directory write access), so this is a behaviour change, written to the changelog.

## R6. What the user sees

- `status.message` on a rolled-back failure: "copy of volume <v> failed: <reason>; the server's data was put back as it was; the server stays stopped".
- On a kept safety copy: "copy of volume <v> failed and putting the old data back failed 3 times: <reason>; volumes <list> may be partly replaced; the old data is kept on claim <name> until <date>; the server stays stopped".
- Restore events (`SafetyCopyTaken`, `RolledBack`, `RollbackFailed`, `SafetyCopyKept`, `SafetyCopyRemoved`) and the `restore.failed` notification carry the same text (FR-011, OD-4 A: no new audit entry).
- Dashboard (design first, FR-012): `replaces_partial` becomes "If the copy fails, the old data is put back and the server stays stopped."; the failed screen shows "Old data put back" or, in the kept case, "Data may be partly replaced" plus the kept claim and date. New keys; old keys removed.

## R7. Order with spec 039

039 (#1237) rewrites parts of `restore_upload.go`, `UploadBackupDialog.tsx` and `app.json`; 048 changes the same files. The agent worker (R1-R5) does not overlap. OD-5 C: nothing of 048 is built until 039 merges.

## R8. Tests (sign-off needed before any edit, FR-014)

- **Agent unit**: safety copy then replace; second volume fails → both put back byte-for-byte (contents, modes, symlinks, mtimes, `lost+found` kept); journal resume from each state (`saving`, `replacing`, `replaced`, `restoring`); no room on staging → refused before any `clearDir`; unreadable target file → refused before any change; existing `copy_*_test.go` expectations unchanged unless the brief lists them.
- **Operator envtest**: copy Pod failed with `rolledBack` → Failed with the put-back message, staging deleted; copy Pod failed without it → roll-back Pod, then success; 3 failed roll-backs → claim kept, owner reference removed, label and annotation set, cleanup deletes it after the window; staging size formula.
- **E2E** (`backup-archives` bucket): two-volume server, archive whose second volume does not fit → both volumes unchanged after the restore; kill the copy Pod mid-copy → volume unchanged.
