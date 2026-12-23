# Tasks: Pterodactyl egg import (spec 056)

**Input**: `specs/056-egg-import/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 to OD-4 settled, no open decision.

**Tests**: required by the constitution (Principle I), SC-004 to SC-007 and the coverage gates. They run in CI only; locally only `go build ./...` and `npx tsc --noEmit`. Any change to an existing test, and the new test files of each PR, need the maintainer's sign-off on a card (file, before and after, why) before they are pushed.

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**User stories**: US1 turn an egg into a template (P1); US2 run a server that installs its game first (P1); US3 know what will not work (P2); US4 see what an egg runs before trusting it (P2); US5 adjust, share and update (P3).

US2 comes before US1. Both are P1; US2 works alone with a hand-written module, while an egg imported without it gives a server that cannot start.

**Pull requests**: a GitHub stack in Gameplane, each part green by itself.

| PR | Branch | Tasks |
|---|---|---|
| 1 | `feat/056-1-template-fields` | T001 to T010 |
| 2 | `feat/056-2-install-step` | T011 to T025 |
| 3 | `feat/056-3-launch-edits-stop` | T026 to T040 |
| 4 | `feat/056-4-converter` | T041 to T056 |
| 5 | `feat/056-5-wizard` | T057 to T069 |
| 6 | `feat/056-6-report-safety` | T070 to T082 |
| 7 | `feat/056-7-update` | T083 to T091 |
| 8 | `feat/056-8-finish` | T092 to T102 |

Every PR can ship by itself: a template without the new fields behaves as before, and the import button appears only with PR 5.

---

## Phase 1: Setup

- [ ] T001 Create the first branch from current `master`. Check whether PR #1237 (spec 039), spec 054 or the operator scaling work merged; if so, correct the rights in `specs/056-egg-import/contracts/rest-api.md` and the file names below.
- [ ] T002 Measure the room left before anything builds on the new fields: size of the chart package against Helm's release limit, and size and rule cost of the GameTemplate CRD with the fields of `contracts/template-fields.md` added. Write the numbers into `specs/056-egg-import/research.md` as R18. If they do not fit, stop and ask the maintainer with a decision card.
- [ ] T003 [P] Collect one real egg file for each of `PTDL_v1`, `PTDL_v2`, `PLCN_v1`, `PLCN_v2`, `PLCN_v3` (JSON and YAML where the version has both), by exporting from a Pterodactyl and a Pelican panel started for this in containers. Store them in `eggpkg/testdata/formats/` with their source and licence in a `README.md`, and correct the table in `specs/056-egg-import/research.md` R1. A version that cannot be obtained goes to the maintainer as a decision card: the reader must not be written from guesses.
- [ ] T004 [P] Store the name, library address and SHA-256 of each of the 30 sample eggs in `specs/056-egg-import/sample.csv`. Do not commit the eggs themselves: Gameplane does not redistribute them.

## Phase 2: Foundational (blocks every story)

- [ ] T005 Add the GameTemplate fields of `contracts/template-fields.md` to `operator/api/v1alpha1/gametemplate_types.go` (`install`, `startScript`, `configEdits`, `readyText`, `stopSignal`, `pattern`, `trueValue`, `falseValue`, `acceptance`) with type and length limits only, and `status.install`, the phase `Installing` and the condition names to `operator/api/v1alpha1/gameserver_types.go`. Run `make generate && make manifests`; commit deepcopy, `operator/config/`, and both chart CRD folders together.
- [ ] T006 `operator/internal/controller/template_abilities.go`: check the fields in Go (stop command and signal together, `SIGINT` without a console, bad pattern, missing digest) and refuse the server with a clear condition; add the install image to `validateTemplateImages` in `operator/internal/controller/gameserver_workload_guards.go`.
- [ ] T007 [P] The same checks in `gp-module/internal/validator/abilities.go`, called from `validator.go`, plus the new keys in `schema.go` and the rule that these fields need `gameplaneMinVersion`.
- [ ] T008 [P] Setting checks: `pattern`, `trueValue`, `falseValue` and `acceptance` in `operator/internal/controller/gameserver_config.go` and `web/src/lib/validation.ts`. The dashboard may skip a pattern its own engine cannot read; the operator decides.
- [ ] T009 [P] Show `Installing` wherever server phases are listed: `web/src/types.ts`, `web/src/components/ui/PhaseChip.tsx`, `web/src/lib/fleet.ts`, `web/src/routes/Servers.tsx`, `web/src/routes/Share.tsx`, `web/src/components/server/ServerActionsCard.tsx`, API filters, and condition texts through `operator/hack/condition-ids/main.go`. List what the MCP server and the mobile app need as follow-ups in `specs/056-egg-import/plan.md`; change neither repository here.
- [ ] T010 [P] Tests for T006 to T008 in `operator/internal/controller/template_abilities_test.go`, `gp-module/internal/validator/abilities_test.go` and `web/src/lib/validation_pattern.test.ts`; a template without the new fields gives the same pod as before (FR-035).

**Checkpoint**: templates can declare the new abilities; nothing acts on them yet.

---

## Phase 3: US2, run a server that installs its game first (P1)

**Goal**: a template with an install step gives a server that installs once, starts, turns ready when its console says so, and stops the way it asks.

**Independent test**: a hand-written module with a fake game: quickstart V2, V3, V4 and V6 without the import.

### Install step

- [ ] T011 [US2] `agent/internal/installrun/`: runner per `contracts/install-step.md` (marker, process group, time and space limits, empty and nearly empty result, secrets replaced in the output, owner change as root, result as JSON), and the subcommand `install-run` in `agent/cmd/main.go`. It must run in an image with no other program than a shell.
- [ ] T012 [P] [US2] Tests `agent/internal/installrun/*_test.go`: success, exit code, nothing installed, less than 1 MiB, time limit, space limit, script that ignores `SIGTERM`, script that leaves a background process, marker present, marker write interrupted, secret split over two writes.
- [ ] T013 [US2] `operator/internal/controller/gameserver_install.go`: state machine of `data-model.md` and pod of `contracts/install-step.md`, modelled on `gameserver_files.go`: hold the game at zero, wait until the file-only pod is gone, create `<server>-install`, read its result, up to 3 repeats for a lost pod and none for a failed script, `status.install`, conditions, request annotation.
- [ ] T014 [US2] Call it in the right order in `operator/internal/controller/gameserver_controller.go` (after the desired replicas, before the StatefulSet), and derive the phase in `gameserver_status.go`.
- [ ] T015 [US2] `operator/internal/controller/gameserver_launch.go`: ConfigMap `<server>-launch` with install and start script; environment of the install pod computed from the game's settings and limits, without RCON values.
- [ ] T016 [US2] Security of the install pod in `operator/internal/controller/workload_security.go`: restricted context by default, root only when restricted mode is off, no service account token (OD-1, FR-027, FR-028).
- [ ] T017 [US2] Lifecycle lock: new owner kind for installs in `operator/internal/controller/lifecycle_operation.go`; backup, restore, wipe, sleep, rollout and file-only access wait for it, and it waits for them. Node choice as the game pod, including `game-worker-admission.yaml`.
- [ ] T018 [US2] Restore, clone and wipe: record `Installed` when files arrive without a marker (`operator/internal/controller/restore_lifecycle.go` and the clone path); check that the wipe in `gameserver_wipe.go` removes `.gameplane/`.
- [ ] T019 [P] [US2] Extend the public egress policy to `gameplane-install` in `charts/gameplane/templates/networkpolicies.yaml`, without the API server rule; assertions in `charts/tests/check_network_isolation.py` and `check_workload_security.py`.
- [ ] T020 [P] [US2] Envtest `operator/internal/controller/gameserver_install_envtest_test.go`: every transition of the state diagram, operator restart in each state, suspended new server, stop during an install, template update does not reinstall (FR-032), storage that one node can mount.
- [ ] T021 [US2] `api/internal/handlers/server_install.go`: `POST /servers/{name}:install` with retry, reinstall, confirmation and backup first; `GET /servers/{name}/install`; rights in `api/internal/rbac/rbac.go`; audit entries; mount in `api/cmd/main.go`.
- [ ] T022 [US2] Live install output in `api/internal/ws/podlogs.go` for the install pod, falling back to `status.install.output`; the same for remote clusters.
- [ ] T023 [P] [US2] Tests `api/internal/handlers/server_install_envtest_test.go`: rights, wrong confirmation, failed backup stops the reinstall, audit, a server of another namespace.

### Design

- [ ] T024 [US2] Design in `design.fig` with OpenPencil, never by hand: phase "Installing" with live output, failed install with reason and **Try again**, **Reinstall** dialog with backup offer, notes "reinstall available" and "takes effect after a reinstall", "ready not confirmed", licence question and required settings in the create form; and for US1, US3, US4 and US5 the import window (source, what it runs, questions, report, done), the template's import page and the update view with conflicts. Desktop and mobile width, dark and light. Run `hack/design/fig-export.ts` and commit `assets/design-export/` with it.
- [ ] T025 [US2] Show the T024 screenshots to the maintainer and wait for approval before any task that writes React code. Screens: `assets/design-export/screenshots/`.

### Start, config edits, ready, stop

- [ ] T026 [US2] Mount the start script and set the environment in `buildGameContainer` (`operator/internal/controller/gameserver_controller.go`), with the `$` doubling of research R6 for user values of such templates.
- [ ] T027 [US2] `agent/internal/configedit/`: editor for `properties`, `ini`, `lines` and `json` per `contracts/config-edits.md`, and the subcommand `config-edit` in `agent/cmd/main.go`.
- [ ] T028 [P] [US2] `agent/internal/configedit/`: `yaml`, `xml` and `toml` in their own files, keeping comments and order. No new library without a note in `docs/dependencies.md`.
- [ ] T029 [P] [US2] Tests `agent/internal/configedit/*_test.go`: each format with comments, wildcard, new key, missing file, unreadable file, link out of the folder, line break in a value, a value that looks like a placeholder, ten runs with the same result (SC-007); fuzz tests for the parsers.
- [ ] T030 [US2] `operator/internal/controller/gameserver_config_edits.go`: fill placeholders, Secret `<server>-edits`, init container after `config-init`, condition `ConfigEdits`.
- [ ] T031 [US2] `operator/internal/controller/gameserver_ready_text.go`: follow the console of starting servers outside the reconcile loop, at most 50 at once, colour codes removed, restart after a lost connection, `GameReady`; phase in `gameserver_status.go`.
- [ ] T032 [US2] Stop signal in `operator/internal/controller/gameserver_stop_attach.go` and `softStop`: `SIGINT` as byte 3 through the terminal, `SIGTERM` and `SIGKILL` through pod deletion.
- [ ] T033 [P] [US2] Tests `operator/internal/controller/gameserver_ready_text_test.go`, `gameserver_config_edits_test.go` and `gameserver_stop_signal_test.go`: text across two reads, text with colour codes, text never seen, 60 servers starting, placeholder in a user's value, each signal, a game that ignores Ctrl+C.

### Dashboard and e2e

- [ ] T034 [US2] `web/src/components/server/InstallPanel.tsx` with output, reason, retry and notes; used in `web/src/routes/ServerDetail.tsx`; client methods in `web/src/lib/endpoints.ts` and types in `web/src/types.ts`. Needs T025.
- [ ] T035 [P] [US2] `web/src/components/server/ReinstallServerDialog.tsx`, opened from `ServerActionsMenu.tsx`.
- [ ] T036 [P] [US2] Licence question, required settings first, and the pattern message in `web/src/components/server/ConfigFields.tsx` and `web/src/routes/CreateServer.tsx`.
- [ ] T037 [P] [US2] Vitest files beside T034 to T036, mock data in `web/src/test/`, English texts in `i18n/locales/en`.
- [ ] T038 [US2] Fake game for tests `test/e2e/fixtures/egg-game/`: a small image that behaves like an egg image (start program that evaluates `STARTUP` twice), prints its settings, takes commands, writes a config file, saves on Ctrl+C; and a hand-written module that uses every new field.
- [ ] T039 [US2] E2e `test/e2e/install_step_e2e_test.go` in a new bucket `egg-import` (`test/e2e/buckets.sh`, `.github/workflows/ci.yaml`): quickstart V2, V3, V4 and V6 with that module, restore and clone included (SC-005, SC-007).
- [ ] T040 [P] [US2] Update `operator/specs.md`, `agent/specs.md`, `api/specs.md`, `gp-module/specs.md`, `web/specs.md`, `test/e2e/specs.md` and `docs/module-authoring.md` with the new fields.

**Checkpoint**: any module author can use an install step. No egg is involved yet.

---

## Phase 4: US1, turn an egg into a template (P1) 🎯 MVP together with US2

**Goal**: an admin gives Gameplane an egg, answers the questions, and has a working template in under 3 minutes.

**Independent test**: quickstart V1 and V7.

### Reader and converter

- [ ] T041 [US1] Create the Go module `eggpkg/` (`go.mod`, `specs.md`, `system-deps.toml`, `.testcoverage.yml` with minimum 90) and wire it where `themepkg` is listed: `go.work`, `GO_MODULES` in `Makefile`, `require` and `replace` in `api/go.mod` and `gp-module/go.mod`, `COPY` in `api/Dockerfile`, `.github/workflows/{ci,publish-edge,race-weekly}.yaml`, `.github/dependabot.yml`, `hack/ci_scope.py`, `.devcontainer/profiles.toml` (then `make devcontainers`), `docs/layout.md`, repository map and coverage line in `AGENTS.md` and `CLAUDE.md`.
- [ ] T042 [US1] `eggpkg/read.go`: all five versions, JSON and YAML, into the form of `data-model.md`, with its limits; unknown version refused by name; unknown fields collected by path. Needs T003.
- [ ] T043 [US1] `eggpkg/report.go`: report entries, outcomes, severities, and the walker that proves that every leaf of an egg has exactly one entry.
- [ ] T044 [US1] `eggpkg/convert.go`: `module.yaml` and `template.yaml` per `contracts/egg-mapping.md`, same input gives the same bytes; settings and rules in `eggpkg/settings.go`.
- [ ] T045 [US1] `eggpkg/startscript.go`: placeholders, quotes, extra-argument settings, settings that reach `eval`, `trap` or `sh -c`, `bash` or `sh`.
- [ ] T046 [P] [US1] `eggpkg/edits.go` and `eggpkg/stop.go`: config edits, placeholder names of both panels, stop commands and signals.
- [ ] T047 [P] [US1] `eggpkg/suggest.go`: ports, protocol, size, memory, secret settings, official module by Steam app ID or name (research R16).
- [ ] T048 [P] [US1] `eggpkg/packages.go`: packages an install script asks for, against a table of what known install images and `egg-installer` contain; choice of the image (OD-4) and the "probably needs root" warning.
- [ ] T049 [US1] Tests `eggpkg/*_test.go` with golden files in `eggpkg/testdata/`: the formats of T003, one small egg per rule and per edit format, every row of the mapping, start commands with nested quotes and `$( … )`, a start script run under `bash` with hostile values, leaf coverage (SC-004), fuzz tests for the reader.
- [ ] T050 [P] [US1] Image `egg-installer/`: `Dockerfile`, package stand-in for `apt`, `apt-get` and `apk`, `specs.md`, amd64 and arm64, including `xq`; wire like `sentinel` in `Makefile`, `.github/workflows/{ci,publish-edge,release}.yaml`, `.github/actions/build-e2e-images/action.yml`, `.github/dependabot.yml`, chart value `images.eggInstaller` and digests. Aim for less than the 0.96 GB of the trial.
- [ ] T051 [US1] A check in CI that the table of T048 matches what `egg-installer` really contains: `hack/check-egg-installer.sh`, run in the image job of `.github/workflows/ci.yaml`.
- [ ] T052 [US1] `gp-module/cmd/gp-module/import_egg.go` per `contracts/cli.md`; `package` ships the two extra files (`gp-module/internal/packager/packager.go`).
- [ ] T053 [P] [US1] Tests `gp-module/cmd/gp-module/import_egg_test.go`: exit codes, missing answers, `--offline`, `--overwrite`, output accepted by `validate`.
- [ ] T054 [P] [US1] Report texts `module.import.*` in `i18n/locales/en`, one plain sentence each, with a test that every message ID of `eggpkg` exists.
- [ ] T055 [US1] Convert all 253 public game eggs once with a script `hack/egg-corpus.sh` that downloads them into a temporary folder: no crash, no missing leaf, every start script passes `bash -n`. Write the numbers into `specs/056-egg-import/research.md` R2; nothing downloaded is committed.
- [ ] T056 [P] [US1] Update `gp-module/specs.md` and write `eggpkg/specs.md`.

### API

- [ ] T057 [US1] `api/internal/handlers/modules_import.go`: `inspect`, `convert` and `import` per `contracts/rest-api.md`, limits, report hash, audit; mount in `modules.go`, right `modules:manage` in `api/internal/rbac/rbac.go`.
- [ ] T058 [US1] Links in `api/internal/handlers/modules_import_fetch.go`: HTTPS, `netguard.IsPublic` at connection time for every redirect, size and time limits, no credentials.
- [ ] T059 [US1] Image lookup in `api/internal/handlers/modules_import_images.go` with `bundlefetch/oci`: digest, processor types, registry allow list, at most 4 at once.
- [ ] T060 [US1] `api/internal/handlers/module_upload.go`: accept `egg.json`, `egg.yaml` and `import.json`, check that the record is well formed, keep the size limit; confirm that the operator (`operator/internal/modsrc/`) ignores them.
- [ ] T061 [US1] Remote clusters and standalone panels: choose the cluster as in `api/internal/handlers/modules_cluster.go` (FR-034).
- [ ] T062 [P] [US1] Tests `api/internal/handlers/modules_import_test.go` and `modules_import_envtest_test.go`: rights, leaving creates nothing (FR-005), changed report gives `409`, private address, redirect to a private address, oversized file, name of an official module, missing image, reserved port, same `template.yaml` as the command line (FR-007).

### Dashboard

- [ ] T063 [US1] `web/src/routes/ModuleImport.tsx`: steps source (file, paste, link, address of the public library), what it runs, questions, report, done; several files one after the other; route in `web/src/router/tree.tsx`, button in `web/src/routes/Modules.tsx`. Needs T025.
- [ ] T064 [P] [US1] `web/src/components/modules/import/EggQuestions.tsx`: ports, sizes, images with a free entry, start command, secret settings, time limit.
- [ ] T065 [P] [US1] Client methods and types in `web/src/lib/endpoints.ts` and `web/src/types.ts`; "imported" label in `web/src/components/modules/ModuleCard.tsx`, never "official" or "verified".
- [ ] T066 [US1] Vitest `web/src/routes/ModuleImport.test.tsx` and tests beside T064; every text of an egg is shown as text, also with markup in it (FR-029).
- [ ] T067 [US1] Browser smoke test in mock mode against the design export: light, dark, 1440 and 390 width, keyboard only. Screens: `web/src/routes/ModuleImport.tsx`.
- [ ] T068 [US1] E2e `test/e2e/egg_import_e2e_test.go` in bucket `egg-import`: import a fixture egg through the API, create a server, install, ready, command, stop; the same through `gp-module`; one run on a second cluster.
- [ ] T069 [P] [US1] Update `api/specs.md` and `web/specs.md`.

**Checkpoint (MVP)**: quickstart V1 works with the real Paper egg.

---

## Phase 5: US3, know what will not work (P2)

**Goal**: the report says everything that changed or is missing, before the import and afterwards.

**Independent test**: an egg with one item of each unsupported kind; every one is in the report with its effect.

- [ ] T070 [US3] `web/src/components/modules/import/ImportReport.tsx`: blocking entries first, then warnings, changes, left out, carried over (closed), with counts; official module named and linked first.
- [ ] T071 [US3] `GET /modules/{name}/import` in `api/internal/handlers/modules_import.go`; import page on the module with report, source and the original egg for download: `web/src/components/modules/import/ImportOrigin.tsx`.
- [ ] T072 [P] [US3] Fixture egg `eggpkg/testdata/unsupported.json` with one item of each unsupported kind; golden report; vitest for T070 and T071 beside the components.
- [ ] T073 [US3] Failure texts on the server page for every reason of `contracts/install-step.md`, each with one next step, in `web/src/components/server/InstallPanel.tsx` and `i18n/locales/en` (SC-003).
- [ ] T074 [US3] E2e in bucket `egg-import`: the unsupported egg imports with a full report; an egg without an image is refused. File: `test/e2e/egg_import_report_e2e_test.go`.

---

## Phase 6: US4, see what an egg runs before trusting it (P2)

**Goal**: script, images and start command can be read before confirming, and a hostile script reaches nothing.

**Independent test**: quickstart V5.

- [ ] T075 [US4] `web/src/components/modules/import/EggContents.tsx`: whole script with line numbers, all images, start command as in the egg and as Gameplane runs it, settings proposed as secret; confirming needs this step to have been opened.
- [ ] T076 [US4] Hostile fixture `test/e2e/fixtures/hostile-egg.json`: tries the API server, cluster DNS names, the panel, another server, the node's metadata address, private addresses, root, files outside its folder, a link out of the volume, a full disk, an endless run, a process left behind.
- [ ] T077 [US4] E2e `test/e2e/egg_hostile_e2e_test.go` in bucket `egg-import`: quickstart V5, every attempt fails and says so, a second server stays healthy (SC-006). Needs a network plugin that enforces policies.
- [ ] T078 [US4] E2e for hostile settings in `test/e2e/egg_hostile_e2e_test.go`: server name and message with quotes, `;`, `$( … )`, `$(NAME)`, `$$` and `{{ }}` through start script and every edit format (FR-019).
- [ ] T079 [P] [US4] Tests that secrets stay secret: not in the report, the audit log, the install output or `status.install`. Files: `api/internal/handlers/modules_import_secret_test.go`, `operator/internal/controller/gameserver_install_secret_test.go`.
- [ ] T080 [US4] Root path on a panel with the restricted setting off: e2e that a package installs and the files belong to the server's user. File: `test/e2e/egg_root_e2e_test.go`.
- [ ] T081 [P] [US4] Threats and limits in `docs/security.md`: what an imported script can do, what it cannot, what an admin accepts with the restricted setting off.
- [ ] T082 [US4] Security review of the runner, the start script conversion, the link fetcher and the editor by a fresh reviewer, against `contracts/` and research R4 and R6; fix what it finds. Result in `specs/056-egg-import/checklists/security.md`.

---

## Phase 7: US5, adjust, share and update (P3)

**Goal**: an imported template lives like any module and can take a newer egg without losing the admin's changes.

**Independent test**: quickstart V8.

- [ ] T083 [US5] `eggpkg/update.go`: three-way comparison of `data-model.md` per field, setting, port, image and edit; the same egg by `uuid`, or author and name.
- [ ] T084 [P] [US5] Tests `eggpkg/update_test.go`: every row of the table, renamed setting, removed setting, admin changed the start script, older converter version.
- [ ] T085 [US5] `POST /modules/{name}/import/check` and `/update` with dry run and conflicts in `api/internal/handlers/modules_import_update.go`; new minor version; servers follow by the normal update rules.
- [ ] T086 [US5] Operator: `reinstallAvailable` when the script or install image changed, never a reinstall by itself, in `operator/internal/controller/gameserver_install.go`.
- [ ] T087 [US5] `web/src/components/modules/import/ImportUpdate.tsx`: what changed, conflicts with no default choice, "Check for a new version" for link imports.
- [ ] T088 [US5] Module builder: open, save and export an imported template with the new fields and the two extra files: `api/internal/handlers/modules_builder.go`, `web/src/components/modules/BuildModuleDialog.tsx`. An export shows its origin as stated by the file.
- [ ] T089 [P] [US5] Tests: `api/internal/handlers/modules_import_update_envtest_test.go` and vitest for T087 and T088.
- [ ] T090 [US5] E2e `test/e2e/egg_update_e2e_test.go` in bucket `egg-import`: quickstart V8 with export to and install on a second panel; running servers are not restarted by the install part.
- [ ] T091 [P] [US5] Update `api/specs.md`, `web/specs.md` and `eggpkg/specs.md`.

---

## Phase 8: Polish and delivery

- [ ] T092 `docs/egg-import.md`: guide for people coming from Pterodactyl (export an egg, what is carried over, what is not, moving files by SFTP, reinstall, root), linked from `README.md` and `docs/agent-architecture.md` (FR-037).
- [ ] T093 [P] Upgrade check in the `upgrade` bucket: pod template of existing servers unchanged by this feature (FR-035). File: `test/e2e/` upgrade tests.
- [ ] T094 [P] Accessibility and translation pass over the new screens: keyboard, screen reader names, longest texts at 390 width, French pack, `i18n-check` clean. Files: `web/src/routes/ModuleImport.tsx`, `web/src/components/modules/import/`, `i18n/locales/`.
- [ ] T095 [P] Changelog entries in `changelog/unreleased/`, one per PR that users notice.
- [ ] T096 [P] `FEATURES.md`, `docs/roadmap.md`, `docs/dependencies.md` and the repository map in `AGENTS.md` and `CLAUDE.md`; website feature list, roadmap and a docs page in `GameplanePanel/website`, designed in `website.fig` first; pointer bump.
- [ ] T097 Workflow `.github/workflows/egg-sample.yaml`, started by hand: for each line of `specs/056-egg-import/sample.csv` download, compare the checksum, import, install, wait for ready, stop; one row per egg as a result. Split over several runners because of the disk; large Steam games one per runner.
- [ ] T098 Run the sample on a default panel and join every server that turned ready: with the existing join tests of `test/e2e` where the game has one, otherwise by a person who owns the game. Record installed, ready, joined or the shown reason in `specs/056-egg-import/sample-result.md` (SC-002, SC-003, SC-004).
- [ ] T099 Fix what T098 finds in the converter, runner or editor. If fewer than 25 of 30 eggs work and the cause is not an egg that is broken everywhere, bring the number and the causes to the maintainer as a decision card before the release. File: `specs/056-egg-import/sample-result.md`.
- [ ] T100 Quickstart walk V1 to V9 and V11 on the disposable test cluster, including time for V1 (SC-001) and five people for V11 (SC-008). Record in `specs/056-egg-import/quickstart.md`.
- [ ] T101 Release by the maintainer, with `egg-installer` among the published images. Notes: `CHANGELOG.md`, `docs/release-notes.md`.
- [ ] T102 Archive the spec: `git mv specs/056-egg-import specs/done_056-egg-import` with reference updates, after everything is merged and walked.

---

## Coverage of the spec

| Requirement | Tasks |
|---|---|
| FR-001, FR-002 | T057, T063 |
| FR-003 | T003, T042, T049 |
| FR-004 | T058, T062 |
| FR-005, FR-006 | T047, T057, T062, T063, T064 |
| FR-007 | T052, T053, T062, T068 |
| FR-008 | T044, T060, T065 |
| FR-009 | T044, T059, T064 |
| FR-010, FR-011, FR-012 | T008, T044, T047, T064 |
| FR-013 | T060, T065, T071 |
| FR-014 | T005, T011, T013, T048 |
| FR-015 | T013, T022, T034 |
| FR-016 | T021, T035 |
| FR-017 | T015, T026, T045 |
| FR-018 | T027, T028, T030 |
| FR-019 | T026, T029, T045, T049, T078 |
| FR-020 | T031, T033 |
| FR-021 | T032, T033 |
| FR-022 | T044, T068 |
| FR-023 | T005, T008, T036, T044 |
| FR-024, FR-025 | T043, T049, T070, T074 |
| FR-026 | T047, T070 |
| FR-027, FR-028 | T016, T019, T048, T077, T080 |
| FR-029 | T042, T066 |
| FR-030 | T021, T057 |
| FR-031 | T083 to T090 |
| FR-032 | T020, T086 |
| FR-033 | T085, T087 |
| FR-034 | T061, T068 |
| FR-035 | T010, T093 |
| FR-036 | T054, T094 |
| FR-037 | T092 |
| SC-001, SC-008 | T100 |
| SC-002, SC-003 | T073, T097 to T099 |
| SC-004 | T043, T049, T055, T098 |
| SC-005, SC-007 | T020, T029, T039 |
| SC-006 | T077 |

## Dependencies

```mermaid
flowchart LR
    S[Setup T001-T004] --> F[Foundation T005-T010]
    F --> US2[US2 T011-T040]
    F --> C[Converter T041-T056]
    US2 --> US1[US1 API and screens T057-T069]
    C --> US1
    US1 --> US3
    US1 --> US4
    US1 --> US5
    US3 --> P[Polish]
    US4 --> P
    US5 --> P
```

- T002 decides whether the fields fit; nothing else starts before it.
- T003 blocks T042. It needs two foreign panels running in containers, so start it first.
- T025 (design approval) blocks every React task: T034 to T037, T063 to T067, T070, T071, T073, T075, T087, T088. T009 only adds a phase to existing screens.
- The converter (T041 to T056) needs only T005 and can be written beside US2.
- US3, US4 and US5 are independent of each other once US1 is in.
- T098 and T100 to T102 need people.

## Parallel work

- **Foundation**: T007, T008 and T009 after T005.
- **US2**: runner (T011, T012), operator (T013 to T018), chart (T019), API (T021 to T023), editor (T027 to T029) and design (T024) are separate lines.
- **US1**: converter (T042 to T049), image (T050), API (T057 to T062) and dashboard on mock data (T063 to T066).
- **US3, US4, US5**: whole phases side by side.

## Strategy

1. **MVP**: Phases 1 to 4, US2 and US1 together. An admin imports Paper and plays.
2. Prove the sandbox with the hostile egg (US4) before the feature is announced, and before US5.
3. Run a first pass of the sample (T097) as soon as the MVP is in, not only at the end: it shows early whether 25 of 30 is realistic.
