# Remote agent access

The optional agent gateway extends registered clusters with console, game-file
logs, file management, player operations, live status, agent-based mods and capture
files. Registry browsing, modpacks and ID-list mods use the selected Kubernetes
client and template; provider credentials remain in the central installation. The
central API still connects directly to each Kubernetes API for resource changes,
pod logs, PTY attach, and stdin module actions. The gateway does not provide a
Kubernetes tunnel, replicate storage, or run a second user database.

The central API reaches each registered cluster on two separate paths: its
Kubernetes API for resource management, and the gateway for agent operations.

```mermaid
flowchart LR
    subgraph central["Central panel (combined or standalone)"]
        api["Central API<br/>user authorization"]
    end
    subgraph remote["Registered game cluster"]
        k8s["Kubernetes API"]
        gw["Gateway<br/>gateway subcommand, TCP 8443"]
        agent["Agent Service<br/>TCP 8090 agent, TCP 9091 capture"]
        files["Stopped server files<br/>TCP 8090"]
        workers["Archive export and receive<br/>TCP 9443"]
    end
    api -- "Kubernetes API: resources, logs, PTY, stdin" --> k8s
    api -- "mTLS agent, capture and archive operations" --> gw
    gw -- "mTLS, /v1/targets/{uid}" --> agent
    gw -- "mTLS" --> files
    gw -- "mTLS" --> workers
```

## Register the gateway with the central API

