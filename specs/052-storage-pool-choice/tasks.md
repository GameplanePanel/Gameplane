# Tasks: Storage choice for game servers (spec 052)

**Input**: `specs/052-storage-pool-choice/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 to OD-3 settled.

**Tests**: required by the constitution (Principle I) and the coverage gates. Every new or changed test needs the maintainer's sign-off on a card (file, before/after, why) before it is pushed, then a fresh-agent review of only the test diff. The three replacements named in OD-3 are already signed off. Tests run in CI only (CLAUDE.md rule 8).

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**PR**: one Gameplane PR on branch `feat/052-storage-pool-choice` (T001 to T032). T033 comes after the merge.

**User stories**: US1 pick the storage of a new server (P1); US2 see where a server's data is (P2); US3 type a name (P3).

## Phase 1: Setup

- [x] T001 Create `feat/052-storage-pool-choice` from `master`. Check whether PR #1237 (spec 039) has merged; if it has, re-check the permission name in `api/internal/rbac/rbac.go` and the wizard structure in `web/src/routes/CreateServer.tsx` against research R10 and correct `contracts/api.md` before coding. Check whether spec 053 (PR #1343) has shipped the shared `web/src/components/ui/ClusterPicker.tsx` and `web/src/lib/useClusterChoices.ts`; if not, T015 creates them to 053's `contracts/ui.md`.

## Phase 2: Foundational (blocks US1 and US2)

- [x] T002 New `operator/internal/controller/gameserver_storageclass.go`: one function that returns the class for a new PVC from the server, the template, `DefaultStorageClassName` and an optional data PVC class, in the two orders of data-model.md; plus a helper that reads the `<server>-data` PVC and returns its class (empty when the PVC is missing or has none). Other read errors are returned wrapped with `%w`.
- [x] T003 Use T002 in `reconcilePVC` (`operator/internal/controller/gameserver_controller.go`, no data class passed, order unchanged), `reconcileExtraPVCs` (`gameserver_extravolumes.go`; delete `extraVolumeStorageClass`) and `reconcileModPVC` (`gameserver_version.go`), the last two passing the data PVC's class (FR-007). Update the precedence comments on the `DefaultStorageClassName` field and on `reconcileExtraPVCs`. Existing PVCs are never modified.
- [x] T004 Add optional `StorageClassName string` (`json:"storageClassName,omitempty"`) to `GameServerStatus` in `operator/api/v1alpha1/gameserver_types.go`; run `make generate && make manifests` and commit deepcopy, `operator/config/crd/`, `charts/gameplane/charts/gameplane-crds/crds/` and `charts/gameplane/crd-manifests/` together.
- [ ] T005 Design in `design.fig` through OpenPencil or Figma, per contracts/ui.md: wizard "Step 3 Configure" (`vUqMl`) with the Storage dropdown beside the size, closed; the open list with default, tag and "Type a name"; the typed name with its warning; the list-unavailable text box; the no-default warning; "Step 5 Review" (`UMJli`) with the storage; "Settings · Resources" (`E0ypH`) with the read-only row; light and mobile variants of the wizard step and Settings. Apply the same field to the other Step 3 and Resources frames (`NLu2I`, `1163467012-259`, `1163467012-906`, `1163467012-1553`, `NqaaU`). Run `hack/design/fig-export.ts` and commit `assets/design-export/` with it. The maintainer approves the screenshots before T015, T016 and T022.

**Checkpoint**: servers created with the default behave as before; design approved.

## Phase 3: US1, pick the storage of a new server (P1) 🎯 MVP

**Goal**: a dropdown in the wizard places all volumes of a new server on the chosen storage.

**Independent test**: with two StorageClasses, create one server on each and compare the class of their PVCs (quickstart steps 1, 2, 4 and 5).

### API

- [x] T006 [US1] New `api/internal/handlers/storage_classes.go`: `GET /storage-classes` per contracts/api.md. Resolve cluster and namespace like `/servers`; list StorageClasses with the selected cluster's typed client under a 4 second timeout (the browser gives up after 5); sort by name; return name, provisioner and default flag only. Default for the home cluster: install value, else the newest class annotated `storageclass.kubernetes.io/is-default-class: "true"`, else `none`; `unknown` for a remote cluster. A failed or forbidden list is logged and returns 200 with `available: false` and `items: []`.
- [x] T007 [US1] Add the rule `GET storage-classes` → `servers:write` in `api/internal/rbac/rbac.go` and mount the handler in `api/cmd/main.go`, passing `cfg.gameDataStorageClass`.
- [x] T008 [P] [US1] Unit tests `api/internal/handlers/storage_classes_test.go`: sorted list without parameters or annotations; `install`, `cluster` (two defaults, newest wins), `none` and `unknown`; forbidden and timed-out reads give `available: false`; remote cluster uses that cluster's client only. **Sign-off card before push.**
- [x] T009 [P] [US1] Rule tests in a new `api/internal/rbac/storage_classes_rules_test.go`: allowed with `servers:write` in the namespace and no `cluster:read`; refused with `servers:read` only, or with the grant in another cluster or namespace. **Sign-off card before push.**

### Operator

- [x] T010 [US1] `operator/internal/controller/restore_volumesnapshot.go`: before creating the restored server, set `spec.storage.storageClassName` to the class of the source server's data PVC when it exists and has one (FR-008). A missing source PVC changes nothing.
- [x] T011 [P] [US1] Envtest in `operator/internal/controller/gameserver_storage_envtest_test.go`: with no explicit class, an extra PVC and a mod PVC created after `DefaultStorageClassName` changed follow the data PVC; an explicit class still wins for all three; a data PVC without a class falls through to today's order. Existing tests in the file stay as they are. **Sign-off card before push.**
- [x] T012 [P] [US1] Envtest in `operator/internal/controller/restore_volumesnapshot_envtest_test.go`: the restored server gets the source PVC's class; with no source PVC the copied spec is unchanged. **Sign-off card before push.**

### Dashboard

- [x] T013 [US1] Add the list type to `web/src/types.ts`, `StorageClasses.list` to `web/src/lib/endpoints.ts`, and mock responses for the new route to `web/src/test/handlers.ts` and wherever the demo build answers API calls (`web/src/demo/`).
- [x] T014 [US1] Add `storageClass: string` (empty = default) to the wizard state in `web/src/routes/CreateServer.tsx`; send `storage.storageClassName` only when set; clear it when the target cluster changes; add the storage to the review row and, when set, to the YAML preview.
- [x] T015 [US1] New `web/src/components/server/StorageClassField.tsx` per contracts/ui.md, a thin wrapper around `ClusterPicker` (T001): dropdown with "Default (name)" first and preselected (template class, then `defaultName`, else no name), then the classes with provisioner and "Cluster default" tag; disabled while loading; hint that the storage cannot be changed later; warning when `defaultSource` is `none` and the template sets no class. Keyboard operable, with an accessible name. Query cached 30 s per cluster and namespace.
- [x] T016 [US1] Render T015 beside the size field in the Configure step of `web/src/routes/CreateServer.tsx`.
- [x] T017 [P] [US1] Vitest `web/src/components/server/StorageClassField.test.tsx` and a new `web/src/routes/CreateServer_storage.test.tsx`: default preselected and named; template class named first; choosing a class sends it; leaving the default sends no field; changing cluster clears it; review row and YAML preview; the no-default warning. **Sign-off card before push.**

**Checkpoint**: US1 works alone and can be shown.

## Phase 4: US2, see where a server's data is (P2)

**Goal**: every server shows the storage its data is on, and nobody edits a field that does not move data.

**Independent test**: open a server created before this feature; Settings → Resources names its storage, read-only (quickstart step 3).

- [x] T018 [US2] Set `status.storageClassName` from the live data PVC in `reconcileStatus` (`operator/internal/controller/gameserver_status.go`) using the T002 helper; keep the previous value on a read error without failing the reconcile.
- [x] T019 [P] [US2] Envtest in `operator/internal/controller/gameserver_status_envtest_test.go`: status follows the PVC, not the spec, when they differ; empty before the PVC exists. **Sign-off card before push.**
- [x] T020 [US2] **Withdrawn (OD-4, 2026-12-31): the API keeps accepting the change.** ~~`validateAndProtectGameServer` in `api/internal/handlers/resources.go`: on update, refuse a `spec.storage.storageClassName` that is changed, added or removed compared with the live server, with the message `server.storage.class_immutable`. Add the message to `api/internal/messages/entries_server.go`.~~
- [x] T021 [P] [US2] **Withdrawn (OD-4, 2026-12-31): the API keeps accepting the change.** ~~Tests in a new `api/internal/handlers/storage_class_update_test.go`: changed, added and removed are 400; unchanged with a new size passes; creation with any name passes.~~
- [x] T022 [US2] `web/src/routes/tabs/settings/Resources.tsx`: replace the text field with a read-only row showing `status.storageClassName` ("Not created yet" when empty) and the hint with the docs link; make `setStorage` keep `storageClassName`, `mountPath`, `extra` and `dataSource` when the size changes or is cleared. Add the status field to `web/src/types.ts`.
- [x] T023 [US2] `web/src/routes/tabs/settings/Resources.test.tsx`: replace the three tests named in OD-3 with: the row shows the status value; there is no editable StorageClass field; a size edit keeps the class. Only those three are signed off. A new test that `extra` and `dataSource` survive a size edit needs a **sign-off card before push**.

**Checkpoint**: US1 and US2 work independently.

## Phase 5: US3, type a name (P3)

**Goal**: a name that is not listed can still be used, and an unreadable list never blocks creation.

**Independent test**: quickstart steps 6 and 7.

- [x] T024 [US3] `web/src/components/server/StorageClassField.tsx` (through `ClusterPicker`): "Type a name" as the last entry, opening a text box; the text box directly, with a message and a Retry button, when `available` is false, the request fails, the list is empty or nothing arrives within 5 seconds; empty text means the default.
- [x] T025 [US3] Check a typed name as a Kubernetes name (block Next while invalid) in `validateStep` of `web/src/routes/CreateServer.tsx`; show the "server will wait until this storage exists" warning for a valid name that is not listed, without blocking.
- [x] T026 [P] [US3] Extend `web/src/components/server/StorageClassField.test.tsx`: the last entry, each fallback trigger, Retry, the invalid name and the unlisted-name warning. **Sign-off card before push.**

## Phase 6: Polish and cross-cutting

- [x] T027 E2E `test/e2e/api_storage_class_e2e_test.go`, `TestAPI_StorageClassChoice`: list the classes and find `standard` and `gameplane-e2e-install-default`, the latter as the default with source `install`; create a server on `standard` through the API; its data PVC and `status.storageClassName` are `standard`. (The check that a PUT is refused is withdrawn with T020, OD-4.) `t.Parallel()`, unique names, one admin login. Register it in `bucket_operator` in `test/e2e/buckets.sh` and update that bucket's login tally. **Sign-off card before push.**
- [x] T028 Run `make i18n-sync` and the dashboard extraction (`cd web && npm run i18n:extract`) so `i18n/locales/en/app.json` has every new string and the API message.
- [x] T029 [P] Docs: `docs/install.md` (the dropdown next to the Helm default; moving a server by hand with backup and restore); `docs/gateway-install.md` (optional `list` on `storageclasses` in `storage.k8s.io`, and correct the sentence saying StorageClass enumeration is not required); `docs/troubleshooting.md` (`PVCProvisioningFailed` for a typed name).
- [x] T030 [P] `operator/specs.md` (class order, restore, status field), `api/specs.md` (route and update refusal), `web/specs.md` (wizard field, read-only row).
- [x] T031 [P] `changelog/unreleased/<PR number>-storage-choice.md` per `changelog/unreleased/README.md`: the dropdown, the read-only setting, and that later volumes follow the server's data.
- [ ] T032 Compile checks (`go build ./...` in `operator`, `api` and `test/e2e`; `npx tsc --noEmit` in `web`), browser smoke test of the wizard and Settings against the approved design, push, and get CI green.
- [ ] T033 After the merge and a build on the test cluster: walk `quickstart.md`, then archive the spec folder (CLAUDE.md rule 16).

## Dependencies

- T001 → everything. T002 → T003, T018. T004 → T018, T022. T005 (approved) → T015, T016, T022, T024.
- US1: T006 → T007 → T008, T009; T003 → T011; T010 → T012; T013 → T015 → T016 → T017; T014 → T016.
- US2 needs only Phase 2: T018 → T019; T022 → T023.
- US3 extends the US1 component: T015 → T024 → T025 → T026.
- T027 needs T007 and T018. T028 needs all strings (T022, T024, T025). T032 is last before review.

## Parallel examples

- After Phase 2: the API route (T006, T007), the restore change (T010) and the Settings and status work (T018) touch different files.
- US1 tests: T008, T009, T011 and T012 together once their code exists.
- US2: T019 alone.
- Polish: T029, T030 and T031 together.
- Not parallel: T014, T016 and T025 (same file); T015 and T024 (same file).

## Implementation strategy

1. **MVP**: Phase 1, Phase 2 and US1. New servers can be placed on HDD from the dashboard.
2. US2, then US3, in the same PR.
3. T005 can start first, since the dashboard work waits for the maintainer's approval of the design; operator and API work goes on meanwhile.
