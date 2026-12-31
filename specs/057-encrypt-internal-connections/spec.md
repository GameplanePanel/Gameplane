# Feature Specification: Encrypt every internal connection

**Feature Branch**: `spec/057-encrypt-internal-connections`

**Created**: 2026-12-23

**Status**: Draft; OD-1 to OD-5 are settled (see `OPEN-DECISIONS.md`)

**Input**: User description: "No plain HTTP anywhere, internal links included. All communication between Gameplane parts is mTLS, and each part gets its own certificate from a single CA. Each part also checks who is calling. The Kubernetes API, players, RCON and outside services stay as they are."

## Problem

A browser reaches the panel over HTTPS, but HTTPS stops at the Ingress controller. Behind it, several connections between Gameplane's own parts carry passwords, session cookies and tokens in clear text and rely on the cluster network alone. Anyone who can read traffic between two machines of the cluster, or who runs a Pod that the network rules let through, can read or forge them.

Other connections are already protected with mutual TLS (mTLS), but with two separate certificate authorities (CAs), one shared client certificate for the API and the operator, and receivers that accept any certificate their CA signed without asking who holds it.

This feature gives the whole product one rule: every connection between two Gameplane parts is mTLS, each part has its own certificate from one CA, and each receiver lets in only the callers it expects.

Words used below:

- **Part**: a Gameplane process with its own role: web (nginx), API, operator, agent, capture sidecar, archive worker, gateway, SFTP endpoint, syslog bridge, telemetry receiver, DNS hub, DNS manager, tunnel, sentinel, MCP server.
- **Internal connection**: a network connection where both ends are Gameplane parts.
- **Install CA**: the single certificate authority of one cluster's Gameplane install. Each cluster has its own (OD-1).
- **Old authorities**: the agent CA and the DNS CA of an install made before this feature.
- **Transition release**: the first release with this feature. In it, an upgraded install trusts the old authorities and the new install CA side by side. **Closing release**: the next one, which stops trusting the old authorities (OD-4).
- **Caller check**: the receiving part reads the name in the caller's certificate and refuses a caller that is not on its own list.

### State today, checked on master `1e142bf` (v0.6.4)

