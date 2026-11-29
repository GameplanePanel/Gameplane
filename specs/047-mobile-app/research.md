# Research: spec 047 Android and iOS app

Facts about this repository were read on `master` at `e64eb8af` (2026-11-29). Facts about toolkits and platform rules come from their public documentation as known in mid-2026 and must be re-checked against the current releases at the start of implementation (noted per item).

## R1: Toolkit (OD-6, settled: Flutter)

- **Decision (valgul, 2026-11-29)**: Flutter.
- **Rationale**: one Dart source for Android and iOS; it draws every pixel itself through its GPU renderer (Impeller) and has no web view, which is exactly OD-1; mature on both platforms; builds on Linux CI for Android and on a macOS runner for iOS; many Flutter apps are already built from source by F-Droid; first-class support for accessibility labels, large text and dark mode (FR-025).
- **Alternatives considered**:
  - Compose Multiplatform (Kotlin): on Android it is the platform's own UI toolkit, on iOS it draws through Skia. Shares the language with the Android widget views. Younger on iOS, fewer ready packages for secure storage, background work and sign-in sheets.
  - React Native: one source, but it runs JavaScript and maps to platform views instead of drawing directly; closest to "other web tech", so read as excluded by OD-1.
  - Rust toolkits (Slint, egui, Dioxus native): GPU-drawn and one source, but phone support (keyboard, accessibility, background work, widgets) is not mature.
  - .NET MAUI: not GPU-drawn by itself (wraps platform views) and adds a runtime no part of the project uses.
  - Two native apps (Kotlin + Swift): excluded by "single source".

## R2: Home-screen widgets cannot be drawn by the shared toolkit (OD-7, settled: native views accepted)

- **Finding**: Android renders a home-screen widget inside the launcher from `RemoteViews` (written with Jetpack Glance); iOS renders it from a WidgetKit timeline of SwiftUI views inside a separate extension. Neither runs app code while showing the widget, so no cross-platform toolkit can draw it. This holds for every toolkit in R1.
- **Decision (valgul, 2026-11-29)**: the widget views are written once per platform (Kotlin/Glance, Swift/WidgetKit), kept to layout only. Everything else is shared Dart: fetching, access checks, the snapshot the views read, refresh scheduling (through the `home_widget` and `workmanager` packages).
- **Alternative**: let the shared code paint the widget into a picture that a minimal native stub shows. One drawing source, but the picture has no screen-reader labels, does not follow dark mode or text size by itself, and still needs the native stub.
- **Spec impact**: FR-001 carries an explicit exception for widget views.

## R3: Widget refresh limits

- **Finding**: Android allows periodic background work every 15 minutes at the shortest, so a 30-minute refresh is achievable. iOS gives each widget a daily refresh budget and decides the actual times itself; an app can ask for a refresh every 30 minutes but cannot guarantee it.
- **Decision**: ask for a refresh every 30 minutes on both platforms; also refresh whenever the app is opened and whenever an alert for that server arrives. The widget always shows the time of its data.
- **Spec impact**: FR-031 and SC-010 promised "at least every 30 minutes" on both platforms. That cannot be promised on iOS; both are reworded in the same change as this plan (30 minutes on Android; on iOS a refresh is requested every 30 minutes and happens when the system grants it).

## R4: Device sign-in

- **Finding**: the API authenticates the dashboard with a session cookie plus CSRF token, and already has two bearer-token kinds with their own guards: personal MCP tokens (`gpmcp_`, `api/internal/auth/mcptokens.go`, route allow-list `mcpTokenRouteAllowed`) and SFTP session tokens (`api/internal/auth/sftp_guard.go`, `sftpRouteAllowed`). Password resets bump `users.session_epoch` (migration 019). `audit_events.source` exists since migration `common/024`.
- **Decision**: a third bearer kind, `gpdev_` + 32 random bytes, stored as a digest only, one row per device in `mobile_devices` with the account's `session_epoch` at creation. A device guard authenticates it, refuses any route not on the device allow-list, skips CSRF (no cookie is involved), sets audit `source` to `app`, and touches `last_used_at` at most once a minute. A token is valid while its row is not revoked and its epoch equals the account's, so password reset, account deletion and admin sign-out end it (FR-008). Limit: 10 active devices per account.
- **Alternatives considered**: reuse the session cookie (CSRF and browser expiry do not fit an app, and devices could not be listed or revoked one by one); reuse MCP tokens (read-only scope, expiry windows and naming do not fit); OAuth2 device grant (more protocol than needed for a first-party app).

## R5: Single sign-on from the app

- **Finding**: the OIDC flow is server-side (`/auth/oidc/{provider}/start` and `/callback`), ending in a dashboard session cookie.
- **Decision**: the app opens the same start route in the platform's secure sign-in sheet (the system browser sheet, not a web view inside the app) with `device=1`, a PKCE challenge, a device name and platform. After the normal callback and role decision, instead of setting a cookie the API stores a single-use code (60 s) bound to the challenge and redirects to `gameplane://signin?code=…`. The app exchanges code + verifier at `POST /auth/device/exchange` for its `gpdev_` token. No cookie is set on that path.
- **Rationale**: every provider the dashboard supports works unchanged; the code is useless without the verifier, so another app catching the redirect gains nothing.
- **Note**: the sign-in sheet is the operating system's, required by identity providers; it is not a Gameplane screen, so FR-002 holds.

