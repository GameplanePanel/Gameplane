# Per-cluster gateway installation

Run one central Gameplane API/dashboard and an operator plus optional gateway in
each remote cluster. The gateway proxies approved agent operations over mTLS. The
central API still connects directly to each registered Kubernetes API for CRD
management, Pod logs and PTY attach; a gateway does not replace those credentials.
See [central registration and request routing](multicluster-agent-gateway.md) for
the matching central API configuration.

The central panel can run in Kubernetes or on a separate Docker host. Use the
[standalone setup guide](standalone-panel.md) when the panel has no local game
cluster. The remote operator/gateway installation below is the same in both cases.

## Prepare the remote cluster

Use matching API, operator and agent versions. The gateway uses the API image's
`gateway` subcommand, a dedicated ServiceAccount, and read-only `get` access to
GameServers, NetworkCaptures, Backups, BackupExports, Restores and Services in its configured namespaces. It has no database and no
user login. Users authenticate to the central API, which retains authorization.

Create these Secrets in the chart release namespace before enabling the gateway:

| Secret value | Required keys | Purpose |
|---|---|---|
| `gateway.serverTLSSecret` | `tls.crt`, `tls.key` | Gateway server identity, with DNS SAN matching the configured endpoint |
| `gateway.centralClientCASecret` | `ca.crt` | CA trusted to issue central API client certificates |
| `gateway.agentClientSecret` | `tls.crt`, `tls.key` | Existing local agent client credentials; defaults to `gameplane-agent-client` |
| `gateway.agentCASecret` | `ca.crt` | Existing local agent trust; defaults to `gameplane-agent-ca` |

The gateway additionally requires an exact `gateway.peerURI` URI SAN in the central
client certificate. Use a separate management trust root from the local agent CA.
The chart mounts only `ca.crt` from the agent CA Secret, never its signing key.
The existing chart continues provisioning the local agent CA/client Secrets when
the central API is disabled. The gateway reloads mounted server/trust material on
new TLS handshakes, rechecks central-peer trust on requests, and reloads agent
credentials for new upstream requests. Allow time for Kubernetes Secret volume
projection to update and coordinate client/server trust overlap before retiring
old certificates. Streams and transfers have no fixed total-duration cap by
default (`gateway.maxRequestDuration: 0s`); they still end at the central client
certificate's expiry or when the caller disconnects or the gateway shuts down.
A positive `maxRequestDuration` adds an optional total lifetime (for example
`1h`), capped by certificate expiry. Ordinary operations and Kubernetes identity
lookups remain bounded to 30 seconds; connection, TLS handshake and response
header timeouts also remain in place.

The central API rechecks the session, permissions and workload on open
streams. A revocation, new Block or failed check ends the affected stream
within five seconds. Changing gateway TLS trust is a separate operation.
It prevents new requests once the new trust bundle is mounted. Restart
the gateway to end existing connections sooner, or set a maximum lifetime.
Reconnection checks authorization and trust again.

When upgrading with reused Helm values, change an
existing `gateway.maxRequestDuration: 5m` to `0s` to remove the old cutoff.

## Helm configuration for a fresh remote installation

Adapt the [example values](../charts/gameplane/examples/gateway-values.yaml):

```yaml
api:
  enabled: false
  standalone: false
operator:
  enabled: true
gateway:
  enabled: true
  clusterID: remote-1
  peerURI: spiffe://gameplane.example/central-api
  namespaces: [gameplane-games]
  serverTLSSecret: gameplane-gateway-server
  centralClientCASecret: gameplane-central-client-ca
  networkPolicy:
    peerCIDRs: [10.20.30.40/32]
    apiServerCIDRs: [10.96.0.1/32, 10.0.0.10/32]
```

