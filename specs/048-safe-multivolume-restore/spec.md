# Feature Specification: Safe multi-volume restore

**Feature Branch**: `spec-048/safe-multivolume-restore`

**Created**: 2026-12-01

**Status**: Draft (all open decisions OD-1 to OD-3 settled 2026-12-01, see `OPEN-DECISIONS.md`)

**Input**: Security re-review finding F10 (2026-12-01), "Multi-volume restore is not atomic": `copyVolumes()` in `agent/internal/archive/copy.go` replaces volumes one after another, so when volume A is restored and volume B then fails, A holds restored data while B holds the original data, a game state that never existed. The reviewer recommends checking every target volume before changing any of them and, "for stronger guarantees, staged restoration or recoverable snapshots before destructive copying". valgul chose "Also add a safety copy now" on 2026-12-01. The preflight half is handled by the thread "Fix findings from security re-review" (branch `fix/rereview-f10-f13`); this spec covers only the safety copy.

## Background

Spec 041 added restore from an uploaded archive. The operator receives the upload on a temporary staging volume, unpacks and checks it there while the server keeps running, waits for the user's confirmation, stops the server, then runs a copy worker that, for each captured volume in turn, empties the server's volume and copies the staged tree into it (`copyVolume`: `preflightVolume`, then `clearDir`, then the copy). The staging volume is deleted when the restore ends.

Spec 041 OD-7 (settled B, 2026-11-26) accepted that "a failure during the final copy (for example the node dies) can leave the server's data partly replaced", that the restore then ends Failed with the server stopped, and that the dashboard says this before the restore starts (spec 041 FR-014). **This spec changes that settled consequence**: once it ships, a failed copy puts the server's old data back instead of leaving it partly replaced, and the warning text changes with it.

What fails today:

1. **Later volume fails**: volume A is emptied and filled, volume B fails (out of space, inode limit, I/O error, unsupported entry). A keeps the archive's data, B keeps the old data.
2. **Copy stops partway through one volume**: the node dies, the pod is evicted or the disk errors after `clearDir`. That volume is half-filled and its old data is gone. This also hits single-volume servers.
3. **Total versus usable capacity**: the preflight compares the staged tree with the volume's total size, so reserved blocks, quotas and filesystem metadata can still make the copy fail after the volume was emptied (also raised in F10).

Related work, not part of this spec:

- **Spec 049, restore safety backup** (P0 audit DI-2, thread "Audit security and reliability for v1.0", branch `feat/049-restore-safety-backup`): before a restore writes anything, the operator takes a restic backup of every volume to the server's backup destination (chart setting, on by default, safety backups older than 7 days removed). It also runs before uploaded-archive restores when the server has a backup destination. Its roll-back is manual: the user restores that snapshot. It does nothing for servers without a backup destination and does not undo a failed copy by itself.
- **Preflight of every volume before any is touched** (re-review F10 first half): thread "Fix findings from security re-review".
- **Restic restores** (`restic restore` over `/volumes`) can also stop partway; spec 049's safety backup covers them. This spec is about uploaded-archive restores only.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - A failed later volume puts every volume back (Priority: P1)

A server admin restores a two-volume server (for example world data plus a mods volume) from an uploaded Gameplane archive. The first volume copies, the second fails. Instead of a server that is half old and half new, the panel puts the first volume's old data back, the restore ends Failed with a plain reason, and the server's data is exactly what it was before the restore.

**Why this priority**: This is F10 itself, the mixed state the reviewer named.

**Independent Test**: Restore a two-volume server from an archive whose second volume is too large for its target (or fails on an unsupported entry). Afterwards both volumes hold their pre-restore files, byte for byte, and the restore says which volume failed and that the old data was put back.

**Acceptance Scenarios**:

1. **Given** a two-volume server and an uploaded archive, **When** the copy of the second volume fails after the first volume was replaced, **Then** both volumes end with their pre-restore contents, the restore ends Failed naming the volume and reason, and the status says the old data was put back.
2. **Given** a restore that rolled back, **When** the user starts the server, **Then** it runs on its pre-restore data as if the restore had never started.
3. **Given** a restore whose every volume copies, **When** it finishes, **Then** the safety copy is removed and nothing else changes compared with today.

---

### User Story 2 - A copy cut off partway is put back (Priority: P1)

The node running the copy dies halfway through a volume (or the copy pod is evicted, or the disk errors). When the operator notices, it puts the old data back on every volume the copy touched, instead of leaving a half-filled volume.

**Why this priority**: Same harm as story 1, and it also hits single-volume servers, which are the common case.

**Independent Test**: Start an upload restore, delete the copy pod while it is copying, and check that the server's volume ends with its pre-restore contents and the restore says the old data was put back.

**Acceptance Scenarios**:

1. **Given** a copy that stops partway through a volume, **When** the operator sees the copy did not finish, **Then** every volume the copy touched is put back to its pre-restore contents before the restore ends.
2. **Given** a roll-back that cannot finish, **When** the operator gives up, **Then** what happens follows OD-2, the server stays stopped and the status says plainly which volumes may be partly replaced and names the kept volume holding the old data (OD-2 A).

---

### User Story 3 - The user knows what is at stake before confirming (Priority: P2)

Before confirming an upload restore, the dashboard tells the user the old data is kept until every volume is restored and put back if anything fails, instead of today's warning that a failure can leave data partly replaced. If a safety copy cannot be made, the dashboard says so before the server stops.

**Why this priority**: The spec 041 warning becomes wrong once this ships; the text must match the behaviour.

**Independent Test**: Open the upload review step and read the restore warning; it matches the new behaviour in both themes and on mobile.

**Acceptance Scenarios**:

