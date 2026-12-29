# Tasks: Custom game version (spec 050)

**Input**: `specs/050-custom-game-version/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). All decisions OD-1 to OD-6 settled.

**Tests**: required by the constitution (Principle I) and the coverage gates. Every new or changed test needs valgul's sign-off on a card (file, before/after, why) before it is pushed, and a fresh-agent review of only the test diff. Tests run in CI only (CLAUDE.md rule 8).

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**PRs (OD-6)**: one Gameplane PR on branch `feat/050-custom-game-version` (T001-T034 incl. T003a and T009a, T036-T040) and one module PR on branch `feat/050-minecraft-custom-version` in `GameplanePanel/module` (T035). The modules pointer bump (T041) goes into the Gameplane PR once the module PR merges, or a follow-up bump PR if the Gameplane PR merges first. T042 (quickstart walk on the test cluster) comes after both merge and a module republish.

**User stories** (spec scenarios): US1 create on a custom version (scenario 1, 5); US2 switch an existing server (scenario 3, includes snapshots, scenario 2); US3 Mods tab on a custom version (scenario 4); US4 modpacks offer a custom version (FR-007).

## Phase 1: Foundational (blocks every story)

- [X] T001 Add `CustomVersionSpec` (incl. optional `placeholder`), `CustomVersionLoader`, `CustomVersionImage` and `GameTemplateSpec.CustomVersion` to `operator/api/v1alpha1/gametemplate_types.go` per contracts/crd.md (OpenAPI limits only, no CEL; research R5); add `Custom bool \`json:"-"\`` to `GameVersion`.
- [X] T002 Add `CustomVersionSelection` and `GameServerSpec.CustomVersion` to `operator/api/v1alpha1/gameserver_types.go` with the patterns of data-model.md and the CEL rule "not both `version` and `customVersion`" on `GameServerSpec`.
- [X] T003 New stdlib-only module `gameversion/` (research R1): `go.mod` (`module github.com/GameplanePanel/gameplane/gameversion`), `gameversion.go` with plain types `Rule`, `Loader`, `ImageRange`, `Selection`, `Entry`, `Resolve(rule, sel) (Entry, error)`, release/weekly parsing and ordering (research R3), `CheckRule(rule) error` (portable pattern subset, bound order, open last entries, unique loaders; research R5), `VolumeKey(sel) string` (research R2), typed errors `ErrPattern`, `ErrLoader`, `ErrNoImage`, `ErrNotSupported`, `ErrInvalidRule` wrapped with `%w`; `specs.md`.
- [X] T003a Wire `gameversion/`: `go.work`; `GO_MODULES` in `Makefile`; `require` + `replace => ../gameversion` in `operator/go.mod`, `api/go.mod`, `gp-module/go.mod` (pattern of `gameaction`, `api/go.mod:9-12`); `COPY gameversion/` in `operator/Dockerfile`, `api/Dockerfile` and wherever gp-module is built; coverage minimum 90 and the repository map line in `AGENTS.md`; CI path filters and the coverage config wherever `gameaction` is listed (`grep -rn gameaction .github hack Makefile .testcoverage*`).
- [X] T004 Run `make generate && make manifests`; commit deepcopy, `operator/config/crd/`, `charts/gameplane/charts/gameplane-crds/crds/`, `charts/gameplane/crd-manifests/` (CLAUDE.md rule 7). Check the generated GameServer CEL cost is accepted (CI `go (api/operator)` envtest applies the CRD).
- [X] T005 [P] Unit tests `gameversion/gameversion_test.go`: ordering table (1.7.10 < 1.16.5 < 1.16.6 < 1.17 = 1.17.0, `1.21-pre1` as 1.21, `26.1-snapshot-1`, `26.1-pre-2` and `26.1-pre2` as 26.1, 21w18a < 21w19a), the minecraft pattern (accepts the R4 forms, refuses `26w01a`, `1.7.10b`, `latest`), each range boundary of R4, each error, env order (loader env then versionEnv), `CheckRule` portable-syntax refusals, `VolumeKey` distinct for `1.21-pre1`/`forge` vs `1.21`/`pre1-forge`. **Sign-off card before push.**
- [X] T006 [P] Mirror both fields in `web/src/types.ts` (`GameTemplate.spec.customVersion`, `GameServer.spec.customVersion`).
- [X] T007 [P] New `web/src/lib/customVersion.ts`: TypeScript mirror of T003 (`resolveCustomVersion`, `compareVersions`, `imageTag`), pattern compiled with `new RegExp` inside try/catch (no client check when it fails, contracts/ui.md).

## Phase 2: US1 + US2 — the operator runs a custom version (P1) 🎯 MVP

