# Feature Specification: Passkeys and two-factor sign-in

**Feature Branch**: `spec/061-passkey-2fa-sign-in`

**Created**: 2026-12-31

**Status**: Planned ([plan.md](plan.md), [tasks.md](tasks.md)); OD-1 to OD-4 were settled by the maintainer on 2026-12-31 (see [OPEN-DECISIONS.md](OPEN-DECISIONS.md)). Planned for 0.7.2, after spec 057.

**Input**: User description: "add passkey and 2fa", "for in panel account"

## Context

Someone whose account lives in the panel signs in with a username and a password, and nothing else. A leaked or guessed password is enough to take over the account, and an admin account controls every server. This feature adds two protections for these accounts: a second step after the password, and passkeys.

Accounts that sign in through single sign-on (SSO) are not concerned: their identity provider already decides how they prove who they are.

### How sign-in works today

| Fact | Consequence for this spec |
|---|---|
| Password accounts and SSO accounts exist side by side, and one account can have both | The rules apply to the password sign-in, not to the SSO one |
| Only an admin can reset a password; the panel sends no email | Someone who loses their device cannot be helped by email |
| A password reset ends the account's sessions and deletes its SFTP keys and SFTP password | The same reset must say what happens to passkeys and 2FA |
| A browser sign-in lasts 12 hours | A second step is asked about once a day |
| SFTP and MCP clients use their own keys, passwords and tokens, never the panel password | They keep working and are not asked for a second step |
| The mobile app has its own username and password form, uses the same call as the dashboard, and offers no SSO | It has nowhere to give a second step (OD-4) |
| A command on the cluster can create or recover an admin | It is the last way back in, so it must also get past 2FA |

### Limits of passkeys

- A passkey belongs to the web address it was made on. If the panel moves to another address, its passkeys stop working there. If the panel has two addresses, each needs its own passkey.
- Browsers refuse passkeys on a panel opened by IP address, such as `https://192.168.1.10`.
- Phones only let an app use passkeys itself for addresses that the app and the site have both declared. The mobile app connects to any panel address, so it cannot do that. The phone's browser can use passkeys on any panel, and the app can sign in through it (OD-4).

### Words used here

- **Password account**: an account that signs in with a password kept by the panel.
- **Second step**: what someone gives after their password: a code from an authenticator app, a passkey, or a recovery code.
- **2FA**: the account setting that makes the second step necessary.
- **Authenticator app**: an app that shows a new six-digit code every 30 seconds.
- **Passkey**: a sign-in key kept by a phone, computer, password manager or security key, unlocked with a fingerprint, face or PIN.
- **Recovery code**: a code that replaces the second step once.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Protect my account with a second step (Priority: P1)

Someone with a password account opens their user settings, turns on 2FA, scans a QR code with an authenticator app, types the code it shows, and saves the recovery codes. From then on, their password alone no longer signs them in.

**Why this priority**: it protects an account even when its password leaks, and works on every device and every panel address.

**Independent Test**: turn on 2FA with an authenticator app, sign out, sign in with the password, and check that the panel opens only after a valid code.

**Acceptance Scenarios**:

1. **Given** a password account without 2FA, **When** its owner scans the QR code and types a valid code, **Then** 2FA is on and ten recovery codes are shown once.
2. **Given** the owner has not typed a valid code yet, **When** they leave the page, **Then** 2FA stays off and nothing about their sign-in changed.
3. **Given** 2FA is on, **When** someone signs in with the right password, **Then** they are asked for the second step and reach nothing in the panel before it succeeds.
4. **Given** the second step is asked, **When** a wrong, expired or already used code is typed, **Then** it is refused and the person can try again, within the limit on attempts.
5. **Given** the account is signed in on two browsers, **When** 2FA is turned on in one, **Then** the other is signed out.
6. **Given** a password account without 2FA, **When** its owner signs in, **Then** nothing differs from today.

---

### User Story 2 - Sign in with a passkey (Priority: P1)

Someone adds a passkey in their user settings. Next time, they choose **Sign in with a passkey** on the sign-in page, unlock their device and are in, without typing a username or password.

**Why this priority**: it is half of the request. It is also the safest and fastest way to sign in, because a passkey does not work on a fake site.

**Independent Test**: add a passkey, sign out, sign in with it alone, then remove it and check that it no longer works.

**Acceptance Scenarios** *(OD-1)*:

