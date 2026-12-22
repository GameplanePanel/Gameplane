# Open decisions: module addons (spec 054)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

Settled by the maintainer's own words on 2026-12-22 (not by a card): each module adds its own extension; addons live in an addons part of the panel, per server; screens are built from shared components that follow Gameplane's design; an addon can bring its own component when nothing fits.

## OD-1: How do an addon's own custom components run in the dashboard? (SETTLED: A, maintainer 2026-12-22)

- A. In a sandboxed frame: isolated, given Gameplane's styles, and limited to what the addon declared. Shared components stay native. (Recommended: modules can come from any source an admin adds, and spec 044 OD-3 already chose this for app plugins.)
- B. Trusted, in the page. Blends in perfectly, but a bad or hacked module could act as any admin who opens the page. Picking B amends FR-014, FR-015, SC-007 and User Story 5.
- C. Official modules trusted in the page, all others in a frame. Two ways to build, test and secure. Amends the same items as B.

**Settled (maintainer picked "Sandboxed frame" on the decision card, 2026-12-22):** custom components run isolated in a sandboxed frame; shared components stay native.

## OD-2: What does an addon's round-the-clock work (rules, schedules, history)? (SETTLED: B with a strict sandbox, maintainer 2026-12-22)

- A. Gameplane itself. The module only describes rules, schedules and history; no module code runs outside the browser. (Recommended: covers what rcon.io lists and most of RustAdmin, every game benefits, and there is no third-party program to secure.)
- B. A small program shipped by the addon, running beside the server. Any feature is possible, at the cost of more memory per server and more security work. Picking B amends FR-024 and the out-of-scope list, and adds requirements on limits, network access and updates of that program.
- C. A now, with addon programs as a separate later spec.

**Settled (maintainer picked "Addon's own program" on the decision card, 2026-12-22, and wrote):** "fully sandboxed without any access to anything else than the rcon/protocol of the app. if it need a db it will live on the side with the same restriction db is only addons reachable and db can only reach addons nothing else".

How the spec applies it, where the words leave room:

- Screens still need the program's data, so the panel contacts the program; the program never contacts the panel (FR-052).
- Outside services: replaced by OD-3.
- "The rcon/protocol of the app" includes the console output of the game, because some games (Minecraft) report chat and joins only there. Files stay out of reach.
- The program uses the game connection without being given the password (FR-021).
- Gameplane offers a ready-made program so that each author does not have to write one; it gets no extra access (FR-049).

## OD-3: Can an addon's program contact outside services? (SETTLED, maintainer 2026-12-22)

OD-2 first left the program with no way out. The maintainer then wrote: "add domain based whitelist for "Trusted" third party like discord or steam could be used for data exfill but it is still limited. if it need secret it goes trough a sidecar managed by the panel with a simple api".

**Settled:** a list of trusted domains opens the sandbox for those domains only (FR-055, FR-056), and secrets stay in a sidecar managed by the panel (FR-057). The remaining risk, an addon sending data to a trusted domain, is known and accepted.

How the spec applies it, where the words leave room:

- Panel admins keep the list; it starts with Discord and Steam. An addon must also declare each domain, and it is accepted per server.
- A Discord webhook address is itself a secret, so Discord webhook calls always go through the sidecar.
- The database and custom components stay without outside access.

## Planning notes (2026-12-22, no decision open)

- FR-046 corrected: the servers of a standalone panel live on registered clusters with their own operator, so programs run there too (research R19).
- Checked on a real Rust server: it has no command for a chat message to one player. Greetings and warnings on Rust go to everyone; the rule editor offers a private message only for games that have one (research R1).
- What Rust sends when players join, leave, chat in a team or die has to be recorded with a real player before the Rust screens are designed. A row that turns out impossible goes back to the maintainer (FR-041).
