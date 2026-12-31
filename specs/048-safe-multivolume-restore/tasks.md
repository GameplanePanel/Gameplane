# Tasks: Safe multi-volume restore

**Input**: `specs/048-safe-multivolume-restore/` (spec.md, plan.md, research.md, data-model.md, contracts/copy-worker.md, quickstart.md, OPEN-DECISIONS.md)

**Tests**: the repo requires tests with every change (constitution I, coverage floors). Tests run in CI only (CLAUDE.md rule 8). Every new or changed test goes to valgul on a sign-off card (file, exact before/after, why) and gets a fresh-agent review of only the test diff before it is committed (FR-014).

**Gates**:
- **No task starts before spec 039 (#1237) merges** (OD-5 C). T001 then re-checks every fact against master.
- No React before valgul approves the design export (T021).

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on an open task)
- **[Story]**: US1 later volume fails, US2 copy cut off, US3 user sees what is at stake

---

## Phase 1: Setup

- [X] T001 After #1237 merges, re-check every `file:line` and fact in `specs/048-safe-multivolume-restore/research.md` ("Where things stand on master", R4, R6, R7) against fresh `origin/master`; correct drift in research.md, plan.md and data-model.md before any code edit
- [X] T002 ~~Write the implementation brief (rule 18) to `/mnt/project-files/notes/048/brief.md`: exact files, functions, before/after shapes for T004-T017, from research.md and contracts/copy-worker.md~~ Withdrawn 2026-12-31: the agent and operator code was written directly in one pass on `feat/048-safe-multivolume-restore` and reviewed by a separate reviewer, so no brief was needed.

---

## Phase 2: Foundational (blocks every story)

- [X] T003 Add `RestoreSafetyCopyStatus` and `SafetyCopyVolume` to `operator/api/v1alpha1/restore_types.go` as `status.upload.safetyCopy` (data-model.md; enums, max 5 volumes, string limits), update the `StagingClaimName` comment; run `make generate && make manifests`; commit deepcopy, `operator/config/crd/`, `charts/gameplane/charts/gameplane-crds/crds/`, `charts/gameplane/crd-manifests/` together (rule 7)
- [X] T004 [P] Add the journal type with atomic write (temp file, fsync, rename, directory fsync) and read with version check in new `agent/internal/archive/safety.go` (contract "Journal")
- [X] T005 [P] Add the new termination keys `safetyCopy`, `restoredVolumes`, `rollbackError` to `copyResult` in `agent/internal/archive/copy.go` (contract "Termination message")
- [X] T006 Mirror the new keys in the operator's copy-result parsing (`parseCopyFailure` and neighbours in `operator/internal/controller/restore_upload.go`); an old worker's message (no `safetyCopy`) reads as `not-taken`

**Checkpoint**: CRD field, journal and result format exist; behaviour unchanged.

---

## Phase 3: User Story 1 — a failed later volume puts every volume back (P1) 🎯 MVP

**Goal**: one copy run takes the safety copy, replaces the volumes, and on an error puts every touched volume back.

**Independent test**: two-volume server, archive whose second volume does not fit or holds an unsupported entry → both volumes unchanged, restore Failed with the put-back message.

