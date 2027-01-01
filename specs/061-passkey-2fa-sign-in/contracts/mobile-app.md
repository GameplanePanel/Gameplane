# Contract: Panel and mobile app

```mermaid
sequenceDiagram
    participant A as App
    participant B as Phone's browser sheet
    participant P as Panel
    A->>P: GET /auth/providers
    P-->>A: appSignIn: true
    A->>A: make verifier, challenge and state
    A->>B: open /app-signin
    B->>P: start, then sign in with any method
    B->>P: approve
    P-->>B: one-time code
    B-->>A: io.gameplane.gameplane:/signin?code&state
    A->>P: exchange code and verifier
    P-->>A: session, as after a password sign-in
```

## Opening

`https://<panel>/app-signin?code_challenge=<S256>&code_challenge_method=S256&state=<random>`

- Verifier: 32 random bytes, base64url, kept in memory only.
- State: 16 random bytes or more, base64url.
- A panel installed under a path keeps that path.
- The page moves both values into the app flow at once and removes them from the address bar.

## Returning

| Address | Meaning |
|---|---|
| `io.gameplane.gameplane:/signin?code=…&state=…` | Trade the code within 60 seconds |
| `io.gameplane.gameplane:/signin?error=cancelled&state=…` | Back to the sign-in screen |

The app ignores a return with another state, or when no sign-in is running. It only sends the code to the panel it opened.

## Afterwards

The session is stored and ends as today: 12 hours, password reset, suspension, sign-out. The account name comes from the answer. Adding a second panel or signing in again after the session ended uses the same steps.

## Older versions

| App | Panel | Result |
|---|---|---|
| New | Old | Password form |
| Old | New, account without 2FA | As today |
| Old | New, account with 2FA | "Invalid credentials". The release notes and the settings page say to update the app first |

## Certificates

Release builds trust only certificates the phone trusts, and so does the browser. The test (edge) build can trust a panel's own certificate; the browser then shows its usual warning.

## Changes in the `mobile` repository

- `mobile.fig` first, then `lib/features/signin/`; the password form stays for older panels.
- Android: the return activity with the scheme `io.gameplane.gameplane`. iOS: nothing to declare.
- `specs.md` there, and its line that the app offers no SSO.
