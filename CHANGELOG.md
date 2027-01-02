# Changelog

All notable changes to Gameplane are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project aims
to follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html) once it
reaches `1.0.0`. Pre-1.0 minor versions may contain breaking changes.

Changes that are not released yet live in
[`changelog/unreleased/`](changelog/unreleased/README.md), one file per pull request.
They are folded into this file when a version is released; see
[`docs/contributing.md`](docs/contributing.md#changelog-entries).

## [0.7.1] — 2027-01-02

The optional features become charts of their own. DNS, SFTP, monitoring, the
telemetry receiver, the MCP server, the syslog bridge and node diagnostics are
now add-ons next to the main chart, and a Helm or Flux upgrade moves the ones
you use by itself. **With Argo CD you move them by hand, so read the notes
before you sync.** A default install no longer refuses 20 of the 35 official
games. SQLite stays the default database, and PostgreSQL stays opt-in and
experimental.

### Upgrade Notes

- **Upgrade to 0.7.0 first.** Coming from 0.6.x or older, follow
  [Upgrade to per-server access](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/upgrades/per-server-access.md)
  to 0.7.0, check that the panel works, then upgrade to 0.7.1.
- **Back up the panel's database before you upgrade.** 0.7.1 changes it, and
  0.7.0 does not start on the changed database. The backup is the only
  [way back](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/upgrades/split-charts.md#going-back).
- **Breaking: seven optional features are separate add-on charts.** If you use
  none of them, upgrade as always. The full guide is
  [Upgrade from 0.7.0 to 0.7.1](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/upgrades/split-charts.md)
  (PR #1438, PR #1441, PR #1442, PR #1443, PR #1445, PR #1450, PR #1507).
  - **Helm and Flux:** upgrade as always, with your old settings left in. A job
    installs the add-on of each feature you use, with its settings and data.
    Each feature is off for about a minute, and open SFTP sessions are cut.
    Afterwards take the old settings out of your values. With Flux, also add
    the add-ons to Git.
  - **Argo CD:** the upgrade stops before it changes anything. Follow the
    [Argo CD section](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/upgrades/split-charts.md#argo-cd)
    before you sync.
  - **Rights:** the job's service account is close to cluster admin. It exists
    only while the job runs. Set `addonMigration.enabled=false` to
    [move by hand](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/upgrades/split-charts.md#move-by-hand-with-helm)
    instead.
  - **If an add-on cannot be installed,** the upgrade still succeeds and the
    data is kept. **Admin settings → Add-ons** shows why.
  - **Settings that leave the main chart:** `dns`, `sftp`, `mcpServer`,
    `api.audit.webhook.syslogBridge`, `api.telemetry.receiver`,
    `serviceMonitors`, `prometheusRules`, `grafanaDashboards` and
    `capture.nodeDiagnostics`. The guide lists
    [the new name of each one](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/upgrades/split-charts.md#your-settings-feature-by-feature).
  - **Kept:** the telemetry history, the SFTP host key, DNS zones and
    credentials, the bridge token, captures and Service addresses. SFTP users
    see no new host key.
  - **Private registries and pinned digests:** there is one new image,
    `addon-installer`. Mirror it, and add it to `image.digests` if you pin
    images.
- **Breaking: games that set no user run as their image's own user.** Before, a
  default install refused 20 of the 35 official games, such as Valheim, Rust
  and Palworld. That user is often root inside the container, so the game
  namespace now enforces the `baseline` Pod Security level, which still blocks
  access to the host. The other 15 games stay under the Restricted profile. See
  [pod security](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/security.md#pod-security)
  (PR #1516).
  - **To keep refusing such games,** set `podSecurity.enforceRestricted=true`
    before you upgrade. The new default is `auto`.
  - **With `--reuse-values`,** add `--set podSecurity.enforceRestricted=auto`
    to get the new behaviour.
  - **Game namespaces you manage yourself:** with the new default `auto`, label
    them `baseline` instead of `restricted`. With
    `podSecurity.enforceRestricted=true`, keep the `restricted` label.
  - **Before you change a running install from `auto` to `true`,** stop the
    games that set no user.
- **Breaking: some module and theme digests change.** A module or theme whose
  files sit at the root of a `local` or `http` source was hashed without the
  first letter of each file name. It is now hashed like every other one. If you
  pinned such a module with `Module.spec.digest`, copy its new digest from the
  catalog, or its next install stops with `DigestMismatch`. Modules without a
  pin are pulled again once. OCI, git, uploaded and subfolder modules keep their
  digest (PR #1543).
- **Check TXT records you imported from a zone file.** They were stored with
  their quotes, so SPF and DKIM records did not work. New imports are correct,
  but old records are not changed: open each one and remove the quotes. See
  [Import a zone file once](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/dns.md#import-a-zone-file-once)
  (PR #1509).
- **Game servers restart once:** the agent image in every game pod changes, so
  running game servers restart once after the operator upgrade. Upgrade at a
  time when players can be disconnected.
- **Git module source:** the default `defaultModuleSource.git.ref` moves to
  `v0.7.1`. No module changes version. If you set it yourself, or upgrade with
  `--reuse-values`, change it to `v0.7.1`.
- **Pinned images and digests:** `--reuse-values` keeps any image `tag` or
  `image.digests` map you set for an earlier release, and those images then
  stay on the old release. Update or remove the pins, and pass this release's
  `image-digests.yaml` if you pin digests.

### Added

- **An Add-ons page:** **Admin settings → Add-ons** lists the seven add-ons
  with their version, says which are missing, older or newer than the panel,
  and gives the `helm` command to copy. The same list is at `GET /admin/addons`
  for admins (PR #1437, PR #1449).
- **Install and upgrade add-ons from the panel:** the main admin can do it with
  a button instead of a command. It is off by default, because it adds a Pod
  with rights close to cluster admin. Read
  [the security notes](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/security.md#installing-add-ons-from-the-panel-optional),
  then set `addonInstaller.enabled=true`. Each run is in the audit log
  (PR #1457).
- **The HTTP API has versions:** the panel's routes also answer under `/api/v1`.
  The addresses without a version keep working and mean v1, so scripts and apps
  need no change. From now on v1 only gains things, and a breaking change gives
  that route its own v2. A few addresses, such as health checks, share links
  and single sign-on, never get a version. The full list is in
  [API versioning](https://github.com/GameplanePanel/Gameplane/blob/v0.7.1/docs/api-versioning.md)
  (PR #1510).
- **An alert when the telemetry receiver is down,**
  `GameplaneTelemetryReceiverDown`, in the telemetry receiver add-on
  (PR #1441).

### Changed

- **Alerts for SFTP and the DNS hub are switched on separately** in the
  monitoring add-on, with `sftp.serviceMonitor`, `sftp.prometheusRule`,
  `dns.serviceMonitor` and `dns.prometheusRule` (PR #1441).
- **A game template that a server still uses cannot be deleted,** from the
  dashboard, `kubectl` or a GitOps tool. Delete its servers first. If you
  delete both at once, the template may need a second try once the server is
  gone (PR #1541).
- **Smaller chart packages:** the published charts are compressed harder, which
  leaves more room below the size limit of a k3s `HelmChart` and of client-side
  Argo CD. The files in them stay the same (PR #1525).
- **The test report of a release covers the whole CI:** it opens with the
  verdict, then lists what did not pass and what was not tested (PR #1526).

### Fixed

- **Clearer messages when something fails** (PR #1541):
  - A module that could not be installed says why on its card.
  - Creating a server on a cluster without a game template says that no game is
    installed there. Before, it called the cluster unavailable.
  - A backup that cannot start because the server's data volume is missing or
    has no storage names that volume.
  - Combined lists of servers, backups and schedules are marked as partial when
    a cluster you may read does not answer.
- **Mods you added by hand are kept** when you remove a modpack, change the
  game version afterwards, or cancel an install that makes a backup first
  (PR #1543).
- **Backups and schedules** (PR #1543):
  - A short failure of the Kubernetes API no longer aborts a running backup or
    fails a restore.
  - A schedule that can never fire, such as 30 February, no longer creates
    backups in a loop or wakes a server.
- **Access and sign-in** (PR #1543):
  - A primary admin can revoke an assignment while its cluster is offline,
    through the API.
  - Two single sign-on users whose names collide can both sign in.
  - A finished ownership transfer no longer blocks later ones.
- **Catalogs, modules and themes** (PR #1543):
  - Installs from Thunderstore, uMod, Hangar and Factorio work.
  - Docker Hub pull secrets work for private modules and themes, and SSH git
    sources use the user in the URL.
- **Game servers** (PR #1543):
  - Changing the RCON password always restarts the server, so that the game and
    the console use the same one.
  - Config files whose path starts with a dot are copied.
  - The file browser of a stopped server follows a version change.
- **The dashboard keeps what you are doing** (PR #1543): uploads, staged
  restores and "update all" survive a background refresh, logs no longer repeat
  after a reconnect, and the module builder keeps your edits when you go back.
- **Theme sources finish syncing on slow connections:** a sync that took longer
  than two minutes saved nothing and started again at once, so the theme
  catalog was never updated. Each theme is now saved as soon as it is checked,
  and a sync that runs out of time continues with the rest at the next one.
  Verified themes that did not change are no longer downloaded again from an
  OCI registry, and registry logins are reused, for module sources too
  (PR #1556).
- **Imported TXT records work:** the import of a zone file removes the quotes,
  decodes escapes and joins long values that are split into several strings
  (PR #1509).
- **The last wake time of a server is no longer lost** when another change to
  the server lands at the same moment (PR #1509).
- **The SFTP page shows the right port** with `serviceType: NodePort`: the node
  port that users connect to (PR #1443).

## [0.7.0] — 2026-12-30

A pre-v1 release that replaces the access model: each person gets exactly the
rights they need on each server. Server roles, Blocks, invitations and approved
quick actions are new, and installing a Counter-Strike 2 Workshop collection now
works. Four notes below are breaking. **The upgrade from any 0.6.x release needs
a maintenance window and removes the access people were given on single servers,
so read the first note before anything else.** SQLite stays the default
database, and PostgreSQL stays opt-in and experimental.

### Upgrade Notes

- **Breaking: the access model is replaced, and the upgrade needs a maintenance
  window.** A plain `helm upgrade` from 0.6.x is refused. Follow
  [Upgrade to per-server access](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/upgrades/per-server-access.md)
  from start to finish, with a backup of the database (PR #1237). In short:
  1. Read the "Before the window" part. Make sure a built-in admin can sign in
     with a local password. If you only use SSO, create that account with your
     current release first.
  2. Close the panel to users, stop the old API and pause GitOps. Running games
     can stay online during this part. Take a database backup that you have
     verified, before the CRDs or the release change.
  3. Install 0.7.0 with `api.accessMaintenance=true` and
     `api.accessResetCheckpoint=""`, then take the final database backup.
  4. Run `access-reset dry-run`, check its report, then run
     `access-reset activate` and `access-reset checkpoint`.
  5. Reopen with `api.accessMaintenance=false` and the checkpoint's policy
     digest in `api.accessResetCheckpoint`.

  Argo CD and `helm template` need both values set by hand, see
  [Argo CD](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/argocd.md#upgrades-and-rollback)
  and [Flux](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/flux.md).
  - **What is removed:** collaborators of servers, and the extra roles people
    had on a cluster or namespace. Server owners and each person's main panel
    role stay. **Users → Review assignments** lists what was removed, so that
    you can give it back as a server role.
  - **No way back without the backup:** never start an older API on the
    upgraded database.
  - **Update everything together:** agents, remote gateways, capture sidecars,
    DNS managers and the SFTP daemon. Remote SFTP endpoints need a
    [new service token](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/sftp.md#remote-clusters).
  - **Creating game templates** and changing their workload settings now needs
    the new cluster-wide permission `templates:admin`. `templates:write` does
    not include it.
  - **Scripts:** the collaborator route answers 410, and overwriting a server
    from an uploaded backup is now confirmed in a separate step.
- **Coming from a 0.7.0 beta?** You do not repeat the reset. A quick action or
  metric that you approved in an earlier beta may need its approval once more
  before you can give it to someone for a whole cluster or namespace: a main
  admin opens **Users → Server Role Library → Game Template Roles** and selects
  **Reapprove permission**. Check pause and resume rights for Counter-Strike 2
  given in a beta against the new permissions of module 1.3.1 (PR #1237).
- **Breaking: publishing a server name in a DNS zone needs its own
  permission.** Before, anyone who could edit a server could publish any free
  name of a connected zone. Giving a server a new hostname in a connected zone,
  or cloning a server that has one, now needs "Publish server names in a
  selected DNS zone" for that zone. After the upgrade only admins have it, so
  add it to the roles that need it. Published names stay, and names outside
  connected zones are not affected. On a remote cluster, let the registered
  identity
  [list DNSZones](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/gateway-install.md#remote-dns-zones),
  or only admins can set new hostnames there. See
  [Who may publish a name](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/dns.md#who-may-publish-a-name)
  (PR #1475).
- **Breaking: three server settings are stricter again.** Every permission
  (`*`) on the server's namespace is no longer enough to change DNS public
  mappings, service annotations or `exec` probes. For
  [DNS public mappings](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/dns.md#public-mappings)
  an admin can grant the networking edit permission for that one field on a
  server (PR #1237).
- **Breaking: default git module source moves to the v0.7.0 module tag:** the
  chart's `defaultModuleSource.git.ref` now points at the module repository's
  `v0.7.0` tag instead of `v0.6.5`. This only affects installs that set
  `defaultModuleSource.type: git`; the default `oci` source is unaffected. A git
  source serves one version per module, so these modules change version:
  7-days-to-die 2.1.2, ark-survival-evolved 2.0.5, beammp 1.0.3, cs2 1.3.1,
  enshrouded 1.1.2, euro-truck-simulator-2 1.0.3, factorio 1.1.4,
  farming-simulator-25 1.0.3, fivem 1.0.3, minecraft-java 2.16.3,
  mount-and-blade-2-bannerlord 1.1.4, nuclear-option 1.1.4, squad 1.1.4 and
  the-isle 1.1.4. A Module pinned to an older version shows `Failed` with
  `VersionUnavailable` until you repin it. If you set
  `defaultModuleSource.git.ref` yourself, or upgrade with `--reuse-values`,
  which keeps the old default, change it to `v0.7.0` in the same upgrade.
- **Counter-Strike 2 on older installs:** module 1.3.1 needs Gameplane 0.7. On
  0.6.x with the default `oci` source, a cs2 Module without `spec.version` shows
  `Failed` with `IncompatibleOperator` as soon as 1.3.1 is the latest version in
  the module registry. That can be shortly before this release page appears. Its
  servers keep the template they have. If you stay on 0.6.x, set `spec.version`
  to `1.2.0`.
- **Game servers restart once:** the agent in every game pod changes, so running
  game servers restart once after the operator upgrade. Upgrade at a time when
  players can be disconnected.
- **SSO-only installs skip the login page:** when local accounts are off and
  exactly one SSO provider is on, the dashboard goes straight to that provider.
  Set `api.oidc.autoRedirect: false` to keep the login page. If the provider is
  down, open `/login?signed-out` to reach it. See
  [Skipping the login page](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/oidc.md#skipping-the-login-page)
  (PR #1479).
- **Pinned images and digests:** `--reuse-values` keeps any image `tag` or
  `image.digests` map you set for an earlier release, and those images then
  stay on the old release. Update or remove the pins, and pass this release's
  `image-digests.yaml` if you pin digests.

### Added

- **Access per server:** give a person a server role on one server, or on every
  server of a cluster or namespace. Viewer, Power User, Operator and
  Administrator are included, and you can create your own roles. Someone with
  access to one server sees only that server. A Block takes one right away from
  a person even if a role grants it, and rights to files can be limited to
  chosen folders. The same rules apply in the dashboard, the API, SFTP and the
  MCP server. See
  [Per-server access](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/security.md#per-server-access)
  (PR #1237).
- **Quick actions for people without the console:** anyone with console access
  can run a game's quick actions. An admin can also approve one action, such as
  saving the world, and give only that action to someone who has no console
  access. Some actions, such as reloading the configuration, stay limited to
  console users. A game module can propose its own roles:
  Counter-Strike 2 brings a Match referee who can pause and resume a match. See
  [Actions](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/module-authoring.md#actions)
  (PR #1237).
- **Invitations:** invite someone to the panel or to a single server with a
  setup link, by email if you set up SMTP. Set `api.invitations.publicURL` to
  use links. See
  [Invitations](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/standalone-panel.md#account-and-server-invitations)
  (PR #1237).
- **Reset built-in roles:** the role editor has a **Reset to default** button
  for the panel roles operator and viewer and the four included server roles. It
  loads what the role shipped with, and nothing changes until you save
  (PR #1483).
- **A warning before a risky game version change:** in **Settings →
  Version**, saving an older game version, another loader or a version that cannot be compared now asks first,
  because it can damage the world. By default Gameplane stops the server, takes
  a backup and changes the version only after the backup has succeeded. Changes
  made with `kubectl`, GitOps or the API are not checked, and a modpack that
  changes the version does so before its own backup has finished. See
  [Version changes that can damage the world](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/custom-game-versions.md#version-changes-that-can-damage-the-world)
  (PR #1480).

### Changed

- **Official modules updated (module v0.7.0):** 14 modules get refreshed game
  images and a new version, listed above. Modules that follow the latest version
  pick them up, and modules pinned to a version get them once you update the pin
  (module PR #114).
- **Backups and restores use restic 0.20.0** instead of 0.19.1, which brings two
  security fixes and several restore fixes. Existing repositories keep working
  and need no change. If you set `operator.resticImage` yourself, or upgrade
  with `--reuse-values`, which keeps the old default, change it to
  `restic/restic:0.20.0` (PR #1491).
- **Other dependencies updated:** Tailscale tunnels use Tailscale 1.106.8, and
  the libraries behind the console, the logs and the dashboard are newer. You do
  not need to change anything (PR #1488, PR #1491, PR #1494).

### Fixed

- **Counter-Strike 2 Workshop collections can be installed** from the
  **Modpacks** tab. Before, it listed collections but always said that no
  version was available. If **Workshop Collection ID** is filled in under the
  game configuration, clear it first. See
  [Workshop collections](https://github.com/GameplanePanel/Gameplane/blob/v0.7.0/docs/modpacks.md#workshop-collections-for-counter-strike-2)
  (PR #1474).
- **File saves, uploads and downloads are cut off less often:** while one is
  open, the API keeps checking that you still have access. One failed database
  or Kubernetes read during that check no longer stops the transfer. Access that
  was taken away still stops it within five seconds, and the API log says when a
  check closed a stream (PR #1500).
- **Share links no longer say "not found" while a server starts** (PR #1498).
- **New clusters no longer show as unhealthy right after you add them:** the
  operator checks a cluster again as soon as its kubeconfig Secret appears
  (PR #1495).
- **Git module sources over SSH work:** a source that uses `known_hosts` always
  failed with "read-only file system" (PR #1501).
- **The first backup to a new S3 bucket starts right away:** Gameplane creates
  the missing bucket when the credentials allow it. Before, that backup waited
  for many minutes (PR #1501).
- **Security update for PostgreSQL installs:** the API uses pgx 5.14.1, which
  fixes four security holes in the PostgreSQL driver (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5 and GHSA-m6r9-8553-h4xj). The default
  SQLite database is not affected. If your own connection string has
  `sslmode=verify-ca` but no root certificate, the server's host name must now
  match its certificate; otherwise the API cannot connect. Set `sslrootcert` to
  keep the old check. The driver no longer supports PostgreSQL 14 (PR #1494,
  PR #1491).

## [0.6.5] — 2026-12-27

A pre-v1 release with everything merged since v0.6.4 except per-server access
(v0.7.0) and the split Helm chart: security fixes for theme credentials,
sign-in, DNS and server settings, five new games, seven new themes, production
monitoring, audit events that survive outages, backups that stay restorable,
and an operator that keeps up with five times more servers. Six notes below are
breaking. **If you run a Project Zomboid server, read the first one before
anything else.** SQLite stays the default database.

### Upgrade Notes

- **Breaking: copy your Project Zomboid world before its module moves to
  2.0.0.** Module 1.x kept the world inside the container instead of on the
  server's volume, so any restart lost it and backups did not contain it.
  Version 2.0.0 keeps it on the volume, but updating the module replaces the
  pod, which holds the only copy of an existing world. A Module without
  `spec.version` updates by itself as soon as this release is published, even
  if you do not upgrade Gameplane: set it to `1.0.6` now. Do not stop, restart
  or edit the server, and do not upgrade Gameplane, before the copy: the
  upgrade restarts running game servers. While the server is still running,
  with no players online:

  ```sh
  NS=gameplane-games
  SERVER=my-server
  kubectl exec -n "$NS" "$SERVER-0" -c game -- bash -c 'rcon --address "$(hostname -i):27015" --password "$RCON_PASSWORD" save'
  kubectl exec -n "$NS" "$SERVER-0" -c game -- cp -a /home/steam/zomboid_data/. /home/steam/Zomboid/
  kubectl exec -n "$NS" "$SERVER-0" -c game -- diff -rq /home/steam/zomboid_data /home/steam/Zomboid
  ```

  The first command must answer `World saved`, and the last may only list
  `server-console.txt` and files in `Logs/`. Then update the module to 2.0.0
  before you upgrade Gameplane, keep the same server name, and make a new
  backup. Full steps: the module's
  [README](https://github.com/GameplanePanel/module/blob/v0.6.5/project-zomboid/README.md#upgrading-from-1x)
  (PR #1433).
- **Breaking: a sign-in provider without role rules no longer lets new accounts
  in:** when an SSO (OIDC) provider had no role rules, every account of that
  provider could sign in and became viewer, with read access to the whole
  panel. With Google, that could mean any Google account. New accounts are now
  refused unless a role rule matches or the provider has a fallback role.
  People who already have an account keep signing in with the role they have.
  To keep letting new people in, add role rules, or set the fallback role: in
  **Admin settings → Authentication** for the provider that comes from Helm, or
  `api.oidc.defaultRole: viewer` in the Helm values. For a provider added in
  the dashboard, add it again with a fallback role, or save the auth settings
  through the API with its `defaultRole` set. The fallback role goes to every
  account of the provider that signs in. A fallback of "Refuse sign-in" now
  also works on a provider without rules. See
  [SSO group role rules](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/oidc.md#sso-group-role-rules)
  (PR #1410).
- **Breaking: theme source credentials must name their source URL:** the API
  now sends a `git` or `http` theme source credential only when its Secret
  carries the annotation `gameplane.local/git-source-url` or
  `gameplane.local/http-source-url` with the exact URL of the source. After
  upgrading, annotate the Secret of each private `git` or `http` theme source
  once, for example
  `kubectl -n gameplane-system-credentials annotate secret theme-git gameplane.local/git-source-url=https://git.example.com/org/themes.git`.
  Until then that source shows an error and does not refresh; installed themes
  keep working. `oci` sources need no change (PR #1401).
- **Breaking: three server settings are now for admins only:** adding, changing
  or removing a server's DNS public mappings
  (`spec.networking.dns.publicMappings`), its service annotations
  (`spec.networking.serviceAnnotations`) or a probe that runs a command (`exec`
  in `spec.probes`) needs the admin role, or every permission (`*`) on the
  server's namespace. What is already set stays in place, and other users can
  still edit the rest of the server, but they can no longer clone a server that
  has service annotations or an `exec` probe. `httpGet`, `tcpSocket` and `grpc`
  probes, and the timing of a template's own `exec` probe, are not restricted.
  See
  [Public mappings](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/dns.md#public-mappings),
  [Service annotations](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/networking.md#service-annotations)
  and [Probes](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/module-authoring.md#probes)
  (PR #1402, PR #1425, PR #1432).
- **Breaking: DNS hostnames are shared only inside a namespace:** a server can
  add an SRV record under another server's hostname only when both are in the
  same namespace and have the same address. After the upgrade any other such
  SRV record is removed and shows "Not published". In a hosted zone the same
  happens to a server's SRV record when an admin record points the hostname at
  another address. In a hosted zone the server that holds a name now keeps it,
  and in every zone a server can no longer add an IPv6 (`AAAA`) record next to
  the IPv4 (`A`) record of another server or of an admin, or the reverse. See
  [Ownership](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/dns.md#ownership-and-what-gameplane-will-not-overwrite)
  (PR #1402, PR #1405).
- **Breaking: default git module source moves to the v0.6.5 module tag:** the
  chart's `defaultModuleSource.git.ref` now points at the module repository's
  `v0.6.5` tag instead of `v0.6.4`. This only affects installs that set
  `defaultModuleSource.type: git`; the default `oci` source is unaffected. A
  git source serves one version per module, and project-zomboid moves from 1.0.6
  to 2.0.0. On a git source, copy the world as described above before the chart
  upgrade. A Module without `spec.version` then moves to 2.0.0 by itself; a
  pinned one shows `Failed` with `VersionUnavailable` until you repin it to
  2.0.0. If you set `defaultModuleSource.git.ref` yourself, change it to
  `v0.6.5` in the same upgrade.
- **Game servers restart once:** the agent sidecar in every game pod changes,
  so running game servers restart once after the operator upgrade. Upgrade at a
  time when players can be disconnected.
- **New alerts can start firing:** if `prometheusRules.enabled` is already on,
  the chart now adds 19 alerts. Each one is explained in
  [monitoring.md](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/monitoring.md#alerts)
  (PR #1362).
- **Fix audit webhook URLs that redirect:** a `301`, `302` or `303` answer now
  counts as a failed try instead of a delivery (PR #1373).
- **S3 audit object names changed** to
  `<HHMMSS>-<firstID>-<lastID>-<count>.ndjson`, and an event can appear twice.
  Drop repeats by the `id` and `hash` of each line (PR #1379).
- **Check `sftp.serviceTokenSecret`:** if you set it without `sftp.apiURL`, it
  was ignored and is used from now on. Check before upgrading that the Secret
  exists and holds a valid token (PR #1404).
- **Read the logs of backup and restore jobs early:** finished jobs are now
  deleted after ten minutes (PR #1363).
- **Own module list:** an install that overrides
  `defaultModuleSource.oci.modules` must add the names of the five new games
  itself: `minecraft-bedrock`, `conan-exiles`, `unturned`, `core-keeper` and
  `vintage-story` (PR #1375). The same goes for the seven new themes in
  `themes.officialSource.themes`.
- **Pinned images and digests:** `--reuse-values` keeps any image `tag` or
  `image.digests` map you set for an earlier release, and those images then
  stay on the old release. Update or remove the pins, and pass this release's
  `image-digests.yaml` if you pin digests; see
  [Upgrading](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/install.md#upgrading).

### Added

- **Five new games:** Minecraft Bedrock, Conan Exiles, Unturned, Core Keeper
  and Vintage Story. Unturned needs a free Steam Game Server Login Token to
  start. Minecraft Bedrock players join over TCP and UDP 19132, and behind a
  NodePort or router you must also set **Public UDP address**. Conan Exiles
  needs about 9 GB of memory and can take several minutes to stop while it
  saves. Each module's README explains its setup (PR #1375).
- **Seven new official themes:** Everforest, Flight Deck, Kanagawa, Monokai,
  Rose Pine, Synthwave and Tokyo Night.
- **Monitoring for production:** with `grafanaDashboards.enabled` and
  `prometheusRules.enabled` the chart ships Overview, API, Game Servers and
  Backups dashboards, and 19 more alerts, such as API down, stale backup
  schedules, failed restores and full disks. The API and operator export the
  metrics behind them (PR #1362).
- **The chart can create the panel's PostgreSQL database (experimental):** with
  `api.db.driver=postgres` and no connection of your own, the chart creates a
  PostgreSQL cluster with 3 copies (`api.db.bundled.instances`), run by
  CloudNativePG, with a verified TLS connection and its own NetworkPolicy. You
  install CloudNativePG 1.30 or newer first. The default stays SQLite, and
  existing installs are not touched. See
  [Database](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/install.md#database)
  (PR #1393).
  - It writes a backup every day to its own volume `gameplane-db-backups`,
    reads it back to its end, and removes backups older than 7 days
    (`api.db.bundled.backup.keepDays`). A lost cluster loses these backups too:
    set `api.db.bundled.backup.s3.existingSecret` to also send them to
    S3-compatible storage. One documented procedure restores the panel, and
    three alerts watch the copies and the age of the last backup. See
    [Backup and restore](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/panel-recovery.md#bundled-database-backup-and-restore)
    (PR #1395, PR #1452).
  - It changes its PostgreSQL major version only when you set
    `api.db.bundled.postgresVersion`. With Argo CD or `helm template`, set that
    value to the version the database runs. See
    [Upgrading the bundled database](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/install.md#upgrading-the-bundled-database)
    (PR #1396).
- **Check the identity of your frp server:** the new optional setting
  `spec.networking.tunnel.frp.caCertificate` makes an frp tunnel connect only
  to a server with a certificate you trust. Without it, the connection is
  encrypted but anyone who can redirect it can pose as your frp server.
  Existing tunnels keep working unchanged. See
  [Tunnels](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/tunnels.md#3-check-the-frp-servers-identity-recommended)
  (PR #1409).
- **Test report with every release:** each release has a
  `qualification-report.md` attached, with a short version in its notes. It
  lists what CI tested for that release and what it did not. See
  [Version compatibility](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/compatibility.md)
  (PR #1371).
- **Measured panel limits:** the
  [Scalability](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/scalability.md)
  page shows how the operator and API behave from 10 to 1000 game servers, and
  the [Stability](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/stability.md)
  page how the panel holds up under steady use and after restarts: nothing
  leaked or failed in a 4-hour run. Both tests are included and run again every
  month (PR #1368, PR #1376, PR #1390, PR #1414).

### Changed

- **The operator keeps up with more running servers:** it works on 8 game
  servers at once instead of one, no longer lists every pod in the namespace on
  each pass, and no longer recounts a template's servers on every agent
  heartbeat. In the benchmark, chart defaults kept up with 500 running servers
  instead of 100, and limits of 2 CPU and 1Gi for the operator and the API kept
  up with 1000. With chart defaults the API reaches its memory limit first,
  between 500 and 1000 servers (PR #1370, PR #1384).
- **Audit events sent to S3 survive outages and restarts:** they wait in the
  database until S3 accepts them. Only an event whose database write failed is
  still sent best effort, and audit retention can still remove events S3 has
  not taken unless `api.audit.retentionKeepUndelivered` is on, which now also
  covers S3. The `GameplaneAuditDeliveryFailed` alert fires for S3 only on lost
  events or on uploads that keep failing for 15 minutes. See
  [Audit log](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/install.md#audit-log)
  (PR #1379).
- **A failed backup keeps its reason:** its status message now shows why the
  worker stopped, such as `restic exited 12` for a wrong repository password,
  also after the job is gone. The
  [monitoring guide](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/monitoring.md)
  explains the exit codes (PR #1381).
- **The API waits for PostgreSQL:** at start it waits up to 30 seconds for the
  database to accept connections, so a panel that starts before its database no
  longer crashes and restarts (PR #1392).
- **Shorter CRD descriptions in the chart:** the CRDs that the chart's
  `crd-apply` hook installs keep only the first sentence of each field
  description, which makes the packaged chart about 30 kB smaller and keeps it
  embeddable in a k3s `HelmChart`. Validation and defaults are unchanged, and
  the `gameplane-crds` chart still has the full descriptions (PR #1397).

### Fixed

- **Backups stay restorable after a lost server, volume or cluster:** two
  servers whose first backups started together could break a new backup
  repository for good; the operator now prepares a repository from one job at a
  time. Deleting finished jobs frees a deleted server's volumes, so a server
  with the same name can start. An uploaded backup restores as the server's own
  user, which fixes "permission denied" on storage such as k3s `local-path`.
  The [disaster recovery runbook](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/disaster-recovery.md)
  is corrected; if you keep an offline copy, replace it (PR #1363).
- **Audit events are no longer lost in five cases:** a webhook receiver that
  answers `400` or `413` to everything no longer makes the panel skip every
  event: the `GameplaneAuditDeliveryFailed` alert fires while events wait, and
  an event is skipped only once the receiver accepts a later one. An event
  whose database write failed is retried to the webhook until it is accepted or
  the API restarts. A change request whose handler crashes is recorded with
  status 500, and a record that had to wait for a busy audit writer is written
  late instead of being dropped (PR #1373).
- **Backup files with absolute symbolic links:** files downloaded from
  Gameplane can be restored when the server's data holds such links. Any other
  archive with one is still refused (PR #1406).
- **Backup downloads:** parallel downloads respect
  `backups.maxConcurrentExports`, and the download link works in browsers that
  got the dashboard page instead (PR #1406).
- **Mods, wipes, players and remote clusters:** the mod update check works for
  CurseForge mods. Wiping a server's data runs as the game's user, so it also
  works on storage without `fsGroup` support (local-path, NFS). An impossible
  player count from a game no longer freezes the server's status. On a remote
  cluster that enforces network policies, the gateway can reach the files of a
  stopped server and the backup download and upload workers (PR #1406).
- **Game servers, wake-up and backups on Cilium:** on Cilium's default
  settings, game servers could not report to a Kubernetes API server that runs
  on a node, and sleeping servers did not wake. The chart adds the missing
  policies when it finds Cilium; set
  `networkPolicies.ciliumPolicies: always` if you render the chart offline. Two
  new settings, `networkPolicies.gameIngress.peerSelectors` and
  `networkPolicies.backupEgress.peerSelectors`, allow players who arrive
  through a gateway Pod and backups to a repository Pod in the same cluster.
  See [Cilium](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/networking.md#cilium)
  (PR #1408).
- **SFTP with Argo CD:** `sftp.serviceTokenSecret` now also works for the SFTP
  endpoint in the panel's own cluster. With Argo CD or `helm template` the
  chart made a new service token and host key on every render, which broke SFTP
  logins. Create both Secrets once and name them, as shown in
  [Argo CD and offline renders](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/sftp.md#argo-cd-and-offline-renders)
  (PR #1404).
- **One bad DNS record no longer stops a zone:** an address such as
  `::ffff:203.0.113.5` is published as `203.0.113.5`, and a record that cannot
  be served shows the reason while the rest of the zone is updated. A change
  the DNS provider refuses is retried after 5 seconds, then less and less often
  up to every 5 minutes (PR #1405).
- **OVH SRV records and hosted zones:** SRV records published at OVH held the
  zone name twice, so players could not join through them. Gameplane writes
  them correctly and replaces the wrong ones after the upgrade. A hosted zone
  that stayed empty after an upgrade is sent again within about 30 seconds
  (PR #1446).
- **Network capture filters record what they say:** a filter with `not`, `!`,
  `&&`, `||` or a mix of `and` and `or` could record the wrong traffic without
  an error. These filters now work as in `tcpdump`. If you shared a capture
  made with such a filter, check what it holds. The default filter also works
  for servers that advertise 13 or more ports, and IPv6 networks are accepted.
  Host names, port names and byte tests such as `tcp[13] = 2` are now refused:
  use an IP address or a port number (PR #1412).
- **Project Zomboid (module 2.0.0):** besides keeping the world on the volume,
  the console, the actions and the save on stop now work, and the first start
  no longer runs out of memory (PR #1433).
- **NodePort servers without a hostname:** the Overview tab shows the assigned
  port and says to set a hostname to get the full address, instead of "—". See
  [Connecting to a NodePort server](https://github.com/GameplanePanel/Gameplane/blob/v0.6.5/docs/networking.md#connecting-to-a-nodeport-server)
  (PR #1361).
- **Monitoring data:** `GameplaneMemoryPressure` had no data with
  kube-prometheus-stack, and disk usage was missing for volumes with a
  root-only `lost+found` (PR #1362).

### Security

- **Theme sources could leak a credential:** a user with the `themes:manage`
  permission could point a `git` or `http` theme source at a host of their own,
  name any Secret of the API credentials namespace as its credential, and
  receive that Secret's `token` or `username` and `password`. See the upgrade
  note above (PR #1401).
- **Server editors could redirect DNS names and run commands:** DNS public
  mappings and service annotations could point a DNS name at any address, and
  an `exec` probe ran a command in the game container without console access.
  See the upgrade note above (PR #1402, PR #1425, PR #1432).
- **`--help` no longer prints secrets:** `api serve --help` and
  `api bootstrap-admin --help` printed the database connection string from
  `GAMEPLANE_DB_DSN`, password included, and `serve --help` also printed the
  OIDC client secret, the CurseForge key and the audit webhook URL (PR #1392).
- **Resetting a user's password also removes their SFTP keys and SFTP
  password**, from the dashboard or with `bootstrap-admin --force`. Before, a
  key added by someone who had taken over the account kept working. The user
  adds their keys again on their profile (PR #1410).
- **The Factorio mod portal user name and token are sent only to mod download
  links on `mods.factorio.com`.** Before, someone allowed to install mods on a
  server could read them back. If people you do not fully trust can install
  mods on a Factorio server, replace the token in its Secret (PR #1410).
- **SFTP memory:** the SFTP server limits how many extension requests one
  session runs at once, so a signed-in client can no longer use up the pod's
  memory (PR #1404).
- **Theme and custom CSS with control characters is refused**, because it could
  hide an external URL (PR #1406).

## [0.6.4] — 2026-12-22

A pre-v1 patch release with every fix merged since v0.6.3: more time for games
to save on shutdown, SFTP that works like OpenSSH's `sftp-server`, uploads the
game can write to, settings that reach a crashing server, CurseForge modpacks
on custom Minecraft versions, and fixes for DNS, packet capture, the audit
webhook and the MCP server. Running game servers restart once during the
upgrade. The one breaking upgrade note only affects installs that set
`defaultModuleSource.type: git`.

### Upgrade Notes

- **Game servers restart once:** the agent sidecar in every game pod changes,
  so running game servers restart once after the operator upgrade. Upgrade at
  a time when players can be disconnected (PR #1315).
- **Dotfiles are now visible:** files such as `.env` now show in the dashboard
  Files tab and over SFTP, and anyone with file access to the server can read,
  write, rename and delete them. Before upgrading, check that no server folder
  holds a dotfile its file users must not see. Gameplane's own files (names
  starting with `.gameplane`, and the temporary names of writes in progress)
  stay hidden and refused (PR #1322).
- **The audit webhook skips events the receiver refuses:** when the receiver
  answers `400` or `413`, the API logs an error, skips that event and sends the
  next one instead of retrying forever. A receiver that answers `400` to
  everything now has every event skipped, so watch the new `rejected` value of
  `gameplane_audit_webhook_events_total`; see
  [Audit log](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/install.md#audit-log)
  (PR #1345).
- **Breaking: default git module source moves to the v0.6.4 module tag:** the
  chart's `defaultModuleSource.git.ref` now points at the module repository's
  `v0.6.4` tag instead of `v0.6.3`. This only affects installs that set
  `defaultModuleSource.type: git`; the default `oci` source is unaffected. A
  git source serves one version per module, so these modules change version:
  7-days-to-die 2.1.1, ark-survival-evolved 2.0.4, beammp 1.0.2,
  enshrouded 1.1.1, euro-truck-simulator-2 1.0.2, farming-simulator-25 1.0.2,
  fivem 1.0.2, left-4-dead-2 1.0.1, minecraft-java 2.16.2,
  mount-and-blade-2-bannerlord 1.1.3, nuclear-option 1.1.3, palworld 1.5.1,
  squad 1.1.3, the-isle 1.1.3 and valheim 2.4.2.
  After the chart upgrade an installed Module of these games shows `Failed`
  with `VersionUnavailable` until you repin it to the new version, which
  clears it. Repinning first does not help, because the old ref does not serve
  the new version. If you set `defaultModuleSource.git.ref` yourself, change it
  to `v0.6.4` in the same upgrade. Repin right after `helm upgrade`, or move to
  the `oci` source.
- **Pinned images and digests:** `--reuse-values` keeps any image `tag` or
  `image.digests` map you set for an earlier release, and those images then
  stay on the old release. Update or remove the pins, and pass this release's
  `image-digests.yaml` if you pin digests; see
  [Upgrading](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/install.md#upgrading).

### Added

- **More time for a game to save when its pod shuts down:** a game module can
  now set how long its game gets to save and exit after Kubernetes asks it to
  stop (`terminationGracePeriodSeconds` in the template, 1 to 600 seconds),
  and each server can override it under Settings → Lifecycle → **Shutdown
  grace period**. Unlike the stop command, it also covers node drains and
  evictions. Valheim now gets 120 seconds and Enshrouded 90 seconds; all other
  games keep 30. A change applies at the server's next start. The old
  "Termination grace period" setting is now called **Stop command timeout**,
  which is what it always controlled; its value and field
  (`stopGracePeriodSeconds`) are unchanged. See
  [Shutdown time](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/module-authoring.md#shutdown-time)
  (PR #1354).
- **SFTP works like OpenSSH's `sftp-server`:** `chmod`, file times (`put -p`,
  `get -p`, sync tools) and truncate take effect, writes work anywhere in a
  file, and `df`, server-side `cp`, `fsync`, `cd ~` and owner names in `ls -l`
  work. `ln -s`, `ln` and `readlink` are supported, and links always resolve
  inside the server's folder, so they can never reach another server or the
  node. A request the API refuses as invalid shows "Bad message" instead of
  "Permission denied". Setuid, setgid and sticky bits cannot be set, and files
  owned by the game's user cannot be changed with `chmod` or `touch`. See
  [SFTP access](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/sftp.md)
  (PR #1322).
- **SFTP `chown` and `chgrp`:** SFTP `ls -l` shows real owners, and
  `chown`/`chgrp` (one entry at a time) can set the game's uid and gid when
  the game pod is not under Restricted admission and its template sets
  `runAsUser`; the agent sidecar gets the `CHOWN` capability for that. Under
  Restricted admission (the default) chown is refused as unsupported. See
  [SFTP owners and chown](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/sftp.md#owners-and-chown)
  (PR #1315).
- **SFTP log says why a session closed:** the `ssh session closed` line gives
  the reason (idle timeout, revoked, not confirmed or refused by the API,
  server shutdown, client closed) and how long the session lasted. A client
  that sits at the prompt longer than `sftp.idleTimeout` (default 15m) is
  closed; a shorter client keepalive, such as
  `sftp -o ServerAliveInterval=60`, keeps it open (PR #1324).

### Changed

- **The file agent has its own user:** it now runs as uid 643143 instead of
  65532. Where SFTP `chown` is available
  (`podSecurity.enforceRestricted=false`), it hands files owned by an agent to
  the game's user at each start, and moves files to the new user when you
  change a server's user. Servers that are running switch to the new user the
  next time they are stopped and started (PR #1329).
- **The game waits for its file owner move:** after a server's user id changes,
  an init container moves all files of the former user before the game starts.
  A move that fails holds the game back and is retried (PR #1341).
- **Dashboard image on Debian:** the web image is now built on
  `nginxinc/nginx-unprivileged:1.31` (Debian trixie) instead of Alpine. It
  runs as the same user (uid 101) on the same port (8080), so no chart or
  values change is needed. The image is somewhat larger (PR #1320).
- **Fewer DNS provider calls:** provider managers reuse a zone's credentials
  for one minute and its record list for five seconds for reads, which cuts
  provider API calls by about a third. A credentials Secret edited in place is
  picked up within a minute; to apply it sooner, run a zone test, see
  [DNS API](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/dns.md#api)
  (PR #1305).
- **MCP server limits:** each tool call ends after 2 minutes, and each
  Kubernetes request in break-glass mode after 30 seconds. `list_pods` and
  `list_gameplane_resources` return at most 500 items and say when they cut a
  list; narrow it with `cluster`, `namespace` or `labelSelector` (PR #1321).
- **Official modules updated (module v0.6.4):** image pins are refreshed for 13
  modules. 12 of them get a patch version: modules that follow the latest
  version pick up the new images, and modules pinned to a version get them once
  you update the pin. Counter-Strike 2 keeps its version, so its new image
  reaches existing installs with its next version bump. Left 4 Dead 2 1.0.1 no longer
  declares a separate `query` port, a second unadvertised 27015/UDP entry:
  players and the server browser see no change, but a port override named
  `query` on such a server no longer applies (PR #1323, PR #1346).
- **For module authors:** `validate.py --pin` (`make module-pin` and the weekly
  refresh) now bumps the patch version of each module whose image pin moved,
  `build.sh push --name` fails for a module folder that does not exist, and
  `validate.py` fails on `gp-module validate` findings it cannot match to a
  folder (PR #1346).

### Fixed

- **Uploads are writable by the game:** files and folders created over SFTP or
  in the Files tab now join the game's filesystem group with group write, so
  the game can save into an uploaded world or config (PR #1315).
- **Deleting a stopped server's world no longer fails with 403:** Minecraft
  1.20.3 and later saves some files readable only by its own user, so deleting
  `world/` was refused. Each start of a stopped server's file access now gives
  the game's filesystem group read and write on every entry again (on volumes
  where Kubernetes applies `fsGroup`, so not `hostPath`), and a refused delete
  names the path that blocked it (PR #1329).
- **Corrected settings reach a server that crashes on startup:** when you
  change a setting on a server that crashes or hangs before it becomes ready,
  or is still on its first start, the operator now restarts it with the new
  setting. Before, it could keep the old one until someone deleted its pod.
  Ready servers are not affected (PR #1351).
- **CurseForge modpacks install on custom Minecraft versions:** some mods with
  a file ID of 10,000,000 or more got a `403 Forbidden` and the server
  restarted in a loop. The custom version images now carry the fixed installer
  (minecraft-java 2.16.2). Servers on a custom version restart with the new
  image when the module updates, or once you request it if they use the
  `OnRequest`
  [rollout policy](https://github.com/GameplanePanel/Gameplane/blob/v0.6.4/docs/template-rollouts.md).
  A server with its own `spec.image` keeps that image until you change or
  remove it (PR #1352).
- **Packet captures:** a stop that arrives while the capture file is still
  being closed no longer completes the capture right away with a half-written
  file: the operator asks again every 2 seconds for up to 2 minutes, and
  completes it with a `SidecarStopFailed` condition only if the file is still
  not closed by then. A sidecar that shuts down
  waits until the file is closed. Node captures no longer fail with "target
  container identity changed" when a probe or exec process in the target
  container exits, and a capture that fails to start removes its half-written
  file (PR #1309, PR #1310, PR #1311, PR #1347).
- **DNS hub and hosted zones:** the hub no longer pushes a zone with a repeated
  serial when two syncs race, polls all DNS managers at the same time with a
  10-second limit each, and retries a failed recovery on every later health
  answer without holding up other zones. A removed record is no longer served,
  and a zone no longer gets stuck after a lost answer from the zone manager. A
  zone deleted and created again under the same name gets its own write test
  and never reuses the old zone's credentials. The zone manager serves zone
  transfers right after it starts, signs truncated and REFUSED replies, and
  keeps backslashes in TXT records (PR #1305, PR #1309, PR #1347).
- **DNS providers:** the Hetzner and RFC 2136 managers refuse record names
  outside their zone, and the Cloudflare, OVH and RFC 2136 managers fail a zone
  read that holds a TTL above 2147483647 seconds. OVH applies SRV targets and
  TTL-only changes correctly (PR #1305, PR #1347).
- **Audit syslog bridge:** each forwarded event gets 10 seconds in total to
  reach the syslog server, also over TLS; past that the bridge answers 502. A
  record too large for one UDP datagram is answered with `413` instead of `502`
  and is no longer retried, so it no longer blocks later events (PR #1309,
  PR #1311, PR #1345).
- **MCP server answers:** in per-user mode, `labelSelector` now applies in
  `list_gameplane_resources` and in `list_pods` with `server`, and a namespace
  you may see but not read is skipped and named instead of failing the whole
  list. In break-glass mode lists follow the Kubernetes continue token, so
  nothing is missed on a short page. A cancelled cross-cluster list returns an
  error instead of an empty list. `list_events` refuses a `fieldSelector`
  together with `server` and says when only 100 of a namespace's events came
  back. `get_pod_logs` with `previous=true` on the API or operator pod is
  refused, because the panel only serves their current logs. `propose_fix` no
  longer blames netguard for image pull failures or matches "oom" inside other
  words (PR #1321, PR #1347).

### Security

- **Dashboard image without the vulnerable BusyBox:** the move to Debian
  removes CVE-2026-38754 and four later BusyBox CVEs that Alpine has not fixed
  on arm64. Debian security updates are applied when the image is built
  (PR #1317, PR #1320).
- **Git over ssh is checked at connect time:** module and theme sources cloned
  over git ssh now have the server address checked when they connect, not only
  when the name is looked up (PR #1341).
- **Dependency updates:** the agent, API, operator and SFTP endpoint now use
  `golang.org/x/crypto` v0.62.0, and the API and operator use go-git v5.19.5
  and cosign v3.1.7. The dashboard's npm packages are refreshed (PR #1333,
  PR #1336, PR #1338, PR #1340).

## [0.6.3] — 2026-12-15

A pre-v1 release that adds custom game versions (spec 050) and refreshes
the official game modules: Factorio servers now run the current Stable
2.1.25, so up-to-date clients can join again. Nothing changes for installs
on the default `oci` module source; the one breaking upgrade note only
affects installs that set `defaultModuleSource.type: git`.

### Upgrade Notes

- **Breaking: default git module source moves to the v0.6.3 module tag:** the
  chart's `defaultModuleSource.git.ref` now points at the module repository's
  `v0.6.3` tag instead of `v0.6.0`. This only affects installs that set
  `defaultModuleSource.type: git`; the default `oci` source is unaffected. A
  git source serves one version per module, so these modules change version:
  7-days-to-die 2.1.0, ark-survival-evolved 2.0.3, beammp 1.0.1, cs2 1.2.0,
  dayz 1.1.2, enshrouded 1.1.0, euro-truck-simulator-2 1.0.1, factorio 1.1.3,
  farming-simulator-25 1.0.1, fivem 1.0.1, garrys-mod 2.0.3, minecraft-java
  2.16.0, minecraft-proxy 1.1.1, mount-and-blade-2-bannerlord 1.1.2,
  nuclear-option 1.1.2, palworld 1.5.0, rust 1.1.1, satisfactory 1.1.2, squad
  1.1.2, terraria 2.2.4, the-isle 1.1.2, tmodloader 1.0.3 and valheim 2.4.1.
  The source only serves the version at its ref, so after the chart upgrade
  an installed Module of these games shows `Failed` with `VersionUnavailable`
  until you repin it to the new version, which clears it. Repinning first
  does not help, because the old ref does not serve the new version. Repin
  right after `helm upgrade`, or move to the `oci` source.

### Added

- **Custom game version in the version picker:** You can now type a game
  version that is not in a template's list, such as Minecraft 1.7.10, and
  pick a loader. The server then runs as if that version were in the picker.
  This works in the New Server wizard, in Settings → Version, and as a target
  for modpacks with "All loaders". Templates offer it through the new
  `GameTemplate.spec.customVersion` field, and servers record the choice in
  `GameServer.spec.customVersion`; Gameplane does not check that the typed
  version exists. Module authors: see "Custom version" in
  [docs/module-authoring.md](https://github.com/GameplanePanel/Gameplane/blob/v0.6.3/docs/module-authoring.md).
  Minecraft Java gets it from module minecraft-java 2.15.0 (PR #1271).

### Changed

- **Official modules updated (module v0.6.3):** Factorio's Stable channel
  moves from 2.0.77 to 2.1.25 (factorio 1.1.3), so clients on the current
  Stable release can join; its Mods browser filters on game version 2.1.
  minecraft-java 2.16.0 adds 26.4 for Vanilla, Fabric and Forge. New default
  image versions for cs2 1.2.0 (wrapper 5.0.1, Steam Runtime 4),
  7-days-to-die 2.1.0, enshrouded 1.1.0 (Enshrouded 1.0 server support) and
  palworld 1.5.0 (upstream now defaults `MOD_ENABLED=True` from 2.8.0); new
  images for ark-survival-evolved 2.0.3 and minecraft-proxy 1.1.1; refreshed
  image digests for every other official module. Existing servers keep the
  version entry they picked; only new servers get the new defaults. The
  chart's `git` module source now pins module tag `v0.6.3`.
- **Component pointers:** the MCP server, tunnel, audit syslog bridge,
  capture sidecar, SFTP and DNS components move to their latest `master`
  (CI changes only, no behaviour change).

## [0.6.2] — 2026-12-14

A pre-v1 patch release with the fixes and dependency updates merged since
v0.6.1: role and access changes no longer sign users out, 21 more read-only
tools in the MCP server, tunnel relay fixes, and Go and npm dependency updates
for GO-2026-7051 and two DOMPurify advisories. One upgrade note is breaking,
but only for installs that set the audit syslog bridge's TLS value to
something other than `true` or `false`.

### Upgrade Notes

- **Breaking: audit syslog bridge refuses unknown `SYSLOG_TLS` values:** The
  audit syslog bridge now refuses to start when `SYSLOG_TLS` is anything other
  than `true`, `false` or empty. Before, a value such as `TRUE` or `yes`
  silently sent audit events in plaintext. Chart installs are unaffected
  unless `api.audit.webhook.syslogBridge.syslog.tls` is set to something
  other than `true`, `false` or empty, such as `"yes"` or `1`: then the bridge
  pod stops at startup until the value is changed to `true` or `false`. The
  error for a missing `SYSLOG_ADDR` also no longer names a `-syslog-addr` flag
  that never existed. See
  [Audit log](https://github.com/GameplanePanel/Gameplane/blob/v0.6.2/docs/install.md#audit-log) (PR #1278).
- **Pinned images and digests:** `--reuse-values` keeps a `repository` or
  `tag` you set for the capture sidecar, DNS hub or DNS manager images, and
  any `image.digests` map you passed from an earlier release's
  `image-digests.yaml`. Either keeps those images on the old release, without
  the GO-2026-7051 fix below. Update the image pins to this release or remove
  them, and pass this release's `image-digests.yaml` with `-f` (or remove the
  old `image.digests` entries); see
  [Upgrading](https://github.com/GameplanePanel/Gameplane/blob/v0.6.2/docs/install.md#upgrading)
  and [Released images](https://github.com/GameplanePanel/Gameplane/blob/v0.6.2/docs/security.md#released-images-digests-sbom-and-provenance)
  (PR #1275).

### Changed

- **Role and access changes no longer sign the user out:** Changing a user's
  role, or adding or removing one of their role assignments, no longer ends
  that user's dashboard and SFTP sessions. The new permissions apply on their
  next request, and open consoles, log streams and transfers that the new
  permissions no longer allow close within a few seconds. Password resets,
  disabled accounts and sign-off still end sessions as before (PR #1247).
- **More read-only tools in the MCP server:** The MCP server gains 21
  read-only tools for per-user mode: your own user, clusters and namespaces,
  live server status, players, mods and available mod versions, game and pod
  log history, capture metadata, cluster and fleet views, backup destinations,
  DNS zones and records, the audit log and its chain check, roles, users and
  the installation details. Personal MCP tokens may now call the matching
  `GET` routes; the panel's own permissions still decide what each user sees,
  and server files, downloads, streams and credentials stay out of reach
  (PR #1273).

### Fixed

- **Tunnel relay fixes:** The frp tunnel now becomes ready when
  `BACKING_SERVICE_PORT` has an empty entry, such as a trailing comma; before,
  its health check stayed unknown forever. Unrecoverable relay errors are now
  recognised by the real exit code (126 or 127) and real permission errors
  instead of matching error text: a relay that fails to start with "operation
  not permitted" now stops the pod instead of retrying forever, and unrelated
  errors that mention those words no longer stop it (PR #1276).

### Security

- **Go dependency update for GO-2026-7051:** The agent, API, operator,
  sentinel and module source fetcher, the capture sidecar, the DNS hub and
  record manager, and the tunnel images now use `golang.org/x/net` v0.64.0 or
  later, which fixes excessive CPU use when handling crafted internationalised
  domain names (GO-2026-7051). The tunnel images are also built with Go
  1.27.5 (PR #1274, PR #1275, PR #1276).
- **Dashboard dependency update for DOMPurify advisories:** The dashboard's
  npm dependencies now resolve the `dompurify` package to 3.5.1, which clears
  two `SAFE_FOR_TEMPLATES` sanitizer advisories (GHSA-hrxw-jjj6-2g2j,
  GHSA-qm7q-q8h9-jg8q) reported by dependency scanners. The code editor
  (Monaco) still ships its own bundled DOMPurify 3.4.17, which never enables
  `SAFE_FOR_TEMPLATES`, so no install was exposed (PR #1289).
- **Component dependency updates:** The SFTP endpoint now uses
  `golang.org/x/crypto` v0.61.0; the tunnel's Tailscale client moves to
  1.106.4 and the playit image to Alpine 3.25; the MCP server and DNS manager
  move to Kubernetes client 0.37.4; the capture sidecar is built with Go
  1.27.5.

## [0.6.1] — 2026-12-08

A pre-v1 patch release with the fixes merged since v0.6.0: modpack versions
for any Minecraft version with "All loaders", faster SFTP removes of many
files, backup archive uploads through the dashboard above 512 MiB, a theme
catalog you can open before the first install, and DNS status fixes. Nothing
breaking; read the one upgrade note if you do not use the chart's ingress-nginx
setup for the dashboard.

### Upgrade Notes

- **Backup uploads through another ingress controller:** The chart adds a
  `gameplane-backups-upload` Ingress that lifts the body-size limit for the
  backup upload route only. Ingress controllers other than ingress-nginx need
  an equivalent per-route body-size setting with request buffering off, or
  uploads above their default limit still fail; see the
  [install guide](https://github.com/GameplanePanel/Gameplane/blob/v0.6.1/docs/install.md) (PR #1248).

### Fixed

- **Install any modpack version with "All loaders":** With "All loaders" on in
  the Modpacks tab, a pack version built for a Minecraft version the module has
  no server version for (for example All the Mods 8 on 1.19.2 Forge, or 1.12.2
  Forge packs) is no longer hidden. Installing it switches the server to the
  closest server version with the same loader and the Java runtime that
  Minecraft version needs, and the pack installs its own Minecraft and loader
  version there. Versions whose loader has no server version on that Java
  runtime stay hidden, and so do CurseForge packs that need the Java 8 image
  until an admin shares the CurseForge key with game servers (see
  [Sharing the CurseForge key with game servers](https://github.com/GameplanePanel/Gameplane/blob/v0.6.1/docs/security.md#sharing-the-curseforge-key-with-game-servers))
  (PR #1260).
- **Faster SFTP removes of many files:** Removing many files over SFTP (such as
  `rm *` in a mods folder with hundreds of files) no longer checks each file
  through the API before the first delete. Each connection reuses its own
  folder listing for those checks, so a glob costs one API call per file
  instead of three, and files start disappearing right after the listing. A
  change made by another client can show in `stat` up to 5 seconds late. SFTP
  `rm` now only ever removes a file and `rmdir` only an empty folder, even if
  another client swapped one for the other since the listing (the agent's
  `/files/delete` takes a new `type=file|dir` parameter; a template that pins
  `spec.agent.image` to an older agent skips this check until the pin is
  updated). A connection caches at most 20,000 entries; a listing that would
  go past that is not cached and falls back to a check per file. See
  [Listing cache](https://github.com/GameplanePanel/Gameplane/blob/v0.6.1/docs/sftp.md#listing-cache) (PR #1252, PR #1261).
- **Backup archive uploads work through the dashboard proxy:** Restoring a
  server from an uploaded archive in the dashboard no longer stops at 512 MiB:
  the dashboard's nginx and the new `gameplane-backups-upload` Ingress now
  follow `backups.maxUploadSize` for that route and stream the upload to the
  API without buffering it, so a cancelled upload is recorded at once
  (PR #1248).
- **Theme catalog reachable before the first install, and unverified themes
  re-checked:** Settings → Theme now shows the Installed themes card with its
  Browse themes button even when you have installed no theme, so the theme
  catalog can be opened without typing its address. A theme whose signature
  check failed once (shown as Not verified, without previews and not
  installable) is now checked again at every refresh of its source, so it
  recovers on its own once its signature verifies. A restart that changes the
  official source's signing key also re-checks every official theme. A Not
  verified theme now also shows no Preview button and a disabled Install
  button in the catalog and on its page, instead of offering an install that
  the panel then refused (PR #1246).
- **DNS: zone counts, faster "Manager unreachable" and no stale DNS status:** A
  DNS zone at a provider now shows how many records Gameplane owns in it and
  when it last changed, updated after every record change; before, both kept
  the values from when the zone was added. A stopped DNS manager now shows as
  "Manager unreachable" within 2 minutes, as documented, instead of after up
  to 2 and a half minutes. After DNS is turned off for the cluster, game
  servers no longer keep the DNS status and reason from when it was on
  (PR #1249).

## [0.6.0] — 2026-12-03

A pre-v1 minor release with every change merged since v0.5.0: a theme
marketplace with 33 official themes, backup archives you can download and
restore from, DNS records for game servers through a new optional DNS layer,
safety backups before every restore, backup destinations that sign in to
SFTP, S3, B2 and Azure, and the fixes from three security reviews and a full
code audit. Read the upgrade notes below first: sixteen of them are breaking,
and several need a step before `helm upgrade`, most importantly https for
every credential-carrying URL, grants on external RCON Secrets, the registry
allow-list if you set one, and the new signing key if you pinned the old one.

### Upgrade Notes

- **Breaking: new signing key:** images, charts, official module bundles and
  official themes from v0.6.0 on are signed with a new cosign key,
  [`signing/cosign.pub`](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/signing/cosign.pub).
  The chart carries it in `defaultModuleSource.oci.verify.cosignPublicKey` and
  `themes.officialSource.verify.cosignPublicKey`, so nothing changes unless you
  set either value yourself: then replace it with the new key. Until a cluster
  runs the v0.6.0 chart it keeps the old key and cannot install module versions
  first published with v0.6.0. Verify v0.5.0 and older with
  `signing/2026-12-03-cosign-legacy.pub`; the old key signed the new one
  ([key rotation](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/key-rotation.md)).
- **Breaking: module and component repositories now use master:** The
  GameplanePanel module, website and component repositories renamed their
  default branch from `main` to `master`. If a git `ModuleSource` tracks
  `https://github.com/GameplanePanel/module.git` with `ref: main`, change it
  to `ref: master` (or, better, a release tag such as `v0.6.0`); the default
  chart values already pin a tag and need no change (PR #1120).
- **Breaking: git module sources default to master:** A git `ModuleSource`
  with no `spec.git.ref`, or an empty one, now indexes `master` instead of
  `main`, matching the GameplanePanel repositories' renamed default branch.
  Sources created with the old CRD default keep `ref: main` stored and are
  unaffected; a source stored with `ref: ""` now resolves to `master`, so set
  `ref: main` on it if its repository still uses `main`. For the chart's
  default source, the shipped values pin `defaultModuleSource.git.ref` to a
  release tag; if you cleared it, the chart now renders `master`, so set
  `defaultModuleSource.git.ref: main` in your Helm values instead of editing
  the resource (PR #1121).
- **Breaking: Grant access to external RCON Secret keys:** Before upgrading
  servers that use `rcon.passwordSecretRef`, annotate each external Secret
  with the GameServer UID and the permitted key. The operator checks this
  grant before creating or updating the workload, including servers running
  pinned template revisions. [Migration
  instructions](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/module-authoring.md#authorize-an-external-rcon-secret)
  (PR #1157).
- **Breaking: Game-managed RCON password files require Linux 5.6 or newer:**
  The agent resolves game-managed RCON password files on the game data volume
  at each connection. These files require Linux 5.6 or newer and must be
  regular files of at most 1 MiB. Separately mounted Kubernetes Secrets
  continue to rotate on reconnect (PR #1156).
- **Breaking: limited cold starts require a game readiness signal:** If you
  use a positive `operator.wakeStartLimit`, configure a game readiness probe
  or a declared A2S/RCON player query for each sleeping game, and update
  pinned agents that report those queries. The game now keeps its slot while
  its world loads. A game that cannot schedule can give its slot to another
  wake and retry later. The default limit of zero continues to allow unlimited
  wakes. [Wake configuration and
  qualification](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/wake-qualification.md)
  (PR #1163).
- **Breaking: rollout canaries require installed game-build evidence:**
  All-data backups now record the observed game image and the installed build
  when available. Restore stops before writing on a known mismatch. Backups
  made before this version still restore, with runtime compatibility reported
  as `Unknown` when the backup has no runtime record. Take a fresh stopped
  backup and rehearse with a module that exposes its installed build before
  certifying rollback or promoting a fleet with the updated canary. [Recovery
  instructions](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/operator-operations.md)
  (PR #1166).
- **Breaking: official module and theme signatures are verified by default:**
  The official module catalog and the official theme catalog now refuse any
  bundle that is not signed with the project key
  (`defaultModuleSource.oci.verify.enabled` and
  `themes.officialSource.verify.enabled` default to `true`). Nothing to do if
  you pull from the official registry. If `defaultModuleSource.oci.url` points
  at a mirror that was copied without its signatures, copy the signatures too
  or set `verify.enabled: false` before upgrading. Release and edge images now
  carry an SBOM and a build provenance statement, each release attaches
  `image-digests.yaml`, and the new `image.digests` chart value pins images by
  digest. A hardened hosting profile is in
  `charts/gameplane/examples/hardened-hosting-values.yaml`; see [Hardened
  hosting
  profile](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/security.md#hardened-hosting-profile)
  (PR #1184).
- **Breaking: audit fixes for trusted proxies, upload free space, restore
  checks, schema guard:** `--trusted-proxies` and the `api.trustedProxies`
  chart value were ignored; they now apply, so an install that sets a custom
  list starts using it after the upgrade. A custom list replaces the built-in
  defaults: before upgrading, check that it contains every ingress or proxy
  range the API must trust. Chunked uploads (every SFTP write) are refused
  when the game volume has less than 64 MiB free, and a restore is refused
  before the volume is cleared when the archive cannot fit or a link would
  point outside it. The API no longer starts on a database migrated by a newer
  version unless `GAMEPLANE_ALLOW_NEWER_SCHEMA=true` is set for an emergency
  rollback, and a Secret named `<server>-agent-tls` that Gameplane did not
  create now blocks that server until it is deleted or renamed. See
  [security](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/security.md)
  and
  [compatibility](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/compatibility.md)
  (PR #1193).
- **Breaking: stricter checks on remote kubeconfigs, imported themes and
  module tooling:** Remote cluster kubeconfigs that set `proxy-url`, or point
  at a cloud metadata or link-local address, are now refused in every install,
  and remote-cluster connections ignore `HTTPS_PROXY`/`HTTP_PROXY` and refuse
  those addresses when they dial; private addresses and
  `insecure-skip-tls-verify` still work in the Helm install. Before upgrading,
  remove `proxy-url` from registered kubeconfigs and make each remote API
  server reachable directly from the API and operator pods, or that cluster
  shows as Unhealthy (`BadKubeconfig`) until you do ([security
  model](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/security.md)).
  Custom CSS the sanitizer refuses is no longer previewed before the server
  rejects it. `gp-module validate` refuses symbolic links and requires an
  https `homepage`, and `gp-module package --registry` refuses a module name
  or tag that is not a valid OCI reference part. Translations nested more than
  32 levels deep are rejected. Restoring an uploaded backup archive onto an
  ext4 volume no longer fails on its `lost+found` folder (PR #1199).
- **Breaking: an existing data claim is no longer adopted silently:** A
  GameServer never takes over an existing `<server>-data`
  PersistentVolumeClaim it does not already control. Before, recreating a
  server next to an orphaned claim (after `kubectl delete --cascade=orphan`,
  or with a claim made by hand) adopted that claim and then deleted it, and
  its data, with the server. Now the server stays `Pending` with `Ready=False`
  (reason `DataClaimNotOwned`) and the claim is left alone. To reuse the data,
  annotate the claim `gameplane.local/reattach-to=<server name>`; to start
  empty, delete or rename it. Claims a server already owns are unaffected. See
  [Re-attach retained
  data](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/operator-operations.md#re-attach-retained-data)
  (PR #1208).
- **Breaking: operator.allowedImageRegistries now also covers template
  images:** When `operator.allowedImageRegistries` is set, the operator now
  refuses a server whose GameTemplate image, selected version image or
  template agent image is outside the list, not only a `spec.image` override.
  A user with the operator role can write GameTemplates, so before this a
  template could run an image from any registry. If you set the list, add the
  registries your modules pull from (for example `ghcr.io/gameplanepanel`,
  `docker.io/itzg`) before upgrading, or those servers stay refused with a
  workload policy condition. An empty list (the default) changes nothing. See
  [Hardened
  multi-tenant](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/hardened-multi-tenant.md)
  (PR #1209).
- **Breaking: Restores take a safety backup first and survive their backup
  being deleted:** Before a restore overwrites a server's data, Gameplane now
  takes a restic snapshot of what is there (tag `gameplane-pre-restore`) and
  starts the restore only once it succeeded; its ID is in the Restore's new
  `status.preRestoreSnapshot`, and a later failure message names it. Restic
  restores store it in the backup's repository; uploaded-archive restores
  store it in the server's own backup repository, else in the namespace's
  backup destination, and with neither run as before. Restores take longer. A
  restore from a repository whose credentials cannot write now stops before
  changing anything; grant write access or set
  `backups.preRestoreRecoveryPoint.enabled: false`. Each recovery point is
  removed after `backups.preRestoreRecoveryPoint.keepDays` (default 7; 0 keeps
  them). Set `backups.preRestoreRecoveryPoint.enabled: false` to restore
  without one. A restic restore also keeps a copy of what it needs from its
  backup, so deleting that backup while the restore runs no longer cancels it.
  Restores already running at upgrade keep the old behaviour. See [Restore one
  server](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/disaster-recovery.md#restore-one-server)
  (PR #1212).
- **Breaking: OIDC issuers, notification sinks, remote kubeconfig servers and
  the S3 audit endpoint must use https:** OIDC issuers, notification sink URLs
  (Discord, Slack, webhook, ntfy), remote cluster kubeconfig servers and the
  S3 audit endpoint must now be `https://`; plain `http://` is refused with no
  opt-in, and so are the authorization and token endpoints an issuer's
  discovery document names. The `api.audit.s3.insecure` chart value is
  removed; a leftover `--audit-s3-insecure` keeps the S3 audit sink off with
  an error. Before upgrading, move these endpoints to https: `helm upgrade`
  fails while `api.oidc.issuer` is `http://` or `api.audit.s3.insecure` is
  `true`, and saved values are refused when used, never rewritten (an
  `http://` dashboard provider cannot sign in and the authentication settings
  cannot be saved until it is fixed, an `http://` sink fails every delivery, a
  cluster with an `http://` server turns Unhealthy with `BadKubeconfig`). For
  a receiver with a private CA, set the new `api.trustedCA.configMapName`. See
  [URLs that carry
  credentials](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/security.md#urls-that-carry-credentials)
  (PR #1223).
- **Breaking: a custom audit webhook and a custom telemetry endpoint must use
  https:** `api.audit.webhook.url` and `api.telemetry.endpoint` must now be
  `https://`; plain `http://` is refused with no opt-in, and so is a redirect
  to http. Before upgrading, move these receivers to https: `helm upgrade`
  fails while either value is `http://`. Outside Helm, a
  `--audit-webhook-url=http://…` keeps the audit webhook off with an error
  (events still go to the database), and a `--telemetry-endpoint=http://…`
  stops the API at startup. The bundled audit syslog bridge and bundled
  telemetry receiver are unaffected. For a receiver with a private CA, set
  `api.trustedCA.configMapName`. See [URLs that carry
  credentials](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/security.md#urls-that-carry-credentials)
  (PR #1229).
- **Breaking: security and bug fixes from the November code audit:** The API
  no longer lets a user with servers:write delete another person's server
  through a forged ownerReference, keys login throttling on the IPv6 /64 and
  answers 503 instead of stalling when too many sign-ins queue, refuses
  readiness probes that arrive through a proxy, stops writing audit rows for
  unknown routes, and no longer turns off every sign-in method when an SSO
  role mapping is reset before any auth settings were saved. The operator no
  longer adopts a `<server>-rcon` Secret it did not create (delete or rename
  such a Secret so a new password is generated), uses the RCON or admin
  password a user typed into the server settings (Farming Simulator 25, Left 4
  Dead 2, Squad, The Isle) instead of silently replacing it, backs up servers
  with long names, caps module layer sizes and checks signatures through the
  SSRF guard. Dashboard file uploads now follow `files.maxUploadSize`, leaving
  the Files tab saves pending edits, archive restores refuse corrupted or
  crafted tar.gz files, SFTP no longer empties an existing file that a client
  opens without write or truncate flags, Minecraft transfer joins wake
  sleeping servers, and the FiveM, Farming Simulator 25 and Euro Truck
  Simulator 2 images install and start their server (PR #1126).
- **Dashboard and SFTP file access in additional game namespaces:** The chart
  now passes `nativeRBAC.additionalAPIGameNamespaces` to the API as its
  namespace allow-list, and installs the control-plane access NetworkPolicies
  (`allow-api-to-agent`, `allow-api-to-files`, `allow-api-to-archive-workers`,
  plus the capture and Prometheus rules when enabled) in every namespace of
  `operator.gameNamespaces`. Before, a server in an additional namespace could
  be opened over SFTP but its files could not be listed, and the dashboard
  refused the namespace. If you already created policies with those names in
  an additional namespace, delete them or let Helm adopt them before
  upgrading. See
  [Installing](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/install.md)
  and [Native Kubernetes
  permissions](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/native-rbac.md)
  (PR #1172).
- **Upload restore works on remote clusters:** Restoring an uploaded backup
  archive to a server on a remote (gateway) cluster always failed with
  "restore lookup unavailable", because the gateway was not allowed to read
  Restore objects. The gateway Role now has read access to Restores. Upgrade
  the chart on each remote cluster to get the fix. See [gateway
  install](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/gateway-install.md)
  (PR #1205).
- **SFTP, S3, B2 and Azure backup destinations can sign in:** Backup
  destinations now take what restic needs to reach the repository. An `sftp:`
  destination takes an SSH private key (without a passphrase) and the server's
  `known_hosts` lines; Gameplane only connects to a host key listed there.
  `s3:`, `b2:` and `azure:` destinations take their access keys, which the
  backup, restore and download jobs now receive; before, these jobs only got
  the repository address and password, so SFTP never worked and S3, B2 and
  Azure only worked where the cluster granted access by itself. Save existing
  destinations again in the dashboard with their keys (PR #1239).
- **Offline Helm renders include the wake-only admission policy:** Applying
  manifests from `helm template` now installs the policy and binding that
  restrict a wake proxy to requesting a wake for its game server. Re-render
  and apply the chart to update an existing offline-rendered installation.
  [Argo CD delivery
  guide](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/argocd.md)
  (PR #1155).
- **Game servers keep serving while their wake listener starts:** An idle game
  behind a ClusterIP, NodePort or LoadBalancer stays reachable while the wake
  sentinel starts and the Service updates its endpoints. A player joining
  during that handoff cancels sleep. The server's idle status explains a
  delayed handoff. If you pin a custom sentinel image, update it with the
  operator so it includes the new `/sentinel-ready` probe (PR #1162).
- **Source-chart installs default to rolling edge images:** With `image.tag`
  empty, the checkout chart selects `:edge` and pulls those images on each
  container start. This default tracks current `master`. For a release
  checkout, set `image.tag` to that release tag. For an older commit, pin
  images built from that commit. Published OCI charts select their matching
  release images automatically. [Source checkout
  instructions](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/install.md#install-from-a-source-checkout)
  (PR #1165).

- **Official themes need the themes release:** the chart lists 33 official
  themes under `themes.officialSource.themes`, published from
  [GameplanePanel/themes](https://github.com/GameplanePanel/themes) at
  `ghcr.io/gameplanepanel/gameplane-themes`. Air-gapped installs that do not
  mirror that registry set `themes.officialSource.enabled: false`
  (PRs #1135, #1148).
- **Database migration:** the API adds the theme marketplace tables
  (migration 028) on startup. Back up the panel database first, as for every
  upgrade.

### Added

- **Theme marketplace API and the themes:manage permission:** The API can now
  index theme sources (OCI registry, git, HTTP archive or local folder), list
  their themes, and let each user install, update and remove themes for
  themselves. Theme sources are managed by admins and by roles granted the new
  `themes:manage` permission. The official theme source is configured under
  the new Helm value `themes.officialSource` (`enabled`, `url`, `themes`,
  `verify.enabled`, `verify.cosignPublicKey`), is verified with the same
  cosign key as modules, and is reconciled from the chart on every start. A
  private source names a Secret the admin creates in the credentials namespace
  (`credentialSecret`), the same way module sources name theirs; the panel
  only reads it. Theme sources reach private network addresses under the same
  rule as module sources. Set `themes.officialSource.enabled: false` on
  air-gapped installs that do not mirror it (PR #1135).
- **gp-module theme commands for theme authors:** `gp-module theme` can now
  scaffold, convert, validate, preview and package theme bundles for the theme
  marketplace. See the theme author guide in `docs/themes.md` (PR #1136).
- **Theme marketplace in the dashboard:** Users can browse the theme catalog,
  preview a theme across the dashboard before installing it, and install,
  update, select and remove themes from their own settings. Admins and roles
  with `themes:manage` get a Theme sources page to add, edit, refresh, enable
  and remove sources. A private source names a pull secret (OCI) or
  credentials secret (git, HTTP) that the admin creates, the same way as
  module sources (PR #1141).
- **33 official themes in the theme catalog:** The official theme source now
  lists 33 themes from
  [GameplanePanel/themes](https://github.com/GameplanePanel/themes): color
  palettes such as Nord, Dracula, Catppuccin, Gruvbox and Solarized, plus
  layout, shape, type and motion themes. They show up in the Theme catalog
  (Settings → Theme) after the upgrade; nothing to configure. Installs that
  set `themes.officialSource.themes` themselves keep their own list (PR
  #1148).
- **Download backups as archives and restore from an uploaded archive:** A
  finished restic backup can now be downloaded as a `.tar.gz` or `.zip` file
  (`backups:read`), and a server can be restored from an uploaded archive,
  either one Gameplane made or a plain copy of a server's data folder
  (`backups:restore`). Uploads are unpacked and checked on a temporary staging
  volume, and nothing on the server changes until you confirm. The chart
  installs the new `BackupExport` CRD on upgrade and adds the Helm values
  `backups.maxUploadSize` (default `20Gi`),
  `backups.uploadStagingStorageClass` (default: the cluster's default storage
  class), `backups.maxConcurrentExports` (default 3) and `backups.exportTTL`
  (default 1h). See "Backup archives: download and upload" in
  `docs/operator-operations.md` (PRs #1117, #1122).
- **Uploaded archives keep their top folder unless you choose otherwise:**
  When every file of an uploaded plain archive sits in one folder (a zipped
  `world` folder, for example), Gameplane no longer drops that folder
  silently. The review step names the folder and asks whether to keep it on
  the data volume or to use only its contents; you must pick one before
  confirming. API clients send `dropTopFolder` to `POST
  /restores/{name}:confirm` for such an archive. The `Restore` CRD gains two
  optional fields; nothing to do when upgrading (PR #1187).
- **Download a backup from its details drawer:** The backup details drawer now
  has a Download button for finished restic backups, so you no longer have to
  close the drawer to reach the Download button in the backup's row. For
  volume-snapshot backups the drawer explains that they stay inside the
  storage system and cannot be downloaded (PR #1236).
- **DNS record CRDs and per-server record sets (spec 046, first part):** Adds
  the `DNSZone` and `DNSRecordSet` CRDs, the GameServer fields
  `spec.networking.dns` (`publish`, `publicMappings`) and `status.dns`, the
  `DNSPublished` condition, and `spec.srv` on GameTemplate. With the new
  operator flag `--dns-enabled` (off by default) the operator writes a
  `DNSRecordSet` for each game server that has a hostname, has publication on,
  and has at least one record whose public address is known: its address
  record and its template's SRV records. A record whose address or public port
  is not known is left out, and the server's `status.dns.reason` says why.
  Nothing publishes these records until the DNS hub ships, so existing
  installs see no change; the ExternalDNS hostname hint stays as it is (PR
  #1171).
- **DNS zones and records in the API:** Admins can connect DNS zones and
  manage their records through new `/dns` routes of the API: add a zone for
  Cloudflare, OVH, Hetzner, an RFC 2136 server or a zone hosted by Gameplane,
  add or edit records by hand, and import a zone file once. The routes do
  nothing until DNS is turned on in the Helm chart (PR #1191).
- **DNS zones in the dashboard:** Admins get a "DNS zones" section in Admin
  settings to connect zones (Cloudflare, OVH, Hetzner, RFC 2136 or a zone
  hosted by Gameplane), check them, edit hosted records and import a zone
  file. Each server's Networking settings show the DNS records published for
  it and a "Publish to DNS" switch. The screens stay empty until DNS is turned
  on in the Helm chart (PR #1194).
- **DNS hub and record managers in the chart:** The chart can now install the
  DNS layer that publishes server hostnames: set `dns.enabled=true` and enable
  at least one manager under `dns.managers` (`cloudflare`, `ovh`, `hetzner`,
  `rfc2136` or the hosted `zone` manager). It is off by default. Each
  provider's credentials are kept in a namespace of their own that the chart
  creates (the control-plane namespace plus `-dns-<provider>`), and TSIG keys
  of hosted zones in the control-plane namespace plus `-dns`; each manager can
  read Secrets in its own namespace only. Two new images, `dns-hub` and
  `dns-manager`, are published with each release. See
  [Install](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/install.md)
  (PR #1196).
- **DNS records for dual-stack servers:** A game server whose load balancer or
  node has both an IPv4 and an IPv6 address now gets both an A and an AAAA
  record for its hostname. Before, only the first address was published (PR
  #1202).
- **gp-module checks SRV entries in templates:** `gp-module validate` now
  checks the `spec.srv` entries of a module template (service label, protocol
  and port name), so a wrong SRV entry is caught before the module is
  published. See [DNS SRV
  records](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/module-authoring.md)
  (PR #1192).
- **Minecraft modules declare their SRV record:** The minecraft-java (2.14.0)
  and minecraft-proxy (1.1.0) modules now declare the `_minecraft._tcp` SRV
  record for their game port. With DNS publishing enabled and a DNS hostname
  on the server, players join with the bare hostname, whatever port the server
  is published on. Without DNS publishing nothing changes (PR #1195).
- **Backups show how much data they hold:** Backups now record the size of the
  data they hold in a new `status.dataSize` field: the bytes Restic processed,
  or for CSI snapshots the disk use the agent reported when the snapshot
  completed. The dashboard shows that size, with the space a backup added as a
  second line, and the Backups tab card is now "Total data size". Restic
  backups taken before the upgrade keep their recorded size as their data
  size. Volume snapshots taken before the upgrade have no data size: they show
  "volume size" and are left out of the total, which says how many backups it
  covers (PR #1119).
- **Browse modpacks for every loader:** The Modpacks tab now has an "All
  loaders" switch. Turned on, it lists packs for every loader and Minecraft
  version, not only the ones that match the server's current version, so a
  Fabric server can find NeoForge packs such as FTB Evolution 2. The version
  picker then shows which server version each pack version runs on. Installing
  a version for another loader or Minecraft version also switches the server
  to that version, and the confirmation says so (PR #1114).
- **Safer DNS zone changes and an audit retention option for strict
  compliance:** A DNS zone update whose new credentials cannot be saved no
  longer leaves its other changes applied: the zone is put back, or the error
  names the fields that were saved. A failed multi-cluster zone create removes
  only the objects it created and records anything it could not remove in the
  audit log. The new `api.audit.retentionKeepUndelivered` setting (off by
  default) stops audit retention from deleting events the audit webhook has
  not delivered yet; see [the audit log
  docs](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/install.md#audit-log)
  (PR #1226).
- **Audit log shows the reason and SFTP source:** The audit log page now shows
  each row's reason under the action, such as a security override's before and
  after values and its risky marker, with the full text in a tooltip. Changes
  made through the SFTP endpoint carry an SFTP chip (PR #1230).

- **Module updates:** minecraft-java 2.14.0 (FTB install marker, SRV
  record), minecraft-proxy 1.1.0 (SRV record), FiveM, Farming Simulator 25
  and Euro Truck Simulator 2 templates that start their server, and French
  translations for minecraft-java, terraria and valheim from Weblate. An
  installed module keeps its current version until you upgrade it.

### Changed

- **Clearer Servers, Logs and Resources screens:** The Servers summary cards
  each have their own colour and show warnings as an amber badge, row actions
  are easier to see, and every status pill now has a coloured dot. Buttons,
  inputs and tabs use 12 px corners, and tab lists no longer wrap. The Logs
  toolbar has two rows with coloured log levels and counts. Resource sliders
  fill up to the handle, and storage size is entered as a number and a unit
  (PR #1119).
- **Share link details and module catalog filters:** Public share cards show
  the panel’s instance name and the server description beneath the centered
  server name. The connection address prefers a published game hostname when
  one is available. In Modules, the source and workload cluster selectors are
  under Filters beside search, and categories wrap to fit the page. Cluster
  cards now offer View Details, View Nodes and View Servers in that order (PR
  #1147).
- **Backup details panel fills the window height:** The backup details side
  panel was fixed at 760px high. It now uses the full window height, so its
  content no longer scrolls when there is room, and the Delete and Restore
  buttons stay visible on short windows (PR #1152).
- **Audit webhook keeps every event; warning while autosave may be off:** The
  audit webhook now delivers events in order from the audit table and retries
  until the receiver accepts them, so a receiver outage or an API restart
  delays events instead of losing them. Each event carries its row `id` and
  `hash` (also sent as the `Idempotency-Key` header) so receivers can drop the
  repeat that can follow a restart. Events that `api.audit.retentionDays`
  removes before delivery are counted as `dropped`. `helm install` and `helm
  upgrade` now say when the cluster runs the compatibility network profile
  (strict networking or tenant isolation off) and point to the hardened
  hosting profile. The server page now shows a warning while a removed backup
  may have left autosave off, until the operator confirms saving is back.
  [Install
  guide](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/install.md)
  (PR #1200).
- **Give nonfreezing Restic backups the remaining Job time:** Large live
  backups can continue past the freeze timeout when the game only flushes its
  saves or explicitly reports that it cannot pause them. A paused game still
  has the shorter freeze limit, and a worker retry keeps the original deadline
  (PR #1160).
- **Restore and wipe bound volumes on tainted game workers:** Restic restore
  and wipe Jobs can now run on the configured game pool when a local volume is
  already bound there. To recover a volume on a differently tainted former
  pool, add its exact taint key and value to
  `operator.gameWorkloadPolicy.recoveryPools`. [Recovery
  placement](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/production-placement.md#recovering-volumes-on-a-former-game-worker-pool)
  (PR #1164).
- **Smaller attack surface in the split components and module validator:** The
  tunnel, capture-sidecar, sftp and MCP server images drop dead code, and the
  tunnel images no longer declare an unused `25565` port. The capture sidecar
  no longer accepts the `-listen`, `-tls-*`, `-capture-dir` and
  `-capture-volume-budget-bytes` flags, which the operator never passed; it
  keeps reading the same environment variables and defaults. The module
  repository's `validate.py` drops its unused `--json`, `--strict` and
  `--skip-offline` flags. Nothing changes for installs managed by the chart
  (PR #1143).

### Fixed

- **FiveM, Farming Simulator 25 and Euro Truck Simulator 2 servers start
  again:** The FiveM, Farming Simulator 25 and Euro Truck Simulator 2 modules
  now use images that install or find the game instead of idling or
  crash-looping. FiveM downloads a pinned, checksum-verified FXServer build on
  first start. Euro Truck Simulator 2 installs the dedicated server with
  SteamCMD into its volume, now mounted at `/data` and run as UID 10000; its
  logon token uses App ID 227300. Farming Simulator 25 needs your licensed
  server files uploaded into the volume with the Files tab or SFTP before the
  first start (PR #1145).
- **Fixed the version list of FTB and CurseForge modpacks:** Choosing a
  version for an FTB or CurseForge modpack in the Modpacks tab failed with a
  502 error, because the dashboard asked for the versions by the pack's slug
  and both registries only list versions by numeric id. The dashboard now
  sends the FTB pack id, and the API resolves a CurseForge slug to its id
  first (PR #1153).
- **FTB modpacks install again when the mods folder is empty:** An FTB pack
  could start with an empty mods folder and crash on missing mods after the
  pack was removed and installed again at the same version, or after the
  server version was changed. Templates can now list the image's install
  marker files (`modpacks.installMarkers`); Gameplane deletes them before a
  start when the mods folder is empty, so the pack is installed again. The fix
  needs the minecraft-java module 2.13.1, and FTB servers restart once when
  that module version arrives. See [Mod
  registry](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/module-authoring.md)
  (PR #1154).
- **minecraft-java 2.13.1 declares the FTB install marker:** the bundled
  minecraft-java module lists `.ftb-installed` under
  `modpacks.installMarkers` for FTB packs, so together with the operator
  change above an FTB pack whose mods folder is empty is installed again on
  the next start. FTB servers restart once when the new module version
  reaches them (PR #1169).
- **Modpack fixes: Modrinth loader filter, changes on a hung server:** The
  version picker of a Modrinth modpack listed every version of the pack on the
  server's Minecraft version, whatever its loader, so a Forge server was
  offered Fabric-only versions that could not start. The list now holds only
  the versions for the server's own loader. Turn on "All loaders" to see the
  others with the server version each one needs. A modpack install, version
  change or Remove no longer stays on "Applying" when the server's current pod
  hangs without becoming ready: the operator now replaces that pod so the
  change goes through, where before you had to stop and start the server (PR
  #1173).
- **Refused security overrides show as pending in restricted mode:** With
  `podSecurity.enforceRestricted: true`, saving a security override that
  restricted mode refuses on a running server (for example "use image default"
  for the run-as user) marked the server failed but left its security status
  stale. The status now shows the saved value as waiting for the next restart,
  next to the values the server still runs with. Nothing to do on upgrade (PR
  #1174).
- **Backups no longer fail on files only the game's user may read:** Backup
  and restore jobs now run as the game server's own user and group, so a file
  that only its owner may read (Minecraft writes `level.dat` that way) no
  longer fails the backup with "permission denied", and restored files belong
  to the game's user again. Servers that run as root or with the image's
  default user keep the standard job user 65532. The download window also
  closes as soon as you press Download and a note above the backups table says
  the browser has the download, in place of a fixed 30 second wait. Nothing to
  do when upgrading (PR #1170).
- **Backup uploads and downloads no longer hang when the worker is not
  reachable yet:** Uploading a backup archive to restore from, or downloading
  one, could hang for about two minutes and then fail when the first
  connection to the freshly started worker was dropped. The API now gives up
  on a dropped connection after 5 seconds and retries it for up to 15 seconds.
  Nothing to configure (PR #1151).
- **Failed backup archive exports now say what restic reported:** When a
  backup archive download failed while the archive was being built, the
  export's status message only gave the symptom, such as "invalid tar header".
  It now also carries restic's exit error and the end of its error output, so
  the cause is visible on the BackupExport. The text sent to the person
  downloading is unchanged. Nothing to configure (PR #1167).
- **Capture downloads no longer fail when one connection attempt is dropped:**
  Downloading a network capture could fail with "capture sidecar is
  unreachable" (504) when the first connection to the capture sidecar was
  dropped. The API now retries the connection for up to 15 seconds before
  giving up. Nothing to configure (PR #1168).
- **Recover autosave before releasing a backup's lifecycle owner:** The
  operator checks the original game process when a backup still owes an
  autosave resume, even if the backup carries an old completion marker. The
  panel and Kubernetes admission protect the operator's lifecycle annotations
  on backups and restores (PR #1158).
- **CSI restores check the target data volume:** A CSI restore requires a free
  target PVC name and records the bound claim and source snapshot before
  reporting success. If a claim already exists, the Restore identifies it so
  you can choose another server name. [Operator
  guide](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/operator-operations.md)
  (PR #1159).
- **Resume autosave after a live backup is deleted:** If a backup disappears
  while autosave is paused, the operator now retries save-on when the agent
  reconnects. The GameServer reports unresolved recovery in its
  `RecoveryIntervention` condition and preserves the server's current power
  settings. [Operator
  operations](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/operator-operations.md#shared-operation-ownership)
  (PR #1161).
- **Game version in backup downloads, and servers named like a Service start
  again:** A downloaded backup of a server's main volume now names the
  template revision and game version it was taken from, so an upload can show
  the version and warn about an older one. Game pods no longer receive
  Kubernetes service link variables: a server named `mc` received
  `MC_PORT=tcp://…`, which the Minecraft image read as its own setting, and
  never started. Running servers pick this up the next time they are stopped
  and started (PR #1222).
- **SFTP uploads from the OpenSSH `sftp` command no longer fail on fast
  links:** A plain `put` with the OpenSSH `sftp` command could stop with
  "write remote: Failure" on a fast connection, because the SFTP endpoint gave
  up when more than 16 parts of the file arrived out of order. It now accepts
  the 64 parts OpenSSH sends at once. The docs also explain that Ctrl-C during
  an OpenSSH upload keeps the part already sent, while a dropped connection
  keeps nothing ([SFTP
  access](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/sftp.md))
  (PR #1224).
- **DNS zones page shows "not enabled" instead of "forbidden":** On a cluster
  where the DNS layer is off (`dns.enabled=false`, the default), the DNS zones
  page said "Could not load the zones of <cluster>: forbidden" even for an
  admin. It now treats that cluster as having no DNS layer, like a cluster
  without the DNS resources (PR #1235).
- **Canary rollouts no longer halt on routine status updates:** The
  `hack/rollout/canary.py` runner guarded its GameServer patches on the
  resource version, so a status update from the operator between reading and
  patching a server halted the rollout with "the server rejected our request".
  Patches now check the server's identity and spec generation instead, which
  still stops on a real concurrent change (PR #1204).

### Security

- **Open streams close when access is revoked on SQLite, and stalled request
  bodies time out:** On installs that use SQLite (the default), a console,
  log, live event or file stream that was already open kept working after
  logout, session expiry, a password reset or the removal of a role or server
  grant. Every open stream is now re-checked every 5 seconds, as PostgreSQL
  installs already did, and is closed when its session or permission is gone.
  The API also closes a connection whose request body stalls for 60 seconds
  (large uploads may take as long as they need while data keeps arriving) and
  keep-alive connections idle for 2 minutes. See
  [Security](https://github.com/GameplanePanel/Gameplane/blob/v0.6.0/docs/security.md)
  (PR #1185).
- **Bounded rate limiter, safer agent certificates, restore and upload space
  checks:** The API keeps at most 100,000 in-memory rate-limiter buckets per
  budget and evicts the least recently used one at the cap; `/metrics` adds
  `gameplane_api_ratelimit_buckets` and
  `gameplane_api_ratelimit_bucket_evictions_total`. The operator reissues an
  agent TLS Secret whose key does not match its certificate or whose `ca.crt`
  is not the current CA. An uploaded-archive restore now checks every volume,
  against the space actually usable, before it replaces any of them. Every
  file upload, including dashboard uploads of a known size, now checks for a
  64 MiB free-space margin on the server's volume and is refused on a nearly
  full one; the margin is a best-effort safeguard, since the game and other
  writers can still use the space (PR #1211).
- **Web image ships patched OpenSSL:** The dashboard (web) image now upgrades
  `libcrypto3` and `libssl3` past 3.5.9-r0, fixing CVE-2026-124709 (a denial
  of service in QUIC stream handling) that its nginx Alpine base image still
  carries (PR #1217).
- **Web image ships patched BusyBox:** The dashboard (web) image now requires
  `busybox`, `busybox-binsh` and `ssl_client` 1.37.0-r32 or later, fixing
  CVE-2026-140044 that its nginx Alpine base image still carries (PR #1232).

## [0.5.0] — 2026-11-25

A pre-v1 minor release with every change merged since v0.4.3: SFTP access to
game server files, CurseForge and FTB modpacks with pinned versions, personal
MCP tokens, SSO group role rules, per-server security overrides, backup
schedule and destination management from more places, and a security review
of every component. Read the upgrade notes below first; six of them change
behaviour.

### Upgrade Notes

- **Breaking: the chart installs its CRDs and ModuleSources from hooks:** the
  packaged chart no longer bundles the `gameplane-crds` subchart, which makes
  it small enough for a k3s `HelmChart`'s `chartContent`. The
  `crds.autoApply` hook now installs the CRDs on every install as well as
  every upgrade, so air-gapped clusters must mirror `crds.autoApply.image`. A
  second hook applies the default and upload ModuleSources with
  `helm.sh/resource-policy: keep`: they survive the upgrade, but
  `helm uninstall` no longer removes them, and turning
  `defaultModuleSource.enabled` off no longer deletes the existing one. If you
  set `crds.autoApply.enabled=false`, install the CRDs first from the
  `gameplane-crds` chart. See
  [Helm CRD caveat](https://github.com/GameplanePanel/Gameplane/blob/v0.5.0/docs/install.md#helm-crd-caveat)
  (PR #1087).
- **Breaking: operator and chart security hardening:** a server exposed with
  `Hostport` can no longer bind a port below 1024 or a port the node itself
  uses (Kubernetes API server, kubelet, etcd, flannel); it shows Failed with
  the reason. No official module is affected; before upgrading, move any
  custom-module server that advertises such a port to NodePort or
  LoadBalancer. Restore, forget, frp and Tailscale tunnel pods no longer mount
  a Kubernetes API token, and the CRD install hook can only change
  Gameplane's own CRDs. A remote SFTP endpoint's `sftp.apiURL` must now be an
  `https://` URL (PRs #1092, #1093).
- **Breaking: tunnel relays dial public addresses only; wake proxies are
  isolated per server:** outside `networkPolicies.tenantIsolation`, a tunnel
  relay reaches its provider (frp, Tailscale, playit) on public addresses
  only, and its advertised ports on its own game server only. A frp server set
  by IP address keeps working; before upgrading, add a LAN frp server reached
  by hostname to `networkPolicies.tunnelEgress.allowCIDRs` (for example
  `192.168.1.20/32`). A template can no longer advertise TCP 8090, 9090 or
  9091 (the agent and capture ports), and `spec.serviceAccountName` can no
  longer name another component's or another server's ServiceAccount, or a
  Helm-managed one. Every server whose template advertises a port now gets
  per-server wake proxy isolation by default (what `sentinelIsolation: true`
  used to opt into). Running game servers take this at their next start, so
  the upgrade restarts no game; wake proxies and playit tunnel pods restart
  once (PR #1098).
- **Breaking: backup retention only prunes its own, restorable backups:** a
  schedule now prunes only backups it can prove it created for the server
  that exists now, and ignores a finished backup that has no snapshot ID yet
  (shown as "Awaiting snapshot ID"). Backups made before this upgrade are no
  longer pruned automatically; see
  [Scheduled backup retention and provenance](https://github.com/GameplanePanel/Gameplane/blob/v0.5.0/docs/operator-operations.md#scheduled-backup-retention-and-provenance)
  to check and retire them. Roll back the operator only together with its
  CRDs: an older operator cannot update scheduled Backups under the new Backup
  CRD. Fixes #960 and #961 (PR #1102).
- **Breaking: the MCP server no longer reads every namespace:** the
  break-glass MCP server (`mcpServer.enabled`) loses its cluster-wide
  ClusterRole for Pods, Events and pod logs; the chart removes the old
  `<release>-mcp-server-read` ClusterRole and ClusterRoleBinding on upgrade.
  Break-glass reads now cover the release namespace and the managed game
  namespaces only. Use a personal MCP token for per-user reads across
  clusters. See
  [mcp-server](https://github.com/GameplanePanel/Gameplane/blob/v0.5.0/docs/security.md#mcp-server-optional)
  (PR #1046).
- **Breaking: default git module source moves to the v0.5.0 module tag:** the
  chart's `defaultModuleSource.git.ref` now points at the module repository's
  `v0.5.0` tag instead of `v0.4.1`. This only affects installs that set
  `defaultModuleSource.type: git`; the default `oci` source is unaffected. A
  git source serves one version per module, so these modules change version:
  minecraft-java 2.13.0, palworld 1.4.0 and valheim 2.4.0 (minecraft-proxy
  1.0.0 is new). The source only serves the version at its ref, so after the
  chart upgrade an installed Module of these games shows `Failed` with
  `VersionUnavailable` until you repin it to the new version, which clears it.
  Repinning first does not help, because the old ref does not serve the new
  version. Repin right after `helm upgrade`, or move to the `oci` source,
  which keeps every published version.
- **Modpack API answers 202:** `POST /servers/{name}/modpack` now answers
  `202 Accepted` with the modpack view (phase `Pending`) instead of
  `200 {"ok":true}`, and `409` while a previous change is still in progress.
  Servers already running an unpinned Modrinth pack are pinned to their
  installed version at the next quiet moment (no players online), with one
  restart (PR #1055).
- **Server names Kubernetes cannot use are refused:** creating or cloning a
  server whose name starts with a digit (such as `7d2d`) or is longer than 57
  characters is refused. An existing server with such a name now shows Failed
  with the reason. Such a server never got a pod, so it never ran a game;
  delete it and create it again with a name that starts with a letter. If you
  uploaded files to it, deleting it also deletes its volumes (PR #1082).
- **Run `helm upgrade` on every cluster** so each one gets its new security
  settings for per-server security overrides (PR #977). The API adds the
  `users.sftp_username` column (migration 027) on startup.

### Added

- **SFTP access to game server files:** an optional component, off by
  default. Set `sftp.enabled=true` (and `sftp.serviceType`,
  `sftp.publicAddress` for outside access) to browse, upload and download
  server files with FileZilla, WinSCP or `sftp`. Every login and file change
  goes through the API as the signed-in user, so Files tab permissions and the
  audit log (source `sftp`) apply. Users add SSH keys or generate an SFTP
  password under **Settings, SFTP**, where they also see and can change their
  SFTP username (the display name by default, the panel username when that is
  taken or unusable; a panel username always wins at login). SSO accounts can
  log in, and an unregistered SSH key falls back to the password prompt.
  Admins can revoke credentials in Users, and remote clusters get their own
  endpoint under Clusters. Uploads from SFTP and the Files tab now stream and
  are capped by `files.maxUploadSize` (default `20Gi`), and
  `operator.filesIdleTimeout` (default `10m`) sets how long a file-only pod
  stays up for a stopped server. See
  [SFTP access](https://github.com/GameplanePanel/Gameplane/blob/v0.5.0/docs/sftp.md)
  (PRs #1074, #1086, #1089, #1096).
- **CurseForge and FTB modpacks with pinned versions:** the Modpacks tab can
  install, pin and remove modpacks from Modrinth, CurseForge and Feed The
  Beast, each pinned to a chosen version so a restart never upgrades a pack by
  surprise. The operator applies the pack recorded in the new
  `GameServer.spec.modpack` field, with an optional backup first; removing a
  pack empties the mods folder and keeps the world. Files CurseForge blocks
  from automatic download are listed with links and the `downloads/` path to
  upload them to. Admins can share the CurseForge key with servers on images
  without a built-in key under **Admin settings, Mod registries**; see
  [the residual risk](https://github.com/GameplanePanel/Gameplane/blob/v0.5.0/docs/security.md#sharing-the-curseforge-key-with-game-servers).
  Module authors get new template fields and the `ftb` provider (PR #1055).
- **Personal MCP tokens:** every signed-in user can create, copy and revoke
  personal MCP tokens under **Settings, MCP tokens** (also in the user menu),
  for a read-only MCP client. A token lasts 7, 30, 90 or 365 days, is shown
  once with a ready-to-paste client configuration, and never grants more than
  its owner's permissions. Admins see and revoke a user's tokens from Users &
  RBAC. The API adds `/users/me/mcp-tokens` and read routes for pods, events
  and pod logs (`/pods`, `/pods/{name}`, `/kube-events`,
  `/servers/{name}/pods`, `/servers/{name}/logs/pod/tail`) (PRs #1045,
  #1067).
- **SSO group role rules:** an SSO provider maps IdP groups to roles with an
  ordered list of rules (`api.oidc.roleRules`), and a rule can name any role,
  including custom roles. The first matching rule wins. The old
  `roleMappings` keys keep working but cannot be combined with `roleRules` on
  the same provider. A role changed by hand on the Users page is now kept at
  sign-in, and an admin can return a user to SSO control. Existing users keep
  their roles: SSO-linked users start as SSO-managed, all others as set by
  hand. Each SSO sign-in writes an audit event with the matched rule
  (PR #1040).
- **Per-server security overrides with module defaults:** modules can set the
  run-as user, run-as group, filesystem group and volume ownership check for
  their game, and a server owner with the new `servers:security` permission
  can override each one in the create-server wizard and the server's Settings.
  Overrides apply on the next restart. Root overrides are off by default and
  allowed per cluster under **Clusters, cluster, Configuration, Security**. The
  volume ownership check now defaults to "only when wrong", which starts
  servers with large volumes faster (PR #977).
- **Default player hostname per template:** the Helm value
  `operator.templateHostnames` assigns a default hostname to NodePort and
  LoadBalancer servers of a given template; a hostname set on a server wins.
  See
  [A hostname as the server's address](https://github.com/GameplanePanel/Gameplane/blob/v0.5.0/docs/networking.md#a-hostname-as-the-servers-address)
  (PR #1061).
- **Backup schedules and destinations from more places:** a server's
  **Backups** tab can edit and delete its schedules, and **Managed by server
  settings** opens the settings behind its automatic schedule. The Backups
  page has a new Destinations tab listing each cluster's destinations, filtered
  by the cluster filter. **Settings, Scheduled backups** and the **Back up
  now** dialog link to the server's cluster and namespace destinations
  (PRs #1060, #1062, #1105).
- **Change wake access on an existing share link:** server owners can turn
  wake access on or off in **Settings, Share links**; the change applies to
  everyone who already has the URL (PR #1059).
- **Module updates:** minecraft-java 2.13.0 with CurseForge and FTB modpack
  installs and version pins (needs Gameplane 0.5.0), a new Minecraft Proxy
  module, a Valheim player count read from the Steam query, and palworld 1.4.0
  with risky-setting markers and an ownership check for security overrides. An
  installed module keeps its current version until you upgrade it (PR #1064).
- **Every official module in the default catalog:** the chart's default OCI
  catalog (`defaultModuleSource.oci.modules`) now lists all 30 official
  modules. Before, it left out 14 published ones, so a default install could
  not see ark-survival-evolved, arma-reforger, beammp, euro-truck-simulator-2,
  farming-simulator-25, fivem, left-4-dead-2, minecraft-proxy,
  mount-and-blade-2-bannerlord, nuclear-option, squad, team-fortress-2,
  the-isle or tmodloader. They appear on the Modules page after the upgrade.
  Telemetry counts them as official games instead of custom ones (PR #1107).

### Changed

- **Server collaborators see the Mods and Modpacks tabs:** a server's owner
  and collaborators no longer need the cluster-wide `templates:read`
  permission to see the Mods, Modpacks and Console tabs of the servers they
  work on (PR #1103).
- **Cluster View nodes opens the Nodes tab:** on a cluster's Overview tab,
  **View nodes** opens that cluster's Nodes tab instead of the fleet-wide Nodes
  page (PR #1104).
- **French translation updated** from Weblate (PR #1069).

### Fixed

- **Kubernetes rejections show on the server:** when Kubernetes rejects a
  resource the operator creates for a server, the reason now shows on the
  server instead of only in the operator log (PR #1082).
- **MCP server keeps the unavailable-cluster warning:** `list_events` across
  clusters with more than 100 events still names the clusters it could not
  read, after the truncation notice (PR #1081).
- **Selected settings section is pink again** in both themes, like the main
  sidebar (PR #1100).

### Security

- **API fixes:** backup destination URLs no longer show an embedded restic
  password to read-only users, transferring a server revokes its share links,
  mod registry API keys are no longer sent along when a provider redirects to
  another host, and webhook and telemetry URLs no longer appear in API logs
  (PR #1094).
- **Dashboard hardening:** fonts are bundled instead of loaded from Google
  Fonts, so no page contacts a third-party host and the Content-Security-Policy
  no longer allows one. nginx no longer shows its version, production images
  no longer ship the test mock service worker, and the file editor (Monaco
  0.58.0) bundles a fixed DOMPurify and no longer loads remote images in
  hovers (PR #1091).
- **SFTP endpoint hardening:** the endpoint never follows API redirects,
  closes connections whose session the API has not confirmed for 2 minutes,
  stops transfers when their session is revoked (SQLite installs too), caps
  channels per connection and logins in progress per source IP
  (`sftp.maxPreAuthPerIP`, default 8), and serves its metrics only when
  `serviceMonitors.enabled` is set, on a separate in-cluster
  `gameplane-sftp-metrics` Service (PR #1093).
- **Optional components:** network capture rejects filters that use
  `portrange`, `less`, `greater`, `broadcast` or `multicast`, or that keep every
  packet, and creates capture files owner-only. The MCP server no longer
  follows HTTP redirects, caps per-user logs at 256 KiB, and refuses to start
  when `GAMEPLANE_MCP_TOKEN` is set without `GAMEPLANE_PANEL_URL`. The tunnel
  validates frp port numbers and recreates its secret files privately, and the
  audit syslog bridge replaces control characters in forwarded events
  (PR #1095).
- **Audit syslog bridge always requires a token:** with
  `api.audit.webhook.syslogBridge.enabled=true` and no
  `api.audit.webhook.authSecretRef`, the chart generates a token in the Secret
  `gameplane-audit-syslog-bridge-token` (kept across upgrades) for both the API
  and the bridge. The bridge image refuses to start without `AUTH_HEADER`
  unless `ALLOW_UNAUTHENTICATED=true`. Tailscale tunnels cap the forwarding
  sessions one tailnet peer can hold to a quarter of the budget (PR #1099).
- **Telemetry receiver resists report spam:** per-source `/ingest` rate limit
  (`INGEST_SOURCE_PER_MINUTE`, default `60`), about a second of proof-of-work
  for a new install ID's first report (`INGEST_CLAIM_POW_BITS`, Helm
  `api.telemetry.receiver.ingestPow.claimBits`, default `20`; installs from
  v0.4.0 on solve it automatically), junk version strings can no longer fill
  the version labels, request headers are capped at 16 KiB, and the
  `AUTH_TOKEN` check no longer reveals the token's length (PR #1090).

## [0.4.3] — 2026-11-21

A pre-v1 patch release that publishes [0.4.2](#042--2026-11-20). The v0.4.2 tag
was pushed, but its release run stopped when the image scan found a HIGH
vulnerability in the dashboard (`web`) image, so no 0.4.2 release was
published. Version 0.4.3 ships every 0.4.2 change plus the fix below. Read the
[0.4.2 upgrade notes](https://github.com/GameplanePanel/Gameplane/blob/v0.4.3/CHANGELOG.md#042--2026-11-20)
before you upgrade from 0.4.1; two of them change behaviour.

### Security

- **Dashboard image libxml2 update:** the `web` image now upgrades libxml2 to
  2.13.9-r3, which fixes CVE-2026-86144 in the nginx base image.
  [PR #1037](https://github.com/GameplanePanel/Gameplane/pull/1037)

## [0.4.2] — 2026-11-20

A pre-v1 patch release with every change merged since v0.4.1: port pools for
servers behind one shared address, a load-balancer class per server, hostname
endpoints, player counts over the Steam query, a separate CRD chart, OpenEBS
thin-pool capacity, NodePort player addresses, dashboard fixes and the move of
four optional components to their own repositories.
Read the upgrade notes below first; two of them change behaviour.

### Upgrade Notes

- **Breaking: LoadBalancer servers show their hostname as their address:**
  after upgrading, every LoadBalancer server that already has
  `spec.networking.hostname` set reports that hostname as its address in
  `status.endpoints` and the dashboard, in place of the load balancer's IP,
  once the load balancer has published one. Check that each such hostname
  resolves to its server before upgrading, or clear it on servers where it
  doesn't. The assigned address stays in the new
  `status.endpoints[].serviceAddress`. Servers without a hostname, and
  ClusterIP or NodePort servers, are unchanged. See
  [A hostname as the server's address](https://github.com/GameplanePanel/Gameplane/blob/v0.4.2/docs/networking.md#a-hostname-as-the-servers-address)
  (PR #999).
- **Breaking: default git module source moves to the v0.4.1 module tag:** the
  chart's `defaultModuleSource.git.ref` now points at the module repository's
  `v0.4.1` tag instead of `v0.4.0`. This only affects installs that set
  `defaultModuleSource.type: git`; the default `oci` source is unaffected. A
  git source serves one version per module, so these modules change version:
  ark-survival-ascended 1.0.9, ark-survival-evolved 2.0.2, minecraft-java
  2.12.0, mount-and-blade-2-bannerlord 1.1.1, nuclear-option 1.1.1, palworld
  1.3.0, project-zomboid 1.0.6, squad 1.1.1 and the-isle 1.1.1. Before
  upgrading the chart on a git-source install, repin each installed Module of
  these games to the new version, or it goes `Failed` with
  `VersionUnavailable`. ark-survival-evolved 2.0 is itself a breaking module
  change; see its module README (PR #997).

### Added

- **Port pools for servers behind one public address:** `operator.portPools`
  defines ranges of ports on a shared endpoint, such as a relay or an edge
  that forwards ports, and the templates whose servers draw from each. Every
  such server gets a contiguous block of Service ports of its own, kept for
  its life, even when the pool later shrinks, and shown by the new
  `PortAllocation` condition. Servers whose games send no hostname no longer
  need their ports set by hand behind one address. A full pool never takes
  ports from a server that has them: new servers wait, and template updates
  that need more ports wait on the current version. See
  [Port pools](https://github.com/GameplanePanel/Gameplane/blob/v0.4.2/docs/networking.md#port-pools)
  (PR #1001).
- **Choose a server's load-balancer implementation:** a LoadBalancer server
  can set `spec.networking.loadBalancerClass` to pick which load-balancer
  implementation handles its Service, for a cluster that runs more than one.
  Changing it replaces the Service, since Kubernetes doesn't allow changing a
  Service's class in place, and the server usually gets a new external
  address. See
  [Choosing a Load-Balancer Implementation](https://github.com/GameplanePanel/Gameplane/blob/v0.4.2/docs/networking.md#choosing-a-load-balancer-implementation)
  (PR #1000).
- **Player counts from the Steam server query:** a module can read its player
  count over Valve's A2S query instead of the console, with
  `capabilities.players.query` (`protocol: a2s` and the UDP query port).
  Games without a console that lists players, such as Valheim, which has no
  RCON, can then show a player count and sleep when empty (PR #991).
- **The CRDs are published as their own Helm chart:** each release now also
  publishes the CRDs alone, as the OCI chart
  `oci://ghcr.io/gameplanepanel/charts/gameplane-crds`, at the same version as
  the `gameplane` chart. An Argo CD install can point its CRD Application at
  that chart instead of the `crds` directory in Git; see
  [One owner for each resource](https://github.com/GameplanePanel/Gameplane/blob/v0.4.2/docs/argocd.md#one-owner-for-each-resource).
  Existing installs need no change: the `gameplane` chart still ships the
  CRDs (PR #990).
- **Minecraft operators in Players:** the Players tab shows the count and
  identities of configured Minecraft Java operators, including offline
  operators, and refreshes them with the player information. The read-only
  list comes from the server's `ops.json` file, works independently of live
  RCON player queries, and distinguishes an empty list from a failed read
  (PR #1022).
- **OpenEBS game-data capacity:** cluster and fleet inventory can read an
  administrator-selected OpenEBS LVM thin pool instead of the node's system
  disk capacity. Storage cards use IEC units and name the capacity source while
  still showing provisioned volume space rather than physical usage. Opt in
  with a Node annotation, dedicated thin-provisioned storage classes and named
  read-only LVMNode permissions; see the
  [setup instructions](https://github.com/GameplanePanel/Gameplane/blob/v0.4.2/docs/gateway-install.md#optional-openebs-thin-pool-capacity).
  Unconfigured clusters keep their existing calculation, and a configured
  lookup that fails shows as unavailable instead of falling back to the system
  disk (PR #1002).

### Changed

- **Share links distinguish stopped and sleeping servers:** public share links
  show manually stopped servers as stopped and explain that the owner must
  start them. Shared start actions wake idle-asleep servers without
  overriding a manual stop, and the page keeps observing an accepted wake
  until the server starts or a five-minute wait times out. View-only links no
  longer offer Start server, and a manual stop that races a wake request
  shows the same owner-must-start message (PR #1019).
- **API registry keys save immediately:** setting, replacing and removing a
  mod registry API key now saves without a second Save changes button. Failed
  saves keep the entered key available for retry, pending saves prevent
  duplicate actions, and the configured status reflects the saved setting
  after reopening the page (PR #1023).
- **Folders sort before files:** the Files tab lists folders first, then
  files, each group sorted alphabetically, also inside expanded folders and
  after refreshing the listing (PR #1016).
- **MCP server, audit syslog bridge, tunnel clients and capture sidecar moved
  to their own repositories:** their code now lives in
  [GameplanePanel/mcp](https://github.com/GameplanePanel/mcp),
  [GameplanePanel/audit-syslog-bridge](https://github.com/GameplanePanel/audit-syslog-bridge),
  [GameplanePanel/tunnel](https://github.com/GameplanePanel/tunnel) and
  [GameplanePanel/capture-sidecar](https://github.com/GameplanePanel/capture-sidecar),
  checked out here as submodules at the same paths. Nothing changes for
  installs: images, image names and chart values stay the same. If you build
  images or run `make dev-up` from a clone, run `hack/submodules.sh init`
  first (`make images` and `make dev-up` also do it for you) (PRs #993, #995).
- **Recent console output opens at the newest lines:** the Console tab opens
  Recent pod output at the bottom. Loading older history keeps the output
  already loaded and the reader's position (PR #1015).

### Fixed

- **`bootstrap-admin` no longer fails with "database is locked" on SQLite:**
  running `bootstrap-admin` while the API was serving could fail at once with
  `database is locked (SQLITE_BUSY)`, even with the busy timeout set. SQLite
  read-write transactions now take the write lock when they begin, so they
  wait for the lock instead of failing (PR #1028).
- **Console output line spacing:** multiline Minecraft and other RCON replies
  start each output line at the left edge instead of progressively indenting
  the text. Existing indentation and PTY terminal output are preserved
  (PR #1018).
- **Placement labels and helper text:** Tolerations and Affinity descriptions
  sit beneath their labels with consistent spacing, and server settings use a
  scrollable tab row on narrow screens so the placement editors and save
  controls remain usable (PR #1024).
- **Backup empty states:** the Backups, Schedules and Restores tables give
  empty-state messages consistent padding, centred alignment and
  viewport-width wrapping (PR #1025).
- **Player address for NodePort servers:** the dashboard shows and copies the
  game's hostname or its serving node's external IP together with the assigned
  NodePort. If your nodes have no external IP, set the hostname players use in
  **Settings → Networking**. See
  [Connecting to a NodePort server](https://github.com/GameplanePanel/Gameplane/blob/v0.4.2/docs/networking.md#connecting-to-a-nodeport-server)
  (PR #1034).
- **Denied backup requests no longer repeat:** a server's Backups tab checks
  permissions for its selected cluster and namespace before loading backups,
  schedules, restores and destinations. Authorization failures stop automatic
  retries and polling until access changes, and the tab shows an
  access-denied message. Schedule creation and server backup settings apply the
  same checks and tell denied access apart from missing configuration. Role
  restrictions are unchanged (PR #1017).
- **Saved instance name in the panel header:** the header uses the configured
  instance name after saving general settings and after reloading. Unset or
  blank names fall back to `gameplane` (PR #1021).
- **Dashboard styling matches the design again:** selected tabs show their
  pill again, and the Settings side menu, table headers, form fields and
  selects, warning banners, login SSO buttons, Servers table and stat cards,
  and checkboxes match the design. On the Console tab, Recent pod output now
  sits under the terminal and folds away from its header (PR #1033).

## [0.4.1] — 2026-11-17

A pre-v1 patch release with every change merged since v0.4.0: the security
and production-readiness follow-ups tracked in #867, a server file manager,
earlier log history, staged JVM settings, PostgreSQL high availability and
updated game modules. Read the upgrade notes below before upgrading; several
of them change behaviour or need steps before the upgrade.

### Upgrade Notes

- **Breaking: native credential boundary (Kubernetes 1.30+):** the chart now
  requires Kubernetes 1.30 or later with ValidatingAdmissionPolicy and
  PodSecurity admission enabled. The native API stores its credentials and
  uploaded module ConfigMaps in a dedicated namespace. Before upgrading,
  migrate existing credentials, uploads and module locale ConfigMaps, remove
  legacy service-account token Secrets, and bind each private HTTP or Git
  module credential to its exact source URL with the
  `gameplane.local/http-source-url` or `gameplane.local/git-source-url`
  annotation. Fresh installs enforce Restricted Pod Security on game
  namespaces; releases upgraded with `--reuse-values` can keep
  `podSecurity.enforceRestricted=false`. Follow the
  [native credential upgrade instructions](https://github.com/GameplanePanel/Gameplane/blob/v0.4.1/docs/install.md#upgrading-native-api-credentials)
  (PR #886).
- **Breaking: game probes are pod-local:** GameServer and GameTemplate HTTP
  and TCP probes now reject an explicit host. Remove the host from existing
  probes so the kubelet connects to the game Pod before its next rollout
  (PR #889).
- **Breaking: ARK: Survival Evolved module 2.x:** the module now runs the
  maintained community image `hermsi/ark-server` (module 2.0.0) instead of a
  Gameplane-built image. The data volume moves to `/app`, with the install
  and saves under `server/`, and cluster transfers move to a second 1 GiB
  volume at `/cluster`. Schedule downtime and move existing worlds before
  adopting 2.x, or the server starts a new world; rename `MAP_NAME` to
  `SERVER_MAP` and remove `RCON_PASSWORD`. Use 2.0.1 or later: it checks both
  mounts and refuses to start on an old layout, leaving both volumes intact.
  The image starts as root, so it does not run with
  `podSecurity.enforceRestricted: true`. See the module's
  [upgrade steps](https://github.com/GameplanePanel/module/tree/main/ark-survival-evolved#upgrading-from-1x)
  (PRs #915, #926; module PRs #58, #64).
- **SteamCMD games need amd64 workers:** the SteamCMD base image is built for
  `linux/amd64` only, and game templates can require a worker architecture
  with `spec.requiredNodeArchitecture`. ARK: Survival Evolved, Mount & Blade
  II: Bannerlord, Nuclear Option, Squad and The Isle now require amd64
  workers. On mixed clusters, set the `kubernetes.io/arch: amd64` node
  selector on affected GameServers that still use older templates. See
  [affected games and upgrade steps](https://github.com/GameplanePanel/Gameplane/blob/v0.4.1/containers/README.md#platform-support)
  (PRs #958, #959; module PR #68).
- **Live Minecraft Java backups:** before upgrading agents that only support
  the v1 backup endpoint, let active live backups finish and check their
  `Unquiesced` condition. See the
  [operator upgrade guidance](https://github.com/GameplanePanel/Gameplane/blob/v0.4.1/docs/operator-operations.md#shared-operation-ownership)
  (PR #899).
- **Game worker policy takes over legacy games:** when the new placement and
  resource policy takes over an existing game, the operator drains its Pod
  before applying placement and resource changes. A verified running revision
  uses its saved stop sequence; an unversioned game uses its Pod termination
  grace (PR #903).
- **PostgreSQL high availability rollout:** to run more than one API replica,
  first roll out the HA-capable API with one replica and a Secret-backed DSN.
  After the singleton is ready, enable `api.postgresHA.enabled` and set
  `api.replicas` to at least `2`. SQLite and standalone installations keep
  one API replica. See the
  [Helm upgrade instructions](https://github.com/GameplanePanel/Gameplane/blob/v0.4.1/docs/install.md#api-rollout-and-postgresql-availability)
  (PR #911).
- **SSO usernames are refreshed on login:** each OIDC login now refreshes an
  existing user's email and display name. SSO users whose username is still
  the raw subject ID are renamed to their `preferred_username` (or email) on
  their next login (PR #928).

### Added

- **Server file manager:** expand folders, link directly to a file and switch
  between open editor tabs. Edits autosave in order, and failed saves stay
  available for retry during the session. Select files and folders to
  download a ZIP, save an archive on the server or delete them together
  (#935, PR #941).
- **Earlier log history:** the Logs tab pages through earlier game-file output
  and game or setup container logs while the live stream stays connected. The
  Console tab shows a separate pod-output snapshot alongside the live PTY or
  RCON session (#936, PR #945).
- **Stage game settings for the next start:** template authors can set
  `applyOnRestart` on environment fields; saving or clearing them leaves the
  running Pod in place. Adopting the updated template can restart an existing
  server once. Minecraft Java previews the initial and maximum heap
  independently, stages JVM options for the next start and shows when saved
  changes take effect (#938, PRs #943, #959; module PR #66).
- **Config fields can export a different env var name:** a module's
  `configSchema` field can set `envName` to export its value under another
  env var name. The stored config key does not change, so existing servers
  keep their saved values (PR #951).
- **TypeScript checks in the Files editor:** the editor checks the open
  JavaScript or TypeScript file against the standard library and provides
  inline diagnostics, completions and Peek Definition. The browser downloads
  the compiler on first use (about 12.7 MiB gzipped). These features also
  work over plain HTTP on LAN browsers that support WebAssembly JavaScript
  Promise Integration (PR #902).
- **Placement settings underline JSON syntax errors** as you type (PR #902).
- **PostgreSQL availability and recovery:** Kubernetes-native installations
  can run two or more API replicas on separate nodes against one writable
  PostgreSQL primary. For point-in-time recovery, keep the physical base
  backup and archived WAL on storage separate from the database volume. The
  recovery drill fences the old writer, restores to a named WAL point and
  reapplies authorization revocations before the API serves requests again.
  See the [panel recovery procedure](https://github.com/GameplanePanel/Gameplane/blob/v0.4.1/docs/panel-recovery.md) (PR #911).
- **PostgreSQL connection secrets:** the API and `bootstrap-admin` can read the
  database connection string from an existing Secret. Set
  `api.db.existingSecret` and `api.db.secretKey` to keep the DSN out of Helm
  values (PR #887).
- **Game worker placement and resource limits:** administrators can reserve
  game workers with a node label and taint, bound CPU requests and memory
  reservations and limits, and set per-namespace quotas. GameServer overrides
  keep the template quantities for resources they omit (PR #903).
- **Worker placement for wakers and relays:** service-backed wakers and relay
  Pods can use an approved auxiliary worker pool. HostPort wakers keep the
  game's placement and recorded endpoint node (PR #910).
- **Tenant network isolation:** the opt-in
  `networkPolicies.tenantIsolation` profile restricts traffic between game
  workloads in managed namespaces (PR #894).
- **Native administration permissions:** administrators can disable native
  catalog writes and remote-cluster administration, and scope snapshot
  permissions to deployments that use them. Existing native dashboard
  permissions are kept on upgrade (PR #900).
- **Argo CD upgrades:** the native Argo CD profile supports deterministic
  offline rendering and externally managed trust material, and its upgrade
  checks cover resource pruning and certificate rotation on a populated
  installation (PR #901).
- **Monitoring across managed tenants:** Prometheus discovers game workloads
  in managed namespaces and tells missing targets apart from failed scrapes.
  Dashboards show process RSS and container working set separately (PR #908).
- **Relay flow metrics:** the Tailscale supervisor exposes flow, admission and
  queue counters by protocol. The UDP benchmark compares direct and relayed
  traffic at the same offered load and reports loss, round-trip latency and
  jitter (PR #905).
- **Restored-world template canaries:** the rollout tool checks signed
  template and image pins, restores a stopped backup to a separate claim and
  verifies a game client can join before admitting fleet targets one at a
  time. It rehearses rollback on the clone (PR #909).
- **Backup consistency reporting:** backup records distinguish an
  acknowledged save with writes still enabled, a verified write freeze and a
  stopped capture. Historical backups with unverified hooks stay restorable
  and report unknown consistency (PR #907).
- **Palworld frame rate:** the Overview and Prometheus show the dedicated
  server's frame rate from its REST metrics (module 1.3.0; PR #926, module PR #60).
- **Minecraft Java versions 26.3, 26.2, 26.1.2 and 1.21.11** in the version
  picker (PRs #923, #926; module PRs #61, #62).

### Changed

- **Restic backup accounting:** Restic reuses the previous snapshot for the
  same server after a worker or game Pod is replaced. Backup lists and details
  show the packed data each new Restic run added alongside the logical
  snapshot size (#933, PR #942).
- **Dashboard toolchain:** the dashboard builds with TypeScript 7.0.2 and uses
  Monaco Editor 0.57.0. ESLint 10 runs the React Hooks and FormatJS checks,
  and Oxlint checks React and TypeScript code for issues such as unhandled
  promises. The translation migration uses Babel and preserves JSX comments,
  escaped entities, Unicode and line endings (PR #902).
- **Published release verification:** release qualification verifies the
  signed Helm chart and component image digests as an anonymous consumer, and
  exercises a clean install and a populated upgrade from the previous
  supported release (PR #906).
- **Browser checks on CI runners:** the dashboard's mock, live Kubernetes and
  screenshot jobs check that the locked Chromium build can render a
  screenshot and record video, and install Ubuntu packages only when that
  probe fails (PR #917).
- **SteamCMD build mirror fallback:** SteamCMD image builds can switch to
  alternate signed Ubuntu archives when the primary archive is unreachable.
  Package signature verification and the pinned CA bundle stay in effect
  (PR #922).
- **Edge builds report `edge-<short sha>`** as their version, so the
  telemetry receiver no longer counts edge installs as invalid (PR #952).
- **ARK: Survival Ascended and Project Zomboid** no longer claim live
  quiesce; their READMEs explain how to take a stopped backup (module 1.0.9
  and 1.0.6; PR #926, module PR #59).

### Fixed

- **Agent heartbeats on a public API server endpoint:** the chart's
  `allow-agent-to-apiserver` and `allow-sentinel-to-apiserver` policies only
  allowed private ranges by default, so on a k3s node with a public IP every
  agent heartbeat timed out and servers stayed "Starting" with no CPU, memory
  or disk figures. When `networkPolicies.apiServerCIDRs` is unset, the chart
  now also allows the `kubernetes` Service addresses it detects at install or
  upgrade time (PR #930).
- **Minecraft Java "Enforce whitelist" turns the whitelist on:** the module
  exports it as `ENABLE_WHITELIST`, the variable the image reads (module
  2.11.1, PR #954; module PR #67).
- **Stop a provisioning server:** the server header and Overview let operators
  stop a server while it is pending or starting (#932, PR #940).
- **Recover a failed server after a corrected rollout:** the operator can
  replace an obsolete game Pod stuck during startup once the StatefulSet has
  observed a newer revision. Recovery respects lifecycle operations and
  PodDisruptionBudgets (#934, PR #944).
- **Per-server storage usage:** the agent reports storage scoped to the server
  data directory. It uses native directory counters on kernel CephFS and a
  bounded background scan on other filesystems. The dashboard labels
  requested storage separately when measured capacity is unavailable
  (#937, PR #946).
- **Live Minecraft Java backups** verify the pause, flush and resume commands
  against the original game process. The operator keeps an unconfirmed resume
  across restarts and checks for container replacement before sending
  `save-on` (PR #899).
- **Concurrent game server wakes:** the operator durably reserves fleet wake
  slots, observes explicit stops and recovers in-flight starts after a
  restart. TCP and UDP clients can retry during a cold start without launching
  a second copy of the game (PR #904).
- **Bounded audit database writes:** the API limits the audit writes waiting
  for the database and times out stalled inserts and retention runs, so a slow
  PostgreSQL connection can no longer build an unbounded queue (PR #888).
- **Dashboard favicon:** the dashboard ships the `favicon.svg` its page links
  to, so browser tabs show the Gameplane mark (PR #988).

### Removed

- **Gameplane-built ARK: Survival Evolved image:** `containers/games/ark-survival-evolved/`
  and its image build are removed; the module uses `hermsi/ark-server`
  (PR #915).

### Security

- **Native credential boundary:** API-managed credentials and module
  ConfigMaps move out of the release namespace, which also holds the operator
  ServiceAccount and the agent CA key. Admission denies persistent
  ServiceAccount token Secrets in protected namespaces, module credentials
  can no longer be ServiceAccount token Secrets and are not forwarded across
  redirects, and system and control-plane namespaces are rejected as game
  namespaces. Upgrade checks refuse missing, stale or mutable copies of the
  migrated credentials and uploads (PR #886).

## [0.4.0] — 2026-11-10

A pre-v1 release with every change made since v0.3.0: an independent central
panel, languages, the extended telemetry tier, safer backups and restores,
fleet-wide node inventory, and a pre-release security hardening pass. Read the
upgrade notes below before upgrading; several of them change behaviour. It
does not claim v1 or production support; see [`docs/roadmap.md`](docs/roadmap.md).

### Fixed

- **Backup, restore and wipe exclusion (#718):** backups, restores and wipes
  of the same server now take one lifecycle ownership, so a backup can no
  longer read a filesystem a restore or wipe is changing, and wipe workers are
  drained before workloads come back (PRs #760, #619).
- **Backup captures:** backup workers are prepared before quiesce, CSI
  snapshot captures are bounded, and a capture taken across a game container
  restart is invalidated instead of being kept (PRs #836, #846).
- **Backups with retention disabled are kept** (PR #618).
- **Wake on connect:** wake requests are bounded, HostPort hand-offs are
  preserved, and shared wakes retry within their budget instead of failing on
  the first cold-start error (PRs #840, #860).
- **Tunnels:** frp identities are isolated per server and report relay
  connection health; Tailscale forwards every advertised TCP and UDP port and
  keeps active UDP sessions (PRs #768, #765).
- **New files are created atomically** and never overwrite an existing file
  (PR #621).
- **Standalone Helm CRD isolation:** the central panel profile excludes bundled
  native CRDs and their apply hook/RBAC without requiring `--skip-crds`.
  Default operator installations keep Helm's native CRD lifecycle; existing
  CRDs and their custom resources are retained when a profile omits them.

### Upgrade Notes

- **Breaking: admin-level grants need a full administrator:** holders of
  `users:manage`, `roles:manage`, `config:manage` or `cluster:manage` without `*` can no longer
  grant `*` or another admin-level permission, edit or reset an administrator,
  or edit auth providers (`/admin/config/auth`, `/admin/auth` need `*`)
  (PR #862).
- **Breaking: kubelet probes reach only probe ports:** a new per-server
  `<server>-probes` NetworkPolicy admits kubelet CIDRs to the game container's
  probe ports only, on by default with `networkPolicies.probeIngress.enabled`.
  The old all-ports `allow-kubelet-probes` rule renders only when that is
  `false` or extra `probePorts` are listed. Set
  `networkPolicies.probeIngress.enabled: false` to restore the old rule
  (PR #862).
- **Breaking: custom CSS:** stylesheets with `\` escapes or absolute,
  `http(s):` or protocol-relative `//` references are now rejected (PR #862).
- **Share links get their own Ingress:** `/share` and `/shares` go through a
  second Ingress, `gameplane-share`, with access logging off for ingress-nginx
  (`ingress.shareLinks.*`). Other controllers need their own switch in
  `ingress.shareLinks.annotations`; see [`docs/install.md`](docs/install.md)
  (PR #862).
- **Password reset ends every session** of that account (migration
  `019_session_epoch.sql`, applied on API startup) (PR #862).
- **The API is a singleton in every mode:** every database driver uses the
  `Recreate` strategy and `api.replicas` other than 1 is rejected, so upgrades
  no longer overlap two API processes (#726, PR #758).
- **Auxiliary resource requests and management placement:** agent,
  config-init, sentinel, tunnel and Restic pods now request resources on every
  install, and chart-managed pods accept placement settings. Game and
  auxiliary pods can restart on upgrade; see
  [`docs/release-notes.md`](docs/release-notes.md) (#724, PR #762).
- **Standalone panel/API:** run the central panel with Docker Compose or the
  standalone Helm profile, without a local game cluster or operator. Compose
  needs no Kubernetes installation on the panel host.
  Register remote clusters explicitly. Back up the database and matching
  credential encryption key separately, with restricted access and encrypted
  storage for key backups. Supplied profiles use key storage outside the database
  volume. Preserve the original key when migrating legacy `/data/panel.key`
  installations. See [standalone installation](docs/standalone-panel.md).
- **Breaking: selected-cluster module/template grants:** in combined and
  standalone installations, catalog permissions now require a cluster-wide
  grant on the selected cluster or wildcard cluster. A grant on `local` retains
  local access but no longer authorizes a remote catalog. Before upgrading,
  identify users who rely on remote catalog access and grant a role containing
  `modules:read`, `modules:manage`, `templates:read`, and/or `templates:write`
  on each intended remote cluster, selecting **All namespaces**. Grant only the
  operations each user needs; namespace-only grants do not authorize catalogs.
  See [grant workload access](docs/standalone-panel.md#grant-workload-access).
- **Telemetry is on by default for new installs, after a first-login
  notice:** a new install with a telemetry destination in effect now shares
  basic and extended data by default; the stock destination is the project's
  receiver at telemetry.gameplane.net. The first admin to sign in sees a
  notice that lists every field of both tiers and names the destination;
  nothing is sent before then. Basic is `version`, `servers` and
  `templates`. Extended adds a random install ID, the Kubernetes minor
  version, a distribution category, node architectures and a node-count
  band, server counts per official module plus one `custom` count, feature
  flags (wake-on-connect, tunnel types, packet capture, backups, single
  sign-on, audit forwarding), a cluster-count band, the database kind, the
  UI language, the install's public signing key and the send time. Each
  tier has its own toggle in **Admin Settings → Telemetry**, which also
  shows the destination, a preview of the next report and an install-ID
  reset. The data-handling statement is at
  <https://gameplane.net/telemetry/>. See
  [`docs/install.md`](docs/install.md#telemetry).
- **Installs whose basic toggle was already on start sending to the
  project's default receiver:** an install that saved **Send anonymous usage
  metrics** while no destination was configured (so it had no effect) starts
  sending basic reports to the project's default receiver
  (telemetry.gameplane.net) after upgrade.
  Extended stays off until an admin turns it on, and installs that never
  saved a choice stay off. Installs already using a custom
  `api.telemetry.endpoint` or the bundled receiver keep sending only there.
  Set `api.telemetry.enabled=false` before upgrading to prevent any
  sending.
- **Empty `api.telemetry.endpoint` now means the project default:**
  It now means the project's default receiver
  (https://telemetry.gameplane.net/ingest), so the admin toggles have an
  effect on a stock install. Set `api.telemetry.enabled=false` for a hard off (air-gapped
  clusters, privacy-sensitive installs); it overrides the endpoint, the
  bundled receiver and the admin toggles, and hides the notice.
- **The receiver's `/metrics` moved to the dashboard port and needs the
  dashboard token:** the receiver's Prometheus endpoint is no longer on
  `:8080`; it is on `:8081` and accepts only
  `Authorization: Bearer <DASHBOARD_TOKEN>`. Without
  `api.telemetry.receiver.dashboard.tokenSecretRef.name` there is no
  dashboard listener and no metrics endpoint, and the chart renders no
  `ServiceMonitor` for the receiver. Update your Prometheus scrape config
  or set the token Secret. See
  [`docs/telemetry-provider.md`](docs/telemetry-provider.md).
- **The bundled receiver now stores data:** with
  `api.telemetry.receiver.persistence.enabled` (default `true`, 1Gi) it
  keeps daily aggregates for 24 months and activity records for 90 days in
  SQLite on a PVC, and runs a single replica with a `Recreate` strategy.
  `helm upgrade --reuse-values` from 0.3.0 needs no new values; with no
  `persistence` block the receiver keeps using an `emptyDir`, as before.
- **The receiver's `DASHBOARD_TOKEN` must be at least 32 characters:** a
  receiver with `DASHBOARD_TOKEN` set to a shorter value now exits at
  startup (`DASHBOARD_TOKEN must be at least 32 characters`). Replace the
  Secret behind `api.telemetry.receiver.dashboard.tokenSecretRef` with a
  value generated from 32 random bytes, for example
  `openssl rand -base64 32`, before upgrading. Replacing the token
  invalidates browser sessions and loses no data. Receivers with no token
  (no dashboard) are unaffected. See
  [`docs/telemetry-provider.md`](docs/telemetry-provider.md#secrets).

### Added

- **Independent central panel:** Docker Compose runs the API/dashboard without
  host Kubernetes; a standalone Helm profile runs them without a central game
  operator or workloads. SQL stores registrations, settings, and encrypted
  credentials; explicitly selected remote clusters host games through their own
  operators and agents.
- **Credential maintenance:** standalone keys have separate generated storage
  or read-only provisioned custody, the offline transactional `rotate-panel-key`
  command, and `PUT /clusters/{name}/kubeconfig` preserving registration identity
  and grants. `PUT`/`DELETE /clusters/{name}/gateway` manage remote gateway
  credentials; `api.remoteAllowedCIDRs` restricts workload API and gateway
  destinations. See [standalone setup](docs/standalone-panel.md).
- **Extended telemetry tier:** a second, separately consented tier with a
  random install ID, environment, game-usage and feature-adoption
  categories. Every value comes from a fixed set, a band or a number; no
  names, namespaces, hostnames, addresses, player counts or custom module
  names. Reports are signed (Ed25519, key derived from a per-install secret
  and the install ID); a receiver binds each ID to its first key and refuses
  forged, stale and replayed reports. See
  [`docs/security.md`](docs/security.md#telemetry).
- **Telemetry receiver dashboard and public summary:** a private,
  token-protected dashboard (`DASHBOARD_LISTEN_ADDR`, default `:8081`) with
  7-, 30-, 90- and 365-day views, durable daily aggregates
  (`RETENTION_DAYS`, default `730`, minimum `365`), per-install activity
  records that expire (`ACTIVITY_EXPIRY_DAYS`, default `90`, minimum `31`),
  a per-source daily ingest limit (`INGEST_SOURCE_DAILY_LIMIT`, default
  `20`), `TRUSTED_PROXY_CIDRS`, an `ID_PEPPER` secret and an optional public
  `GET /v1/summary` (`PUBLIC_SUMMARY=true`). Helm values:
  `api.telemetry.enabled`, `api.telemetry.interval`,
  `api.telemetry.receiver.{persistence,dashboard,publicSummary,pepperSecretRef,retentionDays,activityExpiryDays,ingestSourceDailyLimit,trustedProxyCIDRs}`.
- **Proof-of-work on telemetry ingestion (off by default):** a receiver with
  `INGEST_POW=true` serves `GET /v1/challenge` and requires a solved
  challenge on `/ingest` (`428 pow_required` / `pow_invalid`, `503 pow_busy`
  when its used-challenge set is full). The difficulty is zero up to
  `INGEST_POW_TARGET_PER_MIN` challenges a minute (default `60`), then rises
  with the rate between `INGEST_POW_MIN_BITS` (default `0`) and
  `INGEST_POW_MAX_BITS` (default `22`, at most `26`), and decays one bit
  every five minutes. New metrics: `gameplane_telemetry_pow_challenges_total`
  and `gameplane_telemetry_pow_bits`; `gameplane_telemetry_refused_total`
  gains the reasons `pow_required`, `pow_invalid` and `pow_busy`, and
  `gameplane_telemetry_rate_limited_total` the route `challenge`. Helm values:
  `api.telemetry.receiver.ingestPow.{enabled,targetPerMinute,minBits,maxBits}`.
  The API reporter solves a challenge when its destination offers one and
  sends without it otherwise. See
  [`docs/telemetry-provider.md`](docs/telemetry-provider.md#proof-of-work-on-ingest).
- **Provider runbook:** [`docs/telemetry-provider.md`](docs/telemetry-provider.md)
  covers deploying the receiver, TLS, keeping `:8081` private, secrets and
  rotation, retention, scraping `/metrics` and backing up `telemetry.db`.
- **Optional Steam display names on player lists:** with
  `api.steam.apiKeySecretRef.name` set to a Secret holding a Steam Web API key
  (key name `api-key` by default), the API looks up public display names for
  Steam IDs in player lists through `ISteamUser/GetPlayerSummaries/v2`, with an
  in-memory cache tuned by `api.steam.cache.{maxEntries,ttl,negativeTTL,timeout}`
  (defaults 10000 entries, 12h, 15m, 2s). Without a key, or when Steam is
  unreachable, player lists show raw Steam IDs as before. The key is env-only,
  never logged and never sent to the browser. See
  [`docs/install.md`](docs/install.md#steam-display-names-optional) and
  [`docs/security.md`](docs/security.md#steam-display-name-lookup).
- **Nuclear Option player lists are structured:** the agent's player output
  for JSON player lists now includes an entry per player (`steamId` and
  `faction`), which the API uses for display-name lookup.
- **Language selection and translations (spec 019):** the dashboard can be
  shown in another language. A user's language choice is saved to the account (or
  to the browser when signed out), and an admin sets the instance default. Languages are
  shared packs under `i18n/locales/`; a language is listed once its pack is at
  least 80% translated, and anything missing falls back to English. French is
  the first pack and is listed once it reaches 80%.
  Dates, numbers and relative times follow the active language. A pseudo
  language (`en-XA`) exists for maintainers behind `VITE_I18N_PSEUDO=1` and is
  never listed in a release. See [`docs/translating.md`](docs/translating.md).
- **Translated server messages (opt-in `problem+json`):** API errors are sent
  as `application/problem+json` with a stable `messageId` and arguments only
  when the request lists that type in `Accept`; every other client keeps the
  unchanged English plain-text body. The dashboard opts in and shows the
  message in the active language. Game server condition messages carry
  `status.conditionArgs` so the dashboard can translate them too; the English
  `message` is unchanged.
- **Notification language per destination:** each notification destination
  has an optional `language`; notifications and test sends to Discord, email
  and webhooks are rendered in it, and destinations with none use the
  instance default. Webhook payloads gain additive `language`, `title` and
  `text` fields; existing fields are unchanged.
- **Module translations:** a module can ship `locales/<tag>.json` next to
  `module.yaml` (OCI layer type `application/vnd.gameplane.module.locale.v1+json`
  and the same files in every other source). The operator validates them on
  install, stores the valid entries in a `<template>-locales` ConfigMap and
  reports problems as the `LocalesValid` condition; install never fails
  because of translations. Each file is read up to 900 KiB and all of a
  bundle's files together up to 4 MiB. `gp-module i18n extract|stamp` and
  `gp-module validate` support authoring. See
  [`docs/module-authoring.md`](docs/module-authoring.md).
- **Fleet-wide node inventory:** clusters are organized on their own pages and
  a Nodes page lists the nodes of every cluster you can see, with the same
  search and filters as Backups (PR #859).
- **Game performance and relay monitoring:** bounded per-game performance and
  relay metrics (PR #838).
- **Stopped multi-volume Restic recovery:** a stopped server with several data
  volumes can be recovered from its Restic backups (PR #861).
- **Wake on connect from server settings:** users can turn wake on connect on
  from the server's Lifecycle settings (PR #818).
- **Reserve less than the limits:** a server can request less CPU and memory
  than its limits (Burstable QoS) from Resources and Create Server (PR #815).

### Changed

- **No RCON Secret for unauthenticated consoles:** a new optional
  `GameTemplate` field `spec.rcon.authentication` (default `true`) lets a
  template declare a console with no password, such as Nuclear Option's
  loopback-only remote-command port. When `false`, the operator mints no
  per-server `<gameserver>-rcon` Secret, mounts nothing for the
  agent and injects no password environment variable.

### Removed

- **Hell Let Loose module:** `hell-let-loose` is withdrawn from the
  official catalog. Its dedicated-server files are distributed only to
  Team17's licensed hosting partners, so no public image can install it.
  Its hand-run e2e test and probe package are removed with it.

### Security

- **Pre-release hardening (PR #862):** OIDC discovery, key fetches and code
  exchange, and operator OCI registry dials go through the dial guard; agent
  and capture proxies can no longer override the API's security headers; a
  login-device cookie stops failed logins elsewhere from locking the owner
  out; the API pod no longer mounts the agent CA key; a ValidatingAdmissionPolicy
  (Kubernetes 1.30+) limits waker service accounts to the wake annotation;
  template env Secret and ConfigMap references follow the server ownership
  rule; the agent serves regular files only and confines mod installs to the
  mods root; the dashboard ships Monaco in the image and sends a
  Content-Security-Policy and security headers; share tokens stay out of
  access and error logs.
- **Snapshot restores** authorize their data source against the live Backup
  owner and reject unfinished or aborted snapshots (PR #756).
- **Operator Secret access** is scoped to the configured namespaces (PR #757).
- **Image CVE fixes:** eMudhra CA distrust and Alpine/Debian updates in game
  images, the Tailscale tunnel built with fixed Go modules, and updated `expat`,
  `musl`, `zlib`, `brotli` and `curl` in the dashboard image (PRs #775, #845,
  #816).
- **Standalone credential protection:** encryption keys are kept outside
  database volumes, with durable publication, fail-closed file-access checks,
  read-only provisioned custody, and authenticated transactional rotation.
  Database and key backups need separate access policies; recovery requires
  the matching key. See [storage and recovery](docs/standalone-panel.md#storage-and-recovery).
- **Remote workload boundaries:** standalone connections require verified TLS,
  reject unsafe destinations at dial time, and bound finite responses, watch
  frames, and retained observations. Private networks remain reachable unless
  destination CIDRs restrict them; configure `GAMEPLANE_REMOTE_ALLOWED_CIDRS`
  or `api.remoteAllowedCIDRs` for the workload APIs and gateways. Module and
  template authorization follows the selected cluster in every deployment mode.
  See [security](docs/security.md#kubeconfig-secret-handling).

## [0.3.0] — 2026-10-05

The first Gameplane release without a pre-release suffix, a pre-v1 release. It
contains every change made since v0.2.0-beta.8, including the changes first
previewed in v0.3.0-rc.1 and the pre-release audit fixes summarized under
0.3.0-rc.2 below. It does not claim v1 or production support; see
[`docs/roadmap.md`](docs/roadmap.md).

### Upgrade Notes

- **Network capture feature adds an emptyDir volume to every game pod:** The
  network capture feature (protocol reverse-engineering and admin-only traffic
  diagnostics) requires a pre-provisioned volume on every game pod, whether or
  not that server will ever opt into capture. This is a structural requirement:
  Kubernetes ephemeral containers can add containers to a running pod without pod
  recreation, but cannot add volumes. The capture `emptyDir` volume must exist in
  the pod template before the ephemeral sidecar is injected, so it is provisioned
  unconditionally at cluster install time.
  **Consequence: every existing GameServer will roll once on upgrade to this
  release.** Each pod will be recreated with the new template (containing the
  empty capture volume), interrupting any active player sessions. This is a
  one-time event at upgrade time and does not repeat on each server start. Plan
  your upgrade window for a time when you can tolerate a rolling restart of all
  game servers. The upgrade note for FR-001 and SC-007 (specification items
  tracking pod immutability) is updated to reflect this: non-opted-in game servers
  are no longer byte-identical between captures disabled and enabled; they carry
  an empty, unused capture volume. What they do NOT carry is the capture sidecar
  container itself (no ephemeral container, no `CAP_NET_RAW`, no network access
  change).

- **Owner-only server operations need the owner or an admin:** transferring
  ownership, editing collaborators, wiping data and deleting a server now need
  the server's owner or an admin. Operator-role users keep their other server
  permissions, but can no longer run these four operations on servers they
  don't own. Servers without a recorded owner (for example ones created with
  kubectl or GitOps) can be transferred, wiped or deleted only by an admin.
- **Playit tunnel NetworkPolicy egress widened:** the operator-managed
  NetworkPolicy for a GameServer using the `playit` tunnel provider now adds
  an unrestricted egress rule (all ports and protocols, any destination)
  alongside the DNS/advertised-ports rule every provider gets. Previously
  playit got only that rule, so it could not reach its relay (F-262).
- **Helm 3 reinstalling over leftover CRDs runs the CRD-apply hook:** a
  `helm install` onto Gameplane CRDs left behind by an uninstalled release
  runs the `crds.autoApply` hook to bring them up to date, so air-gapped
  clusters need `crds.autoApply.image` mirrored for that case. Under Helm 4,
  existing CRDs are applied natively; CRDs last applied by v0.2.0-beta.8 or
  earlier need a one-time `helm install --force-conflicts` (F-218).

### Added

- **Configurable backup/restore Job limits:** the restic backup and restore Jobs' retry limit and deadline are now Helm values (`operator.backupJobBackoffLimit`, default `2`; `operator.backupJobActiveDeadlineSeconds`, default `86400`), passed to the operator as `--backup-job-backoff-limit` / `--backup-job-active-deadline-seconds`.
- **Multicluster gateways and unified server management:** an optional
  private mTLS agent gateway (with its own Helm deployment) lets one dashboard
  and API manage authorized game servers across independent clusters.
  Dashboard, Servers, Backups and Search combine every site with optional
  location filters, and console, files, players, mods and captures are routed
  to the selected server's cluster (#542).
- **User theme customization (feature 016):** Settings → Theme & Appearance
  offers preset themes (Modern Pink, Legacy Orange) and custom color selection
  with live WCAG AA contrast validation. Custom accent and surface colors are
  persisted per user; appearance mode (light/dark) can follow the surface color.
  Custom CSS overlay allows per-user style tweaks; all customizations support
  import/export. Safe mode (`?safe-mode=1` or keyboard shortcut) suspends custom
  CSS and shows a banner without reloading. Theme bootstrap on login prevents
  flash; preferences are read/write controlled via RBAC (every user sees only
  their own) (#415).
- **Network capture sidecar (feature 003):** Admin-only, on-demand packet capture
  from running GameServer pods. Enabled per server via a Dashboard toggle, capture
  runs as an ephemeral sidecar container (no pod restart), is recorded as PCAPNG
  (Wireshark-compatible), and auto-expires after 7 days or a configurable size/duration
  limit. Download streams directly from the capture sidecar via the existing
  `<gs>-agent` Service. The capture `emptyDir` volume is pre-provisioned on every
  pod at cluster install time (the upgrade consequence above). Every capture
  session is recorded in the audit log with admin-only playback to the
  `captures:manage` role. For protocol reverse-engineering and diagnostics (#256).
- **Easy module building & authoring toolkit (feature 010):** Scaffolds, validates,
  previews, and packages custom game modules. The `gp-module` CLI supports three
  starter archetypes (`steamcmd`, `java`, `generic`) with configurable ports,
  storage, and metadata; offline validation with source-line diagnostics; dry-run
  manifest rendering (simulates `autoFromMemoryLimit`); and OCI bundle packaging
  with media-type and size-limit enforcement. The web dashboard (Modules page)
  offers a BuildModuleDialog with live validation, YAML editor, bundle download,
  and cluster installation. API endpoints: `/modules/builder/{scaffold,validate,preview,export}` (#370).
- **13 new top-steam-game modules (feature 015):** FiveM, Farming Simulator 25,
  Euro Truck Simulator 2, Mount & Blade Bannerlord, tModLoader, Team Fortress 2,
  BeamMP, Left 4 Dead 2, The Isle, ARK: Survival Evolved, Arma Reforger, Hell
  Let Loose, and Squad. Gameplane publishes four Gameplane-owned container
  images: `ghcr.io/gameplanepanel/gameplane/fivem` (FiveM + txAdmin), `farming-simulator-25`
  (Wine/Xvfb runner), `euro-truck-simulator-2` (Wine runner), and `beammp`
  (BeamMP + non-crashing diagnostic idle). All modules are signed with Cosign
  keyless signatures (#369).
- **Nuclear Option dedicated server support:** New `nuclearoption` remote-command
  protocol implemented in the agent's RCON client set, wired into console /
  players / quiesce; a Gameplane-owned, SteamCMD-based `nuclear-option`
  container image (no official image exists upstream); generic `min` / `max` /
  `minLength` / `maxLength` constraints on `ConfigField`, enforced in
  `materializeConfig` for every module, landed alongside it (#252, #255, #260).
- **Install-time configuration (feature 006):** Two Helm values for zero post-deploy
  configuration:
  - **Helm-seeded OIDC role mappings:** `api.oidc.groupsClaim`, `api.oidc.defaultRole`,
    and `api.oidc.roleMappings.{admin,operator,viewer}` seed a read-only "helm"
    OIDC provider, so OIDC-only installs need no `bootstrap-admin` run. Dashboard
    Settings → Authentication can override any role's group list (stored in
    `helmOverride.roleMappings`); changes take effect on next login (no restart).
    Reset via `DELETE /admin/config/auth/role-mappings/{role}`.
  - **Default StorageClass for game-data PVCs:** `operator.gameDataStorage.storageClassName`
    (Helm value) sets a cluster-wide default with precedence: GameServer >
    GameTemplate > install-time > cluster default. Missing StorageClass surfaces
    as `PVCProvisioningFailed` (recoverable) (#282).
- **Share link expiry options (feature 017):** Removed the hard 90-day cap that
  outlived long-running servers. Create requests now carry `expiresAt` (RFC3339
  instant) or `neverExpires: true` (not both, not neither = 400 error). Dashboard
  offers presets (15/30/60/90 days, No expiry) and custom date picker; 30 days
  is pre-selected. Past instant dates are rejected. The deprecated `expiresIn`
  field still works for one release (#392, #396).
- **Console WebSocket robustness:** Fixed 403 errors when dashboard is reached
  on non-default ports (e.g., `kubectl port-forward svc/gameplane-web 8088:80`)
  by forwarding `$http_host` instead of `$host` in the nginx config. Added guard
  on `send()` before socket open: input sent while CONNECTING is queued (max 500
  items) and flushed on open; input after reconnect is dropped (no silent replay);
  input after close is no-op. Queue tests verify behavior with fake sockets that
  throw like real browsers (#416).
- **Existing PVC for SQLite:** Helm `api.storage.existingClaim` allows installs
  to point the API database to a pre-existing PersistentVolumeClaim, enabling
  storage migration and lifecycle separation from the main Helm release (#390).
- **REST and CLI console protocols:** Agent implementation for `rest` (generic HTTP
  for games with HTTP admin APIs like FiveM txAdmin) and `cli` (local process
  execution for PTY-only games like Terraria). Both are wired to console, players,
  quiesce, lifecycle, and quick-action endpoints. The `rcon.protocol` enum is
  now `source;telnet;websocket;battleye;satisfactory;palworld;nuclearoption;rest;cli;none` (#369).
- **Security audit remediation:** Multiple fixes from a comprehensive security
  audit: share links are isolated by cluster; GameServer setting/image/service
  account/environment/tunnel changes are permission-checked; Secret and ConfigMap
  references must belong to the target server; optional network policies restrict
  audit and telemetry services to API traffic; SteamCMD image pinned to a stable
  version (#350).
- **Mod archive path confinement:** Symlink-escape and zip-slip guards hardened
  across every extraction and non-extract upload call site in the agent's mods
  handler (`ConfinePath` / `ConfineRelPath`, resolving symlinks on the deepest
  existing ancestor); an unconditional TLS-verification bypass in an e2e test
  helper was also fixed (#285, #290, #291).
- **CI hardening:** GitHub Actions workflow pins (100% to 40-hex SHAs with version
  comments), least-privilege permissions, measured timeouts, Dependabot expansion
  (Go modules, Dockerfiles, Actions), workflow-lint gates (actionlint + zizmor),
  and an AI-powered two-workflow reviewer with split trust boundaries (#292).
- **Design & visual polish:** HeroUI foundation and brand re-theme; Servers list
  and Server Detail; console, logs, files, and mods tabs; backups and settings
  pages; design alignment and visual regression testing (`test/e2e/design-vs-browser`)
  against Pencil baselines (#348, #349, #364, #371, #374, #378).

### Fixed

- **api:** SQLite DSN now automatically includes a `_pragma=busy_timeout(5000)` pragma if one is not already specified, allowing concurrent processes (API and bootstrap-admin) sharing the same database file to wait for locks instead of failing with SQLITE_BUSY immediately.
- **agent, chart:** the agent now serves Prometheus metrics on a separate,
  unauthenticated listener (`:9090`, `--metrics-addr`) instead of the mTLS
  control port (`:8090`) it used to share `/metrics` with — every agent
  scrape target was previously "down" because the control port requires a
  client cert for every route (F-216). The operator declares that listener
  as a named `metrics` containerPort (9090) on the agent sidecar, and the
  `PodMonitor` (`serviceMonitors.enabled`) now scrapes it by that name
  instead of needing a Prometheus client cert. The
  telemetry-receiver now gets its own `ServiceMonitor`, and a new
  `serviceMonitors.scrapeNamespaceSelector` value opens the `NetworkPolicy`
  exceptions (agent metrics port `9090` and the receiver's port) a
  Prometheus outside the release namespace needs to reach either target
  when `networkPolicies.enabled` is also `true` (F-217).
- **api:** the experimental PostgreSQL backend (`db.driver=postgres`, an api
  image built with `-tags postgres`) now works end to end. It has its own
  migration set, queries are rebound to Postgres placeholders, and a CI job
  runs the database tests against PostgreSQL. SQLite installs are unchanged.
  New migrations must now be portable SQL that runs on both databases
  (#519, closes #518).
- **web, api:** the Servers page now lists servers from every namespace the
  viewer may read, not only `gameplane-games`, and the namespace filter
  offers each of them. A new `GET /namespaces` route returns those
  namespaces (#498).
- **web:** catalog tag filters now intersect instead of union (AND logic), so
  selecting multiple tags shows only games matching all tags (#411).
- **web:** vertical tab list no longer renders as an oval shape (#410).
- **web:** console terminal no longer grows without bound horizontally when
  receiving long lines (#409).
- **operator:** migrated off the deprecated Fulcio certificate API (`fulcioroots.pb.go`),
  which was sunset by sigstore; image signing now uses the current `tlog.sigstore.dev` endpoint (#287).
- **chart:** the games `Namespace` now carries `helm.sh/resource-policy:
  keep`, so `helm uninstall` no longer deletes it together with every
  GameServer, data PVC and per-server Secret inside it (F-212).
- **chart:** `helm upgrade` now works for releases not named `gameplane`
  (the pre-upgrade hook targeted the wrong API Deployment) and with
  `--reuse-values` from a v0.2.0-beta.8 release (values keys added since
  then no longer break rendering), and a `helm install` over CRDs left by an
  uninstalled release now updates their schema (F-213, F-214, F-218).
- **api:** hand-written validation errors in the destinations and modules
  handlers now return 400 (bad input) or 409 (name clash) instead of 500, a
  missing share link returns 404, `201 Created` responses carry a JSON
  `Content-Type`, legacy preference timestamps are returned as RFC 3339, and
  `api/specs.md` matches the handlers (F-076, F-077, F-082, F-083, F-085,
  F-086, F-087, F-088, F-089).
- **gameaction:** a required console-action parameter sent as an empty
  string is now rejected (400) instead of silently taking its declared
  default, and the 512-character cap now counts characters rather than
  bytes (F-149, F-150, F-151).
- **api:** file, log and capture downloads and `files/write` and
  `mods/upload` uploads are now exempt from the 60 s request timeout and the
  1 MiB body-size cap that cut them off (F-074, F-075).
- **operator:** a data wipe that fails (for example on a permission error)
  now fails its Job and sets a `DataWipe=False` condition on the GameServer
  instead of being acknowledged as successful (F-054).
- **operator:** fixed the backup/restore quiesce lifecycle: a failed
  unquiesce is retried, scheduled backups quiesce by default again, deleting
  a quiesced Backup waits (bounded) for the unquiesce, and a restore now
  removes files created after the snapshot so `/data` matches it exactly
  (F-044, F-045, F-048, F-049).
- **operator:** a pinned `Module` no longer flaps between Pulling and Ready,
  a managed `GameTemplate` deleted with kubectl is recreated, and a
  GameServer's `spec.templateRef` is now immutable (the API returns 409)
  instead of wedging the StatefulSet reconcile (F-046, F-047, F-050).
- **operator:** `Module` resources in a `Failed` phase no longer rewrite
  their status on every reconcile (F-258).
- **web:** the server detail page (mods, backups, schedules, restores, quick
  actions, log download, clone) now passes the server's namespace, so
  servers outside the default games namespace no longer 404 or hit a
  same-named server there; "Shared with you" rows regain Start/Stop/Restart
  (F-116, F-130).
- **web:** errors on previously-silent mutations and unhandled promises are
  now surfaced to the user instead of failing quietly (F-126, F-137).
- **web:** closing a WebSocket now cancels a pending reconnect timer, so no
  socket is reopened after the component unmounts (F-121).
- **web:** URL safe mode (`?safe-mode=1`) now stays active across in-app
  navigation; a full reload without the parameter still turns it off
  (F-125).
- **agent, web:** an undeterminable player count is now always reported as
  unknown (previously sometimes 0) and shown as "—" instead of `-1`, and the
  agent no longer reports the game id as the game version (F-105, F-106).
- **agent:** console and log WebSockets and mod installs are no longer cut
  off at 30 s by the router timeout, and the RCON reply cap was raised from
  4096 to 16394 bytes so full multi-byte replies are accepted (F-103,
  F-104).
- **tunnel:** fixed a retry-counter overflow that made the supervisor retry
  with no backoff, and frp now proxies to the Service's own port and
  protocol, so UDP games and a remote port different from the Service port
  work (F-172, F-052).
- **tunnel:** the address playit assigns is now read from playitd and
  reported into the GameServer's `status.endpoints`, which previously stayed
  empty for playit tunnels (F-174).
- **sentinel:** a connection handed through to the game pod is no longer cut
  when the game pod becomes Ready and the sentinel shuts down; it drains
  instead. A failed listener now exits the sentinel at once instead of
  waiting for shutdown (F-179, F-180).
- **mcp-server:** `get_pod_logs` now keeps the newest tail bytes when a log
  is truncated and prefixes a truncation notice, instead of silently
  returning the oldest part (F-204).
- **api, operator:** downloading a user-stopped network capture now waits for
  the sidecar to finalize it instead of failing with 409, and a stopped
  capture that never reached a sidecar completes instead of staying Pending
  and holding the capture lock (F-259).
- **api, capture-sidecar:** deleting a capture now frees its file from the
  capture volume budget immediately instead of at pod restart, and a
  rejected concurrent start's 409 names the running capture (F-192, F-261).
- **gp-module:** the validator used by the CLI and the dashboard's module
  builder now checks the real CRD shape (`enum`, the `bool` type, required
  `spec.displayName`, `spec.version` and `ports[].name`), `preview` applies
  the default version, it warns when `gameplaneMinVersion` is newer than the
  tool, and its docs match the CLI (F-159, F-160, F-161, F-162, F-163,
  F-164, F-165, F-166, F-167, F-168).
- **web:** the dashboard's nginx now accepts request bodies up to 64 MiB,
  matching the ingress and API, so file and mod uploads over 1 MiB are no
  longer rejected with 413 (#426).
- **chart, operator:** Backup and Restore Jobs can now reach their restic
  repository when `networkPolicies.enabled` is `true`; a new
  `networkPolicies.backupEgress` value (on by default, TCP 443 and 22) opens
  that egress (#432).
- **release:** Go component images are now cross-compiled instead of built
  under emulation, so the multi-arch release build no longer times out
  (#435).
- **api, chart:** the Add node join command and the downloaded kubeconfig
  can now use a node-routable API server address set with the new
  `clusterOps.externalAddress` value, instead of the in-cluster ClusterIP
  (#464).
- **chart:** OIDC flags are now quoted, so issuer, client ID and role-mapping
  group names containing YAML-special characters render correctly, and the
  new `api.oidc.displayName` value sets the OIDC login button label (#485).
- **web:** Admin Logs now shows the timestamp of log lines that use a `time`
  field, the audit log labels module-source changes correctly, and the ban
  confirmation reads "Banning…" (#480).
- **operator:** an unparseable `spec.networking.address` now sets an
  `InvalidAddress` reason, an unparseable wake window sets an
  `IdleScheduleInvalid` condition whether or not the server is asleep, a
  stale `TunnelHostnameIgnored` condition is cleared, and an expired capture
  whose sidecar is unreachable is deleted after a bounded retry instead of
  lingering (#490).
- **mcp-server:** `list_events` now returns an error for an invalid label
  selector instead of silently ignoring it, and the tool descriptions and
  `propose_fix` backup advice use labels and names that actually exist
  (#493).

### Changed

- **Dependency updates:** Go modules (direct + indirect), web npm packages
  (React, Vite, Playwright, TanStack Router/Query, Tailwind, HeroUI, Lucide,
  Vitest, TypeScript ESLint), GitHub Actions, and container base images
  (Node 24→26 bookworm-slim, Go 1.26→1.27 alpine, nginx 1.30→1.31, restic
  0.18→0.19) bumped to latest stable releases; actionlint and zizmor pinned
  for workflow linting (#262, #263, #264, #265, #266, #267, #268, #270, #271,
  #273, #274, #275, #276, #277, #278, #279, #280, #281, #283, #298, #301, #307,
  #308, #309, #310, #311, #312, #317, #318, #320, #321, #323, #324, #328, #329,
  #334, #344, #354, #355, #356, #357, #358, #359, #379, #380, #381, #382, #387,
  #399, #400, #401, #402, #403, #404, #405, #406, #412).
- **deps:** further web npm patch updates and a refreshed Alpine base image
  digest for the tunnel images (#456, #457).
- **docs:** corrected drift found by the pre-release audit across the API
  reference (OpenAPI), agent, tunnel, svcutil, module-authoring, dependency
  and security docs (#442, #465, #468, #481, #486, #494, #495).

### Security hardening

- **api:** hardened multi-cluster request scoping.
- **operator:** hardened module bundle integrity checks.
- **web:** hardened the Admin Settings draft and managed-secret lifecycle.
- **api:** hardened ownership checks on owner-only server operations.
- **operator:** hardened network captures to apply the template-port default filter when none is given.
- **api:** hardened account removal and share-link revocation.
- **api:** hardened client IP derivation behind trusted proxies.
- **api:** hardened OIDC role re-evaluation, role-assignment auditing for every OIDC provider, and the `bootstrap-admin` break-glass reset.
- **api:** hardened role-edit guards and event-stream authorization.
- **api:** hardened cluster registration removal.
- **operator:** hardened ownership checks on restore and cleanup.
- **api:** hardened audit export fields by including reason in webhook, S3 and CSV output.
- **ci:** hardened the release signing order and the scope of the signing key.
- **api:** hardened Prometheus metrics serving with a dedicated in-cluster listener.
- **agent:** hardened file write and delete handling in the files endpoints.
- **capture-sidecar:** hardened TLS configuration defaults and capture size limits.
- **audit-syslog-bridge:** hardened `APP-NAME`/`HOSTNAME` field validation.
- **gameproto:** hardened handshake string-length and status-response validation.
- **agent:** hardened RCON error handling, TLS certificate validation, and dotfile access in file operations.
- **netguard:** hardened SSRF dial-guard policies to block cloud metadata addresses and refine reserved ranges.
- **operator:** hardened RBAC scope with cluster-wide reads and namespace-scoped writes.
- **chart:** hardened agent mTLS Secret configuration to support bring-your-own CA paths; referenced Secrets that do not exist now fail live installs or upgrades, and the API and operator mTLS checksum now covers custom Secret data to roll both on Secret rotation.
- **agent:** confined the final upload path to the data root.
- **web:** hardened dashboard permission gates for capture and mod controls.
- **operator, api, web:** hardened the module "verified" badge to reflect a recorded signature check instead of a source's current policy.
- **tunnel:** hardened relay config rendering with escaping and validation.
- **audit-syslog-bridge:** hardened collector delivery reporting and intake time bounds.
- **api:** hardened tunnel credential storage when the tunnel provider changes.
- **api:** hardened module archive extraction limits and mod-registry outbound connections.
- **deploy:** hardened the kind dev cluster bootstrap by pinning the ingress-nginx manifest to a release tag.
- **gp-module:** hardened the steamcmd preset so scaffolded templates run the game as a non-root user.
- **docs:** hardened the accuracy of the game-container posture and OIDC group-claim documentation.
- **telemetry-receiver:** hardened ingest payload validation.
- **gameaction:** hardened console action parameter validation against shell and RCON metacharacters.
- **operator:** hardened tunnel credential handling: a credentials Secret not owned by its GameServer is now refused, the tunnel is scaled to zero, and TunnelReady=False (reason TunnelCredentialRefused) reports why.

## [0.3.0-rc.2] — not tagged

The second release candidate for v0.3.0 was not tagged separately; its changes
shipped in [0.3.0](#030--2026-10-05). It covers the changes merged since
v0.3.0-rc.1, mostly fixes from the v0.3 pre-release audit. They are listed
under [0.3.0](#030--2026-10-05) above, which also holds the rc.1 changes;
the Highlights below summarize what is new since rc.1.

### Highlights

- **Agent Prometheus metrics move to a dedicated listener (port 9090):** the
  agent now serves `/metrics` on its own unauthenticated `:9090` listener
  instead of the mTLS control port, where every agent scrape target was
  reported "down"; the chart's `PodMonitor` scrapes it by name (#476).
- **Owner-only server operations now need the owner or an admin:** see
  Upgrade Notes above.
- **Helm chart fixes:** `helm upgrade` works for releases not named
  `gameplane` and with `--reuse-values` from v0.2.0-beta.8, a reinstall over
  leftover CRDs updates them (#443), and `helm uninstall` keeps the games
  Namespace and the GameServers in it (#425).
- **Playit tunnels:** the tunnel NetworkPolicy now lets playit reach its
  relay (#488), and the playit-assigned address shows up in the
  GameServer's status (#447).
- **API fixes:** validation errors return 400/409 instead of 500 (#477), a
  required console-action parameter sent empty is rejected instead of taking
  its default (#491), and large file, log and capture transfers are no longer
  cut off by the 60 s timeout and 1 MiB body cap (#444).
- **Backup, restore and wipe:** a failed data wipe is reported instead of
  acknowledged (#436), and backup/restore quiesce-lifecycle fixes stop a
  server being left quiesced; a restore now also removes files created
  after the snapshot (#454).
- **Uploads and backups:** dashboard file and mod uploads over 1 MiB are no
  longer rejected (#426), and backup and restore Jobs can reach their
  repository when NetworkPolicies are enabled (#432).
- Further security hardening across the API, operator, agent and release
  pipeline (see Security hardening above).

## [0.3.0-rc.1] — 2026-09-23

The first release candidate for v0.3.0, the first Gameplane release without a
beta suffix. It contains the changes made since v0.2.0-beta.8 up to
2026-09-23; the entries under 0.3.0 above that come from later PRs
(the pre-release audit fixes) are in 0.3.0, not in this release.
Release candidates are for testing against diverse workloads and deployment
topologies before the v1-ready v0.3.0 GA; pre-releases are
published and listed in the GitHub releases page.

### Highlights

- **Every existing GameServer pod restarts once on upgrade** due to the network
  capture feature adding an emptyDir volume; plan your upgrade window accordingly.
- **User theme customization:** presets (Modern Pink, Legacy Orange) + custom
  accent/surface colors with WCAG AA contrast guarantee, custom CSS overlay, and
  safe-mode suspension on demand. Accessed via Settings → Theme & Appearance.
- **13 new top-steam-game modules** (FiveM, Farming Simulator 25, Euro Truck
  Simulator 2, Mount & Blade Bannerlord, tModLoader, Team Fortress 2, BeamMP,
  Left 4 Dead 2, The Isle, ARK, Arma Reforger, Hell Let Loose, Squad) with
  Gameplane-owned container images (`fivem`, `farming-simulator-25`,
  `euro-truck-simulator-2`, `beammp`).
- **Network capture for protocol reverse-engineering:** admin-only, on-demand
  packet capture from running game pods as ephemeral sidecar containers,
  downloaded as PCAPNG files (Wireshark-compatible).
- **Easy module building toolkit:** `gp-module` CLI (`init`, `validate`, `preview`,
  `package`) for scaffolding, authoring, and publishing custom game modules;
  web dashboard UI with live validation and cluster installation.
- **Install-time configuration:** Helm-seeded OIDC role mappings (no
  `bootstrap-admin` needed for OIDC-only installs) and default StorageClass for
  game-data PVCs.
- **Share link expiry options:** no-expiry, 15/30/60/90-day presets, or custom
  date; lifts the old 90-day cap that outlived long-running survival servers.
- **Console fixes:** non-default port handling (port-forward scenarios) and
  guarded `send()` before socket open.
- **Existing PVC support:** Helm `api.storage.existingClaim` lets installs
  point SQLite to a pre-existing PersistentVolumeClaim.

## [0.2.0-beta.8] — 2026-08-22

A dependency sweep: all Go modules bumped to latest available versions,
web dependencies updated, and CI image pins aligned to current stable releases.

### Added

- **Wake-on-connect for idle auto-sleep:** a sentinel component (distroless Docker
  image, configured via `operator.sentinelImage`) holds advertised ports while a GameServer
  is asleep and wakes it on a genuine connection attempt. Opt-in per server via
  `spec.idle.wakeOnConnect` (default false). New CRD fields:
  `GameServer.spec.idle.wakeOnConnect` (bool) and `GamePort.wakeProtocol`
  (enum: `minecraft|terraria|generic|none`, default `generic`). New shared
  module `gameproto/` for Minecraft and Terraria handshake parsing; UDP-only
  games use a generic packets-in-window heuristic. Works across all four expose
  modes; Hostport has asymmetric limitations documented in `docs/roadmap.md`.
  Costs one small pod per sleeping server.
- **Load-balancer address pools:** GameServers can now request a specific address
  pool or explicit public IP when exposed as LoadBalancer services, via optional
  `spec.networking.addressPool` and `spec.networking.address` CRD fields. The
  operator translates these to the cluster's load-balancer flavor (configured
  via `operator.addressManager` Helm value: `metallb` | `cilium` | `none`,
  default `none`): MetalLB gets pool → `metallb.io/address-pool` annotation and
  address → `metallb.io/loadBalancerIPs`; Cilium gets pool →
  `gameplane.local/lb-pool` label (admin mirrors it in
  `CiliumLoadBalancerIPPool.spec.serviceSelector`) and address →
  `lbipam.cilium.io/ips`. A new `AddressAssignment` status condition tracks the
  assignment outcome with eight reason codes (Assigned, AssignmentPending,
  PoolNotFound, AllocationFailed, AddressInUse, ServiceNotReady,
  IgnoredForExposureMode, NoAddressManagerConfigured). Dashboard support added
  for setting and viewing pool/address. See [`docs/networking.md`](docs/networking.md).

### Security

- **Signing key rotated:** cosign key type changed from Ed25519 to ECDSA P-256
  (cross-signed for trust continuity; see `docs/key-rotation.md`).
- **Transparency logging enabled:** all published images, the Helm chart (now
  signed for the first time), and official module bundles are signed and
  recorded in the public Sigstore Rekor transparency log. Signing is now
  fail-closed in CI (missing `COSIGN_PRIVATE_KEY` fails the release).

### Changed

- **Go dependencies:** telemetry-receiver, sentinel, and mcp-server updated
  to latest go-openapi versions (`github.com/go-openapi/{jsonpointer,jsonreference,swag}`
  v0.2x → v1.x); operator updated with 50+ indirect dependency bumps (go-git
  v5.19.1 → v5.19.2); api's `modernc.org/sqlite` v1.54.0 → v1.55.0; agent and
  e2e test suite indirect dependencies (k8s.io, golang.org/x packages) brought
  current.
- **Web dependencies:** `@tanstack/react-virtual` v3.14.8 → v3.14.9,
  `lucide-react` v1.26.0 → v1.27.0, `@types/node` v26.1.1 → v26.1.2,
  `globals` v17.7.0 → v17.8.0, `jsdom` v29.1.1 → v30.0.1, `postcss` v8.5.23 →
  v8.5.25.
- **CI image pins:** `setup-envtest` release-0.19 → release-0.24, Kubernetes
  (envtest) 1.31.0 → 1.36.2 (now in sync with the Makefile), and `kind` v0.24.0 →
  v0.32.0.
- **Container image defaults:** restic/restic 0.18.1 → 0.19.1 (charts/gameplane/values.yaml operator.resticImage default) and nginxinc/nginx-unprivileged 1.30-alpine → 1.31-alpine (web/Dockerfile base image).
- **`modules/build.sh`** gained `--tlog-upload` flag (passed by the release
  pipeline for official bundles); default stays offline for air-gapped authoring.
- **Module bundles** are now signed by the pushed manifest digest. `build.sh`
  previously took the first `sha256:` token in `oras push` output, which is not
  necessarily the manifest — a layer digest printed in full would have been
  signed instead (operator verification unchanged).

### Notes

- **TypeScript held at 6.x:** `@typescript-eslint/parser@8.65.0` declares
  `peerDependencies: typescript >=4.8.4 <6.1.0`, so upgrading to TS 7.x would
  break type-aware linting. Reevaluate when `@typescript-eslint/parser` publishes
  a v8.x major that supports TS 7+.
- **ESLint held at 9.x:** `eslint-plugin-react@7.37.5` declares no `^10` peer
  range, so upgrading to ESLint 10.x would break React linting. Reevaluate when
  `eslint-plugin-react` publishes a v8+ major or a 7.x patch that widens the
  peer range.
- **Prometheus client_golang:** `telemetry-receiver`'s
  `github.com/prometheus/client_golang` v1.24.1 is at latest; no update
  available.

## [0.2.0-beta.7] — 2026-07-18

A stabilization release: a full audit of code, the live dashboard, the API, and
the docs ahead of wider external testing. Highlights below.

### Security

- **api:** the WebSocket console/logs/files/players/actions/status/mods routes
  and the mod-id / mod-update handlers now **reject a `?cluster=` selector that
  isn't the local cluster** (404). These handlers only ever act on the control
  plane's own cluster, but RBAC authorized the namespaced permission against the
  caller-supplied `?cluster=` — so a user bound only to a *registered remote*
  cluster could pass `?cluster=<remote>` to satisfy RBAC and reach same-named
  **local** servers (RCON/PTY console, mod writes, log/file reads).
  Single-cluster installs were unaffected.
- **operator:** `Expose: Hostport` now binds only *advertised* template ports to
  the node — non-advertised admin ports (RCON/query/telnet consoles) are no
  longer exposed on the node IP, matching the Service and NetworkPolicy filters.

### Fixed

- **api:** the long-lived SSE `/events` stream and the WebSocket routes are no
  longer force-closed after 60 s by the global request-timeout middleware (which
  also spammed `superfluous response.WriteHeader` into the API log every
  minute). The 60 s deadline still applies to every normal request/response
  route.
- **api:** `/modules/catalog` never emits `"sources": null` for an
  installed-but-uncatalogued module (it serializes `[]`), which previously
  crashed the entire Modules page at render.
- **web:** a `Failed` module can now be uninstalled — its Uninstall button was
  disabled, trapping the user with a broken install and no way to remove it.
- **agent:** the Source-RCON and telnet console clients gained the auth-failure
  cooldown the other protocol clients already had — a wrong RCON password is no
  longer re-sent on every poller tick (which could self-inflict a Source-engine
  `sv_rcon_maxfailures` ban). Both now wrap the shared `ErrAuth` sentinel, and
  ban/kick reasons reject all control characters, not just CR/LF.
- **operator:** `BackupSchedule.status.lastSuccessfulTime` is now populated from
  the newest successful backup (the dashboard "Last run" and `kubectl` "Last"
  columns were always blank); the `Module` Pending path clears a stale `Pulling`
  condition; `GameServer` `setPhase` stamps `observedGeneration`; and the
  ModuleSource "indexed N of M" status message no longer goes negative for
  git/http/local/upload sources.
- **chart:** the operator (and API) metrics `ServiceMonitor`s now select a
  Service that actually exists **and** carries the matching
  `app.kubernetes.io/name` label — operator metrics, the PrometheusRule alerts,
  and the Grafana dashboard were never scraped before.
- **web:** per-node pod counts show `—` instead of a fake `0/<cap>` when the
  count is unavailable (matching CPU/memory), plus assorted accessibility labels
  and a fix to the cluster page's developer-facing empty-state copy.

### Changed

- **chart:** the `defaultModuleSource` template fallback is now `oci` (matching
  the shipped `values.yaml` default) rather than `git`.

### Docs

- Refreshed stale references: the current version, the 8th (`Cluster`) CRD, the
  RBAC database tables, the OCI default module source, the `telemetry-receiver`
  and `mcp-server` components, the full `ModuleSource` type list, the
  architecture diagram's reconcilers, and the changelog link footer. Clarified
  that SQLite is the production-tested database driver and Postgres is
  experimental (build-tag-gated, work-in-progress).

## [0.2.0-beta.6] — 2026-07-17

### Changed

- **modules:** official Factorio template now uses RCON (via the operator's
  `rcon.passwordFile` pointed at the image's self-generated `config/rconpw`)
  instead of pty-only; Factorio and Palworld templates gained a `players.list`
  capability (version 1.1.0).
- **api/web/chart:** the Admin Settings → Updates **channel selector is now a
  read-only label**. The old select persisted a channel that nothing consumed
  (Gameplane is upgraded via Helm, not an in-app updater); the channel is now
  the chart's informational `updates.channel` value, passed to the API as
  `--update-channel` and served on `GET /cluster/info` as `updateChannel`.
  `PUT /admin/config/updates` is gone (400 unknown section) and any legacy
  `updates` DB row is ignored.
- **operator:** module-declared stop sequences (`capabilities.lifecycle.stop`)
  now run over telnet RCON and over pod-attach to stdin (for `consoleMode:
  pty` games with no RCON), in addition to Source RCON. **CRD change:**
  `GameTemplate.spec.rcon.protocol` first dropped the never-implemented `http`
  value, then re-widened as real clients landed — it is now
  `source;telnet;websocket;battleye;satisfactory;palworld;none` (see Added).
- **modules:** categories are now plural — declare `categories:` as a list
  (a module appears in every category's filter chip), with legacy `category:`
  accepted and normalized. All 16 official modules declare categories explicitly
  instead of the game-slug regex fallback.

### Added

- **agent:** four new remote-console protocols behind the agent's existing
  `Exec` interface, so console / players / quiesce / lifecycle / actions all
  work over them: `websocket` (Rust's Facepunch WebRcon), `battleye` (BattlEye
  RCon — DayZ), `satisfactory` (its HTTPS function API), and `palworld` (its
  REST admin API). The `rcon.protocol` enum is now
  `source;telnet;websocket;battleye;satisfactory;palworld;none`. Rust, DayZ and
  Satisfactory each gain a console (plus a players list where the protocol
  exposes one). Satisfactory's admin password isn't a server-config value the
  operator can inject — it needs a one-time in-game claim, documented in the
  module.
- **modules:** **Palworld migrates off RCON, which upstream deprecated**
  ("scheduled to stop functioning in an upcoming update"). It now speaks the
  REST admin API (`protocol: palworld`, port 8212, Basic auth against the same
  `AdminPassword`), which is strictly better than the RCON it replaces: a real
  players list, and an announce that keeps its spaces — RCON's `Broadcast`
  truncated at the first space. Kick/ban are deliberately not offered: the REST
  API moderates by `userId` while the list yields display names.
- **modules:** rich, docs-verified quick actions for ten games, including the
  first ever for Terraria and Don't Starve Together (over the new stdin
  transport) and Rust (over websocket RCON). Minecraft gains an
  `announce-restart` sequence and drops its whitelist actions — the Players tab
  already owns whitelist. Five games get none, each with the reason recorded in
  its template: Valheim's dedicated server has no stdin command input at all,
  DayZ's BattlEye is too restricted to verify, 7DTD and Garry's Mod images
  can't wire a console password, and Enshrouded has no remote console.
- **actions:** quick actions gain `commands` (a sequence run in order,
  mutually exclusive with `command`), `transport` (`rcon` | `stdin`), and
  `group` (labelled sections on the server detail page). Stdin actions run
  over pod-attach from the API, so a `consoleMode: pty` game (Terraria, Don't
  Starve Together) can carry actions — fire-and-forget, the dashboard shows
  "sent". Param validation (the console-injection guard) moved into a shared
  `gameaction` module imported by both the agent and the API, so neither
  transport is trusted blind.
- **mcp-server:** new optional component — a strictly read-only Model
  Context Protocol (MCP) server for Gameplane clusters. Lets an AI assistant
  list/get the 7 Gameplane CRDs, Pods, and Events, fetch pod logs, and get a
  `propose_fix` suggestion (YAML/kubectl as text) — never create, update,
  patch, delete, or apply. Speaks MCP (JSON-RPC 2.0) over stdio only, no
  network port; off by default via `mcpServer.enabled`. See
  `mcp-server/README.md`.
- **api:** native S3 audit sink — batched NDJSON objects to any S3-compatible
  endpoint (`api.audit.s3.*`), alongside the existing stdout/webhook/syslog
  sinks. Events are buffered and flushed when ANY of: 100 events, 1 MiB, or 5
  seconds elapsed. Works with AWS S3, MinIO, Backblaze, Wasabi, etc. Retries 3
  times on transient errors; watch `gameplane_audit_s3_events_total` for
  delivery health.
- **operator:** GameTemplate `rcon.passwordFile` — point the console agent at
  a game-managed password file inside the data volume (e.g., Factorio's
  `config/rconpw`). Precedence: `passwordSecretRef` > `passwordFile` >
  operator-generated Secret. No Secret is created or injected when using
  `passwordFile` mode; the agent reads the file on every connection.
- **api/web/rbac:** per-GameServer access control — server owners and
  collaborators get enforced per-server access on top of namespace role
  bindings. Collaborators are managed from the new Access section (server
  settings) and shared servers appear under "Shared with you"; destructive
  actions (delete, wipe, transfer, collaborator management) stay owner-only.
  (#77)
- **operator/modules:** configurable players-list command — GameTemplate
  capabilities can set the RCON command and an optional per-line entry regex
  for reading the online player list; both the Players tab and the heartbeat
  player counts honor it. (#76)
- **agent/mods:** Factorio mod-portal credentials — mod registry providers
  accept a `credentialsSecretRef` (Secret with `username`/`token` in the
  GameServer's namespace); the agent injects credentials for
  mods.factorio.com downloads, with URL redaction keeping the token out of
  logs. (#78)
- **observability:** log levels are now configurable everywhere — the API and
  agent accept `--log-level`/`GAMEPLANE_LOG_LEVEL` (debug|info|warn|error;
  unknown values degrade to info), the chart wires `api.logLevel` and the
  previously-dead `operator.logLevel` (zap: debug|info|error), and a new
  `operator.agentLogLevel` injects the level into agent sidecars (left empty
  it injects nothing, so upgrades don't roll every game pod).
- **auth:** OIDC providers can now map IdP groups to dashboard roles —
  per-provider extra scopes, a configurable groups claim, group→role
  mappings with most-privileged-wins, a default role (including `deny` to
  refuse unmatched logins), and role re-sync on every login when mappings
  are configured (the IdP becomes the source of truth; providers without
  mappings keep today's viewer-then-promote behavior).
- **api/web:** new admin-only **System Logs** viewer — `GET
  /admin/system-logs/{component}` streams the operator or API pod's logs
  (tail + optional 50s follow window; fixed namespace and label selector
  only), and the new dashboard page (Admin → System logs) renders the
  stream in a scrollback panel with component/tail/follow controls, a pod
  badge, stick-to-bottom auto-scroll, and a download button.
- **operator/modules:** game memory settings can now **size themselves to
  the container memory limit** — a configSchema field may declare
  `autoFromMemoryLimit: {percent}`, and when the user leaves it empty the
  operator computes percent% of the server's effective memory limit
  (e.g. 8Gi × 75% → `6144M`), re-tracking the limit whenever the server
  is resized. The minecraft-java module (2.7.0) adopts it for
  `MAX_MEMORY`/`INIT_MEMORY`: JVM heaps now follow the wizard's memory
  slider instead of a static `2G` default, ending both the OOM kills
  from heaps set at/above the limit and the RAM wasted below it.
  Explicit values still win, and the bundle's `gameplaneMinVersion`
  keeps older operators from silently ignoring the field.
- **telemetry:** a home for the anonymous-usage reports — the new standalone
  **`telemetry-receiver`** component (own Go module + image, like the
  audit-syslog bridge) accepts the API's daily `{version, servers,
  templates}` POST on `/ingest`, logs it structurally, and exposes
  aggregate Prometheus metrics (`gameplane_telemetry_reports_total` by
  version, fleet-size histograms). The chart can deploy it with
  `api.telemetry.receiver.enabled=true` (the API is auto-pointed at it),
  or aim the API at an external receiver via `api.telemetry.endpoint`;
  an optional shared ingest token (`api.telemetry.authSecretRef`) guards
  `/ingest` and rides the API's new `GAMEPLANE_TELEMETRY_AUTH` env.
  Previously the Admin Settings toggle worked but there was nowhere for
  the data to go.
- **auth:** identity providers are now **managed from the dashboard and
  applied live** — Admin Settings → Authentication gained an "Add
  provider" form (generic OIDC, Google preset, GitHub-via-bridge preset):
  issuer + client id go in the auth config, the client secret lands in an
  API-managed Secret (`gameplane-auth-<name>`), and the new
  `/auth/oidc/{provider}/start|callback` routes resolve providers through
  a registry that re-reads the config per request — a saved provider
  works without an API restart, and several OIDC providers can coexist.
  The login page renders one button per enabled provider and hides the
  password form when local login is disabled; disabling local now
  actually gates `/auth/login` (neutral 403). Helm-flag OIDC keeps
  working untouched as the read-only `helm` provider on its legacy
  routes (and its callback now links accounts correctly — the store was
  never attached before, so every Helm-flag OIDC login 500'd). Break-
  glass for a lockout: `bootstrap-admin --enable-local-login`.

- **e2e:** a **Terraria protocol bot** joins the Minecraft one — the opt-in
  bot bucket now also boots a real Terraria server (the same
  passivelemon/terraria-docker image the shipped module uses), completes
  the ConnectRequest → ContinueConnecting handshake with a bespoke minimal
  protocol client (`test/e2e/internal/terrabot`, self-correcting on
  version-mismatch kicks), and asserts the server answers a world-data
  request — proving the module template boots a genuinely joinable server.
  Valheim/Palworld (steamcmd, proprietary UDP) and Factorio (UDP-only, no
  control channel) remain out of scope for CI bots.
- **notifications:** a new **ntfy** sink kind — POSTs each event to an ntfy
  topic URL (ntfy.sh or self-hosted) with the headline in the `Title`
  header, `Priority: high` on failures, and an optional access token.
- **notifications:** the **Add sink form now takes the credential value
  directly** (webhook URL, ntfy topic + token, SMTP settings) instead of
  requiring a pre-created labelled Secret referenced by name. The API
  stores the value as a Secret named `gameplane-notify-<sink>` (labelled
  `gameplane.local/notification-sink=true` +
  `gameplane.local/managed-by=gameplane-api`) and wires the sink's
  `configRef` automatically; deleting the sink cleans the Secret up.
  Secrets created with kubectl/GitOps keep working and are never deleted
  through the dashboard. The cryptic "Name (DNS label)" help text is gone
  too.

- **mods:** direct **file upload** — a third "Upload file" mode on the Mods
  install page sends a local mod straight to the server (multipart to the
  agent, drop zone + progress in the dialog). The agent applies the same
  name/extension/size checks as URL installs and unpacks archives for
  extract-mode loaders; uploads are recorded as provider `upload` in the
  install manifest and are never update-checked. Because an upload carries
  no SSRF risk, it works even for modules without a download allowlist
  (e.g. installing locally built `.pak` files on a Palworld server).

- **web:** servers can now **switch game version after creation** — a new
  "Version" section in Server Settings (shown when the template declares a
  version catalog) offers the same version+loader picker as the Create
  wizard, with a default badge, a callout explaining that each loader keeps
  its own preserved mod volume, and an image-override warning with one-click
  clear. Saving restarts the server on the new version; the operator side
  (image/env swap, per-loader mod-PVC switching, unknown-id failure) was
  already fully wired and is now also covered by an end-to-end
  version-switch test against a live cluster.
- **web:** the Mods tab understands mod provenance — managed mods show a
  provider + version badge (from the agent's install manifest) while files
  placed outside the panel read "unmanaged"; a **Check updates** button runs
  the batch update check and surfaces per-mod "x.y.z available" pills with
  one-click **Update** (in-place upgrade via `replaces`) and **Update all**;
  registry installs now record their provenance so new installs are managed
  from day one; and credential-gated registry files (Factorio portal) hand
  off to the From-URL form prefilled instead of a one-click install that
  would fail.

- **agent/mods:** installed mods now carry an **install manifest**. Each mod
  volume keeps a hidden `.gameplane-mods.json` ledger recording where every
  panel-installed mod came from (registry provider, project, version, source
  URL, install time); `GET /mods` merges it into listings (`meta` per mod,
  `null` for files placed out-of-band), and `POST /mods/install` accepts
  optional `meta` (registry identity to record) and `replaces` (an existing
  mod to swap out atomically — the new file lands first, so a crash can only
  ever leave a duplicate, not a missing mod). A corrupt manifest degrades to
  "unmanaged" listings and self-heals on the next install/remove. This is the
  foundation for update detection and one-click mod upgrades in the dashboard.
- **api/mods:** batch **mod update detection** — `GET
  /servers/{name}/mods/updates` reads the server's install manifest from the
  agent and checks every managed mod against its registry provider (latest
  release compatible with the active loader + game version), returning the
  update list plus per-mod errors in one call. Results are TTL-cached and
  upstream lookups are concurrency-bounded, so page revisits don't hammer
  Modrinth & co. Upgrades ride the existing install endpoint's `replaces`
  field. A new `api-mods` e2e bucket proves the manifest round-trip
  (install with metadata → listed with metadata → in-place upgrade →
  remove) through the full API → agent → volume stack.
- **registry:** a fifth mod-registry engine — the official **Factorio mod
  portal** (`mods.factorio.com`). Templates can declare
  `capabilities.mods.registry.providers: [{provider: factorio}]` to browse
  and search the portal (keyless, catalog cached with a TTL, filtered by the
  active version's `gameVersion` major token). Portal downloads require the
  player's own factorio.com credentials, which the server must never embed
  in URLs it returns to browsers — files are flagged `requiresAuth: true`
  and the dashboard hands off to the from-URL install form instead of
  one-click install. Groundwork for the upcoming official Factorio module.

- **notifications:** the sinks configured under Admin Settings →
  Notifications now actually **deliver**. The API watches GameServer /
  Backup / Restore status transitions and pushes matching events —
  `server.unhealthy`, `server.recovered`, `backup.failed`,
  `backup.succeeded`, `restore.failed`, `restore.succeeded` — to Discord,
  Slack, SMTP, or generic-webhook sinks (previously the panel persisted
  sinks that nothing read). Sinks grew per-event filters (failures on by
  default) and a `configRef` pointing at a labelled Secret
  (`gameplane.local/notification-sink=true`) holding the webhook URL / SMTP
  credentials; a new `POST /admin/notifications/sinks/{name}/test` endpoint
  test-fires a sink synchronously. Outbound dials are SSRF-guarded
  (`netguard.IsAllowed`), delivery is best-effort with bounded retry, and
  outcomes are counted at `/metrics` as `gameplane_notify_deliveries_total`.
  See [`docs/notifications.md`](docs/notifications.md).

### Fixed

- **operator/chart:** game pods ran a **stale agent** on a floating image tag.
  The operator injects `--agent-image=…:edge` but never set a pull policy, so
  Kubernetes defaulted the agent container to `IfNotPresent` and every game pod
  reused whatever the node had cached — one live pod was running an agent 12
  days old. New agent features (the four protocols above) could never reach a
  game pod, and an unknown protocol silently fell back to Source RCON. The
  agent now inherits the chart's `image.pullPolicy`.
- **chart:** the default module catalog is now **OCI, not git**. A git source is
  single-version by construction (one ref = one `module.yaml` = one version), so
  bumping a module *replaced* its version and every install pinned to the old one
  went `VersionUnavailable`. OCI lists tags, so each release *adds* a version and
  the catalog keeps a real history you can pin and roll back to.
- **api/web:** the cluster meters told two lies — CPU/memory always read **0%**
  because the API never asked metrics-server (it now does, via the aggregated
  API, degrading to "—" where none is installed), and storage read **>100%** on a
  healthy cluster because it divided PV *provisioned* capacity by node
  *ephemeral-storage*. Storage is now presented as provisioned-of-physical with
  overcommit as an explicit state.
- **chart:** Admin → Updates showed `stable` on an `:edge` install; the channel
  now derives from `image.tag` unless set explicitly.

- **web:** file browser (list/read/write/upload/delete) now works for servers
  shared from a non-default namespace — the namespace query param was being
  inserted mid-URL, producing 400s and a silently-empty file tree.
- **web:** servers shared from other namespaces are now **navigable** —
  the detail route and namespace-aware API calls (lifecycle, console, files,
  players, and mods) carry the server's namespace through search params and
  query strings, while backups and schedules remain cluster-scoped. Player
  counts no longer render `"-1 online"` when the maximum is unknown (agent
  metric unavailable); they show just the online count instead.
- **api/web:** the Cluster page no longer presents **"Add node" and
  "Download kubeconfig" as click-to-error dead-ends** on installs where
  cluster operations are off (the default). `GET /cluster/info` now reports
  the `clusterOps` flag, and the dashboard disables both buttons with a hint
  pointing at `clusterOps.enabled` in the Helm values.
- **api/web:** the Authentication admin section can no longer save a config
  with **zero enabled identity providers** — a state that would have locked
  everyone out at their next logout. The API rejects such saves (422,
  "at least one identity provider must stay enabled") and the dashboard
  disables the toggle on the last enabled provider with an explanatory hint.
- **web:** the Create Server wizard no longer produces **unschedulable
  servers**. It set only resource *limits*, so Kubernetes defaulted
  requests to match — a 4-core limit then needed a fully-empty node and sat
  `Pending` forever on any partially-used cluster. The wizard now caps CPU /
  memory at the largest single node's capacity (shown as a hint, enforced on
  the field and the step), and sets an explicit modest CPU **request** below
  the limit (memory is still guaranteed at the limit), so a new server
  schedules onto a node with room. Defaults lowered to 2 cores / 4 GiB /
  20 GiB.
- **web:** raw byte counts in Kubernetes event messages (e.g. "Image size:
  333546371 bytes") are now shown human-readable ("318 MB") on the server
  Overview.

## [0.2.0-beta.5] — 2026-07-03

### Added

- **ci/supply-chain:** the cosign **public key is now published** — committed
  under signing/ as [`cosign.pub`](signing/cosign.pub), exported by CI (job summary +
  artifact on every edge publish), and shipped as a release asset. Both publish
  workflows now **verify each signature right after signing** with the key
  derived from the CI secret, and fail the publish if the committed
  `cosign.pub` drifts from the signing key. README and docs gained
  `cosign verify` instructions (the key is Ed25519; offline/keyed, so
  verification takes `--insecure-ignore-tlog=true`).
- **ci:** tagged releases now get a **GitHub Release page automatically** —
  notes extracted from the tag's CHANGELOG section, prereleases flagged,
  `cosign.pub` attached, idempotent on re-runs. (beta.4's page was backfilled
  by hand.)
- **website:** Gameplane has a public marketing + docs site at
  <https://gameplanepanel.github.io/website/> — features, game
  showcase, an AMP comparison, and the full documentation set, designed
  screen-first in `design.pen` (18 frames) and built with Astro. The source
  lives in the separate
  [`gameplane-website`](https://github.com/GameplanePanel/website)
  repo, mounted here as the `website/` submodule.
- **web:** the last UI-audit parity items — a show/hide toggle on the login
  password field, user emails shown under display names on the Users page,
  port overrides editable in the Create Server wizard's Network step (the CRD
  and Settings tab already supported them), and "Back up now" relocated to a
  header button + dialog on the Backups page, matching the design.

### Changed

- **ci:** the three kind e2e jobs (core / extended / game bot) were collapsed
  into a single job running the same three suites, in the same order, against
  one cluster — they were already fully serialized by the shared concurrency
  group, so the split only cost duplicate image builds, cluster setups, and
  queue slots (~15-20 min per run). Docs-only changes no longer trigger the
  test pipeline at all (`paths-ignore`); no test was removed.

## [0.2.0-beta.4] — 2026-07-01

### Added

- **operator:** fleet metric `gameplane_gameservers{phase=…}` exported on the
  operator's `/metrics` endpoint — one gauge per GameServer lifecycle phase,
  computed from the controller cache at scrape time (so it never drifts from
  reconcile state). The bundled Grafana dashboard gains "GameServers
  running/failed" stats and a stacked "GameServers by phase" graph, and
  `prometheusRules.enabled` gains a `GameplaneGameServerFailed` alert. Until
  now the dashboard and alerts plotted only controller-runtime internals; this
  is the first domain metric.
- **operator:** companion fleet metric `gameplane_backups{phase=…}` (one gauge
  per Backup phase), with a "Backups failed" stat + stacked "Backups by phase"
  graph on the dashboard and a `GameplaneBackupFailed` alert — a silently failed
  backup is a data-loss risk, so it's worth paging on.
- **ci:** the published component images (`:edge` on every `main` push and the
  versioned images on a `v*` release) are now keyed-cosign-signed by digest
  (offline, no Rekor), matching the official module bundles. Verify with
  `cosign verify --key cosign.pub ghcr.io/gameplanepanel/gameplane/<component>`.
  Gated on `COSIGN_PRIVATE_KEY`, so publishing still works before the key is set.
  Signing and publishing run only on `main`/tags, never on PRs.
- **api:** server-side audit-log export — `GET /admin/audit/export?format=csv|json`
  (admin-only) streams the **entire** audit trail, optionally bounded by RFC3339
  `since`/`until`. Unlike the dashboard's client-side CSV (only the loaded page),
  this returns the full log in one download for compliance/archival, streamed
  row-by-row so a large table isn't buffered in memory.
- **api:** outbound **audit-log webhook push sink** — set `api.audit.webhook.url`
  and the API POSTs each audit event as JSON to that endpoint (a log aggregator's
  push API, a SIEM, or your own receiver), alongside the database. It mirrors,
  never gates: events always persist, and a slow or unreachable endpoint never
  blocks or fails a request (bounded async buffer, drop-and-count on overflow,
  surfaced at `gameplane_audit_webhook_events_total{result=sent|failed|dropped}`
  on `/metrics`). An optional `Authorization` header is Secret-sourced
  (`api.audit.webhook.authSecretRef`), never a flag.
- **audit-syslog-bridge:** a new, generic HTTP-JSON → **syslog** relay image that
  sits behind the audit webhook sink, so audit events can be forwarded to a
  syslog/SIEM collector (RFC 5424 over TCP, TCP+TLS, or UDP). Deploy the bundled
  relay with `api.audit.webhook.syslogBridge.enabled=true` +
  `…syslogBridge.syslog.addr`, and the chart auto-points the webhook at it (off
  by default). The bridge forwards the request body verbatim, so it works for
  any JSON webhook source, not just Gameplane.

### Changed

- **chart:** the bundled `defaultModuleSource` now defaults to a **git** source
  that indexes the public `gameplane-module` repository, so the official games
  appear in the Modules page out of the box — no OCI registry to publish first.
  Set `defaultModuleSource.type: oci` to pull (optionally cosign-signed) bundles
  from a registry instead. **Breaking values change:** the former top-level
  `url` / `insecure` / `modules` / `pullSecretName` / `verify` keys moved under
  `defaultModuleSource.oci.*`.
- **chart:** the official module-signing public key (ed25519) now ships in
  `defaultModuleSource.oci.verify.cosignPublicKey`, so verifying official bundles
  is just `type: oci` + `oci.verify.enabled: true` — no key to paste. Still off
  by default.

### Fixed

- **operator:** the Servers list "Node" column was always blank — nothing ever
  set the `gameplane.local/node` annotation the dashboard reads. The GameServer
  reconciler now keeps it in sync with the node the game pod is scheduled on
  (and clears it when the server is stopped), so the column shows real placement.

## [0.2.0-beta.3] — 2026-06-27

### Added

- **chart:** bundled observability — `prometheusRules.enabled` ships a
  `PrometheusRule` of operator alerts (reconcile errors, workqueue backlog,
  stuck reconcile) on the standard controller-runtime metrics, and
  `grafanaDashboards.enabled` ships a Grafana dashboard ConfigMap (reconcile
  rate/errors/latency, workqueue depth) for the Grafana sidecar to auto-import.
  Both off by default, alongside the existing `serviceMonitors`.
- **Signed module bundles.** `modules/build.sh` gains an opt-in `--sign` flag
  that keyed-cosign-signs each pushed bundle by digest (offline; no
  transparency-log upload), and the `release.yaml` workflow gains a `modules`
  job that pushes and signs the official `modules/*` bundles on every `v*` tag.
  The job is gated on a `COSIGN_PRIVATE_KEY` secret, so releases still succeed
  before a signing key is provisioned.
- **chart:** `defaultModuleSource.verify` (`enabled` / `cosignPublicKey`, off by
  default) wires the published signing key into a `gameplane-module-cosign-pub`
  Secret and sets `spec.verify.key` on the default source, so installs can
  refuse any unsigned or wrong-key bundle. See
  [`docs/module-authoring.md`](docs/module-authoring.md#signing-official-bundles).

### Changed

- **BREAKING — CRD API group renamed `gameplane.gg` → `gameplane.local`.** Drops
  the `.gg` TLD; all seven CRDs, their labels/annotations (`gameplane.local/*`),
  and RBAC now use the `gameplane.local` group, and manifests are
  `apiVersion: gameplane.local/v1alpha1`. (A CRD group must be a dotted DNS
  subdomain, so a bare `gameplane` is not valid.) No tagged release ever shipped
  the `.gg` group, so this only affects unreleased/edge installs. Recreate CRDs
  after upgrading (`kubectl apply -f charts/gameplane/crds/`) — existing
  `*.gameplane.gg` custom resources are not migrated automatically.
- **Modules moved to their own repo.** The `modules/` tree (the official game
  template bundles + `build.sh`) now lives in the standalone `gameplane-module`
  repository, vendored back here as a git submodule at the same path. Nothing
  changes at runtime — the operator still pulls bundles from an OCI registry —
  but after cloning you must run `git submodule update --init` (or clone with
  `--recurse-submodules`) before `make dev-up` / `make modules-push`.

## [0.2.0-beta.2] — 2026-06-22

### Changed

- **Renamed the project from Kestrel to Gameplane.** This is a breaking rebrand
  that spans every layer:
  - **CRD API group** `kestrel.gg` → `gameplane.local` (all seven CRDs). Existing
    clusters must be **recreated** — Helm never upgrades CRDs across a group
    change, and there is no in-place migration for `v1alpha1` objects.
  - **OCI module bundles** — media types `application/vnd.kestrel.*` →
    `application/vnd.gameplane.*` and the manifest field `kestrelMinVersion` →
    `gameplaneMinVersion`; existing bundles must be re-pushed
    (`make modules-push`).
  - **Helm chart** `kestrel` → `gameplane`, default namespaces
    `kestrel-system` / `kestrel-games` → `gameplane-system` /
    `gameplane-games`, the image registry, and every `kestrel-*` object name.
  - **Environment variables** `KESTREL_*` → `GAMEPLANE_*`.
  - **Auth cookies and CSRF header** (`kestrel_session`, `kestrel_csrf`,
    `X-Kestrel-CSRF`, …) → `gameplane_*` / `X-Gameplane-CSRF`; active sessions
    are invalidated on upgrade and users must re-login.
  - **Go module path** `github.com/kestrel-gg/kestrel` →
    `github.com/GameplanePanel/gameplane`.
- Synced `web/package.json` to the chart version (it had been left at `0.1.0`).

## [0.2.0-beta.1] — 2026-06-22

First **beta**. The control plane (operator, API, agent) and the dashboard are
feature-complete for the v1 scope and have been stabilized for external
testing. Not yet recommended for unattended production workloads — see
[Beta status & known limitations](README.md#beta-status--known-limitations).

### Highlights (the beta feature surface)

- **GameServers** — create / start / stop / restart / clone / wipe-data, with a
  guided 4-step creation wizard (template → configure → network → review),
  per-server resource limits, node placement, env vars, and a CIDR ingress
  allow-list. Provisioning sub-status surfaces image pull / install / waiting-
  for-agent / crash-loop reasons.
- **Console, logs, files, players** — RCON/PTY console with a command bar and
  resilient reconnect; pod + game-file log views with level filtering; a Monaco
  file editor; and player moderation (kick/ban/unban) plus whitelist management.
- **Backups & restore** — on-demand and scheduled backups (restic-snapshot and
  CSI volume-snapshot strategies), retention policies, and restore-as-new-server.
- **Modules** — game templates distributed as signed OCI bundles, an in-app
  registry browser (Modrinth / CurseForge / Hangar) for mods and modpacks, and
  SSRF-guarded fetching with optional cosign signature verification.
- **RBAC & audit** — admin / operator / viewer roles with a permission catalog,
  local (argon2id) and OIDC login, and a human-readable audit log.
- **Cluster** — node overview with cordon / drain and kubeconfig download.

### Fixed (stabilization for beta)

- **operator:** surface `BackupSchedule` retention-trim failures as a
  `RetentionTrimmed` status condition instead of swallowing them, and persist
  status changes even on dormant/suspended reconciles.
- **operator:** clear a `Module`'s `Pulling` condition on failure so a failed
  module no longer shows "Pulling" and "Failed" at once.
- **api:** `:restart` now reliably recycles the pod — it waits for the
  StatefulSet to drain before resuming, instead of racing the operator's
  reconcile (which left the pod untouched under load).
- **web:** fixed a login password-field accessibility bug (a `<label>` wrapping
  the "Forgot?" button mis-bound the field), a registry browser that collapsed
  expanded results on every search keystroke, and a stale audit-log assertion.
- **web:** added the design's "Audit log" quick-link to the Users header.
- **ci/test:** made the e2e `kubectl port-forward` helper resilient to a loaded
  runner (retry + longer readiness window), eliminating a cascade of flaky
  API e2e failures.

[0.6.4]: https://github.com/GameplanePanel/gameplane/compare/v0.6.3...v0.6.4
[0.6.3]: https://github.com/GameplanePanel/gameplane/compare/v0.6.2...v0.6.3
[0.6.2]: https://github.com/GameplanePanel/gameplane/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/GameplanePanel/gameplane/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/GameplanePanel/gameplane/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/GameplanePanel/gameplane/compare/v0.4.3...v0.5.0
[0.4.3]: https://github.com/GameplanePanel/gameplane/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/GameplanePanel/gameplane/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/GameplanePanel/gameplane/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/GameplanePanel/gameplane/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/GameplanePanel/gameplane/compare/v0.3.0-rc.1...v0.3.0
[0.3.0-rc.2]: https://github.com/GameplanePanel/gameplane/compare/v0.3.0-rc.1...v0.3.0
[0.3.0-rc.1]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.8...v0.3.0-rc.1
[0.2.0-beta.8]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.7...v0.2.0-beta.8
[0.2.0-beta.7]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.6...v0.2.0-beta.7
[0.2.0-beta.6]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.5...v0.2.0-beta.6
[0.2.0-beta.5]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.4...v0.2.0-beta.5
[0.2.0-beta.4]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.3...v0.2.0-beta.4
[0.2.0-beta.3]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.2...v0.2.0-beta.3
[0.2.0-beta.2]: https://github.com/GameplanePanel/gameplane/compare/v0.2.0-beta.1...v0.2.0-beta.2
[0.2.0-beta.1]: https://github.com/GameplanePanel/gameplane/releases/tag/v0.2.0-beta.1
