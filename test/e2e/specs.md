# test/e2e — Specification

**Status:** pre-v1 (v0.7.0)
**Module / package:** `github.com/GameplanePanel/gameplane/test/e2e`
**Go version:** 1.27.0

## Purpose

The amd64 `network-isolation` bucket requires the Cilium fixture
(`GAMEPLANE_E2E_CNI=cilium`) and strict chart CIDRs derived from the single-node
cluster. It tests actual legacy versus isolated sentinel connections, an
existing template's opt-in rollout without selector changes, HTTP kubelet
readiness, fresh agent heartbeats, and API-to-agent mTLS access. The tenant
profile drill exercises same-named games in two Restricted namespaces, real
frp forwarding, relay-to-waker access and revocation, and per-game versus
shared probe ports. A player on the kind bridge connects through a NodePort
with its source address preserved. An operator-created Backup writes to a Restic REST
repository on the bridge. A monitoring client reads both agents' metrics.
The drill checks fresh heartbeats after policy rollout and denies lateral agent
and RCON connections, private HTTPS and a reachable link-local metadata fixture.
`deploy/kind/with-network-peers.sh` installs the fixture route only inside the
disposable node and removes it and its peer containers on exit.
The fixture leaves Cilium's `policyCIDRMatchMode` at its default, so the fresh
heartbeats also prove the chart's `kube-apiserver` CiliumNetworkPolicy.
`TestNetworkIsolation_InClusterGatewayAndRepository` covers what CIDR rules
cannot admit on Cilium: a gateway Pod and a restic repository Pod in the
cluster. Both are refused until `gameIngress.peerSelectors` and
`backupEgress.peerSelectors` name them. Then the gateway joins a running server
and wakes a sleeping one, a Backup succeeds, and other Pods, the management
port and the game's own path to the repository stay closed.

### Restricted workload drill (#714)

The dedicated `restricted-workloads` bucket runs on amd64 and arm64. It
is registered in the CI selector for operator, API, agent and capture-sidecar
changes, including the node capture worker. Full-scope and affected-component
runs retain the drill on both architectures. It
upgrades a compatible existing game to the real enforced PSA profile, asserts
nonroot config-init/writable data preservation, rejects root admission and an
incompatible template, and checks agent-only credential mounts. It observes a
kubelet-projected token hash change (never logs tokens) and a heartbeat after
the original 600s token expires. Node capture checks exercise audited per-server
opt-in, traffic-bearing PCAP download, unchanged game Pod UID/restart counts,
worker cleanup on completion/revocation, and cross-namespace resource cleanup
after GameServer deletion. Local work compiles test sources only; CI executes
the drill and all unit/chart regressions. Idempotent capture-setting requests
retry only HTTP 409 conflicts with controller updates; capture creation and
transport or authorization failures are never retried. Completion still
requires all capture workers to have been drained before `Completed` is reported.
The drill explicitly verifies that shared PID remains enabled for agent metrics
after the Restricted upgrade and after capture completion and revocation.

The `test/e2e` module is Gameplane's end-to-end test suite: it stands up a real (kind-based) Kubernetes cluster, installs the Helm chart, and drives the operator/api/agent/sentinel stack as real components rather than mocks — CRDs applied through the typed/dynamic client, HTTP calls through a real port-forward, RCON/wire-protocol joins against real game server containers. Where the other modules' test tiers (unit, envtest) prove a component's own logic in isolation, this module proves the whole product works together on a cluster shaped like the ones users actually run.

It was one of three `go.work` modules without CI lint coverage until this feature (`api`, `agent`, and `test/e2e` — see FR-001); all `go.work` members (`netguard`, `gameaction`, `gameproto`, `gameversion`, `addon`, `pki`, `telemetryschema`, `themepkg`, `bundlefetch`, `i18n`, `gp-module`, `operator`, `agent`, `api`, `sentinel`, `telemetry-receiver`, and `test/e2e`) are golangci-lint gated in CI now — see the `lint` job's matrix in `.github/workflows/ci.yaml`. `test/e2e` lints with `--build-tags=e2e`, same tier as `operator`/`api`'s `--build-tags=envtest`, run as their own step so the catch-all lint step excludes all three and nothing is linted twice.

### Scalability benchmark (not a test)

`cmd/scale-bench` measures the operator, the API and the kube-apiserver at growing GameServer counts on a disposable
kind cluster, with game pods simulated by KWOK and agent heartbeats sent by the tool. No bucket and no
pull request runs it: pull request CI only compiles it and runs its unit tests. `.github/workflows/scalability.yaml` runs it
on `master` once a month with up to 100 servers and opens a pull request with the new numbers. Measured results are in
`docs/scalability.md`.

`cmd/db-soak` is the 24-hour run of the bundled PostgreSQL database (spec 055, FR-030): steady sign-ins and writes
against a panel while the main database copy is stopped every 30 minutes, with a verdict on lost confirmed writes,
failed requests and open database connections. It runs as a Job next to the panel on a disposable cluster
(`cmd/db-soak/README.md`); no bucket and no CI job runs it, and CI only compiles it and runs its unit tests.

With `--soak <duration>`, `cmd/scale-bench` runs a stability test instead: a fixed fleet (simulated servers plus a few with a
real pod and agent) under a repeating load of dashboard polling, server create/delete and stop/start, and console, log,
event and file connections that are opened and dropped. After each cycle it reads, while the panel is idle, the
goroutines, open files and memory of the operator, the API and the agents and the stored object counts, and at the end
judges whether any of them keeps growing. It then restarts the Kubernetes API server, the API and the operator under
load and times the recovery, deletes everything and checks that no object is left. `.github/workflows/stability.yaml` runs it for
4 hours once a month and on demand. Results are in `docs/stability.md`.

### Modpack drills (spec 035)

`TestGameServer_Modpack_CurseForgeThenModrinth`, `TestGameServer_Modpack_PinSurvivesRestarts` and
`TestGameServer_Modpack_RemoveKeepsWorld` run in `bot-fast` (one runner per test, one admin login each, game-bot gate:
`GAMEPLANE_E2E_GAME_BOT=1`). They install a small CurseForge Fabric pack (Essentials Mods [FABRIC], file 8021547) and a
Modrinth pack (FPS Modpack, `kedIKix5`) through `POST /servers/{name}/modpack` with the itzg image's built-in CurseForge
key, and assert the operator's `Applied` phase, a Ready game pod and the rendered env (no `CF_*` after switching to
Modrinth), a pinned `CF_FILE_ID` and `.curseforge-manifest.json` `fileId` across three restarts, and an empty mods
folder with an untouched world folder and a plain Fabric server after removal. The tests build a template mirroring the
minecraft-java 2.13.0 providers block and skip when `modules/minecraft-java` is checked out without it.
`TestGameServer_Modpack_BlockedModManualDownload` (manual browser download) and `TestGameServer_Modpack_FTBInstall`
(~170 MB pack) are in no bucket; run them by hand with `GAMEPLANE_E2E_GAME_BOT=1`.

## Responsibilities

The operator bucket includes `TestGameServer_TemplateOnRequestRetainsData`: a
live busybox workload keeps its Pod and old rendered config after a shared
template update, then admits the exact desired digest and verifies a replacement
Pod, the same PVC UID, preserved save marker and updated config-init output.
Operator regression sources cover lifecycle exclusion, old-template graceful
stop, status reset/leader recovery, exact request binding, snapshot integrity,
complete pinned render inputs and source-template preservation for CSI restore.

