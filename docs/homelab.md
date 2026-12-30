# Homelab install

The short path for one machine at home: one k3s node, the panel, one game
server, and a backup. It uses the chart defaults and leaves out everything a
homelab does not need. The full reference is [`install.md`](install.md).

If you host servers for people you do not trust, this is not your guide. Use
[hardened multi-tenant hosting](hardened-multi-tenant.md).

## What you need

- One Linux machine, amd64 or arm64, that stays on. The panel and its
  database reserve about 0.3 CPU cores and 320 MiB of memory. The games decide the rest: a
  Minecraft Java server on module defaults may use up to 4 GiB. See
  [sizing](sizing.md).
- A name for the dashboard that resolves to the machine, for example
  `gameplane.home.example`. A line in your router's DNS or in the `hosts` file
  of the computers you use is enough.
- `kubectl` and Helm 3.13 or newer on the machine.

## 1. Install k3s

Gameplane needs Kubernetes 1.30 or newer. A current k3s meets this and brings
a default StorageClass (`local-path`) and NetworkPolicy enforcement.

The chart's ingress settings are written for ingress-nginx, and that is the
controller CI tests. k3s ships Traefik instead, so install k3s without it and
add ingress-nginx:

```sh
curl -sfL https://get.k3s.io | INSTALL_K3S_EXEC="--disable traefik" sh -
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml

helm upgrade --install ingress-nginx ingress-nginx \
  --repo https://kubernetes.github.io/ingress-nginx \
  --namespace ingress-nginx --create-namespace
```

