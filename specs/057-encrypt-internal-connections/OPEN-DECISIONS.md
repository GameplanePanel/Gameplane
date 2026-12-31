# Open decisions: Encrypt every internal connection (spec 057)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

Already settled by the maintainer on 2026-12-23, and not asked again: every connection between Gameplane parts is mTLS, each part has its own certificate from a single CA, each part checks who is calling, and the Kubernetes API, players, RCON and outside services stay as they are.

## OD-1: Does "a single CA" mean one per cluster, or one for the panel and all its remote clusters? (SETTLED: A, maintainer 2026-12-23)

Today each cluster that runs game servers creates its own agent CA. A central panel reaches a remote cluster only through that cluster's gateway, and that one connection uses a dedicated CA with a check of the caller's exact identity.

- A. One CA per cluster. Inside each cluster every part uses that cluster's CA. The connection from the central API to a remote gateway keeps its own trust, set up when the cluster is registered, as today. (Recommended: a stolen CA key opens one cluster, not all of them, and no private key has to travel between clusters.)
- B. One CA for the panel and every remote cluster. Simplest to describe. The CA's private key, or a way to get certificates signed by the central panel, must reach every remote cluster, and one leak opens every cluster.

**Settled (maintainer picked "One CA per cluster" on the decision card, 2026-12-23):** each cluster has its own CA for all its parts. The connection from the central API to a remote gateway keeps the trust set up when the cluster is registered.

Affects FR-005, FR-009, FR-014, FR-026.

## OD-2: Do metrics and health checks also lose plain HTTP? (SETTLED: B, maintainer 2026-12-23)

Prometheus and the kubelet are not Gameplane parts. Prometheus can be given a client certificate. The kubelet cannot present one: it can only open a TCP connection, do an HTTPS request without a certificate, or run a command inside the container.

- A. Both, no exception. Metrics are served over mTLS and the chart issues a certificate for monitoring, which the shipped monitoring settings use. Health checks stop using a plain HTTP port: they use a command inside the container or a connection check on the mTLS port. Someone who scrapes with their own Prometheus settings must add the certificate (breaking for them). (Recommended: it is the "no plain HTTP anywhere" rule without a list of exceptions.)
- B. Metrics over mTLS as in A, but health checks stay on a plain port that answers only "ok" or "not ok" and carries no data.
- C. Leave metrics and health checks as they are, and do them in a later spec. Smallest change now; the rule then has two named exceptions.

**Settled (maintainer picked "Metrics yes, health checks plain" on the decision card, 2026-12-23):** metrics are served over mTLS, and the chart issues a certificate for monitoring. Health checks keep a plain port that answers only whether the part is healthy and carries no data.

Affects FR-002, FR-033, FR-034, SC-002, the allowed-caller table.

## OD-3: How far does the rule go on the hop from the Ingress controller to web? (SETTLED: A, maintainer 2026-12-23)

The Ingress controller belongs to the user (ingress-nginx, Traefik, a Gateway API controller, a cloud load balancer). Gameplane can make web serve HTTPS only, and can set the annotations that make ingress-nginx talk HTTPS to it. Making the controller present a Gameplane certificate needs settings that differ per controller, and some cannot do it.

- A. Web serves HTTPS only, with a certificate of the install CA. The chart's Ingress talks HTTPS to it for ingress-nginx, and the documentation gives the setting for the other common controllers. Web does not ask the controller for a certificate. A client certificate for the controller is documented as an optional hardening step. With `web.enabled=false` the API gets the same treatment on a port for the Ingress. (Recommended: the hop is encrypted for everyone, and no user's Ingress stops working on upgrade.)
- B. As A, and web also requires a certificate from the controller. Strictest. Installs whose controller cannot present one lose access to the dashboard until they change controller or settings.
- C. Leave this hop as it is; only connections between two Gameplane parts change.

**Settled (maintainer picked "HTTPS, no client certificate" on the decision card, 2026-12-23):** web serves HTTPS only and does not ask the Ingress controller for a certificate. The documentation gives a NetworkPolicy to limit who reaches web; a certificate for the controller as optional hardening was dropped (maintainer, 2026-12-31).

Affects FR-006, FR-035, the allowed-caller table, User Story 5.

## OD-4: What happens to the certificates of an install that is already running? (SETTLED: B, maintainer 2026-12-23)

Running installs have an agent CA, one certificate per game server signed by it, a DNS CA and a shared client certificate. Game server Pods hold their certificate and trust their CA until they are told otherwise.

- A. The existing agent CA becomes the install CA. Agents keep their certificates and nothing restarts. New certificates per part are issued from it, the DNS parts move to it, and the shared client certificate is replaced by one per part. Agents learn the caller check when their Pod is next updated; until then they accept the API and the operator as today. (Recommended: no game server restart and no moment where two authorities must both be trusted. The cost: the CA keeps its current key and end date, and an install that wants a fresh CA runs the documented replacement.)
- B. A new CA for everyone. Every part trusts the old and the new CA for one release, certificates are re-issued in the background, and the old CA is dropped in the release after. Cleanest end state. More moving parts, and two releases to finish.
- C. A new CA at once; game servers restart at upgrade to pick it up. Simplest to build; players are disconnected once.

**Settled (maintainer picked "New CA, both trusted for a release" on the decision card, 2026-12-23):** an upgraded install gets a new CA. For one release every part trusts the old authorities and the new one while certificates are re-issued in the background. The release after drops the old ones.

Affects FR-021 to FR-026, SC-005, User Story 3.

## OD-5: Does the Docker Compose panel also publish HTTPS on the host? (SETTLED: A)

Raised by the plan ([research R12](research.md#r12-docker-compose-fr-032)). The Compose panel publishes web on `127.0.0.1:8080` as plain HTTP today. That port is reachable only from the same machine, and the admin's own reverse proxy (Caddy, nginx, Traefik) connects to it. OD-3 made web serve HTTPS only towards an Ingress controller.

- A. HTTPS there too. The port becomes `127.0.0.1:8443` with a certificate of the install CA. Every Compose user changes one line in their reverse proxy, and the guide gives it for the common ones. (Recommended: one rule everywhere, and web has a single listener to test.)
- B. Keep plain HTTP on the loopback port for Compose only. Nothing changes for Compose users. Web then has a plain listener in one install type, which FR-035 does not allow as written.

**Settled by the maintainer, 2026-12-23: A, HTTPS there too.** The plan was already written for A.

Affects FR-032, FR-035, the Compose rows of `contracts/ports.md`.

## OD-6: Which part may create certificate Secrets in the panel's namespace? (SETTLED: A, maintainer 2026-12-26)

Kubernetes cannot limit "create" to certain names. A part that may create and read Secrets in the panel's namespace could therefore get the login token of any other part there, which `TestHelmInstall_OperatorSecretNamespaceBoundary` refuses for the operator.

- **A (chosen):** a small Pod of its own, `gameplane-pki`, issues the certificates. The operator gains no right and the test stays as it is.
- **B:** the operator issues them, as first planned, and that line of the test changes.
