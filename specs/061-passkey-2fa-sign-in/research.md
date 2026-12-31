# Research: Passkeys and two-factor sign-in

**Date**: 2026-12-31 | **Plan**: [plan.md](plan.md)

Code references are to `master` on that date. Package versions were read from the Go module proxy, npm and pub.dev.

## R1: What a password sign-in answers when a second step is needed

**Decision**: `POST /auth/login` answers `401` with the message id `server.auth.second_step_required`, sets a short-lived cookie for the unfinished sign-in, and creates no session. The session is created by a second call, once the second step succeeds.

**Rationale**: API v1 may only be extended, and a client that knows nothing about 2FA must see a failed sign-in (FR-028). Old dashboards and apps treat any `401` as a failed sign-in. As no session exists, every protected route refuses by itself, which is the simplest proof of SC-001. The answer is only given after a correct password, so it reveals nothing to a stranger (FR-032).

**Alternatives**: `200` without a session: an old client would believe that it is signed in. A session marked "incomplete": every route, stream and future middleware would have to remember to refuse it.

## R2: Closing the gap between the password check and the session

**Decision**: the transaction that creates a session checks again that the account has no 2FA and that none is required, unless the caller passed the second step. The existing sign-in checks of `sessions.createAtEpoch` are the hook.

**Rationale**: argon2 takes long enough for someone to turn 2FA on between the two. The same function already checks the password epoch, suspension and whether password sign-in is on, so no path can forget it.

**Alternatives**: a check in the handler only: leaves the gap, and a later sign-in path could skip it.

## R3: Passkey library in the API

**Decision**: `github.com/go-webauthn/webauthn` v0.18.2 (September 2026, BSD-3-Clause, needs Go 1.26; the API uses 1.27.3), with user verification required, discoverable credentials required and no attestation.

**Rationale**: it is maintained, covers sign-in without a username (`BeginDiscoverableLogin`, `ValidatePasskeyLogin`), and lets each ceremony carry its own address. Parsing CBOR and signature formats ourselves would be a security risk. Attestation would tell us the maker of a device, which no requirement needs.

**Alternatives**: own implementation: too much security-critical parsing. `fxamacker/webauthn`: no such helpers for passkeys.

**Cost**: seven new direct or indirect modules, among them `go-tpm`, which is only used for attestation.

## R4: Which address a passkey belongs to

**Decision**: the API takes the address from the request's `Origin` header. It must be `https` (or `http://localhost`), its host must equal the request's `Host` or the host of the general setting `externalURL`, and it must be a name, not an IP address. The host without port is stored with the passkey. A sign-in only accepts a passkey stored for the same host.

**Rationale**: panels can have several addresses, so one configured address is not enough, and many installs never set `externalURL`. The dashboard's nginx passes `Host` on unchanged. The browser itself binds the signature to the address, so a fake site gets nothing usable.

**Alternatives**: `externalURL` only: passkeys would not work on installs without it. A new setting: one more thing to configure, against SC-006.

**Limit**: a proxy that rewrites `Host` makes the two differ. The admin then sets `externalURL`; the page says so.

## R5: Browser code for passkeys

**Decision**: `@simplewebauthn/browser` 14.2.0 (MIT, no dependencies).

**Rationale**: it converts between JSON and the browser's binary form on browsers and password managers that lack the newer built-in functions, and names the errors. Its JSON is the same as the API library's.

**Alternatives**: the built-in `parseCreationOptionsFromJSON` and `toJSON`: missing in older browsers and in some password manager extensions, and we would write the same helper.

## R6: Authenticator app codes

**Decision**: `github.com/pquerna/otp` v1.5.0 (Apache-2.0): SHA-1, six digits, 30 seconds, one step of tolerance each way. We compare the codes of the three steps ourselves, to learn which step matched. That step is stored, and only later steps are accepted afterwards.

**Rationale**: these are the only settings every authenticator app supports. The repository's lint refuses `crypto/sha1` in our own code (gosec) and allows no suppression; SHA-1 is safe in this use, and the library keeps it out of our code. The stored step makes each code work once (FR-004), also with several API copies, because it is updated with a condition in the database.

**Alternatives**: about 40 lines of our own: blocked by the lint rule. SHA-256 codes: several authenticator apps ignore the setting and show wrong codes.

## R7: The QR code

**Decision**: the dashboard draws it with `uqr` 0.1.3 (MIT, no dependencies) as an SVG path in fixed black on white, in every theme.

**Rationale**: the secret never leaves the panel and the browser (FR-034). A path fits the content security policy. Dark themes would otherwise invert the code, which some apps cannot read.

**Alternatives**: an image from the API: the secret would pass through one more response and cache. `qrcode.react`: works too, but its last release is from 2024.

## R8: Keeping a copy of the database useless

