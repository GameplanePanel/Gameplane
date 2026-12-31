# api — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** github.com/GameplanePanel/gameplane/api

## Purpose

### Node diagnostic exception (#714)

`POST /servers/{name}:capture-node-enable` and `:capture-node-disable` require
cluster-wide administrator authority in the selected cluster in addition to
capture-management routing; a namespace-only wildcard grant is insufficient.
Enable synchronously audits the server UID and
host-privilege intent before a UID/resourceVersion-fenced patch; audit failure
grants nothing. Generic create/update cannot change `capture.nodeDiagnostic`,
and clones clear it. Generic updates that omit the field preserve its live
value, including clients that omit the entire capture object. Explicit changes
still require the dedicated audited action. Disable requests cancellation of active captures. Other
capture operations retain capture permissions and existing scope/provenance
checks. A node capture's operator annotation and immutable capture UID derive
its diagnostic Service; local and gateway file downloads use UID-bound mTLS
routes. Capture deletion delegates node artifact cleanup to the CR finalizer.

The api module is the REST + WebSocket gateway for Gameplane, serving the web dashboard and external integrations. It exposes the Kubernetes game-server CRDs (GameServer, GameTemplate, Backup, BackupSchedule, Restore, Module, ModuleSource, Cluster) and operator-reconciled state through a type-safe HTTP surface with multi-cluster support, role-based access control, and audit logging.

## Responsibilities

