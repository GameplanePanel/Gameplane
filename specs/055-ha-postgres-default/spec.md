# Feature Specification: New installs on a highly available PostgreSQL

**Feature Branch**: `spec/055-ha-postgres-default`

**Created**: 2026-12-23

**Status**: Draft; OD-1 to OD-7 are settled (see `OPEN-DECISIONS.md`)

**Input**: User description: "All new Helm installs, combined and standalone, store panel data in a highly available PostgreSQL by default: 3 copies run by CloudNativePG, which the user installs first. The homelab guide uses 1 copy. Docker Compose stays on SQLite, and SQLite stays available as a setting. An upgrade never moves an existing SQLite install or makes it look empty. The bundled database has a documented and tested backup, restore and upgrade path."

## Problem

The panel keeps its users, passwords, roles, settings, share links and audit log in one SQLite file on one volume. When the machine or disk under that volume is lost, the panel is down until someone restores a backup, and Gameplane does not take that backup itself. PostgreSQL is supported but experimental: the user has to bring a server, make it highly available and back it up alone.

This feature makes the safe setup the default for new installs, without touching the ones that exist.

Words used below:

- **Combined install**: the chart's normal install, where the panel and the operator run in the same cluster. **Standalone panel**: the panel alone, managing other clusters.
- **Bundled database**: the PostgreSQL the Gameplane chart asks CloudNativePG to run. **Own PostgreSQL**: a server the user already runs and points Gameplane to.
- **Copy**: one full copy of the database on its own volume.
- **Existing SQLite install**: a release, or a leftover panel volume, that already holds a SQLite database.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - A new install survives losing a machine (Priority: P1)

An admin installs CloudNativePG with one command, then Gameplane with its normal command and no database setting. The panel comes up on a database with three copies. When one machine dies, the panel's data is still there and the panel works again by itself.

**Why this priority**: it is the request. Everything else protects or supports it.

**Independent Test**: on a cluster with three workers, install both charts with no database value, create users, then stop the machine that holds the main copy while users are being created. Every confirmed user is still there and the panel accepts writes again without help.

**Acceptance Scenarios**:

1. **Given** a cluster with CloudNativePG and no earlier Gameplane, **When** the admin installs the chart with no database value, **Then** the panel runs on a bundled database with 3 copies, and the first administrator can be created and sign in.
2. **Given** three or more workers with room, **When** the database is created, **Then** no two copies share a worker.
3. **Given** a running install, **When** the main copy's process is killed or its machine is lost, **Then** no write the panel confirmed is lost and the panel accepts writes again without anyone acting.
4. **Given** a cluster without CloudNativePG, **When** the admin installs the chart, **Then** the install stops before creating anything and the message gives the missing step and the setting that chooses SQLite instead.
5. **Given** a new standalone panel installed with Helm, **When** no database value is set, **Then** it gets the same bundled database.

---

### User Story 2 - Upgrading an existing SQLite panel changes nothing (Priority: P1)

An admin whose panel runs on SQLite upgrades to the release with the new default. They never set a database value. Their users, settings and audit log are all still there, on SQLite.

**Why this priority**: a mistake here shows an admin an empty panel, which looks like total data loss. The new default cannot ship without it.

**Independent Test**: install the last published release with defaults, create users and settings, upgrade to the new chart in each supported way, and compare.

**Acceptance Scenarios**:

1. **Given** an existing SQLite install with no database value set, **When** it is upgraded with Helm, with or without its old values, **Then** it stays on SQLite with all its data, and no bundled database is created.
2. **Given** the same install delivered by a tool that renders the chart without seeing the cluster (Argo CD, `helm template`), **When** the new version is applied without a database value, **Then** the render stops with the setting to add, and the running panel keeps working on its data.
3. **Given** an uninstalled release whose SQLite volume was kept, **When** the chart is installed again without a database value, **Then** the kept data is used, not a new empty database.
4. **Given** an install on its own PostgreSQL, **When** it is upgraded, **Then** it keeps using that server and no bundled database is created.
5. **Given** an install on the bundled database, **When** it is later upgraded or reinstalled over its kept database, **Then** the same database and data are used.

---

### User Story 3 - Recover the bundled database (Priority: P2)

