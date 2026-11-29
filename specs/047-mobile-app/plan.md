# Implementation Plan: Android and iOS app

**Branch**: `spec-047/mobile-app` | **Date**: 2026-11-29 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/047-mobile-app/spec.md` (OD-1 to OD-5 settled). Planning raised OD-6 (toolkit; settled: Flutter, valgul 2026-11-29), OD-7 (native widget views; settled: accepted, valgul 2026-11-29) and OD-8 (where the app's source lives), which is open and asked as a decision card on 2026-11-29. This plan is written on OD-8's recommended option and changes if valgul chooses otherwise.

## Summary

A Gameplane app for Android and iOS, written once in Flutter (OD-6) and drawn by its own GPU renderer with no web view (OD-1). It speaks only to the panel's API. Three pieces are built:

1. **API additions (this repository).** A per-device sign-in (`gpdev_` bearer token, modelled on the existing `gpmcp_` and SFTP session tokens) for local and single sign-on accounts; a device guard that lets a device call only the routes the app needs; device list, rename and revoke for users and admins; an app capability route; alert preferences and an alert inbox; the audit `source` value `app`.
2. **Alert relay (this repository, new module `push-relay/`, chart value `pushRelay.enabled`, off by default; OD-3).** The API decides which devices may hear about an event and tells the relay "wake these devices". The relay holds one stream per Android device (and per iPhone while the app is open) and, when the admin supplied their own Apple push key, sends the wake through Apple (OD-5). A wake carries no text; the app fetches the alert from its own panel.
3. **The app (new repository `GameplanePanel/mobile`; OD-8).** Sign-in, several panels, server list and detail, power actions, console, logs, players, backups, alerts, home-screen widgets. The home-screen widgets are the one part that the shared toolkit cannot draw: each platform requires its own widget views, so those are thin native views fed by the shared code (OD-7).

## Technical Context

**Language/Version**: Dart with Flutter stable (app; Impeller renderer on both platforms); Kotlin (Android widget views and the alert stream service) and Swift (iOS widget views and notification handling), both limited to what the platforms do not let Flutter draw (OD-7); Go 1.27 (API additions, `push-relay`); TypeScript strict + React 19 (dashboard device list and relay settings).

**Primary Dependencies**: Flutter SDK; `flutter_secure_storage` (Keychain / Keystore), `web_socket_channel`, `flutter_local_notifications`, `local_auth`, `home_widget`, `workmanager`, `flutter_appauth`-style system sign-in sheet for single sign-on (research R5); all dependencies must be open source with no Google Play Services (FR-038, research R8). API: existing `api/internal/{auth,audit,notify,rbac}`. Relay: `coder/websocket`, `netguard`, an APNs HTTP/2 client written on `net/http` with an ES256 provider token (research R7).

**Storage**: Panel database: one new migration `common/029_mobile_devices.sql` (`mobile_devices`, `mobile_alert_prefs`, `mobile_alerts`, `mobile_signin_codes`). Relay: no storage (connections in memory). App: secrets in the platform secure store; last known data and widget settings in app-private files, shared with the widget through the platform's app group / shared preferences.

**Testing**: API: unit + envtest for device sign-in, guard, revoke and alert routing; e2e bucket `mobile` on Kind (device sign-in, guard allow-list, revoke, alert through the relay stream, relay off). Relay: unit tests with a fake APNs server. App: Dart unit and widget tests, golden tests per screen, integration tests on an Android emulator against a Kind panel in the app repository's CI; iOS build and simulator tests on a macOS runner. All run in CI only.

**Target Platform**: Android 8.0 (API 26) and later; the two most recent major iOS versions; phones and tablets. Relay and API: Kubernetes, amd64 and arm64.

**Project Type**: mobile app (new repository) + additions to the existing API, chart and dashboard + one new small Go service in this repository.

**Performance Goals**: server list in under 2 s (SC-003); live changes shown within 10 s; alerts within 2 min (SC-007); revoked device locked out within 1 min (SC-006); 60 fps scrolling on a five-year-old mid-range phone.

**Constraints**: no web view anywhere (FR-002); nothing but the panel is contacted, except Apple with the admin's own key (FR-004, FR-037); pre-sign-in screens leak nothing (FR-006); no new roles or permissions (FR-026); dashboard unchanged for people without the app (FR-027); F-Droid buildable (FR-038).

**Scale/Scope**: about 14 app screens plus 2 widgets per platform; up to a few hundred servers per panel; up to 10 devices per account; relay sized for a few thousand open streams in one replica.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | New e2e bucket `mobile` in `test/e2e/` drives every new API route and the relay as a device would (a Go test client holding a `gpdev_` token and a relay stream). The app's own end-to-end run (emulator against a Kind panel) lives in the app repository's CI. |
| II. Design-first UI | Pass | App screens and widgets are designed in `mobile.fig` in the app repository and exported with `hack/design/fig-export.ts` before any Dart code. Dashboard additions (devices list, relay status) are designed in `design.fig` first. |
| III. Language best practice | Pass with note | Go: `%w`, no suppressions. Dart: `flutter analyze` with `flutter_lints` strict, no `// ignore`. New languages (Dart, small Kotlin and Swift parts) enter the project; see Complexity Tracking. |
| IV. Spec-driven | Pass | Spec, this plan, tasks next. `push-relay/specs.md` is written with the module; `api/specs.md`, `web/specs.md` and `docs/` are updated in the same changes; the app repository gets its own `specs.md`. |
| V. Delegation | Pass | Implementation goes through workflows per CLAUDE.md rule 13. |
| VI. CI bears the heavy lifting | Pass | Only compile checks locally (`go build ./...`, `flutter build`); analysis, lint and every test suite run in CI. |

