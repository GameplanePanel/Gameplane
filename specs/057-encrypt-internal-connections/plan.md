# Implementation Plan: Encrypt every internal connection

**Branch**: `spec/057-encrypt-internal-connections` | **Date**: 2026-12-23 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/057-encrypt-internal-connections/spec.md` (OD-1 to OD-4 settled by the maintainer on 2026-12-23). Planning raised one new decision, OD-5 (the port the Docker Compose panel publishes on the host). It is open; the plan is written for the recommended answer and nothing else depends on it.

## Summary

Certificates stop being made by the chart. The operator creates one CA per install and issues a certificate to every part, with the part's role written in it. Every receiver gets a fixed list of roles it lets in, checked in the TLS handshake. The four plain connections, the metrics ports and the hop from the Ingress controller to web move to TLS on new ports. Health checks stay plain on a port that says only `ok` or `not ok`.

Upgraded installs keep their old authorities for one release. Callers hold an old and a new certificate and present the one the other side asks for, and each game server is moved to the new CA once its agent can check callers. The release after refuses to install until nothing depends on the old authorities, then removes them.

```mermaid
flowchart LR
    subgraph issuer["Issuer: operator, or gameplane-pki without an operator"]
      ca[("gameplane-ca<br/>install CA")]
    end
    ca -->|one Secret per part| parts["web, API, SFTP, bridge,<br/>telemetry, DNS hub and managers,<br/>gateway, monitoring"]
    ca -->|one Secret per server and role| servers["agent, capture, tunnel,<br/>archive worker, file Pod"]
    parts -->|mTLS, role checked| parts
    parts -->|mTLS, role checked| servers
    old[("old authorities<br/>agent CA, DNS CA")] -.->|transition release only,<br/>old connections only| servers
```

The design comes from reading the code on master `1e142bf`. Nothing was run on a cluster yet; [research.md](research.md#r14-not-measured-yet) lists what must be measured first.

## Technical Context

**Language/Version**: Go (operator, API, agent, telemetry receiver and five split components), nginx configuration and a shell entrypoint in the web image, Helm templates, a Compose file.

**Primary Dependencies**: Go's standard `crypto/tls` and `crypto/x509`; controller-runtime's metrics server for the operator and the DNS hub; nginx 1.31 as shipped. No new Go dependency, no cert-manager, no new image.

**Storage**: Kubernetes Secrets (one CA, one per part, one per server and role), two ConfigMaps (the list of parts, the transition status), one ConfigMap with the public CA. No database migration and no CRD change.

**Testing**: unit tests in `pki/` and in each part; envtest for the issuing loop and the per-server move; chart render tests; a new end-to-end bucket `internal-tls`; new cases in the `upgrade`, `standalone`, `monitoring`, `sftp`, `dns` and `multicluster` buckets; a CI check for plain addresses and listeners (FR-036). The shared end-to-end helper changes how every API test reaches the panel, and existing tests need the maintainer's sign-off before they change.

**Target Platform**: Kubernetes 1.30 and newer, amd64 and arm64; Docker Compose for the standalone panel.

**Project Type**: operator, API gateway, sidecars, Helm chart and documentation, across the main repository and five component repositories (sftp, audit-syslog-bridge, capture-sidecar, tunnel, dns), plus the website.

**Performance Goals**: SC-005 to SC-008. None is measured yet ([R14](research.md#r14-not-measured-yet)).

**Constraints**: restricted Pod security; the packaged chart is close to Helm's size limit; no plain listener even for developers and tests (FR-003); the operator's server throughput must not drop (issuing gets cheaper, [R2](research.md#r2-what-a-certificate-says-about-its-holder)).

**Scale/Scope**: about 10 certificates for the control plane and 1 to 3 per game server; up to 1000 servers per cluster in the scalability tests.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Bucket `internal-tls` (traffic recording, the caller table, renewal, CA replacement) and upgrade cases from the last published release. |
| II. Design-first UI | Not applicable | No panel screen changes. The count of parts on an old authority goes into the shipped monitoring dashboard (FR-022b allows either). |
| III. Language best practice | Pass | `%w`, no suppressions, no `InsecureSkipVerify` anywhere, including tests. |
| IV. Spec-driven | Pass | Contracts here; each part's `specs.md`, `docs/security.md` and the website page change in the same pull requests. |
| V. Delegation | Pass | Implementation through workflows with an explicit model per agent. |
| VI. CI verifies | Pass | Locally only compile checks and chart renders. |
| Rule 3, login privacy | Pass | Health ports and refused handshakes return no version, name or count. |
| Rule 9, Kubernetes primitives first | Pass | Secrets, ConfigMaps, one hook Job. No new CRD. |
| Rule 10, operator authority | Pass | The operator issues; the API only uses certificates. |

Post-design re-check: passes, no entry needed under Complexity Tracking.

## Project Structure

### Documentation (this feature)

```text
specs/057-encrypt-internal-connections/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md                     # this file
├── research.md                 # what was found, what was chosen, what is not measured
├── data-model.md               # Secrets, ConfigMaps and the states of the transition
├── quickstart.md               # how to check the feature on a cluster
├── checklists/requirements.md
├── contracts/
│   ├── identities.md           # the name in each certificate, lifetimes, Secret layout
│   ├── allowed-callers.md      # who may call whom, per port and per agent route group
│   ├── ports.md                # every port before and after, and what the transition keeps
│   ├── chart-values.md         # values added, renamed and removed
│   └── transition.md           # transition release, closing release, CA replacement
└── tasks.md                    # written by /speckit-tasks
```

### Source Code

```text
pki/                                  # new module in go.work: issue, load with reload, caller check
operator/
├── internal/controller/agent_certs.go        # issue from the install CA, URI names, ECDSA
├── internal/controller/partcerts*.go         # new: control-plane certificates, status, metrics
└── cmd/main.go                               # own certificate, metrics over mTLS
api/
├── cmd/{main,metrics,gateway}.go             # mTLS main port, Ingress port, health port, pki subcommand
├── internal/{ws,workerconn,controlplane}/    # callers present old or new certificate
└── internal/{audit,telemetry}/               # client certificate to bridge and receiver
agent/cmd, agent/internal/{auth,archive}/     # caller check per route group, no plain start
telemetry-receiver/                           # mTLS ingest, HTTPS dashboard, metrics, health
web/{nginx.conf.template,Dockerfile}          # HTTPS, client certificate upstream, reload watcher
charts/gameplane/
├── templates/pki.yaml                        # new: part list, issuer Role, gameplane-pki, preflight
├── templates/{mtls,dns-tls}.yaml             # transition: keep old Secrets, never generate
├── templates/{api,web,sftp,audit-syslog-bridge,telemetry-receiver,dns,gateway,operator}.yaml
├── templates/{ingress,servicemonitors,networkpolicies,validate-argocd,validate-dns}.yaml
└── values.yaml, values.schema.json
deploy/standalone/compose.yaml                # pki service, volumes
hack/check-internal-tls.sh                    # new: FR-036
test/e2e/                                     # env.go through web; bucket internal-tls
docs/                                         # security, architecture, credential rotation, ingress,
                                              #   monitoring, standalone-panel, argocd, flux, upgrade notes
