# Tasks: Android and iOS app (spec 047)

**Input**: `specs/047-mobile-app/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). All decisions OD-1 to OD-8 settled. Not v1 scope: nothing here is built before v1 unless valgul says so.

**Tests**: required by the constitution (Principle I: e2e for every feature) and the coverage gates in CLAUDE.md. Test tasks are listed with each story. Every test change needs valgul's sign-off before it is pushed (CLAUDE.md override 1) and a fresh-agent review of only the test diff. Tests run in CI only (CLAUDE.md rule 8).

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task. Paths starting with `mobile:` are in the new repository `GameplanePanel/mobile`; all other paths are in this repository.

**PR stack** (one thread = one branch per PR, all target `master` of their repository): A = API device sign-in + guard (T004-T017, T030), B = dashboard devices design + screens (T018-T021), C = app scaffold + design (T002, T003, T022-T029), D = app sign-in and panels (T031-T038, T086-T089), E = app servers and power (T039-T046), F = app console (T047-T050), G = app upkeep screens (T076-T085), H = app widgets (T051-T060), I = relay + chart + API alerts (T061-T069), J = app alerts (T070-T075), K = release and docs (T090-T100).

**Build state (2026-11-29)**: valgul gave the build go and asked for local work only (no PR, no push). Tasks ticked below are written and compile (`go build ./...`, also with `-tags postgres`) on the local branch `feat/047-device-signin`; none has run in CI, and their tests (T006, T008, T017, T030) are not written yet.

## Phase 1: Setup

- [x] T001 valgul creates the repository `GameplanePanel/mobile` (default branch `master`, rulesets copied from Gameplane); sessions cannot create repositories. Blocks every `mobile:` task. Done: created by valgul 2026-11-29 (https://github.com/GameplanePanel/mobile); required status checks are added to its ruleset once T003 gives it CI.
- [ ] T002 Scaffold the Flutter project in `mobile:` (`flutter create --org io.gameplane --platforms android,ios`, app name "Gameplane"): `mobile:pubspec.yaml`, `mobile:analysis_options.yaml` (`flutter_lints`, strict casts/inference, no `// ignore`), `mobile:README.md`, `mobile:CLAUDE.md` as a symlink to `mobile:AGENTS.md` modelled on `themes/CLAUDE.md` (CI verifies; design-first; no web view; no closed-source or Google dependency), `mobile:specs.md`, `mobile:LICENSE` copied from this repository.
- [ ] T003 [P] `mobile:.github/workflows/ci.yaml`: jobs `analyze` (`flutter analyze`, `dart format --set-exit-if-changed`), `test` (`flutter test --coverage`, threshold 80), `build-android` (`flutter build apk --release` unsigned), `build-ios` (macOS runner, `flutter build ios --release --no-codesign`), `no-webview` (fails when `flutter pub deps` lists `webview_flutter`, `flutter_inappwebview` or any package with a platform web view, or when `WebView`/`WKWebView` appears under `mobile:android/` or `mobile:ios/`), `deps-open-source` (fails on `com.google.android.gms`, `com.google.firebase` in the resolved Gradle dependencies); actions pinned by SHA; `mobile:.github/dependabot.yml`.

## Phase 2: Foundational (blocks every story)