- Keep the lint workflow, devcontainer and `lint-gate-verify.sh` on the exact `v2.14.0` linter pin, whose importer supports Go 1.27.3 export data. The verifier's valid fixtures use the same pin; regression fixtures reject `latest` and a stale fixed version in any lint step.
- The serial `monitoring` bucket installs a checksum-pinned Prometheus Operator and Prometheus in a distinct namespace on the Cilium profile. It runs identically named games in two tenant namespaces, removes and restores one discovery target, revokes and restores scrape ingress, and verifies that a tenant and a management Pod cannot read another tenant's metrics. It checks zero versus unknown player counts, game-process memory growth, numeric tick samples and invalid-value omission. Repeated scrapes must use the interval cache. The game fixture implements deterministic RCON responses and requires no external module or API login.

- The optional-components lifecycle's `frp-identity-health` subtest runs two same-template TCP/UDP echo GameServers through one real frps. It asserts backend identity, registration rejection, replacement isolation, invalid credentials, relay outage/recovery and secret-free logs. It shares the lifecycle's controlled fixture and serial bucket; no extra top-level test or login budget is introduced.
- `TestOptionalComponents_S3AuditDelivery` (optional-components bucket, non-parallel, no logins) enables the S3 audit sink against an in-cluster MinIO over https (`fixtures/s3-store.yaml`, fixture CA). It asserts the object key and line format, strictly increasing ids, and that events recorded while the store is down, across an API restart and a lost bucket, all arrive once the bucket exists again. Its audit events are unauthenticated `DELETE /roles/<marker>` requests refused with 401. It disables the sink again on cleanup.

- Boot and tear down (or reuse) a kind cluster, install the working-tree Helm chart, and wait for every component to come up healthy.
- Exercise the full CRD lifecycle for all 12 CRD kinds (GameServer, GameTemplate, Backup, BackupExport, BackupSchedule, Restore, Module, ModuleSource, Cluster, NetworkCapture, DNSZone, DNSRecordSet) against a real API server and operator (DNSZone deletion is not yet asserted; DNSRecordSet removal is).
- Drive the REST + WebSocket API as a real HTTP client would: login, session/CSRF handling, RBAC matrix checks, console/PTY/log streaming, file upload/download.
- Launch real game server containers and either speak their wire protocol directly (the CI `bot-fast` bucket, for example Minecraft Java and Bedrock, Terraria, Factorio, tModLoader and Garry's Mod — narrower than `fastGameSet`'s manual/local default scope; see `test/e2e/internal/specs.md`) or query them, proving a Gameplane-managed server is genuinely playable, not merely "Running" in Kubernetes. The per-game protocol clients and the shared probe harness that does this live one level down, in `test/e2e/internal/` — see `test/e2e/internal/specs.md` for that layer's Path A / Path B contract, protocol clients, and JoinDepth model. This file does not duplicate that; it covers the outer suite that hosts and buckets those probes.
- Validate multi-cluster dispatch, upgrade-from-previous-release, wake-on-connect, module signing/SSRF rejection, and backup/restore round trips end to end.
- Verify the installed operator identity can read Secrets only in its configured namespaces, can mutate game-namespace Secrets, and cannot read or write unrelated namespace Secrets (`TestHelmInstall_OperatorSecretNamespaceBoundary`, operator bucket).
- Enforce, via `buckets.sh`, that every test in the suite is assigned to exactly one CI bucket so nothing silently drops out of coverage.

### Hostport wake acceptance

The dedicated `wake-hostport` bucket runs on the `two-node` kind profile. It uses
a real Hostport HTTP listener and dedicated-node taint, broadens the scheduling
pool after recording the endpoint, and exercises two sleep/wake cycles at the
same node address. It observes the old game still serving during termination,
holds a terminating sentinel Pod to prove the reverse handoff waits, checks a
cordoned endpoint remains unavailable rather than relocating, and deletes the
node to exercise the explicit unavailable/replaced-node condition. This bucket
runs alone because it changes node scheduling. Its GameServer and template names
are unique per run; it uses the chart-owned game namespace so the operator's
configured Secret scope and RBAC apply. Runtime results come from CI.

### Add-on charts and the split (spec 058)

The amd64 `addons` bucket installs add-on charts of the working tree beside its
panel. `TestAddon_UpgradeSplit_Everything` is not parallel and runs first: the
bucket's release renders the objects of all seven features itself, as before the
split, is refused while the old settings are on, and is upgraded. The objects of
`charts/gameplane/files/handover.list` must stay the same objects with the same
content through that upgrade, the add-on installs, every uninstall and each
add-on running alone. It then runs the commands of "Going back" in
`docs/upgrades/split-charts.md` as they stand there, upgrades to the older chart
and moves a second time. `TestAddon_PanelInstall` comes after it, also not
parallel: it turns `addonInstaller.enabled` on in the bucket's release, installs
six add-ons and upgrades the receiver through the API, carries on with the Helm
command, and checks the refusals, the audit log and that nothing of the installer
is left with the setting off. `TestAddon_UpgradeSplit_PartFails` upgrades a
panel whose receiver add-on cannot be installed: the upgrade succeeds, the panel
shows the reason, and the same upgrade installs it once the cause is gone.
`TestUpgrade_SplitCharts` has a cluster of its own (`upgrade-split` bucket): it
starts from the published previous release with all seven features on and moves
them with one `helm upgrade` (`contracts/migration.md` of spec 058). The other tests use panel-only releases in namespaces of
their own. `TestMultiCluster_UpgradeSplit`, in the `multicluster` bucket, moves
the central panel and then a remote cluster with DNS and SFTP and checks that
one move leaves the other cluster alone. The Argo CD phase of the upgrade test
gives the main Application the receiver's volume and an object that is not on
the list, syncs with pruning on, and expects only the second one to go.

### DNS record managers (spec 046)

The amd64 `dns` bucket owns its cluster. The first `TestDNS_*` test installs the
DNS add-on chart `gameplane-dns` (a per-run `clusterID`, the `rfc2136` and `zone`
managers, the zone-dns Service as NodePort) and applies the BIND fixture in
`testdata/dns/` to the namespace
`e2e-dns`: BIND is the RFC 2136 primary of `test.lan` (TSIG `gp-update`) and the
secondary of the hosted zone `hosted.lan` (TSIG `gp-xfr`), next to two dig
pods, one on the hosted zone's allowed list and one not. Both zones are
connected through `POST /dns/zones` with one admin login.
`TestDNS_UpgradeSplit` (spec 058) is not parallel and runs first: the bucket's
release renders the DNS objects itself, as before the split, publishes a
server's records, and is upgraded to the chart without them. The hub goes;
identity, certificates, credentials, Secret namespaces, zones, record sets, the
zone Service address and the records at BIND stay equal through that upgrade and
through the add-on's install, which then publishes a changed port.
`TestDNS_RecordManagers` checks publish, update and withdraw of a server's A and
SRV records with their ownership markers, refusal over the hand-made
`taken.test.lan`, the ExternalDNS hint on the Service, a manager outage that
queues the change and keeps the records, and for the hosted zone the transfer
to BIND, NOTIFY within 2 minutes, REFUSED for plain queries and for transfers
from another address (logged), and the serial kept across a zone manager
restart. `TestDNS_MinecraftJavaSRVJoin_Joined` publishes a LoadBalancer
Minecraft Java server on Service port 25599 into the hosted zone, resolves the
SRV and A records through BIND and completes a protocol login at the resolved
address. `TestDNS_ProviderCloudflare`, `TestDNS_ProviderOVH` and
`TestDNS_ProviderHetzner` skip unless their `DNS_E2E_<PROVIDER>_*` variables are
set, and read the records back from the zone's authoritative name server.