Post-design re-check: passes; deviations are recorded in Complexity Tracking.

## Project Structure

### Documentation (this feature)

```text
specs/047-mobile-app/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md              # this file
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── rest-api.md      # device sign-in, device guard, devices, app capability, alerts
│   ├── relay.md         # API <-> relay and device <-> relay
│   ├── helm-values.md   # pushRelay.* chart values
│   └── app.md           # screens, widgets, app <-> widget data, release artefacts
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code

```text
# This repository
api/internal/auth/
├── devices.go                  # gpdev_ tokens: create, list, rename, revoke, lookup, touch
├── device_guard.go             # bearer guard + route allow-list, audit source "app"
├── device_signin.go            # password sign-in, single sign-on code + PKCE exchange
api/internal/handlers/
├── devices.go                  # /users/me/devices, /users/{id}/devices, /auth/device/*
├── mobile.go                   # /mobile/v1/meta, alert prefs, alert inbox, stream ticket
api/internal/notify/
└── app.go                      # per-device recipients (rbac check at event time) -> relay wake
api/internal/db/migrations/common/029_mobile_devices.sql
push-relay/                     # new Go module in go.work; own image `push-relay`
├── cmd/main.go
├── internal/{stream,wake,apns,ticket}/
├── Dockerfile
├── .testcoverage.yml
└── specs.md
charts/gameplane/templates/pushrelay-*.yaml, values.yaml (pushRelay.*)
web/src/routes/                 # account "Devices" card, user dialog devices, settings relay status
test/e2e/mobile_test.go         # bucket `mobile`
docs/mobile-app.md              # install (Android, iOS self-signing), relay, iOS closed-app alerts (FR-039, FR-042)

# New repository GameplanePanel/mobile (OD-8)
lib/
├── core/{api,auth,storage,i18n,theme}/
├── features/{panels,servers,console,logs,players,backups,alerts,settings}/
└── widgets_bridge/             # writes the widget snapshot, schedules refresh
android/app/src/main/kotlin/…   # Glance widgets, alert stream foreground service
ios/GameplaneWidgets/           # WidgetKit extension (SwiftUI)
ios/Runner/                     # notification + app group glue
l10n/                           # app language packs (same format as `i18n/`)
mobile.fig, mobile-export/      # design + export
integration_test/               # emulator suite against a Kind panel
fastlane/metadata/              # F-Droid and release listing text
.github/workflows/{ci,release}.yaml
specs.md
```

**Structure Decision**: The API and relay stay in this repository because the chart ships them and they release with the panel. The app is a separate repository because it has its own toolchain, CI (macOS runner), release artefacts and F-Droid build recipe, and nothing in the chart builds it (OD-8). The relay is a new module in `go.work`, not a split repository: it is small, releases with the chart, and a split would need one more repository for no gain.

## Phases

1. **API device sign-in and guard**: migration, tokens, guard and allow-list, password sign-in, single sign-on exchange, devices routes, audit source, dashboard device list (after its design), e2e.
2. **App core** (needs phase 1): design file, panel connection, sign-in, server list and detail, power actions.
3. **Console, logs, players, backups** in the app (no API change expected; the allow-list already covers them).
4. **Widgets**: snapshot bridge, Android Glance views, iOS WidgetKit views.
5. **Alerts**: relay module and chart, API recipients and inbox, Android stream service, iOS open-app stream and admin-key Apple delivery, docs.
6. **Release**: signed Android package on GitHub, F-Droid recipe, unsigned iOS build on GitHub, install docs.

Phases 1 to 3 are a usable app without widgets or alerts; 4 and 5 are independent of each other.

## Complexity Tracking

| Deviation | Why needed | Simpler alternative rejected because |
|---|---|---|
| New languages: Dart, plus small Kotlin and Swift parts | No toolkit of the project's current languages draws natively on both phones; home-screen widgets must be written in each platform's own widget framework | Go or TypeScript toolkits for phones are either web views (ruled out by OD-1) or not mature on iOS |
| Widget views written twice (OD-7) | Android and iOS render home-screen widgets in their own process from their own view descriptions; a Flutter screen cannot run there | Rendering the widget as a picture from shared code loses screen-reader labels and dark-mode switching (FR-034) |
| New service `push-relay` | OD-3 asks for a relay in the chart; it keeps thousands of long-lived connections and the Apple key out of the API process | Holding streams in the API would tie alert delivery to the single API process and put an internet-facing long-lived endpoint in the process that holds cluster credentials |
| Device route allow-list | Smallest attack surface for a long-lived token on a phone | Giving the device token every session right would expose admin routes to a stolen phone |
