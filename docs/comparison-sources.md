# Comparison Table Sources

This file documents the sources and verification dates for every claim in the
README comparison table. Each product has a section below. Entries are organized
by row (dimension a–i) and include the source URL, date checked, and what was
verified.

**Last Updated**: 2027-01-02

**Versions checked on 2027-01-01**: Pterodactyl Panel 2.0.0 (2026-12-09), Wings 1.13.6; CubeCoders AMP 2.8.0.12 and AMP 3.0.5 beta (2026-12-11); Agones 1.63.0 (2026-12-16); Gameplane v0.7.1 (2027-01-02).

---

## Gameplane

**License**: GNU Affero General Public License v3.0 or later (AGPL-3.0-or-later)  
**Documentation Root**: https://github.com/GameplanePanel/Gameplane/tree/master/docs  
**Repository**: https://github.com/GameplanePanel/Gameplane

<a id="gameplane-row-a"></a>
### Row (a): Deployment/runtime model

**Source ID**: G-a  
**Cell**: Combined Kubernetes install or standalone panel on Docker Compose; game workloads use Kubernetes CRDs and a controller-runtime operator, from k3s to multi-node clusters. (PRE-V1)  
**Evidence**: README.md:13-14, 16; docs/standalone-panel.md; deploy/standalone/compose.yaml; api/cmd/management.go; operator/api/v1alpha1/gameserver_types.go  
**Checked on**: 2026-12-22  
**What was verified**: The default install combines the panel and operator on Kubernetes. The standalone Compose deployment runs the API and dashboard without a local Kubernetes cluster; games still use GameServer CRDs and an operator on registered Kubernetes clusters. The README identifies Gameplane as a pre-v1 release.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane

<a id="gameplane-row-b"></a>
### Row (b): Scaling & auto-sleep

**Source ID**: G-b  
**Cell**: Opt-in idle auto-sleep with cron wake windows, a manual wake button or wake-on-connect. Minecraft and Terraria joins are protocol-parsed; other games wake on traffic, and UDP games drop the first connection. (optional)  
**Evidence**: operator/api/v1alpha1/gameserver_types.go:263 (`Idle`), 442 (`IdleSpec`), 487 (`WakeOnConnect`); FEATURES.md § Idle sleep and wake; sentinel/main.go:749-758  
**Checked on**: 2026-12-22  
**What was verified**: Idle sleep is opt-in through `spec.idle`, with cron `wakeWindows`, a manual wake from the dashboard or the wake verb, and `wakeOnConnect`. Minecraft server-list pings are answered without waking and Terraria joins wake through the Terraria parser; other games wake on traffic: generic TCP connections are held until the game is up or the deadline passes, UDP packets are dropped and the client retries.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/tree/master/operator/api/v1alpha1

<a id="gameplane-row-c"></a>
### Row (c): Inbound connectivity (NAT traversal, relay)

**Source ID**: G-c  
**Cell**: Optional frp, Tailscale or playit.gg relays in a separate tunnel pod per server, plus optional DNS records (Cloudflare, OVH, Hetzner, RFC 2136 or a hosted zone). Playit mappings are user-managed. (optional; disabled by default)  
**Evidence**: operator/api/v1alpha1/gameserver_types.go:659, 723 (`GameServerTunnel`); docs/tunnels.md:32; charts/gameplane/values.yaml (`operator.tunnelResources`, `operator.tunnelImages`); charts/gameplane-dns/values.yaml; operator/api/v1alpha1/dnszone_types.go:21; docs/dns.md; CHANGELOG.md § 0.6.0 <!-- doc-versions: historical -->  
**Checked on**: 2026-12-22  
**What was verified**: Each tunnel provider (frp, Tailscale, playit) runs its relay client in a separate tunnel pod, configured per GameServer; the chart's tunnel settings are `operator.tunnelImages` and `operator.tunnelResources`. The optional DNS layer is an add-on chart (`gameplane-dns`) that publishes records through Cloudflare, OVH, Hetzner, RFC 2136 or a hosted zone manager. playit port mappings are managed by the user in the playit account.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/blob/master/docs/tunnels.md

<a id="gameplane-row-d"></a>
### Row (d): Backup and restore