1. **Given** a signed-in password account, **When** its owner confirms their password and adds a passkey, **Then** it appears in their list with a name, the date it was added and its last use.
2. **Given** an account with a passkey, **When** its owner chooses **Sign in with a passkey** and unlocks their device, **Then** they are signed in without a password and without another step, also when 2FA is on.
3. **Given** 2FA is on and the owner has a passkey, **When** they sign in with their password, **Then** they can use the passkey as the second step.
4. **Given** an account with a passkey and 2FA off, **When** its owner signs in with the password, **Then** it still works alone, and the user settings page says so and offers to turn 2FA on.
5. **Given** a removed passkey, **When** someone tries to sign in with it, **Then** it is refused with the same message as any failed sign-in.
6. **Given** a panel opened by IP address, **When** someone opens the passkey settings, **Then** the page explains why passkeys are not available there.

---

### User Story 3 - Get back in after losing a device (Priority: P1)

Someone lost their phone. They sign in with their password and a recovery code. If they lost the codes too, an admin resets their 2FA, and they set it up again.

**Why this priority**: without it, the first lost phone locks someone out for good. 2FA cannot ship before this works.

**Independent Test**: turn on 2FA, sign in with a recovery code, check that the same code fails a second time, then have an admin reset 2FA and sign in with the password alone.

**Acceptance Scenarios** *(OD-3)*:

1. **Given** 2FA is on, **When** the owner types an unused recovery code as the second step, **Then** they are signed in, the code is used up, and they see how many are left.
2. **Given** a used recovery code, **When** it is typed again, **Then** it is refused.
3. **Given** a signed-in owner, **When** they make new recovery codes, **Then** all older ones stop working.
4. **Given** someone lost their device and their codes, **When** an admin who may reset their password chooses **Reset 2FA**, **Then** 2FA is off, their passkeys are removed, their sessions end, and the audit log says who did it.
5. **Given** 2FA is on, **When** an admin resets only the password, **Then** 2FA and passkeys stay, and the window says so and offers to reset them in the same action.
6. **Given** the only admin lost everything, **When** someone with access to the cluster runs the documented recovery command, **Then** that admin can sign in with the new password alone.

---

### User Story 4 - Require 2FA on the panel (Priority: P2)

A panel admin decides that admins, or everyone with a password account, must use 2FA. People it covers who do not have it set it up the next time they sign in.

**Why this priority**: a panel is as safe as its weakest admin account, but the choice only makes sense once people can turn 2FA on and recover from losing a device.

**Independent Test**: require 2FA for admins, sign in as an admin without it and as another user without it, and check that only the admin must set it up first.

**Acceptance Scenarios** *(OD-2)*:

1. **Given** the setting is **Nobody**, **When** anyone signs in, **Then** 2FA is each person's choice.
2. **Given** the setting is **Admins**, **When** an admin without 2FA signs in with their password, **Then** they can only set up 2FA or sign out until it is on. The same holds after a passkey alone.
3. **Given** 2FA is required for someone, **When** they try to turn it off, **Then** it is refused and the page says why.
4. **Given** an admin without 2FA, **When** they try to require it, **Then** they must turn on their own first.
5. **Given** the setting is **Everyone**, **When** an SSO account signs in through its identity provider, **Then** nothing is asked.
6. **Given** the setting is on, **When** an admin opens the user list, **Then** they see which password accounts have 2FA.

---

### User Story 5 - Sign in to the mobile app with any method (Priority: P2)

Someone opens the mobile app and chooses **Sign in**. The phone's own browser sheet opens the panel's sign-in page. They sign in there as on a computer, with a passkey, a password and second step, or SSO, confirm that the app may use their account, and are back in the app, signed in.

**Why this priority**: without it, turning on 2FA locks people out of the app. It reuses the sign-in page of the stories above, so the app needs no screens of its own for codes or passkeys.

**Independent Test**: sign in to the app with a passkey, with a password and a code, and with SSO, then check that the app works and that the browser is not left signed in to the dashboard.

**Acceptance Scenarios** *(OD-4)*:

1. **Given** a panel with this feature, **When** someone chooses **Sign in** in the app, **Then** the panel's sign-in page opens in the phone's browser sheet with every method the panel offers.
2. **Given** they signed in there, **When** the page asks whether the Gameplane app may sign in as them and they confirm, **Then** the app is signed in with the same rights and duration as today.
3. **Given** they are already signed in at the panel or their identity provider in that browser, **When** the app opens the page, **Then** it still asks them to confirm.
4. **Given** they close the browser sheet or refuse, **When** they return to the app, **Then** it shows the sign-in screen and nothing is signed in.
5. **Given** a panel older than this feature, **When** someone signs in, **Then** the app shows its username and password form as today.
6. **Given** a panel opened by IP address, **When** the page opens, **Then** a password and a code work, and passkeys are not offered.

### Edge Cases

- **Another app catches the way back to the Gameplane app**: what it gets is useless without a secret that only the app that started the sign-in has.
- **Another app starts a sign-in and pretends to be Gameplane**: nothing is handed over without the person's confirmation on the page.
- **A link that finishes a sign-in the app did not start**: the app ignores it.

