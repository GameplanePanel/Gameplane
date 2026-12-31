# Contract: Screens

Drawn in `design.fig` (dashboard) and `mobile.fig` (app) and approved from pictures before any code. All texts are translatable. Names in **bold** are proposals until the drawings are approved.

## Sign-in page

| State | Content |
|---|---|
| Start | As today, plus **Sign in with a passkey** under the password form. Hidden where passkeys cannot work |
| Second step | "Enter the code from your authenticator app", one field (`autocomplete="one-time-code"`, numeric keyboard). It sends by itself at six digits. Links: **Use a passkey**, **Use a recovery code**, **Back**. With only a passkey, the passkey button comes first |
| Too many attempts | When the next attempt is possible, and that a passkey or recovery code still works |
| Expired | Back to the start with "Sign-in took too long. Start again." |
| Set up 2FA (required) | "This panel requires two-factor sign-in", then the same steps as below, or **Sign out** |

A wrong password, unknown account and refused passkey all say "Invalid credentials".

## User settings: **Sign-in and security** (`/settings/security`)

First entry of the User settings menu that the settings split adds. Not shown for accounts without a password.

1. **Two-factor sign-in**: off, on since a date, or required. Button **Turn on** or **Turn off**. Authenticator app: added date, **Replace**, **Remove**. Recovery codes: "7 of 10 left", **New codes**.
2. **Passkeys**: list with name, address, added, last used; **Add a passkey**, rename, remove. Reasons shown when they cannot work: IP address, no secure connection, browser too old, address not accepted.
3. Notes: with a passkey and 2FA off, "Your password still works alone" with **Turn on**. "SFTP keys, SFTP passwords and MCP tokens are not covered."

### Windows

| Window | Steps |
|---|---|
| Confirm it's you | Password; with 2FA on, also a code or passkey. Opens before every change |
| Turn on 2FA | Choose authenticator app or passkey; QR code and the secret as text; type the code; recovery codes |
| Recovery codes | Ten codes, **Copy**, **Download**, and "I saved these codes" before **Done** |
| Add a passkey | Name (suggested from the browser and system), then the device's own window |

## Users page

A mark on accounts with 2FA, and in the account's details the number of passkeys and **Reset 2FA** with a confirmation. The password reset window says "Two-factor sign-in and passkeys stay on" and has a box "Reset them too". Shown to people who may reset the password.

## Panel settings, Authentication

**Require two-factor sign-in**: Nobody, Admins, Everyone with a password. A note says that people are asked at their next sign-in, and that older versions of the mobile app cannot sign in with 2FA. If the admin has no 2FA, the choice is locked with a link to their own page.

## App sign-in page (`/app-signin`)

1. The sign-in page above, titled "Sign in to the Gameplane app", with SSO.
2. "Let the Gameplane app sign in as **kai**?", the panel's address, "Only continue if you just chose Sign in in the app." **Continue**, **Cancel**, **Use another account**.
3. "Back to the app", with a button in case the phone does not return by itself.

No sidebar and no way into the dashboard. With a single SSO provider and automatic redirect on, step 1 goes to it directly. Opened without a challenge, it says to start in the app.

## Mobile app

| Panel | Sign-in screen |
|---|---|
| Supports app sign-in | The panel's address and one button **Sign in**, which opens the browser sheet |
| Older | Username and password, as today |

After a closed sheet: "Sign-in was cancelled". After a refused code: "Sign-in did not finish. Try again." The session-expired note stays.

## Accessibility

Focus moves to the first field of each step. Errors are announced and tied to the field. Everything works by keyboard. The QR code has a text alternative, which is the secret below it. Codes are readable one character at a time.
