# Tasks: Changelog when updating a module

**Input**: `specs/059-module-update-changelog/` ([spec.md](spec.md), [plan.md](plan.md), [research.md](research.md), [data-model.md](data-model.md), [contracts/](contracts/), [quickstart.md](quickstart.md), [OPEN-DECISIONS.md](OPEN-DECISIONS.md))

**Tests**: required with every change (constitution I, coverage floors). They run in CI only; locally only compile checks. New tests are part of the tasks below. A change to an **existing** test is shown to the maintainer first (file, before, after, why) and waits for the answer.

**Gates**:

- **No task starts before spec 039 (#1237) is on `master`** (OD-3). T001 then checks the plan against that code.
- **No React before the maintainer approves the design** (T032).

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run at the same time as its neighbours (other files, no open dependency)
- **[Story]**: US1 read before updating, US2 important updates wait, US3 server owners, US4 history, US5 authors
- Paths are those of `master` before spec 039; T001 corrects them.

Tasks are grouped by story. The pull requests cut across the stories, so build in the order of [Pull requests](#pull-requests).

---

## Phase 1: Setup

- [ ] T001 After #1237 merges, check every path, function and fact named in `specs/059-module-update-changelog/plan.md`, `research.md` and `contracts/` against fresh `origin/master`, and correct them. At least: `gp-module/internal` moved to `gp-module/pkg`; the new permission for reading modules, updating modules, seeing and changing a server, written into `contracts/rest-api.md`; the catalog and its rows (R10); the routes and pages that spec 039 rewrote
- [ ] T002 Write the implementation brief (AGENTS.md rule 18) to `/mnt/project-files/notes/059/brief.md`: exact files, functions and before/after shapes per pull request; list every existing test that must change and ask for sign-off on one card
- [x] T003 Create the Go module `modulenotes/` (`go.mod`, `.testcoverage.yml` at 90, `system-deps.toml`, `specs.md`) and register it wherever `gameversion` is listed: `go.work`, `Makefile` (`GO_MODULES`), `.github/workflows/{ci,publish-edge,race-weekly}.yaml`, `.github/dependabot.yml`, `hack/auto_label.py`, `.coderabbit.yaml`, `operator/Dockerfile`, `api/Dockerfile`, `README.md`, `AGENTS.md`, `docs/layout.md`; run `make devcontainers`

---

## Phase 2: Foundational (blocks every story)

**Purpose**: a module can carry notes, and the operator stores the offered ones.

- [x] T004 Implement `Parse` in `modulenotes/changelog.go`: strict keys and `apiVersion`, all rules and limits of `contracts/changelog-file.md`, errors that name the line or version; releases not newest first are sorted and reported separately so `gp-module` can refuse them
- [x] T005 Implement `Between`, `Important`, `Missing` and `Fingerprint` in `modulenotes/ranges.go` (data-model "Module history"); versions compare by semantic precedence, build metadata ignored
- [x] T006 [P] Unit tests in `modulenotes/changelog_test.go` and `modulenotes/ranges_test.go`: each limit at and just over its value, repeated versions, prereleases, a skipped version, an empty range, a fingerprint that changes with the text, the version or the important mark
- [x] T007 [P] In `bundlefetch/oci/bundle.go` add the layer title `changelog.yaml`, its media type and the 256 KiB cap; an oversized layer becomes a marker, as for translations, and never fails the pull; tests in new `bundlefetch/oci/changelog_test.go`
- [x] T008 Add `Changelog` to `Bundle` in `operator/internal/modsrc/bundle.go` and read the file in `operator/internal/modsrc/{dir,upload}.go`, so OCI, Git, HTTP, local and uploaded sources all carry it (FR-003); tests in new `operator/internal/modsrc/bundle_changelog_test.go`, one per kind of source and one oversized file
- [x] T009 Include `changelog.yaml` in the archive and in the registry push in `gp-module/internal/packager/packager.go`; tests in new `gp-module/internal/packager/changelog_test.go`
- [x] T010 Add `homepage`, `changelogState` and `importantVersions` (at most 50) to the catalog entry in `operator/api/v1alpha1/modulesource_types.go` (data-model); run `make generate && make manifests`, commit all generated files together, and check that the packaged chart stays under its size limit
- [x] T011 Add the optional interface that returns the bundles read during an index in `operator/internal/modsrc/fetcher.go` and implement it in the five fetchers; `Fetcher` itself does not change, and a fetcher without it falls back to `Pull` (R3)
- [x] T012 In new `operator/internal/controller/modulesource_changelog.go` store the offered notes per `contracts/cluster-objects.md`: only when the digest changed, after the signature check when the source has a signature rule (`Unverified` and no text when it fails, FR-026), ConfigMap before status, never over a ConfigMap Gameplane does not own, and remove the ConfigMaps of modules that left the catalog; call it from `modulesource_controller.go`
- [x] T013 Tests in new `operator/internal/controller/modulesource_changelog_test.go` and `module_changelog_envtest_test.go`: the five states, unchanged digest writes nothing, foreign ConfigMap kept, removed module cleaned up, a source that fails to index keeps the stored notes

**Checkpoint**: the catalog status says which offered versions are important, and the text is in the cluster. Nothing else changed.

---

## Phase 3: User Story 1 - Read what changes before updating (P1) 🎯 MVP

**Goal**: every update started in the panel shows the notes first, and an important one needs a confirmation that the API checks too.

**Independent test**: quickstart 1 and 2.

### API

- [ ] T014 [US1] In `api/internal/handlers/modules.go` give the catalog one row per installed copy and add `changelogState`, `updateVersion` (from the copy's own source), `updateImportant` and `heldUpdate` (R10, contract `GET /modules/catalog`); no extra cluster read
- [ ] T015 [US1] Build the update window in new `api/internal/handlers/module_changelog.go`: notes between installed and offered, missing versions, state, fingerprint, `requiresConfirmation`, `https` homepage; stored text whose digest differs from the status counts as unreadable; mount `GET /modules/{name}/update`
- [ ] T016 [US1] Add the servers of the window in `api/internal/handlers/module_changelog.go`: `restarts`, `next-start` or `waits` from the server's state and rollout policy (R7), names only for servers the reader may see, the rest counted
- [ ] T017 [US1] Add `POST /modules/{name}/update` (OD-4): accept `confirm`, refuse with `409` and the window content as in the contract, and set the fixed version to the one confirmed (FR-012, FR-013). `PATCH /modules/{name}` keeps its behaviour and only gains `importantNotes` in its answer
- [ ] T018 [US1] Add the event `module.update_confirmed` and its target in new `api/internal/audit/modules.go`; write it before the change and stop the update when it cannot be written (FR-024)
- [ ] T019 [P] [US1] API tests in new `api/internal/handlers/module_changelog_test.go` and `api/internal/audit/modules_test.go`: each state, two copies of one module, two sources offering it, hidden servers, missing and outdated confirmation, moving to an older or the same version, a script on `PATCH` that is never refused, failed audit write, the rights of each route

### Dashboard

- [ ] T020 [US1] After T032, add the types and calls in `web/src/types.ts` and `web/src/lib/endpoints.ts`, keeping the window content of a `409`; tests in new `web/src/lib/endpoints_module_changelog.test.ts`
- [ ] T021 [P] [US1] Build the note renderer `web/src/components/ui/ReleaseNotes.tsx` (R8): React elements only, a copy button per command block, links as in the contract, everything else as typed; tests in `ReleaseNotes.test.tsx` with hostile notes (HTML, `javascript:` links, images, unclosed blocks, very long lines)
- [ ] T022 [US1] Build `web/src/components/modules/UpdateDialog.tsx`: important notes first and in full, older ordinary notes folded, missing versions named, a text for each state, servers and hidden count, confirmation box only when needed, and on `module_notes_changed` the new notes with the box cleared; tests in `UpdateDialog.test.tsx`
- [ ] T023 [US1] Open the window from **Upgrade** and **Update to v…** in `web/src/components/modules/ModuleCard.tsx` and `web/src/routes/Modules.tsx`, with an "important" mark that is not colour alone; no path in the dashboard updates a module without the window
- [ ] T024 [US1] Add the texts to `i18n/locales/en/app.json` and `i18n/locales/fr/app.json` (all new screens, T022 to T045), and the new routes to `web/src/demo/{route,handlers}.ts` with one important demo note

**Checkpoint**: quickstart 1 and 2 pass. This is the request.

---

## Phase 4: User Story 2 - No important update happens unseen (P1)

**Goal**: a following module takes ordinary versions and stops before an important one until someone confirms.

**Independent test**: quickstart 3.

- [x] T025 [US2] Add `spec.acceptedVersion` and `status.heldUpdate` to `operator/api/v1alpha1/module_types.go`, and the condition `UpdateHeld` with its reasons and English texts; run `make generate && make manifests`, commit all generated files together
- [x] T026 [US2] Implement the choice of version as a pure function in new `operator/internal/controller/module_changelog.go` (plan "hold", R4): highest offered version reachable without an unconfirmed important note; damaged notes count as important; first install, fixed version, same version with a new digest, and a module without the file are never held; table tests in new `module_changelog_test.go`
- [x] T027 [US2] Use it in `operator/internal/controller/module_controller.go`: a held module stays `Ready` on its version, records `heldUpdate`, does not flicker to `Pulling` and is not downloaded again while the held digest is the same; check the notes of the downloaded bundle too, so a source that changed after its index cannot slip through
- [x] T028 [US2] Envtests in new `operator/internal/controller/module_changelog_envtest_test.go`: the five scenarios of the story, `acceptedVersion` below, at and above the held version, a fixed version set while held, damaged notes, a deleted offered version, two copies with separate holds
- [x] T029 [P] [US2] Add the gauge `gameplane_modules_held` in `operator/internal/controller/metrics_fleet.go` and describe it in `docs/monitoring.md`; test in new `metrics_modules_held_test.go`
- [ ] T030 [US2] In `POST /modules/{name}/update` accept `confirm` without `version` for a following module: set `spec.acceptedVersion`, leave `spec.version` empty (FR-017), same refusals and audit entry; tests in new `api/internal/handlers/module_confirm_following_test.go`
- [ ] T031 [US2] Show the waiting state, its version and reason on `web/src/components/modules/ModuleCard.tsx`, and open the update window with **Review update**; tests in new `ModuleCard_held.test.tsx`

**Checkpoint**: quickstart 3 passes.

---

## Phase 5: Design (blocks every dashboard task)

- [ ] T032 Design in `design.fig` (OpenPencil or Figma only), reusing existing components: update window (important, ordinary, no notes, unreadable, notes changed), module card (important, waiting), history, server notice (not installed yet, still runs the old version, installed), module builder note field, each with a phone layout; run `hack/design/fig-export.ts`, commit `assets/design-export/` with it, and get the maintainer's approval

---

## Phase 6: User Story 3 - Server owners see what concerns them (P2)

**Goal**: the important notes of a server's module show on its page, before and after the update.

**Independent test**: quickstart 4.

- [x] T033 [US3] In new `operator/internal/controller/gameserver_module_version.go` keep the annotations `module-version` and `module-notes-seen` (R5, `contracts/cluster-objects.md`): both set to the same value at the first reconcile, then only `module-version` follows; a change restarts nothing and changes no template hash
- [x] T034 [US3] Tests in new `operator/internal/controller/gameserver_module_version_test.go`: existing server, new server, `OnRequest` server that stays on the old version, unknown version, template not from a module, workload unchanged
- [ ] T035 [US3] Build the notice in new `api/internal/handlers/server_module_notes.go`: `GET /servers/{name}/module-notes` and `POST …/dismiss` per the contract; tests in `server_module_notes_test.go`: every row of the data model's table, no other server or source named, a reader cannot dismiss, `409` when the server's version moved, both annotations still refused on a normal server edit
- [ ] T036 [US3] Build `web/src/components/server/ModuleNotesNotice.tsx` and show it above the tabs in `web/src/routes/ServerDetail.tsx`: which version the server runs, "not installed yet" or "installed", **Dismiss** only for those who may change the server; tests in `ModuleNotesNotice.test.tsx`

**Checkpoint**: quickstart 4 passes.

---

## Phase 7: User Story 4 - Read the notes again later (P2)

**Goal**: the notes stay readable after the update, also without the source.

**Independent test**: quickstart 5.

- [ ] T037 [US4] In `operator/internal/controller/module_changelog.go` store the installed notes as `<template>-changelog` when a version is applied, and remove them when that version has no file; envtests in new `module_changelog_store_envtest_test.go`, one with the source gone
- [ ] T038 [US4] Add `GET /modules/{name}/changelog` and `GET /modules/catalog/{module}/changelog` to `api/internal/handlers/module_changelog.go`; tests in new `module_history_test.go` (source unreachable, several sources without `source`, no file)
- [ ] T039 [US4] Build `web/src/components/modules/ChangelogDialog.tsx` and link it from `ModuleCard.tsx` for installed and offered modules; tests in `ChangelogDialog.test.tsx`

**Checkpoint**: quickstart 5 passes.

---

## Phase 8: User Story 5 - Write notes as a module author (P2)

**Goal**: authors are told when a note is missing, and official modules cannot skip one.

**Independent test**: quickstart 6.

- [x] T040 [US5] Add the rules `release-note-missing` (warning) and `changelog-invalid` (error, with the line) to `gp-module/internal/validator/{report,rules}.go`; tests in new `gp-module/internal/validator/changelog_test.go`
- [x] T041 [P] [US5] Write a first note in new modules in `gp-module/internal/scaffold/scaffold.go`; test in new `scaffold_changelog_test.go`
- [ ] T042 [P] [US5] Write the JSON schema of the file by hand in the module repository's `.schema/changelog.schema.json`, beside `module.schema.json`, which is hand-maintained too (`make module-schema` only generates the template schema)
- [x] T043 [P] [US5] Explain notes in `docs/module-authoring.md`: the file, the limits, when to mark one important, and what a good important note says (FR-007)
- [ ] T044 [US5] Keep the file on upload and refuse a damaged one in `api/internal/handlers/module_upload.go`; accept `changelogYaml` in `api/internal/handlers/modules_builder.go`; tests in new `module_upload_changelog_test.go` and `modules_builder_changelog_test.go`
- [ ] T045 [US5] Add the note field with its important mark to `web/src/components/modules/BuildModuleDialog.tsx`; tests in new `BuildModuleDialog_changelog.test.tsx`

### Module repository (`GameplanePanel/module`, after pull request 1 is on `master`)

- [ ] T046 [US5] Raise `GAMEPLANE_REF` in `.github/workflows/validate.yml`, commit `.schema/changelog.schema.json`, and push `changelog.yaml` as a layer in `build.sh` with the media type of the contract
- [ ] T047 [US5] In `validate.py` fail when a module has no entry for its current version, naming the module and version, and allow the file in a module folder; make `--pin` write an ordinary entry that names the refreshed images (R9), and check that `refresh-pins.yml` commits it; tests in new `test-validate-py-changelog.py`, added to `validate.yml`
- [ ] T048 [US5] Add `<module>/changelog.yaml` to all official modules with an entry for the current version, no version change; for `project-zomboid` the important note of 2.0.0 with the tested copy steps from its `README.md` (FR-029); check each module's past versions for a step that still matters, starting with `minecraft-java` 2.12.0
- [ ] T049 [US5] After that merges, bump the `modules` pointer in Gameplane with a `changelog/unreleased/` entry; it must ship in the same release as pull request 2

**Checkpoint**: quickstart 6 passes.

---

## Phase 9: Polish and checks across stories

- [ ] T050 E2E tests in new `test/e2e/module_notes_e2e_test.go`: refusal then confirmation through the API; a following module that takes 1.1.0, waits at 2.0.0 and goes on after `acceptedVersion`; the server notice before, after and dismissed; a module gaining a `changelog.yaml` without a version change restarts nothing (R9). `t.Parallel()`, own names, `ociPushMu` around pushes
- [ ] T051 Register the bucket `module-notes` in `test/e2e/buckets.sh` with its count of admin logins, in every list of `.github/workflows/ci.yaml` that names the buckets, in `test/e2e/suite-components.json`, `Makefile` and `AGENTS.md`
- [ ] T052 [P] Document the wait and `acceptedVersion` for people who manage modules from files in `docs/flux.md` (which `docs/argocd.md` then links) and `docs/template-rollouts.md`, with the server notice and the API refusal
- [ ] T053 [P] Update `operator/specs.md`, `api/specs.md`, `web/specs.md`, `gp-module/specs.md`, `bundlefetch/specs.md` and `test/e2e/specs.md`, each in the pull request that changes the behaviour, and add one `changelog/unreleased/` file to each of pull requests 1, 2, 3, 5 and 6
- [ ] T054 Browser check of all new screens against the design on a disposable cluster: phone width, keyboard only, screen reader names, dark and light, French, an installed theme
- [ ] T055 Check old and new together (quickstart 7): a module with the file on v0.6.4, a module without it on the new version, a new API with an older operator on a second cluster
- [ ] T056 Run the whole of `quickstart.md` on a disposable cluster, never on a production install
- [ ] T057 **Needs people**: the trial of quickstart 8 with five people who run servers (SC-003)
- [ ] T058 After every task is done or withdrawn and merged, archive the folder with `git mv` in a commit of its own, then update references in a second commit

---

## Pull requests

One GitHub stack, mergeable only as a stack. Build in this order.

| PR | Tasks | Needs |
|---|---|---|
| 1 Notes file and author tools | T003 to T007, T009, T040, T041, T043 | T001, T002 |
| 2 Operator | T008, T010 to T013, T025 to T029, T033, T034, T037 | PR 1 |
| 3 API | T014 to T019, T030, T035, T038, T044 | PR 2 |
| 4 Design | T032 | T001; can be drawn while 1 to 3 are built |
| 5 Dashboard: window, card, history, builder | T020 to T024, T031, T039, T045 | PR 3, approved design |
| 6 Dashboard: server notice | T036 | PR 5 |
| 7 E2E and docs | T050 to T052 | PR 6 |
| module repository | T046 to T048 | PR 1 merged |
| Gameplane pointer | T049 | module repository merged |

T053 is spread over the pull requests it names. T054 to T056 run on the top of the stack before it merges; T057 and T058 come after.

If a story is started alone:

- **US1** needs phase 2.
- **US2** needs phase 2, and T015 and T022 of US1 for the confirmation in the panel. The hold and `acceptedVersion` work without them.
- **US3** needs phase 2, T021 for the text, and T037 for the notes after the update.
- **US4** needs phase 2 and T021.
- **US5** needs T004 to T009.

## Parallel examples

- **PR 1**: T007, T041 and T043 touch separate folders once T004 and T005 exist.
- **PR 2**: T012 (source), T026 (hold) and T033 (server) are separate files after T010 and T025. T027 and T037 share files with T026 and follow it.
- **PR 3**: T035 and T044 run beside T014 to T018, which share `modules.go` and `module_changelog.go`.
- **PR 5**: T021 first; then T022, T039 and T045 are separate files. T023 and T031 both edit `ModuleCard.tsx`, one after the other.

## Implementation strategy

**MVP**: phases 1 and 2, US1 and the design of its screens. It answers the request: nobody updates from the panel without seeing the notes. T046 to T048 give it real notes, first of all for Project Zomboid.

**Do not release US1 without US2.** Modules that follow the newest version would still take an important update with no warning.

US3 and US4 can ship later without changing what came before.

## Requirement coverage

| Requirement | Tasks |
|---|---|
| FR-001, FR-002 | T004, T005 |
| FR-003 | T007, T008, T009, T044, T045 |
| FR-004, FR-025 | T021 |
| FR-005 | T040 |
| FR-006 | T047 |
| FR-007 | T043 |
| FR-008, FR-009 | T015, T022, T023 |
| FR-010 | T015, T017, T022 |
| FR-011 | T016, T022 |
| FR-012, FR-013 | T017 |
| FR-014 | T012, T015, T022 |
| FR-015, FR-018 | T026, T027 |
| FR-016 | T031, T052 |
| FR-017 | T026, T030 |
| FR-019 to FR-022 | T033, T035, T036 |
| FR-023 | T037, T038, T039 |
| FR-024 | T018 |
| FR-026 | T012 |
| FR-027 | T024, T032, T054 |
| FR-028 | T007, T055 |
| FR-029 | T048 |
| SC-001, SC-004 | T019, T022, T028, T050 |
| SC-002, SC-006 | T022, T039, T056 |
| SC-003 | T057 |
| SC-005 | T047 |
| SC-007 | T026, T055 |
