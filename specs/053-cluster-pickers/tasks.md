# Tasks: Cluster pickers with live data (spec 053)

**Input**: `specs/053-cluster-pickers/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 and OD-2 settled.

**Tests**: required by the constitution (Principle I), SC-006 and the coverage gates. They run in CI only; locally only `go build ./...` and `npx tsc --noEmit`. Edits to existing tests wait for the maintainer's sign-off (T011).

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**PR**: one Gameplane PR on branch `feat/053-cluster-pickers`, from `master` after the PR that adds this file is merged. No module or component repository changes.

**User stories**: US1 pick an address pool (P1); US2 fall back to typing (P1); US3 pick a Secret for a server (P2); US4 pick a namespace (P3).

## Phase 1: Setup

- [X] T001 Create `feat/053-cluster-pickers` from current `master`. Check whether PR #1237 (spec 039) or spec 052 merged since `3a8c674`; if so, re-check the "Fields covered" table of `specs/053-cluster-pickers/spec.md` and the line numbers of `research.md` R9, and correct both files. If 052 already added `web/src/components/ui/ClusterPicker.tsx`, T012 and T013 extend it instead of creating it. **2026-12-31**: built from `391a914cb`, with 039 merged and 052 in progress; changes in research.md R11.

## Phase 2: Foundational (blocks every story)

- [X] T002 New `api/internal/handlers/cluster_choices.go`: the answer types `clusterChoices` (`available`, `partial`, `items`) and `clusterChoice` (`name`, `hint`, `keys`) of data-model.md, the 4 s read timeout, the 1000-item cap that sets `partial`, sorting and duplicate removal, and the "unavailable" answer (200, empty `items`, cause logged without object names). `items` is never `null`.
- [X] T003 [P] Unit tests in new `api/internal/handlers/cluster_choices_test.go`: sorting, duplicates, cap, empty list encodes as `[]`, unavailable answer holds no error text.
- [X] T004 Design in `design.fig` with OpenPencil, never by hand, per contracts/ui.md: `ClusterPicker` as a component with the states of data-model.md (loading, list, search with more than 10 names, "Type a name", empty, unavailable with Retry, not applied, not found, partial, save error), then the wizard Network step, Settings → Networking, Settings → Environment, the user grant form and Admin settings → General, at desktop and mobile widths. Run `hack/design/fig-export.ts` and commit `assets/design-export/` in the same commit.
- [ ] T005 Show the T004 screenshots to the maintainer and wait for approval before any task that writes React code (T012 onward). API and chart tasks do not wait.

## Phase 3: US1 + US2 — address pools, with typing as fallback (P1) 🎯 MVP

**Goal**: both address pool fields are dropdowns of the server's cluster, and every failure leaves a working text box.

**Independent test**: with two MetalLB pools, set each from the wizard and from Settings → Networking; then remove the pool read permission and set one by typing.

### Chart and API

- [X] T006 [US1] New `charts/gameplane/templates/address-manager.yaml`: ConfigMap `gameplane-address-manager` with `manager` and `metalLBNamespace`, when the operator is enabled, in the namespace helper `security-settings.yaml` uses. In `charts/gameplane/templates/api-credentials.yaml` add `get` on that one ConfigMap name for the API. In `charts/gameplane/templates/api.yaml` add to `<release>-api-read` `get, list` on `metallb.io/ipaddresspools` only for `metallb`, and on `cilium.io/ciliumloadbalancerippools` only for `cilium` (contracts/chart.md). Values missing under `--reuse-values` must render as `none` and `metallb-system`.
- [X] T007 [P] [US1] New `charts/gameplane/tests/address-manager.sh`, run from the Helm job in `.github/workflows/ci.yaml` next to `sftp.sh`: renders `none`, `metallb` and `cilium` and checks the ConfigMap, that only the matching pool rule appears, that no write verb is granted, and that `operator.enabled=false` renders no ConfigMap. **2026-12-31**: `charts/tests/check_address_manager.py`, since chart tests moved.
- [X] T008 [US1] New `api/internal/handlers/address_pools.go` (uses T002): `GET /address-pools`. Resolve cluster and namespace like `/servers`; read the ConfigMap through `securitySettingsNamespace`; for `metallb` list `metallb.io/v1beta1` pools in `metalLBNamespace`; for `cilium` list `cilium.io/v2`, then `v2alpha1` when `v2` is not served, and take names from the `gameplane.local/lb-pool` selector per research R3. Drop names the `addressPool` field refuses. Mount in `api/cmd/main.go`; add an explicit `GET` rule with `servers:write` in `api/internal/rbac/rbac.go` before the catch-all. **2026-12-31**: two routes, `/address-pools` and `/servers/{name}/address-pools`; rules in `infrastructure.go`, `rbac.go` and `server_routes.go`.
- [X] T009 [P] [US1] Tests in new `api/internal/handlers/address_pools_test.go` and `api/internal/rbac/cluster_choices_rules_test.go`: MetalLB names and hints; Cilium `matchLabels`, `In`, other operators ignored, disabled pool, shared value merged, `v2alpha1` only; `none`; missing ConfigMap; a remote cluster reads its own objects and never the home cluster's.
- [X] T010 [P] [US2] In the same new test files (after T009): forbidden, kind not served and timeout each give 200 `available: false`; a user without `servers:write`, an owner or collaborator without it, and an MCP token are refused and the body holds no pool name.

### Dashboard

- [X] T011 [US2] Write the exact before/after of every existing test edit in research R9 (`web/src/routes/CreateServer.test.tsx`, `CreateServer_tunnel.test.tsx`, `Users.test.tsx`, `web/src/routes/tabs/settings/Networking.test.tsx`, `EnvVars.test.tsx`), keeping every assertion, and get the maintainer's sign-off on a decision card. No existing test is edited before the answer.
- [ ] T012 [US2] New `web/src/lib/useClusterChoices.ts`: TanStack Query wrapper, re-reads on mount and on dependency change, no automatic retry, gives up after 5 s, ignores an answer that arrives later until Retry, and maps results to the states of data-model.md. Add `AddressPools.list` to `web/src/lib/endpoints.ts` and the answer types to `web/src/types.ts`.
- [ ] T013 [US2] New `web/src/components/ui/ClusterPicker.tsx` per contracts/ui.md and the approved design: optional "no choice" entry, names with hints, "Type a name" last, search above 10 names, "Back to the list", not found mark, partial note, Retry, error and hint linked to the control, state changes announced.
- [ ] T014 [US1] Use it for the address pool in `web/src/routes/CreateServer.tsx` (cleared when the cluster changes) and `web/src/routes/tabs/settings/Networking.tsx` (keep the existing re-sync after save). `manager: none` shows the existing "saved but not applied" message. Request bodies stay identical. **2026-12-31**: also `web/src/routes/tabs/settings/ScopedSettings.tsx` (field 2b).
- [ ] T015 [P] [US1] Strings for T013 and T014 in `i18n/locales/en/app.json` and `i18n/locales/fr/app.json`, with descriptions; sample pools in `web/src/demo/handlers.ts`.
- [ ] T016 [P] [US2] Vitest in new `web/src/components/ui/ClusterPicker.test.tsx` and `web/src/lib/useClusterChoices.test.tsx`: every state; late answer does not replace the text box; Retry; not found only when the list was read in full; search keeps the first and last entries; keyboard use; untouched field keeps its value.
- [ ] T017 [US1] Apply the approved T011 edits for the address pool in `CreateServer.test.tsx` and `Networking.test.tsx`, and add new cases: pick from the list, cluster change clears the value, same request body as before.
- [X] T018 [US1] New `test/e2e/cluster_choices_e2e_test.go`, `TestAPI_ClusterChoices`, with `t.Parallel()` and unique names: the pools of the Kind cluster are listed, a server created through the API on a listed pool gets an address from it, and a read-only user is refused without names. Register it in the operator bucket of `test/e2e/buckets.sh` and update that bucket's login tally; use another bucket if it would pass about 7 admin logins.

**Checkpoint**: US1 and US2 work alone; quickstart steps 1 to 5.

## Phase 4: US3 — pick a Secret for a server (P2)

**Goal**: Settings → Environment offers the server's own Secrets, then their keys.

**Independent test**: one owned and one unowned Secret; only the first is listed, with its keys and no value.

- [X] T019 [US3] New `api/internal/handlers/server_secrets.go` (uses T002): `GET /server-secrets?server=`. Read the live server (400 without `server`, 404 when unknown), list Secrets in pages of 100, keep those `isServerOwnedSecretObject` accepts for its UID, return names and sorted keys, and drop values page by page. Make `isServerOwnedSecret` in `api/internal/handlers/resources.go` and the list share one ownership check, so they cannot differ. Mount in `api/cmd/main.go`; explicit `servers:write` rule in `api/internal/rbac/rbac.go`. **2026-12-31**: route is `/servers/{name}/secrets`; the shared check is `serverCredentialUse.permits`.
- [X] T020 [P] [US3] Tests in new `api/internal/handlers/server_secrets_test.go`: owned, unowned, same server name with another UID; every listed name passes `validateAndProtectGameServer`; 500 Secrets across pages; a known value appears nowhere in the response or the log, plain or base64; Secret read forbidden gives `available: false`. Add the refusal cases of T010 for this route to `api/internal/rbac/cluster_choices_rules_test.go`.
- [ ] T021 [US3] Add `ServerSecrets.list` to `web/src/lib/endpoints.ts` and use `ClusterPicker` for name and key in `web/src/routes/tabs/settings/EnvVars.tsx`: one request per server for all rows; a new Secret clears a key it does not have, only when its keys are known; the key is a text box when the Secret is typed or not listed.
- [X] T022 ~~[US3] Use `ClusterPicker` for the tunnel's existing Secret in `web/src/routes/CreateServer.tsx`: no request, empty state with a note that a new server has no Secret yet, typing as today.~~ **Withdrawn 2026-12-31**: spec 039 removed this field (research.md R11).
- [ ] T023 [P] [US3] Strings in `i18n/locales/en/app.json` and `i18n/locales/fr/app.json`; sample Secrets in `web/src/demo/handlers.ts`.
- [ ] T024 [US3] Apply the approved T011 edits in `EnvVars.test.tsx` and `CreateServer_tunnel.test.tsx`; add cases for the shared request, key clearing and typed Secret. **2026-12-31**: `CreateServer_tunnel.test.tsx` no longer applies.
- [X] T025 [US3] Extend `TestAPI_ClusterChoices` in `test/e2e/cluster_choices_e2e_test.go`: an owned Secret is listed with its keys and without its value, an unowned one is absent, and saving the server with the listed one succeeds.

**Checkpoint**: quickstart step 6.

## Phase 5: US4 — pick a namespace (P3)

**Goal**: the grant form and the default namespace offer the managed games namespaces.

**Independent test**: with two games namespaces, both fields list exactly those two.

- [X] T026 [US4] New `api/internal/handlers/managed_namespaces.go` (uses T002): `GET /managed-namespaces` returns `scope.AllowedNamespaces`; the handler requires `users:manage` or `config:manage` and refuses everyone else. Mount in `api/cmd/main.go`; explicit rule in `api/internal/rbac/rbac.go` with a comment that the handler checks the permission. **2026-12-31**: route is `/admin/config/general/namespaces`, for whoever may change the general section.
- [X] T027 [P] [US4] Tests in new `api/internal/handlers/managed_namespaces_test.go`: each of the two permissions alone is enough; neither, and an MCP token, are refused with no namespace in the body; extra namespaces are listed; `*` never is.
- [ ] T028 [US4] Add `ManagedNamespaces.list` to `web/src/lib/endpoints.ts`. Use `ClusterPicker` in `web/src/routes/Users.tsx` (an "All namespaces" entry that saves `*` replaces the button and is offered only when that button is enabled today; typing `*` keeps today's error; a cluster change clears the value) and for the default namespace in `web/src/routes/AdminSettings.tsx`. **2026-12-31**: only the default namespace; the grant form part is withdrawn, spec 039 gave it a dropdown.
- [ ] T029 [P] [US4] Strings in `i18n/locales/en/app.json` and `i18n/locales/fr/app.json`; sample namespaces in `web/src/demo/handlers.ts`.
- [ ] T030 [US4] Apply the approved T011 edits in `Users.test.tsx`; add cases for both fields in `Users.test.tsx` and `web/src/routes/AdminSettings.test.tsx`. If CI shows that another existing test needs a mock for the new read, ask for sign-off first. **2026-12-31**: only the default namespace; `Users.test.tsx` no longer applies.
- [X] T031 [US4] Extend `TestAPI_ClusterChoices` in `test/e2e/cluster_choices_e2e_test.go`: an admin reads the managed namespaces and the read-only user is refused.

**Checkpoint**: quickstart step 8.

## Phase 6: Polish

- [ ] T032 [P] `docs/networking.md` (dropdown, Cilium example on `cilium.io/v2` with a note for 1.17 and older), `docs/gateway-install.md` (optional remote grant: the three rules of contracts/chart.md as YAML), `docs/security.md` (new reads, who may call them, no Secret value).
- [ ] T033 [P] `api/specs.md` (three routes, ConfigMap, permissions) and `web/specs.md` (`ClusterPicker`, fields).
- [ ] T034 [P] `changelog/unreleased/<PR number>-cluster-pickers.md`, per `changelog/unreleased/README.md`: the dropdowns, the read-only pool permission, and that remote clusters need the optional grant.
- [ ] T035 Browser smoke test of all seven fields in mock mode against the design export: light and dark, 1440 and 390 px, keyboard only once, list and unavailable states.
- [ ] T036 Check SC-001 to SC-007 against the diff and CI, then open the PR with its labels, get CI green and settle every review comment.
- [ ] T037 Walk `specs/053-cluster-pickers/quickstart.md` on the test cluster after the merge (handed to the walk thread), fix what it finds, then archive the spec folder per CLAUDE.md rule 16.

## Dependencies

- T001 → everything. T002 → T008, T019, T026. T004 → T005 → every dashboard task.
- T006 → T008 → T009 → T010. T011 → T017, T024, T030.
- T012 → T013 → T014, T021, T022, T028.
- US3 and US4 need T012 and T013 from the first story phase, and nothing else of it. They do not depend on each other.
- T018 → T025 → T031 (same file). T036 needs everything before it.
- T015, T023 and T029 edit the same files, so they run one after the other across stories.

## Parallel examples

- **Start**: T002, T004 and T006 together.
- **US1 + US2**: T007 with T008; then T009, and T012 once the design is approved; T015 with T016 after T013.
- **US3**: T020 with T021 after T019.
- **US4**: T027 with T028 after T026. The API parts of US3 and US4 (T019, T026) can start with T008; only `main.go` and `rbac.go` are shared.
- **Polish**: T032, T033 and T034 together.

## Implementation strategy

1. **MVP**: Phases 1 to 3. The address pool dropdown is the example the maintainer gave, and the phase also delivers the shared component and its typing fallback.
2. Add US3, then US4, as separate commits on the same branch.
3. Polish, green CI, merge, walk.