sftp/ audit-syslog-bridge/ capture-sidecar/ tunnel/ dns/   # submodules, one pull request each
website/                                      # the "Component communication" page
```

**Structure Decision**: one shared module for the main repository, and a small copy of the check in each component repository, because they cannot import it ([R3](research.md#r3-where-the-caller-check-happens)).

## Delivery

Seven pull requests in the main repository, as one GitHub stack, with one pull request per component repository where a step needs it. Each step leaves master releasable.

1. **Issuer.** `pki/`, the issuing loop in the operator, `gameplane-pki` for charts without an operator, the part list, status and expiry metrics. Nothing uses the new certificates yet. Measures the first three rows of [R14](research.md#r14-not-measured-yet).
2. **Existing mTLS links move.** Caller checks and the two-authority handling in agent, archive worker, gateway, capture-sidecar and dns; own certificates for API, operator, gateway and DNS hub; the operator moves servers. The first release that contains this step is the **transition release**.
3. **New mTLS links.** API main port, web, SFTP endpoint, bridge, telemetry receiver, Docker Compose, health ports, the end-to-end helper. Component pull requests: sftp, audit-syslog-bridge.
4. **Metrics.** mTLS on every metrics port, the monitoring certificate, `ServiceMonitor` and NetworkPolicy changes. Component pull request: tunnel.
5. **Ingress.** HTTPS from the Ingress controller to web, the API's Ingress port for `web.enabled=false`, the telemetry dashboard, the guides for other controllers.
6. **Proof and documentation.** The CI check, traffic recording, the caller table test, renewal and CA replacement tests, upgrade tests, all documents, the website page, one `Breaking:` changelog entry.
7. **Closing release.** Removes the old authorities, the old Service ports and the old values, and adds the preflight. It is opened only after a release with steps 1 to 6 is published, and ships in the release after.

Steps 3 to 5 do not depend on each other. A release may be cut after any step from 2 on; installs then simply have fewer plain connections.

**Spec 039 (#1237, sftp#11)** touches `api/cmd/main.go`, `agent/cmd/main.go`, several chart templates, `values.yaml`, `api/internal/audit/audit.go` and the SFTP client. Nothing here waits for it. Whichever merges second resolves the conflicts; steps 2 and 3 carry most of them, so their pull requests stay as small as the change allows.

## Risks

| Risk | What is done |
|---|---|
| The API is locked out of every agent after an upgrade | Callers keep the old certificate and trust both authorities; a server moves only after its agent proved it checks callers; the old Secrets stay rendered. Upgrade tests use every connection during and after. |
| One CA makes a stolen certificate more useful | The role check is in the handshake on every receiver, and the caller table is tested with every part's real certificate against every port (FR-038). |
| A forgotten expiry takes the whole panel down | 90-day certificates renewed at 30 days by a loop that also restores deleted Secrets; alert at 14 days; a renewal test with short lifetimes. |
| Pods wait a long time for their first Secret on a new install | Measured in step 1 before anything depends on it. If it is slow, the issuer runs once as an install hook as well. |
| Someone's own Prometheus or Ingress stops working | `Breaking:` changelog entry and upgrade notes with the exact snippets; the chart's own objects work without a value. |
| An old pinned agent image blocks the closing release | The status and the preflight name those servers; the upgrade notes of the transition release say so in advance. |
| Chart size limit | Issuing moves out of the templates; size is checked in step 1 and again in step 6. |
| A developer shortcut becomes a hole | No switch for plain HTTP exists; tests and `make web-dev` use the web Service over HTTPS ([R13](research.md#r13-developers-and-tests)). |

## Complexity Tracking

No constitution violation to justify.
