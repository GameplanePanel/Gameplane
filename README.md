# Gameplane

[![CI](https://github.com/GameplanePanel/Gameplane/actions/workflows/ci.yaml/badge.svg?branch=master)](https://github.com/GameplanePanel/Gameplane/actions/workflows/ci.yaml?query=branch%3Amaster)
[![Latest release](https://img.shields.io/github/v/release/GameplanePanel/Gameplane?sort=semver)](https://github.com/GameplanePanel/Gameplane/releases/latest)
[![Translation status](https://hosted.weblate.org/widget/gameplane/svg-badge.svg)](https://hosted.weblate.org/engage/gameplane/)

A Kubernetes-native game server control panel. Open-source alternative to
[CubeCoders AMP](https://cubecoders.com/AMP) with a K8s backend instead of
Docker — scales from a single-node k3s homelab to multi-node production
clusters without changing the operational model.

The dashboard and API can also run on a host without Kubernetes using
[standalone Docker Compose](docs/standalone-panel.md). Game servers still run
on registered Kubernetes clusters, each with its own operator and agents.

> Status: **pre-v1 release** (`v0.7.0`). The operator, API, agent, and dashboard
> are feature-complete for the v1 scope and stabilized for external testing.
> See [Pre-v1 status & known limitations](#pre-v1-status--limitations) before
> running it for anything you can't afford to lose.

**Website:** <https://gameplane.net/> — features,
docs, and comparisons. Source lives in
[`GameplanePanel/website`](https://github.com/GameplanePanel/website),
mounted here as the `website/` submodule.

## Screenshots

Screenshots are captured against mocked data for consistency and reproducibility; all UI layouts and components reflect the current dashboard.

| | |
|---|---|
| ![Sign-in form with username and password fields, an OIDC sign-in button, the Gameplane logo, and a feature sidebar](docs/img/login.jpg) | ![Create Server wizard step 1 showing the game template grid with icons, names, versions, and descriptions beside a YAML preview panel](docs/img/create-server-template-select.jpg) |
| Login — local account or OIDC | Create server — pick a game template |
| ![Server Events tab listing Kubernetes events for a failed server, from scheduling and image pull to CrashLoopBackOff, with All, Info, and Warnings filters](docs/img/server-detail-events.jpg) | ![Admin Settings General section with instance name, external URL, and default namespace fields beside the settings navigation](docs/img/admin-settings-general.jpg) |
| Server detail — Events (diagnosing a failed start) | Admin Settings — General |
| ![Cluster page showing three node cards with readiness, uptime, pod counts, CPU cores, and CPU and memory usage bars](docs/img/cluster-nodes.jpg) | ![Server Logs tab streaming container output with timestamps, log-level filters, a text filter, and a download button](docs/img/server-detail-logs.jpg) |
| Cluster — nodes at a glance | Server detail — Logs |
| ![Dashboard with running-server, players-online, vCPU, storage, and node tiles, a fleet status bar, cluster resource meters, recent activity, and recent backups](docs/img/dashboard.jpg) | ![Servers page listing every game server with game, status badge, players, and node placement columns beside summary tiles and filters](docs/img/servers-list.jpg) |
| Dashboard — fleet health at a glance | Servers — every game server, one list |
| ![Server detail Overview tab with CPU, memory, and disk usage tiles, recent events, connection host and port, and players online](docs/img/server-overview.jpg) | ![Mods tab registry browser showing a grid of Thunderstore mods for a Valheim server with authors and download counts](docs/img/mods-registry-browse.jpg) |
| Server detail — Overview | Mods — browsing a registry (Thunderstore) |
| ![Live console for a Minecraft server streaming startup, player join, and auto-save lines over WebSocket with Clear, Download, and Fullscreen controls](docs/img/server-console.jpg) | ![Admin Settings Mod registries section showing CurseForge and Steam Workshop configured and Nexus Mods not configured](docs/img/admin-mod-registries.jpg) |
| Console — live output over WebSocket | Admin Settings — Mod registries |

## Pre-v1 Status & Limitations

Gameplane is a **pre-v1 release** (`v0.7.0`). Core workflows — server deployment, live consoles, file management, backups/restores, game modules, multi-cluster management, and RBAC — work end-to-end and are verified by automated unit, integration, upgrade, and end-to-end test suites in CI.

Here are a few items to keep in mind:

- **Multi-cluster access**: Pod stdout/startup logs and PTY attach use the selected Kubernetes API. An [optional private gateway](docs/multicluster-agent-gateway.md), updated operator and UID-aware agents add remote RCON, game log files, files, players, module actions and agent-based mods. The central API still needs direct Kubernetes connectivity. Capture downloads and cleanup require an upgraded gateway and sidecar with persisted file identity. Modpack and ID-list configuration use the selected Kubernetes client.
- **Idle auto-sleep & wake-on-connect**: Sleeping servers require normal game boot time when waking up. Minecraft Java and Terraria support full protocol handshake parsing to hold client connections while waking; other games use packet heuristics where players reconnect once the server is ready.
- **Relay Tunnels**: Integrated `frp`, `Tailscale`, and `playit` relays run in a separate tunnel pod per server. For `playit`, port-forward mappings are managed directly through your playit.gg account.
- **Upgrading from 0.6.x**: a plain `helm upgrade` is refused. Follow [Upgrade to per-server access](docs/upgrades/per-server-access.md) in a maintenance window.
- **Production readiness**: CI tests the upgrade from earlier releases. There is a [disaster recovery runbook](docs/disaster-recovery.md) and a [sizing guide](docs/sizing.md); tested capacity figures for large fleets are still open (see [`docs/roadmap.md`](docs/roadmap.md)).

[`docs/roadmap.md`](docs/roadmap.md) tracks all items leading to a v1 GA release.

## Why Gameplane?

Popular panels like AMP or Pterodactyl work well for single Docker hosts. However, if you want to scale from a single homelab machine running one server to a multi-node cluster hosting dozens of game servers across a community or hosting service, traditional panels force you to change your infrastructure setup.

Gameplane uses standard Kubernetes primitives (CRDs, operators, StatefulSets, PVCs) so the exact same control plane handles everything from single-node k3s installs to large multi-node clusters seamlessly.

Gameplane is compared to Pterodactyl and CubeCoders AMP (both control panels)
and Agones (a Kubernetes operator library). While not direct competitors,
Agones is included as a reference point for teams building on Kubernetes
primitives.

Status: **pre-v1 release** (`v0.7.0`). The operator, API, agent, and dashboard
are feature-complete for the v1 scope and stabilized for external testing.

| Dimension | Gameplane | Pterodactyl | CubeCoders AMP | Agones |
|-----------|-----------|-------------|----------------|--------|
| Deployment/runtime model | Combined Kubernetes install or standalone panel on Docker Compose; game workloads use Kubernetes CRDs and a controller-runtime operator, from k3s to multi-node clusters. (PRE-V1) [G-a](docs/comparison-sources.md#gameplane-row-a) | Self-hosted Panel (PHP, MariaDB/MySQL, Redis; native or Docker image); Wings on each node runs game servers in Docker containers. [P-a](docs/comparison-sources.md#pterodactyl-row-a) | Web-based control panel for Windows and Linux; game servers run natively or in Docker/Podman containers. [C-a](docs/comparison-sources.md#cubecoders-row-a) | Kubernetes-native library extending K8s with GameServer/Fleet CRDs. [A-a](docs/comparison-sources.md#agones-row-a) |
| Scaling & auto-sleep | Opt-in idle auto-sleep with cron wake windows, a manual wake button or wake-on-connect. Minecraft and Terraria joins are protocol-parsed; other games wake on traffic, and UDP games drop the first connection. (optional) [G-b](docs/comparison-sources.md#gameplane-row-b) | Multi-node support with cron-based power scheduling; no dedicated idle/auto-sleep feature. [P-b](docs/comparison-sources.md#pterodactyl-row-b) | Sleep mode that wakes on player join (temporarily disabled for generic templates since 2.8.0.10); multi-server management through a controller (Professional and above). No autoscaling documented. [C-b](docs/comparison-sources.md#cubecoders-row-b) | Fleet autoscaling via buffer, counter/list, schedule/chain, webhook (can scale a Fleet to zero) and Wasm (alpha) policies; no per-server idle/sleep state. [A-b](docs/comparison-sources.md#agones-row-b) |
| Inbound connectivity (NAT traversal, relay) | Optional frp, Tailscale or playit.gg relays in a separate tunnel pod per server, plus optional DNS records (Cloudflare, OVH, Hetzner, RFC 2136 or a hosted zone). Playit mappings are user-managed. (optional; disabled by default) [G-c](docs/comparison-sources.md#gameplane-row-c) | No integrated relay sidecars; manual proxy/port forwarding configuration required. [P-c](docs/comparison-sources.md#pterodactyl-row-c) | AMP 2 has offered optional UPnP port forwarding since 2.3.3 (beta, Windows only). The AMP 3 beta adds public entry nodes that forward ports to servers through WireGuard tunnels. [C-c](docs/comparison-sources.md#cubecoders-row-c) | No relay or NAT traversal features documented. [A-c](docs/comparison-sources.md#agones-row-c) |
| Backup and restore | Scheduled or on-demand restic backups (S3-compatible, B2, Azure Blob, SFTP) or CSI snapshots; one-click restore with a safety backup by default; restic backups download as .tar.gz/.zip and archives can be uploaded to restore. [G-d](docs/comparison-sources.md#gameplane-row-d) | Wings (local, default) or S3-compatible backup drivers; cron scheduling and on-demand backups. [P-d](docs/comparison-sources.md#pterodactyl-row-d) | Built-in manual and scheduled backups with restore, and optional S3-compatible storage; the AMP 3 beta uses per-server snapshots. [C-d](docs/comparison-sources.md#cubecoders-row-d) | not applicable (Agones is a Kubernetes operator library) [A-d](docs/comparison-sources.md#agones-row-d) |
| Access control & authentication | Local argon2id or OIDC (Keycloak, Authentik, Google, Okta, Entra ID) with group-to-role rules; admin, operator, viewer and custom panel roles, bound cluster-wide or per namespace, plus server roles and Blocks on single servers. No built-in 2FA. [G-e](docs/comparison-sources.md#gameplane-row-e) | Per-server subusers with granular permissions, plus root administrators; two-factor by authenticator app or security key, optionally required for admins or all users; passkey sign-in. Single sign-on through WHMCS; no generic OIDC provider documented. [P-e](docs/comparison-sources.md#pterodactyl-row-e) | Role-based access control; two-factor sign-in; OIDC single sign-on in Advanced and Enterprise editions (AMP 3 is announced to include it in all editions). [C-e](docs/comparison-sources.md#cubecoders-row-e) | not applicable (Agones is a Kubernetes operator library) [A-e](docs/comparison-sources.md#agones-row-e) |
| Game template distribution | OCI, git, HTTP, local or upload module sources; cosign verification for OCI (on by default for the official catalog). 35 official templates: 34 games plus Minecraft Proxy. [G-f](docs/comparison-sources.md#gameplane-row-f) | Eggs grouped by tags; community catalog (eggs.pterodactyl.io) importable from the Panel, plus custom eggs. [P-f](docs/comparison-sources.md#pterodactyl-row-f) | Generic-module templates from CubeCoders' public AMPTemplates repository (community contributions by pull request) and other repositories. [C-f](docs/comparison-sources.md#cubecoders-row-f) | not applicable (Agones is a Kubernetes operator library) [A-f](docs/comparison-sources.md#agones-row-f) |
| Multi-tenancy & multi-cluster | Namespace-based tenancy with per-namespace roles (not a sandbox against hostile code); central users across remote clusters (Cluster CRDs or SQL), remote logs and PTY, optional private gateway for agent operations. (gateway optional) [G-g](docs/comparison-sources.md#gameplane-row-g) | One Panel manages many, possibly remote, nodes, with per-server users and subusers; consoles and files connect to each node's Wings. No multi-cluster concept documented. [P-g](docs/comparison-sources.md#pterodactyl-row-g) | Multi-server management via a controller; AMP 2 has no per-user multi-tenancy (staff said it is coming in AMP 3, now in beta). [C-g](docs/comparison-sources.md#cubecoders-row-g) | Multi-cluster allocation via GameServerAllocationPolicy; allocator service with mTLS authentication. [A-g](docs/comparison-sources.md#agones-row-g) |
| Licensing | GNU Affero General Public License v3.0 or later (AGPL-3.0-or-later). [G-h](docs/comparison-sources.md#gameplane-row-h) | MIT License (Panel and Wings). [P-h](docs/comparison-sources.md#pterodactyl-row-h) | Proprietary; per-instance tiers (Standard/Professional/Advanced/Enterprise). [C-h](docs/comparison-sources.md#cubecoders-row-h) | Apache License 2.0. [A-h](docs/comparison-sources.md#agones-row-h) |
| Target operator scope (self-hosted vs. managed SaaS) | Self-hosted only; panel runs on Docker Compose or Kubernetes, while games require Kubernetes (k3s, kubeadm, managed services); no managed SaaS offering. [G-i](docs/comparison-sources.md#gameplane-row-i) | Self-hosted only; requires Linux system capable of running Docker containers. [P-i](docs/comparison-sources.md#pterodactyl-row-i) | Self-installed on user hardware (Windows or Linux); no managed SaaS version. [C-i](docs/comparison-sources.md#cubecoders-row-i) | Self-hosted operator software; runs anywhere Kubernetes can run. [A-i](docs/comparison-sources.md#agones-row-i) |

## Features

Gameplane runs game servers as Kubernetes resources and manages them from one dashboard. Operators can create, start, stop, restart, clone, and delete servers, use a live console, edit files in the browser, and view players with kicks and bans where the game supports them. Mods install from 10 registries (plus FTB modpacks), restic backups go to S3-compatible, Backblaze B2, Azure Blob or sftp storage with one-click restore, and the catalog ships 34 OCI game modules. Networking covers optional relay tunnels (frp, Tailscale, playit.gg), optional [DNS publishing](docs/dns.md) of a server's address and SRV records to Cloudflare, OVH, Hetzner, an RFC 2136 server or a zone Gameplane hosts, and idle auto-sleep with wake-on-connect, while multi-cluster registration, OIDC SSO, role-based access (panel roles plus [server roles](docs/security.md#per-server-access) on single servers), and audit logging round out the platform. Notifications are available, and usage telemetry (daily counts; extended reports add a random install ID and its public key) is on by default for new installs and can be turned off in the Telemetry settings.

See [FEATURES.md](FEATURES.md) for the full catalog with maturity and defaults.

## Mod Management

Gameplane supports two distinct mod installation models, depending on how the game handles mods:

- **File-Drop**: The sidecar agent downloads mod files directly into dedicated plugin/mod volumes (e.g., Minecraft `mods/`/`plugins/` or Valheim BepInEx `plugins/`). All downloads are validated through `netguard` SSRF protection.
- **Mods-by-ID**: For games where the server binary fetches mods on launch (such as ARK's CurseForge `-mods=` flag, Project Zomboid, or Steam Workshop IDs), Gameplane projects selected mod IDs directly into launch environment variables.

### Supported Registries

Gameplane integrates with **11 registries** (FTB for modpacks only): Modrinth, CurseForge, Thunderstore, Hangar, Factorio Mod Portal, Steam Workshop, SpigotMC, GitHub Releases, uMod, Nexus Mods, and FTB modpacks.

- **No setup required**: Modrinth, Thunderstore, Hangar, Factorio, SpigotMC, GitHub, and uMod work out of the box.
- **API Key required**: CurseForge, Steam Workshop, and Nexus Mods require an API key configured under **Settings → Mod registries**. Combined installations store keys in Kubernetes Secrets; standalone panels encrypt them in the API database.
- **Registry Caveats**: Nexus Mods is browse-only because download links require a premium account and direct requester IP. Factorio downloads require the user's `factorio.com` credentials in the install form.

## Architecture

```mermaid
flowchart TB
  ui["Dashboard UI<br/>React + TypeScript + Vite + HeroUI v3"]
  api["Central API (Go)<br/>auth, RBAC, REST, WebSocket, aggregation"]
  ui -- "HTTPS / WSS" --> api
  subgraph cluster["Each registered cluster (local or remote)"]
    kube["Kubernetes API"]
    op["Operator (Go, controller-runtime)"]
    gs["GameServer Pods + Services + PVCs"]
    jobs["Backup / restore Jobs"]
    sen["Sentinel wake-on-connect Pods"]
    tun["Tunnel relay Pods"]
    gw["Optional agent gateway"]
    agent["Agent sidecars :8090<br/>RCON, logs, files, mods"]
    cap["Capture sidecars :9091<br/>capture downloads, cleanup"]
    op -- "reconciles CRDs" --> kube
    op --> gs
    op --> jobs
    op --> sen
    op --> tun
    gs --- agent
    gw -- mTLS --> agent
    gw -- mTLS --> cap
  end
  api -- "resources, pod logs, PTY attach" --> kube
  api -- "private mTLS (remote clusters)" --> gw
```

In a combined installation, the central API connects directly to agents in its local cluster. Remote agent
operations use the optional gateway, which runs the API image's `gateway`
subcommand and verifies the selected GameServer identity. Direct Kubernetes
connectivity is still required for every registered cluster. Each cluster retains
its own operator and storage; users and authorization stay central. See
[gateway installation](docs/gateway-install.md) and
[remote request routing](docs/multicluster-agent-gateway.md).

A standalone panel has no `local` cluster. It stores remote registrations and
encrypted credentials in SQL and connects to the registered workload clusters.
Back up its database and matching encryption key separately, with restricted
access and encrypted storage for the key backup. Supplied profiles keep the key
at `/keys/panel.key`, outside database storage; `/data/panel.key` remains the
legacy default for custom deployments. See [storage and recovery](docs/standalone-panel.md#storage-and-recovery).

### Components

| Path | Language | Description |
| ---- | -------- | ----------- |
| `agent/` | Go | Sidecar running in each game pod for RCON console, file ops, logs, and metrics. |
| `api/` | Go | Front-end API gateway handling REST endpoints, WebSocket streaming, auth, and RBAC. |
| `api/cmd/gateway.go` | Go | Optional private per-cluster gateway (`gateway` subcommand in the API image); proxies authorized agent and capture operations over mTLS. |
| `operator/` | Go | Kubernetes controller reconciling Gameplane CRDs into K8s workloads and resources. |
| `sentinel/` | Go | Waker daemon listening on game ports while a server is sleeping to trigger wake-on-connect [optional]. |
| `capture-sidecar/` | Go | Submodule (`GameplanePanel/capture-sidecar`): network packet capture sidecar [optional], opt-in per server, needs capture permissions. |
| `tunnel/` | Go | Submodule (`GameplanePanel/tunnel`): relay supervisor pod managing third-party tunnels (`frp`, `Tailscale`, `playit`) [optional]. |
| `web/` | TS + React | Modern dashboard UI built with Vite, TanStack Query, xterm.js, and Monaco Editor. |
| `modules/` | YAML | 34 pre-packaged game templates (Minecraft, Valheim, Terraria, Rust, etc.) as OCI bundles. |
| `charts/` | Helm | Official Helm deployment chart for operator, API gateway, ingress, and helper services. |
| `gameproto/` | Go | Shared protocol library for parsing game handshakes (Minecraft, Terraria) in `sentinel`. |
| `gameaction/` | Go | Security guard and command renderer for custom module admin actions. |
| `gameversion/` | Go | Shared custom game version resolver (spec 050) used by the operator, API and `gp-module`. |
| `addon/` | Go | Shared add-on presence records (spec 058) used by the API and the operator. |
| `pki/` | Go | Certificates and caller checks of the internal connections (spec 057), used by the operator and the API. |
| `i18n/` | Go | Shared language packs, ICU message formatter and pack checker used by the API, dashboard, operator and `gp-module`. |
| `gp-module/` | Go | Module authoring CLI: scaffold, offline validate, dry-run preview and OCI package. |
| `netguard/` | Go | SSRF protection layer for outgoing mod downloads and OCI module fetches. |
| `telemetryschema/` | Go | Shared telemetry report contract (types, strict decoder, official module catalog, report signing) used by the API and `telemetry-receiver`. |
| `themepkg/` | Go | Shared theme package validator (theme.yaml, tokens and contrast, custom CSS sanitizer, previews, size limits) used by the API and `gp-module`. |
| `bundlefetch/` | Go | Shared OCI client, cosign verification and git/HTTP/local fetch code (no Kubernetes) used by the operator's module sources and the API's theme sources. |
| `audit-syslog-bridge/` | Go | Submodule (`GameplanePanel/audit-syslog-bridge`): HTTP-JSON to syslog relay [optional] for audit logging infrastructure. |
| `telemetry-receiver/` | Go | Collector [optional] for anonymous daily usage reports. |
| `mcp-server/` | Go | Submodule (`GameplanePanel/mcp`): strictly read-only Model Context Protocol server [optional] for AI tools. |
| `sftp/` | Go | Submodule (`GameplanePanel/sftp`): optional SFTP endpoint for game server files; every login and file operation goes through the Gameplane API. |
| `dns/` | Go | Submodule (`GameplanePanel/dns`): optional DNS hub and per-provider DNS record managers that publish server hostnames (spec 046). |

### Custom Resource Definitions (CRDs)

Gameplane extends Kubernetes using custom resources under `gameplane.local/v1alpha1`:

- **`GameTemplate`**: Reusable blueprint for a game (container image, default ports, environment variables, volume layouts, shutdown hooks, and custom admin actions).
- **`GameServer`**: An active game server instance created from a `GameTemplate` with customized resources, storage, idle auto-sleep settings, networking, relay tunnels, and backup policies.
- **`Backup`**: A one-shot backup of a server's data volume: a restic snapshot to S3-compatible, Backblaze B2, Azure Blob or sftp storage, or a CSI VolumeSnapshot when the volume-snapshot strategy is used.
- **`BackupExport`**: A download of one restic Backup as a `.tar.gz` or `.zip` archive, created by the API and run by the operator's export worker.
- **`BackupSchedule`**: A recurring cron backup policy attached to a game server.
- **`Restore`**: A task that restores a backup snapshot into a server data volume.
- **`Module`**: An installed game bundle managed by the operator to materialize a `GameTemplate`.
- **`ModuleSource`**: A registered game template repository (OCI registry, Git repository, HTTP server, or local upload).
- **`Cluster`**: A registered remote Kubernetes cluster target for multi-cluster control plane management.
- **`NetworkCapture`**: A packet capture on one game server, run by the capture sidecar or a node worker; it needs capture permissions.
- **`DNSZone`**: A cluster-scoped zone Gameplane may publish DNS records into, at a provider or hosted by Gameplane [optional].
- **`DNSRecordSet`**: The desired DNS records of one owner (a game server, or admin records in a hosted zone) and the state of each [optional].

## Repository Layout

```
.
├── agent/                # Game pod sidecar (RCON console, files, logs, metrics)
├── api/                  # REST & WebSocket API gateway
├── operator/             # Kubernetes operator (controller-runtime)
│   ├── api/v1alpha1/     # CRD Go type definitions
│   ├── internal/controller/
│   └── config/           # CRD manifests and RBAC rules
├── sentinel/             # Wake-on-connect daemon (Go)
├── tunnel/               # Submodule: relay client supervisor for frp/Tailscale/playit (Go)
├── web/                  # Dashboard frontend (React, Vite, Monaco, xterm.js)
├── modules/              # Submodule: Game templates (34 games shipped)
├── website/              # Submodule: Public documentation site
├── gameproto/            # Wire-protocol parsing library (Minecraft, Terraria)
├── gameaction/           # Console injection guard & action command renderer
├── gameversion/          # Custom game version resolver (spec 050)
├── addon/                # Add-on presence records (spec 058)
├── pki/                  # Internal certificates and caller checks (spec 057)
├── i18n/                 # Shared language packs, ICU formatter, pack checker
├── gp-module/            # Module authoring CLI (init, validate, preview, package)
├── capture-sidecar/      # Submodule: optional packet capture sidecar
├── netguard/             # SSRF dial-guard library
├── telemetryschema/      # Shared telemetry report contract (types, decoder, signing)
├── themepkg/             # Shared theme package validator (spec 043)
├── bundlefetch/          # Shared bundle fetching and cosign verification (spec 043)
├── audit-syslog-bridge/  # Submodule: optional syslog relay for audit logs
├── telemetry-receiver/   # Optional anonymous usage telemetry receiver
├── mcp-server/           # Submodule: optional read-only MCP server (GameplanePanel/mcp)
├── sftp/                 # Submodule: optional SFTP endpoint for game server files (GameplanePanel/sftp)
├── dns/                  # Submodule: optional DNS hub and record managers (GameplanePanel/dns)
├── charts/gameplane/     # Helm deployment chart
├── deploy/kind/          # Local dev environment bootstrap scripts
├── deploy/standalone/    # API + dashboard Docker Compose deployment
├── docs/                 # Technical documentation & guides
├── specs/                # Feature specifications and proposals
├── changelog/unreleased/ # One changelog entry per pull request
├── signing/              # cosign public keys for images and modules
└── test/                 # Integration & end-to-end kind test suites
```

## Installation

Choose where the panel and game workloads run:

| Installation | Panel host | Game workloads | Guide |
|---|---|---|---|
| Combined Helm install | Kubernetes | Local and registered remote clusters | [Combined installation](docs/install.md), [add-ons](docs/addons.md) |
| Standalone panel | Docker Compose, or a panel-only Helm release | Registered remote Kubernetes clusters | [Standalone setup](docs/standalone-panel.md) |
| Remote operator and optional gateway | Central panel runs elsewhere | This Kubernetes cluster | [Remote cluster setup](docs/standalone-panel.md#install-and-register-remote-game-clusters) |

The standalone guide builds the Compose images from a checkout and covers admin
setup, HTTPS access, remote registration, permissions, and database/key backups.

For the default combined installation, use Helm:

The Helm chart and component images are published to the GitHub Container
Registry as OCI artifacts — no `helm repo add` required:

```sh
# CloudNativePG runs the panel's PostgreSQL database (once per cluster)
helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version 0.30.0 \
  --namespace cnpg-system --create-namespace --wait

helm upgrade --install gameplane oci://ghcr.io/gameplanepanel/charts/gameplane \
  --version <version> \
  --namespace gameplane-system --create-namespace \
  --set ingress.host=gameplane.your-domain.test
```

The chart pins matching `ghcr.io/gameplanepanel/gameplane/{operator,api,agent}`
images by `appVersion`. To track the rolling edge build instead of a tagged release,
add `--set image.tag=edge`. Then seed an admin user and log in — see
[`docs/install.md`](docs/install.md) for the full flow, OIDC, the
database choices (SQLite needs no CloudNativePG), and the values reference. For address pool configuration (pinning servers to specific
public IP addresses), see [`docs/networking.md`](docs/networking.md).

Guides for running it:

| Guide | Use it when |
| --- | --- |
| [Production install](docs/production.md) | You run a panel that other people depend on |
| [Homelab install](docs/homelab.md) | You want one k3s machine with the panel and a few servers |
| [Everyday server tasks](docs/server-tasks.md) | You run a game server: files, players, mods, share links, clone, wipe |
| [Modpacks](docs/modpacks.md) and [custom game versions](docs/custom-game-versions.md) | You want a modded Minecraft server or a version that is not listed |
| [Idle sleep](docs/idle-sleep.md) and [server shutdown time](docs/server-shutdown.md) | You want empty servers to stop by themselves, or a game needs longer to save |
| [Hardened multi-tenant hosting](docs/hardened-multi-tenant.md) | You host servers for people who do not trust each other |
| [Sizing](docs/sizing.md) | You are choosing node sizes and quotas |
| [Scalability](docs/scalability.md) | You plan to run more than a few hundred servers |
| [Stability](docs/stability.md) | You want to know how the panel holds up over time and after restarts |
| [API versioning](docs/api-versioning.md) | You write a script or app that calls the panel's API |
| [Version compatibility](docs/compatibility.md) | You need to know which Kubernetes, database and component versions go together |
| [Disaster recovery runbook](docs/disaster-recovery.md) | You are planning backups, or something is lost |
| [Troubleshooting](docs/troubleshooting.md) | Something does not work |
| [Network capture](docs/network-capture.md) | You need to record a server's traffic to find a connection problem |
| [Personal MCP tokens](docs/mcp-tokens.md) | You want an AI assistant to read your panel |

To report a security problem, see [`SECURITY.md`](SECURITY.md).

All published images, the Helm chart, and official module bundles are signed
with the project's cosign key ([`cosign.pub`](signing/cosign.pub), also baked into
the chart for module verification) and recorded in the public Sigstore Rekor
transparency log:

```sh
cosign verify --key signing/cosign.pub \
  ghcr.io/gameplanepanel/gameplane/operator:<version>
```

Releases v0.2.0-beta.8 through v0.5.0 were signed with the ECDSA key retired in <!-- doc-versions: historical -->
December 2026; verify them with `signing/2026-12-03-cosign-legacy.pub`. Pre-rotation
releases (v0.2.0-beta.7 and earlier) were signed with the retired Ed25519 key and do not have transparency log entries — verify them with <!-- doc-versions: historical -->
`signing/2026-07-24-cosign-legacy.pub` and `--insecure-ignore-tlog=true`. See
[`docs/key-rotation.md`](docs/key-rotation.md) for details.

## Quickstart (local dev)

Requires: Go 1.27+, Node 24.15+ (or 22.22.2+), Docker, kind, kubectl, helm,
[oras](https://oras.land/docs/installation) (>= 1.2.0).

The game modules and the split components live in separate `GameplanePanel/*` repos, wired in here as submodules: `modules/` (`GameplanePanel/module`) and the component submodules `mcp-server/`, `audit-syslog-bridge/`, `tunnel/`, `capture-sidecar/`, `sftp/` and `dns/` (`GameplanePanel/mcp`, `/audit-syslog-bridge`, `/tunnel`, `/capture-sidecar`, `/sftp`, `/dns`). Clone with submodules (or initialize them after):

```sh
git clone --recurse-submodules <repo-url>
# already cloned? populate the submodules:
git submodule update --init modules
hack/submodules.sh init   # component submodules listed in .gitmodules (component = true); make images/dev-up also init them on demand
```

```sh
# spin up a local kind cluster with Gameplane preinstalled
make dev-up

# in another shell, run the web app against the in-cluster API
make web-dev

# tear down
make dev-down
```

The `make dev-up` target:

1. creates a kind cluster from `deploy/kind/cluster.yaml` and a local
   OCI registry at `localhost:5001` (reachable from cluster pods as
   `kind-registry:5000`), and installs MetalLB and CloudNativePG in it,
2. loads every locally-built image (operator, api, web, agent, and every
   optional component's image),
3. pushes every directory under `modules/` (35 module directories at last count, 34 games plus the Minecraft Proxy module — see
   `modules/` for the current list) to the local registry as an OCI module
   bundle,
4. installs the Helm chart from `charts/gameplane/` with a default
   `ModuleSource` pointing at the local registry — the operator
   indexes it within seconds and the modules show up in the dashboard's
   Modules page. The panel database is PostgreSQL with one copy
   (`make dev-up DB_COPIES=3` for three).

See [`docs/module-authoring.md`](docs/module-authoring.md) for the
bundle format and how to author additional modules.

## Contributing

Design changes go through `design.fig` (OpenPencil or Figma) before any UI
code is written. New contributors start with
[Your first PR](docs/contributing.md#your-first-pr) (owning folder, local
check and CI time per change type); [`docs/contributing.md`](docs/contributing.md)
has the full guide: code style, test tiers, and the PR process.

Translations are welcome. Translate in the browser on
[Hosted Weblate](https://hosted.weblate.org/engage/gameplane/), or see
[`docs/translating.md`](docs/translating.md) to add or improve a language
pack by hand.

## License


[AGPL-3.0-or-later](./LICENSE). Any network-accessible deployment of a
modified version must make its source available to users.