## R6: Alert relay shape (OD-3)

- **Decision**: a separate small service in the chart, `push-relay`, off by default. Flow: the notifier in the API already watches server and backup status changes (`api/internal/notify`); a new internal sink computes, at event time, the devices whose user may read that server and has that event kind on, writes one `mobile_alerts` row per device, and posts the device ids to the relay. The relay wakes each device: over its open stream, by UnifiedPush when the device registered an endpoint, or through Apple when the admin's key is set and the device registered an Apple token. The wake carries only an opaque alert id. The app then fetches the alert from `GET /mobile/v1/alerts` with its device token and shows a local notification.
- **Rationale**: text never leaves the panel; the relay needs no database and no cluster access; access is checked by the API at event time (FR-021) and again when the device fetches.
- **Device-to-relay trust**: the API signs a short-lived stream ticket (device id, expiry) with a key shared with the relay through a chart-made Secret; the relay verifies it offline. A revoked device gets no new ticket, and the API tells the relay to drop its stream.
- **Android without Google (FR-036, FR-038)**: the app keeps one WebSocket to the relay in a foreground service (the same approach ntfy uses for instant delivery), with a low-priority ongoing notification as Android requires. When a UnifiedPush distributor is installed, the app registers its endpoint instead and holds no connection of its own. Firebase is not used.
- **Alternatives considered**: streams inside the API process (see plan, Complexity Tracking); polling from background work (15 minutes at best, misses SC-007).

## R7: iOS alerts (OD-5)

- **Finding**: Apple delivers to a closed app only through its push service, authenticated with a key of the developer team that signed the app, for that app's bundle identifier. Apps signed with a free Apple account cannot use push at all.
- **Decision**: while the app is open it holds the same relay stream as Android and shows alerts itself. Closed-app delivery exists only when the chart is given the admin's Apple key (`pushRelay.apns.existingSecret` with key id, team id and bundle identifier); the relay then sends a content-free wake through Apple, and the app fetches the text from its panel (a notification service extension fills in server name and event). The key is an admin-made Secret referenced by name, the same rule as theme source credentials; the API reports only "set" or "not set" (FR-040).
- **The app learns which case applies** from `/mobile/v1/meta` (`alerts.iosClosedApp`) and from whether the system granted it a push token (FR-041).

## R8: Distribution (OD-4)

- **Android**: release workflow builds a signed APK on a version tag and attaches it to the GitHub release; F-Droid builds from source with its own recipe (`fastlane/metadata` for the listing). All dependencies are open source and none needs Google Play Services. The signing key is a repository secret that only valgul can create.
- **iOS**: release workflow builds on a macOS runner without code signing and attaches the unsigned `.ipa` to the GitHub release. Users sign it with their own Apple account (free account: 7 days, no push; paid: 1 year). `docs/mobile-app.md` explains this (FR-039). No App Store, no TestFlight.
- **To verify at implementation start**: that the app group shared between the app and its widget extension survives signing with a free Apple account through the common sideloading tools. If it does not, the iOS widget cannot read the sign-in on free-signed installs; that would be raised as a new open decision, not worked around.

## R9: App and panel compatibility (FR-011)

- **Finding**: `/auth/providers` is the only route usable before sign-in and must not reveal versions (login privacy).
- **Decision**: before sign-in the app only checks that `/auth/providers` answers in the Gameplane shape. After sign-in, `/mobile/v1/meta` returns an integer `apiLevel` and `minAppLevel`; the app carries its own `appLevel` and `minApiLevel`. Either side below the other's minimum gives the "update the app" or "update the panel" screen. Levels rise only on a breaking change to the routes the app uses.

## R10: Safe repeats of power actions

- **Finding**: start and stop set a desired state and are naturally safe to repeat; restart is not.
- **Decision**: device callers send an `Idempotency-Key` header on restart; the API remembers the key per device for 60 s and answers a repeat with the first result. The dashboard is unaffected.

## R11: Languages and theme

- **Decision**: the app ships its own packs in `l10n/` in the pack format of `i18n/`, checked by the existing `i18n-check` tool in the app's CI and translated through a new Weblate component. It picks the phone language when the panel lists it, else the panel default (both from `/mobile/v1/meta`). Accent colours come from `GET /users/me/preferences`; custom CSS is ignored (FR-024).

## R12: No new permissions (FR-026)

- **Decision**: users manage their own devices with no permission beyond being signed in (as for SFTP keys and MCP tokens); admins list and revoke any user's devices through the existing user-management right. Relay status and Apple key state are read through the existing admin configuration right. Nothing is added to the role model, so spec 039 is untouched.
