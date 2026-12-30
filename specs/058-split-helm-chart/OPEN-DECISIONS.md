# Open decisions: Split the Helm chart (spec 058)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

Already settled by the maintainer on 2026-12-24, and not asked again: every feature that is optional today moves from an on/off setting in the main chart to a separate `helm install`, to reduce the chart's size, and the work is built after 0.7.0 merges.

## OD-1: Which features move out of the main chart? (SETTLED: A, maintainer 2026-12-24)

"Every currently optional feature" has a clear core and an unclear edge. Sizes are from the table in `spec.md`.

- A. Add-on parts only: DNS, SFTP, MCP server, audit syslog bridge, telemetry receiver, monitoring (dashboards, alert rules, scraping) and the node diagnostics capture worker. About 35,000 bytes leave the chart. (Recommended: these are features a panel works without, each with parts of its own. What stays decides the shape of the install.)
- B. A, plus what a remote or self-managed cluster uses: the remote cluster gateway, cluster operations and native Kubernetes roles. About 38,000 bytes. A remote cluster then always needs two installs, and the gateway is how the central panel reaches it at all.
- C. Everything with an on/off setting, including the web dashboard, the Ingress and the network rules. Saves the most. The smallest working panel then takes several commands, and the network rules, a safety default, become something an admin can forget to install.

**Settled (maintainer picked "Add-on parts only" on the decision card, 2026-12-24):** DNS, SFTP, the MCP server, the audit syslog bridge, the telemetry receiver, monitoring and the node diagnostics capture worker each become an add-on. The remote cluster gateway, cluster operations, native Kubernetes roles, the web dashboard, the Ingress and the network rules stay in the main chart.

Affects FR-001, FR-002, FR-012, SC-001.

## OD-2: Does the bundled PostgreSQL of spec 055 become an add-on? (SETTLED: A, maintainer 2026-12-24)