**Source ID**: G-d  
**Cell**: Scheduled or on-demand restic backups (S3-compatible, B2, Azure Blob, SFTP) or CSI snapshots; one-click restore with a safety backup by default; restic backups download as .tar.gz/.zip and archives can be uploaded to restore.  
**Evidence**: operator/api/v1alpha1/backup_types.go:283; operator/api/v1alpha1/backupexport_types.go; FEATURES.md:79, 85; docs/operator-operations.md § Backup archives: download and upload; CHANGELOG.md § 0.6.0; charts/gameplane/values.yaml (`backups.preRestoreRecoveryPoint`) <!-- doc-versions: historical -->  
**Checked on**: 2026-12-22  
**What was verified**: Restic repositories can be S3-compatible storage, Backblaze B2, Azure Blob Storage or `sftp:`; backups run on demand or on a BackupSchedule cron. CSI volume-snapshot backups need a snapshot class (off by default), cannot be downloaded, and restore into a new server. Restores take a safety backup first by default (`backups.preRestoreRecoveryPoint.enabled`); an uploaded-archive restore with no backup repository or destination runs without one. Finished restic backups download as `.tar.gz` or `.zip`, and an archive can be uploaded to restore a server.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/tree/master/operator/api/v1alpha1

<a id="gameplane-row-e"></a>
### Row (e): Access control & authentication

**Source ID**: G-e  
**Cell**: Local argon2id or OIDC (Keycloak, Authentik, Google, Okta, Entra ID) with group-to-role rules; admin, operator, viewer and custom panel roles, bound cluster-wide or per namespace, plus server roles and Blocks on single servers. No built-in 2FA.  
**Evidence**: docs/security.md § Authentication, § Authorization, § Per-server access; docs/oidc.md § Provider guides, § SSO Group Role Rules; api/internal/handlers/roles.go:245, 345; api/internal/db/migrations/sqlite/003_roles.sql:39-51 (seed); api/internal/db/migrations/common/029_server_access.sql:8; api/internal/access/  
**Checked on**: 2026-12-30  
**What was verified**: Local argon2id accounts or OIDC, with provider guides for Keycloak, Authentik, Google, Okta and Entra ID and ordered group-to-role rules. `admin`, `operator`, `viewer` and "Assigned servers only" are built-in panel roles (`admin` and "Assigned servers only" cannot be edited; built-in roles cannot be deleted), custom roles are supported, and roles bind cluster-wide or per namespace. Server roles and Blocks apply to single servers. "No built-in 2FA" rests on absence: no TOTP, WebAuthn or passkey code or documentation was found in the API, dashboard or docs.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/blob/master/docs/security.md

<a id="gameplane-row-f"></a>
### Row (f): Game template distribution

**Source ID**: G-f  
**Cell**: OCI, git, HTTP, local or upload module sources; cosign verification for OCI (on by default for the official catalog). 35 official templates: 34 games plus Minecraft Proxy.  
**Evidence**: operator/api/v1alpha1/modulesource_types.go:40, 74-79; charts/gameplane/values.yaml (`defaultModuleSource`); FEATURES.md:96; docs/module-authoring.md § Verifying and pinning bundles  
**Checked on**: 2026-12-22  
**What was verified**: ModuleSource types are oci, git, http, local and upload. Cosign verification applies to OCI sources only and is on by default for the official catalog. The chart's default source lists 35 module names: 34 games plus Minecraft Proxy.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/tree/master/modules

<a id="gameplane-row-g"></a>
### Row (g): Multi-tenancy & multi-cluster

**Source ID**: G-g  
**Cell**: Namespace-based tenancy with per-namespace roles (not a sandbox against hostile code); central users across remote clusters (Cluster CRDs or SQL), remote logs and PTY, optional private gateway for agent operations. (gateway optional)  
**Evidence**: operator/api/v1alpha1/cluster_types.go; api/internal/controlplane/store.go; api/internal/gateway/server.go; api/internal/handlers/capture_remote.go; api/internal/handlers/mod_target.go; docs/standalone-panel.md; docs/architecture.md; docs/hardened-multi-tenant.md:14-17, 23-27; README.md § Architecture  
**Checked on**: 2026-12-22  
**What was verified**: Tenancy is isolation by Kubernetes namespace (network policy, resource quota, role bindings); a game container is not a sandbox against hostile code. Combined mode stores remote registrations in Cluster CRDs; standalone mode stores them in SQL with encrypted credentials. Users and authorization stay central. Pod logs and PTY attach use the selected cluster's Kubernetes API, and an optional private gateway routes agent operations. Direct Kubernetes connectivity and matching component versions remain required.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/tree/master/operator/api/v1alpha1

