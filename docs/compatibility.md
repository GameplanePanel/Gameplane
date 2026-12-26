# Version compatibility

What a Gameplane release needs from the cluster around it, which versions CI
actually runs, and which combinations of Gameplane's own parts are supported.
"Tested" means a CI job runs it on every relevant change. "Required" means the
chart or the code refuses anything else. Everything else is expected to work
and is not verified.

The values on this page describe the current chart. When they change, the
source named in the last column changes first.

This page describes what CI is set up to test. What it did test for one release,
with exact versions and the gaps, is in the `qualification-report.md` attached to
that release on GitHub, for releases after v0.6.4.

## Platform

| Dependency | Required | Tested in CI | Source |
| --- | --- | --- | --- |
| Kubernetes | 1.30 or newer, with ValidatingAdmissionPolicy and Pod Security admission | Kind clusters (end-to-end) and Kubernetes 1.36 control-plane binaries (envtest) | `kubeVersion` in `charts/gameplane/Chart.yaml`, `.devcontainer/versions.toml` |
| Pod Security admission level | Restricted, pinned to the policy version `v1.34` by default | The pinned version | `podSecurity.version` |
| Helm | 3.13 or newer | The Helm version pinned for CI and the dev containers | [`install.md`](install.md#prerequisites), `.devcontainer/versions.toml` |
| CPU architecture | amd64 or arm64 | Both. Every release image is a two-platform index. | Release workflow |
| Storage | A default StorageClass with ReadWriteOnce volumes | Kind's local-path provisioner | [`install.md`](install.md#prerequisites) |
| CSI volume snapshots | Optional. Only for the `volume-snapshot` backup strategy. | Not in the default suites | [`operator-operations.md`](operator-operations.md) |
| Network plugin | One that enforces NetworkPolicy, for the isolation the chart renders | Cilium, in the `network-isolation` and `monitoring` buckets. The other suites run on kindnet, which does not enforce NetworkPolicy. | [`networking.md`](networking.md#networkpolicy-isolation-and-migration) |
| Ingress controller | Optional. The chart's annotations and the upload and share-link Ingresses are written for ingress-nginx, which has had no releases or security fixes since March 2026. Traefik 3.8 with its ingress-nginx provider was checked by hand: see [production install](production.md#ingress-controller). | ingress-nginx installs and starts; no traffic is sent through it | `ingress.*` in `values.yaml` |
| Load balancer address pools | Optional. MetalLB or Cilium LB IPAM. | MetalLB | [`networking.md`](networking.md#choosing-a-load-balancer-implementation) |

Controllers that do not read ingress-nginx annotations can route the dashboard,
but the annotations (body size, timeouts, rate limits, access-log suppression for
share links) have no effect on them. Set the equivalents yourself.

## Database

| Driver | Status | Tested in CI | API replicas |
| --- | --- | --- | --- |
| SQLite (default) | Production-tested | API tests and end-to-end suites using the default database | Exactly 1 |
| PostgreSQL | Experimental | PostgreSQL 18 in API, auth, roles, RBAC, availability, PITR, upgrade and HA suites. Separate bundled database coverage includes a PostgreSQL 17 to 18 upgrade. | 1, or 2 and more with `api.postgresHA.enabled` on a combined install |

The release API image contains both drivers. The exact conditions for more
than one API replica are in
[API rollout and PostgreSQL availability](install.md#api-rollout-and-postgresql-availability).
A standalone panel always runs one API process.

## Gameplane components with each other

One release is one set: the chart, its images, the CRDs and the database
schema carry the same version, and the chart's `appVersion` pins the images.

| Combination | Supported |
| --- | --- |
| Chart, operator, API, web and agent of the same release | Yes. This is the only combination CI runs. |
| A GameTemplate that pins an older agent image | Works for existing features. Newer features that need agent support (for example per-server disk usage) stay unavailable until the pin is updated. |
| Central panel and remote operators, gateways and agents | Keep them on the same release: upgrade the remote operators, gateways and agents to the version of the panel. See [standalone upgrades](standalone-panel.md#upgrading). |
| CRDs older than the operator | Not supported. The chart's pre-upgrade hook applies the CRDs. If you manage CRDs yourself, apply them before the operator starts. See [Helm CRD caveat](install.md#helm-crd-caveat). |
| Database schema newer than the API (a downgrade) | Not supported. Migrations only move forward. The API refuses to start when `schema_migrations` records a migration its binary does not ship (binaries from this release on). Restore a database backup taken before the upgrade. `--allow-newer-schema` (`GAMEPLANE_ALLOW_NEWER_SCHEMA=true`) starts the API anyway for an emergency rollback; the older API then runs against a schema it does not understand. See [API database migrations](../api/internal/db/migrations/README.md#newer-schemas-downgrades). |
| Official modules and the chart | The default OCI module source serves the module versions published for this release line. A module can set `gameplaneMinVersion`, and an older operator refuses to install it. |

CRDs are served as `gameplane.local/v1alpha1`. A field can still change
between releases while the project is before v1. Breaking changes are marked
`Breaking:` in the [changelog](../CHANGELOG.md).

## Upgrades

| Path | Status |
| --- | --- |
| From the previous published release to the current one | Tested end to end with a populated SQLite database and a running server: on arm64 in CI, and on amd64 with the published artifacts before a release goes out. |
| Skipping one or more releases | Only one jump is tested: from v0.3.0 straight to the current build, on amd64 with SQLite. Upgrade one release at a time. |
| A PostgreSQL install from a previous release | Tested end to end on amd64, from the previous published release with a populated database |
| Downgrade or `helm rollback` across a schema change | Not supported. The API refuses a newer schema unless `--allow-newer-schema` is set (see the row above). |

Details: [what upgrades are tested](install.md#what-upgrades-are-tested).

## Images the operator starts

| Image | Default | Value |
| --- | --- | --- |
| Backup, restore and prune workers | `restic/restic:0.19.1` | `operator.resticImage` |
| Config initializer | `busybox:1.38.0` | `operator.configInitImage` |
| CRD apply hook | `registry.k8s.io/kubectl:v1.36.3` | `crds.autoApply.image` |

A replacement restic image must provide the restic CLI with
`snapshots --retry-lock`. Mirror these three for air-gapped installs.

## Tools for building and authoring

| Tool | Version | Used for |
| --- | --- | --- |
| Go | 1.27 | Every Go module |
| Node.js | 24 | Dashboard and website |
| oras | 1.2 or newer | Pushing module bundles |
| kind | The release pinned in `.devcontainer/versions.toml` | Local and CI clusters |

`.devcontainer/versions.toml` is the single place these are pinned. See
[`contributing.md`](contributing.md) and [`dependencies.md`](dependencies.md).