`clusterID` must equal the registered cluster name in the central installation.
An empty namespace list selects only `gamesNamespace`. Other namespaces must
already exist. The chart creates a Role and RoleBinding in each configured
namespace. Enabling `networkPolicies.enabled` adds matching ingress policies for
games, file-only pods and archive workers. If you manage ingress yourself,
allow [only the corresponding gateway traffic](#private-networking). The
gateway's own egress policy applies in both configurations.

Enable `capture.enabled` in the remote chart to advertise capture settings to the central
API. Upgrade the operator and capture-sidecar together so new capture files carry
their server and capture UID bindings.

With both `capture.enabled` and `networkPolicies.enabled`, the chart separately
allows TCP 9091 from this release's operator and enabled API pods in the system
namespace. The operator uses this port to start, stop and poll captures; the local
API uses it for files. Narrowing kubelet probe ports does not remove this allowance.
Externally managed policies must permit the same control traffic.

Build the checkout images and set `registry` and `tag` as described in the
[source checkout instructions](install.md#install-from-a-source-checkout).

```sh
helm upgrade --install gameplane ./charts/gameplane \
  --namespace gameplane-system --create-namespace \
  --set-string "image.registry=$registry" --set-string "image.tag=$tag" \
  --values gateway-values.yaml
```

`api.enabled: false` omits the API Deployment, Service, ServiceAccount/RBAC and
SQLite PVC, plus the dashboard, dashboard ingress, cluster-operations grants,
API ServiceMonitor and API-only audit/telemetry receivers. The operator, CRDs,
agent mTLS and operator/agent monitoring remain available. Default installations
retain `api.enabled: true` and `gateway.enabled: false`.

Use this profile for a fresh remote installation. For an existing API/database,
preserve its PVC and data before disabling the API. Current chart-created SQLite
PVCs carry `helm.sh/resource-policy: keep`; Helm retains those during removal.
A live Helm render also refuses to disable an older unannotated PVC. That lookup
cannot inspect the cluster during offline `helm template`/GitOps rendering, and
non-Helm pruning controllers may not honor Helm's retention annotation. Configure
the actual deployment controller's retention mechanism before changing an
existing installation. The profile does not migrate the database or its users.

## Remote workload identity

Grant the identity in the **registered kubeconfig** a named `get` on each
managed Namespace. The central API reads its UID before resolving access,
including for primary panel administrators. A healthy `/version` probe alone
does not establish workload access. Use a ClusterRole and ClusterRoleBinding
on the remote cluster because Namespaces are cluster-scoped. Bind the following
rule alongside existing workload permissions, replacing the example name with
the exact managed names.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: gameplane-central-namespace-identity
rules:
  - apiGroups: [""]
    resources: [namespaces]
    resourceNames: [gameplane-games]
    verbs: [get]
```

In each managed game namespace include the following rule in the registered
identity's Role. It lets the panel verify an owned Service's numeric
LoadBalancer ingress before displaying it on a public share. Missing access
hides an unverified endpoint.

```yaml
- apiGroups: [""]
  resources: [services]
  verbs: [get]
```

Check the credential directly from a trusted administration host.

```sh
kubectl --kubeconfig remote-kubeconfig.yaml auth can-i get namespaces/gameplane-games
kubectl --kubeconfig remote-kubeconfig.yaml auth can-i get services -n gameplane-games
```

Neither check requires listing namespaces. The combined local API also reads
the `kube-system` UID to identify its home cluster. The remote registration
already has an independent UID. These grants belong to the registered
identity. Keep the gateway ServiceAccount namespace-scoped.


## Remote inventory permissions

The central API reads node inventory and storage totals directly from the selected
cluster's Kubernetes API. Bind these additional read permissions to the identity
in that cluster's **registered kubeconfig**, alongside its existing game-resource
permissions. Remote capture management additionally requires `get`, `list`,
`create`, `patch` and `delete` on `networkcaptures.gameplane.local`, plus `update`
on its `status` subresource, in each managed game namespace. Add these separate
rules to the registered identity's namespace-scoped Role:

```yaml
- apiGroups: [gameplane.local]
  resources: [networkcaptures]
  verbs: [get, list, create, patch, delete]
- apiGroups: [gameplane.local]
  resources: [networkcaptures/status]
  verbs: [update]
```

The API initializes Pending through the status subresource after creating the CR.
Without its status permission, start can return 403 after the capture was created;
inspect the capture list before submitting another start request.
The gateway ServiceAccount keeps its namespace-scoped GameServer,
NetworkCapture and Service reads; it does not need the inventory grants or write
access to capture resources.

| API group | Resource or path | Verbs | Purpose |
|---|---|---|---|
| core | `nodes` | `list` | Node identities, readiness and capacity |
| core | `persistentvolumes` | `list` | Capacity of bound volumes for provisioned-storage totals |
| `metrics.k8s.io` | `nodes` | `list` | Optional current node CPU/memory usage |
| non-resource | `/version`, `/version/` | `get` | Target Kubernetes version; already needed for registration health |

For example, create this supplemental ClusterRole in the **remote cluster** and
bind it only to the ServiceAccount used by the registered kubeconfig:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: gameplane-central-inventory
rules:
  - apiGroups: [""]
    resources: [nodes, persistentvolumes]
    verbs: [list]
  # Optional: omit this rule when node usage metrics are not required.
  - apiGroups: [metrics.k8s.io]
    resources: [nodes]
    verbs: [list]
  - nonResourceURLs: [/version, /version/]
    verbs: [get]
```

The **Storage class** dropdown of the New Server wizard needs one more, optional
rule: `list` on `storageclasses` in `storage.k8s.io`. Without it the wizard shows
a text box instead of the dropdown.

Inventory does not require `watch`, namespace or StorageClass enumeration,
Secret access, node proxy access, or cluster-admin. `/namespaces` uses the central
API's configured game-namespace allowlist and the user's cluster/namespace grants;
it does not discover every namespace in the target cluster. Provisioned storage
is the sum of bound PV capacity, not measured disk usage.

Without metrics-server or its optional permission, node capacity remains visible
and current CPU/memory usage is unknown. A denied node/PV read is an inventory
error; it must not be interpreted as an empty healthy cluster or retried against
the central cluster. Remote inventory reports the selected cluster ID and its
Kubernetes version. The Gameplane version identifies the central API build.
Node-join token creation and kubeconfig issuance remain local-only operations and
are unavailable while viewing a remote cluster.

Dashboard permissions are separate from Kubernetes credentials. In the
cluster’s **Roles & Permissions** tab, preview a workload role with `cluster:read` and
assign it for the whole registration. Leave inherited server roles empty if
the person only needs infrastructure access. The grant applies on the next
request and leaves the account's primary panel role unchanged. See
[workload roles](multicluster-ui.md#user-access) for namespace assignments
and role changes.

### Remote DNS zones

Before a user who is not an admin gives a server on this cluster a new hostname,
the panel checks which [DNS zone](dns.md#who-may-publish-a-name) the name belongs
to. If the registered identity may not list DNSZones, the save is refused with
"the cluster's DNS zones cannot be checked right now", also when the cluster does
not use Gameplane's DNS. Add this rule to the ClusterRole of that identity:

```yaml
- apiGroups: [gameplane.local]
  resources: [dnszones]
  verbs: [list]
```

`panelSubjects` of the `gameplane-dns` add-on already grants it when the add-on is
installed on this cluster.

### Remote security settings

To let the central panel change the [root override setting](security.md#server-security-overrides)
of this cluster, set `operator.securitySettingsSubjects` in the remote install
to the registered identity. The chart grants it `get`, `update` and `patch` on
the `gameplane-security-settings` ConfigMap only. Register the cluster with
`controlPlaneNamespace` set to the remote install's
`operator.controlPlaneNamespace` if you set one, otherwise to its release
namespace, for example `gameplane-system`. It defaults to `gameplane`.

### Address pool names

The address pool field lists the pools of the server's cluster. On a remote
cluster this grant is optional: without it the field stays a text box. Create
these in the **remote cluster** and bind both to the registered identity. The
Role goes in the namespace that holds the `gameplane-security-settings`
ConfigMap, see [Remote security settings](#remote-security-settings).

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: gameplane-central-address-manager
  namespace: gameplane-system
rules:
  - apiGroups: [""]
    resources: [configmaps]
    resourceNames: [gameplane-address-manager]
    verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: gameplane-central-address-pools
rules:
  # Keep the rule of the address manager this cluster uses.
  - apiGroups: [metallb.io]
    resources: [ipaddresspools]
    verbs: [get, list]
  - apiGroups: [cilium.io]
    resources: [ciliumloadbalancerippools]
    verbs: [get, list]
```

### Optional OpenEBS thin-pool capacity

Without an explicit pool reference, inventory reports node ephemeral-storage
capacity and provisioned Bound PV capacity. To report a separate local game-data
pool, an administrator may annotate each participating Node:

```yaml
metadata:
  annotations:
    gameplane.local/storage-pool: >-
      {"provider":"openebs-lvm","namespace":"openebs","volumeGroup":"game-vg","thinPool":"game-vg_thinpool","storageClasses":["games"]}
```

Only one selected pool per Node is supported. `thinPool` must be exactly
`<volumeGroup>_thinpool`, the conventional OpenEBS name (`game-vg_thinpool`
here). Other names are rejected before lookup, even if the named pool exists.
The selected storage classes must be dedicated to OpenEBS LVM with
`thinProvision: "yes"` and the selected VG/pool on participating nodes. This
requirement includes existing volumes: changing the StorageClass does not
migrate volumes already provisioned in another pool or without thin provisioning.
PV metadata does not expose the actual thin pool or thin-provisioning mode;
administrators must verify this prerequisite before opting in. Inventory does
not read LVMVolumes to establish it.

Create a namespace-scoped Role in the annotation's `namespace` (`openebs` in
this example), granting only named read access to the same-name LVMNode. Bind
it through a RoleBinding in that namespace to the identity used for inventory:

- Local cluster: the local API's existing ServiceAccount, including its actual
  ServiceAccount namespace in the binding subject.
- Remote cluster: the selected remote kubeconfig's existing client identity,
  with the Role and RoleBinding created in that remote cluster.

The client's identity does not determine the Role namespace. These optional
provider permissions supplement the existing node/PV inventory permissions;
they are not granted to dashboard users. Replace `worker-1` with the Node's
exact name (add each selected Node name when opting in multiple nodes):

```yaml
- apiGroups: [local.openebs.io]
  resources: [lvmnodes]
  resourceNames: [worker-1]
  verbs: [get]
```

No list/watch, Secret access, pool management or Node mutation grant is needed.
The selected pools' reported sizes supply capacity; matching Bound PV sizes
remain logical provisioned allocation, not physical usage. With any pool
configured, only annotated nodes' selected pools and matching PVs contribute;
unannotated nodes' system disks, pools and PVs are excluded, and each PV is
counted once. Configured source errors are unavailable/partial, never a fallback
to the node system disk or zero.
LVMNode has no freshness timestamp, so unchanged object age does not establish
staleness. This opt-in changes only read-only inventory and does not manage game
resources or their storage.

## Private networking

The gateway Service is **ClusterIP on TCP 8443**. Provide private routing or a
private TLS-passthrough relay to reach it; this chart creates no public ingress,
NodePort or LoadBalancer. TLS must reach the gateway unchanged, because the
gateway verifies the central client's certificate itself.

The gateway has a dedicated NetworkPolicy even when game network policies
are disabled. Set the peer and API endpoint allowlists. The policy allows
the following traffic.

- Incoming TCP 8443 from configured `peerCIDRs` or `peerSelectors`.
- DNS on TCP/UDP 53 to configured DNS pods (or exact `dnsCIDRs` for NodeLocal DNS).
- TCP 443/6443 to `apiServerCIDRs` in the local cluster.
- TCP 8090 to game agents and file-only pods in the configured namespaces.
- TCP 9091 to game pods for capture sidecars in the same namespaces.
- TCP 9443 to `gameplane.local/archive-worker` pods in `export` or `receive`
  mode in those namespaces. Copy workers need no inbound gateway connection.

After upgrading, read a file on a stopped server and check an archive
download and upload. A running game agent alone exercises only the first
destination on port 8090.

```mermaid
flowchart LR
    central["Central API<br/>peerCIDRs or peerSelectors"] -- "TCP 8443 mTLS" --> gw["Gateway Service"]
    gw -- "TCP 443 and 6443" --> kapi["Local Kubernetes API<br/>apiServerCIDRs"]
    gw -- "TCP and UDP 53" --> dns["DNS pods"]
    gw -- "TCP 8090" --> agents["Game agents and file-only pods"]
    gw -- "TCP 9091" --> sidecars["Capture sidecars on game pods"]
    gw -- "TCP 9443" --> workers["Archive export and receive workers"]
```

Use the source IPs the target cluster actually observes, accounting for private
relay/SNAT behavior. `peerSelectors` identify pods **inside this cluster**, such
as a relay; they cannot select pods by labels across clusters. Supply both a
namespace selector and pod selector to narrow a relay allowance. Include the
Kubernetes Service and post-DNAT API endpoint addresses as required by the CNI.
NetworkPolicy enforcement requires a supporting CNI; other overlapping policies
can broaden access because Kubernetes policies are additive.

The chart uses TCP liveness/readiness probes so no unauthenticated HTTP endpoint
is exposed. These indicate an open listener, not an end-to-end authenticated
agent health check. Confirm the central API can authenticate and reach a test
server before relying on interactive management.

## Upgrade behavior

The operator now injects `GAMEPLANE_SERVER_UID` into agents. Updating the operator
can change existing StatefulSet templates and roll game Pods during reconciliation;
schedule this rollout for a suitable maintenance window. Remote requests use only
`/v1/targets/{uid}/...`. Old agents or an operator that has not populated this UID
fail closed with 404; there is no fallback to legacy agent paths.

Upgrade the operator and capture sidecars before reopening capture access.
Both local and remote file operations check the GameServer and NetworkCapture
UIDs that the sidecar stores with the file. The API cannot download or remove
older files that lack this binding. Review retained data before replacing
the pod, since replacement discards its `emptyDir`. See [capture cleanup
recovery](#capture-cleanup-recovery).

## Capture cleanup recovery

For an unreconciled (empty-phase), Pending or Running capture, request
`:capture-stop`, wait for the operator to report a terminal phase, then retry
deletion. The stop flow also handles
Pending captures whose sidecar started before a status write failed. Repair
operator permissions on `networkcaptures/status` if completion cannot persist.

For remote cleanup, a sidecar returns 204 after deleting a matching file or 410
after confirming that neither its identity nor PCAP exists and no writer is
active. A retry after a lost response uses the retained identity tombstone.
The API retains the record on ambiguous 404/409/5xx responses, transport errors
and unavailable sidecars. Repair gateway connectivity, credentials or sidecar
availability and retry; none of these failures proves the file is gone.

For local game pods, an unconfirmed file deletion can still remove the
NetworkCapture record. If the API reports `fileCleanupUnconfirmed`, check
the audit event and inspect storage on the original pod before retiring it.

If the site cannot be restored, an administrator must inspect the capture's
`gameplane.local/capture-pod-uid` annotation, the actual Pod UID, and capture
storage. A container restart preserves emptyDir data; replacement of the Pod
removes the old emptyDir. Confirm that capture activity has stopped before
manual cleanup. Use the site's authorized storage maintenance procedure for
unbound PCAPs. Neither API route can adopt them under a new UID.

Only after confirming no capture remains active and accepting or removing any
retained file, an administrator may delete the record on the selected cluster:

```sh
kubectl --context <remote-context> -n <namespace> delete networkcapture <capture-id>
```

Record-only deletion does not free retained file storage. The API automatically
skips file cleanup only for an operator-confirmed never-started capture with no
recorded pod UID, as described in [failure and rotation behavior](multicluster-agent-gateway.md#failure-and-rotation-behavior).
