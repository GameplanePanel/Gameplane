# Production install

One path from an empty cluster to a panel you can run for other people: what to
decide, which values to set, how to check the result, and how to keep it
running. Each step gives the short version and links to the page with the
detail.

Other starting points:

- One machine at home: [homelab install](homelab.md).
- Servers for people who do not trust each other: do this page, then
  [hardened multi-tenant hosting](hardened-multi-tenant.md).
- Delivery by GitOps: use the values on this page with [Argo CD](argocd.md) or
  [Flux](flux.md).
- A panel outside the clusters it manages: [standalone panel](standalone-panel.md).

Gameplane is before v1. Read [what is not proven yet](#what-is-not-proven-yet)
before you promise anything to users.

## Decide first

| Question | Start with | Choose something else when |
| --- | --- | --- |
| How many nodes? | Three or more workers, so that one can fail | You accept that one failed node stops everything until you restore |
| Which database? | The default: PostgreSQL with three copies, created by the chart and run by CloudNativePG | You already run a PostgreSQL server, or you want SQLite, which ties the panel to one volume. See [step 3](#3-choose-the-database) |
| Which storage for worlds? | A StorageClass whose volumes can attach to another node | You only have node-local disks. Then a lost node means restoring from backup |
| Where do backups go? | A restic repository on other hardware, better in another place | Never the same storage as the worlds |
| How do players connect? | `LoadBalancer` with an address pool, or `NodePort` | You cannot open ports. See [networking](networking.md) and [tunnels](tunnels.md) |
| Who signs in? | OIDC, plus one local administrator for emergencies | A small team can use local accounts only. See [OIDC setup](oidc.md) |

Decide on the database before you open the panel. Gameplane has no tool that
moves users, roles and audit history from SQLite to PostgreSQL, so a panel that
switches starts with an empty database. Game servers are not affected.

**Size it.** The panel itself is small: with one replica of each part it
reserves about 0.2 CPU cores and 200 MiB, and each of the three database copies
0.1 cores and 128 MiB. The games decide the rest. Work out the
node count with [a first estimate](sizing.md#a-first-estimate) and keep room for
the largest server to start on another node. In a benchmark with chart defaults
v0.6.4 kept up with 100 running servers and fell behind at 250. The next release
keeps up with 500, and with 1000 if you raise the limits of the operator and the
API. Read [scalability](scalability.md) if you plan for more than 500.

## 1. Prepare the cluster

- **Kubernetes 1.30 or newer** with ValidatingAdmissionPolicy and Pod Security
  admission. [Version compatibility](compatibility.md) lists what CI runs.
- **Helm 3.13 or newer** and `kubectl` on your machine.
- **A network plugin that enforces NetworkPolicy**, for example Cilium or
  Calico. Without one the chart's isolation rules exist but block nothing. On
  Cilium, a game gateway or backup repository inside the cluster needs
  [two settings](networking.md#cilium).
- **A StorageClass** with ReadWriteOnce volumes.
- **IPv6 available in the node's kernel**, even if you do not use it. The
  dashboard's web server listens on both address families and does not start on a
  node booted with `ipv6.disable=1`.
- **metrics-server**, if you want CPU and memory use on the Cluster page.
- **Outbound access** to `ghcr.io` (Gameplane), `registry.k8s.io` (the CRD job),
  Docker Hub (`busybox` and `restic`) and the registries of the game images. To
  mirror them, see
  [images the operator starts](compatibility.md#images-the-operator-starts).

Find your cluster's Pod network range now. You need it in step 4. Many clusters
show each node's part of it:

```sh
kubectl get nodes -o jsonpath='{.items[*].spec.podCIDR}'
```

If this prints nothing, look in your network plugin's settings.

Create the panel's namespace, because some steps below put Secrets in it before
the install:

```sh
kubectl create namespace gameplane-system
```

For separate management and game nodes, resource bounds and quotas, label and
taint the nodes, save the
[example placement profile](../charts/gameplane/values-production.example.yaml)
as `values-placement.yaml` and add it to the commands in step 5. Without it
nothing can start on the tainted nodes.
Its limits are examples: a game that needs more than 8 GiB is refused until you
raise them. See [management workers](production-placement.md#management-workers).

## 2. Set up HTTPS

The dashboard works only over HTTPS, because the session cookie is marked
`Secure`. You need an ingress controller and a certificate.

### Ingress controller

The chart's annotations (upload size, long-lived connections, rate limits, no
access log for share links) are written for ingress-nginx. CI installs that
controller but does not test the annotations through it. The Kubernetes project
[retired ingress-nginx in March 2026](https://www.kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/).
It gets no more releases and no more security fixes, so do not put a new
internet-facing panel behind it.

[Traefik](https://doc.traefik.io/traefik/reference/install-configuration/providers/kubernetes/kubernetes-ingress-nginx/)
can read the same annotations, so the chart needs no changes:

```yaml
# traefik-values.yaml
providers:
  kubernetesIngressNGINX:
    enabled: true
service:
  spec:
    externalTrafficPolicy: Local
deployment:
  replicas: 2
podDisruptionBudget: { enabled: true, maxUnavailable: 1 }
topologySpreadConstraints:
  - maxSkew: 1
    topologyKey: kubernetes.io/hostname
    whenUnsatisfiable: DoNotSchedule
    nodeTaintsPolicy: Honor
    labelSelector:
      matchLabels: { app.kubernetes.io/name: traefik }
```

```sh
helm upgrade --install traefik traefik \
  --repo https://traefik.github.io/charts \
  --namespace traefik --create-namespace \
  -f traefik-values.yaml

kubectl apply -f - <<'EOF'
apiVersion: networking.k8s.io/v1
kind: IngressClass
metadata:
  name: nginx
spec:
  controller: k8s.io/ingress-nginx
EOF
```

This was checked by hand in December 2026 with Traefik 3.8.2 and Gameplane
v0.6.4: sign-in, visitor addresses, the raised body limit on the file upload
route, the 512 MB limit on other routes, the request rate limit, and share links
staying out of the access log. CI does not cover it. Later versions serve the
dashboard to the controller over HTTPS
(`nginx.ingress.kubernetes.io/backend-protocol: HTTPS`). Traefik lists that
annotation as supported; this step has not been checked by hand yet.

`externalTrafficPolicy: Local` keeps the visitor's address. Without it, visitors
can appear under the address of one of your nodes, and then they share one
sign-in limit and look the same in the audit log. With `Local`, only nodes that
run a controller Pod accept traffic, so the values run two on different nodes.

With another controller, set the equivalents of those annotations yourself, and
tell it that the dashboard speaks
[HTTPS](networking.md#https-between-the-ingress-controller-and-the-dashboard). See
`ingress.*` in the [values reference](install.md#values-reference).

### Certificate

With [cert-manager](https://cert-manager.io/docs/installation/):

```sh
helm upgrade --install cert-manager oci://quay.io/jetstack/charts/cert-manager \
  --namespace cert-manager --create-namespace \
  --set crds.enabled=true --wait

kubectl apply -f - <<'EOF'
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: letsencrypt
spec:
  acme:
    server: https://acme-v02.api.letsencrypt.org/directory
    email: ops@example.com
    privateKeySecretRef:
      name: letsencrypt-account
    solvers:
      - http01:
          ingress:
            ingressClassName: nginx
EOF
```

Replace the email address. Point the panel's DNS name at the ingress controller
before you install, because Let's Encrypt checks it over port 80.

With your own certificate instead, create the TLS Secret `gameplane-tls` in
`gameplane-system` and leave out the issuer annotation in step 4.

## 3. Choose the database

**The bundled PostgreSQL database** is the default. The chart creates three
copies, each on its own node when you have three, and a change counts only when
two of them have it. When a node fails, another copy takes over. Install
CloudNativePG, which runs the copies, once per cluster:

```sh
helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version 0.30.0 \
  --namespace cnpg-system --create-namespace --wait
```

Give the volumes a StorageClass in step 4 if the cluster's default is not the
one you want. Node-local disks are fine here, because each copy has its own.
The daily backup stays in the cluster until you name an S3 Secret: do that, see
[what is backed up, and where](panel-recovery.md#what-is-backed-up-and-where).
All settings are in [Database](install.md#bundled-postgresql-database).

**SQLite** needs nothing here; set `api.db.driver: sqlite` in step 4. The
database lives on the volume `gameplane-api-data`. The API is one Pod, so the
panel is briefly away during upgrades and while that Pod moves. Games keep
running. If the volume is node-local, the panel cannot move at all when its node
fails.

**Your own PostgreSQL server** is the third choice. High availability, backups
and failover are then up to that server. Set `api.db.driver: postgres` and put
the whole connection string in a Secret:

```sh
kubectl -n gameplane-system create secret generic gameplane-postgres \
  --from-literal=dsn="$GAMEPLANE_DSN"
```

`GAMEPLANE_DSN` looks like
`postgres://gameplane:<password>@db.example.com:5432/gameplane?sslmode=verify-full`.
Keep `sslmode=verify-full`. With `require` the connection is encrypted, but
nothing checks that it goes to your server. If the server's certificate comes
from a private CA, give the API that CA too:

```sh
kubectl -n gameplane-system create configmap gameplane-trusted-ca \
  --from-file=ca.crt=./ca.crt
```

```yaml
# values-postgres.yaml
api:
  trustedCA:
    configMapName: gameplane-trusted-ca   # only for a private CA
  db:
    driver: postgres
    existingSecret: gameplane-postgres
    secretKey: dsn
```

A connection pooler in between must accept long transactions. See
[active-active API state](panel-recovery.md#active-active-api-state).

## 4. Write the values file

Keep this file in version control. Every upgrade and every recovery needs it.
Put passwords in Kubernetes Secrets, never in here.

```yaml
# values-production.yaml
ingress:
  className: nginx
  host: panel.example.com
  annotations:
    cert-manager.io/cluster-issuer: letsencrypt

operator:
  replicas: 2
  pdb: { enabled: true, maxUnavailable: 1 }
  topologySpreadConstraints:
    - maxSkew: 1
      topologyKey: kubernetes.io/hostname
      whenUnsatisfiable: DoNotSchedule
      nodeTaintsPolicy: Honor           # ignore nodes these Pods cannot use
      labelSelector:
        matchLabels: { app.kubernetes.io/name: gameplane-operator }
  gameDataStorage:
    storageClassName: fast-replicated   # worlds of new servers

web:
  replicas: 2
  pdb: { enabled: true, maxUnavailable: 1 }
  topologySpreadConstraints:
    - maxSkew: 1
      topologyKey: kubernetes.io/hostname
      whenUnsatisfiable: DoNotSchedule
      nodeTaintsPolicy: Honor           # ignore nodes these Pods cannot use
      labelSelector:
        matchLabels: { app.kubernetes.io/name: gameplane-web }

api:
  db:
    driver: postgres                    # written down, so no render has to guess
    bundled:
      storage:                          # per copy
        storageClassName: fast-local
      backup:
        s3:
          existingSecret: gameplane-db-s3 # see step 3
  trustedProxies: "10.244.0.0/16"       # your Pod network range
  audit:
    stdout: true
```

Change the host name, both StorageClass names and the Pod network range. Then
go through this list:

| Value | Why |
| --- | --- |
| `operator.replicas`, `web.replicas` | Two copies on different nodes survive one failed node. One operator works at a time and the other takes over. |
| `api.replicas` | Leave it at 1. More needs PostgreSQL and [a second step](#two-api-replicas). |
| `api.trustedProxies` | Which addresses may tell the API who the visitor is. The default trusts every private range. If a load balancer in front changes addresses, add its range. See [client IP extraction](security.md#client-ip-extraction-from-forwarded-headers). |
| `api.audit.stdout` | Copies the audit log to the Pod's output so your log system keeps it. A webhook, syslog or S3 target works too. See [audit log](install.md#audit-log). |
| `api.audit.retentionDays` | The default, 0, keeps every event forever. Set a number if your rules require deletion. |
| `api.oidc.*` | Single sign-on. You can also set it up in the dashboard later. See [OIDC setup](oidc.md). |
| `api.telemetry.enabled` | Nothing is sent until an administrator agrees in the dashboard. `false` turns it off for good. |
| `networkPolicies.apiServerCIDRs` | Set it when you render offline (Argo CD, `helm template`) and the Kubernetes API has a public address. |
| `operator.addressManager` | `metallb` or `cilium`, if servers should ask for an address from a pool. |

These defaults are already right for production, so leave them alone:
`podSecurity.enforceRestricted`, `networkPolicies.enabled`, and the signature
checks for modules and themes.

## 5. Install

Pick a version from the
[releases](https://github.com/GameplanePanel/Gameplane/releases). Download its
list of image digests, so that a changed tag can never change what you run, and
check the chart's signature with
[cosign](https://docs.sigstore.dev/cosign/system_config/installation/):

```sh
VERSION=0.6.4
curl -fsSLO "https://github.com/GameplanePanel/Gameplane/releases/download/v$VERSION/image-digests.yaml"
curl -fsSLo gameplane-cosign.pub \
  "https://raw.githubusercontent.com/GameplanePanel/Gameplane/v$VERSION/signing/cosign.pub"
cosign verify --key gameplane-cosign.pub \
  "ghcr.io/gameplanepanel/charts/gameplane:$VERSION"
```

For a new installation, read what will be created, then install. The
`fresh` value in the offline render applies only to an empty database.
For an existing panel use the [upgrade procedure](#upgrades).

```sh
helm template gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version "$VERSION" --namespace gameplane-system \
  --set-string api.accessResetCheckpoint=fresh \
  -f values-production.yaml -f image-digests.yaml > rendered.yaml

helm upgrade --install gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version "$VERSION" --namespace gameplane-system --create-namespace \
  -f values-production.yaml -f image-digests.yaml \
  --wait --timeout 10m
```

Add your optional files to both commands, here and in every later upgrade:

- With PostgreSQL: `-f values-postgres.yaml`.
- With separate management and game nodes: `-f values-placement.yaml`, placed
  before `-f values-production.yaml` so that your own values win.

Then create the first administrator. The password needs at least 12 characters:

```sh
printf '%s' "$ADMIN_PASSWORD" | kubectl -n gameplane-system exec -i deploy/gameplane-api -- \
  /api bootstrap-admin --username admin --password-stdin
```

Keep this account for emergencies, even when everyone else uses OIDC. Sign in at
`https://panel.example.com` and set **Admin Settings → General → External URL**
to that address. Sign-in providers do not work without it.

### Two API replicas

This needs PostgreSQL and two eligible nodes. The chart refuses to do it in one
step. First install or upgrade with one API replica as above and wait until that
is finished. Then add this file and run the same command again:

```yaml
# values-api-ha.yaml
api:
  replicas: 2
  postgresHA:
    enabled: true
```

Include it in every later upgrade. Details, and how to go back:
[API rollout and PostgreSQL availability](install.md#api-rollout-and-postgresql-availability).

## 6. Turn on monitoring

Do this before the first real server, so you see problems before players do. The
two files come from this repository:

```sh
BASE="https://raw.githubusercontent.com/GameplanePanel/Gameplane/master/docs/examples/monitoring"
curl -fsSLO "$BASE/kube-prometheus-stack-values.yaml"
curl -fsSLo monitoring-values.yaml "$BASE/gameplane-monitoring-values.yaml"

helm upgrade --install monitoring \
  oci://ghcr.io/prometheus-community/charts/kube-prometheus-stack \
  --namespace monitoring --create-namespace \
  -f kube-prometheus-stack-values.yaml
```

Then install the monitoring add-on, with the namespace and version of step 5, and
keep its file for later upgrades:

```sh
helm upgrade --install gameplane-monitoring \
  oci://ghcr.io/gameplanepanel/charts/gameplane-monitoring \
  --version <version> --namespace gameplane-system \
  -f monitoring-values.yaml
```

With your own Prometheus, follow
[complete setup](monitoring.md#complete-setup) instead.

An alert that nobody receives is useless. Set up a receiver in Alertmanager and
send a test alert through it. In Gameplane, add a
[notification channel](notifications.md) for failed backups and crashed servers.

## 7. Protect the data

For the SQLite and external PostgreSQL setups in this guide, arrange your
own database backups. Complete these steps before the first real server.

1. Add a backup destination on other hardware in the dashboard, and give every
   server a schedule. [Homelab step 5](homelab.md#5-set-up-a-backup) lists the
   credentials for each type of storage.
2. Schedule a [panel database backup](disaster-recovery.md#back-up-the-panel-database).
   For SQLite this stops the API for a moment.
3. Schedule the export of
   [Gameplane objects and Secrets](disaster-recovery.md#before-anything-fails).
4. Store the backup passwords and your values files outside the cluster. Nobody
   can read a repository without its password.
5. Decide how much you may lose and how long recovery may take. Then restore
   once into a second cluster and measure it.

The [disaster recovery runbook](disaster-recovery.md) has the commands for each
kind of loss.

## 8. Check before you open it

- [ ] `kubectl -n gameplane-system get pods -o wide`: everything is ready, and
      the two operator Pods and the two web Pods are on different nodes.
- [ ] The browser shows a valid certificate.
- [ ] You can sign in, and the audit log shows your own address, not that of a
      node or a Pod.
- [ ] A test server starts, and someone outside your network can join it. Its
      console and file manager work.
- [ ] A backup of that server finishes, and restoring it brings the world back.
- [ ] In Prometheus, `up{namespace="gameplane-system"}` is 1 for the API and for
      each operator Pod, and a test alert reached a person.
- [ ] An account with an ordinary role sees and does only what that role allows.
- [ ] After `kubectl drain` on one worker, its servers start elsewhere, or you
      know which ones cannot because their disk is local. Undo it with
      `kubectl uncordon`.

## Upgrades

1. Read the [changelog](../CHANGELOG.md), above all the entries that start with
   `Breaking:`.
2. Go one release at a time. Check the [tested starting versions](install.md#what-upgrades-are-tested)
   for your database and architecture.
3. Back up the panel database, access records and servers. Keep your values
   files and credential backups separate from the data. Verify that you can
   restore them before upgrading.
4. Pick a quiet time. **Running game servers restart once**, because each
   release brings a new version of the agent that runs next to every game. Only
   servers with a pinned agent image can keep running.
5. Download and verify the new `image-digests.yaml`. If your panel still uses
   the old access model, including v0.6.2 and v0.6.4, follow the
   [fenced cutover](upgrades/per-server-access.md) through activation and
   verification. Keep the API at zero during maintenance. For an already
   activated, running panel use the [routine Helm upgrade](install.md#upgrading).
   In both cases preserve all values files, including `values-postgres.yaml`
   and `values-api-ha.yaml` where used, in each Helm operation. The chart's
   hook updates the CRDs before the operator.
6. Go through the first six points of the checklist again.

Use `-f` with your files, not `--reuse-values`. That option skips the defaults
of settings that the new release adds. More: [upgrading](install.md#upgrading)
and [what is tested](compatibility.md#upgrades).

## Not in v0.6.4 yet

These changes are merged and arrive with the next release. Until then, v0.6.4
behaves differently from the linked pages:

| Change | In v0.6.4 |
| --- | --- |
| Alerts such as `GameplaneAPIDown`, `GameplaneRestoreFailed` and `GameplaneBackupScheduleStale`, and the Overview, API, Game Servers and Backups dashboards | You get the Operator and Workloads dashboards and the alerts listed under [other alerts](monitoring.md#other-alerts). The setup in step 6 works and adds the rest after the upgrade. Until then, watch the panel's address with a check of your own. |
| The panel keeps up with 500 running servers | It falls behind somewhere between 100 and 250, and a larger CPU limit does not help. |
| A new backup repository is prepared by one job at a time | Two first backups that start together can break a new repository. Run one backup by hand and wait for it, then add schedules. |
| Finished backup and restore jobs are deleted after 10 minutes | An old job can keep a deleted server's volume in use. Delete the job by hand. |
| A world uploaded as an archive is restored as the server's own user | The restored server can fail with "permission denied" on storage such as k3s `local-path`. |

## What is not proven yet

- **Upgrades of external PostgreSQL installations** run in CI from v0.6.2 and
  v0.6.4 on amd64. Other starting versions need separate qualification.
- **How many real games a node can run** has not been measured. The figures in
  [scalability](scalability.md) use simulated games and describe the panel only.
  Test your own mix: [qualify your own tier](sizing.md#qualify-your-own-tier).
- **Damaged backup repositories** are not detected. Run
  [`restic check`](disaster-recovery.md#loss-of-the-backup-repository) yourself.
- **Your storage, network plugin and load balancer.** CI uses kind with simple
  local storage. The checklist above is there to find problems with yours.

Steps 2 to 6 of this page were followed on a four-node kind cluster in December
2026 with v0.6.4, with SQLite, then with PostgreSQL and two API replicas. The
certificates came from a local issuer instead of Let's Encrypt, and images were
loaded by tag, not by digest. Joining a game and restoring a backup were not part
of that run. The end-to-end tests and the
[recovery drills](disaster-recovery.md#drills) cover those.
