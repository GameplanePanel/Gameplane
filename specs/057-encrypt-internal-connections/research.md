# Research: Encrypt every internal connection (spec 057)

Checked on master `1e142bf` (v0.6.4) by reading the code, the chart and the split repositories. What was measured since, and what still has to be, is in [R14](#r14-measured-and-not-measured-yet). Spec 058 moved the optional parts into add-on charts after this was written.

## R1: Who issues certificates

**Found.** The chart creates the agent CA, the shared client certificate and all DNS certificates with Helm's own crypto at install time (`templates/mtls.yaml`, `templates/dns-tls.yaml`), valid 10 years and never renewed. A render that cannot see the cluster would make new unrelated ones each time, which is why `argoCD.enabled` forces the user to supply the CA and client Secrets and refuses `dns.enabled` (`templates/validate-argocd.yaml:13`, `validate-dns.yaml:24`). The operator already reads the CA key and issues one server certificate per game server, valid a year and renewed 30 days before its end (`operator/internal/controller/agent_certs.go`).

**Decision.** Certificates are issued while the install runs, never by the chart.

- The operator issues the per-server certificates, as today.
- A small Deployment `gameplane-pki`, from the API image with its own ServiceAccount, issues one certificate per control-plane part, from a list the chart writes into a ConfigMap.
- The Docker Compose panel runs the same code as a `pki` service that writes files to a volume.
- The code lives in one new Go module, `pki/`, used by the operator and the API binary.

_Changed in the build (2026-12-26)._ The first plan ran the loop for the control-plane parts in the operator, to add no Pod. Creating Secrets cannot be limited to names in Kubernetes, and an account that may create and read Secrets in the release namespace can get a token of any ServiceAccount there. `TestHelmInstall_OperatorSecretNamespaceBoundary` refuses that right for the operator, so the loop has a Pod and an account of its own. It writes the ends of the certificates into `gameplane-pki-status`, and the operator turns them into metrics.

**Why.** It satisfies FR-011, FR-024, FR-028 and FR-031 with one mechanism, removes the Argo CD and DNS restrictions above, and adds one small Pod to an install (54 MiB, R14). The operator must hold the CA key anyway to sign per-server certificates at the rate the scalability tests need.

**Alternatives.** cert-manager: refused by the spec's assumption of no new dependency. A hook Job plus a CronJob: cannot serve the expiry metrics of FR-029 or bring a deleted Secret back at once. One issuer Pod that also signs per-server certificates: puts a network hop or a watch delay into every server creation.

## R2: What a certificate says about its holder

**Found.** Three styles exist today: agents check nothing but the CA (`agent/internal/auth/auth.go:190`), DNS managers check the common name (`dns/internal/managerapi/tls.go:35`), the gateway checks one exact URI (`gateway.peerURI`).

**Decision.** One URI name per certificate, in the subject alternative names:

```text
spiffe://gameplane.internal/ns/<release namespace>/part/<role>
spiffe://gameplane.internal/ns/<server namespace>/server/<server name>/part/<role>
```

The URI has the SPIFFE shape so that standard tools read it, but no SPIFFE runtime is used. Server certificates also keep their DNS names. Keys are ECDSA P-256. The full list is in [contracts/identities.md](contracts/identities.md).

**Why.** A URI carries the role and the server without parsing a free-text name, and Go, nginx and Prometheus can all present such a certificate. ECDSA makes issuing a per-server certificate much cheaper than generating the RSA 2048 key used today, which matters at 500 to 1000 servers.

**Alternatives.** Common names as the DNS managers do: no room for the server and namespace. One intermediate CA per role: the standard library cannot limit a client certificate by CA per route, and it multiplies the keys to protect.

## R3: Where the caller check happens

**Decision.** In the TLS handshake (`VerifyConnection`), as the DNS managers do, so that a refused caller never sends a request (FR-015). One shared function in `pki/` takes the allowed roles and returns the server configuration, with the reload behaviour of R6 built in.

The list is per port, with one exception. The agent's port is used by the API, the operator and the gateway for different routes, so the agent checks the role again per route group (FR-017): the operator's routes (`/v2/pods/…`, `/lifecycle/…`), the gateway's prefix (`/v1/targets/…`) and everything else for the API. The table is [contracts/allowed-callers.md](contracts/allowed-callers.md).

The split repositories (sftp, audit-syslog-bridge, capture-sidecar, tunnel, dns) are separate Go modules and cannot import `pki/`. Each gets its own copy of the small check (about 60 lines). The shared repository of spec 051 would be the place for it once it exists; this feature does not wait for it.

## R4: The single CA and the old authorities (OD-1, OD-4)

**Found.** Upgraded installs have `gameplane-agent-ca` (or a CA the user supplied), `gameplane-agent-client`, and for DNS `gameplane-dns-ca` plus one Secret per DNS part. The link from the central API to a remote gateway uses Secrets the user creates (`gateway.serverTLSSecret`, `gateway.centralClientCASecret`), not the agent CA.

**Decision.**

- New Secret `gameplane-ca` holds the install CA. The operator creates it when it is missing. A CA the user supplies (`pki.caSecretRef`, with `api.agentMTLS.caSecretRef` kept as an alias) is used as it is and is never replaced.
- The transition chart keeps rendering the old Secrets exactly as they are and never generates new ones. Helm would delete them if their template disappeared, and that deletion is what the closing release uses to remove the old private keys (FR-022c).
- The gateway link stays as it is (OD-1). The gateway gets its own certificate for calling agents and stops mounting the shared client certificate.

## R5: How old and new work side by side

Two facts shape the transition.

1. Every release already restarts each game Pod once, because the agent image changes (`docs/troubleshooting.md:187`). So after the transition upgrade, every server that follows the default agent image runs an agent that can check callers. Only servers with a pinned older agent image do not.
2. An agent without the caller check accepts any certificate of the CA it trusts. If such an agent trusted the new CA, the web part's certificate could open its console.

**Decision.**

- An agent, capture sidecar or other per-server part stays entirely on the old authority until the operator has seen that it checks callers. The agent says so in its answer to the identity call the operator already makes (`GET /v2/pods/{uid}/identity`, new field `callerCheck`). Then the operator replaces that server's Secret in one step: certificate from the install CA, trust in the install CA only. The agent picks it up without a restart (R6).
- Callers hold both: the API, the operator, the gateway and the DNS hub mount their new certificate and the old client certificate, trust both authorities, and present the one the server asks for. A TLS server names the authorities it accepts in the handshake, and Go gives that list to `GetClientCertificate`. No per-server bookkeeping is needed in the callers.
- A new receiver accepts a certificate of an old authority only on a connection that is valid today and only under the old name (`gameplane-api-client` on agents, `gameplane-dns-hub` on DNS managers). The links this feature adds trust the install CA alone (FR-022a).
- The operator writes what still depends on an old authority into the ConfigMap `gameplane-pki-legacy` and exports it as a metric (FR-022b).
- A server that is stopped or asleep keeps its old Secret during the transition. The closing release issues from the install CA for every server without asking, because by then no supported agent lacks the check.

**Consequence.** An agent image pinned to a release older than the transition release (`operator.agentImage`, or `spec.agent.image` in a GameTemplate) keeps working during the transition and is refused by the closing release. The preflight of R10 lists such servers.

## R6: Reloading without dropping connections (FR-028)

**Found.** Agents and capture sidecars already read certificate, key and CA again for each new handshake, from one consistent generation of the mounted Secret, and refuse to fall back when the new material is broken (`agent/internal/auth/auth.go:120`). Open connections are not touched. The API reads its client certificate at start only (`gameplane.mtlsChecksum` rolls the Deployment instead).

**Decision.** The `pki/` loader gives every Go part that behaviour, for serving and for calling. nginx cannot reload a certificate by itself, so the web image gets a small watcher in its entrypoint that runs `nginx -s reload` when the mounted files change. A reload starts new workers and lets the old ones finish their open connections, so a console WebSocket or an upload survives it.

Lifetimes: CA 10 years, every other certificate 90 days, renewed when 30 days are left (a third of its life, FR-028). The alert of FR-029 fires at 14 days.

## R7: Web to API, and nginx

**Found.** nginx resolves the API per request through a variable in `proxy_pass` (`web/nginx.conf.template:12`), which rules out kept-alive upstream connections. With TLS that would mean a full handshake for every request. The web image is `nginxinc/nginx-unprivileged:1.31`, which can resolve an `upstream` server at run time (`resolve`), so an upstream block with `keepalive` is possible without bringing back the start-up race the variable was added for.

**Decision.** nginx talks to `gameplane-api` port 8443 with its own certificate, verifies the API's certificate and name, and keeps connections open. TLS session tickets stay off on the Go side, as on agents, so that trust is checked on every new connection.

**The API's ports.** The main port accepts mTLS only (FR-006). `/healthz` and `/readyz` move to a health port (R9). The API takes the browser's address from forwarded headers only when the peer is the web part, in addition to today's `api.trustedProxies` rule (FR-019).

## R8: Mixed versions during a rollout (User Story 3)

**Found.** A Service port that targets a named container port only selects the Pods that define that name. Combined installs with several API replicas roll one Pod at a time, so old web Pods and new API Pods run together for a while.

**Decision.** Every listener that changes protocol gets a new port name and number, and in the transition release the Service keeps both entries. Old callers then reach only old Pods and new callers only new Pods, with no plain listener in any new Pod. The closing release removes the old entries. The ports are in [contracts/ports.md](contracts/ports.md).

With one API replica (the default, `Recreate`) there is a gap while the API restarts, as in every upgrade today. The change from the Ingress controller to web cannot be made gap-free in the same way, because the Ingress object and the web Pods change at the same moment: the dashboard is unreachable until the first new web Pod is ready. SC-005 compares the total with an upgrade between two releases today, and the upgrade test measures it.

## R9: Metrics and health checks (OD-2)

**Decision.**

- Every metrics port serves mTLS and accepts only the role `monitoring`. The operator issues `gameplane-pki-monitoring` in the release namespace, and the chart's `ServiceMonitor` objects use it (`scheme: https` with `tlsConfig`). Per-server certificates carry one fixed extra DNS name per role, so that one scrape setting verifies every agent.
- The operator and the DNS hub use controller-runtime's metrics server, which takes a TLS configuration: both get the same caller check.
- Health checks move to a port that serves only that. Each answers `200` or `503` with the body `ok` or `not ok`, to `GET` only, on fixed paths. The API's readiness detail (today a JSON body) stays in the logs and metrics.
- The tunnel serves health and metrics on one port today (8091); they are separated.

**Breaking.** Someone who scrapes with their own settings must add the certificate. The upgrade notes give the snippet.

## R10: The closing release and its guard (FR-022c)

**Decision.** The closing chart has a hook Job `gameplane-pki-preflight` (`pre-upgrade` for Helm, `PreSync` for Argo CD) that reads `gameplane-pki-legacy` and `gameplane-pki-status` and fails, before anything changes, when:

- the status object does not exist while an old authority Secret does (the transition release was skipped), or
- any part is still listed as depending on an old authority.

The message names the parts and the step. A hook is used, and not a `lookup` in the templates, because a render without cluster access must be stopped too.

## R11: Ingress controller to web (OD-3)

**Decision.** nginx in the web Pod serves HTTPS on 8443 with a certificate of the install CA and asks for no client certificate. The chart's Ingress objects point at the new port and set `nginx.ingress.kubernetes.io/backend-protocol: "HTTPS"`. The documentation gives the equivalent for Traefik and for a Gateway API controller, how to make the controller verify web's certificate (the CA is published in a ConfigMap), and a client certificate for the controller as an optional step.

With `web.enabled=false` the API opens a second port, HTTPS without client certificate, that serves the routes web would pass on and is the Ingress backend. The mTLS port is unchanged.

The telemetry receiver's dashboard follows the same rule: HTTPS, its token as today, and its `/metrics` moves to the mTLS metrics port.

## R12: Docker Compose (FR-032)

**Decision.** A third service, `pki`, runs `gameplane-api pki files` from the API image. It creates the CA and the two certificates on a volume at first start and renews them in a loop. Web and API mount their own directory read-only and reload as in R6.

**OD-5, settled as A (HTTPS there too).** Web publishes plain HTTP on `127.0.0.1:8080` today, for the admin's own reverse proxy on the same machine. "Web serves HTTPS only" (OD-3) would turn that port into HTTPS with a certificate of the install CA, and every Compose user would have to change their reverse proxy. The maintainer chose that on 2026-12-23, and the plan is written for it.

## R13: Developers and tests

**Found.** The end-to-end suite forwards a local port to `svc/gameplane-api` port 80 and speaks plain HTTP (`test/e2e/env.go:510`). `make web-dev` proxies Vite to the API in the same way.

**Decision.** Both go through the web Service over HTTPS and verify it with the CA from the cluster. That is the path real users take, and it needs no test-only certificate or switch in the product (FR-003). Tests that must call the API as a specific part mount that part's Secret in a helper Pod. Changing the shared helper touches most API tests in one place; the change to existing tests needs the maintainer's sign-off first.

## R14: Measured, and not measured yet

Measured on 2026-12-26 with the issuer of PR 1, on a one-node kind cluster (Kubernetes 1.34, 4 cores), web disabled and the CRDs applied beforehand:

| Question | Result |
|---|---|
| From `helm install` to every certificate of the main chart | 3 seconds, 1 second after the operator Pod started. No install hook is needed |
| Deleted certificate and deleted CA, together | Back within 14 seconds, with the same CA |
| Certificate changed by hand | Repaired within 15 seconds |
| Changed Secret to a running Pod (kind) | 68 seconds after the change, repair included. k3s not measured |
| Memory of `gameplane-pki` | 54 MiB resident for the API binary running only the issuing loop, most of it the program itself |
| Packaged main chart | 138,903 bytes of the 166,608 allowed (Helm 4) |

Measured on 2026-12-26 with PRs 1 to 6 together, on throwaway one-node kind clusters. "Before" is the top of the spec 058 stack, without this feature. No game client was used.

| Question | Before | With this feature |
|---|---|---|
| Server list through web, one kept connection (p50, p95; 3 runs of 281) | 16.7 to 17.5 ms, 19.2 to 20.5 ms | 15.5 to 15.9 ms, 16.8 to 17.1 ms |
| File list through web, API and agent (p50, p95) | 30.4 to 32.0 ms, 34.5 to 37.5 ms | 28.6 to 29.3 ms, 31.1 to 31.8 ms |
| Upload of 1 GB into a server, no network limit | 3.6 to 4.4 s | 6.1 to 7.0 s with web limited to 200m CPU, 3.2 to 3.6 s with 500m |
| Upload of 1 GB held to 1 Gbit/s | not measured | 8.6 to 8.7 s with either limit: the network decides |
| Panel memory (operator, API, web, issuer), idle | 41 MiB | 55 MiB |
| The same after the load above | 55 MiB | 68 MiB |

So the server list, the uploads and the memory stay within SC-007 once web may use 500m CPU, which is now the default. Opening a console was not measured. The memory is what the kubelet reports as resident; the issuer takes 13 MiB of it. The 54 MiB above also counts the pages of the program file, which the API Pod shares on the same node.

| Question | Result |
|---|---|
| `helm upgrade` from before this feature | Requests failed for 14 s, while the API and web Pods were replaced. Not compared with v0.6.3 to v0.6.4 |
| Server on the new agent image | On the install CA 60 s after the upgrade, restarted once |
| Server pinned to the old agent image | Listed in `legacyDependents`, answered all through, moved seconds after the pin was gone |
| `helm rollback`, then the upgrade again | Both servers went back to the old CA and answered; the second upgrade moved them again |
| CA replacement with a request a second through web, API and agent | 11 min 42 s, 958 requests, 0 failed, 0 Pods restarted (SC-008) |
| The chart's Ingress through ingress-nginx 1.15.1 | The dashboard and the API answer with no extra setting; with verification on, a certificate of another name gives 502 |
| k3s 1.37.4 with its own Traefik 3.8.1 (2026-12-29) | Works with the two settings in `docs/networking.md`, as Ingress and as Gateway; also in Traefik's ingress-nginx mode without them. Traefik's default read limit of 60 s cuts longer uploads in every mode |
| CA replacement on that k3s, a request a second through the Ingress and the Gateway | 1,910 requests, 0 failed, 0 Pods restarted |
| Packaged main chart | 140,299 bytes of the 166,608 allowed |

Not measured: opening a console, and the gap of an upgrade between two older releases. The waits of the CA replacement do not depend on how fast the kubelet updates a changed Secret: the issuer waits until every certificate followed and then five minutes, several times what a kubelet needs.

## R15: Smaller findings

- The chart deploys the MCP server in cluster mode only, where it talks to the Kubernetes API. Per-user mode is run by users against the panel's public address. So no certificate is issued for it, and it is on no allowed-caller list until the chart can run it in the cluster.
- The SFTP endpoint's `--allow-insecure-api` switch and the agent's start without certificates (`agent/cmd/main.go:363`) are removed (FR-003). The agent's bearer-token fallback for local development (`--api-token-file`) goes with it.
- The operator already has write access to Secrets in the namespaces it manages. The release namespace needs a Role for the named part Secrets; the CA Secret stays readable by the issuer only (FR-012).
- TLS 1.3 everywhere on new connections (FR-007). Connections to parts still on an old authority stay at TLS 1.2 or newer until they move; that is the one written exception.