### Standalone Helm panel

The amd64 `bundled-db` bucket (spec 055) owns a kind cluster with three workers
(profile `bundled-db` of `deploy/kind/e2e.sh`), CloudNativePG from
`deploy/kind/cnpg.sh` and a release installed with `api.db.driver=postgres`, so
the chart created the panel database. Its tests run one after another and only
with `GAMEPLANE_E2E_BUNDLED_DB=1`, because they kill database Pods, stop workers
with `docker pause` and uninstall the release: a new install
(`TestBundledDB_NewInstall`), the loss of the main copy, of its machine and of
two copies under continuous writes (`TestBundledDB_SurvivesLosingCopies`), a
replaced certificate authority (`TestBundledDB_RenewedCA`), uninstall and
reinstall (`TestBundledDB_UninstallKeepsDatabase`) and a panel-only release on
its own bundled database, with a rotation of the panel key while a cluster is
registered (`TestStandaloneBundledDB_Lifecycle`). The rotation drill holds
the API at zero through a Helm maintenance revision and takes separate
backups and verified checkpoints for the old and new keys. It rejects a
missing digest, `fresh` and the stale pre-rotation checkpoint. Helm must
restart one API replica with the new filename and the registered cluster
must still answer.
`TestBundledDB_Backup` covers the daily backup and its restore, and
`TestBundledDB_Recovery` deletes the database and its volumes, then also the
backup volume, and each time gets the panel back by running the command
blocks marked `e2e:` in `docs/panel-recovery.md` as they stand there (stop and
restore, end the restored sign-ins, review, remove a grant and an account,
start), the second time from the S3 server of `fixtures/s3-store.yaml`.
It requires a bound backup claim in both cases. Only the second restore
needs a Job to mount the new volume. Neither restore may run an initial
backup of the empty replacement database. The maintenance drills verify
the received JSON bytes before replacing any input. The standalone drill
exercises truncated and corrupt writes and checks that a failed transfer
keeps the last verified file private and intact.
The drill pins both the local dump name and S3 snapshot to a checkpoint taken
with API writers stopped. It verifies that checkpoint before invalidating
restored credentials, checks that pending accounts stay disabled and earlier
review decisions survive, and refuses to remove a primary binding or a grant
for a different namespace UID. It checks that a failed restore leaves
the panel stopped, that the panel
starts with as many Pods as before, and that a sign-in, a personal MCP token,
a share link, an SFTP session, an account and a grant that were ended or
removed after the backup cannot be used afterwards. `TestBundledDB_NewInstall`
also reads the metric behind the alert on a confirming copy from the database
Pods.
`TestBundledDB_GrowsWithMachines` starts a third panel with one copy while two
of the workers take no Pods, then lets them take Pods and grows the database to
three copies, one per machine, each with the data of the first.
The `bundled-db-single` bucket is the homelab case, on amd64 and arm64: a
default one-node cluster with CloudNativePG added. `TestBundledDB_SingleMachine`
runs one copy, reads from the kubelet that the copy and CloudNativePG together
stay below 150 MiB, drains the node's database Pod to show that no disruption
budget blocks it, then runs the default three copies on that one node below
350 MiB, each with the same data.
The `TestDatabaseChoice_*` tests cover the default of a new install (spec 055).
On that cluster one of them renders the chart against every state a live
cluster can be in, with a combined and a standalone panel and with an installer
that may not read volumes, one installs a panel that names no database, and one
checks that a SQLite volume left by an uninstall is used again. In the
`standalone` bucket, whose cluster has no CloudNativePG,
`TestDatabaseChoice_WithoutCloudNativePG` installs a panel on SQLite and one on
a PostgreSQL server of its own.
`TestUpgrade_KeepsSQLiteByDefault` in the `upgrade` bucket upgrades a published
panel that never named its database, with each Helm values flag and with a
rendered chart, and compares accounts, roles, settings, sessions and the audit log.
The profile starts on the previous CloudNativePG version
(`deploy/kind/cnpg.sh previous-chart`), the newest patch of the oldest
supported minor version, and
`TestBundledDB_CloudNativePGUpgrade` moves to the pinned version while users
are created. `TestBundledDB_ImageUpdate` replaces the image of the copies by
another of the same major version, and `TestBundledDB_PostgresVersion` moves a
second panel in `e2e-db-version` from PostgreSQL 17 to 18 on request, checks
that an unasked change is refused, and goes back by restoring a backup.
`TestNetworkIsolation_BundledDatabase` runs in the `network-isolation` bucket,
whose CI leg installs CloudNativePG, and `TestBundledDB_MissingCloudNativePG`
in the `standalone` bucket, whose cluster has none.

The amd64 `internal-tls` bucket (spec 057) runs `TestInternalTLS_InUse` with the
SFTP endpoint, the syslog bridge and the telemetry receiver installed. A probe
Pod tries a certificate of every role, none, and one of a second install on every
port, and compares the result with
`specs/057-encrypt-internal-connections/contracts/allowed-callers.md`
(`fixtures/tls-callers.py`). A Pod on the node's network records what the Pods
send each other during a panel sign-in, an SFTP sign-in and an audit delivery,
and finds no password, token, cookie or plain HTTP outside the health ports
(`fixtures/wire-tap.py`); a request that is readable on purpose proves that the
recording works. The test then deletes one certificate, and replaces the CA with
the command of `docs/certificates.md` while a log stream and an SFTP session stay
open and a new request arrives every second.

The amd64 `standalone` bucket runs `TestStandalone_HelmPanelLifecycle` (spec 025,
OD-6 and OD-7). It installs the chart's panel-only profile (`api.standalone=true`,
`operator.enabled=false`, `web.enabled=false`) as a second Helm release in the
fixed namespace `e2e-standalone-panel`, with `api.remoteAllowedCIDRs` set to the
in-cluster Kubernetes API address. It checks one replica, `Recreate` and no
service-account token; bootstraps an admin; checks empty clusters and fleet with
no `local` cluster, `/admin/installation` (standalone, and 401 when anonymous) and
the 501 from system logs; refuses plain-HTTP, disallowed-destination and
unverified-TLS kubeconfigs; registers the Kind cluster with a ServiceAccount token;
checks that registration adds no binding for the primary administrator; creates
a GameServer with that administrator's existing session and waits for the
operator's StatefulSet;
replaces the kubeconfig and revokes the first token. A healthy registration
with GameServer reads but no named Namespace read must hide the server from
the primary admin. Granting `get` on that Namespace alone restores access
without allowing namespace enumeration or a `kube-system` read. The test then
restarts the API pod and reads it again; then deletes the server and the
registration. The panel has its own database, key and login limiter (2 logins),
so it spends none of the shared panel's login budget.