An admin loses the whole database (deleted volumes, a bad change, a dead cluster). They follow one documented procedure and get their panel back.

**Why this priority**: three copies protect against a dead machine, not against deletion or a lost cluster. Without a way back, the new default would be harder to recover than the SQLite file it replaces.

**Independent Test**: back up a populated panel, delete the database and its volumes, follow the documentation word for word, and compare users, roles, settings and the audit log.

**Acceptance Scenarios**:

1. **Given** a panel with a backup, **When** the database and all its copies are deleted and the documented restore is followed, **Then** users, roles, settings and the audit log match the backup and the audit log still verifies.
2. **Given** a restored panel, **When** it starts, **Then** the documented steps for ending old sessions and links apply as they do for SQLite.
3. **Given** a running panel, **When** a backup is taken, **Then** the panel stays available.
4. **Given** a standalone panel, **When** the admin reads the backup steps, **Then** they say that the encryption key must be kept too, apart from the database backup.
5. **Given** a new install with default settings, **When** a day has passed, **Then** a restorable backup exists on a volume separate from the database, with no setup by the admin.
6. **Given** an admin has set S3-compatible storage, **When** the whole cluster is lost, **Then** the documented restore brings the panel back in a new cluster.
7. **Given** backups stop working, **When** the admin looks at the shipped monitoring, **Then** they see how old the last good backup is.

---

### User Story 4 - One machine at home (Priority: P2)

A home user follows the homelab guide on one machine. They install one extra component and set one value, and get PostgreSQL with one copy.

**Why this priority**: many users have a single machine, where three copies cost memory and disk and protect against little.

**Independent Test**: follow the homelab guide on a fresh single-node k3s, on amd64 and arm64.

**Acceptance Scenarios**:

1. **Given** a single machine, **When** the user follows the homelab guide, **Then** the panel runs on PostgreSQL with 1 copy.
2. **Given** a single machine and no values, **When** the chart is installed, **Then** all 3 copies run on that machine, and the install notes say that this does not protect against losing it and how to use 1 copy.
3. **Given** a 1-copy install, **When** the user adds machines and sets 3 copies, **Then** the copies are added without losing data or reinstalling.

---

### User Story 5 - Stay on SQLite, or bring a server (Priority: P3)

An admin who wants SQLite, or already runs PostgreSQL, says so with a setting and needs no CloudNativePG.

**Why this priority**: both work today and must keep working, but they are no longer the default.

**Independent Test**: install on a cluster without CloudNativePG, once with SQLite chosen and once with a connection Secret.

**Acceptance Scenarios**:

1. **Given** a new install with SQLite chosen, **When** it is installed without CloudNativePG, **Then** it works exactly as today's default.
2. **Given** a new install pointing to the user's own PostgreSQL, **When** it is installed without CloudNativePG, **Then** it uses that server and creates no other.
3. **Given** the Docker Compose panel, **When** it is started or upgraded, **Then** it uses SQLite as today.

---

### User Story 6 - Upgrade the database itself (Priority: P3)

An admin keeps PostgreSQL and CloudNativePG current by following the documentation.

**Why this priority**: it matters later than installing and recovering, but a database that cannot be updated becomes a security problem.

**Independent Test**: move a populated install to a newer PostgreSQL patch version, a newer PostgreSQL major version and a newer CloudNativePG, and compare the data each time.

**Acceptance Scenarios**:

1. **Given** a 3-copy install, **When** a PostgreSQL patch update is applied, **Then** the copies restart one at a time and no confirmed write is lost.
2. **Given** a Gameplane upgrade, **When** the new chart prefers a newer PostgreSQL major version, **Then** the existing database stays on its major version until the admin asks for the move.
3. **Given** the admin follows the documented major version move, **When** it ends, **Then** all panel data is present; and if it fails, the documented way back works.

### Edge Cases

