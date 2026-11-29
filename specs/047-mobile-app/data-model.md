# Data model: spec 047 Android and iOS app

## Panel database (migration `common/029_mobile_devices.sql`, portable SQL)

### `mobile_devices`

One row per signed-in phone or tablet (spec: Device sign-in).

| Column | Type | Notes |
|---|---|---|
| `id` | BIGINT PK | random, like MCP token ids |
| `user_id` | BIGINT NOT NULL | owner; rows are deleted in `db.Store.DeleteUser` |
| `name` | TEXT NOT NULL | 1 to 64 characters, set at sign-in, renameable; unique per user |
| `platform` | TEXT NOT NULL | `android` or `ios` |
| `token_digest` | TEXT NOT NULL UNIQUE | SHA-256 of the `gpdev_` token; the token itself is never stored |
| `token_prefix` | TEXT NOT NULL | first 8 characters after `gpdev_`, shown in lists |
| `session_epoch` | BIGINT NOT NULL | the account's epoch at creation; a mismatch makes the token invalid |
| `created_at` | TEXT NOT NULL | RFC 3339 UTC, bound from Go |
| `last_used_at` | TEXT | touched at most once a minute |
| `revoked_at` | TEXT | set on revoke or sign-out; revoked rows are kept 30 days then deleted |

Rules: at most 10 active rows per user (the 11th sign-in is refused with `server.devices.limit_reached`). Valid = `revoked_at IS NULL` and `session_epoch` equals `users.session_epoch`.

State: active → revoked (by the device signing out, the user, an admin, account deletion). Epoch mismatch is treated as revoked at the next request and the row is marked then.

### `mobile_alert_prefs`

One row per device (spec: Alert preference).

| Column | Type | Notes |
|---|---|---|
| `device_id` | BIGINT PK | → `mobile_devices.id`, deleted with it |
| `enabled` | BOOLEAN NOT NULL | default false |
| `events` | TEXT NOT NULL | JSON list from `server.failed`, `server.recovered`, `backup.failed` |
| `transport` | TEXT NOT NULL | `stream`, `unifiedpush` or `apns` |
| `endpoint` | TEXT | UnifiedPush endpoint URL or Apple device token; encrypted with the panel key; empty for `stream` |
| `updated_at` | TEXT NOT NULL | |

Rules: `apns` is accepted only when the relay reports an Apple key; a UnifiedPush URL must be `https` and pass `netguard.IsPublic` when the relay dials it. Revoking or signing out a device deletes its row (FR-035).

### `mobile_alerts`

The alert inbox a device fetches after a wake (spec: Alert).

| Column | Type | Notes |
|---|---|---|
| `id` | BIGINT PK | opaque; the only thing a wake carries |
| `device_id` | BIGINT NOT NULL | recipient, chosen at event time |
| `event` | TEXT NOT NULL | `server.failed`, `server.recovered`, `backup.failed` |
| `cluster`, `namespace`, `server` | TEXT NOT NULL | target server |
| `server_uid` | TEXT NOT NULL | so a deleted and recreated server is not confused |
| `created_at` | TEXT NOT NULL | |

Rules: a row is written only for devices whose user may read that server at event time and has that event on (FR-021). Reading re-checks access; rows the user may no longer read are not returned. Rows older than 7 days are deleted by the existing session GC loop.

### `mobile_signin_codes`

Single-use codes of the single sign-on path (research R5).

| Column | Type | Notes |
|---|---|---|
| `code_digest` | TEXT PK | SHA-256 of the code |
| `user_id` | BIGINT NOT NULL | |
| `challenge` | TEXT NOT NULL | PKCE S256 challenge |
| `device_name`, `platform` | TEXT NOT NULL | |
| `expires_at` | TEXT NOT NULL | 60 seconds after creation |

Rules: deleted on first exchange attempt, right or wrong; expired rows are deleted by the GC loop.

### `audit_events`

No schema change. Requests authenticated by a device token are written with `source = 'app'` (column from migration `common/024`). Device sign-in, sign-out, rename and revoke are audited with the device name in `reason`.

## Relay (in memory only)

- **Stream**: device id → one open connection. Created with a valid ticket, dropped on close, on ticket expiry without renewal, or on a drop order from the API.
- **Ticket**: `{deviceId, expiresAt}` signed by the API (HMAC-SHA-256 with the shared key), valid 10 minutes, renewed over the open stream.

## On the device (app-private storage)

- **Panel connection**: address, account name, instance name, device id, the `gpdev_` token (platform secure store only), last known server list with its fetch time, the chosen language and accent colours.
- **Widget**: widget id, panel, target (`server` with cluster/namespace/name/uid, or `my-servers`), last snapshot (state, players, fetch time) written by the shared code and read by the native widget views.
- Removing a panel deletes its connection, token, cached data, widgets' snapshots and alert registration (FR-010).