<a id="gameplane-row-h"></a>
### Row (h): Licensing

**Source ID**: G-h  
**Cell**: GNU Affero General Public License v3.0 or later (AGPL-3.0-or-later).  
**Evidence**: LICENSE:1-3; README.md § License  
**Checked on**: 2026-12-22  
**What was verified**: The LICENSE file is the GNU Affero General Public License, Version 3; the README states AGPL-3.0-or-later.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane/blob/master/LICENSE

<a id="gameplane-row-i"></a>
### Row (i): Target operator scope (self-hosted vs. managed SaaS)

**Source ID**: G-i  
**Cell**: Self-hosted only; panel runs on Docker Compose or Kubernetes, while games require Kubernetes (k3s, kubeadm, managed services); no managed SaaS offering.  
**Evidence**: docs/standalone-panel.md; deploy/standalone/compose.yaml; api/cmd/management.go; README.md:237-245 (§ Installation)  
**Checked on**: 2026-12-22  
**What was verified**: The panel can run on a Docker host or Kubernetes. Game workloads require Kubernetes, including k3s, kubeadm or managed services. These are self-hosted deployments; "no managed SaaS offering" rests on none being documented.  
**Last-known URL**: https://github.com/GameplanePanel/Gameplane

---

## Pterodactyl

**License**: MIT  
**Documentation Root**: https://docs.pterodactyl.io/v2  
**Repository**: https://github.com/pterodactyl/panel; https://github.com/pterodactyl/wings

<a id="pterodactyl-row-a"></a>
### Row (a): Deployment/runtime model

**Source ID**: P-a  
**Cell**: Self-hosted Panel (PHP, MariaDB/MySQL, Redis; native or Docker image); Wings on each node runs game servers in Docker containers.  
**URL**: https://docs.pterodactyl.io/v2/panel/requirements; https://docs.pterodactyl.io/v2/panel/docker; https://docs.pterodactyl.io/v2/project/how-it-works  
**Checked on**: 2026-12-22  
**What was verified**: The Panel needs PHP 8.3 or 8.4, MariaDB or MySQL, and Redis, and can be installed natively or from a Docker image. Wings on each node runs game servers in Docker containers.  
**Last-known URL**: https://docs.pterodactyl.io/v2/project/how-it-works

<a id="pterodactyl-row-b"></a>
### Row (b): Scaling & auto-sleep

**Source ID**: P-b  
**Cell**: Multi-node support with cron-based power scheduling; no dedicated idle/auto-sleep feature.  
**URL**: https://docs.pterodactyl.io/llms-full.txt; https://github.com/pterodactyl/panel/blob/v2.0.0/app/Models/Task.php  
**Checked on**: 2026-12-22  
**What was verified**: Schedules support cron-style timing with power, command and backup actions. No sleep or idle feature appears in the 2.0 documentation (this rests on its absence).  
**Last-known URL**: https://docs.pterodactyl.io/llms-full.txt

<a id="pterodactyl-row-c"></a>
### Row (c): Inbound connectivity (NAT traversal, relay)

**Source ID**: P-c  
**Cell**: No integrated relay sidecars; manual proxy/port forwarding configuration required.  
**URL**: https://docs.pterodactyl.io/v2/project/how-it-works; https://docs.pterodactyl.io/v2/panel/troubleshooting  
**Checked on**: 2026-12-22  
**What was verified**: Players connect directly to nodes on the assigned ports, and ports must be forwarded to Wings behind a firewall. No integrated relay is documented.  
**Last-known URL**: https://docs.pterodactyl.io/v2/project/how-it-works

<a id="pterodactyl-row-d"></a>
### Row (d): Backup and restore

