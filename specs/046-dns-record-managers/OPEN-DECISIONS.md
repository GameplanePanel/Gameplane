# Open decisions: spec 046 DNS records through provider managers

Only a decision valgul answers is written here as settled. OD-1 to OD-6 were raised on 2026-11-27 with the first spec draft and asked as decision cards. OD-1 to OD-6 are settled. Planning raised OD-7 and OD-8 on 2026-11-27; both are settled. OD-11 (review 3, F14: per-provider DNS Secret namespaces) is settled. No decision is open.

## OD-1: How does this live next to ExternalDNS? (SETTLED: own answer, valgul 2026-11-27)

Today the operator writes the ExternalDNS hostname hint on every Service with a hostname (`docs/networking.md`). Issue #1006 asked for ExternalDNS to keep all DNS writes.

- A. Both stay. The ExternalDNS hint is unchanged; a hostname in a zone connected to Gameplane is published by Gameplane, and for that server the operator stops writing the hint so the two never fight over one name. (Recommended: no change for current ExternalDNS users, no double writers.) Moving a name that ExternalDNS already published: Gameplane never touches a record it did not create (FR-007), so it publishes the name only once the ExternalDNS record is gone. ExternalDNS removes it itself when the hint disappears if it runs with `--policy=sync`; with `upsert-only` the admin removes it. How Gameplane guides that removal is left to planning.
- B. Gameplane's DNS layer replaces the hint: the hint is removed for every server once the layer is enabled. Simpler, but breaks setups that rely on ExternalDNS for names outside connected zones.
- C. Gameplane's layer only does SRV records and leaves address records to ExternalDNS.

**Settled (valgul, thread 2026-11-27):** "the hint remain in any case, but if there is a manager this hint also get published to DNS and it not only a view thing" (correcting his earlier "hint became a real info that publish to the manager not a simple info", which was first misread as replacing the hint). The operator keeps writing the `external-dns.alpha.kubernetes.io/hostname` hint on every Service with a hostname, exactly as today, whether or not the DNS layer is enabled. When the hostname is in a zone that has a manager, Gameplane also publishes it through the DNS service, so the hostname is a real DNS record and not only the name shown in the dashboard. Options A to C above are superseded. No breaking change.

## OD-2: Which providers ship in the first release? (SETTLED: B, valgul 2026-11-27)

- A. Cloudflare, OVH, Hetzner, plus the hosted zone manager. (Recommended: the three providers you named, and the zone manager covers any provider with secondary zones.)
- B. A, plus RFC 2136 dynamic update (BIND, PowerDNS, Knot, Technitium and others).
- C. Cloudflare only plus the zone manager first; OVH and Hetzner in a follow-up.

**Settled (valgul, decision card 2026-11-27):** B, "Those + RFC 2136": managers for Cloudflare, OVH and Hetzner, an RFC 2136 dynamic-update manager (BIND, PowerDNS, Knot, Technitium and others), plus the hosted zone manager.

## OD-3: Who may connect and change DNS zones? (SETTLED: A, valgul 2026-11-27)

Permission changes are owned by spec 039 (per-server access, in progress on branch `feat/039-per-server-access`, not yet in `specs/` on `master`). Option A needs nothing from 039; option B adds the permission inside 039's permission model and waits for it to merge.

- A. Admins only, through the existing admin role; no new permission now. (Recommended: no clash with spec 039; a finer permission can come later through 039.)
- B. A new permission `dns:write`, added together with spec 039.
- C. Admins connect zones; any user who can edit a server's networking can turn publication on or off for that server. (This is FR-006 under any option; C only adds that nothing else is delegated.)

**Settled (valgul, decision card 2026-11-27):** A, "Admins only, no new permission": zones are connected and changed through the existing admin role; no new permission, nothing needed from spec 039.

## OD-4: Does the zone manager answer public DNS queries? (SETTLED: A, valgul 2026-11-27)

- A. Hidden primary: it only serves zone transfers and change notices to the allowed secondaries; the public answers come from those secondaries. (Recommended: no public DNS port to expose or defend from the cluster, works behind NAT.)
- B. Public authoritative too: it also answers queries on port 53 and can be listed as an NS of the zone.
- C. Both, chosen per zone.

**Settled (valgul, decision card 2026-11-27):** A, "Hidden primary only": the zone manager only serves zone transfers and change notices to the allowed secondaries; it does not answer public queries.

## OD-5: Can admins keep their own records in a hosted zone? (SETTLED: A, valgul 2026-11-27)

