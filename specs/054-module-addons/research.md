# Research: Module addons

**Date**: 2026-12-22 | **Spec**: [spec.md](spec.md) | **Plan**: [plan.md](plan.md)

Facts marked *measured* come from a real, unmodified Rust server (public build 2638, procedural map of size 1000) that was started for this plan in a cloud container and asked over WebRCON. No player could join it, so anything that needs a connected player is listed as open in R1. Facts marked *code* were read in this repository.

## R1. What a Rust server reports without a plugin

**Decision**: build the Rust addon on these commands and pushed messages. Record real traffic with a connected player as the first Rust task, before the Rust screens are designed.

| Need | Source | Status |
|---|---|---|
| Server numbers | `serverinfo` returns JSON: `Players`, `MaxPlayers`, `Queued`, `Joining`, `EntityCount`, `Uptime`, `Framerate`, `Memory`, `NetworkIn`, `NetworkOut`, `Restarting`, `Version` | Measured |
| Players | `playerlist` returns a JSON array. Fields used by Facepunch's own web client and by other clients: `SteamID`, `OwnerSteamID`, `DisplayName`, `Ping`, `Address`, `ConnectedSeconds`, `VoiationLevel` (the game's spelling), `Health` | Empty list measured; fields to record |
| Positions | `playerlistpos --json` returns a JSON array | Empty list measured; fields to record |
| Bans | `bans` returns JSON: `steamid` (a number), `group`, `username`, `notes`, `expiry` (Unix time, `-1` = permanent) | Measured |
| Timed ban | `banid <steamid> "<name>" "<reason>" [duration]`. `1m` and `3d` accepted: "Banned User for 3 days". The game stores the end itself | Measured |
| Unban | `unban <steamid>` | Measured |
| Chat out | `say <text>`. Quotes, `;` and `\` in the text stay text | Measured |
| Chat in | The server pushes a message with `Identifier: -1`, `Type: "Chat"` and JSON `Channel`, `Message`, `UserId`, `Username`, `Color`, `Time`. `chat.tail <n>` returns the last lines, `chat.historysize` is 1000 | Measured for server chat; team channel value to record |
| Console lines | Pushed with `Identifier: 0` and `Type: "Generic"` or `"Warning"` | Measured |
| Mute | `global.mute <player> [duration]`, `global.unmute`, `global.mutelist` (JSON). Only a connected player can be muted: an unknown ID answers "Player not found" | Measured except the effect |
| Kick | `kick <player> "<reason>"`, `skick` for a silent one | Measured except the effect |
| Kill | `killplayer <player>`, by name or Steam ID | Measured except the effect |
| Give | `inventory.giveto {item} {player} {amount} {skin}` | Measured except the effect |
| Teleport | `teleport <player> <player>`, `teleportpos` with a named player | Listed by the server; argument order to record |
| Map image | `world.rendermap` writes `map_<size>_<seed>.png` in the server folder and answers with its path | Measured (269 KB at size 1000) |
| Join and leave | Console lines built from ` joined [` and ` disconnecting: ` with name, Steam ID and address | Text found in the server program; exact line to record |
| Deaths | Console lines built from ` was killed by ` | Text found in the server program; exact line, and whether it is pushed, to record |

Two findings change the design:

- **No private chat message.** The server lists no command that writes to one player only. A greeting or a warning on Rust goes to everyone. An addon therefore declares which message effects its game has, and the rule editor offers only those. Minecraft has `tell`.
- **RCON accepts the connection before it answers.** During start-up the socket opens, but commands get no reply until the world is ready. "Connected" must mean "has answered once".

**Rationale**: FR-041 and the spec's assumptions ask for a check against a real server rather than against other tools' feature lists.

**Alternatives considered**: relying on community command lists. They disagree with each other (two of them name `mutechat`, which this build does not have).

**Open until a player joins**: the rows marked "to record". If the recording shows that a row of the spec's Context table does not work (deaths are the most likely), it goes back to the maintainer as FR-041 says.

## R2. What Minecraft Java reports

**Decision**: replies over RCON (`list uuids`, `banlist`, `ban`, `pardon`, `kick`, `tell`, `say`), and events from the console output (`joined the game`, `left the game`, `<name> text`), which the agent already tails from `logPath`.

**Rationale**: the Source RCON protocol never pushes anything (*code*: `agent/internal/rcon/rcon.go`). The spec counts console output as part of the game connection. Vanilla has no timed ban, so the program lifts these (FR-030). Lines are matched after the `[HH:MM:SS] [Server thread/INFO]:` prefix, so a chat text cannot fake a join.

**Alternatives considered**: the Minecraft management protocol of recent versions: not in every version the module offers. Reading `usercache.json`: files are out of bounds for an addon.

## R3. One shared game connection

**Decision**: the agent stays the only holder of the RCON connection and gets a small **game link** interface: `read` (a reply shared by everyone who asks for the same command within its maximum age), `exec` (rate limited) and `events` (one numbered stream with a ring of the last 1,000 events). WebSocket RCON gets one continuous read loop that hands replies to their caller and everything else to the stream. The loop runs only while someone listens to the stream.

**Rationale**: *code*: `agent/internal/rcon/websocket.go` throws away pushed messages while it waits for a reply and does not read when idle, so chat and joins are lost today. One place for caching and limits satisfies FR-022, FR-028 and SC-004 whoever asks.

**Alternatives considered**: a second RCON connection for the program: needs the password outside the agent and doubles the load; Minecraft has no push anyway. Polling `chat.tail`: more commands, and later than 5 seconds under load.

## R4. How the program's sandbox is built

**Decision**: per server and addon, up to three pods beside the game pod, in the same namespace:

1. **program**: the addon's program. It can open connections to the gate and the database only.
2. **database**: PostgreSQL. It accepts the program only and can open no connection.
3. **gate**: Gameplane's own component. It is the sidecar of FR-057 and also the program's only way to the game and to trusted domains.

The program has no name lookup, no service account token, no node access, a read-only root filesystem, no privileges, and fixed memory, processor and process limits. Service addresses are handed to it as host entries.

**Rationale**: containers of one pod share one network, so a sidecar *inside* the program's pod would force the pod's network rules open for the sidecar's outside calls, and the program could use the same opening. A separate pod keeps the maintainer's rule literal: the database reaches only the addon, the program reaches only the gate and the database. The gate still behaves like a sidecar: it serves one addon on one server (FR-057).

**Alternatives considered**: all containers in one pod with iptables rules per user ID: needs a privileged init container. gVisor or Kata: not present on most clusters; can be used through a runtime class later. WebAssembly inside Gameplane: smaller and very tight, but it is not "its own program" with a database, and authors could not use normal languages.

## R5. Network rules in the games namespace

**Decision**: the addon controller owns the NetworkPolicies of the three pods. The chart's rule that allows DNS for every pod in the games namespace excludes pods labelled `gameplane.local/addon-part: program|database`. Before a program starts, the operator checks that no other NetworkPolicy in the namespace selects these pods; if one does, the addon stays off with the reason `ForeignNetworkPolicy`.

**Rationale**: NetworkPolicies only ever add permissions, so one broad rule would undo the sandbox. *Code*: `charts/gameplane/templates/networkpolicies.yaml` allows DNS with an empty pod selector. The label exclusion is what sentinel isolation already does.

**Alternatives considered**: a separate namespace for addons: owner references do not cross namespaces, and tenant installs with several namespaces would need several more.

## R6. Proving that the sandbox is enforced

**Decision**: an init container of Gameplane's own image runs before the program and before the database on every start. The gate listens on two canary ports: one that only the program's *outgoing* rules block, one that only the gate's *incoming* rules block. The check passes when the gate's real port answers (program pod only) and both canaries stay closed three times in a row over 5 seconds. It retries for 60 seconds and then fails, and the operator reports `SandboxNotEnforced`.

**Rationale**: Kubernetes accepts NetworkPolicies on clusters that ignore them, without any error, so nothing but an attempt tells the difference. Some network plugins enforce only one direction, and some apply rules a few seconds late; two canaries and the retry cover both. FR-048 asks for exactly this fail-closed behaviour.

**Alternatives considered**: a list of known network plugins: wrong as soon as someone changes a setting. One check per cluster: misses a node whose plugin is broken.

## R7. Outside calls and secrets

**Decision**: the program calls `POST /v1/outbound/{service}` on the gate. A *service* is declared in the addon: domain, purpose, methods, path prefix, and optionally which secret goes where (header, query value or whole address). The gate makes the HTTPS call itself. There is no proxy mode.

Checks: the domain is declared, approved on this server and on the admin's trusted list; exact host name; port 443; public address only, checked at connect time (`netguard.IsPublic`); redirects are never followed; 30 calls a minute, 64 KB out, 1 MB in, 10 seconds.

A service whose address is itself a secret returns only the status code. For the others, the secret is blanked if it appears in the answer.

**Rationale**: a proxy that passes encrypted traffic through could not limit content or see where it goes beyond a name the client claims. Status only matters: Discord answers a `GET` on a webhook with the webhook's own token, so a hostile program could read the secret back.

Default trusted domains: `discord.com` and `api.steampowered.com`.

**Alternatives considered**: DNS-based rules of Cilium or Calico: not portable. Sending alerts only through Gameplane's notification channels: the maintainer asked for direct trusted domains (OD-3); the channels stay available as a second way.

## R8. Database

**Decision**: the official `postgres` image, pinned by digest, one instance per server and addon that declares a database, on its own volume (default 1 GiB). TLS only, and the program signs in with its client certificate, so there is no password. The program is a normal database user, not a superuser. A small Gameplane container in the database pod measures the size: at 90% the program is told to drop its oldest history, at 100% the database is stopped with the reason `StorageFull` until the limit is raised or the data deleted.

Memory: 160 MiB for the database, 96 MiB for the program, together the 256 MB of SC-009. The gate adds 48 MiB, which FR-004 lists separately.

**Rationale**: the maintainer wants the database "on the side", reachable only by the addon, so an embedded file database does not fit. Volume sizes are not enforced by every storage class (k3s' local path is one), so Gameplane measures by itself (FR-033).

**Alternatives considered**: SQLite inside the program: lighter, but it is not a separate database. One shared PostgreSQL per cluster: breaks "each server and addon has its own".

## R9. Who may talk to whom, and with which identity

**Decision**:

- Panel to gate: the API's existing client certificate; the gate's server certificate is signed by the agent CA, as backup workers do today.
- Gate, program, database: a private CA per server addon. The operator issues all certificates at once and discards the CA key.
- Gate to agent: a certificate of that private CA. The operator adds the CA certificate to the server's existing agent TLS Secret under a new key, `addon-ca.crt`. The agent allows such a client only `/addon/v1/*`.

**Rationale**: *code*: today the agent gives full access to every certificate of its client CA, so a gate must not get one of those. A separate CA fails closed on an older agent, which does not read the new key. Adding a key to an existing Secret changes no pod template, so turning an addon on restarts nothing (FR-003). mTLS everywhere follows the project's no-plain-HTTP rule.

**Alternatives considered**: a new port on the agent: changes the pod template of every server and restarts it.

## R10. Where state lives

**Decision**: a new CRD `ServerAddon`, one object per server and addon, owned by the GameServer. It holds on/off, approvals, settings, rules and schedules. History, player notes, bans and the execution log live in the addon's database. The addon's description and component code are stored by the operator in ConfigMaps owned by the GameTemplate.

**Rationale**: a separate object and controller keep a broken addon away from the game server's reconcile loop (FR-040). Rules in the object let the API check rights when they are saved (FR-029), follow a clone, and survive the deletion of the addon's data. The validation budget of the GameTemplate CRD is nearly used up (specs 046 and 050).

**Alternatives considered**: fields on GameServer: couples both loops and grows a large object. The panel's database: the operator, also a remote one, could not read it.

## R11. Shipping an addon in the module

**Decision**: new bundle layers `addons/<id>/addon.yaml`, `addons/<id>/components/<name>.js`, `addons/<id>/samples/<source>.json`. Texts go into the module's existing `locales/` files. A program is an image reference with a digest inside `addon.yaml`; it follows `operator.allowedImageRegistries`. Limits: 256 KiB per `addon.yaml`, 700 KiB per component, 2 MiB of addon files per module.

An addon follows the installed module version, not the game server's pinned template revision, because it never needs a game restart. New abilities wait for approval (FR-039).

**Rationale**: the bundle is already verified and pinned as a whole (FR-001, FR-050). Unknown layers are read and ignored by older versions within the bundle's total size (*code*: `bundlefetch/oci/client.go`), so the module keeps working there; `gp-module` checks the total against that older limit.

**Alternatives considered**: a second artifact per addon: a second thing to sign, pin and mirror.

## R12. Reading replies and recognising events

**Decision**: a new shared Go module `addonpkg/` holds the addon format, its validation, the reply parsers (`json` with field paths, `regex` with named groups), the event matchers and the rule format. Agent, API, operator, gate, ready-made program and `gp-module` use the same code. Field types: `string`, `number`, `bool`, `time`, `duration`, `playerId`, `playerName`, `ip`.

**Rationale**: the author's offline check must accept exactly what runs. Go regular expressions run in linear time, so a pattern of an addon or a user cannot hang anything.

**Alternatives considered**: JavaScript snippets for parsing: author code in the panel, which OD-2 rules out.

## R13. Actions and who executes them

**Decision**: an action is either a `command` (rendered with `gameaction`, sent by the API through the agent, works without a program) or `program` (passed to the program, which sends commands through the gate). After a `command` action succeeds, the API tells the program who did what, so the history is complete.

On Rust a timed ban is a plain `command`, because the game ends it by itself. On Minecraft it is a `program` action. FR-054's warning therefore lists bans only for games of the second kind.

Rights (FR-035): each action declares what it corresponds to today. `kick`, `ban`, `mute` and other moderation, and anything like today's module actions, need `servers:write`; actions marked `console` need `servers:console`. An action without a mark counts as `console`.

**Rationale**: moderation keeps working while the program is down, and uses the same guard as today (FR-019).

## R14. Collecting from the program

**Decision**: the API keeps one long poll per running addon to the gate's **journal**: commands the program sent, alerts, outside contacts, limit hits. Entries are numbered; the API stores its position in its database and writes audit rows, notifications and contact rows from them. The gate refuses new commands when 10,000 entries wait uncollected.

**Rationale**: the panel starts every exchange (FR-052), and the record comes from Gameplane's own component, so a hostile program cannot leave a command out (FR-037). Alerts arrive within a second or two.

**Limit accepted**: the journal is a file in the gate pod. If the node dies, entries of the last seconds can be lost.

**Alternatives considered**: the gate posting to the API: a new way into the panel from the games namespace.

## R15. Custom components in the browser

**Decision**: an iframe with `sandbox="allow-scripts"` that loads a page the API generates: Gameplane's small bootstrap, then the component. The page's own policy blocks every network request, form, nested frame and worker, and turns on Trusted Types. The bootstrap removes WebRTC before the component's code runs. Data and actions go through a message channel (see [frame-bridge.md](contracts/frame-bridge.md)). In a browser without Trusted Types the component is not loaded and its place says so.

Every action a custom component asks for is confirmed in a dialog drawn by the panel, outside the frame.

**Rationale**:

- *Code*: the dashboard's policy only allows inline scripts by hash and `srcdoc` frames inherit it, so the frame needs its own address. The dashboard is sent with `Cross-Origin-Embedder-Policy: credentialless`, so the frame page must send an embedder policy too.
- The dashboard's `frame-src` (from `default-src 'self'`) stops the frame from navigating itself to an outside address with data in the link.
- No browser ships the policy that blocks WebRTC, a known way around `connect-src`. Removing the WebRTC objects is not enough alone: a nested `srcdoc` frame would bring fresh ones, and Trusted Types closes that way. The hostile component test runs in Chromium, Firefox and WebKit to prove it.
- The confirmation keeps a hostile component from using the rights of an admin who only opened the page.

**Alternatives considered**: a web worker: no drawing surface with input. A separate domain for components: most self-hosted panels have one host name.

## R16. The live map

**Decision**: the addon has an action "Render map" (`world.rendermap`) and a data source of kind `panel.file` with the exact pattern `map_<worldsize>_<seed>.png`. The panel reads the file as the viewing user and passes the image to the frame. Without the right to read files, or before the map was rendered, the map shows a grid. Positions come from `playerlistpos --json` every 5 seconds while someone watches.

**Rationale**: FR-018 lets *screens* show data Gameplane already has; the program never gets the file. No third-party map service is needed.

**Alternatives considered**: RustMaps: needs a key and another trusted domain.

## R17. Rendering screens

**Decision**: screens are data (`addon.yaml`), rendered by one React renderer with a fixed set of components in `web/src/components/addons/`. Live values reach the browser over one WebSocket per open addon. Charts reuse the dashboard's own chart code; no new chart library.

**Rationale**: FR-009 (later design changes reach addons without an update) and FR-010 (no author code).

## R18. Admin policy on every cluster

**Decision**: the panel database holds the policy: blocked addons, the three "block all" switches, trusted domains, retention. The API writes it to a ConfigMap `gameplane-addon-policy` in the control-plane namespace of every cluster; the operator there enforces it and the gate reads the result. Missing or unreadable means: no programs, no outside calls. The settings page shows clusters that have not taken the current policy yet.

**Rationale**: the pattern of `gameplane-security-settings` from spec 030.

## R19. Standalone panel

**Decision**: nothing special. Correct the spec: on a standalone panel every game server lives on a registered cluster with its own operator, so programs run there like anywhere else.

**Rationale**: `docs/standalone-panel.md`: standalone means the *panel* runs without a cluster. The first version of FR-046 assumed that its servers could not run extra programs, which was wrong.

## R20. Commands with an unknown result

**Decision**: a command that was sent but got no answer is reported as `unknown` and never repeated, by people, rules or the program. Each action carries an ID, and the agent refuses an ID it has already seen in the last 10 minutes.

**Rationale**: the spec's edge case. Sending "give item" twice is worse than saying "unknown".

## Sources

- Facepunch web client, `gh-pages` branch: <https://github.com/Facepunch/webrcon/tree/gh-pages> (`js/rconService.js`, `js/chat.js`, `js/playerInfo.js`)
- `playerlist` fields in another client: <https://pkg.go.dev/github.com/diametric/rustcon/webrcon>
- WebRTC and content policies: <https://bugzilla.mozilla.org/show_bug.cgi?id=1783489>
- NetworkPolicies without enforcement give no error: <https://clickhouse.com/docs/products/kubernetes-operator/guides/network-policies>
- Sandboxed frames: <https://html.spec.whatwg.org/dev/iframe-embed-object.html>
