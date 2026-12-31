# Standalone panel

Run the dashboard and API on a host that has no Kubernetes installation. Remote
game clusters run their own operator and game server agents. The central host is
never registered as a `local` cluster and cannot host games itself.

The default Helm install remains a combined panel and operator installation.
Standalone mode is an explicit choice for a fresh central panel; this guide
does not migrate an existing installation's Kubernetes Secrets or Cluster CRs
into SQL storage.

In standalone mode the API is the only process that talks to remote clusters.
The Compose profile stores its database and encryption key in separate volumes.

```mermaid
flowchart LR
    browser["Browser over HTTPS reverse proxy"] --> web["web (nginx, HTTPS on 127.0.0.1:8443)"]
    web -- "mTLS :8443" --> api["gameplane-api (one replica)"]
    api --> db[("panel-data: /data/gameplane.db")]
    api --> key[("panel-keys: /keys/panel.key")]
    api -- "Direct Kubernetes API" --> k8s["Registered cluster Kubernetes API"]
    api -- "mTLS gateway" --> gw["Registered cluster gateway"]
    pki["pki"] -- "certificates in panel-pki" --> web
    pki --> api
```

## Docker Compose

Install Git and Docker with the Compose plugin. Use a release or commit that
contains standalone support; replace `<ref>` below with that tag or commit.
The Compose file builds the API and web images from the same checkout.