- **Panel moved to another address**: passkeys made on the old address do not work. The settings page shows the address of each passkey. The password and the other second steps still work.
- **Passkeys as the only second step**: turning 2FA on this way still gives recovery codes, and the page advises adding an authenticator app for places where the passkey does not work.
- **Removing the last second step**: removing the authenticator app or the last passkey while it is the only second step is refused until 2FA is turned off or another one is added.
- **Wrong clock on the phone or server**: a code from just before or just after the current one is accepted.
- **Second step left open**: it expires after a few minutes and sign-in starts again from the password.
- **Password changed, account suspended or deleted between the two steps**: the sign-in fails.
- **Password sign-in turned off for the panel**: passkeys of password accounts do not work either.
- **Account with both a password and SSO**: the second step applies to the password sign-in only.
- **Invited person where 2FA is required**: they set their password, then 2FA, before they reach the panel.
- **Clients made before this feature**: an account without 2FA signs in as before. One with 2FA gets a failed sign-in, never a session.
- **Setting is changed to require 2FA while people are signed in**: they are asked at their next sign-in, at most 12 hours later.
- **Restored database**: accounts return with the 2FA and passkeys they had at that time. The recovery command covers people whose device no longer matches.
- **Two browsers use the same recovery code or app code at once**: only one succeeds.
- **Browser without passkey support**: the passkey button is not shown and the other ways work.

## Requirements *(mandatory)*

### Functional Requirements

**Second step**

- **FR-001**: Owners of password accounts MUST be able to turn 2FA on and off themselves. It MUST be off until they do.
- **FR-002**: Setting up an authenticator app MUST offer a QR code and the same secret as text, and MUST only take effect once a valid code was typed. The secret MUST NOT be shown again afterwards.
- **FR-003**: With 2FA on, a correct password MUST NOT give access to anything but the second step.
- **FR-004**: An app code MUST be accepted at most once, and a second step MUST expire within 10 minutes of the password.
- **FR-005**: Attempts at the second step MUST be limited per account and per source, so that guessing a code is not practical. A stranger who does not know the password MUST NOT be able to use up the owner's attempts.

**Passkeys** *(OD-1)*

- **FR-006**: Owners of password accounts MUST be able to add several passkeys, name them, see when each was added and last used and for which address, and remove them.
- **FR-007**: The sign-in page MUST offer sign-in with a passkey without a username. Trying it MUST NOT reveal whether an account exists or has a passkey.
- **FR-008**: Signing in with a passkey alone MUST require that the device checked its user (fingerprint, face or PIN), and MUST then need no other step.
- **FR-009**: With 2FA on, a passkey of the account MUST be accepted as the second step.
- **FR-010**: Adding a passkey MUST NOT turn 2FA on by itself. The page MUST say that the password still works alone and offer to turn 2FA on.
- **FR-011**: Where passkeys cannot work, the page MUST say why instead of failing.

**Changing the protection**

- **FR-012**: Turning 2FA on or off, adding or removing a passkey or an authenticator app, and making new recovery codes MUST ask for the password again and, when 2FA is on, for the second step.
- **FR-013**: 2FA MUST NOT be on without at least one authenticator app or passkey.
- **FR-014**: Turning 2FA on or off MUST end the account's other browser sessions.
- **FR-015**: Every change, every admin reset and every use of a recovery code MUST be in the audit log, without any code or secret.

**Losing a device** *(OD-3)*

- **FR-016**: Turning 2FA on MUST give ten recovery codes, shown once, that can be copied and downloaded. Each MUST work once.
- **FR-017**: The user settings page MUST show how many recovery codes are left and offer new ones, which replace all older ones.
- **FR-018**: Whoever may reset an account's password MUST be able to reset its 2FA, with the same limits on whose account they may touch. This MUST turn 2FA off, remove the account's passkeys and end its sessions.
- **FR-019**: A password reset MUST leave 2FA and passkeys in place, MUST say so, and MUST offer to reset them in the same action, for an account someone else got into.
- **FR-020**: An admin MUST see whether an account has 2FA and how many passkeys it has, and MUST NOT see secrets, codes or passkey contents.
- **FR-021**: The existing recovery command on the cluster MUST also remove 2FA and passkeys of the admin it recovers, and the documentation MUST say so.

**Requiring 2FA** *(OD-2)*

- **FR-022**: The panel settings MUST let whoever may change sign-in settings require 2FA for nobody, for admins or for everyone with a password account. The default MUST be nobody, also after an upgrade.
- **FR-023**: Someone covered by the setting without 2FA MUST be able to do nothing but set it up or sign out after they gave their password or passkey.
- **FR-024**: Someone covered by the setting MUST NOT be able to turn 2FA off.
- **FR-025**: The setting MUST NOT be turned on by a password account that does not have 2FA itself.
- **FR-026**: SSO sign-ins MUST never be asked for a second step by the panel.

