# Open decisions: Passkeys and two-factor sign-in (spec 061)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

## OD-1: How does a passkey sign someone in? (SETTLED: A, maintainer 2026-12-31)

- A. Alone, or as the second step after a password. (Recommended: a passkey already proves that the person has the device and unlocked it, so a password on top adds little.)
- B. Only as the second step. There is no sign-in without a password.
- C. Only alone. After a password, only an authenticator app counts as the second step.

**Settled (maintainer picked "Alone, or as the second step" on the decision card, 2026-12-31):** a passkey signs in without a password, and also counts as the second step.

Affects User Stories 1 and 2, FR-006 to FR-011 and FR-013.

## OD-2: Can the panel require 2FA for password accounts? (SETTLED: A, maintainer 2026-12-31)

- A. Yes, with a panel setting: nobody (default), admins, or everyone. (Recommended: admin accounts control every server, and existing installs do not change.)
- B. No, each person chooses.

**Settled (maintainer picked "Yes: nobody, admins or everyone" on the decision card, 2026-12-31):** a panel setting with these three choices, nobody by default.

Affects User Story 4, FR-022 to FR-026 and SC-004.

## OD-3: What helps someone who lost their device? (SETTLED: A, maintainer 2026-12-31)

- A. Recovery codes and a separate admin reset of 2FA. A password reset leaves 2FA on. A command on the cluster covers the last admin. (Recommended: people lose their codes too, and a separate action stays deliberate and shows in the audit log.)
- B. Recovery codes, and a password reset also removes 2FA. One step for the admin, and easier to abuse.
- C. Recovery codes only. Someone who lost them too needs the command on the cluster.

**Settled (maintainer picked "Recovery codes and an admin reset" on the decision card, 2026-12-31):** recovery codes, a separate admin reset, and the command on the cluster for the last admin.

Affects User Story 3 and FR-016 to FR-021.

## OD-4: How do people with 2FA or a passkey sign in to the mobile app? (SETTLED: A, maintainer 2026-12-31)

Raised by the maintainer's question on 2026-12-31: "what if the signin flow changed if passkey is on to temp redirect for oauth?" The app cannot be told that an account has a passkey before it signs in, because that would reveal which accounts exist. It therefore uses the browser for everyone when the panel supports it.

- A. Through the panel's sign-in page in the phone's browser sheet, in 0.7.2. Passkeys, codes and SSO all work, and the app needs no code screen. (Recommended: SSO accounts can use the app for the first time, and part of the work exists on the `feat/047-device-signin` branch.)
- B. A code screen in the app for 0.7.2, the browser later. Less work now, but no passkeys or SSO in the app, and the screen is replaced later.

**Settled (maintainer picked "Browser sign-in in 0.7.2" on the decision card, 2026-12-31):** the app signs in through the panel's sign-in page in the phone's browser sheet.

Affects User Story 5, FR-030 and FR-036 to FR-040.
