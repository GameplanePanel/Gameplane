# Feature Specification: Pterodactyl egg import

**Feature Branch**: `spec-055/egg-import` (pushed before the number changed to 056)

**Created**: 2026-12-23

**Status**: Planned, tasks ready (OD-1 to OD-4 settled by the maintainer on 2026-12-23; [plan](plan.md); see [OPEN-DECISIONS.md](OPEN-DECISIONS.md))

**Input**: User description: "easy import of pterodactyl egg as gameplane template"

## Context

Pterodactyl describes a game with an **egg**: one file that names the images, the start command, the settings, how to install the game and how to stop it. Its public library lists 320 eggs, 253 of them for games ([eggs.pterodactyl.io](https://eggs.pterodactyl.io/), read on 2026-12-23). Gameplane has 30 official templates. Someone who runs a game outside those 30, or who leaves Pterodactyl, has to write a template by hand today.

This spec lets a panel admin give Gameplane an egg, answer the few questions an egg cannot answer, and get a normal template that anyone allowed to create servers can use.

### Why this is more than a file conversion

An egg relies on things Pterodactyl does around it. A template cannot express some of them today:

| What an egg relies on | In Gameplane today | This spec |
|---|---|---|
| An install script, run once in its own image to fill the server's files | Missing: each image must install its own game | New install step (User Story 2) |
| Changes to single lines of the game's config files before each start, leaving the rest alone | Only whole files, rewritten on each start | New line-level changes (FR-018) |
| "Ready" when a given text appears in the console | Port and command checks only | New console text check (FR-020) |
| Stop with a console command or a signal such as Ctrl+C | Console command, or the standard stop signal | All stop methods of eggs (FR-021) |
| Ports handed out by the panel; the egg does not name them | A template must name its ports | Asked during import (FR-006) |
| Memory limit and main port filled into the start command | Partly | Same values provided (FR-017) |
| Settings with validation rules | Settings with types and limits | Translated; what cannot be is listed (FR-010) |

Without these, an imported egg would look right and never start. The new abilities belong to templates in general, so any module can use them, not only imported ones.

### Words used here

- **Egg**: the exported file from Pterodactyl, or from Pelican, the panel that grew out of it.
- **Template**: what Gameplane creates servers from. It is delivered as a **module**, and an imported egg becomes one.
- **Import report**: the list of what was carried over, what was changed and what was left out.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Turn an egg into a template (Priority: P1)

A panel admin opens **Modules**, chooses **Import egg**, and drops in an egg file. Gameplane shows what it understood: name, images, start command, settings, install script. It asks which ports the game uses and how much storage and memory to start with, and suggests answers. The admin confirms, and the template appears with the other modules.

**Why this priority**: it is the request itself. Everything else depends on it.

**Independent Test**: import an egg that needs no install script and no config file changes, create a server from it, and connect to it.

**Acceptance Scenarios**:

1. **Given** a valid egg file, **When** the admin gives it to Import egg, **Then** they see a summary and an import report before anything is created.
2. **Given** the summary, **When** the admin confirms ports and sizes, **Then** the template is installed and offered in Create server, without editing any file by hand.
3. **Given** an egg with several images (Java 25, 21, 17), **When** a user creates a server from it, **Then** they choose among them by the names in the egg.
4. **Given** an egg with settings, **When** a user creates a server, **Then** the settings users may edit appear with their descriptions, defaults and checks, and the others do not appear.
5. **Given** a file that is not an egg, or a damaged one, **When** it is given, **Then** it is refused with the reason and nothing is created.
6. **Given** a user who may not manage modules, **When** they look for Import egg, **Then** it is not offered, and trying it anyway is refused.

---

### User Story 2 - Run a server that installs its game first (Priority: P1)

A user creates a server from an imported egg. The page says "Installing" and shows the install output live. When it is done the server starts by itself, becomes ready when the game says so, takes console commands, and stops cleanly.

**Why this priority**: most game eggs download the game with their install script. Without this, most imports would give a server that cannot start.

**Independent Test**: import the Paper egg, create a server, watch it install, join it with a Minecraft client, type a console command, stop it, start it again, and check that it did not install twice.

**Acceptance Scenarios**:

1. **Given** a new server from an egg with an install script, **When** it is created, **Then** the script runs once, its output can be followed live, and the game starts only after it succeeds.
2. **Given** an installed server, **When** it restarts, sleeps and wakes, or moves to another node, **Then** the install does not run again.
3. **Given** an install that fails, **When** the user opens the server, **Then** they see that it failed, the last output, and a button to try again. The game is not started.
4. **Given** an egg that changes `server-port` in `server.properties`, **When** the server starts, **Then** that value is right and every other line the user edited is unchanged.
5. **Given** an egg whose ready text is `)! For help, type `, **When** the console prints it, **Then** the server turns ready, and not before.
6. **Given** an egg that stops with `stop` or with Ctrl+C, **When** the user stops the server, **Then** the game gets exactly that and has time to save.
7. **Given** an installed server, **When** an allowed user chooses **Reinstall** and confirms, **Then** the server stops and the script runs again on the existing files. The confirmation says that the script may overwrite files and offers a backup first.

---

### User Story 3 - Know what will not work before relying on it (Priority: P2)

The admin reads the import report. It says that two settings lost their exact check, that the list of protected files has no equivalent, and that an official Minecraft module already exists and does more. They decide with that in hand.

**Why this priority**: eggs vary a lot. An import that hides its gaps costs hours of guessing later.

**Independent Test**: import an egg with one item of each unsupported kind and check that each is in the report with its effect.

**Acceptance Scenarios**:

1. **Given** an egg with parts Gameplane cannot carry over, **When** the summary is shown, **Then** each is listed by name with what it means for the server.
2. **Given** a part without which the server cannot start, **When** the summary is shown, **Then** the import is blocked and says why.
3. **Given** an egg for a game that has an official module, **When** the summary is shown, **Then** that module is suggested first, and the admin can still import the egg.
4. **Given** a template imported earlier, **When** an admin opens it, **Then** the report, the source and the original egg are still there.

---

### User Story 4 - See what an egg runs before trusting it (Priority: P2)

An egg comes from a stranger and contains a script. Before confirming, the admin sees the script, the images it uses and the start command. When it runs, it can touch only its own server's files.

**Why this priority**: an import must not become a way into the cluster.

**Independent Test**: import a hostile egg whose script tries to reach the cluster, the panel, another server and the internal network, and check that every attempt fails.

**Acceptance Scenarios**:

1. **Given** any egg, **When** the summary is shown, **Then** the whole install script, every image and the start command can be read before confirming.
2. **Given** a hostile install script, **When** it runs, **Then** it reaches nothing but its own server's files and the public internet.
3. **Given** a script that runs forever or fills the disk, **When** its limit is reached, **Then** it is stopped, the install counts as failed, and other servers are not affected.
4. **Given** an egg with a setting that looks like a password or token, **When** the template is made, **Then** its value is stored and shown as a secret.

---

### User Story 5 - Adjust, share and update an imported template (Priority: P3)

The admin raises the default memory, exports the template as a module to share it, and months later imports a newer version of the same egg over it.

**Why this priority**: the first import is useful without it, but templates live for years.

**Independent Test**: import an egg, change a default, export it and install the export on a second panel; then import a changed egg over the first and check that existing servers keep running.

**Acceptance Scenarios**:

1. **Given** an imported template, **When** the admin edits it in the Module Builder and saves, **Then** it behaves like any uploaded module.
2. **Given** an imported template, **When** the admin exports it, **Then** another Gameplane panel can install the file without the egg.
3. **Given** a newer egg for the same template, **When** the admin imports it as an update, **Then** they see what changed, their own port and size answers are kept, and existing servers get it the way they get any module update, without being reinstalled.
4. **Given** servers that use the template, **When** the admin tries to delete it, **Then** the same rules apply as for any module in use.

### Edge Cases

- **Several eggs at once**: files are handled one by one, each with its own questions.
- **Name already taken**: the admin picks another name or, if the existing one came from the same egg, updates it. An official module is never replaced.
- **Egg without an install script, with an empty one, or for an application** (bot, database, voice server): imported like the rest. "Players" features stay off.
- **Egg with no hint about ports**: the main port must be given before confirming. Extra ports named by settings, such as a query port, are suggested.
- **Several servers from one egg**: they do not compete for a port.
- **Game that must know its public port**: the report says so when the egg passes the main port to the game, and the ports page explains the difference between inner and outer port.
- **Image that no longer exists, or not for this processor type**: said during import, not at first start.
- **Script that needs administrator rights inside its container** (to install packages, for example): on a default panel the report warns before the import, and the install fails with that reason. It works where an admin turned the restricted security setting off (OD-1).
- **Game that needs an accepted licence** (Minecraft EULA): the person creating the server is asked once; the panel never accepts for them.
- **Game that needs a Steam account**: name and password are secret settings. A Steam Guard code asked in the middle of an install cannot be answered; the failure says so.
- **Install interrupted** by a node failure or panel update: it starts again from the beginning. It never counts as done.
- **Setting changed after the install** that only the script reads (game version, for example): the panel says that it takes effect after a reinstall.
- **User text in settings** with quotes, `$` or `{{ }}`: used as plain text in the start command and config files, never as a command.
- **Config file that does not exist yet**, or cannot be read in the expected format: it is created when the egg allows it; otherwise the start continues and the server page shows a warning.
- **Restore from a backup, or a server created from a snapshot**: files are already there, so no install runs.
- **Egg made for a Windows game through Wine or Proton**: nothing special; it works if its image does.
- **Very large or hostile file**: refused by size or depth before it is read in full.
- **Link that leads to an internal address**, directly or by redirect: refused.

## Requirements *(mandatory)*

### Functional Requirements

**Giving Gameplane an egg**

- **FR-001**: Panel users who may manage modules MUST be able to import an egg from the Modules page; nobody else can. No new permission is added.
- **FR-002**: An egg MUST be accepted as a file, as pasted text, or as a link to the file. The import window MUST link to the public library's site.
- **FR-003**: The export formats of Pterodactyl (versions 1 and 2) and Pelican (versions 1 to 3, JSON and YAML) MUST be recognised by themselves. An unknown version MUST be refused by name, never guessed.
- **FR-004**: Links MUST be encrypted, limited in size and time, and never lead to an internal address, redirects included.
- **FR-005**: Before anything is created, a summary MUST show the name, author, description, images, start command, settings, whole install script, suggested ports and sizes, and the import report. Leaving it MUST leave nothing behind.
- **FR-006**: The admin MUST be asked only for what the egg does not contain: ports (number, protocol, purpose, public or not), storage size, and memory and processor. Each MUST have a suggestion except a main port that nothing in the egg hints at. A main port and at least one protocol are required.
- **FR-007**: The import MUST also be available from the module authoring command-line tool, offline, with the same result and the same report. Looking up an image's exact content needs a connection; without one the images stay unfixed and the report says so.

**What the template contains**

- **FR-008**: The result MUST be a normal module in the panel's upload source: same catalog, permissions, validation, installation, update, removal and audit log. It MUST pass the same checks as a hand-written module, except those meant for official modules only.
- **FR-009**: Every image MUST be fixed to its exact current content at import, and offered under the name used in the egg. When an egg has several start commands, the first is used and the admin can pick another during import.
- **FR-010**: Settings MUST keep their name, description, default and rules: required or optional, text, number, yes/no, list of choices, limits and patterns. A rule that cannot be carried over MUST be in the report and MUST NOT block the setting.
- **FR-011**: Settings the egg marks as not editable or not visible MUST NOT be offered to people creating or editing servers. They keep the egg's value, which an admin can change in the template.
- **FR-012**: Settings that look like secrets MUST be proposed as secret, and the admin can change that choice before confirming. Defaults from the egg are not secret.
- **FR-013**: The template MUST keep where it came from: original egg, source, author, date and import report. It MUST be marked as imported and never as official or verified.

**Running the server**

- **FR-014**: A template MUST be able to declare an install step: an image, a script and a time limit. It runs once per server, before the first start, on the server's own storage, with the server's settings available. The default limit is 60 minutes and an admin can change it per template. When an egg's own install image lacks a package its script installs, Gameplane's install image MUST be used instead if it has it (OD-4); the report says so and the admin can switch back.
- **FR-015**: Installing MUST be a visible state of the server, with live output that stays readable afterwards. Failure MUST be shown with its reason and MUST NOT be repeated without end.
- **FR-016**: Anyone who may change a server's settings and restart it MUST be able to retry a failed install or reinstall. Reinstalling an installed server MUST ask for confirmation, offer a backup and be in the audit log.
- **FR-017**: The start command MUST be the one of the egg, with the values it refers to filled in: settings, memory limit, main port and address. They MUST follow later changes to the server. The game MUST find its files at the place the egg expects.
- **FR-018**: A template MUST be able to change given values inside a config file before each start and leave the rest as it is. All formats eggs use MUST be supported: `properties`, `ini`, `json`, `yaml`, `toml`, `xml` and plain lines, with wildcards where eggs allow them.
- **FR-019**: Values filled into start commands and config files MUST be treated as text. A user's setting MUST NOT be able to run another command or change another value.
- **FR-020**: A template MUST be able to declare the console text that means "ready". If it never appears within the start time limit, the server MUST be shown as started but not confirmed ready, with the expected text, and MUST NOT be restarted for that reason.
- **FR-021**: A server MUST stop the way its egg says, by console command or by signal, and get the server's normal grace time.
- **FR-022**: The live console MUST accept commands for imported games. Player lists, one-click actions, mods and safe backup commands are off for an import, and an admin can add them later as for any module. Backups work as for a game without a save command.
- **FR-023**: When the egg says the game needs an accepted licence, the person creating the server MUST be asked before the first start.

**The report**

- **FR-024**: The report MUST list each part of the egg as carried over, changed or left out, with the effect in one plain sentence. Nothing may be dropped silently, unknown fields included.
- **FR-025**: The import MUST be refused when the result cannot start: no image, no start command, or an image that cannot be found.
- **FR-026**: When an official module covers the same game, the summary MUST name it and link to it.

**Safety**

- **FR-027**: The install step MUST be isolated like the game itself: its own server's storage only; no access to the cluster, the panel, other servers, internal networks or secrets that are not the server's own settings. It MUST have processor, memory and time limits.
- **FR-028**: The install script MUST run as a normal user, without administrator rights in its container. Only on a panel where an admin has turned the restricted security setting off MUST it run as administrator, as in Pterodactyl (OD-1). An egg MUST NOT be able to ask for more rights itself, and the report MUST say when a script probably needs administrator rights and whether this panel allows them.
- **FR-029**: Reading an egg MUST never run any part of it. Everything shown from an egg MUST be treated as text.
- **FR-030**: Imports, updates and reinstalls MUST be in the audit log with the person and the egg's source.

**Updates**

- **FR-031**: Importing over a template that came from the same egg MUST show the differences, keep the admin's own answers and create a new version. Changes the admin made by hand to the same parts MUST be shown as conflicts, never overwritten silently.
- **FR-032**: Updating a template MUST NOT reinstall a server. When a new version changes the install script, servers MUST show that a reinstall is available.
- **FR-033**: Gameplane MUST NOT fetch new versions of an egg by itself. An admin can ask to check the link stored with the template.

**Everywhere**

- **FR-034**: Import MUST work on every kind of installation, standalone and remote clusters included, and choose the cluster the way module installation does.
- **FR-035**: Existing modules and servers MUST keep working unchanged.
- **FR-036**: Texts of the import and the report MUST be translatable. Texts from the egg stay as written.
- **FR-037**: The documentation MUST have a guide for people coming from Pterodactyl: how to export an egg, what is carried over and what is not, and how to move a server's files by SFTP.

### Out of scope

- Moving a whole Pterodactyl panel: servers, users, databases, allocations or backups. Moving servers would be its own spec (OD-3).
- Browsing or searching the public egg library inside Gameplane; it can follow later (OD-2).
- Exporting a Gameplane template as an egg.
- Creating databases for eggs that expect one from the panel. The connection can be filled in as settings.
- Pterodactyl's automatic fix pop-ups (wrong Java version, process limit and similar) and its protected-files list. Both are named in the report.
- Turning imported eggs into official modules, or shipping eggs with Gameplane.

### Key Entities

- **Egg**: the source file. Name, author, format version, images, start commands, settings, config changes, ready text, stop method, install script.
- **Import**: one run of the wizard. Source, the admin's answers, the report, the result.
- **Import report**: entries with part, outcome (carried over, changed, left out) and effect.
- **Imported template**: a module with its origin, original egg and version.
- **Install step**: part of a template. Image, script, time limit.
- **Install state**: per server. Not installed, installing, installed or failed; when; with which template version; last output.

## Success Criteria *(mandatory)*

### Measurable Outcomes

The **sample** is 30 game eggs from the public library, fixed in the plan before work starts. It covers Java games, Steam games, direct downloads and Windows games through Wine or Proton, and includes games with no Gameplane module.

- **SC-001**: An admin who has an egg file gets a usable template in under 3 minutes, without opening a text editor.
- **SC-002**: At least 25 of the 30 sample eggs give a server that installs, turns ready and accepts a player connection, with only the wizard's questions answered.
- **SC-003**: For each sample egg that does not, the report or the server page names the actual reason.
- **SC-004**: All 30 are read without an error, and no part of any of them is missing from its report.
- **SC-005**: In tests of restart, sleep and wake, node move, template update and restore, the install script never runs a second time on its own.
- **SC-006**: In the hostile egg test, every attempt to leave the server's own files or reach an internal address fails.
- **SC-007**: Editing any other line of a config file the egg changes survives 10 restarts out of 10.
- **SC-008**: At least 4 of 5 people who know Pterodactyl but not Gameplane import an egg and join the server without help.

## Assumptions

- "Easy" means a guided import in the dashboard, not a converter that produces a file to fix by hand. The command-line tool is for module authors.
- "Template" means a template that works, so the missing abilities listed under Context are part of this feature.
- Pelican eggs are included: the format is a close relative, and many public eggs are now published that way.
- The person importing is a panel admin who decides whether to trust an egg, as with any uploaded module today.
- Eggs exported from a panel are complete: anything inherited from another egg is already in the file.
- Servers from imported eggs do not get the richer features of official modules. That is acceptable; the report says so.
- The public library says it is MIT licensed. Gameplane imports eggs at the admin's request and does not redistribute them.
- New dashboard screens are designed before they are built, as for every feature.
- This spec does not depend on spec 039 (per-server access). When 039 lands, reinstall follows its finer permissions.
- Spec 054 (module addons) is separate. An imported template can get an addon later like any module.

## Sources

Read on 2026-12-23:

- [Pterodactyl: creating a custom egg](https://docs.pterodactyl.io/v2/guides/egg-creation/creating-custom-egg)
- [Pelican: creating a custom egg](https://pelican.dev/docs/eggs/creating-a-custom-egg/)
- [Public egg library](https://eggs.pterodactyl.io/)
- The Paper egg as shipped by Pterodactyl (`PTDL_v2`, JSON) and by Pelican (`PLCN_v3`, YAML)

The older formats (`PTDL_v1`, `PLCN_v1`, `PLCN_v2`) were not available as files while planning; one real file of each is collected before the reader is written ([research R1](research.md#r1-formats)).
