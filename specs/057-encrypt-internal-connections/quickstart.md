# Quickstart: checking spec 057 on a cluster

Use a disposable cluster (kind or a test cluster), never a real install. Commands assume the release `gameplane` in namespace `gameplane-system` and game servers in `games`. Details behind each check are in the [contracts](contracts/).

## Prerequisites

- A cluster with 2 workers, ingress-nginx, the Prometheus Operator CRDs, and a network plugin that lets a privileged debug Pod capture traffic on a node.
- The chart built from the branch, with every optional part on: SFTP, syslog bridge, bundled telemetry receiver, DNS with one provider, capture, `serviceMonitors.enabled=true`.
- Two running game servers, one of them with a tunnel.

## 1. New install: nothing readable, nothing plain (User Story 1)

1. Install with no `pki` value. Expect every Pod ready and `kubectl -n gameplane-system get cm gameplane-pki-legacy -o jsonpath='{.data.phase}'` to print `install-only`.
2. Start a capture on both nodes, then sign in on the dashboard, open a console, sign in by SFTP with a password, upload a file, change a setting, and trigger a telemetry report.
3. Search the capture for the password, the session cookie value, the SFTP service token and the word `actor`. Expect no match.
4. From a throwaway Pod, send `GET /` over plain HTTP to every port in [ports.md](contracts/ports.md). Expect an answer only from the health ports, and only `ok`.

## 2. Roles (User Story 2)

1. Start a helper Pod that mounts `gameplane-pki-web`. Call an agent on 8090, a DNS manager, the bridge and the telemetry receiver. Expect every handshake to fail.
2. Repeat with `gameplane-pki-sftp` against everything but the API.
3. With `gameplane-pki-operator`, call an agent's `/console`. Expect `403`.
4. Expect `gameplane_tls_refused_callers_total` to have risen on each receiver, and one log line per refusal with the caller's URI.

## 3. Upgrade from the last published release (User Story 3)

1. Install v0.6.4 with the same optional parts, create users, start the two servers and connect a player.
2. Upgrade to the branch chart with `helm upgrade` and no new value, while a loop calls the dashboard's server list once a second.
3. Expect: the player's server restarts once (the usual agent update) and at no other time; the loop's failures last no longer than in an upgrade from v0.6.3 to v0.6.4 measured the same way; `phase` is `transition`.
4. Within a few minutes expect `legacyDependents` to be empty, and `openssl s_client` against an agent to show the install CA as issuer.
5. Pin one server to the v0.6.4 agent image. Expect it to stay listed in `legacyDependents` and its console to keep working.
6. Roll back with `helm rollback`. Expect consoles and files to work.
7. Repeat steps 1 to 4 by applying a rendered chart (`helm template | kubectl apply`), with the values the Argo CD guide gives.

## 4. Renewal and replacement (User Story 4)

1. Set `pki.certificateLifetime=1h` and `pki.renewBefore=30m` on a test install, keep a console and an SFTP session open, and wait 35 minutes. Expect every Secret to change, no Pod restart, and both sessions still open.
2. Delete `gameplane-pki-web`. Expect it back within seconds and the dashboard to answer.
3. Run the documented CA replacement. Expect `phase` in `gameplane-pki-status` to go `rotating` then `current` in under 15 minutes, no Pod restart, and `openssl s_client` to show the new CA everywhere.

## 5. Metrics, health, Ingress (User Story 5)

1. Expect every Gameplane target `up` in Prometheus.
2. `curl -k https://<agent pod>:9090/metrics` without a certificate from a throwaway Pod: expect the handshake to fail.
3. `curl http://<api pod>:8081/readyz?x=1`: expect `ok` and nothing else; `POST` to it: expect `405`.
4. Open the dashboard through the Ingress. In the ingress-nginx configuration, expect the backend to be `https`.
5. With Traefik in place of ingress-nginx, apply the documented setting and repeat step 4.

## 6. Closing release

1. On the install of part 3 with the pinned server still pinned, try the closing chart. Expect the preflight to fail and name that server; expect nothing else to have changed.
2. Remove the pin, wait for `legacyDependents` to be empty, upgrade. Expect the old Secrets to be gone and everything to work.
3. On a fresh v0.6.4 install, try the closing chart directly. Expect the preflight to fail with the "upgrade to the transition release first" message.

## 7. Docker Compose

1. `docker compose up -d` in `deploy/standalone`. Expect three services and the panel on `https://127.0.0.1:8443`.
2. `docker compose exec web` a plain HTTP request to `gameplane-api:8443`. Expect it refused.
3. Remove the `panel-pki` volume's `web` directory and restart `pki`. Expect it re-created and the panel to answer.