Contract numbers are those of the website page "Component communication" (website#114).

| Connection | Contract | Today | Evidence |
|---|---|---|---|
| Web to API | 2 | Plain HTTP and WebSocket. Carries every login, cookie and file | `charts/gameplane/templates/web.yaml:41`, `api/cmd/main.go:628` |
| SFTP endpoint to API, same cluster | 4 | Plain HTTP. Carries SFTP passwords, the service token and session tokens. The chart turns the endpoint's safety check off | `templates/sftp.yaml:39` and `:110` |
| API to syslog bridge | 21 | Plain HTTP with a shared token. Carries every audit event | `templates/api.yaml:377` |
| API to bundled telemetry receiver | 22 | Plain HTTP with an optional token | `templates/api.yaml:394` |
| Web to API in the Docker Compose panel | 2 | Plain HTTP | `deploy/standalone/compose.yaml:32` |
| Ingress controller to web, or to the API when `web.enabled=false` | 1 | Plain HTTP | `templates/ingress.yaml:24`, `web/nginx.conf.template:91` |
| Metrics ports of API, operator, agent, tunnel, SFTP endpoint, telemetry receiver | 26 | Plain HTTP, no caller check except a token on the telemetry receiver | `templates/servicemonitors.yaml` |
| Health checks by the kubelet on API, operator, web, bridge, telemetry receiver, tunnel | none | Plain HTTP | `templates/api.yaml:603`, `operator.yaml:589`, `web.yaml:50` |
| API and operator to agents, capture sidecars, archive workers | 8 to 11 | mTLS from the agent CA. API and operator share one client certificate. Receivers accept any certificate of that CA | `templates/mtls.yaml`, `api.yaml:667`, `operator.yaml:615` |
| Gateway to agents, capture sidecars, archive workers | 13 | mTLS with a client certificate of the remote cluster's agent CA | `templates/gateway.yaml:230` |
| Central API to gateway | 12 | mTLS from a dedicated CA, with a check of the caller's exact identity | `api/cmd/gateway.go` |
| DNS hub to DNS managers | 19 | mTLS from a second CA, with a caller check | `templates/dns-tls.yaml:27` |
| DNS hub metrics | 26 | HTTPS, no client certificate | `dns/cmd/hub/main.go:179` |
| Bridge to the user's syslog collector | 21 | Plain by default, TLS is a setting | `audit-syslog-bridge/config.go` |

A remote SFTP endpoint and the MCP server in per-user mode already refuse a panel address that is not HTTPS. Agents fall back to plain HTTP when started without certificate flags (`agent/cmd/main.go:363`); the operator always sets them.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Nothing a user types crosses the cluster in clear text (Priority: P1)

An admin installs or upgrades Gameplane with the normal command and no new setting. From then on, a password typed in the dashboard or in an SFTP client, the session cookie, every audit event and every usage report are encrypted on every hop between Gameplane parts, and each end has proved who it is.

**Why this priority**: it is the request. The four plain connections carry the most sensitive data the panel has.

**Independent Test**: on a test cluster, record the traffic between the Pods while a user signs in on the dashboard, signs in by SFTP, changes a setting and a usage report is sent. Search the recording for the password, the cookie and the tokens.

**Acceptance Scenarios**:

1. **Given** a default install, **When** a user signs in on the dashboard and opens a console, **Then** the recording of traffic between web and API contains no readable request, cookie or password.
2. **Given** SFTP enabled in the same cluster, **When** a user signs in by SFTP with a password and uploads a file, **Then** nothing readable crosses between the SFTP endpoint and the API.
3. **Given** the syslog bridge enabled, **When** an audit event is delivered, **Then** it crosses to the bridge encrypted, and the bridge accepts it only from the API.
4. **Given** the bundled telemetry receiver enabled, **When** a report is sent, **Then** it crosses encrypted, and the receiver accepts it only from the API.
5. **Given** any part of a default install, **When** its open ports are listed, **Then** none answers plain HTTP to another Pod.
6. **Given** the Docker Compose panel, **When** it is started with its documented command, **Then** web and API talk over mTLS with no step added for the admin.

---

### User Story 2 - A stolen or misused certificate opens only its own doors (Priority: P1)

Each part has its own certificate. A receiver lets in only the parts that have a reason to call it. Whoever takes over the web Pod, or the SFTP endpoint, holds a valid certificate of the install CA and still cannot open a game server's console.

**Why this priority**: one CA without this check would make the product less safe than today, where the agent CA and the DNS CA are separate. The maintainer made it a condition of the single CA.

**Independent Test**: with each part's real certificate in turn, call every other part's port. Compare which calls succeed with the allowed-caller table of this spec.

**Acceptance Scenarios**:

1. **Given** the web part's certificate, **When** it is used to call an agent, a capture sidecar, an archive worker, a DNS manager, the bridge or the telemetry receiver, **Then** every call is refused before any request is read.
2. **Given** the SFTP endpoint's certificate, **When** it is used to call anything but the API, **Then** the call is refused.
3. **Given** the operator's certificate, **When** it calls an agent's console or file routes, which only the API uses, **Then** the outcome follows the allowed-caller table, and the API's and the operator's certificates are no longer the same.
4. **Given** a certificate from another Gameplane install or another cluster, **When** it calls any part, **Then** it is refused.
5. **Given** a caller with no certificate, **When** it connects to any internal port, **Then** the connection ends before any request is read.
6. **Given** a refused caller, **When** an admin looks at the receiver's logs and metrics, **Then** they see that a caller was refused, with its name, and no secret.

---

### User Story 3 - Upgrading a running install breaks nothing (Priority: P1)

An admin upgrades a panel with running game servers. They add no setting and create no certificate. Game servers keep running, players stay connected, and at no moment during the upgrade does the dashboard lose its consoles, files or backups for longer than a normal upgrade does today.

**Why this priority**: the change touches the trust between every pair of parts. A wrong order locks the API out of every agent, which looks like a broken cluster.

**Independent Test**: install the last published release with every optional part on, start game servers, upgrade to the new chart in each supported way, and use every connection during and after the upgrade.

**Acceptance Scenarios**:

1. **Given** a v0.6.4 install with running game servers, **When** it is upgraded to the transition release with Helm and no new value, **Then** it gets a new install CA, no game server restarts because of this feature, and every connection of this spec works on mTLS afterwards.
2. **Given** the transition release running, **When** nobody acts, **Then** every part, running game servers included, ends up with a certificate of the new CA, and the admin can see how many parts still use an old one.
3. **Given** an install where every part uses the new CA, **When** it is upgraded to the closing release, **Then** the old authorities are no longer trusted anywhere and their private keys are removed.
4. **Given** an install where some part still depends on an old authority, or an install that skipped the transition release, **When** an upgrade to the closing release is tried, **Then** it stops before changing anything, and the message names the parts and the step to take.
5. **Given** an upgrade in progress, where old and new versions of parts run side by side, **When** the dashboard is used, **Then** consoles, files and backups keep working.
6. **Given** an install whose admin supplied their own CA and client certificate through the existing settings, **When** it is upgraded, **Then** it keeps working, and the upgrade notes say what, if anything, the admin must supply now.
7. **Given** an install delivered by a tool that renders the chart without seeing the cluster (Argo CD, `helm template`), **When** the new version is applied, **Then** certificates are not replaced by new unrelated ones on each render, and the parts keep trusting each other.
8. **Given** an install with remote clusters behind gateways, **When** the central panel and the remote clusters are upgraded in either order, **Then** the remote servers stay reachable.
9. **Given** an install on the transition release, **When** it is rolled back to the previous release, **Then** the previous release works, because the old authorities and their certificates are still there.

---

### User Story 4 - Certificates renew themselves and can be replaced (Priority: P2)

No certificate needs an admin to remember a date. Each one is renewed well before it ends, and the part picks up the new one without a restart that interrupts players. An admin who believes a key leaked can replace one part's certificate, or the whole CA, with a documented procedure.

**Why this priority**: mTLS everywhere turns one forgotten expiry date into a full outage. It must be safe before it is everywhere.

**Independent Test**: issue certificates with a short life on a test cluster and watch a full renewal of every part while the panel is in use. Then run the documented CA replacement.

**Acceptance Scenarios**:

1. **Given** a certificate close to its end, **When** nobody acts, **Then** it is renewed and used, and no connection fails because of it.
2. **Given** a certificate that could not be renewed, **When** it has less than a set time left, **Then** the shipped monitoring alerts, and the alert names the part.
3. **Given** the documented CA replacement, **When** an admin follows it on a running install, **Then** every part ends on the new CA and no game server is restarted by it.
4. **Given** one part's leaked certificate, **When** the admin follows the documented replacement for that part, **Then** the old certificate is no longer accepted anywhere.

---

### User Story 5 - Metrics, health checks and the Ingress follow the same rule (Priority: P2)

The ports that serve metrics and health checks, and the hop from the Ingress controller to web, no longer answer plain HTTP either. Metrics move to mTLS, with a certificate the chart issues for monitoring. Health checks are the one named exception: the kubelet cannot present a certificate, so each part keeps a plain port that says only whether it is healthy (OD-2). The Ingress controller is the user's, not a Gameplane part: it reaches web over HTTPS and is not asked for a certificate (OD-3).

**Why this priority**: they carry less than User Story 1. They still fall under "no plain HTTP anywhere", with the one exception the maintainer chose.

**Independent Test**: list every listening port of every part and try a plain HTTP request from another Pod; scrape metrics with the shipped monitoring settings; open the dashboard through the Ingress.

**Acceptance Scenarios**:

1. **Given** the shipped monitoring settings, **When** Prometheus scrapes, **Then** every Gameplane target is up over mTLS, with the monitoring certificate the chart issued.
2. **Given** a Pod without the monitoring certificate, **When** it requests any part's metrics, **Then** it is refused.
3. **Given** a default install, **When** Kubernetes checks the health of each part, **Then** the checks pass on a port that answers only healthy or not healthy.
4. **Given** a health check port, **When** any other path or method is requested, or a request body is sent, **Then** nothing but a status is returned: no version, name, count, metric or error text.
5. **Given** the chart's Ingress with ingress-nginx, **When** a browser opens the dashboard, **Then** the Ingress controller reaches web over HTTPS, with no setting added by the admin.
6. **Given** an install with Traefik or another documented Ingress controller, **When** the admin applies the documented setting, **Then** the dashboard works over HTTPS to web, and before that the failure message in the upgrade notes matches what they see.
7. **Given** any Pod in the cluster, **When** it sends plain HTTP to web's port, **Then** it gets no dashboard page and no proxied API answer.

---

### Edge Cases

- A game server that was stopped or asleep during the whole transition release starts after the closing release: it must start with a certificate of the new CA and work.
- A caller presents a valid certificate of an old authority during the transition: the receiver has no part name to check in the old shared client certificate, so the plan states what an old certificate may still do and for how long.
- A short-lived part (archive worker, file Pod for a stopped server, backup helper) starts in the middle of a CA replacement.
- The clock of one machine is wrong by minutes or hours: the error must say that the certificate is not valid yet or expired, not "connection refused".
- A part restarts while its certificate is being replaced on disk.
- `web.enabled=false`: the Ingress points at the API directly. The API then serves a second, HTTPS-only port for the Ingress controller, separate from its mTLS port (OD-3).
- Two Gameplane installs in one cluster, or two clusters with the same namespace and Service names: a certificate of one must not be accepted by the other.
- An admin copies the install CA's private key out of the cluster: this spec cannot prevent it; the documentation must say which Secret to protect and who can read it.
- A part's certificate Secret is deleted by hand: it must come back without a reinstall.
- A long-lived connection (console WebSocket, large upload, SFTP session) is open when a certificate is renewed: it must not be cut.
- A user runs a service mesh that already encrypts Pod traffic: Gameplane's own mTLS must still work inside it.
- The Docker Compose panel has no Kubernetes to issue or renew certificates.

## Requirements *(mandatory)*

### Functional Requirements

**The rule**

- **FR-001**: Every internal connection MUST use mTLS: both ends present a certificate issued by the install CA, and each end verifies the other's.
- **FR-002**: No part MUST listen for plain HTTP on any address another Pod can reach, except its health check port (FR-034, OD-2).
- **FR-003**: There MUST be no setting that turns mTLS off for an internal connection, and no fallback to plain HTTP when a certificate is missing or invalid. A part without a usable certificate MUST refuse to start, with a message that names what is missing.
- **FR-004**: The connections that are plain today MUST be covered: web to API, SFTP endpoint to API in the same cluster, API to syslog bridge, API to the bundled telemetry receiver, and web to API in the Docker Compose panel.
- **FR-005**: The connections that already use mTLS (contracts 8 to 13 and 19) MUST move to the same CA, certificate and caller-check rules. The connection from the central API to a remote gateway (contract 12) crosses two clusters: it keeps the trust set up when the cluster is registered and its check of the caller's exact identity (OD-1).
- **FR-006**: The API's main port MUST accept mTLS only. A request that reaches it MUST come from a part on its allowed-caller list. Only when `web.enabled=false` does the API open a second port for the Ingress controller, under the rules of FR-035.
- **FR-007**: Internal connections MUST use TLS 1.3. The plan may keep TLS 1.2 on a named connection only with a written reason.
- **FR-008**: A part that calls another MUST verify that the certificate it receives belongs to the part and, where there is one per game server, to the server it meant to reach.

**One CA, one certificate per part**

- **FR-009**: One install MUST have one CA for its internal connections. The separate agent CA and DNS CA MUST end. Each cluster has its own CA; no CA private key is shared between clusters (OD-1).
- **FR-010**: Each part MUST have its own certificate and private key, with a name that says which part it is and, for per-server parts, which server and namespace. No two parts MUST share a private key. The API and the operator MUST stop sharing a client certificate.
- **FR-011**: Certificates MUST be created without any action or value from the admin, on a new install and on an upgrade.
- **FR-012**: The CA's private key MUST be readable only by the part that issues certificates and by cluster administrators. Parts that only use a certificate MUST NOT be able to read it.
- **FR-013**: An admin MUST still be able to supply their own CA, as the `api.agentMTLS` settings allow today. The supplied CA then is the install CA for every internal connection. An upgraded install that already supplies its own CA keeps it as the install CA; only the DNS CA is an old authority for it.
- **FR-014**: A certificate of one install MUST NOT be accepted by another install, including another install in the same cluster.

**Caller checks**

- **FR-015**: Every receiving part MUST have a fixed list of the parts allowed to call it and MUST refuse every other caller during the handshake or before reading the request. A valid certificate of the install CA is not enough.
- **FR-016**: The allowed-caller lists MUST be, unless the plan shows a caller this table missed:

| Receiver | Allowed callers |
|---|---|
| API main port | web, SFTP endpoint, MCP server in per-user mode when it runs in the cluster |
| Web port; API's Ingress port when `web.enabled=false` | anyone over HTTPS, no client certificate asked (OD-3); users are checked by their session as today |
| Agent | API, operator, gateway of the same cluster |
| Capture sidecar, diagnostic capture Pod | API, operator, gateway of the same cluster |
| Archive worker, file Pod of a stopped server | API, gateway of the same cluster |
| Gateway | the central API registered for that cluster |
| DNS manager | DNS hub |
| Syslog bridge | API |
| Telemetry receiver, ingest port | API |
| Metrics ports | the monitoring identity (OD-2) |

- **FR-017**: Where a route is used by one caller only (for example the agent's console routes by the API, its backup pause routes by the operator), the plan MUST state whether the list is per port or per route, and tests MUST cover the choice.
- **FR-018**: The tokens that exist today on these connections (SFTP service token, bridge token, telemetry token, user sessions) MUST keep working as a second check. Removing one is not part of this feature.
- **FR-019**: The API MUST keep taking the browser's address from the web part only, and MUST apply `api.trustedProxies` as today.
- **FR-020**: A refused caller MUST be logged with the name from its certificate and counted in a metric. No certificate content beyond its name and no secret MUST be logged.

**Existing installs**

- **FR-021**: An upgrade from the last published release MUST need no new value and no manual step for an install that uses generated certificates.
- **FR-022**: An upgraded install MUST get a new install CA. In the transition release every part MUST trust the old authorities and the new CA side by side, and every certificate MUST be re-issued from the new CA in the background, without restarting game servers and without a moment where a new part refuses an old one or the reverse (OD-4).
- **FR-022a**: During the transition, a certificate of an old authority MUST be accepted only on the connections where it is valid today. It MUST NOT open the connections this feature adds (web, SFTP endpoint, bridge, telemetry receiver, metrics).
- **FR-022b**: The admin MUST be able to see, in the dashboard or the shipped monitoring, how many parts still use a certificate of an old authority, and which.
- **FR-022c**: The closing release MUST stop trusting the old authorities and MUST remove their private keys. Its upgrade MUST stop before changing anything, with a message that names the parts and the step, when a part still depends on an old authority or when the install comes from a release older than the transition release.
- **FR-022d**: A new install MUST have only the install CA from the start, with no old authority and no transition.
- **FR-023**: Game servers that were stopped or asleep during the upgrade MUST work when they start later, without a manual step.
- **FR-024**: Installs rendered without access to the cluster (Argo CD, `helm template`, Flux) MUST get stable certificates: a new render MUST NOT replace the CA or issue certificates the running parts do not trust.
- **FR-025**: A rollback from the transition release to the previous release MUST leave a working install. The upgrade notes of the closing release MUST say that a rollback past the transition release is not supported.
- **FR-026**: Remote clusters and the central panel MUST keep working when upgraded in either order, within one release of difference.
- **FR-027**: The change MUST be marked as breaking in the changelog if any install needs an action, and the upgrade notes MUST say which installs (own CA, Argo CD, remote clusters, own Prometheus, own Ingress settings).

**Lifetime**

- **FR-028**: Every certificate MUST be renewed without anyone acting, before a third of its life is left, and the part MUST start using the new one without dropping open connections.
- **FR-029**: The shipped monitoring MUST show the time left on every part's certificate and on the CA, and MUST alert before one ends.
- **FR-030**: The documentation MUST give tested procedures to replace one part's certificate and to replace the CA on a running install, without restarting game servers.
- **FR-031**: A deleted certificate Secret MUST be created again without a reinstall.

**Docker Compose panel**

- **FR-032**: The Docker Compose panel MUST use mTLS between web and API, with certificates created at first start and renewed or re-created without the admin editing a file.

**Metrics and health checks** (OD-2)

- **FR-033**: Every metrics port MUST be served over mTLS and MUST accept only the monitoring identity. The chart MUST issue a certificate for monitoring, and the shipped `ServiceMonitor` and NetworkPolicy objects MUST work with it out of the box. The upgrade notes MUST tell users with their own scrape settings what to add.
- **FR-034**: Health checks MAY stay on plain HTTP, on a port that serves nothing else. That port MUST answer only whether the part is healthy or ready, as a status with no body content beyond a fixed word, MUST accept no input that changes anything, and MUST NOT share a port with metrics, the API or any other route. Where a part's health and metrics share a port today (tunnel), they MUST be separated.
- **FR-034a**: The telemetry receiver serves its metrics on the same port as its dashboard, which people open in a browser through their own Ingress. Its metrics MUST follow FR-033. The dashboard itself MUST no longer be served over plain HTTP and follows the answer to OD-3, since its caller is the user's Ingress controller.

**Ingress** (OD-3)

- **FR-035**: The web part MUST serve HTTPS only, with a certificate of the install CA, and MUST NOT require a certificate from its caller. The chart's Ingress MUST reach it over HTTPS with ingress-nginx without any value from the admin.
- **FR-035a**: The documentation MUST give the setting for the other common Ingress controllers (at least Traefik and a Gateway API controller), how the controller can verify web's certificate, and, as optional hardening, how to give the controller a client certificate. The upgrade notes MUST tell users of other controllers what to set before upgrading.
- **FR-035b**: With `web.enabled=false`, the API's port for the Ingress controller MUST follow FR-035 and MUST serve only the routes that the web front end would pass on: those of a browser, and those the SFTP endpoint of a remote cluster calls through the public address.

**Proof**

- **FR-036**: A check in CI MUST fail when a chart template, a Compose file or a part's defaults contain a plain `http://` address for an internal connection, or when a part opens a listener without TLS that this spec does not list as allowed.
- **FR-037**: End-to-end tests MUST record traffic between Pods during sign-in, SFTP sign-in, an audit delivery and a telemetry report, and MUST find no readable secret.
- **FR-038**: End-to-end tests MUST try every part's certificate against every receiver and compare the result with the table of FR-016.
- **FR-039**: End-to-end tests MUST upgrade a populated install of the last published release with every optional part on, by `helm upgrade` and by applying a rendered chart, to the transition release and then to the closing release, and use every connection during and after each. They MUST also try the closing release directly from the last published release and see it refused.
- **FR-040**: A test MUST renew every certificate, and replace the CA, on an install in use.
- **FR-041**: The documentation MUST be updated in the same release: `docs/security.md`, `docs/architecture.md`, the credential rotation guide, the Ingress guide, the monitoring guide, and the website page "Component communication" (its maps, its "Connections without TLS" table and contracts 1, 2, 4, 8 to 13, 19, 21, 22 and 26).

### Key Entities

- **Install CA**: the authority that signs every part's certificate in one install. It has a private key, a lifetime and one issuer.
- **Part certificate**: a certificate and private key for one part, with the part's role in its name, and the server and namespace for per-server parts. It has a lifetime and is renewed.
- **Allowed-caller list**: for each receiving part, the roles that may call it. It is fixed by the product, not a setting.
- **Trust during a change**: the period in an upgrade or a CA replacement where a part accepts both the old and the new authority. For upgraded installs it lasts one release (OD-4).

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: In a recording of all traffic between the Pods of a default install with every optional part on, 0 passwords, cookies, tokens or audit events are readable.
- **SC-002**: 0 ports of Gameplane parts answer a plain HTTP request from another Pod, apart from the health check ports, each of which returns only a status (OD-2).
- **SC-003**: 100% of the calls that FR-016 does not allow are refused in the test of FR-038, and 100% of the allowed ones succeed.
- **SC-004**: A new install and an upgrade both need 0 new values and 0 manual steps for certificates.
- **SC-005**: During the upgrades of FR-039, to the transition release and then to the closing release, 0 game servers restart because of this feature, and the dashboard's consoles, files and backups are unavailable for no longer than during an upgrade between two releases today.
- **SC-006**: Every certificate is renewed while the panel is in use with 0 failed requests and 0 dropped console or SFTP sessions.
- **SC-007**: Opening the dashboard, opening a console and uploading a 1 GB file take no more than 5% longer than on v0.6.4, and the control plane uses no more than 30 MiB of extra memory in total.
- **SC-008**: An admin who follows only the documentation replaces the CA of a running install in under 15 minutes, with 0 restarted game servers.

## Assumptions

- **Settled by the maintainer, 2026-12-23**: all communication between Gameplane parts is mTLS; each part has its own certificate from a single CA; each part checks who is calling; the Kubernetes API, player traffic, RCON and outside services stay as they are. Earlier (2026-11-30): no plain HTTP anywhere, internal links included.
- nginx stays as the web part. Merging web into the API, or other changes to which part talks to which, are not part of this feature.
- No new dependency is required from the user (for example cert-manager). Gameplane issues its own certificates, as the chart and the operator do today for agents.
- The tokens on today's connections stay; mTLS is added in front of them.
- Tunnel and sentinel open no connection to another Gameplane part today (only to the Kubernetes API, relays and the game). The tunnel gets a certificate for its metrics port (OD-2); the sentinel serves no metrics.
- The MCP server in cluster mode talks only to the Kubernetes API and has no network port. In per-user mode it reaches the panel's public HTTPS address; when it is pointed at the API inside the cluster it falls under FR-016.
- The mobile app and browsers reach the panel through its public address and are not internal connections.
- A local developer setup (`make web-dev`, port-forwards in end-to-end tests) reaches the API's main port directly today. The plan gives developers and tests a way that keeps FR-003 true for real installs.

### Overlap with spec 039 (Gameplane#1237, sftp#11), not merged

Checked at #1237 head `58061af` (2512 files, conflicts with master today). This spec does not edit those PRs. Files both would change:

- `api/cmd/main.go` (the API's listener and flags), `agent/cmd/main.go`.
- `charts/gameplane/templates/api.yaml`, `sftp.yaml`, `operator.yaml`, `gateway.yaml`, `_helpers.tpl`, `validate.yaml`, `NOTES.txt`, and `values.yaml`.
- `api/internal/audit/audit.go` (audit delivery).
- `docs/security.md`, `docs/architecture.md`, `deploy/kind/upgrade.sh`.
- In the sftp repository: `internal/apiclient/client.go` (the client this spec gives a certificate) and `specs.md`.

The plan states which tasks wait for 039 or must be merged around it. The maintainer's earlier choice to hold the second HTTPS-only change until 039 lands suggests the same order here.

## Out of Scope

- Connections to things Gameplane does not control: the Kubernetes API, player traffic and game protocols, the console link between an agent and its game inside the Pod, tunnel relays, sign-in providers, notification targets, mod registries, module sources, DNS providers, S3 audit storage.
- The browser's connection to the Ingress controller, and the panel's public certificate.
- The connection to the database. Spec 055 covers the bundled database; a user's own PostgreSQL follows its connection string.
- Backup repositories reached over `http://`, and module or theme sources over HTTP: the second HTTPS-only change, held until spec 039 lands.
- The bridge's hop to the user's syslog collector, where TLS stays a setting, because the collector is the user's. The documentation keeps recommending it.
- Encrypting stored data.
- Removing nginx, or reducing the number of parts or connections.
- Replacing the tokens on internal connections with certificates alone.