- [X] T008 [US1] `operator/internal/controller/gameserver_version.go`: `resolveVersion` converts the template rule and selection to `gameversion` types, calls `Resolve` and returns a `GameVersion` with ID `<version>+<loader>` and `Custom: true` (error when the template has no rule or `CheckRule` fails); the mod volume key, `modVolumeName`, `modPVCName` and their callers `modVolumeMount`, `modVolume`, `reconcileModPVC` take the resolved `*GameVersion` so custom entries get `cmods-<gameversion.VolumeKey>` (research R2); catalog names unchanged.
- [X] T009 [US1] Record the resolved entry ID as the manifest game version in `operator/internal/controller/backup_manifest.go:194`, `recovery_manifest.go:86` and `restore_upload.go:98` (catalog servers unchanged).
- [X] T009a [US1] `operator/internal/controller/restore_upload.go:230` `archiveGameVersionOlder`: compare only the leading release number when the rest of each value is empty, `-<letters>` (catalog loader) or `+<loader>` (custom); equal numbers never warn; pre-release/rc/snapshot values never warn (research R2). Unit test cases in the existing restore upload tests. **Sign-off card before push.**
- [X] T010 [US2] Check `operator/internal/controller/gameserver_template_revision.go:223,303` (template revision moves re-resolve the version) and `gameserver_workload_guards.go:112` handle a custom selection, including a template update that drops `customVersion` (server fails loudly, as for a removed catalog id).
- [X] T011 [P] [US1] Operator envtest (existing version envtest file or new `operator/internal/controller/gameserver_custom_version_envtest_test.go`): custom → image/env order/`cmods-` PVC; bad pattern/loader/no image/bounded last range → condition; catalog ⇄ custom switch keeps both PVCs. **Sign-off card before push.**
- [X] T012 [US1] `operator/specs.md`: version resolution section names the custom branch, volume prefix and manifest value.

## Phase 3: US1 + US2 — the API accepts and validates it (P1)

- [X] T013 [US1] `api/internal/handlers/resources.go` `validateAndProtectGameServer`: decode the template's `spec.customVersion` into `gameversion.Rule` (JSON round trip of the unstructured map) and resolve `spec.customVersion`, map T003 errors to 400 with the keys of contracts/api.md; reject both fields set; same permission path as `spec.version`.
- [X] T014 [P] [US1] Add the five `server.custom_version.*` messages to the English pack in `i18n/` (and the message catalog the API uses for error keys).
- [X] T015 [P] [US1] API envtest for T013 (new `api/internal/handlers/custom_version_envtest_test.go` or the existing server validation suite): each 400, success create, success switch, servers:write required. **Sign-off card before push.**
- [X] T016 [US1] `api/specs.md`: GameServer validation section.

## Phase 4: gp-module validates the rule (P1)

- [X] T017 [P] `gp-module/internal/validator/`: `customVersion` checks of research R5 through `gameversion.CheckRule` (pattern compiles, portable syntax, loaders unique, bounds parse and increase, last entry open in each list) plus pinned images and loader names known to `capabilities.mods.loaders` or loader-less.
- [X] T018 [P] Validator unit tests (valid minecraft-java style rule; one case per failure). **Sign-off card before push.**
- [X] T019 [P] `gp-module/specs.md` and `docs/module-authoring.md`: document `customVersion` with the minecraft-java example.

## Phase 5: Design (blocks every dashboard task)

- [X] T020 Design in `design.fig` (OpenPencil): wizard version step with the Custom version card (empty, filled valid, invalid), Settings → Version with the card (selected custom server), review row, modpack picker row with a custom target and its confirm dialog; light and dark; mobile width. Run `hack/design/fig-export.ts` and commit `assets/design-export/` with it. Post screenshots to valgul before React work (Principle II).

## Phase 6: US1 + US2 — the dashboard offers it (P1)

- [X] T021 [US1] `web/src/lib/capabilities.ts` `activeVersion`: return the resolved custom entry (T007) when `gs.spec.customVersion` is set; `resolveModVolume` and `web/src/lib/jvmStartup.ts` then follow it unchanged.
- [X] T022 [US1] `web/src/routes/CreateServer.tsx` version step: Custom version card per T020/contracts/ui.md; state gains `customVersion`; the field shows `customVersion.placeholder` when set; the created spec carries `customVersion` and no `version`; review row; the generated YAML preview (line ~1456) prints `customVersion`.
- [X] T023 [US2] `web/src/routes/tabs/settings/Version.tsx`: Custom version card in the radio group; picking a catalog entry clears `customVersion`, saving a custom one clears `version`.
- [X] T024 [P] [US1] i18n strings for T022/T023 in the shared English pack (`web.routes.create_server.custom_*`, `web.routes.tabs.settings.version.custom_*`).
- [X] T025 [P] [US1] vitest: `web/src/lib/customVersion.test.ts` (mirror of T005 table), wizard custom step (`web/src/routes/CreateServer_custom_version.test.tsx`), Settings → Version custom card (`web/src/routes/tabs/settings/Version_custom.test.tsx`). **Sign-off card before push.**
- [X] T026 [US2] Browser smoke test (Chrome MCP, sonnet) of wizard and Settings against the design export, light/dark, 1440 and 390 widths. Done 2026-12-10 in mock mode (Playwright): no horizontal overflow, drawer and wizard match the export. Seen, not from spec 050: at 390 the wizard footer squeezes any validation message and pushes the Continue button past the edge on every step.