### Server access and membership (spec 039)

The API roles journey checks Survival, Staging and Production in the same
namespace. Track each creation receipt by UID. Before assigning access,
wait for the operator’s effective template revision to match the immutable
pin on that UID. A read during initial admission can cross different
authorization inputs. The first access request after admission must
succeed, and its preview and save must target the created server.
Do not retry an unexpected denial. Production must remain absent from
discovery, detail, streams and MCP results.

Cleanup uses UID preconditions from successful creation receipts, including
the clone and Survival backup. A refused backup request on Production
must leave the name absent and must never schedule deletion by name.

### Panel recovery drill

The amd64 `recovery` bucket runs `TestPanel_OfflineRecovery` in a unique namespace
with its own standalone API, SQL database/archive PVCs, separately mounted keys
and private login budget. It exercises stopped SQLite backup, working database
loss, restore and offline bearer invalidation. It verifies correct-key users,
custom roles/scoped grants, encrypted-registration-backed GameServer UID reads,
wrong-key startup failure/no HTTP response, old session/share rejection, retained
audit evidence and an unchanged continuously running game Pod/container. The
read-only original archive is never changed by invalidation. Actual fixture
recovery-point age/RTO and acceptance evidence are uploaded as JSON, with no key,
credential, cookie, share token or raw SQL rows. It does not stop the installed
panel/operator or claim PostgreSQL PITR coverage. Initial scoped grants wait for
Healthy cluster discovery so the asynchronous registry has loaded the connection.
The locally bootstrapped primary administrator uses the registered cluster through the
existing session. The reader gets an explicit fixture-cluster/gameplane-games grant
after login and uses the same session for remote reads. Both cookies are accepted before
backup and rejected through `/users/me` after offline recovery. Remote server UID and
share checks retain their authorization requirements.
Because nothing writes the reserved `api_tokens` table (personal MCP tokens use
`mcp_tokens`), the drill seeds one row in it offline after stopping the API.
It requires that row in the archive and zero API-token rows after restoration.
The JSON bearer-invalidation result combines that database check with the actual
administrator/reader session and share-link HTTP rejection results.
The Kubernetes-created game initially has no panel owner: the drill requires share
creation to fail for the primary administrator until the authorized transfer endpoint
assigns that administrator ownership, then creates the share used for recovery checks.
See `docs/panel-recovery.md`.

### Remote gateway parity acceptance

The paired dispatch and MCP tests compare the exact responses of the selected
server, personal, backup, schedule and restore lists. A local-only browser
and a remote-only MCP token each request a hidden registration and a missing
one. The token holder’s browser session must also return the same bytes.
Responses must contain an empty item array, the API version and
the public list kind. Neither may include Kubernetes list metadata. A
primary administrator must still get 400 for an unknown registration.
The same browser gets `{"namespaces":[]}` from `/namespaces` in either
hidden or missing scopes. The personal token receives the same refusal for both.

The multicluster bucket runs `TestMultiCluster_GatewayParity` against two real
clusters. It installs the checked-out gateway chart on the remote cluster with
temporary, separate server/client trust, then calls it through the central API.
Same-named servers prove file/mod operations and CR configuration stay at the
selected site. A real Minecraft fixture verifies RCON console, actions, player
lists and live status. Captures are compared through the public API, gateway and
remote sidecar before cleanup is checked against the sidecar and CR directly.
The test also exercises wrong identities, scoped permission denials, mounted
certificate rotation, overlapping and revoked roots, changed endpoints and
missing/malformed credential Secrets. Registry provider metadata and env-mode
modpack configuration are deterministic; external registry search behavior is
covered by API provider tests rather than third-party availability in this test.

Capture start returns the NetworkCapture UID. The public download must
reject a stale or repeated `X-Gameplane-Capture-UID` and return exactly the
gateway's PCAPNG bytes for the reviewed UID. Fixture cleanup also uses UID
preconditions so a replacement remains untouched.

The `archive-confirmation` case creates same-named servers and Restic
backups with distinct contents and UIDs in both clusters. A history reader
can see the correct record but cannot download it. A downloader cannot
substitute the other cluster's Backup UID. The test reads each permitted
zip to check the marker in the snapshot.

A staging user and a separate confirmer then perform an upload restore at
each site. The test compares the previews to the requests, refuses a
mismatched generation, checks both the Restore and GameServer UIDs and
reads both volumes after each copy. The remote upload and download run
through the deployed gateway.
The test stops the remote game, tries the other server's UID and checks a
history reader without file permissions. Neither request can start the
file-only pod. An authorized request then reads the restored marker.
The game stays stopped and the local server keeps its own data.

This scenario is non-parallel because it temporarily changes the shared remote
Helm release and mounted trust. Its temporary resources and gateway installation
are removed through test cleanup. CI sets `GAMEPLANE_E2E_REQUIRE_GATEWAY=1`, so a
missing second cluster fails instead of skipping the scenario. The multicluster
Go invocation has a 45-minute deadline within the existing 60-minute job budget.

### Credential responses

In the multicluster account-removal test, wait for the new GameServer UID
and its admitted template revision before issuing the share. The first
anonymous read must identify that server and deny wake access. After
account deletion and again after SSO creates a fresh viewer, require the
same 404 body while the original server is still present. Keep share
tokens, OIDC codes, state and credential bodies out of failure messages.
Fixture cleanup uses the UID returned by creation. A subtest that reuses a
Busybox template or server must leave it in place for its creator.

The MCP and SFTP tests check that a one-time token, password or session response
disables caching. Never include credential response bodies in failure messages,
including requests that should have been denied. Compare the IDs and revocation
state returned to owners and administrators. A remote endpoint editor must be
able to update the address and host key without seeing, issuing or revoking
service tokens.


### SFTP authorization

The SFTP lifecycle job uses fourteen login attempts. The test accounts for the
shared source address and per-user burst limits. Each expected refusal needs a
new SFTP login audit event for the same user with HTTP 401. The key revocation
case checks both SSH disconnection and a working independent password session.

The multicluster `sftp-api` test signs in with registration-specific service credentials
and checks each server's UID against the session and the inventory. It compares
the browser preview, an authorized listing, cached stat authorization and the
actual download for the local and remote namesakes. Losing create permission
during an upload must prevent publication. Removing transport access takes
effect on the existing session. Revoking the key must invalidate the bearer.
This test runs independently of the SSH client and deployed daemon. Both
the protocol test and the SSH jobs must pass before release.

The paired-cluster `sftp-key-only-revocation` test opens key and password
sessions on the remote SSH endpoint. The help desk cannot revoke the key while
the account has a direct server assignment. After the administrator removes
that assignment, the help desk can revoke the key and still cannot revoke
the password. The key session must close and a fresh key login must fail.
Restoring the assignment must make the server visible through the original
password session. This check uses the server list so a file-transfer failure
cannot hide a credential regression.

### Management placement and disruption acceptance

The `management-placement` bucket uses the three-node `management` Kind profile
and performs no API login. `TestManagementPlacementAndDisruption` applies the
chart's web placement and API/web PDBs in an isolated namespace, with sleeping
fixture containers. It verifies real scheduling across labeled workers,
Unschedulable status for an impossible selector, one-at-a-time eviction during
a cordon, readiness of the surviving replica, and singleton API eviction. Node
labels and cordons are restored in cleanup. This validates scheduler/PDB behavior,
not application HA or storage migration.

