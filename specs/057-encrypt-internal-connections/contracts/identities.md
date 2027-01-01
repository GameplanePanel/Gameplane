# Contract: certificate identities

## The install CA

| Item | Value |
|---|---|
| Secret | `gameplane-ca` in the release namespace, keys `ca.crt` and `ca.key` |
| Created by | The issuer, when the Secret is missing and no CA was supplied. A running issuer puts a deleted CA back; it never replaces one it cannot read |
| Supplied CA | `pki.caSecretRef.name` (alias: `api.agentMTLS.caSecretRef.name`). Must hold `ca.crt` and `ca.key`. Never replaced by the issuer |
| Key | ECDSA P-256 for a generated CA. A supplied CA may be RSA or ECDSA |
| Lifetime | 10 years for a generated CA |
| Readable by | The issuer's ServiceAccount and cluster administrators only |
| Public copy | ConfigMap `gameplane-ca-bundle`, key `ca.crt`, for Ingress controllers and Prometheus setups that verify Gameplane's certificates |

One CA per cluster (OD-1). A central panel never shares its CA with a remote cluster.

## Names

Every certificate carries exactly one URI in its subject alternative names.

```text
Control-plane part:  spiffe://gameplane.internal/ns/<release namespace>/part/<role>
Per-server part:     spiffe://gameplane.internal/ns/<server namespace>/server/<server>/part/<role>
```

A receiver compares the role, and for per-server parts a caller compares the namespace and server with the one it meant to reach (FR-008). A certificate with no URI, more than one, or one that does not parse is refused.

| Role | Holder | Secret | Used as |
|---|---|---|---|
| `operator` | Operator | `gameplane-pki-operator` | client, metrics server |
| `api` | API | `gameplane-pki-api` | server, client, metrics server |
| `web` | Web (nginx) | `gameplane-pki-web` | server to the Ingress controller, client to the API |
| `sftp` | SFTP endpoint | `gameplane-pki-sftp` | client, metrics server |
| `audit-bridge` | Syslog bridge | `gameplane-pki-audit-bridge` | server |
| `telemetry-receiver` | Telemetry receiver | `gameplane-pki-telemetry-receiver` | server, metrics server |
| `dns-hub` | DNS hub | `gameplane-pki-dns-hub` | client, metrics server |
| `dns-manager` | Each DNS manager | `gameplane-pki-dns-manager-<provider>` | server |
| `gateway` | Gateway | `gameplane-pki-gateway` | client to agents. Its server certificate for the central API stays the user's Secret |
| `monitoring` | Prometheus | `gameplane-pki-monitoring` | client |
| `agent` | Agent of one server | `<server>-agent-tls` | server, metrics server |
| `capture` | Capture sidecar of one server, diagnostic capture Pod | `<server>-capture-tls`; the diagnostic Pod as today | server |
| `archive-worker` | Archive worker, file Pod of a stopped server | as today | server |
| `tunnel` | Tunnel of one server | `<server>-tunnel-tls` | metrics server |

The Secret of a control-plane part is always `gameplane-pki-<role>`, or `gameplane-pki-<role>-<provider>` for a DNS manager. The issuer derives it from the role, so a part list can never point it at another Secret. The first plan used `<part>-tls`; `gameplane-dns-hub-tls` was already taken by a Secret that the chart renders.

Server certificates also carry the DNS names their callers use, as today. The part that people reach through `kubectl port-forward` (web, or the API with `web.enabled=false`) also carries `localhost`, so its certificate verifies there too. Per-server certificates that serve metrics carry one fixed extra DNS name per role (`agent.metrics.gameplane.internal`, `tunnel.metrics.gameplane.internal`), so that one scrape setting can verify all of them.

The "server" in the name of an archive worker or a diagnostic capture Pod is the name of its Service, since that is what its caller dials. Every certificate also carries the common name `gameplane-<role>` for people who read it; no Gameplane part goes by it.

## Secret layout

Every Secret a part mounts has the keys `tls.crt`, `tls.key` and `ca.crt`, type `kubernetes.io/tls`. `ca.crt` is the list of authorities that part trusts at that moment. No part mounts `ca.key`.

| Annotation | Meaning |
|---|---|
| `gameplane.local/managed-by: pki` | The issuer owns this Secret and will restore it |
| `gameplane.local/ca-fingerprint` | SHA-256 of the CA that signed `tls.crt` |
| `gameplane.local/authority` | `install` on a per-server Secret of the install CA. Absent while the Secret is still on an old authority |

## Lifetimes

| Item | Value |
|---|---|
| Part and per-server certificates | 90 days, key ECDSA P-256, a new key at every renewal |
| Renewal | When 30 days are left |
| Check interval | Every 15 seconds for control-plane parts. The issuer reads its Secrets by name, so it needs no right to list Secrets |
| Alert | 14 days left on any certificate, 180 days left on the CA |
| Clock tolerance | Valid from one hour before issue |

## Loading

- Go parts read certificate, key and authorities again for each new handshake, from one generation of the mounted Secret. Broken new material refuses new handshakes; it never falls back to old trust or to plain HTTP.
- nginx is reloaded by a watcher when its files change. Open connections finish on the old workers.
- A part without a usable certificate does not start, and its message names the missing file.
- TLS 1.3 on every connection of the install CA, except the two ports an Ingress controller calls (web `https`, API `ingress`): they also accept TLS 1.2, because not every controller speaks 1.3 to its backends. TLS session tickets are off on Go servers.

## Metrics

| Metric | Exported by | Labels |
|---|---|---|
| `gameplane_pki_certificate_not_after_seconds` | operator | `role`, `secret` |
| `gameplane_pki_server_certificate_not_after_seconds` | operator | `server_namespace`, `server`, `role` |
| `gameplane_pki_ca_not_after_seconds` | operator | none |
| `gameplane_pki_legacy_dependents` | operator | `role` |
| `gameplane_tls_refused_callers_total` | every Go receiver with a metrics port | `reason` (`no_certificate`, `unknown_authority`, `expired`, `role_not_allowed`) |

A refused caller is logged with the URI or common name of its certificate and nothing else from it (FR-020).
