# Implementation Plan: Passkeys and two-factor sign-in

**Branch**: `spec/061-passkey-2fa-sign-in` | **Date**: 2026-12-31 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/061-passkey-2fa-sign-in/spec.md` (OD-1 to OD-4 settled). Building starts after spec 057 and the settings split are on `master`.

## Summary

A password sign-in for an account with 2FA no longer creates a session. It creates an unfinished sign-in that only accepts a second step: an app code, a passkey or a recovery code. A passkey can also sign in alone. When the panel requires 2FA and someone has none, the unfinished sign-in only opens the set-up. The mobile app opens the same sign-in page in the phone's browser and gets its session through a one-time code. As there is no half-valid session anywhere, everything else in the panel stays as it is.

```mermaid
flowchart TD
    P["Password is right"] --> Q{"2FA on?"}
    Q -->|yes| S["Unfinished sign-in: second step"]
    Q -->|no| R{"2FA required?"}
    K["Passkey is right"] --> R
    K -->|2FA on| D
    R -->|yes| T["Unfinished sign-in: set up 2FA"]
    R -->|no| D{"For the app?"}
    S --> D
    T --> D
    O["SSO"] --> D
    D -->|no| E["Session, as today"]
    D -->|yes| C["Person confirms, one-time code"]
    C --> E
```

## Technical Context

**Language/Version**: Go 1.27 (API); TypeScript strict + React 19 (dashboard); Dart 3.14 / Flutter 3.50 (app).

**Primary Dependencies**: new: `go-webauthn/webauthn` 0.18.2 and `pquerna/otp` 1.5.0 (API), `@simplewebauthn/browser` 14.2.0 and `uqr` 0.1.3 (dashboard), `flutter_web_auth_2` 6.1.0 (app), `descope/virtualwebauthn` 1.0.5 (tests). Reasons in [research.md](research.md).

**Storage**: five new tables in SQLite and PostgreSQL, one key in the `auth` settings, one Secret outside the database ([data-model.md](data-model.md)).

**Testing**: Go unit and database tests on both databases, vitest, Playwright with Chromium's virtual authenticator, a new e2e bucket `sign-in`. Changes to existing tests need the maintainer's sign-off first.

**Target Platform**: panel on Kubernetes (k3s and multi-node), standalone panel, Android and iOS app.

**Project Type**: web service + dashboard + mobile app.

**Performance Goals**: a sign-in without 2FA makes one more database read. A passkey sign-in takes under one second of server time.

**Constraints**: API v1 is only extended. No telling answer before a right password. Several API copies share all state through the database.

**Scale/Scope**: about 30 routes, 1 new settings page, 1 new public page, 5 changed screens; a stack of 7 pull requests in Gameplane, 1 in `mobile`, 1 in `website`.

## Constitution Check

*Checked before research and again after the design below. No violation.*

| Principle | Result | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Bucket `sign-in` walks real sign-ins: code, recovery code, passkey, required set-up, admin reset, recovery command, app exchange. No game is added, so no join test. |
| II. Design first | Pass | PR 5 draws every state of [contracts/screens.md](contracts/screens.md) before PR 6; `mobile.fig` before Dart code. |
| III. Language practice | Pass | `%w`, no suppressions. The lint rule against SHA-1 is met by a library ([R6](research.md#r6-authenticator-app-codes)). |
| IV. Spec-driven | Pass | `api/specs.md`, `web/specs.md` and the app's `specs.md` change with the code. |
| V. Delegation | Pass | Tasks are split per PR and file set. |
| VI. CI verifies | Pass | Only compile checks run locally. |
| Rule 3, privacy | Pass | Same answers for unknown accounts, wrong passwords and refused passkeys; `appSignIn` names no version. |
| Rule 10, operator authority | Pass | Accounts live in the API; the operator is not touched. |

## Design

### 1. One place where sessions are made

`sessions.createAtEpoch` gets a sign-in check that refuses a password session when the account has 2FA or needs it, unless the caller passed the second step. It runs in the session's own transaction ([R2](research.md#r2-closing-the-gap-between-the-password-check-and-the-session)). Password, second step, passkey and app exchange all end there. SSO and the proxy sign-in of #1487 pass a method that needs no second step (FR-026).

### 2. Unfinished sign-ins

One table and one small type hold the six kinds of [data-model.md](data-model.md). The client holds a random value, the database its digest. Reading and deleting are one step, so nothing works twice, also with several API copies.

### 3. Second factors

`api/internal/auth/secondfactor` holds the rules without HTTP: encrypt and check app codes, recovery codes, the attempt budget, the shared key, and what is allowed in each state. The routes for one's own account, the required set-up and the admin reset call the same functions, so the three cannot drift apart.

### 4. Passkeys

`api/internal/auth/passkey` wraps the library: allowed address, options, checking the answer, storing. The library object is made per request, because the address comes from the request ([R4](research.md#r4-which-address-a-passkey-belongs-to)).

### 5. Confirmation before a change

Every change needs a confirmation that works once ([R11](research.md#r11-asking-again-before-a-change)). These routes accept only a browser session, as the existing credential routes do.

### 6. App sign-in

The exchange code of `feat/047-device-signin` (commit `7b4230cbc`) is taken over: PKCE check, digest, delete before check, rate limit. New are the confirmation, all sign-in methods instead of SSO only, and today's 12-hour session instead of a device token. Spec 047's branch then builds on this.

A sign-in made for the app says so in its own request (`"app": true`), not only through a cookie. Otherwise a normal sign-in in another tab would end up in the app flow.

### 7. Dashboard

- `Login.tsx` keeps the first step and hands over to a new `SecondStep` component. The app page uses the same parts with another ending.
- `SignInSecurity.tsx` is the first entry of the user settings menu from the settings split.
- Set-up steps are one component, used on the settings page and in the required set-up.
- The demo build gets sample answers, so the public demo shows the page.

### 8. Documentation

Security guide (2FA, the key and its backup, last way back in), Argo CD and restricted RBAC notes, backup guide, feature list, `docs/comparison-sources.md` and the README row that say "no built-in 2FA", the add-on pages for SFTP and MCP ("not covered"), roadmap, and the website's comparison.

## Project Structure

### Documentation (this feature)

```text
specs/061-passkey-2fa-sign-in/
├── spec.md, OPEN-DECISIONS.md, plan.md, research.md, data-model.md, quickstart.md
├── contracts/{rest-api,screens,mobile-app}.md
├── checklists/requirements.md
└── tasks.md                                (made by /speckit-tasks)
```

### Source Code (repository root)

```text
api/
  internal/auth/secondfactor/              NEW: codes, recovery codes, budget, key
  internal/auth/passkey/                   NEW: address rule and library wrapper
  internal/auth/{local,sessions,oidc,registry}.go
  internal/auth/{sign_in_flows,second_step,passkey_sign_in,app_sign_in}.go   NEW
  internal/handlers/sign_in_security.go    NEW: own account
  internal/handlers/{users,auth_providers,config}.go
  internal/signin/config.go                secondFactor
  internal/db/users.go, internal/db/migrations/common/NNN_two_factor.sql
  internal/reset/, internal/db/reset_gate.go
  cmd/{main,bootstrap,access_reset_database}.go, docs/openapi.yaml
