# Tasks: Module addons (spec 054)

**Input**: `specs/054-module-addons/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 to OD-3 settled, no open decision.

**Tests**: required by the constitution (Principle I), SC-004, SC-007, SC-008 and the coverage gates. They run in CI only; locally only `go build ./...` and `npx tsc --noEmit`. Any change to an existing test, and the new test files of each PR, need the maintainer's sign-off on a card (file, before and after, why) before they are pushed.

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task. Paths starting with `module:` are in the `GameplanePanel/module` repository.

**User stories**: US1 run a Rust server from its addon (P1); US2 rules and schedules around the clock (P1); US3 look back (P2); US4 build an addon for another game (P2); US6 keep control (P2); US5 custom component (P3).

**Pull requests**: a GitHub stack in Gameplane, each part green by itself, plus module PRs.

| PR | Branch | Tasks |
|---|---|---|
| 1 | `feat/054-1-format` | T001 to T012 |
| 2 | `feat/054-2-agent-operator` | T013 to T025 |
| 3 | `feat/054-3-screens` | T026 to T049 |
| 4 | `feat/054-4-sandbox` | T050 to T073 |
| 5 | `feat/054-5-program` | T074 to T099 |
| 6 | `feat/054-6-authors-admin` | T100 to T119 |
| 7 | `feat/054-7-components` | T120 to T130 |
| 8 | `feat/054-8-finish` | T131 to T141 |
| Module | `feat/054-rust-addon`, `feat/054-minecraft-addon` | tasks marked `module:` |

Until PR 7 is in, `addons.enabled` defaults to `false` in the chart, so nothing half-finished reaches an install. T131 turns it on.

---

## Phase 1: Setup and recording

- [ ] T001 Create the first branch from current `master`. Check whether PR #1237 (spec 039) or a new migration merged; if so, correct the migration number (029), the rights table of `specs/054-module-addons/contracts/rest-api.md` and the file names below.
- [ ] T002 Record a real Rust server with one connected player (needs a person with a Rust client on a disposable test server): `playerlist`, `playerlistpos --json`, `bans`, join and leave lines, global and team chat, a death by a player, an animal and a fall, `mute` with a duration, `teleport`, `teleportpos`, `inventory.giveto`, `kick`, `killplayer`. Replace names, Steam IDs and addresses with invented ones and store the frames in `addonpkg/testdata/rust/`. Fill the "to record" rows of `specs/054-module-addons/research.md` R1. A row of the spec's Context table that turns out impossible goes to the maintainer as a decision card before T046.
- [ ] T003 [P] Record Minecraft Java the same way through the existing bot (`test/e2e/minecraft_bot_e2e_test.go` setup) for the oldest and newest version the module offers: `list uuids`, `banlist`, `ban`, `pardon`, `kick`, `tell`, join, leave, chat (signed and "Not Secure"), death lines. Store in `addonpkg/testdata/minecraft/` and update research R2.
- [ ] T004 Create the Go module `addonpkg/` (`go.mod`, `specs.md`, `.testcoverage.yml` with minimum 90) and wire it where `gameversion` is listed: `go.work`, `GO_MODULES` in `Makefile`, `require` and `replace` in `operator/go.mod`, `api/go.mod`, `agent/go.mod`, `gp-module/go.mod`, `COPY` lines in those Dockerfiles, `.github/dependabot.yml`, `hack/ci_scope.py`, `.devcontainer/profiles.toml` (then `make devcontainers`), repository map and coverage line in `AGENTS.md` and `CLAUDE.md`.

## Phase 2: Foundational (blocks every story)

### Format and parsing

- [ ] T005 `addonpkg/manifest.go`: types and strict decode of `addon.yaml` per contracts/addon-package.md, unknown keys refused, size caps.
- [ ] T006 `addonpkg/validate.go`: the seven rules of contracts/addon-package.md, each error with path, line and message ID; every reference resolves; `gameplaneMinVersion` comparison.
- [ ] T007 [P] `addonpkg/parse.go`: `json` (field paths) and `regex` (named groups) parsers with the field types of research R12; an unreadable field yields "could not read" for that field only.
- [ ] T008 [P] `addonpkg/events.go`: matchers for RCON frames and console lines, the `as` kinds, `origin: self`, and the anchored prefix that stops chat text from faking a join (research R2).
- [ ] T009 [P] `addonpkg/abilities.go`: derive and sort the abilities of data-model.md; compare two versions.
- [ ] T010 [P] `addonpkg/rules.go`: rule and schedule types of data-model.md, their validation against an addon, and which actions a rule uses.
- [ ] T011 Unit tests `addonpkg/*_test.go` with the T002 and T003 recordings: one case per validation rule, names with quotes and markup, a chat line that looks like a join, ability comparison.
- [ ] T012 [P] Bundle layers `addons/<id>/addon.yaml` and `addons/<id>/components/<name>.js` with caps in `bundlefetch/oci/bundle.go` and `client.go`, in the git, HTTP and local sources of `bundlefetch/source/`, and in `module:build.sh`; tests that an older bundle is unchanged and an oversized layer is refused.

### Kubernetes objects

- [ ] T013 `operator/api/v1alpha1/serveraddon_types.go`: CRD `ServerAddon` per contracts/crd.md (immutable `serverRef` and `addon`, list and length limits only); add `status.addons[]` to `operator/api/v1alpha1/gametemplate_types.go`. Run `make generate && make manifests` and commit deepcopy, `operator/config/`, and both chart CRD folders together.
- [ ] T014 `operator/internal/controller/module_addons.go`: store descriptions and component code as immutable ConfigMaps owned by the GameTemplate, fill `status.addons[]`, remove what a new version dropped; an invalid addon is reported on the Module and never blocks the module itself.
- [ ] T015 [P] Envtest `operator/internal/controller/module_addons_envtest_test.go`: install, update, removal, invalid addon, addon that needs a newer Gameplane.
- [ ] T016 `operator/internal/controller/serveraddon_controller.go`: controller with the phases `Off`, `Blocked`, `Unsupported`, `On` for addons without a program, approval of abilities, `pendingAbilities`, owner reference; register it in `operator/cmd/main.go` behind `--addons-enabled`.
- [ ] T017 [P] `operator/internal/controller/serveraddon_policy.go`: read `gameplane-addon-policy`; missing or unreadable means programs and outside calls off.
- [ ] T018 [P] Envtest `operator/internal/controller/serveraddon_envtest_test.go`: phase table of data-model.md for addons without a program, blocked addon, changed abilities, server deletion removes the object, no change to the game StatefulSet when an addon is turned on or off.
- [ ] T019 [P] Chart: `addons.*` values (off), CRD, RBAC for operator and API, policy ConfigMap with `helm.sh/resource-policy: keep` in `charts/gameplane/templates/addons.yaml`, `values.yaml`, `values.schema.json` if present, and chart render checks in `charts/tests/`.

### One shared game connection

- [ ] T020 `agent/internal/rcon/websocket.go`: one continuous read loop that hands replies to their caller and publishes all other frames; runs only with a subscriber; "connected" only after a first answer; existing callers of `Executor` unchanged (research R1, R3).
- [ ] T021 `agent/internal/gamelink/`: read cache with one shared request per command, `exec` with rate limit and remembered request IDs, event ring of 1,000 with gap notice, console lines from `agent/internal/logs`, password removal, per contracts/agent-game-link.md.
- [ ] T022 `agent/cmd/main.go`: mount `/addon/v1/*`; trust `addon-ca.crt` when present, reread it on change, and allow those clients only `/addon/v1/*` for their own server UID.
- [ ] T023 [P] Tests `agent/internal/rcon/websocket_stream_test.go` and `agent/internal/gamelink/*_test.go`: pushed frame during a command, ten readers cause one command, limit, repeated request ID, gap, addon certificate on another route and another UID refused, no file means no addon client.
- [ ] T024 `api/internal/gatewayprotocol/protocol.go` and `api/internal/gateway/server.go`: allow `/addon/v1/read`, `/addon/v1/exec`, `/addon/v1/events` for remote clusters, with tests beside the existing ones.
- [ ] T025 [P] Update `agent/specs.md`, `operator/specs.md`, `bundlefetch/specs.md`, `docs/architecture.md`.

### Design

- [ ] T026 Design in `design.fig` with OpenPencil, never by hand: Addons tab (list, turn-on dialog with abilities, limited and blocked states), every shared component of contracts/components.md with its loading, empty, stale and failed states, rule and schedule editors, admin policy page, addon section on the module page; desktop and mobile width, dark and light. Run `hack/design/fig-export.ts` and commit `assets/design-export/` with it.
- [ ] T027 Design the Rust screens (players, player, bans, chat, statistics, rules, schedules, map) and the Minecraft Java screens from those components in `design.fig`; export. Needs T002. `design.fig` and `assets/design-export/`.
- [ ] T028 Show the T026 and T027 screenshots to the maintainer and wait for approval before any task that writes React code. Screens: `assets/design-export/screenshots/`.

**Checkpoint**: the agent streams game events, the operator knows addons, nothing is visible yet.

---

## Phase 3: US1, run a Rust server from its addon (P1) 🎯 MVP

**Goal**: turn the Rust addon on, see players, bans and chat live, and kick, mute or ban for a set time without typing a command.

**Independent test**: quickstart V1. The ban's author and the player's past need the program and are checked at the end of US2 and US3.

### API

- [ ] T029 [US1] `api/internal/addons/catalog.go`: find a server's addon through its GameTemplate, load the description from the ConfigMap of the server's cluster, cache by content hash.
- [ ] T030 [US1] `api/internal/addons/rights.go`: right per action from the table in contracts/rest-api.md; unknown or missing means `servers:console`; removal and masking of addresses.
- [ ] T031 [US1] `api/internal/addons/source.go`: read `command`, `panel` and `panel.file` sources through the agent, local and through the gateway, and parse with `addonpkg`.
- [ ] T032 [US1] `api/internal/addons/action.go`: check parameters and player ID, render with `gameaction`, send once with a request ID, answer `done`, `failed` or `unknown`; never repeat.
- [ ] T033 [US1] `api/internal/handlers/addons.go`: `GET /`, `GET /{id}`, `PUT /{id}` with version check and `409`, `GET data`, `POST actions`; mount in `api/cmd/main.go` and add the route rules to `api/internal/rbac/rbac.go`.
- [ ] T034 [US1] `api/internal/ws/addons.go`: live channel with one upstream subscription per server shared by all viewers.
- [ ] T035 [P] [US1] Audit rows for actions and setting changes with the person, without chat or player lists, through `api/internal/audit/`.
- [ ] T036 [P] [US1] Messages `server.addons.*` in the English pack under `i18n/packs/`; addon texts from the module's locale files through `i18n/modlocale`.
- [ ] T037 [P] [US1] Tests `api/internal/addons/*_test.go` and `api/internal/handlers/addons_envtest_test.go`: every route and right, two players with one name, quotes in a reason, address hidden from readers, unknown result, ten viewers cause one command, remote cluster.

### Dashboard

- [ ] T038 [P] [US1] Types and client methods in `web/src/types.ts` and `web/src/lib/api.ts`; live channel hook `web/src/lib/addonLive.ts`.
- [ ] T039 [US1] `web/src/components/addons/AddonScreen.tsx`: renderer from the description to components, `showWhen`, one error boundary per component, unknown component shows a notice.
- [ ] T040 [P] [US1] `web/src/components/addons/`: `Section`, `Tabs`, `Table`, `PlayerList`, `PlayerDetails`.
- [ ] T041 [P] [US1] `web/src/components/addons/`: `Feed`, `Stat`, `Notice`, `Empty`, `ListEditor`.
- [ ] T042 [P] [US1] `web/src/components/addons/`: `ActionButton`, `Form`, action result and confirmation dialog.
- [ ] T043 [US1] `web/src/routes/tabs/Addons.tsx`, routes in `web/src/router/tree.tsx`, tab in `web/src/routes/ServerDetail.tsx` only when the module ships an addon: list, turn-on dialog with abilities and limits, settings form, addon screens as sub-routes.
- [ ] T044 [P] [US1] Strings for T039 to T043 in the English pack; vitest files beside each component and `web/src/routes/tabs/Addons.test.tsx`; mock data in `web/src/test/`.
- [ ] T045 [US1] Browser smoke test in mock mode against the design export: light, dark, 1440 and 390 width, keyboard only. Screens: `web/src/routes/tabs/Addons.tsx`, `web/src/components/addons/`.

### Rust addon, first part

- [ ] T046 [US1] `module:rust/addons/rust-admin/addon.yaml`: sources for players, bans, server numbers and chat; actions kick, silent kick, ban with duration, unban, mute, unmute, kill, give, teleport, message; screens players, player, bans, chat; samples; English texts. Needs T002 and T012.
- [ ] T047 [US1] Fake game server for tests `test/e2e/fixtures/fakerust/`: WebRCON with the recorded frames, a script of joins, chat and deaths, bans with an end, a counter of received commands.
- [ ] T048 [US1] E2e `test/e2e/addons_e2e_test.go` in a new bucket `addons` of `test/e2e/buckets.sh` and `.github/workflows/ci.yaml`: quickstart V1 on the fake server, the game pod's UID unchanged, a user without the right refused for every action (SC-008), one and ten viewers send the same number of commands (SC-004).
- [ ] T049 [P] [US1] Update `api/specs.md`, `web/specs.md` and `test/e2e/specs.md`.

**Checkpoint**: a complete moderation tool for Rust, without history or rules.

---

## Phase 4: US2, rules and schedules around the clock (P1)

**Goal**: rules and schedules run with no browser open, in a program that reaches only its gate and its database.

**Independent test**: quickstart V2 and V3.

### Gate

- [ ] T050 [US2] Go module and image `addon-gate/`: `main.go`, `Dockerfile` (distroless, non-root), `specs.md`, `.testcoverage.yml`; wire like `sentinel` in `Makefile`, `go.work`, `.github/workflows/{ci,publish-edge,release,race-weekly}.yaml`, `.github/actions/build-e2e-images/action.yml`, `.github/dependabot.yml`, `hack/ci_scope.py`, `hack/auto_label.py`, `.devcontainer/profiles.toml`, chart image digests.
- [ ] T051 [US2] `addon-gate/internal/link/`: event stream, declared reads and commands between program and agent per contracts/gate-api.md.
- [ ] T052 [P] [US2] `addon-gate/internal/outbound/`: outside calls with every check of research R7 (exact host, port 443, `netguard.IsPublic` at connect time, no redirects, limits), secret placement, status-only answers for secret addresses, blanking.
- [ ] T053 [P] [US2] `addon-gate/internal/journal/`: numbered file journal, delete after collection, refuse commands at 10,000 waiting entries.
- [ ] T054 [US2] `addon-gate/internal/panel/` and `program/`: panel routes, passing on queries and actions, sending the configuration, health of the program, answer checks against declared fields.
- [ ] T055 [P] [US2] `addon-gate/cmd/`: `sandbox-check` (two canary ports, three quiet tries, 60 s) and `db-guard` (size, 90% notice, stop at 100%).
- [ ] T056 [P] [US2] Tests `addon-gate/internal/**/*_test.go`: refused redirect, name that resolves to a private address, secret for another domain, reading a webhook back, header smuggling, journal after restart, oversized answer.

### Operator

- [ ] T057 [US2] `operator/internal/controller/serveraddon_pki.go`: private CA per server addon, all certificates at once, CA key never stored, renewal 30 days before the end; add `addon-ca.crt` to the agent TLS Secret in `operator/internal/controller/agent_certs.go`.
- [ ] T058 [US2] `operator/internal/controller/serveraddon_network.go`: owned NetworkPolicies of contracts/sandbox.md, check for foreign policies that select the pods, watch both.
- [ ] T059 [US2] `operator/internal/controller/serveraddon_pods.go`: gate, database (official `postgres` by digest, certificate login, normal user) and program with the hardening, limits, host entries and start order of contracts/sandbox.md; `operator.allowedImageRegistries` for an addon's own image.
- [ ] T060 [US2] `operator/internal/controller/serveraddon_controller.go`: phases `Starting` and `Limited` with every reason, restart with growing pauses, stop on turn-off or block while keeping the volume, deletion of the data on request without the program, secrets from server and shared Secrets into the gate only.
- [ ] T061 [P] [US2] Exclude addon programs and databases from the DNS rule in `charts/gameplane/templates/networkpolicies.yaml`; gate, runtime and database images in the values; assertions in `charts/tests/check_network_isolation.py`.
- [ ] T062 [P] [US2] Envtest `operator/internal/controller/serveraddon_program_envtest_test.go`: pod specs, policies, foreign policy, every `Limited` reason, certificate renewal, volume kept and deleted.

### Panel side

- [ ] T063 [US2] Migration `api/internal/db/migrations/common/029_addons.sql` with the three tables of data-model.md, portable to SQLite and PostgreSQL.
- [ ] T064 [US2] `api/internal/addons/policy.go`: keep the policy in the database, write it to every cluster, report which revision each one has.
- [ ] T065 [US2] `api/internal/addons/gate.go` and the addon paths in `api/internal/gatewayprotocol/` and `api/internal/gateway/`: query, action, journal and health, local and remote.
- [ ] T066 [US2] `api/internal/addons/collector.go`: long poll per running addon; audit rows with the addon as actor, contacts, alerts; position saved in the same transaction; one collector across API replicas.
- [ ] T067 [P] [US2] Event type `addon.alert` in `api/internal/notify/events.go` with text per sink and the notification settings page in `web/src/components/settings/`; existing sinks do not receive it until chosen.
- [ ] T068 [US2] `api/internal/handlers/addons_rules.go`: rules and schedules with the right of every action they use, test run, executions; `addons_secrets.go`: set and clear, never returned; warning `server.addons.temporary_bans` before turning off, blocking or deleting (FR-054); `DELETE /{id}/data`.
- [ ] T069 [P] [US2] Tests `api/internal/addons/{collector,policy,gate}_test.go` and `api/internal/handlers/addons_rules_envtest_test.go`: rule with an action the person may not do, change of such a rule, turning it off allowed, no double alert after an API restart.

### Proving the sandbox

- [ ] T070 [US2] Hostile program image `test/e2e/fixtures/hostile-program/` that tries every target of quickstart V3 and reports the results.
- [ ] T071 [US2] E2e `test/e2e/addon_sandbox_e2e_test.go` in a new bucket `addon-sandbox`, on the enforcing network plugin (`GAMEPLANE_E2E_CNI=cilium`): every forbidden target blocked, the database accepts only its program, a stored secret cannot be read back, `Limited` when a foreign policy appears.
- [ ] T072 [US2] The same bucket on a cluster that does not enforce NetworkPolicies: `SandboxNotEnforced`, no program or database pod left, screens and `command` actions still work. Add that cluster setting to `deploy/kind/e2e.sh`.
- [ ] T073 [P] [US2] Threat model section for addons in `docs/security.md`; `docs/sizing.md` with the memory per addon.

### Ready-made program

- [ ] T074 [US2] Go module and image `addon-runtime/`, wired like T050, with the program side of contracts/gate-api.md: info, configuration, query, action, test, erase, health.
- [ ] T075 [US2] `addon-runtime/internal/store/`: schema and versioned migrations for the tables of data-model.md, certificate login with `pgx`.
- [ ] T076 [US2] `addon-runtime/internal/rules/`: triggers, conditions, exempt players, counts, cooldowns, crossing of a limit once, no rule on `origin: self`, effects, execution log.
- [ ] T077 [P] [US2] `addon-runtime/internal/schedule/`: cron with time zone and daylight saving, once at a time, skipped while the server is not running, never late.
- [ ] T078 [US2] `addon-runtime/internal/bans/`: record of every ban with author, reason and end; lift through the game with retry until confirmed; adopt bans found in the game; lift overdue ones after a pause.
- [ ] T079 [P] [US2] Tests `addon-runtime/internal/**/*_test.go` with a fake clock: every trigger and effect, third time, self-trigger, daylight saving both ways, ban that ends while the server is down, restart without replay.

### Dashboard, addon content, end to end

- [ ] T080 [P] [US2] `web/src/components/addons/RuleEditor.tsx`, `ScheduleEditor.tsx`, `ExecutionLog.tsx`: only the triggers and effects the addon has (no private message on Rust), test result, next three run times.
- [ ] T081 [US2] `web/src/routes/tabs/Addons.tsx`: secrets, program state with reason, limits, waiting abilities, contacted domains, warning about temporary bans.
- [ ] T082 [P] [US2] Strings, vitest and mock data for T080 and T081, then the browser smoke test as in T045. Files: `web/src/components/addons/*.test.tsx`, `i18n/packs/`.
- [ ] T083 [US2] `module:rust/addons/rust-admin/addon.yaml`: ready-made program, database, Discord service, rules and schedule templates (welcome, banned words, `!admin`, ping, wipe announcement), author and end in the ban list.
- [ ] T084 [US2] E2e in bucket `addons`: quickstart V2 on the fake server with a fake Discord over HTTPS on a trusted test domain; rule effect within 5 seconds (SC-003); no webhook address in the program's environment, database or log. File: `test/e2e/addons_rules_e2e_test.go`.
- [ ] T085 [US2] Live capture of a real Rust server without a player in `test/e2e/rust_bot_e2e_test.go`: `serverinfo`, `bans`, timed `banid`, `say` and the pushed chat frame still have the recorded form, so a Rust update that changes them is noticed.

**Checkpoint**: both P1 stories work. US1 scenario 4 (history of a ban) is checked again after US3.

---

## Phase 5: US3, look back at what happened (P2)

**Goal**: search the chat, a player's sessions and actions, and compare numbers over time.

**Independent test**: quickstart V4.

- [ ] T086 [US3] `addon-runtime/internal/history/`: record chat, sessions, events, actions and samples as the addon declares; bounded queue with a visible "N lines not recorded"; averages after a day.
- [ ] T087 [US3] `addon-runtime/internal/history/retention.go`: retention per kind from the policy, oldest history first when the storage is nearly full, bans, notes and actions kept.
- [ ] T088 [US3] `addon-runtime/internal/query/`: every query of contracts/gate-api.md with paging, at most 500 points per line, gaps kept.
- [ ] T089 [P] [US3] `addon-runtime/internal/players/`: names seen, sessions, notes, actions received; erase one player except an active ban.
- [ ] T090 [P] [US3] Tests for T086 to T089, including a chat flood, full storage and erase. Files: `addon-runtime/internal/{history,query,players}/*_test.go`.
- [ ] T091 [US3] API: program sources, notes and `DELETE /{id}/players/{playerId}` in `api/internal/handlers/addons.go`; after a `command` action tell the program who did it (`api/internal/addons/action.go`); address masking in program answers; tests.
- [ ] T092 [P] [US3] `web/src/components/addons/Chart.tsx` on the dashboard's existing chart code: day, week, month, gaps; history mode of `Feed` with search; offline players and player history; vitest and strings.
- [ ] T093 [US3] Browser smoke test of T092 as in T045. Screens: `web/src/components/addons/Chart.tsx`, `Feed.tsx`.
- [ ] T094 [US3] `module:rust/addons/rust-admin/addon.yaml`: history kinds, statistics screen, player history, deaths feed if T002 showed that it works.
- [ ] T095 [US3] Steam in the Rust addon: service `api.steampowered.com` with a key, bans and account age on the player page and as a rule condition; everything else works without the key. File: `module:rust/addons/rust-admin/addon.yaml`.
- [ ] T096 [US3] E2e in bucket `addons`: seeded history, search, chart with a gap, retention, erase, delete data; a timed ban and its end are both in the player's history. File: `test/e2e/addons_history_e2e_test.go`.
- [ ] T097 [P] [US3] Samples of history data for `gp-module preview` in `module:rust/addons/rust-admin/samples/`.
- [ ] T098 [P] [US3] `addon-runtime/specs.md` and `addon-gate/specs.md` complete.
- [ ] T099 [P] [US3] `docs/troubleshooting.md`: each reason of `Limited` and what to do.

---

## Phase 6: US4, build an addon for another game (P2)

**Goal**: an author makes an addon with shared components only, checks and previews it offline.

**Independent test**: quickstart V5, and the Minecraft addon built from the documentation alone.

- [ ] T100 [US4] `gp-module/internal/scaffold/`: `init --addon <id>` with a table, a button, a chart and samples.
- [ ] T101 [US4] `gp-module/internal/validator/addons.go`: `addonpkg` rules with file and line, warning for a custom component, image digest, total size against the older bundle limit; texts in `gp-module/internal/i18n/`.
- [ ] T102 [US4] `gp-module/internal/preview/addons.go`: serve the real renderer with the samples on localhost; build that page from `web/` as a separate Vite entry and embed it.
- [ ] T103 [P] [US4] `gp-module/internal/packager/packager.go`: addon layers, samples left out.
- [ ] T104 [P] [US4] `make module-schema` also writes `module:.schema/addon.schema.json`; `module:validate.py` and the module CI check addons.
- [ ] T105 [P] [US4] Tests for T100 to T104: unknown component, missing source, undeclared action, each with its line. Files: `gp-module/internal/{scaffold,validator,preview,packager}/addons_test.go`.
- [ ] T106 [US4] `docs/addons.md`: every component, source, action, trigger and effect, when a custom component is justified, one complete example; linked from `docs/module-authoring.md`. Update `gp-module/specs.md`.
- [ ] T107 [US4] `module:minecraft-java/addons/moderation/`: players, bans with an end (program), chat, rules, schedules, private messages; written only from T106. Anything that needs a Gameplane change is written down and brought to the maintainer (SC-005).
- [ ] T108 [US4] E2e in the Minecraft bot test: the bot joins and chats, a rule answers, a one-minute ban is lifted, also when it ends while the server is stopped. File: `test/e2e/minecraft_bot_e2e_test.go`.
- [ ] T109 [US4] E2e in bucket `addons`: a module whose addon needs a newer Gameplane still works and the addon names the version; a second addon from another module does not appear on this server. File: `test/e2e/addons_e2e_test.go`.

---

## Phase 7: US6, keep control over addons (P2)

**Goal**: an admin sees what an addon may do before installing it, and can block it everywhere.

**Independent test**: quickstart V6.

- [ ] T110 [US6] `api/internal/handlers/addons_admin.go`: policy, shared secrets, state per cluster, right `modules:manage`; refuse retention above 90 days and domains with wildcard, port or address.
- [ ] T111 [US6] `api/internal/handlers/modules.go` and `modules_cluster.go`: addons of a module version before it is installed, read from the bundle.
- [ ] T112 [P] [US6] Tests for T110 and T111, including an unreachable cluster that takes the policy later. Files: `api/internal/handlers/addons_admin_envtest_test.go`, `modules_addons_test.go`.
- [ ] T113 [US6] Admin page for the policy in `web/src/routes/AdminSettings.tsx` with its section under `web/src/components/settings/`: blocked addons, the three switches, trusted domains, retention, shared secrets, clusters that lag behind.
- [ ] T114 [US6] Addon section on the module page in `web/src/routes/Modules.tsx` and `web/src/components/modules/`: abilities, domains, program, database, memory and storage in plain words.
- [ ] T115 [P] [US6] Strings and vitest for T113 and T114, then the browser smoke test. Files: `web/src/components/settings/`, `web/src/components/modules/`, `i18n/packs/`.
- [ ] T116 [US6] Approval of new abilities in `web/src/routes/tabs/Addons.tsx`: what is new, approve or leave off.
- [ ] T117 [US6] E2e in bucket `addons`: update that asks for one more domain waits for approval, blocked addon loses screens and pods and keeps its volume, removed domain fails at once, all with a clear message. File: `test/e2e/addons_policy_e2e_test.go`.
- [ ] T118 [US6] E2e in bucket `multicluster`: a remote server's addon, its policy, journal and alerts through the gateway. File: `test/e2e/addons_remote_e2e_test.go`.
- [ ] T119 [P] [US6] E2e in the standalone panel test (`test/e2e/standalone_panel_e2e_test.go`): an addon with a program on a registered cluster.

---

## Phase 8: US5, a component Gameplane does not have (P3)

**Goal**: the Rust map runs in a sandboxed frame and looks like the panel.

**Independent test**: quickstart V7.

- [ ] T120 [US5] `api/internal/handlers/addons_frame.go`: frame page with the headers of contracts/frame-bridge.md for this route only, bootstrap and component inline with their hashes, blocked components refused.
- [ ] T121 [US5] Bootstrap `web/src/addon-frame/bootstrap.ts`, built as its own file and embedded in the API image: WebRTC removal, message port, `gp.*` helpers, basic elements with the panel's tokens.
- [ ] T122 [US5] `web/src/components/addons/CustomFrame.tsx`: Trusted Types check, port setup, declared sources and actions only, confirmation drawn by the panel, limits, ping, error state with "Try again".
- [ ] T123 [P] [US5] Tests for T120 to T122: headers, undeclared source and action, message flood, no `ready`, hang. Files: `api/internal/handlers/addons_frame_test.go`, `web/src/components/addons/CustomFrame.test.tsx`.
- [ ] T124 [US5] Browser tests `web/e2e/specs/addon-frame.spec.ts` with a hostile component in Chromium, Firefox and WebKit: page, cookies, outside requests, images, navigation, DNS hints, WebRTC directly and through a nested frame, action without confirmation. A browser that lets anything through stops this phase and goes to the maintainer.
- [ ] T125 [US5] `module:rust/addons/rust-admin/components/live-map.js`: map image or grid, players that move, zoom, teleport, dark and light, under 700 KiB with no outside library.
- [ ] T126 [US5] `module:rust/addons/rust-admin/addon.yaml`: "Render map" action, `panel.file` source with the exact file pattern, positions every 5 seconds only while watched, map screen.
- [ ] T127 [P] [US5] `test/e2e/fixtures/fakerust/`: positions that move and a small map file.
- [ ] T128 [US5] E2e in bucket `addons`: the map shows and follows a player; a user without the right to read files sees the grid. File: `test/e2e/addons_map_e2e_test.go`.
- [ ] T129 [P] [US5] Custom component chapter in `docs/addons.md` with the full `gp.*` reference.
- [ ] T130 [US5] Security review of the frame, the gate and the agent identity by a fresh reviewer, against contracts/sandbox.md and contracts/frame-bridge.md; fix what it finds.

---

## Phase 9: Polish and delivery

- [ ] T131 Set `addons.enabled` to `true` in `charts/gameplane/values.yaml` and check quickstart V9 for upgrades: every addon off, no difference in the pod template of a game server from this feature (SC-010), in the `upgrade` bucket.
- [ ] T132 Load measurement with the fake server at 200 players and 20 rules in a script `test/e2e/addon_load.sh`: memory of program and database below 256 MB; the Rust frame rate difference is measured in T140 (SC-009).
- [ ] T133 [P] Changelog entries in `changelog/unreleased/`, one per PR that users notice.
- [ ] T134 [P] `docs/game-coverage.md`, `docs/roadmap.md`, `docs/agent-architecture.md`, `docs/dependencies.md` and the repository map in `AGENTS.md` and `CLAUDE.md`.
- [ ] T135 [P] Website: feature list and an addons page in `GameplanePanel/website`, designed in `website.fig` first; pointer bump.
- [ ] T136 Merge the module PRs, raise the module versions, set `gameplaneMinVersion` in both addons, bump the `modules` pointer in Gameplane. Files: `module:rust/module.yaml`, `module:minecraft-java/module.yaml`, `modules`.
- [ ] T137 Check every row "Rust addon" of the spec's Context table against the built addon and list the result in `specs/054-module-addons/checklists/rust-coverage.md` (SC-002).
- [ ] T138 Accessibility and translation pass over all new screens: keyboard, screen reader names, longest texts at 390 width; `i18n-check` clean. Files: `web/src/components/addons/`, `web/src/routes/tabs/Addons.tsx`.
- [ ] T139 Release with the matching module tag by the maintainer; the bundles reach installs only then. Notes: `CHANGELOG.md`, `docs/release-notes.md`.
- [ ] T140 Quickstart walk V1 to V9 on the disposable test cluster, including a person with a Rust client. Record in `specs/054-module-addons/quickstart.md`.
- [ ] T141 Archive the spec: `git mv specs/054-module-addons specs/done_054-module-addons` with reference updates, after everything is merged and walked.

---

## Dependencies

```mermaid
flowchart LR
    S[Setup T001-T004] --> F[Foundation T005-T028]
    F --> US1
    US1 --> US2
    US2 --> US3
    US2 --> US4
    US2 --> US6
    US1 --> US5
    US3 --> P[Polish]
    US4 --> P
    US6 --> P
    US5 --> P
```

- T002 blocks T027 and T046. It needs a person, so ask for it first; everything else in Phase 2 can go on without it.
- T028 (design approval) blocks every React task. API, operator, agent and gate tasks do not wait.
- US3, US4 and US6 are independent of each other once US2 is in. US5 needs only US1.
- T050 to T062 come before T070 to T072; the ready-made program (T074) starts only after the sandbox tests pass, so nothing is built on an unproven sandbox.
- T139 to T141 come last and need the maintainer.

## Parallel work

- **Foundation**: format (T005 to T011), CRD and operator (T013 to T018), agent (T020 to T023), and design (T026) are four separate lines.
- **US1**: T029 to T037 (API) beside T038 to T045 (dashboard, on mock data) beside T047 (fake server).
- **US2**: gate (T051 to T056), operator (T057 to T062), panel side (T063 to T069); then rules, schedule and editor (T076, T077, T080).
- **US3**: T086 to T090 beside T092.
- **US4 and US6**: whole phases side by side.
- **US5**: T120 to T124 beside the map itself (T125).

## Strategy

1. **MVP**: Phases 1 to 3. Rust moderation without typing commands, no extra pods.
2. **Second step**: US2. The sandbox is proven with a hostile program before the real program is written.
3. **Then** US3, US4 and US6 in any order, and US5.
4. The feature stays off by default in the chart until T131, so each PR can be merged as soon as it is green.