**Decision**: a random 32-byte key lives outside the database, in the Secret `gameplane-sign-in-key` in the credentials namespace. The standalone panel keeps it in its encrypted credential store, whose own key is a separate file. `kube.Client.SecretStore` already hides the difference. The API creates the key at the first use and every API copy reads the same one. Two keys are derived from it (HKDF): one encrypts authenticator secrets (AES-256-GCM, bound to the account's id), one signs recovery codes (HMAC-SHA-256). Each row stores the key's id.

**Rationale**: FR-031. The keys the API already keeps for sign-in, in `api_runtime_keys`, are in the database itself, so they cannot be used.

**Rules**:

- A key is never replaced by itself. If rows name a key id that is gone, codes are refused with "not available" and the log names the Secret. Passkeys still work, and the recovery command helps everyone else.
- With `nativeRBAC.remoteClusters=false` the API may not create Secrets. The admin creates this one and adds it to `runtimeSecretNames`. Until then 2FA cannot be turned on, and the page says why. Passkeys alone work.
- The backup guide lists the Secret next to the database.

**Alternatives**: a key made by the Helm chart: Argo CD renders without a cluster, so every sync would make a new one and lock everyone out, as the guide already warns for SFTP. Hashing recovery codes with argon2: ten slow hashes per attempt, and authenticator secrets need a key anyway.

## R9: Limits on guessing

**Decision**: a wrong app code costs one attempt from an account budget kept in the database: 10 at once, then one more every 30 minutes. Recovery codes have a budget of their own with the same numbers. Passkeys have none. The attempt is charged before the check and given back when the code is right. The routes also keep the existing limit per source address.

**Rationale**: with one step of tolerance, three codes are valid, so a guess succeeds with a chance of 3 in a million. The budget allows 1,498 guesses in 31 days, a 0.45% chance (SC-007 asks for under 1%). Today's 3 per minute would allow far too many. Only someone with the right password can spend the budget (FR-005). An attacker who knows the password can block app codes, but not passkeys or recovery codes. A right code gives back only its own attempt, so the owner's sign-ins do not refill the attacker's.

**Alternatives**: the in-memory limiter: forgets after five minutes and on a restart. Locking the account: lets the attacker lock the owner out.

## R10: Recovery codes

**Decision**: ten codes of ten characters from a 32-letter alphabet without look-alikes, shown as `XXXXX-XXXXX`. Upper and lower case, spaces and the dash do not matter when typing.

**Rationale**: 50 random bits cannot be guessed within the limits of R9, and each is short enough to type on a phone.

## R11: Asking again before a change

**Decision**: a change needs a *confirmation*: the password, and with 2FA on also an app code, a passkey or a recovery code. The API answers with a random value tied to the session and account. It is good for one change within 10 minutes, and the page keeps it in memory only.

**Rationale**: FR-012 asks for this for every change, and a passkey needs two calls, so it cannot travel in one request body. Setting up an authenticator app takes several calls that belong to one change; the value is used up by the last one.

**Alternatives**: a window in which any change is allowed: weaker than the requirement, for a rare action.

## R12: 2FA required, but not set up

**Decision**: the sign-in stays unfinished, with the kind "set up". It opens only the set-up calls. When 2FA is on, the same answer creates the session. This applies after a password and after a passkey alone; someone who has a passkey only needs one press and gets recovery codes.

**Rationale**: as in R1, no session exists before the rule is met, so nothing else can be reached (FR-023). Without the passkey case, someone could stay signed in for weeks without 2FA, against SC-004.

**Alternatives**: a session limited to a few pages: every other route would have to refuse it.

## R13: Where the requirement is stored

**Decision**: a new key `secondFactor` (`nobody`, `admins`, `everyone`) in the existing `auth` settings. A missing key means `nobody`. An unknown value counts as `everyone` at sign-in and is refused when saving.

**Rationale**: the same people may change it, and saving, audit and conflict checks exist. A damaged value must not turn the protection off.

## R14: Signing in to the app through the browser

**Decision**: the app opens `/app-signin` on the panel in the phone's browser sheet, with a challenge (PKCE, S256) and a random state. The page signs the person in **without** creating a dashboard session, asks "Let the Gameplane app sign in as …?", then opens `io.gameplane.gameplane:/signin` with a one-time code. The app trades the code and its secret for the same 12-hour session it gets today.

**Rules**:

- The code lives 60 seconds, is stored as a digest and is deleted when read, before the secret is checked. The exchange code of `feat/047-device-signin` already does this.
- An existing dashboard session in that browser is not reused; the person signs in again. Otherwise a stolen session could mint new 12-hour sessions for ever. A passkey, or the identity provider's own session, keeps this short.
- SSO: the start call carries a flag, and the callback finishes the app sign-in instead of making a session.
- The return address is fixed, never taken from the request.
- At the exchange the account and the sign-in method are checked again.

**Rationale**: it follows RFC 8252: the system browser, PKCE, a scheme in reverse-domain form, and no approval without the person. The app's existing `gameplane://` scheme stays for widget and share links.

**Alternatives**: `https` app links: need every panel address declared in the app. The device-code flow: made for devices without a browser.

## R15: How the app opens the browser

**Decision**: `flutter_web_auth_2` 6.1.0 (MIT; needs Flutter 3.47, the app builds with 3.50.1). It uses `ASWebAuthenticationSession` on iOS and Auth Tab or Custom Tabs on Android. Not in private mode, so that the identity provider's session can be used.

**Rationale**: one Dart call for both systems keeps the app's "one source" rule. No Google Play Services, so F-Droid accepts it.

**To check when building**: its desktop web view packages must not end up in the Android or iOS build, as the app allows no web view.

**Alternatives**: our own small Kotlin and Swift code: breaks the "one source" rule for something a package does.

## R16: How the app knows that a panel supports this

**Decision**: `GET /auth/providers` gains `"appSignIn": true`. The app already calls it for every panel.

**Rationale**: it says what the sign-in page offers, not which version runs, and says nothing about accounts (FR-039). The flag only appears when the feature exists, so an older panel keeps the app's own form.

## R17: Showing the passkey button

**Decision**: the button is shown when password sign-in is on, the browser supports passkeys and the address is a name. It never depends on whether anyone on the panel has a passkey. Every failure gives the same answer as a wrong password.

**Rationale**: FR-007.

## R18: Tests

**Decision**: Go tests use `github.com/descope/virtualwebauthn` v1.0.5 (MIT, tests only) as a software passkey. Dashboard tests use Chromium's virtual authenticator through Playwright. The e2e tests sign in through `localhost`, which browsers and the library accept as an address name.

**Rationale**: the real protocol runs from end to end without hardware. A new e2e bucket `sign-in` keeps the login limits of other buckets untouched.
