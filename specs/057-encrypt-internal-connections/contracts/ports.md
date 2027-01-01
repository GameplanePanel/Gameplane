# Contract: ports

The numbers in the "after" column were checked against the container ports of `charts/gameplane` and the add-on charts on 2026-12-26: each is free in its container once the part has moved. Names matter more than numbers: a Service entry that targets a named port reaches only the Pods that define that name, which is what keeps old and new Pods apart during a rollout ([research R8](../research.md#r8-mixed-versions-during-a-rollout-user-story-3)).

## Listeners that change

| Part | Before (v0.6.4) | After | Notes |
|---|---|---|---|
| API main | `http` 8000, plain | `mtls` 8443, mTLS | Service keeps `http` 80 → `http` during the transition release; no new Pod has that port |
| API Ingress port | none | `ingress` 8444, HTTPS | only with `web.enabled=false`; serves every API route, because API clients use the same address as browsers |
| API health | on the main port | `health` 8081, plain, status only | |
| API metrics | `metrics` 9090, plain | `metrics` 9090, mTLS | |
| Web | `http` 8080, plain | `https` 8443, HTTPS | Service keeps `http` 80 → `http` during the transition release |
| Web health | on the main port | `health` 8081, plain, status only | |
| Syslog bridge | `http` 8514, plain | `mtls` 8515, mTLS | old entry kept during the transition release |
| Syslog bridge health | on the main port | `health` 8081, plain, status only | |
| Telemetry receiver ingest | `http` 8080, plain | `mtls` 8443, mTLS | old entry kept during the transition release |
| Telemetry receiver dashboard | `dashboard` 8081, plain, token | `dashboard` 8444, HTTPS, token | the public summary (`GET /v1/summary`) moved here from the ingest port |
| Telemetry receiver metrics | on the dashboard port | `metrics` 9090, mTLS | |
| Telemetry receiver health | on the ingest port | `health` 8081, plain, status only | |
| Operator metrics | `metrics` 8080, plain | `metrics` 8080, mTLS | health stays on 8081 |
| Agent metrics | `metrics` 9090, plain | `metrics-tls` 9090, mTLS | a new name, so that Prometheus never tries TLS on a Pod from before |
| SFTP endpoint metrics | 9102, plain | 9102, mTLS | probes already use the SSH port |
| Tunnel | 8091, plain, health and metrics | `health` 8091 plain status only; `metrics-tls` 9092, mTLS | `/status` is gone, its state is in the metrics |
| DNS hub metrics | 8443, HTTPS, no client certificate | 8443, mTLS | |

## Listeners that keep their port

| Part | Port | Change |
|---|---|---|
| Agent | 8090 | caller check, install CA |
| Capture sidecar | 9091 | caller check, install CA |
| Archive worker, file Pod | 9443, 8090 | caller check, install CA |
| Gateway | 8443 | none on the central side; own certificate towards agents |
| DNS manager | 8443 | role check, install CA |
| SFTP endpoint | 2222 (SSH) | none |

## Health ports (OD-2)

| Rule | Value |
|---|---|
| Methods | `GET` only; anything else `405` with an empty body |
| Paths | `/healthz`, `/readyz` (and `/readyz/postgres-ha` on the API); anything else `404` with an empty body |
| Answer | `200` with `ok`, or `503` with `not ok`. No header beyond the standard ones, no version, no detail |
| Input | query strings and bodies are ignored and not logged |
| Shared with | nothing: no metrics, no API route, no debug handler |
| NetworkPolicy | where the chart writes policies, only the node's addresses reach it |

## Callers that change address

| Caller | Before | After |
|---|---|---|
| Web to API | `http://gameplane-api.<ns>.svc.cluster.local` | `https://gameplane-api.<ns>.svc.cluster.local:8443` with the `web` certificate |
| SFTP endpoint to API, same cluster | `http://gameplane-api.<ns>.svc` | `https://gameplane-api.<ns>.svc:8443` with the `sftp` certificate |
| SFTP endpoint to a remote panel | `sftp.apiURL`, HTTPS | unchanged: the panel's public address, no client certificate |
| API to bridge | `http://gameplane-audit-syslog-bridge.<ns>.svc:8514/` | `https://…:8515/` with the `api` certificate |
| API to bundled telemetry receiver | `http://gameplane-telemetry-receiver.<ns>.svc:8080/ingest` | `https://…:8443/ingest` with the `api` certificate |
| Ingress to web | Service port `http` | Service port `https`, `backend-protocol: HTTPS` |
| Prometheus to every metrics port | `http` | `https` with the `monitoring` certificate |
| `make web-dev` | port-forward to `svc/gameplane-api` 80, plain | port-forward to `svc/gameplane-web` `https`, verified with the install CA (`hack/with-panel.sh`) |
| End-to-end tests | port-forward to `svc/gameplane-api` 80, plain | a relay in the test process that connects to `svc/gameplane-api` `mtls` with the `web` certificate, verified with the install CA (`test/e2e/tls_forward.go`) |

## Docker Compose

| Service | Before | After |
|---|---|---|
| `pki` | none | new; no network; writes `/pki/gameplane-pki-web` and `/pki/gameplane-pki-api` in the volume `panel-pki`. `pki-init` runs once before it |
| `gameplane-api` | 8000 plain inside the Compose network | 8443 mTLS, health on 8081 |
| `web` | `127.0.0.1:8080`, plain | `127.0.0.1:8443`, HTTPS with a certificate of the install CA (OD-5) |
