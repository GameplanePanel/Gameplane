# JWT authentication

If an identity-aware proxy already guards your panel, people sign in twice: once at the proxy and once at Gameplane. With JWT authentication, Gameplane accepts the proxy's sign-in. There is no login page and no redirect.

The proxy adds a signed token (a JWT) to every request it lets through. Gameplane verifies it and starts a normal session. This works with any proxy that signs its tokens and publishes its keys, such as Cloudflare Access or Google IAP. A proxy that only sends a plain username header is not supported, because anyone who can reach the panel could forge it.

JWT authentication is separate from [OIDC](oidc.md). It can be the [only sign-in method](#use-only-jwt), or work next to the others.

## Cloudflare Access

You need a self-hosted Access application in front of the panel. Copy its **Application Audience (AUD) Tag** from the application's settings, then set:

```yaml
api:
  jwt:
    enabled: true
    header: Cf-Access-Jwt-Assertion
    issuer: https://<team>.cloudflareaccess.com
    audience: <AUD tag>
    jwksURL: https://<team>.cloudflareaccess.com/cdn-cgi/access/certs
    logoutURL: /cdn-cgi/access/logout
    groupsClaim: email
    defaultRole: deny
    roleRules:
      - group: admin@example.com
        role: admin
```

Access does not put group names in the token by default, so this example matches people by `email`.

## Google IAP

```yaml
api:
  jwt:
    enabled: true
    header: X-Goog-IAP-JWT-Assertion
    issuer: https://cloud.google.com/iap
    audience: /projects/<project number>/global/backendServices/<service ID>
    jwksURL: https://www.gstatic.com/iap/verify/public_key-jwk
    logoutURL: /?gcp-iap-mode=CLEAR_LOGIN_COOKIE
    groupsClaim: email
    defaultRole: deny
    roleRules:
      - group: admin@example.com
        role: admin
```

## Use only JWT

1. Turn on `api.jwt`. Open the panel through the proxy in a private browser window, so that no earlier session is used, and check that this account is an administrator.
2. Remove `api.oidc` from your Helm values, or set `api.oidc.enabled: false`.
3. In **Admin Settings → Authentication**, turn off local accounts and any other provider.

The proxy's token is then the only way to sign in. Gameplane refuses step 3 unless an administrator can still sign in.

If you later turn off `api.jwt` or lose access to the proxy, [`bootstrap-admin --enable-local-login`](security.md#lockout-guard-and-break-glass) turns local accounts back on.

## Settings

| Value | Meaning |
|---|---|
| `header` | Request header that carries the token |
| `issuer` | Must equal the token's `iss` claim |
| `audience` | Must be one of the token's `aud` values. It ties the token to this panel, so a token for another app behind the same proxy is refused |
| `jwksURL` | `https://` URL of the proxy's public keys |
| `logoutURL` | Page that ends the proxy's session: a path on the panel's host, or an `https://` URL |
| `displayName` | Label of the button on the login page. Default `Single sign-on` |
| `groupsClaim` | Top-level claim that the role rules match. Default `groups` |
| `roleRules`, `defaultRole` | Which role each person gets. They work as they do for [OIDC](oidc.md#sso-group-role-rules) |

The first five are required. The API does not start with a value that cannot work.

## What to expect

- **Accounts.** The first sign-in creates an account, identified by the token's issuer and subject. Gameplane never links accounts by email address, so someone who used a password before gets a second account. So does someone who used OIDC, unless the proxy's tokens have the same issuer and subject.
- **Roles.** The rules run at each sign-in. A role you set by hand is kept.
- **Signing out** ends both sessions, at Gameplane and at the proxy, because the proxy would otherwise sign the person straight back in. After a password or OIDC sign-in, it ends only the Gameplane session.
- **Switching accounts at the proxy** also switches the account in Gameplane, unless you signed in there with a password or OIDC.
- **Someone with no role** sees "Access denied" instead of the dashboard.
- **A missing or invalid token** leads to the login page if there is no session yet. Requests that bypass the proxy have no token, so they need another sign-in method. The token is only needed to sign in: a session that has started stays valid without it until it expires.
- **Service tokens** cannot sign in, because they do not name a person. Use an [MCP token](mcp-tokens.md) for automation.

## Troubleshooting

If the login page still appears, look for `jwt sign-in` in the API log. It says which check failed, for example a different issuer or audience. If there is no such line, the token did not arrive: check `header`, and that the request went through the proxy.