- **REST gateway:** expose CRUD operations on game resources (servers, templates, backups, schedules, destinations, clusters) and administrative surfaces (users, roles, config, audit, notifications, mod registries)
- **WebSocket bridge:** streaming console (RCON/PTY), pod logs, system logs, and real-time events (SSE) — multiplexed per namespace and cluster
- **Authentication:** local argon2id + OIDC via `coreos/go-oidc/v3`; session-based with CSRF; per-IP + per-user rate limiting on login endpoints
- **Authorization.** The primary panel role supplies panel duties. Verified cluster and namespace bindings supply workload duties and optional server-role inheritance. Direct memberships apply to one server UID.
- **Audit:** structured audit log (database + external sinks: webhook, S3, syslog bridge, stdout) with hash-chain integrity; per-user and per-IP tracking
- **Notifications:** watch CRD status transitions (server health, backup outcomes) and dispatch to admin-configured sinks (Discord, Slack, SMTP, webhook, ntfy)
- **Module registries:** pluggable providers (CurseForge, Modrinth, Spigot, Hangar, Nexus, Steam, Thunderstore, Factorio, GitHub, UMod, FTB); live lookup + caching
- **Multi-cluster dispatch:** `?cluster=` selector routes requests to remote clusters via registered kubeconfigs; home cluster is `local`
- **Unified reads:** `/fleet/*` aggregates only the caller's authorized resources across registered clusters, with explicit target identities, target permissions, partial failures and bounded work; it does not schedule or mutate resources.
- **Telemetry:** daily usage reports POSTed to the resolved destination (operator hard-off, bundled receiver, custom endpoint, or the project's default receiver). Two admin-consented tiers: basic (`version`, `servers`, `templates`) and extended (random install ID, environment categories, game and feature counts, signing key, send time; reports are signed). Counts cover every managed cluster: each cluster in the registry except a standalone panel's own client, each read with a 10 s timeout; a cluster whose GameServer, GameTemplate or (extended only) backup schedule list fails is left out of that report. Servers, templates and game counts are summed; extended `env.k8s` and `env.distro` are sets over the reachable clusters, `env.arch` their union, `env.nodes` one band over their total node count, and `env.deployment` is `standalone` or `cluster` (extended schema 2). New installs share both tiers by default once the first-login notice has been shown to an admin; nothing is sent before then. The schedule and consent source live in `telemetry_state` (migration 015), so restarts never send early and replicas share one schedule. When the destination offers proof-of-work challenges (`GET /v1/challenge`), the reporter solves one per request (a challenge above 26 bits is refused)

## Non-goals / boundaries

The API is a **UX layer only** — it reads and writes CRDs but does **not** contain business logic that belongs in the operator-reconciler:
- Do NOT implement "when GameServer is created, also create a default Backup" as an API-side action; the operator owns that as a reconciler side-effect
- Do NOT compute derived state in the handler (e.g., "server is healthy if all containers are running"); the operator computes status and the API reads it
- Do NOT add custom storage to supplement CRDs; operator-authoritative means every mutation goes through K8s objects and the operator reconciles the outcome

## Directory & package layout

```
api/
├── cmd/
│   ├── main.go           # entry point; subcommands: serve (default), bootstrap-admin, gateway, pki, rotate-panel-key
│   ├── pki.go            # pki serve / pki files: certificate issuer of an install without an operator (spec 057)
│   ├── bootstrap.go      # bootstrap-admin implementation
│   └── bootstrap_test.go
├── internal/
│   ├── handlers/         # REST + WebSocket route handlers (lifecycle, users, modules, destinations, config, audit, events, resources, etc.)
│   ├── auth/             # authentication (local argon2id, OIDC, sessions, rate limiting)
│   ├── rbac/             # authorization (role catalog, middleware, permission -> rule mapping)
│   ├── db/               # database driver (sqlite/postgres), schema migrations, query layer
│   ├── kube/             # Kubernetes client wrapper, registry (multi-cluster), server/template helpers
│   ├── audit/            # audit logger (database, webhook sink, S3 sink)
│   ├── httpmetrics/      # HTTP request, stream, database pool and build metrics
│   ├── notify/           # notification delivery (Discord/Slack/SMTP/webhook/ntfy watch -> dispatch)
│   ├── ws/               # WebSocket (console RCON/PTY, pod logs, agent client)
│   ├── registry/         # mod registry providers (CurseForge, Modrinth, Spigot, Hangar, Nexus, Steam, Thunderstore, Factorio, GitHub, UMod, FTB)
│   ├── steam/            # Steam Workshop ID resolver: cache + singleflight-deduped upstream lookups
│   ├── scope/            # namespace + cluster resolution from request context
│   ├── telemetry/        # optional anonymous usage metrics collection
│   ├── themes/           # theme marketplace (spec 043): theme sources, indexer, install/update/remove
│   ├── messages/         # localizable error registry (ids, English ICU, status)
│   ├── httperr/          # error -> HTTP status classification (safe message for client, full error logged)
│   ├── kubeconfig/       # loads remote-cluster kubeconfigs
│   ├── controlplane/     # standalone panel credentials and cluster registrations
│   ├── gateway/          # private mTLS agent gateway
│   ├── gatewayprotocol/  # versioned gateway routes
│   ├── workerconn/       # first connection to a new archive worker (spec 041)
│   ├── access/           # per-server access evaluation and policy snapshots (spec 039)
│   ├── reset/            # access reset checkpoint for the per-server access upgrade
│   ├── signin/           # account sign-in locator and password change marker
│   ├── strictjson/       # strict JSON decoding (rejects duplicate keys)
│   └── [test files]
└── go.mod, go.sum
```

**Key packages and responsibilities:**

- **handlers:** 23+ route groups (Audit, AuthProviderSecrets, Capture, Cluster, ClusterActions, Clusters, Config, Destinations, Events, Lifecycle, ModIDs, ModSources, Modules, ModUpdates, Notifications, Ownership, PodEvents, Registry, RegistrySecrets, Resources, Roles, SystemLogs, Users, WebSocket Mount, ServerAccess, AccessReview, Fleet, Shares, SFTP, Themes, DNS)
- **auth:** SessionStore (CSRF + expiry), Local (argon2id password check), OIDC (provider registry + claim mapping), Registry (auth provider discovery per request)
- **rbac** dispatches panel and workload permissions. The server evaluator combines current role definitions, primary and scoped fleet grants, direct memberships, ownership, Blocks and target-specific prerequisites.
- **db:** driver-selectable (modernc.org/sqlite or pgx/v5 via postgres build tag), migrations (001-012 per dialect in `migrations/sqlite/` and `migrations/postgres/`; 013+ shared and portable in `migrations/common/`), Store (query interface); queries use `?` placeholders, rebound to `$n` by the Postgres connection (`db.Rebind`); migration 015 (`migrations/common/015_telemetry_state.sql`) adds `telemetry_state` (singleton row: consent source, install ID, notice shown time, report schedule `next_due_at`/`last_attempt_at`/`last_success_at`, `last_outcome`, `consecutive_failures`, extended-fallback fields `ext_unsupported_until`/`ext_unsupported_endpoint`, `signing_secret`, `last_id_rotation_at`; seeded in Go by `Store.Migrate` from the existing `telemetry` config value) and `telemetry_notice_acks` (one row per admin who dismissed the notice: `user_id`, `acked_at`, `action`; rows are removed in Go when the user is deleted)
- **kube:** Client (K8s API wrapper), Registry (per-cluster clients from Cluster CRDs), watch (cluster-config sync)
- **audit:** Auditor (insert to DB + distribute to sinks), webhook sink (POST JSON to URL), S3 sink (object storage), hash-chain (detect tampering)
- **notify:** Notifier (watch GameServer/Backup/Restore status, format + deliver to sinks), sinks (Discord, Slack, SMTP, webhook, ntfy); per-sink `language` (BCP 47, optional), rendered from the `notify.*` entries of the language packs; webhook payloads add `language`, `title`, `text`
- **ws:** Mount (WebSocket router), agent-client (JSON agent reads), transport (shared HTTP/WebSocket agent connection), actions (RCON/PTY execution), attach (SPDY proxy), podlogs (live pod logs)
- **registry:** provider types (each implements Search, Versions, ModpackDeps), Set (provider pool with key fallback)
- **scope:** Resolve (the `?namespace=` query or the default; must be an allowed namespace), ResolveCluster (validate `?cluster=` against registry)
- **httperr:** classify error type to safe HTTP status + message; preserve full error server-side
- **themes:** `Service` for theme sources (create/update/delete/refresh, official source seed), the catalog indexer and its scheduler, and per-user install/update/remove (spec 043; see "Theme marketplace" below)
- **telemetry:** destination resolution (`ResolveDestination`), consent, report collection and preview (`BuildReport`), the scheduled reporter (Ed25519 signing, proof-of-work solving, install-ID rotation on `409 id_claimed`)

## External interface / contracts

**Versions:** every route answers at its plain address and under `/api/v1`; both are v1. `versionedPath` (`api/cmd/api_version.go`) removes the prefix before any other middleware, so permissions, audit, limits and timeouts see one path, and audit rows hold the address without a version. `/auth/oidc`, `/shares`, `/healthz`, `/readyz` and `/sftp/v1` have no versioned address. `latestAPIVersion` is the newest version with an address. A later version runs the same code as v1 unless the handler checks `handlers.APIVersion`. The rules for extending v1 and adding a v2 are in [API versioning](../docs/api-versioning.md).

The [OpenAPI document](docs/openapi.yaml) describes every API route: sign-in, parameters, request bodies, answers and status codes. A PR that adds or changes a route updates it too. From the repository root, regenerate the dashboard types with `npx --yes openapi-typescript@7.13.0 api/docs/openapi.yaml -o web/src/api/types.ts`. Keep the source, generated file and `TestServerAccessOpenAPI` in step.

### Entry point: api/cmd/main.go

Subcommands (`gateway` is covered under "Optional private agent gateway" and `rotate-panel-key` further down):

1. **`serve` (default)** — starts the HTTP server
   - **Core flags:** `--addr`, `--metrics-addr`, `--db-driver`, `--db-dsn`, `--log-level`
   - **OIDC flags** (install-time, Helm-seeded): `--oidc-issuer` (https only: an `http://` issuer is refused and OIDC stays disabled, logged at error level), `--oidc-client-id`, `--oidc-client-secret`, `--oidc-redirect-url`, `--oidc-display-name` (login button label, no hostname — pre-auth surface), `--oidc-auto-redirect` (default true; whether the login page skips itself when one SSO provider is the only enabled method, applies to dashboard-managed providers too), `--oidc-groups-claim` (configurable claim name, defaults to "groups"), `--oidc-default-role` (default for unmapped users: "", "viewer", "operator", "admin", or "deny"; with no mappings or rules, "" refuses new users), `--oidc-role-mapping-admin` (comma-separated group names for admin role), `--oidc-role-mapping-operator`, `--oidc-role-mapping-viewer`, `--oidc-role-rules` (JSON array of `{group, role}`, not together with the mapping flags). All have `GAMEPLANE_OIDC_*` env fallbacks (preferred over flags for credentials).
   - **Storage class (report-only):** `--game-data-storage-class` — echoed in `GET /admin/config`'s `installTimeSettings.gameDataStorageClass`, read-only, unaffected by overrides.
   - **Other flags:** `--audit-*`, `--agent-*`, `--namespace`, `--cluster-ops`, `--cluster-external-address` (node-routable API server address used in the join command and downloaded kubeconfig instead of the in-cluster ClusterIP; empty = in-cluster address), `--update-channel`, `--curseforge-api-key`, `--telemetry-endpoint` (https only; empty = the telemetry receiver add-on of this install while its presence record is mounted, otherwise the project's default receiver), `--audit-webhook-url` (https only; empty = the audit syslog bridge add-on of this install while its presence record and token are mounted, otherwise no webhook), `--telemetry-disabled` (hard off, whatever the admin toggles say), `--telemetry-interval` (default 24h, minimum 1m), `--official-module-source` (name of the official ModuleSource, so telemetry can tell official modules from custom ones; empty = every module counts as custom), `--capture-enabled`, `--capture-default-max-duration` (only these two are CLI flags; default/max retention and default max size are `GAMEPLANE_CAPTURE_*`-env-only, no flag)
   - Env overrides via GAMEPLANE_* vars (credentials come from env only, never flags); telemetry also reads env-only `GAMEPLANE_TELEMETRY_AUTH` (ingest token sent verbatim as the Authorization header); the receiver add-on's address comes from its mounted presence record (`addon.Reader`, spec 058) and is used only when it is the Service `gameplane-telemetry-receiver` of the API's namespace
   - Initialize: database + migrations, K8s client, auth (local + OIDC with Helm-seeded provider synthesis), audit (sinks), notifier, cluster watch, telemetry, session GC, capture config
   - Routes all mounted at startup; chi router with security middleware (secure headers, body limit, audit, session auth, RBAC, rate limiting); MountCapture wires capture endpoints

2. **`bootstrap-admin`** — seed or reset the initial admin user
   - Use `--db-driver` and `--db-dsn` to select the database. The same migration and access cutover checks apply as for `serve`.
   - Supply `--username` and a password via `--password-stdin`, `GAMEPLANE_ADMIN_PASSWORD` or `--password`. Optional profile fields are `--email` and `--display-name`. The API stores an Argon2id hash.
   - `--force` resets an existing account's password, promotes it to primary admin, lifts suspension, ends its sessions and deletes its SFTP keys and SFTP password. A pending invitation reserves its username even with `--force`. Choose another name for recovery.
   - `--enable-local-login` also works alone. It preserves the rest of a valid policy. A malformed row blocks recovery unless you also pass `--archive-invalid-auth`, which archives that row and starts with local-only settings. The provider and account changes commit together.

3. **`access-reset`** — move an existing SQLite or PostgreSQL installation to per-server access
   - Use `dry-run` to review the proposed changes. Fence writers and supply `--fence-file` and `--backup-file` to `activate`. Keep the independent audit record and the backup outside the installation.
   - Take a fresh `checkpoint` on the trusted, activated installation with writers fenced. Keep it with the matching backup. `verify-recovery --checkpoint-file` checks the restored policy, audit chain, durable credentials and revocations, including standalone management keys and registration credentials. Older incomplete checkpoints can carry the same version number. Follow the [upgrade and recovery procedure](../docs/upgrades/per-server-access.md) before relying on any backup.

4. **`pki`** — issue the certificates of Gameplane's own parts where no operator does (spec 057, [`pki/specs.md`](../pki/specs.md))
   - `pki serve --namespace` runs the issuer in Kubernetes, as the Deployment `gameplane-pki` of a chart without an operator. `--ca-secret` and `--ca-secret-namespace` name your own CA; `--certificate-lifetime` and `--renew-before` set the times; `--health-addr` answers `/healthz` only.
   - `pki files --dir` writes the certificates of the Docker Compose panel into a folder and renews them; `--once` stops after one pass. It gives each folder to the container user that reads it (`--api-user`, `--web-user`), so it runs as root.

### REST surface (domain-level)

The main listener (`--addr`, default `:8443`) serves these route groups over mTLS, to the roles `web` and `sftp` only (spec 057, `cmd/listener.go`). It has no plain fallback: without `tls.crt`, `tls.key` and `ca.crt` in `--pki-dir` (env `GAMEPLANE_PKI_DIR`) the API does not start and names the missing file. A forwarded client address counts only from the web front end, and then only from `api.trustedProxies`. Refused callers are logged by the name in their certificate and counted in `gameplane_tls_refused_callers_total{reason}`.

`--ingress-addr` (empty by default; the chart sets `:8444` with `web.enabled=false`) serves the same routes over HTTPS without a client certificate, for an Ingress controller that calls the API directly. `/sftp/` is among them: the SFTP endpoint of a remote cluster reaches the panel through its public address. `--health-addr` (default `:8081`, `cmd/health.go`) is the only plain listener: `GET /healthz`, `/readyz` and `/readyz/postgres-ha` answer a status with `ok` or `not ok`, everything else an empty 404 or 405. The kubelet asks there. `/healthz` also answers on the main listener, `/readyz` does not, and the API logs once per outage that the database does not answer. All listener addresses must differ.

Prometheus metrics are not on these listeners: a separate metrics listener (`--metrics-addr`, env `GAMEPLANE_METRICS_ADDR`, default `:9090`, empty disables it; `cmd/metrics.go`) routes only `GET /metrics`, over mTLS for the role `monitoring`, with the certificate in `--pki-dir`. The monitoring add-on's ServiceMonitor scrapes it.

HTTP metrics (`internal/httpmetrics`, mounted before every other middleware): `gameplane_api_http_requests_total{method,route,code}` and `gameplane_api_http_request_duration_seconds{method,route}`, where `route` is the chi route pattern (`unmatched` when none answered) and unknown methods are `other`; streams (WebSocket, SSE, large transfers, followed system logs) are counted when they end, left out of the histogram, and gauged by `gameplane_api_open_streams` instead of `gameplane_api_http_requests_in_flight`. The listener also serves the database pool's `go_sql_*{db_name="gameplane"}` and `gameplane_api_build_info{version}`.

**Public (pre-auth):**
- `/auth/providers` — GET: `{"providers": [{name, kind, label}], "autoRedirect": bool}`, the enabled login methods and the `--oidc-auto-redirect` setting (no version/host/count, login privacy)
- `/auth/locale` — GET: the instance default language tag for the login page, `{"defaultLanguage": "<tag>"}` and nothing else (spec 019; see [Language and localizable errors](#language-and-localizable-errors-spec-019))
- `POST /auth/accept-invitation` consumes the one-time setup token and sets the first local password. Password reset requires an existing password.
- `/auth/login` — POST: argon2id auth + session creation (rate-limited per IP + user)
- `/auth/logout` — POST: session deletion
- `/auth/oidc/{provider}/start` — GET: IdP authorization flow start
- `/auth/oidc/{provider}/callback` — GET: IdP token exchange (rate-limited)
- `/auth/oidc/start` (legacy) — GET: single helm-provider start
- `/auth/oidc/callback` (legacy) — GET: single helm-provider callback
- `/healthz` — GET: the process answers. Served on the health port for the kubelet, and on the main listener for monitoring that asks the panel's public address
- `/readyz` — GET, on the health port only: database readiness, a `PingContext` with a two-second deadline. At most one ping runs at once; concurrent probes return a generic 503 without queueing more database work. Success returns `ok`; unavailable or busy returns only `not ok`. Requests carrying an `X-Forwarded-For` or `Forwarded` header (anything that came through a proxy or ingress) get 404, so public traffic cannot take the slot; kubelet probes send neither. With PostgreSQL, `/readyz/postgres-ha` answers the same way; the staged HA rollout uses it as a capability check. The chart probes every five seconds with a three-second timeout; three consecutive failed probes remove readiness, tolerating brief SQLite connection contention. `/healthz` remains independent of the database, so outages do not trigger liveness restarts.

**Protected (authenticated + RBAC):**
- All six `/fleet/*` reads share a per-authenticated-user token bucket: 60 requests/minute sustained, burst 10. Exhausted requests receive 429 with `Retry-After: 1` before cluster discovery or resource listing. Sessions and routes share the account's budget; users behind the same IP do not. The SQLite API keeps the budget in memory. PostgreSQL replicas share the same account budget.
- `GET /namespaces` lists configured namespaces in the selected registration where the caller has scoped discovery rights or can view a specific server. A browser session without discovery access receives the same empty `namespaces` array for hidden and missing registrations. A personal MCP token keeps its existing `server.cluster_forbidden` response for both. An administrator requesting a missing registration receives 400.
- `/fleet/servers`, `/fleet/backups`, `/fleet/schedules`, `/fleet/restores` — GET, authenticated: unified reads across registered clients and persisted registrations, restricted to configured allowed namespaces. Optional exact `cluster` and `namespace` filters narrow the backend read; omission means all eligible scopes, independent of the old selected-cluster default. Duplicate filters, wildcard IDs and invalid namespaces are rejected. A valid unknown or unauthorized cluster filter returns an empty filtered result without confirming registration existence.
  - The response carries `items`, `partial`, `issues`, `totalReturned` and optional `scopes`. Each item supplies its target `{cluster,namespace,name,uid}`, a permission-filtered resource and the applicable permissions. Server items include the current action projection. Use the target UID to distinguish same-named servers.
  - Server lists include only targets with effective `server.view`. Each field and control uses the current target and its own permission. A same-named replacement has a different identity.
  - Backup, restore and schedule lists check the corresponding metadata view on each server. Broad fleet reads can supply that view within their original scope. Counts, filter choices and issues withhold hidden targets. A failed Restore whose pinned destination no longer exists can appear in fleet history with only its identity, phase and completion time. This requires current fleet reads for both backups and servers, subject to Blocks on the original UID. A replacement with the same name never gains the old row.
  - `scopes` supplies sorted, deduplicated filter choices. A server-only grant reveals a scope through a visible server. The 2,000-scope cap is independent of the item limit. An exact filter can retrieve an authorized scope omitted by the cap.
- `/fleet/inventory` — GET, authenticated: same status envelope, with items `{cluster,name,view,stats}` and cluster-only `scopes`. A whole-cluster grant on the selected registration determines which sections appear. The historical `cluster:read` returns the complete projection. The granular `cluster:health:read`, `cluster:nodes:read`, `cluster:storage:read` and `cluster:usage:read` return connectivity, node identities and readiness, provisioned storage, and aggregate CPU/memory respectively. For usage-only readers, `stats.usage.cpu` and `stats.usage.memory` contain capacity, measuredCapacity and optional used, with no node or workload identities. Namespace-only grants and ownership do not qualify. Node usage retains `used` as absent when unavailable; clients must sum measured used/capacity pairs and show sample coverage rather than treat unmeasured nodes as idle. Storage remains provisioned PV capacity, not disk usage. A node/PV read failure omits that cluster's entire inventory item and reports partial coverage. The granular health projection reads `/version` under the per-cluster deadline. Namespace filters are invalid here.
- `GET /fleet/placements` returns `{cluster,namespace,templates}` for eligible placements. Provisioning requires the parent placement view and `servers:create` or the retained broad create authority. `templates:use` exposes the selected template UIDs and their placement metadata. A whole-cluster `templates:read` can supply catalog visibility. Creation rechecks the chosen registration, namespace and template. The API checks creation rights, selected templates and security fields for all returned placements in one SQL snapshot after verifying the last namespace.
- Fleet bounds and failures: `limit` is 1–2,000 (default 2,000); four workers, at most 128 work scopes (count every eligible cluster and namespace pair for placements), 200 objects per page, 2,000 scanned per resource scope, 10,000 scanned objects per request, a ten-second overall deadline and five-second scope deadlines. Reserve up to one second each for the last scope checks and the shared policy read within the ten seconds. If a check times out, return only verified rows and report an incomplete result without naming the unverified scope. The same applies when a cluster the caller may read does not confirm its identity: an unfiltered read, or a filter that still matches a verified scope, is `partial:true` with one `unavailable` issue whose `cluster` is empty. This covers a stored grant that sign-in could not verify, and a cluster that stops answering after its rows were read. A namespace that is confirmed missing is not reported. An exact filter that matches no verified scope answers like an unknown cluster. Metrics have a one-second sub-deadline. Inventory caps node/PV lists at 2,000 each; placements cap emitted template copies at 2,000. Discovery lists at most 2,000 registrations, while an exact filter directly looks up its registration. Limits/deadlines never become silent empty totals: HTTP 200 retains successful reads with `partial:true` and safe issues (`unavailable`, `forbidden`, `limit`). Issue `cluster:""` denotes a collection-wide limit/discovery problem; raw Kubernetes errors and credentials are never included. Hidden ownership-only scan failures may set `partial` without revealing a scope. Optional Cluster-CRD absence alone permits local discovery fallback; other discovery failures are reported as partial coverage.
- Dashboard and fleet server lists pin the registration and namespace before enumeration. For multiple servers, `/fleet/servers` verifies the original names and UIDs against an independent list with its own continuation tokens, bounded to ten 200-row pages per scope on each pass. A single candidate gets one live read. Only verified rows are projected. A failed verification page reports partial coverage to authorized readers and cannot expose a hidden scope. The single-namespace `/servers` endpoint can use individual reads when its input is only part of a collection. Only unpinned catalog templates can be shared across rows. Both paths recheck the credential, policy and scope before returning results.
- Inventory policy reads group up to 200 consecutive UIDs in one registration and namespace at a time within the same database transaction. Each group shares the underlying role and publication rows. The evaluator checks each server's direct assignments, proof, approved permission epochs, departure history and Blocks independently. A later page failure invalidates the database read. The final read observes revocations made during projection.
- The API reads each pinned template by its exact ConfigMap name and verifies its owner and content. It needs no ConfigMap list permission. With default Kubernetes settings the typed and dynamic workload clients each allow 30 requests per second and a burst of 60. Exact snapshot, origin and departure reads share a separate limit of 200 per second, a burst of 100 and at most 16 in flight per cluster client. Explicit client limits stay in force without a second rate budget.
- For a caller limited to individual servers, the dashboard and fleet lists can rule out unassigned UIDs using current ownership and batched membership reads before loading templates. Every remaining candidate still needs a live access decision. Fleet template lookups leave up to one second of the remaining scope deadline for final policy and identity checks. A missing snapshot, origin or history record marks the result partial only if the affected server passes the final visibility check. If the server was deleted or replaced after it was listed, its row is dropped without a warning. A hidden sibling cannot add a warning to the response. An independent grant can still expose a verified UID. An inaccessible schema masks all configuration values, unavailable declarations grant nothing, and unresolved template role Blocks continue to apply.
- `GET /servers/{name}/access` returns action availability for the selected live target. `POST /servers/{name}/access/preview` evaluates specific actions, selectors and operations, including prerequisite views. Ordinary callers receive the decision without privileged grant or Block details. A concurrent controller update to labels or annotations can trigger a new projection on the same authorized server. A change of identity, server specification, session or policy invalidates the result.
- `/servers/{name}/capabilities` — GET: the same selected-server read authorization and live-UID check. Returns `{target,capture:{enabled,files,state,defaultRetentionSeconds,maxRetentionSeconds,defaultMaxDurationSeconds,defaultMaxSizeBytes}}`. State is `ready`, `unsupported` or `unavailable`; these are transport capabilities, not permissions. Local settings come from CaptureConfig; remote settings come from the authenticated selected gateway and never from central capture defaults.
- `/servers` — GET, POST: list and create GameServer CRDs. POST and `:clone` reject a name that cannot name the server's Services (`<name>` and `<name>-agent` must be DNS-1035 labels, so a lowercase letter first and at most 57 characters) with 422 `server.lifecycle.name_invalid` before any other check; the apiserver alone would accept names such as `7d2d`.
- A successful create returns `201`. A successful clone returns `200`. Both recheck the original credential, placement, assigned UID and read permissions after Kubernetes accepts the write. The response contains only fields the creator can currently read. If the server is no longer readable or its identity cannot be verified, the response is empty. Refresh inventory in that case. Do not retry creation or open a server by name alone.
- `/servers/{name}` — GET, PUT, DELETE: manage GameServer CRDs; cluster-dispatch via `?cluster=`; multiplexed console/files. Every response that carries a GameServer (`/servers`, `/servers/{name}` incl. the POST/PUT replies, `:clone`, `/users/me/servers`, `/fleet/servers`, `/events`) replaces password-type `spec.config` values with the redaction marker; see "GameServer config password redaction".
- Only server detail can name an address conflict holder. Resolve the operator’s current structured `AddressInUse` reference in the same cluster, check that the other server still requests or holds the address, and require independent `server.view`. Only then return `address`, `server` and the live `serverUID` in `status.conditionArgs.AddressAssignment`. All other projections keep the conflict reason without the identity. Replace raw allocator diagnostics with a public cause (`allocation_failed`, `pool_exhausted` or `pool_missing`) or the requested pool name. The Kubernetes status remains unchanged.
- Send the current `metadata.resourceVersion` with a full server update. Carry `metadata.uid` or `X-Gameplane-Server-UID` from the reviewed server. A controller update on the same UID can yield 409 before validation, after audit or at Kubernetes dispatch. Reread and review before retrying. Identity failures and denied fields never cause the API to rebase a write on another server.
- A new published `spec.networking.hostname` in a connected DNS zone needs `dns:publish` with that zone selected (403 `server.dns.publish_forbidden`), or `*` on the namespace. The longest matching zone counts. An unchanged or cleared name, `dns.publish: false`, a name outside every zone and the source name of a CSI restore pass. A cluster without the DNSZone CRD has no zones, and neither has the home cluster when it denies the list (DNS layer off). Any other failure to list them, including a denied list on a remote cluster, answers 503 unless the caller holds `*`. See `api/internal/handlers/dns_publish_access.go`.
- `spec.networking.serviceAnnotations` needs an administrator (403, "spec.networking.serviceAnnotations requires admin privileges"), because the annotations are copied to the server's Service and external-dns can read a DNS name and an address from them. No settings permission covers the field. A full update may send the live annotations back unchanged, and one that leaves them out or sends them empty keeps them. A clone counts as a create, so a server that has annotations can only be cloned by an administrator. A restore into a new server keeps the annotations of its source.
- The command (`exec`) of a `spec.probes` entry needs an administrator too (403, "a spec.probes entry that runs a command requires admin privileges"), because it runs in the game container. A full update that leaves out a probe with a command keeps the live probe. The command of the same probe in the server's effective template is not restricted (the dashboard copies it when only the timing is edited), and neither are probes without a command. When that template cannot be read, a changed command gets a 503. A clone counts as a create. A restore into a new server keeps the probes of its source.
- `/servers/{name}/console` — WebSocket: RCON/exec; cluster-dispatch
- `/servers/{name}:start`, `:stop`, `:restart` — actions (operator-handled)
- Start and stop check the live server UID and action, then patch `spec.suspend` with UID and resource version preconditions. A conflicting status update can be retried. Replacement or deletion returns 404. An accepted request returns 202 and the operator performs the transition.
- `PUT /servers/{name}:collaborators` returns 410 after the access reset. Use `/servers/{name}/access/members` and its preview endpoint for direct memberships. `POST /servers/{name}:transfer` requires effective visibility plus ownership or primary panel administration.
- A browser session with transfer authority can request `GET /servers/{name}/access/transfer-options` with `users:list` or `users:read`. For `?username=<exact>`, require `users:lookup` or `users:read`. Both forms exclude the current owner and return only eligible account IDs and usernames. Without directory access, transfer requires a known user ID. Recheck eligibility and authority on transfer.
- `GET /servers/{name}:tunnel-credentials` returns only `configured`, `canReplace` and `canRemove`. Supply `expectedUid` and `resourceVersion` from the selected server to protect edits. The status reflects the saved provider and a valid key in the managed Secret. An inactive provider's key cannot make the tunnel ready. A disabled, dangling managed reference can still be removed.
- `PUT` requires the saved `provider` and one nonempty, unmasked credential in `values` (`frp` uses `token`, `tailscale` uses `authKey`, `playit` uses `secretKey`). Save the frp relay first. Only a server's dedicated, exclusively owned Secret is writable. Rotation prunes inactive provider keys only with removal authority. The operator mounts just the active key.
- A credential change requires its dedicated permission and the credential field view. A Block on the corresponding networking field also applies. Enabling through the panel requires the saved provider's key. Disabling preserves the reference and works even if the Secret is missing. `DELETE` requires a disabled tunnel. To change the provider or frp recipient, [remove the credential first](../docs/tunnels.md#save-the-provider-and-credentials).
- `/servers/{name}/files/*` — file browser, upload, download (proxied to agent); cluster-dispatch
  Editor saves through `POST /servers/{name}/files/write` have a 30-second deadline. For longer transfers use `/files/upload` or `/files/stream`. The API rechecks authorization during all three operations.
  SFTP and the file browser share the same UID-bound file policy. Only a stat of an entry already in a listing can reuse its authorized metadata. Reading a link target, following a link, checking the filesystem and probing a file operation require a fresh agent decision. Operation previews distinguish a dashboard read from an SSH download. An SSH read requires `sftp.connect`, a reachable list path, `files.read` and `files.download`. For `files.rename`, send the exact source selector and a [move proposal](../docs/sftp.md#preview-a-move). Both HTTP and SFTP check the destination and the rights to replace an existing entry. A file kind alone cannot approve a second path or edit session. Filesystem statistics and link targets require volume-wide `files.stat`. See [file permissions](../specs/039-per-server-access/contracts/permission-catalog.md) for the required actions.
- `GET /servers/{name}/players/operators` returns authorized Minecraft Java operator identities through the selected UID and gateway. Stable identifiers require a separate player identity projection.
- `/servers/{name}:capture-enable`, `:capture-disable` — sidecar lifecycle actions (fully implemented; see "Network capture endpoints" below)
- `/servers/{name}:capture-start` — POST: start a network packet capture (creates NetworkCapture CR, transitions to Pending)
- `/servers/{name}:capture-stop` — POST: request a stop of an active capture (sets the `gameplane.local/stop-requested` annotation; the operator completes the capture, see "Network capture stop flow")
- `/servers/{name}:captures` — GET: list all NetworkCaptures (active and historical) for a server, excluding Expired captures
- `/servers/{name}:capture` — GET: fetch a single capture's metadata and status; query param `id={captureId}`; 404 if not found or Expired
- `/servers/{name}:capture-file` — GET: download completed PCAPNG file from the capture sidecar; query param `id={captureId}` (proxied to sidecar over mTLS; 409 if still running)
- `/templates` — GET, POST: list and create GameTemplate CRDs
- `/templates/{name}` — GET, PUT, DELETE: manage GameTemplate CRDs (cluster-scoped)
  Template writes require `templates:read` and the corresponding create, edit or delete permission on that cluster. The historical `templates:write` covers those three operations. Creation and edits beyond display name, description, categories, icon and accent color also require `templates:admin`.
- Generic POST/PUT never take `metadata.ownerReferences` or `metadata.finalizers` from the client: POST clears them and PUT keeps the stored values, so a caller cannot make the garbage collector delete an object or block its deletion. This applies to servers, templates, backups, schedules and restores.
- A Secret or ConfigMap counts as owned by a server (server-scoped file, config and tunnel credential routes) only when its owner reference names that GameServer by kind, name and UID **and** carries apiVersion `gameplane.local/v1alpha1`; an owner reference of the same kind from another API group is not trusted.
- For Backups and Restores, POST drops annotations in the `backup.gameplane.local/` and `restore.gameplane.local/` domains. PUT preserves the operator's stored values in those domains.
- `/backups` — GET, POST: list and create Backup CRDs. POST drops any client-supplied `spec.origin`: only the operator's BackupSchedule controller records a Backup's provenance, which retention prunes by (#960).
- `/backups/{name}` — GET, PUT, DELETE: manage Backup CRDs (namespaced, cluster-dispatch)
- `/schedules` — GET, POST: list and create BackupSchedule CRDs
- `/schedules/{name}` — GET, PUT, DELETE: manage BackupSchedule CRDs (namespaced, cluster-dispatch). DELETE accepts the optional query parameters `expectedUID` and `expectedResourceVersion` together. Kubernetes checks both against the live schedule and returns 409 if either changed.
- `/restores` — GET, POST: list and create Restore CRDs
- `/restores/{name}` — GET, PUT, DELETE: manage Restore CRDs (namespaced, cluster-dispatch)
- `/backups/{name}:download?format=tar.gz|zip` — GET: download a finished restic backup as an archive (spec 041); see "Backup archives" below
- `/restores:upload?server=&format=&fileName=[&template=]` — POST: upload an archive and start an upload Restore (spec 041); body is the raw file, `Content-Length` required
- `/restores/{name}:confirm` — POST: confirm an upload Restore in `AwaitingConfirmation`; body `{"uid":"<restore UID>","generation":N}`, plus `"dropTopFolder": true|false` when the archive has a top folder
- `/backup-destinations` — GET lists destinations. POST creates or updates a restic repository Secret. Creation takes `{name, url, password}`. An `sftp:` URL requires `sshPrivateKey` and a matching `knownHosts` entry. The Secret stores these as `ssh-privatekey` and `known_hosts`. Cloud repositories take a `credentials` object keyed by restic environment variable. S3 accepts `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` together and an optional `AWS_DEFAULT_REGION`. B2 requires `B2_ACCOUNT_ID` and `B2_ACCOUNT_KEY`. Azure requires `AZURE_ACCOUNT_NAME` and `AZURE_ACCOUNT_KEY`. A full save removes obsolete provider keys. With `destinations:replaceCredential`, posting only `{name, password}` rotates the repository password and preserves the provider credentials. Changing a credentialed repository URL also requires `destinations:edit` and fresh credentials. Destination readers see credential presence flags. Selected-use callers see only names and UIDs.
- `/backup-destinations/{name}` — GET, DELETE: manage restic repo Secrets (namespaced, cluster-dispatch)
- `/modules` — GET, POST: list and install Module CRDs
- `GET /modules` and `GET /modules/{name}` return each condition's type, status, reason, time and generation, also to callers who only hold `modules:installed:read`. They never return condition messages or `status.lastError`, which can name servers and private addresses.
- `/modules/{name}` — GET, PATCH, DELETE: manage Module CRDs (cluster-scoped) Updates and upgrades load the existing Module and recheck access to the selected source. Replacing a registered cluster cancels the request.
- `DELETE /modules/{name}` — uninstall (there is no `:uninstall` action route)
- `/modules/sources` — GET, POST: list and create ModuleSource CRDs
- `PUT /modules/sources/{name}` and `DELETE /modules/sources/{name}` manage cluster-scoped ModuleSources. Only a primary panel administrator can link a pull Secret to a new source or recipient. Creating or editing a source that changes where an installed package comes from, whether it is selected or how it is verified also requires upgrade authority. When updating a verified OCI source, keep `verify` in the request. Omitting `verify.requireTransparencyLog` inside that object preserves a required Rekor check. Removing an in-use source returns 409.
- `POST /modules/sources/{name}/upload` and `DELETE /modules/sources/{name}/upload/{module}` require a current upload source. Replacements and removals must match the bundle label, identity and revision. An empty or unrelated ConfigMap occupying the name remains untouched. If any Module references the package through any upload source on this cluster, both the dry run and publication require `modules:upgrade` with its catalog and installation views in addition to source read and upload. Insufficient authority returns 403. Removing an installed upload returns 409. See [uploaded bundles](../docs/module-authoring.md#uploaded-bundles).
- `/modules/catalog` — GET: merged catalog across sources, with installation state for callers who may read installed modules
- `/modules/{name}/locales/{tag}` — GET: the module's translated messages for a language as a flat id → message map, read from the operator-written `<name>-locales` ConfigMap. The tag falls back to its base language; an unknown or malformed tag, or a module without translations, returns `200 {}`; values are the validated ICU message strings, uncompiled. Missing or foreign GameTemplate or ConfigMap ownership also returns an empty map. The API follows the current Module UID to its template, then the template UID to its ConfigMap. An unknown Module returns 404. Requires `modules:read`.
- `/modules/builder/{archetypes,scaffold,validate,preview,export}` support draft authoring. Export to a source applies the same publication checks as a direct upload. Downloading a draft does not publish it.
- `/servers/{name}/mods/registry/providers`, `/servers/{name}/mods/registry/search`, `/servers/{name}/mods/registry/projects/{project}/versions` (`?type=modpack` returns pack versions for the server's Minecraft version and loader, newest first; with `allLoaders=true` it requires `settings.version.view` and returns versions the caller can run on this server, each with `serverVersion`/`serverVersionName`: an exact loader + Minecraft version match first, else the closest entry (same loader, the image the template uses for that Minecraft version; the server's current entry, then the nearest at or above, then the nearest below; spec 035 OD-15), and search drops the loader and version filters; POST `/servers/{name}/modpack` with `serverVersion` also switches `spec.version` after checking the pack version against that entry, first with the entry's loader and Minecraft version, then with its loader only for a closest entry, spec 035 FR-014; a pack version no catalog entry runs, exactly or as the closest entry, is offered as a custom version target `customVersion {version, loader}` when the template's `spec.customVersion` rule accepts one of its game versions with one of its loaders, and POST with `customVersion` writes `spec.customVersion` and removes `spec.version` in the same update after checking the pack version for that loader and game version (both fields → 400 `server.modpack.server_version_both_set`), spec 050 FR-007; for a server on a custom version the Mods search, versions and updates filter on its loader and typed version), `/servers/{name}/mods/registry/projects/{project}/modpack` (GET, deps-mode packs) — live mod registry queries (CurseForge, Modrinth, FTB, Spigot, etc.)
- `/servers/{name}/modpack` — GET: active pack, phase, backup, missing manual-download files; POST: install or change version (202, writes `spec.modpack` and any authorized version switch); DELETE `?backupFirst=`: remove the pack (202, deletes `spec.modpack`, sets `gameplane.local/modpack-remove`). See [Modpacks (spec 035)](#modpacks-spec-035)
- `GET /admin/registries/curseforge/share` returns only source and sharing state to `config:modRegistries:read` or legacy `config:manage`. `PUT` requires a section view and management permission. See [CurseForge key sharing](../docs/security.md#sharing-the-curseforge-key-with-game-servers).
- `/servers/{name}/mods/updates` — GET: available updates for a mod
- `/servers/{name}/mods/ids` — GET, PUT: ID-managed mods (ARK CurseForge IDs, Project Zomboid MOD_IDs, Steam Workshop lists)
- `/cluster`, `/cluster/info`, `/cluster/stats` — GET: selected-cluster version, nodes, storage and optional usage. Require the appropriate whole-cluster inventory grant on the selected registration. The historical `cluster:read` remains complete. Health authorizes connectivity and version on /cluster and /cluster/info, nodes authorizes readiness and identities on /cluster and a count on /cluster/stats, storage authorizes provisioned capacity on /cluster/stats, and usage authorizes aggregate CPU and memory on /cluster/stats. Adjacent fields are omitted. Remote requests use only that registry client's nodes, PVs, metrics and version, never home-cluster inventory. A registered cluster whose client is unavailable returns 503; an authorized unknown selector returns 400. Kubernetes denials retain their status with generic messages. Metrics-server absence remains optional and omits usage rather than reporting zero. Remote info returns the registration ID as its name, `clusterOps: false`, no local update channel, and the central API's `gameplaneVersion`. Node pod counts are populated from a cluster-wide Pending+Running pod list (paginated in 500-pod chunks with server-side terminal-pod filtering); counts are omitted entirely (not zero) when the list fails. Per-cluster counts are cached for ~15 seconds.

**Optional pool capacity:** Administrator Node annotation `gameplane.local/storage-pool` accepts one validated JSON object per Node with `provider: "openebs-lvm"`, `namespace`, `volumeGroup`, `thinPool` and nonempty `storageClasses`. Only one pool per Node is supported, and `thinPool` must be exactly `<volumeGroup>_thinpool`, the conventional OpenEBS name; an alternate name is rejected before backend lookup even if that pool exists. Selected storage classes must be dedicated to OpenEBS LVM with `thinProvision: "yes"` and the selected VG/pool on participating nodes. This contract covers existing volumes too: changing a StorageClass does not migrate previously provisioned volumes. PV metadata does not identify the actual thin pool or thin-provisioning mode, so administrators must establish this prerequisite; inventory does not discover LVMVolumes or verify it. Inventory resolves only that annotated Node's same-name `local.openebs.io/v1alpha1` LVMNode using a named GET, then reads exact top-level `volumeGroups[].thinPools[].size`. LVM names permit underscores. No configured number or system-disk fallback is used. No annotations preserves the existing node-ephemeral/all-Bound-PV calculation. Configured mode sums only referenced local pools and Bound PVs matching classes, OpenEBS CSI driver/VG and actual Node affinity, counting each PV once; unannotated nodes' pools, disks and volumes are excluded. Ambiguous/invalid data, lookup failures and integer overflow fail through existing unavailable/partial paths. Namespace-only grants cannot trigger provider reads.

An eligible PV matching a selected pool Node must match exactly one distinct Node in the full listed-node snapshot; another matching Node, including an unannotated Node, makes inventory unavailable. Affinity retains OR terms and AND requirements. `MatchExpressions` use label selectors; `metadata.name` `MatchFields` compare valid DNS-subdomain names directly with only `In`/`NotIn` and exactly one value, without label-value length restrictions.

Both stats and fleet inventory emit `storageCapacitySource` (`node-ephemeral` or `openebs-lvm`) alongside existing byte fields. `usedStorageBytes` is provisioned capacity, never physical data usage. LVMNode exposes no freshness timestamp; object age is not a freshness guarantee. The API performs no Node, pool or volume writes. Opt-in named read-only LVMNode GET RBAC must be bound to the local API ServiceAccount for local inventory, or to the selected remote kubeconfig client identity in that remote cluster; the Role belongs in the annotation's namespace. No provider list/watch or mutation permissions are needed. See `docs/gateway-install.md`.

- `POST /cluster/nodes:join` and `POST /cluster/kubeconfig` need the local registration view and respectively `cluster:joinNode` or `cluster:issueKubeconfig`. The retained `cluster:manage` covers these duties. Only the local installation can issue credentials and `--cluster-ops` must be enabled. Unsupported requests return 501. The join token expires after 24 hours. The API requests a one-hour read-only certificate from the signer. Removing issuance rights prevents new credentials. Previously issued credentials keep their lifetimes.
- `GET /clusters` returns `canRegister` and visible items with separate `registrationActions`, `accessScopes`, `canReadSftp`, `canViewInventory` and `canViewHealth` projections. Registration readers also get `registrationUID`. An authorized local issuer receives `clusterOps` even without health permission. Read-only MCP access carries no action hints.
- Cluster and namespace discovery recheck the original session and workload identity. When no broader grant can apply, cluster, namespace and event discovery check ownership and direct membership in batches of up to 200 server UIDs before reading templates. Each candidate still requires a live policy check that accounts for inherited roles and Blocks. When a server supplies visibility, its current UID, owner and `server.view` decision must still match after other sites are scanned. A client swap, replacement or revoked binding cannot transfer discovery rights. Registration writes and local credential issuance require the original registration action and management client.
- Send the selected `registrationUID` in `X-Gameplane-Registration-UID` for the two local issuance requests, `DELETE /clusters/{name}`, `PUT /clusters/{name}/kubeconfig` and `PUT` or `DELETE /clusters/{name}/gateway`. This optional precondition protects an open form from name reuse. Repeated, empty or malformed values return 400. A different live UID returns 409 only after the registration and operation are authorized. Refresh the list and confirm the intended target again. The collection route `POST /clusters` rejects an object UID header.
- Registration reserves both credential references across all pages of registered clusters, including references whose Secret is missing. API-owned kubeconfigs carry `gameplane.local/cluster-kubeconfig=true` and `gameplane.local/managed-by=gameplane-api`. Removal evicts the client. Cleanup checks the current UID, version and remaining references and preserves externally managed or reused credentials. The labelled legacy fixed-name kubeconfig for the selected registration remains eligible for cleanup.
- `GET /events` opens an SSE stream for a browser session in one verified cluster and namespace. Mount the stream validator after server-access dispatch. Hidden and missing scopes return the same error. A visible server, a readable server or template collection, or an authorized recovery collection can open the stream. `servers:inventory` alone supplies HTTP inventory only.
- Check the exact workload and session before starting watches and before forwarding frames. After the final scope lookup, compare each server or recovery frame with the current SQL policy for its server UID. Drop a frame if the policy changed during projection. Apply the same check to deletions and send only authorized identifiers. Verify current cluster-wide template read access before sending catalog events. A successful list with `limit=1` supplies the starting resource version. When a list fails, an empty resource version can replay existing objects through the same filters. See `TestEventStreamDoesNotRevealInaccessibleScopes`, `TestEventsRecheckPolicyAfterFinalScopeRead`, `TestEvents_StreamsOnlyReadableKinds` and `TestEvents_WatchesFromListResourceVersion` in `internal/handlers` and `TestAPI_EventStreamAndRoleEdits_FollowCallerPermissions` in the operator e2e bucket.
- `/servers/{name}/events` — SSE: pod-level events
- `POST /servers/{name}:wake` wakes a server the idle policy put to sleep. `POST /servers/{name}:clone` (body `{"newName"}`) copies a server. `POST /servers/{name}:wipe-data` (body `{"confirm": "<server name>"}`) suspends the server and empties its data volume.
- Other agent routes: `GET /servers/{name}/status`, `POST /servers/{name}/actions/run`, `GET /servers/{name}/logs/download`, `/servers/{name}/players` (list, banned, whitelist, kick, ban, unban) and `/servers/{name}/mods` (list, install, upload, remove).
- `GET /pods`, `/pods/{name}`, `/kube-events`, `/servers/{name}/pods` and `/servers/{name}/logs/pod/tail` — read-only pod, event and log-tail reads. The control-plane namespace is for cluster administrators on the local cluster.
- `/users/me` — GET: own profile (embeds `preferences`, see below)
- `GET /users/me/servers` lists visible servers on the selected cluster. Omit `namespace` for all allowed namespaces or supply one to narrow the result. A blank selector uses the default namespace. The personal list keeps only server identities during discovery, checks the live owner and UID after listing the last namespace, then checks the credential and grants for every scope together in one SQL snapshot. Fleet resources, inventory and namespace lists use the same final check.
  - This route and `GET /servers`, `GET /backups`, `GET /schedules` and `GET /restores` return the same empty list for hidden and missing registrations when the caller cannot discover the registration. This applies to browser sessions and MCP tokens.
  - The personal list and individually authorized rows expose only the public list type, API version and `items` at the top level. A hidden scope contributes no list cursor, resource version, count or backend error. A collection reader still receives an error if the initial list request fails in a verified scope. Duplicate selectors, invalid cluster IDs and namespaces outside the allowlist remain errors.
- `/users/me/preferences` — GET/PUT: own theme/styling preferences (feature 016)
- `/users/me/preferences/reset` — POST: reset own theme preferences to defaults (feature 016)
- `/users/me/themes`, `/users/me/themes/{id}`, `/users/me/themes/{id}/update` — own installed themes (spec 043, see "Theme marketplace")
- `/themes/catalog`, `/themes/catalog/{id}`, `/themes/catalog/{id}/preview/{light|dark}` — GET: theme catalog, any signed-in user (spec 043)
- `/themes/sources`, `/themes/sources/{name}`, `/themes/sources/{name}/refresh` — theme source admin, `themes:manage` (spec 043)
- Manage your own MCP tokens under `/users/me/mcp-tokens` with GET, POST and `DELETE /{id}`. To inspect metadata under `GET /users/{id}/mcp-tokens`, use `userTokens:read` or `users:read`. `DELETE /users/{id}/mcp-tokens/{tokenId}` also needs `userTokens:revoke` or `users:manage` and authority over the target account. See [personal MCP tokens](../docs/mcp-tokens.md).
- `POST /users/{id}/reset-password` — set a new password for an account and end its sessions
- `/users/me/language` — PUT: set or clear own language choice (spec 019; see below)
- `GET /users/invitations/options` lists available delivery methods. Preview an invitation with `POST /users/invitations/preview`, then send the same proposal and digest to `POST /users/invitations`. A new account needs an explicit panel role even when the invitation includes no servers.
- A manual invitation without a password stays pending when local setup is unavailable. Email requires working setup links and SMTP. The original inviter or a primary admin can review and renew a pending invitation through `POST /users/{id}/invitation`. Renewal rechecks the account, role and all assigned servers. For a single-server invitation, use the member endpoint on the original server.
- `/users` — GET, POST: list and create users
- `GET /users/lookup?username=<exact>` returns only an ID and username. Pending and suspended accounts and those without an enabled way to sign in return the same 404 as an unknown username.
- `/users/{id}` — PATCH, DELETE: manage users (admin only). DELETE runs `db.Store.DeleteUser`: one transaction deletes the user's `oidc_links`, `user_preferences`, `sessions`, `api_tokens` and role bindings, revokes the share links the user created (sets `revoked_at`), then deletes the `users` row. It does not rely on FK cascades (off on SQLite). An SSO subject whose user was deleted is provisioned as a new user on its next login
- **User list and create (`POST /users`) responses** include a `createdAt` field: `db.NormalizeTimestamp` passes RFC3339 values through unchanged, converts the legacy "YYYY-MM-DD HH:MM:SS" format from older migrations to RFC3339 UTC, and passes through unrecognized stored values unchanged.
- `/users/{id}/bindings` lists visible assignments and accepts reviewed workload-role assignments. `POST /users/{id}/bindings/preview` previews a grant or revocation. `DELETE /users/{id}/bindings/{role}/{namespace}?cluster={id}` removes the reviewed workload assignment. Workload roles bind to a verified cluster registration and, for a namespace assignment, its verified namespace UID. The primary panel binding is managed separately. A workload binding or primary role change keeps the user signed in to dashboard and SFTP sessions. Requests resolve current permissions and open streams recheck them within five seconds. Password reset, account disable, and sign-off still end the affected sessions.
- **Share links belong to the current owner and the original GameServer.** `POST /servers/{name}:shares` stores the cluster, namespace, server name and live UID in `share_links`. A replacement with the same name cannot use the token. A legacy link without a UID requires a known server creation second strictly earlier than the issuance second. Issue a new link for an ambiguous legacy row. Deletion and ownership transfer revoke active links. A pending ownership transfer receipt prevents use until the journal is reconciled.
- Both public share routes recheck the registration, namespace, server and owner, then load the link and the creator's effective policy in one database snapshot. Expiry, revocation, suspension, pending setup and loss of `server.view` return the same 404. Removing a Block or restoring an account can reactivate an otherwise valid link. Browser credentials never add authority to a share. Responses use `Cache-Control: no-store`. Error and rate-limit logs mask the bearer path.
  Valid public share responses include `instanceName` from the panel’s general settings (default `gameplane`) and the optional `description` from the server’s `gameplane.local/description` annotation. The connection address uses the operator’s published, non-private endpoints. An advertised server hostname takes priority. Without a server override, a native DNS endpoint with a recorded Service address takes priority, including when a template hostname matches the load balancer’s ingress hostname. Other DNS names follow, then IP addresses. Tunnels take precedence among otherwise equivalent addresses. Each host keeps its endpoint’s port.
  **Public share power policy:** `GET /shares/{token}` reports phase and filters description, player count, connection details and manual stop through the creator's current views. Omit stale player counts, cluster-only endpoints, private tunnels and unverified numeric LoadBalancer endpoints. Confirm the latter against the owned Service and its assigned ingress. `canStart` requires the link flag, effective `power.wake`, visibility of the stop setting and a server that has not been stopped manually. `POST /shares/{token}/start` conditionally stamps a wake on the verified UID and resource version (202). An otherwise authorized wake of a manually stopped server returns 409 with `{"error":"server stopped"}` and leaves `spec.suspend` unchanged. Other inaccessible wake requests return the same neutral 404 as an invalid link.
- `/roles` — GET catalog and custom roles; POST/PATCH/DELETE custom roles. GET adds `defaults` (`description`, `permissions`) to the editable built-in roles `operator` and `viewer`: what they shipped with, from `rbac.DefaultsFor`. The role editor loads it for a reset and saves it with an ordinary PATCH, so every check and preview below still applies. A PATCH whose permission list drops `users:manage` from a role that grants it is refused (400) when that role is the caller's own primary role, or when every user who can manage users holds that role — the same lockout guards `PATCH /users/{id}` applies to a role change. Tests: `TestRoles_UpdateKeepsCallersOwnUserManagement`, `TestRoles_UpdateKeepsAtLeastOneUserManager`, `TestRoles_UpdateRemovesUserManagementWhenAnotherManagerRemains` (`handlers/roles_guard_test.go`); e2e `TestAPI_EventStreamAndRoleEdits_FollowCallerPermissions` (bucket `operator`)
  - A role used by any remote-wide binding cannot gain global/control-plane permissions until those bindings are removed; safe permission removal still takes effect on the next request. Safe remote binding validation/insertion, role permission edits, and the role deletion in-use check share the existing user-management lock. This prevents a concurrent edit or delete/recreate from widening a supplemental remote grant. Existing externally provisioned global remote-wide bindings retain their prior removal protection. Tests: `TestRemoteBindings_*` (`handlers/remote_bindings_test.go`).
- `GET /scope-audit` requires `audit:scope:read` on the verified registration or namespace. A namespace grant follows its UID. Each row exposes only `id`, `ts`, `method`, `operation`, `subject` and `status`. Request older rows with `before=<event ID>` and `limit` (1–200, default 50). The count covers all matching events in the same database snapshot, independent of the cursor. This duty grants no access to panel audit, export or chain verification.
- `/admin/audit` — GET: audit log (searchable, hash-chain verifiable)
- `/admin/audit/verify` — GET: checks the hash chain of the stored audit events
- `/admin/audit/export` — GET: streams the full matching audit trail as a download, `?format=csv` (default) or `?format=json`; optional filters `since`/`until` (RFC3339 timestamps, inclusive), `actor` (case-insensitive substring), `method` (`GET`/`POST`/`PUT`/`PATCH`/`DELETE`), and `status` (class `2xx`/`4xx`/`5xx`); an unrecognised `format`, `method`, or `status` value returns 400. CSV header, in column order: `id, ts, actor, method, path, target, status, ip, reason`. JSON is a top-level array of the same `audit.Event` objects `/admin/audit` returns.
  Supply each parameter at most once. The API rejects duplicate values with HTTP 400. The first read fixes the upper ID for both formats. Each database read covers up to 128 rows and one lookahead row, including rows that filters exclude. A missing lookahead row indicates a gap after retention. The API rejects an initial query failure before starting a download and aborts an interrupted transfer without a successful HTTP end of body. Discard partial results. See the [retention and export procedure](../docs/security.md#audit-log-integrity).
  CSV is a display format. The API prefixes a text cell with `[text] ` (including one space) if it starts with `=`, `+`, `-`, `@`, a full-width equivalent, tab, carriage return or newline. The check skips leading spaces, other controls and Unicode format characters. It also prefixes a cell that already starts with the marker. Use `?format=json` for original field values.
- `GET /admin/config` returns the caller’s readable settings sections. `PUT /admin/config/{section}` requires read and edit access to that section. Only primary panel admins can change `auth`. A write to a read-only or unknown section such as `installTimeSettings` returns 400 to callers with both `config:read` and `config:manage`. Other callers receive 403. Neither response changes settings.
- **instanceName field:** The `instanceName` field on `/admin/config` is optional; when omitted or empty, notifications fall back to "Gameplane" as the instance identifier.
- `GET /admin/telemetry` requires `config:telemetry:read` or `config:read`. It returns the destination (`kind` and host only, with a null host for `disabled` or `none`), `operatorDisabled`, stored `consent` (`basic`, `extended`, `source`) and delivery `status` (`lastAttemptAt`, `lastSuccessAt`, `lastOutcome`, `lastIdRotationAt`). Only `config:read` reveals `installId` when extended reporting is on and `preview` when a report would be sent. Otherwise the corresponding field is null. The response omits signing secrets and failure details.
- Telemetry edits require the same read access plus `config:telemetry:manage` or `config:manage`. `POST /admin/telemetry/install-id` additionally requires `config:read` because it returns the new `installId`. Rotation keeps the signing secret and report schedule. It returns 409 if extended reporting is off or the operator disabled telemetry.
- `GET /admin/telemetry/notice` requires telemetry read access and returns `{"pending":false}` unless the caller can edit telemetry and has a pending notice. A pending notice includes the destination host and the exact basic and extended field lists. Editors can `POST /admin/telemetry/notice` with `{"action": "seen"|"keep"|"extended-off"|"all-off"}`. The `seen` action records the display time and opens the report schedule without acknowledging the notice. A successful request returns 204. A disabled destination or a notice that is no longer pending returns 409 for a choice.
- Editors save telemetry consent through `PUT /admin/config/telemetry` with `{"sendMetrics": bool, "extended": bool}`. Setting `sendMetrics` to false also turns off extended reporting. The save updates the consent source, install ID and schedule in one transaction. It returns 409 if the operator disabled telemetry.
- notification config via `PUT /admin/config/notifications`; test-send via `POST /admin/notifications/sinks/{name}/test`; sink secrets via `PUT`/`DELETE /admin/notifications/sinks/{name}/secret`; per-sink `language` (BCP 47, optional), rendered from the `notify.*` entries of the language packs; webhook payloads add `language`, `title`, `text`
- `/admin/auth/providers/{name}/secret` — PUT, DELETE: identity-provider secrets (auth config itself is `PUT /admin/config/auth`)
- `PUT` and `DELETE /admin/registries/{provider}/secret` require the Mod registries view and replacement or removal duty. Check the exact Secret, UID, resource version, deletion state and purpose before rotating or removing a key. A conflicting credential cannot supply a cleanup receipt. Deletion also requires `gameplane.local/managed-by=gameplane-api`.
- `GET /admin/system-logs/{component}` streams `api` or `operator` logs from the home control plane for primary panel administrators. Remote selectors return 501. Both tails and follow requests check the opening credential and authority after pod selection, before releasing headers and throughout the stream. The 50-second follow limit and the normal request deadline still apply.
- `/ws/servers/{name}/console` — WebSocket: RCON command execution (write-capable)
- `/ws/servers/{name}/console-pty` — WebSocket: PTY command execution (write-capable)
- `/ws/servers/{name}/logs` — WebSocket: game/agent log file stream (read-only)
- `/ws/servers/{name}/logs/pod` — WebSocket: pod stdout stream (read-only)
- **Log stream permissions.** Both WebSockets require `logs.live`. Without `logs.history`, the API uses the agent's `/logs/live` endpoint with no query parameters and follows the pod's game container with zero lines of replay. Older agents and gateways cannot serve this endpoint. There is no fallback to replay. With history access, only `from` and `tail` can reach the agent's `/logs/tail` endpoint. Pod replay includes setup containers only for callers with full baseline read access. Open streams recheck the grants used for replay as well as live output. `GET /servers/{name}/access` returns `canViewSetupLogs` for this UID. It requires both full baseline read and `logs.history`. A Block can remove setup visibility while leaving game history available. Treat this flag as a display hint. The API checks each request and revalidates open streams.

All cluster-dispatch routes accept `?cluster={name}` (validates against registered Cluster CRDs; default is `local`).

### Named game actions (Spec 039)

`POST /servers/{name}/actions/run` accepts an action `id` and optional
string-valued `params`. Select the cluster and namespace with query
parameters. Send the GameServer UID in the `X-Gameplane-Server-UID` header.
The API checks the credential, placement, UID, `server.view`, effective
command definition, parameters and transport. Explicit Blocks on the
action or its effects still apply. See [module actions](../docs/module-authoring.md#actions).

The API and agent reject duplicate keys, null values and undeclared or
non-string arguments with HTTP 400. Omit arguments to use their defaults.
For delegated moderation the panel resolves a verified target before
validating the final game arguments. A missing, malformed or negative
RCON acknowledgement returns HTTP 502 without exposing game output.

- **Console shortcuts** require `console.send` and `logs.live` on an
  interactive console. They cover all valid actions from a verified
  installed Module without a separate `actions.run` grant or a roster
  lookup. The authorized action projection marks these entries with
  `consoleShortcut: true`. Clients cannot supply this flag as authority.
- **Installation access** requires a current template UID, one controlling
  Module and valid origin and access history. A pinned revision uses its
  recorded owner and proof. Primary panel admins retain access to classified
  installed actions even when no interactive console is available.
- **Delegation** requires approval and a grant for the exact `actions.run`
  selector and its dependencies. Manual templates still require review.
  The preview reports the resolved transport, classification and unconditional
  prerequisites. Delegated Kick and Ban also check a fresh roster at dispatch.

On verified Module installations, `candidate.quickActions` lists eligible
additional permissions separately from the template declarations. Each
`quick:<action-id>` is a local permission ID for `actions.run` bound to the
exact `selector.actionId` and effective definition. It introduces no new
permission key or CRD field. An explicit permission for the same action
supersedes the suggestion. Manual templates need explicit declarations.

Only actions that pass delegation checks for commands and parameters qualify.
Console-only commands, native lists and moderation without a verified target
stay out of the suggestions. Approving a declaration set neither publishes
nor grants these permissions. A primary panel admin uses `publish-permission`
with an unpublished ID. The published permission can then be assigned to a
custom role or server member. For an existing approval use `reapprove`,
including after a rollback to the same definition. Each reapproval advances
the approval epoch. Preview and save both reject the wrong operation.

For a direct membership change, the grantor must hold the current
command or metric and its prerequisites on that server. For a workload
role, the API reads the prerequisites saved with each template approval
in the same policy transaction. This covers empty namespaces and future
servers. A missing prerequisite or a Block on one disallows delegation.
Publishing a permission never adds these grants to the recipient. See
[refreshing an older approval](../docs/upgrades/per-server-access.md#check-clients-and-permissions).

The API sends a definition digest to the agent's `/scoped/actions/run`
for RCON. Stdin uses pod attach on the selected cluster. Both paths
recheck authority for the same server UID and command before returning
output or acknowledging success. This includes a silent terminal, which
returns `{"ok":true}` only while the caller still has access.

The optional `raw` string for a console shortcut can contain player
identifiers and ban details from RCON. A PTY shortcut captures up to
64 KiB from the start of the live output, including concurrent lines.
After the command bytes drain, the API holds the terminal input open for
about one second so the game can reply before the session detaches.
Later lines remain on the live console. A cancelled request or failed
attach ends the capture early.

For delegated actions, `raw` is limited to `Saved the game` for a recognized
`save-all flush` reply or `Players online: N / M` for Vintage Story's
`server-stats`. The latter requires `players.count`. Missing or ambiguous
counts fail the request.

### Game status and player lists (Spec 039)

`GET /servers/{name}/status` returns an array of `{id, displayName?, value, unit?}`
for the dashboard and read-only MCP clients. The API selects each allowed
`metrics.view` field from the effective template and sends its implementation
digest through the [UID-bound status route](../agent/specs.md#versioned-gateway-targets).
Access previews and live reads exclude metrics with protected command
effects or an invalid or ambiguous `value` extraction rule.
The [player visibility rules](../specs/039-per-server-access/contracts/permission-catalog.md#player-visibility-and-moderation)
also apply to readouts. A count needs `players.count` in addition to its
`metrics.view` field. Recheck both when projecting the result.
Only the panel can choose the upstream IDs. Missing, duplicate, extra or
mismatched rows fail the read. A cold monitoring cache returns an empty
array. Labels and units come from the reviewed template.

Before returning readouts, roster, ban, operator or allowlist data, the API
rechecks the credential, placement, server UID and permissions. A readout
must retain the same reviewed selector. Each list, identity, ban detail
and moderation reference requires permission both before and after the
upstream request. Losing access to one field leaves other authorized
fields available.

### WebSocket bridge

- **`/ws/servers/{name}/console` (GET upgrade)** — RCON to game pod via agent; write-capable
- **`/ws/servers/{name}/console-pty` (GET upgrade)** — PTY attach to the selected cluster's game pod; write-capable
- **`/ws/servers/{name}/logs` (GET upgrade)** — game/agent log file stream via agent; read-only
- **`/ws/servers/{name}/logs/pod` (GET upgrade)** — selected cluster's init/game stdout via the Kubernetes Pod log API; read-only
- All authenticate via session and cluster/namespace RBAC. Pod logs and PTY use
  the selected registry client's Kubernetes credentials and verify the
  GameServer → StatefulSet → Pod owner UID chain before opening streams.
- Agent routes use local mTLS for the home cluster and the registered agent
  gateway for a remote one (503 without a gateway). Pod logs and PTY
  accept registered `?cluster=` targets without requiring agent mTLS.
- A browser cluster switch closes old streams and cancels retries/queued input.
  Pod log polling stops if a Pod is replaced; reconnects validate ownership again.
- Kubernetes log/attach calls are name-addressed, without UID preconditions;
  the owner checks do not make deletion/recreation atomic with stream startup.

### Agent transport boundary

The browser-facing agent proxy and internal `AgentClient` use the same transport
interface for HTTP operations and WebSocket connections. Handlers supply a server
name and namespace plus a registered agent path; they never supply a destination
URL. The direct transport validates the target, constructs its cluster-local DNS
address, uses the configured agent mTLS credentials, and refuses redirects. HTTP
headers retain the existing allowlist, so browser cookies, authorization and CSRF
material do not reach agents. Proxy body limits and JSON response limits remain at
the caller boundary.

The API reads and writes dashboard-managed OIDC, registry and notification
credentials, remote kubeconfigs and gateway TLS Secrets in
`GAMEPLANE_CREDENTIALS_NAMESPACE`. When unset or empty, this defaults to the
resolved `--namespace` value, preserving existing standalone database keys.
Native installs store module uploads and translations in that same namespace.
System logs use `--namespace`. In standalone mode `--namespace` selects the
remote operator's module ConfigMap namespace independently of the panel's
credential storage.

Registered clusters may additionally configure `spec.agentGateway.url` and a
labeled `tlsSecretRef` in the credentials namespace. Each remote request resolves
its Kubernetes client, GameServer UID and gateway mTLS credentials independently;
unknown/missing routes never fall back locally. HTTP/WebSocket agent operations,
RCON module actions and internal mod-update reads use the versioned gateway
protocol. Stdin actions use the selected Kubernetes client with workload ownership
preflight. Existing installations retain their direct local adapter.
A stdin action succeeds only once its input has drained into the attach: an
attach that ends first (cancelled, past its deadline, or closed without an error)
reports an error instead of "sent", and input that drained before a
cancellation or deadline still counts as sent.

See [remote agent access](../docs/multicluster-agent-gateway.md) for registration,
trust assumptions, rotation behavior and surfaces outside this protocol.

### Network capture endpoints

**Mounting & configuration:**
- `MountCapture(r chi.Router, reg *kube.Registry, auditor *audit.Auditor, cfg CaptureConfig, agentCABundle, agentClientCert, agentClientKey string)` — wires capture endpoints on a chi.Router with cluster dispatch and authenticated local sidecar or remote gateway transport
- `type CaptureConfig struct { FeatureEnabled bool; GatewayNamespace string; DefaultRetentionSeconds, MaxRetentionSeconds int64; DefaultMaxDurationSecs int; DefaultMaxSizeBytes int64 }` — local capture settings plus the central namespace for remote gateway credential lookup; passed from `cmd/main.go`
- Registered in api/cmd/main.go's `main()` with CaptureConfig fields bound from: `--capture-enabled` and `--capture-default-max-duration` (CLI flags), plus `GAMEPLANE_CAPTURE_DEFAULT_RETENTION`, `GAMEPLANE_CAPTURE_MAX_RETENTION`, and `GAMEPLANE_CAPTURE_DEFAULT_MAX_SIZE` (env-only, no corresponding flag)

**Capture endpoints**

Use `?cluster=` and `?namespace=` to select a workload. Each operation checks
the matching duty on its actual backend and audits writes synchronously.
Mount these handlers behind `rbac.MiddlewareWithServerAccess` with the same
access runtime and cluster registry. The method, path, query and selected
client must match the original operation. An unbound handler cannot discover
a capture or contact a worker. The file route checks the server and capture
UIDs on both local and paired sites, then revalidates access before sending
headers. Use the dedicated enable, disable and audited node actions to change
capture state. A game Pod with any `gameplane.local/workload-security` annotation
(`restricted` or `image-default`) uses the node backend, so its captures need
the node diagnostic permission and not the in-Pod one. Server Settings accepts
retention edits only with the live workload capture-management permission and
server write access.

Start, stop, list and detail responses include the immutable NetworkCapture
`uid` alongside `captureId`. The API reports an empty operator phase as
`Pending`. To act on a reviewed row, send its UID in `X-Gameplane-Capture-UID`
on detail, download, stop and delete requests. This header is optional for
existing clients. A stale, blank or repeated value returns 404 before the
API sends a stop, serves a file or attempts cleanup. The server selection
remains independent in `X-Gameplane-Server-UID`.

- **POST `/servers/{name}:capture-start`** — Create a NetworkCapture CR and transition to Pending; request body: `{filter?: string, maxDurationSeconds: int, maxSizeBytes: int64, ttlSecondsAfterFinished?: int64}`; response: `{captureId, uid, phase, serverName, filter, maxDurationSeconds, maxSizeBytes, ttlSecondsAfterFinished, createdAt, startedAt?, completedAt?, bytesWritten, packetsWritten}` (HTTP 202 Accepted)
  - The selected Kubernetes identity needs `create` on `networkcaptures` and `update` on `networkcaptures/status` for the initial Pending phase. A status-write denial can follow a successful CR create; callers must inspect existing captures instead of blindly repeating start.
  - Verifies server exists and `spec.capture.enabled = true`; returns 400 if capture not enabled on server
  - Validates pcap-filter expression before CRD creation (FR-003; character whitelist + length check, no full BPF compile); returns 400 on invalid filter (e.g., control chars, >1024 chars)
  - Enforces maximum one Pending/Running capture per server (rejects with 409 Conflict if one exists); checks both `status.capture.activeCapture` and scans all NetworkCaptures as a guard against eventual consistency lag
  - Status written by the operator or the agent while the request is checked does not refuse it; a change to the server's owner, labels, annotations or spec, or a replaced server, is refused with 403
  - Validates duration (1..3600s) and size (1..cluster-max bytes); returns 400 if out of range
  - Resolves TTL: a missing, zero or negative `ttlSecondsAfterFinished` uses the server's `spec.capture.retentionSeconds`, or the cluster default. Validates the result (60s to the cluster maximum); returns 400 outside that range (cluster maximum is 604800s / 7 days by default, storage-limitation-informed, not a legal requirement)
  - Creates NetworkCapture CR with ownerReference to GameServer (cascade delete on server deletion)
  - Audit: `WriteSync()` before response body is sent (FR-006); reason field records "invalid_body", "server_not_found", "error", "capture_not_enabled", "invalid_filter", "invalid_duration", "invalid_size", "capture_in_progress", "ttl_too_small", "ttl_exceeded", "create_failed", "gateway_unavailable", "feature_disabled", "capture_backend_forbidden", or "" on success

- **POST `/servers/{name}:capture-stop`** — Request that a Pending/Running NetworkCapture be stopped; request body: `{captureId: string}`; response: `{captureId, uid, phase, serverName, filter, createdAt, startedAt?, completedAt?, stoppingReason, bytesWritten, packetsWritten}` (HTTP 200 OK)
  - Returns 400 if `captureId` is missing or empty in request body
  - Returns 404 if capture not found or doesn't belong to this server
  - Returns 409 if capture is not in Pending or Running phase (already Completed/Failed/Expired)
  - **Network capture stop flow (F-259; maintainer decision 2026-09-25):** sets only the `gameplane.local/stop-requested` annotation (RFC3339 UTC time of the first request) via `kube.StopNetworkCapture`; it never writes status. The operator's NetworkCapture reconciler stops the sidecar (closing the PCAPNG) and only then sets `phase=Completed`, `completionTime`, `message="stopped by user request"` and `SidecarStopped=True` (see `operator/specs.md`, "Network capture stop flow"). The response therefore normally reports the pre-stop phase (Pending/Running); clients poll `:captures`/`:capture` until Completed before downloading.
  - Idempotent: a repeat stop while the capture is still Pending/Running (operator not yet caught up) is a 200 no-op that keeps the original annotation value; once Completed it is a 409 as above.
  - `:capture-disable` requests the stop of every Pending/Running capture the same way before clearing `spec.capture.enabled`.
  - `:capture-file` gates on `phase=Completed` only; since the API no longer writes Completed, Completed means the sidecar has stopped and the file is closed. (PR #449's interim download-side polling for `SidecarStopped` was removed in favour of this.)
  - Audit: `WriteSync()` before response; reason field records "invalid_body", "missing_id", "not_found", "error", "not_running", "stop_failed", "capture_backend_forbidden", or "" on success

- **GET `/servers/{name}:captures`** — List all NetworkCaptures for a server (active and historical); response: `{captures: [...], total: int, limit: 100, offset: 0}`
  - Filters by server owner UID, namespace, name and permitted backend before computing the total
  - Excludes Expired captures (phase == Expired)
  - Includes Pending/Running/Completed/Failed; client can filter by phase
  - Each item includes phase, timestamps, packet and byte counts, retention expiry, and independent `controls.stop`, `controls.download` and `controls.delete` decisions for that capture. The granular metadata view redacts the packet filter.
  - Audit: `WriteSync()` before response (non-GET auditing, rare but required for capture list due to FR-006 gap on GET operations)

- **GET `/servers/{name}:capture`** — Fetch a single capture's metadata, status, and counts; query param `id={captureId}`; response: capture object with full details (HTTP 200)
  - Returns 400 if `id` is missing or empty
  - Returns 404 if capture not found, doesn't belong to this server, or phase == Expired
  - Response includes phase, timestamps (createdAt/startedAt/completedAt), filter, limits, byte/packet counts, and computed `expiresAt`
  - Audit: none (see "Capture operation auditing")

- **GET `/servers/{name}:capture-file`** — Download completed PCAPNG file from sidecar; query param `id={captureId}` (HTTP 200 on success)
  - Returns 400 if `id` is missing or empty
  - Returns 404 if capture not found or doesn't belong to this server
  - Returns 404 if capture phase == Expired (TTL window elapsed)
  - Returns 409 for any phase other than Completed (Pending, Running, or Failed — Expired is handled above as 404, not here)
  - For the local game pod, the API uses `https://<gs>-agent.<ns>.svc.cluster.local:9091/v1/targets/{serverUID}/captures/{id}/uids/{captureUID}/file` over mTLS. The node backend uses its verified endpoint and the same path. A filename alone never authorizes file access.
  - Remotely, the central API resolves the selected server and capture UIDs and calls the registered gateway's versioned capture-file route. The gateway independently validates live ownership, phase and TTL, then reaches the selected cluster's fixed sidecar Service on 9091. The sidecar validates persisted server/capture identity before serving bytes. No fallback to local data or an unbound legacy remote file is permitted.
  - **CRITICAL (FR-006):** Audit `WriteSync()` with status code BEFORE streaming starts (on both success and error paths); if audit write fails, returns 500 and stops download entirely (audit failure fails the operation)
  - Sets response headers: `Content-Type: application/vnd.tcpdump.pcap`, `Content-Disposition: attachment; filename="capture-{id}.pcapng"`
  - The API rechecks both UIDs, the original request and current stream access before forwarding the response. It streams the body and supports partial responses, including `Content-Range`.
  - A sidecar transport timeout returns 504. Other connection failures, upgrades and unexpected redirects return 502. Sidecar errors use the status without relaying the worker's response body.
  - A synchronous audit row records the initial decision. On a subsequent download failure, the API attempts a `download_failed` correction even if the caller has disconnected.

- **DELETE `/servers/{name}:capture`** removes a terminal capture with UID and resource version preconditions. Remote deletion requires confirmation of file cleanup before removing the NetworkCapture. Gateway failure retains the resource for retry. Local sidecar cleanup uses the same UID checks. If cleanup cannot be confirmed, the record can still be removed. Check `fileCleanupUnconfirmed` in the response and `file_cleanup_unconfirmed` in the audit event.

- **Error responses:** All errors are plain text via `httperr.WriteCode()`, no JSON envelope; callers that send `Accept: application/problem+json` get RFC 9457 documents (see Problem document negotiation). Status codes include 400 (validation), 404 (not found or stale identity), 409 (conflict/wrong state), 501 (capture feature or required gateway capability unavailable), 502/504 (gateway transport failure), 503 (sidecar unavailable), and 500 (internal error).

**Fully implemented endpoints (all routing registered, RBAC gated, handlers complete):**

- **POST `/servers/{name}:capture-enable`** — Enable capture sidecar injection on a GameServer (sets `spec.capture.enabled = true`, triggers live injection)
  - Enable and start use the selected cluster's feature flag. For a remote cluster, authenticated gateway capabilities supply that flag plus retention/default duration/default size settings; an incompatible or unreachable gateway fails closed before mutation.
  - The API patches only `spec.capture.enabled`. The operator injects the ephemeral container into the running Pod.
  - Requires enable and read on the selected workload backend, or its historical capture-management grant
  - Both enable and disable can retry a conflict caused by a status update on the same server. Each attempt checks the caller, server UID, current backend and resource version. Changes to the spec, ownership or a newly active capture require a fresh request. If status updates keep racing the write, refresh after HTTP 409.

- **POST `/servers/{name}:capture-disable`** — Disable capture on a GameServer (sets `spec.capture.enabled = false`)
  - The API requests a stop for each authorized Pending or Running capture and clears the flag. The operator stops captures and refuses new ones. Kubernetes keeps an injected ephemeral container until the Pod is recreated.
  - A status retry repeats only the flag update. It does not issue duplicate stop requests.
  - Requires disable and read on the selected workload backend, or its historical capture-management grant
  - Both actions write a synchronous audit result before returning. A rejected retry records the access denial or final patch failure.

### Add-ons and runs from the panel (spec 058)

- `GET /admin/addons` lists the seven add-ons from their mounted presence records. With `addonInstaller.enabled` in the main chart it adds `install` (is the installer there, may the caller use it, version, namespace) and per add-on `manager`, `action` and `run`. An add-on that the upgrade across the split could not install has a failed `run` with the reason, with or without that setting (`addon.ReadMigration`, mounted at `/etc/gameplane/addon-migration`; `contracts/migration.md` of spec 058).
- `POST /admin/addons/{name}/runs` (`action`, `settings`) exists only with that setting and only for the primary admin. It checks the short form (`addon/form.go`), writes the audit row, then the request into the ConfigMap `gameplane-addon-requests`. The API runs nothing itself and may touch only that ConfigMap and the installer's status. Codes: `specs/058-split-helm-chart/contracts/panel-install.md`.
- The leading replica audits the result of each finished run once; `addon_run_results` (migration 043) holds the runs already recorded.

### SFTP access (spec 040)

**Personal credentials** (`api/internal/handlers/sftp.go`, mounted on `/users`, session callers only; SFTP-session and MCP-token callers are refused):
- `GET /users/me/sftp`: the caller's SFTP view (keys, whether a password exists, address and host key fingerprint when SFTP is enabled).
- `PUT /users/me/sftp/login-name` with `{"loginName"}`: choose the SFTP username. An empty value goes back to the default.
- `POST /users/me/sftp/keys`: add one public key (ed25519, ECDSA or RSA of at least 3072 bits; at most 20 per user; a key may belong to one account only). `DELETE /users/me/sftp/keys/{id}` removes it and ends sessions that used it.
- `POST /users/me/sftp/password`: generate the one password (length 20 to 40). The one-time response contains `password`, `length` and the exact UTC `createdAt` stored alongside the hash. The profile returns only metadata, including the same creation time down to fractional seconds. `DELETE /users/me/sftp/password` revokes it.
- For another account, `GET /users/{id}/sftp` requires `userSftp:read` and returns credential metadata. Deleting a key or password also requires `userSftp:revokeKey` or `userSftp:revokePassword` respectively. Protected-account checks apply. The historical `users:manage` retains these effects.

**Remote endpoints and service tokens**

- `GET /clusters/{name}/sftp` returns the caller's current `capabilities` and an opaque `registrationVersion`. `sftp:endpoint:read` adds the address, public host-key fingerprint and `endpointVersion`, including for an unset endpoint. `sftp:tokens:read` adds active token metadata. A caller with only token access learns no endpoint details.
- `PUT /clusters/{name}/sftp` needs the endpoint read and edit duties. Send the address and host-key fingerprint together. Use a DNS name (including IDNA), dotted decimal IPv4 or bracketed IPv6 without a zone, optionally followed by a port from 1 to 65535. The address is limited to 255 bytes. Use an OpenSSH `SHA256:` fingerprint with the 32-byte digest in canonical unpadded Base64. Helm configures the local endpoint.
- `POST /clusters/{name}/sftp-token` needs token read and issue rights. The 201 response shows the new secret once. Keep at most two tokens active per registration. `DELETE /clusters/{name}/sftp-token/{id}` requires token read and revoke on that registration and ends the dependent sessions. Both mutations accept no body or `{}`. Removing issuance rights leaves issued service tokens valid until revoked. The historical `cluster:manage` retains the covered duties.
- The panel's own endpoint follows the presence record of the SFTP add-on (spec 058) while the API runs: address and port, the Secret with the host key, and the Secret with the local service token. The API holds the token's Secret name only; `SFTPTokenFollower` reads the Secret when the add-on appears or changes and every 30 seconds. An endpoint that logs in to another panel (`local` is not `true`) is not shown as this panel's own. Uninstalling the add-on does not revoke the token, because its Secret is kept for the next install and a revoked token cannot be registered again.
- The local service token is `gpsftps_` followed by 43 ASCII letters, digits, hyphens or underscores. Under the token issuance lock, the API can bind a matching active pre-upgrade seed once or replace the current seed and end its sessions. Both paths respect the two-token limit. Cleanup retains revoked service token digests to prevent a restarted replica from registering an old Secret again. The internal list includes the last 30 days of revocations. The cluster drawer shows only active tokens.
- On all three mutations, send `X-Gameplane-Registration-Version` from the view. For the endpoint PUT also send `X-Gameplane-Endpoint-Version` from the same read. These optional preconditions return 409 on stale versions. Reopen the drawer and review the current address and key before retrying. Never attach an endpoint version to a token mutation.

**Endpoint-facing routes**

- `POST /sftp/v1/login` authenticates the endpoint by service token and accepts exactly one SSH public key or SFTP password. The login name is valid UTF-8 with 1–254 characters, excluding whitespace, controls and `/`. A tagged email such as `alice+games@example.com` is a whole login name. A final `+survival` or `+namespace/survival` selects a server. Resolve the panel username first, then the chosen SFTP name, then an unambiguous default display name. A panel username takes precedence over a colliding alias. Apply the username budget to the full base name, before credential work. Refusals use `server.sftp.login_failed`. Record file operations with `source: sftp`.
- A target login resolves just that server and pins its UID before issuing the session. It does not enumerate the fleet or fall back to another namespace. `GET /sftp/v1/servers` uses the SFTP session. Tree inventory verifies each namespace before and after enumeration and checks the current UID with one live GameServer read per listed row. It verifies the original credential and visible grants together before responding. The `write` hint cannot authorize an operation.
- `POST /sftp/v1/sessions/check` and `POST /sftp/v1/sessions/end` accept `{"sessionTokens":[...]}` with at most 500 entries. Authenticate the service on the same cluster registration. Check returns revoked tokens without caching. End ignores unknown and foreign tokens. Dashboard cookies cannot substitute for service or session tokens.

On a targeted login the daemon keeps the returned namespace, name and UID as the SSH root until reconnect. On a tree login it selects each file handle from the inventory. The API binds the bearer to its registration. Every SFTP file request must include one `expectedUID` matching the current server. The API checks `sftp.connect` and the Files permission for each path on each server reached. Listing a directory, reading a file and overwriting one require separate decisions. Rename checks the source and destination. The virtual root and server folders remain read-only. The [session route table](../specs/done_040-sftp-access/contracts/api.md) lists the permitted methods and edit operations.

For UID-pinned `stat` and `lstat`, `listed=1` rechecks the exact path's `files.stat` permission. A non-cacheable 204 authorizes reuse of fresh listing metadata without another agent read. Operation probes never grant stat access. A fresh download or range request authorizes itself. Before reusing held bytes, the SFTP daemon rechecks after two seconds idle or five seconds from the start of the last download or probe. Directory pages older than five seconds require a fresh listing of the same path. A changed order or UID terminates the handle. Denial discards the stream and held bytes.

On SQLite and PostgreSQL the API checks the original credential and the bound grants every 2.5 seconds with a 2.5-second deadline. This keeps ongoing file transfers within the five-second revocation window. A successful check slides the session at most once a minute. Server streams can share one fresh registration and namespace read per pinned client pair and namespace. Only checks waiting before that lookup starts can share it. Periodic checks collect waiters for 25 ms inside the deadline. The final check before sending an event uses a separate 1 ms window so frames do not queue behind a periodic check. Admission, transaction reads, credential checks and per-server decisions remain independent.

### OIDC role mapping and Helm-seeded provider (install-time configuration)

**Helm-seeded provider synthesis & coexistence:**
- **Startup:** API synthesizes a read-only "helm" provider when `--oidc-issuer` is set (Helm-seeded OIDC configuration exists). This synthetic provider coexists with:
  - Dashboard-managed OIDC providers (stored in the "auth" config row, can be created/edited/deleted via API)
  - Local login when enabled. A missing auth row allows local sign-in on a fresh installation. Both databases refuse malformed settings. See [operator recovery](../docs/security.md#lockout-guard-and-break-glass).
  - Legacy fallback paths for backward compat (legacy provider mirrors Helm config as identity)
- **Provenance:** The "helm" provider's groupsClaim, defaultRole, and roleMappings come from CLI flags (`--oidc-groups-claim`, `--oidc-default-role`, `--oidc-role-mapping-*`) only. It is not a database row; it is synthesized at runtime from flags and the optional `helmOverride.roleMappings` overlay (see below). The rules flag `--oidc-role-rules` (env `GAMEPLANE_OIDC_ROLE_RULES`, JSON array of `{group, role}`) is the new-form source; see "SSO role rules and role source" below.
- **Per-login re-evaluation:** Role mappings are read at login time from the current "auth" config row, so override changes take effect immediately on the next login without restart or Helm upgrade.

**SSO role rules and role source (spec 034):**
- Each dashboard or Helm provider can define an ordered `roleRules` list of `{group, role}` pairs. Group names match exactly and case matters. The first match wins. A rule can name any existing panel role. With rules enabled, the fallback `defaultRole` can name a panel role, deny sign-in (`deny`) or default to Viewer (`""`). With no rules, a new user needs an explicit fallback role. An existing active account keeps its role and source.
- **Old form:** `roleMappings` (admin/operator/viewer lists) is converted to rules in the order admin, operator, viewer (`rulesFromMappings`), so one engine serves both forms. Setting both `roleRules` and `roleMappings` on one provider is refused: `PUT /admin/config/auth` returns 400 `server.config.auth_both_mapping_forms`, the chart fails to render, and the API exits at startup with `--oidc-role-rules` plus any `--oidc-role-mapping-*` flag.
- **Validation:** the pure auth validator (`validateAuth`) checks shape only; on save, `configHandler.checkAuthRoles` checks each rule role and each `defaultRole` other than `""` and `deny` (providers and `helmOverride`) against the `roles` table (`db.RoleExists`) and refuses an unknown one with 400 `server.config.auth_role_unknown` (arg `role`). Helm values are not checked at install, so a missing role is caught at sign-in.
- `applySignIn` in `api/internal/auth/oidc.go` looks up the account by issuer and subject. It refuses suspended accounts and accounts awaiting setup before considering the stored role source. A new account needs a usable role. An active `manual` account keeps its stored role even when a rule would refuse sign-in. With mapping enabled, an `sso` or `sso_pending` account receives the rule result. Denial or a missing role refuses sign-in and preserves the role and source. Successful synchronization moves `sso_pending` to `sso`.
- **Role source column:** `users.role_source TEXT NOT NULL DEFAULT 'manual'` (`api/internal/db/migrations/common/022_user_role_source.sql`), values `sso`, `sso_pending`, `manual`. The migration sets `sso` for every user with an `oidc_links` row. `PATCH /users/{id}` with any role sets `manual`, even when the value is unchanged. `PATCH /users/{id}` with `roleSource: "sso"` sets `sso_pending` and leaves the role alone (400 `server.users.role_source_invalid`, `_with_role`, `_not_sso` for bad input). `userDTO.roleSource` is always present.
- `emitRoleDecisionAudit` records the provider, rule, group, role, source and result. Results include `applied`, `unchanged`, `kept_manual`, `admitted_manual`, `guard_last_manager`, `refused_suspended`, `refused_pending`, `refused_deny` and `refused_missing_role`. An unchanged role normally produces no decision event. Moving from `sso_pending` to `sso` with the same role records `unchanged`. See [audit results](../docs/oidc.md#audit-log-reasons).
- **Refusal response:** the generic 403 used for every refused SSO sign-in; the body names no group, rule or role.
- **Role deletion guard:** `DELETE /roles/{name}` returns 409 `server.roles.in_use_by_sso` (with `provider`, or `helm`) while a provider's `roleRules` or `defaultRole`, or the Helm override or Helm policy, uses the role.
- **Helm override:** `helmOverride.roleRules` replaces the whole Helm rule list; `helmOverride.defaultRole` replaces the Helm fallback; the dashboard's "Reset to Helm default" saves the auth section without `helmOverride`, which removes both and any old `roleMappings` override (`DELETE /admin/config/auth/role-mappings/{role}` still removes one old-form role key only). `GET /admin/config` `installTimeSettings.oidcHelmProvider.roleRules` is the effective Helm seed.

**Profile claims (username, display name, email):**
- **Claims read:** `sub`, `email`, `name` and `preferred_username` from the ID token. When any of `email`, `name` or `preferred_username` is missing, the callback asks the provider's userinfo endpoint (bounded by `oidcUserInfoTimeout`, 5s) and fills only the empty fields. The userinfo response is used only when its `sub` equals the ID token's (OIDC Core 5.3.2). A userinfo error, timeout, subject mismatch or claim-decode failure is logged and the login continues with the ID token claims.
- **New user username:** `preferred_username`, then `email`, then the raw `sub`; a taken name gets `+<first 8 chars of sub>` (`pickUniqueUsername`).
- **Existing user refresh (every login):** a non-empty IdP `email` or `name` overwrites the stored `users.email` / `users.display_name`; empty claims never clear stored values. `oidc_links.email` follows an email change. A username still equal to the raw `sub` is renamed to the new-user choice above once `preferred_username` or `email` is available; any other username is never changed. A refresh failure is logged and never blocks the login.

**Group-claim extraction & role assignment:**
- **Claim name:** Defaults to "groups" when `--oidc-groups-claim` is empty or unset. Otherwise uses the configured name. Extraction honors the configured (or default) name on every login (not cached).
- The old `roleMappings` form checks admin, operator and viewer groups in that order. A Helm override can supply the mapping even if Helm seeded no groups. Without a mapping, group names alone confer no role.
- A verified demotion of an SSO-managed primary `admin` takes effect even for the final administrator. Only a delegated manager whose current role is different from `admin` can retain the role under `guard_last_manager`. That guard protects the last assigned or usable user manager.
- Returning a hand-set account to SSO control lets the next successful mapped sign-in restore its former role. To lower the role permanently, change group membership or the matching rule and check the fallback. See [role source and sign-in](../docs/oidc.md#role-source-and-sign-in).

**The helmOverride overlay:**
- **Storage:** Lives in the "auth" config row as `helmOverride.roleMappings.{admin, operator, viewer}`. No separate table, no migration beyond the existing config table. The entire overlay is optional.
- **Shape:** Each role key (admin/operator/viewer) is independently optional:
  - **Absent:** use the Helm-seeded value (from `--oidc-role-mapping-*` flags)
  - **Non-nil array (including `[]`):** override with this array; `[]` means "nobody maps to this role"
  - Provenance is **derived from key presence** — no explicit `source` field exists. A key's presence alone means DB-overridden; absence means Helm-seeded.
- **Merge semantics:** Non-nil replaces the Helm seed in full (not a merge); `[]` is distinct from absent.
- **Reset route:** `DELETE /admin/config/auth/role-mappings/{role}` removes a single role's key, restoring the Helm-seeded value for that role.
- Primary panel admins write the complete auth section including `helmOverride` through `PUT /admin/config/auth`. `GET /admin/config` returns the current override under `auth.helmOverride` to auth readers. The original Helm seed, when configured, appears separately under `installTimeSettings.oidcHelmProvider` and requires `config:read`.
- **Audit:** Set/change operations are audited with reason "oidc role mapping override set: role=<role> groups=<groups>". Reset operations are audited with reason "oidc role mapping override reset: role=<role>".

**installTimeSettings response object:**
- **Returned by:** `GET /admin/config` (requires `config:read` permission)
- **Content:** Read-only snapshot of Helm-seeded values captured at startup:
  - `gameDataStorageClass` (string, the value of `--game-data-storage-class` flag)
  - `oidcHelmProvider` (object with `groupsClaim`, `defaultRole`, `roleMappings.{admin, operator, viewer}`, `roleRules` — the original Helm seed, never merged with overrides)
- **Immutability:** Never changes after startup, unaffected by any override (helmOverride.roleMappings changes do not appear here). Allows clients to always see what was Helm-configured vs. what was overridden.
- **Presence:** Absent entirely when no install-time values are reportable (empty storage class, no Helm OIDC).

### User theme preferences (feature 016)

Per-user dashboard styling (theme preset, appearance mode, custom colors, custom CSS overlay) stored server-side so it follows the account across devices. Contract: `specs/done_016-user-theme-customization/contracts/user-preferences-api.md`.

**Storage (migration `011_user_theme_preferences.sql`, api/internal/db/migrations/):**

- `user_preferences` — 1:1 with `users`:
  - `user_id` INTEGER PRIMARY KEY, REFERENCES `users(id)` ON DELETE CASCADE (FK enforced only on Postgres; modernc-sqlite runs with FK OFF, matching the convention noted in 003_roles.sql)
  - `theme_type` TEXT NOT NULL DEFAULT 'preset' — base mode: `"preset"` | `"custom_colors"` (and `"installed"` since spec 043, see "Theme marketplace") (custom CSS is an independent overlay flag, not a base mode)
  - `preset_id` TEXT NOT NULL DEFAULT 'pink' — `"pink"` | `"legacy"`
  - `appearance_mode` TEXT NOT NULL DEFAULT 'system' — `"light"` | `"dark"` | `"system"`
  - `custom_accent`, `custom_surface` TEXT NULL — `#RRGGBB` hex colors
  - `custom_css_enabled` INTEGER NOT NULL DEFAULT 0 — overlay on/off flag
  - `custom_css` TEXT NULL — sanitized stylesheet (max 32 KiB, see FR-013 below)
  - `updated_at` TEXT NOT NULL (application-generated RFC3339 UTC in Go)
  - Index `idx_user_preferences_user` on `user_id`
- **Backfill (FR-003, SC-001):** every user existing at migration time is initialized with the legacy preset (`INSERT ... SELECT id, 'preset', 'legacy', 'system' FROM users`), preserving the pre-feature orange appearance on upgrade. Accounts created afterwards rely on column defaults plus the code-level `db.DefaultUserPreferences()` (pink preset, system appearance, overlay off) returned by `Store.GetPreferences` when no row exists.
- **Store layer (api/internal/db/preferences.go):** `GetPreferences` (returns `DefaultUserPreferences()` on no row), `UpsertPreferences` (full-row replace — the caller owns merge/retention semantics), `ResetPreferences` (the single operation that NULLs the custom columns). Enum validation and CSS sanitization live in the handlers, not the store.

**Endpoints (mounted in `MountUsers`, all require a valid session — any authenticated user manages their own styling; no RBAC permission beyond authentication):**

- **GET `/users/me/preferences`** — returns the effective preferences object `{themeType, presetId, appearanceMode, customColors, customCssEnabled, customCss, updatedAt}`; a user without a stored row gets the defaults (pink/system/nulls). 401 when unauthenticated.
- **PUT `/users/me/preferences`** — handler-level merge (FR-012). Required: `themeType` (enum), `presetId` (`"pink" | "legacy"`), `appearanceMode` (enum), `customCssEnabled` (bool). Optional: `customColors` (`accent`/`surface`, each validated against `^#([0-9a-fA-F]{6})$`), `customCss` (sanitized per FR-013). The handler reads the stored row and applies only the fields present in the body, so omitted custom fields keep their stored values — an ordinary update (preset switch, overlay toggle) can never null them. 400 names the offending field/rule; 401 unauthenticated; 403 CSRF mismatch.
- **POST `/users/me/preferences/reset`** — the **only** operation that deletes stored custom settings (FR-012): NULLs `custom_accent`/`custom_surface`/`custom_css`, sets `custom_css_enabled = 0` and `theme_type = 'preset'`. Optional body `{presetId?, appearanceMode?}` (each validated; omitted fields resolve to the user's current values). Returns the resulting preferences object.
- **GET `/users/me`** — embeds `preferences` in the profile payload (`userDTO.Preferences`) so the dashboard can apply the theme without a second round-trip on boot. Also embeds `permissionsByCluster` (cluster → namespace → sorted []string of permissions) so the frontend can determine cluster-specific access without triggering 403 errors on multi-cluster deployments. The existing `permissions` field (namespace → permissions, merged across clusters) is preserved for backward compatibility. Neither field is present on other user payloads.

**FR-013 custom CSS sanitization (authoritative enforcement gate, `sanitizeCustomCSS` in api/internal/handlers/users.go):**

A submitted stylesheet is rejected with 400 and a message naming the offending rule when it:
- exceeds 32,768 characters (32 KiB);
- contains an `@import` rule;
- contains an external `url()` reference (absolute `http://`/`https://` or protocol-relative `//host/...`, remote fonts included) — inline `data:` URIs are permitted;
- contains an ASCII control character other than tab, line feed, form feed or carriage return (a URL parser drops them in front of a reference);
- has unbalanced `{`/`}` braces;
- contains `<style`, `</style`, `<script`, or `</script` (DOM-escape defense against breaking out of the `<style>` element).

**FR-012 retention invariant:** `custom_accent`, `custom_surface`, and `custom_css` survive preset switches and overlay toggles; only the reset endpoint clears them. Client contract: ordinary updates omit optional custom fields rather than sending explicit nulls.

### Theme marketplace (spec 043)

Per-user themes from admin-managed sources. Contract: `specs/043-theme-marketplace/contracts/themes-api.md`; data model: `specs/043-theme-marketplace/data-model.md`. Package `api/internal/themes` (`Service`), handlers `handlers/themes.go` (`MountThemes`: catalog and sources), `handlers/theme_sources.go`, `handlers/themes_catalog.go`, `handlers/themes_installed.go` (`MountInstalledThemes`), both mounted in `cmd/main.go`. Same code in combined and standalone mode: sources live in the panel database and the API fetches themes itself, with no operator (OD-4 A).

**Routes:**
- `GET|POST /themes/sources`, `PUT|DELETE /themes/sources/{name}`, `POST /themes/sources/{name}/refresh` (202, indexes in the background) — RBAC rule `/themes/sources` → `themes:manage` (OD-7). Settings errors are 422 (`themes.SourceError`); duplicate name, deleting `official` (`builtin: true`, disable only) and refreshing a disabled source are 409. Source names are DNS labels of at most 40 characters; `refreshInterval` is seconds (default 3600, minimum 300); `verify` (`{key: PEM}` or `{keyless: {issuer, identity}}`) only for `oci`; URLs carrying credentials are refused.
- `GET /themes/catalog?q=&tag=&source=` → `{themes, sources}`: entries of enabled sources only; `sources` lists enabled sources with a `lastError` (the raw text only for `themes:manage`, a generic text otherwise). `GET /themes/catalog/{id}` adds `changelog`, `homepage`, `problems` and, for `valid` entries, `tokens` and `css`. The preview route serves the stored PNG or WebP with `Cache-Control: private, max-age=3600` and `X-Content-Type-Options: nosniff`.
- `GET|POST /users/me/themes`, `GET|DELETE /users/me/themes/{id}`, `POST /users/me/themes/{id}/update` — the caller's own rows only (another user's id is 404). Install takes `{catalogId, select?}`: 201, 409 `already_installed`, 409 `source_disabled`, 422 `entry_not_valid` (status not `valid`), 409 `install_limit` past `themes.MaxInstalledThemes` (50). Update moves to the newer `valid` entry with the same source id and theme name: 409 `no_update`, `source_disabled` or `source_removed`. Delete of the selected theme sets the preferences to preset Pink in the same transaction (FR-011). `updateAvailable` and `sourceRemoved` (source deleted, disabled, or no entry for the theme) are derived per request.
- `PUT /users/me/preferences` accepts `themeType: "installed"` with `installedThemeId` (422 if not the caller's); the preferences object carries `installedThemeId` and, when selected, `installedTheme: {tokens, css, version}`.

**Credential Secret rule (OD-5, valgul 2026-11-27):** a source names an admin-made Secret in the credentials namespace by name (`credentialSecret`, column `credential_ref`), like a ModuleSource `pullSecretRef`/`secretRef`. The panel only reads it for each pull (`kube.Client.Secrets`: a Kubernetes Secret in combined mode, a panel-encrypted management object in standalone mode) and never creates, changes or deletes it. Keys: `.dockerconfigjson` for `oci`; `token` or `username` + `password` for `git` and `http`; a `local` source takes none (422). **Destination binding:** anyone with `themes:manage` chooses the URL a `git` or `http` credential is sent to, so the Secret must name that URL itself: annotation `gameplane.local/git-source-url` or `gameplane.local/http-source-url` equal to the exact source URL, the same annotations as a ModuleSource credential (`themes.sourceCredential`). A Secret without it, or with another URL, is never sent and the source fails with a `lastError` naming the Secret and the annotation. An `oci` docker config needs none: each entry is sent to its own registry only. On create an absent field, `null` and `""` all mean none; PUT without the field keeps it, `null` or `""` clears it, and it stays when the location changes. Responses show the name only, never values; a missing Secret or key fails the source with a `lastError` naming the Secret.

**Indexer (`themes/indexer.go`):** source types `oci` (explicit theme list under a registry prefix, `<url>/<name>:<semver tag>`, plain HTTP only with `oci.insecure`), `git`, `http` (archive) and `local` (under `--themes-local-root` / `GAMEPLANE_THEMES_LOCAL_ROOT`; empty, the default and the chart's setting, disables local sources). Fetching uses `bundlefetch` (OCI artifact type `application/vnd.gameplane.theme.v1+json`, layers keyed by their title annotation, total capped at `themepkg.MaxPackageBytes`); dials go through `netguard.IsAllowed`, so in-cluster registries are reachable and link-local and metadata addresses are not. Each package is validated with `themepkg.Validate` (name and version must match the published ones) and, when the source has a verify policy, checked with the `bundlefetch/verify` cosign verifier; a failed check stores status `unverified` with problem rule `signature`. The latest version is the highest semver tag without a pre-release part, else the highest pre-release. An unchanged digest skips re-validation (for `oci` also the download, because the digest is looked up first; the other types fetch the whole source on every refresh), except for an `unverified` entry (re-checked on every refresh, since a signature can be pushed after its package) and after a verify policy change, which first marks the source's valid entries `unverified` (`db.MarkThemeCatalogUnverified`) and then re-checks every entry, so a re-check that cannot reach the registry is retried by later refreshes. A theme that fails keeps its previous row; a source where every theme fails records `last_error` and keeps its catalog. Errors are redacted (no URL userinfo or query). `Service.Run` runs on the leader replica only (`runPanelWorkers`): every 30 s it refreshes due sources one at a time, each bounded by 2 minutes; each theme is stored as soon as it is checked, and a refresh that runs out of time keeps those themes, records the sync time and how many are left in `last_error`, and continues with them on the next refresh; create, edit and refresh start an index at once.

**Official source:** `SeedOfficial` creates and, on every start, reconciles the reserved `official` row (`oci`) from `GAMEPLANE_THEMES_OFFICIAL_SOURCE` (anything but `false` enables it), `GAMEPLANE_THEMES_OFFICIAL_URL`, `GAMEPLANE_THEMES_OFFICIAL_THEMES` (comma list) and, when `GAMEPLANE_THEMES_OFFICIAL_VERIFY=true`, the keyed policy `GAMEPLANE_THEMES_OFFICIAL_COSIGN_KEY`, all set by the chart from `themes.officialSource` (OD-6). The URL, theme list, insecure flag and verify policy are chart-owned (a PUT keeps them; its allow globs and the enabled flag and refresh interval apply); a restart keeps the admin's enabled flag and refresh interval. A restart that changes the verify policy (a rotated signing key) marks and re-checks the source's entries as an admin policy edit does. An empty theme list indexes nothing.

**Tables (migration `common/028_theme_marketplace.sql`):** `theme_sources`, `theme_catalog_entries` (unique `(source_id, name)`, preview bytes as `BYTEA`/BLOB), `user_installed_themes` (a snapshot: tokens, sanitized CSS, version, digest; `source_id` set to NULL when its source is deleted, so the copy stays and reads as source removed), and `user_preferences.installed_theme_id`. Ids are generated in Go; there are no `REFERENCES`, so dependent rows are deleted or nulled in Go transactions (`DeleteThemeSource`, `DeleteInstalledTheme`, `DeleteUser` also deletes the user's installed themes).

**Audit:** `theme_source.create|update|delete|refresh` and `theme.install|update|remove`. Reads are not audited.

### DNS zone writes (spec 046)

Routes and payloads: `specs/046-dns-record-managers/contracts/rest-api.md`. Handlers in `api/internal/handlers/dns_zones.go`, `dns_zones_write.go` and `dns_zone_model.go`.

- **Zone file import stores plain TXT text.** `zoneTXTValue` (`dns_zone_import.go`) drops the quotes, decodes `\X` and `\DDD` escapes and joins the strings of one record, because the hub serves TXT values byte for byte. Empty text, control characters, bad escapes and invalid UTF-8 are rejected per line.
- **DNS layer off reads as 404.** The DNS CRDs ship with every install, but only the add-on chart `gameplane-dns` grants the API its DNSZone rules. `writeDNSErr` therefore answers 404, like a missing CRD (OD-9), both for a `NoMatch` error and for a Kubernetes 403 whose details name `gameplane.local/dnszones` (`dnsZonesDenied`); the dashboard shows such a cluster as "not enabled". A 403 on any other resource (Secrets, DNSRecordSets) keeps its 403.
- **Credential namespaces.** Provider credential Secrets (create, credential rotation, `credentialsSet`) live in `<control-plane ns>-dns-<provider>` (`dnsProviderSecretNamespace`, `dnsTarget.forProvider`), one namespace per provider manager so a manager's Role reaches no other provider's credentials (review 3 F14, OD-11). TSIG keys of hosted zones stay in `<control-plane ns>-dns`. The chart creates every namespace and grants the API `get, create, update, delete` on Secrets in each.
- **Multi-cluster create rollback.** A create that fails on one cluster deletes only the DNSZone and credential Secret objects this request created, each delete bound to the object's UID (`metav1.Preconditions`), so an object made by someone else under the same name is never removed. NotFound and UID conflicts count as already gone. The failure audit event's target ends in `rollback=complete`, or `rollback=incomplete left=<cluster>/zone/<name>,<cluster>/secret/<ns>/<name>` for objects it could not delete.
- **Update with new credentials.** The zone fields are written first, then the credential Secret. If the Secret write fails, the handler puts the zone's `spec` back with an `Update` bound to the resourceVersion of the write it undoes, so a concurrent edit is never overwritten. If that works the request fails with the credential error and the audit target records `credentials=not_saved undone=<fields>`. If the restore fails too (for example after a concurrent edit), the request fails with 500 `server.dns.zone_saved_credentials_not_saved` (`{fields}` names the fields that stayed saved; the ID survives 5xx masking through `httperr.keepsIDOn5xx`) and the audit target records `fields=<fields> credentials=not_saved`. A credentials-only update that fails records `credentials=not_saved`.

### Capture operation auditing

**Scope — which operations are audited** (per T010, specs/done_003-network-capture-sidecar/research.md):

- **REQUIRED (FR-006):** All capture write/delete operations are audited synchronously:
  - POST `:capture-enable` (enable) — recorded before response
  - POST `:capture-disable` (disable) — recorded before response
  - POST `:capture-start` (start) — recorded before response
  - POST `:capture-stop` (stop) — recorded before response
  - GET `:capture-file` (download) — recorded before response (despite being a GET, because FR-006 explicitly names "download" as a required audit event)
  - DELETE `:capture` (delete) — recorded before response, but after the deletion: if the audit write fails the client gets a 500 although the capture is gone, so check the capture before retrying
  
- **RECOMMENDED (product decision, not FR-006-mandated):** GET `:captures` (list) audit is recommended but not required by FR-006

- **NOT REQUIRED:** GET `:capture` (get-status) audit is not required by FR-006 and no handler-side write is performed for this endpoint

**Audit implementation pattern** (api/internal/audit/audit.go and api/internal/handlers/capture.go):

- **Synchronous writes:** All capture handlers call `Auditor.WriteSync(ctx, method, path, target, reason, status)` directly before writing the HTTP response body to the client
- **Signature:** `WriteSync(ctx context.Context, method, path, target, reason string, status int) error` (api/internal/audit/audit.go)
- **Timing:** The audit row is inserted into the database **before WriteHeader is called**, so if the audit write fails, the handler returns HTTP 500 (internal error) without sending the response body — **a failed audit write fails the entire capture operation (FR-006)**
- **Error handling:** WriteSync returns an error if the database write fails; the handler must check the return value and bail if it's non-nil. This is enforced by a helper method `auditWriteOrFail` in capture.go, which returns false on write failure (the handler then returns 500 without proceeding)
- **One row per request:** after a successful WriteSync, `auditWriteOrFail` calls `audit.MarkRecorded(ctx)`, which makes the global `audit.Middleware` skip its generic row for that request, so each capture mutation is audited once (the explicit row also carries `reason` and the composite `target`). If WriteSync fails the flag stays unset and the middleware row is written as a fallback

**Audit reason field** (migration 007_audit_reason.sql and audit.go):

- **Column:** `audit_events.reason` (nullable TEXT, added by migration 007_audit_reason.sql, api/internal/db/migrations/)
- **Purpose:** Structured, machine-readable reason codes for operations that need fault reporting beyond HTTP status — the capture start reasons are listed under `:capture-start` above
- **Hash chain compatibility** (api/internal/audit/chain.go):
  - The `reason` field **participates in the hash chain ONLY when non-empty** (api/internal/audit/chain.go computeHash function)
  - Pre-migration rows (written before 007_audit_reason.sql shipped) have NULL/empty reason and were hashed without a reason field; their stored hash remains valid and is verified bit-for-bit
  - Post-migration rows with non-empty reason include it in their content hash; two rows differing only in reason hash differently
  - The Verify function (api/internal/audit/chain.go) correctly reconstructs this at each row: pre-migration rows are hashed without reason (as originally computed), post-migration rows with non-empty reason include it
  - This preserves backward compatibility: the hash chain is never invalidated by the migration, and pre-existing audit rows remain verifiable

- The global audit middleware always passes `""` as the reason. Synchronous writers take the actor and client IP from the request context. The capture, backup archive and server security-override handlers fail the request with 500 when `WriteSync` fails. Others, such as the role mapping override in `config.go` and modpack changes, ignore or log the failure

**Fan-out to external sinks:**

- WriteSync passes the reason field to all configured external sinks (webhook, S3, stdout) via the Event struct (the Event type in api/internal/audit/audit.go), enabling external audit systems to capture structured failure reasons alongside the HTTP status code

**Capture permissions**

A namespace role can grant individual server capture duties. A whole-cluster
role can grant node capture duties. Each mutation requires the same backend's
read permission. The historical `captures:manage` permission retains its
original scope. Node diagnostic opt-in or opt-out also requires cluster-wide
administrative authority. The compatibility router matches the ten capture
routes before its generic server routes. The runtime resolves the actual
workload or stored capture before dispatch.

**Security & invariants:**

- **Asymmetry clarity:** Enable is live and restart-free. Disable is similarly live but not truly "off"  — the container remains in the pod until recreation. Spec.md documents this precisely; the dashboard says so under the capture setting (e.g., "The capture container itself stays in the pod, idle, until the pod is next recreated.").
- **Concurrent capture limit (API + operator):** API enforces at creation time (rejects 409); operator enforces again at reconciliation time. Two independent gates prevent race conditions and eventual-consistency lag.
- **Sidecar authentication:** mTLS only; both client cert+key and server CA are passed from cmd/main.go to MountCapture and built into an http.Client. No sidecar auth tokens in URLs (SSRF risk), no secrets echoed in logs.

### RBAC roles (three built-in + custom)

Kubernetes authorizes the native panel's ServiceAccount separately from the user's Gameplane role. In local-only mode, `--remote-clusters=false` skips remote credential discovery, exposes only authorized local cluster discovery and omits remote registration and gateway-management routes. Native Helm grants and the upgrade contract are specified in [the Kubernetes permission matrix](../docs/native-rbac.md).

**Panel, workload and server roles**

The built-in primary panel `admin` has installation-wide recovery authority. The historical panel `operator` and `viewer` retain the grants defined by their preserved roles. **Assigned servers only** supplies the protected primary binding and no server rights by itself.

A workload role can grant infrastructure duties and name any number of server roles. Assign it to a verified registration and, optionally, a namespace UID. An empty server-role selection grants infrastructure duties alone. Direct membership applies to one server UID. The four shipped, editable server roles are Viewer, Power User, Operator and Administrator. Their explicit actions and selectors are listed in the [server permission catalog](../specs/039-per-server-access/contracts/permission-catalog.md).

An assigned GameTemplate role supplies no grants while the server's template identity is unavailable. Its applicable Blocks still constrain independent sources of permission on that target. A verified different template, a removed assignment or a binding outside its original scope does not carry the role. Enforcement and preview use the same rule.

The typed settings endpoints return only visible selectors. A field edit needs its own effective view and edit permissions. A whole-server PUT also requires `servers:write`. Omit hidden fields on a round trip. Even a correct guess of a hidden shutdown timer, relay, load balancer class or rollout policy is refused. For the accepted fields and trust checks, see [Settings and module selectors](../specs/039-per-server-access/contracts/permission-catalog.md#settings-and-module-selectors). A new rollout request must name the currently advertised template revision. An older saved request can survive an unrelated edit.

For optimistic concurrency, keep the original UID and `resourceVersion` with the optional `X-Gameplane-Settings-Revision` response header from a typed GET or a full server detail read. A full server PUT can return a new pair. Send the reviewed header once on a settings PUT, a full server PUT or a tunnel credential PUT or DELETE. Use the original body version for settings or the `resourceVersion` query parameter for credentials. Without a proof, the submitted version must match. A client that supplies `If-Match` or `If-Unmodified-Since` cannot advance to a later version.

The proof binds the signed-in account, registration, namespace, unredacted server, effective template and version. It hides the previous heartbeat. Only a first or strictly later agent observation may advance the version. Kubernetes managed fields may advance with it. Labels, annotations, unrelated status, spec edits and replacement UIDs still conflict. The API rechecks access, including Blocks, and writes against the latest verified Kubernetes version. Read and review again after a conflict or a change of the signing key. SQLite uses a process key, so a restart can invalidate an open draft. PostgreSQL replicas share a key.

The versioned fleet catalog defines 126 keys. Its 25 historical keys remain subject to credential limits, prerequisite views, Blocks and the additional `templates:admin` check for workload configuration. [Fleet permission catalog](../specs/039-per-server-access/contracts/fleet-permissions.md)

`GET /access/roles` returns the canonical actions and the panel's individually published GameTemplate permissions. `defaultRoles` holds the shipped name and grants of the four permanent roles (`serveraccess.BaseRoleSeeds`), which the role editor loads for a reset and saves through the ordinary preview and PUT. A live role may include several published permissions for the same action. Its stored selections identify the trusted template, permission ID and reviewed definition. The role editor can remove an obsolete selection after withdrawal. A fresh assignment of that definition requires a current publication.

Scope-role and binding confirmations use the compact token returned by their respective previews. It expires after 15 minutes and is consumed by a successful write. A new server can inherit under the reviewed future rule. A replacement UID, changed authority or changed effect on a reviewed server requires a fresh preview. For named server requests, the dashboard sends the reviewed UID in `X-Gameplane-Server-UID`. A visible replacement returns HTTP 409. A hidden target returns HTTP 404.

An inventory page reads each signed module's proof ConfigMap once from the selected registration. Each row still checks its own effective template UID, module owner and spec digest. It derives permission definitions from the server's image and data path and checks its departure history independently. A copied template cannot reuse that proof. The next page, request or stream check reads the evidence again.

Impact previews for server roles, GameTemplate permissions, workload scopes and namespace Blocks verify the listed server UIDs against a fresh snapshot. A single server can use a point read. Template reviews include installed templates with no servers. A replacement UID never inherits a row from the first scan. Incomplete pages, changed scopes and missing evidence make coverage partial. Read sharing ends with that scan. A confirmation repeats the checks before writing.

For a cluster-wide review, a confirmed missing workload namespace contributes no servers. The response must identify that namespace by name on the verified cluster. A missing registration, a generic gateway 404 or an unreachable cluster leaves coverage partial. A review of a specific namespace still requires its original UID.

**Network captures**

The API resolves the actual server or node capture backend before authorizing the request. Each backend has independent read, enable, disable, start, stop, download and delete duties. Each mutation requires the matching backend's metadata view. Node diagnostic opt-in and opt-out also require the existing cluster-wide administrative guard. `captures:manage` retains its historical effects. Feature gates, UID checks, retention and synchronous audit apply to every permitted request.

**Admin-only grants (`handlers/privileged_grants.go`):**
- `*`, `users:manage`, `roles:manage`, `config:manage` and `cluster:manage` are privileged permissions. Only the built-in primary panel administrator may create a role holding one, add one to an existing role (permissions a role already holds may stay), or bind or assign a role that holds one. Otherwise the request gets `403 server.forbidden`.
- Deleting, updating, resetting the password of, or changing the bindings of an account that holds a privileged permission is admin-only too. A caller changing their own account is exempt from this target check (the self-lockout guards still apply).
- `/admin/config/auth` and `/admin/auth` (identity providers) require primary panel administrator authority and the protected auth section view.
- A password reset bumps `users.session_epoch` and deletes the account's sessions, SFTP keys and SFTP password in one transaction; a session is valid only while its `session_epoch` equals the account's (migration 019).
- Account deletion closes outstanding access-reset reviews with disposition `account-deleted`. The transaction preserves original evidence, records the decision time and deleting actor, and leaves prior decisions unchanged. A system deletion records no actor. Only pending rows appear in `GET /access/review`.

**Server ownership and membership**

- Generic GameServer POST/PUT reserve annotations under `gameplane.local` and its subdomains for authorized API operations and controllers, except the editable `gameplane.local/description` and unused legacy `gameplane.local/grace-period-seconds` hints: POST strips protected supplied values before stamping the creator; PUT restores their live values, including omitted keys. This protects ownership, wipe/restart/wake requests, acknowledgements and lifecycle guards without restricting ordinary settings or other annotation domains. Dedicated lifecycle/ownership routes retain their existing authorization and confirmation checks.
- Setting, replacing or removing `spec.storage.dataSource` through GameServer POST or PUT requires both `servers:write` and `backups:restore` in the selected cluster and namespace. A change on an existing server also requires `restores.view` and `restores.applyExisting` on the target UID, including when clearing the source. An unchanged selection does not trigger these checks. Selecting a source requires `backups.view`, `backups.download`, `restores.view` and `restores.createNew` on the verified source server UID. The same-namespace VolumeSnapshot must be ready and controlled by a live successful Backup with the exact owner UID and matching snapshot ID. The same source checks apply to clones. Reject orphaned, foreign, replaced, deleting, unfinished or aborted snapshots. A durable abort marker on either the Backup or the VolumeSnapshot overrides late driver readiness even before Backup status catches up. An expired source does not block unrelated edits.
- Read the current panel policy and the live server UID for each operation. Direct membership, scope inheritance, retained fleet rights and ownership can independently supply an allow. Applicable Blocks take precedence.
- The dashboard binds server HTTP requests to the UID returned by discovery with `X-Gameplane-Server-UID`. A visible replacement returns 409 and a hidden target returns 404. Fleet rows report their permitted power verbs. Server detail access returns navigation actions and the capture controls for this workload. File paths, proposed setting values and backup or schedule identities require a matching operation preview.
- Whole-server delete, wipe and transfer require effective `server.view` plus ownership or primary panel administration. The primary administrator can review and remove a Block through `/access/blocks`.
- Membership writes, role edits and Blocks require a fresh impact preview. Confirmation is checked again against the current target, policy and reviewer. A stale preview returns 409. Recheck ownership under the same management lock that covers the ownership patch. Reconfirm the selected clients and live UIDs for single-server and bulk invitations, renewal and activation.
- A UID-pinned server invitation preview reviews a new **Assigned servers only** account without creating it. Confirmation creates the account and server membership together, then returns the enrollment result or sends the setup email. Setup uses a one-hour single-use HTTPS link and requires TLS for mail. Inviting an existing account requires exact panel lookup authority. Directory suggestions additionally require panel directory access. [Invitation configuration and recovery](../docs/standalone-panel.md#account-and-server-invitations).
- `POST /servers/{name}/access/roles` requires `members.view` and `members.invite`. `DELETE /servers/{name}/access/roles/{role}` requires `members.view` and `members.remove`. Send `X-Gameplane-Server-UID` on both. The API checks every grant against the caller’s delegation ceiling. Only the owner of the live server UID or a primary panel administrator may pass on `members.*` duties. A server-only role belongs to the registration, namespace and server UIDs. Assignment uses the normal member preview. Deletion requires zero references. Both the audit event and server activity use `create-server-role` or `delete-server-role`.
- Member options identify inherited assignments by their panel, cluster or namespace source. When the panel cannot evaluate a permission from the server alone, an availability hint explains the missing capability or the request details needed to evaluate it.
- The API and operator pin typed recovery requests to their authorized backup, source and destination identities. Archive staging and existing-target confirmation are separate operations.
- Fetch GameServer from `?cluster=` (cluster-gated in middleware)

### Security overrides and security settings

- `GET /security-settings?cluster=<id>` requires `security:rootOverrides:read` on that registration. `PUT` also requires `security:rootOverrides:enable` for true or `security:rootOverrides:disable` for false. On the local installation, `config:read` and `config:manage` retain their respective duties.
- The API reads and updates `allowRootOverrides` on Helm's existing `gameplane-security-settings` ConfigMap. The local installation uses its configured control-plane namespace. A remote registration uses `spec.controlPlaneNamespace`, defaulting to `gameplane`. The API never creates this ConfigMap.
- The view includes `cluster`, `present`, `allowRootOverrides`, `canEnable` and `canDisable`. A missing ConfigMap reads as absent and off. When present, `policyVersion` identifies the registration, namespace and exact ConfigMap revision. Before disabling, use `?preview=disable` and review `restartImpact`. It counts only visible servers with a visible saved root override. After checking the ConfigMap revision and all selected namespaces, the API rechecks the counted servers and policy access in one database snapshot. `partial` marks incomplete enumeration. Running servers continue until restart.
- Send the opaque version in `X-Gameplane-Policy-Version` on a follow-up GET or PUT. This optional precondition returns 400 for an empty, repeated or malformed value. A stale version or a switch changed during preview returns 412. Refresh the view and review the effect again. The dashboard requires the version and a current preview for disabling.
- PUT takes one JSON object of at most 1 MiB containing only `allowRootOverrides` as a boolean. Empty or unreadable bodies return 400 and invalid objects return 422. Without a conflicting precondition, a missing ConfigMap returns 409 `server.cluster.security_settings_missing`. An unchanged value returns 200 without writing. Neither case records a flip.
- Before a change, synchronously audit `security/<cluster id>` with `allowRootOverrides:false->true` or its reverse. Recheck both authority and target before updating the versioned ConfigMap. A failure after that intent gets a `security_save_failed` row, including a 412 for a conditional update conflict. Other Kubernetes write failures return 502. A successful PUT returns the new view.
- `servers:security` applies field by field to `spec.security` at creation, update and clone. Refuse new or changed root values with 403 `server.security.root_disabled` unless the selected registration's switch reads exactly `"true"`. Unreadable settings count as off. Recheck the applicable selectors and switch after the audit write. `TestSecurityOverrideRechecksAfterIntentAudit` covers revocation and concurrent updates.
- **Helm grant:** the API identity gets `get`, `update` and `patch` on that one ConfigMap by `resourceNames`. There is no `create` verb, because Kubernetes does not apply `resourceNames` to `create`. Remote chart grants use the same verbs in the registered namespace.

## Key invariants

1. **Operator-authoritative:** every mutating request goes through K8s API (Create/Patch/Delete on CRDs); API waits for operator to reconcile status
2. **Every mutating request audited:** audit middleware logs actor, method, path, target, status, IP to database + external sinks
3. **Three-role baseline RBAC:** admin/operator/viewer roles reproduce historical permission matrix exactly
4. **Scope resolution.** Panel identity, cluster registration, namespace UID and server UID determine which policy sources apply.
5. **Append-only migrations:** database schema mutations are irreversible (migrations 001-042); no down-migrations
6. **Login rate limiting:** `/auth/login` is per-IP (burst 10, 5/min, `LoginLimiter`) plus a per-username throttle layered on top (burst 6, 3/min, `LoginUserLimiter` in `auth/ratelimit.go`, applied from `auth/local.go`), which a browser carrying a valid `gameplane_login_device` cookie for that username (set on a successful login, HMAC using a process-local SQLite key or a shared PostgreSQL key with a signed expiry) skips; the OIDC callback routes (`/auth/oidc/{provider}/callback`, legacy `/auth/oidc/callback`) are per-IP only (burst 10, 10/min via `OIDCCallbackLimiter`), no per-user dimension. Keys passed to `TokenBucket.check` (the request-budget path used by login, SFTP login and the other `requestBudget` callers) are hashed to a SHA-256 hex digest on both drivers, so the per-username bucket stays a fixed size whatever the username length. Each in-memory budget holds at most 100,000 buckets (`defaultMaxBuckets`); a new key at the cap evicts the least recently used bucket, which starts full if its key returns. `/metrics` exposes `gameplane_api_ratelimit_buckets{budget}` (buckets held) and `gameplane_api_ratelimit_bucket_evictions_total{budget}`. The per-IP limiter buckets (login, OIDC callback, share, MCP/SFTP token-fail, SFTP login) key on the IPv6 /64 prefix via `auth.LimiterSourceKey`; IPv4 (and IPv4-mapped) addresses stay per address, and audit records keep the full address.
7. **Audit hash-chain:** each audit_events row includes hash of previous row (prev_hash) + its own content hash (hash); detects DB-level UPDATE/DELETE tampering
8. **Audit pagination is bounded:** The `Auditor.Page(req, limit, before)` method clamps the untrusted `limit` parameter to a maximum of 500 entries (`MaxAuditPageSize`). Clamping occurs at both the API handler layer (api/internal/handlers/audit.go) and the store layer (api/internal/audit/audit.go) so untrusted input is bounded at the earliest opportunity and again at use time. The allocated slice is always created with capacity within the bound (`make([]Event, 0, limit)` after clamping), guaranteeing that no untrusted client input can cause unbounded memory allocation regardless of how the limit value flows through the system.
9. **Session CSRF protection:** CSRF token paired with session token; validated on state-changing requests. The CSRF cookie is deliberately **not** `HttpOnly` — the SPA reads it via JS and echoes it back as the `X-Gameplane-CSRF` header (double-submit pattern); making it `HttpOnly` would break the protection it's providing. The session cookie itself stays `HttpOnly`. Cookie *clearing* (logout) always sends `HttpOnly` regardless of the original cookie, since a delete carries no value for a script to read and the browser matches the clear on Name/Domain/Path alone. This is why the `.golangci.yml` gosec G124 exclusion is scoped narrowly to `api/internal/auth/sessions.go`.
10. **Cluster-watch logging is privacy-preserving:** The `kube.Watch` goroutine logs cluster synchronization events using only the cluster name and error details, never secret material. While cluster credentials are held in memory and used to construct clients, logging never includes kubeconfig bytes, API tokens, or other sensitive data. The taint-source variable naming (`kubeconfigField` for field names like "kubeconfig") is distinct from the actual credential bytes flowing through the client, preserving clarity for future readers and static analysis.
11. **Secure error handling:** internal errors (DB failures, K8s API errors) logged in full; safe generic messages sent to clients
12. **Cluster dispatch validation** checks `?cluster=` against the registry. A primary administrator selecting an unknown cluster receives 400. A selected list must conceal unknown registrations from a caller without discovery access.
13. **WebSocket/HTTP proxy path validation:** `api/internal/ws/dialer.go` takes the namespace and pod name from the request path before building the agent's upstream URL. Both are validated as DNS-1123 labels (`isDNS1123Label`) and rejected with a 400 before any URL is constructed — gosec's taint analysis doesn't model a custom validator as a sanitizer, hence the scoped G704 exclusion on that file.
14. Capture history filters by backend and owner UID before returning rows and counts. Each item reports its permitted actions.
15. **Helm-seeded OIDC role mappings:** The "helm" provider is synthesized from CLI flags and the optional helmOverride overlay. No database migration carries the Helm seed; it lives only in flags. The helmOverride.roleMappings lives on the existing "auth" config row, per-role independently optional (key presence = overridden, absence = use Helm seed). Re-evaluated at login time so changes take effect without restart. Manual changes protect the last enabled primary panel administrator. A verified OIDC mapping change is authoritative even for the final primary administrator. An operator can restore control with the bootstrap-admin command.
16. **Home-cluster-only routes:** Handlers that hold only the home-cluster client (for example node join and kubeconfig issuance, system logs, notification and registry secrets) answer 501 or require a cluster-wide grant for a `?cluster=` naming another cluster, so a permission granted on one cluster is never applied to another. Agent and capture routes for a remote cluster use its registered gateway and never fall back to a local one (see "Agent transport boundary"). Tests: `TestHomeClientMounts_ServeHomeClusterOnly`, `TestHomeClientMounts_MatchMain`.
17. **GameServer config passwords never leave the API in clear:** password-type `spec.config` values are replaced by a fixed marker in every response that carries a GameServer, through the single helper in `api/internal/handlers/config_redact.go`; a PUT that echoes the marker keeps the stored value. See Security considerations → GameServer config password redaction.

## Dependencies

**Internal (same workspace via go.work):**
- `github.com/GameplanePanel/gameplane/netguard` — dial-time address guard for outbound HTTP: mod-registry browse/search and the Steam name resolver use `IsPublic`; notification sinks use `IsAllowed`
- `github.com/GameplanePanel/gameplane/gameaction` — console-injection guard + command-template renderer
- `github.com/GameplanePanel/gameplane/gameversion` — custom game version resolver (spec 050)
- `github.com/GameplanePanel/gameplane/gp-module` — module builder behind `/modules/builder/*`
- `github.com/GameplanePanel/gameplane/themepkg` and `bundlefetch` — theme package validation and source fetching (spec 043)
- `github.com/GameplanePanel/gameplane/i18n` — language packs and ICU formatting
- `github.com/GameplanePanel/gameplane/telemetryschema` — usage report contract

**External (go.mod):**
- `github.com/go-chi/chi/v5` v5.5.0 — HTTP router, middleware
- `github.com/coder/websocket` v1.8.17 — WebSocket upgrade + streaming
- `github.com/coreos/go-oidc/v3` v3.22.0 — OIDC provider discovery + token validation
- `github.com/go-jose/go-jose/v4` v4.1.9 — OIDC JWT parsing (transitive via go-oidc)
- `github.com/jackc/pgx/v5` v5.14.1 — PostgreSQL driver (build tag: postgres, experimental)
- `github.com/minio/minio-go/v7` v7.4.1 — S3-compatible client (audit sink)
- `github.com/prometheus/client_golang` v1.25.0 — Prometheus metrics
- `modernc.org/sqlite` v1.64.0 — SQLite driver (production, tested)
- `golang.org/x/crypto` v0.62.0 — argon2id password hashing
- `golang.org/x/oauth2` v0.38.0 — OAuth2 token exchange (OIDC flow)
- `k8s.io/api` v0.37.4, `k8s.io/apimachinery` v0.37.4, `k8s.io/client-go` v0.37.4 — Kubernetes API
- `sigs.k8s.io/controller-runtime` v0.25.3 — K8s client (dynamic unstructured access)

Verify from `/api/go.mod`.

## Data & persistence

### Database driver selection

- **Production (default):** `modernc.org/sqlite` — file-based, WAL mode, tested
- The release image includes PostgreSQL through the `postgres` Go build tag. The PostgreSQL integration job uses a real database for migration, authorization, rate-limit, audit and notification concurrency. The kind job exercises the same image during populated singleton upgrade, fenced WAL replay and multi-replica failover.
- SQLite, standalone and default native PostgreSQL installations run one API with `Recreate`. Native installations can enable `api.postgresHA.enabled` with a Secret-backed DSN and two or more replicas. The installed singleton must first pass the HA protocol readiness check. PostgreSQL serializes migrations, authorization changes and audit-chain updates inside their write transactions. An elected replica runs periodic jobs. Follow the staged rollout and recovery procedure. [Installation](../docs/install.md#api-rollout-and-postgresql-availability) · [PostgreSQL recovery](../docs/panel-recovery.md#postgresql-physical-recovery)
- Protected-route session lookup distinguishes missing, expired and corrupt sessions (generic 401) from database/session-permission lookup failures (generic 503). Both deny access. Operational failures do not delete sessions or clear cookies; access recovers with the same cookie when the store recovers. Missing-cookie responses remain 401 without consulting storage, and login privacy is unchanged.
- Driver selected at startup via `--db-driver` (sqlite|postgres) + `--db-dsn`
- With the chart's bundled database (`api.db.driver=postgres`, no `api.db.existingSecret` and no PostgreSQL `api.db.dsn`; spec 055) the API gets its connection string from the key `uri` of the Secret `gameplane-db-app` that CloudNativePG creates, and the chart adds `PGSSLMODE=verify-full` and `PGSSLROOTCERT=/etc/gameplane/db-ca/ca.crt`, a mount of `ca.crt` from the Secret `gameplane-db-ca`. The connection string names no TLS mode, so these two variables decide it. The API code has no knowledge of CloudNativePG.
- `serve` waits up to 30 s for PostgreSQL to accept connections before it exits (`db.OpenWithStartupWait`, one attempt per second), so an API that starts before its database does not crash. A refused login (SQLSTATE class 28), a server certificate that fails verification and a connection string that cannot be parsed end the wait at once, also when only one of several hosts answers so. No attempt outlives the 30 s, so a server that accepts the connection and then stays silent does not hold the start. `bootstrap-admin` and `rotate-panel-key` make one attempt.
- Every new PostgreSQL connection parses the connection string again, which reads the CA file named by `sslrootcert` or `PGSSLROOTCERT` again. A CA file replaced while the API runs is used by the next new connection, without a restart (`TestConnectReadsRenewedCA`).
- `--help` never prints a value taken from the environment for `--db-dsn`, `--oidc-client-secret`, `--curseforge-api-key` or `--audit-webhook-url` (`secretStringVar` in `cmd/main.go`); `rotate-panel-key` takes its DSN from the environment only.
- SQLite DSNs automatically receive a `busy_timeout(5000)` pragma if one is not already specified, allowing multiple processes (e.g., the API and bootstrap-admin) sharing the same file to wait for locks instead of failing immediately
- Migrations run automatically on startup (`store.Migrate(ctx)`): the driver's legacy set (`migrations/sqlite/` or `migrations/postgres/`, 001-012, same filenames and resulting schema) then the shared set (`migrations/common/`, 013+, one portable file per migration), in version order; a version present in both sets is a startup error. Versions are recorded in `schema_migrations` by bare filename, so SQLite installs see the same versions as before the split. After applying, a `schema_migrations` row this binary does not ship fails startup with `db.ErrNewerSchema` (rolled back) unless `--allow-newer-schema` / `GAMEPLANE_ALLOW_NEWER_SCHEMA=true` is set on `serve`; see `internal/db/migrations/README.md`
- Runtime SQL is written once with `?` placeholders; the Postgres connector rewrites them to `$n` (`db.Rebind`). Timestamps that used SQLite's `datetime('now')` are generated in Go (`db.NowTimestamp()`, same `YYYY-MM-DD HH:MM:SS` UTC text) and bound as parameters; inserted ids come from `RETURNING id` (pgx has no `LastInsertId`)
- Postgres legacy migrations declare the text columns the API sorts or range-compares (`roles.name`, role-binding scope columns, `audit_events.ts`, `sessions.expires_at`, `share_links.created_at`/`expires_at`) `COLLATE "C"` so ordering matches SQLite's byte-wise collation

### Schema (migrations 001-014 and 022 detailed here; the rest of 015-042 in `migrations/common/`; 028 is described under "Theme marketplace")

**001_init.sql:**
- `users` — username (unique), email, display_name, pw_hash (argon2id), role (legacy, now via role_bindings), created_at, updated_at
- `sessions` — token (PK; since 014 holds the hex SHA-256 digest of the session cookie value, never the value), user_id (FK), csrf_token, expires_at
- `oidc_links` — (issuer, subject) -> user_id (many-to-one); email claim
- `audit_events` — ts, actor, method, path, target, status, ip
- `api_tokens` — token (PK), user_id, name, last_used

**002_config.sql:**
- `config` — key (PK), value, updated_at

**003_roles.sql:** (custom roles + granular permissions)
- `roles` — name (PK), description, builtin flag
- `role_permissions` — (role_name, permission) junction
- `user_role_bindings` — (user_id, role_name, namespace) junction; seeded with pre-existing user roles on '*' namespace

**004_cluster_rbac.sql:** (multi-cluster support)
- Alters `user_role_bindings` primary key to (user_id, role_name, cluster, namespace); backfill to 'local' cluster

**005_audit_chain.sql:** (hash-chain integrity)
- Adds `prev_hash` and `hash` columns to `audit_events` for tamper detection

**006_share_links.sql:** (unauthenticated server access tokens)
- The owner's list includes active, expired and revoked links belonging to the current GameServer. It omits links minted for an earlier server with the same name, using the same UID and legacy creation-time checks as public resolution.
- The server owner can send `PATCH /servers/{name}/shares/{id}` with a boolean `canStart` field to change an active link's wake permission. The response is 204. The update matches the cluster, namespace, server incarnation and link ID. Expired, revoked and unmatched links return 404. Everyone using the existing URL sees the new permission on their next request.
- Creates `share_links` table: signed, revocable tokens for unauthenticated access to a single GameServer's status and connection address, optionally with start capability
- Token never stored; only SHA-256 hash persisted and indexed for O(1) lookup
- Revocation (`DELETE /servers/{name}/shares/{id}`, `db.Store.RevokeShareLink`) matches the link's cluster, namespace, server name and id; no match returns `db.ErrShareLinkNotFound`, which the handler answers with 404
- `created_by` has no foreign key on Postgres (the SQLite file's `ON DELETE CASCADE` never fires there), so a deleted user's links stay behind, revoked, on both drivers
- **revokedAt** field: The response to `POST /servers/{name}:shares` (create) and `GET /servers/{name}:shares` (list) includes a nullable `revokedAt` field: an RFC3339 string when the link was revoked, or JSON `null` while the link remains active.

**007_audit_reason.sql:** (capture operation auditing)
- Adds nullable `reason TEXT` column to `audit_events`
- Used by synchronous audit writes (`Auditor.WriteSync`) to record machine-readable failure reasons for operations like network captures
- Existing rows retain NULL `reason`; the audit hash-chain boundary preserves backward compatibility (see below)

**008_captures_rbac.sql:** (capture permissions)
- Does not insert `captures:manage` into `role_permissions`; the file only documents the decision (the `captures:manage` catalog entry lives in `api/internal/rbac/catalog.go`). Admin holds the permission through the `*` wildcard seeded in `003_roles.sql`; an explicit grant would break the `['*']` admin-set test
- The catalog marks `captures:manage` namespaced, so a custom role can grant it

**009_share_links_cluster.sql:** (multi-cluster share links)
- Adds `cluster TEXT NOT NULL DEFAULT 'local'` to `share_links`; binds a link to the cluster it was created on

**010_share_links_expiry_nullable.sql:** (configurable share link expiry, feature 017)
- Rebuilds `share_links` (create `_new`, copy, drop, rename — SQLite has no `ALTER COLUMN`) so `expires_at` is nullable; every existing non-null `expires_at` is copied verbatim, never recomputed
- NULL `expires_at` means "never expires"; `LookupShareLink`/`ListShareLinks` treat it as always-valid for expiry purposes (revocation is unaffected and still checked independently)
- Removes the previous fixed 90-day maximum lifetime (`MaxShareLinkExpiryDays`) from both the store (`CreateShareLink`) and the handler; the only remaining store-side check is that a non-nil `expiresAt` must be strictly in the future
- `POST /servers/{name}:shares` request body now carries exactly one of `expiresAt` (RFC3339 instant, client-computed) or `neverExpires: true`; a request with neither or both is rejected 400. The response's `expiresAt` is an RFC3339 string, or JSON `null` for a never-expiring link.
- `expiresIn` (a Go duration string) is **deprecated** but part of [API v1](../docs/api-versioning.md), so it keeps working until v1 of this route ends: it is honored only when neither `expiresAt` nor `neverExpires` is present, and its 7-day default for an omitted/empty value applies only on this legacy path

**011_user_theme_preferences.sql:** (per-user theme customization, feature 016)
- Creates `user_preferences` (1:1 with `users`): base mode (`theme_type`), preset (`preset_id`), appearance mode, nullable custom colors (`custom_accent`/`custom_surface`), custom CSS overlay flag + sanitized text, `updated_at`; index `idx_user_preferences_user`
- Backfills every pre-existing user with the legacy preset (`preset_id = 'legacy'`, dark-preserving upgrade per FR-003); accounts created later default to pink via column defaults + `db.DefaultUserPreferences()`
- Retention rule (FR-012): the custom columns are nulled only by the reset endpoint, never by ordinary updates (see "User theme preferences" under External interface / contracts)

**012_account_removal_cleanup.sql:** (account removal cleanup)
- One-off pass that deletes `oidc_links`, `user_preferences`, `sessions`, `api_tokens` and `user_role_bindings` rows whose user no longer exists, and revokes (sets `revoked_at`, RFC3339 UTC) active `share_links` whose creator no longer exists. Clears rows left by user deletes made before `db.Store.DeleteUser` removed them explicitly; forward-only, so a rollback needs the pre-upgrade DB snapshot

**013_share_links_server_uid.sql:** (share link UID binding; first shared migration in `migrations/common/`)
- Adds `server_uid TEXT NOT NULL DEFAULT ''` to `share_links`; portable, runs unchanged on SQLite and PostgreSQL. Existing rows get `''` (legacy links, validated by creationTimestamp only); no backfill
- New links store the GameServer `metadata.uid`; public share handlers require the live UID to equal it when non-empty (see "Share links belong to the current owner and the original GameServer")

**014_sessions_digest_reset.sql:** (session digest storage)
- `DELETE FROM sessions` once. Sessions switched to storing a SHA-256 digest of the cookie value (`auth.sessionDigest`); pre-existing rows hold raw values and are deliberately invalidated, so every user signs in again once after upgrade. Numbered 014 because 013 is used by another shared migration. The runner applies pending files in version (filename) order and skips recorded ones, so 013 and 014 pending together run 013 first; a 013 added after 014 was recorded on an earlier startup still runs on the next startup, after it. Forward-only: a rollback to a pre-digest binary also invalidates digest-era sessions.

**022_user_role_source.sql:** (spec 034, SSO role rules; numbered 022 because 020 and 021 are used by the API runtime and notification claim migrations)
- `ALTER TABLE users ADD COLUMN role_source TEXT NOT NULL DEFAULT 'manual'`, then `UPDATE users SET role_source = 'sso' WHERE id IN (SELECT user_id FROM oidc_links)`. Portable SQL. No role changes during the upgrade; SSO-linked users start as `sso`, all others as `manual`. Values and their meaning are in "SSO role rules and role source" under the OIDC section.

**029-042 (spec 039, per-server access):** server roles and memberships, workload role scopes, the access reset review, GameTemplate permission reviews and observations, audit scope targets (server activity), the ownership transfer journal, preview receipts, SFTP registration binding, user profile claims and account invitations. See [`internal/db/migrations/README.md`](internal/db/migrations/README.md) for pending invitations.

Foreign keys are enforced only on Postgres (modernc-sqlite runs with FK OFF); the API layer is authoritative and deletes dependent rows itself, so the Postgres cascades never change the outcome. The one exception is `share_links.created_by`: the Postgres schema declares it as a plain column with no foreign key, so deleting a user keeps that user's share links (revoked) in the audit trail on both drivers, instead of cascading them away.

## Security considerations

### Authentication
- **Local:** argon2id (Argon2id13, m=64MiB, t=3, p=2) with per-user random salt; ~200ms per check; operations are bounded by a 1-slot weighted semaphore (`argonConcurrency`) that honours request context, so client disconnects abort pending argon2 operations and prevent stalling under concurrent login attempts. At most 64 callers (`maxArgonWaiters`) queue for the slot; beyond that the operation fails fast with `ErrPasswordBusy`, and `/auth/login` and the SFTP login answer 503 `server.generic.503` with `Retry-After: 5` (identical for known and unknown usernames, no failed-login audit row). The lazily computed dummy hash bypasses that cap. Each operation allocates a 64 MiB block that is garbage on return, so at startup `api/cmd/memlimit.go` also sets the Go soft memory limit to 80% of the cgroup memory limit (256Mi chart default -> ~204 MiB) unless `GOMEMLIMIT` is set, making the GC reclaim those blocks before a burst of concurrent failed logins can OOM-kill the container
- **OIDC:** `coreos/go-oidc/v3` discovery + `go-jose/v4` JWT validation; claims mapping (email, groups, roles). Groups map to roles through an ordered rule list (first match wins, any role, built-in or custom); each user carries a role source (`sso`, `sso_pending`, `manual`) so a role set by hand is kept at sign-in. See "SSO role rules and role source" under "OIDC role mapping" above.
- **Sessions:** cryptographically random token + paired CSRF token; only the SHA-256 digest (hex) of the token is persisted (the cookie carries the raw value, so a database copy cannot be replayed as a cookie; lookup, logout and cleanup hash the presented value first); DB-only persistence (no in-memory store), 12-hour TTL from creation, garbage-collected on an interval (`SessionStore.StartGC`)
- **Open streams.** WebSockets, SSE and long-running transfers revalidate their original credential and bound grants on both database backends. Each tick and its deadline get 2.5 seconds. The credential check and the server grant check are each repeated once after 250 ms if they fail inside that deadline, so one failed database or Kubernetes read does not cut a transfer. A closed stream is logged as `stream closed by access recheck` with the duration and whether the check timed out. Revocation, a new Block, loss of a required view, UID replacement or a recheck that fails twice or times out closes the stream within five seconds. The check also covers bounded file and log reads that can wait on an agent or a file pod. Recheck only the relevant grants and session. A change to another cluster or role does not by itself invalidate a named stream. Capture downloads pin the UID and backend and require its current view and download permissions. An upload to a mod directory stops if the effective content policy or destination changes.
- **Request body deadline:** `bodyReadDeadline` (`api/cmd/body_deadline.go`) sets the connection read deadline for every request with a body, because `http.Server.ReadTimeout` would cut large uploads. Ordinary requests have 60 s for the whole body; large transfers (`isLargeTransferPath`) have 60 s between reads, renewed on each read, with no limit on the total time. The deadline is cleared when the body is fully read, so it never cancels a handler that is still working. Keep-alive connections with no request are closed after 2 minutes (`IdleTimeout`). The dashboard's nginx sets the same 60 s `client_header_timeout` and `client_body_timeout` in front of the API.
- **CSRF cookie is JS-readable by design:** unlike the session cookie (`HttpOnly`), the CSRF cookie is set `HttpOnly: false` so the SPA can read its value and echo it back as `X-Gameplane-CSRF` on mutating requests — the standard double-submit pattern (see `docs/security.md`). Logout's cookie-clear always sends `HttpOnly: true` regardless, since a MaxAge<0 delete carries no value and the browser matches it on Name/Domain/Path alone.
- **Bootstrap:** `bootstrap-admin` subcommand hashes password same way as API
- **Client IP:** `auth.ClientIPFromTrustedProxies` (`internal/auth/clientip.go`) records the client IP that the rate limiters and audit key on. A TCP peer outside `--trusted-proxies` is the client and its `X-Forwarded-For` is ignored. Behind a trusted peer the header is read right to left up to the first address outside the list, or to the leftmost address when every hop is trusted; an entry that isn't an IP address ends the walk at the last address reached. An empty list makes the peer the client. Tests: `internal/auth/clientip_test.go`. The per-IP limiter buckets (login, OIDC callback, share, MCP/SFTP token-fail, SFTP login) key on the IPv6 /64 prefix via `auth.LimiterSourceKey`; IPv4 (and IPv4-mapped) addresses stay per address, and audit records keep the full address.
- **Login audit attribution:** a successful local login records the signed-in username as the audit actor (`SetActor` in `internal/auth/local.go`), so the `/auth/login` audit row names who signed in; a failed login stays anonymous. Tests: `TestLogin_Success_AttributesAuditActor`, `TestLogin_WrongPassword_LeavesAuditActorAnonymous` (`internal/auth/local_test.go`).
- **Personal MCP tokens (spec 037):** a `gpmcp_` bearer token authenticates as its owner (`internal/auth/mcptokens.go`, request handling in `mcptokens_http.go`). `MCPTokenGuard` accepts it only for `GET`/`HEAD` without an `Upgrade` header on the anchored patterns in `MCPTokenRoutes` (minus `mcpTokenExcluded`, `/modules/catalog`), and answers 403 for anything else; the normal RBAC middleware then applies the owner's roles, namespace and cluster grants, so a token never reads more than its user. The list covers the CRD, pod, event and log reads, plus the reads behind the mcp-server panel-only tools: `/servers/{name}/{status,capabilities,access,template,mods,mods/updates,players[/banned|operators|whitelist],logs/history,logs/pod/history}`, `/servers/{name}:captures`, `/cluster[/info|/stats]`, `/fleet/{inventory,placements}`, `/backup-destinations[/{name}]`, `/dns/zones[/{name}[/records]]`, `/admin/audit[/verify]`, `/admin/installation`, `/roles[/permissions]`, `/users`, `/users/{id}/bindings`. Deliberately excluded: server files (a GET can start a file pod), `/servers/{name}/modpack` (pack status stays outside the MCP allowlist), `:capture`/`:capture-file`, tunnel credentials, log, backup and audit downloads/exports, MCP token and SFTP credential routes, the registry key share, `/events` and websockets. Tests: `TestMCPTokenGuard_AllowsReadRoutes`, `TestMCPTokenGuard_RefusesOtherRequests`, `TestMCPTokenGuard_AllowsPanelToolRoutes`, `TestMCPTokenGuard_RefusesRoutesNextToPanelToolRoutes`.

### Authorization
- **RBAC middleware:** intercepts all protected routes; namespace + cluster gating
- **Direct server access.** Server-targeted routes use the same SQL policy snapshot and target-specific checks as preview. An unknown or hidden server returns 404.
- **Cluster dispatch validation** checks `?cluster=` against the registry. For collection requests, preserve the visibility rules for `GET /users/me/servers` above. Administrators receive 400 for an unknown cluster.
- **Inventory authorization and discovery:** inventory routes authorize the selected cluster before looking up its registration, so an unauthorized selection returns 403 without probing Kubernetes. GET `/clusters` accepts authenticated callers and filters persisted registrations: cluster-wide inventory readers and namespace server readers discover their own targets; existing user/cluster managers can discover registration metadata for administration. Each entry reports node and health visibility in `canViewInventory` and `canViewHealth`. A direct member can discover a registration and namespace containing a visible server. The collection exposes `canRegister` and each entry lists the `registrationActions` allowed on its live generation. Detailed version/health text is omitted for discovery-only callers, and disconnected registrations remain visible with an unavailable status. No discovery path grants inventory or server permissions.
- **Selected-cluster mod operations.** Registry browsing and mutations resolve the selected server, provider and effective template. Updates pin the server UID and resource version. Pack backup requests also bind the chosen destination identity.
- **Selected-cluster capture files:** GET `/servers/{name}:capture-file` and file cleanup during DELETE `:capture` use the private gateway for remote targets. Both server and capture UIDs are checked at the gateway and sidecar. Remote deletion accepts only a 204 bound cleanup acknowledgement or a 410 confirming both identity and PCAP absence before UID-guarded record deletion; ambiguous errors retain the record for retry. Cleanup may be skipped only for Completed captures with current-generation SidecarStopped=True, reason never_started, and no recorded gameplane.local/capture-pod-uid annotation, after validating server ownership. Pending/Running captures still require stop first; Failed phase or missing completion time is not absence proof. The local path requires the same two UIDs. A missing cleanup acknowledgement triggers the local warning described above. Missing/old gateways fail closed, with no local fallback.
- **Server capabilities:** GET `/servers/{name}/capabilities` requires the normal target-scoped server read permission and returns the exact target plus `capture.enabled`, `capture.files` and `capture.state`. Local enablement uses central configuration; remote enablement comes from the authenticated selected gateway. States are `ready`, `unsupported` or `unavailable`. Capabilities describe transport support and never grant capture permission.
- **Central administration:** cluster node-join/kubeconfig, users, provider credentials, module catalog and installation management remain central administrative operations. `TestHomeClientMounts_ServeHomeClusterOnly` and `TestHomeClientMounts_MatchMain` retain their local-client boundary checks. Remote routing, identity and isolation tests cover the registry-backed mounts separately.
- **File selection archives:** GET `/servers/{name}/files/archive` returns an attachment; POST creates a ZIP on the server. Both proxy repeated `path` parameters, preserve agent errors and honor the selected cluster and namespace. File manager requests can carry `X-Gameplane-Server-UID`; direct browser downloads can supply `expectedUID` in the query. The API rejects a mismatch with 409 before contacting the agent.
- **Gateway-enabled agent routes:** the production mount enables selected-cluster RCON, game-file logs/downloads, files, players, status and agent-based mods through the optional gateway. RCON module actions use that gateway; stdin actions, Pod logs and PTY attach use the selected Kubernetes client. GET `/servers/{name}/mods/updates` uses `MountModUpdatesWithRegistry` so its template and agent reads target the same selected cluster. Consumers mounted without the remote resolver retain the legacy 501 guard; missing or invalid gateway configuration fails closed rather than using a local agent. Tests: `TestModUpdatesRoutesAgentAndTemplateToRemoteCluster`, `TestModUpdatesRemoteCannotUseLocalOnlyAgent` and `ws/gateway_client_test.go` cover remote routing and fail-closed behavior.

### Modpacks (spec 035)

A status GET is read-only. The leader sweeps legacy environments at startup and checks the server UID again before adopting a pack. A server that the sweep cannot reach keeps its legacy environment until a later sweep. Provider lookups require the active content policy on the selected placement. The API verifies even an unchanged version against the registry and pins an unambiguous release for a legacy `ref` request. An install or replacement needs the pack action, the underlying views and restart permission. A requested backup also needs an authorized destination and its current UID. The API rechecks these decisions before updating the server, including after a registry lookup and on each conflict retry.

### Custom game version (spec 050)
- GameServer create, update and clone (`validateAndProtectGameServer` → `validateCustomVersion` in `handlers/custom_version.go`) check `spec.customVersion {version, loader}` against the server's effective template's `spec.customVersion` rule through the shared `gameversion` module: both `spec.version` and `spec.customVersion` → 400 `server.custom_version.both_set`; no rule (or a broken one) → `server.custom_version.not_supported`; pattern → `server.custom_version.invalid`; loader → `server.custom_version.unknown_loader`; no covering image range → `server.custom_version.no_image`; a template read failure → 503. An unchanged selection on the same template can survive an unrelated save. A switch through full Settings, typed Settings or a modpack requires `settings.version.view` and `settings.version.edit` for `version` with all applicable content checks. A Block on either action prevents the switch. The typed setting uses a catalog ID, `<version>+<loader>` for a custom choice or an empty value for the default. The API validates this value and clears the other CRD field in the same write. Image overrides still require administrative authority.
- A provisioner sees the permitted template’s catalog and safe custom choices at its placement. A catalog ID must identify a single entry when the template declares a catalog. The typed settings read carries `controls.version.versionChoices`. Its `versions` include the game version and the default flag. A `customVersion` projection has `selectionOnly: true`, validation pattern, loader labels and image ranges with `runtimeTag`. It omits launch variables, registry paths and digests. A caller with content access and a hidden version can use the `activeLoader` hint to locate the current mod volume. The API withholds the selected version and rejects explicit guesses, including through pack installs. A full Settings client can change an image override only when `canOverrideImage` is true.
- Without a catalog provider or its credential, a valid pack request returns 501 before any write. A missing required version returns 400. A target image that requires an unshared key returns 409 before the version lookup. The panel rechecks permissions and template identity after provider requests.

### Server log history

`GET /servers/{name}/logs/history` reads the configured game file using the existing local or remote agent transport. `GET /servers/{name}/logs/pod/history` uses the selected Kubernetes client. Both require `logs.history` and return `text` plus an optional opaque `before` cursor. Pass the cursor to read an earlier page. Pod pages identify the source container. Callers with full baseline read access can continue into completed init containers in reverse startup order. Other callers can read only the game container. The API checks the pod and container identity around each read and returns 409 when the recorded boundary is stale or ambiguous. Pod reads are capped at 1 MiB plus one sentinel byte per attempt, with an initial tail, up to four shorter tails for dense output and one timestamp fallback. Each output page contains at most 100 lines and 64 KiB of text. `limited` identifies clipped records or an exhausted lookback window.

### GameServer config password redaction
- Every covered response omits `metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"]`: this historical manifest can contain passwords absent from the current config or template. Omission applies even when current config is absent, empty, or malformed; stored Kubernetes metadata and other annotations remain unchanged.
`GameServer.spec.config` can contain values of `password` fields declared by the template. API responses redact these fields. The implementation and tests are in `api/internal/handlers/config_redact.go` and `config_redact_test.go`.
- **Effective template.** `GET /servers/{name}/template` resolves the server’s admitted snapshot or the installed template before its first pin. Access is checked against the selected server and its permitted projections.
- **Marker:** `__gameplane_redacted__`. On reads, each non-empty password-type value is replaced by the marker (an empty value stays empty so clients can show "not set"). The password-field set comes from the server's effective `GameTemplate.spec.configSchema`. When `gameplane.local/effective-template-revision` is set, the API reads the server's immutable snapshot from the selected cluster and namespace, verifies its controller owner, identity, digest and template name, and rejects deleting snapshots. The exact stored JSON must match the pinned SHA-256 digest. An OnRequest server keeps its admitted password rules even when the catalog removes or retypes those fields. Servers without a pin use the current catalog. Rules are memoised only within one request or SSE event, keyed by template, namespace, server name, UID and revision.
- **Covered paths (one helper):** GET/POST/PUT `/servers` and `/servers/{name}` (including the create and update replies), `POST /servers/{name}:clone` reply (the clone itself stores the source's values verbatim), `GET /users/me/servers`, `GET /fleet/servers`, and the `/events` SSE stream (each watch event is redacted on a copy). Share links expose the instance name, server name, optional description, power and wake status, address and player count. Share, capture, mod, tunnel-credential, notification and WebSocket paths never carry `spec.config`. The audit log and its sinks record actor/method/path/target/status/ip/reason only and never request bodies.
- **Fail closed:** when the template cannot be read (no `templateRef`, not found, API error, malformed `configSchema`), or a pinned snapshot is missing, unreadable or invalid, every non-empty config value is redacted. A failed pin lookup never falls back to the latest catalog. The API needs `get` on ConfigMaps in each allowed game namespace; the chart grants it through the games Role, and remote kubeconfigs need the same permission. Failed lookups are not cached. PUT secret preservation uses this same effective schema.
- **Update rule (PUT `/servers/{name}`)**, applied before the write (markers: every key; the other rules: per password-type key, every key when failing closed): a value equal to the marker keeps the stored value for ANY key, whether or not the current template marks it a password and whatever the stored value's type (the marker is API-emitted, and a fail-closed read marks every key); if the key is absent from the stored object the marker is dropped, never stored; a different non-empty value replaces it; an explicit empty string clears it only when the field is optional, for a `required` field (or when failing closed, where optionality is unknown) the stored value is kept; a key omitted from the body is removed as in any PUT, except a `required` password field, which is restored. This is what makes the dashboard's whole-`spec` PUT (`mergeDraftOntoLatest`) safe. On POST, marker values are dropped.
- **Not covered:** Kubernetes API readers (kubectl, GitOps, the optional read-only `mcp-server`) see the stored object; protect it with cluster RBAC.
- **Creation before the first pin:** generic server POST atomically records every non-empty creation-time password key in the reserved `gameplane.local/protected-config-keys` annotation before writing the GameServer. A missing, unreadable or malformed creation schema protects every non-empty config key instead, preserving existing create/error behavior. Later catalog changes, including a change during Create itself, cannot expose those values in the POST response or subsequent reads before the operator's first pin. An unpinned PUT also protects newly populated passwords, using the live server's cached classification from secret preservation rather than a second lookup under caller-supplied metadata. It retains existing protected keys, including empty ones, and never repairs malformed protection metadata. Before the first pin, an explicit different non-empty replacement under a readable ordinary schema retires protection for that key atomically with the new value. Redaction markers, unchanged values, unreadable schemas, unknown fields and password fields retain protection; a later successful schema read alone never declassifies stored values. This recovers required ordinary fields without exposing a value that may have been a password. Empty values and verified ordinary fields acquire no new protection. The same operator transition guard and empty-value retirement used for clones apply; conservative classification from a failed schema lookup is not removed merely because a later lookup succeeds.
- **Clones:** cloning drops the source's server-specific pin. Before creating the clone, the API checks that its current catalog schema still marks every copied, non-empty source password as a password. If those fields were removed/retyped, or their protection cannot be verified, cloning returns `409` without creating anything. Safe clones copy config verbatim and atomically record the inherited password key names in `gameplane.local/protected-config-keys`. This reserved annotation joins the effective schema for redaction and PUT preservation, including before the clone's first pin and after catalog changes. Cache identity includes this metadata. Clones of clones carry the classification forward. Generic POST/PUT cannot forge or remove it, and owner/lifecycle patches preserve it. Malformed metadata fails closed. The operator rejects unsafe admission/pin changes before value validation and retires protection only for empty/absent stored values during a successful pin update. Clear or remove a protected value before adopting a template that retypes it, then set the new ordinary value after admission.

### Audit
- **Scope:** every routed mutating request (POST/PUT/PATCH/DELETE); reads and requests no route matched (404/405 from the router's NotFound/MethodNotAllowed handlers, including unknown paths under mounted subrouters) are excluded, while an unauthenticated request under an authenticated group is answered 401 by `Authenticate` before routing and is still recorded as an anonymous attempt; the stored path and target are truncated to 512 bytes on a UTF-8 boundary
- **Sinks:** database (table audit_events) + webhook (POST JSON) + S3 (object storage) + syslog bridge (HTTP->syslog relay) + stdout (structured logs)
- **Audit verification.** Each event records `prev_hash` and `hash` at insert. Verify the retained chain from the last pruning checkpoint, allowing an unhashed legacy prefix only at the beginning. The head must match the newest event or, after a full prune, the exact pruning checkpoint. Activation and recovery verify the retained chain in their policy transaction. Recovery also fingerprints each retained `audit_scope_targets` row with its event ID and hash because this index determines which people can see the event.
- **Retention.** A positive `--audit-retention-days` enables daily pruning. SQLite and PostgreSQL scan in event ID order, comparing instants at full precision. Remove only the verified prefix strictly before the cutoff. An unreadable timestamp or a newer event stops the scan, preserving every later ID and the original timestamps. Update `audit.checkpoint` and remove the events and their `audit_scope_targets` rows in one transaction. Failed integrity checks roll it back. With a durable webhook or S3 sink, `--audit-retention-keep-undelivered` (`GAMEPLANE_AUDIT_RETENTION_KEEP_UNDELIVERED`, chart `api.audit.retentionKeepUndelivered`, default false) also retains IDs above the delivery position of any durable sink (`audit.webhook.cursor` and `audit.s3.cursor` `lastID`) and counts them as `result="retained"` instead of `dropped` in `gameplane_audit_webhook_events_total` or `gameplane_audit_s3_events_total`. Without a durable sink this option has no effect.
- **Database stalls.** One insert or prune runs per API process. Up to 16 callers can wait for 250 ms. Excess callers fail immediately. Connection acquisition, SQL and commit share a 2 s budget for an insert or 30 s for a retention sweep. The PostgreSQL pool allows 16 connections per store and bounds connection attempts to 5 s.
- **Request outcomes.** Required capture audit writes honor request cancellation and deadlines and return a generic HTTP 500 on failure. Post-handler middleware keeps the completed mutation's response and still forwards to configured mirrors. It can record a disconnected client up to the original deadline. OIDC role changes and configuration writes retain their committed outcome. A mutating request whose handler panics is still recorded, with status 500. A generic per-request record that gets no turn on the audit writer within 250 ms is kept in memory (up to 1024 records, `api/internal/audit/late_writes.go`) and written as soon as the writer is free; shutdown waits for these writes inside its 10 s window. `WriteSync` records are not deferred and still fail the request. An attempt that reached the database and failed or timed out there leaves a gap and is never replayed. The next successful append continues the persisted chain and a later sweep can retry retention.
- **Observability.** `gameplane_audit_store_operations_total{operation,result}` counts insert and prune outcomes as `committed`, `rejected`, `timeout`, `canceled`, `failed` or `deferred`. A record kept for a late write counts as `deferred`, then as `committed` once written. Failure logs contain the operation and result only. A timeout during commit can leave the caller uncertain whether PostgreSQL committed the transaction.
- **Webhook delivery (durable).** The API runs the webhook sink from `NewDurableWebhookSink`: the audit table is the outbox. The sink keeps a delivery position under config key `audit.webhook.cursor` (`lastID`, `holder`, `leaseUntil`) and sends rows past it in id order, 100 per pass, woken by each committed insert and by a 5 s poll. An event answered with 400 or 413 is skipped only once the receiver accepts a later event, which proves the refusal is about that one event: it is logged at error level, counted as `gameplane_audit_webhook_events_total{result="rejected"}`, and the position moves past it. While the receiver refuses everything, nothing is skipped: events wait in the audit table, each try counts as `failed`, and the API logs an error and retries with backoff. After 10 refused events in a row the API also tries the newest waiting event once, so a long run of unacceptable events cannot block delivery for good. A refused event can therefore be sent once more before it is skipped, and the newest event can arrive twice. Every other failed attempt (connection error or any other non-2xx) is retried with backoff from 1 s to 30 s until it succeeds; later rows wait behind it. The sink does not follow 301, 302 or 303 redirects, which would turn the POST into a GET without the event: they count as failed tries. 307 and 308 are followed. The position is created in the transaction of the first insert after the sink is enabled, so enabling it does not replay stored history; a sink that was disabled and enabled again resumes where it stopped. Delivery is at-least-once: the payload carries the row `id` and chain `hash`, and the same hash is sent as the `Idempotency-Key` header, so a receiver can drop a repeat. With several API replicas one holds a 90 s lease on the position (renewed on every attempt, released on shutdown) and the others stay idle; every position write is a compare-and-swap on the stored value. Rows a retention sweep deletes before delivery are added to `gameplane_audit_webhook_events_total{result="dropped"}`. An event whose database insert failed has no row: the API keeps it in memory and retries it until the receiver accepts it, for as long as the process lives (it is lost on restart), without `id` or `hash`. Only a 400 or 413 answer drops it (`rejected`). Retention counts the webhook's undelivered rows while a receiver is installed, also while its token is missing, and stops once it is uninstalled.
- **S3 delivery (durable).** The API runs the S3 sink from `NewDurableS3Sink`: the audit table is the outbox. The sink keeps a delivery position under config key `audit.s3.cursor` and uploads rows past it in id order as one NDJSON object, when 100 events wait, at 1 MiB, or every 5 s. A failed upload is retried with backoff from 1 s to 30 s until it succeeds; later rows wait behind it, nothing is skipped, and each failed attempt adds the batch size to `gameplane_audit_s3_events_total{result="failed"}`. The position is created in the transaction of the first insert after the sink is enabled, so enabling it for the first time does not upload stored history; a position left by an earlier run is kept, so a sink turned on again also uploads the rows stored while it was off. With several API replicas one holds a 90 s lease on the position and the others do not upload. The object key is `<prefix>/<YYYY>/<MM>/<DD>/<HHMMSS>-<firstID>-<lastID>-<count>.ndjson` (date and time of the first event, UTC; the count tells a batch from a smaller one with the same first and last row). Delivery is at-least-once: the same batch overwrites its object, but after a crash between an upload and the position update the same events can be in two objects, so each line carries the row `id` and chain `hash`. Rows a retention sweep deletes before delivery are added to `result="dropped"`. An event whose database insert failed has no row: it is sent from memory, best effort (3 tries), and counts as `result="dropped"` when S3 refuses it. On shutdown the API makes one last upload attempt (about 2 s); the rest goes out after the next start.
- **Webhook sink context threading:** `WebhookSink.Start` runs the delivery worker until its context is cancelled; on cancellation it calls `drain`, which best-effort-ships whatever's still buffered within a short (2s) deadline so a wedged endpoint can't stall process exit. Both `drain` and the normal per-event `post` path detach from the worker's context via `context.WithoutCancel` before making the HTTP call — the `Start` select loop can still pick a buffered event right after cancellation, and a cancelled context would fail that delivery even though the event could still be shipped. Because `WithoutCancel` strips the deadline along with the cancellation, `post` re-applies the caller's own deadline (if any) onto the detached context, so `drain`'s 2s budget survives the trip through `post` instead of being silently discarded.

### Outbound safety
- **https only for URLs that carry credentials:** OIDC issuers (`auth.NewOIDCWithPolicy`, the dashboard validator, and every request through `oidcHTTPClient = netguard.HTTPSClient`), notification sinks (`sinkSecretData`, `notify.New`'s `netguard.HTTPSClient` and the check in `sendHTTPHeaders`), remote kubeconfig servers (`internal/kubeconfig`) and the S3 audit endpoint (`audit.NewS3Sink` refuses `Insecure`; `--audit-s3-insecure` only disables the sink with an error) refuse plain `http://` via `netguard.RequireHTTPS`, with no opt-in. Stored values are refused when used, never rewritten (docs/security.md, "URLs that carry credentials"). Extra CA roots come from `SSL_CERT_DIR`, set by the chart's `api.trustedCA`.
- **netguard dial guard:** mod-registry browse/search (`api/internal/registry`) shares one client built with `netguard.HTTPClient(…, netguard.IsPublic)`, so every registry fetch, redirects included, connects only to a globally routable address and never through a proxy from the pod environment. Notification sinks use the permissive `netguard.IsAllowed` policy, so self-hosted endpoints on private addresses stay reachable.
- **mTLS to agent:** the API presents its own certificate (`--pki-dir`, spec 057) and checks that the answering certificate names the agent of the server it meant to reach (`pki.ServerCaller`). An agent that lists only the CA from before the install CA gets the old client certificate (`--agent-client-cert`, `--agent-client-key`, `--agent-ca-bundle`; the files may be missing)
- **Agent proxy URL construction:** `api/internal/ws/dialer.go`'s ws and http proxy handlers validate the namespace and pod name taken off the request path, then pass the target to the shared agent transport. In both handlers the namespace and pod name are validated as DNS-1123 labels via `isDNS1123Label` first, and a request with an invalid namespace or pod name is rejected with `400 Bad Request` before any URL is built. Both proxy paths then hand the validated target to the shared agent transport in `api/internal/ws/transport.go`, which assembles the URL with `url.URL` from a fixed scheme and the registered agent path; no string concatenation builds the upstream URL. The load-bearing safety property, validation before URL construction, holds for both paths.

### Backup archives (spec 041)
The API is a gateway for these routes (core rule 10): it creates a `BackupExport` or upload `Restore` and streams bytes to or from the operator-managed worker. Every route is mounted by `MountBackupArchives` (`api/internal/handlers/backup_archives.go`, upload in `backup_archives_upload.go`, confirm in `backup_archives_confirm.go`).
- **Stored restores** require `backups.view` and `backups.download` on the verified source server UID. Restic overwrite also requires `restores.view` and `restores.applyExisting` on the destination. CSI recovery checks `restores.view` and `restores.createNew` on the source plus provisioning at the destination. These checks apply to previews and writes. A client upload has no source Backup.
- **Download** `GET /backups/{name}:download`, requires `backups.view` and `backups.download` on the verified source server UID:
  - 409 `server.backup.download.not_ready` unless the Backup is Succeeded; 400 `server.backup.download.snapshot_strategy` for `volume-snapshot`.
  - 429 `server.backup.download.busy` when the namespace already has `--backups-max-concurrent-exports` active BackupExports (Helm `backups.maxConcurrentExports`, default 3). Each API replica counts and creates one export at a time per cluster and namespace, so parallel requests cannot pass the count together; with several replicas the limit can be exceeded by at most one export per extra replica.
  - Creates a BackupExport, waits up to 120 s for Ready (504 `server.backup.download.start_timeout` on timeout, the export is deleted), then answers 200 with `Content-Type` `application/gzip` or `application/zip`, an attachment filename `<server>-<backup completion time, UTC, yyyyMMdd-HHmmss>.<ext>`, and `X-Gameplane-Estimated-Bytes` when the size is known. No `Content-Length` is sent.
  - The body is streamed from the worker. A worker error after the first byte aborts the connection, so the client never sees a clean end of a truncated archive. Worker errors before the first byte are 502 `server.backup.download.failed`.
  - The BackupExport is deleted when the request ends. Download routes are exempt from the 60 s app timeout (`api/cmd/main.go`, `/backups/*:download`).
  - Remote clusters: the same steps run in the cluster gateway, which the panel forwards to with a `BackupExportTarget` (`api/internal/gatewayprotocol`).
- **Upload** `POST /restores:upload`, requires `restores.view` and `restores.upload` on the live destination UID:
  - 411 `server.restore.upload.length_required` without `Content-Length`; 413 `server.restore.upload.too_large` above `--backups-max-upload-bytes` (Helm `backups.maxUploadSize`, default 20Gi), refused before the body is read. `isUploadPath` exempts this route from the generic body cap.
  - 404 when the server is missing; 409 `server.restore.upload.server_busy` when a backup, restore or wipe owns the server.
  - Creates `Restore{serverRef, upload{fileName, format, declaredBytes, confirmedTemplate}}` and waits up to 120 s for `Receiving`. A Failed Restore with `NoStagingStorageClass` answers 409 `server.restore.upload.no_storage_class`.
  - Streams the body to the receiver Service (`PUT /upload/<restore UID>` inside the cluster, mTLS with the agent CA), stopping at `declaredBytes`; a longer body aborts the stream.
  - Answers 202 `{"restore": "<name>"}` once the receiver holds the whole file. Checks continue in the operator; the client polls `GET /restores/{name}`, whose `status.upload` carries kind, manifest summary, unpacked bytes and warnings.
  - If the client disconnects before the file is received, the API deletes the Restore; cleanup runs detached from the request.
- **Confirm** `POST /restores/{name}:confirm`, requires `restores.view` and `restores.applyExisting` on the destination UID. Supply `{"uid":"<restore UID>","generation":N}`. 409 `server.restore.confirm.not_ready` unless the Restore is `AwaitingConfirmation` and the generation matches; 400 `server.restore.confirm.bad_request` for a body without a positive generation. When `status.upload.topFolder` is set, the body must also carry `"dropTopFolder": true|false` (400 `server.restore.confirm.top_folder_choice_required` without it); the value is ignored for any other archive. On success it sets `spec.upload.confirmed=true` and, when given, `spec.upload.dropTopFolder` in the same patch.
- **Worker connection.** The API waits for a Ready export or a receiving Restore with a published receiver Service. Local and gateway requests use the full `<service>.<namespace>.svc.cluster.local:9443` name. While DNS and endpoints propagate, `api/internal/workerconn` retries a negative or temporary DNS lookup, refused connection or dial timeout at 250 ms intervals for up to 15 s. Each archive dial has a 5 s timeout. The request deadline and certificate expiry still apply. Once an upload byte has been read, the API and gateway cannot retry it. Capture file downloads also use the connection retry helper.
- **Audit:** every download and upload attempt, allowed or refused, writes an intent row before the work and a correction row with the real outcome if the work fails. Audit paths are `/backups/{name}:download` and `/restores:upload`.
- **Messages:** `server.backup.download.{busy,failed,not_ready,snapshot_strategy,start_timeout}`, `server.restore.upload.{bad_request,failed,length_required,no_storage_class,server_busy,too_large}`, `server.restore.confirm.{bad_request,not_ready}` (`api/internal/messages/messages.go`, text in `i18n/locales/en/app.json`).

### Upload limits
- **Module bundle upload** (`POST /modules/sources/{name}/upload`): the compressed body is capped at 900 KiB (413 above it). Extraction caps each member at 900 KiB, the archive at 256 distinct paths, the running total of extracted bytes at 4 MiB (`maxUploadExtractedBytes`, repeated member names included), and the whole decompressed tar stream (including headers and entries extraction skips) at 5 MiB (`maxUploadDecompressedBytes`, covering tar framing). Extraction stops at the first member that crosses a limit, and the request gets 400. The four kept bundle files must together stay under 900 KiB.

### Language and localizable errors (spec 019)

**Storage (migration `018_user_language.sql`):** `user_preferences.language` is a nullable BCP 47 tag. `NULL` means the user has no saved choice and follows the instance default. Preference writes never touch the column: `UpsertPreferences` and `ResetPreferences` leave it alone, and `db.Store.SetLanguage` owns it. `SetLanguage` inserts a default row when the user has none.

**Endpoints:**
- **PUT `/users/me/language`** — body `{"language": "<tag>" | null}`. A tag must be one `catalog.IsListed` reports for this release (`i18n/catalog`). `null` clears the choice. Success is `204 No Content`. A missing `language` key is `400 language is required`. An unlisted tag is `400` with the message `server.i18n.unknown_language`, so `args.language` carries the tag sent. 401 when unauthenticated.
- **GET/PUT `/users/me/preferences`** — the preferences object always carries `language` (`string | null`, `null` when unset). `PUT /users/me/preferences` accepts and ignores a `language` key, so it cannot change the saved language.
- **POST `/users/me/preferences/reset`** — clears the styling only; the saved language is kept.
- **GET `/auth/locale`** — public and pre-auth, so it returns only the tag. It reads the config section `i18n`. An absent, unparsable or unlisted default, or a database read failure (logged at warn, never echoed), gives `"en"`.

**Config section `i18n`** (`PUT /admin/config/i18n`): body `{"defaultLanguage": "<tag>"}`. Unknown keys and an empty tag are `422`. A tag that is not offered (missing, or below the completeness threshold) is `400` with `server.i18n.unlisted_language` (`args.language` is the tag). Together with the `notifications` validator below, this is one of the config validators that return a localizable `httperr.Message`; the `put` handler checks `errors.As(*httperr.Message)` before its generic `422` line.

**Config section `notifications`, sink `language`:** optional per sink; validated with `catalog.IsListed`; an unknown tag is `400` with `server.i18n.unknown_language` (`args.language`). Rendering order is sink language, then the instance default language (config section `i18n`), then `en`. `Event` carries the resolved language in an unexported field so the formatter signatures are unchanged.

**Localizable error ids (`api/internal/messages`):** `server.i18n.unknown_language` (`unknown language: {language}`, 400) and `server.i18n.unlisted_language` (`language is not available: {language}`, 400). The registry lives in `internal/messages/messages.go` and `entries_server.go`; the `notify.*` entries live in `internal/notify/messages.go`. Both reach `i18n/locales/en/app.json` through `make i18n-sync`, which runs `messages-export` (both sets) into `i18n-check --sync-server`. Every 4xx `http.Error` in `internal/handlers`, `internal/auth`, `internal/ws` and `internal/rbac` now goes through `httperr.WriteMessage` (registry id) or `httperr.WriteCode` (`server.generic.<status>`, used on the unauthenticated login and OIDC paths and for dynamic messages). Plain-text bodies are byte-identical, and 5xx responses stay `http.Error`. The only 4xx exceptions are the three calls in the `secretName` helper (auth_provider_secret.go, registry_secret.go), which have no request. The migrated ids are in `internal/messages/entries_server.go`, and `internal/messages/usage_test.go` fails when a `messages.New("...")` literal is not registered.

**Problem document negotiation:** a caller that sends `Accept: application/problem+json` gets an RFC 9457 document from `httperr.WriteMessage` / `httperr.WriteCode` with `messageId` (the registry id) and `args`. Every other caller gets the byte-identical plain-text body (`text/plain`, `http.Error` form) that the endpoint has always returned. 5xx responses never carry internal text. The `Message.English` text is the plain body.

### Error handling
- **httperr package:** internal errors (K8s 404, DB constraint, FS path) mapped to safe HTTP status + generic message
- **500+ errors:** never echoed to client; full error logged at Error level server-side
- **4xx errors:** hand-crafted safe messages by handlers (e.g., "ref is required", already classified)

### Login privacy (rule 3)
- `/auth/providers` omits version, cluster name, server count, hostnames
- `/login` error is always "invalid credentials" (never "wrong password" vs "unknown user")
- No internal metrics visible pre-auth; Prometheus metrics are served only on the separate metrics listener, never on the public port (tests: `cmd/metrics_test.go`, e2e `TestHelmInstall_MetricsNotOnPublicPort`)

## Testing & coverage

### Test tiers

1. **Unit tests** (localhost, no K8s)
   - Mocked auth, DB (in-memory sqlite)
   - Package-level tests (`*_test.go` in each internal package)
   - Fast (<1 min total)

2. **Envtest integration** (K8s envtest assets 1.36.2)
   - Real K8s API server (in-memory)
   - Real database (file-backed sqlite)
   - Coverage merged with unit tests
   - Handlers + CRD reconciliation flows
   - ~2 min

3. **E2E (kind + Helm)**
   - Real kind cluster
   - Real Helm chart installation
   - Real agents + console/file operations
   - Bucket sharding, defined in `test/e2e/buckets.sh`
   - ~10-20 min total (parallel buckets on CI)

### Coverage gate

**Target:** 80% (api/.testcoverage.yml)

Excluded:
- `cmd/` (main.go + flag/signal wiring)
- `internal/db/db_postgres.go` (Postgres driver, build-tag gated; excluded from the coverage gate because coverage runs without `-tags postgres`. The `api (postgres)` CI job builds it and runs the whole API suite, envtest included, against a PostgreSQL service container)

Final 20% gap concentrated in:
- `ws/attach.go` handle() (SPDY exec proxy, exercised by e2e)
- `auth/oidc.go` last-mile error paths (id_token claim parse failures)
- `events.go` SSE pump (live kube-watch, also e2e)

## References

- **`docs/architecture.md`** — components, data flow, security boundaries, operator-authoritative rationale
- **`docs/security.md`** — detailed threat model, auth/RBAC/audit design, pre-auth privacy
- **`docs/notifications.md`** — notification sink formats + test delivery
- **`docs/oidc.md`** — OIDC provider setup, claim mapping, role inference
- **`docs/module-authoring.md`** — module registry bundle format, ModuleSource CRD
- **`CLAUDE.md`** rule 10 — "The operator is authoritative" principle (API is UX layer only)
- **`api/go.mod`** — dependency versions (source of truth for go.mod)
- **Makefile** — `make test-go`, `make cover`, `make lint-go`, `make images`; CI runs via GitHub Actions


## Optional private agent gateway

The `gateway` subcommand starts an mTLS-only listener without the application
database, browser sessions, or administrative API routes. It defaults to
`127.0.0.1:8443` and requires an explicit registered cluster ID, namespace
allowlist, dedicated central-client CA, and exact allowed central URI SAN.
The central API remains the user-authorization authority.

`gatewayprotocol` defines versioned target routes and the shared exact
method/path allowlist. `gateway` validates the addressed GameServer UID and
controller-owned agent Service, then forwards to the fixed cluster-local
port-8090 agent using `/v1/targets/{uid}`. Final agent UID enforcement prevents
a name-reuse race from reaching a replacement server. The gateway never falls
back to unversioned agent routes. Separate capture-file routes validate both
GameServer and NetworkCapture UIDs, ownership, completion and expiry before
using the fixed capture-sidecar port 9091 and its identity-bound route.

Authenticated GET `/v1/capabilities` advertises protocol `v1`, target UID support,
capture-file transport support and this site's capture feature switch. Central
capability reads use fresh registration/credential resolution, bounded response
size and timeout, and reject unsupported protocol/identity combinations.

Mounted gateway trust is reloaded on each TLS handshake and revalidated on
every request, including reused connections. Invalid/removed trust rejects
new requests; TLS session resumption is disabled. Agent credentials reload on
every operation. Streams, file/log/capture downloads, file/mod uploads and mod
installs have no fixed total-duration cap by default. `--max-request-duration`
(`gateway.maxRequestDuration` in Helm) accepts zero to disable the cap or any
positive duration to impose one; negative values are rejected. Central peer
certificate expiry and parent cancellation always terminate an operation.
Ordinary operations and Kubernetes identity lookups have 30-second timeouts.
Both HTTP hops waive the response-header timeout for long agent operations,
including mod install and upload processing before the first response byte.
Ordinary requests retain their header limit; dial and TLS handshake limits,
parent cancellation, certificate expiry and configured total lifetimes still apply.
Removing TLS trust can leave a live connection open until certificate expiry,
the configured lifetime, disconnect or shutdown. The central API independently
rechecks the caller and workload on active streams and cancels within five
seconds of a revoked permission, identity change or failed recheck.
Reconnection performs fresh authorization.
No ambiguous mutation is automatically retried.

Kubernetes operations still use the central API's independently scoped remote
Kubernetes clients. Gateway loss does not inherently disable those clients.
The protocol does not provide storage replication, workload migration, or
central database availability. Deployment guidance is in
[`docs/gateway-install.md`](../docs/gateway-install.md).

## Standalone management mode

`--standalone` / `GAMEPLANE_STANDALONE=true` skips Kubernetes credential discovery and does not register `local`. Management secrets and remote registrations persist in the API database through narrow `kube.Client.Secrets`/`Clusters` interfaces; workloads still use explicit Kubernetes registry clients. Credential payloads use AES-GCM with a durable 32-byte key selected by `--panel-key-file` / `GAMEPLANE_PANEL_KEY_FILE` (legacy default `/data/panel.key`; supplied deployment profiles use separate storage at `/keys/panel.key`). `--panel-key-provisioned` / `GAMEPLANE_PANEL_KEY_PROVISIONED=true` requires an existing protected key and performs no key-file writes. Startup validates ownership, permissions, file type, size and existing ciphertext; unsafe/missing/wrong keys fail closed. Database and key backups need separate protection. Existing Kubernetes management objects are not imported automatically.

Offline `rotate-panel-key --old-key-file PATH --new-key-file PATH` durably creates or reuses a separate key and re-encrypts management secrets atomically, retaining both files. `--new-key-provisioned` requires an existing operator-durable read-only replacement. Versioned `gpk1` ciphertext authenticates its key identity and object identity/version; legacy ciphertext remains readable and is upgraded by rotation. A singleton database key state serializes rotation with all credential mutations, including atomic registration, rejecting stale writers. Exact retries of the immediately preceding rotation authenticate the new state and succeed. Stop every API process first and retain each historical key with separately protected matching backups.

`GET /admin/installation` is authenticated and reports `{standalone,localCluster,version,instanceName}`; `version` identifies the panel build without requiring a workload cluster. `instanceName` reads the saved general settings on each request, trims surrounding whitespace, and falls back to `gameplane` when unset or blank. Other general settings remain private to the configuration endpoint. A failed name lookup or malformed general configuration is logged server-side and returns `gameplane` with HTTP 200, preserving the static capabilities and version without exposing configuration details. Subsequent requests read the saved configuration again, allowing the name to recover after repair. Empty standalone `/clusters` and `/fleet/*` responses contain no synthesized local cluster. A bounded API poller loads registrations and maintains safe connectivity status, independent of an operator on the panel host. Notifications observe registered remote workloads while credentials remain central.

Registry loads serialize per registration; storage and remote probes never hold the global registry lock. Publication checks registration UID and credential reference and is invalidated by removal/rotation. Status-only resource-version changes do not reject an otherwise unchanged registration. A transient credential read preserves the last client only while that registration identity/reference still matches; missing, denied or invalid credentials remove it. An unavailable read cannot prove that an external writer has not changed the Secret; the next successful read revalidates its contents.

Every remote client, in combined and standalone installs, is built by `internal/kubeconfig`: a kubeconfig with a cluster server that is not an `https://` URL without credentials, query or fragment is refused (every entry; the error names no value), and a kubeconfig whose cluster sets `proxy-url`, or whose server is a cloud metadata host or a literal link-local/metadata address (`netguard.IsAllowed`), is refused with `netguard.ErrBlockedAddr`; the client ignores environment proxy variables and dials through `netguard.Dialer`, so names that resolve to such addresses are refused when connecting. Private and loopback addresses and `insecure-skip-tls-verify` remain accepted in combined installs (docs/security.md, "Destination baseline").

Standalone remote clients require verified HTTPS and reject kubeconfig proxies and redirects. Direct dial-time resolution rejects every unsafe address before connecting to a pinned literal IP; optional `--remote-allowed-cidrs` / `GAMEPLANE_REMOTE_ALLOWED_CIDRS` further restricts destinations for both Kubernetes and gateway connections. Private workload networks remain supported. Finite decompressed responses are bounded to 8 MiB (`/version`: 64 KiB), JSON watch frames to 1 MiB, and notification snapshots to 1,024 objects per resource. Notification polling every five seconds is enabled only with a configured enabled sink; failed/oversized snapshots do not manufacture transitions. User log and interactive streams are not subject to the finite-response cap.

The version cap also applies behind API path prefixes. SPDY TLS/header negotiation has a ten-second deadline, removed after successful upgrade. Gateway dial guards apply in combined installations too. Notification snapshots collect allowed namespaces before applying the aggregate resource limit, retain their baseline on failures, and emit rate-limited warnings. After the first successful baseline, newly observed terminal objects produce events. Transient sink-configuration failures preserve existing observers.

`POST /clusters` accepts a raw, self-contained kubeconfig string; existing kubeconfig validation rejects executable/file-backed credential references. `PUT /clusters/{name}/gateway` accepts `{url,caCert,clientCert,clientKey}` with an HTTPS origin and PEM TLS material. It persists only labelled management credentials and returns 204 without exposing secrets. `DELETE /clusters/{name}/gateway` clears the reference and only removes API-managed credentials. Registration requires `cluster:register` and the registry collection view. Gateway changes and registration removal require `cluster:configureGateway` and `cluster:remove` respectively, plus `cluster:registrations:read` on the selected registration generation. The historical `cluster:manage` retains its covered operations.

`PUT /clusters/{name}/kubeconfig` accepts `{kubeconfig:string}` and requires `cluster:replaceKubeconfig` and the selected remote registration view, or the retained `cluster:manage` authority. It publishes an immutable labelled credential, updates the existing registration with UID and previous-pointer conflict checks, invalidates the previous workload client and attempts immediate refresh. Registration UID, gateway settings and grants are preserved. The 204 response contains no credentials and does not imply remote connectivity; conflicting rotations return 409. Cleanup uses secret identity/version preconditions and preserves externally managed credentials. Standalone initial registration commits the credential and registration atomically; an exact matching API-owned legacy orphan can be adopted without changing it.

Standalone `/modules/*` requests require one explicit registered remote `cluster` selector and cluster-wide module permission on that target. The selected remote operator owns module reconciliation; upload ConfigMaps use the configured operator namespace. Combined installs retain local module ownership and reject remote selectors on this surface. Local node credential minting is incompatible with standalone startup; Kubernetes system-log endpoints return 501 and the dashboard directs administrators to container logs.

See [standalone installation](../docs/standalone-panel.md) and [design](../specs/done_025-standalone-panel/spec.md).

## Mod installation and updates (spec 039)

A server member needs `content.view` to list installed mods at
`GET /servers/{name}/mods`. The response omits download URLs.
The API checks the selected server UID and the action for each request.

| Request | Additional access | Selection |
|---|---|---|
| `POST /servers/{name}/mods/install` with `meta` | `content.browse` and `content.install` | The approved provider, project and version determine the artifact. |
| The same request with `meta` and `replaces` | `content.browse` and `content.update` | The installed name must belong to the same project. |
| The same request with a direct `url` and optional `name` | `content.installUrl` | The file remains unmanaged. A direct URL cannot replace an installed file. |
| `POST /servers/{name}/mods/upload` | `content.upload` | Supply a single multipart file. |
| `DELETE /servers/{name}/mods?name=…` | `content.remove` | Supply exactly one installed name. |

The API derives the install intent. A conflicting intent, an unverified catalog
identity or an unapproved artifact is refused. An occupied destination or
changed project returns 409. After a failed transfer, check the installed
list before starting a new install. The API never retries the POST on an
older route. See [agent download and publication rules](../agent/specs.md#scoped-mod-installs).
