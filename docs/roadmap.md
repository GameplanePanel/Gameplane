# Roadmap to v1

## Current release

- **Version:** `v0.6.4` (pre-v1), released 2026-12-22. See the [changelog](../CHANGELOG.md).
- **What works today:** see [`README.md`](../README.md) and [`architecture.md`](architecture.md).
- **Status:** The CRDs, operator, API, agent and dashboard work end to end and are being stabilized for v1. The project is not yet recommended for unattended production.

What is being worked on comes first, then what is planned, then what has
shipped, newest first. An item moves to the shipped list as soon as a release
contains it.

---

## In progress

- **Per-server access and finer permissions** ([#1063](https://github.com/GameplanePanel/Gameplane/issues/1063), [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)): server roles that give each person exactly the actions they need on one server, invitations, and blocks. It replaces today's access model, so upgrading will need an access reset. It is in testing as the v0.7.0 beta pre-releases. <!-- doc-versions: historical -->
- **Encrypted connections between all parts** ([spec 057](../specs/057-encrypt-internal-connections/spec.md)): one certificate authority per install, one certificate per part, and every receiver checks who calls ([certificates](certificates.md)). It ships after per-server access. The release after it stops trusting the certificates from before.
- **Production monitoring** ([PR #1362](https://github.com/GameplanePanel/Gameplane/pull/1362)): alerts for the API, operator, backups and game servers, and Grafana dashboards for the whole install ([monitoring guide](monitoring.md)). Merged; ships in the next release.
- **Disaster recovery drills** ([PR #1363](https://github.com/GameplanePanel/Gameplane/pull/1363)): a repeatable drill that destroys a cluster and rebuilds it from the [runbook](disaster-recovery.md), with the backup fixes it led to. Merged; ships in the next release.
- **Tested capacity figures:** a 100-game tier under worker loss, cold starts and backup load ([#975](https://github.com/GameplanePanel/Gameplane/issues/975)), and packet loss and latency on relay routes ([#976](https://github.com/GameplanePanel/Gameplane/issues/976)). Until they are done, [the sizing guide](sizing.md) gives defaults and a method, not a tested number of servers. How the panel itself copes with many servers is measured on the [scalability page](scalability.md).
- **PostgreSQL by default for new installs** ([spec 055](../specs/055-ha-postgres-default/spec.md)): the chart can already create the panel database with CloudNativePG ([PR #1393](https://github.com/GameplanePanel/Gameplane/pull/1393)), back it up every day ([PR #1395](https://github.com/GameplanePanel/Gameplane/pull/1395)) and keep its PostgreSQL version until you ask ([PR #1396](https://github.com/GameplanePanel/Gameplane/pull/1396)). This is opt-in and experimental, and ships in the next release. Making it the default for new installs, while existing SQLite installs stay as they are, is still to do.
- **Split the Helm chart** ([spec 058](../specs/058-split-helm-chart/spec.md)): optional features such as monitoring, DNS, SFTP and the telemetry receiver move into add-on charts of their own, so the main chart stays under the size limit of a k3s `HelmChart` object. The pull requests are in review, starting with [PR #1437](https://github.com/GameplanePanel/Gameplane/pull/1437).
- **Encrypt every internal connection** ([spec 057](../specs/057-encrypt-internal-connections/spec.md)): every connection between two Gameplane parts uses mutual TLS, each part has its own certificate from one certificate authority, and each receiver lets in only the callers it expects. The pull requests are in review, starting with [PR #1455](https://github.com/GameplanePanel/Gameplane/pull/1455).
- **Merged since v0.6.4, in the next release:** the operator keeps up with 1000 running servers ([PR #1370](https://github.com/GameplanePanel/Gameplane/pull/1370), [PR #1384](https://github.com/GameplanePanel/Gameplane/pull/1384)), a stability test and monthly scalability numbers ([PR #1376](https://github.com/GameplanePanel/Gameplane/pull/1376), [PR #1414](https://github.com/GameplanePanel/Gameplane/pull/1414)), audit events that survive crashes and S3 outages (within the retention limits in the [install guide](install.md)) ([PR #1373](https://github.com/GameplanePanel/Gameplane/pull/1373), [PR #1379](https://github.com/GameplanePanel/Gameplane/pull/1379)), a test report with every release ([PR #1371](https://github.com/GameplanePanel/Gameplane/pull/1371)), a [production install guide](production.md) and five new games ([PR #1375](https://github.com/GameplanePanel/Gameplane/pull/1375)). Security fixes: DNS public mappings, service annotations and probes that run a command are for admins only ([PR #1402](https://github.com/GameplanePanel/Gameplane/pull/1402), [PR #1425](https://github.com/GameplanePanel/Gameplane/pull/1425), [PR #1432](https://github.com/GameplanePanel/Gameplane/pull/1432)), a sign-in provider needs a role rule or a fallback role before it lets new accounts in ([PR #1410](https://github.com/GameplanePanel/Gameplane/pull/1410)), and the Secret of a git or HTTP theme source must name its URL ([PR #1401](https://github.com/GameplanePanel/Gameplane/pull/1401)).
- **Code cleanup for v1** ([spec 028](../specs/028-split-big-packages/spec.md)): splitting the largest packages and files, with no change in behaviour. The tooling is merged; the moves have not started.

---

## Blocking v1

v1 waits for these:

- **Per-server access.** The new access model has to land before v1, because
  existing installs must reset access when they upgrade to it
  ([PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)).
- **Reliable backup recovery.** [PR #1363](https://github.com/GameplanePanel/Gameplane/pull/1363) (merged, not yet
  released) fixed the bugs the recovery drills found. Two gaps stay open: restores can fail on
  storage that ignores `fsGroup`, such as the k3s default `local-path`, for
  the official modules that do not name the user their game runs as; and
  nothing checks a backup repository for damage.
- **HTTPS only for the remaining outside addresses.** Backup repositories and
  module and theme sources can still be set to plain HTTP. This follows
  per-server access.

---

## Planned

### New features

These have a written spec and no code yet. None of them blocks v1.

- **Choose the storage of a server** ([spec 052](../specs/052-storage-pool-choice/spec.md)): pick the StorageClass, for example SSD or HDD, from a dropdown when you create a server.
- **Pickers filled from the cluster** ([spec 053](../specs/053-cluster-pickers/spec.md)): address pools, Secrets and namespaces become dropdowns with the names that exist, and you can still type one.
- **Module addons** ([spec 054](../specs/054-module-addons/spec.md)): a game module can bring its own screens to each server. Rust comes first, with a rich player list, chat log, timed bans, scheduled commands and a live map; a smaller one for Minecraft Java follows.
- **Safer restore of servers with several volumes** ([spec 048](../specs/048-safe-multivolume-restore/spec.md)): when restoring an uploaded archive fails partway, the server's old data is put back.
- **Import Pterodactyl eggs** ([spec 056](../specs/056-egg-import/spec.md)): a panel admin gives Gameplane a Pterodactyl or Pelican egg and gets a normal game template, with the install step, config-line changes and stop methods eggs rely on.
- **Changelog when updating a module** ([spec 059](../specs/059-module-update-changelog/spec.md)): the Modules page shows what changes before you update a module, for every version in between that has notes, says which versions have none, and warns about steps such as copying a world first. It starts after per-server access is merged.
- **Shared code repositories** ([spec 051](../specs/051-shared-code-repos/spec.md)): one copy of the CRD types and small helpers that the split components repeat today. It starts after per-server access is merged.

### Production-readiness hardening (planned)

Wanted for v1, but not blocking it:

- **A rehearsed whole-cluster rebuild.** The
  [disaster recovery runbook](disaster-recovery.md) and the
  [panel recovery guide](panel-recovery.md) exist, and an e2e test
  backs up, wipes and restores a server on every run that covers backups. The
  whole-cluster drill is merged and ships in the next release, see above.
- **Sizing guidance from real workloads**, which waits on the capacity tests
  above.

### PostgreSQL: production readiness (experimental)

SQLite is the only production-tested driver. The Postgres driver works end to
end (#518) and is compiled into the published API image (the `postgres` build
tag is on by default in `api/Dockerfile`), so `api.db.driver=postgres` needs no
custom build. Migrations 001–012 have hand-written Postgres equivalents
(`api/internal/db/migrations/postgres/`), every later migration is one portable
file both drivers run (`migrations/common/`), the Postgres connection rewrites
`?` placeholders to `$n`, and runtime timestamps are generated in Go.

Running more than one API replica on PostgreSQL is implemented as an explicit
opt-in, `api.postgresHA.enabled`. The chart accepts it only for a combined
(native API) install with `api.db.driver=postgres`, a Secret-backed DSN
(`api.db.existingSecret`) and at least two `api.replicas`, and only after the
HA-capable image has completed a rollout as a single replica. Every other API
configuration is refused unless `api.replicas` is 1: SQLite, a standalone
panel, and PostgreSQL without the opt-in. User management is serialized with a
PostgreSQL advisory lock, audit inserts take a table lock so the hash chain has
one writer at a time, and one replica is elected for the background workers.
The steps are in
[API rollout and PostgreSQL availability](install.md#api-rollout-and-postgresql-availability),
and the runtime behavior in
[active-active API state](panel-recovery.md#active-active-api-state).

The two `api (postgres)` jobs run the full API suite, including handlers,
authentication and audit. Each job has a PostgreSQL service for the tests
that use the shared database fixture. The [contributor guide](contributing.md)
explains how CI divides the tests. The `e2e-postgres` job runs the auth,
roles and RBAC buckets against PostgreSQL. Four more buckets cover
`postgres-upgrade` (an upgrade of a populated install from the previous published
release) and, on the working-tree chart, `postgres-availability` (a deployment-strategy change and
outage recovery), `postgres-pitr` (point-in-time recovery to a named WAL
restore point) and `postgres-ha` (a two-replica rolling upgrade, session
revocation on either replica, worker election after a replica is lost, loss of
one worker node and a PostgreSQL outage).

PostgreSQL stays **experimental** while two areas still need qualification.

- High availability needs a failover exercise on a real PostgreSQL platform
  and a longer run under load. A crash between reserving and delivering a
  notification can lose it, and a retried delivery can reach the receiver
  twice.
- Standalone panels have been qualified with one API process. Running
  more than one replica still needs qualification.

### Users page: service accounts and identity-provider tabs (v1.1)

The Users page has two placeholder tabs (`web/src/routes/Users.tsx`,
`ServiceAccountsTab` and `IdpTab`). **Service accounts** (machine-to-machine
API tokens) don't exist yet and are tracked for v1.1. **Identity providers**
has no controls of its own: OIDC providers are already managed under Admin
Settings → Authentication (see [OIDC provider setup](oidc.md)), or through
the `api.oidc.*` Helm values. The tab's own UI is tracked for v1.1.

### Security hardening (after v1)

Two known limits are documented today and stay as they are for v1. Both come
from the 2026-11-30 external review and are tracked here for the releases
after v1.

- **Separate the game process from the agent.** A game container and its
  agent run in one Pod with a shared process namespace, which the agent's
  metrics collection relies on. Only the agent holds a Kubernetes token, but
  a compromised game process can still reach the agent through `/proc`,
  matching user IDs and shared files, so the Pod is one trust boundary (see
  [Pod security](security.md#pod-security)). The work is a metrics design
  that does not need the shared process namespace, so the two containers can
  be separated, and an optional sandboxed runtime or dedicated nodes for
  servers that do not trust each other. It needs its own spec.
- **Keyed audit chain.** The audit hash chain is unkeyed, so an attacker who
  can write to the database can rebuild it. Chaining with an HMAC key held
  outside the database, in a Secret the API reads and never writes, would
  close that gap (see [Audit log integrity](security.md#audit-log-integrity)).
  Until then the external sinks (stdout, webhook, S3) are the tamper-proof
  record.

### Out of scope for v1

- **A hosted/managed Gameplane (not planned).** The project targets self-hosted clusters, from
  a single-node k3s homelab to multi-node production.

---

## Game server join protocol coverage

Every Gameplane-shipped game module now has a recorded, verified coverage
status for its join-protocol E2E testing. See [`docs/game-coverage.md`](game-coverage.md) for the
canonical per-module status:

- **8 modules** have real join coverage in CI (`minecraft-java`, `minecraft-bedrock`, `terraria`,
  `tmodloader`, `factorio`, `garrys-mod`, `project-zomboid`, `vintage-story`).
- **3 modules** have a real join test that a maintainer runs by hand, because the servers are too
  big for a CI runner (`7-days-to-die`, `team-fortress-2`, `left-4-dead-2`).
- **21 modules** are blocked on undocumented or partially-documented
  wire-protocol formats, each with a named unblocking artifact (packet capture,
  reverse-engineering session, or anti-cheat analysis). They are candidates for
  future protocol work once documentation becomes available. Captures of a
  real client joining are collected in
  [#1419](https://github.com/GameplanePanel/Gameplane/issues/1419).
- **3 modules** are permanently out-of-scope-by-design due to architectural
  constraints (`valheim` routes through Steam Datagram Relay;
  `dayz` requires BattlEye anti-cheat validation before join completion;
  `minecraft-proxy` only forwards logins to a backend server, so it has no join test of its own).

Total: 35 modules.

---

## Shipped releases

### Shipped in v0.6.4 (2026-12-22) <!-- doc-versions: historical -->

- SFTP behaves like OpenSSH's server: `chmod`, file times, links and dotfiles work, and `chown` works where the cluster allows it.
- Files uploaded over SFTP or in the Files tab can be written by the game.
- A game module, or a single server, can set how long the game gets to save when its pod shuts down.
- Fixes for DNS, packet capture, the audit webhook and CurseForge modpacks on custom Minecraft versions.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.6.3 (2026-12-15) <!-- doc-versions: historical -->

- Custom game version: type a version that is not in the list, such as Minecraft 1.7.10, and pick a loader (spec 050).
- Refreshed official modules, including Factorio 2.1.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.6.2 (2026-12-14) <!-- doc-versions: historical -->

- Role and access changes no longer sign the user out.
- 21 more read-only tools in the MCP server.
- Tunnel relay fixes and dependency security updates.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.6.1 (2026-12-08) <!-- doc-versions: historical -->

- Backup archive uploads larger than 512 MiB work through the dashboard.
- Any modpack version can be installed with All loaders, on the closest server version.
- Faster SFTP removes, and fixes for the theme catalog and DNS zone status.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.6.0 (2026-12-03) <!-- doc-versions: historical -->

- Theme marketplace with 33 official themes (spec 043).
- Download a backup as an archive, and restore from an uploaded archive (spec 041).
- DNS records for servers at Cloudflare, OVH, Hetzner or an RFC 2136 server, or in a zone Gameplane hosts itself (spec 046, off by default).
- A safety backup before each restore overwrites a server (spec 049).
- HTTPS is required for OIDC issuers, notification sinks, remote clusters and similar outside addresses, and official modules and themes are signature-checked by default.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.5.0 (2026-11-25) <!-- doc-versions: historical -->

- SFTP access to game server files (spec 040, off by default).
- CurseForge and FTB modpacks next to Modrinth, each pinned to a version (spec 035).
- SSO group role rules (spec 034) and personal MCP tokens (spec 037).
- Per-server security overrides with defaults from the module (spec 030).

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.4.3 (2026-11-21) <!-- doc-versions: historical -->

- Includes v0.4.2, which was tagged but never published as a release. <!-- doc-versions: historical -->
- Port pools for servers behind one public address (spec 036), and a choice of load-balancer implementation per server.
- Player counts from the Steam server query, for games without a console that lists players.
- The CRDs are also published as their own Helm chart.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.4.1 (2026-11-17) <!-- doc-versions: historical -->

- Server file manager with folders, editor tabs, autosave and ZIP downloads.
- Earlier log history in the Logs tab.
- More than one API replica on PostgreSQL, and point-in-time recovery (experimental).
- Placement and resource limits for game workers, and optional network isolation between tenants.

Full list: [changelog](../CHANGELOG.md).

### Shipped in v0.4.0 <!-- doc-versions: historical -->

- Independent central panel: Docker Compose runs the API and dashboard without a host Kubernetes cluster; a standalone Helm profile runs without the central operator or workloads ([changelog](../CHANGELOG.md)).
- Credential maintenance: standalone key custody, offline `rotate-panel-key`, `PUT /clusters/{name}/kubeconfig`, and `PUT`/`DELETE /clusters/{name}/gateway` ([changelog](../CHANGELOG.md)).
- Extended telemetry tier: a second, separately consented tier with a random install ID and fixed-set categories; signed reports ([changelog](../CHANGELOG.md)).
- Telemetry receiver dashboard and an optional public `GET /v1/summary` ([changelog](../CHANGELOG.md)).
- Proof-of-work on telemetry ingestion, off by default ([changelog](../CHANGELOG.md)).
- Telemetry provider runbook at `docs/telemetry-provider.md` ([changelog](../CHANGELOG.md)).
- Optional Steam display names on player lists, via a Steam Web API key ([changelog](../CHANGELOG.md)).
- Nuclear Option player lists are structured (`steamId`, `faction`) ([changelog](../CHANGELOG.md)).
- New optional `GameTemplate` field `spec.rcon.authentication` (default `true`) allows consoles with no RCON Secret ([changelog](../CHANGELOG.md)).
- Standalone credential protection: keys kept outside database volumes, transactional rotation ([changelog](../CHANGELOG.md)).
- Remote workload boundaries: verified TLS, dial-time unsafe-destination rejection, bounded responses; `GAMEPLANE_REMOTE_ALLOWED_CIDRS` / `api.remoteAllowedCIDRs` ([changelog](../CHANGELOG.md)).
- Removed: the Hell Let Loose module is withdrawn from the official catalog ([changelog](../CHANGELOG.md)).
- Upgrade-note behaviour changes: telemetry is on by default for new installs after a first-login notice; installs with a saved basic toggle start sending to the default receiver after upgrade; an empty `api.telemetry.endpoint` means the project default receiver; the receiver `/metrics` moved to `:8081` and needs the dashboard token; the bundled receiver stores data on a PVC by default; receiver `DASHBOARD_TOKEN` must be at least 32 characters ([changelog](../CHANGELOG.md)).
- Breaking: selected-cluster module and template grants need a cluster-wide grant for remote catalogs ([changelog](../CHANGELOG.md)).
- Language selection and community language packs (spec 019): dashboard language per account with an admin instance default, shared language packs, and a per-destination notification language ([changelog](../CHANGELOG.md)).
- Feature catalog: [FEATURES.md](../FEATURES.md) lists every capability with its maturity and default, mirrored on the website and kept in step by `make check-features-sync` (spec 024, PR #703).

### Shipped in v0.3.0 <!-- doc-versions: historical -->

- Configurable backup/restore Job retry limit and deadline Helm values ([changelog](../CHANGELOG.md)).
- Multicluster gateways and unified server management across clusters ([changelog](../CHANGELOG.md)).
- User theme customization: presets, custom colors with a WCAG AA check, custom CSS overlay, safe mode ([changelog](../CHANGELOG.md)).
- Network capture sidecar: admin-only, on-demand PCAPNG capture from running game pods ([changelog](../CHANGELOG.md)).
- Module authoring toolkit `gp-module` (scaffold, validate, preview, package) and the dashboard Modules builder ([changelog](../CHANGELOG.md)).
- 13 new top Steam game modules ([changelog](../CHANGELOG.md)).
- Nuclear Option dedicated server support ([changelog](../CHANGELOG.md)).
- Install-time config: Helm-seeded OIDC role mappings and a default StorageClass for game-data PVCs ([changelog](../CHANGELOG.md)).
- Share link expiry options (presets, custom date, no expiry) replacing the 90-day cap ([changelog](../CHANGELOG.md)).
- Console WebSocket robustness on non-default ports, and input queueing ([changelog](../CHANGELOG.md)).
- Existing PVC for SQLite via `api.storage.existingClaim` ([changelog](../CHANGELOG.md)).
- REST and CLI console protocols for games with HTTP admin APIs or PTY-only consoles ([changelog](../CHANGELOG.md)).
- Mod archive path confinement (zip-slip and symlink guards) ([changelog](../CHANGELOG.md)).
- Design and visual polish: HeroUI foundation and brand re-theme ([changelog](../CHANGELOG.md)).
- Experimental PostgreSQL backend works end to end ([changelog](../CHANGELOG.md)).
- Owner-only server operations (transfer, collaborators, wipe, delete) need the owner or an admin ([changelog](../CHANGELOG.md)).
- Data wipe failures fail the Job and set `DataWipe=False`; backup/restore quiesce lifecycle fixed, and restore removes files created after the snapshot ([changelog](../CHANGELOG.md)).
- SQLite DSN gets `busy_timeout(5000)` by default; agent metrics on a separate unauthenticated `:9090` listener that the PodMonitor scrapes ([changelog](../CHANGELOG.md)).
- Multi-cluster request scoping, OIDC role re-evaluation, bootstrap-admin reset, cluster registration removal, mod bundle integrity, and tunnel credential handling hardened ([changelog](../CHANGELOG.md)).
- Upgrade note: every game pod gains an empty capture `emptyDir`, so existing GameServers roll once on upgrade ([changelog](../CHANGELOG.md)).

### Earlier releases (before v0.3.0) <!-- doc-versions: historical -->

#### Upgrade testing (`e2e upgrade` bucket) (shipped v0.2.0-beta.8) <!-- doc-versions: historical -->

`helm upgrade` was the most dangerous operation a user performs and the only
one CI never exercised. It now runs on every PR, on both amd64 and arm64:
`deploy/kind/upgrade.sh` installs the **previous release's published chart and
published GHCR images**, `TestUpgrade_FromPreviousRelease` seeds a running
GameServer with data plus an admin user, upgrades to the working-tree chart,
and asserts the CRD schema was updated, the server and its volume bytes
survived, and the pre-upgrade admin can still log in (proving migrations ran
against a populated SQLite volume).

The CRD assertion is self-calibrating: it computes which schema properties the
working tree declares that the installed release lacks, then requires the
pre-upgrade hook to have added exactly those — so it cannot rot into a vacuous
pass as the schema evolves.

This closes the CRD-upgrade caveat as a *tested* path rather than a documented
one. Note the caveat's own docs were stale and are corrected: the chart's
`crds.autoApply` pre-upgrade hook has been applying CRDs automatically for a
while, but [`install.md`](install.md#helm-crd-caveat) still told users to run
`kubectl apply` by hand.

The amd64 job starts from v0.3.0, the arm64 job from the previous release. Not <!-- doc-versions: historical -->
yet covered: any other jump over several releases. PostgreSQL [experimental] has
its own upgrade test, the `postgres-upgrade` bucket.

#### Idle auto-sleep (backend PR #180, dashboard PR #182) (shipped v0.2.0-beta.8) <!-- doc-versions: historical -->

Opt-in per server (`spec.idle`): the operator scales a GameServer to zero once
it has reported no online players for `afterMinutes`, and brings it back on a
`wakeWindows` cron tick or an explicit `POST /servers/{name}:wake`. On a
single-node homelab the overnight reservation of several idle servers is the
dominant cost; this releases it without touching the data volume.

**Design (as implemented):**

- Sleeping drives the existing `softStop` path, so the module-declared stop
  sequence runs and the world saves before the pod goes away.
- The sleep marker is an operator-owned annotation, **not** `spec.suspend`.
  That field is the user's own power switch (the `:start`/`:stop` verbs patch
  it), so overloading it would make an automatic sleep indistinguishable from a
  deliberate stop — and a wake window would then resurrect a server its owner
  had turned off. Wake uses a request/ack token pair like the restart primitive.
- Phase reuses `Suspended`; the `IdleAsleep` condition reason, `status.idle`,
  and an `-o wide` print column distinguish it from a manual stop.
- A stale heartbeat or an absent player count both freeze the idle clock rather
  than reading as empty — unknown is not zero. Each refusal records a reason on
  `status.idle`, so a server that can never sleep explains itself.
- `gameplane_gameservers_idle{state=asleep|awake}` reports the saving.
- The dashboard (PR #182) renders a slept server as **Asleep** rather than
  `Suspended`, and replaces its Start button with **Wake**. That substitution
  is a bug fix, not decoration: an asleep server has `spec.suspend` still
  `false`, so the Start button the phase used to offer patched a field to the
  value it already held — a silent no-op that never woke anything. Only
  `:wake` clears the operator's marker.
- The server's Overview surfaces `status.idle.reason` (capitalized) as the
  sleep card's own state line — including while still asleep, if a wake
  window failed to parse — so a server that isn't accumulating idle time
  says why instead of looking broken. The one reason meaning the trigger can
  never fire ("this game reports no player count") gets a plainer "Will
  never sleep" label instead, with the operator's reason underneath it.

**Follow-up:** `status.idle.nextWakeTime`. The dashboard lists the configured
wake windows as raw cron strings, because the operator computes the next tick
only for its own requeue and never persists it — and re-deriving it in the
browser would duplicate scheduling semantics the operator owns (rule 10).
Persisting it on status is the right fix, and is a CRD change rather than a
dashboard one.

#### Wake-on-connect for idle auto-sleep (shipped v0.2.0-beta.8) <!-- doc-versions: historical -->

A sentinel [optional] component holds advertised ports while a server is asleep and wakes
it on a genuine connection attempt. Opt-in per server via `spec.idle.wakeOnConnect`
(default false), with per-port protocol awareness to avoid corrupting handshakes.

**Design (as implemented):**

- New optional component: `sentinel/` (distroless Docker image, configured via
  `operator.sentinelImage`). While a GameServer is armed (`spec.idle.wakeOnConnect=true`)
  and asleep, the operator runs it as a 1-replica Deployment `<gs>-waker`.
- The sentinel holds the game's advertised ports (read from `spec.networking`
  and `GamePort.advertise`) and switches traffic between the game pod and itself
  via Service endpoint surgery: when asleep, the Service points to the sentinel;
  when waking, it points back to the game pod (via a `<gs>-game-direct` ClusterIP
  Service the game pod advertises to).
- New shared module: `gameproto/` for Minecraft and Terraria real handshake
  parsing (`Consumed` field lets callers reconstruct the client stream for lossless
  replay). Every other game uses `generic` — a packets-in-window heuristic.
- New CRD fields: `GameServer.spec.idle.wakeOnConnect` (bool, default false) and
  `GamePort.wakeProtocol` (enum: `minecraft|terraria|generic|none`, default `generic`).
- Modules: `minecraft-java` and `terraria` declare their parser.
- Server-list pings are answered in place without waking (parsing distinguishes
  a join from a status query); the player's client gets a protocol-native
  "waking up, try again" message if the game misses the deadline (25s default).
- UDP-only games (Valheim, Factorio, etc.) hold no connection, so they use the
  generic heuristic and wake-and-drop — the client retries.
- Hostport mode is deliberately asymmetric: the sentinel cannot hold the host port
  the game pod needs to schedule, so on wake it bounces held clients and exits.
  Service-backed modes (ClusterIP/NodePort/LoadBalancer) proxy through until Ready.
- Costs one small pod per sleeping server, which is why it is opt-in.

**Honest limitations:** Only Minecraft and Terraria get real parsing; tModLoader
also declares the Terraria parser. The other 32 of the 35 catalog modules use the
`generic` default (they hold no connection to parse), and hostport is asymmetric as described.

#### Module signing: active for official bundles (ECDSA P-256, Rekor-logged) (shipped v0.2.0-beta.8) <!-- doc-versions: historical -->

The keyed-cosign signing mechanism is implemented and e2e-proven, and
`ModuleSource.spec.verify` can require a valid signature. It is now **active**
for official bundles with Sigstore Rekor transparency logging: `cosign.pub`
(ECDSA P-256) is committed under `signing/` (and baked into the chart for
module verification), and the Helm chart is signed for the first time.
`publish-edge` signs the rolling images, `release` signs the tagged images,
the chart, and the official bundles, and `republish-modules` re-signs bundles
out of band — all by digest with the provisioned `COSIGN_PRIVATE_KEY`, all
recording their signatures in the public Rekor transparency log, and all
fail-closed when the key is absent. The operator's verify path remains
offline/keyed, preserving air-gapped functionality. See
[Signing official bundles](module-authoring.md#signing-official-bundles).

#### Hermetic module images (gameplane-module#35, docs in #178) (shipped v0.2.0-beta.8) <!-- doc-versions: historical -->

Every shipped module's default image is now pinned by digest, so a server
binary can no longer change underneath a user on pod restart with no version
bump or changelog. This was not hypothetical: `terraria-latest` moved from
Terraria 1.4.4.9 to 1.4.5.6, changing the network protocol version and
breaking the e2e Terraria bot.

Eight games also gained a real `spec.versions` list, so a floating tag now
survives only where drift is the user's explicit, labelled choice. The
module repo's `validate.py` enforces the rule (`spec.image` and any
`default: true` entry are an error if unpinned, with a `# gameplane:floating`
opt-out), and a weekly workflow refreshes the pins. Authoring rules live in
[Pinning images by digest](module-authoring.md#pinning-images-by-digest).

#### Multi-cluster: dashboard cluster selector (PR #107) (shipped v0.2.0-beta.6) <!-- doc-versions: historical -->

The initial dashboard selector routed requests to one cluster at a time. The
[unified dashboard](unified-dashboard.md) now combines authorized resources with
optional location filters; selection remains in node inventory administration.
Server operations retain their own cluster and namespace. Pod logs and PTY
WebSockets use that cluster's Kubernetes API.

The [optional private agent gateway](multicluster-agent-gateway.md) supports RCON,
game-file logs, file/player operations, module actions and agent-based mods.
Remote capture downloads and cleanup bind files to GameServer and NetworkCapture
UIDs. Registry browsing, modpacks and ID-list configuration use the selected
Kubernetes client and template. Upgrade the gateway, operator, agents and capture
sidecars together; direct Kubernetes connectivity remains required.

Dedicated gateway health in the dashboard remains follow-up work. The existing
cluster-health indicator reports Kubernetes connectivity only.

#### Multi-cluster: dual-cluster e2e coverage (PR #104) (shipped v0.2.0-beta.6) <!-- doc-versions: historical -->

A real `kind ×2` e2e test (multicluster bucket) asserting `?cluster=` dispatch
lands a GameServer on cluster B and that a viewer scoped to cluster A cannot see it.

#### Audit log integrity (tamper evidence) (PR #103, dashboard banner PR #108) (shipped v0.2.0-beta.6) <!-- doc-versions: historical -->

Complete end-to-end. Backend: migration `005_audit_chain.sql`,
`Auditor.insertChained`/`Auditor.Verify`, and `GET /admin/audit/verify`. The
dashboard integrity banner — surfacing a verification break to the admin on the
audit page — shipped in PR #108.

**Design (as implemented):**

- Migration `005_audit_chain.sql` added `prev_hash` + `hash` columns.
- On insert (inside a transaction, serialized per-process by a mutex — see the
  single-writer caveat on `insertChained`) compute
  `hash = SHA-256(prev_hash || canonical(row))`, and upsert `audit.head`
  (the newest row's id + hash) in the same transaction.
- `Verify()` walks the chain and reports the first break, exposed as an
  admin-only `GET /admin/audit/verify`. It also checks `audit.head` against
  the newest surviving row, so truncating the tail (`DELETE ... WHERE id > N`,
  which leaves every surviving link internally consistent) is detected too —
  previously a known blind spot.
- `Prune` writes a checkpoint (the newest about-to-be-deleted row's id + hash,
  in the `config` table under `audit.checkpoint`) before deleting, so
  verification resumes from the checkpoint rather than the genesis row.

**What this does and does not guarantee:** the chain is unkeyed, and the
checkpoint/head it verifies against live in the same DB-writable `config`
table. It reliably catches naive in-DB tampering (`UPDATE`/`DELETE`, including
tail truncation) and accidental corruption — it does not, and cannot, defeat a
sophisticated attacker with DB write access who also recomputes and rewrites
the checkpoint/head to match. The external sinks (stdout/webhook/S3) remain the
append-only record of last resort such an attacker cannot retroactively alter.
An HMAC-keyed chain (key held outside the database) would close that
remaining gap and is a candidate future hardening, not yet implemented.

Threat-model context lives in [`security.md`](security.md#audit-log-integrity).

#### Read-only MCP server (PR #105) (shipped v0.2.0-beta.6) <!-- doc-versions: historical -->

An [MCP](https://modelcontextprotocol.io) server letting an AI assistant read
current cluster state and *propose* fixes — strictly read-only, no writes.

A new optional component [optional] (distroless Docker image, Helm toggle) exposing only
`List` / `Get` / `Watch` over the Gameplane CRDs plus Pods, Events, and pod logs.
"Propose a fix" returns suggested YAML or `kubectl` invocations as text — no
create/update/delete/patch tool exists. See [`mcp-server/README.md`](https://github.com/GameplanePanel/mcp/blob/master/README.md).
