# Networking & Address Pools

Gameplane exposes game servers through Kubernetes Services, with optional integration with your cluster's load-balancer address manager to assign specific public addresses or address pools to each server.

## NetworkPolicy isolation and migration

NetworkPolicies are additive. An allowance in one policy cannot be narrowed by
another policy. Enforcement also requires a CNI that implements NetworkPolicy.

Every server whose template advertises a port gets sentinel isolation by
default. The operator labels the game and sentinel pod templates and creates
two owned policies: `<server>-sentinel-ingress` and `<server>-sentinel-egress`.
They allow a sentinel to reach only its own server's advertised container
ports, with the declared protocol. The sentinel only listens on and dials
advertised ports, so wake works as before. Management ports must remain
`advertise: false`. The legacy chart policies exclude isolated sources and
destinations; only a template with no advertised port keeps the broad
sentinel-to-game allowance (it has nothing to proxy).

A server that was running before the upgrade that made this the default keeps
its unlabeled game pod, still covered by the legacy rules, until its next start
(stop and start, or sleep and wake), so the upgrade restarts no game. The
sentinel takes the label at once. Modules may still set
`GameTemplate.spec.sentinelIsolation: true` to label running servers
immediately; it requires an advertised port.

The operator applies the isolation in this order:

```mermaid
flowchart TD
    T["GameTemplate"] --> P{"Advertised ports declared?"}
    P -- "no, sentinelIsolation: true" --> N["Reconcile stops with a Failed phase;<br/>existing sentinel exposure is revoked"]
    P -- yes --> L["Game and sentinel pod templates labeled gameplane.local/sentinel-isolation: true"]
    L --> R["Pods roll out; StatefulSet selectors unchanged"]
    R --> Y["Per-server policies: &lt;server&gt;-sentinel-ingress and &lt;server&gt;-sentinel-egress"]
    Y --> Z["Sentinel reaches only its server's advertised ports"]
```

Upgrade the CRDs, operator and chart together. Existing game pods acquire the
isolation label at their next start (or roll out at once with an explicit
opt-in); StatefulSet selectors stay unchanged. Do not claim isolation until both game and sentinel
pods have the label and the per-server policies exist. Other administrator-added
policies can still grant wider access. Disabling chart NetworkPolicies or using
a non-enforcing CNI does not provide this boundary.

Probe and API-server narrowing is a separate installation option:

```yaml
networkPolicies:
  enabled: true
  strict: true
  kubeletCIDRs: ["192.0.2.10/32"]       # Replace with observed kubelet sources.
  probePorts:
    - {protocol: TCP, port: 25565}    # Replace with all configured probe ports.
  apiServerCIDRs: ["198.51.100.20/32"] # Replace with actual API endpoints.
```

Strict mode rejects missing/empty lists, malformed CIDRs and invalid probe
ports. It never supplies broad fallback ranges. API egress is limited to the
listed addresses on TCP 443/6443. Choose addresses based on your CNI's policy
evaluation point: service DNAT or source SNAT can change which address it sees.
Include every control-plane endpoint and kubelet source that can host a server;
update these lists when nodes or endpoints change. CNI host-traffic exceptions
may still apply.