ingress-nginx has had no security fixes since March 2026. That matters most
when the dashboard is open to the internet. Then use Traefik with its
ingress-nginx provider instead, as in the
[production install](production.md#ingress-controller).

Traefik with its normal settings must know the dashboard's certificate first,
or it answers every request with an error: do the step in
[Traefik](networking.md#traefik) before you install or upgrade.

Keeping Traefik with its normal settings also works for the dashboard
(`--set ingress.className=traefik`),
but the chart's nginx annotations for upload size, long-lived connections and
rate limits then do nothing, and CI does not test that setup. Traefik also cuts
off uploads that take longer than 60 seconds. To lift that limit for everything
behind its HTTPS port, apply this with `kubectl`:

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

## 2. Install CloudNativePG

The panel keeps its accounts, settings and audit log in a PostgreSQL database.
The Gameplane chart creates that database, and
[CloudNativePG](https://cloudnative-pg.io) runs it. Install it once:

```sh
helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version 0.30.0 \
  --namespace cnpg-system --create-namespace --wait
```

This installs CloudNativePG 1.31.0, the version the project tests with.

If you prefer a single file and nothing else to run, skip this step and add
`api.db.driver: sqlite` to the values below. The choice is for good for now: a
panel cannot yet move from SQLite to PostgreSQL. See
[Database](install.md#database).

## 3. Install Gameplane

The dashboard must be served over HTTPS, because the session cookie is marked
`Secure` and a browser will not send it over plain HTTP. The quickest
certificate for a home network is a self-signed one:

```sh
kubectl create namespace gameplane-system
openssl req -x509 -newkey rsa:2048 -nodes -days 825 \
  -keyout tls.key -out tls.crt \
  -subj "/CN=gameplane.home.example" \
  -addext "subjectAltName=DNS:gameplane.home.example"
kubectl -n gameplane-system create secret tls gameplane-tls \
  --cert=tls.crt --key=tls.key
```

Your browser will warn about it once. For a real certificate, install
cert-manager and add its issuer annotation under `ingress.annotations`.

Write the values to a file and keep that file. You need it for every upgrade
and for recovery.

```yaml
# values.yaml
ingress:
  host: gameplane.home.example
api:
  db:
    bundled:
      instances: 1 # one copy of the panel database
```

The chart's default is three copies of the panel database, so that it survives
the loss of a machine. With one machine that buys nothing, so this guide uses
one copy. One copy means that **the backups are all you have** when the disk
fails, see [step 5](#5-set-up-a-backup).

```sh
helm upgrade --install gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version <version> \
  --namespace gameplane-system \
  -f values.yaml
kubectl -n gameplane-system rollout status deployment/gameplane-api
```

Replace `<version>` with the release you want. Then create the first
administrator. The password needs at least 12 characters.

```sh
printf '%s' "$ADMIN_PASSWORD" | kubectl -n gameplane-system exec -i deploy/gameplane-api -- \
  /api bootstrap-admin --username admin --password-stdin
```

Open `https://gameplane.home.example` and sign in.

To look at the dashboard without DNS or a certificate, forward a port and open
`https://localhost:8443`. Your browser warns once, because the certificate comes
from the install's own authority:

```sh
kubectl -n gameplane-system port-forward svc/gameplane-web 8443:443
```

## 4. Create a server

1. Open **Modules** and install a game. The default source pulls the official
   modules, so the machine needs internet access.
2. Open **Servers**, choose **Create server**, and pick the game.
3. Choose how players reach it. The default, `ClusterIP`, is reachable only
   inside the cluster, so pick one of these:
   - **NodePort**: the game gets a high port on the machine. The server's
     Overview shows the address and port to give to players.
   - **LoadBalancer**: with k3s's built-in service load balancer the game
     answers on the machine's own address and its normal port. CI does not
     cover this combination. See [networking](networking.md).
   - **A tunnel** (frp, Tailscale or playit) when you cannot open a port on
     your router. See [tunnels](tunnels.md).
4. Start the server. The first start downloads the game's files and can take
   several minutes.

For friends outside your home, forward the server's port on your router to the
machine. Many games use UDP.

Two defaults that surprise people:

- Game containers must run as a non-root user. A few game images only work as
  root and are refused. An administrator can allow an exception per cluster:
  see [server security overrides](security.md#server-security-overrides).
- Game Pods may only download from public addresses on ports 80 and 443. A
  game that fetches files from a server on your own network needs
  `networkPolicies.gameEgress` adjusted. See [networking](networking.md).

## 5. Set up a backup

A world that exists on one disk will be lost one day. Gameplane backs up to a
[restic](https://restic.net) repository, which should be on **another** disk
or machine: a NAS over SFTP, an S3-compatible bucket, or a restic REST server.

1. Add the repository as a backup destination in the dashboard, or create a
   Secret in `gameplane-games` with the keys `repo` (the restic repository
   address) and `password`. An S3-compatible bucket also needs its access key
   in `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` (and `AWS_DEFAULT_REGION`
   if the store asks for one); B2 uses `B2_ACCOUNT_ID` and `B2_ACCOUNT_KEY`,
   Azure `AZURE_ACCOUNT_NAME` and `AZURE_ACCOUNT_KEY`. For a NAS over SFTP (`sftp:user@nas.lan:/path`),
   also give the SSH private key (`ssh-privatekey`, without a passphrase) and
   the NAS's host key (`known_hosts`, for example from
   `ssh-keyscan nas.lan`); Gameplane only connects to a host key listed there.
2. On the server's **Backups** tab, run a backup and add a schedule.
3. Write the repository password down somewhere that is not this machine.
   Nobody can read the repository without it.
4. Restore the backup once into a test server, so you know it works.

Those backups hold your games. The panel database is backed up separately, every
day, to a second volume on the same machine. That helps against a mistake, not
against a dead disk. To also send it to S3-compatible storage, set
`api.db.bundled.backup.s3.existingSecret` as described in
[panel recovery](panel-recovery.md). Without it, copy a backup off the machine
now and then.

Also copy `values.yaml` off the machine. What else to keep, and how to rebuild
after a disk failure, is in the [disaster recovery runbook](disaster-recovery.md).

## 6. Keep it running

- **Upgrade** one release at a time, with your values file:

  ```sh
  helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
    --version <new-version> --namespace gameplane-system -f values.yaml
  ```

  The panel is unavailable for a moment during an upgrade, and running game
  servers restart once because each release brings a new agent. Upgrade when
  nobody is playing.
- **CloudNativePG** is yours to keep up to date. Upgrade it with the command from
  step 2 and the version named in the Gameplane release you run.
- **Usage statistics**: the dashboard asks an administrator before anything is
  sent. `api.telemetry.enabled: false` in `values.yaml` turns it off for good.
  See [telemetry](install.md#telemetry).
- **Save resources**: a server can sleep when nobody plays and wake when a
  player connects. Turn it on in the server's settings.
- **Something is wrong**: start with [troubleshooting](troubleshooting.md).

## What this guide leaves out

Single sign-on ([`oidc.md`](oidc.md)), several clusters
([`multicluster-ui.md`](multicluster-ui.md)), monitoring
([`monitoring.md`](monitoring.md)), three copies of the panel database, a
PostgreSQL server of your own and more than one API replica
([`install.md`](install.md#database)), and a
panel that runs on Docker Compose without Kubernetes on the same host
([`standalone-panel.md`](standalone-panel.md)).
