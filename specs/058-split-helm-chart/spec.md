# Feature Specification: Split the Helm chart

**Feature Branch**: `spec/058-split-helm-chart`

**Created**: 2026-12-24

**Status**: Draft; OD-1 to OD-4 are settled, OD-5 (raised by the plan) is open (see `OPEN-DECISIONS.md`)

**Input**: User description: "Every currently optional feature moves from a flag on/off to a separate helm install, to reduce the size. Like the main one, then DNS independent, and so on."

## Problem

Gameplane ships as one Helm chart. Every optional feature lives in it behind an on/off setting, so every install carries the files of every feature, used or not.

The packaged chart has a hard size limit for some installs. A k3s `HelmChart` object with the chart embedded in it, applied the usual way (for example by Argo CD), stores the chart in one Kubernetes annotation, and Kubernetes refuses annotations over 262,144 bytes. The chart is stored there as text that is one third larger than the package, so the package itself must stay under 196,608 bytes. This already broke the maintainer's own install once (2026-11-23, fixed by #1087).

The chart is at that limit again. On master `4d4ef80` (v0.6.4) the package is about 187 kB. Spec 055 (bundled PostgreSQL) brings it to about 193 kB and records the problem as its OD-8. #1397 (shorter CRD help text) is on hold for the same reason. Each new feature now has to fight for bytes.

This feature moves each optional feature out of the main chart into a chart of its own, installed with its own `helm install`. The main chart then carries only what every install needs, and an install only downloads the features it uses.

Words used below:

- **Main chart**: the `gameplane` chart after this feature. It installs the panel and what game servers need.
- **Add-on**: an optional feature that has its own chart after this feature. **Add-on chart**: that chart.
- **Old setting**: the on/off setting, and the settings under it, that turn an add-on's feature on in the main chart today.
- **Embed limit**: 196,608 bytes for the packaged main chart (262,144 bytes once embedded).
- **Split release**: the first Gameplane release with this feature.

### State today, checked on master `4d4ef80` (v0.6.4)

Sizes are the bytes each feature adds to the packaged chart, measured by packaging the chart with and without its files. They are close estimates, not exact figures.

| Feature | Old setting | Default | Bytes in the package | What an install must keep when it moves |
|---|---|---|---|---|
| DNS record managers (spec 046) | `dns.enabled` and `dns.managers.*` | off | about 8,000 (11,400 with its two CRDs) | The cluster identity, the DNS certificate authority, the credential namespaces and their Secrets, every DNSZone and DNSRecordSet. All are already kept on uninstall |
| SFTP access (spec 040) | `sftp.enabled` | off | about 2,500 | The host key (already kept on uninstall), the public address, the Service address users connect to |
| MCP server | `mcpServer.enabled` | off | about 1,000 | Nothing stored |
| Audit syslog bridge | `api.audit.webhook.syslogBridge.enabled` | off | about 1,250 | Its token Secret (already kept), the collector address |
| Telemetry receiver | `api.telemetry.receiver.enabled` | off | about 2,300 | Its data volume `gameplane-telemetry-receiver-data`. It is **not** marked to be kept today: Helm deletes it when its template leaves the chart |
| Grafana dashboards | `grafanaDashboards.enabled` | off | about 12,300 | Nothing stored |
| Alert rules and metric scraping | `prometheusRules.enabled`, `serviceMonitors.enabled` | off | about 7,400 | Nothing stored |
| Node diagnostics capture worker | `capture.nodeDiagnostics.enabled` | off | about 600 | Its namespace and capture storage |
| Remote cluster gateway | `gateway.enabled` | off | about 1,700 | Its registration with the central panel |
| Cluster operations, native Kubernetes roles | `clusterOps.enabled`, `nativeRBAC.enabled` | off | about 1,100 together | Role bindings |
| All of the above | | | about 38,700 of 187,400 | |

Other facts that shape the scope:

- The CRDs are about 80,000 bytes of the package, 43% of it. This feature does not shrink them; #1397 does.
- The settings file with its comments is about 23,500 bytes. The part that documents moved features leaves with them.
- Relay tunnels (frp, Tailscale, playit) have no on/off setting in the chart and no chart files of their own: the operator starts them per server. There is nothing to move.
- Packet capture on game servers (`capture.enabled`) is a switch read by the API, the gateway and the operator, with one CRD. Only its node diagnostics worker has chart files.
- Some settings named `enabled` are not optional features but the shape of the install or its safety: `operator.enabled`, `api.enabled`, `web.enabled`, `ingress.enabled`, `networkPolicies.*`, `crds.autoApply.enabled`, `api.oidc.enabled`, `argoCD.enabled`, the default module and theme sources.
- The main chart wires some features into the panel at install time: the API is given the bridge's and the receiver's address, the operator is told that DNS is on, and the network rules open the paths between the panel and each feature.
- Charts are published per release under `oci://ghcr.io/gameplanepanel/charts/`, today `gameplane` and `gameplane-crds`.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - A panel with optional features moves to the split release without losing anything (Priority: P1)

An admin runs a panel with DNS, SFTP and alert rules turned on. They upgrade to the split release. The upgrade does not silently drop those features: it stops and tells them, for each feature they use, the command that installs its add-on. After they follow it, every feature works as before with the same data: the same DNS zones and records, the same SFTP host key and address, the same telemetry history.

**Why this priority**: the change is breaking. An upgrade that removes DNS or SFTP without a word, or deletes stored data, is the worst outcome this feature can have.

**Independent Test**: install the last release before the split with every optional feature on and data in each. Upgrade by following only the upgrade guide. Compare zones, records, the SFTP host key fingerprint, the telemetry history, the bridge's delivery and the alert rules before and after.

**Acceptance Scenarios**:

1. **Given** a panel with an old setting turned on, **When** the admin upgrades the main chart to the split release with unchanged settings, **Then** the upgrade stops before changing anything and names each feature in use, its add-on chart and the upgrade guide.
2. **Given** the same panel, **When** the admin follows the guide for each feature, **Then** each feature works again and no stored data, key, credential, DNS record or published address has changed.
3. **Given** a panel with the telemetry receiver and its data volume, **When** the move is done, **Then** the history recorded before the move is still shown.
4. **Given** a panel with the SFTP endpoint, **When** the move is done, **Then** an SFTP client that connected before connects again without a host key warning and at the same address.
5. **Given** a panel with DNS zones, **When** the move is in progress and the DNS parts are stopped, **Then** the records already published at the provider stay as they are, and none is deleted or duplicated when the DNS add-on starts.
6. **Given** a panel with no optional feature on, **When** the admin upgrades with unchanged settings, **Then** the upgrade goes through with no extra step.
7. **Given** a panel managed by Argo CD or Flux, **When** the admin moves to the split release, **Then** the guide gives the steps for that tool, and the tool's pruning does not delete data the add-on needs.

---

### User Story 2 - The main chart fits where it is embedded (Priority: P1)

An admin installs Gameplane through a k3s `HelmChart` object with the chart embedded, or through any tool with the same limit. The main chart fits, with room for the features planned next, and the project notices in review, not in production, when it stops fitting.

**Why this priority**: it is the reason for the request.

**Independent Test**: package the main chart of the split release, embed it the way k3s does and apply it to a test cluster with the default apply method.

**Acceptance Scenarios**:

1. **Given** the split release, **When** the main chart is packaged, **Then** it is under the embed limit with the margin of SC-001.
2. **Given** a pull request that makes the main chart exceed its size budget, **When** CI runs, **Then** it fails and names the size and the budget.
3. **Given** any add-on chart, **When** it is packaged, **Then** it is under the embed limit too.

---

### User Story 3 - A new install adds only the features it wants (Priority: P2)

An admin installs the main chart and has a working panel. Later they want SFTP. They run one `helm install` for the SFTP add-on with the SFTP settings. The panel shows SFTP as available without any change to the main install. When they no longer want it, they uninstall the add-on and the panel stops offering it.

**Why this priority**: this is how every feature is turned on after the split, for new and moved installs alike.

**Independent Test**: on a fresh install, add and remove each add-on one at a time and in pairs, and check that the feature works, that the panel shows its state correctly, and that the main install's settings were never touched.

