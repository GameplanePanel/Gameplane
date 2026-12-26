# Contract: who may call whom

A receiver lets in only the roles listed for its port. The check runs in the TLS handshake, after the certificate chain is verified. Roles are those of [identities.md](identities.md). The lists are part of the product and are not settings.

## Per port

| Receiver and port | Allowed roles | Second check, unchanged |
|---|---|---|
| API, main | `web`, `sftp` | user session, CSRF header, SFTP service token |
| API, Ingress port (only with `web.enabled=false`) | no client certificate asked (OD-3) | user session, CSRF header |
| API, metrics | `monitoring` | none |
| Web, HTTPS | no client certificate asked (OD-3) | none of its own |
| Agent | `api`, `operator`, `gateway` (then per route group, below) | none |
| Agent, metrics | `monitoring` | none |
| Capture sidecar, diagnostic capture Pod | `api`, `operator`, `gateway` | none |
| Archive worker, file Pod | `api`, `gateway` | path carries the worker's own ID |
| Gateway | the central API's exact URI, from the user's CA (`gateway.peerURI`, as today) | none |
| DNS manager | `dns-hub` | none |
| DNS hub, metrics | `monitoring` | none |
| Syslog bridge | `api` | shared token |
| Telemetry receiver, ingest | `api` | optional token, report signature |
| Telemetry receiver, dashboard | no client certificate asked (OD-3) | dashboard token |
| Telemetry receiver, metrics | `monitoring` | none |
| Operator, metrics | `monitoring` | none |
| SFTP endpoint, metrics | `monitoring` | none |
| Tunnel, metrics | `monitoring` | none |

A caller of a per-server part must also be in the same cluster's install CA, which follows from OD-1: another cluster's or another install's certificate fails the chain check before any role is read.

## Agent route groups (FR-017)

| Routes | Allowed roles |
|---|---|
| `/quiesce`, `/unquiesce`, `/lifecycle/…`, `/v1/pods/…`, `/v2/pods/…` | `operator` |
| `/v1/targets/…` | `api`, `gateway` (the API uses them for a directly registered cluster) |
| every other route (console, logs, files, players, mods, actions, status) | `api` |

A role that passes the port check and calls a route of another group gets `403` with a fixed body.

The capture sidecar's routes are used by both the operator and the API on the same resources, and the archive worker answers one path only, so they keep a per-port list.

## What a caller verifies (FR-008)

| Caller | Checks on the certificate it receives |
|---|---|
| Any | chain to the install CA, and the DNS name it dialled |
| Web to API | role `api` |
| SFTP endpoint to API, same cluster | role `api` |
| API to bridge, to telemetry receiver | role `audit-bridge`, `telemetry-receiver` |
| API, operator, gateway to a per-server part | role, and the namespace and server it meant to reach |
| DNS hub to manager | role `dns-manager` |

## During the transition release only

| Receiver | Also accepts |
|---|---|
| Agent, capture sidecar, archive worker that still hold a Secret of the old agent CA | any certificate of the old agent CA, as today |
| Agent and the others after their move to the install CA | nothing from an old authority |
| DNS manager | nothing from the old DNS CA: the add-on replaces the hub and the managers together |
| Every port this feature adds or changes to TLS | nothing from an old authority (FR-022a) |

## Test matrix (FR-038)

For each role's real Secret, a helper Pod connects to every port above. The expected result is `accepted` exactly where the role is listed and `handshake refused` elsewhere, plus `403` for the agent's route groups. A Pod with no certificate, and one with a certificate of a second install in the same cluster, are refused everywhere except the two ports that ask for none.