**Source ID**: P-d  
**Cell**: Wings (local, default) or S3-compatible backup drivers; cron scheduling and on-demand backups.  
**URL**: https://docs.pterodactyl.io/v2/panel/additional-configuration; https://docs.pterodactyl.io/v2/extensions/reference  
**Checked on**: 2026-12-22  
**What was verified**: Wings stores backups on each node by default, with Amazon S3 or S3-compatible storage as the alternative; restore is a panel permission (`backup.restore`).  
**Last-known URL**: https://docs.pterodactyl.io/v2/panel/additional-configuration

<a id="pterodactyl-row-e"></a>
### Row (e): Access control & authentication

**Source ID**: P-e  
**Cell**: Per-server subusers with granular permissions, plus root administrators; two-factor by authenticator app or security key, optionally required for admins or all users; passkey sign-in. Single sign-on through WHMCS; no generic OIDC provider documented.  
**URL**: https://docs.pterodactyl.io/v2/extensions/reference; https://docs.pterodactyl.io/v2/panel/additional-configuration; https://github.com/pterodactyl/panel/blob/v2.0.0/app/Http/Middleware/RequireTwoFactorAuthentication.php; https://docs.pterodactyl.io/llms-full.txt  
**Checked on**: 2026-12-22  
**What was verified**: The permission table covers per-server subuser permissions (console, subusers, files, backups and more). Two-factor can be required for nobody, admins or all users. The Admin API documents passkey sign-in, security keys as a second factor, and sign-in through WHMCS using an OpenID Connect credential. No generic OIDC provider setting appears in the documentation (this rests on its absence).  
**Last-known URL**: https://docs.pterodactyl.io/v2/panel/additional-configuration

<a id="pterodactyl-row-f"></a>
### Row (f): Game template distribution

**Source ID**: P-f  
**Cell**: Eggs grouped by tags; community catalog (eggs.pterodactyl.io) importable from the Panel, plus custom eggs.  
**URL**: https://docs.pterodactyl.io/v2/upgrading/changes-from-v1; https://docs.pterodactyl.io/v2/guides/egg-creation/creating-custom-egg  
**Checked on**: 2026-12-22  
**What was verified**: Eggs are grouped with tags instead of nests; "Browse Catalog" imports eggs from the community catalog, and custom eggs can be created.  
**Last-known URL**: https://docs.pterodactyl.io/v2/guides/egg-creation/creating-custom-egg

<a id="pterodactyl-row-g"></a>
### Row (g): Multi-tenancy & multi-cluster

**Source ID**: P-g  
**Cell**: One Panel manages many, possibly remote, nodes, with per-server users and subusers; consoles and files connect to each node's Wings. No multi-cluster concept documented.  
**URL**: https://docs.pterodactyl.io/v2/project/how-it-works  
**Checked on**: 2026-12-22  
**What was verified**: One Panel manages nodes that can be remote, and users' browsers connect to nodes directly. No multi-cluster concept is documented (this rests on its absence).  
**Last-known URL**: https://docs.pterodactyl.io/v2/project/how-it-works

<a id="pterodactyl-row-h"></a>
### Row (h): Licensing

**Source ID**: P-h  
**Cell**: MIT License (Panel and Wings).  
**URL**: https://github.com/pterodactyl/panel/blob/v2.0.0/LICENSE.md; https://github.com/pterodactyl/wings/blob/v1.13.6/LICENSE; https://docs.pterodactyl.io/v2/project/about  
**Checked on**: 2026-12-22  
**What was verified**: Panel and Wings are MIT licensed.  
**Last-known URL**: https://github.com/pterodactyl/panel/blob/v2.0.0/LICENSE.md

<a id="pterodactyl-row-i"></a>
### Row (i): Target operator scope (self-hosted vs. managed SaaS)

**Source ID**: P-i  
**Cell**: Self-hosted only; requires Linux system capable of running Docker containers.  
**URL**: https://docs.pterodactyl.io/v2/panel/requirements; https://docs.pterodactyl.io/v2/wings/installing  
**Checked on**: 2026-12-22  
**What was verified**: The Panel installs on Ubuntu, Debian or from a Docker image; Wings requires Docker and does not run on Windows. No hosted version is documented (absence of evidence).  
**Last-known URL**: https://docs.pterodactyl.io/v2/wings/installing

