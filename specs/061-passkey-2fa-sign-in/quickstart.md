# Quickstart: check the feature on a real panel

Contracts: [REST API](contracts/rest-api.md), [screens](contracts/screens.md), [mobile app](contracts/mobile-app.md).

## Before you start

- A disposable cluster with this feature (`make images && make dev-up`), never a production install. Open the panel by a name over `https`, or by `http://localhost`.
- An authenticator app, a device with passkeys and two different browsers.
- An admin and a password account `kai`. For step 6, an SSO provider and a phone.

## 1. Second step (US1)

1. As `kai`, open **User settings**, **Sign-in and security**, and start **Turn on**. Close it before typing a code. **Expected**: still off.
2. Sign in on the second browser. In the first, turn 2FA on. **Expected**: ten recovery codes, and the second browser is signed out.
3. Sign in with the password. **Expected**: the code is asked. Opening `/servers` in another tab shows the sign-in page.
4. Type a wrong code, then a right one. Sign out and use the same code again within 30 seconds. **Expected**: refused, in, refused.
5. `curl` `POST /auth/login` with the password. **Expected**: `401`, `server.auth.second_step_required`, no session cookie.

## 2. Passkey (US2)

1. Add a passkey. **Expected**: listed with name, address and date.
2. Sign out, **Sign in with a passkey**. **Expected**: in, without username or code.
3. Sign in with the password and use the passkey as the second step.
4. Remove it and try it. **Expected**: "Invalid credentials".
5. Open the panel by its IP address. **Expected**: no passkey button, and the settings page says why.

## 3. Lost device (US3)

1. Sign in with a recovery code, twice with the same. **Expected**: "9 left", then refused.
2. As admin, reset the password of `kai`. **Expected**: the window says that 2FA stays; the code is still asked.
3. As admin, **Reset 2FA**. **Expected**: `kai` signs in with the password alone, has no passkey, and the audit log names the admin.
4. Turn 2FA on for the admin, then run `bootstrap-admin --force` as in the security guide. **Expected**: the new password alone signs in.

## 4. Required (US4)

1. As an admin without 2FA, require it for admins. **Expected**: locked, with a link to turn on your own.
2. Turn it on, then require it for **Admins**. Sign in as another admin. **Expected**: only the set-up opens. `kai` is not asked.
3. Choose **Everyone** and sign in through SSO. **Expected**: nothing asked.
4. Try to turn off your own. **Expected**: refused with the reason.

## 5. Safety

1. Type wrong codes until the panel refuses. **Expected**: refused after ten, with a time. A recovery code and a passkey still work.
2. Copy the database into a panel without the Secret `gameplane-sign-in-key`. **Expected**: codes "not available", the log names the Secret, passkeys work at the same address.
3. Repeat step 1 with two API copies on PostgreSQL, and on the standalone panel.

## 6. Mobile app (US5)

1. Sign in with a passkey, with password and code, and with SSO. **Expected**: a confirmation each time, then the app is signed in.
2. Open the panel in the phone's browser. **Expected**: not signed in.
3. Close the sheet, and choose **Cancel**. **Expected**: the sign-in screen both times.
4. Add a panel of an older version. **Expected**: the password form.