- **CloudNativePG is removed or stops after the install**: the database keeps serving, but nothing repairs it. The monitoring and the troubleshooting page say so.
- **CloudNativePG is present but too old**: the install stops and names the oldest supported version.
- **The cluster already runs CloudNativePG for other things**: Gameplane uses it and changes nothing in it.
- **A volume cannot be created** (no default storage, no space): the install does not report success, and the documentation says where to look.
- **Two of three copies are lost at once**: the panel stops accepting writes rather than confirming one that could be lost. It continues when a copy returns.
- **A write is sent at the moment of a failure**: the user sees an error or a success. A success is never lost.
- **Fewer workers than copies**: the copies still start, sharing workers.
- **The number of copies is lowered**: data stays; the documentation says what protection is lost.
- **SQLite data and a bundled database both exist, and no setting says which to use**: the panel does not start on either by guess. The message names both and the setting.
- **The release is uninstalled**: the bundled database is kept, as the SQLite volume is today, and the documentation says how to delete it on purpose.
- **An admin password is lost**: the same recovery command as today works on PostgreSQL.
- **The chart is rolled back to a release before this feature**: the documentation says what must be set so that the old chart does not start on an empty SQLite file.

## Requirements *(mandatory)*

### Functional Requirements

**New default**

- **FR-001**: A new Helm install with no database value MUST store panel data in the bundled database, for combined and standalone installs. A tool that renders the chart without access to the cluster needs one value that names the database (FR-014).
- **FR-002**: The bundled database MUST have 3 copies by default, each on its own volume. The number of copies, volume size, storage class and resource limits MUST be settings.
- **FR-003**: Copies MUST be spread over different workers when there are enough, and MUST still all start when there are not.
- **FR-004**: With 3 copies, the panel MUST confirm a write only once a second copy holds it.
- **FR-005**: The install MUST need no database password, address or certificate from the admin. The password MUST be generated and kept only in a Kubernetes Secret.
- **FR-006**: The connection between the panel and the bundled database MUST be encrypted, and the panel MUST verify that it talks to that database.
- **FR-007**: The bundled database MUST run under the chart's default security settings (no root, restricted Pods), and only the panel, the database's own copies, CloudNativePG and the shipped monitoring and backup parts MUST be able to reach it.
- **FR-008**: The panel MUST keep running as one process by default. Several panel processes stay the separate choice they are today, for combined installs only.

**CloudNativePG**

- **FR-009**: The user installs CloudNativePG first. The chart MUST NOT install, upgrade or remove it.
- **FR-010**: When the bundled database is needed and CloudNativePG is missing or older than supported, the install MUST stop before it changes anything, with a message that names the documented step and the setting for SQLite. It MUST NOT fall back to SQLite by itself.
- **FR-011**: The documentation MUST name the supported CloudNativePG versions, and CI MUST test the version the documentation installs.

**Existing installs**

- **FR-012**: An upgrade MUST NOT move an existing SQLite install to another database, copy its data or delete its volume.
- **FR-013**: An existing SQLite install with no database value MUST stay on SQLite after a `helm upgrade`, without the admin adding a value.
- **FR-014**: When the chart is rendered without access to the cluster and no value names the database, the render MUST stop with a message that names the setting, for new and existing installs. A running panel is not touched (OD-7).
- **FR-015**: The upgrade notes, and the Argo CD and Flux guides and example values, MUST tell existing installs which setting to write down before upgrading, and new Argo CD installs which value to set.
- **FR-016**: Installs on their own PostgreSQL MUST keep working unchanged and MUST NOT get a bundled database.
- **FR-017**: Uninstalling MUST keep the bundled database and its volumes. A later install under the same name MUST use them again.

**Other choices**

- **FR-018**: SQLite MUST stay a supported setting for new installs, and MUST keep its current tests.
- **FR-019**: Docker Compose MUST stay on SQLite.
- **FR-020**: The homelab guide MUST install CloudNativePG and set 1 copy, and MUST say that one copy depends on backups. The memory and disk it states MUST include the database.

**Backup, restore and upgrade**

