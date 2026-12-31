# OIDC provider setup

Gameplane supports OpenID Connect (OIDC) for single sign-on. Providers are managed dynamically through the dashboard and applied without restart.

## Prerequisites

Before adding a provider, set **Panel settings → General → External URL** to your public dashboard hostname (e.g. `https://gameplane.example.com`). The API refuses to build providers without it — the redirect/callback URL is derived from this setting.

The issuer must be an `https://` URL, and so must the authorization and token endpoints it advertises: the client secret is sent to the token endpoint. An `http://` issuer is refused, from the dashboard and from `api.oidc.issuer`; there is no opt-in. An in-cluster IdP (Keycloak, Authentik) must serve TLS; if its certificate comes from your own CA, set `api.trustedCA.configMapName` (see [URLs that carry credentials](security.md#urls-that-carry-credentials)).

## Adding a provider

**Panel settings → Authentication → Add provider**

Fill in:
- **Issuer URL**: the identity provider's issuer, without the `/.well-known/openid-configuration` suffix
- **Client ID**: the public identifier from your IdP
- **Client Secret** is stored in the API credentials namespace or the standalone installation's encrypted credential store.
- **Display name** (optional): login button text; defaults to the provider name

Only a primary panel administrator can change sign-in settings. The callback URL is automatically set to `{External URL}/auth/oidc/{provider-name}/callback`.

For GitOps, give each provider its own Secret labelled `gameplane.local/auth-provider=true` with the `clientSecret` key. Set the provider's `configRef` to that Secret and rotate it at its source. A panel-managed credential has the name `gameplane-auth-<name>` and the additional label `gameplane.local/managed-by=gameplane-api`. The panel refuses to adopt an external Secret at that name. See [Dashboard-managed providers](security.md#dashboard-managed-providers).

Changing the issuer or client ID also changes who receives the credential. Use **Add provider** with a new provider name, a distinct Secret reference and a fresh client secret. Register the new callback, test sign-in and role mapping in a separate browser session, then retire the previous provider. The API rejects a change of recipient that reuses the old credential reference. Keep a working local administrator while testing.

Each login runs this authorization-code sequence:

```mermaid
sequenceDiagram
  autonumber
  participant B as Browser
  participant A as API (/auth/oidc/NAME)
  participant I as Identity provider
  B->>A: GET /start
  A-->>B: 302 to IdP, sets state and nonce cookies (HttpOnly, Secure)
  B->>I: Authorize with state and nonce
  I-->>B: 302 to /callback with code and state
  B->>A: GET /callback, with state and nonce cookies
  A->>A: Compare state with state cookie, 400 on mismatch
  A->>I: Exchange code for tokens
  I-->>A: id_token
  A->>A: Verify id_token signature, check nonce cookie
  A->>A: Read groups claim, take the first matching role rule
  A->>A: Create or update user by issuer and subject (a hand-set role is kept), audit the role decision, 403 on refusal
  A-->>B: Set session and CSRF cookies, 302 to /
```

The provider configured through Helm values does not use the callback URL above: it uses `api.oidc.redirectURL`. Set that to `{External URL}/auth/oidc/callback` and register the same URL at your identity provider.

**Note**: The Helm-flag single OIDC provider supports group→role mapping via Helm values `api.oidc.groupsClaim` and `api.oidc.roleMappings.{admin,operator,viewer}` (or CLI flags `--oidc-groups-claim` and `--oidc-role-mapping-{admin,operator,viewer}`) (since v0.3.0). See "Role Mapping at Install Time (No Bootstrap-Admin Required)" below for setup details and worked examples. <!-- doc-versions: historical -->

## Provider guides

### Keycloak

1. Log in to your Keycloak realm as an admin.

2. **Create a realm client**:
   - Clients → Create client
   - Client type: OpenID Connect
   - Client ID: (choose one, e.g. `gameplane`)
   - Next → Standard flow enabled → Save

3. **Configure the client**:
   - In the client's Access settings:
     - Root URL: leave blank (Keycloak doesn't enforce this for OIDC)
     - Valid Redirect URIs: add `https://gameplane.example.com/auth/oidc/keycloak/callback`
     - Web Origins: add `https://gameplane.example.com`
     - Save

4. **Get credentials**:
   - Credentials tab → copy the Client Secret

5. **Find the issuer URL**:
   - Realm settings → Endpoints → OpenID Endpoint Configuration
   - Copy the URL without the `/.well-known/openid-configuration` suffix
   - Example: `https://keycloak.example.com/realms/master`

6. **Expose groups** (optional, for role mapping from v0.2.0-beta.6+): <!-- doc-versions: historical -->
   - Client scopes → Add builtin mapper → Group Membership
   - Token Mapper Type: Group Membership
   - Full group path: OFF (so claims use short group names, not `/root/group`)
   - Add to ID Token: ON

7. **In Gameplane**, set:
   - Issuer: `https://keycloak.example.com/realms/master` (from step 5)
   - Client ID: `gameplane`
   - Client Secret: (from step 4)

### Authentik

1. Log in to your Authentik instance as an admin.

2. **Create an OAuth2/OpenID provider**:
   - Applications → Providers → Create → OpenID Provider / Generic OAuth
   - Name: `gameplane` (or your choice)

3. **Configure the provider**:
   - Authorization flow: select a default OAuth2 authorization flow (usually the built-in one)
   - Save — Authentik generates a Client ID and Client Secret

4. **Get credentials**:
   - Copy the Client ID and Client Secret from the provider page

5. **Find the issuer URL**:
   - Settings → System → Tenant settings
   - Copy the Tenant Domain (e.g. `https://authentik.example.com`)
   - Issuer URL is: `https://authentik.example.com/application/o/<provider-slug>/`
   - The slug is shown on the provider's overview page

6. **Create an application** (binds the provider to your dashboard):
   - Applications → Applications → Create
   - Name: `gameplane`
   - Provider: select the provider you just created
   - Redirect URIs: add `https://gameplane.example.com/auth/oidc/authentik/callback`
   - Save

7. **Groups are included by default**:
   - Authentik's OIDC profile scope automatically returns `groups` in the ID token
   - From v0.2.0-beta.6+, these can be mapped to Gameplane roles via Authentication settings <!-- doc-versions: historical -->

8. **In Gameplane**, set:
   - Issuer: `https://authentik.example.com/application/o/<slug>/`
   - Client ID: (from step 4)
   - Client Secret: (from step 4)

### Google

1. Go to [Google Cloud Console](https://console.cloud.google.com).

2. **Create an OAuth client**:
   - Select your project (create one if needed)
   - APIs & Services → Credentials → Create Credentials → OAuth client ID
   - Application type: Web application

3. **Configure the client**:
   - Authorized JavaScript origins: add `https://gameplane.example.com`
   - Authorized redirect URIs: add `https://gameplane.example.com/auth/oidc/google/callback`
   - Create

4. **Get credentials**:
   - Copy the Client ID and Client Secret

5. **In Gameplane**, set:
   - Issuer: `https://accounts.google.com`
   - Client ID: (from step 4)
   - Client Secret: (from step 4)

**Note**: Google does not issue a `groups` claim for free tier accounts. If you need group-based role mapping, you must set up [Workspace Directory API](https://developers.google.com/workspace/directory/v1) and use a custom identity provider configuration (not a standard OIDC setup). Without groups no rule can match, so set the fallback role: `viewer` lets every account that Google accepts sign in with read access. Do that only when the OAuth consent screen's user type is **Internal** (your Workspace only); with **External**, any Google account that the app accepts would get in.

### Okta

1. Log in to your Okta admin console.

2. **Create an OIDC application**:
   - Applications → Applications → Create App Integration
   - Sign-in method: OIDC - OpenID Connect
   - Application type: Web Application
   - Next

3. **Configure the application**:
   - App name: (choose one, e.g. `gameplane`)
   - Grant type: Authorization Code
   - Sign-in redirect URIs: `https://gameplane.example.com/auth/oidc/callback` (the Helm provider's callback, used in step 7)
   - Sign-out redirect URIs: `https://gameplane.example.com/auth/logout` (optional)
   - Save

4. **Get credentials**:
   - Copy the Client ID and Client Secret from the application settings

5. **Find the issuer URL**:
   - In the app's General tab, scroll to the OIDC section
   - Copy the Okta domain (e.g., `https://dev-123456.okta.com`)
   - Issuer URL is: `https://dev-123456.okta.com` (without `/oauth2/default`, Gameplane will discover the endpoint)

6. **Configure groups/roles claim**:
   - By default, Okta includes group names in the `groups` claim in the ID token
   - Consult Okta's current documentation to verify or customize the claim name and ensure it is emitted in the ID token
   - If you have custom role/group claims with a different name (e.g., `roles`, `departments`), note their exact name for Gameplane's `groupsClaim` setting

7. **In Gameplane** (via Helm values):
   - Issuer: `https://dev-123456.okta.com`
   - Client ID: (from step 4)
   - Client Secret: (from step 4)
   - Groups claim (Helm key `api.oidc.groupsClaim`): `groups` (Okta's default) or your custom claim name
   - Role mappings (Helm keys `api.oidc.roleMappings.*`): map Okta group names to dashboard roles

**Example Helm values** (Okta with groups):
```yaml
api:
  oidc:
    enabled: true
    issuer: "https://dev-123456.okta.com"
    clientID: "0oa123abc..."
    clientSecretRef:
      name: "okta-oidc-secret"
      key: "clientSecret"
    redirectURL: "https://gameplane.example.com/auth/oidc/callback"
    displayName: "Okta"
    groupsClaim: "groups"
    roleMappings:
      admin:
        - "gameplane-admins"
        - "infrastructure-team"
      operator:
        - "gameplane-operators"
      viewer:
        - "gameplane-viewers"
    defaultRole: "viewer"
```

### Azure AD (Entra ID)

1. Log in to [Azure Portal](https://portal.azure.com) → Azure Active Directory.

2. **Register an application**:
   - App registrations → New registration
   - Name: (choose one, e.g. `gameplane`)
   - Supported account types: (choose based on your org; typically "Accounts in this organizational directory only")
   - Redirect URI:
     - Platform: Web
     - URI: `https://gameplane.example.com/auth/oidc/callback` (the Helm provider's callback, used in step 7)
   - Register

3. **Get credentials**:
   - Copy the Application (client) ID and Directory (tenant) ID from the Overview page
   - Certificates & secrets → New client secret
   - Copy the client secret value (not the secret ID)

4. **Find the issuer URL**:
   - Endpoints → OpenID Connect metadata document
   - Extract the issuer from that URL (usually `https://login.microsoftonline.com/{tenant-id}/v2.0`)
   - Or construct it as: `https://login.microsoftonline.com/{tenant-id}/v2.0` (with your Directory ID from step 3)

5. **Configure groups claim** (CRITICAL for Azure AD):
   - **Azure AD does NOT emit group names by default** — you must explicitly configure it
   - Consult Azure AD's current documentation on how to enable group claims in your tenant's token configuration
   - When configuring, choose to emit either "Group ID" (stable identifiers) or "Group display name" (readable names), then map by whichever you chose in Gameplane's role mappings
   - Note the exact claim name your configuration emits (typically `roles`, but verify in your tenant)

6. **Get group IDs or names**:
   - After enabling groups, find the Azure AD group you want to map
   - Depending on what you selected in step 5:
     - If "Group ID": copy the Object ID
     - If "Group display name": copy the Display Name (e.g., `gameplane-admins`)
   - Note these values for Gameplane role mappings

7. **In Gameplane** (via Helm values):
   - Issuer: `https://login.microsoftonline.com/{tenant-id}/v2.0` (with your Directory ID)
   - Client ID: (from step 3)
   - Client Secret: (from step 3)
   - Groups claim (Helm key `api.oidc.groupsClaim`): Azure AD's default is `roles`, but verify the exact claim name in your tenant's token configuration (it is configurable)
   - Role mappings (Helm keys `api.oidc.roleMappings.*`): map Azure AD group IDs or display names (whichever you chose in step 5) to dashboard roles

**Example Helm values** (Azure AD with group display names):
```yaml
api:
  oidc:
    enabled: true
    issuer: "https://login.microsoftonline.com/12345678-1234-1234-1234-123456789012/v2.0"
    clientID: "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
    clientSecretRef:
      name: "azuread-oidc-secret"
      key: "clientSecret"
    redirectURL: "https://gameplane.example.com/auth/oidc/callback"
    displayName: "Azure AD"
    groupsClaim: "roles"
    roleMappings:
      admin:
        - "gameplane-admins"
        - "Platform Engineering"
      operator:
        - "gameplane-operators"
      viewer:
        - "All Users"
    defaultRole: "viewer"
```

## Skipping the Login Page

When one SSO provider is the only way to sign in, the login page has nothing to ask. Opening the dashboard then goes straight to that provider, with no **Continue with …** click. This applies when **all** of these are true:

- local accounts are turned off (**Panel settings → Authentication**)
- exactly one SSO provider is enabled, from the dashboard or from Helm (the `helm` provider counts)
- `api.oidc.autoRedirect` is `true`, the default

With local accounts on, or with two or more SSO providers, the login page shows as before.

**Turn it off** for the whole install to always show the login page:

```yaml
api:
  oidc:
    autoRedirect: false
```

This value works on its own: it also applies when `api.oidc.enabled` is `false` and the provider was added in the dashboard. Outside Helm, start the API with `--oidc-auto-redirect=false` or set `GAMEPLANE_OIDC_AUTO_REDIRECT=false`.

**Signing out** goes to `/login?signed-out`, which always shows the login page. Without that, the provider would sign the user straight back in: signing out of Gameplane does not end the session at the identity provider. On a shared computer, sign out there too. An expired Gameplane session does redirect, so people whose provider session is still open continue without a click.

**If sign-in fails**, the browser stops on an error message; it does not go back to the login page and try again. To reach the login page without being redirected, open `https://gameplane.example.com/login?signed-out`. If the provider itself is broken, turn local accounts back on with the [break-glass command](security.md#lockout-guard-and-break-glass). That makes two sign-in methods, so the redirect stops at once.

## SSO Group Role Rules

A provider maps IdP groups to Gameplane roles with an **ordered list of rules**. Each rule says "members of group X get role Y".

- **Any role.** A rule can name any role that exists, built-in (`admin`, `operator`, `viewer`) or custom (for example `login-only`).
- **First match wins.** Gameplane checks the rules from the top. The first rule whose group the user is in decides the role. List order decides, not privilege: a `viewer` rule above an `admin` rule gives viewer to members of both groups.
- **Exact match.** Group names are matched exactly and case-sensitively against the groups claim (`api.oidc.groupsClaim`, default `groups`). Spaces and punctuation are allowed.
- **Fallback.** If no rule matches, the provider's `defaultRole` applies. It can be `""` (viewer when the provider has rules, see **Mapping off** when it has none), `deny` (refuse the sign-in), or any role that exists.
- **Duplicate groups.** If the same group appears in two rules, the later rule never matches for that group. The dashboard warns about this.
- **Missing roles.** The dashboard refuses to save a rule, fallback or Helm override that names a role that does not exist, and refuses to delete a role that any of them uses. A Helm value with a typo is checked at sign-in instead: see [Role source and sign-in](#role-source-and-sign-in).
- **Mapping off.** A provider with no rules and no old-form mappings refuses new users unless its `defaultRole` names a role; that role is then given to **every** account of the provider that signs in. Existing users keep signing in with the role they have, and sign-in never changes it.

### Old Keys Still Work

The old per-role keys (`roleMappings` with `admin`, `operator` and `viewer` lists) keep working. Gameplane reads them as rules in the order admin, then operator, then viewer. Existing installs keep the same access after an upgrade: the first sign-in after the upgrade gives the same role as before.

Do not set both forms on the same provider. Setting `roleRules` together with `roleMappings` is refused: the dashboard will not save it, the Helm chart fails to render, and the API exits at startup if it receives both.

### Authentik Example

Authentik sends the group names in the `groups` claim. Suppose you want:
- members of `sys-admin` to get the `admin` role
- members of `gameplane login only` to get the custom `login-only` role
- everyone else to be refused

Create the `login-only` role first (Users & RBAC → Panel Roles), then set the rules in the Authentik provider. Helm values:

```yaml
api:
  oidc:
    enabled: true
    issuer: "https://auth.example/application/o/gameplane/"
    clientID: "gameplane"
    groupsClaim: "groups"
    defaultRole: "deny"
    roleRules:
      - group: "sys-admin"
        role: "admin"
      - group: "gameplane login only"
        role: "login-only"
```

With these rules, a user in `sys-admin` and `gameplane login only` gets `admin`, because that rule is first. A user only in `gameplane login only` gets `login-only`. A user in neither group cannot sign in.

Helm passes the rules as one JSON flag, `--oidc-role-rules`, so group names with spaces or commas are kept as written.

### Role Source and Sign-In

Gameplane records, for each user, who set their current role:

| Role source | Badge | Meaning |
|-------------|-------|---------|
| `sso` | From SSO | The rules set the role. Each sign-in applies the rule result, including demotion when the user leaves a group. |
| `sso_pending` | From SSO (applies at next sign-in) | An admin returned the user to SSO control. The role stays the same until the user's next sign-in, which applies the rule result. |
| `manual` | Set by hand | An admin set the role on the Users page. Sign-in never changes this role. |

Rules for each sign-in of an SSO user:

- **New user:** gets the matched role and source `sso`. If the result is a refusal (fallback `deny`, or a role that no longer exists), no user is created.
- **`sso` or `sso_pending` user:** gets the matched role. If the result is a refusal, the user is refused and their role is not changed.
- **Active `manual` user.** A hand-set role survives a different rule result, including fallback `deny`. The audit log records the difference. Suspension and pending invitation setup still prevent sign-in.
- **Last administrator.** A verified rule that demotes an SSO-managed primary `admin` takes effect even if this leaves no administrator. Keep a separate local administrator or use [bootstrap recovery](security.md#lockout-guard-and-break-glass).
- **Delegated manager.** A demotion that would remove the last assigned or usable delegated user manager is skipped when their current role is not `admin`.

When an upgrade adds this feature, users linked to an SSO account start as `sso`, and all other users start as `manual`. No role changes during the upgrade.

### Return to SSO Control

Anyone authorized to assign roles for an SSO-linked account can return it to SSO control. This includes their own account if they can manage its current role.

1. Open **Users & RBAC** and find the user. Users linked to SSO show their role source.
2. Choose **Return to SSO control**.
3. The user keeps their current role and shows **From SSO (applies at next sign-in)**.
4. At the next successful SSO sign-in, Gameplane applies the mapped role.

Returning control to SSO leaves the current role and active sessions in place. Once control returns to SSO, the next successful SSO sign-in can reverse a manual demotion. To lower the role permanently, first check the other matching rules and the fallback role. Then change the user's group membership at the identity provider or adjust the applicable role mapping.

Setting a role by hand and returning a user to SSO control are both written to the audit log. Local (password) users do not show a role source and cannot be returned to SSO control.

### Dashboard Rule Editor

The Authentication page edits the rule list as an ordered list: add, remove, reorder, and pick the role from the existing roles. Saving a rule list in the dashboard replaces the old per-role form for that provider. For the Helm provider, the dashboard override replaces the whole Helm rule list and fallback; **Reset to Helm default** removes the override.

### Audit Log Reasons

An SSO sign-in with mapping on writes one audit event when it changes, keeps or refuses a role. A sign-in whose rule result equals the stored role writes no event, except when it moves an `sso_pending` user to `sso` (`result=unchanged`). The reason has this form:

```
oidc role decision: provider=<name> rule=<n|default|none> group=<group|-> role=<role|deny> source=<sso|sso_pending|manual|new> result=<result>
```

| `result` | Meaning | HTTP status |
|----------|---------|-------------|
| `applied` | New user created, or the SSO user's role changed | 200 |
| `unchanged` | `sso_pending` user whose role already matched the rule result; the source becomes `sso` | 200 |
| `kept_manual` | Hand-set user; the rule result differs from the stored role, so it was not applied | 200 |
| `admitted_manual` | Hand-set user let in although the rule result was a refusal | 200 |
| `guard_last_manager` | A delegated manager kept their role to preserve user management | 200 |
| `refused_suspended` | The account is suspended | 403 |
| `refused_pending` | Invitation setup is incomplete | 403 |
| `refused_deny` | No rule matched and the fallback is `deny`, or a new user signed in through a provider with no rules and no fallback role (`rule=none`) | 403 |
| `refused_missing_role` | The matched rule or fallback names a role that does not exist | 403 |

`rule=` is the 1-based position of the matched rule. A refused sign-in gets the same generic 403 as any other refused sign-in. The page does not say why.

### Helm Values

```yaml
api:
  oidc:
    defaultRole: ""          # "", deny, or any role name
    roleRules:
      - group: "sys-admin"
        role: "admin"
      - group: "gameplane login only"
        role: "login-only"
    roleMappings: {}         # old form; must stay empty when roleRules is set
```

- `api.oidc.roleRules` is the ordered rule list for the Helm provider.
- `api.oidc.defaultRole` accepts `""`, `deny`, or any role name. With no rules, `""` refuses new users. A role name that does not exist is refused at sign-in, not at install time.
- The old `api.oidc.roleMappings` keys still work for one release. Setting both forms fails the chart render.

## Role Mapping at Install Time (No Bootstrap-Admin Required)

With Helm values configured, you can deploy Gameplane with OIDC and role mappings enabled *without* running the `bootstrap-admin` command. The first user to log in will receive their role based on their IdP group membership, with no manual admin step required.

### Worked Example: OIDC-Only Install with Keycloak

Suppose you have a Keycloak realm with groups:
- `gameplane-admins` (infrastructure team)
- `gameplane-operators` (on-call support)
- `gameplane-viewers` (read-only access)

**1. Configure Keycloak groups claim** (already covered in the Keycloak section above):
   - Add the Group Membership mapper to your client scope
   - Ensure "Add to ID Token" is ON

**2. Deploy Gameplane with Helm values**:

In the Keycloak client, add `https://gameplane.example.com/auth/oidc/callback` to Valid Redirect URIs: the Helm provider uses this callback.

For this checkout, use the `registry` and `tag` from the
[source checkout instructions](install.md#install-from-a-source-checkout).

```bash
helm install gameplane ./charts/gameplane \
  --namespace gameplane-system --create-namespace \
  --set-string "image.registry=$registry" --set-string "image.tag=$tag" \
  --set api.oidc.enabled=true \
  --set api.oidc.issuer="https://keycloak.example.com/realms/master" \
  --set api.oidc.clientID="gameplane" \
  --set api.oidc.clientSecretRef.name="keycloak-oidc-secret" \
  --set api.oidc.clientSecretRef.key="clientSecret" \
  --set api.oidc.redirectURL="https://gameplane.example.com/auth/oidc/callback" \
  --set api.oidc.displayName="Keycloak" \
  --set api.oidc.groupsClaim="groups" \
  --set 'api.oidc.roleMappings.admin={gameplane-admins}' \
  --set 'api.oidc.roleMappings.operator={gameplane-operators}' \
  --set 'api.oidc.roleMappings.viewer={gameplane-viewers}' \
  --set api.oidc.defaultRole="viewer"
```

Or in `values.yaml`:
```yaml
api:
  oidc:
    enabled: true
    issuer: "https://keycloak.example.com/realms/master"
    clientID: "gameplane"
    clientSecretRef:
      name: "keycloak-oidc-secret"
      key: "clientSecret"
    redirectURL: "https://gameplane.example.com/auth/oidc/callback"
    displayName: "Keycloak"
    groupsClaim: "groups"
    roleMappings:
      admin:
        - "gameplane-admins"
      operator:
        - "gameplane-operators"
      viewer:
        - "gameplane-viewers"
    defaultRole: "viewer"
```

**3. First user login**:
   - Navigate to the Gameplane dashboard login page
   - Click the Keycloak login button
   - Log in with a Keycloak account that belongs to the `gameplane-admins` group
   - Upon successful login, the user is created in Gameplane with the **admin role** — no additional step needed
   - The user can immediately access all admin features

**4. No bootstrap-admin needed**:
   - Because role mappings are configured, every user receives their role on first login based on their group membership
   - The `bootstrap-admin` command is optional — use it only if you need to create a local password account as a break-glass mechanism

**5. Subsequent login role re-evaluation**:
   - If a user's group membership changes in Keycloak (e.g., promoted to `gameplane-admins`), their Gameplane role is re-evaluated and updated on their next login
   - The dashboard shows their new role immediately after login

### User Behavior Without a Group Match

If a user logs in and their IdP groups do not match any configured mapping (or the groups claim is absent from their token):
- The user receives the role specified by `api.oidc.defaultRole` (default: `viewer` when role rules exist; with no rules a new user is refused)
- If `defaultRole` is set to `"deny"`, the login is rejected and the user is not created
- Once logged in, an admin can manually promote the user via the Users page (sidebar: Users & RBAC) if needed

The role is chosen in this order (the old per-role `roleMappings` form is read as rules in admin, operator, viewer order; see [SSO Group Role Rules](#sso-group-role-rules)):

```mermaid
flowchart TD
  A["Groups from groupsClaim"] --> B{"Role rules configured?"}
  B -- no --> E{"Existing user?"}
  E -- yes --> K["Keeps their role"]
  E -- no --> D{"defaultRole names a role?"}
  D -- no --> R
  D -- yes --> G
  B -- yes --> C{"First rule, top down, whose group the user is in"}
  C -- found --> RR["That rule's role"]
  C -- none --> F{"defaultRole"}
  F -- "deny" --> R["Login refused"]
  F -- "empty" --> V2["viewer"]
  F -- "role name" --> G["defaultRole value"]
  RR --> X{"Role exists?"}
  G --> X
  X -- no --> R2["Login refused"]
  X -- yes --> S["Applied, unless the user's role was set by hand"]
```

A user whose role was set by hand (role source `manual`) always signs in with that role, even when the result above is a refusal; see [Role Source and Sign-In](#role-source-and-sign-in).

**Note**: For the Helm provider, `groupsClaim` is a **Helm-only setting** — it is set at install time via Helm values and cannot be changed from the dashboard. The dashboard can override the role rules (`helmOverride.roleRules`, or the old per-role `roleMappings`) and the fallback (`helmOverride.defaultRole`); see [SSO Group Role Rules](#sso-group-role-rules).

## Managing Role Mappings from the Dashboard

Once a Gameplane instance is running with Helm-seeded role mappings, admins can override the Helm role rules and fallback directly from the dashboard — **no Helm upgrade or API restart required**. Changes take effect on the next OIDC login for that user.

### Override a Role's Group Mapping

1. Navigate to **Panel settings → Authentication**

2. Locate the Helm-configured provider section (displayed as read-only)

3. Find the role rule override card under the Helm-seeded provider. Before an override it shows the Helm rules and fallback read-only, with an **Override** button.

4. Click **Override**. The card fills the ordered rule editor and fallback with the Helm values. Add, remove or reorder rules (each rule is a group and a role) and set the fallback.

5. Click **Save role rules**.

The override takes effect immediately on the very next OIDC login — no API restart, no `helm upgrade`, no redeployment. Users who already hold that role keep it on their current session; users on new logins are assigned roles based on the updated mapping.

### Reset a Role Back to Its Helm Default

If you've overridden the Helm rules and want to restore the Helm-seeded rules and fallback:

1. Navigate to **Panel settings → Authentication**

2. On the override card, click **Reset to Helm default**. This changes only the draft.

3. Click **Save role rules**.

The Helm rules and fallback apply from the next sign-in. Users already signed in keep their current role until their next sign-in.

### Precedence: Most-Privileged Match Wins (Per-Role Form Only)

This applies to the older per-role form (`roleMappings` with admin, operator and viewer lists). Gameplane matches a user's IdP groups against each role's group list in a priority order: **admin > operator > viewer**. The user receives the most privileged matching role.

Providers that use `roleRules` do not use this order. They use the first matching rule instead; see [SSO Group Role Rules](#sso-group-role-rules).

**Scenario**: Suppose you have:
- Helm-seeded admin groups: `gameplane-admins`
- Helm-seeded operator groups: `gameplane-operators`
- DB override for viewer groups: `dev-team`

A user in both `gameplane-admins` (admin, Helm-seeded) and `dev-team` (viewer, DB-overridden) receives the **admin role** — the override for viewer does not prevent the match against the Helm-seeded admin list. This is by design: admin overrides don't restrict higher-privilege roles.

## Troubleshooting

| Issue | Check |
|-------|-------|
| Sign-in with the provider is missing or fails at the start | **Wrong issuer URL or TLS failure.** Verify the exact issuer URL in your IdP's OIDC endpoints, including trailing slash if present. Test locally: `curl https://issuer/.well-known/openid-configuration`. If the IdP uses a private CA, put the CA certificate in a ConfigMap and set `api.trustedCA.configMapName`. An `http://` issuer is refused: the API logs `oidc disabled` (Helm flags) or the provider's sign-in fails with the generic error (dashboard), and `helm upgrade` fails on an `http://` `api.oidc.issuer`. |
| "redirect_uri mismatch" at login | **External URL changed after registering the app.** If you set a new `External URL` in Panel settings, update the redirect URI in your IdP's client config to match `{new-url}/auth/oidc/{provider-name}/callback`. |
| "state mismatch" or "nonce mismatch" (login error) | **Cookies blocked or expired.** Ensure your browser accepts the `gameplane_oidc_state` and `gameplane_oidc_nonce` cookies and that you finish signing in within 5 minutes. Check browser DevTools → Network/Cookies for blocked third-party cookies if in an iframe. |
| New users are refused ("login not permitted") while existing users still sign in | **The provider has no role rules and no fallback role.** Add role rules, or set the provider's fallback role (`api.oidc.defaultRole` for Helm) to the role every account of the provider should get. The audit log shows `rule=none … result=refused_deny`. |
| Login succeeds but user is stuck at viewer role | **The user got the fallback role.** An admin must promote them on the Users page (sidebar: Users & RBAC). From v0.2.0-beta.6+, group claims can map to roles automatically; check Authentication settings for the provider's role rules. <!-- doc-versions: historical --> |
| Login succeeds but role did not update when groups changed at IdP | Check the role source. For a hand-set role, see [Return to SSO Control](#return-to-sso-control). For a delegated user manager, check the audit log for `result=guard_last_manager`. Give another active account user management authority before trying again. A verified demotion from primary `admin` always applies to an SSO-managed account. |
| User created in one IdP logs in as a different account after linking IdP accounts | **Account linking is by OIDC identity, not email.** OIDC identities are permanently linked to Gameplane accounts by (issuer, subject) — the combination of your identity provider and the user's subject claim (a unique per-provider identifier, not email). If a user's email address or display name changes at the IdP, they will still log in as the same Gameplane account. However, if you add a different IdP or reconfigure an existing one to use a different subject attribute, that user will be treated as a new person on first login with the new issuer/subject pair. To prevent duplicate accounts, ensure your IdP subject claim is stable and won't change if you reconfigure the provider. |
| The login page never shows, and the provider refuses the sign-in or is down | **The only provider is opened automatically.** Open `/login?signed-out` to see the login page. To get in without the provider, or to turn the redirect off, see [Skipping the login page](#skipping-the-login-page). |
| Provider missing or unable to sign in | Verify that the provider is enabled and that its dedicated Secret has the configured name, the `gameplane.local/auth-provider=true` label and a nonempty `clientSecret`. Check the API credentials namespace, conflicting service labels and any change of issuer or client ID. Restore an external credential at its source. |
