# Charts of a release

Every release publishes the main chart and one chart per [add-on](addons.md), all at the version of the release. The GitHub release notes end with the install line of each. An add-on must have the same minor version as the main chart, so upgrade them together.

The first release with add-on charts needs a manual step if you used one of those features before: see [upgrading to the split charts](upgrades/split-charts.md).

# Encrypted connections between Gameplane's parts

Version 0.7.2 gives each install one certificate authority and encrypts every connection between Gameplane's own parts with mTLS. `helm upgrade` moves an install by itself and game servers move while they run. Check this list before you upgrade:

| Your install | What to do |
|---|---|
| ingress-nginx, the chart's default | Nothing |
| Traefik, a Gateway or another Ingress controller | Before the upgrade, tell it that the dashboard speaks HTTPS: [networking.md](networking.md#https-between-the-ingress-controller-and-the-dashboard) |
| Docker Compose panel behind a reverse proxy | Point the proxy to `https://127.0.0.1:8443`: [standalone-panel.md](standalone-panel.md#reverse-proxy) |
| Any add-on | Upgrade it right after the main chart. SFTP sign-ins and DNS changes wait until then |
| Your own Prometheus settings | Give the scrape the monitoring certificate: [monitoring.md](monitoring.md#your-own-scrape-settings) |
| A pinned agent image | Move the pin to this release, or those servers stay on the old certificates |
| Argo CD or Flux | Keep the two old agent Secrets until `legacyDependentsTotal` in `gameplane-pki-legacy` is `0`: [argocd.md](argocd.md) |

A later release stops trusting the old certificates and refuses to install while a part still uses one. `kubectl -n gameplane-system get configmap gameplane-pki-legacy -o jsonpath='{.data}'` lists what is left. Renewing and replacing certificates by hand is in [certificates.md](certificates.md).

# PostgreSQL is the default for new installs

**Before you upgrade to 0.7.2 with Argo CD, `helm template` or another render that cannot see the cluster, write `api.db.driver: sqlite` into the values of a panel that never named its database.** Without it the render stops, and the running panel is not touched.

From 0.7.2 a new install stores the panel's data in PostgreSQL with three copies, run by CloudNativePG. **An existing install keeps its database**, and nothing is moved. What to do before the upgrade depends on how you install:

| You install with | Before the upgrade |
| --- | --- |
| `helm upgrade` or Flux, on SQLite | Nothing. Helm sees the SQLite volume and keeps it. Writing `api.db.driver: sqlite` into your values is still wise |
| Argo CD, `helm template` or another render without the cluster, on SQLite | Set `api.db.driver: sqlite`. Without it the render stops and the panel keeps running: [argocd.md](argocd.md#name-the-database) |
| Any way, on a PostgreSQL server of your own | Keep `api.db.driver: postgres` and the connection in your values |

Never set `postgres` on an install that runs on SQLite unless you want to start over: the panel would start on a new, empty database. The SQLite volume stays, and `sqlite` brings the old data back.

A new install without CloudNativePG stops before it creates anything. Install CloudNativePG first, or choose SQLite: [install.md](install.md#database). Before you return to an older chart, read [Going back to an older chart](install.md#going-back-to-an-older-chart).

# v0.4.0 operational changes

## Auxiliary resource requests and management placement (#724)

Agent/config-init (25m CPU, 64Mi), sentinel (25m, 32Mi), tunnel (25m, 64Mi), and
Restic backup/init/restore (100m, 128Mi) now request resources on every install.
These are initial scheduling reservations, not workload capacity estimates.
No new CPU or memory limits are imposed. Existing forget/prune limits remain.

Upgrades change generated Pod templates and can restart game/auxiliary pods or
leave them Pending when capacity is insufficient. Review capacity and schedule
the upgrade accordingly. The four `operator.*Resources` chart values provide
complete overrides; explicit empty objects clear defaults, while null/missing
keys use the defaults even with `--reuse-values`.

Chart-managed pods now accept placement, topology-spread and priority settings,
with optional PDBs for Deployments. API remains a singleton and its PDB uses
`maxUnavailable: 1`; node drains can cause API downtime. Operator replicas greater
than one automatically enable leader election, including upgrades retaining
`leaderElect: false` through `--reuse-values`; that old setting no longer fails
chart rendering. Install notes explain the effective behavior. Disabling
election on a singleton uses Recreate.
See [production placement](production-placement.md) for upgrade controls and a
worker-pool example.
