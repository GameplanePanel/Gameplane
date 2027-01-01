# Data model: Passkeys and two-factor sign-in

**Plan**: [plan.md](plan.md) | **Research**: [research.md](research.md)

One migration in `api/internal/db/migrations/common/`, with the next free number when it is written (043 is the last on `master`; open pull requests may take the next ones). The SQL runs unchanged on SQLite and PostgreSQL. Times are UTC text bound from Go, as in the other tables. SQLite does not enforce foreign keys, so rows are deleted in Go with the account.

## Tables

### `user_two_factor`: one row per account that ever used this page

| Column | Meaning |
|---|---|
| `user_id` | Primary key |
| `webauthn_id` | 32 random bytes that name the account to a device. Never the username or number. Kept after a reset, so that a new passkey replaces the old one on the device |
| `enabled_at` | When 2FA was turned on; empty means off |
| `totp_secret` | Encrypted authenticator secret; empty without an authenticator app |
| `totp_key_id` | Which key encrypted it |
| `totp_added_at` | |
| `totp_last_step` | Number of the last 30-second step accepted; only later ones work |

### `user_passkeys`

| Column | Meaning |
|---|---|
| `id` | Random text, used in addresses |
| `user_id` | Indexed |
| `credential_id` | Unique over all accounts |
| `name` | 1 to 64 characters, chosen by the owner |
| `address` | Host it works on, such as `panel.example.com` |
| `credential` | Public key, counter and flags as JSON. Nothing secret |
| `created_at`, `last_used_at` | |

At most 20 per account.

### `user_recovery_codes`

| Column | Meaning |
|---|---|
| `user_id`, `digest` | Primary key together. The digest is an HMAC; see [R8](research.md#r8-keeping-a-copy-of-the-database-useless) |
| `key_id` | Which key signed it |
| `used_at` | Empty until used |

### `sign_in_flows`: everything unfinished

| Column | Meaning |
|---|---|
| `id_digest` | Primary key; SHA-256 of the random value the client holds |
| `kind` | See below |
| `user_id`, `session_epoch` | Empty until someone proved who they are |
| `method` | How they did: `local`, or the name of the SSO provider |
| `session_digest` | For a confirmation or a change: the session it belongs to |
| `app_flow` | For a sign-in made for the app: the digest of its app flow |
| `data` | Challenge, app state, or an encrypted secret not confirmed yet |
| `created_at`, `expires_at` | |

| Kind | Lives | Used for |
|---|---|---|
| `second_step` | 10 minutes | Password was right, second step missing |
| `set_up` | 10 minutes | 2FA is required and not set up |
| `passkey` | 5 minutes | Challenge of a passkey sign-in or of adding a passkey |
| `confirmation` | 10 minutes | One change of the protection |
| `app` | 10 minutes | The app waits; after sign-in, the person must confirm |
| `app_code` | 60 seconds | One-time code for the app |

A flow is used by deleting its row in the same transaction as its effect. Only one of two simultaneous requests can delete it. The existing hourly clean-up of sessions also removes expired flows.

### `second_step_budgets`

| Column | Meaning |
|---|---|
| `user_id`, `kind` | Primary key; kind is `app` or `recovery` |
| `next_us` | Same arithmetic as `api_rate_buckets`: 10 at once, one more every 30 minutes |

### Settings row `auth`

New optional key `secondFactor`: `nobody` (also when missing), `admins` or `everyone`.

## States of an account

```mermaid
stateDiagram-v2
    state "2FA off" as Off
    state "2FA on" as On
    [*] --> Off
    Off --> On: authenticator code typed, or existing passkey used
    On --> Off: owner turns it off (refused while required)
    On --> Off: admin reset or recovery command
```

| Change | Authenticator | Recovery codes | Passkeys | Other browser sessions |
|---|---|---|---|---|
| Turn on | as chosen | ten new | kept | end |
| Turn off | deleted | deleted | kept, still sign in alone | end |
| Add or remove a passkey | | | changed | stay |
| New recovery codes | | all replaced | | stay |
| Admin resets the password | kept | kept | kept | all end, as today |
| Admin resets 2FA | deleted | deleted | deleted | all end |
| Recovery command `--force` | deleted | deleted | deleted | all end, as today |
| Account deleted | deleted | deleted | deleted | all end |

## Rules

- 2FA on needs an authenticator app or a passkey (FR-013). Removing the last one is refused.
- Ending other browser sessions deletes their rows and keeps the current one. It does not raise `session_epoch`, because that would also end MCP tokens (FR-029).
- Every change also deletes the account's flows, so that an unfinished sign-in or app code from before cannot be finished.
- "Admins" are accounts whose panel role is `admin` at the moment of sign-in.
- The account must still have a password: a passkey of an account without one is refused.
- A passkey whose counter goes backwards still signs in, and the audit log records it. Synced passkeys do not count at all.

## Code that lists tables by name

These must learn the new ones: account deletion (`api/internal/db/users.go`), the access reset (`api/internal/reset/credentials.go`, `api/internal/db/reset_gate.go`, `api/cmd/access_reset_database.go`) and the PostgreSQL recovery script (`deploy/kind/recover-postgres-wal.sh`, which must drop unfinished flows). The access reset keeps 2FA and passkeys, as it keeps passwords.

## Going back to an older version

An older API refuses to start on a newer database. If someone forces it with `--allow-newer-schema`, it ignores 2FA and the password alone signs in. The upgrade notes say so.
