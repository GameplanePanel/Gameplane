# Feature Specification: Module addons

**Feature Branch**: `spec-054/module-addons`

**Created**: 2026-12-22

**Status**: Draft (OD-1 settled, OD-2 open and written on its recommended option; see [OPEN-DECISIONS.md](OPEN-DECISIONS.md))

**Input**: User description: "add specific per module "addons" here an example currently rust is raw rcon and basic feature but some rcon client like https://www.rustadmin.com/ or https://rcon.io/ have way way more feature. what i want is the following each module can add it own extension to the feature set to have complete app like these into a addons part of gameplane per server. it will build ui from shared component that respect the gameplane design patter and it could also create its own component if nothing fit."

## Context

A game module today can describe a console, a player list with kick and ban, one-click actions, a few status numbers, mods and settings. Every game gets the same tabs. For Rust that means a raw console, player names and four buttons, while dedicated tools such as RustAdmin and rcon.io give an admin a full application: rich player list, chat log, timed bans, automatic rules, scheduled commands, statistics and a live map.

This spec adds **addons**. An addon is an extension that a module ships for its own game. It appears in a new **Addons** area on each server of that game and adds complete screens there. Screens are assembled from shared Gameplane components, so they look and behave like the rest of the panel. Where no shared component fits (a live map, for example), the addon can bring its own.

Rust is the first full addon and the yardstick. A second, smaller addon for Minecraft Java proves the system is not shaped around one game.

### How addons differ from app plugins (spec 044)

| | Addon (this spec) | App plugin (spec 044, on hold) |
|---|---|---|
| Belongs to | One game module | The whole panel |
| Ships in | The module | Its own package and catalog |
| Appears on | Servers of that game, one server at a time | Navigation, every server, dashboard, login page |
| Turned on by | Whoever may change the server's settings | Panel admins |

Neither depends on the other.

### What the Rust addon covers