1. **Given** an upload ready for confirmation, **When** the user reads the review step, **Then** it says the old data is kept and put back if the copy fails, and no longer says data may be partly replaced.
2. **Given** a restore refused because no safety copy can be made, **When** the user reads the reason, **Then** it says what is missing (for example space) and that the server's data was not touched.

### Edge Cases

- The safety copy itself fails (no room, I/O error): the restore is refused before any server volume is changed, the server is resumed as it is today for a pre-copy failure, and the reason is shown.
- Roll-back fails too (disk broken, node gone again): retried up to 3 times, then the old data is kept 7 days on the staging volume (OD-2 A).
- Operator restarts during copy or roll-back: on restart it continues the roll-back from status, never deletes the safety copy while a volume may still need it.
- The user deletes the Restore while a roll-back is running: the roll-back still finishes (or the safety copy is kept per OD-2) before the safety copy is removed.
- A server with a backup destination: spec 049 also takes its safety backup, and the local safety copy still runs (OD-3 A).
- A plain archive with the top folder dropped (spec 041 FR-010a) is a one-volume copy; it gets the same safety copy.
- Volume contents changed by something else between the safety copy and roll-back: impossible while the server is fenced and suspended; the spec relies on the existing fence.
- Files the copy worker cannot read on the old volume (owned by another user, mode 000): the safety copy must still capture them, or refuse the restore before any volume changes; never silently skip them.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: Before any server volume is emptied or written, the panel MUST make a complete safety copy of the current contents of every volume the restore will change on the upload's temporary staging volume (OD-1 A), which MUST be sized for the upload, its unpacked content and the server's volumes, keeping file contents, modes, symlinks and modification times as `copyVolume` keeps them today.
- **FR-002**: If the safety copy cannot be made complete for every target volume, the restore MUST end Failed before any server volume changes, with a plain reason, and the server MUST be resumed as for any other pre-copy failure.
- **FR-003**: If copying any volume fails, or the copy stops before reporting success for every volume, the panel MUST put back the pre-restore contents of every volume the copy touched, including the one that failed, before the restore ends.
- **FR-004**: After a successful roll-back, the restore MUST end Failed with a message naming the failed volume and reason and saying that the server's data was put back as it was; the server MUST be left as spec 041 leaves it after a failure.
- **FR-005**: Roll-back progress MUST be recorded in the Restore status so an operator restart or a new copy pod continues it, and the safety copy MUST NOT be removed while any volume may still need it.
- **FR-006**: When a roll-back fails, the operator MUST retry it up to 3 times a few minutes apart (OD-2 A). If it still fails, the restore MUST end Failed, the server MUST stay stopped, the staging volume holding the old data MUST be kept for 7 days and then removed, and the panel MUST say in status and in the dashboard which volumes may be partly replaced and where the old data is kept.
- **FR-007**: After every volume is copied, the safety copy MUST be removed when the restore ends, and the staging volume MUST still be deleted at the end of the restore as spec 041 FR-014 requires (except where OD-2 keeps it).
- **FR-008**: The restore warning on the upload review step MUST be changed to describe the new behaviour (story 3); spec 041 FR-014's "data may be partly replaced" text MUST be updated in spec 041 and in the language pack.
- **FR-009**: When the server has a backup destination, both protections MUST run (OD-3 A): spec 049's safety backup (subject to its own chart setting) and this spec's local safety copy. Neither replaces the other.
- **FR-010**: The safety copy and roll-back MUST keep every spec 041 path guarantee: no entry is followed out of its volume, no absolute or escaping symlink is created, all filesystem access goes through root-scoped handles.
- **FR-011**: Taking the safety copy, rolling back and removing it MUST be written to the Restore's events and status, and the `restore.failed` notification MUST say whether the data was put back or where the old data is kept (OD-4 A). No new audit entry is added; spec 041 FR-016's upload and confirmation entries are unchanged.

### Non-functional and process requirements

- **FR-012**: Dashboard text changes (review-step warning, roll-back outcome, safety-copy refusal) MUST be designed in `design.fig` before code (core rule 1).
- **FR-013**: The API stays a gateway: the safety copy and roll-back are driven by the operator's Restore reconciler and its worker pods (core rule 10).
- **FR-014**: Every test change goes to valgul for sign-off before it is made (CLAUDE.md override 1); changed behaviour is covered by agent unit tests, operator envtests and the `backup-archives` e2e bucket.
- **FR-015**: A changelog entry goes in with the PR that changes behaviour (core rule 19).

### Key Entities

- **Safety copy**: the pre-restore contents of each target volume, kept until the restore ends; one per volume, linked to the Restore.
- **Roll-back state** (in Restore status): which volumes were replaced, which were put back, and whether the safety copy is still needed.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: In every injected failure (later volume fails, copy pod killed mid-volume, out of space after clearing, operator restarted during copy), every server volume ends byte-identical to its pre-restore contents, or (only in the OD-2 case) the status names each volume that may differ and where its old data is.
- **SC-002**: Zero upload restores end with volumes holding a mix of restored and pre-restore data without the user being told which.
- **SC-003**: A successful restore leaves no safety copy and no extra volume behind once it ends.
- **SC-004**: The review-step warning matches the behaviour in every theme and on mobile; no screen still says data may be partly replaced unless OD-2's give-up case happened.

## Assumptions

- The restore fence and suspend from spec 041 stay as they are: nothing else writes the server's volumes between the safety copy and the end of the roll-back.
- The copy and roll-back run in the same kind of worker pod as today's copy, on the node that holds the volumes.
- The re-review thread's preflight of every volume lands before or alongside this spec; this spec does not depend on it, it only makes a failure after preflight recoverable.
- Restic restores are out of scope; spec 049 covers them with its safety backup.
- No new permission: anyone who can confirm an upload restore (`backups:restore`) gets the safety copy automatically.
