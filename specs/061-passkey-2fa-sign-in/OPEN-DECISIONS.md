# Open decisions: Passkeys and two-factor sign-in (spec 061)

Each decision is asked on a decision card; only the maintainer's answer settles one. The spec is written for the recommended answers and changes if another one is picked.

## OD-1: How does a passkey sign someone in? (OPEN)

- A. Alone, or as the second step after a password. (Recommended: a passkey already proves that the person has the device and unlocked it, so a password on top adds little.)
- B. Only as the second step. There is no sign-in without a password.
- C. Only alone. After a password, only an authenticator app counts as the second step.

Affects User Stories 1 and 2, FR-006 to FR-011 and FR-013.

## OD-2: Can the panel require 2FA for password accounts? (OPEN)

- A. Yes, with a panel setting: nobody (default), admins, or everyone. (Recommended: admin accounts control every server, and existing installs do not change.)
- B. No, each person chooses.

Affects User Story 4, FR-022 to FR-026 and SC-004.

## OD-3: What helps someone who lost their device? (OPEN)

- A. Recovery codes and a separate admin reset of 2FA. A password reset leaves 2FA on. A command on the cluster covers the last admin. (Recommended: people lose their codes too, and a separate action stays deliberate and shows in the audit log.)
- B. Recovery codes, and a password reset also removes 2FA. One step for the admin, and easier to abuse.
- C. Recovery codes only. Someone who lost them too needs the command on the cluster.

Affects User Story 3 and FR-016 to FR-021.
