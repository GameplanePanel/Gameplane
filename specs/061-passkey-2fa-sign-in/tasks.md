# Tasks: Passkeys and two-factor sign-in

**Input**: `specs/061-passkey-2fa-sign-in/` ([spec.md](spec.md), [plan.md](plan.md), [research.md](research.md), [data-model.md](data-model.md), [contracts/](contracts/), [quickstart.md](quickstart.md), [OPEN-DECISIONS.md](OPEN-DECISIONS.md))

**Tests**: required with every change (constitution I, coverage floors). They run in CI only; locally only compile checks. New tests are part of the tasks below. A change to an **existing** test is shown to the maintainer first (file, before, after, why) and waits for the answer.

**Gates**:

- **No task starts before spec 057 and the settings split (#1544) are on `master`**, except the drawings. T001 then checks the plan against that code.
- **No React and no Dart before the maintainer approves the drawings** (T014, T065).
- **2FA never merges without the ways back in**: User Stories 1 and 3 ship together.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run at the same time as its neighbours (other files, no open dependency)
- **[Story]**: US1 second step, US2 passkeys, US3 lost device, US4 required 2FA, US5 mobile app
- Paths are those of `master` on 2026-12-31 plus the settings split; T001 corrects them.

Tasks are grouped by story. The pull requests cut across the stories, so build in the order of [Pull requests](#pull-requests).

---

## Phase 1: Setup

- [ ] T001 After spec 057 and #1544 merge, check every path, function and fact named in `specs/061-passkey-2fa-sign-in/plan.md`, `research.md`, `data-model.md` and `contracts/` against fresh `origin/master`, and correct them. At least: `sessions.createAtEpoch` and its callers; the sign-in method that #1487 adds to `sessions`; `kube.Client.SecretStore`; `UserSettingsNav.tsx`; the next free migration number; the newest versions of the new libraries
- [ ] T002 Write the implementation brief (AGENTS.md rule 18) to `/mnt/project-files/notes/061/brief.md`: exact files, functions and before/after shapes per pull request; list every existing test that must change and ask for sign-off on one card
- [ ] T003 [P] Add `github.com/go-webauthn/webauthn` and `github.com/pquerna/otp` to `api/go.mod`, and `github.com/descope/virtualwebauthn` to `api/go.mod` and `test/e2e/go.mod` for tests only; each in the pull request that first uses it
- [ ] T004 [P] Add `@simplewebauthn/browser` and `uqr` to `web/package.json` with exact versions, in the first dashboard pull request

---

## Phase 2: Foundational (blocks every story)

**Purpose**: storage, the key outside the database, unfinished sign-ins, and the one check every session passes.

- [ ] T005 Write `api/internal/db/migrations/common/NNN_two_factor.sql` with the five tables of `data-model.md`, following `api/internal/db/migrations/README.md`; tests in new `api/internal/db/migrations_two_factor_test.go` and `migrations_two_factor_postgres_test.go`
- [ ] T006 Teach the code that lists tables by name the new ones: `DeleteUserTx` in `api/internal/db/users.go`, `api/internal/reset/credentials.go`, `api/internal/db/reset_gate.go`, `api/cmd/access_reset_database.go`, and `deploy/kind/recover-postgres-wal.sh`, which drops unfinished sign-ins; the access reset keeps 2FA and passkeys. Tests in new files beside each
- [ ] T007 Implement the shared key in new `api/internal/auth/secondfactor/key.go` (R8): read or create the Secret `gameplane-sign-in-key` through `kube.Client.SecretStore`, a lost create race reads the winner's key, HKDF for the two derived keys, a key id per row, a missing key never replaced while rows name it; no permission to create gives "not available" with the Secret's name in the log. Tests in `key_test.go`, among them two API copies starting at once and the standalone store
- [ ] T008 Implement unfinished sign-ins in new `api/internal/auth/sign_in_flows.go`: create, read, and use-by-delete for the six kinds, digests only, expiry per kind, all flows of an account deleted on request; remove expired rows in `gcOnce` of `api/internal/auth/sessions.go`. Tests in `sign_in_flows_test.go` on both databases, among them two simultaneous uses of one flow
- [ ] T009 In `api/internal/auth/sessions.go` make every password and passkey session pass a check in its own transaction (R2): refused when the account has 2FA or needs it, unless the caller passed the second step; SSO passes a method that needs none (FR-026). Tests in new `api/internal/auth/sessions_second_step_test.go`: 2FA turned on between the password check and the session gives no session, and an account without 2FA signs in as before
- [ ] T010 Implement the attempt budget in new `api/internal/auth/secondfactor/budget.go` (R9): 10 at once, one more every 30 minutes, separate for app and recovery codes, charged before the check and given back on success, on both databases. Tests in `budget_test.go`, among them a simulated month that stays under 1,500 guesses (SC-007) and an owner's right codes that do not refill it
- [ ] T011 [P] Add the message ids of `contracts/rest-api.md` to `api/internal/messages/entries_server.go` and `i18n/locales/{en,fr}`, and the audit events to `api/internal/audit/`; an event that cannot be written stops its change

**Checkpoint**: nothing visible changed, and no session can skip the check.

### Design (one pass for all stories)

- [ ] T012 Draw every state of `contracts/screens.md` in `design.fig` in light, dark and phone width: sign-in page, second step, required set-up, **Sign-in and security** with its windows, Users page, **Require two-factor sign-in**, app sign-in page. Reuse the "Gameplane/User Settings Nav" and "Gameplane/Panel Settings Nav" components
- [ ] T013 Export with `hack/design/fig-export.ts` to `assets/design-export/`, and make pictures of each screen
- [ ] T014 Show the pictures from `assets/design-export/screenshots/` to the maintainer, the proposed names and addresses included, and apply the answer. **Blocks every React task**

---

## Phase 3: User Story 1 - Protect my account with a second step (P1) 🎯 MVP

**Goal**: with 2FA on, the password alone opens nothing.

**Independent test**: quickstart 1.

### API

- [ ] T015 [US1] Implement authenticator codes in new `api/internal/auth/secondfactor/totp.go` (R6): new secret, `otpauth://` address with the panel's name and the username, encryption bound to the account, check of three steps, and a conditional update that accepts each step once. Tests in `totp_test.go` with the RFC 6238 values, both neighbouring steps, a repeated code and two at once
- [ ] T016 [US1] Implement recovery codes in new `api/internal/auth/secondfactor/recovery.go` (R10): ten codes, signed digests, case, spaces and dash ignored, each used once, all replaced together. Tests in `recovery_test.go`
- [ ] T017 [US1] Implement the rules of the state table in `data-model.md` in new `api/internal/auth/secondfactor/account.go`: turn on, turn off, replace and remove the authenticator, last second step kept, other browser sessions ended without raising `session_epoch`, flows of the account deleted. Tests in `account_test.go`, among them MCP tokens and SFTP keys that still work afterwards (FR-029)
- [ ] T018 [US1] In `HandleLogin` (`api/internal/auth/local.go`) answer `401 server.auth.second_step_required` with the cookie `gameplane_sign_in` instead of a session when 2FA is on (R1); everything else stays as it is. Tests in new `api/internal/auth/local_second_step_test.go`: no session cookie, no hint before a right password, body and status unchanged for accounts without 2FA
- [ ] T019 [US1] Add `POST /auth/second-step/code` in new `api/internal/auth/second_step.go` and mount it in `api/cmd/main.go` with `LoginLimiter`: app and recovery codes, budget, `Retry-After`, a changed password, suspension, deletion or closed password sign-in ends it. Tests in `second_step_test.go`
- [ ] T020 [US1] Add confirmations (R11) in new `api/internal/handlers/sign_in_security.go`: `POST /users/me/sign-in-security/confirm`, tied to session and account, one change, 10 minutes; browser sessions only, as `credential_session.go` does. Tests in new `sign_in_security_confirm_test.go`: used twice, other session, MCP and SFTP callers, SSO-only account
- [ ] T021 [US1] Add `GET /users/me/sign-in-security` and its `app/start`, `app/finish`, `app` (delete), `disable` and `recovery-codes` routes in `api/internal/handlers/sign_in_security.go`, with audit events and `Cache-Control: no-store` where the contract asks. Tests in new `sign_in_security_test.go`
- [ ] T022 [US1] Describe the routes of T018 to T021 in `api/docs/openapi.yaml`, add new `Mount*` calls to `api/cmd/openapi_routes_test.go`, and update `api/specs.md`

### Dashboard

- [ ] T023 [US1] Add the calls and types to `web/src/lib/endpoints.ts` and `web/src/types.ts`, and sample answers to `web/src/demo/handlers.ts`
- [ ] T024 [US1] Build the second step in new `web/src/components/security/SecondStep.tsx` and use it in `web/src/routes/Login.tsx`: one field that sends at six digits, recovery code, too many attempts, expired, back. Tests in new `web/src/components/security/SecondStep.test.tsx` and `web/src/routes/Login_second_step.test.tsx`
- [ ] T025 [P] [US1] Build `web/src/components/security/ConfirmIdentity.tsx` (password and code) and `RecoveryCodes.tsx` (copy, download, "I saved these codes"), each with tests beside it
- [ ] T026 [US1] Build the steps to turn on 2FA in new `web/src/components/security/TurnOnTwoFactor.tsx`: QR code drawn with `uqr` as black on white in every theme (R7), the secret as text, code, recovery codes. Tests beside it
- [ ] T027 [US1] Build the page **Sign-in and security** in new `web/src/routes/SignInSecurity.tsx`, first entry of `web/src/components/ui/UserSettingsNav.tsx`, route in `web/src/router/tree.tsx`; not shown for accounts without a password; notes on what 2FA does not cover. Tests in `SignInSecurity.test.tsx`
- [ ] T028 [US1] Add the texts with `npm run i18n:extract` and their French ones in `i18n/locales/fr`

### End to end

- [ ] T029 [US1] Create the e2e bucket `sign-in` in `test/e2e/buckets.sh`, `test/e2e/suite-components.json` and the bucket lists of `.github/workflows/ci.yaml`, with new `test/e2e/sign_in_e2e_test.go`: turn on 2FA, old-client login gets `401` and no session, code signs in, the same code fails, the other browser is signed out
- [ ] T030 [P] [US1] Playwright spec `web/e2e/specs/features/two-factor.spec.ts`: turn on, sign out, sign in, by keyboard and at phone width

**Checkpoint**: works, but does not merge without User Story 3.

---

## Phase 4: User Story 3 - Get back in after losing a device (P1)

**Goal**: recovery codes, an admin and the cluster command each lead back in.

**Independent test**: quickstart 3. Comes before User Story 2 because it ships with User Story 1.

- [ ] T031 [US3] Add `POST /users/{id}/reset-two-factor` and the field `resetTwoFactor` of `reset-password` in `api/internal/handlers/users.go`, with the same permission, target rules and transaction as the password reset (FR-018, FR-019); removes 2FA, recovery codes and passkeys and ends all sessions. Tests in new `api/internal/handlers/users_two_factor_test.go`: refused for a target the actor may not touch, a password reset alone keeps 2FA
- [ ] T032 [US3] Add `twoFactor` and `passkeys` to the user list and profile in `api/internal/handlers/users.go`, only with the profile permission and only for password accounts (FR-020); no query per user. Tests in `users_two_factor_test.go`
- [ ] T033 [US3] Make `writeAdmin` in `api/cmd/bootstrap.go` delete 2FA, recovery codes and passkeys with `--force` and print it (FR-021), without needing the key. Tests in new `api/cmd/bootstrap_two_factor_test.go`
- [ ] T034 [US3] Describe the changes in `api/docs/openapi.yaml` and `api/specs.md`
- [ ] T035 [US3] In `web/src/routes/Users.tsx` show 2FA and passkeys, **Reset 2FA**, and the note and box in the password reset window. Tests in new `web/src/routes/Users_two_factor.test.tsx`
- [ ] T036 [US3] Show "3 of 10 left" after a sign-in with a recovery code and on `web/src/routes/SignInSecurity.tsx`, with **New codes**. Tests in `SignInSecurity.test.tsx`
- [ ] T037 [US3] Extend `test/e2e/sign_in_e2e_test.go`: a recovery code works once; admin reset; `bootstrap-admin --force` in the API pod lets the admin in with the new password alone

**Checkpoint**: 2FA can ship.

---

## Phase 5: User Story 2 - Sign in with a passkey (P1)

**Goal**: a passkey signs in alone, and counts as the second step.

**Independent test**: quickstart 2.

### API

- [ ] T038 [US2] Implement the address rule in new `api/internal/auth/passkey/address.go` (R4): `Origin` present, `https` or `localhost`, host equals `Host` or the host of `externalURL`, never an IP address. Tests in `address_test.go`: ports, IPv6, upper case, trailing dot, foreign origin
- [ ] T039 [US2] Wrap the library in new `api/internal/auth/passkey/passkey.go` (R3): options and checks for adding and signing in, user verification and discoverable keys required, no attestation, random account id, backwards counter reported. Tests in `passkey_test.go` with the software passkey: missing user verification, other address, repeated challenge, forged signature
- [ ] T040 [US2] Store passkeys in new `api/internal/auth/passkey/store.go`: at most 20, unique credential, name rules, last use. Tests on both databases in `store_test.go`
- [ ] T041 [US2] Add `POST /auth/passkey/start` and `/finish` in new `api/internal/auth/passkey_sign_in.go`: every failure is `invalid_credentials` with the same shape (FR-007, FR-032), refused when password sign-in is off, the account is suspended or has no password; own limit of 30 `start` calls per minute. Tests in `passkey_sign_in_test.go`
- [ ] T042 [US2] Add the passkey as second step (`POST /auth/second-step/passkey/start` and `/finish`) in `api/internal/auth/second_step.go`, and as confirmation in `api/internal/handlers/sign_in_security.go`; `args.methods` names it only for the address in use
- [ ] T043 [US2] Add the passkey routes and `enable` under `/users/me/sign-in-security` in `api/internal/handlers/sign_in_security.go`: add, rename, remove, turn on 2FA with passkeys only, last second step kept. Tests in new `sign_in_security_passkeys_test.go`
- [ ] T044 [US2] Describe the routes in `api/docs/openapi.yaml`, `api/cmd/openapi_routes_test.go` and `api/specs.md`

### Dashboard

- [ ] T045 [US2] Wrap `@simplewebauthn/browser` in new `web/src/lib/passkeys.ts`: can this browser and address use passkeys, and why not (FR-011); a cancelled window is no error. Tests in `passkeys.test.ts`
- [ ] T046 [US2] Add **Sign in with a passkey** to `web/src/routes/Login.tsx` (R17) and the passkey to `SecondStep.tsx` and `ConfirmIdentity.tsx`. Tests in new `web/src/routes/Login_passkey.test.tsx`
- [ ] T047 [US2] Add the passkey list, **Add a passkey**, rename, remove, the reasons, and "Your password still works alone" (FR-010) to `web/src/routes/SignInSecurity.tsx` through new `web/src/components/security/Passkeys.tsx`; add the passkey choice to `TurnOnTwoFactor.tsx`. Tests beside them
- [ ] T048 [P] [US2] Playwright spec `web/e2e/specs/live/passkeys.spec.ts` with Chromium's virtual authenticator against a real API: add, sign in alone, use as second step, remove
- [ ] T049 [US2] Extend `test/e2e/sign_in_e2e_test.go` with the software passkey: alone with 2FA on, as second step, removed passkey refused, same answer for an unknown one

**Checkpoint**: both halves of the request work.

---

## Phase 6: User Story 4 - Require 2FA on the panel (P2)

**Goal**: nobody, admins or everyone, with a set-up nobody can walk around.

**Independent test**: quickstart 4. Needs User Stories 1 and 3.

- [ ] T050 [US4] Add `secondFactor` to `api/internal/signin/config.go` (R13): missing is `nobody`, an unknown value counts as `everyone` at sign-in. Check it when saving in `api/internal/handlers/config.go`, with `own_second_factor_first` for a caller who has a password and no 2FA (FR-025). Tests in new `config_second_factor_test.go` in both packages
- [ ] T051 [US4] Answer `second_step_setup_required` after a password and after a passkey alone (R12) in `api/internal/auth/local.go` and `passkey_sign_in.go`; the role counts at the moment of sign-in; SSO is never asked. Tests in new `api/internal/auth/required_second_step_test.go`
- [ ] T052 [US4] Add the `/auth/second-step/setup/*` routes in `api/internal/auth/second_step.go`, calling the same functions as the own-account routes; the session and recovery codes come only once 2FA is on. Refuse `disable` while required (FR-024). Tests in `required_second_step_test.go`
- [ ] T053 [US4] Describe the routes and the setting in `api/docs/openapi.yaml`, `api/cmd/openapi_routes_test.go` and `api/specs.md`
- [ ] T054 [US4] Show the required set-up in `web/src/routes/Login.tsx` with the parts of `TurnOnTwoFactor.tsx` and **Sign out**. Tests in new `web/src/routes/Login_required.test.tsx`
- [ ] T055 [US4] Add **Require two-factor sign-in** to Authentication in `web/src/routes/AdminSettings.tsx`, locked with a link while the admin has no 2FA, and lock **Turn off** in `SignInSecurity.tsx` with the reason. Tests in new `web/src/routes/AdminSettings_second_factor.test.tsx`
- [ ] T056 [US4] Extend `test/e2e/sign_in_e2e_test.go`: required for admins stops an admin and not a viewer, an invited person sets a password and then 2FA, SSO through `test/e2e/internal/fakeoidc` is not asked

---

## Phase 7: User Story 5 - Sign in to the mobile app with any method (P2)

**Goal**: the app signs in through the panel's own page.

**Independent test**: quickstart 6. Needs User Stories 1 to 4 for all methods; the flow itself needs only Phase 2.

### API

- [ ] T057 [US5] Take over the exchange of `feat/047-device-signin` (commit `7b4230cbc`) in new `api/internal/auth/app_sign_in.go` (R14): `start`, `GET /auth/app`, `approve`, `cancel` and `exchange`, PKCE S256 only, 60 seconds, deleted before the check, fixed return address, account and method checked again, today's 12-hour session. Tests in `app_sign_in_test.go`: other verifier, second use, expired, suspended in between, code without approval
- [ ] T058 [US5] Carry `app` through `POST /auth/login`, the second step, the set-up and the passkey, so that they answer without a session cookie (FR-038). Tests in `app_sign_in_test.go`: a normal sign-in in another tab stays normal
- [ ] T059 [US5] Carry `?app=1` through `HandleStartAt` and `HandleCallbackAt` in `api/internal/auth/oidc.go`, the legacy routes included; the callback goes to `/app-signin` and makes no session. Tests in new `api/internal/auth/oidc_app_sign_in_test.go`
- [ ] T060 [US5] Add `appSignIn` to `api/internal/handlers/auth_providers.go` (R16) and describe everything in `api/docs/openapi.yaml`, `api/cmd/openapi_routes_test.go` and `api/specs.md`

### Dashboard

- [ ] T061 [US5] Build new `web/src/routes/AppSignIn.tsx` with the parts of the sign-in page: values removed from the address bar, confirmation with the account's name also when already signed in (FR-037), **Use another account**, **Cancel**, "Back to the app"; route in `web/src/router/tree.tsx`; check that `web/nginx.conf.template` serves it. Tests in `AppSignIn.test.tsx`
- [ ] T062 [US5] Extend `test/e2e/sign_in_e2e_test.go`: password and code, passkey and SSO each end in an exchanged session; the browser has none; the code fails with another verifier and a second time

### Repository `mobile` (its own pull request)

- [ ] T063 [US5] Draw the sign-in screen for both kinds of panel in `mobile.fig` and export it to `mobile-export/`
- [ ] T064 [US5] Check in a test build that `flutter_web_auth_2` brings no web view into the Android and iOS apps (R15); if it does, stop and ask
- [ ] T065 [US5] Show the pictures from `mobile-export/` to the maintainer. **Blocks the Dart screens**
- [ ] T066 [US5] Read `appSignIn` in `lib/core/api/client_probe.dart`, and add the exchange and new `lib/features/signin/browser_sign_in.dart`: verifier and state in memory only, returns with another state ignored, code sent only to the panel that was opened. Tests in `test/features/signin/`
- [ ] T067 [US5] Use it in `lib/features/signin/sign_in_screen.dart` and `sign_in_controller.dart`; the password form stays for older panels; texts in `l10n/en/app.json`. Declare the return address `io.gameplane.gameplane` in `android/app/src/main/AndroidManifest.xml`. Tests in `test/features/signin/`
- [ ] T068 [US5] Update `specs.md` there, and the line that says the app offers no SSO

---

## Phase 8: Polish

- [ ] T069 [P] Update `docs/security.md`: 2FA, passkeys, the address rule, what they do not cover, the limits, the ways back in, and forced older versions
- [ ] T070 [P] Document the Secret `gameplane-sign-in-key` and its backup in `docs/disaster-recovery.md`, `docs/panel-recovery.md`, `docs/key-rotation.md` and `docs/standalone-panel.md`, and creating it by hand in `docs/native-rbac.md` and `docs/argocd.md`
- [ ] T071 [P] State what 2FA does not cover in `docs/sftp.md` and `docs/mcp-tokens.md`, and that SSO accounts are not asked in `docs/oidc.md`
- [ ] T072 [P] Replace "No built-in 2FA" in `README.md` and `docs/comparison-sources.md` (cell and proof), and update `docs/roadmap.md` and `FEATURES.md`
- [ ] T073 [P] Update `web/specs.md`, `test/e2e/specs.md` and `docs/agent-architecture.md`
- [ ] T074 Add the entries to `changelog/unreleased/`: 2FA and passkeys, the requirement, app sign-in; say that the app must be updated before 2FA is turned on, and that the new Secret belongs in the backup
- [ ] T075 In the `website` repository update `src/content/docs/comparison.mdx`, `src/content/docs/features.mdx` and `src/pages/compare.astro`, design first where the page changes; merge with the 0.7.2 release
- [ ] T076 Check every requirement FR-001 to FR-040 and SC-001 to SC-007 against the code and tests; list the proof for each in `specs/061-passkey-2fa-sign-in/checklists/requirements.md`
- [ ] T077 Walk `specs/061-passkey-2fa-sign-in/quickstart.md` on the disposable test cluster with a real phone, a real authenticator app and a real passkey, on PostgreSQL with two API copies and on the standalone panel
- [ ] T078 After everything is merged, archive with `git mv specs/061-passkey-2fa-sign-in specs/done_061-passkey-2fa-sign-in` and update all references in the same commit

---

## Dependencies

```mermaid
flowchart LR
    S["Setup"] --> F["Foundational"]
    F --> U1["US1 second step"]
    U1 --> U3["US3 lost device"]
    U1 --> U2["US2 passkeys"]
    U3 --> U4["US4 required"]
    U2 --> U4
    U4 --> U5["US5 mobile app"]
    D["Design approved"] --> R["All React tasks"]
    U5 --> P["Polish"]
```

- US2 needs only the confirmations and the second step of US1 (T019, T020). US4 needs US2 for its passkey half. US5's API part (T057) needs only Phase 2.
- `api/docs/openapi.yaml`, `api/specs.md`, `Login.tsx`, `SignInSecurity.tsx` and `sign_in_e2e_test.go` are touched by several stories: one task at a time.
- T012 to T014 and T063 to T065 can start before the gate, but `design.fig` changes merge one at a time.

## Requirements and their tasks

| Requirements | Tasks |
|---|---|
| FR-001 to FR-003, second step | T009, T015, T017, T018, T021, T026 |
| FR-004, FR-005, one use and limits | T008, T010, T015, T019 |
| FR-006 to FR-009, passkeys | T038 to T043, T046, T047 |
| FR-010, FR-011, passkey notes | T045, T047 |
| FR-012 to FR-015, changing the protection | T011, T017, T020, T021, T025, T043 |
| FR-016, FR-017, recovery codes | T016, T021, T025, T036 |
| FR-018 to FR-021, admin and command | T031 to T033, T035, T037 |
| FR-022 to FR-026, required 2FA | T009, T050 to T056 |
| FR-027 to FR-029, unchanged clients | T009, T017, T018, T029 |
| FR-030, FR-036 to FR-040, mobile app | T057 to T062, T066, T067 |
| FR-031, copy of the database | T007, T015, T016 |
| FR-032, nothing revealed | T018, T041 |
| FR-033, databases, copies, standalone | T005, T007, T008, T010, T077 |
| FR-034, design and access | T012 to T014, T026, T028, T030 |
| FR-035, documentation | T069 to T075 |
| SC-001 to SC-007 | T010, T029, T076, T077 |

## Work that can run at the same time

| When | Tasks |
|---|---|
| Phase 2 | T005 first; then T007, T008 and T011; the drawings T012 beside all of it |
| US1 | T015 and T016; later T025 beside T024; T030 beside T029 |
| US2 | T038 and T040; T045 beside the API tasks once the drawings are approved |
| US5 | T057 beside T063 and T064 |
| Polish | T069 to T073 |

## Pull requests

One GitHub stack in Gameplane, mergeable only as a whole, pushed once per pull request.

| PR | Tasks |
|---|---|
| 1: second step and ways back in (API) | T003 (otp), T005 to T011, T015 to T022, T029, T031 to T034, T037 |
| 2: passkeys (API) | T003 (webauthn), T038 to T044, T049 |
| 3: required 2FA (API) | T050 to T053, T056 |
| 4: app sign-in (API) | T057 to T060, T062 |
| 5: drawings | T012 to T014 |
| 6: dashboard, own account | T004, T023 to T028, T030, T036, T045 to T048 |
| 7: dashboard, admins and app page, documentation | T035, T054, T055, T061, T069 to T074, T076 |
| `mobile` | T063 to T068 |
| `website` | T075 |

T001 and T002 come before PR 1. T077 and T078 come after the merge.

## Implementation strategy

1. **Smallest useful step**: User Stories 1 and 3 together. An account is protected, and nobody is locked out.
2. **The full request**: add User Story 2.
3. **0.7.2**: add User Stories 4 and 5. The app update is released before or with it.
