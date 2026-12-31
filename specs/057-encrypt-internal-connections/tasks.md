# Tasks: Encrypt every internal connection (spec 057)

**Input**: `specs/057-encrypt-internal-connections/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 to OD-5 settled, no open decision.

**Tests**: required by the constitution (Principle I), FR-036 to FR-040 and the coverage gates. They run in CI only; locally only `go build ./...`, `npx tsc --noEmit` and chart renders. Any change to an existing test, and the new test files of each PR, need the maintainer's sign-off on a card (file, before and after, why) before they are pushed. No test uses `InsecureSkipVerify` or a plain listener.

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**User stories**: US1 nothing a user types crosses the cluster in clear text (P1); US2 a stolen or misused certificate opens only its own doors (P1); US3 upgrading a running install breaks nothing (P1); US4 certificates renew themselves and can be replaced (P2); US5 metrics, health checks and the Ingress follow the same rule (P2).

US2 and US3 come before US1. All three are P1; the caller check and the two-authority handling must exist on the links that already use mTLS before a new link can trust the single CA, or the web part's certificate would open agents.

**Pull requests**: a GitHub stack in Gameplane, each part green by itself, plus one PR in a component repository where marked. A component PR merges first; its pointer bump is part of the Gameplane PR of the same step.

| PR | Branch | Tasks | Component PRs |
|---|---|---|---|
| 1 | `feat/057-1-issuer` | T001 to T022 | |
| 2 | `feat/057-2-existing-links` | T023 to T049 | capture-sidecar, dns |
| 3 | `feat/057-3-new-links` | T050 to T075 | sftp, audit-syslog-bridge |
| 4 | `feat/057-4-metrics` | T076 to T086 | tunnel |
| 5 | `feat/057-5-ingress` | T087 to T093 | |
| 6 | `feat/057-6-proof-docs` | T094 to T116 | website |
| 7 | `feat/057-7-closing` | T117 to T126 | capture-sidecar, dns |

The first release that contains PR 2 is the **transition release**. PR 7 is opened only after a release with PRs 1 to 6 is published, and ships in the release after (the **closing release**). PRs 3, 4 and 5 do not depend on each other.

**Charts**: spec 058 ships first (its OD-5). DNS, SFTP, the MCP server, the syslog bridge, the telemetry receiver, monitoring and node diagnostics are add-on charts, `charts/gameplane-<name>/`. The main chart cannot see at render time which of them is installed, so the issuer's part list also covers parts that an add-on brings. Tasks that name a chart path moved by the split carry a note.

---

## Phase 1: Setup

- [X] T001 Create `feat/057-1-issuer` from current `master`. Check whether PR #1237 (spec 039), sftp#11 or spec 055 merged; if so, correct the file names and line references in `specs/057-encrypt-internal-connections/research.md` and in the tasks below before writing code. _Built on the spec 058 stack, before it merged._
- [X] T002 [P] Check every port number proposed in `specs/057-encrypt-internal-connections/contracts/ports.md` against the container ports, Service ports and NetworkPolicies of `charts/gameplane/templates/` and `charts/gameplane-*/templates/` and against the operator's pod builders. Correct the contract where a number is taken. Names are fixed; numbers may change. _Chart path changed by spec 058._
- [ ] T003 [P] Measure on a kind cluster built from `master` and write the numbers into `specs/057-encrypt-internal-connections/research.md` R14: time for a changed Secret to reach a running Pod (kind and k3s), packaged chart size against Helm's limit, and the time of `helm upgrade` from v0.6.3 to v0.6.4 with the dashboard polled once a second (the baseline of SC-005). _Measured on kind, against the spec 058 stack. k3s and the upgrade v0.6.3 to v0.6.4 are not measured (R14)._
- [ ] T004 [P] Record the baseline of SC-007 on v0.6.4 with the scalability suite's tools: dashboard open, console open, 1 GB upload, and control-plane memory. Store method and numbers in `specs/057-encrypt-internal-connections/research.md` R14. _The baseline is the spec 058 stack, which this feature sits on, and requests by script. Opening a console is not measured (R14)._

## Phase 2: Foundational, the issuer (blocks every story)

**Goal**: one CA per install and one certificate per part exist and renew themselves. Nothing uses them yet.

### Shared module

- [X] T005 Create the Go module `pki/` (`pki/go.mod`, standard library only), add it to `go.work`, to `GO_MODULES` in `Makefile`, to the coverage list in `CLAUDE.md` and `AGENTS.md` with a minimum of 90, and to `.testcoverage.yml` handling as the other shared modules. _The root and `pki/issuer` use the standard library only; `pki/kubestore` uses client-go._
- [X] T006 `pki/identity.go`: build and parse the URI of `contracts/identities.md` (control-plane and per-server form), refuse no URI, several URIs, a wrong trust domain or an unknown shape; the role constants.
- [X] T007 `pki/issue.go`: create a CA (ECDSA P-256, 10 years), issue a leaf (ECDSA P-256, one URI, DNS names, server or client or both usages, valid from one hour before), fingerprint of a CA, time left on a certificate. Accept an RSA or ECDSA supplied CA.
- [X] T008 `pki/load.go`: loader that reads `tls.crt`, `tls.key` and `ca.crt` again for each handshake from one `..data` generation, modelled on `agent/internal/auth/auth.go`; refuses new handshakes on broken material; never falls back. _In `pki/source.go`._
- [X] T009 `pki/server.go` and `pki/client.go`: `ServerConfig(loader, allowedRoles...)` and `ClientConfig(loader, expectedRole, target)` with TLS 1.3, session tickets off, the check in `VerifyConnection`, the counter `gameplane_tls_refused_callers_total` with the four reasons, and the log line of FR-020. _In `pki/tls.go`. The parts log and count through a callback; the counter comes with the first receiver (PR 2)._
- [X] T010 [P] Unit tests `pki/*_test.go`: every refusal reason, a certificate of a second CA, a per-server certificate presented for another server or namespace, reload while connections are open, a half-written Secret, clock tolerance. Fuzz the URI parser.

### Issuing loop

- [X] T011 `pki/issuer/issuer.go`: reconcile one part entry into its Secret (layout and annotations of `contracts/identities.md`): create when missing, renew at `renewBefore`, restore when deleted or changed by hand, delete a managed Secret whose role left the list, never touch a Secret without the `managed-by` annotation.
- [X] T012 `pki/issuer/ca.go`: create `gameplane-ca` when missing and no CA is supplied; use `pki.caSecretRef` as it is and never write to it; report a supplied Secret that is missing or lacks a key in the status and issue nothing; publish `gameplane-ca-bundle`.
- [X] T013 `pki/issuer/status.go`: write `gameplane-pki-status` with the keys of `contracts/transition.md`, and export `gameplane_pki_certificate_not_after_seconds`, `gameplane_pki_ca_not_after_seconds` and `gameplane_pki_legacy_dependents`. _The status is in `pki/issuer/issuer.go`, the metrics in `operator/internal/controller/partcerts.go`. `phase` and the legacy fields come with the transition in PR 2._
- [X] T014 `operator/internal/controller/partcerts_controller.go`: run the issuer for the release namespace from the ConfigMap `gameplane-pki-parts`, as leader only, with a watch on the managed Secrets and a pass at least once an hour; register it in `operator/cmd/main.go` with flags for lifetime and renewal. _`operator/cmd/partcerts.go`; a pass every 15 seconds with reads by name instead of a watch, which would need the right to list Secrets._
- [X] T015 `api/cmd/pki.go`: subcommands `pki serve` (the same loop, for a chart without an operator) and `pki files --dir` (writes the Docker Compose layout of `data-model.md` and renews in a loop); mount them in `api/cmd/main.go`.
- [X] T016 [P] Envtest `operator/internal/controller/partcerts_envtest_test.go`: first issue, renewal with a short lifetime, deleted Secret restored, role removed from the list, supplied CA untouched, supplied CA missing, two operator replicas issue once, operator restart in the middle of a pass.
- [X] T017 [P] Tests `api/cmd/pki_test.go` for `pki files`: first start, restart keeps the CA, removed directory re-created, file modes, renewal.

### Chart

- [X] T018 `charts/gameplane/templates/pki.yaml`: ConfigMap `gameplane-pki-parts` with one entry per part of the main chart and per add-on chart that can be installed beside it (roles and Secret names of `contracts/identities.md`), Role and RoleBinding `gameplane-pki` limited to the named Secrets, and the Deployment `gameplane-pki` only when the chart installs no operator. Helper for the part list in `charts/gameplane/templates/_helpers.tpl`. _Chart path changed by spec 058._
- [X] T019 `charts/gameplane/values.yaml` and `values.schema.json`: the `pki.*` values of `contracts/chart-values.md`, the alias with `api.agentMTLS.caSecretRef.name`, and the two render failures in `charts/gameplane/templates/validate.yaml`. _The chart has no `values.schema.json`; the templates check the values._
- [X] T020 [P] Chart tests `charts/tests/check_pki.py`: the part list for every combination of optional parts, the Role names exactly the listed Secrets, no certificate or key in any rendered template, two renders without cluster access are identical, `gameplane-pki` present only without an operator. Add it to the chart test job.
- [x] T021 Measure with the issuer in place and write into `research.md` R14: time from `helm install` to all Pods ready when Pods wait for their Secret, memory of the issuing loop in the operator and of `gameplane-pki`, chart size. If Pods wait longer than a default install does today, add the issuer as an install hook and say so in `plan.md`. _Pods wait about 3 s; no hook needed (R14)._
- [X] T022 Update `operator/specs.md`, add `pki/specs.md`, and list the new module in `docs/layout.md` and `docs/agent-architecture.md`. Open PR 1 with labels `type: feature`, `area: operator`, `area: chart`, `area: shared`. No changelog entry yet: nothing a user notices.

**Checkpoint**: every install has `gameplane-ca`, one Secret per part and a status object. All connections work exactly as before.

---

## Phase 3: US2, a stolen or misused certificate opens only its own doors (P1)

**Goal**: every receiver that uses mTLS today checks the caller's role, and every caller checks the role and the server it reached.

**Independent test**: quickstart part 2 on the links that exist today: the operator's certificate cannot open a console, and a certificate of another server is refused.

- [x] T023 [US2] `agent/internal/auth/auth.go`: build the server configuration with `pki.ServerConfig` for the roles `api`, `operator`, `gateway`, and put the caller's role into the request context. Keep the existing reload tests green without editing them.
- [x] T024 [US2] `agent/internal/auth/routes.go` and the route registration in `agent/cmd/main.go`: the three route groups of `contracts/allowed-callers.md`; a role outside its group gets `403` with a fixed body and is counted.
- [x] T025 [US2] `agent/cmd/main.go`: remove the start without certificates and the `--api-token-file` fallback (research R15); a missing file stops the agent with a message that names it. Add `callerCheck: true` to the answer of `GET /v2/pods/{uid}/identity` where `agent/cmd/main.go` serves it.
- [x] T026 [P] [US2] `agent/internal/archive/`: the archive worker and the file Pod accept `api` and `gateway` only.
- [x] T027 [P] [US2] Tests `agent/internal/auth/routes_test.go` and `agent/internal/auth/caller_test.go`: each role against each route group, no certificate, another install's CA, another server's certificate on the caller side.
- [x] T028 [US2] `operator/internal/controller/agent_certs.go`: issue per-server certificates with `pki` (ECDSA, URI name, 90 days, `ca.crt` in the Secret, the `authority` annotation), for agent, capture, archive worker, file Pod and tunnel. Keep the RSA path for Secrets that stay `legacy` (T037).
- [x] T029 [US2] Callers present their own certificate and verify role, namespace and server: `api/internal/ws/transport.go`, `api/internal/ws/dialer.go`, `api/internal/ws/gateway_client.go`, `api/internal/workerconn/workerconn.go`, `api/cmd/gateway.go`, and the operator's agent client in `operator/internal/controller/`. The API and the operator stop sharing a client certificate (FR-010).
- [x] T030 [US2] Chart: mount `gameplane-pki-api`, `gameplane-pki-operator` and `gameplane-pki-gateway` in `charts/gameplane/templates/api.yaml`, `operator.yaml` and `gateway.yaml`; remove the `gameplane.mtlsChecksum` roll for the new Secrets since they reload.
- [x] T031 [P] [US2] **capture-sidecar PR**: role check in `internal/auth/tls.go` (own copy of the check, about 60 lines, with tests), allowed `api`, `operator`, `gateway`; `callerCheck` in `internal/httpserver/identity.go`; update `specs.md`. _Built without `callerCheck` in the capture sidecar: it has a certificate of its own, so nothing waits for it._
- [x] T032 [P] [US2] **dns PR**: `internal/managerapi/tls.go` accepts the role `dns-hub` from the install CA; `internal/managerclient/client.go` verifies the role `dns-manager`; update `specs.md`.
- [x] T033 [US2] `charts/gameplane-dns/templates/dns.yaml`, `_helpers.tpl`: hub and managers mount their issued Secrets (`gameplane-pki-dns-hub`, `gameplane-pki-dns-manager-<provider>`). _Chart path changed by spec 058._
- [x] T034 [P] [US2] Envtest for T028 in `operator/internal/controller/agent_certs_install_envtest_test.go`: names, lifetimes, one Secret per role, owner references, no shared key. _Built as plain tests against a fake client in `install_certs_test.go`, which need no API server._
- [x] T035 [US2] Bump the `capture-sidecar` and `dns` pointers. _They point at the heads of capture-sidecar#23 and dns#32, which stay on `master` once those merge._

**Checkpoint**: on a new install every existing mTLS link uses the install CA and checks roles.

---

## Phase 4: US3, upgrading a running install breaks nothing (P1), transition part

**Goal**: an install upgraded from v0.6.4 keeps every connection working while its parts move from the old authorities to the install CA.

**Independent test**: quickstart part 3, steps 1 to 7.

- [x] T036 [US3] `pki/legacy.go`: a loader that holds two certificates and picks one in `GetClientCertificate` from the authorities the server lists (the new one when both are listed), and a trust pool of install CA plus old authorities for verifying servers. Used only where `contracts/transition.md` names it.
- [x] T037 [US3] `operator/internal/controller/agent_certs.go` and a new `agent_certs_move.go`: a per-server Secret stays `legacy` (issued from the old agent CA, trust in it alone) until the identity answer of that server's agent shows `callerCheck`; then one update replaces certificate, key and `ca.crt`. Capture, tunnel and worker Secrets of the server move with it. A new server on an upgraded install starts on the install CA.
- [x] T038 [US3] API, operator and gateway use T036: mount the old client certificate next to the new Secret (`charts/gameplane/templates/api.yaml`, `operator.yaml`, `gateway.yaml`), only when an old authority exists.
- [x] T039 [US3] `charts/gameplane/templates/mtls.yaml` and `charts/gameplane-dns/templates/dns-tls.yaml`: keep rendering existing old Secrets unchanged through `lookup`, never generate one (a new install renders none, FR-022d); with a user-supplied CA treat it as the install CA and only the DNS CA as old (FR-013). _Chart path changed by spec 058._
- [x] T040 [US3] `charts/gameplane/templates/validate-argocd.yaml` and `charts/gameplane-dns/templates/validate-dns.yaml`: remove the requirement for external CA and client Secrets, and the DNS add-on's need for `offlineCertificates` under Argo CD; an Argo CD install that supplies them today keeps working. _Chart path changed by spec 058._
- [x] ~~T041 [P] [US3] **dns PR** (same as T032): managers also accept the old DNS CA with the common name `gameplane-dns-hub`, and the hub uses the two-certificate handling, until the closing release.~~ _Withdrawn: the DNS add-on replaces the hub and the managers in one Helm release (spec 058), so neither ever meets the old CA of the other._
- [x] T042 [US3] Issuer: detect old authorities, set `phase` to `transition`, list dependents in `gameplane-pki-status` (cap 200 plus total) and in the metric (`pki/issuer/status.go`, `operator/internal/controller/partcerts_controller.go`). _Built as `operator/internal/controller/legacy_certs.go`, which writes the ConfigMap `gameplane-pki-legacy`: the issuer is a Pod of its own and does not know the game servers._
- [x] T043 [P] [US3] Panel "Parts on an old certificate authority" in `charts/gameplane-monitoring/dashboards/gameplane-overview.json`, and a condition text for a pinned old agent image through `operator/hack/condition-ids/main.go`. _Chart path changed by spec 058._ _No condition: the agent image is one setting of the whole install, and `gameplane-pki-status` already names each server._
- [x] T044 [P] [US3] Tests `pki/legacy_test.go`: server lists old only, new only, both, none; a new receiver refuses an old certificate (FR-022a).
- [x] T045 [P] [US3] Envtest `operator/internal/controller/agent_certs_move_envtest_test.go`: stays legacy without `callerCheck`, moves once with it, stopped server untouched, new server starts on the install CA, operator restart during a move, rollback (an older operator's fingerprint check re-issues from the agent CA). _Built as plain tests against a fake client in `install_certs_test.go`._
- [x] T046 [P] [US3] Chart tests in `charts/tests/check_pki.py` and `check_argocd.py`: upgrade render with existing old Secrets, new install renders none, supplied CA, Argo CD with and without supplied Secrets, DNS with Argo CD. _Helm cannot render an upgrade without a cluster, so the kept Secrets are tested in `TestHelmInstall_KeepsOldMTLSSecrets`._
- [x] T047 [US3] `deploy/kind/upgrade.sh` and the `upgrade` bucket: new cases in `test/e2e/upgrade_internal_tls_e2e_test.go` (registered in `test/e2e/buckets.sh`): from v0.6.4 with every optional part, a console and a file listing polled during the upgrade, `legacyDependents` empty afterwards, a server with the v0.6.4 agent image pinned stays listed and works, `helm rollback` works. The same through a rendered chart in `test/e2e/argocd_upgrade_e2e_test.go` (existing test: sign-off before editing). _Built: `upgrade_internal_tls_e2e_test.go`, called from `TestUpgrade_FromPreviousRelease` (existing test: sign-off), and the Argo CD case. Left out: polling a console during the upgrade is part of PR 6; a way back to v0.6.4 needs a restored panel database (`docs/upgrades/per-server-access.md`), so the way back of the certificates is tested in `install_certs_test.go`._
- [x] ~~T048 [US3] Multi-cluster: case in the `multicluster` bucket that upgrades the central panel first, then the remote cluster, and the reverse (FR-026).~~ _Withdrawn: this part does not touch the link between clusters. The gateway keeps the user\'s certificates, and each cluster moves its own servers. `TestMultiCluster_UpgradeSplit` already upgrades both sides._
- [x] T049 [US3] Changelog `changelog/unreleased/<PR>-single-ca-existing-links.md`; update `agent/specs.md`, `operator/specs.md`, `api/specs.md`; open PR 2 with labels `type: feature`, `type: security`, `area: operator`, `area: api`, `area: agent`, `area: chart`.

**Checkpoint**: the transition release exists. Upgraded installs move by themselves; nothing new is encrypted yet.

---

## Phase 5: US1, nothing a user types crosses the cluster in clear text (P1)

**Goal**: the four plain links and the Docker Compose panel use mTLS, and health checks have their own status-only port.

**Independent test**: quickstart parts 1 and 7.

### API

- [x] T050 [US1] `api/cmd/main.go`: the main listener serves mTLS on the port named `mtls` with `pki.ServerConfig` for `web` and `sftp`; the plain `ListenAndServe` is removed; a missing certificate stops the API with a message that names the file.
- [x] T051 [US1] `api/cmd/health.go`: health server on the port named `health` with the rules of `contracts/ports.md` (GET only, fixed paths, `ok` or `not ok`, nothing logged from the request). The readiness detail moves to logs and a metric. Existing health tests change: sign-off first.
- [x] T052 [US1] Forwarded headers: take the browser's address only when the peer's role is `web`, in addition to `api.trustedProxies` (`api/cmd/main.go` and the middleware it uses; FR-019).
- [x] T053 [US1] `api/internal/audit/webhook_delivery.go` and `api/internal/telemetry/destination.go`: present the `api` certificate and verify the role when the destination is the bundled bridge or the bundled receiver; other destinations unchanged.
- [x] T054 [P] [US1] Tests `api/cmd/listener_test.go` and `api/cmd/health_plain_test.go`: no certificate, wrong role, right role, forwarded header from a non-web peer ignored, every rule of the health port.

### Web

- [x] T055 [US1] `web/nginx.conf.template`: `upstream` block with `resolve` and `keepalive` to `gameplane-api:8443`, client certificate, verification of the API's certificate and name; listen on `https` 8443 with the web certificate; health server on 8081. Remove the plain listener.
- [x] T056 [US1] `web/docker-entrypoint.d/30-cert-reload.sh` and `web/Dockerfile`: wait for the certificate files at start (stop with a clear message after a limit), then reload nginx when they change.
- [x] T057 [P] [US1] `web/vite.config.ts` and the `web-dev` target in `Makefile`: proxy to the web Service over HTTPS, verified with the CA read from the cluster.

### Other parts

- [x] T058 [P] [US1] **sftp PR**: `internal/apiclient/client.go` presents the `sftp` certificate and verifies the role `api` when the API is in the same cluster; remove `--allow-insecure-api` and `GAMEPLANE_SFTP_ALLOW_INSECURE_API` from `main.go`; a remote panel address stays HTTPS without a client certificate; update `specs.md`.
- [x] T059 [P] [US1] **audit-syslog-bridge PR**: `server.go` and `config.go` serve mTLS on 8515 for the role `api` (own copy of the check), health on 8081, no plain listener; update `specs.md`.
- [x] T060 [P] [US1] `telemetry-receiver/main.go`, `ingest.go`: ingest over mTLS on 8443 for the role `api`, health on 8081; add `pki` to its `go.mod`. The dashboard port is handled in T091.
- [x] T061 [P] [US1] Tests for T060 in `telemetry-receiver/listener_test.go`; existing ingest tests that start a plain server change: sign-off first.

### Chart and Compose

- [x] T062 [US1] `charts/gameplane/templates/api.yaml`: container ports `mtls`, `health`; Service entry `mtls` added, `http` 80 kept targeting the named port `http` (transition, research R8); probes on `health`; the bridge and telemetry addresses of `contracts/ports.md`.
- [x] T063 [US1] `charts/gameplane/templates/web.yaml`: `API_UPSTREAM` over HTTPS on 8443, mount `gameplane-pki-web`, ports `https` and `health`, Service keeps `http` for the transition, probes on `health`.
- [x] T064 [P] [US1] `charts/gameplane-sftp/templates/sftp.yaml`: API address on 8443, mount `gameplane-pki-sftp`, remove the insecure variable. _Chart path changed by spec 058._
- [x] T065 [P] [US1] `charts/gameplane-audit-syslog-bridge/templates/audit-syslog-bridge.yaml` and `charts/gameplane-telemetry-receiver/templates/telemetry-receiver.yaml`: new ports, Secret mounts, probes on `health`, old Service entries kept for the transition. _Chart path changed by spec 058._
- [x] T066 [US1] `charts/gameplane/templates/networkpolicies.yaml`, and the policies each add-on chart renders for its own Pods (`charts/gameplane-lib/templates/_network.tpl`): new ports between the parts, health ports reachable from node addresses only. _Chart path changed by spec 058._
- [x] T067 [P] [US1] Chart tests `charts/tests/check_internal_tls.py`: no `http://` between parts in any render, every container port is on the list of `contracts/ports.md`, every probe targets a `health` port, both Service entries present. Existing assertions in `check_workloads.py` and `check_network_isolation.py` that name the old ports change: sign-off first.
- [x] T068 [US1] `deploy/standalone/compose.yaml` and `compose.provisioned-key.yaml`: service `pki`, volume `panel-pki`, API on 8443 with health on 8081, web published on `127.0.0.1:8443` over HTTPS (OD-5); `deploy/standalone/smoke.py` uses HTTPS with the CA from the volume (existing test: sign-off).
- [x] T069 [P] [US1] `docs/standalone-panel.md` and `deploy/standalone/README.md`: the new port and the one-line change for Caddy, nginx and Traefik in front of the Compose panel.

### Tests

- [x] T070 [US1] `test/e2e/env.go`: reach the panel through `svc/gameplane-web` port `https`, verified with the install CA read from the cluster. This changes how every API test connects: put the diff on a sign-off card before pushing. _Built as a relay to `svc/gameplane-api` with the `web` certificate, so tests keep their old port numbers and old releases stay reachable._
- [x] T071 [US1] New bucket `internal-tls` in `test/e2e/buckets.sh` and the CI matrix, with `test/e2e/internal_tls_plain_e2e_test.go`: from a throwaway Pod, a plain HTTP request to every port of `contracts/ports.md` is answered only by health ports, and only with `ok` (SC-002). _The probe was built in PR 3 as `TestHelmInstall_PlainHTTPRefused` in the `operator` bucket. The own bucket moved to PR 6, to spare CI capacity._ _Built as part of `TestInternalTLS_InUse`._
- [x] T072 [US1] `test/e2e/internal_tls_capture_e2e_test.go`: record traffic between the Pods (a privileged debug Pod per node) during dashboard sign-in, SFTP sign-in, an audit delivery and a telemetry report; search for the password, the cookie, the tokens and an audit field (FR-037, SC-001). _Moved to PR 6._ _Built as part of `TestInternalTLS_InUse`. The telemetry report is not in the recording._
- [x] T073 [P] [US1] Cases in the `standalone`, `sftp` and `optional-components` buckets for the Compose panel, the SFTP endpoint and the bridge over mTLS. _Moved to PR 6; the existing cases of these buckets already run over the new links._
- [ ] T074 [US1] Measure SC-007 against the baseline of T004 (dashboard, console, 1 GB upload, memory) and write the result into `research.md` R14. More than 5% or 30 MiB stops the PR and goes to the maintainer as a decision card. _Uploads needed more CPU for web: the default limit went from 200m to 500m (R14). Open: a console's opening time, and v0.6.4 as the baseline._
- [x] T075 [US1] Bump the `sftp` and `audit-syslog-bridge` pointers (commits of sftp#31 and audit-syslog-bridge#21, on `master` once those merge); changelog `changelog/unreleased/<PR>-internal-links-mtls.md`; update `api/specs.md`, `web` notes in `docs/architecture.md`, `telemetry-receiver/specs.md`; open PR 3 with labels `type: feature`, `type: security`, `area: api`, `area: web`, `area: chart`, `area: optional-components`, `area: e2e`.

**Checkpoint**: no user secret crosses the cluster in clear text. Metrics and the Ingress hop are still plain.

---

## Phase 6: US5, metrics, health checks and the Ingress follow the same rule (P2)

**Goal**: metrics need the monitoring certificate, and the Ingress controller reaches web over HTTPS.

**Independent test**: quickstart part 5.

### Metrics (PR 4)

- [x] T076 [US5] Add the role `monitoring` with Secret `gameplane-pki-monitoring` to the part list (`charts/gameplane/templates/pki.yaml`), for the add-on `gameplane-monitoring`. _Chart path changed by spec 058._
- [x] T077 [US5] Metrics servers over mTLS for the role `monitoring`: `api/cmd/metrics.go`, `operator/cmd/main.go` (controller-runtime metrics options with `pki.ServerConfig`), `agent/internal/metrics/`, `telemetry-receiver/main.go` (its own `metrics` port 9090, off the dashboard port). _Built: the agent and the API in `cmd/metrics.go`, the operator in `cmd/metrics.go`._
- [x] T078 [US5] Per-server certificates carry the fixed metrics DNS name per role (`operator/internal/controller/agent_certs.go`).
- [x] T079 [P] [US5] **sftp PR** (may be the one of T058 if still open, else a second): `internal/sshserver/metrics.go` over mTLS for `monitoring`.
- [x] T080 [P] [US5] **tunnel PR**: split health (8091, status only) from metrics (9092, mTLS for `monitoring`) in `main.go`, `relay_metrics.go`, `forward_metrics.go`; mount of `<server>-tunnel-tls` in `operator/internal/controller/gameserver_tunnel.go`; update `specs.md`. _Built: `/status` on 8091 is gone, its state is in the metrics; the metrics port is named `metrics-tls`._
- [x] T081 [P] [US5] **dns PR** (may ride with T032): the hub's metrics server asks for the `monitoring` certificate in `cmd/hub/main.go`.
- [x] T082 [US5] `charts/gameplane-monitoring/templates/servicemonitors.yaml`: `scheme: https` and `tlsConfig` with the monitoring Secret and the server names; its `networkpolicies.yaml` for the changed ports; `monitoring-validation.yaml` if it names ports. _Chart path changed by spec 058._
- [x] T083 [P] [US5] Alerts in `charts/gameplane-monitoring/templates/prometheusrule.yaml` and `monitoring-rules.yaml`: certificate with 14 days left, CA with 180 days left, refused callers rising, parts on an old authority for more than 7 days. Panel "Certificate time left" in `charts/gameplane-monitoring/dashboards/gameplane-overview.json`. _Chart path changed by spec 058._ _Built: the alerts are in `certificate-rules.yaml`, with a promtool test beside the others._
- [x] T084 [P] [US5] Tests: unit tests next to each metrics server; chart assertions in `charts/tests/check_internal_tls.py`; `monitoring` bucket case that every Gameplane target is `up` and that a scrape without a certificate fails. Existing monitoring tests that scrape over plain HTTP change: sign-off first. _The alerts have their own promtool test, `charts/gameplane-monitoring/tests/certificate-rules.test.yaml`._
- [x] T085 [US5] `docs/monitoring.md`: the snippet for people who write their own scrape settings (Secret, CA ConfigMap, server names).
- [x] T086 [US5] Bump the `tunnel`, `sftp` and `dns` pointers (heads of tunnel#29, sftp#31 and dns#33, on `master` once those merge); changelog `changelog/unreleased/<PR>-metrics-mtls.md` titled `Breaking:`; open PR 4 with labels `type: feature`, `breaking`, `area: chart`, `area: operator`, `area: api`, `area: agent`.

### Ingress (PR 5)

- [x] T087 [US5] `charts/gameplane/templates/ingress.yaml`: the three Ingress objects target the Service port `https` and get `nginx.ingress.kubernetes.io/backend-protocol: "HTTPS"`; a user value for the same key wins. _Built in PR 3: web has no plain port left._
- [x] T088 [US5] `api/cmd/main.go` and a new `api/cmd/ingress_listener.go`: with `web.enabled=false`, a second port `ingress` 8444, HTTPS without client certificate, serving only the routes a browser uses (list them in `api/specs.md`); chart wiring in `charts/gameplane/templates/api.yaml`. _Built in PR 3 in `api/cmd/listener.go`. It serves every route of the API, like web: hiding `/sftp/` would cut off the SFTP endpoint of a remote cluster, which calls the public address._
- [x] T089 [P] [US5] Tests `api/cmd/ingress_listener_test.go`: a route outside the browser list is `404` on that port, sessions and CSRF work, the mTLS port is unchanged. _Built in `api/cmd/listener_test.go`. Sessions and CSRF do not depend on the port and are covered by their own tests._
- [x] T090 [P] [US5] `charts/tests/check_internal_tls.py`: Ingress backends for `web.enabled` true and false, user annotation wins.
- [x] T091 [US5] `telemetry-receiver/dashboard.go` and `main.go`: dashboard on `dashboard` 8444 over HTTPS with its token; chart ports in `charts/gameplane-telemetry-receiver/templates/telemetry-receiver.yaml`. _Chart path changed by spec 058._ _Built in PR 3._
- [ ] T092 [P] [US5] `docs/networking.md` (or the Ingress section it links) and `docs/install.md`: Traefik (`ServersTransport`), a Gateway API controller (`BackendTLSPolicy`), how to verify web's certificate with `gameplane-ca-bundle`, and a client certificate for the controller as optional hardening (FR-035a). _All written but the client certificate for the controller: web asks for none (OD-3), so it would add nothing, and the page gives a NetworkPolicy instead. Open for the maintainer: drop that half sentence of FR-035a, or let web ask for one._
- [x] T093 [US5] E2E case in `test/e2e/internal_tls_ingress_e2e_test.go`: the dashboard through ingress-nginx, backend scheme `https`. Changelog `changelog/unreleased/<PR>-ingress-https-backend.md` titled `Breaking:`; open PR 5 with labels `type: feature`, `breaking`, `area: chart`, `area: api`, `area: web`. _Built as `test/e2e/ingress-https.sh` in the existing ingress-nginx job, with a small HTTPS backend: the e2e images have no web image. The real web image was tried by hand (R14)._

**Checkpoint**: the only plain listeners left are the status-only health ports.

---

## Phase 7: US4, certificates renew themselves and can be replaced (P2)

**Goal**: renewal and replacement are proven on an install in use and documented.

**Independent test**: quickstart part 4.

- [x] T094 [US4] CA replacement in `pki/issuer/rotate.go`: the three phases of `contracts/transition.md` driven by an annotation on `gameplane-ca`, with the wait measured in T003; `phase: rotating` in the status; safe to stop and to run again. A supplied CA uses the key `next`. _Built in `pki/issuer/replace.go`._
- [x] T095 [P] [US4] Envtest `operator/internal/controller/partcerts_rotate_envtest_test.go`: each phase, an interruption in each phase, a second run, a supplied CA, per-server Secrets included.
- [ ] T096 [US4] `test/e2e/internal_tls_renewal_e2e_test.go` in the `internal-tls` bucket: with `pki.certificateLifetime=1h` and `pki.renewBefore=30m`, keep a console WebSocket and an SFTP session open and a request loop running through one renewal of every Secret; expect 0 failed requests, both sessions open, no Pod restart (FR-040, SC-006). _Covered by the CA replacement in `TestInternalTLS_InUse`, which renews every certificate twice while the loops and sessions run. A renewal by age differs only in what starts it, which `pki/issuer` tests. Open: the session that stays open is a log stream, not a console._
- [x] T097 [US4] `test/e2e/internal_tls_ca_replace_e2e_test.go`: run the documented command, expect `rotating` then `install-only` in under 15 minutes, no Pod restart, every listener presenting the new CA (SC-008); delete one part's Secret and expect it back (FR-031). _Built in `test/e2e/internal_tls_e2e_test.go`. The status ends at `current`._
- [x] T098 [P] [US4] `docs/key-rotation.md`: replace one part's certificate, replace the CA, what a supplied CA changes; written from the commands the tests run.

---

## Phase 8: Proof, documentation and release notes (PR 6)

- [x] T099 `hack/check-internal-tls.sh` with `hack/check-internal-tls_test.sh`: fail on an internal `http://` address in chart templates, Compose files and part defaults, and on a Go listener without TLS outside the allowed list (health servers). Add it to `make lint` and to the lint list in `CLAUDE.md` and `AGENTS.md` (FR-036). _The test is `hack/test_check_internal_tls.py`. The CLAUDE.md of this repository is a link to AGENTS.md._
- [ ] T100 `test/e2e/internal_tls_callers_e2e_test.go`: the matrix of `contracts/allowed-callers.md`, each role's real Secret in a helper Pod against every port, plus no certificate and a second install's certificate in the same cluster (FR-038, SC-003, FR-014). _Built in `test/e2e/internal_tls_e2e_test.go`. Open: the capture sidecar, diagnostic capture Pod, archive worker, gateway, DNS manager, DNS hub metrics and tunnel metrics are not in the matrix. The capture sidecar, DNS and tunnel repositories test the role check of their own ports; the archive worker has no such test yet._
- [ ] T101 [P] Unit and envtest gaps: bring `pki`, `operator`, `api`, `agent` and `telemetry-receiver` back above their coverage minimums with tests for the new code only.
- [x] T102 [P] `docs/security.md`: the threat model with one CA, role checks, what a stolen certificate of each role can reach, the health-port exception, TLS versions.
- [x] T103 [P] `docs/architecture.md`, `docs/agent-architecture.md`, `docs/multicluster-agent-gateway.md`, `docs/gateway-install.md`: connections, ports and the gateway's own certificate.
- [x] T104 [P] `docs/argocd.md` and `docs/flux.md`: no supplied Secrets needed any more, DNS allowed, what an install that supplies its own CA keeps.
- [x] T105 [P] `docs/troubleshooting.md`: a part that waits for its Secret, a refused caller, a server that stays on an old authority, a pinned agent image.
- [x] T106 [P] `docs/sftp.md`, `docs/dns.md`, `docs/tunnels.md`, `docs/operator-operations.md`, `docs/production.md`, `docs/hardened-multi-tenant.md`: every place that names a plain port, the insecure SFTP switch or the two old CAs.
- [x] T107 `docs/release-notes.md` upgrade notes for the transition release: which installs must act (own Prometheus, other Ingress controllers, Docker Compose reverse proxy, pinned agent images, own CA), and that the next release refuses to install while a part is on an old authority.
- [x] T108 [P] **website PR**: `src/content/docs/component-communication.mdx` (maps, the "Connections without TLS" table, contracts 1, 2, 4, 8 to 13, 19, 21, 22 and those of the metrics and Ingress hops), `security.mdx`, `credential-rotation.mdx`, `ingress-tls-access.mdx`, `standalone-panel.mdx`, `flux.mdx`, `upgrades-migrations.mdx`. Design first only if a page layout changes; text and diagrams do not need it. _website#123, on top of website#120. Merges with the release._
- [x] T109 [P] `FEATURES.md` and `docs/roadmap.md` in step with the website (`make check-features-sync`).
- [ ] T110 Upgrade test of the whole feature in `test/e2e/upgrade_internal_tls_e2e_test.go`: from v0.6.4 to this branch with every optional part on, by `helm upgrade` and by a rendered chart; every connection used during and after; 0 game server restarts beyond the one of the agent update; dashboard gap compared with the baseline of T003 (FR-039, SC-005). _The upgrade from v0.6.4 is `TestUpgrade_FromPreviousRelease` with `checkInternalTLSUpgrade`, with every add-on `TestAddon_UpgradeSplit_Everything`, and by a rendered chart the Argo CD case. The pinned agent, the way back and the request loop were tried by hand (R14). Open: one upgrade from the published release with every add-on on and every connection in use, and the baseline of T003._
- [x] T111 [P] Add the new buckets and cases to `hack/ci_scope.py` path rules and its tests so that changes to `pki/` and the chart's TLS templates select `internal-tls` and `upgrade`.
- [x] T112 [P] Add the certificate and refusal metrics to `docs/monitoring.md` and to the release report (`hack/release_report.py`) as a qualification line. _Alerts and metrics are in `docs/monitoring.md`. The release report needs no line of its own: it already lists the `internal-tls` suite and its result._
- [x] T113 Check the packaged chart size again; if less than 4 kB is left before Helm's limit, move the largest static block out of the chart and say what moved in the PR. _140,299 of 166,608 bytes (R14)._
- [ ] T114 Walk `specs/057-encrypt-internal-connections/quickstart.md` parts 1 to 5 and 7 on a disposable cluster and record what was seen in the PR. Part 6 waits for PR 7.
- [ ] T115 Bump the `website` pointer after its PR merges; open PR 6 with labels `type: test`, `type: docs`, `area: e2e`, `area: specs`, `area: chart`.
- [ ] T116 Give the maintainer the stack command for PRs 1 to 6 (`gh stack link` with the PR numbers, bottom to top), since a session cannot create a GitHub stack.

---

## Phase 9: US3, the closing release (PR 7)

**Starts only after a release that contains PRs 1 to 6 is published.**

**Goal**: the old authorities and every transition path are gone, and an install that is not ready is stopped before anything changes.

**Independent test**: quickstart part 6.

- [ ] T117 [US3] `charts/gameplane/templates/pki.yaml`: hook Job `gameplane-pki-preflight` (`pre-upgrade`, Argo CD `PreSync`) running `gameplane-api pki preflight`, with a Role that reads only `gameplane-pki-status` and the names of the old Secrets; `api/cmd/pki.go` implements the three failures and their messages from `contracts/transition.md`. _The state of the transition is in `gameplane-pki-legacy`._
- [ ] T118 [US3] Remove from the main chart and the add-on charts that hold them now: `mtls.yaml` and `gameplane-dns`'s `dns-tls.yaml` old Secrets, the old Service port entries in `api.yaml`, `web.yaml`, `audit-syslog-bridge.yaml`, `telemetry-receiver.yaml`, and the values of `contracts/chart-values.md` ("Removed in the closing release") from `values.yaml` and `values.schema.json`, with a render failure that names each removed value still set. _Chart path changed by spec 058._
- [ ] T119 [US3] Remove `pki/legacy.go` and its users in the API, operator and gateway; the operator issues from the install CA for every server, including those stopped during the whole transition (FR-023), and drops the RSA path.
- [ ] T120 [P] [US3] **capture-sidecar and dns PRs**: remove the acceptance of old authorities.
- [ ] T121 [P] [US3] Tests `api/cmd/pki_preflight_test.go` and chart assertions: each failure and the pass; removed values fail the render; no old Secret in any render. Tests written for the transition are removed with the code they cover: list them on a sign-off card first.
- [ ] T122 [US3] `test/e2e/upgrade_internal_tls_e2e_test.go`: from the transition release to the closing release by `helm upgrade` and by a rendered chart; with a pinned old agent the preflight fails, names the server, and nothing changed; after removing the pin the upgrade passes and the old Secrets are gone; from v0.6.4 directly the preflight fails with the "upgrade to the transition release first" message; a server stopped since before the transition starts and works.
- [ ] T123 [P] [US3] `docs/release-notes.md` upgrade notes for the closing release: the preflight, the step for each finding, that a rollback past the transition release is not supported (FR-025), and deleting a supplied client certificate by hand.
- [ ] T124 [P] [US3] Remove the transition wording from `docs/security.md`, `docs/key-rotation.md`, `docs/troubleshooting.md`, the dashboard panel of T043 and the alert of T083; a website PR for the same pages.
- [ ] T125 [US3] Walk quickstart part 6 on a disposable cluster. Bump the component pointers; changelog `changelog/unreleased/<PR>-remove-old-certificate-authorities.md` titled `Breaking:`; open PR 7 with labels `type: feature`, `breaking`, `area: chart`, `area: operator`, `area: api`.
- [ ] T126 After PR 7 merges: mark every task done or withdrawn with its citation, then archive the spec (`git mv specs/057-encrypt-internal-connections specs/done_057-encrypt-internal-connections`) with its reference updates in one commit.

---

## Dependencies

```text
Phase 1 → Phase 2 (PR 1)
Phase 2 → Phase 3 (US2) → Phase 4 (US3 transition)          = PR 2
PR 2    → Phase 5 (US1)                                      = PR 3
PR 2    → Phase 6 metrics                                    = PR 4
PR 2    → Phase 6 Ingress (needs T055 of PR 3 for web HTTPS) = PR 5
PRs 3, 4, 5 → Phases 7 and 8                                 = PR 6
A published release with PRs 1 to 6 → Phase 9                = PR 7
```

- US2 needs only the issuer. US3's transition part needs US2 (there is nothing to move to without the caller check).
- US1 needs US2 and US3: a new link trusts the install CA alone, which is safe only once every agent that trusts it checks roles.
- US5's metrics part and US1 are independent of each other. The Ingress part needs web's HTTPS listener (T055, T063).
- US4's loop is in Phase 2; its proof needs every part on the loader, so it sits after PRs 3 to 5.
- Component PRs merge before the Gameplane PR that bumps their pointer. A component built against the new contract must still start with the Gameplane release before it: each component PR keeps its old flags until PR 7.

## Parallel examples

- Phase 2: T010, T016, T017 and T020 (tests in four places) while T018 and T019 are written.
- Phase 3: T026, T027, T031, T032 and T034 once T023 and T028 exist.
- Phase 5: T057 to T061 (web dev proxy, sftp, bridge, telemetry receiver) in parallel with T050 to T056; T064, T065, T067 and T069 once T062 and T063 exist.
- PRs 3, 4 and 5 by three workers at once after PR 2.
- Phase 8: T101 to T106, T108, T109, T111 and T112.

## Implementation strategy

1. **PR 1 alone** changes nothing a user can see and answers the open measurements. Stop there if install time or chart size does not fit.
2. **MVP = PRs 1 to 3**: one CA, role checks, the upgrade path, and the four plain links closed. That is User Stories 1 to 3 without the closing release, and it can ship as the transition release.
3. **PRs 4 and 5** close metrics and the Ingress hop; each can ship in a later release than PR 3.
4. **PR 6** proves the whole and documents it. A release may be cut before it, but the feature is not announced as complete until it merged.
5. **PR 7** one release later.

Counts: 126 tasks. Setup 4, issuer 18, US2 13, US3 24 (14 transition, 10 closing, one of them the archive step), US1 26, US5 18, US4 5, proof and documentation 18.
