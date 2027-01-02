# DNS records

Gameplane can publish the DNS records of your game servers itself. It
creates the address record for a server's hostname, and the SRV records a game
template declares, so players type a name and no port. The layer is optional
and off by default.

This page covers turning it on, connecting zones, how records are built, what
Gameplane will not overwrite, and how it works next to ExternalDNS. For the
hostname setting itself, see [networking.md](networking.md#a-hostname-as-the-servers-address).
For the trust model, see [security.md](security.md#dns-layer-spec-046-optional).

## What it does

With the DNS layer on, a server that has a hostname in a connected zone gets:

- an address record (A or AAAA) for the hostname, pointing at the address
  players reach,
- one SRV record per `spec.srv` entry of its template, for example
  `_minecraft._tcp.play.example.com. SRV 0 0 31234 play.example.com.`, with the
  port players actually reach.

Gameplane updates the records when the address or port changes and removes
them when you clear the hostname, turn publication off, or delete the server.
It never changes a record it did not create.

The layer has four parts:

| Part | Role |
|---|---|
| Operator | Works out the records each server needs and writes them into a `DNSRecordSet`. |
| DNS hub | Reads `DNSZone` and `DNSRecordSet` objects, picks the zone of each name (longest matching suffix), checks what is already there, and asks the right manager to write. It has no access to Secrets. |
| Provider managers | One pod per provider type (Cloudflare, OVH, Hetzner, RFC 2136). Each holds the credentials of its own zones and talks to that provider. |
| Zone manager | Holds a whole zone itself as a hidden primary, and serves it to your secondary DNS servers by zone transfer. |

There is one hub per game cluster, installed next to that cluster's chart. Zones
are set per cluster.

## Turn it on

DNS is an add-on chart of its own, `gameplane-dns`. Install it next to the main
chart, in the same namespace and with the same version. Name at least one
manager in a values file, for example `dns-values.yaml`:

```yaml
managers:
  cloudflare: {enabled: true}
  zone:
    enabled: true
    serviceType: LoadBalancer
```

```sh
helm install gameplane-dns oci://ghcr.io/gameplanepanel/charts/gameplane-dns \
  --version <version> \
  --namespace gameplane-system \
  -f dns-values.yaml
```

The release name must be `gameplane-dns`. The operator and the panel notice the
add-on within two minutes; nothing restarts.

Coming from a release where DNS was a setting of the main chart? Follow the
[upgrade guide](upgrades/split-charts.md#dns). The main upgrade keeps your
zones, credentials, certificates, cluster identity and the zone manager's
address, and the add-on takes them over. Until you install it, published records
stay as they are and changes wait. Keep that time short if your secondaries
serve a hosted zone: they stop answering when its SOA expire time has passed.

The chart refuses to render when a requirement is not met:

| Requirement | Why |
|---|---|
| The main chart is installed in the same namespace, with `operator.enabled` true | The operator builds the records the hub publishes. |
| At least one `managers.<name>.enabled` is true | The hub has nothing to call otherwise. |
| The render can read the cluster, or `offlineCertificates` is true | The chart generates the mTLS CA and certificates at install time. A render without a cluster (`helm template`, Argo CD) makes new ones every time, which restarts every DNS pod. |
| A render without a cluster names `main.controlPlaneNamespace` | The DNS credentials and records are kept under that name. It is the key `controlPlaneNamespace` of the ConfigMap `gameplane-install`: `<release namespace>-credentials` unless the main chart sets another. |

| Value | Default | Meaning |
|---|---|---|
| `clusterID` | empty | Stable identity of this cluster, written into every ownership marker. Empty uses `gateway.clusterID` of the main chart, then the UID of the `kube-system` namespace read from the live cluster. An offline render (`helm template`) with none of them fails, so set it there. Keep it unique among the clusters that share a zone. The chart stores the identity in the ConfigMap `gameplane-dns-identity` in the release namespace and keeps it on uninstall. A later change of `gateway.clusterID` is ignored, and a different explicit `clusterID` is refused, because records carrying the old identity would no longer be managed. |
| `managers.cloudflare.enabled` | `false` | Cloudflare manager. |
| `managers.ovh.enabled` | `false` | OVH manager. |
| `managers.hetzner.enabled` | `false` | Hetzner manager. |
| `managers.rfc2136.enabled` | `false` | RFC 2136 dynamic-update manager. |
| `managers.rfc2136.ports` | `[53]` | Egress ports (TCP and UDP) towards the update servers, when `networkPolicies` are on. |
| `managers.zone.enabled` | `false` | Zone manager (hidden primary). |
| `managers.zone.serviceType` | `LoadBalancer` | `LoadBalancer` or `NodePort`. The secondaries are outside the cluster. |
| `managers.zone.loadBalancerIP` | empty | Requested external IP, `LoadBalancer` only. |
| `managers.zone.nodePort` | `null` | Fixed node port from 30000 to 32767, `NodePort` only. It is used for TCP and UDP. |
| `hub.image`, `managerImage` | empty | `{repository, tag}` of the hub and manager images. Empty means `dns-hub` and `dns-manager` from the registry and at the tag of the main install, or of `image.registry` and `image.tag` when you set them here. |
| `hub.resources`, `managers.<name>.resources` | none | Kubernetes resources blocks. |
| `nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName` | empty | Placement of the hub and every manager. |

Each provider's credential Secrets live in a namespace of their own, named
after the control-plane namespace with `-dns-<provider>` added (by default
`<release namespace>-credentials-dns-cloudflare`, `…-dns-ovh`, `…-dns-hetzner`,
`…-dns-rfc2136`), so one provider manager can never read another provider's
credentials. TSIG keys of hosted zones live in the control-plane namespace with
`-dns` added (by default `<release namespace>-credentials-dns`), which only the
zone manager reads. The chart creates these namespaces and keeps them on
uninstall, and nothing else lives there. They need no extra values. The Admin
record set of hosted zones stays in the control-plane namespace.

Without the add-on the operator builds no records, and the ExternalDNS hint
behaves as before. `helm uninstall gameplane-dns` removes the hub and the
managers and leaves your zones, credentials and published records in place.

Zones are managed from **Admin Settings → DNS zones** and need the administrator
role on the cluster. The add-on gives the native in-cluster API the access it
needs to create zones and credential Secrets.
On a cluster installed with `api.enabled=false`, set `panelSubjects` of the
`gameplane-dns` add-on so the central panel can manage zones there, see
[remote DNS zones](gateway-install.md#remote-dns-zones).

## Connect a zone at a provider

In **Admin Settings → DNS zones**, choose **Add zone**, enter the domain
without a trailing dot, pick the provider, and enter its credentials. You can
add the same zone to several clusters in one step. Gameplane stores the
credentials as a Secret named `dns-<zone with dots as hyphens>` (for example
`dns-example-com`) in the provider's DNS namespace, labelled
`gameplane.io/dns-credentials=<provider>`.

When you save, the hub runs a write test: it creates and deletes a temporary
TXT record named `_gameplane-check.<zone>`. The zone then shows **Connected**,
or the reason it is not. Credentials are write-only. The dashboard and the API
only show whether they are set.

The zone name and kind cannot be changed after creation. To move a name to
another zone, add the new zone and change the server's hostname.

### Credentials per provider

The Secret keys must be exactly these. The API refuses a body with a missing,
empty or unknown key.

| Provider | Secret keys |
|---|---|
| Cloudflare | `apiToken` |
| OVH | `endpoint`, `applicationKey`, `applicationSecret`, `consumerKey` |
| Hetzner | `apiToken` |
| RFC 2136 | `server`, `tsigName`, `tsigAlgorithm`, `tsigSecret` |

#### Cloudflare

Create an API token limited to the one zone, with these permissions:

- Zone, DNS, Edit
- Zone, Zone, Read

Set `apiToken` to the token.

#### OVH

`endpoint` is an OVH endpoint name such as `ovh-eu`, not a URL.
`applicationKey` and `applicationSecret` belong to an OVH application, and
`consumerKey` is the consumer key you got for it. Grant the consumer key these
rights, with the zone name in place of `example.com` (use `*` to cover several
zones):

```text
GET    /domain/zone/example.com
GET    /domain/zone/example.com/record
POST   /domain/zone/example.com/record
GET    /domain/zone/example.com/record/*
PUT    /domain/zone/example.com/record/*
DELETE /domain/zone/example.com/record/*
GET    /domain/zone/example.com/soa
POST   /domain/zone/example.com/refresh
```

The manager refreshes the zone after every change, so removals go live too.

#### Hetzner

`apiToken` is a Hetzner Cloud API token with read and write access. Create it
in the project that holds the zone. The Hetzner manager uses the Hetzner Cloud
API, not the retired DNS Console API. The zone must be in primary mode.

#### RFC 2136 (BIND, PowerDNS, Knot, Technitium and others)

- `server` is the host and port of the server that accepts dynamic updates,
  for example `ns1.example.dev:53`. The port defaults to 53 when omitted.
- `tsigName` is the TSIG key name.
- `tsigAlgorithm` is `hmac-sha256`, `hmac-sha384` or `hmac-sha512`.
- `tsigSecret` is the base64 key.

The manager reads the zone with a zone transfer (AXFR), so the TSIG key must be
allowed to update the zone and to transfer it. The server must be reachable
from the manager pod on the port you set. If you use network policies and the
server listens on a port other than 53, list it in
`managers.rfc2136.ports`.

### Declare a zone with kubectl

The dashboard is the usual way. A zone is also an ordinary resource, so you can
keep it in Git. Create the Secret in the provider's DNS namespace (`<dns-namespace>` below, by default
`<release namespace>-credentials-dns-<provider>`, for example `…-credentials-dns-cloudflare`), label it, and
reference it by name:

```sh
kubectl -n <dns-namespace> create secret generic dns-example-com \
  --from-literal=apiToken="$CLOUDFLARE_API_TOKEN"
kubectl -n <dns-namespace> label secret dns-example-com \
  gameplane.io/dns-credentials=cloudflare
```

```yaml
apiVersion: gameplane.local/v1alpha1
kind: DNSZone
metadata:
  name: example-com
spec:
  zone: example.com
  kind: Provider
  provider: cloudflare
  credentialsSecretRef: dns-example-com
  defaultTTL: 300
```

A manager refuses a Secret that lacks the `gameplane.io/dns-credentials` label
for its provider.

### Several zones

You can connect many zones at many providers. Each hostname goes to the zone
with the longest matching suffix, matched on label boundaries:
`play.example.com` matches `example.com`, not `ample.com`.

## Hosted zones

A hosted zone is held by Gameplane. The zone manager is its primary DNS server
and answers nothing from the public: it only serves zone transfers and sends
change notices to the secondaries you list. Your secondary DNS servers answer
the public queries. Use this for a DNS host with no API Gameplane supports, as
long as it can act as a secondary.

```mermaid
flowchart LR
  hub["DNS hub"] -- "mTLS: whole zone" --> zm["Zone manager<br/>hidden primary"]
  zm -- "NOTIFY (UDP 53), signed with TSIG" --> sec["Your secondary DNS"]
  sec -- "AXFR / IXFR (port 53), signed with TSIG" --> zm
  players["Players and resolvers"] -- "public queries" --> sec
```

### 1. Create a TSIG key for each secondary

Zone transfers and change notices are signed with a TSIG key per secondary. You
create the Secret yourself. Gameplane never creates or returns a key. Put it in
the TSIG namespace, `<tsig-namespace>` below (the control-plane namespace plus `-dns`; by default `<release namespace>-credentials-dns`), with the label `gameplane.io/dns-credentials=zone`:

```sh
kubectl -n <tsig-namespace> create secret generic tsig-example \
  --from-literal=name=gameplane-transfer \
  --from-literal=algorithm=hmac-sha256 \
  --from-literal=secret="$(openssl rand -base64 32)"
kubectl -n <tsig-namespace> label secret tsig-example \
  gameplane.io/dns-credentials=zone
```

The keys are `name` (the TSIG key name), `algorithm` (only `hmac-sha256`) and
`secret` (base64). The zone manager reloads keys every 30 seconds.

Read the secret back once to give it to your secondary:

```sh
kubectl -n <tsig-namespace> get secret tsig-example \
  -o jsonpath='{.data.secret}' | base64 -d
```

### 2. Add the zone

In **Admin Settings → DNS zones**, choose **Add zone**, set the kind to
**Hosted by Gameplane**, and fill in:

| Field | Meaning |
|---|---|
| SOA | Primary name server, responsible mailbox, and the refresh, retry, expire and minimum timers in seconds. Gameplane keeps the serial and raises it on every change. |
| Name servers | The public names of your secondaries (1 to 16). They become the zone's NS records. |
| Secondaries | Up to 16. Each has an address (CIDR) and the name of its TSIG Secret. |

Use one `/32` (or `/128`) address per secondary. The address is both the
source address allowed to transfer the zone and the address Gameplane sends
change notices to. A hosted zone can exist in one cluster only.

### 3. Reach the zone manager

The chart exposes the zone manager on port 53, TCP and UDP, through the Service
`gameplane-dns-zone-dns`. Its type is `managers.zone.serviceType`. The
Service uses `externalTrafficPolicy: Local` so the zone manager sees each
secondary's real source address, which it checks against the zone's list.

```sh
kubectl -n gameplane-system get service gameplane-dns-zone-dns
```

Your secondaries need to reach that address on port 53.

### 4. Set up the secondary

Configure each secondary as a secondary of the zone with the zone manager as
its primary, using the TSIG key from step 1. For BIND:

```text
key "gameplane-transfer" {
  algorithm hmac-sha256;
  secret "<the base64 secret>";
};

server <zone manager address> {
  keys { "gameplane-transfer"; };
};

zone "example.com" {
  type secondary;
  primaries { <zone manager address>; };
  file "example.com.db";
};
```

Other servers have the same settings under their own names. Then point the
domain's NS records at your secondaries at your registrar.

### How transfers are checked

The zone manager answers a request only when all of these hold:

1. The question is SOA, AXFR or IXFR. Anything else gets REFUSED, so it never
   answers public queries.
2. The request is signed with a TSIG key that verifies.
3. The zone exists in this cluster and already has content.
4. The source address is inside the `address` of one of the zone's
   secondaries, and that secondary's Secret holds the key the request was
   signed with.

Everything else is refused and logged with the source, the name, the type and
the reason. AXFR over UDP is refused.

On every change the serial increases (format `YYYYMMDDnn`) and Gameplane sends
a NOTIFY to each allowed secondary, retrying up to 8 times with a growing wait.
Incremental transfers (IXFR) are built from the last 20 changes, and a secondary
further behind gets a full transfer. If a NOTIFY never arrives, the secondary
still catches up on its SOA refresh timer.

The zone manager keeps the zone in memory. When it restarts, the hub sends the
zone again with the same serial, so the content and serial are the same as
before the restart.

## How records are built

Everything here is decided by the operator from what it already reconciles.
Gameplane never publishes a guessed value. When it cannot tell the address or
the port, it publishes nothing for that record and says why.

### Which hostname

The effective hostname is the server's `spec.networking.hostname`, else the
default from `operator.templateHostnames` for its template. A server publishes
when it has one, `spec.networking.dns.publish` is not `false`, and at least one
record can be built.

### Who may publish a name

Editing a server is not enough to publish a name in a connected zone. A user
who sets or changes a hostname that belongs to one needs the **Publish server
names in a selected DNS zone** permission (`dns:publish`) with that zone
selected. An admin can always publish. For a panel role, pick the permission
and its zones under **Users & RBAC → Roles**; those zones are the ones of the home
cluster. For another cluster, use a role of that cluster or namespace.

- When zones are nested, the longest matching zone counts. A role with
  `example.com` cannot publish `play.games.example.com` when
  `games.example.com` is connected too.
- A name that is already published stays, and the rest of the server can still
  be edited. Clearing the hostname or turning publication off needs no extra
  permission. Turning it on again does.
- A clone keeps the hostname of its source, so it needs the permission too. A
  restore into a new server does not.
- Names outside every connected zone are not checked. If you connect a zone
  later, servers that already have a hostname in it start to publish it.
- A zone that is disconnected and added again is a new zone, so select it again
  in the roles that used it.

On a remote cluster the panel must be able to list DNSZones, or only admins can
set new hostnames there: the panel cannot tell a cluster without DNS from one
whose zones it may not read. See
[Remote DNS zones](gateway-install.md#remote-dns-zones).

The check is in the Gameplane API. Someone who can write `GameServer` objects
with `kubectl` can still set any hostname.

### The address record

The address record is an A record for an IPv4 address and an AAAA record for
an IPv6 address. A server on a dual-stack node gets both: one A and one AAAA
record, from the node's IPv4 and IPv6 external addresses. Its
TTL is the zone's `defaultTTL`, 300 seconds by default, and so is the TTL of the
SRV records. Its value comes from the first advertised template port that
resolves to an IP address.

For each advertised port, the first of these that applies wins:

| Order | Source | Address | SRV port |
|---|---|---|---|
| 1 | A `spec.networking.dns.publicMappings` entry for the port | The mapping's address | The mapping's `publicPort` |
| 2 | A tunnel endpoint (frp or playit) that is not private and has an IP | The tunnel endpoint's IP | The tunnel's public port |
| 3 | `expose: Hostport` | The `ExternalIP` of the pod's node | The container port |
| 4 | A `LoadBalancer` Service with an ingress IP | The ingress IP | The Service port, including overrides and pool allocation |
| 5 | A `NodePort` Service | The `ExternalIP` of the node running the pod | The allocated node port |

For node-based exposure Gameplane uses the node's `ExternalIP` only, and never
its `InternalIP`. If the node has no global unicast `ExternalIP`, nothing is
published.

These cases publish nothing:

| Case | Reason shown |
|---|---|
| `ClusterIP` only, or a private tunnel such as Tailscale | Not published: not reachable from outside |
| A node with no `ExternalIP` | Not published: node address unknown |
| A load balancer with no address yet | Not published: load balancer has no address |
| A load balancer or tunnel known only by a host name | Not published: address is a hostname, or tunnel address is a hostname |
| The Service does not exist yet | Not published: service not ready |

A load balancer that reports only a host name gets no address record. Its SRV
records are published only when the server's hostname is exactly that host
name.

### Public mappings

Use `publicMappings` when a router or edge forwards a public address and port
to the server. It is the only source for a NAT edge, because Gameplane has no
other way to learn the public port.

A mapping points the server's DNS records at an address typed by hand, so
being able to edit servers in general is not enough to add, change or remove
one. An admin can, and so can a user who holds `settings.networking.edit` for
the `dns.publicMappings` field on that server. Other users can still save the
rest of the server with its mappings unchanged. Only an admin can create a
server that already has mappings.

```yaml
apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: survival
spec:
  networking:
    hostname: play.example.com
    dns:
      publish: true
      publicMappings:
        - port: game              # name of a template port
          address: 203.0.113.5    # public IP address or host name
          publicPort: 40000
```

### SRV records

A template declares SRV records under `spec.srv`; see
[module-authoring.md](module-authoring.md#dns-srv-records-specsrv). For each
entry Gameplane publishes `_<service>._<protocol>.<hostname>` with the declared
priority and weight (both default to 0), the public port from the table above,
and the hostname as the target:

```text
_minecraft._tcp.play.example.com. 300 IN SRV 0 0 31234 play.example.com.
```

The records follow the server's effective template revision. A server pinned to
an older revision keeps that revision's declaration. The official
`minecraft-java` (since 2.14.0) and `minecraft-proxy` (since 1.1.0) modules declare
`_minecraft._tcp` on their `game` port.

An SRV entry is left out, with its reason in `status.dns.reason`, when:

- its service name is not a valid RFC 6335 name,
- it names no advertised port, or its protocol is not the port's protocol (a
  port with no protocol is TCP),
- its port has no known address or no known public port
  (`Not published: public port unknown`),
- its port's address is not the address the hostname resolves to,
- the full name is longer than 253 characters.

### Turn publication off for one server

Publication is on by default for a server whose hostname is in a connected
zone. In the server's **Settings → Networking**, turn **Publish to DNS** off, or
set `spec.networking.dns.publish: false`. Gameplane removes the records it
created for that server. The ExternalDNS hint stays.

## Ownership and what Gameplane will not overwrite

For every record it creates in a provider zone, Gameplane also writes a marker
TXT record at `_gameplane-owner.<record name>`:

```text
v=1;cluster=<cluster id>;ref=<namespace>/<server>;type=<A|AAAA|SRV>
```

A record counts as Gameplane's only while its marker exists and names this
cluster and this server. The marker survives a lost cluster state, and the
cluster id keeps two clusters that share a zone from touching each other's
records. In hosted zones there is no marker. Ownership is the record set that
holds the record.

Gameplane changes or deletes a record only when the marker matches. It never
overwrites or removes the rest:

| Situation | What Gameplane does |
|---|---|
| A record with that name and type exists and has no marker, with other values | Leaves it. The server shows **Not published: record exists and is not owned by Gameplane**. |
| An A or AAAA record without a marker already has the wanted values | Leaves it and shows it as **Present (not owned by Gameplane)**. It still publishes the SRV records. |
| The marker names another server | **Not published: name owned by server X**. The first owner keeps the name. |
| The marker names another cluster | Leaves it. The record is not Gameplane's for this cluster. |
| A second server wants an SRV record under a hostname another server owns | Allowed only when both servers are in the same namespace and its own address is the address the hostname already points to. Otherwise **Not published: name owned by server X** (another namespace or cluster) or **Not published: play.example.com points to server X's address**. Hosted zones follow the same rule. |

When the server that owns a shared address record is deleted or stops
publishing, and another server with the same address still has SRV records
under that hostname, the address record passes to that server unchanged.
Otherwise the dependent SRV records are withdrawn first (their servers show
**Not published: no address record for play.example.com**) and then the
address record goes.

Records are written idempotently, so a retry or restart never creates
duplicates.

## Admin records and zone file import

Only hosted zones hold records you add yourself. A provider zone keeps its
other records at the provider, and Gameplane never lists them as its own.

In a hosted zone's detail page you can add, edit and delete records of these
types: A, AAAA, CNAME, MX, TXT, SRV, CAA and NS. The zone's SOA and its apex NS
records come from the zone settings. Records Gameplane created for servers are
read-only.

The rules the API enforces:

- The name is relative to the zone. Use `@` for the zone itself. It must be the
  zone or a name below it.
- The TTL is 60 to 86400 seconds. A blank TTL uses the zone's default TTL. Admin records keep the TTL you set.
- A CNAME has exactly one value, cannot sit at the zone apex, and must be the
  only record on its name. A name with a CNAME cannot hold other records.
- Apex NS records cannot be added by hand.
- A hosted zone holds at most 64 admin records (a name and a type, with its values), and each record has 1 to 32 values.
- When an admin record and a server record have the same name and type, the
  admin record wins.

### Import a zone file once

You can import an existing zone file (standard master file format, 1 MiB at
most) when you start a hosted zone. The import runs once: it is refused as soon
as the zone holds any admin record.

- SOA records and the zone's own NS records are ignored and counted. Gameplane
  keeps those from the zone settings.
- Names outside the zone, unsupported directives (only `$ORIGIN` and `$TTL`
  are read), unsupported types and invalid records are rejected line by line and
  listed afterwards. The rest is still imported.
- A target without a trailing dot in a CNAME, NS, MX or SRV record is relative
  to the origin in a zone file. Gameplane makes it absolute, so `www IN CNAME web`
  in `example.com` becomes `web.example.com.`.
- TXT values are stored as plain text, as you would type them in the panel: the
  quotes go, `\"` and `\DDD` escapes are decoded, and the strings of one record
  (a long DKIM key, for example) are joined.
- A CNAME must be alone on its name, and a name that already has a CNAME takes
  no other record. Offending lines are rejected.
- An import that yields more than 64 records is refused as a whole, and so is
  one that collides with a record Gameplane owns for a server.

## ExternalDNS

Gameplane does not replace ExternalDNS. The operator writes the
`external-dns.alpha.kubernetes.io/hostname` hint on every Service with a
hostname, as it always did, whether the DNS layer is on or off, and whether the
server is eligible for publication or not. When the hostname is in a zone that
has a manager, Gameplane also publishes it.

So if ExternalDNS also manages a zone you connect, both may want the address
record. Gameplane never changes a record it did not create:

- When every existing A and AAAA record for the name already points at the
  server's external address, Gameplane shows it as **Present** and still
  publishes the SRV records with the port players reach.
- When one of them points elsewhere, the server shows **Not published: record
  exists and is not owned by Gameplane**.

To hand a name over to Gameplane:

1. Stop ExternalDNS managing the zone, for example with its domain filter. The
   hostname hint stays on the Service. Gameplane never removes it.
2. Remove the ExternalDNS record for the hostname at the provider.
3. Gameplane creates the address record on its next sync and shows it as
   **Published**.

The server's **DNS records** card in **Settings → Networking** shows these
steps when it finds an ExternalDNS record.

## States and reasons

The dashboard shows these zone states in **Admin Settings → DNS zones**:

| State | Meaning |
|---|---|
| Connected | The write test passed. |
| Manager unreachable | The zone's manager has not answered the hub's health check for 2 minutes. |
| Credentials rejected | The provider refused the credentials. |
| Zone not found | The provider account has no such zone. |
| No write permission | The credentials can read the zone but cannot change it. |
| Pending | Not checked yet, or the check failed for another reason. The message says why. |
| Paused | An admin paused changes. Gameplane makes none, and its records stay as they are. |

A zone whose check failed, for example with rejected credentials or a zone that is not found, is checked again about every minute. It connects by itself once the cause is fixed.

Each zone also shows when it last synced and how many records Gameplane owns
in it.

On a server, **Settings → Networking → DNS records** lists each record and one
of these states:

| State | Meaning |
|---|---|
| Published | Gameplane wrote the record to the zone. |
| Present | A record Gameplane does not own already has the wanted values. |
| Pending | The record is queued and not applied yet. |
| Not published | The record cannot be published. The reason says why. |

The server's `DNSPublished` condition is True when every record is Published or
Present, False with reason `NotPublished` when one is not published, and False
with reason `Pending` otherwise.

### Reasons you may see

| Reason | What to do |
|---|---|
| Not published: no connected zone for `<name>` | No zone matches the hostname. Add a zone that covers it. The ExternalDNS hint is still written. |
| Not published: public port unknown | The port has no known public port. Set `publicMappings`, or use a mode with a known port. |
| Not published: node address unknown | The node running the pod has no usable `ExternalIP`. Set one on the node. On k3s, use the `--node-external-ip` flag. |
| Not published: not reachable from outside | The server is `ClusterIP`, or uses a private tunnel. Change the expose mode or add a mapping. |
| Not published: load balancer has no address | The load balancer has not assigned an address yet. |
| Not published: record exists and is not owned by Gameplane | Another tool or a person made the record. See [ExternalDNS](#externaldns). |
| Not published: name owned by server `<X>` | Two servers want the same hostname. Give one a different hostname. An SRV record shows this when the hostname belongs to a server of another namespace. |
| Not published: `<value>` is not a valid address for an A record | The address does not fit the record type. Correct it. Other records of the zone are not affected. |
| Not published: name is set by an admin record | An admin record of the hosted zone has this name. A server's SRV record is published under it only when the admin record holds the server's address. |
| Not published: `<host>` points to server `<X>`'s address | The shared hostname resolves to another server's address. |
| Not published: no address record for `<host>` | The SRV record has no address record to point at. |
| Not published: a DNS record set with this server's name belongs to something else | A `DNSRecordSet` with the server's name exists and is not this server's, for example one created by hand. Rename or delete it. |
| Pending: zone content is being published | A hosted zone is being sent to its zone manager. Wait. |
| Pending: could not read existing records: `<error>` | The provider read failed. Nothing is changed until it succeeds. |
| Pending: provider not accepting changes since `<time>` | The provider rejects changes or rate limits. The change stays queued and is retried after 5 seconds, then with a doubling wait of up to 5 minutes. A provider that refuses one record holds back only that record. |
| Pending: zone manager not accepting content since `<time>` | The zone manager of a hosted zone did not take the new content. Check its pod and logs. The content is sent again. |
| Pending: zone is paused | The zone is paused. Resume it. |

## Disconnect a zone

In **Admin Settings → DNS zones**, **Disconnect zone** asks what to do with the
records Gameplane owns there:

- **Remove records** deletes them, then disconnects. Records Gameplane did not
  create are left untouched.
- **Keep records** pauses the zone first. The records stay at the provider as
  they are, and Gameplane stops updating them.

For a zone you connected in the dashboard or through the API, Gameplane
deletes its credential Secret once the zone is gone (after the records are
removed, or right away with **Keep records**), so you can connect the same zone
again later without any cleanup. A zone you created yourself with a
`credentialsSecretRef` to your own Secret keeps that Secret. Servers with a
hostname in the zone then show
**Not published: no connected zone**.

You can also pause a zone without disconnecting it. A paused zone gets no
change at all.

## API

The zone routes need the administrator role on the target cluster. Pass the
cluster the same way as for other per-cluster routes. Credential values are
never returned.

| Route | Purpose |
|---|---|
| `GET /dns/zones` | List zones with state, last sync, owned records and whether credentials are set. |
| `POST /dns/zones` | Add a zone to the listed clusters. All or nothing. Refused with 409 when the zone or its Secret name already exists. |
| `GET`, `PATCH`, `DELETE /dns/zones/{name}` | Read, change (TTL, credentials, hosted settings, paused) or disconnect. `DELETE` takes `keep_records=true`. |
| `POST /dns/zones/{name}/test` | Re-run the write test (the dashboard Test button). Returns the zone's current state at once. The check finishes shortly after. |
| `GET`, `POST /dns/zones/{name}/records` | List records, or add one to a hosted zone. |
| `PUT`, `DELETE /dns/zones/{name}/records/{id}` | Change or delete a hosted record. A server-owned record returns 403 `owned_by_gameplane`. |
| `POST /dns/zones/{name}/import` | Import a zone file once into a hosted zone. |

Every zone and record change is written to the audit log with who made it, as
`dns_zone.*` and `dns_record.*` events. The log never holds credential values.
Every `/dns` route returns 404 when the DNS CRDs are missing, or when the panel
has no access to the DNS zones of that cluster. Without the DNS add-on, the panel
has no such access on its own cluster.

## Troubleshooting

Check the layer first:

```sh
kubectl -n gameplane-system get pods -l app.kubernetes.io/component=dns-hub
kubectl -n gameplane-system get pods -l app.kubernetes.io/component=dns-manager
kubectl get dnszones
kubectl -n <game namespace> get dnsrecordsets
kubectl -n <game namespace> get gameserver <name> -o jsonpath='{.status.dns}'
```

| Symptom | Likely cause and fix |
|---|---|
| A server shows nothing under DNS | The server has no hostname, publication is off for it, or the layer is off. Check that the `gameplane-dns` add-on is installed, the hostname, and **Publish to DNS**. |
| Saving a server says publishing the name requires `dns:publish` | The user's role lacks the permission for that zone. See [Who may publish a name](#who-may-publish-a-name). |
| A zone is **Manager unreachable** | The manager pod is down or the mTLS link fails. Check the pod and its logs. Nothing is deleted while a manager is down. Changes queue and apply when it returns. |
| A zone is **Credentials rejected** or **No write permission** | Check the token or key against [the provider's list](#credentials-per-provider). |
| A zone is **Zone not found** | The credentials work, but the account has no zone of that name. Check the name, and for Hetzner that the zone is in primary mode. |
| A secondary does not get the zone | Check that it reaches port 53 on `gameplane-dns-zone-dns`, that its address is inside a listed `/32`, and that its TSIG key matches the Secret. Refusals are in the zone manager log. |
| Records are Pending for a long time | See **Pending** in the reasons above. A rate limited provider backs off up to 5 minutes between tries. |

## Not covered

- DNSSEC signing of hosted zones.
- Provisioning routes at a gateway or router. Use `publicMappings` for the
  address and port the edge exposes.