On Cilium, addresses of nodes and Pods do not match these lists. See
[Cilium](#cilium).

Before enabling strict mode, inventory the actual endpoints and configured
game probes, observe their traffic in the CNI, then validate game readiness,
agent heartbeats, wake requests and API/operator agent access in a staging
namespace. The default profile retains RFC1918/link-local API egress for
compatibility, and admits kubelet probes only to each server's probe ports
(`networkPolicies.probeIngress.enabled`, on by default). It does not isolate
those paths.
Narrowing sentinel traffic alone cannot remove those separate grants.

The dedicated CI `network-isolation` bucket installs pinned Cilium with
its default CIDR matching, exercises
real allowed/denied connections, and upgrades existing legacy templates.
The default kindnet fixture only verifies policy shape.

## Cilium

Cilium gives every Pod and node an identity and does not match them against CIDR
rules. `0.0.0.0/0` there means "every address outside the cluster". See
[Cilium's CIDR rules](https://docs.cilium.io/en/stable/security/policy/layer3/#selecting-pods-or-nodes-with-cidr-ipblock).
Three connections are affected:

| Connection | On Cilium by default | What to do |
| --- | --- | --- |
| Game agents, wake sentinels, playit relays, DNS managers and the remote gateway to a Kubernetes API server that runs on a node (k3s, kubeadm) | Blocked by the CIDR rules: stale status, no wake on join | Nothing with a normal `helm install`. See [API server](#api-server) for offline renders. |
| Players who arrive through a gateway Pod (mc-router, Traefik) to a game server or its sentinel | Blocked | Set `gameIngress.peerSelectors`. |
| Backup, restore and backup download Jobs to a repository Pod (Garage, MinIO, a restic REST server) | Blocked | Set `backupEgress.peerSelectors`, and add the port. |

Players who connect to a NodePort or LoadBalancer address from outside the
cluster are matched by `gameIngress.fromCIDRs` and need nothing more.

### API server

With `networkPolicies.ciliumPolicies: auto`, the default, the chart adds
CiliumNetworkPolicies that allow the `kube-apiserver` entity on TCP 443 and 6443
when the cluster has that resource type. `helm template` cannot ask the cluster,
so set `always` when you render offline. Argo CD passes the cluster's resource
types to Helm, so `auto` works there. `never` leaves them out, for example when
you set Cilium's `policyCIDRMatchMode: nodes` or manage these policies yourself.

### Gateways and repositories inside the cluster

```yaml
networkPolicies:
  gameIngress:
    peerSelectors:
      - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: minecraft-gateway } }
        podSelector: { matchLabels: { app.kubernetes.io/name: mc-router } }
  backupEgress:
    ports:
      - { protocol: TCP, port: 443 }
      - { protocol: TCP, port: 22 }
      - { protocol: TCP, port: 3900 } # Garage's S3 port
    peerSelectors:
      - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: garage } }
        podSelector: { matchLabels: { app.kubernetes.io/name: garage } }
```

Use the labels of your own Pods. The port is the one the Pod listens on, not the
Service's. A gateway reaches the ports the game advertises, never RCON or the
agent. Each entry needs both selectors, and neither may be empty. These are plain
NetworkPolicy rules, so they work on every network plugin.

A gateway that uses `hostNetwork` has its node's identity, which no NetworkPolicy
can name. Allow it with your own CiliumNetworkPolicy, for the game's port only:

```yaml
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: players-from-node-gateway
  namespace: gameplane-games
spec:
  endpointSelector:
    matchExpressions:
      - { key: app.kubernetes.io/name, operator: In, values: [gameplane-game, gameplane-waker] }
  ingress:
    - fromEntities: [host, remote-node]
      toPorts:
        - ports:
            - { port: "25565", protocol: TCP }
```

### Your own policies for the panel

The chart leaves the panel's own namespace open: it adds no default deny there.
If you add one, allow at least these outbound connections:

- the API and the operator to DNS and the Kubernetes API server;
- the API and the operator to game Pods on TCP 8090, and the API to backup
  archive workers on TCP 9443;
- the API and the operator to the module and theme registries. For the official
  ones that is `ghcr.io` and `pkg-containers.githubusercontent.com` on TCP 443.
  The operator reads the module registry on a schedule, not only when you
  install something;
- the API to your sign-in provider, and to the mod sites you use.

### Check it

```sh
kubectl -n gameplane-games get networkpolicies,ciliumnetworkpolicies
hubble observe --namespace gameplane-games --verdict DROPPED --follow
```

Join a sleeping server through your gateway and run a backup while the second
command runs. A dropped connection shows its source, destination and port.

## Address Pool Overview

When a GameServer is exposed as a LoadBalancer (`spec.networking.expose: LoadBalancer`), it can request a specific external address or address pool. The operator translates this request to your cluster's load-balancer flavor so the same CRD works whether you run MetalLB, Cilium, or no address manager at all.

The address preference is optional—it only takes effect when expose mode is LoadBalancer, and it does not affect ClusterIP, NodePort, or Hostport servers.

### Flavors

Your cluster must have one of these configured via the Helm value `operator.addressManager` (see [`install.md`](install.md)):

**MetalLB**

MetalLB manages pools of available IPs. When you set `spec.networking.addressPool: my-pool` or `spec.networking.address: 203.0.113.50`, the operator writes:
- Annotation `metallb.io/address-pool: my-pool` (if requesting a pool)
- Annotation `metallb.io/loadBalancerIPs: 203.0.113.50` (if requesting a specific address)

MetalLB's controller observes these annotations and assigns an address accordingly. See [MetalLB's documentation](https://metallb.universe.tf/) for pool setup and address allocation policies.

**Cilium**

Cilium's LB IPAM manager also organizes addresses into pools. When you set a pool or address, the operator writes:
- Label `gameplane.local/lb-pool: my-pool` (if requesting a pool)
- Annotation `lbipam.cilium.io/ips: 203.0.113.50` (if requesting a specific address)

**Critical requirement**: The label `gameplane.local/lb-pool` is a Gameplane convention, not a key Cilium recognizes natively. For the pool preference to take effect, you **must** mirror it in your `CiliumLoadBalancerIPPool` resource's `spec.serviceSelector`, otherwise the pool label selects nothing and the address assignment uses the cluster's default pool.

Example `CiliumLoadBalancerIPPool` with a Gameplane pool selector:

```yaml
apiVersion: cilium.io/v2
kind: CiliumLoadBalancerIPPool
metadata:
  name: gameservers
spec:
  blocks:
  - cidr: 203.0.113.0/24
  serviceSelector:
    matchLabels:
      gameplane.local/lb-pool: gameservers
```

This ensures that when a GameServer requests pool `gameservers`, the label routes the address assignment to this pool.

**None** (default)

When `operator.addressManager` is `none`, the operator does not mutate the Service at all. A pool or address preference is recorded on the GameServer's `AddressAssignment` condition as **unhonored** — this prevents the server from silently coming up on a default-pool address while looking assigned. The preference is visible in the condition for troubleshooting, but not applied to the Service.

## Setting an Address Pool or Specific Address

### Via CRD (kubectl)

Edit the GameServer and set one or both of `spec.networking.addressPool` and `spec.networking.address`:

```yaml
apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: my-server
spec:
  templateRef:
    name: minecraft-java
  networking:
    expose: LoadBalancer
    addressPool: public-servers    # Optional: request a specific pool
    # address: 203.0.113.50        # Optional: request a specific address
```

The pool and address names come from your address manager's own configuration. For MetalLB, use the name of an `IPAddressPool` resource; for Cilium, use the name you gave to a CiliumLoadBalancerIPPool.

### Via Dashboard

1. Create or edit a server.
2. Set **Expose mode** to `LoadBalancer`.
3. Under **Networking**, fill in **Address pool** (pool name) and/or **Address** (specific IP).
4. Save.

The dashboard translates these to the CRD fields; the operator then applies them to the Service.

## Address Preference Behavior

The operator checks a requested pool or address in this order, and the first matching branch sets the `AddressAssignment` reason:

```mermaid
flowchart TD
    A["Pool or address requested"] --> B{"Expose is LoadBalancer?"}
    B -- no --> C["IgnoredForExposureMode"]
    B -- yes --> D{"Explicit address is an IP?"}
    D -- no --> E["InvalidAddress"]
    D -- yes --> F{"operator.addressManager"}
    F -- "metallb or cilium" --> G["Operator writes annotation or label on the Service"]
    F -- none --> H["NoAddressManagerConfigured"]
    G --> I["Assigned, AssignmentPending or a failure reason"]
```

### When Expose Mode is LoadBalancer

- `addressPool` and `address` are honored by the address manager (MetalLB or Cilium).
- The operator records `status.conditions[type=AddressAssignment]` showing whether the assignment is `Assigned`, still `AssignmentPending`, or has failed (e.g., `ServiceNotReady`, `NoAddressManagerConfigured`).
- Once assigned, `status.endpoints` lists the address and pool name.

### When Expose Mode is Not LoadBalancer

- `addressPool` and `address` are ignored by the operator.
- `status.conditions[type=AddressAssignment]` reason becomes `IgnoredForExposureMode`, explaining that the preference only applies to LoadBalancer.
- This prevents confusion if the fields are set but not in use.

### When No Address Manager is Configured

- A preference is recorded on the `AddressAssignment` condition as `NoAddressManagerConfigured`.
- The Service gets no address-pool annotations or labels.
- The server comes up on whatever address the cluster's default policy assigns.

## Troubleshooting Address Assignment

### Reading the Condition

Check the server's AddressAssignment condition:

```bash
kubectl get gs my-server -o jsonpath='{.status.conditions[?(@.type=="AddressAssignment")]}'
```

This shows the current state and a human-readable message. Common reasons:

| Reason | Meaning | Action |
|--------|---------|--------|
| `Assigned` | Address successfully assigned from the requested pool. | No action needed; the server is reachable at the assigned address. |
| `AssignmentPending` | Address requested, but the load-balancer has not assigned one yet. | Wait; address assignment can take a few seconds. If this persists, check the load-balancer's own status. |
| `ServiceNotReady` | The LoadBalancer Service does not exist yet or is not typed LoadBalancer. | Verify expose mode is set to `LoadBalancer`. Check that the service object was created: `kubectl get svc my-server`. |
| `IgnoredForExposureMode` | Pool/address was set, but expose mode is not LoadBalancer. | Change expose mode to `LoadBalancer` to honor the preference, or remove the pool/address preference. |
| `InvalidAddress` | The requested `spec.networking.address` is not a parseable IP address. Rejected before it ever reaches the address manager; no annotation or label is written. | Correct `spec.networking.address` to a valid IP literal. |
| `NoAddressManagerConfigured` | Preference set, but the cluster has no address manager configured. | Contact your cluster admin to configure `operator.addressManager` in the Helm chart, or unset the preference. |
| `PoolNotFound` | The requested pool does not exist in the cluster. For Cilium, this is derived directly from the Service condition `cilium.io/IPAMRequestSatisfied=False` (reason `no_pool`). For MetalLB, this is a best-effort detection via direct IPAddressPool lookup, so it is not guaranteed to appear — a MetalLB that stays silent leaves the condition on `AssignmentPending` instead. | Check the pool name against the address manager's own resources (`kubectl get ipaddresspool -A` for MetalLB, `kubectl get ciliumloadbalancerippool` for Cilium), then correct `spec.networking.addressPool`. |
| `AllocationFailed` | The address manager could not allocate an address from the requested pool. For MetalLB, this covers exhausted pools, addresses outside the pool's range, and other allocation errors — the specific cause is in the condition message. For Cilium, this is derived from the Service condition `cilium.io/IPAMRequestSatisfied=False` (reason `out_of_ips`). | Free an address by deleting or re-pooling another Service, widen the pool's CIDR, or point the server at a different pool. Check the condition message for the specific cause. |
| `AddressInUse` | The requested explicit address is already taken. The operator detects this directly when another GameServer anywhere in the cluster already reports that address in its `status.endpoints` (named as `namespace/name` if the conflict is in a different namespace); it is also derived best-effort from address-manager Warning events when the clash is with a non-Gameplane Service or a host on the network. | Pick a free address, or release it on the server that holds it. The condition message names the conflicting GameServer when the operator found it itself. |

### Checking the Service Metadata

Verify the operator applied the annotations/labels:

```bash
# MetalLB
kubectl get svc my-server -o jsonpath='{.metadata.annotations}' | jq '.["metallb.io/address-pool"]'

# Cilium
kubectl get svc my-server -o jsonpath='{.metadata.labels}' | jq '.["gameplane.local/lb-pool"]'
```

If the expected key is missing, the operator may not have applied it. Check:
1. **Expose mode**: Must be `LoadBalancer`.
2. **Address manager flavor**: Verify `operator.addressManager` matches your setup (e.g., if you set `cilium`, the label should appear; if `none`, it should not).
3. **Operator logs**: `kubectl logs -n gameplane-system deployment/gameplane-operator` for errors during reconciliation.

### Address Manager Setup Issues (Cilium Only)

For Cilium, verify the load-balancer pool's serviceSelector matches the label the operator sets:

```bash
# Check the pool resource
kubectl get ciliumloadbalancerippool gameservers -o yaml | grep -A 5 serviceSelector

# Verify the GameServer service has the matching label
kubectl get svc my-server -L gameplane.local/lb-pool
```

If the label is on the Service but the address is not assigned, the pool's `spec.serviceSelector` may not include it, or there are no free addresses in the pool's CIDR.

### MetalLB Pool Issues

For MetalLB, check:

```bash
# Verify the pool exists
kubectl get ipaddresspool my-pool

# Check MetalLB's speaker log for assignment failures
kubectl logs -n metallb-system -l app=metallb -c speaker
```

Common causes: pool does not exist, pool has no free addresses, or an IP conflict exists on the network.

## Live Address Changes

When you change `spec.networking.addressPool` or `spec.networking.address` on a running server (one with connected players), the following happens:

1. The operator updates the Service's annotations (for MetalLB) or labels (for Cilium) on the next reconcile to reflect the new preference.
2. The load-balancer controller observes the updated Service metadata.
3. The load-balancer then re-evaluates the address assignment based on the new preference.

**What happens to the assigned address:**

The exact behavior depends on the load-balancer implementation and is not fully determined by the operator code alone:

- **MetalLB**: When the `metallb.io/address-pool` annotation changes, MetalLB's controller may either reassign an address from the new pool or leave the current address in place (if it belongs to the new pool). The specific behavior depends on MetalLB's allocation policy and your pool configuration. Reassignment, if it occurs, causes existing player connections using the old address to drop; new join attempts use the new address.
- **Cilium**: Similarly, when the `gameplane.local/lb-pool` label changes, Cilium's LB IPAM re-evaluates the pool selection and may reassign the address. The specific behavior is configuration-dependent.

For this reason, **changing the pool on a live server should be avoided when possible**. If you must change it, do so during low-traffic windows and notify players that a brief connectivity interruption may occur.

**Verification:**

The project's e2e test `TestAddressPool_ChangePoolOnRunningServer` verifies that the pool assignment metadata is updated on the GameServer's status; it does not verify whether the actual IP address remains stable or changes, as this is load-balancer dependent. To determine the exact behavior in your deployment, test the address-change scenario against your specific load-balancer version and pool configuration before relying on it in production.

## A Hostname as the Server's Address

Set `spec.networking.hostname` to the DNS name players use. The operator
adds it to the Service as an external-dns hint
(`external-dns.alpha.kubernetes.io/hostname`), and on a LoadBalancer server,
once the load balancer has published an address, `status.endpoints` and the
dashboard report the hostname in place of that address, with the Service's
ports. Players then see the name instead of an IP.

The operator itself doesn't create the DNS record. The hint stays on the
Service in every case, and with external-dns watching Services, the record is
created from the hint and follows the load balancer if it hands out a new IP.
A record you keep yourself must be updated by hand when that happens, or
players reach the old address. A ClusterIP server keeps reporting its cluster
address.

With the optional [DNS add-on](dns.md) installed, the hint is not replaced. When the hostname is in a zone you connected to Gameplane, Gameplane
also publishes the address record and the SRV records of the server's template,
with the port players actually reach, and keeps them in step when the address
or port changes. It never changes a record it did not create, so it can sit
next to external-dns. See [ExternalDNS](dns.md#externaldns) for what happens
when both want the same name.

The load balancer's address stays in `status.endpoints[].serviceAddress`, and
address-conflict checks for `spec.networking.address` compare against it, so
a server advertising a hostname still holds its IP.

This applies to every LoadBalancer server with a hostname, including ones
created before the upgrade that introduced it. A hostname that doesn't
resolve to its server would now be shown to players, so before upgrading,
check each such hostname, or clear it where it isn't the name players use.

### Service annotations

`spec.networking.serviceAnnotations` (**Settings → Networking → Service
annotations**) is copied to the server's Kubernetes Service, for settings of a
cloud load balancer or of external-dns.

Only an admin can add, change or remove these annotations, because external-dns
can read both a DNS name and the address it points to from them. An admin here
is a user with the built-in Administrator role for the whole panel. No
settings permission covers these annotations, so they cannot be delegated.
Other users keep the annotations an admin set when they edit the
server: a save that changes some of them is refused, and a save that leaves
them all out keeps them. They cannot create a server with annotations, or clone
one that has them. A restore into a new server keeps the annotations of its
source. [DNS public mappings](dns.md#public-mappings) are different: an admin
can delegate them with their own permission.

### Default player hostname per game template

Set `operator.templateHostnames` in your Helm values to advertise a shared
hostname for servers using a particular GameTemplate. This example gives
Minecraft Java and Valheim separate hostnames.

```yaml
operator:
  templateHostnames:
    minecraft-java: mc.example.net
    valheim: val.example.net
```

The operator also accepts a repeated `--template-hostname=<template>=<hostname>`
flag. Use the name from `spec.templateRef.name`. Each NodePort server advertises
the name with its allocated NodePort. Each LoadBalancer server advertises it
with its Service ports once the load balancer has an address.

A server's **Settings → Networking → Hostname** overrides the template default.
Clearing the field restores inheritance. Changes to the mapping apply to existing
servers on reconciliation. Removing a mapping restores normal address discovery
for servers using that default.

Point each shared DNS name at the node, load balancer or forwarding edge that
serves those games. Template defaults only supply player-facing addresses.
External-dns annotations still come from individual Service settings, and a
published tunnel endpoint keeps its provider's host and port.

### Connecting to a NodePort server

The dashboard's **External Address** shows and copies the game host and
the NodePort Kubernetes assigned, for example `play.example.net:31042`.
Set **Settings → Networking → Hostname** (`spec.networking.hostname`) to a
name that players can resolve and reach on that port. With no server or template hostname,
Gameplane uses a Kubernetes `ExternalIP` on the node serving the game or
its wake proxy. IPv6 addresses appear in brackets, as in
`[2001:db8::42]:31042`.

If no external IP is available, **External Address** shows only the
port, for example `Port 31042`. Players connect to that port on any
address that reaches the node. Set the game hostname to publish the full
address. On a cluster behind a router, point that name at the router
and forward the advertised NodePort. If the router exposes a different
public port, players need that port from the router configuration.
The chart's `ingress.host` routes HTTPS to the panel and can point to
a different machine.

## Choosing a Load-Balancer Implementation

A cluster can run more than one load-balancer implementation, each handling
Services of its own class: a cloud's, MetalLB, Tailscale's operator, or a
custom one for game traffic. Set `spec.networking.loadBalancerClass` on a
LoadBalancer server to pick one; it becomes the Service's
`spec.loadBalancerClass`. Unset, the operator doesn't manage the class: a new
Service has none, so the cluster's default implementation handles it, and an
existing Service keeps any class something else gave it.

Kubernetes doesn't allow changing a Service's class, or adding one to a
LoadBalancer Service that has none, so when the field is set or changes, the
operator deletes the Service and creates it again with the new class. The server keeps running, but its Service gets a new cluster IP and,
usually, a new external address, so players reconnect. Removing the field
leaves the Service's class as it is until the Service is next replaced. The
class is a Kubernetes qualified name, such as `example.com/games`: the part
after the slash is at most 63 characters. The dashboard doesn't edit the
class, and keeps it when you save other networking settings; set it through
the API or `kubectl`.

An address pool or address (`addressPool`, `address`) is a request to the
configured address manager; a Service of another class is outside that
manager's control, so leave them unset with a class of another
implementation.

## Port Pools

Some installs reach every game server through one public address, a relay
or an edge that forwards a range of ports to the cluster's load balancer.
Games whose clients send the hostname they connect to (Minecraft Java) can
share a port behind a router that picks the server by name, but most games
send no hostname, so behind one address each server needs ports of its own.
A port pool hands them out.

A pool is a range of ports on one shared endpoint. Name it for the endpoint,
and list the templates whose servers draw from it, with the Helm value
`operator.portPools`:

```yaml
operator:
  portPools:
    - name: edge
      ports: "2456-2499"
      templates: [valheim, factorio]
```

Every server of those templates then gets a contiguous block of the pool, one
port per advertised port, in template order: the first Valheim server
2456-2457, a Factorio server next 2458, the next Valheim server 2459-2460.
The pool decides who shares: a port goes to one server whatever its
template, and ports are reserved per protocol, so TCP 2456 and UDP 2456 are
two ports. A template draws from at most one pool.

The operator records each server's ports in its `gameplane.local/pool-ports`
annotation and keeps them for the server's life, so players' saved addresses
keep working. The Service publishes those ports and forwards them to the
game's own, and `status.endpoints` and the dashboard show them. Relays (frp,
Tailscale, Playit) forward to those ports too. The `PortAllocation`
condition lists them.

A server's explicit `spec.networking.portOverrides[].servicePort` is
reserved too, so the pool never hands it to another server. An override that
names a port another server already holds is refused: the server reports
`PortAllocation` `ServicePortConflict` and keeps the ports it had.

When no block is free, a new server reports `PoolExhausted` and gets no
Service or address until a block frees up, for example when a server is deleted. A
server that already has ports keeps them, and keeps working, sleeping and
waking, while a change it needs waits (`ChangePending`). A template update
that needs other ports reserves them before the server is restarted for it;
when the pool can't, the server stays on its current version and reports
`RolloutPending`. Servers that wait check again every 30 seconds, and their
games keep running.

Forward the whole range at the relay or edge, to the cluster's load
balancer. When you shrink a pool, existing servers keep their ports, even
ones outside the new range, and report `AllocatedOutsideRange` with those
ports. Keep forwarding them until you move those servers. New servers, and
servers that need new ports, for example for a template update, are given
ports from the smaller range. Removing a template from its pool returns its servers
to the template's ports. The full rules, including template revisions and
recovery, are in [spec 036](../specs/done_036-port-pools/spec.md).

## HTTPS between the Ingress controller and the dashboard

The dashboard's Service, `gameplane-web`, serves HTTPS on port 443. With
`web.enabled=false` that is `gameplane-api`. There is no plain port to fall back
to. The certificate comes from the install's own authority, whose public
certificate is in the ConfigMap `gameplane-ca-bundle` under the key `ca.crt`. The
controller needs no certificate of its own.

### ingress-nginx

Nothing to do: the chart sets
`nginx.ingress.kubernetes.io/backend-protocol: "HTTPS"` on its Ingresses. The
connection is then encrypted, but ingress-nginx does not verify the certificate
unless you ask for it. To turn that on, give it the authority:

```sh
kubectl -n gameplane-system create secret generic gameplane-ingress-ca \
  --from-literal=ca.crt="$(kubectl -n gameplane-system get configmap \
    gameplane-ca-bundle -o jsonpath='{.data.ca\.crt}')"
```

```yaml
ingress:
  annotations:
    nginx.ingress.kubernetes.io/proxy-ssl-secret: gameplane-system/gameplane-ingress-ca
    nginx.ingress.kubernetes.io/proxy-ssl-verify: "on"
    nginx.ingress.kubernetes.io/proxy-ssl-server-name: "on"
    nginx.ingress.kubernetes.io/proxy-ssl-name: gameplane-web.gameplane-system.svc
```

The Secret is a copy. Make it again if you replace the install's authority.

### Traefik

This is for Traefik's own Kubernetes provider, the one k3s turns on. (With its
ingress-nginx provider, only the [upload limit](#uploads-longer-than-a-minute)
below needs a change.) Traefik verifies backends by default, so without these
settings it answers every request with `500 Internal Server Error`. Name a
`ServersTransport` (`rootCAs` needs Traefik 3.4 or newer):

```yaml
apiVersion: traefik.io/v1alpha1
kind: ServersTransport
metadata:
  name: gameplane
  namespace: gameplane-system
spec:
  serverName: gameplane-web.gameplane-system.svc
  rootCAs:
    - configMap: gameplane-ca-bundle
```

and point the Service to it in the chart values:

```yaml
ingress:
  className: traefik
  serviceAnnotations:
    traefik.ingress.kubernetes.io/service.serverstransport: gameplane-system-gameplane@kubernetescrd
```

If Traefik then answers `404 page not found` on every path, the annotation names
a `ServersTransport` that does not exist. With `web.enabled=false`, set
`serverName` to `gameplane-api.gameplane-system.svc`.

#### Uploads longer than a minute

Traefik gives a client 60 seconds to send a whole request, in every provider. A
file or backup upload that takes longer is cut off. Lift that limit on the HTTPS
entry point. On k3s, which installs Traefik itself:

```yaml
apiVersion: helm.cattle.io/v1
kind: HelmChartConfig
metadata:
  name: traefik
  namespace: kube-system
spec:
  valuesContent: |-
    ports:
      websecure:
        transport:
          respondingTimeouts:
            readTimeout: 0
```

If you have a `HelmChartConfig` for Traefik already, add the lines to it. With
Traefik's own Helm chart, put what is below `valuesContent` in its values. The
limit is for everything behind that entry point, not only for Gameplane.

### Gateway API

Route to port 443 of the Service and attach a `BackendTLSPolicy`. Replace the
Gateway's name and namespace and the host name:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: gameplane
  namespace: gameplane-system
spec:
  parentRefs:
    - { name: my-gateway, namespace: my-gateway-namespace }
  hostnames: [gameplane.example.com]
  rules:
    - backendRefs:
        - { name: gameplane-web, port: 443 }
---
apiVersion: gateway.networking.k8s.io/v1
kind: BackendTLSPolicy
metadata:
  name: gameplane-web
  namespace: gameplane-system
spec:
  targetRefs:
    - { group: "", kind: Service, name: gameplane-web }
  validation:
    hostname: gameplane-web.gameplane-system.svc
    caCertificateRefs:
      - { group: "", kind: ConfigMap, name: gameplane-ca-bundle }
```

With `web.enabled=false` there is no Service `gameplane-web`. Write
`gameplane-api` in its place, in `backendRefs`, `targetRefs` and `hostname`.

### Who may reach the dashboard's port

The dashboard does not ask the controller for a certificate, so any Pod that may
open a connection to it gets the sign-in page, as any browser does. A client
certificate for the controller would add nothing here. To let only your
controller in, add a NetworkPolicy, here for ingress-nginx in its own namespace:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: gameplane-web-from-ingress
  namespace: gameplane-system
spec:
  podSelector:
    matchLabels: { app.kubernetes.io/name: gameplane-web }
  policyTypes: [Ingress]
  ingress:
    - from:
        - namespaceSelector:
            matchLabels: { kubernetes.io/metadata.name: ingress-nginx }
          podSelector:
            matchLabels: { app.kubernetes.io/component: controller }
      ports:
        - { protocol: TCP, port: 8443 }
        - { protocol: TCP, port: 8081 }
```

### What was checked

CI does not cover the Traefik and Gateway API settings. They were checked by hand
in December 2026 on k3s 1.37.4 with the Traefik 3.8.1 it installs, once as an
Ingress controller and once as a Gateway (Gateway API 1.7): the page, the API, and
that a wrong certificate name is refused. Sign-in, the live log and a 90-second
upload were checked through the Ingress. Traefik takes over a new authority by
itself: requests through both went on without a failure while it was
[replaced](certificates.md). Other Gateway controllers were not tried.

## Related

- [`install.md`](install.md) — Helm chart values for `operator.addressManager` and cluster prerequisites.
- [`dns.md`](dns.md): Publishing a server's address and SRV records to DNS, and how it works next to ExternalDNS.
- [`operator/api/v1alpha1/gameserver_types.go`](../operator/api/v1alpha1/gameserver_types.go) — CRD field definitions for `spec.networking.addressPool` and `spec.networking.address`.
