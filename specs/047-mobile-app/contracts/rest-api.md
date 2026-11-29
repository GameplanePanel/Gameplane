# Contract: panel API additions for the app

All routes are additive (FR-027). Error bodies use the existing localizable error ids. Exact handler and middleware placement is decided in tasks; route names here are binding.

## Before sign-in

- `GET /auth/providers` (existing, unchanged): the app's only pre-sign-in call. It tells the app the address is a Gameplane panel and which sign-in methods exist. No new field is added (FR-006).

## Device sign-in

- `POST /auth/device/login` — body `{username, password, deviceName, platform}`. Same checks, same generic `invalid credentials` failure and the same per-IP and per-user rate-limit buckets as `POST /auth/login` (FR-009). `201 {token, device}`; the token is shown once. `409 server.devices.limit_reached` at 10 active devices.
- `GET /auth/oidc/{provider}/start?device=1&challenge=<S256>&deviceName=…&platform=…` — the existing start route with device parameters. The callback, role decision and audit are unchanged; on success it stores a single-use code and redirects to `gameplane://signin?code=<code>` instead of setting a session cookie. On refusal it redirects to `gameplane://signin?error=invalid_credentials`.
- `POST /auth/device/exchange` — body `{code, verifier}`. `201 {token, device}`; any failure is `401 invalid credentials` and consumes the code. Rate-limited per IP.
- `DELETE /auth/device` — device token only: revokes the calling device (sign-out).

## Device guard

Requests with `Authorization: Bearer gpdev_…` are authenticated by the device guard:

- valid while the device row is active and its epoch matches the account's (FR-007, FR-008); otherwise `401`;
- no CSRF token is required (no cookie is used); a request carrying both a device token and a session cookie is refused;
- audit rows carry `source = "app"` (FR-017);
- only allow-listed routes pass; everything else is `403 server.devices.route_not_allowed`:
  - read: `/fleet/servers`, `/fleet/backups`, `/servers`, `/servers/{name}`, `/servers/{name}/capabilities`, `/servers/{name}/access`, `/servers/{name}/events`, `/events`, `/backups` (GET), the players read routes, `/users/me`, `/users/me/preferences` (GET), `/admin/installation`, the language pack routes;
  - act: `/servers/{name}:start`, `:stop`, `:restart`, the player kick and ban routes, `POST /backups`;
  - live: `/ws/servers/{name}/console`, `/ws/servers/{name}/logs`, `/ws/servers/{name}/logs/pod` (the token is sent in the `Authorization` header of the upgrade request);
  - own: `/mobile/v1/*`, `/users/me/devices` (GET), `DELETE /auth/device`.
- RBAC runs after the guard exactly as for a session, so the guard never grants anything (FR-015, SC-008).
- `POST /servers/{name}:restart` from a device honours an `Idempotency-Key` header: a repeat with the same key from the same device within 60 s returns the first response and does not restart again.

## Devices

- `GET /users/me/devices` — `[{id, name, platform, tokenPrefix, createdAt, lastUsedAt, alerts: bool, current: bool}]`. Session or device caller.
- `PATCH /users/me/devices/{id}` — `{name}`. Session callers only.
- `DELETE /users/me/devices/{id}` — revoke. Session callers only. Tells the relay to drop the stream.
- `GET /users/{id}/devices`, `DELETE /users/{id}/devices/{deviceId}` — admin, under the existing `users:read` / `users:manage` rules for `/users/{id}/…` (no new permission, FR-026).

## App capability

- `GET /mobile/v1/meta` — device callers only. `{apiLevel, minAppLevel, instanceName, languages: [...], defaultLanguage, alerts: {available: bool, iosClosedApp: bool, relayUrl}}`. `alerts.available` is true only when the relay is enabled and reachable; `iosClosedApp` only when the relay has an Apple key.

## Alerts

- `PUT /mobile/v1/alerts/prefs` — `{enabled, events[], transport, endpoint?}` for the calling device. `422` for an unknown event or transport; `409 server.devices.alerts_unavailable` when the relay is off; `409 server.devices.apns_unavailable` for `apns` without an Apple key. `GET` returns the same object without `endpoint` (only `endpointSet`).
- `POST /mobile/v1/alerts/ticket` — `{ticket, expiresAt}`: a signed stream ticket for the calling device (see `relay.md`). `409` when alerts are unavailable or off for the device.
- `GET /mobile/v1/alerts?after=<id>` — the calling device's alerts, oldest first, at most 50: `[{id, event, cluster, namespace, server, createdAt}]`. Rows for servers the user can no longer read are omitted.

## Admin

- `GET /admin/config` gains a read-only `installTimeSettings.pushRelay: {enabled, apnsKey: "set" | "not set"}` (shown in Settings; the key value never leaves the cluster, FR-040).