web/src/
  routes/{Login,AppSignIn,SignInSecurity,Users,AdminSettings}.tsx
  components/security/                     NEW: second step, set-up, codes, confirm
  lib/{endpoints,passkeys}.ts, types.ts, demo/
design.fig, assets/design-export/
deploy/kind/recover-postgres-wal.sh
test/e2e/sign_in_e2e_test.go, buckets.sh, suite-components.json
docs/, README.md, changelog/unreleased/

GameplanePanel/mobile:   mobile.fig, lib/features/signin/, lib/core/api/client.dart, android/
GameplanePanel/website:  comparison and feature pages
```

**Structure Decision**: extend the API and dashboard. Two small packages without HTTP keep the security rules testable on their own. File names of the settings pages follow whatever the settings split merges.

## Delivery

One GitHub stack, mergeable only as a whole.

| PR | Content |
|---|---|
| 1 | Tables, key, app codes, recovery codes, second step at sign-in, own-account routes, admin reset, recovery command |
| 2 | Passkeys: alone, as second step, as confirmation |
| 3 | Requirement setting and required set-up |
| 4 | App sign-in and `appSignIn` |
| 5 | Drawings and export, approved from pictures first |
| 6 | Dashboard: second step, passkey button, settings page |
| 7 | Dashboard: users, requirement, app page; documentation and changelog |
| `mobile` | After the stack is merged; its drawings can start with PR 5 |
| `website` | With the 0.7.2 release |

Each API PR brings its own e2e tests. The app must be released before or with 0.7.2, so that people can update it before turning on 2FA. A changelog entry goes into the PR that makes a change visible.

`design.fig` is merged one pull request at a time, so PR 5 waits for the design changes of the settings split and specs 048, 052, 053 and 059.

## Risks

| Risk | Answer |
|---|---|
| The key is lost while the database survives | Codes are refused with a clear log line, passkeys work, and the recovery command helps the admin, who resets the others. The backup guide names the Secret. |
| Someone locks themselves out | Recovery codes come with turning on, the admin reset ships in the same PR as 2FA, and the command is last. |
| The panel moves to another address | Its passkeys stop working. The page shows each passkey's address and advises an authenticator app too. |
| A proxy changes the `Host` header | Passkeys are refused with a hint to set the external URL. Codes work. |
| Forced start of an older version | Ignores 2FA. In the upgrade notes. |
| New libraries in the sign-in path | Exact versions, Dependabot and govulncheck. The passkey library only sees data within the body limit. |
| Existing tests for sign-in, user lists and the settings page | Listed and asked for sign-off before they change. |
| Open pull requests touch the same files (#1487, 057, the settings split) | Building starts after 057 and the split. #1487 adds a sign-in method to sessions, which section 1 would reuse. |

## Complexity Tracking

No violation to justify.