Before starting the panel, set `GAMEPLANE_REMOTE_ALLOWED_CIDRS` to the destination
networks for your Kubernetes APIs and agent gateways, for example
`export GAMEPLANE_REMOTE_ALLOWED_CIDRS=10.20.0.0/16,10.30.0.0/16`. Without this
restriction, registration can reach permitted public and private addresses
accessible from the panel host. A registration administrator can therefore
direct requests into private networks. Verified TLS and blocked unsafe address
classes do not isolate unrelated private services; use narrow destination CIDRs
and host/network firewall rules. See [connection policy](#install-and-register-remote-game-clusters).

Run the commands from the repository root:

```sh
git clone https://github.com/GameplanePanel/Gameplane.git
cd Gameplane
git checkout <ref>
docker compose -f deploy/standalone/compose.yaml up -d --build
docker compose -f deploy/standalone/compose.yaml logs gameplane-api
```

Three services run: `gameplane-api`, `web`, and `pki`, which creates the panel's
own certificate authority and renews the certificates of the other two. A fourth,
`pki-init`, runs once at the start and stops. None needs a host Kubernetes
installation or Docker socket mount, and `pki` has no network at all. The API is
reachable only through the Compose network, over mTLS from the web service.

The dashboard serves HTTPS on `127.0.0.1:8443` of the host. Set `GAMEPLANE_PORT`
to change that port. Locally, open `https://localhost:8443`; your browser warns
once, because the certificate comes from the panel's own authority. For remote
access, put a [reverse proxy](#reverse-proxy) in front.

### Reverse proxy

The proxy holds your public certificate and must forward WebSocket upgrades and
streaming responses. It reaches the panel over HTTPS. Give it the panel's
authority, so that it can verify the certificate:

```sh
docker compose -f deploy/standalone/compose.yaml exec -T web \
  cat /pki/gameplane-pki-web/ca.crt > gameplane-ca.crt
```

The authority stays the same until you delete the volume `panel-pki`. For Caddy
2.8 or newer:

```caddyfile
panel.example.org {
	reverse_proxy https://localhost:8443 {
		transport http {
			tls_trust_pool file /etc/caddy/gameplane-ca.crt
		}
	}
}
```

For nginx, inside the `server` block of your host name:

```nginx
location / {
    proxy_pass https://localhost:8443;
    proxy_ssl_trusted_certificate /etc/nginx/gameplane-ca.crt;
    proxy_ssl_verify on;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto https;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $http_connection;
    proxy_buffering off;
    proxy_read_timeout 1h;
    client_max_body_size 0;
}
```

For Traefik, in a dynamic configuration file:

```yaml
http:
  serversTransports:
    gameplane:
      serverName: localhost
      rootCAs: [/etc/traefik/gameplane-ca.crt]
  services:
    gameplane:
      loadBalancer:
        serversTransport: gameplane
        servers:
          - url: https://127.0.0.1:8443
```

Traefik also cuts off uploads that take longer than 60 seconds. Lift that in its
static configuration, for the entry point your browsers use (here `websecure`):

```yaml
entryPoints:
  websecure:
    transport:
      respondingTimeouts:
        readTimeout: 0
```

A proxy that runs in a container of its own cannot reach `127.0.0.1` of the
host. Run it with host networking, or attach it to the Compose network and use
the address `https://web:8443`.

**Upgrading from a version that served `http://127.0.0.1:8080`:** the port and the
scheme changed. Change the address in your proxy to `https://localhost:8443` as
above. If you set `GAMEPLANE_PORT`, that number stays, but it now speaks HTTPS.

Run exactly one `gameplane-api` container. Do not scale it through Compose or
start another API process against the same database, including PostgreSQL.

### Account and server invitations

Use **Users & RBAC → Invite user** to choose a primary panel role and optionally add server assignments. Select **Assigned servers only** (`@assigned-servers-only`) for a user who should receive access entirely through assignments. Choosing a different primary role also requires permission to read and assign that role.

In a server's **Access** tab, **Invite member** looks for an existing username by default. Creating an account requires checking **Create account with Assigned servers only**. API clients must supply `newAccount.role` explicitly. A misspelled username cannot create an account on its own. Preview the impact, then confirm to save the account and the reviewed assignments together. Canceling a preview creates no account and sends no email.

Inviting an existing account requires `users:lookup` or `users:read` and the server invitation permission. Creating a passwordless account also requires `users:invite` or `users:manage`. Inviting with a password requires `users:create` or `users:manage`. Password resets can only replace an existing password.

#### Enabling setup links

Enable local sign-in and configure the same public HTTPS dashboard origin on every API replica. The origin can include a port. Leave out the login path, user information, query and fragment. In Helm, use these values for both standalone and combined deployments.

```yaml
api:
  invitations:
    publicURL: "https://panel.example.org"
    smtpSecretName: "gameplane-invitation-mail"
```

For manual setup links only, omit `smtpSecretName`. For email, create the Secret separately in the release namespace and restart the API after changing it. The chart references only the listed keys. Keep credentials out of Helm values and version control. For a deployment without Helm, use the equivalent environment variables.

| Secret key | API environment variable | Purpose |
| --- | --- | --- |
| Configured separately | `GAMEPLANE_INVITE_PUBLIC_URL` | Public HTTPS origin, equivalent to `api.invitations.publicURL` |
| `host` | `GAMEPLANE_INVITE_SMTP_HOST` | Required relay hostname or IP without port |
| `from` | `GAMEPLANE_INVITE_SMTP_FROM` | Required sender email address |
| `port` | `GAMEPLANE_INVITE_SMTP_PORT` | Port from 1 through 65535, default 587 |
| `tls` | `GAMEPLANE_INVITE_SMTP_TLS` | `starttls` (default) or `implicit` |
| `username`, `password` | `GAMEPLANE_INVITE_SMTP_USERNAME`, `GAMEPLANE_INVITE_SMTP_PASSWORD` | Optional relay credentials. Set both or neither. |

A missing origin or disabled local provider leaves manual invitations pending. An invalid relay configuration disables email delivery. Check API startup warnings. With email configured, enter the recipient's address to send a one-time setup link after confirmation. The inviter never receives the emailed credential. For manual delivery, leave the email blank. An inviter with `users:create` or `users:manage` can copy a setup link and share it privately.

#### Renewal and first sign-in

Links expire after one hour. Use **Account setup** on the account or the originating server to retry a failed delivery or renew an expired link. A replacement invalidates the previous link. Renewal keeps the original delivery method and recipient. The original inviter or a primary administrator must still be allowed to grant the account's current access. Deleting the original inviter leaves the account pending for primary-administrator review.

Activation checks the account, issuer and server assignments again. A suspended account, a replaced server or an extra assignment can prevent setup. Review those changes before renewing. Once the recipient sets a password, they sign in with their username.

### First administrator

Create the first administrator using the same database volume. This Bash example
reads the password without including it in shell history or process arguments:

```sh
read -r -s -p 'Admin password: ' PANEL_PASSWORD
printf '\n'
printf '%s\n' "$PANEL_PASSWORD" | docker compose -f deploy/standalone/compose.yaml \
  exec -T gameplane-api /api bootstrap-admin --username admin --password-stdin
unset PANEL_PASSWORD
```

Use a password of at least 12 characters. Sign in at the dashboard. A new panel
has no clusters; register a remote cluster before using game-server operations.
Authentication, users, roles, settings, and registration remain available before
any remote cluster exists. Administrators can use **Register cluster** on the
Clusters page or the registration API below. The cluster picker selects already
registered clusters. Gateway credentials are configured through the API.

## Storage and recovery

For database outage/loss, key loss, authorization reconciliation and restoring
the panel while games continue running, follow the [panel recovery runbook](panel-recovery.md).
It builds on the storage/key procedures below and describes the CI recovery
drill's measured recovery-point age and recovery time.

The Compose volume `panel-data` contains `/data/gameplane.db`; a separate
`panel-keys` volume contains `/keys/panel.key`. Standalone settings and remote
credentials are stored in SQL; credential values are authenticated-encrypted
using the persistent key. Back up the database and its WAL files after stopping
the services. Back up the key separately, with restricted access and encrypted
backup storage. Both are needed for recovery, but a database backup should not
automatically include the decryption key. Restore generated volumes with
ownership `65532:65532`. Normal `docker compose down` retains both volumes;
`down --volumes` deletes them.

After the per-server access cutover, [refresh the recovery checkpoint](upgrades/per-server-access.md#refresh-the-recovery-checkpoint)
from the trusted panel whenever you change the management key, a stored Secret
or a cluster registration. Keep the matching SQL backup, key and checkpoint
in separate protected storage. Routine cluster health updates do not require
a new checkpoint.

With the supplied Compose project name, Docker names these volumes
`gameplane-panel_panel-data` and `gameplane-panel_panel-keys`. Inspect both before
backing them up, especially if you changed the Compose project name.

The API image seeds a new named volume with a directory writable by its non-root
runtime user. If you replace it with a host bind mount, create that directory with
ownership `65532:65532` yourself. Generated key files use mode `0600`. Restored
keys must be regular files containing exactly 32 raw bytes, owned by the API user
or root, with no access for other users and no group write/execute permissions.
For API-owned keys, group read is accepted only for the API's effective group.
Root-owned provisioned keys may use a supplementary group the API belongs to,
which permits read-only Kubernetes Secret projections. Use a dedicated key-read
group: membership checks cannot prove that no unrelated account shares it.
Extended file access ACLs are rejected
because they can grant extra readers despite safe-looking mode bits. On Linux,
inspect restored keys with `getfacl` and remove extra file grants with
`setfacl -b` before applying the required ownership/mode; key directories should
not have inherited default ACL grants. Key permissions are validated at
startup; creating a replacement key cannot decrypt existing credentials.

For custom deployments, pass `--standalone` or `GAMEPLANE_STANDALONE=true` to the
API. `--panel-key-file` / `GAMEPLANE_PANEL_KEY_FILE` selects the key path (default
`/data/panel.key` for compatibility with earlier custom deployments; the supplied
Compose/Helm profiles use `/keys/panel.key`). A persistent key file is required
even when using PostgreSQL. Run one API replica in
Compose and custom deployments as well as Helm. Independently generated keys
cannot serve multiple API processes against a shared database. A shared key
with `--panel-key-provisioned` prevents independent generation but does not make
multiple replicas supported: standalone operation has only been qualified with
one API process, and the chart accepts `api.postgresHA.enabled` for a combined
install only. Run standalone key storage in Linux containers on a filesystem supporting POSIX ACL
inspection. Native non-Linux key access and uninspectable ACLs fail closed.

### Provision a key outside the database storage

Set `--panel-key-provisioned` / `GAMEPLANE_PANEL_KEY_PROVISIONED=true` to require
an existing key at startup. This mode never generates a missing key. Provision
32 cryptographically random bytes through your secret manager or a protected
file, then mount it read-only. For a Linux Docker host:

```sh
sudo install -d -m 0700 /etc/gameplane/keys
sudo sh -c 'set -C; umask 077; openssl rand 32 > /etc/gameplane/keys/panel.key'
sudo chown 65532:65532 /etc/gameplane/keys/panel.key
export GAMEPLANE_PANEL_KEY_SOURCE_FILE=/etc/gameplane/keys/panel.key
docker compose -f deploy/standalone/compose.yaml \
  -f deploy/standalone/compose.provisioned-key.yaml up -d --build
```

Use the same two Compose files for subsequent commands. File-backed Compose
secrets preserve the host file's ownership and permissions; configure those
before starting the API. Keep this file outside database backup jobs. The API
does not upload keys to a service or put their values in environment variables.
A separately protected key helps with database/backup disclosure; compromise of
the running API or a host that can read both files still exposes credentials.
See [OWASP's key-storage guidance](https://cheatsheetseries.owasp.org/cheatsheets/Cryptographic_Storage_Cheat_Sheet.html#key-storage).

### Move an existing key to separate storage

For installations created before separate key volumes, stop the API and retain
a protected backup of the original `/data/panel.key`. Copy that exact file into
the new key volume as `/keys/panel.key`, preserving ownership and mode `0600`, or
provision it through the read-only file option above. Start using the new path
and verify existing registrations load before removing the old copy from the
database volume and excluding it from future database backups. Do not generate
a new key as a migration step; it cannot decrypt existing records.

### Rotate the master encryption key

Stop every API process that uses this database, then take a database backup and
a separately protected backup of its current key. The offline command accepts
file paths and never prints key material. Database connections come from
`GAMEPLANE_DB_DSN`; the rotation command does not accept `--db-dsn`, so database
passwords need not appear in shell history or process arguments. Supply the old
key path explicitly with `--old-key-file` or `GAMEPLANE_PANEL_KEY_FILE`.
`rotate-panel-key --help` describes the available options without connecting to
the database. For generated keys in the Compose volume, use a new filename:

```sh
docker compose -f deploy/standalone/compose.yaml stop gameplane-api
docker compose -f deploy/standalone/compose.yaml run --rm --no-deps \
  --entrypoint /api gameplane-api rotate-panel-key \
  --old-key-file /keys/panel.key --new-key-file /keys/panel-2026-10.key
export GAMEPLANE_PANEL_KEY_FILE=/keys/panel-2026-10.key
docker compose -f deploy/standalone/compose.yaml up -d --no-build gameplane-api
```

Persist the selected path in your Compose environment configuration before
future restarts. Check login, cluster health and credential-backed operations.
Back up the new key separately. The command retains the old file because older
database backups still require it; retire that key only after its matching
backups have expired under your retention policy.

The new generated key is durably published before one database transaction
re-encrypts all management credentials and activates its identity. A failure
before commit leaves the old database state usable. Keep both files if the
command is interrupted or its result is uncertain, and retry the same old/new
pair; a completed immediately preceding rotation is authenticated and accepted.
Do not create another new key or restore only one half of a database/key backup.
Stale API processes cannot write credentials under the retired key, but stopping
them first is still required for a clean maintenance window.

For a secret manager or read-only Kubernetes Secret, durably provision a new
32-byte key first and mount the old and new keys at separate paths in the offline
maintenance container. Add `--new-key-provisioned` to the command; a missing new
key fails without creating a replacement. Use the same database configuration
as the API (`GAMEPLANE_DB_DRIVER` and `GAMEPLANE_DB_DSN`). After success, update the
API's mounted key/path and restart it. Helm installations use the fenced
procedure below. Changing the mounted key without running the rotation
command cannot decrypt existing records.

#### Rotate a Helm key

Use this procedure on a trusted, already activated panel. An API at zero
replicas can also indicate an unfinished [access cutover](upgrades/per-server-access.md).
Complete any pending cutover first. For a restore, [verify the independently
retained checkpoint](upgrades/per-server-access.md#restore-under-a-fence)
before rotating anything. A checkpoint created from an unverified restore
cannot establish that it is safe to reopen.

Fence ingress and other writers, pause automatic reconciliation and keep
the database running. Select the installed release, namespace and matching
chart version. Clear any previous digest in the maintenance revision so
`--reuse-values` cannot carry it into the restart.

```sh
set -eu
ns=gameplane-system
release=gameplane
chart=charts/gameplane
kubectl -n "$ns" scale deployment/gameplane-api --replicas=0
helm upgrade "$release" "$chart" -n "$ns" --reuse-values --wait \
  --set api.accessMaintenance=true --set-string api.accessResetCheckpoint=
kubectl -n "$ns" get deployment gameplane-api -o json |
  jq -e '.spec.replicas == 0 and .metadata.annotations["gameplane.local/access-reset-protocol"] == "pending"'
kubectl -n "$ns" get pods -l app.kubernetes.io/name=gameplane-api
```

Wait for every API Pod to exit. Use the deployed API binary, database
environment, namespace and exact remote CIDR allowlist in the maintenance
environment. Disable service account token mounting. For [bundled
PostgreSQL](upgrades/per-server-access.md#bundled-postgresql), copy the CA
mount, TLS settings and backup Pod label. Use a private working directory
outside the key and database volumes. Mount the current key read-only for
inspection. Use a primary administrator session on stdin or the
[local recovery credential](upgrades/per-server-access.md#refresh-the-recovery-checkpoint).
Set `ns` and `allowed_cidrs` to the panel's values, using an empty string
when no CIDRs are configured.

```sh
set -eu
umask 077
inspect_access() {
  /api access-reset "$@" --standalone --namespace="$ns" \
    --remote-allowed-cidrs="$allowed_cidrs" --panel-key-file="/keys/$key" \
    < /run/secrets/panel-session
}
key=panel.key  # the current file, which may differ after a previous rotation
inspect_access dry-run > before-inventory.json
jq -e 'all(.scopes[]; .unknown == false)' before-inventory.json
inspect_access checkpoint > before.json
```

Review the registered cluster and namespace identities. Resolve any unknown
inventory before proceeding. Take a matching SQL backup and back up the old
key separately. Retain `before.json` independently. Verify the checkpoint
with the original key after the backup.

```sh
inspect_access verify-recovery --checkpoint-file=before.json > /dev/null
```

For a generated key PVC, give only the rotation Job write access to `/keys`.
Keep the Deployment's user, group and `fsGroupChangePolicy`. Run the following
command once with the current filename and a new filename. For provisioned
keys, mount both Secrets read-only and add `--new-key-provisioned`.

```sh
/api rotate-panel-key --old-key-file=/keys/panel.key --new-key-file=/keys/panel-rotated.key
```

With the new file mounted read-only, repeat the inspection in the same
protected workspace. Rotation preserves the existing access boundary.
There is no second activation.

```sh
key=panel-rotated.key
inspect_access dry-run > after-inventory.json
jq -e --slurpfile old before-inventory.json '.scopes == $old[0].scopes' after-inventory.json
inspect_access checkpoint > after.json
```

Compare the inventories, then take a separate SQL backup and protect the
new key and checkpoint. Keep both recovery sets. Verify the new checkpoint
after the backup. A failed check leaves the panel fenced.

```sh
inspect_access verify-recovery --checkpoint-file=after.json > verified.json
policy=$(jq -er --slurpfile old before.json '
  select(.version == 2 and .boundary == $old[0].boundary and
    .auditId == $old[0].auditId and .auditHash == $old[0].auditHash and
    .policy != $old[0].policy) | .policy | select(test("^[0-9a-f]{64}$"))
' verified.json)
```

Transfer only that verified digest to the Helm operator as `policy`. The
chart checks the format, so
never reuse a prior digest or `fresh`. For a projected Secret, also set
`api.panelKey.existingSecret` and `api.panelKey.secretKey` to the new source
in the same upgrade. Keep the old Secret for retained backups.

```sh
helm upgrade "$release" "$chart" -n "$ns" --reuse-values --wait \
  --set api.accessMaintenance=false --set-string api.panelKey.fileName=panel-rotated.key \
  --set-string "api.accessResetCheckpoint=${policy:?verify the new checkpoint first}"
```

Persist the new filename, key source and digest in the release configuration.
For offline rendering or Argo CD, apply the same two revisions in order.
Confirm the Deployment has one ready API replica, sign in and check registered
cluster health before reopening ingress or resuming synchronization.

## Central panel on Kubernetes

The panel can also run in a Kubernetes cluster without using that cluster for
games or granting the API Kubernetes access. Build the checkout images and set
`registry` and `tag` as shown in the
[source checkout instructions](install.md#install-from-a-source-checkout). The
panel keeps its data in a PostgreSQL database that the chart creates, so install
CloudNativePG first, as in [Database](install.md#bundled-postgresql-database).

```sh
helm upgrade --install gameplane charts/gameplane \
  --namespace gameplane-system --create-namespace \
  --set-string "image.registry=$registry" --set-string "image.tag=$tag" \
  --values charts/gameplane/examples/standalone-panel-values.yaml
```

Use images built from the matching version (set `image.registry` and `image.tag`
for your build). The example enables `api.standalone`, disables `operator.enabled`
and the CRD upgrade hook, and disables ingress until you configure your hostname
and TLS. Expose the web Service through your HTTPS ingress or use a local port
forward (`svc/gameplane-web 8443:443`). Bootstrap the admin with `/api bootstrap-admin` in the API pod as in the
[combined installation guide](install.md#first-time-setup).

`api.standalone=true` skips the CRD apply hook and its RBAC automatically, so
this profile installs no CRDs and needs no `--skip-crds` argument. It
leaves any CRDs already on the cluster in place. It creates no operator,
agent certificates, game namespace, module source, game network policies,
operator monitors, or API Kubernetes RBAC. Its API pod disables service account
token mounting. The example names PostgreSQL with no connection of its own, so
the chart creates the database in the panel's namespace, as it does for a
combined install. Set `api.db.driver=sqlite` for one file on a PVC instead, and
always for a panel that already runs on SQLite. See
[Database](install.md#database). Docker Compose installs stay on SQLite. Generated keys use a separate key PVC with either driver. Do not switch an
existing combined release to these values as a migration procedure.

For an externally managed key, set `api.panelKey.existingSecret` to a Secret in
the release namespace and `api.panelKey.secretKey` to its 32-byte data entry
(default `panel.key`). The chart mounts it read-only at `/keys/panel.key` with
mode `0440` and enables provisioned-key mode. No generated key PVC is created.
For generated keys, `api.panelKey.storage.existingClaim` selects an existing
key-only PVC; `size` and `storageClassName` configure a newly created one.
Apply separate RBAC, encryption-at-rest, and backup policies to the key Secret
or PVC. Do not put key bytes in Helm values, command arguments, or source control.
The standalone pod uses `fsGroupChangePolicy: OnRootMismatch` so normal generated
key PVC remounts do not widen mode `0600` to group-writable `0660`. Start generated
key storage with an empty PVC. When restoring or migrating an existing PVC, first
prepare its mount root with group `65532`, mode `2770` (including setgid), and restore the key as `65532:65532`,
mode `0600`. Storage drivers that independently rewrite file permissions must
preserve this protection; otherwise use the read-only Secret option. The API
rejects a group-writable key instead of silently changing its permissions.

## Install and register remote game clusters

Each target still needs Kubernetes, Gameplane CRDs, an operator, and storage for
games. From the same checkout, install the chart using credentials for the remote
cluster. Use matching component images accessible to that cluster; replace
`<image-registry>` and `<matching-tag>` with the registry and tag for your build:

```sh
helm --kubeconfig remote-admin.yaml upgrade --install gameplane charts/gameplane \
  --namespace gameplane-system --create-namespace \
  --set api.enabled=false --set api.standalone=false --set operator.enabled=true \
  --set image.registry=<image-registry> --set image.tag=<matching-tag>
```

The remote install keeps `operator.enabled=true`, so the chart's `crds.autoApply`
pre-install hook Job applies the Gameplane CRDs. The operator creates agents alongside
game servers. Enable the optional
[private gateway](gateway-install.md) for agent operations such as console,
files, and player management. Without a gateway, Kubernetes resource operations
remain available, but agent-backed operations are unavailable.

The central API must reach each target's Kubernetes API directly. The gateway
does not tunnel Kubernetes traffic. Use a kubeconfig containing credentials and
CA data that are usable from the central host. Grant the credential's identity
[named Namespace reads](gateway-install.md#remote-workload-identity) and
Kubernetes access to the required Gameplane resources, plus the
[streaming](install.md#pod-logs-and-pty-console-permissions) and
[inventory](gateway-install.md#remote-inventory-permissions) permissions for
features you use. Module management needs access to the cluster-scoped
`modules`, `modulesources`, and `gametemplates` resources; bundle uploads also
need ConfigMap access in the operator namespace. Do not use kubeconfigs
whose credentials require local files or interactive credential plugins. Use
the same operator namespace on the targets as the API's `--namespace` setting
(default `gameplane-system`).

Standalone kubeconfigs must use HTTPS with certificate verification. HTTP,
`insecure-skip-tls-verify`, custom kubeconfig proxies, and redirects are rejected;
environment forward proxies are not used for workload connections. Use embedded
CA data for a private CA. Kubernetes API and gateway connections validate every
resolved address at dial time and reject loopback, link-local, cloud metadata,
unspecified, multicast, and address-translation bypasses. Private workload
addresses remain supported.

For tighter network isolation, set `GAMEPLANE_REMOTE_ALLOWED_CIDRS` (or
`--remote-allowed-cidrs`) to comma-separated destination networks, such as
`10.20.0.0/16,10.30.0.0/16`. The Helm equivalent is
`api.remoteAllowedCIDRs: ["10.20.0.0/16", "10.30.0.0/16"]`. This applies to
both Kubernetes API and gateway destinations and cannot override blocked address
classes. DNS names must resolve entirely within the allowed ranges. Restart the
API after changing the policy. Add host or network firewall rules where port-level
or additional service isolation is needed.

Register the target with an authenticated administrator session. In the examples
below, `cookies.txt` is a private cookie jar for that session and `CSRF_TOKEN`
is its `gameplane_csrf` cookie value. `PANEL_URL` is the HTTPS dashboard origin.
The API expects the kubeconfig's YAML text as the JSON string:

```sh
jq -n --rawfile kubeconfig remote-kubeconfig.yaml \
  '{name:"remote-1",displayName:"Remote games",kubeconfig:$kubeconfig}' |
  curl --fail-with-body --cookie cookies.txt \
    --header "X-Gameplane-CSRF: $CSRF_TOKEN" \
    --header 'Content-Type: application/json' \
    --data-binary @- "$PANEL_URL/clusters"
```

The standalone panel saves the registration and credentials in its database;
there is no central `Cluster` CR or Kubernetes Secret to create. It monitors
remote Kubernetes connectivity itself. Selecting that registration routes game
operations to the target, and never falls back to the central host.

Automatic remote observations have bounded memory: version responses are capped
at 64 KiB, other finite Kubernetes responses at 8 MiB after decompression, and
individual JSON watch frames at 1 MiB. User log and interactive streams remain
streaming. Interactive stdin/PTY uses the same destination policy, bounds its
TLS/upgrade handshake to 1 MiB, and caps its error-control stream at 64 KiB.
Standalone notifications use snapshots every five seconds with at
most 1,024 objects per resource type and only run when a notification sink is
enabled. Oversized or incomplete snapshots are ignored; transitions shorter than
the polling interval may be missed.

### Rotate a registered kubeconfig

Create a replacement credential on the remote cluster, then update its existing
registration. This requires central `cluster:replaceKubeconfig` and
`cluster:registrations:read` on that registration (or the broader `cluster:manage`):

```sh
jq -n --rawfile kubeconfig replacement-kubeconfig.yaml '{kubeconfig:$kubeconfig}' |
  curl --fail-with-body --request PUT --cookie cookies.txt \
    --header "X-Gameplane-CSRF: $CSRF_TOKEN" \
    --header 'Content-Type: application/json' \
    --data-binary @- "$PANEL_URL/clusters/remote-1/kubeconfig"
```

A successful request returns 204, preserves the registration identity, gateway
settings and user grants, and reloads the workload client. The API checks the
configuration before storing it; success does not confirm connectivity or remote
RBAC. Verify the cluster is healthy and required operations work before revoking
the old remote credential. Requests already in flight can finish with the old
client. Overlapping rotations return a conflict; reload before retrying. Avoid
deleting and re-registering a cluster just to replace its kubeconfig.

## Grant workload access

The built-in primary panel administrator already covers new registrations.
To delegate access, wait for the registration to connect and open the cluster's
**Roles & Permissions** tab. Choose the whole cluster for inventory, modules and templates,
or select a game namespace for narrower duties. Create or select a role with
the permissions the person needs.

- `cluster:read` for node inventory.
- `modules:read` and `modules:manage` for the catalog, sources, and module installation.
- `templates:read` with `templates:create`, `templates:edit` or `templates:delete` for the corresponding template operations. The historical `templates:write` covers all three. Creation and edits beyond display name, description, categories, icon and accent color also require `templates:admin` on that cluster.
- The server, backup, and other namespace permissions needed for your workloads.

Leave server-role inheritance empty for infrastructure-only work. Inherited
server roles apply to current and future matching servers. Remote roles cannot
include central administration permissions or the built-in admin wildcard.
Choose **Assign role**, select the person, review the affected scope and
confirm the assignment. The current session picks up the change on its next
request. Reload any page that still shows the old permissions. Keep the
bootstrap user's primary role when adding remote access.
See [User access](multicluster-ui.md#user-access) for identity checks.

On **Modules**, select the remote cluster before installing a module or opening
**Manage sources**. Module managers can edit sources there without central
`config:manage` permission. In the cluster's **Configuration** tab, select
the namespace under **Backup destinations** before adding a repository. Those credentials remain in
that cluster's game namespace. Creating a destination requires
`destinations:read` and either `destinations:create` or `destinations:manage`
on that namespace. Switching clusters discards an open destination form.

## Configure remote agent access

For a configured remote gateway, store the central client's dedicated mTLS
credentials through the standalone registration API:

```sh
jq -n --rawfile caCert gateway-ca.crt \
  --rawfile clientCert central-client.crt --rawfile clientKey central-client.key \
  '{url:"https://remote-1-gateway.internal:8443",caCert:$caCert,clientCert:$clientCert,clientKey:$clientKey}' |
  curl --fail-with-body --request PUT --cookie cookies.txt \
    --header "X-Gameplane-CSRF: $CSRF_TOKEN" \
    --header 'Content-Type: application/json' \
    --data-binary @- "$PANEL_URL/clusters/remote-1/gateway"
```

The gateway's `clusterID` must be `remote-1`, and its `peerURI` must match the
client certificate URI SAN. Its server certificate must match the endpoint
hostname. Use a separate trust root from the target's local agent CA. Repeat PUT
to rotate credentials; DELETE on the same endpoint removes gateway access while
retaining the cluster registration. Credential responses do not return private
keys. See [gateway routing and trust](multicluster-agent-gateway.md) for the
network and certificate requirements; that document's central Kubernetes Secret
instructions apply to combined mode, while standalone uses the API above.

## Upgrading

If this is the first upgrade to per-server access, follow the
[fenced upgrade procedure](upgrades/per-server-access.md) first. Run the
reset command against the existing database with the original panel key.
Keep the old and new API services stopped until activation succeeds.
The routine restart below assumes a fresh or already activated database.

Stop the Compose services and back up the database and key separately before upgrading.
From the repository root, check out the new release or commit, then rebuild both
panel images:

```sh
docker compose -f deploy/standalone/compose.yaml stop
# Back up gameplane-panel_panel-data and protect a separate panel-key backup.
git checkout <new-ref>
docker compose -f deploy/standalone/compose.yaml up -d --build
docker compose -f deploy/standalone/compose.yaml logs gameplane-api
```

Keep the same Compose project name, data volume, and selected key. The API applies database
migrations at startup; retain the pre-upgrade backup if you need to restore an
older version. Upgrade remote operators, gateways, and agents to matching
versions using their Helm values. Existing games continue running during a panel
restart; a remote operator upgrade may roll game pods.

For a panel-only Helm release, repeat the installation command with the updated
chart, matching images, and your standalone values file. Keep
`api.replicas=1` and the existing key storage, including when using PostgreSQL.
Helm API deployments use Recreate by default, which accepts a brief panel outage
during rollout. With `api.postgresHA.enabled` the Deployment instead uses
RollingUpdate with `maxUnavailable: 1` and `maxSurge: 0`. Neither mode fences a process on a partitioned node after force
deletion. See [API upgrades and readiness](install.md#api-rollout-and-postgresql-availability)
for the singleton boundary and the separate database readiness probe.

## Troubleshooting

| Symptom | Check |
|---|---|
| Login succeeds but returns to the login page | Use HTTPS for remote access, or `localhost` locally. The session cookie is `Secure`. |
| API cannot write `/data` | Restore volume ownership to `65532:65532`. A host bind mount needs those permissions too. |
| API reports a missing key or credential authentication failure | Restore the original `panel.key` with its database. A new key cannot decrypt existing credentials. |
| Registered cluster is unhealthy | Check the Kubernetes API address from the panel's network, embedded credentials, CA data, and target RBAC. Registration polling runs every 30 seconds. |
| Cluster is healthy, but workloads are empty or return 403 or 404 | Check [named Namespace reads](gateway-install.md#remote-workload-identity) with the registered kubeconfig, then review the person's access for that registration and namespace. |
| Inventory works, but files or RCON do not | Check gateway routing, its cluster ID, certificate hostname, and central client URI SAN. Kubernetes health does not test the gateway. |
| Module uploads fail | Check ConfigMap permissions and the matching operator namespace on the panel and target. |

Standalone system logs come from the container runtime. Use
`docker compose -f deploy/standalone/compose.yaml logs gameplane-api web` for
panel logs and the remote cluster's Kubernetes tools for operator and game logs.
