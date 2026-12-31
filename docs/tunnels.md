# Tunnels

For Prometheus discovery, relay health alerts and the complete scrape-policy
configuration, see [Monitoring games and relays](monitoring.md).

A GameServer can optionally route players through an external relay — the server
dials outbound to the relay and players connect to the relay's address. This exists
for installs with no public IP and no ability to port-forward (homelab k3s behind
CGNAT, ISP-controlled routers, etc.). It layers over the backing Service; it is
not a fifth `expose` mode.

## When to use a tunnel

Use a tunnel [optional] if:

- You have no public IP (e.g., CGNAT, shared ISP).
- Port-forwarding is unavailable (router is locked down or managed by your ISP).
- `expose: LoadBalancer` is not an option (you don't have an external load balancer
  service, e.g., you're not on AWS/GCP/Azure).

Do **not** use a tunnel if:

- You already have a public IP and working port-forwarding.
- You have a working LoadBalancer and it reaches your cluster.
- You're only deploying to private networks (no public play access needed).

If you have any of the above, those approaches are simpler and cheaper — tunnels
add an extra pod and outbound dependency.

## Choosing a provider

Each provider runs a relay client in a separate tunnel pod. That pod dials out to the relay, and forwards player traffic to the game's backing Service:

```mermaid
flowchart LR
    P["Players"] -->|"public address or tailnet name"| R["Relay: frps, Tailscale tailnet or playit.gg"]
    T["Tunnel pod: gameplane-tunnel"] -->|"outbound session"| R
    T -->|"dials server.namespace.svc"| S["Backing Service"]
    S -->|"running"| G["Game pod"]
    S -->|"asleep: routed to sentinel"| W["Wake sentinel"]
    W -->|"wakes, then dials game-direct Service"| G
```

| Feature | frp | Tailscale | playit.gg |
|---|---|---|---|
| **Public/Private** | Public | Private (tailnet only) | Public |
| **UDP support** | Yes* | Yes | Yes |
| **Address assignment** | Static (you set it) | MagicDNS (static name) | Dynamic (assigned at runtime) |
| **VPS required** | Yes (you run frps) | No | No |
| **Cost** | Your VPS cost | Free (open source) | Free (paid plan adds regions and ports) |
| **Setup time** | 30–60 min (deploy frps) | 5 min (get auth key) | 2 min (sign up, get secret) |
| **Best for** | Production, custom domains | Private homemade networks | Casual play, quick setup |

\* For frp: the protocol (TCP or UDP) for each forwarded port is determined by the port's `protocol` field in the GameTemplate, not configured separately in the frp tunnel spec. Each port you forward to frps must be declared with its matching protocol in the template.

### frp

**Use case:** production servers, custom public domain, full control.

Self-hosted. You run an `frps` (frp server) on a VPS you control, and Gameplane
runs the `frpc` (frp client) in a tunnel pod that dials your `frps` and holds
open reverse-proxy tunnels. The public address is static and derived from your
config: `<serverAddr>:<remotePort>`.

### Tailscale

**Use case:** private networks, invite-only play, no public internet needed.

The tunnel pod joins your Tailscale network and becomes a device reachable by
all users on your tailnet via MagicDNS. Players access it only if they're also
on your tailnet. This is **not** public — Tailscale Funnel does not help here,
as Funnel only exposes TCP on ports 443/8443/10000 with TLS, and cannot carry
arbitrary game ports or UDP.

### playit.gg

**Use case:** free, public, zero setup. Casual play and quick testing.

Free public relay service. Gameplane writes a config file with your secret key,
the tunnel pod connects and holds a tunnel, and playit assigns a public address
at runtime. The address appears in `status.endpoints` once the tunnel pod
reports it back. No VPS needed.

## Setup

### Save the provider and credentials

1. Create the server with the tunnel **disabled**. In **Settings → Networking**, save the provider and its settings. For frp, include the relay address, port and at least one advertised port mapping. The examples below show this starting state.
2. Save the credential for that provider. The panel creates `<server>-tunnel-auth` with the live GameServer as its sole owner and records the reference. To automate this, call `PUT /servers/{name}:tunnel-credentials` with the provider and the one key shown below. Send the cluster, namespace, `expectedUid` and `resourceVersion` of the reviewed server. Keep credentials out of URLs, command lines and logs.
3. Refresh the server and check `GET /servers/{name}:tunnel-credentials`. A `configured` result requires a usable key for the saved provider. The panel shows the permitted actions using `canReplace` and `canRemove`. It never returns the credential. Enable the tunnel, save and check the GameServer's `TunnelReady` condition.

Credential replacement and removal each require the corresponding server permission and the credential field view. Enabling and disabling require the tunnel switch's own view and edit permissions. A Block on either field applies to that field's operations. Rotating a key preserves inactive providers' keys when the editor lacks removal authority. The operator mounts just the active key.

**Changing provider, frp relay or trusted CA.** Disable the tunnel and save. Remove the credential with **Remove tunnel credentials** or `DELETE /servers/{name}:tunnel-credentials`. Save the new provider, relay settings and trust bundle before supplying a fresh credential. A disabled tunnel retains its credential until you remove it.

The `tunnel.frp.caCertificate` field has its own Networking view and edit permissions. Paste public PEM certificates only, up to 16 KiB in total. The API rejects malformed certificates and private keys. It hides an invalid legacy bundle and refuses to link a fresh credential to it. To replace one, disable the tunnel, remove its credential, and enter the verified CA certificate in **Settings → Networking**.

**After an interrupted save or removal.** The panel writes the Secret and the GameServer separately. A conflict or a change in your access between writes can leave a Secret without a link to the server. Refresh **Settings → Networking** and check the saved provider and credential status before retrying. To reconnect, supply a fresh credential for that provider. If you intended to remove it, ask a cluster administrator to verify the Secret's owner UID and other consumers before cleaning up the unlinked Secret.

**Repairing a refused credential.** Check the Secret's name, purpose and owner UID against the current GameServer. A reused server name does not establish ownership. The panel refuses foreign, shared or differently named references. Have a cluster administrator verify consumers and detach an incorrect reference while the tunnel is disabled. Preserve the original Secret until its ownership is known. If you administer a Secret directly, set a single `metadata.ownerReferences` entry with `apiVersion: gameplane.local/v1alpha1`, `kind: GameServer`, and the live server's name and UID. Keep the credential separate from environment, backup, registry and RCON inputs.

### frp

#### 1. Deploy frps on a VPS

You control the VPS (this is not part of Gameplane). Deploy `frps` and pick a
free port for client connections (e.g., 7000). Refer to [frp's
documentation](https://github.com/fatedier/frp) for detailed setup.

Example systemd unit (adjust paths and token to suit):

```ini
[Unit]
Description=frps server
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/frps -c /etc/frp/frps.toml
Restart=on-failure
User=frp

[Install]
WantedBy=multi-user.target
```

Example `frps.toml`:

```toml
bindAddr = "0.0.0.0"
bindPort = 7000

# Require clients to authenticate with a token
auth.method = "token"
auth.token = "your-secure-token-here"
```

#### 2. Create a GameServer with frp tunnel

```yaml
apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: minecraft-tunneled
  namespace: gameplane-games
spec:
  templateRef:
    name: minecraft-java
  networking:
    expose: ClusterIP
    tunnel:
      enabled: false
      provider: frp
      frp:
        serverAddr: frp.example.com
        serverPort: 7000
        remotePorts:
          - name: game
            remotePort: 25565
```

#### 3. Check the frp server's identity (recommended)

The connection to `frps` is encrypted, but by default the tunnel accepts any
certificate, because `frps` makes a new random one at every start. Someone who
can redirect the connection, for example by changing the DNS record of
`serverAddr`, could then pose as your server and read or change game traffic.
To prevent this, give `frps` its own certificate and tell Gameplane to trust
only that one.

On the VPS, create a certificate for the address you use as `serverAddr`:

```bash
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
  -days 3650 -subj "/CN=frp.example.com" \
  -addext "subjectAltName=DNS:frp.example.com" \
  -keyout frps.key -out frps.crt
```

If `serverAddr` is an IP address, use `subjectAltName=IP:203.0.113.10`. Put both
files in `/etc/frp/`, readable by the user that runs `frps`, add these lines to
`frps.toml` above any `[section]`, and restart `frps`:

```toml
transport.tls.certFile = "/etc/frp/frps.crt"
transport.tls.keyFile = "/etc/frp/frps.key"
```

Then add the content of `frps.crt` to the GameServer. Never copy `frps.key`
there. In the dashboard, paste it into **frp CA certificate** under
**Settings → Networking**, or set it in the manifest.

```yaml
      frp:
        serverAddr: frp.example.com
        caCertificate: |
          -----BEGIN CERTIFICATE-----
          ...
          -----END CERTIFICATE-----
```

If your certificate comes from a certificate authority, use the CA's certificate
instead. From then on the tunnel connects only to a server whose certificate is
signed by it and names `serverAddr`. If you pin your own tunnel image with
`operator.tunnelImages.frp`, update it too: an older image ignores this setting.

#### 4. Provide the credential

[Save the frp token and enable the tunnel](#save-the-provider-and-credentials). The credential request body is `{"provider":"frp","values":{"token":"<frps-token>"}}`. Once the tunnel is ready, players connect to `frp.example.com:25565`.

### Tailscale

#### 1. Generate an auth key

Log into [login.tailscale.com](https://login.tailscale.com), go to **Settings →
Keys**, and create a **Reusable key**. Copy it.

#### 2. Create a GameServer with Tailscale tunnel

```yaml
apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: minecraft-tailnet
  namespace: gameplane-games
spec:
  templateRef:
    name: minecraft-java
  networking:
    expose: ClusterIP
    tunnel:
      enabled: false
      provider: tailscale
      tailscale:
        hostname: my-minecraft-server
        tags:
          - tag:gameplane
          - tag:minecraft
```

After you enable the tunnel, the pod joins your tailnet and is reachable via MagicDNS under the hostname you
specify in `spec.networking.tunnel.tailscale.hostname` (or defaults to the
GameServer name if left empty). Port 25565 is available to devices on your
tailnet.

The embedded Tailscale node forwards every advertised TCP and UDP port to this
GameServer's backing Service. It does not provide a subnet route or expose
unadvertised ports. `TunnelReady` requires an online device and active forwarding
listeners. Tailnet grants still govern each player's access; readiness is not a
test of an individual grant or of the sleeping game's application health.

Requested tags require a matching `tagOwners` policy. A bare tag name receives
the `tag:` prefix. Invalid or denied tags keep the tunnel not ready; it never
silently falls back to an untagged identity.

Container restarts retain identity in a Pod volume. Replacing the Pod, changing
its tags, or upgrading from the older tailscaled implementation re-registers the
device and requires a valid reusable auth key. Remove stale devices from the
tailnet admin console so the configured MagicDNS hostname remains available.
If Tailscale assigns a suffixed name because of a conflict, Gameplane keeps the
advertised endpoint not ready until the conflict is resolved. Enable MagicDNS.

Upgrade the operator and tunnel images together: the forwarding contract now
carries each port's TCP/UDP protocol. See the
[disposable tailnet integration procedure](tailscale-forwarding-integration.md)
for traffic, access-policy and restart checks.

> **Private only.** The server is not exposed to the public internet — only to
> devices on your Tailscale network. This is suitable for playing with friends
> or family who are all on your tailnet.

#### 3. Provide the credential

[Save the reusable auth key and enable the tunnel](#save-the-provider-and-credentials). The credential request body is `{"provider":"tailscale","values":{"authKey":"<tailscale-key>"}}`.

### playit.gg

#### 1. Sign up and get a secret key

Visit [playit.gg](https://playit.gg), sign up, and create an account. Your
**Secret Key** appears in **Settings**. Copy it.

#### 2. Create a GameServer with playit tunnel

```yaml
apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: minecraft-playit
  namespace: gameplane-games
spec:
  templateRef:
    name: minecraft-java
  networking:
    expose: ClusterIP
    tunnel:
      enabled: false
      provider: playit
      playit: {}
```

#### 3. Provide the credential

[Save the playit secret key and enable the tunnel](#save-the-provider-and-credentials). The credential request body is `{"provider":"playit","values":{"secretKey":"<playit-key>"}}`.

Wait for the pod to reach `Running` state. Once the tunnel pod connects and
reports the assigned address, it appears in `status.endpoints`. The address
changes if the pod restarts; playit does not guarantee address stability on free
tier.

How the address gets there: the tunnel pod polls `playitd`'s local control
socket for the tunnels on your playit account and their assigned addresses. It
patches them into the GameServer's `status.tunnelEndpoints`, and the operator
validates them and copies them into `status.endpoints`. playit doesn't say which
tunnel belongs to which game port, so the pod matches each playit tunnel to a
game port by the **local port** the tunnel forwards to. Set each tunnel's local
port in the playit dashboard to the game's container port (for example `25565`
for Minecraft Java). If the template advertises a single port and the account
has a single enabled tunnel, the pod pairs them even when the ports differ. If a
playit address has no port (a `*.joinmc.link` name served through a DNS SRV
record), it's shown with the game's port. The pod re-checks every 30 seconds, so
a changed address shows up without a restart.

> **Free tier limits.** The free tier has fewer ports and no regional tunnels. See
> [Playit Premium](https://playit.gg/support/playit-premium/).

## Cost and resource usage

**A tunnel-enabled GameServer runs an extra always-on pod for its entire
lifecycle, including while the server is idle and asleep.** This is deliberate
— the tunnel must hold the public address so players can reconnect after waking
the server. (See **Interaction with idle auto-sleep** below for how sleep and
tunnels compose.)

Implications:

- You pay for two pods instead of one while the server is running.
- You pay for one pod (the tunnel) even when the game is asleep.
- The tunnel pod is small (it requests 25m CPU and 64Mi memory by default), but it is not free.

If you have many servers and want to minimize idle costs, consider:

- Disabling idle auto-sleep (`spec.idle.enabled: false`) and stopping servers
  manually.
- Routing multiple servers through a single tunnel relay (if your relay supports
  it; this requires multiple `remotePorts` entries in your frp config, or a
  custom relay setup).
- Using a provider with free tier or time-based billing (playit's free tier and
  Tailscale's free tier).

## Interaction with other networking fields

Tunnels layer over your backing Service. Other networking fields apply to the
Service, not to traffic arriving through the tunnel:

- **`hostname` / external-dns**: applies to the Service, not the tunnel address.
  If your tunnel provider assigns a public address, set your DNS CNAME to that
  address, not to the `hostname` field. With the [DNS layer](dns.md), Gameplane
  publishes a public tunnel's IP address for the hostname itself (see
  [the address record](dns.md#the-address-record)).
- **`sourceRanges` (ingress allowlist)**: applies to the Service port. Traffic
  through the tunnel originates from the relay's address, not the player's,
  so `sourceRanges` does not gate tunnel traffic. The relay (frp, Tailscale, or
  playit) is responsible for authentication and access control.
- **`portOverrides`**: `nodePort` applies to NodePort exposure only. A
  `servicePort` override changes the backing Service port, so the tunnel dials
  that port.

> **Planned:** Gameplane will report configuration mismatches as a status
> condition (informational) if you set conflicting options — for example, both a
> public `expose: LoadBalancer` and a tunnel. This will not be an error, but will
> indicate redundant configuration.

## Interaction with idle auto-sleep and wake-on-connect

Idle auto-sleep and tunnels compose; a few things to know. The sequence below shows a join while the game is asleep:

```mermaid
sequenceDiagram
    participant Player
    participant Relay
    participant Tunnel as Tunnel pod
    participant GS as Backing Service
    participant Sentinel as Wake sentinel
    participant API as Kubernetes API
    participant Op as Operator
    participant Game as Game pod

    Player->>Relay: connect to public address
    Relay->>Tunnel: forward over outbound session
    Tunnel->>GS: dial backing Service
    GS->>Sentinel: route (server asleep)
    Sentinel->>API: patch wake-requested token
    API->>Op: GameServer change
    Op->>API: clear sleep marker, ack token
    Op->>Game: scale game StatefulSet up
    Sentinel->>Game: poll game-direct Service until it accepts
    Sentinel-->>Player: hold connection, then proxy after handoff
```

- **The tunnel pod stays awake.** Only the game pod sleeps. When the game enters
  idle sleep, the tunnel pod continues to hold the relay connection and the
  public address remains advertised.
- **Wake-on-connect still works.** If a player connects to the public address
  while the game is asleep, the relay forwards the connection to the backing
  Service, which routes to the wake sentinel (assuming `spec.idle.wakeOnConnect`
  is enabled). The tunnel pod does not request the wake; the sentinel does. The
  sentinel holds the connection and hands it off once the game pod accepts it.
- **Potential reconnect.** Depending on the relay provider and your expose mode,
  a player may need to reconnect once after the game wakes — the relay may drop
  the dormant connection and require a new dial to the newly-running pod.
  (frp is stateless about game connections, so reconnects are expected. Tailscale
  handles this more gracefully. playit is in between.)

If you want to avoid reconnects on wake, consider:

- Using Tailscale (handles connection state better).
- Keeping `spec.idle.enabled: false` and stopping servers manually.
- Disabling `spec.idle.wakeOnConnect` so players only join running servers.

## Troubleshooting

### No address appears in `status.endpoints`

1. **Check the tunnel pod is running:**
   ```bash
   kubectl -n gameplane-games get pods -l app.kubernetes.io/name=gameplane-tunnel,app.kubernetes.io/instance=<server-name>
   ```
   Look for a pod in `Running` or `Ready 1/1`.

2. **Check tunnel pod logs:**
   ```bash
   kubectl -n gameplane-games logs -f <tunnel-pod-name>
   ```
   Look for connection errors, auth failures, or provider-specific errors.
   With `frp.caCertificate` set, `session shutdown` at login usually means that
   the server's certificate was refused: it is not signed by that CA, does not
   name `serverAddr`, or has expired.

3. **Check ownership and key names without printing credential values.** Replace the example names with your server and Secret.
   ```bash
   kubectl -n gameplane-games get gameserver minecraft-tunneled -o jsonpath='{.metadata.uid}{"\n"}'
   kubectl -n gameplane-games get secret minecraft-tunneled-tunnel-auth -o go-template='{{range .metadata.ownerReferences}}{{println .apiVersion .kind .name .uid}}{{end}}{{range $key, $_ := .data}}{{println $key}}{{end}}'
   ```
   Ensure the keys match the provider's requirements (`token` for frp, `authKey`
   for Tailscale, `secretKey` for playit). If the Secret lacks an ownerReference
   to this GameServer, the operator refuses it — check `kubectl get gameserver
   <name> -o jsonpath='{.status.conditions}'` for a `TunnelReady=False/TunnelCredentialRefused`
   entry naming the Secret. While the Secret is refused, the tunnel Deployment
   is scaled to zero with no credential mounted. A refused pass stops the
   reconcile early, so the condition's own `observedGeneration` is current
   while `status.observedGeneration` may still lag: automation should read
   this condition's `observedGeneration` rather than wait for the top-level
   one to catch up.

4. **Check NetworkPolicy.**
   By default, `networkPolicies.enabled=true` applies a default-deny-egress
   policy to the games namespace. The operator automatically creates a
   `<server-name>-tunnel-egress` NetworkPolicy that admits the tunnel pod's
   egress to DNS and the template's advertised container ports, plus
   provider-specific relay ports:
   - **frp:** the frp server's `ServerAddr:ServerPort` (default TCP 7000).
   - **tailscale:** the control plane and DERP relays on TCP 443, and direct connections on UDP 41641.
   - **playit:** an egress rule for all ports and protocols, limited to public
     addresses (private and link-local ranges stay closed through
     `networkPolicies.tunnelEgress.exceptCIDRs`), in addition to the
     DNS/advertised-ports rule every
     provider gets. playit does not publish a fixed set of relay endpoints
     or ports, so a per-port allow list can't be expressed the way it can
     for frp and tailscale.

   For frp, tailscale, and playit, no manual NetworkPolicy is needed for a
   standard setup.
   
   If the tunnel pod cannot reach the relay:
   The tunnel image has no shell tools, so test from a debug container that
   shares the pod's network. The `restricted` profile is needed because the
   games namespace refuses other containers by default:
   ```bash
   kubectl -n gameplane-games debug -it <tunnel-pod-name> --profile=restricted --image=busybox -- \
     nc -zv <relay-address> <relay-port>
   ```
   If this fails, the NetworkPolicy may be overly restrictive. Check the
   `NetworkPolicy` resources in the namespace and ensure `podSelector` includes
   the tunnel pod.

### Address keeps changing (playit.gg)

On playit's free tier, the assigned address is not persistent — it may change if
the tunnel pod restarts. Upgrade to a paid
plan for stable addresses, or accept that players must rejoin after address
changes.

### Players can connect but get `Connection refused`

1. Verify the game pod is `Running` and `Ready 1/1`:
   ```bash
   kubectl -n gameplane-games get pods <game-server-name>-0
   ```

2. Check the game is listening on the expected port. Most games bind to
   `0.0.0.0`, so `netstat` inside the pod will show it:
   ```bash
   kubectl -n gameplane-games exec <game-server-name>-0 -- netstat -tlnp
   ```

3. Verify the relay is correctly configured to forward the port. For frp, check
   your `frps.toml` and the `remotePorts` in the GameServer spec match.

### Tailscale: server not appearing in `tailscale status`

1. Check the pod logs:
   ```bash
   kubectl -n gameplane-games logs -f <tailscale-tunnel-pod>
   ```

2. Verify the auth key is valid and not expired. Log into
   [login.tailscale.com](https://login.tailscale.com) and check **Settings →
   Keys** — expired keys will be marked.

3. If the pod joined but the name is wrong, check the `hostname` in the GameServer spec:
   ```bash
   kubectl -n gameplane-games get gameserver <server-name> -o jsonpath='{.spec.networking.tunnel.tailscale.hostname}'
   ```
   If empty, the device defaults to the GameServer name.

## Security

- **Credentials are Secrets.** The relay authentication credentials (frp token,
  Tailscale auth key, playit secret key) are stored as Kubernetes Secrets in the
  games namespace and are never surfaced through the API to users. Only
  cluster-admin can read them directly.
- **Tunnel images are signed.** The tunnel relay clients (frp, Tailscale,
  playit) run as container images published and cosign-signed alongside other
  Gameplane images. Verify them the same way: with `cosign verify --key
  signing/cosign.pub`.
- **Relay trust model.** When you route traffic through a relay, you are
  trusting the relay operator (whether it's your own frps VPS, Tailscale Inc.,
  or playit.gg) not to inspect or modify player connections. For production
  use, frp (self-hosted) gives you full control; Tailscale and playit are
  third-party services whose privacy policies should be reviewed before use.
- **frp server identity.** The tunnel checks the certificate of your frp server
  only when `frp.caCertificate` is set. See
  [Check the frp server's identity](#3-check-the-frp-servers-identity-recommended).
- **Tailscale is invite-only.** Tailscale tunnels expose servers only to devices
  already on your tailnet, so they do not introduce new attack surface to the
  public internet.
- **playit and frp are public.** Both expose servers to the public internet; use
  the same security practices as you would for a public-facing LoadBalancer
  (e.g., disable admin consoles, run security updates, restrict in-game
  permissions).

See [relay readiness and registration identity](relay-health.md) for the frp
UID migration, replacement policy, health probes, retry reset and the pinned
Playit version's connection-status limitation. An assigned address alone does
not make a relay ready.
