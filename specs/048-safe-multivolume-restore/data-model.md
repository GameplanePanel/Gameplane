# Data model: 048 safe multi-volume restore

## Restore status (CRD, `operator/api/v1alpha1/restore_types.go`)

New optional field `status.upload.safetyCopy` (`RestoreSafetyCopyStatus`). Absent on restores that never reached the copy.

| Field | Type | Meaning |
|---|---|---|
| `phase` | enum `Taking`, `Copying`, `RollingBack`, `RolledBack`, `Kept`, `Lost`, `Removed` | Where the safety copy is. `Removed` after a successful restore or a copy that failed before any volume changed (the server is then started again, FR-002). `Lost` when putting the old data back failed and the staging claim holding it is gone. |
| `volumes` | `[]SafetyCopyVolume` (max 5) | One entry per target volume. |
| `volumes[].name` | string | Logical volume name (`primary`, extra volume names). |
| `volumes[].state` | enum `Saving`, `Saved`, `Replacing`, `Replaced`, `Restoring`, `Restored` | Mirror of the worker journal (research R2). |
| `rollbackAttempts` | int32 (0-3) | Roll-back Pods started by the operator. The copy Pod's own in-place roll-back is not counted. |
| `lastRollbackError` | string (max 1024) | Last roll-back failure, truncated like `copyResult.Error`. |
| `keptClaimName` | string | Set only when `phase: Kept`: the staging claim holding the old data. |
| `keepUntil` | `metav1.Time` | When the kept claim is deleted; absent when the keep window is 0 (kept until an admin deletes it). |

The mirror is written by the operator from the worker's termination message (or the journal summary the roll-back Pod reports). The journal on the staging volume stays the source of truth when the two differ.

`status.upload.stagingClaimName` keeps its meaning; its comment changes from "deleted when the restore ends" to "deleted when the restore ends, unless the safety copy is kept (spec 048)".

## Kept staging claim (PVC)

| Item | Value |
|---|---|
| Owner reference | removed, so deleting the Restore does not delete it |
| Label | `restore.gameplane.local/safety-copy-kept: "true"` |
| Annotations | `restore.gameplane.local/safety-copy-keep-until` (RFC 3339 UTC, absent when kept for good), `restore.gameplane.local/restore-name`, `restore.gameplane.local/restore-uid` (same keys as spec 049) |
| Contents | `/safety/volumes/<name>/` per volume, `/safety/journal.json`, plus the upload as staged |

## Worker journal (`/staging/safety/journal.json`)

See `contracts/copy-worker.md`.

## Settings

No new Helm value. The keep window is `backups.preRestoreRecoveryPoint.keepDays` (spec 049; flag `--backup-pre-restore-recovery-point-keep-days`). Staging size grows to archive + 2 × target capacity (research R4); `backups.uploadStagingStorageClass` is unchanged.
