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