Spec 055 puts a 3-copy PostgreSQL in the main chart and turns it on by default for new installs. Its stack (#1392 to #1398) is being built now and leaves about 3,600 bytes of room, which is spec 055's OD-8.

- A. It stays in the main chart. (Recommended: it is on by default, so it is not an optional feature, and a new install stays one command after CloudNativePG. The split frees about ten times what the database costs.)
- B. It becomes an add-on. A new install with the default database needs three commands (CloudNativePG, the database add-on, the main chart) in that order, and spec 055's remaining pull requests are reworked.

**Settled (maintainer picked "It stays in the main chart" on the decision card, 2026-12-24):** the bundled PostgreSQL stays in the main chart and spec 055's stack continues as planned.

Affects FR-005, SC-001, and spec 055.

## OD-3: Is there also one command that installs the panel with its add-ons? (SETTLED: A, maintainer 2026-12-24)

The first message on this subject asked for charts that are "all installed from one helm install"; the request that followed asks for a "separate helm install" per feature. They can both be true or not.

- A. Separate installs only. Each add-on is its own command and its own release. (Recommended: it is the request as last worded, and it is the only form that keeps every chart under the embed limit.)
- B. Separate installs, plus one bundle chart that installs the main chart and chosen add-ons in one command. Convenient for a first install. The bundle contains every chart, so it is over the embed limit and cannot be used where the chart is embedded, and there are two supported ways to install every feature.

**Settled (maintainer picked "Separate installs only" on the decision card, 2026-12-24):** each add-on is its own `helm install` and its own release. There is no bundle chart.

Affects FR-006, FR-013.

## OD-4: How does a panel with optional features on get through the upgrade? (SETTLED: A, maintainer 2026-12-24)

Helm deletes what a chart no longer contains. If nothing is done, upgrading the main chart removes DNS, SFTP and the others, and deletes the telemetry receiver's data volume.

- A. One release, and the upgrade refuses. The main chart of the split release stops when an old setting is still on and names the add-on command for each. The admin removes the old settings, upgrades, then installs the add-ons, which take over the kept data. Each feature is off for the minutes in between. (Recommended: one clear break, no release where both forms exist, and nothing is removed silently. Published DNS records stay at the provider meanwhile.)
- B. Two releases. In the first, the old settings still work with a warning and the add-on charts exist, so each feature is moved with no time off. The next release removes the old settings. No interruption; the main chart only gets smaller one release later, and for one release every feature has two forms to test.
- C. One release, and the upgrade moves things by itself. The main chart hands the feature's objects over and installs nothing: the features are off until the admin installs the add-ons, with only a note at the end of the upgrade. Fewest steps; a feature can disappear for someone who does not read the note.

**Changed by OD-7 (2026-12-28):** the upgrade now moves the features by itself where it can. What is settled here still holds where it cannot, and for the single release.

**Settled (maintainer picked "One release, upgrade refuses" on the decision card, 2026-12-24):** the split ships in one release. The main chart's upgrade stops while an old setting is on and names each add-on command. The admin removes the old settings, upgrades, then installs the add-ons, which take over the kept data. A feature is off between those two steps.

Affects FR-014, FR-015, FR-017, FR-018, FR-020, SC-004.

## OD-5: Is this feature built before or after spec 057? (SETTLED: A, maintainer 2026-12-24)

Raised by the plan ([research R11](research.md#r11-order-with-specs-039-055-and-057)). Both features wait for spec 039, and both rewrite most of the same chart files: 057 changes how every part gets its certificate, over two releases; 058 moves seven features into charts of their own. The second one built has to be written against the first.

- A. 058 first. The split moves today's files as they are, and frees about 39,000 bytes before 057 and the rest of 055 need room. 057's tasks then name add-on chart paths for the DNS, SFTP, bridge and telemetry parts, and its transition covers add-on charts too. (Recommended: a move is safest on the simple state, and the room is needed first.)
- B. 057 first. 057 is built as its tasks are written today. The split then moves the new certificate handling, and a panel that moves during 057's transition release has old and new certificates to hand over, which makes the hand-over list longer and the upgrade test larger.

**Settled (maintainer picked "058 first, then 057" on the decision card, 2026-12-24):** this feature is built first. Spec 057's tasks are then updated to name the add-on chart paths, in spec 057's own folder.

Affects the hand-over list, FR-016, FR-029, and spec 057's tasks.

## Settled in the project chat: install and upgrade from the panel (maintainer 2026-12-26)

The maintainer asked whether add-ons can be installed and upgraded directly from the panel, with Helm run in the background. Offered a separate spec, the maintainer chose to add it to this one, with these limits: off by default and turned on with a Helm setting; main admin only and written to the audit log; only the seven official add-ons, at the version that matches the panel; copying the command stays for everyone else and for Argo CD and Flux. This is User Story 6 and FR-030 to FR-039.

## OD-6: How does the main admin give an add-on its settings when installing from the panel? (SETTLED: A, maintainer 2026-12-26)

Three of the seven add-ons do not install without a setting: DNS needs at least one provider, the syslog bridge needs its collector address, and monitoring needs the namespace of Prometheus when network rules are on. All seven have many more optional settings.

- A. A short form. The panel asks only for what an add-on cannot install without, plus the few settings most people change, such as the SFTP address type. Everything else keeps its default, and `helm upgrade` by command changes it later; an upgrade from the panel keeps it. (Recommended: every add-on can be installed, and the panel can check each field.)
- B. A form and a free text box for any Helm value. Everything can be set from the panel. A free value can also point an add-on at another image, so anyone who takes over the main admin's session could run their own program with the add-on's rights, which breaks the limit to official add-ons.
- C. No settings. The panel installs with the defaults only. DNS and the syslog bridge, and monitoring with network rules on, keep the command only.

**Settled (maintainer picked "Short form" on the decision card, 2026-12-26):** the panel asks only for what an add-on needs plus a few common settings. Everything else is changed by command.

Affects User Story 6, FR-034, FR-034a, SC-009.

## OD-7: Does the upgrade move the optional features by itself? (SETTLED: A, maintainer 2026-12-28)

With OD-4 everyone who uses an optional feature must read the guide, rewrite settings and run one command per feature. The installer of User Story 6 can do that work during the upgrade.

- A. Yes, on by default. A Job of the upgrade installs the add-ons with the old settings. Its account is close to cluster admin, exists only while it runs and is deleted also after a failure. It works with Helm and Flux; with Flux the add-ons are not in Git until someone adds them. Argo CD never runs an upgrade, so it keeps the stop and the guide. A setting turns the move off. (Recommended: people upgrade as always and keep their features.)
- B. Yes, off by default. The upgrade stops as in OD-4 and its message names the setting that turns the move on.
- C. No. OD-4 stays as it is.

**Settled (maintainer picked "Yes, on by default" on the decision card, 2026-12-28).** Contract: [contracts/migration.md](contracts/migration.md).

Affects User Story 1, FR-014 to FR-015, SC-004.