- A. Yes: admins can add, edit and delete any record type (MX, TXT, CNAME, …) in the dashboard, and can import an existing zone file once. Gameplane-owned records cannot be edited by hand. (Recommended: a primary DNS for a whole zone has to hold more than game records.)
- B. No: a hosted zone only holds SOA, NS and Gameplane's server records; other names go in a different zone.
- C. Import a zone file only, no editing in the dashboard.

**Settled (valgul, decision card 2026-11-27):** A, "Yes, edit + one-time import": admins add, edit and delete any record type in a hosted zone from the dashboard and can import an existing zone file once; Gameplane-owned records cannot be edited by hand.

## OD-6: Where do the DNS service and managers live? (SETTLED: A, valgul 2026-11-27)

- A. A new split repository `GameplanePanel/dns` (submodule `dns/`, own Go module, images built from the Gameplane root, like `tunnel`), holding the central service and every manager. (Recommended: same shape as other optional components; providers' SDKs stay out of the main `go.work`.) Sessions cannot create repositories, so valgul would create it.
- B. Inside the main repository, as new Go modules (`dns/` with one sub-module per manager).
- C. The central service in the main API, managers in a new split repository.

**Settled (valgul, decision card 2026-11-27):** A, "New repo GameplanePanel/dns": a new split repository holds the central DNS service and every manager, checked out as the `dns/` submodule with its own Go module, images built from the Gameplane root like `tunnel`. valgul creates the repository before build work starts.

## OD-7: How do the managers run next to the hub? (SETTLED: A, valgul 2026-11-27)

Raised by planning (research.md R5). Spec FR-012 says provider credentials never reach the hub; Kubernetes gives one ServiceAccount per pod.

- A. Each enabled manager is its own small pod (Deployment) with its own ServiceAccount that can read credential Secrets; the hub pod cannot read any Secret. (Recommended: credentials really stay with the manager, the zone manager gets its own port 53 Service, one broken manager never restarts the hub.)
- B. Managers are sidecar containers in the hub pod, each with its credentials mounted as files. Fewer pods, but every container shares the pod's ServiceAccount and adding or changing a zone's credentials restarts the whole pod.

**Settled (valgul, decision card 2026-11-27):** A, "Own pod per manager": each enabled manager is its own Deployment with its own ServiceAccount that can read credential Secrets; the hub cannot read any Secret.

## OD-8: One DNS hub per cluster, or one for the whole panel? (SETTLED: A, valgul 2026-11-27)

Raised by planning (research.md R2). Each cluster runs its own operator today; a standalone panel has no Kubernetes of its own.

- A. One hub per game cluster, installed with that cluster's chart; zones are set per cluster in the dashboard, which can add the same zone to several clusters at once. Ownership markers include the cluster, so clusters never touch each other's records. (Recommended: same model as the operator, works for standalone panels, everything stays Kubernetes resources.)
- B. One hub next to the panel for all clusters, reading every cluster's record orders through the API. One copy of each credential, but needs new panel storage for standalone panels and writes status across clusters from outside the operator.

**Settled (valgul, decision card 2026-11-27):** A, "One hub per game cluster": each game cluster runs its own hub and managers from its chart; zones are set per cluster, and the dashboard can add one zone to several clusters at once.

## OD-9: API details the contract left open (SETTLED: all 13 as built, valgul 2026-11-30)

Raised while building the API (tasks T041, T051). Each row is what the code does.

| # | Question | Settled answer |
|---|---|---|
| 1 | List response shape | `{items: [...]}`, like every other Gameplane list |
| 2 | Route prefix | `/dns/...`, no `/api/v1` prefix |
| 3 | Zone create on several clusters when one fails | All or nothing: every cluster is checked first, then created, and everything is undone if one fails |
| 4 | Namespace of credentials Secrets and of the Admin record set | Admin record set: the control-plane (release) namespace. Credentials Secrets: superseded by OD-10, their own namespace `<control-plane ns>-dns` |
| 5 | Credentials Secret when a zone is deleted | Superseded (valgul, decision card 2026-12-01, "Yes, delete it on disconnect"): the API marks the zones whose Secret it creates with `gameplane.local/dns-delete-credentials: "true"`, and once the zone's records are withdrawn the DNS hub asks that zone's provider manager to delete the Secret (valgul, decision card 2026-12-01, "The provider manager": the hub never touches Secrets, FR-012), so reconnecting works without manual cleanup. Zones without the annotation keep their Secret. Creating a zone whose Secret already exists is still refused with 409 |
| 6 | TSIG keys of hosted zones | The admin creates the Secrets; the API never creates or returns a key |
| 7 | Limits | The CRD limits apply: 64 records per record set, TTL 60 to 86400. An import with more than 64 record sets is refused as a whole |
| 8 | Import line that collides with a server-owned record | The whole import is refused with 409 |
| 9 | Record id | First 16 hex characters of sha256(name + type); renaming a record changes its id |
| 10 | `/test` | Stamps an annotation on the zone and returns the current state at once |
| 11 | DNS CRDs missing | Every `/dns` route returns 404 |
| 12 | Admin check | Admin of the target cluster (permission `*` on that cluster), checked for each entry of `clusters[]` |
| 13 | Audit | The standard audit row after the request, no extra synchronous write |

**Settled (valgul, decision card 2026-11-30):** "Accept all 13".

## OD-10: Where do DNS credential Secrets live? (SETTLED: A, valgul 2026-12-01)

Raised by the chart build (PR D). Each manager's Role can `get` every Secret in the namespace it is bound in: Kubernetes RBAC cannot select Secrets by label, and the credential Secret names are chosen when an admin adds a zone. The control-plane namespace is also the API's credential store (login providers, database key, remote cluster kubeconfigs), so DNS Secrets cannot share it.

- A. A namespace for DNS Secrets alone, created by the chart: the control-plane namespace plus `-dns`. The API stores provider credentials and TSIG keys there and the managers read them there; the Admin DNSRecordSet stays in the control-plane namespace. DNS turns on with default values. (Recommended: a manager that is broken into reaches DNS credentials only.)
- B. DNS Secrets stay in the control-plane namespace, and every manager's ServiceAccount can read the other Secrets there.

**Settled (valgul, 2026-12-01):** A, "Yes, own DNS namespace". An earlier card the same day asked whether to require a dedicated control-plane namespace and was answered yes, but its premise was wrong (the namespace it called dedicated is the API's credential store); this entry replaces it. The name is a fixed convention, not a value, so the API can derive it for every cluster.

## OD-11: One DNS Secret namespace per provider? (SETTLED: A, valgul 2026-12-03)

Raised by the third external security review (2026-12-01, finding F14): under OD-10 every provider manager's Role reaches every Secret of the shared DNS namespace, including `delete`, so a broken-into manager could read or remove another provider's credentials. The label checks inside the manager are not a Kubernetes-enforced boundary.

- A. One namespace per provider, created by the chart only for enabled provider managers: `<control-plane ns>-dns-<provider>`. The API writes a provider zone's Secret there and that provider's manager alone can read or delete it. TSIG keys of hosted zones stay in `<control-plane ns>-dns`, read by the zone manager only. No Secret migration: DNS is not in a release yet. (Recommended.)
- B. Keep the shared namespace and record it as an accepted trade-off.
- C. Defer to after v1.

Settled: A (valgul, decision card 2026-12-03, "One namespace per provider"). Shipped in #1228, which refines OD-10: provider credentials live in `<control-plane ns>-dns-<provider>`, TSIG keys stay in `<control-plane ns>-dns`.

## Chart values that differ from contracts/helm-values.md as first written (PR D)

Recorded here so the contract is not read as settled where the chart went further. None changes a decision above.

- Image references default to `{image.registry}/dns-hub` and `{image.registry}/dns-manager` with the release image tag (and `image.digests`), like every other chart image, instead of a fixed `ghcr.io/gameplanepanel/...` repository.
- `dns.clusterID` is new: the cluster identity written into ownership markers (default `gateway.clusterID`, then the UID of `kube-system`).
- `dns.managers.rfc2136.ports` is new: egress ports of the dynamic-update server for the NetworkPolicy (default 53).
- `dns.enabled` is refused with `argoCD.enabled`: the DNS CA and certificates are generated at install time.
- The zone manager listens on 5353 in the pod (non-root) and its Service exposes 53.
- The hub runs as a single replica.
- `dns.panelSubjects` is new: on a remote operator-only install it grants the central panel's kubeconfig identity the DNS access the native API gets (DNSZone objects, Admin record sets, credential Secrets), like `operator.securitySettingsSubjects`. Empty grants nothing.
- The DNS layer has its own CA and certificates (`dns-tls.yaml`) instead of the `mtls.yaml` helpers.
- Placement values `dns.nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName` are new.
