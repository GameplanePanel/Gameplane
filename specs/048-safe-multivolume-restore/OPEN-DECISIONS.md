# Open decisions: 048 safe multi-volume restore

Only a decision valgul answers is written here as settled. OD-1 to OD-3 were raised on 2026-12-01 while writing `spec.md` and asked as decision cards in the spec thread. All three are settled (2026-12-01). No decision is open.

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