**Acceptance Scenarios**:

1. **Given** a running panel, **When** the admin installs an add-on, **Then** the feature works within 2 minutes without a change to the main install's settings.
2. **Given** an add-on is installed, **When** the admin uninstalls it, **Then** the panel stops offering the feature within 2 minutes, the rest of the panel is unaffected, and data that today survives turning the feature off survives the uninstall.
3. **Given** an add-on chart is installed in a cluster with no Gameplane main install, or in the wrong namespace, **When** the install runs, **Then** it stops with a message that says what is missing.
4. **Given** network rules are on in the main install, **When** an add-on is installed, **Then** the add-on can reach exactly what its feature reaches today and nothing more, with no manual network rule.
5. **Given** a remote cluster that runs the operator without the API, **When** the DNS or SFTP add-on is installed there, **Then** it works as the feature does on a remote cluster today.

---

### User Story 4 - Versions stay in step (Priority: P2)

An admin upgrades Gameplane. Every chart of a release carries the same version as Gameplane itself, so there is one number to pick. If they upgrade the main chart and forget an add-on, they are told, and nothing breaks silently.

**Why this priority**: several charts must not mean several version numbers to match by hand.

**Independent Test**: install the main chart and one add-on at one version, upgrade only the main chart to the next release, and read what the upgrade and the dashboard say.

**Acceptance Scenarios**:

1. **Given** a release, **When** its charts are published, **Then** the main chart and every add-on chart carry the Gameplane version of that release.
2. **Given** an add-on at an older version than the main install, **When** the main chart is upgraded, **Then** the admin is told which add-ons are behind and the command to upgrade each.
3. **Given** an add-on whose version cannot work with the main install, **When** it is installed or upgraded, **Then** it stops with a message that names both versions.

---

### User Story 5 - The docs match the split (Priority: P3)

Every guide that tells the reader to set an old setting tells them to install the add-on instead. One page lists every add-on, what it does and its command. The upgrade guide has one section per feature that moved.

**Why this priority**: a breaking change that the docs do not show is a support problem, but it does not block the mechanics.

**Independent Test**: search the docs and the website for every old setting name; follow the install and upgrade guides on a test cluster as written.

**Acceptance Scenarios**:

1. **Given** the split release, **When** the docs and the website are searched for an old setting, **Then** it appears only in the upgrade guide and the changelog.
2. **Given** the changelog entry, **When** it is read, **Then** its title starts with "Breaking:" and it links to the upgrade guide.

### Edge Cases

- The admin upgrades with `--reuse-values`: the old settings are still in the stored values and must be caught like any other.
- The admin removes the old settings and upgrades without installing the add-on: the feature is gone but its kept data must still be there when the add-on is installed later.
- The main upgrade is interrupted between the main chart and an add-on: the panel must work without the feature, and the add-on install must still succeed afterwards.
- The admin rolls the main chart back to the release before the split after add-ons took over objects.
- Two add-ons need the same shared thing (for example the scrape namespace of monitoring, used by SFTP and DNS metrics).
- The telemetry receiver's volume would be deleted by the main upgrade before the add-on exists.
- An offline render (Argo CD, `helm template`) cannot look at the cluster to detect a main install or an older add-on.
- An add-on is installed twice in one cluster, or under a release name other than the documented one.
- A panel that never had a feature on installs its add-on for the first time: the move logic must not look for old objects that never existed.
- The Docker Compose panel has no Helm chart: nothing changes for it.
- A feature that is on at the time of the split sits in a remote cluster while the panel is central: both clusters must be moved, in an order the guide gives.

## Requirements *(mandatory)*

### Functional Requirements

**What moves**