---

## CubeCoders AMP

**License**: Proprietary; per-instance tiers (Standard/Professional/Advanced/Enterprise)  
**Documentation Root**: https://discourse.cubecoders.com/  
**Repository**: Proprietary/unavailable

<a id="cubecoders-row-a"></a>
### Row (a): Deployment/runtime model

**Source ID**: C-a  
**Cell**: Web-based control panel for Windows and Linux; game servers run natively or in Docker/Podman containers.  
**URL**: https://discourse.cubecoders.com/t/3620; https://discourse.cubecoders.com/t/40953; https://discourse.cubecoders.com/t/43880  
**Checked on**: 2026-12-22  
**What was verified**: Forum notices and 2.8 release notes cover Windows and Linux and running servers natively or in Docker/Podman containers. No current minimum distribution version was found. cubecoders.com product pages render only with JavaScript and were not usable.  
**Last-known URL**: https://discourse.cubecoders.com/t/40953

<a id="cubecoders-row-b"></a>
### Row (b): Scaling & auto-sleep

**Source ID**: C-b  
**Cell**: Sleep mode that wakes on player join (temporarily disabled for generic templates since 2.8.0.10); multi-server management through a controller (Professional and above). No autoscaling documented.  
**URL**: https://discourse.cubecoders.com/t/40953; https://discourse.cubecoders.com/t/2247; https://discourse.cubecoders.com/t/2245  
**Checked on**: 2026-12-22  
**What was verified**: The 2.8.0.10 notes (posted 2026-10-15, last edited 2026-10-28) state sleep mode is temporarily disabled for all generic templates; later notes up to 2.8.0.12 do not say it is back, so its current status is unconfirmed. Multi-server management needs Professional or higher. No autoscaling is documented (absence).  
**Last-known URL**: https://discourse.cubecoders.com/t/40953

<a id="cubecoders-row-c"></a>
### Row (c): Inbound connectivity (NAT traversal, relay)

**Source ID**: C-c  
**Cell**: AMP 2 has offered optional UPnP port forwarding since 2.3.3 (beta, Windows only). The AMP 3 beta adds public entry nodes that forward ports to servers through WireGuard tunnels.  
**URL**: https://discourse.cubecoders.com/t/1018; https://discourse.cubecoders.com/t/1266; https://discourse.cubecoders.com/t/43679; https://discourse.cubecoders.com/t/43802; https://discourse.cubecoders.com/t/43842; https://discourse.cubecoders.com/t/43450; https://discourse.cubecoders.com/t/43917  
**Checked on**: 2026-12-22  
**What was verified**: UPnP port forwarding (beta, Windows only) rests on 2022 sources (2.3.3 notes and a staff reply). The AMP 3 beta notes describe public entry nodes that forward ports through WireGuard tunnels; The WireGuard entry-node description is combined from several AMP 3 beta release notes. AMP 3 is a beta, first opened by invitation key, with no final release.  
**Last-known URL**: https://discourse.cubecoders.com/t/43679

<a id="cubecoders-row-d"></a>
### Row (d): Backup and restore

**Source ID**: C-d  
**Cell**: Built-in manual and scheduled backups with restore, and optional S3-compatible storage; the AMP 3 beta uses per-server snapshots.  
**URL**: https://discourse.cubecoders.com/t/40953; https://discourse.cubecoders.com/t/25278; https://discourse.cubecoders.com/t/2865; https://discourse.cubecoders.com/t/43679; https://discourse.cubecoders.com/t/41039  
**Checked on**: 2026-12-22  
**What was verified**: The 2.8 notes show the Backups tab, a scheduled backup task and S3 storage; the AMP 3 beta notes describe taking, restoring and deleting snapshots. Restore in AMP 2 is weakly sourced: a 2022-2023 forum topic (2865) in which a user describes the restore screen and staff mention the local backup manifest, not a manual.  
**Last-known URL**: https://discourse.cubecoders.com/t/40953

<a id="cubecoders-row-e"></a>
### Row (e): Access control & authentication