`TestGameWorkerPoolAndQuota` first enables the operator worker policy with a
legacy server running. It checks that the rejected server can stop, that a
directly submitted out-of-bounds server gets no StatefulSet, and that a
valid partial override preserves template memory bounds on the worker Pod.
Two disposable games bind local volumes before the workers receive their
`NoSchedule` taints. Restic restores the original bytes on the current pool,
and a separate wipe empties the volume on an explicitly authorized historical
worker. The test observes where each Job Pod ran, checks its tolerations and
selectors, and verifies the data read-only against the original PVC and PV UIDs.
It then applies the production chart's game Pod
admission and tenant quota to an isolated namespace. A second Pod exceeds its
quota. When the test cordons the only game worker and evicts its game Pod, the
replacement stays Pending until a second worker joins the pool. Its allocating
process runs in a verified 32 MiB container cgroup. On the disposable Kind
worker, the test measures the Pod's hierarchical cgroup-v2 `memory.events`
before pressure and after a single container restart. The same Pod must record
increases in `max`, `oom` and `oom_kill`. The preceding container ID must match
the terminated game with exit 137. These counters distinguish a local limit
kill even when the runtime records the generic termination reason `Error`.

### Backup preparation acceptance

The `backup-preparation` bucket also uses the `management` Kind profile and zero
API logins. It verifies a real RWO copy on the game's node across two schedulable
workers, repository authentication failure before quiesce/authorization, retry after
repository recovery, token-gated Restic execution and restoration of a marker.
Kind local-path PV affinity supplies the storage placement constraint; this is
not an attachable CSI driver or multi-attach qualification. Unit/envtest regressions
cover stale worker/source identity, persisted budgets, delayed drainage, CSI
abort/reclamation, retained/replaced content and raw snapshot-source rejection.

### Backup archive acceptance (spec 041)

The `backup-archives` bucket (`backup_archives_e2e_test.go`, amd64 only, default
Kind profile) uses three API logins: one admin login per test and one viewer-role
login. `TestBackupArchives_Download` downloads a restic backup as tar.gz and zip
and checks the manifest and file checksums, a 400 for an unknown format, viewer
download with a 403 on upload, and the volume-snapshot refusal (Kind has no CSI
snapshots, so the test sets that Backup's status to Succeeded itself).
`TestBackupArchives_UploadRestore` checks that wrong-game, plain-without-game,
plain-for-another-game, unsafe (`../`) and interrupted uploads leave the server's
pod untouched and no staging claim behind, then restores a Gameplane archive and a
plain zip through `AwaitingConfirmation` and `:confirm`. Remote-cluster download
is not covered.

### Server security override acceptance

Two tests in the `operator` bucket (`test/e2e/buckets.sh`) cover module security
defaults and per-server overrides. `TestGameServer_SecurityOverrideAppliesOnRestart`
(`gameserver_security_e2e_test.go`) uses zero API logins. It checks that an override
sets the uid of the running pod, that the change stays pending without changing the
pod UID until a restart, and that a root override does not start while the cluster
ConfigMap `gameplane-security-settings` is off, and starts once it is `"true"`.
`TestAPI_SecurityOverride_PermissionAndRootRule` (`api_security_override_e2e_test.go`)
uses one admin login and one login as a user with a custom role (`servers:read`,
`servers:write`, later granted `servers:security`). It checks the 403 without
`servers:security`, the 403 for a root value while the cluster setting is off and
the 200 once it is on (via `PUT /security-settings?cluster=local`), the ConfigMap
value after each flip, and the audit rows for the flip and the refusal.

## Non-goals / boundaries

- Does **not** replace the unit or envtest tiers for any other module — it exercises integration behavior, not the exhaustive branch coverage those tiers own (this module carries no `.testcoverage.yml` coverage gate).
- Does **not** run by default on a developer machine or in ordinary `go build`/`go vet`/`go test` invocations — see the build-tag section below.
- Does **not** implement game-protocol parsing itself for anything beyond the CI `bot-fast` bucket's join proof; the deep per-game clients and heavy-game set live under `test/e2e/internal/` and are documented there.
- Does **not** own CRD business logic, RBAC rules, or protocol codecs — it only calls the real components' real surfaces and asserts on the outcome. Any behavior change belongs in `operator`, `api`, `agent`, `gameproto`, or the module the test is exercising.
- Heavy-resource games (the `bot-heavy` bucket; `buckets.sh` lists each test and why) are **deliberately never run in CI** — not on PRs, nightly, `schedule:`, or `workflow_dispatch:` — because of runner disk (~14GB) and download-size constraints. They are still bucketed (for discovery/audit), but "bucketed" is not evidence of "executed in CI"; see the comment above `bucket_bot_heavy` in `buckets.sh`.

## The `//go:build e2e` boundary — why this module is invisible to ordinary tooling

All 246 top-level `.go` files in this directory carry `//go:build e2e` (every `*_test.go` file plus the shared non-test helpers they depend on: `env.go`, `gameprobe_job.go`). Without `-tags=e2e`, the Go toolchain — `go build ./...`, `go vet ./...`, `gofmt`, an editor's language server, a plain `go test ./...` — silently skips every one of those files. This has a direct, previously-burned consequence: **`go vet ./...` does not compile envtest/e2e-tagged files**, so a bad import or a broken reference introduced here passes local checks and every other CI job cleanly, and only reddens the run once the dedicated e2e job compiles with the tag. There is no cheap local signal for a broken build in this module short of `go vet -tags=e2e ./...` (or, per the project's "nothing runs locally" rule, waiting for CI). Treat any change under `test/e2e/` as unverified until the e2e CI job runs it.

The golangci-lint job mirrors this: it must be invoked with `--build-tags=e2e` or it lints an effectively-empty package (the top-level package has no untagged files; the 97 untagged `.go` files under `internal/` and `cmd/` are separate packages).

## The bucket contract — the module's most important invariant

The `wake-hostport`, `network-isolation`, `monitoring`, `management-placement`
and `backup-preparation` audit buckets are registered in the change-based
selector with explicit component mapping and amd64-only selection-summary
rows. Each matrix leg skips cluster setup only when its selected test pattern
is empty; full-scope and affected-component runs must include the affected
buckets.

The `features-*` buckets (`servers`, `content`, `network`, `alerts`, `access`, `clusters`,
`storage`; amd64 only) hold the tests that close the gaps between `FEATURES.md` and the
older suites. `features.json` maps every feature to its tests, and `hack/feature_report.py`
checks that map and turns the logs of a run into one result per feature.
`deploy/kind/features.sh` installs what a bucket needs beside the default chart: a second
cluster for `features-clusters`, Prometheus for `features-alerts`, the CSI hostpath driver
for `features-storage`, the modules submodule and a dashboard image for `features-content`;
`features-network` runs on Cilium. `all.sh` (`make test-all`) runs every suite on one machine.

The CI report counts the `features-*` buckets, `wake-hostport`, `recovery`, `standalone`, `themes`, `bundled-db` and
`bundled-db-single` only when their exact
`run go e2e (<bucket>)` test step completes with success or failure. Skipped,
cancelled or absent test steps do not count as executed drills.