- **FR-001**: Each of these features MUST have its own add-on chart, and the main chart MUST no longer contain its files or settings (OD-1): DNS record managers, SFTP access, the MCP server, the audit syslog bridge, the telemetry receiver, monitoring (Grafana dashboards, alert rules and metric scraping) and the node diagnostics capture worker.
- **FR-001a**: The remote cluster gateway, cluster operations and native Kubernetes roles MUST stay settings of the main chart (OD-1).
- **FR-002**: The main chart alone MUST install a complete panel: sign-in, servers, files, console, backups, modules, themes and everything that works today with every optional feature off.
- **FR-003**: An add-on MUST offer every setting its feature has today. A setting may be renamed only if the upgrade guide maps old name to new name.
- **FR-004**: An add-on MUST keep the feature's behaviour, defaults, permissions and network reach as they are today. This feature changes where a feature is installed from, not what it does.
- **FR-005**: The bundled PostgreSQL of spec 055 MUST stay in the main chart (OD-2).

**Installing and removing add-ons**

- **FR-006**: Each add-on MUST install with one `helm install` command into a cluster that has the main install, and MUST be removable with one `helm uninstall`.
- **FR-007**: Installing, upgrading or removing an add-on MUST NOT require changing the main install's settings or re-running its install, and the main install MUST NOT need a setting that says an add-on exists.
- **FR-008**: The panel MUST start using an installed add-on, and stop offering a removed one, within 2 minutes, and MUST show admins which add-ons it sees.
- **FR-009**: An add-on install MUST stop with a clear message when the main install is missing, is in another namespace, or is a version it cannot work with. When the render cannot look at the cluster, the docs MUST say what the admin has to state instead.
- **FR-010**: Add-ons MUST work in any combination, and none may require another add-on unless its feature requires that feature today.
- **FR-011**: With network rules on, an add-on MUST bring the rules its feature needs, and the main install MUST accept its traffic without a manual rule and without opening those paths when the add-on is absent.
- **FR-012**: Add-ons that work on a remote cluster today (operator without the API) MUST work there after the split.
- **FR-013**: Each add-on MUST be its own release with its own command. There MUST NOT be a bundle chart that installs the main chart and add-ons together (OD-3).

**Moving existing installs**

- **FR-014**: An upgrade of the main chart to the split release MUST stop, before changing anything, while an old setting of a moved feature is still on (OD-4). The split ships in one release: there is no release in which a feature can be installed both ways.
- **FR-014a**: Once the admin has removed the old settings, the upgrade MUST go through, and each feature MUST come back when its add-on is installed. A feature may be off between those two steps; its kept data MUST NOT be touched meanwhile.
- **FR-015**: The message MUST name each feature in use, its add-on chart and the upgrade guide, and MUST also appear when the settings come from `--reuse-values`.
- **FR-016**: The move MUST NOT lose or change: DNS zones, record sets, credentials, the cluster identity and published records; the SFTP host key and service address; the bridge's token; the telemetry receiver's stored history; capture storage; any Secret the admin created for these features.
- **FR-017**: Data that the main chart would delete when a feature's files leave it (the telemetry receiver's volume today) MUST be protected before or during the upgrade, without a manual step that is easy to forget.
- **FR-018**: An add-on installed on a moved panel MUST take over the feature's existing objects instead of failing because they exist or creating a second set.
- **FR-019**: The upgrade guide MUST give, for each feature, the old settings, the add-on command with the same settings, how to check the result, and the way back. It MUST cover Helm, Argo CD and Flux.
- **FR-020**: Every step of the move MUST be safe to repeat, and an interrupted move MUST leave a working panel.
- **FR-021**: A panel with no optional feature on MUST upgrade with no extra step.

**Size**

- **FR-022**: The packaged main chart MUST stay under the embed limit, and each packaged add-on chart too.
- **FR-023**: CI MUST fail a pull request that takes the main chart over a size budget set below the embed limit, and MUST report the current size, so the margin is visible before it is gone.

**Versions and publishing**

- **FR-024**: Every add-on chart MUST carry the same version as Gameplane and be published with each release in the same place as the main chart, signed and attested the same way.
- **FR-025**: An add-on chart MUST default to the images of its own release, as the main chart does, and accept the same registry and digest overrides.
- **FR-026**: After a main chart upgrade, the admin MUST be told which installed add-ons are at another version.

**Docs and tests**