**Source ID**: C-e  
**Cell**: Role-based access control; two-factor sign-in; OIDC single sign-on in Advanced and Enterprise editions (AMP 3 is announced to include it in all editions).  
**URL**: https://discourse.cubecoders.com/t/2247; https://discourse.cubecoders.com/t/43143; https://discourse.cubecoders.com/t/43450; https://discourse.cubecoders.com/t/2301; https://discourse.cubecoders.com/t/1018; https://discourse.cubecoders.com/t/40953  
**Checked on**: 2026-12-22  
**What was verified**: The editions sheet lists OIDC for Advanced and Enterprise; a 2026-09-21 post announces OIDC across all tiers in AMP 3, and it was incomplete or absent in the first AMP 3 beta. Role-based permissions are documented. Two-factor sign-in is mentioned in the 2.3.3 and 2.8.0.4 release notes.  
**Last-known URL**: https://discourse.cubecoders.com/t/2247

<a id="cubecoders-row-f"></a>
### Row (f): Game template distribution

**Source ID**: C-f  
**Cell**: Generic-module templates from CubeCoders' public AMPTemplates repository (community contributions by pull request) and other repositories.  
**URL**: https://github.com/CubeCoders/AMPTemplates; https://discourse.cubecoders.com/t/41039  
**Checked on**: 2026-12-22  
**What was verified**: The AMPTemplates repository is where the community shares Generic Module templates; AMP 3 uses existing AMP 2 templates.  
**Last-known URL**: https://github.com/CubeCoders/AMPTemplates

<a id="cubecoders-row-g"></a>
### Row (g): Multi-tenancy & multi-cluster

**Source ID**: C-g  
**Cell**: Multi-server management via a controller; AMP 2 has no per-user multi-tenancy (staff said it is coming in AMP 3, now in beta).  
**URL**: https://discourse.cubecoders.com/t/40891; https://discourse.cubecoders.com/t/41039  
**Checked on**: 2026-12-22  
**What was verified**: CubeCoders staff (Mike, 2026-06-19) state AMP 2 does not support that kind of multi-tenancy and that it is coming to AMP 3. No AMP 3 beta note says it has shipped.  
**Last-known URL**: https://discourse.cubecoders.com/t/40891

<a id="cubecoders-row-h"></a>
### Row (h): Licensing

**Source ID**: C-h  
**Cell**: Proprietary; per-instance tiers (Standard/Professional/Advanced/Enterprise).  
**URL**: https://discourse.cubecoders.com/t/2247; https://discourse.cubecoders.com/t/43143  
**Checked on**: 2026-12-22  
**What was verified**: The editions sheet lists Standard, Professional, Advanced and Enterprise with instance limits; licences are per instance. The cubecoders.com terms page renders only with JavaScript and was not used.  
**Last-known URL**: https://discourse.cubecoders.com/t/2247

<a id="cubecoders-row-i"></a>
### Row (i): Target operator scope (self-hosted vs. managed SaaS)

**Source ID**: C-i  
**Cell**: Self-installed on user hardware (Windows or Linux); no managed SaaS version.  
**URL**: https://discourse.cubecoders.com/t/2245; https://discourse.cubecoders.com/t/2247; https://discourse.cubecoders.com/t/43802  
**Checked on**: 2026-12-22  
**What was verified**: AMP is installed on the user's own hardware; Enterprise is aimed at hosting companies that sell servers running AMP. "No managed SaaS version" rests on absence of evidence.  
**Last-known URL**: https://discourse.cubecoders.com/t/2245

---

## Agones

**License**: Apache License 2.0  
**Documentation Root**: https://agones.dev/site/docs/  
**Repository**: https://github.com/agones-dev/agones

<a id="agones-row-a"></a>
### Row (a): Deployment/runtime model

**Source ID**: A-a  
**Cell**: Kubernetes-native library extending K8s with GameServer/Fleet CRDs.  
**URL**: https://agones.dev/site/docs/overview/  
**Checked on**: 2026-12-22  
**What was verified**: Agones describes itself as a library for hosting, running and scaling dedicated game servers on Kubernetes.  
**Last-known URL**: https://agones.dev/site/docs/overview/

<a id="agones-row-b"></a>
### Row (b): Scaling & auto-sleep