`buckets.sh` is the single source of truth for how CI's e2e suite is sharded into parallel jobs (`buckets.sh buckets` prints their names). Each bucket is a flat list of **exact Go function names** (e.g. `TestGameServer_MinecraftJavaBot_Joined`), and `buckets.sh regex <name>` turns that list into an **anchored** `^(A|B|...)$` regex passed to `go test -run`.

This is a name-matching contract, not a structural one:

- **Anchoring matters.** `^(...)$` is deliberate — an unanchored regex would let `TestGameServer` also match `TestGameServer_Cascading`, silently running one bucket's test inside another's job.
- **Renaming a `func Test...` breaks CI silently everywhere except the one place that catches it.** If a test is renamed without updating `buckets.sh`, the old name still matches nothing (dropping the test from every bucket) or the new name matches nothing in any bucket (same result) — either way, the compiler, `go vet`, and lint all stay green. The **only** thing that fails is `buckets.sh verify`, run as the dedicated "e2e bucket coverage" CI job: it greps `^func Test[A-Za-z0-9_]+` out of every `*_test.go` file (a flat directory, so a file grep is an exact inventory — see the comment on `suite_tests` in `buckets.sh`), diffs that set against the union of every bucket's list, and fails on any test that's in the suite but in no bucket, in more than one bucket, or bucketed but no longer present (deleted/renamed).
- **New tests must be added to a bucket in the same change.** There is no "unbucketed but intentional" escape hatch beyond the explicit, reviewed `unbucketed()` list in `buckets.sh` (currently the two hand-run tests `TestGameServer_Modpack_BlockedModManualDownload` and `TestGameServer_Modpack_FTBInstall`) — every addition there needs a stated reason.
- **Buckets are cut by login pressure, not feature area.** The API's login rate limiter is per-IP (burst 10, 5/min) and per-username (burst 6, 3/min), and every test in one job shares a single client IP through the shared `kubectl port-forward` — so a bucket's budget is bounded by admin logins, not CPU. `operator` does almost no logins and runs wide; each `api-*` bucket stays within roughly 7 admin logins so retries absorb overflow without exhausting the per-user burst. `ratelimit` deliberately drains the shared limiter and is intentionally its own last, non-parallel `go test` invocation so it doesn't starve every other test's logins.

## The `Env` helpers and context threading (`env.go`)

`Env` (built once per test process by `newEnv`/`newEnvForContext`, from `TestMain`) wraps the typed and dynamic Kubernetes clients plus shell-out helpers for operations the typed client makes awkward. As of this feature, the process-spawning helpers take an explicit `context.Context` and use `exec.CommandContext` rather than the unbounded `exec.Command`, binding each child process's lifetime to the work that started it instead of letting it outlive a cancelled or completed caller:

- **`Kubectl(ctx, args...)`** and **`KubectlWithStdin(ctx, stdin, args...)`** both run `exec.CommandContext(ctx, "kubectl", all...)`. Both still validate every argument up to a literal `--` separator against shell metacharacters (`|;&$\`<>()\\`) before building `all` — this is the caller-supplied-args gosec finding scoped by the `.golangci.yml` G204 exclusion on `env.go`: gosec can't see that the args come from the suite's own test code and are pre-validated, not from untrusted external input.
- **`tryPortForward(ctx, ns, target, remotePort)`** (the single-attempt implementation behind the public, retrying `PortForward`) also runs its `kubectl port-forward` child via `exec.CommandContext(ctx, ...)`. **The context passed here must outlive the call that starts the forward** — it only bounds the *maximum* process lifetime, not the normal teardown path. The returned `stop` func is the real owner of the forward's lifecycle: every caller `defer`/`t.Cleanup`s it well before the test (and therefore its context) ends. Binding the forward to anything shorter-lived than the test itself — e.g. a context scoped to just the readiness-poll loop — would risk the process being killed by context expiry out from under an in-flight caller still using the tunnel. A part of Gameplane that moved its port to TLS (spec 057) is reached through a relay in this process (`tls_forward.go`): tests keep naming the port from before (`svc/gameplane-api` 80) and get a plain local address, while everything from the relay to the part is TLS, verified with the install's authority and, on mTLS ports, with the certificate of the part that calls it in production. A release from before the move is still reached as it was. `APIHealthClient` asks the API's plain health port. `PortForward` retries `tryPortForward` up to 4 times on a fresh local port before giving up, tolerating a loaded self-hosted runner where a single attempt's readiness window is too short. `kubectl` picks the local port itself (`:<remotePort>`) and the helper reads it from its output, so two parallel tests can never end up on one tunnel.
- **`APIClient` initial login** may reopen its forward at most once when a typed dial error reports `ECONNREFUSED`, proving the local listener did not receive the request. The reconnect consumes an attempt from the existing seven-attempt login budget and remains bound to the test context. Read/write errors, resets, timeouts, ambiguous failures and HTTP errors retain their existing failure behavior (apart from the existing bounded HTTP 429 backoff). Established clients never reconnect or replay requests. `TestAPI_LoginTransportRefusalClassification` covers accepted and rejected transport errors in `api-auth` without consuming a cluster login.

## Conventions (already normative via `CLAUDE.md`, restated here for the module's own record)

