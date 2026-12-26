# Security

## Threat model

Gameplane's dashboard is deliberately internet-exposed — that's the whole
point. Assume:

- the login page is enumerable by any scanner,
- cluster-internal attackers may land a pod in `gameplane-games` via a
  compromised game image (Minecraft plugins, Valheim mods, etc.),
- the game pods themselves should be treated as low-trust,
- a dashboard user with only `servers:read` must not be able to read game passwords (RCON, admin or server passwords) out of a GameServer,
- a usage-telemetry receiver is reachable by anyone on the internet, so it must stay safe when fed hostile or invented reports, and must never reveal figures to an unauthenticated viewer (see [Telemetry](#telemetry)).

The main trust boundaries, and the outbound dials that pass a dial-time address guard, are:

```mermaid
flowchart LR
  subgraph Internet["Untrusted"]
    Browser["Dashboard user browser"]
    Players["Scanners and game players"]
    Hosts["Mod download hosts"]
    Steam["api.steampowered.com"]
    Sinks["Notification sinks (HTTP, SMTP)"]
    Sources["Module sources (git, http, OCI)"]
  end
  subgraph Cluster["Gameplane cluster"]
    Ingress["Ingress and web (nginx)"]
    API["API (chi gateway)"]
    Operator["Operator (controller-runtime)"]
    K8s["Kubernetes API server"]
    subgraph Game["Game pod (low-trust)"]
      Agent["Agent sidecar :8090"]
      Server["Game process"]
    end
  end
  Browser -->|"HTTPS, session cookie and CSRF header"| Ingress
  Ingress -->|"mTLS, web's certificate"| API
  Players -->|"advertised ports only (NetworkPolicy)"| Server
  API -->|"ServiceAccount, Kubernetes RBAC"| K8s
  Operator -->|"reconciles CRDs"| K8s
  API -->|"mTLS client cert"| Agent
  Operator -->|"mTLS, install CA"| Agent
  Agent -->|"IsPublic guard"| Hosts
  API -->|"IsPublic guard"| Steam
  API -->|"IsAllowed guard"| Sinks
  Operator -->|"IsAllowed guard"| Sources
```

## Authentication

### Snapshot data and namespace storage trust

Creating or changing a GameServer's `spec.storage.dataSource` through the API
requires both `servers:write` and `backups:restore` in that cluster and namespace.
The API checks that the named VolumeSnapshot has a Backup controller owner whose
UID matches the live Backup in the same namespace. Imported snapshots, orphaned
snapshots and references to replaced Backup objects are rejected, including for
administrators. Removing the source also requires both permissions; editing
other fields while retaining an unchanged source does not.

Direct Kubernetes CRD writers bypass this API gate and are trusted over the
namespace's storage. Kubernetes PVC data sources are name references, so those
writers must also be trusted not to replace a checked snapshot before PVC
provisioning. Use separate namespaces for mutually untrusted storage tenants.
Existing remote-cluster kubeconfigs and manually maintained API Roles need
`get` on `snapshot.storage.k8s.io/volumesnapshots` in each managed namespace;
the chart grants this only in its configured games namespace. The operator's
Restore workflow continues to create its data source directly.

Agent and capture-sidecar control traffic uses mTLS with TLS 1.3 and a verified
client certificate (see [Between Gameplane's parts](#between-gameplanes-parts)). Both servers reload their serving certificate, key and
client CA on each new handshake, so operator Secret renewal takes effect
once Kubernetes updates the mounted projection. Each server reads one pinned
`..data` generation from the Secret rather than mixing files during a
projection swap. Invalid rotated material rejects new handshakes until
repaired; it never falls back to old trust. A decoded client-CA
`CERTIFICATE` block with invalid DER rejects the entire bundle, even
when it also contains valid CAs. Valid multi-CA bundles remain supported.
TLS session tickets are
disabled so new connections cannot resume authentication against a
removed CA. Existing connections retain their established TLS state.

Two modes, configurable independently:

- **Local accounts** — argon2id (64 MiB, t=3, p=2) password hashing.
  Session cookies are HttpOnly, Secure, SameSite=Lax. The database stores only a SHA-256 digest of the session cookie value, so a leaked database or backup does not yield usable session cookies; the digest itself is rejected if presented as a cookie. CSRF protection
  via a double-submit `X-Gameplane-CSRF` header on mutating requests.
- **OIDC** — Keycloak, Google, GitHub, any RFC-7519 compliant IdP.
  State validated through a short-lived cookie; `id_token` signature
  verified against the provider's JWKS.

A dashboard tab binds requests to the session present when the page loads
or when its own sign-in succeeds. Signing in from another tab replaces the
shared cookies. The old tab stops using its previous editors and streams,
discards private query data and loads the dashboard again at the next
identity check. Save edits before changing accounts. Ordinary permission
refreshes and temporary connection errors preserve the current account’s
drafts. A rejected identity clears its cached data. The API checks the
session, CSRF header and current access independently on each mutation.

The dashboard checks the original session again when a response body
finishes, before handing a file, log or backup to the browser, and as it
receives stream messages. A new sign-in in the same tab also invalidates
requests from the previous session. Downloads already handed to the browser
remain in its download manager. Changing accounts cannot erase a saved file.

On first OIDC login for a subject, Gameplane creates a user row. Without
role mappings the role is `viewer` and admins must promote new OIDC users
manually; with role mappings the role comes from the user's IdP groups (see
[Install-Time OIDC Role Mappings](#install-time-oidc-role-mappings)).

### Dashboard-managed providers

Only primary panel administrators can edit OIDC providers under
**Admin Settings → Authentication**. The auth configuration stores public
issuer and client identifiers. The API stores the client secret separately
as `gameplane-auth-<name>` in the API credentials namespace or the
standalone encrypted credential store.

Sign-in reads a dedicated Secret labelled `gameplane.local/auth-provider=true`.
The API verifies its name, namespace, UID, revision and service labels. It
rejects reserved infrastructure names, GameServer owners and console
credentials. Rotation and deletion through the panel also require
`gameplane.local/managed-by=gameplane-api` and no owner references. Rotate
external Secrets in GitOps or the controller that supplies them.

When changing the issuer or client ID, [add a provider](oidc.md#adding-a-provider)
with a new name, separate Secret reference and fresh client secret. Verify
sign-in before retiring the old provider. Changes apply on save. The
registry reads settings on each auth request and caches issuer discovery
with backoff after failures. The issuer
must be `https://`, and so must the endpoints its discovery document names
(see [URLs that carry credentials](#urls-that-carry-credentials)).

A provider configured through Helm flags (`api.oidc.*`) appears as the
read-only `helm` provider; it is owned by values.yaml and cannot be
edited, disabled, or deleted from the dashboard.

### Lockout guard and break-glass

Saving an auth config with zero enabled providers is rejected (the Helm
provider counts as always-enabled). If you still lock yourself out —
local login disabled while the only OIDC provider is broken — run the
break-glass inside the API pod:

```sh
kubectl -n gameplane-system exec deploy/gameplane-api -- \
  /api bootstrap-admin --enable-local-login
```

The command enables local sign-in while preserving the other providers and Helm overrides in a valid configuration. A fresh database with no auth row already allows local sign-in. Both SQLite and PostgreSQL refuse local sign-in when the stored configuration is malformed.

For a malformed row, first inspect the error and take a database backup. Only if the stored configuration needs replacement, add `--archive-invalid-auth` to `--enable-local-login`. The command preserves the original value and timestamp in the private SQL config entry `authRecoveryArchive-<sha256>` and replaces the row with local-only settings. Reconfigure and test the intended providers after recovery. Helm-supplied providers remain installation settings.

To create a recovery administrator, add `--username recovery-admin --password-stdin`, use `kubectl exec -i` and supply the password from a private file. Prefer a new username. The command rejects a pending invitation even with `--force`. For an existing account, `--force` replaces its password, lifts suspension, sets a manual primary `admin` role, invalidates earlier sessions and tokens, and deletes the account's SFTP keys and SFTP password, as a dashboard password reset does. Pass `--display-name` and `--email` to retain those values. They otherwise default to the username and an empty address. The provider change, optional archive and administrator update commit together. A failure leaves all three unchanged.

### Client IP extraction from forwarded headers

The API records a client IP for every request. Login rate limiting
(per-IP caps) and audit records key on it. The per-IP limiter buckets key on the IPv6 /64 prefix (`auth.LimiterSourceKey`) while IPv4 stays per address; audit records keep the full address. The IP comes from the TCP peer
and, only when that peer is a trusted proxy, from the `X-Forwarded-For`
header. Trusted proxies are set by `api.trustedProxies` (default:
loopback and private ranges `127.0.0.0/8`, `10.0.0.0/8`, `172.16.0.0/12`,
`192.168.0.0/16`, `169.254.0.0/16`, `::1/128`, `fc00::/7`, `fe80::/10`).

The API applies these rules in order (`api/internal/auth/clientip.go`):

```mermaid
flowchart TD
  A["TCP peer address"] --> B{"Peer in api.trustedProxies?"}
  B -- no --> C["Client = peer, X-Forwarded-For ignored"]
  B -- yes --> D{"Any X-Forwarded-For entry left?"}
  D -- no --> E["Client = leftmost address reached"]
  D -- yes --> F["Take the rightmost unread entry"]
  F --> G{"Entry is an IP address?"}
  G -- no --> H["Client = last address reached"]
  G -- yes --> I{"Entry in api.trustedProxies?"}
  I -- no --> J["Client = this entry"]
  I -- yes --> D
```

1. A TCP peer outside `api.trustedProxies` is the client. Any
   `X-Forwarded-For` header on its request is ignored.
2. When the peer is a trusted proxy, the API reads `X-Forwarded-For` from
   right to left and takes the first address outside `api.trustedProxies`
   as the client.
3. When every address in the chain is inside `api.trustedProxies`, the
   leftmost address is the client.
4. An entry that isn't an IP address ends the walk at the last address
   already reached. With no `X-Forwarded-For` header that is the peer.
5. With `api.trustedProxies` empty, the peer is always the client.
6. The header counts only on a connection from the web front end, proven by its
   certificate, or on the port for the Ingress controller. The SFTP endpoint
   cannot name another client address with it.

**IPv4-mapped IPv6 prefixes.** Prefixes must be standard IPv4 (e.g., `10.42.0.0/16`)
or IPv6 (e.g., `fc00::/7`). IPv4-mapped IPv6 prefixes (e.g., `::ffff:10.42.0.0/112`)
are automatically normalized: they are converted to their unmapped IPv4 form and must
be at least `/96` bits to be valid (`::ffff:10.42.0.0/96` becomes `10.42.0.0/0`,
`::ffff:10.42.0.0/112` becomes `10.42.0.0/16`). Prefixes shorter than `/96` are
rejected at startup.

**In a normal Kubernetes install** (ingress controller, then the web
front end, then the API), the default works out of the box: the proxies
run in pod and node ranges the default covers, and a client on the public
internet is recorded by its own address.

**Clients on a private network.** The default treats every private-range
address as a possible proxy, so for clients that connect from a private
range the recorded IP depends on the forwarded chain those addresses
present (rule 3). If dashboard users reach Gameplane from a private
network and you rely on per-client limits for them, narrow
`api.trustedProxies` to the ranges your proxies actually run in, usually
the cluster's pod CIDR plus any load balancer in front of the ingress:

```yaml
api:
  trustedProxies: "10.42.0.0/16"   # k3s default pod CIDR; use your cluster's
```

**When the API is directly exposed** (no proxy), set
`api.trustedProxies` to `""`: the TCP peer is then always the client. If
you place a proxy in front of the API, list that proxy's addresses so the
API reads `X-Forwarded-For` from it. A proxy outside the list is recorded
as the client itself, so every user behind it shares one rate-limit
bucket.

Example for a single proxy at `203.0.113.1`:

```yaml
api:
  trustedProxies: "203.0.113.1/32"
```

The client IP is used for login rate limiting (per-IP caps, grouped by IPv6 /64) and audit
records (full address), so misconfiguring this can either record a proxy instead of the
client in audit logs or group legitimate users behind one proxy address
in a single rate-limit bucket.

## Authorization

Gameplane separates panel administration, workload scope and server access. The panel role lives in SQL with its logical primary binding at `local/*`. Only the built-in primary `admin` resolves to a wildcard on every current and future registration. A scoped grant cannot confer that authority. **Assigned servers only** (`@assigned-servers-only`) is an explicit primary role with no fleet grants.

- **Panel roles** define panel duties and can retain historical fleet grants. The role editor uses the caller's current primary authority to decide which keys they may grant. The wildcard cannot be placed in a custom role. A change to credential issuance or its required view needs a current impact preview. Review node join commands, kubeconfigs and SFTP service tokens separately. Removing issuance rights does not cancel existing credentials.
- **Workload roles** grant infrastructure duties and optional server roles on an exact registration or namespace. Manage them through `/scope-roles` and `/scope-bindings`. The API verifies registration and namespace UIDs. Replacing an object under the same name requires a new preview and explicit rebind. A primary administrator can revoke an assignment while its cluster is offline.
- **Enforcement** combines the caller's live permissions with the credential's limits. Mutations require the applicable view and write permissions on the same target. Unknown routes fail closed. The `/events` stream filters each object and rechecks access while idle, including registration and namespace identity. Control-plane logs require primary panel administration. The API checks the opening credential before returning even the pod name and while streaming. A remote cluster selector cannot open the home panel's logs.
- **Account changes** protect the last usable primary administrator and user manager from manual removal or demotion. See [SSO role decisions](oidc.md#audit-log-reasons) for verified identity-provider changes. Only a primary administrator can grant protected authority or manage sign-in providers.
- **Password reset** replaces an existing password, advances the session epoch and deletes the account's SFTP keys and SFTP password. The user adds their keys again. Pending accounts need invitation setup to establish their first password. Deleting the inviter leaves the pending account in place. A primary administrator can review its access and renew the invitation.
- **Account removal** deletes the account's sign-in links, sessions, tokens, preferences and assignments, and revokes its share links. A later OIDC sign-in with that identity goes through new-user provisioning. Pending reset reviews close as `account-deleted`. Existing decisions and the original evidence remain available for audit.

### Per-server access

The primary panel role controls panel administration. A cluster or namespace role can grant infrastructure duties and optionally include server roles. A direct membership grants access to one server UID. Server-role assignments reference their current definitions, so edits take effect for existing members and for future matching servers.

The API evaluates the selected registration, namespace and server identities. It combines the primary role, verified scope grants, direct membership and ownership, then applies Blocks on that target. An operation requires `server.view` and its applicable view and selector. For example, someone who can restart Survival sees Survival in the server list. That membership reveals no sibling. A namespace inventory duty can expose its permitted inventory projection without granting server operation rights.

A server owner or primary panel administrator needs effective visibility to delete, wipe or transfer the server. A Block on `server.view` closes all three paths. The protected primary administrator can inspect and remove a Block in the panel access editor. Files and SFTP additionally check the paths reached. Long-running streams revalidate access within five seconds.

When several server streams reach a periodic check together, the API
groups registration and namespace reads for the same pinned clients and
namespace for up to 25 ms inside the check deadline. The group closes
before the Kubernetes read starts. Each stream compares its own expected
UIDs and checks its own credential, server and grants. Later checks and
new requests always get a fresh lookup. Leaving a stream cancels only that
subscriber's wait. The API cancels the shared lookup when the last
subscriber leaves or the service shuts down.

The shipped server roles are Viewer, Power User, Operator and Administrator. Only a primary panel administrator can edit these definitions, create shared roles or approve GameTemplate contributions. Retiring a custom role preserves existing assignments and prevents new ones. New invitations require an explicit role choice.

A member manager can save a role for just one server. Creating it requires member view and invite. Deleting it requires member view and remove. Both operations check the manager’s authority over every permission in the role. Remove assignments and Blocks that refer to the role before deleting it. Only the owner of the live server UID or a primary panel administrator may pass on `members.*` duties. A transfer takes effect before the next membership change, even if the former owner keeps a server Administrator role.

In **GameTemplate proposals**, a primary panel administrator can withdraw an approved addition or active recommendation for one named base. The preview shows which holders lose rights across verified installations and which keep them through an independent assignment. A recommendation stays available for withdrawal even when a later module release stops offering it. Approving a later declaration set can restore a withdrawn addition after the administrator reviews that gain.

The operator records changes to each server’s effective template permission definitions, including while the panel is offline. If a reviewed command changes or disappears, rolling back the template leaves that command suspended on the affected server. A primary panel administrator can review its current meaning and affected users under **GameTemplate proposals**. Other servers still using the approved version keep it.

The beta upgrade retires collaborator annotations and previous supplemental bindings installation-wide. The old collaborator endpoint returns 410. Operators can inspect what survived, review verified replacements and leave an item unassigned. [Upgrade and reassignment procedure](upgrades/per-server-access.md)

Generic GameServer create/update requests cannot set or remove annotations in
the `gameplane.local` domain or its subdomains, except the user-editable
`description` and unused legacy `grace-period-seconds` hints. The API strips supplied values
on creation before assigning the owner, and preserves live values on updates.
Wipe requests, controller acknowledgements and lifecycle guards therefore cannot
be injected or erased through ordinary settings writes. Use the authorized
lifecycle and ownership endpoints for those operations.

## GameServer config passwords

`GameServer.spec.config` holds wizard values as stored in Kubernetes, including
the values of `type: password` fields of the template's `configSchema`. The API
never returns those in clear: every response that carries a GameServer
(`/servers`, `/servers/{name}` including create/update replies, `:clone`,
`/users/me/servers`, `/fleet/servers` and the `/events` stream) replaces each
non-empty password value with the marker `__gameplane_redacted__`, through one
helper (`api/internal/handlers/config_redact.go`). If the GameTemplate cannot be
read, every config value is redacted (fail closed).

These responses also omit the `kubectl.kubernetes.io/last-applied-configuration`
annotation, which can contain passwords from an older manifest even after they
are removed from current config. This applies even to servers without config;
the annotation remains stored in Kubernetes.

On `PUT /servers/{name}` a password value equal to the marker keeps the stored
value, a different non-empty value replaces it, and an empty string clears it
only when the field is optional (a required field keeps its value); a required
password omitted from the body is restored. Share links, capture, mods, tunnel
credentials, notifications, WebSockets and the audit log (which never records
request bodies) do not carry `spec.config`.

Residual exposure: anyone who can read the GameServer object through the
Kubernetes API (kubectl, GitOps tooling, the optional read-only `mcp-server`)
still sees the stored values; restrict that with cluster RBAC.

## Share links

Anyone with a valid link can see the panel’s configured instance name, the server name, and the description entered in the server’s **Settings → General**. When the server is online, the page shows its published connection address and available player count. A configured server or template hostname appears with its game port when the operator publishes it.

The server owner can change an active link's **Can start** permission under **Settings → Share links**. Use the **Link ID** shown at creation to identify its row later. Enabling wake access lets anyone who already has that URL wake the server from idle sleep. Disabling it removes that permission on the next request. The URL and expiry stay the same.

Share links (`api/internal/db/shares.go`, schema in `api/internal/db/migrations/sqlite/006_share_links.sql`, Postgres twin in `migrations/postgres/`) grant unauthenticated, token-bearing access to a single GameServer's status and connection address, optionally with permission to wake it. Because they are unauthenticated, their security rests entirely on the token being both hard to guess and hard to recover if the database or a backup leaks.

**Storage.** Only a SHA-256 hash of the token is persisted (`token_hash`, indexed for O(1) lookup); the raw 32-byte random token is generated at creation, returned exactly once in the create response, and never stored, logged, or recoverable afterwards.

**Why a fast hash is the right choice here, not a weakness.** SHA-256 is not a password-hashing function (no salt, no work factor), and that is deliberate:

- The input is a 32-byte cryptographically random value, not a low-entropy human-chosen secret. There is no dictionary or brute-force search over a keyspace of 2^256 that a fast hash makes newly feasible — the security margin comes entirely from the token's entropy, not from how expensive the hash is to compute.
- A database or backup leak exposes only hashes. Recovering a usable token from a hash would require reversing SHA-256 or brute-forcing a 256-bit random space; both are computationally infeasible regardless of the hash function's speed. A slow KDF (bcrypt/argon2/scrypt) would add no meaningful protection here, since the "weak secret" scenario those algorithms defend against does not apply.
- The token is looked up on every public request to `GET /shares/{token}` and `POST /shares/{token}/start`. A fast, indexed equality lookup keeps that path cheap; a deliberately slow KDF would turn every anonymous share-page load into an expensive hashing operation — the opposite of what a slow KDF is for (limiting an attacker's guesses per second), since here the attacker's limiting factor is token entropy, not hash speed.

**Indistinguishability.** An unknown token, an expired token, and a revoked token all produce the identical response (`ErrShareLinkInvalid` internally; a uniform 404 at the HTTP layer). This prevents an attacker from learning, by probing, whether a guessed token ever existed, expired, or was deliberately revoked.

**Token placement.** The token travels as a path segment (`/shares/{token}`), not a query parameter, keeping it out of query-string capture by proxies, access logs and analytics, and letting audit logging redact it from recorded request paths with a simple prefix rewrite (`redactShareToken` in `api/internal/audit/audit.go`). A path segment is still part of the URL, so it does not by itself keep the token out of `Referer` headers; API responses set `Referrer-Policy: no-referrer` (`secureHeaders` in `api/cmd/main.go`) and the dashboard's nginx sets it on the SPA shell, for that. Access logs: the dashboard's nginx leaves share paths, and requests referred by a share page, out of its log (`web/nginx.conf.template`), and the chart serves `/share` and `/shares` through a separate Ingress with ingress-nginx access logging turned off (`ingress.shareLinks.disableAccessLog`). Operators on another ingress controller must filter those paths from its log themselves (`docs/install.md`).

**Expiry.** Every share link either has an expiry timestamp or is explicitly created with no expiry (owner's choice; see `specs/done_017-share-link-expiry/`). There is no platform-enforced maximum lifetime: a non-expiring or long-lived link is exactly as hard to guess on any given day as a short-lived one, because guessing difficulty comes from the token's entropy, not from its age. The tradeoff of a long-lived or non-expiring link is operational — a forgotten link stays live until the owner revokes it — not cryptographic, which is why the create-link UI warns the owner explicitly ("This link works until you revoke it." for no expiry; a long-lived-token warning for a custom date a year or more out) rather than the system silently capping the choice.

**Revocation.** Revocation sets `revoked_at` (never a delete, preserving the audit trail) and is checked independently of, and prior to, any expiry check, so it applies uniformly regardless of whether the link expires, expires far in the future, or never expires. `DELETE /servers/{name}/shares/{id}` revokes a link only when it belongs to that server (cluster, namespace and name); any other id answers 404. Deleting a user revokes every share link that user created.

**Rate limiting.** The public resolve/start endpoints are rate-limited (`auth.ShareLimiter`) specifically because tokens are guessable-by-brute-force in principle (just computationally infeasible in practice); the rate limit is defense in depth against automated probing, not a substitute for token entropy.

## API → Agent

mTLS with TLS 1.3. The Pod `gameplane-pki` creates one CA per cluster, the Secret
`gameplane-ca` (or uses yours, `pki.caSecretRef.name`), and issues one
certificate from it to each part of the panel: one for the API, one for the
operator, one for the gateway. The operator reads the same CA and issues one for
each server's agent, capture sidecar and archive worker. A
certificate names its part, and for a server's parts also the namespace and the
server. Both sides check that name in the handshake. The API can therefore not
be fooled into talking to another server's agent, and a certificate of some
other part does not open an agent.

The agent also limits what each caller may do:

| Caller | Routes of the agent |
|---|---|
| Operator | `/quiesce`, `/unquiesce`, `/lifecycle/…`, `/v1/pods/…`, `/v2/pods/…` |
| API, gateway | `/v1/targets/…` |
| API | everything else: console, logs, files, players, mods, actions, status |

A caller outside its routes gets `403`. The agent does not start without a
certificate. [certificates.md](certificates.md) shows how to replace one
certificate or the CA on a running install.

**Upgraded installs.** An install from before the single CA keeps its Secrets
`gameplane-agent-ca` and `gameplane-agent-client`. A running server keeps its old
certificate until its agent runs an image that checks callers, then the operator
moves it to the new CA without a restart. Until then its agent lets in any
certificate of the old CA, as before the upgrade. The ConfigMap
`gameplane-pki-legacy` in the release namespace lists the servers that have not
moved (`legacyDependents`), and the metric `gameplane_pki_legacy_dependents`
counts them. A stopped server moves after its next start.

**Console-injection guard.** Free text folded into an RCON/stdin command (module action string params and player kick/ban reasons) passes through `gameaction.CheckText`, which rejects ASCII control characters and the metacharacters ; & | $ ` \ " '. The agent applies it independently of the API.

## Between Gameplane's parts

Every connection between two parts of an install is mTLS, and every receiver
names the callers it lets in. The check runs in the TLS handshake, before a
request is read. The lists are part of the product, not settings.

A certificate opens only the ports below, so this is what a thief of one key
reaches. The key alone never replaces a sign-in: the API still wants a user's
session, or the SFTP service token with a user's password.

| Stolen certificate | What it opens |
|---|---|
| `web`, `sftp` | The API's port, where a session or a password is still needed |
| `api` | Every agent route a user can use, capture sidecars, export and restore workers, the syslog bridge (which also wants its token) and the telemetry receiver |
| `operator` | On agents only the stop, save and lifecycle routes, and capture sidecars |
| `gateway` | The agent routes that name a server by its ID, capture sidecars, export and restore workers |
| `dns-hub` | The DNS managers, so the records of the zones they hold |
| `monitoring` | Metrics, everywhere, and nothing else |
| A server's agent, capture sidecar or tunnel | Nothing. It only proves who answers |
| DNS manager, syslog bridge, telemetry receiver | Nothing. It only proves who answers |
| The CA (`gameplane-ca`) | Everything above: its holder can write any certificate |

A stolen certificate works until its end, at most 90 days, and there is no list
of revoked ones: [replace the CA](certificates.md#replace-the-ca) instead. Another
install's certificates open nothing, also in the same cluster, because each
install has its own CA.

**Ports without a client certificate.** The dashboard's port, the port the API
opens for the Ingress controller when `web.enabled=false`, and the telemetry
receiver's dashboard serve browsers. They are HTTPS, and each has its own sign-in.

**Ports without TLS.** Only the health ports. They answer the kubelet with a fixed
word on two paths and nothing about the install. CI refuses any other listener or
address without TLS (`hack/check-internal-tls.sh`).

**TLS versions.** Parts accept TLS 1.3 from each other. Ports for browsers and
Ingress controllers, and agents that still use a certificate from before the
single CA, also accept TLS 1.2.

## Hardened hosting profile

The chart defaults suit a homelab, where one admin owns the cluster and every
game server on it. They are not the settings for a shared cluster whose tenants
do not trust each other. [`charts/gameplane/examples/hardened-hosting-values.yaml`](../charts/gameplane/examples/hardened-hosting-values.yaml)
collects the stricter choices in one values file. Copy it, replace every
placeholder address, and pass it with `-f`.

| Setting | Homelab default | Hardened profile | Why |
|---|---|---|---|
| `networkPolicies.strict` | `false` | `true` | Fails closed unless real kubelet and API server addresses are given. |
| `networkPolicies.tenantIsolation` | `false` | `true` | Baseline policies per tenant namespace, no cross-tenant traffic. See [Tenant network profile](#tenant-network-profile). |
| `networkPolicies.gameEgress.enabled` | `true` | `false` | Game pods get no general egress; approved destinations are opened explicitly. |
| `operator.gameNamespaces` | `[]` | one namespace per tenant | Separate quotas, Secrets and policies per tenant. |
| `api.trustedProxies` | every private range | the ingress controller's range | See [Client IP extraction](#client-ip-extraction-from-forwarded-headers). |
| `operator.allowedImageRegistries` | `[]` (any registry) | an approved list | Limits where a server's game and agent images may pull from: an admin's image override and the images of the GameTemplate it runs (template, selected version, agent override). Include the registries of the modules you use. |
| `image.digests` | `{}` (tags) | the release's `image-digests.yaml` | See [Released images](#released-images-digests-sbom-and-provenance). |
| `api.telemetry.enabled` | `true` | `false` | Hard off for privacy-sensitive hosting. |

Signature verification of the official module and theme catalogs is on by
default in every profile. The profile does not change the shared process
namespace between a game container and its agent, described under
[Pod security](#pod-security): for tenants that must not be able to affect
each other even after a game process is compromised, run their servers on
separate nodes or separate clusters.

## NetworkPolicies

The bundled panel database (`api.db.driver=postgres` without a connection of
your own, [Database](install.md#database)) gets its own policy, `gameplane-db`,
in the release namespace. Only the API Pods reach PostgreSQL (port 5432). The
copies reach each other for replication, and CloudNativePG's own Pods reach
the copies' PostgreSQL and status ports (5432, 8000), in whatever namespace
CloudNativePG runs. The monitoring add-on adds the policy
`allow-prometheus-to-database`, which lets the namespaces selected by its
`serviceMonitors.scrapeNamespaceSelector` reach the metrics port (9187). The
API verifies the database's certificate (`sslmode=verify-full`) against the CA
in the Secret `gameplane-db-ca` and connects with the password CloudNativePG
generated in the Secret `gameplane-db-app`. The chart never reads or copies
that password, and the database's superuser has no password and no network
login. The database Pods pass the restricted Pod security profile.

### Tenant network profile

Pre-provision a dedicated namespace per tenant and apply the cluster's restricted
Pod Security Admission labels there. Sentinel isolation is the default for any
template that advertises a port; restart running servers that predate it (or set
`spec.sentinelIsolation: true` on their templates), and verify their advertised
ports before switching profiles. With `networkPolicies.tenantIsolation: true`, Helm owns the baseline
policies in the primary namespace and every namespace in `operator.gameNamespaces`.
Inventory policies with the same names before enabling this on an existing system.
Removing a namespace from the list can remove its Helm-owned policies. Drain
its games or hand policy ownership to the cluster administrator first.

```yaml
podSecurity:
  enforceRestricted: true
operator:
  gameNamespaces: [tenant-b]
networkPolicies:
  tenantIsolation: true
  strict: true
  kubeletCIDRs: [192.0.2.10/32, 192.0.2.11/32]
  apiServerCIDRs: [192.0.2.2/32]
  probeIngress: {enabled: true}
  probePorts: []
  gameEgress: {enabled: false}
  backupEgress:
    enabled: true
    toCIDRs: [192.0.2.30/32]
    ports: [{protocol: TCP, port: 443}]
```

Replace the example addresses with endpoints observed by the enforcing CNI
after Service translation. The profile omits legacy cross-game sentinel rules,
limits DNS to kube-dns-labeled pods in kube-system, and admits both tunnel egress
and backend ingress between a relay and its own game/waker on advertised ports. Provide scoped DNS allowances if
the cluster uses NodeLocal DNS. Open approved asset downloads explicitly.
Use a namespace-local policy for each relay's provider control/data endpoints.
Select its `app.kubernetes.io/name: gameplane-tunnel` and
`app.kubernetes.io/instance: <server>` labels. For Playit also allow the exact
Kubernetes API endpoint for address publication. Providers with dynamic
destinations require a provider-aware egress policy or a separately isolated
deployment. Check existing provider policies after the operator reconciles.

Run positive joins, heartbeat, scrape and backup checks on the deployed CNI.
When upgrading with Helm's `--reuse-values` from a shared kubelet probe list,
pass `--set-json 'networkPolicies.probePorts=[]'` to replace the previous
list explicitly. Check that each managed game namespace has its per-server
probe policies and that the legacy `allow-kubelet-probes` grant is absent.
From an independent tenant, check the target Pod IP and Service for RCON and
agent access. Verify private HTTPS and metadata endpoints are unreachable.
Review additional policies in each namespace because their grants are additive.

### Chart and operator policy rules

When `networkPolicies.enabled=true` (default) the chart applies:

- `default-deny-ingress` — denies all ingress to all pods in the games
  namespace. A Kubernetes Service does not create any NetworkPolicy
  allowance; ingress traffic is fully isolated unless an allow-policy
  explicitly permits it.
- `default-deny-egress` — denies all egress from all pods in the games
  namespace except DNS (UDP/TCP port 53 to `kube-system`). This is the
  most restrictive policy; outbound downloads (binaries, assets, mods) are
  gated by the `allow-game-public-egress` policy below, and apiserver
  access by `allow-agent-to-apiserver`.
- `allow-agent-to-apiserver` — allows game pods to reach the kube-apiserver
  for status heartbeat (GameServer status patches). By default permits TCP 443
  and 6443 to all addresses in RFC1918 and link-local ranges (10.0.0.0/8,
  172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16), not limited to the apiserver
  endpoint, plus the `kubernetes` Service ClusterIPs and endpoint addresses
  the chart detects at install/upgrade time (as /32 or /128). Customize via
  `networkPolicies.apiServerCIDRs` to narrow to specific API server addresses.
- `allow-games-to-apiserver-cilium` — on Cilium only
  (`networkPolicies.ciliumPolicies`), a CiliumNetworkPolicy that allows game and
  sentinel pods the `kube-apiserver` entity on TCP 443 and 6443, because Cilium
  does not match a node's address against a CIDR. Playit relays, the DNS hub and
  managers and the remote gateway get the same. See
  [Cilium](networking.md#cilium).
- `allow-api-to-agent` — allows the API and operator pods (in the
  control-plane namespace) to reach every game pod's agent on TCP port 8090.
  The API proxies console/files/logs/players; the operator calls `/quiesce`
  before backups.
- `allow-api-to-capture` — rendered only when `capture.enabled=true`; allows TCP
  9091 to game pods from this release's operator and enabled API pods in the
  control-plane namespace. Both the namespace and pod selectors must match.
  This admits operator capture control and local API file access without opening
  other ports or depending on the kubelet probe allowance. Remote file access has
  its separate gateway policy.
- `<gameserver-name>-game-ingress` — created by the **operator** for each
  GameServer, allows external traffic to reach only the advertised ports
  declared in the GameTemplate. Selects traffic from `networkPolicies.gameIngress.fromCIDRs`
  (default `0.0.0.0/0`, the internet) and from the Pods in
  `networkPolicies.gameIngress.peerSelectors` (default none) to only the container ports marked
  `Advertise: true` at their declared protocol (UDP preserved). This policy
  does not itself open RCON or the agent's port 8090.
- `<gameserver-name>-probes` — created by the **operator** for each
  GameServer when `networkPolicies.probeIngress.enabled` (default), admits
  `kubeletCIDRs` to exactly the ports the game container's tcpSocket, httpGet
  and grpc probes use. The chart's catch-all `allow-kubelet-probes` rule is
  then rendered only for ports listed in `networkPolicies.probePorts`. With
  `probeIngress.enabled: false` that chart rule returns, and an empty
  `probePorts` lets every address in `kubeletCIDRs` (pod CIDRs included)
  reach any port on a game pod, RCON included.
  Operators may also narrow `fromCIDRs` to a private range (e.g. a LAN, a VPN
  CIDR) to gate player access. If a template declares no advertised ports or
  `networkPolicies.gameIngress.enabled: false`, the operator ensures this
  policy does not exist. The policy is owned by the GameServer and cascade-deletes
  with it.
- `allow-kubelet-probes` — allows kubelet to reach game pods for
  liveness/readiness probes. By default targets RFC1918 + link-local ranges,
  or customizable via `networkPolicies.kubeletCIDRs`; probe ports via
  `networkPolicies.probePorts`.
- `allow-prometheus-to-agent` — opt-in (rendered only by the monitoring add-on
  when its `serviceMonitors.scrapeNamespaceSelector` is set) policy allowing Prometheus
  pods in the selected namespace to reach the agent's metrics port
  (TCP 9090), which then asks for the monitoring certificate. The per-server probe policy opens it only for a game that uses
  that probe port. A shared `probePorts` entry for 9090 or the legacy all-port
  kubelet allowance can also open this port, not what is behind the certificate.
- `allow-game-public-egress` — (enabled by default, gated by
  `networkPolicies.gameEgress.enabled`) allows game pods to reach the public
  internet for binary/asset/mod downloads. Set `networkPolicies.gameEgress.enabled: false`
  to withhold public egress. Permits egress to 0.0.0.0/0 except private ranges
  defined in `networkPolicies.gameEgress.privateCIDRs` (by default: 10.0.0.0/8,
  172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16 to block in-cluster and
  cloud-metadata access). Ports customizable via `networkPolicies.gameEgress.ports`.
- `<gameserver-name>-tunnel-egress` — created by the **operator** for each
  GameServer with a tunnel. Outside `tenantIsolation` it allows DNS to any
  destination, the advertised ports to this server's own game and waker pods
  only, and the provider's relay ports (frp `serverPort`, Tailscale TCP 443
  and UDP 41641, every port for playit) to public addresses only:
  `networkPolicies.tunnelEgress.exceptCIDRs` (RFC 1918, link-local,
  `fc00::/7`, `fe80::/10` by default) stay closed, so a relay cannot reach
  in-cluster services, nodes or cloud metadata. A frp `serverAddr` written
  as an IP address is added as a /32 or /128 (never loopback or link-local);
  list a LAN frp server reached by hostname in
  `networkPolicies.tunnelEgress.allowCIDRs`. Tailscale direct connections to
  LAN peers fall back to DERP. With `tenantIsolation` the operator grants only
  the backend path and administrators supply provider egress (see above).
- `allow-playit-tunnel-to-apiserver` — outside `tenantIsolation`, allows
  playit relay pods (labelled `gameplane.local/tunnel-provider: playit`) the
  same apiserver addresses as `allow-agent-to-apiserver`, on TCP 443 and
  6443, so they can publish their assigned address.

**Note:** `default-deny-egress` applies to all pods in the games namespace
(`podSelector: {}`), while `allow-agent-to-apiserver` and
`allow-game-public-egress` only select game pods labelled
`app.kubernetes.io/name: gameplane-game`. Any pod in the games namespace
without that label receives DNS-only egress (connecting to kube-dns on port
53). Do not place helper or debug pods in the games namespace expecting them
to route traffic—place them in a different namespace instead.

## Pod security

Every Gameplane-managed pod (operator, api, agent, and the optional
audit-syslog-bridge) runs as:

- `runAsNonRoot: true` (uid 65532; the game pod's agent sidecar uses uid and
  gid 643143, "gameplane" in leet, so its files never pass for a game's)
- `readOnlyRootFilesystem: true`
- `seccompProfile.type: RuntimeDefault`
- `capabilities.drop: [ALL]`
- `allowPrivilegeEscalation: false`

The agent sidecar in each game pod gets the same fixed hardening, with one
exception: with `podSecurity.enforceRestricted=false` and a template (or
server override) that sets a positive `runAsUser`, the agent also gets the
`CHOWN` capability so SFTP `chown`/`chgrp` can give files back to the game.
Because a capability the pod adds is lost when a non-root process starts, the
operator then runs `/agent-chown` instead of `/agent`: the same binary from the
same image, carrying the `CHOWN` file capability. `allowPrivilegeEscalation`
stays `false` (the file capability grants nothing beyond what the pod added),
and the binary does not start in a pod that does not add `CHOWN`.
The agent then accepts only the game's uid and gid, the pod `fsGroup` and its
own ids as new owners (never root) and changes one entry at a time. A symbolic
link at the end of the path is followed inside the data root unless
`nofollow=true` asks for the link itself. Under Restricted admission the agent adds no capability and
SFTP `chown` is refused as unsupported. Files and folders the agent creates
(Files tab, SFTP) join the pod `fsGroup` with group write in every profile, so
the game can change them without a `chown`.

When an
administrator sets `podSecurity.enforceRestricted=false`, the game container uses the legacy profile: it runs as the template's
`spec.security.runAsUser`/`runAsGroup` when the template sets them (see
[module authoring](module-authoring.md#security-context)), and otherwise as
the image's own default user, which may be root. The operator sets no
`runAsNonRoot`, `allowPrivilegeEscalation`, `readOnlyRootFilesystem`,
`seccompProfile` or capability drop on the game container, so it keeps the
container runtime's defaults. This keeps arbitrary third-party game images
working unchanged.

The default `podSecurity.enforceRestricted=true` enables Restricted admission and the nonroot workload profile. Game and config-init containers use a positive
template UID/GID, `runAsNonRoot`, no privilege escalation, `drop: [ALL]`, and
`RuntimeDefault` seccomp. The operator rejects templates without positive
`security.runAsUser` and `security.fsGroup` (and a positive `runAsGroup` when
supplied) and Hostport exposure before creating workloads; use NodePort or
LoadBalancer with Restricted admission. Administrators must choose a compatible
image and migrate existing data ownership; numeric identities cannot prove
image compatibility. Enabling the profile rolls existing game Pods once. PSA
is pinned to `v1.34`; `podSecurity.version` accepts another tested minor.
Config bootstrap uses the declared fsGroup as its primary group even on
volumes that do not apply fsGroup ownership automatically. Repeated starts
preserve already-correct group-write permissions on root-owned config files.
This does not repair arbitrary pre-existing data ownership after root access
has been removed; migrate that data before enabling the profile.

In both profiles, automatic ServiceAccount mounts are disabled. Only the agent
gets a projected, rotating token, CA and namespace at the standard client-go
path. Game and config-init containers have no token mount. Shared PID remains
enabled for metrics: processes in one Pod still share a trust boundary.
`/proc`, matching UIDs, shared files or a compromised agent can undermine mount
isolation. Restricted is not a safe sandbox for hostile modules.

### Network Capture Security Exception

The legacy optional network capture feature [optional] (see
[`docs/roadmap.md`](roadmap.md)) adds an ephemeral sidecar container to game pods when
capture is enabled. This sidecar requires **`allowPrivilegeEscalation: true`** in
its securityContext, which violates the Pod Security Standards `restricted`
profile.

**Why the exception is necessary**: The sidecar acquires `CAP_NET_RAW` capability
via file capabilities (`setcap cap_net_raw+ep`), applied at container image build
time. This mechanism is necessary because Kubernetes does not set ambient
capabilities on a container's process by default: declaring
`securityContext.capabilities.add: ["NET_RAW"]` alone on a non-root user grants
nothing — the kernel clears the effective capability set when the entrypoint
binary is executed (via `execve`), leaving the non-root process with no
capabilities. File capabilities survive this exec because they are consulted
independently by the kernel at exec time, independent of ambient state.

The container's `securityContext.capabilities` still lists
`Drop: ["ALL"], Add: ["NET_RAW"]`, but that `Add` is not what grants the
capability — it exists only because `Drop: ["ALL"]` on its own would also empty
the process's *bounding* capability set, and the kernel refuses to grant a file
capability at `execve` that isn't in the bounding set (EPERM). Re-adding NET_RAW
keeps it available in the bounding set so the file capability grant can proceed;
the process's own *effective* set is still empty at start, and the actual grant
comes from the setcap'd binary at exec, not from `capabilities.add`. Separately,
file capabilities are ignored by the kernel when `no_new_privs` is set, and
Kubernetes sets `no_new_privs` whenever `allowPrivilegeEscalation: false`.
Therefore, the container must also set `allowPrivilegeEscalation: true` for the
file capability to function.

The game container does not share this exception: the operator never sets
`allowPrivilegeEscalation: true` on it or adds `NET_RAW` to it, and the capture
worker receives explicit `CAP_NET_RAW` for capture. The
game container keeps the posture described in [Pod security](#pod-security):
the template's uid/gid or the image's default user, and the container
runtime's default capability set. Which capabilities the game container holds
therefore depends on that runtime default and on the user the image runs as,
not on the capture feature.

**Capture with Restricted games** uses a separate node diagnostic worker.
Set `capture.enabled` and install the add-on chart `gameplane-node-diagnostics`,
then an administrator calls `POST /servers/{name}:capture-node-enable` for each allowed
server. The API synchronously audits the host-privilege opt-in before changing
`spec.capture.nodeDiagnostic`; ordinary edits cannot grant it and clones do not
inherit it. `:capture-node-disable` revokes it and drains active workers. Direct
Kubernetes administrators can manage the field through their own audited
GitOps process. The game Pod receives no capture container or restart.

The add-on creates a separate `gameplane-diagnostics` namespace (configurable),
explicitly labeled `privileged`. It cannot overlap any managed game namespace,
the control-plane, agent CA or module namespace, or the operator's deployment
namespace. Namespace scopes must list explicit names; empty entries and wildcards
are rejected. These checks run at chart rendering, operator startup and each
capture reconcile. Deployment policy must permit hostPID, root,
`SYS_ADMIN`, `SYS_PTRACE`, `NET_RAW` and unconfined seccomp there. This is
host-level trust: a compromised worker can affect its node despite per-server
application authorization. It has no Kubernetes token, runtime socket or
hostPath. It accepts live Kubernetes identities, never user-supplied PIDs or
paths; checks Pod/container cgroups immediately before and after entering the
pinned network namespace; and stops when the target changes. Support is
limited to Linux/containerd, cgroupfs or systemd Pod cgroups, and target `eth0`.
Host-network and other runtime targets fail closed. Windows, rootless or user
namespaced runtimes, and nonstandard CNI interfaces are unsupported.
SELinux/AppArmor may deny these capabilities; capture fails rather than
broadening privileges.

Each capture is bounded to one hour and 900MiB with a 1Gi PVC. The chart defaults
to ten captures and a 10Gi storage quota, including retained files. Privileged
Jobs and Pods are removed on completion, cancellation, revocation or target
identity change. A separate nonroot Pod serves only UID-bound files and status
over mTLS. A capture finalizer deletes its same-namespace anchor and waits for
garbage collection of Pods, PVC, Secret and Service on expiry, capture deletion
or GameServer deletion. Do not force-remove the finalizer without cleaning its
labeled diagnostic resources. Keep the operator and diagnostic namespace
installed until cleanup finishes. Disabling the deployment option deletes the
diagnostics namespace and retained files. No games-namespace or RuntimeClass
exemption is used.

Captures contain player IP addresses and may contain chat or credentials. Exporting
packet contents requires download and read permission on the capture's actual
server or node backend. Collection, stopping and deletion have separate duties.
The capture history exposes metadata to authorized readers and redacts packet
filters in their granular view. The default retention window is 24 hours.
Local capture download and cleanup require a capture sidecar that verifies both the server UID and the capture UID. A missing cleanup acknowledgement can leave a local file behind. Check `fileCleanupUnconfirmed` in the delete response and the audit record. Never retry against a replacement capture using its old name alone.

### Server security overrides

A module sets default run-as ids, the filesystem group and the ownership check in
`spec.security` of its `GameTemplate` (see [`module-authoring.md`](module-authoring.md#security-context)).
A server editor with access to the relevant security fields can override these
defaults in `GameServer.spec.security`. The new values apply at the server's next
start. The dashboard shows the override as pending until then.

**Who may override.** Changing an existing field requires its
`settings.security.view` and `settings.security.edit` selectors. Creating,
updating or cloning a server with protected overrides also requires the
`servers:security` fleet permission for the selected fields at the destination.

**The root rule.** A root value is `runAsUser` or `runAsGroup` set to `0` or to
the image default, or `fsGroup` set to `0`. Root values are refused unless the
cluster allows them. The setting is `allowRootOverrides`, and it is separate for
each cluster and off by default. An administrator sets it under Clusters, the
cluster, Configuration, with `PUT /security-settings?cluster=<id>` and body
`{"allowRootOverrides": true}`. `GET /security-settings?cluster=<id>` reads it and
needs `config:read`; the PUT needs `config:manage`.

The value is stored in one ConfigMap per cluster, `gameplane-security-settings`,
in that cluster's operator control-plane namespace. Its key `allowRootOverrides`
is `"true"` or `"false"`. Any other value, a missing key or a missing ConfigMap
reads as off. The operator's Helm chart creates the ConfigMap with `"false"` and
the annotation `helm.sh/resource-policy: keep`, so an uninstall keeps it. On
upgrade the chart reads the current value back, so an upgrade never flips the
setting. The API never creates the ConfigMap. If it is deleted, the setting reads
as off until the next `helm upgrade`. For a remote cluster, the API uses the
namespace recorded on its registration, `Cluster.spec.controlPlaneNamespace`
(default `gameplane`). A wrong namespace cannot turn the setting on. The ConfigMap
is then not found, GET reports `present: false`, and PUT returns 409
`server.cluster.security_settings_missing`.

Two layers enforce the rule, and both fail closed:

- The API refuses a create or update that saves a new or changed root value
  while the setting is off, with 403 `server.security.root_disabled`.
- The operator does not start a stopped server that holds a saved root override
  while the setting is off. Its replicas stay at zero, and the condition
  `SecurityAllowed` is `False` with reason `RootOverrideDisallowed`. A server
  that is already running keeps running.

**Applied filesystem group for backups.** Backup and restore jobs use the
filesystem group the server last started with, not the value it will start with
next. A pending change to `fsGroup` therefore does not change how a backup reads
the data volume.

**Ownership check trade-off.** `EveryStart` re-applies the group to every file on
each start, which is always correct and slow on large volumes. `OnlyWhenWrong`
starts faster but leaves files deeper in the volume with their current owner.
See the module authoring guide for the built-in default.

**Audit trail.** Create, update, clone and refusal of an override write an audit
row, and so does each flip of `allowRootOverrides` (target `security/<cluster id>`,
reason `allowRootOverrides:false->true` or `true->false`). If the flip is recorded
but the ConfigMap update fails, a second row with reason `security_save_failed`
is written and the API returns 502. The audit schema is unchanged.

**Writers that bypass the API.** Anyone with Kubernetes write access to a
`GameServer` or to the `gameplane-security-settings` ConfigMap can set these values
without the API checks or audit rows. The operator still applies the root hold to
every server it reconciles, so write access to the ConfigMap is equivalent to the
setting itself. Restrict it with Kubernetes RBAC.

## Module supply chain

A `GameTemplate` materialized from a module chooses the container image,
command, and config a game pod runs — so a module source is a trust
boundary. Apply these controls.

- **Fetch SSRF guard.** The operator's `git`/`http` source fetchers
  (`netguard.IsAllowed`) refuse link-local, cloud-metadata
  (`169.254.169.254`), unspecified, and multicast destinations, at dial time
  (so a DNS name rebinding to one is caught). This blocks a source from being
  aimed at the instance-metadata endpoint to steal the operator's IAM
  credentials. Private/loopback addresses stay reachable for self-hosted
  registries. Restrict source creation and editing to trusted operators.
- **Publication authority.** The panel checks upgrade rights when an
  [uploaded bundle](module-authoring.md#uploaded-bundles) can replace an
  installed module, even through another upload source. It also checks
  changes to that installation's source location, package selection or
  verification policy. Restrict direct Kubernetes writes to Modules,
  ModuleSources and bundle ConfigMaps, and protect the upstream registry
  and repository. Those writers operate outside the panel checks.
- **Signature verification.** `ModuleSource.spec.verify` (OCI sources) makes
  the operator refuse any bundle without a valid cosign signature — keyed (a
  public key) or keyless (a pinned Fulcio issuer + identity). Use it for any
  source you don't fully control. The official `modules/*` bundles are
  signed by the release pipeline and recorded in the public Sigstore Rekor
  log. Keyed verification works offline by default. Set
  `spec.verify.requireTransparencyLog: true` to require inclusion evidence
  as well. This requires access to the Sigstore trust root. Keyless
  verification always enforces inclusion. The chart configures verification
  for the default `type: oci` source, where
  `defaultModuleSource.oci.verify.enabled` is on by default: the operator
  refuses an official bundle that is not signed by the shipped key. The
  official theme source (`themes.officialSource.verify.enabled`) is verified
  by default in the same way.
- **Digest pinning.** `Module.spec.digest` pins exact bundle content; a moved
  tag fails the install with `DigestMismatch`.

For third-party sources, verification and pinning are opt-in. A source with neither is trusted to
serve a `GameTemplate` whose image/command runs in your cluster — only point
Gameplane at module sources you trust, and prefer signed, pinned installs for
third-party games. Authoring details: [`module-authoring.md`](module-authoring.md).

## Released images: digests, SBOM and provenance

Every image the release workflow publishes is pushed by digest, scanned,
signed with the project key and only then tagged, so a release tag always
names a signed image. Three more things come with each release:

- **Digest pinning.** The GitHub release carries `image-digests.yaml`, a values
  file that sets `image.digests` for every Gameplane image. Passed with `-f`,
  it makes the chart reference `<registry>/<name>@sha256:…` instead of a tag,
  so a moved or re-pushed tag cannot change what runs.
- **SBOM.** Each image index carries an SPDX software bill of materials, which
  is the generated inventory of everything inside the image.
  [`dependencies.md`](dependencies.md) stays the hand-written account of why
  each direct dependency is there.
- **Build provenance.** Each image index carries a SLSA provenance statement
  naming the source commit and the workflow that built it.

Check a release before you install it:

```sh
IMAGE=ghcr.io/gameplanepanel/gameplane/operator
DIGEST=sha256:…   # from image-digests.yaml
cosign verify --key signing/cosign.pub "$IMAGE@$DIGEST"
docker buildx imagetools inspect "$IMAGE@$DIGEST" --format '{{ json .SBOM }}'
docker buildx imagetools inspect "$IMAGE@$DIGEST" --format '{{ json .Provenance }}'
```

The SBOM and the provenance statement are stored in the image index, under the
digest the signature covers, so a passing `cosign verify` on that digest also
vouches for them. `:edge` images built from `master` carry the same
attachments.

## Agent file browser (path confinement)

The agent's `/files/*` routes (list, read, download, write, upload, mkdir,
delete, rename, setattr, statfs, symlink, link, readlink and edit sessions)
operate on the game data volume and are reachable by anyone who can
use the dashboard file browser, while the game container (a different uid)
can create symlinks on the same volume. The agent therefore treats the data
directory contents as untrusted and does not trust a path it validated
earlier:

- Every path is resolved like a chroot. The agent calls `openat2` on a
  descriptor of the data root with `RESOLVE_IN_ROOT|RESOLVE_NO_MAGICLINKS`, so
  a symlink with an absolute target or a `..` resolves inside the data root and
  can never leave it. Magic links such as `/proc/self/...` are refused.
  Intermediate components are always followed this way. The last component is
  followed by operations that act on the target (list, read, download, write,
  upload, stream, setattr, `stat` with `follow=true`, statfs) and not by those
  that act on the entry itself (delete, rename, mkdir, `chown` with `nofollow`,
  lstat, readlink, create-only writes).
- The resolved real path is then walked with the existing per-component
  `openat(O_NOFOLLOW)` descriptor walk. A link that was swapped in after the
  resolution step is refused (HTTP 400), not followed, so a race between
  resolution and use cannot redirect the operation out of the root.
- A kernel without `openat2` (before 5.6) refuses any path that goes through a
  link with HTTP 400. There is no unconfined fallback.
- The requested path is validated lexically (no `..` escape in the request
  itself) before either step.
- Reads, writes, creates and deletes use the descriptors they obtained
  (`fstatat`, `mkdirat`, `unlinkat`, `renameat`, serving from the opened file)
  and never re-open an absolute path. Writes are atomic: temp file in the
  parent descriptor, `fsync`, `renameat` in the same directory. Edit sessions
  (`/files/edit*`) write a temp copy and replace the target by one atomic
  rename on commit, with the same access rules; an abort, an idle timeout or a
  failed write (the commit is then refused) leaves the old file. At most 256 sessions are open per agent and an idle one
  is aborted after 15 minutes.
- Recursive delete walks descriptors and unlinks links as links; it never
  follows a link. It refuses trees that contain reserved names (below).
- Link creation: `/files/symlink` accepts only a relative target that stays
  inside the data root when read as a plain path from the link's real folder
  and names no reserved entry (400 otherwise). The agent resolves links inside
  the root, but the game container and other code follow them as plain paths,
  so an absolute or climbing target is refused rather than trusted to the
  agent's resolution. Links that already exist (made by the game, or moved by
  a rename) still resolve inside the root for every agent file route. The mods
  routes refuse a mods folder reached through a link (400). A hard link needs both names inside the data root and
  refuses a folder.
- **Reserved names.** Dotfiles such as `.env` are visible and behave like any
  other file. The exception is Gameplane's own state: names that start with
  `.gameplane` (for example `.gameplane-mods.json` and `.gameplane-build-id`)
  and the temporary names of writes in progress (`.write-`, `.create-`,
  `.upload-`, `.stream-`, `.edit-`, `.archive-`, `.manifest-`, `.ex-`, `.up-`,
  `.dl-`). They are never listed and every route refuses them with HTTP 400,
  also as a link target or through a link, so a user cannot read or replace the
  agent's state or race a temporary file. Folder archives skip them. The error
  text stays "dotfile access denied" for client compatibility.
- `setattr` can set mode bits up to `0777` only (no setuid, setgid or sticky)
  and the agent has no `CAP_FOWNER`, so it cannot change files it does not own.
- The data-root path itself is operator-configured and trusted (it may be a
  symlink).

The mods package confines its own paths separately (`ConfinePath`/`ConfineRelPath`)
and does not use this descriptor walk.

## SFTP endpoint (spec 040, optional)

The SFTP endpoint (the add-on chart `gameplane-sftp`; see [sftp.md](sftp.md)) is a
second internet-facing listener, so it gets the same treatment as the dashboard:

- **Authentication is decided by the API.** The SFTP pod holds no password
  hashes and no key store. Each login (`POST /sftp/v1/login`) is checked by the
  API against the user's own SSH public keys or generated password. The login
  limiter is the same one the dashboard uses, so guessing is throttled per IP
  and per username. A refused login returns one generic refusal, so the client
  cannot tell a wrong password from a server the user cannot read.
- **Service tokens are per cluster.** The SFTP pod authenticates to the API with
  a `gpsftps_` token minted under **Clusters**. Each cluster has at most two
  active tokens, shown once, stored only as a digest, and revocable. A token
  identifies a cluster endpoint; it does not identify a user and grants no
  file access by itself.
- **Host key.** The SSH host key lives in the `gameplane-sftp-host-key` Secret,
  created once by the chart and kept on uninstall. Users see its fingerprint on
  their profile page and every client pins it. A bring-your-own key replaces the
  Secret's `host_key` entry (`hostKeySecret`).
- **File-only pod.** The SFTP pod keeps no game data and mounts no game
  volume. Every file operation is a request to the API, which runs it through the
  agent as the signed-in user, with the same RBAC, ownership, link and reserved-name rules as
  the Files tab, and records it in the audit log with `source: sftp`. For a
  stopped server, the operator's file-only pod (agent `--files-only`, no host
  ports, removed after `--files-idle-timeout`) serves the same files; file access
  never starts the game. The operator holds `pods: create, delete` in game
  namespaces (whether or not SFTP is on) so it can run that file-only pod.
- **Revocation and disable** end open sessions within 60 seconds and refuse new
  logins (FR-007, SC-006). The SFTP pod fails closed: when it cannot confirm a
  session with the API for 2 minutes (for example, the API is down), it closes
  the connection, and a file request the API answers with 401 closes it at once.
  Running SFTP uploads and downloads and dashboard streams recheck the
  original credential and required grants every 2.5 seconds. A failed check
  closes the stream within five seconds on SQLite and PostgreSQL. Revocation,
  expiry, a Block on a required action, loss of primary admin status or a
  changed server, owner, registration, namespace or effective template
  identity ends the affected stream. An unrelated role edit or unavailable
  registration can leave the current server’s stream open.
- **API hop.** The SFTP pod refuses an `http` API URL unless it is started with
  `--allow-insecure-api`. The chart sets that only in local mode, where the pod
  talks to the API Service over the cluster's pod network and its
  NetworkPolicy limits egress to the API pods. Remote mode needs an `https`
  `apiURL` (the chart refuses anything else), with the certificate checked
  against the system roots or `apiCASecret`. The pod never follows a
  redirect from the API, so it never re-sends a password, key or token to
  another address.
- **Exposed listener.** Each connection may hold at most 2 session channels,
  and a channel that does not start SFTP within 10 seconds is closed.
  Connections still logging in are capped at 64 in total and at
  `maxPreAuthPerIP` (default 8) per source IP, so one address cannot
  starve everyone else.
- **Metrics.** `/metrics` answers only to the monitoring certificate. The SFTP
  pod binds it to loopback by default. The chart serves it on the pod address only when
  `serviceMonitor.enabled` is true, through the separate in-cluster
  `gameplane-sftp-metrics` Service and a NetworkPolicy rule for
  `serviceMonitor.scrapeNamespaceSelector`. The public `gameplane-sftp`
  Service carries only SSH.
- **Transfers.** Uploads are capped by `files.maxUploadSize` and the volume's
  free space. Every upload must leave a 64 MiB headroom floor
  (`streamHeadroomBytes`) free beyond what other in-flight uploads have
  reserved. A known-length upload reserves its whole size (plus the resume
  offset) before it writes. An upload of unknown length (chunked, which includes
  every SFTP write) reserves the resume offset plus one 8 MiB chunk, then claims
  each further chunk before copying it, and is aborted when a chunk does not fit
  above the floor. Files therefore cannot be written to a volume with less than
  that floor free. The floor is a best-effort safeguard, not reserved capacity:
  the game and other writers on the volume are not counted, and storage quotas
  are not visible to the agent. Idle sessions close after `idleTimeout`.

## DNS layer (spec 046, optional)

The DNS layer (the add-on chart `gameplane-dns`; see [dns.md](dns.md)) holds
credentials for your DNS providers and can serve your zones, so it is built so
that the part that talks to the network holds the secrets and the part that
decides does not.

- **Provider credentials.** Each provider zone has one Secret in its
  provider's DNS namespace, labelled `gameplane.io/dns-credentials=<provider>`.
  The API writes it when an admin adds a zone and replaces its whole data on a
  credential change. No route returns a value: the API and the dashboard only
  report whether the credentials are set, error messages name a key and never a
  value, and the audit log records names, kinds and counts only. Disconnecting a
  zone deletes its Secret only when the API created that Secret (the zone carries
  `gameplane.local/dns-delete-credentials: "true"`); a Secret an admin made
  before adding the zone is kept and needs its own cleanup.
- **Who can read them.** Only the managers. Each enabled manager is its own
  Deployment with its own ServiceAccount, with a Role that can `get` Secrets (a
  provider manager also `delete`) in its own DNS namespace and nothing else cluster-wide except reading `DNSZone`
  objects. The hub's ServiceAccount has no rule on Secrets. RBAC cannot
  filter by label or by a name that is unknown at install time, so each manager
  gets a namespace of its own: a provider manager reads Secrets (and, on
  disconnect, deletes the ones the API created) in `<control-plane namespace>-dns-<provider>` only, and the
  zone manager reads TSIG keys in `<control-plane namespace>-dns` only (by
  default `<release namespace>-credentials-dns-cloudflare`, …,
  `<release namespace>-credentials-dns`). A broken-into provider manager
  therefore reaches no other provider's credentials. Inside its namespace a
  manager still refuses a Secret without its provider's label, and reads only
  the Secret a zone names, through an uncached reader that never lists or
  watches. The chart creates these namespaces, keeps them on uninstall and
  refuses names Gameplane uses for anything else, so they hold DNS Secrets only
  and a manager never reaches the API's own credentials. The native API can create, read, update and
  delete Secrets there by name, and never lists them. The Admin record set of
  hosted zones stays in the control-plane namespace.
- **Credentials stay in the manager.** A manager never sends a credential to the
  hub, and no response or log line it writes holds one. The hub learns only the
  outcome of each call.
- **TSIG keys.** A hosted zone's secondaries each have a TSIG key in a Secret
  you create, labelled `gameplane.io/dns-credentials=zone`. The API never
  creates, returns or edits a key. Only `hmac-sha256` is accepted. The zone
  manager answers only SOA, AXFR and IXFR, only when the request is signed with
  a verified key, and only from a source address inside the allowed secondary's
  CIDR with that secondary's own key. Anything else is refused and logged with
  the source, name, type and reason. It never answers public queries, and AXFR
  over UDP is refused. Port 53 is open to any source at the network layer,
  because the secondaries' addresses are not known to the chart. These in-process
  checks are the access control, so list each secondary as a single `/32` or
  `/128` and give each its own key. To rotate a key, replace the Secret (the
  zone manager reloads keys every 30 seconds) and update the secondary.
- **mTLS between the hub and the managers.** The hub calls each manager over
  HTTPS on port 8443 with TLS 1.3 and a client certificate. The operator issues
  the certificates of the hub and of each manager from the install CA. A manager
  accepts only the certificate that names the hub, and the hub accepts only a
  certificate that names a manager and carries its Service name. DNS pods mount
  only their own certificate, key and the CA certificate. The CA key stays in a
  Secret no DNS pod mounts.
- **HTTPS everywhere, no plain HTTP.** The hub's metrics are served over HTTPS
  with its own certificate, and the hub's health endpoint is off. The API never
  calls a manager. It only reads and writes Kubernetes objects. The kubelet
  probes of the hub and of every manager are TCP checks of their HTTPS port
  (8443), so nothing in the layer listens for plain HTTP.
- **Network policies.** With `networkPolicies.enabled`, the hub reaches only
  the managers' port 8443, and a manager accepts connections on that port only
  from the hub and the kubelet. Besides cluster DNS and the Kubernetes API, the
  Cloudflare, OVH and Hetzner managers can dial only public addresses on port
  443, and the RFC 2136 manager can dial the ports in
  `managers.rfc2136.ports`. Only the zone manager accepts traffic from
  anywhere, and only on its DNS port.
- **Pods.** The hub and every manager run as a non-root user with a read-only
  root filesystem, no added capabilities and the runtime default seccomp
  profile.
- **Admins only, audited.** Zone and record routes need the administrator role
  on the target cluster. Zone and record changes are written to the audit log.
- **Never overwrite what is not ours.** Gameplane changes or deletes only
  records whose ownership marker names this cluster and server. See
  [ownership](dns.md#ownership-and-what-gameplane-will-not-overwrite).

## Runtime mod installs (agent)

Separately from the module supply chain above, a running server can install
mods/plugins at runtime if its template declares
`capabilities.mods.install` — a user-supplied URL the agent downloads into
the server's data volume (see
[`module-authoring.md`](module-authoring.md#mods)). This is a distinct trust
boundary: the target is whatever host the logged-in user types, not an
source configured by a trusted operator, so it is guarded more strictly
(`netguard.IsPublic`): only globally routable addresses are allowed —
loopback, private/ULA, link-local, and CGNAT/reserved ranges are all
refused, not just the cloud-metadata range. An `allowedHosts` allow-list is
also required before installs are enabled at all, and redirects are
re-checked against both the host allow-list and the address guard. This
guard and the operator's fetch guard above share their dial-time enforcement
machinery in the `netguard/` module; its package doc explains why the two
policies (`IsAllowed` vs `IsPublic`) stay separately selectable rather than
being collapsed into one.

## Sharing the CurseForge key with game servers

CurseForge modpacks on Java 17+ images use a key built into the image. The `java8` tags for Minecraft 1.16.5 and older need the admin’s key. To share the managed key, use **Share the CurseForge key with game servers** in Admin Settings or `PUT /admin/registries/curseforge/share`. The account needs the Mod registries view and management duties. Server roles cannot grant this panel setting. A key supplied only by `--curseforge-api-key` cannot be shared.

Use a dedicated `Opaque` Secret named `gameplane-modreg-curseforge` in the credentials namespace, labelled `gameplane.local/mod-registry=true`, with a non-empty `apiKey`. The API and operator check its live identity, resource version and purpose. A Secret with another controller or owner, an RCON grant, a conflicting credential label or a reserved name cannot supply the key. The operator only copies the key when `gameplane.local/share-with-game-servers=true` is present as an annotation. Resolve conflicting ownership at the source before changing the sharing policy. The key is never returned by the panel or recorded in the audit log.

**Residual risk.** While sharing is on, anything that runs inside the game container can read the key: every mod and plugin on a CurseForge server, and any console user who can run commands there. This is the reason sharing is off by default. Treat the shared key as exposed to all server owners and mod authors on the cluster: use a key dedicated to Gameplane, scoped and rate-limited by CurseForge, and rotate it if a server runs an untrusted mod. Turning sharing off (or deleting the admin key) removes the per-server copies, but only once each server has 0 players online (or is stopped or asleep). Until then the copy Secret and the `CF_API_KEY` env stay on every server with players online, so the key remains readable there. To revoke it at once, stop the server.

**Delivery.** The operator keeps a server-owned copy Secret `<gs>-curseforge-key` for each game server that has sharing applied, and passes it to the game container as an env var (`apiKeyEnv`, for example `CF_API_KEY`) using `valueFrom.secretKeyRef`. The value stays out of the pod spec and `kubectl describe`, but is visible in the container's process environment, which widens the risk above to anything that can read `/proc/<pid>/environ` in the container. The operator reads only the managed Secret `gameplane-modreg-curseforge`, through a get-only Role scoped by `resourceNames` to that Secret. A rotated admin key reaches the copies within about a minute. Turning sharing on or off is applied to a server when it next has 0 players online (or is stopped or asleep), and turning sharing off then removes the copy. Because the image reads the key only at start, a rotated key applies at the next restart. The earlier file-mount design (`CF_API_KEY_FILE`) is not used because the `java8` images cannot read it.

## Notifications

Notification sinks ([docs](notifications.md)) are a third outbound-dial
surface, between the two above in trust: the URLs are configured at runtime
through the dashboard (unlike the deploy-time audit webhook flag), but only
by users holding `config:manage` — admin-tier, the same trust class as the
operator's `ModuleSource`s. They get the same guard: every sink dial
(HTTP and SMTP) goes through `netguard.IsAllowed`, so LAN/in-cluster
receivers (ntfy, a syslog bridge, an SMTP smarthost) keep working while
link-local (cloud metadata), unspecified, multicast, and NAT64/6to4
destinations are refused at dial time — DNS rebinding can't slip past.
The notifier reads only [dedicated sink credentials](notifications.md#sink-credentials-secrets)
labelled `gameplane.local/notification-sink=true` in the API credentials
namespace or the standalone credential store. External Secrets remain under
their original controller. Delivery errors omit the sink URL, whose path
can contain a capability token. Sink URLs must use `https://` (see
[URLs that carry credentials](#urls-that-carry-credentials)).

## URLs that carry credentials

The URLs below carry a credential and must be `https://`. Plain `http://`
is refused, with no opt-in. Other URLs that carry credentials are not
covered yet (see the end of this section). The rule covers:

- **OIDC issuers**, from the dashboard and from `api.oidc.issuer` /
  `--oidc-issuer`, and every request made from them: the authorization and
  token endpoints the discovery document names, key and userinfo fetches,
  and redirects. The code exchange sends the client secret.
- **Notification sink URLs** (`discord`, `slack`, `webhook`, `ntfy`). They
  carry the `Authorization` value, the ntfy token or a capability token in
  the path. SMTP keeps its own `tls` setting.
- **Remote cluster kubeconfig servers** in the Helm install, in every
  cluster entry (standalone installs already required https). The embedded
  token or client key goes to that server.
- **The S3 audit endpoint** (`api.audit.s3.*`). The plain-HTTP opt-in is
  gone: the `api.audit.s3.insecure` chart value was removed, and the
  `--audit-s3-insecure` flag is refused.
- **A custom audit webhook** (`api.audit.webhook.url` /
  `--audit-webhook-url`). It receives every audit event, with the
  `Authorization` value from `api.audit.webhook.authSecretRef`.
- **A custom telemetry endpoint** (`api.telemetry.endpoint` /
  `--telemetry-endpoint`), which receives the ingest token. The project
  default endpoint was already https.

The audit syslog bridge and telemetry receiver add-ons follow the same rule. While
one is installed, the API takes its address from the add-on's record, calls it
with its own certificate and checks that it reached that part. Only the add-on's
own Service in the API's namespace counts
(`gameplane-audit-syslog-bridge.<namespace>.svc`,
`gameplane-telemetry-receiver.<namespace>.svc`), so a changed record cannot send
the API's certificate or token anywhere else.

The rule is checked twice: by the validator that accepts the setting (the
dashboard API, the chart render) and by the client that uses it
(`netguard.RequireHTTPS` and the `netguard.HTTPSOnly` transport). So a value
saved before the rule, a Secret written with `kubectl`, or a redirect is
refused when it is used. An upgrade rewrites nothing:

- A dashboard OIDC provider with an `http://` issuer no longer builds: its
  sign-in button returns the generic error and the cause is logged. The
  authentication settings cannot be saved until the issuer is changed.
- An `http://` `api.oidc.issuer` fails `helm upgrade` when the chart renders.
  A raw `--oidc-issuer=http://…` logs `oidc disabled` at error level, and
  the panel keeps running with its other providers.
- A saved `http://` sink fails each delivery permanently
  (`gameplane_notify_deliveries_total{result="failed"}`), and its test send
  answers 502 with `sink url: … must use https`.
- A registered cluster whose kubeconfig server is `http://` turns Unhealthy
  with reason `BadKubeconfig`, and the API drops its client until the
  kubeconfig is replaced (`PUT /clusters/{name}/kubeconfig`).
- `api.audit.s3.insecure: true` fails the chart render. A leftover
  `--audit-s3-insecure` or `GAMEPLANE_AUDIT_S3_INSECURE=true` keeps the S3
  sink off and logs `audit s3 sink disabled`; audit events still go to the
  database.
- An `http://` `api.audit.webhook.url` or `api.telemetry.endpoint` fails the
  chart render. A raw `--audit-webhook-url=http://…` keeps the webhook sink
  off and logs `audit webhook sink disabled` (audit events still go to the
  database); a raw `--telemetry-endpoint=http://…` stops the API at startup
  with `resolve telemetry destination`, as an invalid telemetry setting
  already did.

For a receiver whose certificate comes from a private CA (an in-cluster
Keycloak, ntfy or MinIO), set `api.trustedCA.configMapName` to a ConfigMap
of PEM certificates; the API adds them to its system roots. TLS
verification is never skipped.

Not covered by this rule yet: these still accept `http://` and are tracked
separately.

- Backup destination repositories (`rest:http://…` or `s3:http://…`), which
  carry the repository password and any credentials in the URL.
- Module and theme sources: `http` archive sources and OCI registries with
  `insecure: true`.
- The MCP server's loopback link.

**Documented exception: game admin APIs inside the pod.** Palworld's REST
API, FS25's web API and txAdmin, and Rust's WebRCON only offer plain HTTP or
`ws://`. The agent talks to them on the pod's loopback address
(`127.0.0.1`), so that traffic never leaves the pod; it is the only plain
HTTP the rule allows (maintainer decision, 2026-12-01).

## Steam display-name lookup

The API server can resolve Steam IDs in player lists to public display names
through the Steam Web API (`ISteamUser/GetPlayerSummaries/v2`, batched up to
100 IDs per call). It is an optional outbound dependency, off unless
`api.steam.apiKeySecretRef.name` is set:

- **Egress origin.** Requests leave only from the API pod in the control-plane
  namespace, to `api.steampowered.com` over HTTPS. Game pods in the games
  namespace stay under `default-deny-egress`; they get no path to Steam and
  never see the key.
- **Dial guard.** The HTTP client is built on `netguard` with the strict
  `IsPublic` policy, so loopback, private, link-local and reserved
  destinations are refused at dial time, including after DNS resolution.
- **Credential.** The key is a user-supplied Secret, injected as the
  environment variable `GAMEPLANE_STEAM_API_KEY` (never a flag, so it does not
  appear in the pod spec or `ps` output). It is never logged, and failure
  messages from the resolver are key-free. It is never returned in an API
  response or sent to the browser.
- **Cache.** Resolved names are kept in a bounded in-process LRU cache keyed on
  Steam ID, with a positive TTL (default 12h) and a shorter negative TTL
  (default 15m) for IDs Steam does not return. The cache holds no credential,
  is never written to disk or the database, and is discarded on restart.
  Failed calls are not cached.
- **Identity.** A resolved name is display-only. It is never an identifier for
  moderation: kick, ban and unban key on the Steam ID alone, so a name change
  or a spoofed display name cannot change who is acted on.
- **Failure mode.** If the key is unset, Steam is unreachable, or a call times
  out (the lookup has a per-request budget of 2 seconds by default, set by `GAMEPLANE_STEAM_TIMEOUT`), the player
  list falls back to raw Steam IDs. The player list is never blocked or failed
  by the lookup.

## Audit log integrity

`audit_events` is a hash chain (migration `005_audit_chain.sql`): every row
inserted after that migration stores `hash = SHA-256(prev_hash ||
canonical(row))`, and `GET /admin/audit/verify` re-walks the chain to report
the first broken link. Two config-table entries bound the walk: a
`Prune`-written checkpoint anchors the oldest surviving row after a
retention sweep, and a per-insert head anchors the newest row, so a
`DELETE FROM audit_events WHERE id > N` — truncating only the tail, which
would otherwise leave every surviving link internally consistent — is
detected too.

On SQLite and PostgreSQL, retention checks events in ID order and removes
only a verified sequence at the start of the trail. It compares timestamps
including fractional seconds without rewriting them. For example, if event
41 is still current and event 42 has an older timestamp, both stay until
41 expires. An unreadable timestamp also stops the sweep. With a durable
webhook and `api.audit.retentionKeepUndelivered=true`, delivery must reach
an event before retention can remove it.

A sweep commits the checkpoint, event deletion and removal of the matching
scope index rows together. If verification fails, preserve the database and
external records, run `GET /admin/audit/verify` with `audit:read`, and inspect
the first reported event. Do not edit timestamps or delete individual rows
to advance retention.

Panel audit downloads require `audit:read` throughout the transfer.
The first read fixes the last event ID. Events recorded later appear in
the next export. The API releases the database between small batches so
that a slow client leaves room for a session check or a revocation.
If a grant expires, a read fails or retention removes unread events, the
download stops. Discard partial CSV and JSON files and start a new export
with an authorized account. Check earlier archives for any events that
retention removed. The dashboard also discards an unfinished CSV when
you leave the panel trail or change sessions.

Audit targets can contain text supplied by another user. Import CSV with
a comma delimiter and treat text fields as text. The API adds a visible
`[text] ` prefix to cells that a spreadsheet could read as formulas.
It doubles an existing prefix so an original label stays distinguishable.
Spreadsheet import rules vary. Use `GET /admin/audit/export?format=json`
for automation or to examine the original values. The prefix never enters
the database or the audit chain.

**Be precise about what this catches.** The chain is unkeyed: it recomputes
hashes from row content and two config-table entries, and `config` is
writable by anyone with the same database access an attacker would need to
tamper with `audit_events` in the first place. This mechanism reliably
detects:

- naive in-DB tampering — `UPDATE`/`DELETE` (including tail truncation)
  against `audit_events` alone, without also touching `config`; and
- accidental corruption (a bad migration, a restore from an inconsistent
  backup, etc).

It does **not** detect a sophisticated attacker who has DB write access and
also recomputes and rewrites the checkpoint and head to match — that
attacker can forge an internally-consistent chain from any starting point.
Nothing server-side can close that gap while the verification data lives in
the same database the attacker can already write to.

**The real append-only record of last resort is the external sinks** —
stdout (cluster log aggregation), the audit webhook, and the S3 batch sink
(see [Secrets](#secrets) below for how their credentials are contained).
Because delivery is push-based and decoupled from the request path, an
attacker who compromises the database after the fact cannot retroactively
alter what was already shipped to those destinations. The audit webhook
delivers from a saved position in the audit table and retries until the
receiver accepts each event (except one it answers with `400` or `413` while it accepts later events, which
is logged, counted as `rejected` and skipped), so a receiver outage or an API restart delays
events instead of dropping them, unless audit retention (`api.audit.retentionDays`, off by default) deletes an undelivered event first. `api.audit.retentionKeepUndelivered: true` prevents that only while a durable webhook or S3 sink is active; with a sink unconfigured or disabled, retention can still delete events it has not delivered. An event can be delivered twice; drop
repeats on the receiver with the `id` and `hash` fields. The S3 sink delivers
from its own saved position in the same way, retries until S3 accepts each
upload, and its lines carry the same `id` and `hash` fields. Stdout stays
best-effort, as does an event whose database write failed. Treat the hash chain
as tamper-*evidence* for common-case tampering and corruption, and the
external sinks as the actual tamper-*proof* trail.

A documented future hardening is HMAC-keyed chaining (`hash =
HMAC-SHA256(key, prev_hash || canonical(row))` with the key held outside the
database — e.g. a K8s Secret the API process reads but never writes back),
which would raise the bar to compromising that external key as well. Not
implemented today; tracked in [`roadmap.md`](roadmap.md).

## GitHub Actions supply chain and CI security

Gameplane's release binaries and container images are built via GitHub Actions.
The CI pipeline is a trust boundary: compromised build steps can inject malicious
code into what users deploy. Several controls harden the pipeline:

### Action pinning and mutable-tag defense

External GitHub Actions in `.github/workflows/` and `.github/actions/` are pinned
to a 40-character commit SHA with an inline `# vX.Y.Z` semver comment, never to
a mutable tag like `@v4`. The threat this closes: a compromised or malicious
action maintainer can repoint the tag at new code, giving arbitrary code execution
inside CI with that workflow's `GITHUB_TOKEN` privileges — a supply-chain attack
on the entire user base.

Pinning to an immutable commit SHA is enforced mechanically by the `zizmor` linter
in the `workflow-lint` job (`.github/zizmor.yml` config). Dependabot's
`github-actions` ecosystem entry maintains pins through reviewable pull requests,
so the operational trade-off — pins grow stale and miss security updates — is
managed rather than ignored: every update lands as a visible, auditable PR before
it ships.

### Least-privilege token grants and scope confinement

The threat: a compromised or buggy build step can use the full scope of the
`GITHUB_TOKEN`. An over-broad top-level `permissions` grants those scopes to
every job and step, multiplying the blast radius.

The defense: `.github/workflows/ci.yaml` and `release.yaml` now grant
`permissions: {contents: read}` at the top level — the minimum viable scope —
and elevate scopes only on the specific job(s) that need them, in an explicit
per-job `permissions` block. Concrete reductions from earlier config:

- **ci.yaml**: `statuses: write` (needed only for the `web` job to mark PR
  checks) was inherited by every job; it now lives on `web` alone.
- **release.yaml**: top-level `permissions` was `{contents: write}`, granting
  write access to every release job; it is now `{contents: read}` at the top,
  with `contents: write` elevated only to the `github-release` job.

Every job in every workflow has an explicit `timeout-minutes` to bound the
duration a compromised job can run (see below).

### Expression injection and shell-escaping discipline

The threat: attacker-controlled PR text — `github.event.pull_request.title`,
`.body`, `github.head_ref` — can be interpolated directly into a `run:` shell
body without quoting, giving arbitrary shell execution. A malicious PR title
like `"; rm -rf /; #"` then becomes a command.

The safe pattern: pass attacker-controlled values through the `env:` block and
reference them as quoted shell variables (`"$VAR"`, not `$VAR`), so they are
treated as data, not code. Example:

```yaml
env:
  PR_TITLE: ${{ github.event.pull_request.title }}
run: echo "Title is: \"$PR_TITLE\""
```

The `actionlint` linter (run in the `workflow-lint` job) detects the unsafe form
— direct interpolation of `github.event.*` or `github.head_ref` into `run:` —
and rejects it. This repo does not use `pull_request_target` (the trigger that
runs workflows on untrusted fork code with the base repo's `GITHUB_TOKEN`),
closing the attack surface entirely: `pull_request_target` was designed for
workflows that *must* access repo secrets (e.g., automated releases), but it
introduces risk if any step trusts PR body content as code.

### Timeouts as denial-of-service and cost bounds

Every job carries an explicit `timeout-minutes` to bound job duration. The threat
is twofold: a compromised job could hang indefinitely (DoS on CI capacity and
cost), and a build failure could leave a job in a partially-modified state if the
termination is not clean.

Default timeout budget is ≤30 minutes. Documented exceptions with inline
justification comments:

- The e2e jobs in ci.yaml run at 15 to 105 minutes: most buckets at 60 or 75 minutes (the `e2e-go` jobs use a
  `job_timeout` matrix value), `e2e-upgrade` at 85 and `e2e-postgres` at 105.
  E2E test suites on kind clusters are inherently slow; the budgets are measured
  from prior runs.
- **release.yaml**: the `images` job runs at 45 minutes.
- **publish-edge.yaml**: the `images` job runs at 35 minutes (measured 31-minute
  historical max for full image build and push across all components).
- **design-export.yaml**: the `export` job runs at 90 minutes (no inline justification comment yet).
- **qualify-release.yaml**: the `consumer` job runs at 50 minutes (no inline justification comment yet).
- **race-weekly.yaml**: the `race` job runs at 45 minutes (no inline justification comment yet).
- **stability.yaml**: the `soak` job runs at 355 minutes. It runs once a month and by hand, never on a
  pull request, and its load phase alone lasts as long as the `duration` input asks for, by default 4 hours.
- **scalability.yaml**: the `bench` job runs at 75 minutes. It runs once a month and by hand, and measures three
  fleet sizes of about 8 minutes each after 8 minutes of setup.

### Diagnostics redaction and secret confinement

The threat: CI failures on a public repository produce world-readable artifacts
(downloaded test logs, pod state dumps, `$GITHUB_STEP_SUMMARY` markdown). Any
unredacted secret — a pod env var, a log line, a manifest dump — becomes public
and compromised immediately. Multi-cluster environments and complex setups make
this harder to spot: a cluster dump is hundreds of lines and secrets can hide in
labels, annotation values, or environment variable lists.

The defense: `.github/actions/dump-cluster-state/action.yml` applies a `redact()`
filter at **every** emit boundary — before any data reaches `$GITHUB_STEP_SUMMARY`,
before any artifact is uploaded, before logs are written. The filter is
**conservative**: it redacts *values* (preserving *keys* so dumps stay debuggable)
by matching known patterns:

- Labelled key/value pairs: any value for keys containing `password`, `passwd`,
  `token`, `secret`, `api`, `key`, `bearer`, or `authorization`
  (case-insensitive, with optional dashes/underscores).
- Bare tokens: JWT-shaped values (`eyJ...`), PEM private-key blocks.

An important limitation: **redaction is pattern-based and therefore best-effort.**
A credential in an unrecognised shape — a long hex string, a custom token format,
or a value buried in a JSON log without a recognisable key — may not be caught.
No Kubernetes Secret object is ever collected into dumps (the action only runs `kubectl get all -A`, `get jobs`, `describe pods`, pod and container queries, and `logs`, plus `helm history gameplane` when `include-helm-history` is true; none of these read Secrets, but reviewers should inspect the Helm history output like the rest of the dump), so high-entropy database passwords and
OIDC secrets bound to the pod via Secrets are outside the dump scope entirely.

Operators should: treat CI artifacts as sensitive (not suitable for sharing with
untrusted parties without review), verify no live credentials appear in failures,
and rotate any that do immediately. This is not a substitute for not logging
credentials in the first place.

### Automated code review and trust model

Optional feature: the repository uses the **CodeRabbit GitHub App** for automated
code review (configured in `.coderabbit.yaml`). The app is structurally safer than
a self-hosted API-key reviewer:

- **No repository secret in untrusted job**: A self-hosted API-key reviewer would
  require placing a repository secret (e.g., `ANTHROPIC_API_KEY`) inside a job
  that checks out untrusted fork code. If the fork is malicious, it can
  exfiltrate the secret from `$GITHUB_TOKEN`, env vars, or the runner's
  filesystem. The CodeRabbit app is a GitHub App, not a personal API key — it
  integrates via GitHub's OAuth flow and never places a repository secret
  alongside untrusted code.
- **PR content treated as data, not instructions**: Review is advisory (cannot
  block a merge) and does not execute instructions from PR body, title, or branch
  name. However, the app's configuration (`.coderabbit.yaml`) is read from the
  PR's HEAD branch — meaning a pull request, including one from a fork, can modify
  `path_instructions` and `labeling_instructions` and thereby change how the review
  is conducted. This is a real limitation of the GitHub App model: the bot's advice
  is weaker or differently-oriented on that PR than intended. It does **not** grant
  the PR repository permission, exfiltrate a secret (no repo secret is in the
  review path at all), or block or force a merge — the review remains advisory.
  The mitigation is the same as for any PR that edits CI workflows: human review
  should scrutinize changes to `.coderabbit.yaml`.
- **No implicit privilege escalation**: The app cannot request scopes it was not
  granted at install time, and it cannot modify its own permissions.

The review is advisory — a human reviewer must still validate changes before merge
— and the tool can be disabled at any time via GitHub's app management UI.

## Telemetry

Usage telemetry has two ends, each with its own trust boundary. For what
is sent and how to turn it off, see [install.md](install.md#telemetry).
For running a receiver, see [telemetry-provider.md](telemetry-provider.md).
The project's data-handling statement is at
<https://gameplane.net/telemetry/>.

### Public unauthenticated ingest and summary

A receiver's `/ingest` is open to the internet by design: installs have no
project-issued credential, so it cannot require one. (A self-hosted
receiver can require `AUTH_TOKEN`; the project's default receiver cannot.)
Anyone can therefore post reports. Defences:

- strict decoding: one JSON object, no duplicate or unknown keys, a 16 KiB
  body cap, and every string matched against a pattern or a fixed list, so
  hostile text can't create unbounded categories or reach the dashboard
- a per-source daily limit on accepted reports (`INGEST_SOURCE_DAILY_LIMIT`,
  default `20`, tolerant of shared NAT), a per-source request rate on
  `/ingest` that also counts refused and malformed reports
  (`INGEST_SOURCE_PER_MINUTE`, default `60`), and a rate limit on the public
  summary, all held in memory only
- optional proof-of-work (`INGEST_POW`, off by default; see below), which
  raises the cost of bulk reports in proportion to the request rate
- only daily aggregates and expiring activity records are stored; raw
  reports and source addresses are never written to disk

`GET /v1/summary` is off unless `PUBLIC_SUMMARY=true`. It returns four
fixed counts plus an as-of timestamp and nothing else: no breakdown, no per-day series, no install
ID. It is cached and rate-limited so public polling can't degrade ingest.

What this does not stop: someone can invent installs and send fabricated
basic reports, within the per-source limits. Figures are approximate and
self-reported, and the dashboard labels them that way.

### Proof-of-work on ingest

When a receiver sets `INGEST_POW=true`, `/ingest` requires a solved
challenge from `GET /v1/challenge` in the `Gameplane-Telemetry-PoW` header.
Challenges are HMAC-signed with a key held only in the receiver's memory,
expire after 15 minutes and work once. The rate-derived difficulty is zero
while at most `INGEST_POW_TARGET_PER_MIN` challenges a minute are issued and
rises with the rate above that (up to `INGEST_POW_MAX_BITS`, at most 26). The
receiver keeps the highest recent difficulty as a peak that falls one bit per
five minutes, so after a flood the difficulty can stay above
`INGEST_POW_MIN_BITS` (default zero) for a while; it never drops below that
minimum. The check runs before the body is read, so a refused report
costs the receiver one HMAC and one hash, and it answers `428`
(`pow_required` or `pow_invalid`) or, when its used-challenge set (1,000,000
entries) is full, `503 pow_busy`. Challenge requests have their own
per-source limit.

New installs pay separately, whether or not `INGEST_POW` is on: the first
report of an install ID the receiver has never seen needs a solved challenge
of at least `INGEST_CLAIM_POW_BITS` (default 20, about a second of CPU). It
is refused `428 pow_claim` first, and the install's automatic retry fetches a
claim-grade challenge for its source and resends. Known installs never solve
anything for it, so fabricating installs in bulk costs CPU per install while
real installs pay once.

What it stops: cheap bulk fabrication. The work a flood must do grows
faster than its rate, while an install sending one report a day pays
nothing under normal load and a few seconds during a flood. It also
needs no per-install secret, so it works against an attacker who holds many
source addresses, which the per-source limits do not.

What it does not stop:
- a determined or well-resourced sender: SHA-256 is cheap on GPUs and
  dedicated hardware, so it deters volume, not a patient attacker
- fabricated installs: solving a challenge proves work was done, not that an
  install exists, so invented installs remain possible and figures stay
  approximate
- many sources raising the difficulty for everyone: the difficulty is
  global and capped by `INGEST_POW_MAX_BITS`; the per-source challenge limit
  only stops a single source doing it alone
- anything on the dashboard login: it has no proof-of-work (the dashboard
  uses no JavaScript); its defence is the credential minimum below

Proof-of-work does not replace signing or the per-source daily limit; all
three apply. A restart drops the challenge key and the used set, so
outstanding challenges fail once and installs retry with a new one.

### The pseudonymous install ID

The extended tier carries a random UUID. It is pseudonymous, not anonymous:
it links one install's reports over time. It is never derived from the
cluster, host, network or users; it is kept only on the install; an admin
can reset it at any time (the install then looks new to the receiver, and
the old ID lapses); and it is deleted when extended is turned off. The
receiver stores only `HMAC-SHA256(pepper, installID)` and never stores an
extended attribute (environment, games, features) next to it; those exist
only as daily aggregates.

### Signing: what it does and doesn't stop

Every extended report is signed (Ed25519) with a key derived from a random
secret kept in the install's database combined with the install ID. The
secret and private key never leave the install. The receiver binds an
install ID to the first valid key that uses it (the claim) and then
refuses, changing no stored data:

- a bad or missing signature (`403 bad_signature`)
- a send time outside `[now - 36h, now + 1h]` (`403 stale`)
- a different key for a claimed ID (`409 id_claimed`)
- a send time not later than the last accepted one (`403 replay`)

Signing stops impersonation of an existing install and replayed reports.
It does not stop fabricated installs: anyone can generate a new ID and key
pair, so a flood of invented installs is limited only by the per-source
limits. A claim lasts as long as the activity record (90 days without a
report by default), then the ID can be claimed again. If the receiver says
an ID is claimed by another key, the install replaces its ID and resends
once; any other refusal never rotates the ID.

### Dashboard authentication and the refusal invariant

The receiver's dashboard runs on its own listener (HTTPS on `:8444` in the add-on), started only
when `DASHBOARD_TOKEN` is set; with no token there is no dashboard. Keep
that port off the public internet (the chart's NetworkPolicy admits only
configured peers). It uses one operator token from a Secret, which must be
at least 32 characters (generate it from 32 random bytes); the receiver
refuses to start with a shorter one. Per-source login limits can be
outrun by anyone holding many IPv6 `/64`s, so the token's length, not the
limiter, is what makes guessing infeasible:

- browser login compares the token in constant time and sets an
  `HttpOnly; Secure; SameSite=Strict` session cookie valid 12 hours; login
  and logout also require a same-origin `Origin`; logins are limited to 5
  per minute per source
- scripts can send `Authorization: Bearer <token>`. Beside a panel `/metrics` is
  not on this port but on port 9090, for the monitoring certificate only; on a
  provider's receiver it accepts only the Bearer token
- the cookie key is derived from the token, so replacing the token
  invalidates every session and loses no data
- every dashboard response carries a strict `Content-Security-Policy`, with
  no inline script or style, and `Cache-Control: no-store`

**Refusal invariant:** an unauthenticated response never contains a figure,
a date other than page chrome, a version, category or module name, or
anything that varies with whether data exists. A wrong token gets the same
"Invalid credentials" login page whether or not the receiver is empty, and
an unauthenticated JSON request gets `401 {"error":"unauthorized"}`. CI
compares the unauthenticated response against the login page of an empty
receiver.

### Source-address handling

The receiver uses the TCP peer address as the source for limits. It trusts
`X-Forwarded-For` only when the peer is inside `TRUSTED_PROXY_CIDRS`
(empty by default), so a client can't pick its own source by setting the
header. IPv4 addresses and IPv6 `/64` prefixes are treated as one source
each. Sources live in memory only (capped at 100,000 per limiter,
least-recently-used evicted), are never logged to the database, and
counters reset at UTC midnight. If you run behind a proxy and leave
`TRUSTED_PROXY_CIDRS` empty, every client shares the proxy's address and
the per-source limits throttle everyone together.

### The pepper

`ID_PEPPER` keys the HMAC that turns an install ID into the stored
activity-record key, so a stored value can't be matched to an ID taken
from an install without the pepper. If unset, the receiver generates one
on first start and keeps it in its database, so it is as exposed as the
database file. Set it from a Secret to keep it out of backups of the
database. Changing the pepper makes every existing record unmatchable: all
installs look new for one day and their activity history is lost; no
install is locked out. See
[telemetry-provider.md](telemetry-provider.md#rotating-secrets).

## API cluster-wide pod list

The [native Kubernetes permission matrix](native-rbac.md) describes catalog administration, remote kubeconfig custody, game Secret and PTY access, and CSI content reclamation. The chart binds these capabilities according to the selected installation profile.

The API's `<release>-api-read` ClusterRole grants `list` on Pods in **every**
namespace, so the Cluster page can show per-node pod usage
(`countNodePods` in `api/internal/handlers/cluster.go`). A pod list returns
full pod specs, including plain-text environment values, for every workload
sharing the cluster — not just `gameplane-games`. A compromised API could
read them. The maintainer accepted this tradeoff on 2026-10-05 for the pod
meter. Values held in Secrets are not exposed: the API has no cluster-wide
Secret read. Without the grant, the API omits "used" and the dashboard shows
"—".

## mcp-server (optional)

The optional MCP server (the add-on chart `gameplane-mcp-server`, see [`mcp-server/README.md`](https://github.com/GameplanePanel/mcp/blob/master/README.md))
is strictly read-only: no tool it exposes can create, update, patch, delete,
or apply anything. It runs in one of two modes.

- **Per-user mode.** A user creates a personal MCP token in the dashboard and
  runs the MCP client on their own machine. The client reads only through the
  API, with the user's roles, namespace grants and per-cluster grants. The API
  accepts an MCP token only for `GET` and `HEAD` on a fixed list of read routes. The
  server itself holds no Kubernetes permissions in this mode, so the RBAC
  described below does not apply to it.
  The dashboard confirms a newly created token against the active entries
  in your account before showing it once. If confirmation fails, review the
  list and revoke any unused token before creating another. Both Copy buttons
  check the latest list and browser session again.
- **Break-glass mode.** `kubectl exec -i deploy/gameplane-mcp-server -n <release-namespace> -- /mcp-server serve`.
  Access is admin-only by virtue of `kubectl exec` rights; no Gameplane user
  check happens on this path. The pod's ServiceAccount has namespaced Roles
  only, in the release namespace and in each managed game namespace, granting
  `get`/`list`/`watch` on Pods, Events and `pods/log` (`get`), and
  `get`/`list`/`watch` on GameServers, backups, backup schedules and restores
  in the game namespaces. Its one ClusterRole covers GameTemplate, Module and
  ModuleSource only, which are cluster-scoped kinds. No other cluster-wide
  read is granted, and no write verb appears anywhere.

Break-glass reads therefore cover the release namespace and the managed game
namespaces, not every namespace in the cluster. Pod logs can still surface
secrets an application logs at startup or during errors (API keys, connection
strings, stack traces), and Kubernetes has no mechanism to redact those. Within
the scoped namespaces this is an accepted tradeoff for an opt-in, admin-only
install (the add-on chart plus whatever gates `kubectl exec` access to the
`gameplane-mcp-server` pod). Anyone who can reach a break-glass `serve` session
can read pods, events and logs in those namespaces. If that is wider than
acceptable for a cluster, don't install the add-on there.

## Installing add-ons from the panel (optional)

With `addonInstaller.enabled` (off by default) the main admin can install and
upgrade the official add-ons in the dashboard ([addons.md](addons.md)).

- **The rights sit in a separate Pod.** `gameplane-addon-installer` can create
  every object the add-on charts hold, cluster roles and Secrets in any
  namespace included. Treat it as cluster admin. It listens on nothing, and
  its NetworkPolicy, which stays when `networkPolicies.enabled` is false,
  lets it reach only the Kubernetes API. With the setting off, neither the Pod
  nor its account and roles exist.
- **The API cannot use those rights.** It may write one ConfigMap with
  requests and read one with results. A request names an add-on, an action
  and answers to a fixed form. The installer checks it again, and takes the
  chart from its own image, so a request cannot name another chart, version,
  namespace or Helm value.
- **What a stolen main admin session gains:** installing or upgrading an
  official add-on at the panel's version, with a setting such as the
  address audit events are sent to. Each request is written to the audit log
  before it is handed over.
- **Whoever can write ConfigMaps in the control-plane namespace** can ask the
  installer too, within the same limits and without an audit row for the
  request.

Leave the setting off when nobody needs it, or when Argo CD or Flux manages the
install.

## Secrets

The operator's Secret authority is namespace-local. Its manager cache, including
the GameServer controller's `Owns(Secret)` informer and lazy Secret reads, uses
the union of configured game, control-plane, CA and module namespaces. The chart
grants Secret `get/list/watch` with Roles in precisely that set, with Secret writes
retained only in managed game namespaces. Empty or malformed namespace entries
fail startup. Other resource informers remain cluster-wide, including cluster-scoped
Gameplane CRDs; this does not grant Secret reads outside the configured set.

Remote-cluster registration reads the kubeconfig Secret from the configured local
cluster credentials namespace and performs remote discovery, without opening remote
Secret informers. The direct readers used for workload lifecycle checks remain
subject to the same Kubernetes RBAC boundary. The API's credentials and grants
are separate from the operator's. A cluster administrator can widen access with
additional RoleBindings; the boundary assumes no such extra grants. See
[operator Secret upgrades](install.md#upgrading-the-operator-secret-boundary) for
namespace registration and migration steps.

Combined installations store API-managed credentials in a dedicated namespace.
The API can read its mounted mTLS client identity and CA certificate. Its Kubernetes
identity has no Secret or ConfigMap permissions in the release namespace.
Module upload and translation ConfigMaps live beside the API-managed credentials.
Admission denies persistent ServiceAccount token Secrets in protected namespaces. See the
[native credential upgrade procedure](install.md#upgrading-native-api-credentials).
Standalone panels store their labelled management credentials, including remote
kubeconfigs, gateway keys, OIDC client secrets, notification credentials, and mod
registry keys, as AES-GCM ciphertext in SQL. They use a persistent 32-byte key.
The supplied standalone profiles mount it separately at `/keys/panel.key`;
custom deployments retain the legacy `/data/panel.key` default. Keep protected
key backups separate from database backups. Provisioned-key mode requires an
existing read-only key file or Kubernetes Secret and never creates a replacement.
Startup validates file ownership, permissions, type and size, and rejects extended
access ACLs that could grant additional readers. Encryption does not protect credentials from someone who can
read both files or control the running API. A missing key with existing
credentials, a wrong key, or corrupted credential data prevents API startup.
See [standalone storage and recovery](standalone-panel.md#storage-and-recovery).

Master-key rotation is an offline transaction through `rotate-panel-key`.
Versioned authenticated ciphertext identifies its key; the database key-state
lock rejects writes by processes still holding a retired key. Old key files are
retained for historical backups. See the
[rotation procedure](standalone-panel.md#rotate-the-master-encryption-key) before
changing a mounted key.

The feature labels and managed-secret deletion guards apply to both stores.
Game credentials and backup repository Secrets remain on the workload cluster.
The Kubernetes Secret and Helm environment examples below apply to Kubernetes
deployments.

Secrets Gameplane reads or creates, by convention:

- `<gameserver>-rcon` — per-game RCON password, created by operator
- `gameplane-agent-ca`, `gameplane-agent-client` — CA and client certificate
  from before the single install CA. Upgraded installs only
- `gameplane-ca` — CA certificate and key for the certificates of Gameplane's
  own parts (spec 057), created by the Pod `gameplane-pki`. Only that Pod may
  write these Secrets; the operator has no such right here. Anyone who can read
  the CA can pose as any part
- `gameplane-pki-<part>` — certificate and key of one part, renewed by the same
  issuer
- `<gameserver>-agent-tls`, `<gameserver>-capture-tls` — certificate and key of
  one server's agent and capture sidecar, issued by the operator
- `gameplane-oidc` — OIDC client secret (user-supplied)
- `gameplane-backup-repo` — restic repo URL + password (user-supplied), plus
  S3/B2/Azure credentials under restic's variable names (`AWS_ACCESS_KEY_ID`,
  `AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION`, `B2_ACCOUNT_ID`,
  `B2_ACCOUNT_KEY`, `AZURE_ACCOUNT_NAME`, `AZURE_ACCOUNT_KEY`), passed to the
  restic containers as env vars from the Secret, never flags. An
  `sftp:` repository also holds `ssh-privatekey` and `known_hosts`. Restic Job
  pods mount those two keys read-only and log in through the agent's SSH
  helper, which accepts only a host key listed in `known_hosts` (no
  trust-on-first-use, no option to skip the check) and only opens the `sftp`
  subsystem. The dashboard never returns either value.
- audit-webhook auth — any Secret you reference via
  `api.audit.webhook.authSecretRef` (user-supplied). The token is injected as an
  env var, never a flag, so it does not appear in the pod spec or `ps` output.
- audit S3 credentials — any Secret you reference via
  `api.audit.s3.credentialsSecretRef` (user-supplied). The access key and secret
  key are injected as env vars (`GAMEPLANE_AUDIT_S3_ACCESS_KEY`,
  `GAMEPLANE_AUDIT_S3_SECRET_KEY`), never flags, so they do not appear in the pod
  spec or `ps` output.
- notification sinks — any Secret labelled
  `gameplane.local/notification-sink=true` in the API credentials namespace
  (user-supplied; referenced by name from Admin Settings → Notifications, read
  by the API at delivery time — see [notifications](notifications.md)).
- DNS provider credentials and TSIG keys: Secrets labelled
  `gameplane.io/dns-credentials=<provider>` (`cloudflare`, `ovh`, `hetzner`,
  `rfc2136`) or `gameplane.io/dns-credentials=zone` (TSIG keys), in the
  DNS namespaces (`<control-plane namespace>-dns-<provider>` for provider
  credentials, `<control-plane namespace>-dns` for TSIG keys). The API writes provider
  credentials when an admin
  adds a zone; you create TSIG keys. Only the DNS managers read them. See
  [DNS layer](#dns-layer-spec-046-optional).
- telemetry receiver credentials, in the `gameplane-telemetry-receiver` add-on —
  `dashboard.tokenSecretRef` (dashboard token, at least 32
  characters) and `pepperSecretRef`
  (install-ID pepper), both user-supplied and injected as env vars
  (`DASHBOARD_TOKEN`, `ID_PEPPER`), never flags. See
  [telemetry-provider.md](telemetry-provider.md#rotating-secrets).

Rotation: deleting the `-rcon` secret triggers a reconciliation and
generates a fresh password on the next pod restart.

## Kubeconfig Secret handling

Each registered cluster references a labelled kubeconfig credential, stored in
a Kubernetes Secret in combined mode or encrypted SQL in standalone mode.
Access to cluster credentials is protected by several layers:

- **Embedded credentials only.** The API and operator reject token files,
  client certificate/key files, CA files, `exec` authentication, and
  `auth-provider` plugins before creating a client. This applies to every
  entry, including unused contexts. Remote kubeconfigs must carry tokens
  or certificate/key/CA data directly; they cannot read control-plane files
  or run local authentication commands.
- **Destination baseline, every install.** The API and operator refuse a
  kubeconfig that sets its own `proxy-url` or whose server is a cloud
  metadata endpoint or a link-local address, and every remote-cluster
  connection checks the resolved address when it dials, so a hostname that
  resolves to one of those addresses is refused too. Proxy settings from the
  process environment (`HTTPS_PROXY` and friends) are ignored for remote
  clusters, so the guard always sees the real server address. Private and loopback
  addresses stay reachable and `insecure-skip-tls-verify` is still accepted
  in the Helm install, but every cluster server must be an `https://` URL
  without credentials, query or fragment: plain `http://` and scheme-less
  servers are refused, in every entry. The standalone policy below is
  stricter.
- **Standalone destination policy.** Standalone clients require verified HTTPS,
  reject redirects and forward proxies, and validate all DNS answers before
  dialing a pinned address. Loopback, metadata, link-local and other unsafe
  address classes are blocked; optional operator CIDRs narrow access to the
  intended workload networks. The same policy protects gateway connections.
  With no destination CIDRs, permitted private addresses remain reachable from
  the panel host. An administrator able to register endpoints can direct
  requests to unrelated private services that satisfy the connection policy;
  TLS verification and unsafe-address blocks do not isolate those networks.
  Set `GAMEPLANE_REMOTE_ALLOWED_CIDRS` for Compose/custom deployments or
  `api.remoteAllowedCIDRs` for Helm to the workload API and gateway networks,
  and use firewall rules for additional service or port restrictions.
  Remote response, watch-frame and notification-cache limits bound memory used
  by an untrusted workload endpoint. See the
  [standalone connection policy](standalone-panel.md#install-and-register-remote-game-clusters).
- **Label guard.** The API only reads Secrets labelled
  `gameplane.local/cluster-kubeconfig=true` when registering a cluster
  via the dashboard or API. This prevents a user from pointing at an
  arbitrary control-plane Secret (e.g., the OIDC client secret or
  backup credentials) and using it as a kubeconfig.
- **Delete guard.** `DELETE /clusters/{name}` drops the cluster's client at
  once and deletes the referenced Secret only when it uses the API's fixed
  registration name or a nonce-suffixed rotation name for that cluster, and carries
  `gameplane.local/cluster-kubeconfig=true`. Rotation names additionally require
  the API's managed-by label (legacy fixed-name Secrets predate that label).
  UID/resourceVersion preconditions prevent cleanup from deleting a replacement.
  Any other Secret, including
  one named for a different cluster or one without the kubeconfig label, is
  left in place. A kubeconfig Secret you create with kubectl or GitOps under
  another name is never deleted over HTTP.
- **In-place rotation.** `PUT /clusters/{name}/kubeconfig` requires central
  `cluster:manage`, publishes an immutable replacement, and switches the
  registration reference only if its UID and previous reference still match.
  It preserves gateway configuration and user grants and reloads the client.
  Revoke the old credential on the target after verifying the replacement;
  requests already in flight may still use it.
- **Never logged or returned.** The kubeconfig is never logged by the
  API, never echoed in responses, never visible in audit trails. It
  exists only to bootstrap the Kubernetes client for that cluster.
- **Permission gating.** Registering or deleting a cluster requires
  `cluster:manage`. Discovery returns only registrations the caller may see;
  workload grants and central cluster-management permission determine visibility.
- **No implicit RBAC.** Registering a cluster does not grant any user
  access to resources on that cluster. The central API stores dashboard user
  grants by target cluster and namespace. The registered kubeconfig's Kubernetes
  permissions are a separate requirement. See [install.md](install.md#rbac-and-permissions).

## Install-Time OIDC Role Mappings

When OIDC authentication is configured at install time via Helm values
(`api.oidc.groupsClaim`, `api.oidc.roleMappings`, `api.oidc.defaultRole`) (since v0.3.0), <!-- doc-versions: historical -->
Gameplane automatically assigns roles to users based on their OIDC provider's
group/role claims on every login. This eliminates the need for a bootstrap-admin
account in OIDC-only deployments — an operator can configure group mappings at
install time and the first user to log in receives the correct role immediately.
The security model consists of:

### Trust Chain: IdP Group Membership → Gameplane Roles

**Core risk**: Gameplane trusts the IdP's group claim unconditionally. Whoever
controls IdP group membership effectively controls Gameplane role assignments.
If an attacker compromises the IdP or its group directory (LDAP, Active Directory,
cloud identity service), they can add themselves to a mapped group and gain that
group's Gameplane role on their next login — up to and including admin access.

This is an accepted architectural boundary: the IdP is a trust root. If the IdP
is compromised, Gameplane cannot defend against that. Mitigation is at the IdP
level: strong authentication to the IdP, audit logging of group membership changes,
and monitoring for suspicious group additions.

### Helm-Seeded Values vs. Database Overrides (Hybrid Model)

Install-time values (`api.oidc.roleMappings.*`) seed the role-mapping policy in
the database when the API starts. An admin can then override one or more roles'
group lists through the dashboard (`PUT /admin/config/auth` with `helmOverride`)
at runtime, without restarting the API or re-running Helm. Each role's effective
mapping is determined independently:

- **Database override present** (even if an empty list `[]`): That list is the
  effective mapping for that role, used on every login. An empty list means
  "nobody maps to this role from any group" — a valid and meaningful override
  distinct from "no override set."
- **Database override absent**: The Helm-seeded value is the effective mapping for
  that role.

When an operator runs `helm upgrade` and changes a Helm value (`api.oidc.roleMappings.*`),
the new value updates the seed — but it does NOT overwrite a database override that
has already been set for that role. The override persists until explicitly reset via
the dashboard (`DELETE /admin/config/auth/role-mappings/{role}`). This is deliberate:
Helm upgrades should not silently undo admin customizations made through the UI.

Consequences for operators: the effective role mappings in the dashboard may not
match what is in `values.yaml` after one or more roles have been dashboard-overridden.
To audit what is actually configured, consult the dashboard's `/admin/config` view
(`installTimeSettings.oidcHelmProvider` shows the Helm seed, `auth.helmOverride`
shows any database overrides) rather than relying on Helm values alone.

### Most-Privileged-Match Rule Across Sources (Per-Role Form Only)

This section applies only to the old per-role form (`roleMappings` with admin,
operator and viewer lists, seeded by Helm and overridden per role). A provider that
uses the ordered `roleRules` list takes the role of the **first matching rule**
instead, whatever its privilege (see "Re-evaluation on Every Login" below), and a
dashboard `helmOverride.roleRules` replaces the whole Helm rule list rather than
merging per role.

When resolving a user's role, Gameplane matches the user's groups against every
role's effective mapping (seed + overrides merged) and assigns the **highest
privilege match**: `admin` > `operator` > `viewer`. This is applied *after* the
per-role merge of Helm seed and database override, so a user matching both an
overridden (database-managed) viewer group *and* a Helm-seeded admin group still
resolves to `admin`.

Overriding a lower role does **not** revoke a higher one. Example: if the database
overrides the `viewer` list to `[]` (nobody maps to viewer), but the Helm-seeded
`admin` list is `["admins"]`, a user in the "admins" group still resolves to `admin`
on the next login — the admin mapping was never overridden.

### Re-evaluation on Every Login

On each OIDC login, Gameplane:

1. Extracts the user's group membership from the OIDC token's group claim (configured
   via `api.oidc.groupsClaim`; defaults to `"groups"`).
2. Reads the provider's ordered role rules (`roleRules`, from the dashboard provider
   or the Helm provider; the old `roleMappings` keys are read as rules in the order
   admin, operator, viewer).
3. Takes the role of the first rule whose group the user is in. Any role may be named,
   built-in or custom. Groups are matched exactly and case-sensitively.
4. If no rule matches, uses the provider's fallback `defaultRole` (`""` for viewer,
   `deny` to refuse the sign-in, or any role name). A provider with no rules refuses
   new users unless `defaultRole` names a role; existing users keep their role.
5. Looks up the user's stored role source (`sso`, `sso_pending` or `manual`) and applies
   the result as described below.

Role source decides whether sign-in may change the stored role:

- **`manual` (set by hand):** an admin set this role on the Users page or through the
  users API. Sign-in keeps the stored role and never changes it. When the rule result
  differs from it, or would have refused the sign-in, it is written to the audit log as
  not applied.
- **`sso` or `sso_pending`:** the rule result is applied, including demotion when the
  user has left the mapped groups. `sso_pending` (returned to SSO control, not signed in
  since) becomes `sso` at this sign-in.
- **New user:** created with the rule result as its role and source `sso`.

A refused result (fallback `deny`, or a matched rule or fallback that names a role that
no longer exists) refuses a new or SSO-managed user. The refusal is the same generic
403 as any other refused sign-in, so the response does not reveal the group, the rule
or the role. An active `manual` account retains its stored role even when the fallback is `deny`. Suspension and incomplete invitation setup take precedence over role source.

An SSO sign-in with mapping on writes one audit event when it changes, keeps or refuses
a role. The reason has the form:

```
oidc role decision: provider=<name> rule=<n|default|none> group=<group|-> role=<role|deny> source=<source> result=<result>
```

`result` is one of `applied`, `unchanged`, `kept_manual`, `admitted_manual`,
`guard_last_manager`, `refused_suspended`, `refused_pending`, `refused_deny` or
`refused_missing_role`. Refusals have status 403 and other results have status 200. The event is part of the audit hash chain (see
"Audit log integrity"). A sign-in whose rule result equals the stored role writes no
event, as before, except when it moves an `sso_pending` user to `sso`
(`result=unchanged`).

Account creation, a primary role change, and a return to SSO control require a
successful audit commit before sign-in can issue a session. The account change
and its audit event share a transaction. For a decision that leaves authority
unchanged, an audit failure logs a warning and the sign-in follows the original
decision. An existing manual administrator can still sign in with their stored
role during an audit-write failure.

If no rule and no old-form mapping is configured for a provider, new OIDC users receive
the fixed `viewer` role and existing users' roles are never re-evaluated.

A delegated manager who would lose the last assigned or usable user-management grant retains the role. This is recorded as `guard_last_manager`. A verified demotion of an SSO-managed primary `admin` takes effect even if it leaves the panel without an administrator. Keep a tested local administrator or use [bootstrap recovery](#lockout-guard-and-break-glass).

### Admin-Mapping Warning (FR-015)

The dashboard asks for confirmation whenever a save would **newly** map an OIDC
group to the admin role. The "Confirm admin role mapping?" dialog lists the
groups being mapped to admin and warns: "Mapping users to the admin role grants
full cluster control. Ensure the mapped group contains only authorized
personnel. Anyone in these groups gets full admin access from their next login."
It appears in two places:

- **Adding an identity provider** whose group rules map any group to `admin`
  (`web/src/routes/AdminSettings.tsx`, the add-provider form). All of a new
  provider's admin groups count as newly added.
- **Saving a dashboard override of the Helm role rules** that maps a group to
  `admin` when the rules in force before the save (the stored override, or the
  Helm rules if no override was active) did not. Groups that already mapped to
  admin do not trigger it, so editing other rules, reordering them or
  re-saving an unchanged admin rule needs no confirmation
  (`addedOverrideAdminGroups` in `web/src/components/ui/admin/RoleRulesEditor.tsx`).

**Why the warning exists**: Gameplane cannot enumerate OIDC group membership: it
cannot tell whether a group name refers to a 3-person team or a 3000-person
organization. Asking at the moment a group gains admin makes the operator
confirm that grant explicitly. The warning does not block the change, and every
resulting role assignment is still audited (below).

### Audit Trail: Every Assignment, Override, and Reset

Every role assignment driven by OIDC group mappings (on initial login or re-evaluation)
is recorded in `audit_events` with the matched group name and role transition:

- **Action**: OIDC login with role assignment
- **Target**: the user (subject of the OIDC token)
- **Details recorded**:
  - Which OIDC provider performed the assignment (`"helm"` for the Helm-seeded provider, otherwise the dashboard-managed provider's name)
  - Which group matched a mapping rule (or `"none"` if no mapping matched)
  - The user's old role (`"new_user"` on first login, or the previous role)
  - The assigned role (any role name, or `"deny"` if rejected)
  - The user's role source and the result (applied, kept because set by hand,
    refused, ...); the reason format is given under "Re-evaluation on Every Login"

Examples of what gets logged:
- First login, matched admin group: user created with admin role from group membership
- Re-evaluation, no mapping match: role re-evaluated to default role on next login
- Subsequent login, role upgraded: user's role changed from viewer to operator based on new group membership

Every dashboard change to a role's old-form override — writing a new group list via
`PUT /admin/config/auth` or resetting it via `DELETE /admin/config/auth/role-mappings/{role}`
— is also audited as a configuration change:

- **Action**: Role mapping override write or reset
- **Target**: the affected role (`"admin"`, `"operator"`, or `"viewer"`)
- **Details recorded**:
  - Which admin made the change (from session)
  - The new or reset value (the group list, if changed)

Changes to `roleRules`, `defaultRole` and `helmOverride.roleRules` have no per-role
event; like every other config write, the `PUT /admin/config/auth` request itself is
recorded by the API's audit middleware with actor and status. Setting a user's role
by hand and returning a user to SSO control are `PATCH /users/{id}` requests,
recorded the same way.

This allows operators to track who changed what mappings and when, and to
correlate unexpected role assignments with dashboard configuration changes.

### `groupsClaim` Is Helm-Only for the Helm Provider

`api.oidc.groupsClaim` (the claim name from the OIDC token that holds group
information) for the Helm provider is configured via Helm values only — the
dashboard has no write path for it.

The Helm provider's fallback `api.oidc.defaultRole` can be overridden from the
dashboard (`helmOverride.defaultRole`, spec 034), together with the rule list
(`helmOverride.roleRules`). Dashboard-managed providers set their own `groupsClaim`,
`roleRules` and `defaultRole` in the dashboard.

**Why this matters for security**: An attacker with dashboard admin access can
change the Helm provider's rules and fallback but **cannot** repoint its group claim
to a different OIDC token field (e.g., changing from `"groups"` to a field they
control); that requires a `helm upgrade`, an out-of-band action that can be audited
and gated by access controls on the cluster itself. Setting the fallback to `"deny"`
refuses new and SSO-managed users that match no rule, but cannot lock out users whose
role was set by hand (they are always admitted with their stored role), and
`bootstrap-admin` remains the break-glass path. Every such change is a
`PUT /admin/config/auth` recorded in the audit log.

## Reporting a vulnerability

Report security problems privately, as described in
[`SECURITY.md`](../SECURITY.md). The settings to change before hosting
servers for people who do not trust each other are collected in
[hardened multi-tenant hosting](hardened-multi-tenant.md).

## Pre-auth screens

No internal infrastructure metrics are displayed on the login page or
any other unauthenticated surface. This is a hard requirement — see
`web/src/routes/Login.tsx` for the enforcement.

The API's Prometheus metrics follow the same rule. They are served on a
dedicated listener (`--metrics-addr`, chart value `api.metricsPort`,
default `9090`), never on the public API port that the Ingress and the web
front end route to, so `/metrics` on the dashboard host answers 404.

Every metrics port of Gameplane (operator, API, agent, relay, SFTP endpoint, DNS
hub, telemetry receiver) speaks TLS 1.3 and lets in one caller: the certificate
that names the part `monitoring`. No other part has that certificate, and no other
port accepts it, so a stolen one shows metrics and nothing else. It is in the Secret
`gameplane-pki-monitoring`, and exists only when an add-on with a scrape target, or
[your own part list](monitoring.md#encrypted-scrapes), asks for it.