**Source ID**: A-b  
**Cell**: Fleet autoscaling via buffer, counter/list, schedule/chain, webhook (can scale a Fleet to zero) and Wasm (alpha) policies; no per-server idle/sleep state.  
**URL**: https://agones.dev/site/docs/reference/fleetautoscaler/  
**Checked on**: 2026-12-22  
**What was verified**: Policy types include buffer, counter/list, schedule, chain, webhook and Wasm (marked Alpha). The page says webhook autoscalers can scale a Fleet to 0 replicas. No per-GameServer sleep or idle state was found (absence).  
**Last-known URL**: https://agones.dev/site/docs/reference/fleetautoscaler/

<a id="agones-row-c"></a>
### Row (c): Inbound connectivity (NAT traversal, relay)

**Source ID**: A-c  
**Cell**: No relay or NAT traversal features documented.  
**URL**: https://agones.dev/site/docs/reference/gameserver/  
**Checked on**: 2026-12-22  
**What was verified**: Port policies are Dynamic, Static, Passthrough and None; no relay or NAT traversal feature is documented.  
**Last-known URL**: https://agones.dev/site/docs/reference/gameserver/

<a id="agones-row-d"></a>
### Row (d): Backup and restore

**Source ID**: A-d  
**Cell**: not applicable (Agones is a Kubernetes operator library)  
**URL**: https://agones.dev/site/docs/overview/; https://agones.dev/site/sitemap.xml  
**Checked on**: 2026-12-22  
**What was verified**: No backup or restore feature appears in the documentation index. Not applicable: Agones is a Kubernetes operator library.  
**Last-known URL**: https://agones.dev/site/docs/overview/

<a id="agones-row-e"></a>
### Row (e): Access control & authentication

**Source ID**: A-e  
**Cell**: not applicable (Agones is a Kubernetes operator library)  
**URL**: https://agones.dev/site/docs/advanced/allocator-service/  
**Checked on**: 2026-12-22  
**What was verified**: Agones has no user accounts; API access is through mTLS and Kubernetes. Not applicable.  
**Last-known URL**: https://agones.dev/site/docs/advanced/allocator-service/

<a id="agones-row-f"></a>
### Row (f): Game template distribution

**Source ID**: A-f  
**Cell**: not applicable (Agones is a Kubernetes operator library)  
**URL**: https://agones.dev/site/docs/overview/; https://agones.dev/site/sitemap.xml  
**Checked on**: 2026-12-22  
**What was verified**: No game template distribution system appears in the documentation. Not applicable.  
**Last-known URL**: https://agones.dev/site/docs/overview/

<a id="agones-row-g"></a>
### Row (g): Multi-tenancy & multi-cluster

**Source ID**: A-g  
**Cell**: Multi-cluster allocation via GameServerAllocationPolicy; allocator service with mTLS authentication.  
**URL**: https://agones.dev/site/docs/advanced/multi-cluster-allocation/; https://agones.dev/site/docs/advanced/allocator-service/  
**Checked on**: 2026-12-22  
**What was verified**: Multi-cluster allocation uses GameServerAllocationPolicy and the allocator service with mTLS; the docs now recommend a service mesh for multi-cluster routing.  
**Last-known URL**: https://agones.dev/site/docs/advanced/multi-cluster-allocation/

<a id="agones-row-h"></a>
### Row (h): Licensing

**Source ID**: A-h  
**Cell**: Apache License 2.0.  
**URL**: https://github.com/agones-dev/agones/blob/main/LICENSE  
**Checked on**: 2026-12-22  
**What was verified**: The LICENSE file is Apache License 2.0.  
**Last-known URL**: https://github.com/agones-dev/agones/blob/main/LICENSE

<a id="agones-row-i"></a>
### Row (i): Target operator scope (self-hosted vs. managed SaaS)

**Source ID**: A-i  
**Cell**: Self-hosted operator software; runs anywhere Kubernetes can run.  
**URL**: https://agones.dev/site/docs/overview/  
**Checked on**: 2026-12-22  
**What was verified**: The overview says to run Agones anywhere Kubernetes can run. No managed offering from the project is documented (absence).  
**Last-known URL**: https://agones.dev/site/docs/overview/