- **`t.Parallel()`**: tests call it unless shared infrastructure requires serialization. The `ratelimit` bucket deliberately drains the shared login limiter; gateway parity temporarily changes the shared remote Helm release and trust; `wake-hostport` changes shared node scheduling and deletes the endpoint node; `restricted-workloads` upgrades the shared release and namespace admission policy; `postgres-availability` (`TestUpgrade_PostgresAvailability`) upgrades the shared release and interrupts PostgreSQL. These are documented exceptions.
- **Per-test unique resource names**: CRs, namespaces, and users a test creates get a name unique to that test run (commonly time-based, e.g. `CreateUser`'s `fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())`) so parallel tests never collide on a shared cluster.
- **`ociPushMu`**: a package-level mutex guarding tests that push through the shared, fixed-name `oras-push` Job (`module_e2e_test.go`, `module_verify_e2e_test.go`). Because the Job's name and namespace are fixed fixtures, two tests racing to apply/wait on it would stomp each other; `ociPushMu.Lock()`/`Unlock()` serializes them.
- Use `ensureResticCredentials(t)` for tests that only need the local `e2e-restic-creds` Secret. Use `ensureResticRepo(t)` for a local repository or `ensureResticRepoAt(t, env)` for an explicit cluster. Parallel tests share the first setup result for that environment. The paired archive test initializes both clusters independently. Each warm-up checks that the Secret in its own context supplies both Job keys before starting Restic.
- **Per-job login budget**: keep an `api-*` bucket to roughly 7 admin logins (see the bucket contract section above); tests observing raw login HTTP status codes (e.g. asserting a specific 429) must stay non-parallel so the status they observe isn't perturbed by a sibling test's concurrent login.

## Directory & package layout

```
test/e2e/
├── *_test.go                 # e2e test files, flat in the package, all //go:build e2e;
│                              # named by area (api_*, gameserver_*, backup*, module*, *_bot_e2e_test.go, ...)
├── buckets.sh                 # CI bucket source of truth (see above); also `verify`'s the mapping
├── env.go                     # Env: typed/dynamic k8s clients, Kubectl/KubectlWithStdin/PortForward,
│                              # APIClient (session+CSRF HTTP client), CreateUser, OCIPush helpers
├── gameprobe_job.go            # Launches the in-cluster game-bot probe Job (see internal/specs.md)
├── e2e_suite_test.go           # TestMain: cluster bring-up/reuse, chart install, shared fixtures
├── test_helpers_e2e_test.go    # Misc test-local helpers
├── gamebot_helpers_e2e_test.go # Shared helpers for the *_bot_e2e_test.go files
├── Dockerfile                  # Builds the in-cluster game-bot probe image (docker-bake target)
├── Dockerfile.fakeoidc         # Builds the e2e fake-OIDC issuer fixture image
├── fixtures/                   # YAML manifests applied via Env.ApplyYAML (oras-push Jobs, sample CRs, etc.)
├── testdata/                   # Static test fixtures (non-YAML)
├── cmd/                        # Standalone tools: db-soak, scale-bench, join-once
├── internal/                   # Per-game protocol clients + shared probe harness — see internal/specs.md
│   ├── fakeoidc/               # Fake OIDC issuer implementation (not part of the probe harness)
│   ├── probe/, protocol/, <game>/
├── run.sh                      # Runs join tests, one bucket or the suite on kind or a named cluster
├── joincoverage.sh, joincoverage_test.sh  # JoinDepth coverage reporting for the bot suite
└── go.mod, go.sum              # Standalone module; workspace-linked via go.work
```

## External interface / contracts

CI runs each live bucket with `go test -tags=e2e -count=1 -run <bucket regex>`.
The build cache can supply compiled packages. Each test must run against the
current cluster because a release image, policy or chart can change while
the Go test binary stays the same.

The suite reads these environment variables.

| Env var | Purpose |
|---|---|
| `GAMEPLANE_E2E_CLUSTER` | kind cluster name (default `gameplane-e2e`) |
| `GAMEPLANE_E2E_REQUIRE_GATEWAY` | `1` requires the real two-cluster gateway acceptance scenario; missing remote infrastructure is a failure |
| `GAMEPLANE_E2E_TAG` | image tag the chart is installed with (default `e2e`) |
| `GAMEPLANE_E2E_CONTEXT` | kubeconfig context to act in; overrides the derived `kind-<cluster>` default — set this (with `GAMEPLANE_E2E_REUSE_CLUSTER=1`-style bring-up) to run the suite against an existing cluster instead of kind |
| `GAMEPLANE_E2E_REUSE_CLUSTER` | `1` skips cluster create and destroy and uses the running cluster |
| `GAMEPLANE_E2E_KEEP_ON_FAILURE` | `1` keeps the cluster the run created when a test fails |
| `GAMEPLANE_E2E_CLUSTER_B` | name of the second kind cluster for the multicluster tests (default `gameplane-e2e-b`) |
| `GAMEPLANE_E2E_GAME_BOT` | set to run the game bot tests; they skip when unset |
| `GAMEPLANE_E2E_GAMES` | game scope: unset for `fastGameSet`, `all`, or a comma-separated list |
| `GAMEPLANE_E2E_BUNDLED_DB` | `1` lets the `TestBundledDB_*` drills run on their dedicated cluster |
| `GAMEPLANE_E2E_PROBE_IMAGE` | overrides the game-bot probe image |
| `GAMEPLANE_E2E_ARGOCD` | `1` adds the Argo CD subtest to the upgrade test |
| `GAMEPLANE_E2E_ARTIFACT_DIR` | directory for the capture-overhead results (default a temp dir) |
| `GAMEPLANE_E2E_WAKE_REPORTS` | directory for the cold-wake fleet reports |
| `GAMEPLANE_E2E_CF_BLOCKED_SLUG`, `_FILE_ID`, `_JAR` | inputs of the hand-run blocked-mod modpack drill |
| `GAMEPLANE_E2E_UNTURNED_GSLT` | Steam login token for the hand-run Unturned bot test |
| `KUBECONFIG` | standard kubeconfig path override, honored by `newEnvForContext`'s loader |

`run.sh` and the make targets around it run the suite on kind or on a
disposable cluster named by `REMOTE_KUBECONFIG` and `REMOTE_CONTEXT`. The
rules for that choice are in `deploy/kind/target.sh`: no default cluster, a
private kubeconfig with only the named context, and refusal of a Gameplane the
scripts did not install. `run.sh` lists the buckets and tests that only work on
kind; a new bucket or test that needs kind must be left out there too.
`docs/contributing.md` ("Test clusters") lists the commands.

### Key exported helpers on `Env` (env.go)

- **`Eventually(t, timeout, cond)`** / **`Consistently(t, duration, interval, cond)`** — the two polling primitives every status-convergence and invariant-holds assertion in the suite is built on.
- **`Kubectl`/`KubectlWithStdin`/`KubectlExec`** — shell out to `kubectl`, context-bound (see above).
- **`ApplyYAML(t, fixturePath)`** — applies a manifest from `fixtures/`.
- **`PodIsReady`, `CRDExists`** — typed/dynamic client lookups used by convergence checks.
- **`PortForward(t, ns, target, remotePort)`** — retrying wrapper over `tryPortForward`; returns `(localPort, stopFunc)`.
- **`APIClient(t, username, password)`** — logs in over a fresh port-forward (retrying through 429s with backoff, since the shared IP shares the login limiter across parallel tests), returns a session+CSRF-aware HTTP client whose `Do`/`Get`/`Post`/`Patch`/`Delete` attach `X-Gameplane-CSRF` on mutating methods.
- **Response reads:** `DoContext` closes response bodies after reading them. Complete responses preserve their status and bytes, including non-2xx statuses. A body read failure returns the response (including status and headers), partial bytes, and a wrapped method/path error. Callers must check that error before treating the body as complete; callers inspecting only status still receive a valid response. `TestAPIClient_DoContextResponseBody` exercises both cases through real local HTTP transport in the `recovery` bucket without panel logins.
- **`BootstrapAdmin(t, username, password)`** — runs the API's `bootstrap-admin` subcommand once per test process (`sync.Once`); a second call with a different credential pair fails loudly rather than silently using stale creds, since argon2id hashing inside the running pod is heavy enough that repeating it per test risks an OOM-kill.
- **`OCIPush`/`OCIPushFromFixture`** — apply a ConfigMap+Job fixture and wait for it to succeed; guarded by `ociPushMu` at call sites that share the fixed job name.
- **`CreateUser(t, admin, role, prefix)`** — creates a uniquely-named user via the admin `APIClient`; caller owns cleanup registration.

## Key invariants

1. **The `//go:build e2e` tag hides breakage from every tool except the dedicated e2e CI job.** No other gate — `go vet`, `gofmt`, ESLint-equivalent, the standard lint step — sees these files without `-tags=e2e`. See the boundary section above.
2. **Every test function name is bucketed exactly once, verified structurally, not by convention.** `buckets.sh verify` is the enforcement mechanism; a stray or duplicate entry fails CI, but only in that one job.
3. **A test's bucket is chosen for login pressure, not code area.** Moving a test between files does not require moving it between buckets; renaming the `func Test...` does, and must happen in the same change as the `buckets.sh` update.
4. **Process-spawning `Env` helpers are context-bound but the port-forward's process lifetime and its logical lifetime are deliberately decoupled.** `tryPortForward`'s `ctx` is a safety net (max process lifetime), not the primary teardown path — the `stop()` closure is. Passing a short-lived context risks killing an in-flight tunnel; not calling `stop()` leaks a `kubectl` child.
5. **Heavy games are bucketed but never CI-executed** — bucketing proves discoverability/audit, not that the games run in the default pipeline.
6. **This module owns no CRD/RBAC/protocol business logic** — every assertion here is a black-box observation of another module's real behavior; a failing e2e test's fix almost always lands in `operator`, `api`, `agent`, or `gameproto`, not here.

## Dependencies

**Internal (via go.work):** the outer suite imports `gameproto`, `gp-module`, `telemetryschema` and its own `internal/` protocol packages; the per-game probe binaries under `internal/` are built standalone with `GOWORK=off` (see `internal/specs.md`) and share no code with the agent or operator by design (Path B ground truth).

**External (from `go.mod`):**

| Module | Version | Purpose |
|---|---|---|
| `github.com/coder/websocket` | v1.8.17 | WebSocket client (console, log-tail, PTY tests) |
| `github.com/gopacket/gopacket` | v1.8.1 | PCAP/PCAPNG decoding (capture tests) |
| `github.com/klauspost/compress` | v1.21.0 | zstd and snappy codecs |
| `github.com/minio/minio-go/v7` | v7.4.1 | S3 client (object storage tests) |
| `github.com/pkg/sftp` | v1.13.13 | SFTP client |
| `github.com/sandertv/gophertunnel` | v1.64.1 | Minecraft Bedrock protocol |
| `golang.org/x/crypto` | v0.62.0 | SSH client and keys |
| `google.golang.org/protobuf` | v1.36.12 | protobuf encoding for game protocols |
| `k8s.io/apiextensions-apiserver` | v0.37.4 | CRD types |
| `k8s.io/utils` | v0.0.0-20260707023825-cf1189d6abe3 | Kubernetes helpers |
| `k8s.io/api` | v0.37.4 | Kubernetes core types |
| `k8s.io/apimachinery` | v0.37.4 | K8s API machinery (metav1, schema, dynamic) |
| `k8s.io/client-go` | v0.37.4 | Typed + dynamic Kubernetes clients |
| `sigs.k8s.io/yaml` | v1.6.0 | YAML handling for fixture parsing |

Verify from `test/e2e/go.mod`.

## Security considerations

- **`env.go`'s shell-metacharacter check is a defense against accidental, not adversarial, input.** All arguments originate from the suite's own test code; the check exists so a bad string interpolation in a test doesn't become a shell-injection-shaped bug, not because the module treats external actors as a threat.
- **`insecureCookieJar` (env.go) deliberately ignores the `Secure` cookie attribute** so the e2e HTTP client can carry the API's `Secure` session/CSRF cookies over the plain local end of the port-forward. This is a test-only accommodation for talking to a single localhost host; production still sets `Secure: true` and real browsers still enforce it.
- **`WriteAdminPasswordFile`** drops the bootstrapped admin password to `test/e2e/.tmp/admin-password` at mode `0600`, gitignored, solely so the (separate) Playwright suite can reuse the same credentials in live mode; it is not consumed by anything in this module's own Go tests.
- **`internal/satisfactory/app.go`'s gosec G402 exclusion** (TLS `InsecureSkipVerify`-shaped finding) belongs to the probe harness one level down — see `internal/specs.md` — not to this outer module.

## Testing & coverage

This module *is* a test tier; it carries no unit tests of its own and no `.testcoverage.yml` gate. Its own correctness is enforced by:

- **`buckets.sh verify`** — the "e2e bucket coverage" CI job, structural proof every test is in exactly one bucket.
- **CI's per-bucket jobs** — every bucket except `bot-heavy` runs against a real kind cluster (see the `e2e-*` jobs in `.github/workflows/ci.yaml`); `bot-heavy` is bucketed but never scheduled (see Non-goals).
- **`postgres-availability`** runs alone in the `e2e postgres` job, after `api-auth`, `api-roles` and `api-rbac` and before `postgres-pitr`, `postgres-upgrade` and `postgres-ha`. `TestUpgrade_PostgresAvailability` creates a user/session before migrating a live combined PostgreSQL Deployment from RollingUpdate to Recreate, watches API containers for overlapping writers, verifies the populated audit chain, then scales the database fixture down/up. A direct API Pod connection verifies failing readiness, healthy liveness, generic session 503s, no API restart, and recovery with the original session. It must not run in parallel with other tests because it upgrades the shared release and interrupts storage.
- **`upgrade-first-release`** runs `TestUpgrade_FromFirstRelease` on a dedicated amd64 cluster. It fills the published v0.2.0-beta.3, the first public release, and takes the documented way to the working tree: the published v0.6.5, the published v0.7.0 with the fenced access reset, then a plain upgrade that moves the Grafana dashboards to the monitoring add-on. At every stop the server, its volume, the administrator, a second account's role, the audit chain, the agent CA and the CRDs must survive.
- **`postgres-upgrade`** runs `TestUpgrade_PostgresFromPreviousRelease` on a dedicated cluster. It fences the published API, takes a custom-format dump, checks the independent audit head, activates the reset twice and verifies a single activation event and the recovery checkpoint. The upgraded API must accept the original session, preserve the primary role and settings, and show the retired namespace grant in the review queue.
- **Direct downloads** in `TestAPI_ModManifestInstallUpgrade` use the public README pinned by `modDownloadURL`. The agent's public-address policy remains active. Check the complete SHA-256 against the Git blob when changing that revision. The test must reject forged registry metadata before any file appears, accept an unmanaged install, refuse a duplicate with 409 and return the original bytes without catalog metadata. `TestGameServer_TModLoader_Mods` shares this check in the separate `bot-heavy` bucket. On a 502, look for the agent failure category in the test output. The test reads a bounded tail of the agent log and prints only a recognized category. It never repeats the failed install.
- **`joincoverage.sh`/`joincoverage_test.sh`** — reports which games/protocols the bot suite actually reaches JoinDepth on, cross-referenced with `internal/specs.md`'s JoinDepth model.

## References

- **`test/e2e/internal/specs.md`** — the per-game protocol client + probe harness layer this file cross-references rather than duplicates: Path A/Path B contract, JoinDepth model, per-game wire clients.
- **`test/e2e/buckets.sh`** — canonical bucket definitions; run `buckets.sh buckets`/`list`/`regex`/`verify` directly to inspect or debug the mapping.
- **`.golangci.yml`** — the G204 (`env.go`) and G402 (`internal/satisfactory/app.go`) gosec exclusions, and the `--build-tags=e2e` lint invocation.
- **`CLAUDE.md`** — "e2e test conventions" section (bucket requirement, `t.Parallel()`, shared-state guards, login budget) this file expands on.
- **`docs/contributing.md`** — human-facing test-tier overview.
- **`Makefile`** — `make test-e2e`, `make test-e2e-keep`, `make test-e2e-bucket BUCKET=<name>`, `make test-join`.
- **`deploy/kind/`** — cluster bring-up scripts (`cluster.yaml`, `e2e.sh`, `upgrade.sh`) this suite's `TestMain` and the `upgrade` bucket depend on.