## Phase 7: US3 — Mods tab on a custom version (P2)

- [X] T027 [US3] `api/internal/handlers/registry.go`: `activeVersionEntry` takes the server and returns the custom entry as a map (`id`, `loader`, `gameVersion`); update callers in `registry.go`, `registry_server_version.go` (`currentServerVersionID`), `mod_updates.go`, `registry_modpack.go`.
- [X] T028 [P] [US3] API envtest: Mods search/versions/updates filters on a custom server. **Sign-off card before push.**
- [X] T029 [US3] Check `web/src/routes/tabs/Mods.tsx` and `Modpacks.tsx` (they read `activeVersion`) show the custom version label; no other change expected.

## Phase 8: US4 — modpacks offer a custom version (P2)

- [X] T030 [US4] `api/internal/handlers/registry_server_version.go`: `matchServerVersions` adds the custom target after exact and closest entries (research R7); `serverVersionTarget` accepts `body.customVersion`.
- [X] T031 [US4] `api/internal/handlers/registry_modpack.go`: install body `customVersion`; one update writes `spec.customVersion` and removes `spec.version` (and the reverse for a catalog target); both set → 400 `server.modpack.server_version_both_set` (new message in the English pack).
- [X] T032 [P] [US4] API envtest: rows name a custom target only when no catalog entry can run the pack and an image covers it; install write; servers:write. **Sign-off card before push.**
- [X] T033 [US4] `web/src/components/modpack-version-picker.tsx` and `modpack-confirm-dialog.tsx`: custom target label and "changes from … to … (custom)"; vitest additions to the existing picker/dialog tests. **Sign-off card before push.**
- [X] T034 Amend `specs/done_035-curseforge-modpacks/contracts/api-modpack.md` (it documents `serverVersion` in the install body and version rows) with the `customVersion` target of contracts/api.md.

## Phase 9: Module (GameplanePanel/module PR)

- [X] T035 `minecraft-java/template.yaml`: `customVersion` block of contracts/crd.md with the catalog's pinned digests; version 2.15.0 in `template.yaml` and `module.yaml`; module changelog line; `README.md` section "Custom version"; regenerate `.schema/gametemplate.schema.json` from the Gameplane CRD (per `.schema/README.md`); `gp-module validate` passes in the module CI. Done in GameplanePanel/module#91.

## Phase 10: E2E, docs, changelog

- [X] T036 [P] e2e `test/e2e/gameserver_custom_version_e2e_test.go` (`TestGameServer_CustomVersion`, operator bucket in `test/e2e/buckets.sh`): busybox template with a customVersion rule; custom selection renders image/env/`cmods-` PVC and rolls out; switch to catalog and back. **Sign-off card before push.**
- [X] T037 [P] e2e `TestGameServer_MinecraftJavaCustomVersionBot_Joined` in `test/e2e/minecraft_bot_e2e_test.go` (or a new file), registered in `bucket_bot_heavy`: trimmed vanilla template with a customVersion rule, server on `customVersion {version: "1.21.4", loader: vanilla}`, JOINED depth (research R8). **Sign-off card before push.**
- [X] T038 [P] `web/specs.md`: version picker section.
- [X] T039 [P] `changelog/unreleased/<PR>-custom-game-version.md` (feature: custom Minecraft version in the picker; new CRD fields).
- [ ] T040 Full code review of the PR diff (Claude), every CodeRabbit item fixed or skip agreed, 0 unresolved threads, merges cleanly, CI green; report overlap with Baylem's #1237 (research R9) on the PR.
- [X] T041 After the module PR merges: bump `modules` to its merged master SHA in the Gameplane PR (`git add modules`), or a follow-up bump PR.
- [ ] T042 After merge and a module republish: walk `quickstart.md` on the test cluster (never valgul's real install).

## Dependencies

- T001-T004 and T003a block everything. T003 blocks T005, T007, T008, T013, T017.
- T008 blocks T009-T011. T013 blocks T015, T027, T030.
- T020 (design) blocks T021-T026, T033.
- T027 blocks T030-T032. T035 blocks T037 only in spirit (the e2e uses its own trimmed template), and T041.
- T040 last before merge; T041 after the module PR merges; T042 after both.

## Parallel examples

- After T003a and T004: T005, T006, T007, T017 together.
- After T013: T014, T015, T016 together; T027 can start.
- During T020 (design): all API/operator work (T008-T019, T027-T032) continues.

## Implementation strategy

MVP = Phases 1-6 (create and switch to a custom version end to end). Phases 7-8 add the Mods tab and modpack behaviour in the same PR (OD-6). Build through workflows (CLAUDE.md rule 13): one scout brief per phase, haiku fix agents, sonnet review of the diff against the brief.