- **FR-021**: The bundled database MUST have a backup that runs without stopping the panel. By default it MUST run every day from the first day, write to a volume separate from the database's own volumes in the same cluster, and keep 7 days. Sending backups to S3-compatible storage MUST be a setting. The install notes and the documentation MUST say that backups inside the cluster are lost with the cluster until that setting is used (OD-5).
- **FR-022**: The documentation MUST give one complete restore procedure, tested in CI by running the documented commands, for a lost database in a working cluster and for a new cluster. The new-cluster case is tested in the same test cluster after the database, its volumes and the backup volume are deleted, so that only the copy outside the cluster, the panel's key and CloudNativePG remain; a separate empty cluster is not part of the test (maintainer, 2026-12-24).
- **FR-023**: The shipped monitoring MUST show whether the database has all its copies and the age of the last good backup, and MUST alert on both.
- **FR-024**: A Gameplane upgrade MUST NOT change the PostgreSQL major version of an existing bundled database.
- **FR-025**: The documentation MUST give tested procedures for a PostgreSQL patch update, a PostgreSQL major version move and a CloudNativePG upgrade.
- **FR-026**: The documentation MUST say that an existing SQLite panel stays on SQLite and that this release has no way to move it to PostgreSQL (OD-6).

**Proof before the default changes**

- **FR-027**: PostgreSQL MUST lose its "experimental" label in the same release that makes it the default, and only after FR-028 to FR-030 pass.
- **FR-028**: End-to-end tests MUST cover, on real clusters: a new combined and a new standalone install, a single-node install with 1 copy, the loss of the main copy and of its machine while writing, and a backup and restore.
- **FR-029**: End-to-end tests MUST upgrade a populated SQLite install from the last published release to the new chart by `helm upgrade` and by applying a rendered chart, and MUST show that users, roles, settings, sessions and the audit log are unchanged.
- **FR-030**: A run of at least 24 hours under steady use, with repeated losses of the main copy, MUST show no lost confirmed write, no growth in failed requests and no leak of database connections.
- **FR-031**: Recovering a lost administrator password and rotating the standalone encryption key MUST be tested on PostgreSQL.

### Key Entities

- **Panel database**: the panel's users, password hashes, roles, settings, sessions, share links and audit log. For a standalone panel also its cluster registrations and encrypted credentials.
- **Bundled database**: a panel database with a number of copies, a size, a PostgreSQL major version and a generated login. It outlives the release that created it.
- **Database choice**: bundled, own PostgreSQL or SQLite. It is set by the admin, or taken from the data that already exists, or is bundled for a new install.
- **Database backup**: a restorable state of the panel database, with its time, location and PostgreSQL version.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A new install needs one more command than today and no new value, and the first administrator signs in within 10 minutes of starting on an empty three-machine cluster.
- **SC-002**: In every failure test, 0 confirmed writes are lost.
- **SC-003**: The panel accepts writes again within 30 seconds of the main copy's process dying, and within 3 minutes of its machine being lost.
- **SC-004**: 100% of tested upgrades of SQLite installs, by every documented method, end with the same data on SQLite or stop with a clear message. None shows an empty panel.
- **SC-005**: An admin who follows only the documentation gets a populated panel back from a backup within 30 minutes of losing the database.
- **SC-006**: The bundled database and CloudNativePG together use less than 350 MiB of memory at rest with 3 copies, and less than 150 MiB with 1.
- **SC-007**: A user who chooses SQLite or their own server installs with the same steps and result as today, apart from the setting that makes the choice.

## Assumptions

- The user can install a cluster-wide component. Someone who cannot, uses SQLite or their own PostgreSQL.
- The panel process itself still restarts on another machine when its machine dies. The time for that is part of SC-003 only when both were on the same machine.
- Figures already measured on a three-worker test cluster with v0.6.4 make SC-002, SC-003 and SC-006 realistic: 5 seconds without writes after a killed process, about 103 seconds after a frozen machine, no confirmed write lost, 55 to 68 MB per copy and about 30 MB for CloudNativePG.
- About half of the time after a machine loss is Kubernetes noticing it. Gameplane does not change that cluster setting.
- PostgreSQL's API tests and the upgrade from a published release run in CI since #1365. That work is a precondition, not part of this feature.
- The packaged chart is close to the size limit of the delivery tools, so the plan checks the size of what it adds.
- Spec 039 (#1237) changes the same chart and database areas and is not merged. The plan states which parts wait for it or must be merged around it.

## Out of Scope

- More than one panel process by default, and several processes for a standalone panel.
- Installing CloudNativePG from the Gameplane chart (OD-1).
- PostgreSQL for the Docker Compose panel (OD-3).
- Databases for game servers.
- Copies in several clusters or regions.
- A dashboard page to manage the database or its backups.
- Moving an existing SQLite panel to PostgreSQL; that gets its own spec (OD-6).