Drawn from the public pages of [rcon.io](https://rcon.io/) and the [RustAdmin demo](https://www.rustadmin.com/demo-rcon), read on 2026-12-22.

| Feature in those tools | Here |
|---|---|
| Live console, server files, plugin install, `server.cfg` editing | Already in Gameplane (Console, Files, SFTP, Mods); not rebuilt |
| Player list with Steam ID, ping, session time, health; online and offline | Rust addon |
| Player page: history, past names, notes, kicks and bans received | Rust addon |
| Kick, ban, mute, unmute, kill, teleport, give item | Rust addon |
| Steam ban history and account age | Rust addon, when the panel's Steam lookup is set up |
| Timed and permanent bans with reason, author and expiry | Rust addon |
| Chat log (global, team), search, reply | Rust addon |
| Player count, server FPS, memory and entity count over time | Rust addon |
| Rules on join, leave, chat words, ping, name, Steam bans; cooldown, execution log | Rust addon |
| Scheduled commands and announcements | Rust addon |
| Alerts to Discord and similar | Rust addon, through the notification channels Gameplane already has |
| Kills and deaths feed | Rust addon, limited to what the server reports without a game plugin |
| Live map with player positions | Rust addon, as its own custom component |
| Moderator accounts without the RCON password | Already in Gameplane (users and roles); finer roles are spec 039 |
| Oxide groups and permissions editor, detailed combat log | Later: need a plugin running inside the game |
| VPN and country checks, ban lists shared between communities | Out of scope: need outside services |

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Run a Rust server from its addon (Priority: P1)

A Rust server owner opens their server, goes to **Addons**, and turns on the Rust addon. They now have screens for players, bans and chat. They open a player, see who that is and what they did before, and mute, kick or ban them for three days with a reason, without typing a command.

**Why this priority**: it is the request itself. Even without rules or history charts, this replaces a separate RCON tool for daily moderation.

**Independent Test**: on a running Rust server, turn on the addon, find a connected player by Steam ID, ban them for a short time with a reason, and check that they are removed, cannot rejoin, appear in the ban list with author and expiry, and can rejoin once the ban ends.

**Acceptance Scenarios**:

1. **Given** a Rust server whose module ships an addon, **When** the owner opens the server, **Then** an Addons area lists it with its name, description, screens and what it may do, switched off.
2. **Given** the addon is turned on, **When** the owner opens it, **Then** its screens appear within the server page, in the panel's own style, language and light or dark mode, without a server restart.
3. **Given** two online players share a display name, **When** the owner kicks one of them, **Then** only that player is kicked.
4. **Given** a ban with a duration, **When** the duration ends, **Then** the ban is lifted without anyone being signed in, and both events are in the player's history.
5. **Given** a server of a game whose module ships no addon, **When** a user opens it, **Then** there is no Addons area and nothing else changed.

---

### User Story 2 - Let rules and schedules work around the clock (Priority: P1)

The owner adds rules: greet a player on join, warn and then kick on a list of banned words, announce the wipe every Thursday, alert Discord when someone writes `!admin`. The rules run at night with no browser open. In the morning the owner reads what each rule did.

**Why this priority**: round-the-clock automation is the main reason people pay for these tools, and nothing in Gameplane does it today.

**Independent Test**: create one rule per trigger, close every browser, cause each trigger on the server, and check the effect in game and in the execution log.

**Acceptance Scenarios**:

1. **Given** a rule "chat contains a listed word: warn, third time kick", **When** a player writes the word three times, **Then** they are warned twice and then kicked, and three entries are in the log.
2. **Given** a scheduled announcement, **When** its time comes while the server is stopped or asleep, **Then** it is recorded as skipped, the server is not woken, and it is not sent late.
3. **Given** a new rule, **When** the owner tests it first, **Then** they see what it would have done with recent activity and nothing is sent to the game.
4. **Given** a rule whose own message matches its trigger, **When** it fires, **Then** it does not fire itself again.
5. **Given** the person who last saved a rule no longer has the right to do what it does, **When** the rule would fire, **Then** it is paused, does nothing, and shows why.

---

### User Story 3 - Look back at what happened (Priority: P2)

A player complains about an event from last night. The moderator searches the chat, opens the player's sessions and past actions, and compares server FPS and player count around that time.

**Why this priority**: moderation without evidence is guesswork, but the live screens are useful before this exists.

**Independent Test**: let a server run for a day with activity, then find a given chat line, a given session and the player peak of that day.

**Acceptance Scenarios**:

1. **Given** the addon has been on since yesterday, **When** a moderator searches the chat by player or word, **Then** matching lines appear with time, player and channel.
2. **Given** collected statistics, **When** the owner picks a day, week or month, **Then** a chart shows each number the addon collects, with gaps shown as gaps.
3. **Given** the retention time has passed for an entry, **When** anyone looks for it, **Then** it is gone.

---

### User Story 4 - Build an addon for another game (Priority: P2)

A module author adds an addon to their module. They describe its screens with shared components (table, player list, chat feed, chart, form, buttons and so on), where the data comes from, and which actions, rules and schedules it offers. They check and preview it on their computer, and publish it with the module.

**Why this priority**: "each module can add its own" only holds if an author can do it without changing Gameplane. The Rust addon itself is built this way.

**Independent Test**: build the Minecraft Java addon (players, bans, chat, rules) using only the author documentation and shared components, with no Gameplane change made for it.

**Acceptance Scenarios**:

1. **Given** an addon made only of shared components, **When** it is installed with its module, **Then** its screens work without any code written by the author.
2. **Given** a mistake in an addon (unknown component, missing data source, undeclared action), **When** the author checks it offline, **Then** each mistake is named with its location.
3. **Given** the author previews an addon, **When** they use the sample data shipped with it, **Then** every screen shows in light and dark mode and in mobile width, without a game server.
4. **Given** an addon that needs a newer Gameplane, **When** it is opened on an older one, **Then** the module still works and the addon says which version it needs.

---

### User Story 5 - Bring a component Gameplane does not have (Priority: P3)

The Rust addon has a live map: the world image with players moving on it. No shared component does this, so the addon ships its own. It sits on the page next to shared components and uses the same colors and fonts.

**Why this priority**: the user asked for it as the fallback when nothing fits. Most screens do not need it.

**Independent Test**: open the map with players online and see them move; then replace it with a deliberately hostile component and check what it can reach.

**Acceptance Scenarios**:

1. **Given** a custom component, **When** it loads, **Then** it gets the panel's colors, fonts, language and light or dark mode, and follows a change of mode while open.
2. **Given** a custom component, **When** it asks for data or an action the addon did not declare, or that the viewing user may not use, **Then** it is refused.
3. **Given** a hostile custom component, **When** it tries to read the page around it, the user's session or another server, or to contact an outside address, **Then** it cannot.
4. **Given** a custom component that crashes or hangs, **When** a user views its screen, **Then** only its own place shows an error and the rest of the page works.

---

### User Story 6 - Keep control over addons (Priority: P2)

A panel admin sees, before installing or updating a module, which addons it brings, what each may do and whether it contains custom components. They can block an addon, or addons with custom components, for the whole panel.

**Why this priority**: modules can come from any source an admin adds, and an addon can act on players and servers.

**Independent Test**: install a module with an addon from a second source, read its declaration, block it, and check that no server can use it.

**Acceptance Scenarios**:

1. **Given** a module with an addon, **When** the admin opens its page in the module catalog, **Then** the addon's screens, abilities and custom components are listed in plain words.
2. **Given** a module update whose addon asks for a new ability, **When** the update is applied, **Then** the addon keeps running with its old abilities, and the new one waits for approval on each server.
3. **Given** an admin blocks an addon, **When** a server had it on, **Then** its screens disappear, its rules stop and its history is kept until the retention time ends.

### Edge Cases

- **Server stopped, asleep or starting**: live screens say so and show the last known data with its time; history stays readable. An addon never wakes a server and never counts as activity that keeps it awake.
- **Game connection lost**: screens show the loss and recover by themselves. A command whose result is unknown is reported as unknown, never as done, and is not repeated.
- **Game update changes a reply**: the affected component says it could not read the data; other components keep working.
- **Player name or chat text containing quotes, commands or markup**: treated as text everywhere, never as a command or page content.
- **Hundreds of players or a chat flood**: lists stay usable, history drops the excess visibly ("N lines not recorded"), rules stay within their limits.
- **Two people act on the same player at once**: the second one sees the current state, not a second ban.
- **Ban made outside the addon** (console, game file): appears in the list, marked with an unknown author when the game gives none.
- **Temporary ban ends while the server is down**: lifted when the server is back.
- **Clocks and time zones**: a schedule keeps its wall-clock time across a daylight saving change, in the time zone chosen for it.
- **Module downgraded or switched to a version without the addon**: the addon disappears, its settings are kept, and they return if the addon does.
- **Clone, backup, restore, transfer, delete**: addon settings and rules follow a clone with rules paused; history is not cloned. History is not part of a server's backup. Deleting the server deletes everything the addon stored for it.
- **Feature that needs an in-game plugin or loader** (Oxide, for example): the screen says what is missing and links to Mods, instead of showing empty data.

## Requirements *(mandatory)*

### Functional Requirements

**Addons and where they appear**

- **FR-001**: A module MUST be able to ship one or more addons for its game, inside the module itself, installed, updated, verified and removed with it. An addon MUST NOT apply to servers of another module.
- **FR-002**: A server whose module ships an addon MUST have an Addons area on its page. A server without one MUST NOT show the area.
- **FR-003**: An addon MUST be off by default on every server, existing ones included, and be turned on and off per server by anyone who may change that server's settings, without restarting the server.
- **FR-004**: Before it is turned on, an addon MUST show its name, description, screens, abilities (what it reads, does, stores and runs unattended) and whether it has custom components.
- **FR-005**: An addon MUST be able to provide several screens, each with a title, an icon and an address that can be opened directly.
- **FR-006**: An addon MUST be able to offer its own per-server settings, with the same field types and checks as module settings today. Secret values MUST never be shown again after saving.
- **FR-007**: Existing tabs and module features MUST keep working unchanged, whether or not an addon is on.

**Shared components**

- **FR-008**: Gameplane MUST provide a documented set of shared components for addons, at least: page sections and tabs, table with search, sort and filters, player list and player details, chat or event feed, number tile, chart over time, form, action button with confirmation, list editor (bans, words), rule editor, schedule editor, notice and empty state.
- **FR-009**: Shared components MUST follow the panel's design, theme, language, accessibility and mobile behaviour without any work by the author, and MUST pick up later design changes without an addon update.
- **FR-010**: An addon made only of shared components MUST need no code from its author.
- **FR-011**: Every component MUST show loading, empty, stale and failed states on its own, so one failing component does not take down a screen.
- **FR-012**: Texts of an addon MUST be translatable the same way as the module's other texts.

**Custom components**

- **FR-013**: An addon MUST be able to ship its own component and place it on a screen next to shared ones.
- **FR-014**: A custom component MUST run isolated from the panel in a sandboxed frame (OD-1): no access to the surrounding page, the user's session, other servers, or outside addresses. Everything it needs MUST come with the module.
- **FR-015**: A custom component MUST receive data and request actions only through the panel, limited to what the addon declared and the viewing user may do.
- **FR-016**: Gameplane MUST give custom components its colors, fonts, language and light or dark mode, and basic styled elements, so they match the panel.
- **FR-017**: The author documentation MUST say to use a custom component only where no shared one fits. The official modules' review MUST check this.

**Data and actions**

- **FR-018**: An addon MUST be able to read from its game through the connection the module already declares (replies to commands, and messages the game sends by itself where the game supports it), and from the server's log and the data Gameplane already has about the server.
- **FR-019**: An addon MUST be able to define actions with typed inputs. Every action MUST go through the same checks against command injection as today's module actions.
- **FR-020**: Addon actions on a player MUST use the game's unique player identity where the game has one, not the display name.
- **FR-021**: The game's admin password MUST never reach a browser, a custom component, a log or an addon's stored data.
- **FR-022**: All viewers, rules and components of a server MUST share the game connection; the number of people watching MUST NOT increase the commands sent to the game.
- **FR-023**: Player lookups outside the game MUST be limited to the Steam lookup the panel admin has set up. Without it, the related fields are hidden and the rest works.

**Rules, schedules and history**

- **FR-024**: Gameplane itself MUST run addon rules and schedules and store addon history, with no browser open; the addon only describes them (OD-2, recommended option).
- **FR-025**: Rules MUST support at least these triggers: player joined, player left, chat text matches words or a pattern, a value of a player or the server crosses a limit, an event the addon defines, and a schedule. They MUST support conditions (including a list of exempt players), a cooldown, and a count such as "third time".
- **FR-026**: Rules MUST support at least these effects: any action of the addon, a chat message to one player or everyone, and an alert through the notification channels Gameplane already has.
- **FR-027**: Each rule and schedule MUST be able to be turned off, tested against recent activity without effect, and inspected in an execution log showing when, why, on whom and with what result.
- **FR-028**: Rules MUST be protected from loops and floods by a limit per server. Reaching it MUST pause the rule and say so.
- **FR-029**: A rule MUST act within the rights of the person who last saved it, checked each time it fires. If those rights are gone, the rule MUST pause.
- **FR-030**: Temporary bans MUST be lifted on time by Gameplane where the game cannot do so.
- **FR-031**: An addon MUST be able to declare what history it keeps: chat, player sessions, player actions, events and numbers over time. Gameplane MUST keep chat, sessions and events for 7 days and numbers for 30 days by default. A panel admin MUST be able to change both, up to 90 days, or turn a kind off.
- **FR-032**: Active bans, notes on players and the record of moderation actions MUST be kept until someone removes them or the server is deleted.
- **FR-033**: Stored history MUST have a size limit per server, dropping the oldest entries first.
- **FR-034**: A user who may change the server's settings MUST be able to erase everything stored about one player, except bans still in force.

**Access and safety**

- **FR-035**: Addons MUST NOT give anyone more rights than they have. Reading a screen needs the right to read the equivalent data today (players, logs); each action needs the right its equivalent needs today; an action without an equivalent needs console access. This spec adds no new permission; when spec 039 lands, addon screens and actions follow its finer permissions.
- **FR-036**: Player IP addresses MUST be shown only to users with console access to that server, and MUST NOT appear in alerts.
- **FR-037**: Every action taken through an addon, and every change to its settings, rules and schedules, MUST be in the audit log with the person, or the rule and the person who last saved it. Chat and player lists MUST NOT be copied into the audit log.
- **FR-038**: A panel admin MUST be able to see the addons of a module before installing it, block a given addon, and block all addons with custom components, for the whole panel.
- **FR-039**: When a module update adds abilities to an addon, those MUST stay off on each server until someone who may change its settings approves them.
- **FR-040**: A failing or misbehaving addon MUST NOT affect the game server, other servers or the rest of the panel.

**First addons**

- **FR-041**: The Rust module MUST ship an addon covering every row marked "Rust addon" in the Context table, on a server without any game plugin. A row the game turns out not to support that way MUST be brought back to the maintainer, not dropped silently.
- **FR-042**: The Minecraft Java module MUST ship an addon with at least players, bans, chat, rules and schedules, built only from shared components.

**Authors and delivery**

- **FR-043**: The module authoring tool MUST create a starting addon, check an addon offline and preview it with sample data.
- **FR-044**: The author documentation MUST describe every shared component, data source, action, trigger and effect, and how to build a custom component, with a complete example.
- **FR-045**: The Addons area, every shared component and the Rust and Minecraft screens MUST be designed in the dashboard design file before they are built, for desktop and mobile width.
- **FR-046**: Addons MUST work on the panel's own cluster, on registered remote clusters and on a standalone panel.

### Out of scope

- Addons not shipped by the game's module, such as a separate addon catalog or an addon for someone else's module.
- Screens outside a server's page (navigation, dashboard, login): spec 044.
- Programs of the addon running beside the server or in the cluster (OD-2).
- Plugins that run inside the game. An addon can say it needs one; installing it stays in Mods.
- Automated wipes. Announcing one is covered by schedules; deleting map data stays a manual step.
- VPN and country lookups, and sharing bans between panels or with outside services.
- Addon screens in the mobile app (spec 047). The web screens work on a phone.
- Addons for modules other than Rust and Minecraft Java; each comes later as a module change.

### Key Entities

- **Addon**: an extension shipped by one module version. Has a name, description, screens, abilities, settings, actions, events, history kinds, and optionally custom components and a minimum Gameplane version.
- **Screen**: one page of an addon, made of components bound to data and actions.
- **Component**: a building block of a screen; shared (from Gameplane) or custom (from the addon).
- **Server addon state**: per server and addon: on or off, approved abilities, settings.
- **Rule / schedule**: per server: trigger, conditions, effects, limits, on or off, who last saved it.
- **Execution log entry**: one firing of a rule or schedule: time, cause, player, result.
- **Player record**: per server: unique game identity, names seen, sessions, notes, actions received.
- **Ban**: per server: player, reason, author, start, end or permanent, state.
- **History entry**: a chat line, event or number at a time, removed after its retention time.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: From a running Rust server, an owner has the addon on and a player banned for a set time with a reason in under 2 minutes, without typing a command.
- **SC-002**: Every row marked "Rust addon" in the Context table can be done from the addon on a Rust server with no game plugin.
- **SC-003**: A join, leave or chat line shows on an open screen, and triggers its rule, within 5 seconds in 95% of cases, with no browser needed for the rule.
- **SC-004**: Ten people watching the same server cause no more commands to the game than one.
- **SC-005**: The Minecraft Java addon is finished without any change to Gameplane made only for it.
- **SC-006**: Following only the documentation, an author gets a new addon with a table, a button and a chart running on a test server in under 1 hour.
- **SC-007**: In automated tests with a hostile custom component, no attempt reads the user's session, another server, or data and actions not declared or not allowed, or reaches an outside address.
- **SC-008**: A user without a right gets the same refusal through an addon as through the existing screens, for every addon action, checked by automated tests.
- **SC-009**: With an addon on, 200 players online and 20 rules, the game server's own performance figure changes by less than 2%.
- **SC-010**: After updating Gameplane with every addon off, existing servers show no change and no restart.

## Assumptions

- "Addons part of gameplane per server" is read as: one Addons area on the server page, holding the addon's screens.
- Addons are off by default because they store chat and player data. The person running the panel is responsible for that data; the defaults (7 and 30 days) match what rcon.io publishes for its beta.
- Modules keep their present trust model: official ones are signed, other sources are trusted by the admin who adds them. FR-014 and FR-038 limit what that trust exposes.
- Whether the Rust server reports player positions, chat channels and kills without a plugin is taken from what the existing tools do; planning checks each one against a real server before design starts.
- Spec 039 (per-server access) is not merged. This spec works with the permissions of today and does not wait for it.
- When this is built relative to v1 is the maintainer's call and does not change the content of the spec.
