# Open decisions: 048 safe multi-volume restore

Only a decision valgul answers is written here as settled. OD-1 to OD-3 were raised on 2026-12-01 while writing `spec.md` and asked as decision cards in the spec thread. All three are settled (2026-12-01). Planning raised OD-4 and OD-5 on 2026-12-25; both are settled. No decision is open.

This spec changes spec 041's settled OD-7 consequence "a failure during the final copy can leave the server's data partly replaced" (see `spec.md`, Background). The choice of where the upload is staged (041 OD-7 B, a temporary volume from a storage class) is kept.

## OD-1: Where is the server's old data kept while the restore copies? (SETTLED: A, valgul 2026-12-01)

- A. **On the temporary staging volume** that spec 041 already creates for the upload. Before any server volume changes, each volume's current files are copied there; on failure they are copied back. The staging volume is made bigger by the size of the server's volumes. Works on every cluster that can restore an upload today; the restore takes about twice as long, and a roll-back as long again. (Recommended: no new requirement on the game volumes, covers single-volume servers and servers without a backup destination.)
- B. **Moved aside on each game volume**: the old files are renamed into a hidden folder on the same volume (instant, no copy), the new files are copied in, the hidden folder is removed at the end or renamed back on failure. Fastest, but each game volume needs free space for the whole restored data next to the old data; a restore that does not fit is refused before the server stops.
- C. **B when the volume has room, otherwise A**. Fastest whenever possible, but two code paths to build and test.
- D. **No local copy; rely on spec 049's safety backup.** Servers with a backup destination can be put back by hand from that backup; servers without one keep today's risk and nothing is put back automatically.

**Settled (valgul picked A on the decision card, 2026-12-01):** the old data of every target volume is copied onto the upload's temporary staging volume before any server volume changes, and copied back on failure. The staging volume is sized for the upload plus the unpacked content plus the server's volumes.

## OD-2: What happens when the roll-back itself cannot finish? (SETTLED: A, valgul 2026-12-01)

Example: the node dies again during the roll-back, or the disk is failing.

- A. **The operator retries the roll-back (up to 3 times, a few minutes apart); if it still fails, the restore ends Failed, the server stays stopped, and the volume holding the old data is kept for 7 days (spec 049's cleanup window) so an admin can recover it.** The status names the kept volume. (Recommended: never throws away the only copy of the old data.)
- B. Retry without limit until it works or the user deletes the restore; the old data is kept as long as the restore exists.
- C. As spec 041 does today: end Failed, delete the temporary volume, say the data may be partly replaced.

**Settled (valgul picked A on the decision card, 2026-12-01):** the operator retries the roll-back up to 3 times, a few minutes apart. If it still fails, the restore ends Failed, the server stays stopped, and the staging volume holding the old data is kept for 7 days (the same window as spec 049's safety backup cleanup) so an admin can recover it; the status names the kept volume. This is the one case where spec 041 FR-014's "temporary volume is always deleted" does not hold.

## OD-3: When the server also has a backup destination, do both protections run? (SETTLED: A, valgul 2026-12-01)

Spec 049 takes a restic safety backup before uploaded-archive restores when the server has a backup destination.

- A. **Both run.** The local safety copy puts data back automatically if the copy fails; the spec 049 backup lets the user go back later if the restored archive turns out to be the wrong one. (Recommended: they protect against different things.)
- B. Only the local safety copy for uploaded-archive restores; spec 049's backup is skipped for them.
- C. Only spec 049's backup when a destination exists; the local safety copy only for servers without one (roll-back is then manual on servers with a destination).

**Settled (valgul picked A on the decision card, 2026-12-01):** both run. When the server has a backup destination, spec 049's restic safety backup is taken first (it can be switched off by its own chart setting), then the 048 local safety copy; neither replaces the other.

## OD-4: How does the audit trail record a roll-back? (SETTLED: A, valgul 2026-12-25)

FR-011 says the restore's audit log entry records whether a roll-back happened. The API writes the audit entries for an upload restore when the user uploads and confirms (`api/internal/handlers/backup_archives_upload.go`); the restore's end is not audited today, it reaches people as the `restore.failed` / `restore.succeeded` notification built from the Restore's status message.

- A. **No new audit entry.** The roll-back is written to the Restore's status and events, and the `restore.failed` notification carries the "data was put back" or "old data kept on claim X" text. FR-011 is reworded to say so. (Recommended: the audit log stays a record of what users did; the outcome already reaches people through notifications.)
- B. **New audit entry at the end of every upload restore** (succeeded, rolled back, kept), written by the API when it sees the Restore finish. Needs the API to watch Restore outcomes and a new audit action; more work, and the entry is written by the system, not a user.

**Settled (valgul picked A on the decision card, 2026-12-25):** no new audit entry. The roll-back is recorded in the Restore's status and events, and the `restore.failed` notification carries the outcome text. FR-011 is reworded accordingly.

## OD-5: When is 048 built, given spec 039 is still open? (SETTLED: B, valgul 2026-12-25)

Spec 039 (#1237) rewrites parts of `operator/internal/controller/restore_upload.go`, `web/src/components/backups/UploadBackupDialog.tsx` and `i18n/locales/en/app.json`, which 048 also changes. The agent worker part does not overlap.

- A. **Build the agent worker part now; the operator, web and docs parts after #1237 merges.** The worker change ships on its own (the worker takes the safety copy only when the operator sets `ARCHIVE_COPY_SAFETY=true`, so until the operator part lands restores behave exactly as today). (Recommended: progress now with no conflict with Baylem's branch.)
- B. Build everything now on master; whichever of 048 and 039 merges second resolves the conflicts.
- C. Wait for #1237 to merge before building any of 048.

**Settled (valgul picked B on the decision card, 2026-12-25):** all of 048 is built on master now. Whichever of 048 and 039 (#1237) merges second resolves the conflicts in `restore_upload.go`, `UploadBackupDialog.tsx` and `app.json`.