- **FR-027**: The install, production, homelab, Argo CD, Flux and per-feature guides, the website and `FEATURES.md` MUST describe the add-on commands, with one page listing every add-on.
- **FR-028**: The changelog entry MUST be marked breaking and link to the upgrade guide.
- **FR-029**: The upgrade test MUST upgrade a panel from the last release before the split, with every in-scope feature on and data in each, and check FR-016. Each add-on's existing tests MUST run against the add-on chart.

### Key Entities

- **Main chart**: installs the panel. Carries no optional feature after the split.
- **Add-on chart**: one per optional feature in scope. Has the feature's settings, the Gameplane version, and a check that the main install is present.
- **Add-on presence**: what the panel knows about an installed add-on: which one, its version, whether it is ready. Replaces the old setting as the way the panel learns that a feature is on.
- **Kept objects**: data, keys, credentials and addresses of a feature that exist before the move and that the add-on takes over.
- **Size budget**: the number CI enforces for the packaged main chart, below the embed limit.
- **Upgrade guide**: one section per moved feature, with old settings, add-on command, check and way back.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: The packaged main chart of the split release is at least 30,000 bytes under the embed limit, with spec 055's database included.
- **SC-002**: In the upgrade test, 100% of DNS zones, DNS records, SFTP host key fingerprints, telemetry history rows and admin-created Secrets are the same before and after the move.
- **SC-003**: No DNS record published at a provider is deleted, changed or duplicated during the move.
- **SC-004**: An admin who follows only the upgrade guide moves a panel with every in-scope feature on in under 30 minutes.
- **SC-005**: A panel with no optional feature on upgrades with zero extra steps.
- **SC-006**: Each add-on is working within 2 minutes of one install command on a fresh panel, with zero changes to the main install.
- **SC-007**: Every chart of a release carries the same version, and a pull request that breaks the size budget fails CI every time.
- **SC-008**: A search of the docs and the website for the old settings finds them only in the upgrade guide and the changelog.

## Assumptions

- "Once 0.7.0 merges" means after spec 039 (#1237) is merged. The build of this feature waits for it. Nothing here edits that pull request.
- The request is about features that are off by default and add parts of their own. Settings that shape the install or its safety (operator, API, web, ingress, network rules, single sign-on, CRD install, default module and theme sources, pod security) stay in the main chart. OD-1 settled the rest: the gateway, cluster operations and native Kubernetes roles stay too.
- "Reduce the size" is about the packaged chart and the embed limit, not about container images or memory.
- CRDs stay where they are installed today, by the main install, including the CRDs used only by DNS and capture. Moving a CRD with its add-on would save about 4,700 bytes and would make the operator and the API depend on an add-on being present; the plan may revisit it.
- Relay tunnels and per-server packet capture are not chart features with files of their own, so they do not move. The capture settings read by the API and the operator stay in the main chart.
- The grafana dashboards, alert rules and metric scraping become one monitoring add-on, not three, because they are used together. Scraping an add-on's own metrics is a setting of that add-on.
- FR-007 and FR-008 (the panel finds add-ons by itself) are this spec's reading of "separate helm install": a feature that still needed a switch in the main install would keep the flag this feature removes. How the panel finds an add-on is for the plan.
- Chart names follow `gameplane-<feature>` and charts are published under `oci://ghcr.io/gameplanepanel/charts/`, next to `gameplane` and `gameplane-crds`. The add-on charts live in the Gameplane repository, since the images of the split components are still built there.
- Spec 057 (encrypt internal connections) changes most of the same chart files and also waits for spec 039. Its plan has the operator hand out certificates at run time, which suits add-ons installed later. Which of 057 and 058 lands first is a plan question; whichever is second is written against the other.
- Spec 055's stack (#1392 to #1398) continues as planned (OD-2).
- The Docker Compose panel is unchanged.
- Only moves from the last release before the split are supported. An older panel upgrades to that release first.
- The project is before v1, so a breaking chart change is acceptable when the upgrade guide and the upgrade test cover it.

## Out of scope

- Making the CRDs smaller (#1397), or changing how CRDs are installed.
- Changing what any feature does, its defaults or its permissions.
- New optional features.
- A graphical way to install add-ons from the dashboard.
- Moving the split component repositories' code or images.
