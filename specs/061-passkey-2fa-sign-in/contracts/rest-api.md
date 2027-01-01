# Contract: REST API

All additions to v1. Every route is described in `api/docs/openapi.yaml`. Bodies are JSON; `POST` needs `Content-Type: application/json`. Errors are problem documents with a `messageId`, as today.

## Sign-in (no session)

Cookies are `HttpOnly`, `Secure`, path `/`. The unfinished sign-in is in `gameplane_sign_in` (`SameSite=Strict`), the app sign-in in `gameplane_app_sign_in` (`SameSite=Lax`, because the identity provider sends the person back).

### `POST /auth/login` (extended)

New optional field `"app": true`: this sign-in is for the app waiting in this browser.

| Case | Answer |
|---|---|
| No second step needed | `200 {user, csrf}`, as today |
| Second step needed | `401 server.auth.second_step_required`, `args.methods`: `app`, `passkey`, `recovery`, separated by commas; sets the cookie |
| 2FA must be set up | `401 server.auth.second_step_setup_required`; sets the cookie |
| Anything else | as today |

`args.methods` names `passkey` only if the account has one for this address.

**What "signed in" means below**: `200 {user, csrf}` with the session cookies. For the app: `200 {"appSignIn": {"username", "displayName"}}` without any session cookie.

### Second step

| Route | Body | Answer |
|---|---|---|
| `POST /auth/second-step/code` | `{"kind": "app" \| "recovery", "code"}` | Signed in, plus `recoveryCodesLeft` after a recovery code. `401 server.auth.invalid_code`; `429` with `Retry-After` |
| `POST /auth/second-step/passkey/start` | `{}` | Browser options |
| `POST /auth/second-step/passkey/finish` | the browser's answer | Signed in, or `401 server.auth.invalid_code` |

Without a live unfinished sign-in: `401 server.auth.sign_in_expired`. A changed password, suspension, deletion or password sign-in turned off gives the same.

### Set-up when 2FA is required

| Route | Body | Answer |
|---|---|---|
| `POST /auth/second-step/setup/app/start` | `{}` | `{"secret", "uri"}` |
| `POST /auth/second-step/setup/app/finish` | `{"code"}` | Signed in, plus `recoveryCodes` |
| `POST /auth/second-step/setup/passkey/start` | `{}` | Browser options; with `{"existing": true}` for a passkey the account already has |
| `POST /auth/second-step/setup/passkey/finish` | `{"name", "credential"}` | Signed in, plus `recoveryCodes` |

### Passkey alone

| Route | Body | Answer |
|---|---|---|
| `POST /auth/passkey/start` | `{}` | Browser options without any account. Always the same shape |
| `POST /auth/passkey/finish` | `{"credential", "app"?}` | Signed in; `401 server.auth.second_step_setup_required` if 2FA is required and off; every failure is `401 server.auth.invalid_credentials` |

An address that is an IP or not allowed gives `422 server.auth.passkey_address`.

### App sign-in

| Route | Body | Answer |
|---|---|---|
| `POST /auth/app/start` | `{"codeChallenge", "state"}` | `204`, sets the app cookie. The challenge must be 43 characters (S256), the state 22 to 128 |
| `GET /auth/app` | | `{"status": "sign_in"}` or `{"status": "confirm", "username", "displayName"}` |
| `POST /auth/app/approve` | `{}` | `{"code", "state"}`, once |
| `POST /auth/app/cancel` | `{}` | `{"state"}` |
| `POST /auth/app/exchange` | `{"code", "codeVerifier"}` | Same answer and cookies as `POST /auth/login`. Every failure is `401 server.auth.invalid_code`. Called by the app, no cookie needed |

`GET /auth/oidc/{provider}/start?app=1` marks an SSO sign-in as made for the app. Its callback then goes to `/app-signin` and makes no session. A refused SSO sign-in answers as today.

### `GET /auth/providers` (extended)

`"appSignIn": true`. Nothing else is added.

### Limits

`finish`, `code` and `exchange` calls use the existing limit per source address for sign-ins. `start` calls have a looser one of their own, 30 per minute, because each writes a row that lives for minutes. App and recovery codes also use the account budget of [R9](../research.md#r9-limits-on-guessing). `POST /confirm` below uses the same budget for codes, and the existing limit per username for the password.

## Own account (session needed)

Refused with `403` for MCP and SFTP callers, and for accounts without a password. Under `/users/me/sign-in-security`:

| Route | Confirmation | Purpose |
|---|---|---|
| `GET /` | no | `{"twoFactor": {"enabled", "enabledAt", "required", "authenticatorApp", "recoveryCodesLeft"}, "passkeys": [{"id", "name", "address", "createdAt", "lastUsedAt"}], "available": {"twoFactor", "passkeys", "reason"}}` |
| `POST /confirm` | | `{"password", "code"?, "kind"?, "credential"?}` gives `{"confirmation"}` |
| `POST /confirm/passkey/start` | | Browser options for the field `credential` |
| `POST /app/start`, `POST /app/finish` | yes | Add or replace the authenticator app. Turns 2FA on if it is off, and then answers with `recoveryCodes` |
| `DELETE /app` | yes | Remove the authenticator app |
| `POST /enable` | yes | Turn 2FA on with the passkeys the account has; answers with `recoveryCodes` |
| `POST /disable` | yes | Turn 2FA off |
| `POST /recovery-codes` | yes | Ten new codes |
| `POST /passkeys/start`, `POST /passkeys/finish` | yes | Add; `finish` takes `{"name", "credential"}` |
| `PATCH /passkeys/{id}` | no | Rename |
| `DELETE /passkeys/{id}` | yes | Remove |

The confirmation travels in the header `X-Gameplane-Confirmation`. Missing or used: `403 server.auth.confirmation_required`. Turning off what is required: `409 server.auth.second_step_is_required`. Removing the last second step: `409 server.auth.last_second_step`. No key ([R8](../research.md#r8-keeping-a-copy-of-the-database-useless)): `503 server.auth.second_step_unavailable`.

Answers with a secret, a code or a challenge carry `Cache-Control: no-store`.

## Administration

| Route | Change |
|---|---|
| `POST /users/{id}/reset-two-factor` | New. Same permission and target rules as the password reset. `204` |
| `POST /users/{id}/reset-password` | New optional field `"resetTwoFactor": true` |
| `GET /users`, `GET /users/{id}/profile` | New fields `twoFactor` (yes or no) and `passkeys` (a number), under the same permission as the account's other profile fields; missing for accounts without a password |
| `PUT /admin/config/auth` | New key `secondFactor`. Refused with `409 server.auth.own_second_factor_first` when it becomes stricter and the caller's account has a password but no 2FA |

## Audit

| Event | Recorded for |
|---|---|
| `auth.second_step_failed` | A wrong code or passkey after a right password |
| `auth.recovery_code_used` | With the number left |
| `auth.two_factor_enabled`, `auth.two_factor_disabled` | |
| `auth.authenticator_app_added`, `auth.authenticator_app_removed` | |
| `auth.passkey_added`, `auth.passkey_removed` | With name and address |
| `auth.passkey_counter` | A passkey whose counter went backwards |
| `auth.recovery_codes_renewed` | |
| `users.two_factor_reset` | By whom, for whom |
| `auth.app_sign_in` | Someone approved the app |

No event holds a code, a secret or a credential. A change whose event cannot be written does not happen.

## Command

`bootstrap-admin --force` also deletes 2FA, recovery codes and passkeys of the admin, and says so. It needs only the database, not the key.