- [X] T007 [US1] In `agent/internal/archive/copy.go` read `ARCHIVE_COPY_SAFETY`; when `true`, refuse a read-only `/staging` before any change (contract "Inputs")
- [X] T008 [US1] In `agent/internal/archive/safety.go` check the staging filesystem's usable blocks and inodes against every target's used size (`measureTarget`) before the safety copy; refuse with "the temporary upload volume has no room for a safety copy of <volume>" (research R4)
- [X] T009 [US1] In `agent/internal/archive/safety.go` copy each target tree to `/staging/safety/volumes/<name>` with root-scoped handles, keeping modes, symlinks (absolute ones too: they are the server's own) and mtimes, skipping `lost+found`, journal `Saving`→`Saved`; any unreadable entry refuses the restore naming the path, deletes `/staging/safety` and changes no target (research R5, FR-002, FR-010)
- [X] T010 [US1] In `copyVolumes` (`agent/internal/archive/copy.go`) journal `Replacing` before and `Replaced` after each `replace()`; on an error roll back every `Replacing`/`Replaced` volume from its safety tree (`Restoring`→`Restored`) and report `safetyCopy: rolled-back` or `rollback-failed` (contract steps 5-6). Cover `copyTopFolderContents` the same way
- [ ] T011 [US1] Agent unit tests (after sign-off): second volume fails → both put back byte for byte (contents, modes, links, mtimes, `lost+found` kept); no staging room → refused before any `clearDir`; unreadable target file → refused, nothing changed; `ARCHIVE_COPY_SAFETY` unset → today's behaviour; drop-top-folder path rolls back
- [X] T012 [US1] In `operator/internal/controller/restore_upload.go`: `uploadStagingSize` becomes archive + 2 × target capacity (research R4); `buildUploadCopyPod` mounts `/staging` read-write and sets `ARCHIVE_COPY_SAFETY=true`
- [X] T013 [US1] In `uploadCopy`'s `PodFailed` branch: on `safetyCopy: rolled-back` fail with "copy of volume <v> failed: <reason>; the server's data was put back as it was; the server stays stopped", write `status.upload.safetyCopy` (phase `RolledBack`), emit `RolledBack`, delete the staging claim; on `not-taken` keep today's message (research R6)
- [ ] T014 [US1] Operator envtests (after sign-off): staging size formula; copy Pod env and RW mount; rolled-back result → Failed with the put-back message and staging deleted

**Checkpoint**: US1 works on its own; a failure the worker sees is always put back.

---

## Phase 4: User Story 2 — a copy cut off partway is put back (P1)

**Goal**: a dead copy Pod or node leads to a roll-back from the journal; after 3 failed tries the old data is kept.

**Independent test**: delete the copy Pod mid-copy → `<restore>-rollback-1` runs, volume ends unchanged, restore Failed with the put-back message.

- [X] T015 [US2] Add the worker mode `rollback` in `agent/internal/archive/main.go` and `safety.go`: read the journal, restore every `Replacing`/`Replaced`/`Restoring` volume, report (contract "Steps of rollback"); make `copy` resume from an existing journal (contract step 2)
- [ ] T016 [US2] Agent unit tests (after sign-off): resume from each journal state (`Saving`, `Saved`, `Replacing`, `Replaced`, `Restoring`); unknown journal version refused; rollback with no touched volume reports success
- [X] T017 [US2] In `operator/internal/controller/restore_upload.go`: when the copy Pod ends without `rolled-back`, disappears, or its node is gone, start `<restore>-rollback-<n>` (same mounts, node pinning, user as the copy Pod), at most 3, 2 minutes apart, counted in `status.upload.safetyCopy.rollbackAttempts`; on success fail with the put-back message and delete staging (research R3)
- [X] T018 [US2] After the third failed roll-back: fail with the kept message (research R6), keep the staging claim (remove owner reference, label `restore.gameplane.local/safety-copy-kept=true`, annotations keep-until, restore name and UID), set `keptClaimName`/`keepUntil`, emit `SafetyCopyKept`; make `deleteUploadResources` and Restore deletion leave a kept claim alone (data-model.md)
- [X] T019 [US2] Add `SafetyCopyCleanupReconciler` in new `operator/internal/controller/restore_safety_copy_cleanup.go` (shape of `RecoveryPointCleanupReconciler`): deletes labelled claims after keep-until, never when absent; register it in `operator/cmd/main.go` with the existing `--backup-pre-restore-recovery-point-keep-days` value; check the chart's operator RBAC already allows PVC update and delete
- [X] T020 [US2] Operator envtests (after sign-off): killed copy Pod → roll-back Pod → Failed with put-back message; 3 failed roll-backs → claim kept, owner reference gone, label and annotation set, Restore deletion keeps it; cleanup deletes it after the window and keeps it when keepDays is 0

**Checkpoint**: US1 and US2 together meet SC-001 to SC-003.

---

## Phase 5: User Story 3 — the user knows what is at stake (P2)

- [X] T021 [US3] Design pass in `design.fig` (OpenPencil only, rules 1-2; `pen-canvas-layout`, `pen-componentize`): upload dialog confirm note ("If the copy fails, the old data is put back and the server stays stopped."), failed screen "Old data put back", failed screen with kept claim and date; light, dark, mobile; run `hack/design/fig-export.ts`; send the export to valgul for approval
- [X] T022 [US3] After approval: replace `replaces_partial`, `failed_subtitle`, `failed_hint` with the new keys in `i18n/locales/en/app.json` and `web/src/components/backups/UploadBackupDialog.tsx`; show the kept claim and date from `status.upload.safetyCopy`; mirror the status type in `web/src/types.ts`
- [ ] T023 [US3] Web unit tests (after sign-off) for the three texts; browser smoke test of the dialog at sonnet (rule 13)
  - Web unit tests added (signed off 2026-12-31, `web/src/routes/tabs/Backups_upload.test.tsx`); the browser smoke test is still to do.

---

## Phase 6: E2E, docs and polish

- [X] T024 E2E in the `backup-archives` bucket (after sign-off): ~~two-volume server whose second volume does not fit → both volumes unchanged~~ (withdrawn); copy Pod deleted mid-copy → volume unchanged (research R8); register in `test/e2e/buckets.sh`
  - `TestBackupArchives_UploadRestoreRollsBack` (two-volume server) deletes the copy Pod partway and checks both volumes. The "does not fit" case is withdrawn (valgul, 2026-12-31 decision card): kind's local-path volumes share one host disk with no size limit, and `TestSafeCopyPutsBackEveryVolumeWhenALaterOneFails` (agent) covers a later volume failing.
- [X] T025 [P] Update spec 041: FR-014 text and a note under OD-7 that spec 048 changes its "partly replaced" consequence (`specs/041-downloadable-backup-archives/` or its `done_` folder)
- [X] T026 [P] Update `agent/specs.md` (copy and rollback modes, journal), `operator/specs.md` (upload restore flow, kept claim, cleanup) and `docs/operator-operations.md` (staging size, kept claim, how to recover from it)
- [ ] T027 [P] Website restore docs page: staging size and what happens on a failed copy (website PR + pointer bump)
- [X] T028 Add `changelog/unreleased/<PR>-safe-multivolume-restore.md`: old data put back on a failed upload restore; staging volume twice the size; unreadable files now refuse the restore (rule 19)
- [ ] T029 valgul walks `quickstart.md` on the test cluster
- [ ] T030 Archive: `git mv specs/048-safe-multivolume-restore specs/done_048-safe-multivolume-restore` after every task is done or withdrawn and merged (rule 16)
- [X] T031 Deleting a Restore while its copy or roll-back runs: hold the finalizer and drive `uploadRollback` to the end before the worker Pods go, instead of only keeping the staging claim (review finding 6, 2026-12-31; today the claim is kept but the running worker is deleted with the Restore)

---

## Dependencies

- Gate: #1237 merged → T001 → T002 → everything else.
- T003-T006 before every story. US1 (T007-T014) before US2 (T015-T020): the roll-back Pod reuses US1's roll-back code.
- T021 (design approval) before T022-T023. T024 after US1 and US2. T025-T028 any time after US2. T029 after merge, T030 last.

## Parallel work

- T004 and T005 (different files).
- After US2: design pass T021 alongside T024 and T025-T027.

## MVP

US1 alone (through T014) already fixes the F10 finding for every failure the worker sees; US2 adds the node-loss case.