- [x] T004 Migration `api/internal/db/migrations/common/029_mobile_devices.sql`: tables `mobile_devices`, `mobile_alert_prefs`, `mobile_alerts`, `mobile_signin_codes` exactly per data-model.md, portable SQL (rules in `api/internal/db/migrations/README.md`); take the next free number if 029 is used by then.
- [x] T005 `api/internal/auth/devices.go`: `DeviceTokenPrefix = "gpdev_"`, `CreateDevice`, `ListDevices`, `RenameDevice`, `RevokeDevice`, `RevokeAllDevices(userID)`, `lookupDevice` (active row and `session_epoch` equal to the account's), `touchDevice` (at most once a minute), limit 10 active per user, revoked rows deleted after 30 days in the session GC loop; modelled on `api/internal/auth/mcptokens.go`.
- [ ] T006 [P] Unit tests `api/internal/auth/devices_test.go`: create/list/rename/revoke, limit, digest-only storage, epoch mismatch invalidates, GC of revoked rows (needs sign-off, new tests).
- [x] T007 `api/internal/auth/device_guard.go`: `DeviceGuard` middleware for `Authorization: Bearer gpdev_…`: authenticate, refuse a request that also carries a session cookie, skip CSRF, set audit source `app`, enforce `deviceRouteAllowed(method, path)` with the allow-list of contracts/rest-api.md ("Device guard"), `403 server.devices.route_not_allowed` otherwise; RBAC middleware runs after it unchanged.
- [ ] T008 [P] Unit tests `api/internal/auth/device_guard_test.go`: every allow-listed route passes, a table of refused routes (`/users`, `/admin/config`, `/clusters`, `PUT /servers/{name}`, `/servers/{name}/files/*`), cookie + token refused, revoked token `401` (needs sign-off).
- [x] T009 Wire `DeviceGuard` into the protected router in `api/cmd/main.go` next to `MCPTokenGuard` and `SFTPSessionGuard`; make the WebSocket mount (`api/internal/ws`) accept the device token from the upgrade request's `Authorization` header.
- [x] T010 Audit: requests authenticated by a device write `audit_events.source = 'app'` in `api/internal/audit/audit.go` (same mechanism as the SFTP source value); device sign-in, sign-out, rename and revoke write an audit row with the device name in `reason`.
- [x] T011 Add localizable error ids `server.devices.limit_reached`, `server.devices.route_not_allowed`, `server.devices.alerts_unavailable`, `server.devices.apns_unavailable` to `api/internal/messages` and the `i18n/` packs.
- [x] T012 `db.Store.DeleteUser` in `api/internal/db/users.go` also deletes the user's `mobile_devices`, `mobile_alert_prefs`, `mobile_alerts`, `mobile_signin_codes`; password reset and admin sign-out end device tokens through the `session_epoch` check (FR-008).

**Checkpoint**: `go build ./...` passes in `api/`; a hand-made `gpdev_` row authenticates an allow-listed route in envtest.

## Phase 3: User Story 1 — Connect the app to my panel (P1) 🎯 MVP part 1

**Goal**: add a panel by address, sign in with password or single sign-on, stay signed in, be revocable.

**Independent test**: quickstart §1.

### API

- [x] T013 [US1] `POST /auth/device/login` in new `api/internal/handlers/devices.go` + `api/internal/auth/device_signin.go`: same credential check, generic `invalid credentials` and rate-limit buckets as `POST /auth/login`; `201 {token, device}`.
- [x] T014 [US1] Single sign-on device path: `device=1&challenge&deviceName&platform` on `/auth/oidc/{provider}/start` and `/callback` in `api/internal/auth/oidc.go`; on success store a `mobile_signin_codes` row (60 s) and redirect to `gameplane://signin?code=…` with no session cookie; on refusal `gameplane://signin?error=invalid_credentials`. `POST /auth/device/exchange` verifies the S256 challenge, consumes the code on every attempt, rate-limited per IP (research R5).
- [x] T015 [US1] Device routes in `api/internal/handlers/devices.go`: `DELETE /auth/device`, `GET /users/me/devices`, `PATCH`/`DELETE /users/me/devices/{id}` (session callers only), `GET /users/{id}/devices`, `DELETE /users/{id}/devices/{deviceId}`; add the `/users/{id}/devices` rules to `api/internal/rbac/rbac.go` under the existing `users:read` / `users:manage` permissions (no new permission, FR-026).
- [x] T016 [US1] `GET /mobile/v1/meta` in new `api/internal/handlers/mobile.go`: `apiLevel` (constant 1), `minAppLevel`, `instanceName`, `languages`, `defaultLanguage`, `alerts` (all false until phase 7); device callers only.
- [ ] T017 [P] [US1] Envtest `api/internal/handlers/devices_envtest_test.go`: password sign-in, wrong password generic error and rate limit shared with `/auth/login`, single sign-on code exchange (right verifier, wrong verifier, reuse, expiry), limit 10, revoke by user and by admin, password reset ends tokens, `DeleteUser` removes rows (needs sign-off).

### Dashboard (design first)

- [ ] T018 [US1] Design in `design.fig`: Account page "Devices" card (name, platform, last used, alerts on/off, rename, revoke, empty state), admin user dialog "Devices" section, in dark, light and 390 px; run the `pen-componentize` and `design-export` skills; commit the export. Needs valgul's design approval before T019.
- [ ] T019 [US1] `web/src/lib/api.ts` client methods and `web/src/types.ts` types for the device routes.
- [ ] T020 [US1] Build the Devices card in the account route and the user dialog section under `web/src/routes/` per the approved export; strings in the `i18n/` packs.
- [ ] T021 [P] [US1] Web tests for T020 next to the changed routes (`*.test.tsx`), keeping the coverage gates (needs sign-off).

### App

- [ ] T022 [US1] Design every screen of contracts/app.md in `mobile:mobile.fig` (phone dark, phone light, tablet) with the components on boards per the `pen-canvas-layout` skill; palette and type from the dashboard's tokens; export with this repository's `hack/design/fig-export.ts` to `mobile:mobile-export/`. Needs valgul's design approval before any screen task.
- [ ] T023 [P] [US1] `mobile:lib/core/theme/`: tokens generated from the design export (colours, type scale, spacing), light and dark, accent override from user preferences (FR-024).
- [ ] T024 [P] [US1] `mobile:lib/core/i18n/` + `mobile:l10n/en.json`: pack loader in the `i18n/` pack format with the ICU subset the dashboard uses; CI step running this repository's `i18n-check` on `mobile:l10n/` (research R11).
- [ ] T025 [P] [US1] `mobile:lib/core/storage/`: secure store for tokens (`flutter_secure_storage`), per-panel cache files, "remove panel" wipes token, cache, widget snapshots and alert registration (FR-010).
- [ ] T026 [US1] `mobile:lib/core/api/client.dart`: HTTP client with device bearer token, platform trust store only, error mapping (JSON error ids, non-JSON `5xx` = "the panel is not answering", `401` = local sign-out), no cookies.
- [ ] T027 [P] [US1] `mobile:lib/core/api/models/`: typed models for the routes on the device allow-list, generated from hand-written JSON fixtures taken from this repository's API tests.
- [ ] T028 [P] [US1] `mobile:test/core/`: unit tests for T025-T027 with a fake HTTP server (needs sign-off).
- [ ] T029 [US1] App shell `mobile:lib/app.dart`: router, panel switcher slot, offline banner, accessibility defaults (semantics on every control, text scaling, contrast per FR-025).
- [ ] T030 [US1] e2e `test/e2e/mobile_test.go` (build tag `e2e`, new bucket `mobile` in `test/e2e/buckets.sh` and the CLAUDE.md bucket list; `t.Parallel()`, unique names, at most 7 admin logins): device sign-in, allow-list refusal, start/stop a server with the device token and audit source `app`, revoke locks the device out within 1 minute (SC-006), SC-008 table (each action refused for a read-only user). Use the `e2e-test-authoring` skill (needs sign-off).
- [ ] T031 [US1] "Add panel" screen `mobile:lib/features/panels/add_panel.dart`: probes `GET /auth/providers`, distinguishes not a Gameplane panel / cannot reach / certificate not trusted, stores nothing on failure.
- [ ] T032 [US1] "Sign in" screen `mobile:lib/features/panels/sign_in.dart`: password sign-in; shows only "invalid credentials" on any failure (FR-006).
- [ ] T033 [US1] Single sign-on `mobile:lib/core/auth/sso.dart`: system sign-in sheet (ASWebAuthenticationSession / Custom Tabs, not a web view), PKCE, `gameplane://signin` handler registered in `mobile:android/app/src/main/AndroidManifest.xml` and `mobile:ios/Runner/Info.plist`, code exchange.
- [ ] T034 [US1] Compatibility check `mobile:lib/core/api/compat.dart` after sign-in from `/mobile/v1/meta` and the "Update needed" screen (research R9).
- [ ] T035 [US1] Settings screen `mobile:lib/features/settings/`: sign out (`DELETE /auth/device`), app lock with the phone's unlock (`local_auth`, FR-012), language, about.
- [ ] T036 [P] [US1] Widget and golden tests `mobile:test/features/panels/` for T031-T035 (needs sign-off).
- [ ] T037 [US1] Integration test harness `mobile:integration_test/`: CI job that starts a Kind panel from this repository's chart at the pinned `GAMEPLANE_REF`, boots an Android emulator, and runs the suite; first test: add panel, sign in, see an empty server list.
- [ ] T038 [US1] `docs/mobile-app.md` (first part): what the app is, connecting, signing in, revoking a device.

**Checkpoint**: quickstart §1 passes on Android.

## Phase 4: User Story 2 — See and control my servers (P1) 🎯 MVP part 2

**Goal**: live server list and detail, start/stop/restart.

**Independent test**: quickstart §2 and §4.

- [ ] T039 [US2] Restart idempotency in `api/internal/handlers/` lifecycle handler: device callers' `Idempotency-Key` remembered per device for 60 s, repeat returns the first response (research R10); envtest case in `api/internal/handlers/lifecycle_envtest_test.go` (needs sign-off).
- [ ] T040 [US2] `mobile:lib/features/servers/data/`: repository over `/fleet/servers`, `/servers/{name}`, `/servers/{name}/capabilities`, `/events` (SSE) with reconnect; last known list cached with its fetch time.
- [ ] T041 [US2] Servers screen `mobile:lib/features/servers/servers_screen.dart`: state, players, resource use, search, filter by state and cluster, unreachable clusters named, offline view with data age.
- [ ] T042 [US2] Server screen `mobile:lib/features/servers/server_screen.dart`: state, join address (copy), failure reason, recent events, live update within 10 s.
- [ ] T043 [US2] Power actions `mobile:lib/features/servers/power.dart`: start/stop/restart offered only when capabilities allow, progress until the new state or the failure reason, `Idempotency-Key` on restart, double-tap guard.
- [ ] T044 [P] [US2] Unit, widget and golden tests `mobile:test/features/servers/` (needs sign-off).
- [ ] T045 [US2] Integration tests `mobile:integration_test/servers_test.dart`: list matches the API, stop then start a server, read-only account sees no power buttons.
- [ ] T046 [US2] Integration test `mobile:integration_test/no_dashboard_test.dart`: with the dashboard's static serving blocked at the ingress, the whole suite still passes (SC-005).

**Checkpoint**: MVP. A usable app: connect, see servers, restart one.

## Phase 5: User Story 3 — Console (P2)

**Goal**: live console with command input on a phone.

**Independent test**: quickstart §3 step 1-2.

- [ ] T047 [US3] `mobile:lib/features/console/data/console_channel.dart`: WebSocket to `/ws/servers/{name}/console` with the device token in the upgrade header, reconnect with backoff, "lines may have been missed" marker.
- [ ] T048 [US3] Console screen `mobile:lib/features/console/console_screen.dart`: monospace output with scroll-back, command field with history, keyboard-safe layout, hidden when the user lacks console access.
- [ ] T049 [P] [US3] Tests `mobile:test/features/console/` with a fake socket (needs sign-off).
- [ ] T050 [US3] Integration test `mobile:integration_test/console_test.dart`: send a command to a running test server and read its output; background and return reconnects.

## Phase 6: User Story 7 — Server status on the home screen (P2)

**Goal**: Server and My servers widgets on both platforms.

**Independent test**: quickstart §5.

- [ ] T051 [US7] First check (research R8): confirm on a real iPhone that the app group between `Runner` and the widget extension works when the unsigned `.ipa` is signed with a free Apple account through a common sideloading tool; write the result into `specs/047-mobile-app/research.md` R8. If it fails, stop and raise a new open decision before T056.
- [ ] T052 [US7] `mobile:lib/widgets_bridge/snapshot.dart`: per-widget snapshot `{panel, target, items, fetchedAt, status}` per contracts/app.md, written through `home_widget` to shared preferences (Android) and the app group (iOS).
- [ ] T053 [US7] `mobile:lib/widgets_bridge/refresh.dart`: background refresh with `workmanager` every 30 minutes, on app open, and on an alert for a shown server; fetches with the device token; sets `status` to `sign_in`, `no_access`, `gone` or `unreachable` as the API answers.
- [ ] T054 [US7] Widget configuration screen `mobile:lib/features/widgets/configure_screen.dart`: pick panel, then server or "my servers"; with app lock on, confirm that names and state show without unlocking.
- [ ] T055 [P] [US7] Android views `mobile:android/app/src/main/kotlin/io/gameplane/widgets/` (Jetpack Glance): Server (small, medium) and My servers (medium, large), layout only, light/dark, content descriptions, tap opens the app on the target (`gameplane://server/…`).
- [ ] T056 [P] [US7] iOS views `mobile:ios/GameplaneWidgets/` (WidgetKit + SwiftUI extension, app group, timeline asking for a refresh every 30 minutes): the same two widgets, layout only, accessibility labels, deep link on tap.
- [ ] T057 [US7] Deep links `gameplane://server/{panel}/{cluster}/{namespace}/{name}` and `gameplane://servers/{panel}` in `mobile:lib/app.dart`.
- [ ] T058 [P] [US7] Tests `mobile:test/widgets_bridge/`: snapshot states for signed out, revoked, lost access, deleted server, unreachable panel (needs sign-off).
- [ ] T059 [US7] Integration test `mobile:integration_test/widget_test.dart` (Android emulator): add a Server widget, stop the server through the API, trigger the refresh worker, read the widget's rendered state.
- [ ] T060 [US7] `docs/mobile-app.md`: widgets section, including that iOS decides refresh times.

## Phase 7: User Story 4 — Know when something goes wrong (P2)

**Goal**: alerts from the chart's relay; Android closed-app, iOS open-app, iOS closed-app with the admin's Apple key.

**Independent test**: quickstart §6.

### Relay and chart

- [ ] T061 [US4] New module `push-relay/`: `go.mod` (`github.com/GameplanePanel/gameplane/push-relay`), add to `go.work` and `GO_MODULES` in `Makefile`, `.testcoverage.yml` (threshold 80, add to the CLAUDE.md coverage list), `specs.md`, `Dockerfile`, `make image-push-relay`, the image in `.github/workflows/publish-edge.yaml` and `release.yaml` with cosign signing, and in the `check-dev-load-images` list.
- [ ] T062 [US4] `push-relay/internal/ticket/`: HMAC-SHA-256 ticket `{deviceId, expiresAt}` sign and verify; the signing half is imported by the API (shared package, no other dependency) with unit tests.
- [ ] T063 [US4] `push-relay/internal/stream/`: `GET /push/v1/stream` WebSocket per contracts/relay.md (one stream per device, ping, renew, close 4401, per-IP limits, 1 KiB message cap) with unit tests.
- [ ] T064 [US4] `push-relay/internal/wake/`: `POST /internal/v1/wake`, `/internal/v1/drop`, `GET /internal/v1/status` with shared-key auth; UnifiedPush delivery through `netguard.IsPublic` (`https` only, `404`/`410` = `endpoint_gone`) with unit tests.
- [ ] T065 [US4] `push-relay/internal/apns/`: Apple delivery on `net/http` HTTP/2 with an ES256 provider token from `key.p8`, `keyId`, `teamId`; payload exactly per contracts/relay.md (generic title, `mutable-content`, `alertId`, nothing else); unit tests against a fake Apple server asserting the payload carries no panel data.
- [ ] T066 [US4] Chart `charts/gameplane/templates/pushrelay-{deployment,service,networkpolicy,secret,ingress}.yaml` and `pushRelay.*` in `charts/gameplane/values.yaml` + `values.schema.json` per contracts/helm-values.md (off by default, value check for `apns`, generated shared key kept across upgrades); chart tests for off, on, and on with `apns`.

### API

- [ ] T067 [US4] `api/internal/notify/app.go`: on server failed, server recovered and backup failed, select devices whose user may read the server at event time and has the event on, write `mobile_alerts`, post wakes to the relay, clear endpoints reported `endpoint_gone`; revoke, sign-out and alerts-off send `drop`; 7-day cleanup in the GC loop.
- [ ] T068 [US4] Alert routes in `api/internal/handlers/mobile.go`: `GET`/`PUT /mobile/v1/alerts/prefs`, `POST /mobile/v1/alerts/ticket`, `GET /mobile/v1/alerts?after=` (re-checks access), `alerts` block of `/mobile/v1/meta` from the relay's status, `installTimeSettings.pushRelay` in `GET /admin/config`; endpoint encrypted with the panel key.
- [ ] T069 [P] [US4] Envtest `api/internal/handlers/mobile_alerts_envtest_test.go` and e2e additions in `test/e2e/mobile_test.go`: relay off = unavailable and nothing sent; relay on = failure of a server wakes a device stream within 2 minutes and the inbox returns it; a user without access gets none; revoke drops the stream (needs sign-off).

### App

- [ ] T070 [US4] `mobile:lib/features/alerts/data/`: prefs, ticket, inbox fetch after a wake, local notification (`flutter_local_notifications`) naming only the server and the event (FR-022), tap opens the server.
- [ ] T071 [US4] Android stream service `mobile:android/app/src/main/kotlin/io/gameplane/alerts/StreamService.kt`: foreground service holding the relay WebSocket with a low-priority ongoing notification, reconnect with backoff, start on boot; UnifiedPush registration instead when a distributor is installed (research R6).
- [ ] T072 [US4] iOS `mobile:ios/Runner/` + `mobile:ios/GameplaneNotifications/`: open-app stream; when the system grants a push token register transport `apns`; notification service extension fetches the alert text from the panel and falls back to the generic title.
- [ ] T073 [US4] Alerts and Alert settings screens `mobile:lib/features/alerts/`: per device on/off and per event; "alerts are not available on this panel" when the relay is off; on iOS state which case applies and never offer a closed-app switch that cannot work (FR-041).
- [ ] T074 [P] [US4] Tests `mobile:test/features/alerts/` (needs sign-off).
- [ ] T075 [US4] Integration test `mobile:integration_test/alerts_test.dart` (Android emulator, relay on): app in background, server fails, notification appears and opens the server.

## Phase 8: User Story 5 — Everyday upkeep (P3)

**Goal**: logs, players, backups (OD-2).

**Independent test**: quickstart §3 step 3.

- [ ] T076 [US5] Scout the exact players read, kick and ban routes and the backup list/create routes in `api/specs.md` and `api/internal/handlers/`; correct the allow-list in `api/internal/auth/device_guard.go` and contracts/rest-api.md if a path differs.
- [ ] T077 [P] [US5] Logs screen `mobile:lib/features/logs/`: recent game log and pod log with live tail over `/ws/servers/{name}/logs` and `/logs/pod`.
- [ ] T078 [P] [US5] Players screen `mobile:lib/features/players/`: online list; kick and ban with confirmation when allowed.
- [ ] T079 [P] [US5] Backups screen `mobile:lib/features/backups/`: past backups with outcome and size; "back up now" when allowed.
- [ ] T080 [US5] "Done in the dashboard" notice component `mobile:lib/core/widgets/dashboard_notice.dart` used for files, mods, modpacks, schedules, restore and server creation; plain text, opens nothing (FR-019).
- [ ] T081 [P] [US5] Tests `mobile:test/features/{logs,players,backups}/` (needs sign-off).
- [ ] T082 [US5] Integration tests `mobile:integration_test/upkeep_test.dart`: start a backup and see it listed; read logs.
- [ ] T083 [US5] Device-token e2e cases for player and backup actions in `test/e2e/mobile_test.go` (allowed and refused; needs sign-off).
- [ ] T084 [US5] `docs/mobile-app.md`: what the app does and what stays in the dashboard.
- [ ] T085 [US5] Update `api/specs.md`, `web/specs.md`, `docs/security.md` (device tokens, guard, relay in the threat model) and `docs/agent-architecture.md` for everything added so far.

## Phase 9: User Story 6 — More than one panel (P3)

**Goal**: several panels, switch, remove one.

**Independent test**: quickstart §7.

- [ ] T086 [US6] Panels screen and switcher `mobile:lib/features/panels/panels_screen.dart`: list, switch, remove (wipes everything of that panel).
- [ ] T087 [US6] Per-panel isolation in `mobile:lib/core/storage/` and the API client: no request ever carries another panel's token; alerts and widgets keyed by panel.
- [ ] T088 [P] [US6] Tests `mobile:test/features/panels/multi_panel_test.dart` (needs sign-off).
- [ ] T089 [US6] Integration test `mobile:integration_test/two_panels_test.dart` with two Kind panels or two releases in one cluster.

## Phase 10: Release, docs, polish

- [ ] T090 valgul adds the Android signing key as repository secrets in `GameplanePanel/mobile` (environment `release-signing`: keystore, alias, passwords); sessions cannot create secrets.
- [ ] T091 `mobile:.github/workflows/release.yaml`: on a `v*` tag build the signed `gameplane-<version>.apk` and the unsigned `gameplane-<version>-unsigned.ipa` (macOS runner, no code signing) and attach both to the GitHub release; no store upload step exists (OD-4).
- [ ] T092 [P] F-Droid: `mobile:fastlane/metadata/android/en-US/` (title, descriptions, changelogs, screenshots from the design export) and a build recipe draft in `mobile:docs/fdroid.md`; valgul submits the F-Droid inclusion request (outside the repositories).
- [ ] T093 [P] `docs/mobile-app.md`: installing on Android (GitHub, F-Droid) and on iOS (signing the GitHub build with your own Apple account, 7-day limit of free accounts, no push on free accounts) (FR-039).
- [ ] T094 [P] `docs/mobile-app.md`: turning the relay on, and closed-app alerts on iOS with the admin's own Apple key and signed build (FR-042); `docs/install.md` and the chart README mention `pushRelay.*`.
- [ ] T095 Dashboard Settings: relay status and Apple key "set / not set" row — design in `design.fig` first (export, approval), then `web/src/routes/` and tests.
- [ ] T096 [P] Weblate: new component for `mobile:l10n/` (valgul or a thread with Weblate access creates it; permission grants are blocked for sessions); `docs/translating.md` updated.
- [ ] T097 [P] Changelog entries `changelog/unreleased/<PR>-<slug>.md` in each Gameplane PR with a user-visible change (device sign-in routes, devices list, `pushRelay.*` values, relay image).
- [ ] T098 [P] Website: docs page for the app in `GameplanePanel/website` (`src/content/docs/mobile-app.mdx`) and the pointer bump in this repository.
- [ ] T099 Performance pass on a mid-range device profile: server list under 2 s, 60 fps scrolling (SC-003); fix what the Flutter performance overlay shows.
- [ ] T100 valgul walks `specs/047-mobile-app/quickstart.md` on a real Android phone and a real iPhone; then archive the spec with the `spec-archive` skill.

## Dependencies

- T001 blocks every `mobile:` task. Phase 2 blocks every story.
- US1 API (T013-T017) blocks the app's sign-in (T031-T037). T022 (design approval) blocks every app screen task. T018 blocks T019-T021.
- US2 needs US1. US3, US5, US6 and US7 each need US2's server repository (T040) and are independent of each other.
- US4 needs US1; T061-T066 (relay, chart) and T067-T068 (API) come before T070-T075. T053's "refresh on alert" hook needs T070 but the widgets ship without it.
- T051 gates T056. T076 comes before T078 and T079.
- Release tasks (T090-T094) need at least US1 and US2.

## Parallel examples

- After T012: T013, T014, T015 touch different files and can run together; T017 follows.
- After T022 and T026: T023, T024, T025, T027 in parallel.
- After T040: one agent each on US3 (T047-T050), US7 (T052-T059), US5 screens (T077-T079).
- T055 (Kotlin) and T056 (Swift) in parallel once T052 fixes the snapshot format.
- T062-T065 in parallel inside `push-relay/` (separate packages).

## Implementation strategy

1. **MVP = US1 + US2** (phases 1 to 4): connect, sign in, list, power. Ship as a first Android package and iOS build (T091, T093).
2. Then console (US3) and widgets (US7), which need no further API change.
3. Then alerts (US4): relay and chart first, Android delivery, iOS open-app, iOS admin-key delivery last.
4. Then upkeep screens (US5), several panels (US6), F-Droid and the remaining docs.
5. Each lettered PR in the stack is opened ready for review, green in CI, with its design export where it touches a screen.
