# api — Specification

**Status:** pre-v1 (v0.6.4)  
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
- **Authorization:** three built-in roles (admin/operator/viewer) plus custom roles; granular per-GameServer owner/collaborator fallback; cluster and namespace dimensions on permissions
- **Audit:** structured audit log (database + external sinks: webhook, S3, syslog bridge, stdout) with hash-chain integrity; per-user and per-IP tracking
- **Notifications:** watch CRD status transitions (server health, backup outcomes) and dispatch to admin-configured sinks (Discord, Slack, SMTP, webhook)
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
│   ├── main.go           # entry point; subcommands: serve (default), bootstrap-admin, gateway, rotate-panel-key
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
│   ├── notify/           # notification delivery (Discord/Slack/SMTP/webhook watch -> dispatch)
│   ├── ws/               # WebSocket (console RCON/PTY, pod logs, agent client)
│   ├── registry/         # mod registry providers (CurseForge, Modrinth, Spigot, Hangar, Nexus, Steam, Thunderstore, Factorio, GitHub, UMod, FTB)
│   ├── steam/            # Steam Workshop ID resolver: cache + singleflight-deduped upstream lookups
│   ├── scope/            # namespace + cluster resolution from request context
│   ├── telemetry/        # optional anonymous usage metrics collection
│   ├── themes/           # theme marketplace (spec 043): theme sources, indexer, install/update/remove
│   ├── messages/         # localizable error registry (ids, English ICU, status)
│   ├── httperr/          # error -> HTTP status classification (safe message for client, full error logged)
│   └── [test files]
└── go.mod, go.sum
```

**Key packages and responsibilities:**

- **handlers:** 23+ route groups (Audit, AuthProviderSecrets, Capture, Cluster, ClusterActions, Clusters, Config, Destinations, Events, Lifecycle, ModIDs, ModSources, Modules, ModUpdates, Notifications, Ownership, PodEvents, Registry, RegistrySecrets, Resources, Roles, SystemLogs, Users, WebSocket Mount)
- **auth:** SessionStore (CSRF + expiry), Local (argon2id password check), OIDC (provider registry + claim mapping), Registry (auth provider discovery per request)
- **rbac:** Middleware (namespace/cluster-scoped permission check + owner/collaborator fallback), rule table (method/path -> permission), catalog (permission definitions)
- **db:** driver-selectable (modernc.org/sqlite or pgx/v5 via postgres build tag), migrations (001-012 per dialect in `migrations/sqlite/` and `migrations/postgres/`; 013+ shared and portable in `migrations/common/`), Store (query interface); queries use `?` placeholders, rebound to `$n` by the Postgres connection (`db.Rebind`); migration 015 (`migrations/common/015_telemetry_state.sql`) adds `telemetry_state` (singleton row: consent source, install ID, notice shown time, report schedule `next_due_at`/`last_attempt_at`/`last_success_at`, `last_outcome`, `consecutive_failures`, extended-fallback fields `ext_unsupported_until`/`ext_unsupported_endpoint`, `signing_secret`, `last_id_rotation_at`; seeded in Go by `Store.Migrate` from the existing `telemetry` config value) and `telemetry_notice_acks` (one row per admin who dismissed the notice: `user_id`, `acked_at`, `action`; rows are removed in Go when the user is deleted)
- **kube:** Client (K8s API wrapper), Registry (per-cluster clients from Cluster CRDs), watch (cluster-config sync)
- **audit:** Auditor (insert to DB + distribute to sinks), webhook sink (POST JSON to URL), S3 sink (object storage), hash-chain (detect tampering)
- **notify:** Notifier (watch GameServer/Backup/Restore status, format + deliver to sinks), sinks (Discord, Slack, SMTP, webhook, ntfy); per-sink `language` (BCP 47, optional), rendered from the `notify.*` entries of the language packs; webhook payloads add `language`, `title`, `text`
- **ws:** Mount (WebSocket router), agent-client (JSON agent reads), transport (shared HTTP/WebSocket agent connection), actions (RCON/PTY execution), attach (SPDY proxy), podlogs (live pod logs)
- **registry:** provider types (each implements Search, Details, Manifest, Download), Set (versioned provider pool with key fallback)
- **scope:** ResolveNamespace (extract from path or default), ResolveCluster (validate `?cluster=` against registry)
- **httperr:** classify error type to safe HTTP status + message; preserve full error server-side
- **themes:** `Service` for theme sources (create/update/delete/refresh, official source seed), the catalog indexer and its scheduler, and per-user install/update/remove (spec 043; see "Theme marketplace" below)
- **telemetry:** destination resolution (`ResolveDestination`), consent, report collection and preview (`BuildReport`), the scheduled reporter (Ed25519 signing, proof-of-work solving, install-ID rotation on `409 id_claimed`)

## External interface / contracts

### Entry point: api/cmd/main.go

Subcommands (`gateway` is covered under "Optional private agent gateway" and `rotate-panel-key` further down):

1. **`serve` (default)** — starts the HTTP server
   - **Core flags:** `--addr`, `--metrics-addr`, `--db-driver`, `--db-dsn`, `--log-level`
   - **OIDC flags** (install-time, Helm-seeded): `--oidc-issuer` (https only: an `http://` issuer is refused and OIDC stays disabled, logged at error level), `--oidc-client-id`, `--oidc-client-secret`, `--oidc-redirect-url`, `--oidc-display-name` (login button label, no hostname — pre-auth surface), `--oidc-groups-claim` (configurable claim name, defaults to "groups"), `--oidc-default-role` (default for unmapped users: "", "viewer", "operator", "admin", or "deny"; with no mappings or rules, "" refuses new users), `--oidc-role-mapping-admin` (comma-separated group names for admin role), `--oidc-role-mapping-operator`, `--oidc-role-mapping-viewer`. All have `GAMEPLANE_OIDC_*` env fallbacks (preferred over flags for credentials).
   - **Storage class (report-only):** `--game-data-storage-class` — echoed in `GET /admin/config`'s `installTimeSettings.gameDataStorageClass`, read-only, unaffected by overrides.
   - **Other flags:** `--audit-*`, `--agent-*`, `--namespace`, `--cluster-ops`, `--cluster-external-address` (node-routable API server address used in the join command and downloaded kubeconfig instead of the in-cluster ClusterIP; empty = in-cluster address), `--update-channel`, `--curseforge-api-key`, `--telemetry-endpoint` (empty = the project's default receiver; https only unless `GAMEPLANE_TELEMETRY_BUNDLED=true`), `--audit-webhook-url` (https only unless `GAMEPLANE_AUDIT_WEBHOOK_BUNDLED=true`, set by the chart for the bundled syslog bridge), `--telemetry-disabled` (hard off, whatever the admin toggles say), `--telemetry-interval` (default 24h, minimum 1m), `--official-module-source` (name of the official ModuleSource, so telemetry can tell official modules from custom ones; empty = every module counts as custom), `--capture-enabled`, `--capture-default-max-duration` (only these two are CLI flags; default/max retention and default max size are `GAMEPLANE_CAPTURE_*`-env-only, no flag)
   - Env overrides via GAMEPLANE_* vars (credentials come from env only, never flags); telemetry also reads env-only `GAMEPLANE_TELEMETRY_AUTH` (ingest token sent verbatim as the Authorization header) and `GAMEPLANE_TELEMETRY_BUNDLED` (set only by the chart when it wires the bundled receiver)
   - Initialize: database + migrations, K8s client, auth (local + OIDC with Helm-seeded provider synthesis), audit (sinks), notifier, cluster watch, telemetry, session GC, capture config
   - Routes all mounted at startup; chi router with security middleware (secure headers, body limit, audit, session auth, RBAC, rate limiting); MountCapture wires capture endpoints

2. **`bootstrap-admin`** — seed or reset the initial admin user
   - Flags: `--db-driver`, `--db-dsn`, `--username`, `--password`, `--password-stdin`, `--email`, `--display-name`, `--force`, `--enable-local-login`
   - Runs schema migrations like the serve path; password hashed with argon2id
   - Break-glass: `--enable-local-login` alone re-enables local auth in the config row (for OIDC-lockout recovery); every other key of the row (other providers, `helmOverride`) is written back unchanged
   - `--force` on an existing user resets the password, promotes to admin, and deletes all of that user's sessions, SFTP keys and SFTP password (same eviction as the dashboard password reset)

### REST surface (domain-level)

The HTTP server listens on `:8000` (configurable) with these route groups. Prometheus metrics are not on this listener: a separate metrics listener (`--metrics-addr`, env `GAMEPLANE_METRICS_ADDR`, default `:9090`, empty disables it; `cmd/metrics.go`) routes only `GET /metrics`, and the chart's ServiceMonitor scrapes it. `--metrics-addr` equal to `--addr` is rejected at startup.

HTTP metrics (`internal/httpmetrics`, mounted before every other middleware): `gameplane_api_http_requests_total{method,route,code}` and `gameplane_api_http_request_duration_seconds{method,route}`, where `route` is the chi route pattern (`unmatched` when none answered) and unknown methods are `other`; streams (WebSocket, SSE, large transfers, followed system logs) are counted when they end, left out of the histogram, and gauged by `gameplane_api_open_streams` instead of `gameplane_api_http_requests_in_flight`. The listener also serves the database pool's `go_sql_*{db_name="gameplane"}` and `gameplane_api_build_info{version}`.

**Public (pre-auth):**
- `/auth/providers` — GET: list enabled login methods (no version/host/count, login privacy)
- `/auth/locale` — GET: the instance default language tag for the login page, `{"defaultLanguage": "<tag>"}` and nothing else (spec 019; see [Language and localizable errors](#language-and-localizable-errors-spec-019))
- `/auth/login` — POST: argon2id auth + session creation (rate-limited per IP + user)
- `/auth/logout` — POST: session deletion
- `/auth/oidc/{provider}/start` — GET: IdP authorization flow start
- `/auth/oidc/{provider}/callback` — GET: IdP token exchange (rate-limited)
- `/auth/oidc/start` (legacy) — GET: single helm-provider start
- `/auth/oidc/callback` (legacy) — GET: single helm-provider callback
- `/healthz` — GET: liveness probe
- `/readyz` — GET: database readiness, a `PingContext` with a two-second deadline. At most one ping runs at once; concurrent probes return a generic 503 without queueing more database work. Success returns `ok`; unavailable or busy returns only `not ready`. Requests carrying an `X-Forwarded-For` or `Forwarded` header (anything that came through a proxy or ingress) get 404, so public traffic cannot take the slot; kubelet probes send neither. The chart probes every five seconds with a three-second timeout; three consecutive failed probes remove readiness, tolerating brief SQLite connection contention. `/healthz` remains independent of the database, so outages do not trigger liveness restarts.

**Protected (authenticated + RBAC):**
- All six `/fleet/*` reads share a per-authenticated-user token bucket: 60 requests/minute sustained, burst 10. Exhausted requests receive 429 with `Retry-After: 1` before cluster discovery or resource listing. Sessions and routes share the account's budget; users behind the same IP do not. The SQLite API keeps the budget in memory. PostgreSQL replicas share the same account budget and still enforce owner/collaborator checks.
- `/namespaces` — GET: namespaces the caller may read servers in (scope.AllowedNamespaces filtered by servers:read on the resolved `?cluster=`); lets the dashboard fan out `/servers?namespace=` across every namespace it can see instead of only scope.Resolve's default (F-263)
- `/fleet/servers`, `/fleet/backups`, `/fleet/schedules`, `/fleet/restores` — GET, authenticated: unified reads across registered clients and persisted registrations, restricted to configured allowed namespaces. Optional exact `cluster` and `namespace` filters narrow the backend read; omission means all eligible scopes, independent of the old selected-cluster default. Duplicate filters, wildcard IDs and invalid namespaces are rejected. A valid unknown or unauthorized cluster filter returns an empty filtered result without confirming registration existence.
  - Resource envelope: `{items:[{target:{cluster,namespace,name,uid},resource,permissions,access?}],partial,issues,totalReturned,scopes?}`. `resource` is the original Kubernetes object; server heartbeat freshness is projected as on existing reads. `target.uid` distinguishes replacement objects in row/cache identity; it does not add mutation preconditions to existing CRUD. `permissions` is the sorted catalogue of namespaced permissions actually held at that target, never a union of other clusters' grants.
  - Servers include objects granted by exact target `servers:read`, or the current object's owner/collaborator fallback. `access` exposes `canWrite` (explicit `servers:write`, required for full-object PUT), `canControl` (write or owner/collaborator), `canConsole` (console permission or owner/collaborator), `canDelete` (target admin wildcard or owner), `isOwner` and `isCollaborator`. These are UI projections; existing mutation/stream authorization remains authoritative.
  - Backups and restores require exact target `backups:read`; schedules require `schedules:read`. Server ownership alone does not grant those collection reads. Unauthorized scopes are never queried for these resources. Owner-only server discovery scans configured namespaces but returns only matching objects; unrelated registration names never appear in issue metadata.
  - `scopes` supplies deduplicated, sorted filter choices: explicitly read-granted scopes are included even when empty, unavailable or their items are truncated; ownership-only scopes appear only after an owned/collaborator object is found. Scope metadata is capped at 2,000 and remains separate from the item limit. An exact backend filter can retrieve a scope omitted from an unfiltered result.
- `/fleet/inventory` — GET, authenticated: same status envelope, with items `{cluster,name,view,stats}` and cluster-only `scopes`. Only an exact cluster-wide `cluster:read` grant (or wildcard cluster) qualifies; server namespace permissions and ownership never qualify. The route reads that cluster's nodes, bound PVs and optional metrics. Node usage retains `used` as absent when unavailable; clients must sum measured used/capacity pairs and show sample coverage rather than treat unmeasured nodes as idle. Storage remains provisioned PV capacity, not disk usage. A node/PV read failure omits that cluster's entire inventory item and reports partial coverage. Optional Kubernetes version metadata is omitted to keep reads cancellable. Namespace filters are invalid here.
- `/fleet/placements` — GET, authenticated: same status envelope, with items `{cluster,namespace,templates:[GameTemplate]}` and eligible `scopes`. Requires existing global `templates:read` plus explicit target `servers:write`; ownership alone cannot create a placement. Reads templates once per eligible cluster. Unavailable/empty catalogs offer no valid placement. This is permission/template eligibility, not a scheduler or capacity guarantee. Creation remains an explicit existing per-target request; the client must retain its chosen cluster/namespace for every follow-up and must not retry on another cluster.
- Fleet bounds and failures: `limit` is 1–2,000 (default 2,000); four workers, at most 128 work scopes, 200 objects per page, 2,000 scanned per resource scope, 10,000 scanned objects per request, a ten-second overall deadline and five-second scope deadlines. Metrics have a one-second sub-deadline. Inventory caps node/PV lists at 2,000 each; placements cap emitted template copies at 2,000. Discovery lists at most 2,000 registrations, while an exact filter directly looks up its registration. Limits/deadlines never become silent empty totals: HTTP 200 retains successful reads with `partial:true` and safe issues (`unavailable`, `forbidden`, `limit`). Issue `cluster:""` denotes a collection-wide limit/discovery problem; raw Kubernetes errors and credentials are never included. Hidden ownership-only scan failures may set `partial` without revealing a scope. Optional Cluster-CRD absence alone permits local discovery fallback; other discovery failures are reported as partial coverage.
- `/servers/{name}/access` — GET: existing selected-server read/owner/collaborator authorization, rechecked against the live object. Returns the same server access flags, explicit `target` and exact namespaced `permissions` for deep links; no global administration permissions are inferred. This avoids finding a server in a capped list just to decide which detail actions to show.
- `/servers/{name}/capabilities` — GET: the same selected-server read authorization and live-UID check. Returns `{target,capture:{enabled,files,state,defaultRetentionSeconds,maxRetentionSeconds,defaultMaxDurationSeconds,defaultMaxSizeBytes}}`. State is `ready`, `unsupported` or `unavailable`; these are transport capabilities, not permissions. Local settings come from CaptureConfig; remote settings come from the authenticated selected gateway and never from central capture defaults.
- `/servers` — GET, POST: list and create GameServer CRDs. POST and `:clone` reject a name that cannot name the server's Services (`<name>` and `<name>-agent` must be DNS-1035 labels, so a lowercase letter first and at most 57 characters) with 422 `server.lifecycle.name_invalid` before any other check; the apiserver alone would accept names such as `7d2d`.
- `/servers/{name}` — GET, PUT, DELETE: manage GameServer CRDs; cluster-dispatch via `?cluster=`; multiplexed console/files. Every response that carries a GameServer (`/servers`, `/servers/{name}` incl. the POST/PUT replies, `:clone`, `/users/me/servers`, `/fleet/servers`, `/events`) replaces password-type `spec.config` values with the redaction marker; see "GameServer config password redaction". Creating, updating and cloning a server refuse a change to `spec.networking.dns.publicMappings` (403, "spec.networking.dns.publicMappings requires admin privileges") unless the caller has the admin role or the `*` permission on that server's cluster and namespace (cluster-wide on that cluster, or on the namespace itself; a `*` held on another cluster does not count). Such a caller may send the live mappings back unchanged (numbers are compared by value, so `40000` in the request equals the stored integer), and a request that leaves the list out or sends it empty keeps the live mappings. `spec.networking.serviceAnnotations` follows the same rule (403, "spec.networking.serviceAnnotations requires admin privileges"), because the annotations are copied to the server's Service and external-dns can read a DNS name and an address from them. A clone counts as a create, so such a caller cannot clone a server that has either field set. The command (`exec`) of a `spec.probes` entry has the same limit (403, "a spec.probes entry that runs a command requires admin privileges"), because it runs in the game container: a request that leaves out a probe with a command keeps the live probe. The command of the same probe in the server's effective template is not restricted (the dashboard copies it when only the timing is edited), and neither are probes without a command. When that template cannot be read, a changed command gets a 503.
- `/servers/{name}/console` — WebSocket: RCON/exec; cluster-dispatch
- `/servers/{name}:start`, `:stop`, `:restart` — actions (operator-handled)
- Start/stop pin the live GameServer UID and validate any ownership-bound authorization, then merge-patch only `spec.suspend` with UID/resourceVersion preconditions. Kubernetes write conflicts receive bounded, context-aware retries only while the UID, spec and owner/collaborator grants remain unchanged; controller status updates may advance resourceVersion. Replacement/deletion returns 404, concurrent configuration or grant changes and exhausted retries retain 409, and non-conflict errors are not retried. Accepted requests still return 202; the operator owns the workload transition.
- `/servers/{name}:collaborators`, `:transfer` — GameServer owner/collaborator management
- `/servers/{name}:tunnel-credentials` — PUT/GET/DELETE: the server's tunnel credential Secret (`<server>-tunnel-auth`, owned by the GameServer). PUT stores the given provider's key (`frp`: `token`, `tailscale`: `authKey`, `playit`: `secretKey`) and removes stale keys, keeping keys no provider uses. It keeps the key of the provider still named in `spec.networking.tunnel.provider` even when that differs from the key just saved, since the dashboard saves credentials and switches that field in separate requests and a pod still running the active provider must keep being able to read its credential until the switch completes; that key is cleared on the next PUT once the spec provider matches. GET reports the key names, never the values, and is deterministic: the GameServer's `spec.networking.tunnel.provider` wins, then the fixed order frp, tailscale, playit. `PUT /servers/{name}` (direct spec provider switch) also participates in credential cleanup: the handler prunes every other provider's key from `<name>-tunnel-auth` immediately after the successful write that changes `spec.networking.tunnel.provider` (skipping a missing or not-API-owned Secret; a prune failure is logged, not returned), so the superseded provider's credential is removed before the tunnel pod picks up the new provider. A later credential PUT is only the retry path if that prune failed. The operator further protects against stale credentials by mounting only the active provider's key via items projection (optional:true), ensuring that even if a key was not pruned, it is never exposed to the tunnel pod. Removing the tunnel (no provider) is not a switch and leaves the stored credential in place; DELETE removes it explicitly.
- `/servers/{name}/files/*` — file browser, upload, download (proxied to agent); cluster-dispatch. `POST files/chown` (SFTP `chown`/`chgrp`, query `path`, `uid`, `gid`) needs `FileWrite` like `files/mkdir`; the agent decides which ids are allowed and answers 501 when chown is off. New routes for OpenSSH parity: `GET files/statfs` and `GET files/readlink` need file stat (read); `POST files/symlink` and `POST files/link` need file create; `POST files/setattr` and every edit session route (`POST files/editopen`, `PUT files/editwrite`, `GET files/editread`, `GET files/editstat`, `POST files/edittruncate`, `POST files/editsync`, `POST files/editcommit`, `DELETE files/editabort`) need file write. `GET files/stat` takes `follow=true`. The SFTP session guard allows all of them for SFTP tokens (`api/internal/auth/sftp_guard.go`, `api/internal/rbac/fileaccess.go`)
- `/servers/{name}/players/operators` — GET: read-only Minecraft Java operator identities (`name`, optional `uuid`), proxied through the same immutable server target and direct or remote gateway transport as player reads. Requires the existing namespaced `servers:read` permission (or server ownership/collaboration read access); the gateway allows only the exact GET operation. The agent reads its fixed `ops.json` path and exposes no arbitrary file or operator-management API.
- `/servers/{name}:capture-enable`, `:capture-disable` — sidecar lifecycle actions (fully implemented; see "Network capture endpoints" below)
- `/servers/{name}:capture-start` — POST: start a network packet capture (creates NetworkCapture CR, transitions to Pending)
- `/servers/{name}:capture-stop` — POST: request a stop of an active capture (sets the `gameplane.local/stop-requested` annotation; the operator completes the capture, see "Network capture stop flow")
- `/servers/{name}:captures` — GET: list all NetworkCaptures (active and historical) for a server, excluding Expired captures
- `/servers/{name}:capture` — GET: fetch a single capture's metadata and status; query param `id={captureId}`; 404 if not found or Expired
- `/servers/{name}:capture-file` — GET: download completed PCAPNG file from the capture sidecar; query param `id={captureId}` (proxied to sidecar over mTLS; 409 if still running)
- `/templates` — GET, POST: list and create GameTemplate CRDs
- `/templates/{name}` — GET, PUT, DELETE: manage GameTemplate CRDs (cluster-scoped)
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
- `/restores/{name}:confirm` — POST: confirm an upload Restore in `AwaitingConfirmation`; body `{"generation": N}`, plus `"dropTopFolder": true|false` when the archive has a top folder
- `/backup-destinations` — GET, POST: list and create restic repo Secrets. POST takes `{name, url, password}`; an `sftp:` URL also needs `sshPrivateKey` (no passphrase) and `knownHosts` with an entry for the URL's host, stored as Secret keys `ssh-privatekey` and `known_hosts` (`handlers/destinations_ssh.go`); other URLs refuse them. `credentials` holds S3/B2/Azure keys named as restic's env vars (`destinations_credentials.go`): s3: accepts `AWS_ACCESS_KEY_ID`+`AWS_SECRET_ACCESS_KEY` (together or neither) and `AWS_DEFAULT_REGION`, b2: requires `B2_ACCOUNT_ID`+`B2_ACCOUNT_KEY`, azure: requires `AZURE_ACCOUNT_NAME`+`AZURE_ACCOUNT_KEY`; they are stored as Secret keys of those names. Saving removes SSH keys and credentials the new settings do not use. Reads return `hasSSHKey` and `hasCredentials`, never the values.
- `/backup-destinations/{name}` — GET, DELETE: manage restic repo Secrets (namespaced, cluster-dispatch)
- `/modules` — GET, POST: list and install Module CRDs
- `/modules/{name}` — GET, PATCH, DELETE: manage Module CRDs (cluster-scoped)
- `DELETE /modules/{name}` — uninstall (there is no `:uninstall` action route)
- `/modules/sources` — GET, POST: list and create ModuleSource CRDs
- `/modules/sources/{name}` — PUT, DELETE: manage ModuleSource CRDs (cluster-scoped)
- `/modules/sources/{name}/upload`, `/modules/sources/{name}/upload/{module}` — bundle upload/delete
- `/modules/catalog` — GET: merged catalog across sources, with installation state
- `/modules/{name}/locales/{tag}` — GET: the module's translated messages for a language as a flat id → message map, read from the operator-written `<name>-locales` ConfigMap. The tag falls back to its base language; an unknown or malformed tag, or a module without translations, returns `200 {}`; values are the validated ICU message strings, uncompiled. 404 only when the Module does not exist. Requires `modules:read`.
- `/modules/builder/{archetypes,scaffold,validate,preview,export}` — module builder workflow
- `/servers/{name}/mods/registry/providers`, `/servers/{name}/mods/registry/search`, `/servers/{name}/mods/registry/projects/{project}/versions` (`?type=modpack` returns pack versions for the server's Minecraft version and loader, newest first; with `allLoaders=true` it returns every version a template version entry runs, each with `serverVersion`/`serverVersionName`: an exact loader + Minecraft version match first, else the closest entry (same loader, the image the template uses for that Minecraft version; the server's current entry, then the nearest at or above, then the nearest below; spec 035 OD-15), and search drops the loader and version filters; POST `/servers/{name}/modpack` with `serverVersion` also switches `spec.version` after checking the pack version against that entry, first with the entry's loader and Minecraft version, then with its loader only for a closest entry, spec 035 FR-014; a pack version no catalog entry runs, exactly or as the closest entry, is offered as a custom version target `customVersion {version, loader}` when the template's `spec.customVersion` rule accepts one of its game versions with one of its loaders, and POST with `customVersion` writes `spec.customVersion` and removes `spec.version` in the same update after checking the pack version for that loader and game version (both fields → 400 `server.modpack.server_version_both_set`), spec 050 FR-007; for a server on a custom version the Mods search, versions and updates filter on its loader and typed version), `/servers/{name}/mods/registry/projects/{project}/modpack` (GET, deps-mode packs) — live mod registry queries (CurseForge, Modrinth, FTB, Spigot, etc.)
- `/servers/{name}/modpack` — GET: active pack, phase, backup, missing manual-download files; POST: install or change version (202, writes `spec.modpack` only); DELETE `?backupFirst=`: remove the pack (202, deletes `spec.modpack`, sets `gameplane.local/modpack-remove`). See [Modpacks (spec 035)](#modpacks-spec-035)
- `/admin/registries/curseforge/share` — GET/PUT: admin toggle for sharing the managed CurseForge key with game servers (`config:manage`)
- `/servers/{name}/mods/updates` — GET: available updates for a mod
- `/servers/{name}/mods/ids` — GET, PUT: ID-managed mods (ARK CurseForge IDs, Project Zomboid MOD_IDs, Steam Workshop lists)
- `/cluster`, `/cluster/info`, `/cluster/stats` — GET: selected-cluster version, nodes, storage and optional usage. Require cluster-wide `cluster:read` on the selected cluster (or wildcard cluster); namespace grants cannot read node inventory. Remote requests use only that registry client's nodes, PVs, metrics and version, never home-cluster inventory. A registered cluster whose client is unavailable returns 503; an authorized unknown selector returns 400. Kubernetes denials retain their status with generic messages. Metrics-server absence remains optional and omits usage rather than reporting zero. Remote info returns the registration ID as its name, `clusterOps: false`, no local update channel, and the central API's `gameplaneVersion`. Node pod counts are populated from a cluster-wide Pending+Running pod list (paginated in 500-pod chunks with server-side terminal-pod filtering); counts are omitted entirely (not zero) when the list fails. Per-cluster counts are cached for ~15 seconds.

**Optional pool capacity:** Administrator Node annotation `gameplane.local/storage-pool` accepts one validated JSON object per Node with `provider: "openebs-lvm"`, `namespace`, `volumeGroup`, `thinPool` and nonempty `storageClasses`. Only one pool per Node is supported, and `thinPool` must be exactly `<volumeGroup>_thinpool`, the conventional OpenEBS name; an alternate name is rejected before backend lookup even if that pool exists. Selected storage classes must be dedicated to OpenEBS LVM with `thinProvision: "yes"` and the selected VG/pool on participating nodes. This contract covers existing volumes too: changing a StorageClass does not migrate previously provisioned volumes. PV metadata does not identify the actual thin pool or thin-provisioning mode, so administrators must establish this prerequisite; inventory does not discover LVMVolumes or verify it. Inventory resolves only that annotated Node's same-name `local.openebs.io/v1alpha1` LVMNode using a named GET, then reads exact top-level `volumeGroups[].thinPools[].size`. LVM names permit underscores. No configured number or system-disk fallback is used. No annotations preserves the existing node-ephemeral/all-Bound-PV calculation. Configured mode sums only referenced local pools and Bound PVs matching classes, OpenEBS CSI driver/VG and actual Node affinity, counting each PV once; unannotated nodes' pools, disks and volumes are excluded. Ambiguous/invalid data, lookup failures and integer overflow fail through existing unavailable/partial paths. Namespace-only grants cannot trigger provider reads.

An eligible PV matching a selected pool Node must match exactly one distinct Node in the full listed-node snapshot; another matching Node, including an unannotated Node, makes inventory unavailable. Affinity retains OR terms and AND requirements. `MatchExpressions` use label selectors; `metadata.name` `MatchFields` compare valid DNS-subdomain names directly with only `In`/`NotIn` and exactly one value, without label-value length restrictions.

Both stats and fleet inventory emit `storageCapacitySource` (`node-ephemeral` or `openebs-lvm`) alongside existing byte fields. `usedStorageBytes` is provisioned capacity, never physical data usage. LVMNode exposes no freshness timestamp; object age is not a freshness guarantee. The API performs no Node, pool or volume writes. Opt-in named read-only LVMNode GET RBAC must be bound to the local API ServiceAccount for local inventory, or to the selected remote kubeconfig client identity in that remote cluster; the Role belongs in the annotation's namespace. No provider list/watch or mutation permissions are needed. See `docs/gateway-install.md`.

- `/cluster/nodes:join`, `/cluster/kubeconfig` — POST: credential-minting ops (admin only, `--cluster-ops` flag gated; 501 when disabled or a remote cluster is selected, before credential operations)
- `/clusters` — multi-cluster: list remote Cluster CRDs; create/delete cluster registrations. POST labels the kubeconfig Secret `gameplane.local/cluster-kubeconfig=true` and `gameplane.local/managed-by=gameplane-api`. DELETE removes the cluster's client from the registry at once, and deletes the referenced Secret only when it is the one POST generates for that cluster (cluster-<name>-kubeconfig) and carries `gameplane.local/cluster-kubeconfig=true` (Secrets created before managed-by labelling included); any other Secret, including one named for a different cluster, is left in place
- `/events` — SSE: real-time K8s events (multiplexed per namespace + cluster). The route needs `servers:read`; the stream then carries only the kinds the caller may read in the resolved cluster and namespace, each gated by the permission its GET route needs (`rbac.ReadPermission`): servers → `servers:read`, templates → `templates:read`, backups and restores → `backups:read`, schedules → `schedules:read`. Tests: `TestEvents_StreamsOnlyReadableKinds` (`handlers/events_scope_test.go`); e2e `TestAPI_EventStreamAndRoleEdits_FollowCallerPermissions` (bucket `operator`). Each watched kind is first listed with `limit=1` and then watched from the returned resourceVersion, so a new connection only sees changes made after it opened; it no longer receives a synthetic ADDED event for every existing object. If that list fails, the watch falls back to an empty resourceVersion. Test: `TestEvents_WatchesFromListResourceVersion` (`handlers/events_scope_test.go`).
- `/servers/{name}/events` — SSE: pod-level events
- `/users/me` — GET: own profile (embeds `preferences`, see below)
- `/users/me/servers` — GET: own GameServers (owner/collaborator)
- `/users/me/preferences` — GET/PUT: own theme/styling preferences (feature 016)
- `/users/me/preferences/reset` — POST: reset own theme preferences to defaults (feature 016)
- `/users/me/themes`, `/users/me/themes/{id}`, `/users/me/themes/{id}/update` — own installed themes (spec 043, see "Theme marketplace")
- `/themes/catalog`, `/themes/catalog/{id}`, `/themes/catalog/{id}/preview/{light|dark}` — GET: theme catalog, any signed-in user (spec 043)
- `/themes/sources`, `/themes/sources/{name}`, `/themes/sources/{name}/refresh` — theme source admin, `themes:manage` (spec 043)
- `/users/me/language` — PUT: set or clear own language choice (spec 019; see below)
- `/users` — GET, POST: list and create users
- `/users/{id}` — PATCH, DELETE: manage users (admin only). DELETE runs `db.Store.DeleteUser`: one transaction deletes the user's `oidc_links`, `user_preferences`, `sessions`, `api_tokens` and role bindings, revokes the share links the user created (sets `revoked_at`), then deletes the `users` row. It does not rely on FK cascades (off on SQLite). An SSO subject whose user was deleted is provisioned as a new user on its next login
- **User list, lookup and create (`POST /users`) responses** include a `createdAt` field: `db.NormalizeTimestamp` passes RFC3339 values through unchanged, converts the legacy "YYYY-MM-DD HH:MM:SS" format from older migrations to RFC3339 UTC, and passes through unrecognized stored values unchanged.
- `/users/{id}/bindings` — GET/POST supplemental role assignments; DELETE `/users/{id}/bindings/{role}/{namespace}?cluster={id}` removes an exact assignment. Namespace `*` remains protected for the local primary role. An explicit registered remote cluster may receive a supplemental `*` namespace binding only when every role permission is `cluster:read` or a catalogued namespaced permission; wildcard/global administration permissions are rejected. Cluster `*` is never accepted for supplemental grants. A binding change, like a primary role change through `PATCH /users/{id}`, keeps the target user signed in (dashboard and SFTP sessions alike): permissions are resolved from the role and bindings on every request, and open streams re-check them every 5 s (see "Open streams"). Only security events end sessions: a password reset, a disabled account, a sign-off.
- **Share links are bound to the GameServer incarnation they were minted for, by UID.** `POST /servers/{name}:shares` stores the live GameServer's `metadata.uid` in `share_links.server_uid` (`db.Store.CreateShareLinkForServer`; `CreateShareLink` leaves it empty). Both public handlers (`GET /shares/{token}`, `POST /shares/{token}/start`) answer the uniform 404 when the link has a `server_uid` and the live GameServer's UID differs (the server was deleted and recreated under the same name, by any means, including within the same second; the UID replaces the timestamp check for these links). Legacy links (`server_uid` empty, minted before migration 013) keep the previous check: 404 when the live server's `metadata.creationTimestamp` is later than the link's `created_at`. An empty UID is never a match by itself; there is no backfill and no revocation of legacy links. `DELETE /servers/{name}` additionally revokes (sets `revoked_at`) that server's links via `db.Store.RevokeShareLinksForServer`. `POST /servers/{name}:transfer` to a different owner also revokes the server's active links (`handlers/ownership.go`), so the previous owner's links stop working.
- `/roles` — GET catalog and custom roles; POST/PATCH/DELETE custom roles. A PATCH whose permission list drops `users:manage` from a role that grants it is refused (400) when that role is the caller's own primary role, or when every user who can manage users holds that role — the same lockout guards `PATCH /users/{id}` applies to a role change. Tests: `TestRoles_UpdateKeepsCallersOwnUserManagement`, `TestRoles_UpdateKeepsAtLeastOneUserManager`, `TestRoles_UpdateRemovesUserManagementWhenAnotherManagerRemains` (`handlers/roles_guard_test.go`); e2e `TestAPI_EventStreamAndRoleEdits_FollowCallerPermissions` (bucket `operator`)
  - A role used by any remote-wide binding cannot gain global/control-plane permissions until those bindings are removed; safe permission removal still takes effect on the next request. Safe remote binding validation/insertion, role permission edits, and the role deletion in-use check share the existing user-management lock. This prevents a concurrent edit or delete/recreate from widening a supplemental remote grant. Existing externally provisioned global remote-wide bindings retain their prior removal protection. Tests: `TestRemoteBindings_*` (`handlers/remote_bindings_test.go`).
- `/admin/audit` — GET: audit log (searchable, hash-chain verifiable)
- `/admin/audit/export` — GET: streams the full matching audit trail as a download, `?format=csv` (default) or `?format=json`; optional filters `since`/`until` (RFC3339 timestamps, inclusive), `actor` (case-insensitive substring), `method` (`GET`/`POST`/`PUT`/`PATCH`/`DELETE`), and `status` (class `2xx`/`4xx`/`5xx`); an unrecognised `format`, `method`, or `status` value returns 400. CSV header, in column order: `id, ts, actor, method, path, target, status, ip, reason`. JSON is a top-level array of the same `audit.Event` objects `/admin/audit` returns.
- `/admin/config` — GET; `/admin/config/{section}` — PUT: global settings (OIDC, notifications, telemetry, module upload limits, etc.)
- **instanceName field:** The `instanceName` field on `/admin/config` is optional; when omitted or empty, notifications fall back to "Gameplane" as the instance identifier.
- `/admin/telemetry` — GET (`config:read`): destination (`kind` default|custom|bundled|disabled|none, `host` only, null for disabled/none), `operatorDisabled`, stored `consent` (`basic`, `extended`, `source`), `installId` (null while extended is off), `preview` (the exact report the reporter would send now, built by `telemetry.BuildReport`; null when basic is off or nothing would be sent) and delivery `status` (`lastAttemptAt`, `lastSuccessAt`, `lastOutcome` never|ok|failed, `lastIdRotationAt`). The signing secret and failure details are never returned
- `/admin/telemetry/install-id` — POST (`config:manage`): replace the install ID, keep the signing secret and schedule; returns `{"installId"}`; 409 when extended is off or the operator disabled telemetry
- `/admin/telemetry/notice` — GET (`config:read`; returns `{"pending":false}` unless the caller also holds `config:manage`): whether the first-login notice is pending for the caller, with destination host and the exact basic/extended field lists; POST (`config:manage`) `{"action": "seen"|"keep"|"extended-off"|"all-off"}` records the caller's dismissal (`seen` only sets the notice-shown time and opens the report schedule, recording no ack), 204 on success, 409 when not pending (except `seen`) or the operator disabled telemetry. RBAC entries sit before the `/admin/*` fallback in `rbac.go`
- The telemetry consent itself is saved through `PUT /admin/config/telemetry` (`{"sendMetrics": bool, "extended": bool}`; `sendMetrics:false` forces `extended:false`; 409 when the operator disabled telemetry). The save runs in one transaction with the consent source, install ID and schedule updates
- notification config via `PUT /admin/config/notifications`; test-send via `POST /admin/notifications/sinks/{name}/test`; sink secrets via `PUT`/`DELETE /admin/notifications/sinks/{name}/secret`; per-sink `language` (BCP 47, optional), rendered from the `notify.*` entries of the language packs; webhook payloads add `language`, `title`, `text`
- `/admin/auth/providers/{name}/secret` — PUT, DELETE: identity-provider secrets (auth config itself is `PUT /admin/config/auth`)
- `/admin/registries/{provider}/secret` — PUT, DELETE mod-registry API keys
- `/admin/system-logs/{component}` — GET: control-plane pod logs
- `/ws/servers/{name}/console` — WebSocket: RCON command execution (write-capable)
- `/ws/servers/{name}/console-pty` — WebSocket: PTY command execution (write-capable)
- `/ws/servers/{name}/logs` — WebSocket: game/agent log file stream (read-only)
- `/ws/servers/{name}/logs/pod` — WebSocket: pod stdout stream (read-only)
- **Log stream query parameters:** The logs WebSocket proxy (`/ws/servers/{name}/logs` and related) forwards only allow-listed query keys (`from`, `tail`) to the agent to prevent unauthorized parameter injection (e.g., `cluster`, namespace).

All cluster-dispatch routes accept `?cluster={name}` (validates against registered Cluster CRDs; default is `local`).

### WebSocket bridge

- **`/ws/servers/{name}/console` (GET upgrade)** — RCON to game pod via agent; write-capable
- **`/ws/servers/{name}/console-pty` (GET upgrade)** — PTY attach to the selected cluster's game pod; write-capable
- **`/ws/servers/{name}/logs` (GET upgrade)** — game/agent log file stream via agent; read-only
- **`/ws/servers/{name}/logs/pod` (GET upgrade)** — selected cluster's init/game stdout via the Kubernetes Pod log API; read-only
- All authenticate via session and cluster/namespace RBAC. Pod logs and PTY use
  the selected registry client's Kubernetes credentials and verify the
  GameServer → StatefulSet → Pod owner UID chain before opening streams.
- Agent routes use local mTLS and reject non-local selectors. Pod logs and PTY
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
- Registered in api/cmd/main.go's `run()` with CaptureConfig fields bound from: `--capture-enabled` and `--capture-default-max-duration` (CLI flags), plus `GAMEPLANE_CAPTURE_DEFAULT_RETENTION`, `GAMEPLANE_CAPTURE_MAX_RETENTION`, and `GAMEPLANE_CAPTURE_DEFAULT_MAX_SIZE` (env-only, no corresponding flag)

**Implemented endpoints (cluster-dispatch via `?cluster=`, all require `captures:manage` RBAC permission, all authenticate via session, audit all writes synchronously before response):**

- **POST `/servers/{name}:capture-start`** — Create a NetworkCapture CR and transition to Pending; request body: `{filter?: string, maxDurationSeconds: int, maxSizeBytes: int64, ttlSecondsAfterFinished?: int64}`; response: `{captureId, phase, serverName, filter, maxDurationSeconds, maxSizeBytes, ttlSecondsAfterFinished, createdAt, startedAt?, completedAt?, bytesWritten, packetsWritten}` (HTTP 202 Accepted)
  - The selected Kubernetes identity needs `create` on `networkcaptures` and `update` on `networkcaptures/status` for the initial Pending phase. A status-write denial can follow a successful CR create; callers must inspect existing captures instead of blindly repeating start.
  - Verifies server exists and `spec.capture.enabled = true`; returns 400 if capture not enabled on server
  - Validates pcap-filter expression before CRD creation (FR-003; character whitelist + length check, no full BPF compile); returns 400 on invalid filter (e.g., control chars, >1024 chars)
  - Enforces maximum one Pending/Running capture per server (rejects with 409 Conflict if one exists); checks both `status.capture.activeCapture` and scans all NetworkCaptures as a guard against eventual consistency lag
  - Validates duration (1..3600s) and size (1..cluster-max bytes); returns 400 if out of range
  - Clamps TTL to cluster maximum at request time; returns 400 if exceeds max (cluster maximum is 604800s / 7 days by default, storage-limitation-informed, not a legal requirement)
  - Creates NetworkCapture CR with ownerReference to GameServer (cascade delete on server deletion)
  - Audit: `WriteSync()` before response body is sent (FR-006); reason field records "server_not_found", "capture_not_enabled", "invalid_filter", "invalid_duration", "invalid_size", "capture_in_progress", "ttl_exceeded", "create_failed", or "" on success

- **POST `/servers/{name}:capture-stop`** — Request that a Pending/Running NetworkCapture be stopped; request body: `{captureId: string}`; response: `{captureId, phase, serverName, filter, createdAt, startedAt?, completedAt?, stoppingReason, bytesWritten, packetsWritten}` (HTTP 200 OK)
  - Returns 400 if `captureId` is missing or empty in request body
  - Returns 404 if capture not found or doesn't belong to this server
  - Returns 409 if capture is not in Pending or Running phase (already Completed/Failed/Expired)
  - **Network capture stop flow (F-259; maintainer decision 2026-09-25):** sets only the `gameplane.local/stop-requested` annotation (RFC3339 UTC time of the first request) via `kube.StopNetworkCapture`; it never writes status. The operator's NetworkCapture reconciler stops the sidecar (closing the PCAPNG) and only then sets `phase=Completed`, `completionTime`, `message="stopped by user request"` and `SidecarStopped=True` (see `operator/specs.md`, "Network capture stop flow"). The response therefore normally reports the pre-stop phase (Pending/Running); clients poll `:captures`/`:capture` until Completed before downloading.
  - Idempotent: a repeat stop while the capture is still Pending/Running (operator not yet caught up) is a 200 no-op that keeps the original annotation value; once Completed it is a 409 as above.
  - `:capture-disable` requests the stop of every Pending/Running capture the same way before clearing `spec.capture.enabled`.
  - `:capture-file` gates on `phase=Completed` only; since the API no longer writes Completed, Completed means the sidecar has stopped and the file is closed. (PR #449's interim download-side polling for `SidecarStopped` was removed in favour of this.)
  - Audit: `WriteSync()` before response; reason field records "missing_id", "not_found", "not_running", "stop_failed", or "" on success

- **GET `/servers/{name}:captures`** — List all NetworkCaptures for a server (active and historical); response: `{captures: [...], total: int, limit: 100, offset: 0}`
  - Filters to captures whose `spec.serverRef.name` matches the server
  - Excludes Expired captures (phase == Expired)
  - Includes Pending/Running/Completed/Failed; client can filter by phase
  - Each item includes metadata, phase, timestamps, packet/byte counts, and computed `expiresAt` field (when the capture will auto-delete if TTL is set)
  - Audit: `WriteSync()` before response (non-GET auditing, rare but required for capture list due to FR-006 gap on GET operations)

- **GET `/servers/{name}:capture`** — Fetch a single capture's metadata, status, and counts; query param `id={captureId}`; response: capture object with full details (HTTP 200)
  - Returns 400 if `id` is missing or empty
  - Returns 404 if capture not found, doesn't belong to this server, or phase == Expired
  - Response includes phase, timestamps (createdAt/startedAt/completedAt), filter, limits, byte/packet counts, and computed `expiresAt`
  - Audit: `WriteSync()` before response; reason "not_found", "expired", or ""

- **GET `/servers/{name}:capture-file`** — Download completed PCAPNG file from sidecar; query param `id={captureId}` (HTTP 200 on success)
  - Returns 400 if `id` is missing or empty
  - Returns 404 if capture not found or doesn't belong to this server
  - Returns 404 if capture phase == Expired (TTL window elapsed)
  - Returns 409 for any phase other than Completed (Pending, Running, or Failed — Expired is handled above as 404, not here)
  - Proxies from sidecar's `https://<gs>-agent.<ns>.svc.cluster.local:9091/captures/{id}/file` over mTLS
  - Remotely, the central API resolves the selected server and capture UIDs and calls the registered gateway's versioned capture-file route. The gateway independently validates live ownership, phase and TTL, then reaches the selected cluster's fixed sidecar Service on 9091. The sidecar validates persisted server/capture identity before serving bytes. No fallback to local data or an unbound legacy remote file is permitted.
  - **CRITICAL (FR-006):** Audit `WriteSync()` with status code BEFORE streaming starts (on both success and error paths); if audit write fails, returns 500 and stops download entirely (audit failure fails the operation)
  - Sets response headers: `Content-Type: application/vnd.tcpdump.pcap`, `Content-Disposition: attachment; filename="capture-{id}.pcapng"`
  - Streams file without buffering via `io.Copy(responseWriter, sidecarResponse.Body)` so large captures don't accumulate in memory
  - On sidecar error (non-2xx), classifies via `writeUpstreamError` (timeout→504, other transport error→502); error message is safe generic text to client, full error logged server-side
  - Audit reason field: "not_found", "not_running", "expired", "invalid_host", "download_failed", or "" on success; a second audit row (with "download_failed") is written post-stream if sidecar returned non-2xx (to correct the initial optimistic row)

- **DELETE `/servers/{name}:capture`** — Remove a completed or failed capture. Remote deletion confirms sidecar file cleanup before deleting the NetworkCapture with its UID precondition; gateway failure retains the resource for retry. A stale or replaced capture cannot delete another capture's bytes.

- **Error responses:** All errors are plain text via `httperr.WriteCode()`, no JSON envelope; callers that send `Accept: application/problem+json` get RFC 9457 documents (see Problem document negotiation). Status codes include 400 (validation), 404 (not found or stale identity), 409 (conflict/wrong state), 501 (capture feature or required gateway capability unavailable), 502/504 (gateway transport failure), 503 (sidecar unavailable), and 500 (internal error).

**Fully implemented endpoints (all routing registered, RBAC gated, handlers complete):**

- **POST `/servers/{name}:capture-enable`** — Enable capture sidecar injection on a GameServer (sets `spec.capture.enabled = true`, triggers live injection)
  - Enable and start use the selected cluster's feature flag. For a remote cluster, authenticated gateway capabilities supply that flag plus retention/default duration/default size settings; an incompatible or unreachable gateway fails closed before mutation.
  - Patches GameServer spec directly; operator watches and injects sidecar as ephemeral container live into running pod (rule 10: operator is authoritative)
  - Gated by `captures:manage` permission
  - Audit: synchronous write before response with reason "feature_disabled", "server_not_found", "terminating", "patch_failed", or "" on success

- **POST `/servers/{name}:capture-disable`** — Disable capture on a GameServer (sets `spec.capture.enabled = false`)
  - First requests a stop of every Pending/Running capture (the `gameplane.local/stop-requested` annotation, see "Network capture stop flow" under `:capture-stop`), then patches GameServer spec directly; operator stops any running capture and rejects new ones, but the ephemeral container remains in place until the next pod recreation (Kubernetes design constraint: ephemeral containers cannot be removed without pod recreation)
  - **ASYMMETRY (US2 central design point):** Disabling stops accepting new capture-start requests and stops any running capture but the container lingers until the pod is next recreated (e.g., on node drain, replica restart, or manual delete)
  - Gated by `captures:manage` permission
  - Audit: synchronous write before response with reason "feature_disabled", "server_not_found", "terminating", "patch_failed", or "" on success

### SFTP access (spec 040)

**Personal credentials** (`api/internal/handlers/sftp.go`, mounted on `/users`, session callers only; SFTP-session and MCP-token callers are refused):
- `GET /users/me/sftp`: the caller's SFTP view (keys, whether a password exists, address and host key fingerprint when SFTP is enabled).
- `POST /users/me/sftp/keys`: add one public key (ed25519, ECDSA or RSA of at least 3072 bits; at most 20 per user; a key may belong to one account only). `DELETE /users/me/sftp/keys/{id}` removes it and ends sessions that used it.
- `POST /users/me/sftp/password`: generate the one password (length 20 to 40). The plaintext is returned once; only a hash is stored. `DELETE /users/me/sftp/password` revokes it.
- Admins with `users:manage`: `GET /users/{id}/sftp`, `DELETE /users/{id}/sftp/keys/{keyId}`, `DELETE /users/{id}/sftp/password`.

**Remote endpoints and service tokens** (`sftp_cluster.go`, mounted under `/clusters`, `cluster:manage`):
- `GET /clusters/{name}/sftp`: the endpoint (`local` for the panel's own cluster) and active service tokens. Token secrets are never listed; rows show the prefix only.
- `PUT /clusters/{name}/sftp`: set `address` and `hostKeyFingerprint` (`SHA256:` form) for a remote cluster. Refused for `local` with `server.sftp.endpoint_local`; the local endpoint comes from Helm.
- `POST /clusters/{name}/sftp-token`: mint a `gpsftps_` service token, returned once (201). At most two active per cluster; a third returns 409 `server.sftp.token_limit_reached`. Only the digest is stored.
- `DELETE /clusters/{name}/sftp-token/{id}`: revoke (204). Tokens of other clusters are not found.

**Endpoint-facing routes** (`sftp_login.go`, mounted under `/sftp/v1` outside the protected group, authenticated by the service token or the session token the endpoint holds, never by a dashboard cookie): `POST /sftp/v1/login` resolves username and credential to a session; `POST /sftp/v1/sessions/check` re-validates open sessions (revocation and user disable end them within 60 s, SC-006); `POST /sftp/v1/sessions/end`; `GET /sftp/v1/servers` lists the servers the session can read. Login accepts the panel username as the part before the last `+` (local accounts and SSO accounts named by email address alike): non-empty valid UTF-8, at most 254 runes, no whitespace, control characters or `/`; the name is matched against panel usernames, then chosen SFTP usernames (`users.sftp_username`, set with `PUT /users/me/sftp/login-name`; a chosen name that another account later took as its panel username stops working and the default applies), then display names that are their account's default SFTP username (a display name no other account holds as username, SFTP username or display name); the user lookup then decides whether the account exists and the credential is checked against that account. The username rate-limit budget keys on the SHA-256 digest of that full name. Every refusal gives the endpoint and the audit trail one generic `server.sftp.login_failed`, and the API logs the cause at info level with the username and calling cluster. Every file operation after login goes to the agent through the normal file routes as the signed-in user, with the same RBAC checks as the Files tab, and is audited with `source: sftp`.

**Permissions:** reading needs `servers:read` (or ownership or collaborator access); writing, renaming and deleting need `servers:write` (or the same ownership or collaborator access). The data-root and server folders are read-only over SFTP.

**Running transfers:** every SFTP session stream (download and `files/stream` upload) is wrapped by `RevalidateStreams` like every other stream, on SQLite as well as PostgreSQL (see "Open streams" under Authentication). Every 5 s the session token is looked up again; a revoked, expired or epoch-mismatched session, or changed permissions, cancel the request context and so the transfer. Each successful re-check slides the session (at most once a minute), so a long transfer keeps its session alive.

### OIDC role mapping and Helm-seeded provider (install-time configuration)

**Helm-seeded provider synthesis & coexistence:**
- **Startup:** API synthesizes a read-only "helm" provider when `--oidc-issuer` is set (Helm-seeded OIDC configuration exists). This synthetic provider coexists with:
  - Dashboard-managed OIDC providers (stored in the "auth" config row, can be created/edited/deleted via API)
  - Local login (always available unless explicitly disabled)
  - Legacy fallback paths for backward compat (legacy provider mirrors Helm config as identity)
- **Provenance:** The "helm" provider's groupsClaim, defaultRole, and roleMappings come from CLI flags (`--oidc-groups-claim`, `--oidc-default-role`, `--oidc-role-mapping-*`) only. It is not a database row; it is synthesized at runtime from flags and the optional `helmOverride.roleMappings` overlay (see below). The rules flag `--oidc-role-rules` (env `GAMEPLANE_OIDC_ROLE_RULES`, JSON array of `{group, role}`) is the new-form source; see "SSO role rules and role source" below.
- **Per-login re-evaluation:** Role mappings are read at login time from the current "auth" config row, so override changes take effect immediately on the next login without restart or Helm upgrade.

**SSO role rules and role source (spec 034):**
- **Rules:** each provider (dashboard row `providers[]`, or the Helm "helm" provider) carries `roleRules: [{group, role}]`, an ordered list. The first rule whose group matches wins; `role` may be any existing role, built-in or custom. `defaultRole` is `""`, `deny` or any existing role. Groups match exactly, case-sensitively. With no rules (mapping off) a new user is refused unless `defaultRole` names a role, which that user then gets; an existing user always signs in with role and source untouched. `defaultRole` may be set without rules.
- **Old form:** `roleMappings` (admin/operator/viewer lists) is converted to rules in the order admin, operator, viewer (`rulesFromMappings`), so one engine serves both forms. Setting both `roleRules` and `roleMappings` on one provider is refused: `PUT /admin/config/auth` returns 400 `server.config.auth_both_mapping_forms`, the chart fails to render, and the API exits at startup with `--oidc-role-rules` plus any `--oidc-role-mapping-*` flag.
- **Validation:** the pure auth validator (`validateAuth`) checks shape only; on save, `configHandler.checkAuthRoles` checks each rule role and each `defaultRole` other than `""` and `deny` (providers and `helmOverride`) against the `roles` table (`db.RoleExists`) and refuses an unknown one with 400 `server.config.auth_role_unknown` (arg `role`). Helm values are not checked at install, so a missing role is caught at sign-in.
- **Decision table** (`applySignIn`, `api/internal/auth/oidc.go`): the callback decides the role first, then loads the linked user and its `role_source`, then applies: new user → create with `sso` (refused on deny or missing role, no user created); `sso`/`sso_pending` → apply the role (last-manager guard unchanged; `sso_pending` becomes `sso`), refused on deny or missing role with role and source unchanged; `manual` → always admitted with the stored role; role and source are not written. A missing role is never skipped in favour of a later rule. Deny is checked after the user lookup so hand-set users are not refused by a fallback of `deny`.
- **Role source column:** `users.role_source TEXT NOT NULL DEFAULT 'manual'` (`api/internal/db/migrations/common/022_user_role_source.sql`), values `sso`, `sso_pending`, `manual`. The migration sets `sso` for every user with an `oidc_links` row. `PATCH /users/{id}` with any role sets `manual`, even when the value is unchanged. `PATCH /users/{id}` with `roleSource: "sso"` sets `sso_pending` and leaves the role alone (400 `server.users.role_source_invalid`, `_with_role`, `_not_sso` for bad input). `userDTO.roleSource` is always present.
- **Audit:** one event per SSO sign-in with mapping on that changes, keeps or refuses a role (`emitRoleDecisionAudit`; a result equal to the stored role writes none, except `sso_pending` → `sso`), reason `oidc role decision: provider=… rule=… group=… role=… source=… result=…`; results `applied`, `unchanged`, `kept_manual`, `admitted_manual`, `guard_last_manager`, `refused_deny`, `refused_missing_role`. Refusals are status 403. Contract: `specs/done_034-sso-group-role-rules/contracts/audit-events.md`.
- **Refusal response:** the generic 403 used for every refused SSO sign-in; the body names no group, rule or role.
- **Role deletion guard:** `DELETE /roles/{name}` returns 409 `server.roles.in_use_by_sso` (with `provider`, or `helm`) while a provider's `roleRules` or `defaultRole`, or the Helm override or Helm policy, uses the role.
- **Helm override:** `helmOverride.roleRules` replaces the whole Helm rule list; `helmOverride.defaultRole` replaces the Helm fallback; the dashboard's "Reset to Helm default" saves the auth section without `helmOverride`, which removes both and any old `roleMappings` override (`DELETE /admin/config/auth/role-mappings/{role}` still removes one old-form role key only). `GET /admin/config` `installTimeSettings.oidcHelmProvider.roleRules` is the effective Helm seed.

**Profile claims (username, display name, email):**
- **Claims read:** `sub`, `email`, `name` and `preferred_username` from the ID token. When any of `email`, `name` or `preferred_username` is missing, the callback asks the provider's userinfo endpoint (bounded by `oidcUserInfoTimeout`, 5s) and fills only the empty fields. The userinfo response is used only when its `sub` equals the ID token's (OIDC Core 5.3.2). A userinfo error, timeout, subject mismatch or claim-decode failure is logged and the login continues with the ID token claims.
- **New user username:** `preferred_username`, then `email`, then the raw `sub`; a taken name gets `+<first 8 chars of sub>` (`pickUniqueUsername`).
- **Existing user refresh (every login):** a non-empty IdP `email` or `name` overwrites the stored `users.email` / `users.display_name`; empty claims never clear stored values. `oidc_links.email` follows an email change. A username still equal to the raw `sub` is renamed to the new-user choice above once `preferred_username` or `email` is available; any other username is never changed. A refresh failure is logged and never blocks the login.

**Group-claim extraction & role assignment:**
- **Claim name:** Defaults to "groups" when `--oidc-groups-claim` is empty or unset. Otherwise uses the configured name. Extraction honors the configured (or default) name on every login (not cached).
- **First-match precedence:** Roles are assigned in strict precedence order: admin → operator → viewer. A user whose IdP groups match any group in the admin mapping gets the admin role, even if they also match operator/viewer groups. If no tier matches, the policy's DefaultRole applies ("", "viewer", "operator", "admin", or "deny" to refuse login).
- **Per-login re-evaluation:** Role assignment is computed fresh on every successful OIDC login, so a user's role changes immediately if their IdP groups change (or if the group-claim name in config changes).
- **Two safety guards:**
  1. Role assignment only applies when mappings are explicitly configured (when overrides exist or when Helm seeded them). No automatic role assignment from bare group names without explicit mapping.
  2. Demotion guard: A user who is the **only user able to manage users** (sole admin, or sole admin-equivalent) cannot be demoted or removed from the admin role by the login-time role assignment flow. This prevents accidental lockout: if a user is currently the only admin and a role remapping would remove their admin status, the remapping is skipped (logged as warn), leaving them as admin. The guard applies only on login re-evaluation; the override API (PATCH /admin/config/auth) does not enforce it (an explicit admin action).
- **Re-evaluation trigger:** re-evaluation runs whenever the effective policy the role was computed from has role mappings — for the Helm provider that is the Helm seed merged with `helmOverride`, so an override alone (no Helm-seeded mappings) is enough.
- **Audit (FR-014):** every applied role assignment (first login, or a re-evaluation that changes the role) is audited with reason `oidc role assigned: provider=<name> matched=<group> from=<old> to=<new>`, for the Helm provider (`provider=helm`) and for every dashboard-managed provider (`provider=<provider name>`). A demotion skipped by the guard is logged, not audited.

**The helmOverride overlay:**
- **Storage:** Lives in the "auth" config row as `helmOverride.roleMappings.{admin, operator, viewer}`. No separate table, no migration beyond the existing config table. The entire overlay is optional.
- **Shape:** Each role key (admin/operator/viewer) is independently optional:
  - **Absent:** use the Helm-seeded value (from `--oidc-role-mapping-*` flags)
  - **Non-nil array (including `[]`):** override with this array; `[]` means "nobody maps to this role"
  - Provenance is **derived from key presence** — no explicit `source` field exists. A key's presence alone means DB-overridden; absence means Helm-seeded.
- **Merge semantics:** Non-nil replaces the Helm seed in full (not a merge); `[]` is distinct from absent.
- **Reset route:** `DELETE /admin/config/auth/role-mappings/{role}` removes a single role's key, restoring the Helm-seeded value for that role.
- **API:** Writes go through `PUT /admin/config` with the full auth config (including the helmOverride overlay). Reads via `GET /admin/config` return both the current override state (helmOverride) and the original Helm seed (installTimeSettings.oidcHelmProvider) as separate fields, never merged.
- **Audit:** Set/change operations are audited with reason "oidc role mapping override set: role=<role> groups=<groups>". Reset operations are audited with reason "oidc role mapping override reset: role=<role>".

**installTimeSettings response object:**
- **Returned by:** `GET /admin/config` (requires `config:read` permission)
- **Content:** Read-only snapshot of Helm-seeded values captured at startup:
  - `gameDataStorageClass` (string, the value of `--game-data-storage-class` flag)
  - `oidcHelmProvider` (object with `groupsClaim`, `defaultRole`, `roleMappings.{admin, operator, viewer}` — the original Helm seed, never merged with overrides)
- **Immutability:** Never changes after startup, unaffected by any override (helmOverride.roleMappings changes do not appear here). Allows clients to always see what was Helm-configured vs. what was overridden.
- **Presence:** Absent entirely when no install-time values are reportable (empty storage class, no Helm OIDC).

### User theme preferences (feature 016)

Per-user dashboard styling (theme preset, appearance mode, custom colors, custom CSS overlay) stored server-side so it follows the account across devices. Contract: `specs/done_016-user-theme-customization/contracts/user-preferences-api.md`.

**Storage (migration `011_user_theme_preferences.sql`, api/internal/db/migrations/):**

- `user_preferences` — 1:1 with `users`:
  - `user_id` INTEGER PRIMARY KEY, REFERENCES `users(id)` ON DELETE CASCADE (FK enforced only on Postgres; modernc-sqlite runs with FK OFF, matching the convention noted in 003_roles.sql)
  - `theme_type` TEXT NOT NULL DEFAULT 'preset' — base mode: `"preset"` | `"custom_colors"` (custom CSS is an independent overlay flag, not a base mode)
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

**Indexer (`themes/indexer.go`):** source types `oci` (explicit theme list under a registry prefix, `<url>/<name>:<semver tag>`, plain HTTP only with `oci.insecure`), `git`, `http` (archive) and `local` (under `--themes-local-root` / `GAMEPLANE_THEMES_LOCAL_ROOT`; empty, the default and the chart's setting, disables local sources). Fetching uses `bundlefetch` (OCI artifact type `application/vnd.gameplane.theme.v1+json`, layers keyed by their title annotation, total capped at `themepkg.MaxPackageBytes`); dials go through `netguard.IsAllowed`, so in-cluster registries are reachable and link-local and metadata addresses are not. Each package is validated with `themepkg.Validate` (name and version must match the published ones) and, when the source has a verify policy, checked with the `bundlefetch/verify` cosign verifier; a failed check stores status `unverified` with problem rule `signature`. The latest version is the highest semver tag without a pre-release part, else the highest pre-release. An unchanged digest skips re-validation, except for an `unverified` entry (re-checked on every refresh, since a signature can be pushed after its package) and after a verify policy change, which first marks the source's valid entries `unverified` (`db.MarkThemeCatalogUnverified`) and then re-checks every entry, so a re-check that cannot reach the registry is retried by later refreshes. A theme that fails keeps its previous row; a source where every theme fails records `last_error` and keeps its catalog. Errors are redacted (no URL userinfo or query). `Service.Run` runs on the leader replica only (`runPanelWorkers`): every 30 s it refreshes due sources one at a time, each bounded by 2 minutes; create, edit and refresh start an index at once.

**Official source:** `SeedOfficial` creates and, on every start, reconciles the reserved `official` row (`oci`) from `GAMEPLANE_THEMES_OFFICIAL_SOURCE` (anything but `false` enables it), `GAMEPLANE_THEMES_OFFICIAL_URL`, `GAMEPLANE_THEMES_OFFICIAL_THEMES` (comma list) and, when `GAMEPLANE_THEMES_OFFICIAL_VERIFY=true`, the keyed policy `GAMEPLANE_THEMES_OFFICIAL_COSIGN_KEY`, all set by the chart from `themes.officialSource` (OD-6). The URL, theme list, insecure flag and verify policy are chart-owned (a PUT keeps them; its allow globs and the enabled flag and refresh interval apply); a restart keeps the admin's enabled flag and refresh interval. A restart that changes the verify policy (a rotated signing key) marks and re-checks the source's entries as an admin policy edit does. An empty theme list indexes nothing.

**Tables (migration `common/028_theme_marketplace.sql`):** `theme_sources`, `theme_catalog_entries` (unique `(source_id, name)`, preview bytes as `BYTEA`/BLOB), `user_installed_themes` (a snapshot: tokens, sanitized CSS, version, digest; `source_id` set to NULL when its source is deleted, so the copy stays and reads as source removed), and `user_preferences.installed_theme_id`. Ids are generated in Go; there are no `REFERENCES`, so dependent rows are deleted or nulled in Go transactions (`DeleteThemeSource`, `DeleteInstalledTheme`, `DeleteUser` also deletes the user's installed themes).

**Audit:** `theme_source.create|update|delete|refresh` and `theme.install|update|remove`. Reads are not audited.

### DNS zone writes (spec 046)

Routes and payloads: `specs/046-dns-record-managers/contracts/rest-api.md`. Handlers in `api/internal/handlers/dns_zones.go` and `dns_zone_model.go`.

- **DNS layer off reads as 404.** The DNS CRDs ship with every install, but the chart grants the API its DNSZone rules only with `dns.enabled=true`. `writeDNSErr` therefore answers 404, like a missing CRD (OD-9), both for a `NoMatch` error and for a Kubernetes 403 whose details name `gameplane.local/dnszones` (`dnsZonesDenied`); the dashboard shows such a cluster as "not enabled". A 403 on any other resource (Secrets, DNSRecordSets) keeps its 403.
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
  - DELETE `:capture` (delete, future Phase 2 task) — recorded before response
  
- **RECOMMENDED (product decision, not FR-006-mandated):** GET `:captures` (list) audit is recommended but not required by FR-006

- **NOT REQUIRED:** GET `:capture` (get-status) audit is not required by FR-006 and no handler-side write is performed for this endpoint

**Audit implementation pattern** (api/internal/audit/audit.go and api/internal/handlers/capture.go):

- **Synchronous writes:** All capture handlers call `Auditor.WriteSync(ctx, method, path, target, reason, status)` directly before writing the HTTP response body to the client
- **Signature:** `WriteSync(ctx context.Context, method, path, target, reason string, status int) error` (api/internal/audit/audit.go:884)
- **Timing:** The audit row is inserted into the database **before WriteHeader is called**, so if the audit write fails, the handler returns HTTP 500 (internal error) without sending the response body — **a failed audit write fails the entire capture operation (FR-006)**
- **Error handling:** WriteSync returns an error if the database write fails; the handler must check the return value and bail if it's non-nil. This is enforced by a helper method `auditWriteOrFail` in capture.go, which returns false on write failure (the handler then returns 500 without proceeding)
- **One row per request:** after a successful WriteSync, `auditWriteOrFail` calls `audit.MarkRecorded(ctx)`, which makes the global `audit.Middleware` skip its generic row for that request, so each capture mutation is audited once (the explicit row also carries `reason` and the composite `target`). If WriteSync fails the flag stays unset and the middleware row is written as a fallback

**Audit reason field** (migration 007_audit_reason.sql and audit.go):

- **Column:** `audit_events.reason` (nullable TEXT, added by migration 007_audit_reason.sql, api/internal/db/migrations/)
- **Purpose:** Structured, machine-readable reason codes for operations that need fault reporting beyond HTTP status — e.g., capture start may fail with reasons "server_not_found", "capture_not_enabled", "invalid_filter", "invalid_duration", "invalid_size", "capture_in_progress", "ttl_exceeded", "create_failed", or "" on success
- **Hash chain compatibility** (api/internal/audit/audit.go:330-356):
  - The `reason` field **participates in the hash chain ONLY when non-empty** (api/internal/audit/audit.go computeHash function, starting at line 403)
  - Pre-migration rows (written before 007_audit_reason.sql shipped) have NULL/empty reason and were hashed without a reason field; their stored hash remains valid and is verified bit-for-bit
  - Post-migration rows with non-empty reason include it in their content hash; two rows differing only in reason hash differently
  - The Verify function (api/internal/audit/audit.go:552) correctly reconstructs this at each row: pre-migration rows are hashed without reason (as originally computed), post-migration rows with non-empty reason include it
  - This preserves backward compatibility: the hash chain is never invalidated by the migration, and pre-existing audit rows remain verifiable

**Fan-out to external sinks:**

- WriteSync passes the reason field to all configured external sinks (webhook, S3, stdout) via the Event struct (the Event type, api/internal/audit/audit.go:1018, and the webhook payload at line 186), enabling external audit systems to capture structured failure reasons alongside the HTTP status code

**Captures:manage permission model** (api/internal/rbac/ and api/internal/db/migrations/):

- **Permission key:** `captures:manage` (defined in api/internal/rbac/catalog.go:75, namespaced)
- **Label:** "Enable, start, stop, download, and delete packet captures"
- **Seeding:** Only the **admin role** has this permission, via the wildcard admin permission `*` (admin holds `perm: "*"` in 003_roles.sql:44, which covers all permissions including captures:manage)
- **Migration 008 (008_captures_rbac.sql):** This migration deliberately does NOT explicitly INSERT captures:manage into role_permissions for the admin role, because admin's permission set must remain exactly `['*']` as verified by the test TestRoles_ListIncludesBuiltins
- **Grantability:** captures:manage is a normal catalog permission that *could technically* be granted to custom roles via the roles API (it has no structural restriction like the `*` wildcard does). However, the default seeding keeps it admin-only; future phases may decide to allow operator or custom-role grantability (T012 in research.md left that as an open decision)
- **Ownership fallback limitation:** The owner/collaborator fallback in rbac.go (around lines 147-170) is explicitly restricted to `servers:read`, `servers:write`, and `servers:console` permissions. Even a GameServer owner without the `captures:manage` permission will get HTTP 403 Forbidden on all capture endpoints

**RBAC rule-table ordering (critical security constraint)**:

- **Constraint:** All ten capture permission rows in `api/internal/rbac/rbac.go` (lines 340-349, including `:capture-node-enable` and `:capture-node-disable`) MUST precede the `servers:read` rule (line 353) and the `servers:write` catch-all rule (line 354)
- **Why it matters:** Path matching is done on the first segment, stripped of any verb suffix ("servers"). So `/servers/{name}:capture-start` matches segment "servers" just like `/servers/{name}` (ordinary CRUD). An unordered insertion of capture rules after the `servers:write` catch-all (which the operator role holds via 003_roles.sql:48) would silently grant all 10 capture endpoints to the operator role, **breaking the security requirement that only admin has capture permissions (FR-005/SC-005) with no test failure, no log line, no observable error — just silent escalation**
- **What breaks if reordered:**
  - Any HTTP verb on any path matching `/servers/{name}:capture-*` would resolve to `servers:write` permission instead of `captures:manage`
  - The operator role holds `servers:write`, so operators would gain full capture access, undermining admin-only isolation
  - Capture audit entries would still flow through the audit middleware, but the RBAC denial that should have fired never happens
  - No CI test currently detects this regression
- **Regression test guards** (api/internal/handlers/capture_test.go and rbac_test.go):
  - Test TestCapture_OnlyAdminCanAccess (or similar) verifies that operator role gets 403 on the 8 server capture endpoints; `:capture-node-enable` and `:capture-node-disable` are not yet in that matrix or in `TestCaptures_RuleOrdering`
  - Test TestRBACRuleOrdering (or similar) validates that capture rules appear before servers:write in the rule table (structural assertion on rule slice ordering)
  - These tests prevent accidental reordering in future edits

**Security & invariants:**

- **Asymmetry clarity:** Enable is live and restart-free. Disable is similarly live but not truly "off"  — the container remains in the pod until recreation. Spec.md documents this precisely; dashboa will surface it to users (e.g., "Capture disabled but sidecar remains until pod restart").
- **RBAC ordering (critical):** All 10 capture permission rows in `api/internal/rbac/rbac.go` (lines 340-349) MUST precede the `servers:read` rule and the `servers:write` catch-all. Path matching is done on segment "servers" (via chi's `{name}` segment stripping), so a /servers/{name}:verb verb routes as "servers" segment. An unordered insertion after servers:write would silently grant capture access to the operator role (which holds servers:write), breaking the security requirement that only admin has capture permissions (FR-005/SC-005). CI does not currently detect this regression; future edits must preserve order or add a structural test.
- **Concurrent capture limit (API + operator):** API enforces at creation time (rejects 409); operator enforces again at reconciliation time. Two independent gates prevent race conditions and eventual-consistency lag.
- **Sidecar authentication:** mTLS only; both client cert+key and server CA are passed from cmd/main.go to MountCapture and built into an http.Client. No sidecar auth tokens in URLs (SSRF risk), no secrets echoed in logs.

### RBAC roles (three built-in + custom)

Kubernetes authorizes the native panel's ServiceAccount separately from the user's Gameplane role. In local-only mode, `--remote-clusters=false` skips remote credential discovery, exposes only authorized local cluster discovery and omits remote registration and gateway-management routes. Native Helm grants and the upgrade contract are specified in [the Kubernetes permission matrix](../docs/native-rbac.md).

**Built-in roles:**
- **admin:** wildcard permission `*`; full access to all resources and config
- **operator:** read/write servers, backups, schedules, templates; read modules, destinations, cluster, roles (modules install/upgrade/uninstall requires `modules:manage`, seeded only to admin — see `api/internal/db/migrations/sqlite/003_roles.sql`)
- **viewer:** read-only across servers, backups, schedules, templates, modules, destinations, cluster, roles

**Permissions (granular, per resource and action):**
```
servers:read, servers:write, servers:console (namespaced)
backups:read, backups:write, backups:restore (namespaced)
schedules:read, schedules:write (namespaced)
templates:read, templates:write (cluster-scoped)
modules:read, modules:manage (cluster-scoped)
destinations:read, destinations:manage (namespaced)
captures:manage (namespaced)
cluster:read (selected-cluster inventory), cluster:manage (control-plane)
users:read, users:manage (cluster-scoped)
roles:read, roles:manage (cluster-scoped)
audit:read, config:read, config:manage (cluster-scoped)
```

**Network capture permissions:**
- `captures:manage` — enables, starts, stops, downloads, and (future) deletes packet captures (namespaced, scoped to GameServer within namespace)
  - Required for all 7 implemented capture endpoints (`:capture-enable`, `:capture-disable`, `:capture-start`, `:capture-stop`, `:captures`, `:capture`, `:capture-file`)
  - Future Phase 2 task: DELETE `:capture` endpoint for explicit capture deletion (8th rule, also gated by captures:manage)
  - Seeded to **admin role only** (migration 008 and admin's `*` wildcard; no explicit custom-role or operator-role grant)
  - RBAC rule table ordering: All 10 capture rules MUST precede the `servers:read` rule and the `servers:write` catch-all to prevent silent operator-role escalation (see invariant 12)

**Binding dimensions:**
- Per-user + per-role (many-to-many)
- Per-namespace (namespaced permissions; `*` = cluster-wide)
- Per-cluster (multi-cluster; `*` = all clusters, but typically scoped to specific cluster)

**Admin-only grants (`handlers/privileged_grants.go`):**
- `*`, `users:manage`, `roles:manage`, `config:manage` and `cluster:manage` are privileged permissions. Only a full administrator (role `admin`, or `*` held) may create a role holding one, add one to an existing role (permissions a role already holds may stay), or bind or assign a role that holds one. Otherwise the request gets `403 server.forbidden`.
- Deleting, updating, resetting the password of, or changing the bindings of an account that holds a privileged permission is admin-only too. A caller changing their own account is exempt from this target check (the self-lockout guards still apply).
- `/admin/config/auth` and `/admin/auth` (identity providers) need `*`.
- A password reset bumps `users.session_epoch` and deletes the account's sessions, SFTP keys and SFTP password in one transaction; a session is valid only while its `session_epoch` equals the account's (migration 019).

**Owner/collaborator fallback:**
- Generic GameServer POST/PUT reserve annotations under `gameplane.local` and its subdomains for authorized API operations and controllers, except the editable `gameplane.local/description` and unused legacy `gameplane.local/grace-period-seconds` hints: POST strips protected supplied values before stamping the creator; PUT restores their live values, including omitted keys. This protects ownership, wipe/restart/wake requests, acknowledgements and lifecycle guards without restricting ordinary settings or other annotation domains. Dedicated lifecycle/ownership routes retain their existing authorization and confirmation checks.
- Setting, replacing or removing `spec.storage.dataSource` through GameServer POST/PUT requires both `servers:write` and `backups:restore` on the selected cluster and namespace. A new source must be a same-namespace, ready VolumeSnapshot controlled by a live successful Backup with the exact owner UID and matching snapshot ID; orphaned, foreign, replaced, deleting, unfinished and aborted captures are rejected. This also applies to clone. A durable abort marker on either object rejects late driver readiness even before the Backup status update. Unchanged sources do not block ordinary edits after the original snapshot expires. The Restore reconciler's direct creation path is unchanged.
- When namespace permission is denied and request targets a GameServer, check if caller is owner or collaborator
- Owner-only operations (`:transfer`, `:collaborators`, `:wipe-data`, bare DELETE) deny collaborators
- Owner-only operations need the server's owner or an admin (a role holding `*` in the resolved cluster and namespace), whatever namespace permission the caller holds: the namespace `servers:write` permission alone does not grant them, and a server with no owner annotation (for example one created with kubectl or GitOps) is admin-only for them. `rbac.Middleware` enforces the rule for all four; the `:transfer`, `:collaborators` and `:wipe-data` handlers repeat the check (`requireOwnerOrAdmin` in `handlers/ownership.go`). Those three handlers pin their merge patch to the `resourceVersion` the check read (`patchServerAsOwner`); on a 409 Conflict they re-read the server and repeat the check (a caller who lost ownership meanwhile gets 403), retrying up to three times before returning 409. Other server writes keep their namespace permission rules.
  - Tests: `TestMiddleware_OwnerOnlyOperationsNeedOwnerOrAdmin`, `TestMiddleware_ServerWithoutOwnerIsAdminOnlyForOwnerOnlyOperations`, `TestMiddleware_OtherServerWritesUnchangedForServersWriteHolders`, `TestMiddleware_OwnerOnlyOperationOnMissingServer`, `TestMiddleware_OwnerOnlyOperationWithoutFetcherFailsClosed` (`rbac/owner_only_test.go`); `TestOwnership_TransferRequiresOwnerOrAdmin`, `TestOwnership_SetCollaboratorsRequiresOwnerOrAdmin`, `TestLifecycle_WipeDataRequiresOwnerOrAdmin` (`handlers/owner_only_ops_test.go`); e2e `TestAPI_OwnerOnlyServerOperations_RequireOwnerOrAdmin` (bucket `api-mods`)
- Fetch GameServer from `?cluster=` (cluster-gated in middleware)

### Security overrides and security settings

- **Routes:** `GET /security-settings?cluster=<id>` (needs `config:read`) and `PUT /security-settings?cluster=<id>` (needs `config:manage`), in `handlers/security_settings.go`, mounted with `MountSecuritySettings(r, reg, auditor)`. The cluster is resolved with `resolveCluster`, as `/backup-destinations` does. Rule-table entries sit next to the `/admin/config` rules in `rbac/rbac.go`.
- **Setting store:** `allowRootOverrides` lives only in the ConfigMap `gameplane-security-settings` in the cluster's control-plane namespace. The home cluster uses `moduleConfigMapNS`. A remote cluster uses `Cluster.spec.controlPlaneNamespace` (default `gameplane`). The API reads and updates the ConfigMap by name through that cluster's registry client and never creates it. There is no config-table row and no start-up sync.
- **GET body:** `{"cluster", "allowRootOverrides", "present"}`. A missing ConfigMap reads as `allowRootOverrides: false, present: false`. Any other read error is 502.
- **PUT body:** `{"allowRootOverrides": bool}`. Empty body is 400 `server.empty_body`. Invalid JSON or a non-boolean value is 422. A missing ConfigMap is 409 `server.cluster.security_settings_missing` with no audit row. An unchanged value is 200 with no write and no audit row. A change writes the flip audit row (`target` `security/<cluster id>`, `reason` `allowRootOverrides:false->true` or the reverse) with `WriteSync` before the ConfigMap update. If the update fails, the API writes a `security_save_failed` row and returns 502. The PUT returns the GET body with `present: true`.
- **Override checks:** `handlers/security_overrides.go` (replacing `resources_security.go`) checks the `servers:security` permission field by field on `spec.security` for create, update and clone, and applies the root rule. A new or changed root value is refused with 403 `server.security.root_disabled` unless the request's own cluster ConfigMap reads exactly `"true"`. Any read error or other value is off. The rule reads no config store, so `MountResources` needs no `*db.Store`. Clone writes the override audit row through the optional variadic auditor of `MountLifecycle`.
- **Helm grant:** the API identity gets `get`, `update` and `patch` on that one ConfigMap by `resourceNames`. There is no `create` verb, because Kubernetes does not apply `resourceNames` to `create`. Remote chart grants use the same verbs in the registered namespace.

## Key invariants

1. **Operator-authoritative:** every mutating request goes through K8s API (Create/Patch/Delete on CRDs); API waits for operator to reconcile status
2. **Every mutating request audited:** audit middleware logs actor, method, path, target, status, IP to database + external sinks
3. **Three-role baseline RBAC:** admin/operator/viewer roles reproduce historical permission matrix exactly
4. **Multi-dimensional RBAC:** namespace + cluster + owner/collaborator dimensions; cluster gating prevents cross-cluster privilege escalation
5. **Append-only migrations:** database schema mutations are irreversible (migrations 001-028); no down-migrations
6. **Login rate limiting:** `/auth/login` is per-IP (burst 10, 5/min, `LoginLimiter`) plus a per-username throttle layered on top (burst 6, 3/min, `LoginUserLimiter` in `auth/ratelimit.go`, applied from `auth/local.go`), which a browser carrying a valid `gameplane_login_device` cookie for that username (set on a successful login, HMAC using a process-local SQLite key or a shared PostgreSQL key with a signed expiry) skips; the OIDC callback routes (`/auth/oidc/{provider}/callback`, legacy `/auth/oidc/callback`) are per-IP only (burst 10, 10/min via `OIDCCallbackLimiter`), no per-user dimension. Keys passed to `TokenBucket.check` (the request-budget path used by login, SFTP login and the other `requestBudget` callers) are hashed to a SHA-256 hex digest on both drivers, so the per-username bucket stays a fixed size whatever the username length. Each in-memory budget holds at most 100,000 buckets (`defaultMaxBuckets`); a new key at the cap evicts the least recently used bucket, which starts full if its key returns. `/metrics` exposes `gameplane_api_ratelimit_buckets{budget}` (buckets held) and `gameplane_api_ratelimit_bucket_evictions_total{budget}`. The per-IP limiter buckets (login, OIDC callback, share, MCP/SFTP token-fail, SFTP login) key on the IPv6 /64 prefix via `auth.LimiterSourceKey`; IPv4 (and IPv4-mapped) addresses stay per address, and audit records keep the full address.
7. **Audit hash-chain:** each audit_events row includes hash of previous row (prev_hash) + its own content hash (hash); detects DB-level UPDATE/DELETE tampering
8. **Audit pagination is bounded:** The `Auditor.Page(req, limit, before)` method clamps the untrusted `limit` parameter to a maximum of 500 entries (`MaxAuditPageSize`). Clamping occurs at both the API handler layer (api/internal/handlers/audit.go line 26) and the store layer (api/internal/audit/audit.go line 1037) so untrusted input is bounded at the earliest opportunity and again at use time. The allocated slice is always created with capacity within the bound (`make([]Event, 0, limit)` after clamping), guaranteeing that no untrusted client input can cause unbounded memory allocation regardless of how the limit value flows through the system.
9. **Session CSRF protection:** CSRF token paired with session token; validated on state-changing requests. The CSRF cookie is deliberately **not** `HttpOnly` — the SPA reads it via JS and echoes it back as the `X-Gameplane-CSRF` header (double-submit pattern); making it `HttpOnly` would break the protection it's providing. The session cookie itself stays `HttpOnly`. Cookie *clearing* (logout) always sends `HttpOnly` regardless of the original cookie, since a delete carries no value for a script to read and the browser matches the clear on Name/Domain/Path alone. This is why the `.golangci.yml` gosec G124 exclusion is scoped narrowly to `api/internal/auth/sessions.go`.
10. **Cluster-watch logging is privacy-preserving:** The `kube.Watch` goroutine logs cluster synchronization events using only the cluster name and error details, never secret material. While cluster credentials are held in memory and used to construct clients, logging never includes kubeconfig bytes, API tokens, or other sensitive data. The taint-source variable naming (`kubeconfigField` for field names like "kubeconfig") is distinct from the actual credential bytes flowing through the client, preserving clarity for future readers and static analysis.
11. **Secure error handling:** internal errors (DB failures, K8s API errors) logged in full; safe generic messages sent to clients
12. **Cluster dispatch validation:** `?cluster=` matched against registered Cluster CRDs via registry; unknown cluster is a 400
13. **WebSocket/HTTP proxy path validation:** `api/internal/ws/dialer.go` takes the namespace and pod name from the request path before building the agent's upstream URL. Both are validated as DNS-1123 labels (`isDNS1123Label`) and rejected with a 400 before any URL is constructed — gosec's taint analysis doesn't model a custom validator as a sanitizer, hence the scoped G704 exclusion on that file.
14. **Capture rule-table ordering:** All 10 capture permission rows (POST `:capture-enable`, `:capture-node-enable`, `:capture-node-disable`, `:capture-disable`, `:capture-start`, `:capture-stop`; GET `:captures`, `:capture`, `:capture-file`; DELETE `:capture`) **MUST precede** the `servers:read` rule and the `servers:write` catch-all rule in `api/internal/rbac/rbac.go` (lines 340-349; `servers:read` at line 353, catch-all at line 354). Because all `/servers/{name}:verb` paths match the segment "servers" (chi's `{name}` segment strips the verb suffix), an unordered insertion after `servers:write` (which the operator role holds) would **silently grant all 10 capture endpoints to the operator role**, breaking the security requirement that only admin has capture permissions (FR-005/SC-005). This regression is a structural bug CI does not currently catch — moving the capture rules after servers:write is a one-line security break. Any future RBAC edits must preserve this order; consider a structural test to prevent silent reordering.
15. **Helm-seeded OIDC role mappings:** The "helm" provider is synthesized from CLI flags and the optional helmOverride overlay. No database migration carries the Helm seed; it lives only in flags. The helmOverride.roleMappings lives on the existing "auth" config row, per-role independently optional (key presence = overridden, absence = use Helm seed). Re-evaluated at login time so changes take effect without restart. Demotion guard prevents removing the last user able to manage users.
16. **Home-cluster-only routes:** Handlers built on the API's home-cluster client, and routes that reach agent or sidecar Services, serve the home cluster only and answer 501 not implemented (no cross-cluster agent yet) for a `?cluster=` naming any other registered cluster, so a permission granted on one cluster is never applied to another. The route list and its tests are under Authorization → Home-cluster-only routes.
17. **GameServer config passwords never leave the API in clear:** password-type `spec.config` values are replaced by a fixed marker in every response that carries a GameServer, through the single helper in `api/internal/handlers/config_redact.go`; a PUT that echoes the marker keeps the stored value. See Security considerations → GameServer config password redaction.

## Dependencies

**Internal (same workspace via go.work):**
- `github.com/GameplanePanel/gameplane/netguard` — dial-time address guard for outbound HTTP: mod-registry browse/search and the Steam name resolver use `IsPublic`; notification sinks use `IsAllowed`
- `github.com/GameplanePanel/gameplane/gameaction` — console-injection guard + command-template renderer

**External (go.mod):**
- `github.com/go-chi/chi/v5` v5.5.0 — HTTP router, middleware
- `github.com/coder/websocket` v1.8.16 — WebSocket upgrade + streaming
- `github.com/coreos/go-oidc/v3` v3.22.0 — OIDC provider discovery + token validation
- `github.com/go-jose/go-jose/v4` v4.1.9 — OIDC JWT parsing (transitive via go-oidc)
- `github.com/jackc/pgx/v5` v5.13.0 — PostgreSQL driver (build tag: postgres, experimental)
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

### Schema (migrations 001-014 detailed here; 015-028 in `migrations/common/`; 028 is described under "Theme marketplace")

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

Valid public share responses include `instanceName` from the panel’s general settings (default `gameplane`) and the optional `description` from the server’s `gameplane.local/description` annotation. The connection address uses the operator’s published, non-private endpoints. An advertised server hostname takes priority. Without a server override, a native DNS endpoint with a recorded Service address takes priority, including when a template hostname matches the load balancer’s ingress hostname. Other DNS names follow, then IP addresses. Tunnels take precedence among otherwise equivalent addresses. Each host keeps its endpoint’s port.

**Public share power policy:** `GET /shares/{token}` includes `manuallyStopped` (the server's explicit stop setting) and `canStart` (the link permits waking and the server is not manually stopped). The existing `status` remains the observed phase. `POST /shares/{token}/start` is wake-only: an authorized link to a manually stopped server returns 409 with the stable generic JSON body `{"error":"server stopped"}` without stamping a wake or changing `spec.suspend`. Idle-asleep servers still receive a conditional wake annotation and 202; the operator owns reconciliation. Invalid and view-only start requests retain the identical neutral 404 response.

**006_share_links.sql:** (unauthenticated server access tokens)
- The owner's list includes active, expired and revoked links belonging to the current GameServer. It omits links minted for an earlier server with the same name, using the same UID and legacy creation-time checks as public resolution.
- The server owner can send `PATCH /servers/{name}/shares/{id}` with a boolean `canStart` field to change an active link's wake permission. The response is 204. The update matches the cluster, namespace, server incarnation and link ID. Expired, revoked and unmatched links return 404. Everyone using the existing URL sees the new permission on their next request.
- Creates `share_links` table: signed, revocable tokens for unauthenticated access to a single GameServer's status and connection address, optionally with start capability
- Token never stored; only SHA-256 hash persisted and indexed for O(1) lookup
- Revocation (`DELETE /servers/{name}/shares/{id}`, `db.Store.RevokeShareLink`) matches the link's cluster, namespace, server name and id; no match returns `db.ErrShareLinkNotFound`, which the handler answers with 404
- Pre-existing; not part of the Phase 2 Foundational feature scope
- `created_by` has no foreign key on Postgres (the SQLite file's `ON DELETE CASCADE` never fires there), so a deleted user's links stay behind, revoked, on both drivers
- **revokedAt** field: The response to `POST /servers/{name}:shares` (create) and `GET /servers/{name}:shares` (list) includes a nullable `revokedAt` field: an RFC3339 string when the link was revoked, or JSON `null` while the link remains active.

**007_audit_reason.sql:** (Phase 2 Foundational: capture operation auditing)
- Adds nullable `reason TEXT` column to `audit_events`
- Used by synchronous audit writes (`Auditor.WriteSync`) to record machine-readable failure reasons for operations like network captures
- Existing rows retain NULL `reason`; the audit hash-chain boundary preserves backward compatibility (see below)

**008_captures_rbac.sql:** (Phase 2 Foundational: capture permissions)
- Does not insert `captures:manage` into `role_permissions`; the file only documents the decision (the `captures:manage` catalog entry lives in `api/internal/rbac/catalog.go`). Admin holds the permission through the `*` wildcard seeded in `003_roles.sql`; an explicit grant would break the `['*']` admin-set test
- Only admin role grants capture access in Phase 2 Foundational; future phases determine operator role grantability

**009_share_links_cluster.sql:** (multi-cluster share links)
- Adds `cluster TEXT NOT NULL DEFAULT 'local'` to `share_links`; binds a link to the cluster it was created on

**010_share_links_expiry_nullable.sql:** (configurable share link expiry, feature 017)
- Rebuilds `share_links` (create `_new`, copy, drop, rename — SQLite has no `ALTER COLUMN`) so `expires_at` is nullable; every existing non-null `expires_at` is copied verbatim, never recomputed
- NULL `expires_at` means "never expires"; `LookupShareLink`/`ListShareLinks` treat it as always-valid for expiry purposes (revocation is unaffected and still checked independently)
- Removes the previous fixed 90-day maximum lifetime (`MaxShareLinkExpiryDays`) from both the store (`CreateShareLink`) and the handler; the only remaining store-side check is that a non-nil `expiresAt` must be strictly in the future
- `POST /servers/{name}:shares` request body now carries exactly one of `expiresAt` (RFC3339 instant, client-computed) or `neverExpires: true`; a request with neither or both is rejected 400. The response's `expiresAt` is an RFC3339 string, or JSON `null` for a never-expiring link.
- `expiresIn` (a Go duration string) is **deprecated** and kept working for one release only: it is honored only when neither `expiresAt` nor `neverExpires` is present, and its 7-day default for an omitted/empty value applies only on this legacy path

**011_user_theme_preferences.sql:** (per-user theme customization, feature 016)
- Creates `user_preferences` (1:1 with `users`): base mode (`theme_type`), preset (`preset_id`), appearance mode, nullable custom colors (`custom_accent`/`custom_surface`), custom CSS overlay flag + sanitized text, `updated_at`; index `idx_user_preferences_user`
- Backfills every pre-existing user with the legacy preset (`preset_id = 'legacy'`, dark-preserving upgrade per FR-003); accounts created later default to pink via column defaults + `db.DefaultUserPreferences()`
- Retention rule (FR-012): the custom columns are nulled only by the reset endpoint, never by ordinary updates (see "User theme preferences" under External interface / contracts)

**012_account_removal_cleanup.sql:** (account removal cleanup)
- One-off pass that deletes `oidc_links`, `user_preferences`, `sessions`, `api_tokens` and `user_role_bindings` rows whose user no longer exists, and revokes (sets `revoked_at`, RFC3339 UTC) active `share_links` whose creator no longer exists. Clears rows left by user deletes made before `db.Store.DeleteUser` removed them explicitly; forward-only, so a rollback needs the pre-upgrade DB snapshot

**013_share_links_server_uid.sql:** (share link UID binding; first shared migration in `migrations/common/`)
- Adds `server_uid TEXT NOT NULL DEFAULT ''` to `share_links`; portable, runs unchanged on SQLite and PostgreSQL. Existing rows get `''` (legacy links, validated by creationTimestamp only); no backfill
- New links store the GameServer `metadata.uid`; public share handlers require the live UID to equal it when non-empty (see "Share links are bound to the GameServer incarnation")

**014_sessions_digest_reset.sql:** (session digest storage)
- `DELETE FROM sessions` once. Sessions switched to storing a SHA-256 digest of the cookie value (`auth.sessionDigest`); pre-existing rows hold raw values and are deliberately invalidated, so every user signs in again once after upgrade. Numbered 014 because 013 is used by another shared migration. The runner applies pending files in version (filename) order and skips recorded ones, so 013 and 014 pending together run 013 first; a 013 added after 014 was recorded on an earlier startup still runs on the next startup, after it. Forward-only: a rollback to a pre-digest binary also invalidates digest-era sessions.

**022_user_role_source.sql:** (spec 034, SSO role rules; numbered 022 because 020 and 021 are used by the API runtime and notification claim migrations)
- `ALTER TABLE users ADD COLUMN role_source TEXT NOT NULL DEFAULT 'manual'`, then `UPDATE users SET role_source = 'sso' WHERE id IN (SELECT user_id FROM oidc_links)`. Portable SQL. No role changes during the upgrade; SSO-linked users start as `sso`, all others as `manual`. Values and their meaning are in "SSO role rules and role source" under the OIDC section.

Foreign keys are enforced only on Postgres (modernc-sqlite runs with FK OFF); the API layer is authoritative and deletes dependent rows itself, so the Postgres cascades never change the outcome. The one exception is `share_links.created_by`: the Postgres schema declares it as a plain column with no foreign key, so deleting a user keeps that user's share links (revoked) in the audit trail on both drivers, instead of cascading them away.

## Security considerations

### Authentication
- **Local:** argon2id (Argon2id13, m=64MiB, t=3, p=2) with per-user random salt; ~200ms per check; operations are bounded by a 1-slot weighted semaphore (`argonConcurrency`) that honours request context, so client disconnects abort pending argon2 operations and prevent stalling under concurrent login attempts. At most 64 callers (`maxArgonWaiters`) queue for the slot; beyond that the operation fails fast with `ErrPasswordBusy`, and `/auth/login` and the SFTP login answer 503 `server.generic.503` with `Retry-After: 5` (identical for known and unknown usernames, no failed-login audit row). The lazily computed dummy hash bypasses that cap. Each operation allocates a 64 MiB block that is garbage on return, so at startup `api/cmd/memlimit.go` also sets the Go soft memory limit to 80% of the cgroup memory limit (256Mi chart default -> ~204 MiB) unless `GOMEMLIMIT` is set, making the GC reclaim those blocks before a burst of concurrent failed logins can OOM-kill the container
- **OIDC:** `coreos/go-oidc/v3` discovery + `go-jose/v4` JWT validation; claims mapping (email, groups, roles). Groups map to roles through an ordered rule list (first match wins, any role, built-in or custom); each user carries a role source (`sso`, `sso_pending`, `manual`) so a role set by hand is kept at sign-in. See "SSO role rules and role source" under "OIDC role mapping" above.
- **Sessions:** cryptographically random token + paired CSRF token; only the SHA-256 digest (hex) of the token is persisted (the cookie carries the raw value, so a database copy cannot be replayed as a cookie; lookup, logout and cleanup hash the presented value first); DB-only persistence (no in-memory store), 12-hour TTL from creation, garbage-collected on an interval (`SessionStore.StartGC`)
- **Open streams:** every streaming request (`isStreamingRequest` in `api/cmd/main.go`: WebSocket console, PTY and log routes, the `/events` SSE feed, and the file, log, capture, backup archive and audit export transfers) is wrapped by `RevalidateStreams` (`revalidateStreams` in `api/cmd/main.go`) on SQLite and PostgreSQL alike. Every 5 s (`streamRecheckInterval`) the session cookie (or the SFTP session token) is looked up again and the server grant bound by the RBAC middleware is fetched again. Logout, expiry, a session epoch change (password reset, disabled account), a changed role or permission set, a removed owner or collaborator grant, or a replaced server cancel the request context, which closes the stream. A check that cannot be completed (database or cluster unreachable for a whole interval) also closes it. Tests: `api/cmd/stream_revocation_test.go` (both drivers), `internal/rbac/stream_grant_test.go`.
- **Request body deadline:** `bodyReadDeadline` (`api/cmd/body_deadline.go`) sets the connection read deadline for every request with a body, because `http.Server.ReadTimeout` would cut large uploads. Ordinary requests have 60 s for the whole body; large transfers (`isLargeTransferPath`) have 60 s between reads, renewed on each read, with no limit on the total time. The deadline is cleared when the body is fully read, so it never cancels a handler that is still working. Keep-alive connections with no request are closed after 2 minutes (`IdleTimeout`). The dashboard's nginx sets the same 60 s `client_header_timeout` and `client_body_timeout` in front of the API.
- **CSRF cookie is JS-readable by design:** unlike the session cookie (`HttpOnly`), the CSRF cookie is set `HttpOnly: false` so the SPA can read its value and echo it back as `X-Gameplane-CSRF` on mutating requests — the standard double-submit pattern (see `docs/security.md`). Logout's cookie-clear always sends `HttpOnly: true` regardless, since a MaxAge<0 delete carries no value and the browser matches it on Name/Domain/Path alone.
- **Bootstrap:** `bootstrap-admin` subcommand hashes password same way as API
- **Client IP:** `auth.ClientIPFromTrustedProxies` (`internal/auth/clientip.go`) records the client IP that the rate limiters and audit key on. A TCP peer outside `--trusted-proxies` is the client and its `X-Forwarded-For` is ignored. Behind a trusted peer the header is read right to left up to the first address outside the list, or to the leftmost address when every hop is trusted; an entry that isn't an IP address ends the walk at the last address reached. An empty list makes the peer the client. Tests: `internal/auth/clientip_test.go`. The per-IP limiter buckets (login, OIDC callback, share, MCP/SFTP token-fail, SFTP login) key on the IPv6 /64 prefix via `auth.LimiterSourceKey`; IPv4 (and IPv4-mapped) addresses stay per address, and audit records keep the full address.
- **Login audit attribution:** a successful local login records the signed-in username as the audit actor (`SetActor` in `internal/auth/local.go`), so the `/auth/login` audit row names who signed in; a failed login stays anonymous. Tests: `TestLogin_Success_AttributesAuditActor`, `TestLogin_WrongPassword_LeavesAuditActorAnonymous` (`internal/auth/local_test.go`).
- **Personal MCP tokens (spec 037):** a `gpmcp_` bearer token authenticates as its owner (`internal/auth/mcptokens.go`). `MCPTokenGuard` accepts it only for `GET`/`HEAD` without an `Upgrade` header on the anchored patterns in `MCPTokenRoutes` (minus `mcpTokenExcluded`, `/modules/catalog`), and answers 403 for anything else; the normal RBAC middleware then applies the owner's roles, namespace and cluster grants, so a token never reads more than its user. The list covers the CRD, pod, event and log reads, plus the reads behind the mcp-server panel-only tools: `/servers/{name}/{status,capabilities,access,template,mods,mods/updates,players[/banned|operators|whitelist],logs/history,logs/pod/history}`, `/servers/{name}:captures`, `/cluster[/info|/stats]`, `/fleet/{inventory,placements}`, `/backup-destinations[/{name}]`, `/dns/zones[/{name}[/records]]`, `/admin/audit[/verify]`, `/admin/installation`, `/roles[/permissions]`, `/users`, `/users/{id}/bindings`. Deliberately excluded: server files (a GET can start a file pod), `/servers/{name}/modpack` (a GET adopts a legacy modpack into the spec), `:capture`/`:capture-file`, tunnel credentials, log, backup and audit downloads/exports, MCP token and SFTP credential routes, the registry key share, `/events` and websockets. Tests: `TestMCPTokenGuard_AllowsReadRoutes`, `TestMCPTokenGuard_RefusesOtherRequests`, `TestMCPTokenGuard_AllowsPanelToolRoutes`, `TestMCPTokenGuard_RefusesRoutesNextToPanelToolRoutes`.

### Authorization
- **RBAC middleware:** intercepts all protected routes; namespace + cluster gating
- **Owner/collaborator fallback:** fallback only when RBAC denies AND GameServer is explicitly named; fail-closed on malformed paths
- **Cluster dispatch validation:** `?cluster=` against registry; unknown cluster is a 400 (malformed request, not 403 forbidden)
- **Inventory authorization and discovery:** inventory routes authorize the selected cluster before looking up its registration, so an unauthorized selection returns 403 without probing Kubernetes. GET `/clusters` accepts authenticated callers and filters persisted registrations: cluster-wide inventory readers and namespace server readers discover their own targets; existing user/cluster managers can discover registration metadata for administration. Each entry reports `canViewInventory` from the selected-cluster grant, independently of discovery permission. Detailed version/health text is omitted for discovery-only callers, and disconnected registrations remain visible with an unavailable status. No discovery path grants inventory or server permissions.
- **Selected-cluster mod operations:** production uses `MountRegistryWithRegistry` and `MountModIDsWithRegistry`. Registry providers/search/versions/modpack dependencies and GET/PUT `/servers/{name}/mods/ids` resolve the selected server and template, validating any owner/collaborator UID grant before provider access. POST `/servers/{name}/modpack` and mod-ID updates retain UID/resourceVersion and write only that cluster. Update conflicts receive bounded, context-aware retries for status changes on the same UID with unchanged spec and owner/collaborator grants; concurrent configuration or ownership edits retain HTTP 409. Provider engines and credentials remain centrally configured. Legacy bare-client mounts keep their remote refusal.
- **Selected-cluster capture files:** GET `/servers/{name}:capture-file` and file cleanup during DELETE `:capture` use the private gateway for remote targets. Both server and capture UIDs are checked at the gateway and sidecar. Remote deletion accepts only a 204 bound cleanup acknowledgement or a 410 confirming both identity and PCAP absence before UID-guarded record deletion; ambiguous errors retain the record for retry. Cleanup may be skipped only for Completed captures with current-generation SidecarStopped=True, reason never_started, and no recorded gameplane.local/capture-pod-uid annotation, after validating server ownership. Pending/Running captures still require stop first; Failed phase or missing completion time is not absence proof. Existing local transport and cleanup behavior remain supported. Capture permissions and synchronous audit requirements do not change. Missing/old gateways fail closed, with no local fallback.
- **Server capabilities:** GET `/servers/{name}/capabilities` requires the normal target-scoped server read permission and returns the exact target plus `capture.enabled`, `capture.files` and `capture.state`. Local enablement uses central configuration; remote enablement comes from the authenticated selected gateway. States are `ready`, `unsupported` or `unavailable`. Capabilities describe transport support and never grant capture permission.
- **Central administration:** cluster node-join/kubeconfig, users, provider credentials, module catalog and installation management remain central administrative operations. `TestHomeClientMounts_ServeHomeClusterOnly` and `TestHomeClientMounts_MatchMain` retain their local-client boundary checks. Remote routing, identity and isolation tests cover the registry-backed mounts separately.
- **File selection archives:** GET `/servers/{name}/files/archive` returns an attachment; POST creates a ZIP on the server. Both proxy repeated `path` parameters, preserve agent errors and honor the selected cluster and namespace. File manager requests can carry `X-Gameplane-Server-UID`; direct browser downloads can supply `expectedUID` in the query. The API rejects a mismatch with 409 before contacting the agent.
- **Gateway-enabled agent routes:** the production mount enables selected-cluster RCON, game-file logs/downloads, files, players, status and agent-based mods through the optional gateway. RCON module actions use that gateway; stdin actions, Pod logs and PTY attach use the selected Kubernetes client. GET `/servers/{name}/mods/updates` uses `MountModUpdatesWithRegistry` so its template and agent reads target the same selected cluster. Consumers mounted without the remote resolver retain the legacy 501 guard; missing or invalid gateway configuration fails closed rather than using a local agent. Tests: `TestModUpdatesRoutesAgentAndTemplateToRemoteCluster`, `TestModUpdatesRemoteCannotUseLocalOnlyAgent` and `ws/gateway_client_test.go` cover remote routing and fail-closed behavior.

### Custom game version (spec 050)
- GameServer create, update and clone (`validateAndProtectGameServer` → `validateCustomVersion` in `handlers/custom_version.go`) check `spec.customVersion {version, loader}` against the server's effective template's `spec.customVersion` rule through the shared `gameversion` module: both `spec.version` and `spec.customVersion` → 400 `server.custom_version.both_set`; no rule (or a broken one) → `server.custom_version.not_supported`; pattern → `server.custom_version.invalid`; loader → `server.custom_version.unknown_loader`; no covering image range → `server.custom_version.no_image`; a template read failure → 503. An unchanged selection is not checked again. Changing it needs only the write permission that changing `spec.version` needs; `spec.image` stays admin-only.

### Server log history

`GET /servers/{name}/logs/history` reads the configured game file using the existing local or remote agent transport. `GET /servers/{name}/logs/pod/history` uses the selected Kubernetes client. Both require the same server read permission as live logs and return `text` plus an optional opaque `before` cursor. Pass the cursor to read an earlier page. Pod pages identify the source container and continue into completed init containers in reverse startup order. The API checks the pod and container identity around each read and returns 409 when the recorded boundary is stale or ambiguous. Pod reads are capped at 1 MiB plus one sentinel byte per attempt, with an initial tail, up to four shorter tails for dense output and one timestamp fallback; each output page contains at most 100 lines and 64 KiB of text. `limited` identifies clipped records or an exhausted lookback window.

### GameServer config password redaction
- Every covered response omits `metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"]`: this historical manifest can contain passwords absent from the current config or template. Omission applies even when current config is absent, empty, or malformed; stored Kubernetes metadata and other annotations remain unchanged.
`GameServer.spec.config` stores wizard values in clear, including those of `type: password` fields in the template's `configSchema`. Anyone holding `servers:read` (or the owner/collaborator fallback) could therefore read every password. The API now redacts them; implementation and tests are in `api/internal/handlers/config_redact.go` and `config_redact_test.go`.
- **Effective template.** `GET /servers/{name}/template` reads the server's verified, admitted snapshot or the installed template before its first pin. It requires read access to the exact server. A caller without cluster-wide `templates:read` on the target cluster must be the server's owner or a collaborator on it (#1063), so the dashboard can show that server's template-driven tabs; anyone else still needs `templates:read`.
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
- **Hash-chain:** prev_hash + hash computed at insert time; Verify tool detects tampering
- **Retention:** optional daily prune (--audit-retention-days). With `--audit-retention-keep-undelivered` (env `GAMEPLANE_AUDIT_RETENTION_KEEP_UNDELIVERED`, chart `api.audit.retentionKeepUndelivered`, off by default) and a durable webhook or S3 sink, a sweep deletes only rows at or below the delivery position of every durable sink (`audit.webhook.cursor` and `audit.s3.cursor` `lastID`); older undelivered rows stay until delivered or skipped and are counted as `result="retained"` instead of `dropped` on `gameplane_audit_webhook_events_total` or `gameplane_audit_s3_events_total`. Without a durable sink the option changes nothing.
- **Database stalls.** One insert or prune runs per API process. Up to 16 callers can wait for 250 ms. Excess callers fail immediately. Connection acquisition, SQL and commit share a 2 s budget for an insert or 30 s for a retention sweep. The PostgreSQL pool allows 16 connections per store and bounds connection attempts to 5 s.
- **Request outcomes.** Required capture audit writes honor request cancellation and deadlines and return a generic HTTP 500 on failure. Post-handler middleware keeps the completed mutation's response and still forwards to configured mirrors. It can record a disconnected client up to the original deadline. OIDC role changes and configuration writes retain their committed outcome. A mutating request whose handler panics is still recorded, with status 500. A generic per-request record that gets no turn on the audit writer within 250 ms is kept in memory (up to 1024 records, `api/internal/audit/late_writes.go`) and written as soon as the writer is free; shutdown waits for these writes inside its 10 s window. `WriteSync` records are not deferred and still fail the request. An attempt that reached the database and failed or timed out there leaves a gap and is never replayed. The next successful append continues the persisted chain and a later sweep can retry retention.
- **Observability.** `gameplane_audit_store_operations_total{operation,result}` counts insert and prune outcomes as `committed`, `rejected`, `timeout`, `canceled`, `failed` or `deferred`. A record kept for a late write counts as `deferred`, then as `committed` once written. Failure logs contain the operation and result only. A timeout during commit can leave the caller uncertain whether PostgreSQL committed the transaction.
- **Webhook delivery (durable).** The API runs the webhook sink from `NewDurableWebhookSink`: the audit table is the outbox. The sink keeps a delivery position under config key `audit.webhook.cursor` (`lastID`, `holder`, `leaseUntil`) and sends rows past it in id order, 100 per pass, woken by each committed insert and by a 5 s poll. An event answered with 400 or 413 is skipped only once the receiver accepts a later event, which proves the refusal is about that one event: it is logged at error level, counted as `gameplane_audit_webhook_events_total{result="rejected"}`, and the position moves past it. While the receiver refuses everything, nothing is skipped: events wait in the audit table, each try counts as `failed`, and the API logs an error and retries with backoff. After 10 refused events in a row the API also tries the newest waiting event once, so a long run of unacceptable events cannot block delivery for good. A refused event can therefore be sent once more before it is skipped, and the newest event can arrive twice. Every other failed attempt (connection error or any other non-2xx) is retried with backoff from 1 s to 30 s until it succeeds; later rows wait behind it. The sink does not follow 301, 302 or 303 redirects, which would turn the POST into a GET without the event: they count as failed tries. 307 and 308 are followed. The position is created in the transaction of the first insert after the sink is enabled, so enabling it does not replay stored history; a sink that was disabled and enabled again resumes where it stopped. Delivery is at-least-once: the payload carries the row `id` and chain `hash`, and the same hash is sent as the `Idempotency-Key` header, so a receiver can drop a repeat. With several API replicas one holds a 90 s lease on the position (renewed on every attempt, released on shutdown) and the others stay idle; every position write is a compare-and-swap on the stored value. Rows a retention sweep deletes before delivery are added to `gameplane_audit_webhook_events_total{result="dropped"}`. An event whose database insert failed has no row: the API keeps it in memory and retries it until the receiver accepts it, for as long as the process lives (it is lost on restart), without `id` or `hash`. Only a 400 or 413 answer drops it (`rejected`).
- **S3 delivery (durable).** The API runs the S3 sink from `NewDurableS3Sink`: the audit table is the outbox. The sink keeps a delivery position under config key `audit.s3.cursor` and uploads rows past it in id order as one NDJSON object, when 100 events wait, at 1 MiB, or every 5 s. A failed upload is retried with backoff from 1 s to 30 s until it succeeds; later rows wait behind it, nothing is skipped, and each failed attempt adds the batch size to `gameplane_audit_s3_events_total{result="failed"}`. The position is created in the transaction of the first insert after the sink is enabled, so enabling it for the first time does not upload stored history; a position left by an earlier run is kept, so a sink turned on again also uploads the rows stored while it was off. With several API replicas one holds a 90 s lease on the position and the others do not upload. The object key is `<prefix>/<YYYY>/<MM>/<DD>/<HHMMSS>-<firstID>-<lastID>-<count>.ndjson` (date and time of the first event, UTC; the count tells a batch from a smaller one with the same first and last row). Delivery is at-least-once: the same batch overwrites its object, but after a crash between an upload and the position update the same events can be in two objects, so each line carries the row `id` and chain `hash`. Rows a retention sweep deletes before delivery are added to `result="dropped"`. An event whose database insert failed has no row: it is sent from memory, best effort (3 tries), and counts as `result="dropped"` when S3 refuses it. On shutdown the API makes one last upload attempt (about 2 s); the rest goes out after the next start.
- **Webhook sink context threading:** `WebhookSink.Start` runs the delivery worker until its context is cancelled; on cancellation it calls `drain`, which best-effort-ships whatever's still buffered within a short (2s) deadline so a wedged endpoint can't stall process exit. Both `drain` and the normal per-event `post` path detach from the worker's context via `context.WithoutCancel` before making the HTTP call — the `Start` select loop can still pick a buffered event right after cancellation, and a cancelled context would fail that delivery even though the event could still be shipped. Because `WithoutCancel` strips the deadline along with the cancellation, `post` re-applies the caller's own deadline (if any) onto the detached context, so `drain`'s 2s budget survives the trip through `post` instead of being silently discarded.

### Audit Reason field (Phase 2 Foundational)

- **Column:** `audit_events.reason` (nullable TEXT, added by migration `007_audit_reason.sql`)
- **Purpose:** Machine-readable failure reason for operations that need structured fault reporting beyond HTTP status codes (e.g., network capture start/stop operations)
- **Middleware (generic requests):** Always passes empty string `""` as reason, so pre-migration rows have NULL reason
- **Synchronous writes (handler-direct):** Routes that need immediate audit writes before sending the response call `Auditor.WriteSync(ctx, method, path, target, reason, status)` directly, providing the reason
  - Method signature: `WriteSync(ctx context.Context, method, path, target, reason string, status int) error`
  - Extracts actor from context (set by auth middleware)
  - Extracts client IP from context (set by the `auth.ClientIPFromTrustedProxies` middleware)
  - Generates RFC3339 timestamp
  - Returns error if DB write fails. Most synchronous callers treat this as **non-fatal** (log it, don't fail the request — e.g. `config.go`'s role-mapping override/reset audit). The network capture handlers are the deliberate exception (FR-006): they check the return value via `auditWriteOrFail` and bail with 500 without proceeding, so a failed audit write does fail those operations (see "Network capture endpoints" above and `WriteSync` at capture.go)
  - Fan-outs to external sinks (webhook, S3, stdout) with reason included
- **Hash-chain boundary (backward compatibility):** The `reason` field is included in the canonical hash **only when non-empty**. This preserves the hash computation of pre-migration rows (which have NULL/empty reason) bit-for-bit identical. A post-migration row with a non-empty reason hashes differently, providing integrity protection. Rows differing only in reason will hash differently; Verify still walks the chain correctly across both pre- and post-migration rows.

### Outbound safety
- **https only for URLs that carry credentials:** OIDC issuers (`auth.NewOIDCWithPolicy`, the dashboard validator, and every request through `oidcHTTPClient = netguard.HTTPSClient`), notification sinks (`sinkSecretData`, `notify.New`'s `netguard.HTTPSClient` and the check in `sendHTTPHeaders`), remote kubeconfig servers (`internal/kubeconfig`) and the S3 audit endpoint (`audit.NewS3Sink` refuses `Insecure`; `--audit-s3-insecure` only disables the sink with an error) refuse plain `http://` via `netguard.RequireHTTPS`, with no opt-in. Stored values are refused when used, never rewritten (docs/security.md, "URLs that carry credentials"). Extra CA roots come from `SSL_CERT_DIR`, set by the chart's `api.trustedCA`.
- **netguard dial guard:** mod-registry browse/search (`api/internal/registry`) shares one client built with `netguard.HTTPClient(…, netguard.IsPublic)`, so every registry fetch, redirects included, connects only to a globally routable address and never through a proxy from the pod environment. Notification sinks use the permissive `netguard.IsAllowed` policy, so self-hosted endpoints on private addresses stay reachable.
- **mTLS to agent:** client cert + key validate console operations
- **Agent proxy URL construction:** `api/internal/ws/dialer.go`'s ws and http proxy handlers validate the namespace and pod name taken off the request path, then pass the target to the shared agent transport. In both handlers the namespace and pod name are validated as DNS-1123 labels via `isDNS1123Label` first, and a request with an invalid namespace or pod name is rejected with `400 Bad Request` before any URL is built. Both proxy paths then hand the validated target to the shared agent transport in `api/internal/ws/transport.go`, which assembles the URL with `url.URL` from a fixed scheme and the registered agent path; no string concatenation builds the upstream URL. The load-bearing safety property, validation before URL construction, holds for both paths.

### Backup archives (spec 041)
The API is a gateway for these routes (core rule 10): it creates a `BackupExport` or upload `Restore` and streams bytes to or from the operator-managed worker. Every route is mounted by `MountBackupArchives` (`api/internal/handlers/backup_archives.go`, upload and confirm in `backup_archives_upload.go`).
- **Download** `GET /backups/{name}:download`, permission `backups:read` (RBAC maps GET on `backups`):
  - 409 `server.backup.download.not_ready` unless the Backup is Succeeded; 400 `server.backup.download.snapshot_strategy` for `volume-snapshot`.
  - 429 `server.backup.download.busy` when the namespace already has `--backups-max-concurrent-exports` active BackupExports (Helm `backups.maxConcurrentExports`, default 3). Each API replica counts and creates one export at a time per cluster and namespace, so parallel requests cannot pass the count together; with several replicas the limit can be exceeded by at most one export per extra replica.
  - Creates a BackupExport, waits up to 120 s for Ready (504 `server.backup.download.start_timeout` on timeout, the export is deleted), then answers 200 with `Content-Type` `application/gzip` or `application/zip`, an attachment filename `<server>-<backup completion time, UTC, yyyyMMdd-HHmmss>.<ext>`, and `X-Gameplane-Estimated-Bytes` when the size is known. No `Content-Length` is sent.
  - The body is streamed from the worker. A worker error after the first byte aborts the connection, so the client never sees a clean end of a truncated archive. Worker errors before the first byte are 502 `server.backup.download.failed`.
  - The BackupExport is deleted when the request ends. Download routes are exempt from the 60 s app timeout (`api/cmd/main.go`, `/backups/*:download`).
  - Remote clusters: the same steps run in the cluster gateway, which the panel forwards to with a `BackupExportTarget` (`api/internal/gatewayprotocol`).
- **Upload** `POST /restores:upload`, permission `backups:restore` (`rbac.go` has an explicit `POST restores:upload` rule, because the route's first path segment keeps the verb; confirm falls under the non-GET `restores` rule):
  - 411 `server.restore.upload.length_required` without `Content-Length`; 413 `server.restore.upload.too_large` above `--backups-max-upload-bytes` (Helm `backups.maxUploadSize`, default 20Gi), refused before the body is read. `isUploadPath` exempts this route from the generic body cap.
  - 404 when the server is missing; 409 `server.restore.upload.server_busy` when a backup, restore or wipe owns the server.
  - Creates `Restore{serverRef, upload{fileName, format, declaredBytes, confirmedTemplate}}` and waits up to 120 s for `Receiving`. A Failed Restore with `NoStagingStorageClass` answers 409 `server.restore.upload.no_storage_class`.
  - Streams the body to the receiver Service (`PUT /upload/<restore UID>` inside the cluster, mTLS with the agent CA), stopping at `declaredBytes`; a longer body aborts the stream.
  - Answers 202 `{"restore": "<name>"}` once the receiver holds the whole file. Checks continue in the operator; the client polls `GET /restores/{name}`, whose `status.upload` carries kind, manifest summary, unpacked bytes and warnings.
  - If the client disconnects before the file is received, the API deletes the Restore; cleanup runs detached from the request.
- **Confirm** `POST /restores/{name}:confirm`, permission `backups:restore`: body `{"generation": N}`. 409 `server.restore.confirm.not_ready` unless the Restore is `AwaitingConfirmation` and the generation matches; 400 `server.restore.confirm.bad_request` for a body without a positive generation. When `status.upload.topFolder` is set, the body must also carry `"dropTopFolder": true|false` (400 `server.restore.confirm.top_folder_choice_required` without it); the value is ignored for any other archive. On success it sets `spec.upload.confirmed=true` and, when given, `spec.upload.dropTopFolder` in the same patch.
- **Worker connection:** a worker's Service routes only once its endpoints are published, a moment after the operator reports it ready. The first request to an export or receiver worker (local and in the cluster gateway) is retried while the connection is refused or the dial times out, for up to 15 s every 250 ms (`api/internal/workerconn`). The API's worker client dials with a 5 s timeout (`workerconn.DialTimeout`) and the cluster gateway with 10 s, so a dropped dial fails in time to be retried. An upload body is never resent once any of it was read. The capture file download (pod sidecar and node capture service) shares that client and is retried the same way.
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
   - Real kind cluster (1.31)
   - Real Helm chart installation
   - Real agents + console/file operations
   - Bucket sharding (api-auth, api-rbac, api-agent, ratelimit, bot-fast, bot-heavy, multicluster)
   - ~10-20 min total (parallel buckets on CI)

### Coverage gate

**Target:** 80% (api/.testcoverage.yml)

Excluded:
- `cmd/` (main.go + flag/signal wiring)
- `internal/db/db_postgres.go` (Postgres driver, build-tag gated; excluded from the coverage gate because coverage runs without `-tags postgres`. The `api (postgres)` CI job builds it and runs `internal/db`'s tests, including `db_postgres_test.go`, against a PostgreSQL service container)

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


## Drift Fixes
### Removed Endpoints
<!-- REMOVED: DELETE /module-sources — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: DELETE /roles — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /admin/cluster/{op} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /admin/system-logs — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /cluster/actions — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /login — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /mod-updates/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /module-sources — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /modules/{name}:uninstall — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /pod-events — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /registry/{provider}/search — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /servers/{name}/console — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /servers/{name}/files — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /servers/{name}:collaborators — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /servers/{name}:start — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /users/{id} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: GET /{id} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /admin/auth — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /admin/config — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /admin/notifications — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /admin/registries/{provider}/secret — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /mod-ids/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /roles — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PATCH /users/{id}/role-bindings — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /backup-destinations/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /backups/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /cluster — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /module-sources — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /modules/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /restores/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /schedules/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /servers/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /templates/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: POST /users/{id} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PUT /backup-destinations/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PUT /module-sources — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PUT /modules/{name} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->
<!-- REMOVED: PUT /users/{id} — removed in commit 1749bb6396d7d4d53f8fc57ad6214164eee299b8 Mon Sep 21 00:16:43 2026 +0200 -->


### Auto-Discovered Endpoints (Drift Detected)
### Removed Endpoints
<!-- REMOVED: /modules/sources — DELETE removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /roles — DELETE removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /admin/system-logs — GET removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /auth/oidc/callback — GET removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /auth/oidc/{provider}/callback — GET removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /mod-updates/{name} — GET removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /users/{id} — GET removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /admin/auth — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /admin/config — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /admin/notifications — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /admin/registries/{provider}/secret — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /backup-destinations/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /backups/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /mod-ids/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /modules/sources — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /restores/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /roles — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /schedules/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /servers/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /templates/{name} — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /users/{id}/role-bindings — PATCH removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /admin/notifications/sinks/{name}/test — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /auth/login — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /backup-destinations/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /backups/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /modules/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /restores/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /schedules/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /servers/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /shares/{token} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /templates/{name} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /users/{id} — POST removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /backup-destinations/{name} — PUT removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /modules/sources — PUT removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /modules/{name} — PUT removed in commit <sha> 2026-09-28 -->
<!-- REMOVED: /users/{id} — PUT removed in commit <sha> 2026-09-28 -->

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
Existing streams may remain active until certificate expiry, an explicitly
configured maximum lifetime, caller disconnect or gateway shutdown following
trust or permission removal. Reconnection performs fresh authorization.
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

`POST /clusters` accepts a raw, self-contained kubeconfig string; existing kubeconfig validation rejects executable/file-backed credential references. `PUT /clusters/{name}/gateway` accepts `{url,caCert,clientCert,clientKey}` with an HTTPS origin and PEM TLS material. It persists only labelled management credentials and returns 204 without exposing secrets. `DELETE /clusters/{name}/gateway` clears the reference and only removes API-managed credentials. Existing central `cluster:manage` authorization applies to registration and gateway mutations.

`PUT /clusters/{name}/kubeconfig` accepts `{kubeconfig:string}` and requires central `cluster:manage`. It publishes an immutable labelled credential, updates the existing registration with UID and previous-pointer conflict checks, invalidates the previous workload client and attempts immediate refresh. Registration UID, gateway settings and grants are preserved. The 204 response contains no credentials and does not imply remote connectivity; conflicting rotations return 409. Cleanup uses secret identity/version preconditions and preserves externally managed credentials. Standalone initial registration commits the credential and registration atomically; an exact matching API-owned legacy orphan can be adopted without changing it.

Standalone `/modules/*` requests require one explicit registered remote `cluster` selector and cluster-wide module permission on that target. The selected remote operator owns module reconciliation; upload ConfigMaps use the configured operator namespace. Combined installs retain local module ownership and reject remote selectors on this surface. Local node credential minting is incompatible with standalone startup; Kubernetes system-log endpoints return 501 and the dashboard directs administrators to container logs.

See [standalone installation](../docs/standalone-panel.md) and [design](../specs/done_025-standalone-panel/spec.md).
