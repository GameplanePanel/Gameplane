# Hardened multi-tenant hosting

The chart's defaults are chosen so that a homelab install works on the first
try. They are not the settings to host game servers for people who do not
trust each other. This guide starts from a finished
[production install](production.md). It lists what to change, in the order to
change it, and says plainly what Gameplane does not isolate.

Read the [threat model](security.md#threat-model) first. Every section below
links to the part of [`security.md`](security.md) that explains the mechanism.

## What "tenant" means here

A tenant is a customer or team whose servers must not be able to reach,
read or starve another tenant's servers. Gameplane's unit of isolation is the
**Kubernetes namespace**: network policy, resource quota and role bindings are
all applied per namespace. Two tenants in one namespace share its quota and
its network baseline.

## Limits to know before you start

These are properties of the current design. No setting removes them.

- **A game container is not a sandbox.** Game and agent containers in one Pod
  share a process namespace so the agent can measure the game. A compromised
  game process shares a trust boundary with its agent. Restricted pod security
  reduces what the process can do on the node, and it is not a boundary against
  hostile code. See [pod security](security.md#pod-security).
- **Gameplane does not set a RuntimeClass.** Sandboxed runtimes such as gVisor
  or Kata Containers cannot be selected per server through Gameplane. The
  available separation is dedicated game worker nodes (below).
- **Modules decide what runs.** A module chooses the image, command and config
  of a game Pod. Anyone who can add a module source or upload a module can run
  an image of their choice. Keep `modules:*` permissions with administrators.
- **The dashboard acts in the default games namespace.** The API accepts
  requests for `gamesNamespace` plus the namespaces listed in its
  `GAMEPLANE_EXTRA_NAMESPACES` environment variable. The chart sets that
  variable only for namespaces listed in `nativeRBAC.additionalAPIGameNamespaces`
  (default empty). By default servers in the extra namespaces of
  `operator.gameNamespaces` are reconciled, isolated and quota-bound by the
  operator but are managed with `kubectl` or GitOps, not through the dashboard.
  Plan the tenant layout with this in mind.
- **The audit hash chain is not keyed.** It detects accidental corruption and
  simple tampering. Someone with write access to the database can forge it.
  External sinks are the record to trust. See
  [audit log integrity](security.md#audit-log-integrity).
- **Capacity for large fleets is not qualified yet.** See [sizing](sizing.md).

## Defaults and hardened values

[`charts/gameplane/examples/hardened-hosting-values.yaml`](../charts/gameplane/examples/hardened-hosting-values.yaml)
sets most of the values below in one file. Copy it, replace every placeholder
address, and pass it with `-f`.

| Setting | Default | Hardened hosting |
| --- | --- | --- |
| `podSecurity.enforceRestricted` | `auto` | `true`, so games that would run as their image's default user (often root) are refused |
| `networkPolicies.enabled` | `true` | keep `true`, on a CNI that enforces NetworkPolicy |
| `networkPolicies.strict` | `false` | `true`, with real `kubeletCIDRs` and `apiServerCIDRs` (fails closed without them) |
| `networkPolicies.tenantIsolation` | `false` | `true` |
| `networkPolicies.gameEgress.enabled` | `true` (public 80 and 443) | `false`, then open only what each game needs |
| `networkPolicies.backupEgress` | ports 443 and 22 to any address | `toCIDRs` set to the repository addresses |
| `operator.gameNamespaces` | `[]` | one namespace per tenant |
| `operator.tenantQuotas` | none | one entry per tenant namespace |
| `operator.gameWorkloadPolicy` | none | dedicated, tainted game workers with request and limit bounds |
| `operator.allowedImageRegistries` | empty (no restriction) | the registries you approve |
| `image.digests` | `{}` (images pulled by tag) | the release's `image-digests.yaml`, see [released images](security.md#released-images-digests-sbom-and-provenance) |
| `defaultModuleSource.oci.verify.enabled` | `true` | keep `true` |
| `themes.officialSource.verify.enabled` | `true` | keep `true` |
| `api.trustedProxies` | loopback and all private ranges | the ranges your ingress proxies run in |
| `api.audit.stdout` / `api.audit.webhook.url` | off / empty | at least one external sink |
| Root overrides (`allowRootOverrides`, per cluster) | off | keep off |
| `api.telemetry.enabled` | `true` | your choice; `false` is a hard off |

## 1. One namespace per tenant

Create each tenant namespace yourself and label it for Restricted pod
security with the same version as `podSecurity.version`. Then list it:

```yaml
operator:
  gameNamespaces: [tenant-a, tenant-b]
```

The chart grants the operator namespace-local permissions there. Never reuse
the release namespace, `default` or a `kube-*` namespace: the chart refuses
them.

## 2. Network isolation

Turn on the tenant profile only after every namespace exists and you know the
addresses your CNI sees for the kubelet, the API server and the backup
repository.

```yaml
networkPolicies:
  tenantIsolation: true
  strict: true
  kubeletCIDRs: [192.0.2.10/32, 192.0.2.11/32]
  apiServerCIDRs: [192.0.2.2/32]
  probeIngress: { enabled: true }
  probePorts: []
  gameEgress: { enabled: false }
  backupEgress:
    enabled: true
    toCIDRs: [192.0.2.30/32]
    ports: [{ protocol: TCP, port: 443 }]
```

Replace the example addresses. With `gameEgress` off, a game that downloads
its files on first start hangs in `Starting` until you add a policy for its
download hosts. Tunnel relays need a policy per provider as well. The full
procedure, including the checks to run from another tenant's Pod, is in
[tenant network profile](security.md#tenant-network-profile).

NetworkPolicies only add allowances. Review every other policy in a tenant
namespace, because one broad policy there undoes the baseline.

## 3. Quotas and worker pools

Give each tenant namespace a quota, and put games on their own nodes so that a
game cannot take CPU or memory from the panel or from the cluster's own
services:

```yaml
operator:
  tenantQuotas:
    tenant-a:
      defaultContainerMemoryLimit: 512Mi
      hard:
        requests.cpu: "12"
        requests.memory: 24Gi
        limits.memory: 32Gi
        pods: "24"
        persistentvolumeclaims: "12"
        requests.storage: 200Gi
  gameWorkloadPolicy:
    poolLabel: gameplane.local/pool
    poolValue: games
    recoveryPools: []
    minCPURequest: 100m
    maxCPURequest: "4"
    minMemoryRequest: 128Mi
    maxMemoryLimit: 8Gi
```

The numbers are examples from
[`values-production.example.yaml`](../charts/gameplane/values-production.example.yaml),
not recommendations. Label and taint the game workers before you apply the
policy. See [tenant namespace quotas](production-placement.md#tenant-namespace-quotas)
and [management workers](production-placement.md#management-workers).

For tenants that must not share a kernel with each other, use a separate
worker pool per tenant, or a separate cluster registered with the panel (see
[multi-cluster](multicluster-ui.md)).

## 4. Images and modules

- Set `operator.allowedImageRegistries` to the registry hosts or `host/path`
  prefixes you approve. It limits the per-server image override and the images
  named by the GameTemplate a server runs (template, selected version and
  agent override), so a template written by an operator-role user cannot run
  an image from an unapproved registry. Add the registries your modules use
  (for example `ghcr.io/gameplanepanel` and `docker.io/itzg`) or those
  servers are refused.
- Keep signature checks on for the official catalogs. They are on by default
  (`defaultModuleSource.oci.verify.enabled` and
  `themes.officialSource.verify.enabled`); do not set them to `false`.
  Verification is keyed and offline, with the project's public key shipped in
  the chart. Add `spec.verify` to every other OCI ModuleSource you do not fully
  control, and pin `Module.spec.digest` for third-party games. See
  [module supply chain](security.md#module-supply-chain).
- Leave the upload source (`uploadModuleSource`) to administrators, or disable
  it if tenants should never bring their own module.
- Keep root overrides off. See
  [server security overrides](security.md#server-security-overrides).

## 5. Access

- Bind tenant users to roles **in their namespace**, never cluster-wide. Use a
  custom role with only the permissions they need. See
  [authorization](security.md#authorization).
- To give someone only some servers, invite them with **Assigned servers only**
  as the account role and give access per server. See
  [account and server invitations](standalone-panel.md#account-and-server-invitations).
- Prefer OIDC with group rules, and review the rule that maps a group to
  `admin`. See [OIDC provider setup](oidc.md).
- Narrow `api.trustedProxies` to the networks your ingress controller runs in
  (for example the Pod CIDR). With the default private ranges, a client on a
  private network can set `X-Forwarded-For` and choose the address that rate
  limits and audit records see. See
  [client IP extraction](security.md#client-ip-extraction-from-forwarded-headers).
- Keep TLS on the ingress. Session cookies are always marked `Secure`.

## 6. Audit and monitoring

Send audit events out of the cluster as they happen: `api.audit.stdout: true`
for a log pipeline, `api.audit.webhook.url` for an HTTP receiver, or the
syslog bridge [add-on](addons.md). Alert on a failing `GET /admin/audit/verify`. Enable
the monitoring resources in [`monitoring.md`](monitoring.md) so that quota
denials, Pending Pods and failed backups are seen.

## 7. Optional components

Each optional component adds a surface. Enable one only when a tenant needs
it, and read its section first: [SFTP](security.md#sftp-endpoint-spec-040-optional),
[network capture](security.md#network-capture-security-exception),
[mcp-server](security.md#mcp-server-optional), [tunnels](tunnels.md).
Node diagnostics capture needs its own namespace and should stay off on a
shared cluster.

## Check the result

Run these on the deployed cluster, not on a rendered chart:

1. From a Pod in tenant A, try the Pod IP and Service of a tenant B server on
   its game port, its RCON port and the agent port. All must fail.
2. From a game Pod, try a private HTTPS address and the cloud metadata
   address. Both must fail.
3. Join a game as a player, read its console and files in the dashboard, and
   run a backup. All must work.
4. Create a server that exceeds the quota and one with an image from a
   registry that is not on the list. Both must be refused with a clear reason.
5. Sign in as a tenant user and try to read another tenant's server. It must
   be denied.

The `network-isolation`, `restricted-workloads` and `management-placement` CI
buckets run checks of this kind on a Kind cluster. They show that the
mechanisms work. They do not certify your CNI, storage or node setup.