In either installation mode, register the workload cluster through
**Clusters → Register cluster** or `POST /clusters`. Set its gateway URL and mTLS
credentials with `PUT /clusters/{name}/gateway`; the
[standalone guide](standalone-panel.md#configure-remote-agent-access) shows the
request. Standalone panels encrypt those credentials in SQL and have no central
Kubernetes Secret or `Cluster` resource to apply.

The Kubernetes manifests below are an alternative for combined installations.

Install the updated operator, UID-aware agents and [optional gateway](gateway-install.md) in each game
cluster. The gateway must have an HTTPS certificate valid for its configured URL
and trust the central API's dedicated client certificate identity. Use separate
trust material from the local agent CA. Restrict network access to the central API
through private networking or an explicit firewall rule.

Before switching the central API, test a file transfer on a stopped server in
each paired cluster. Upgrade the gateway and the agent image used by file-only
pods together. The gateway forwards `GET /scoped/files/ready` on the selected
server's UID-bound route with an empty file policy. Only a matching UID response
allows the API to proceed to the caller's file permission checks. There is no
fallback to an unscoped file operation.

Test a backup export and a staged upload on a disposable remote target
before allowing production restores. Apply the [gateway network policy](gateway-install.md#private-networking)
on each remote cluster. File-only pods use TCP 8090. Archive export and
receive workers use TCP 9443. Keep capture access on the game pod.

Create a Secret in the API credentials namespace (normally `gameplane-system-credentials`):

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: remote-1-gateway-client
  namespace: gameplane-system-credentials
  labels:
    gameplane.local/agent-gateway-credentials: "true"
type: Opaque
stringData:
  ca.crt: <PEM CA bundle validating the gateway server>
  tls.crt: <PEM central API client certificate with the gateway's expected URI SAN>
  tls.key: <PEM central API client private key>
```

These placeholders describe the Secret keys; provide real credentials through
your normal Secret-management workflow. Do not commit private keys to Git.

Add the optional gateway reference to the existing `Cluster` resource:

```yaml
apiVersion: gameplane.local/v1alpha1
kind: Cluster
metadata:
  name: remote-1
spec:
  kubeconfigSecret:
    name: remote-1-kubeconfig
  agentGateway:
    url: https://remote-1-gateway.internal:8443
    tlsSecretRef:
      name: remote-1-gateway-client
```

The registration name must match the gateway's configured cluster ID. The URL is
an HTTPS origin with no userinfo, path, query or fragment. Credentials are read
only from the API credentials namespace and must carry the label above. Register the
cluster through the dashboard, central registration API, or its `Cluster`
resource in combined mode. Configure gateway credentials through the API above
or these manifests. The dashboard's registration form accepts the kubeconfig;
gateway credentials use the API or the combined installation's Kubernetes tools.

## Routing and identity

Each request keeps the selected Kubernetes client and gateway transport separate
from other requests. The central API authorizes the user, reads that cluster's
GameServer UID, and sends an allowlisted operation to:

```text
/v1/clusters/{cluster}/namespaces/{namespace}/servers/{name}/uids/{uid}/{operation}
```

The gateway authenticates the central API, verifies its own cluster ID and the
live GameServer/agent Service ownership, and connects to the local agent's UID
route. The agent rejects a different UID. Older agents do not implement that
versioned route and fail closed; they must be upgraded before gateway access is
available. User cookies, bearer tokens and CSRF headers are never forwarded. The sequence
below shows each check in order.

```mermaid
sequenceDiagram
    participant B as Browser
    participant A as Central API
    participant K as Remote Kubernetes API
    participant G as Gateway
    participant P as Agent in game pod
    B->>A: Operation with session cookie and CSRF header
    A->>A: Authorize user for cluster, namespace and server
    A->>K: Read GameServer and its UID
    A->>G: mTLS request to /v1/clusters/.../uids/UID/operation
    G->>G: Check central client URI SAN, cluster ID, namespace allowlist
    G->>K: Confirm live UID and agent Service owner
    G->>P: HTTPS /v1/targets/UID/operation
    P->>P: Return 404 if UID differs
    P-->>G: Response or stream
    G-->>A: Response, with redirects refused and cookies removed
    Note over G,P: Transport failure returns 502, and the write outcome may be unknown
    A-->>B: Response
```

The central API is the user-authorization authority. A trusted gateway client
certificate therefore grants delegated access to the gateway's allowlisted agent
operations; it is not a user credential. The gateway does not independently
reconstruct central role bindings. Keep that client private key restricted to the
central API workload.

Internal mod-update reads use the same selected cluster for agent data and game
template lookup. RCON module actions use the gateway. Stdin module actions use the
selected Kubernetes client and verify workload ownership before attach; Kubernetes
attach does not support atomic UID preconditions, so this is a preflight check.

Registry browsing resolves the selected GameServer and GameTemplate before it
uses the central provider configuration. Modpack and mod-ID updates go to that
cluster, with resource-version and UID protection, and the remote operator
applies the game configuration. They retry a bounded number of Kubernetes
version conflicts only while the server's UID, original spec and ownership
grants are unchanged. A concurrent configuration or ownership edit stays a
conflict, and transport failures are not retried.

## Failure and rotation behavior

The central API reads the registration and credential from its management store
for every new gateway operation. Missing, deleted, unlabeled or malformed credentials fail closed;
there is no fallback to a local namesake. Removing the optional gateway reference
removes new interactive access without removing Kubernetes management. Redirects
are not followed and writes are not automatically retried after an ambiguous
failure. Healthy streams and transfers have no fixed total-duration cap by
default. Peer certificate expiration, caller cancellation and gateway shutdown
still end them; operators can set `gateway.maxRequestDuration` to a positive
duration to impose an additional limit. Ordinary operations and Kubernetes
identity lookups retain 30-second timeouts. A change to gateway TLS trust can
leave an existing stream open. The central API rechecks the caller's session
and access on active streams. Revocation, a new Block or a failed recheck ends
the affected stream within five seconds. Reconnecting verifies both access
and the current gateway credentials.

Gateway health and Kubernetes reachability are separate. The existing Cluster
health field describes Kubernetes connectivity; it does not claim that the
gateway is healthy. The authenticated gateway capability endpoint is
`/v1/capabilities`. A gateway outage does not stop games or their local operator.

Capture files use a separate allowlisted gateway route:

```text
/v1/clusters/{cluster}/namespaces/{namespace}/servers/{name}/uids/{serverUID}/captures/{captureName}/uids/{captureUID}/file
```

Only GET and DELETE are supported. No client-supplied host, port or filesystem
path is accepted. Downloads keep Range handling, streaming and synchronous
audit. The gateway checks the live server, capture
ownership, completion state and retention before reaching the fixed local capture
sidecar port (9091). The sidecar verifies the server and capture UIDs against
persisted file identity, including after a restart. Local and remote requests
both require a file bound to the original UIDs. For older files or a local
`fileCleanupUnconfirmed` warning, follow [capture cleanup recovery](gateway-install.md#capture-cleanup-recovery).

Remote deletion removes the file before it deletes the NetworkCapture resource,
with a UID precondition. It needs a 204 cleanup acknowledgement, or a 410 that
confirms both the identity and the PCAP are absent. Any other result keeps the
resource for a retry. The sidecar keeps an identity tombstone, so repeating a
cleanup for the same UID after a lost response is safe. Local deletion also
verifies both UIDs, but can succeed with a `fileCleanupUnconfirmed` warning.

The API skips the remote cleanup only for a capture that the operator marked
Completed with a current `SidecarStopped=True` condition, reason
`never_started`, and that never had a `gameplane.local/capture-pod-uid`
annotation. A capture with an empty, Pending or Running phase must be stopped
with `:capture-stop` first. A Failed phase, a missing completion time, a 404 or
a gateway error does not prove that no file exists.

```mermaid
flowchart TD
    start["DELETE capture on a remote cluster"] --> phase{"Phase Completed, Failed or Expired?"}
    phase -- "No: empty, Pending or Running" --> stop["409: stop the capture first"]
    phase -- "Yes" --> never{"Completed, never_started, no pod UID annotation?"}
    never -- "Yes" --> delete["Delete CR with UID precondition"]
    never -- "No" --> cleanup["Gateway DELETE of capture file"]
    cleanup -- "204 or 410" --> delete
    cleanup -- "Other status, transport error or unavailable sidecar" --> retain["503: CR retained for retry"]
    delete --> done["Success"]
```

`GET /servers/{name}/capabilities` reports the selected server identity and its
cluster's capture support, enabled state, retention limits and start defaults.
The central installation's capture flag does not enable or disable a remote
cluster. Missing or incompatible gateway capabilities disable capture controls;
permissions still come from normal server and capture authorization. Historical
downloads remain available when a cluster disables new captures, provided its
gateway and bound files remain accessible.

## What stays central

Users, provider credentials, the module catalog, installation administration and
node enrollment are managed centrally. Clusters keep independent game workloads
and storage. Cross-cluster scheduling and migration are not supported.

## Tests

`TestMultiCluster_GatewayParity` runs a real gateway between two Kubernetes
clusters. See the [e2e specification](../test/e2e/specs.md) and
[contributing](contributing.md#testing).
