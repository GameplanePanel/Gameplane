-- Spec 047: Android and iOS app. One row per signed-in phone or tablet, plus the
-- rows the app's alerts and single sign-on exchange need.
--   mobile_devices       one signed-in device; token_digest is the SHA-256 hex of the
--                        gpdev_ bearer token, and the token itself is never stored.
--                        token_prefix is the first 8 characters after gpdev_, shown in
--                        lists; session_epoch is copied from users.session_epoch at
--                        creation, so a password reset (which bumps the epoch)
--                        invalidates the token; revoked_at is RFC 3339 UTC or NULL
--   mobile_alert_prefs   one row per device that configured alerts, deleted with it.
--                        enabled is 0 or 1, events is a JSON list, and endpoint is
--                        encrypted by the API before it is stored
--   mobile_alerts        the alert inbox a device fetches after a wake (opaque id)
--   mobile_signin_codes  single-use codes of the single sign-on path; code_digest is
--                        the SHA-256 hex of the code; expires_at is 60 seconds after creation
-- Ids are generated in Go (random positive 53-bit integers, exact as a JSON number)
-- and timestamps are bound from Go as RFC 3339 UTC, so the same statements run on
-- SQLite and PostgreSQL.
-- No foreign keys (SQLite does not enforce them): DeleteUserTx deletes a user's rows
-- in Go (migrations README rule 3).
-- Portable SQL: runs unchanged on SQLite and PostgreSQL.
CREATE TABLE mobile_devices (
    id BIGINT PRIMARY KEY,
    user_id BIGINT NOT NULL,
    name TEXT NOT NULL,
    platform TEXT NOT NULL,
    token_digest TEXT NOT NULL UNIQUE,
    token_prefix TEXT NOT NULL,
    session_epoch BIGINT NOT NULL,
    created_at TEXT NOT NULL,
    last_used_at TEXT,
    revoked_at TEXT
);
CREATE INDEX mobile_devices_user_id ON mobile_devices(user_id);
CREATE TABLE mobile_alert_prefs (
    device_id BIGINT PRIMARY KEY,
    enabled INTEGER NOT NULL DEFAULT 0,
    events TEXT NOT NULL,
    transport TEXT NOT NULL,
    endpoint TEXT,
    updated_at TEXT NOT NULL
);
CREATE TABLE mobile_alerts (
    id BIGINT PRIMARY KEY,
    device_id BIGINT NOT NULL,
    event TEXT NOT NULL,
    cluster TEXT NOT NULL,
    namespace TEXT NOT NULL,
    server TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX mobile_alerts_device_id ON mobile_alerts(device_id, id);
CREATE TABLE mobile_signin_codes (
    code_digest TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL,
    challenge TEXT NOT NULL,
    device_name TEXT NOT NULL,
    platform TEXT NOT NULL,
    expires_at TEXT NOT NULL
);
