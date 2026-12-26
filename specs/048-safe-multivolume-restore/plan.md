# Implementation Plan: Safe multi-volume restore

**Branch**: `spec-048/plan` | **Date**: 2026-12-25 | **Spec**: [spec.md](spec.md)

**Input**: `specs/048-safe-multivolume-restore/spec.md`; decisions OD-1 to OD-3 settled by valgul on 2026-12-01, OD-4 and OD-5 raised by this plan and settled 2026-12-25 ([OPEN-DECISIONS.md](OPEN-DECISIONS.md)). Planned against master `44cb5c030`.

## Summary

Before an uploaded-archive restore empties any server volume, the copy worker copies every target volume's current files onto the upload's staging volume and records its progress in a journal there. If any volume then fails, the same worker puts the old files back on every volume it touched. If the worker dies, the operator starts a roll-back worker (up to 3 tries, 2 minutes apart) that reads the journal. If every try fails, the restore ends Failed, the server stays stopped and the staging volume is kept for the spec 049 keep window. On success the staging volume is deleted as today. Details and rejected options: [research.md](research.md).

## Technical Context

**Language/Version**: Go (agent, operator), TypeScript strict + React 19 (web)

**Primary Dependencies**: controller-runtime (operator), `os.Root` root-scoped file access (agent), TanStack Query + HeroUI (web)

**Storage**: the existing per-restore staging PVC, sized up to archive + 2 × target capacity; no database change

**Testing**: agent unit tests, operator envtest, `backup-archives` e2e bucket, web unit tests (all CI only, rule 8)

**Target Platform**: Kubernetes (k3s single node and multi-node), linux/amd64 and arm64

**Project Type**: operator + sidecar worker + dashboard

**Performance Goals**: a restore takes about twice as long as today (one extra full copy); a roll-back takes as long as one copy

**Constraints**: every file operation through root-scoped handles (FR-010); the worker runs as the server's user on the targets' node; nothing changes on a target before its safety copy is complete

**Scale/Scope**: up to 5 target volumes per server (primary plus at most 4 extra volumes, `gametemplate_types.go` MaxItems=4), volumes up to the cluster's claim sizes

## Constitution Check

| Principle | Status |
|---|---|
| I. E2E-tested delivery | PASS: two e2e cases in `backup-archives` (second volume does not fit; copy Pod killed mid-copy), envtest for the operator states, unit tests for the worker. |
| II. Design-first | PASS: phase D is a design pass on the upload dialog in `design.fig` + `fig-export.ts` before any React change. |
| III. Best practice | PASS: no suppressions, `%w` wrapping, strict TS. |
| IV. Spec-driven | PASS: every decision (OD-1 to OD-5) is settled. |
| V. Delegate to workflows | PASS: implementation runs as Workflow scripts at haiku, reviewed one tier up. |
| VI. CI bears the load | PASS: local compile checks only. |
| CRD sync (rule 7) | PASS: `status.upload.safetyCopy` regenerates deepcopy, CRD YAML and both chart copies in one commit. |
| Rule 10 (operator authority) | PASS: the API does not change; the operator drives every step. |
| Test sign-off (override 1) | Every new or changed test goes to valgul on a card before it is written into the branch. |

Post-design re-check: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/048-safe-multivolume-restore/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md               # this file
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/copy-worker.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
agent/internal/archive/copy.go             safety copy, journal, roll-back inside the copy run
agent/internal/archive/safety.go           (new) journal read/write, safety tree copy, rollback mode
agent/internal/archive/main.go             register mode "rollback"
agent/specs.md                             worker modes and guarantees
operator/api/v1alpha1/restore_types.go     status.upload.safetyCopy (+ make generate manifests)
operator/internal/controller/restore_upload.go           staging size, RW staging mount, copy outcome, roll-back Pods, keep claim
operator/internal/controller/restore_safety_copy_cleanup.go  (new) deletes kept claims after the window
operator/cmd/main.go                       register the cleanup reconciler (reuses the 049 keep-days flag)
operator/specs.md                          restore upload flow
charts/gameplane/templates/                RBAC unchanged (PVC update/delete already granted); check only
i18n/locales/en/app.json                   new dialog and message keys
web/src/components/backups/UploadBackupDialog.tsx        new warning and failed-screen texts
design.fig + assets/design-export/         upload dialog: confirm note, rolled-back and kept failure screens
docs/operator-operations.md, website docs  staging size and the kept claim
specs/041-downloadable-backup-archives/    FR-014 text and OD-7 consequence note
test/e2e/                                  backup-archives cases
changelog/unreleased/<PR>-safe-multivolume-restore.md
```

**Structure Decision**: no new component; the agent's archive worker and the operator's Restore reconciler grow, as spec 041 set them up.

## Phases

No phase starts before spec 039 (#1237) merges (OD-5 C); the build branches from master with 039 in it, and the file facts in research.md are checked again then.


- **A. Agent worker** (no overlap with spec 039): journal, safety copy with staging-space check, roll-back in the copy run, `rollback` mode, termination message keys (contract). Unit tests after sign-off.
- **B. Operator**: CRD status field (rule 7), staging size, RW staging mount, reading the new termination keys, roll-back Pods with 3 attempts, keeping the claim, the cleanup reconciler, messages and events. Envtests after sign-off. Overlaps 039 in `restore_upload.go`.
- **C. E2E**: two `backup-archives` cases (research R8).
- **D. Design** (`design.fig`): the upload dialog's confirm note and the two failure screens (rolled back, kept), light and dark, mobile; `fig-export.ts`; valgul approves before phase E.
- **E. Web + i18n**: new texts per the approved export; tests after sign-off. Overlaps 039 in `UploadBackupDialog.tsx` and `app.json`.
- **F. Docs + spec 041 update + changelog**: 041 FR-014 and OD-7 note, `operator-operations.md`, website restore page, `agent/specs.md`, `operator/specs.md`, one changelog file.

## Risks

- **Staging size doubles** (research R4): clusters with tight storage quotas may refuse the staging claim; the existing no-storage error applies and the docs say so.
- **Unreadable files** (research R5): a server whose volume holds files its own user cannot read stops being restorable from an upload until they are fixed; the refusal names the first path.
- **Restore time doubles**: one extra copy of every volume before replacing.

## Complexity Tracking

None: no principle is broken.