**What stays the same**

- **FR-027**: Accounts without 2FA MUST keep signing in as today from every existing client. The existing programming interface MUST only be extended.
- **FR-028**: For an account with 2FA, a client that does not know the second step MUST get a failed sign-in and never a session.
- **FR-029**: SFTP keys, SFTP passwords and MCP tokens MUST keep working as today. The settings page MUST say that 2FA does not cover them.

**Mobile app** *(OD-4)*

- **FR-030**: The mobile app MUST be able to sign in through the panel's own sign-in page in the phone's browser sheet, with every method the page offers, SSO included. It MUST NOT use a web view inside the app.
- **FR-036**: The page MUST return to the app with a code that works once, for at most one minute, and only for the app that started the sign-in. No password, session or token may be in the address.
- **FR-037**: The page MUST name the account and ask for confirmation before it hands anything to the app, also when the person was already signed in.
- **FR-038**: Signing in for the app MUST NOT leave the browser signed in to the dashboard.
- **FR-039**: The app MUST use the browser whenever the panel supports it, and its own form otherwise. The panel MUST NOT tell the app whether an account exists, has 2FA or has passkeys, or which version the panel runs.
- **FR-040**: The app's session MUST have the same rights, duration and rules for ending as today.

**Safety and quality**

- **FR-031**: A copy of the panel's database alone MUST NOT be enough to compute app codes or to use recovery codes.
- **FR-032**: Before sign-in, nothing MUST reveal that an account exists, has 2FA or has passkeys. A second step is asked only after a correct password.
- **FR-033**: The feature MUST work with every database and install type the panel supports, also when several copies of the panel's API run.
- **FR-034**: The new screens MUST follow the panel's design process, themes, translations, keyboard and screen reader support, and work on a phone. The QR code MUST be made by the panel itself, never by an outside service.
- **FR-035**: The security guide, the feature list and the comparison with other panels, on the website too, MUST be updated: they say that there is no built-in 2FA.

### Key Entities

- **Two-factor setting of an account**: whether 2FA is on, since when, and the authenticator app's secret.
- **Passkey**: belongs to one account; name, address it works on, date added, last use.
- **Recovery code**: belongs to one account; used or not.
- **Unfinished sign-in**: a correct password that waits for its second step; expires quickly.
- **App sign-in code**: belongs to one finished sign-in and to the app that started it; works once and expires within a minute.
- **2FA requirement**: one choice for the whole panel: nobody, admins or everyone.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: With 2FA on, no request made with the username and password alone reaches any panel data.
- **SC-002**: Someone who has an authenticator app turns on 2FA in under 2 minutes without reading the documentation.
- **SC-003**: Signing in with a passkey takes under 10 seconds and no typing apart from a device PIN.
- **SC-004**: With 2FA required for everyone, every password account that is signed in 12 hours later has 2FA on.
- **SC-005**: Someone who lost their phone is back in within 2 minutes with a recovery code, or within 5 minutes once an admin helps.
- **SC-006**: After an upgrade, every existing account and client signs in as before, with nothing to configure.
- **SC-007**: An attacker who knows the password and tries codes without pause has less than a 1 in 100 chance to get in within a month.

## Assumptions

- "In-panel account" means an account with a password kept by the panel.
- "Admins" in the requirement means accounts whose panel role is `admin`. Other roles, however strong, are covered by **Everyone**.
- The person's controls go on the user settings page that is being split from the panel settings, in a section "Sign-in and security". The requirement goes with the other sign-in settings on the panel settings page.
- Codes follow the common standard, so any authenticator app works.
- There is no "trust this browser" choice: with 12-hour sessions the second step comes about once a day, and a passkey makes it quick. It can be added later.
- The mobile app's part is a change in its own repository. The release notes tell people who use the app to update it before they turn on 2FA, because older versions refuse their sign-in.
- The unmerged `feat/047-device-signin` branch already returns an SSO sign-in to the app with a one-time code tied to a secret. That part can be reused. Its long-lived device sign-ins and their list of allowed pages stay with spec 047: that list predates most of the app's screens.
- The proxy sign-in proposed in pull request #1487 counts as SSO here.
- Building starts after the settings pages are split and spec 057 is merged.

### Out of scope

- 2FA for SSO accounts.
- Codes by email, text message or phone notification.
- Passkeys on the mobile app's own screens, without the browser sheet.
- Longer sign-ins for the mobile app and a list of signed-in devices (spec 047).
- Accounts with a passkey and no password at all.
- A second step for SFTP, MCP tokens or share links.
- Letting people change or recover their own password.
- The sign-in page of the telemetry receiver.
