# Feature Specification: Restore recovery point and self-contained restores

**Feature**: `049-restore-safety-backup`
**Status**: Draft; decisions OD-1 to OD-5 settled by the maintainer on 2026-12-01; OD-4's repository order (own repository first, then namespace) is the maintainer's recommended option, being validated
**Audit items**: DI-2 (no recovery point before a restore overwrites a server), OO-2 (source Backup deletion aborts a long restore)

## Problem

1. A restic restore writes straight into the live data volume
   (`restic restore --delete`), and an upload restore (spec 041) copies over
   it. A restore that fails midway leaves the volume partly replaced, and
   nothing records the state from before the restore.
2. A restore re-reads its source Backup on every pass and fails with "source
   backup disappeared" when the Backup is gone. Deleting the Backup releases
   its snapshot-forget finalizer after at most 45 minutes, even while a long
   restore still pins the snapshot, so the restore is cancelled mid-write.

## Requirements

- **FR-001**: Before a restic restore writes to the live volume, the operator takes a restic snapshot of the target's current data (the recovery point) into the source Backup's repository and waits for it to succeed.
- **FR-002**: The recovery point's snapshot ID is recorded in `Restore.status.preRestoreSnapshot` (with condition `RecoveryPoint=True`) before the restore Job or upload copy Pod is created.
- **FR-003**: If the recovery point fails, the Restore fails before any write, with a message saying so; the server stays suspended as for any failed restore.
- **FR-004**: Every later failure message of the Restore names the recovery point (snapshot ID and repository Secret).
- **FR-005**: An upload restore takes a recovery point, capturing every target volume, into the first usable repository of: (1) the server's own backup repository, the Secret named by `GameServer.spec.backupPolicy.repoRef`, when it exists with keys `repo` and `password`; (2) the namespace's backup destination (a Secret labelled `gameplane.local/backup-destination=true` with keys `repo` and `password`, first by name). With neither it runs as before and sets `RecoveryPoint=False` (`NoBackupDestination`), naming any own repository or labelled Secret it skipped for a missing key (see OD-4).
- **FR-006**: CSI volume-snapshot restores take no recovery point (they never overwrite an existing server). A Restore already Running when the operator is upgraded takes none.
- **FR-007**: The Helm value `backups.preRestoreRecoveryPoint.enabled` (default `true`, operator flag `--backup-pre-restore-recovery-point`) switches the recovery point off; off restores exactly as before.
- **FR-008**: The operator forgets a recovery point from its repository `backups.preRestoreRecoveryPoint.keepDays` days after it was taken (default 7, 0 to 3650; 0 keeps them), also when its Restore was deleted after the recovery point succeeded, never while its Restore still runs. The record is a suspended, unowned Job `recovery-point-forget-<restore UID>`; deleting it keeps the recovery point. A failed removal is retried with a growing delay (1 h doubling to 24 h, up to 8 attempts) and a Warning event each time; after the last attempt the snapshot stays. Not covered: a Restore deleted while its recovery point is still being taken leaves any snapshot restic already wrote (tag `restore-uid-<uid>`) for removal by hand.
- **FR-009**: When a restic Restore pins its snapshot it copies what it later reads from the source Backup into `Restore.status.source` and from then on reads only that copy. A missing, deleting or recreated source Backup does not fail or redirect it.
- **FR-010**: The 45-minute forget cap for deleting Backups is unchanged. A CSI restore, and a restore pinned before `status.source` existed, still fail when their Backup disappears.

## Out of scope

- A one-click restore from a recovery point (it is not a Backup object; restore it with restic).
- Permission changes (spec 039 owns roles).
