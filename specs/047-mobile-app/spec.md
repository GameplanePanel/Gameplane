# Feature Specification: Android and iOS app

**Feature Branch**: `spec-047/mobile-app`

**Created**: 2026-11-29

**Status**: Planned (OD-1 to OD-5 settled; planning raised OD-6 and OD-7, settled, and OD-8, open; see `OPEN-DECISIONS.md`). Not v1 scope: written now, built after v1 unless valgul says otherwise.

**Input**: User description: "An android and IOS app using direc gpu render to electron or other web tech. it need to be native to both with a single source code. it will talk directly to the app and nver go trought the official front end."

## Background

Today the only client for a person is the web dashboard (`web/`). It works on a phone browser, but it is a website: no home-screen app, no alerts when the browser is closed, a sign-in that expires with the browser session, and a console and file views made for a wide screen.

This feature adds a Gameplane app for Android and iOS:

- **One source, two platforms.** The app is written once and built for both Android and iOS. It is a real app on each platform, not the website in a wrapper.
- **Drawn directly, no web technology (OD-1, settled).** "Direct GPU render to Electron or other web tech" means direct GPU rendering in preference to Electron or other web technology: the app draws its own screens through the device's graphics hardware and contains no embedded browser.
- **Talks to Gameplane directly.** The app speaks to the Gameplane API of the user's own panel and never loads, embeds or passes through the web dashboard. A panel whose dashboard is unreachable but whose API answers still works in the app.

The API stays the only authority: the app is a second client next to the dashboard, with the same accounts, roles, audit trail and rate limits. Nothing a user cannot do in the dashboard becomes possible in the app.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Connect the app to my panel (Priority: P1)

A user installs the app, enters the address of their Gameplane panel and signs in with the same account they use in the dashboard (password, or single sign-on when the panel offers it). The app remembers the panel and stays signed in on that device until the user signs out or the device is revoked.

**Why this priority**: Nothing else works before the app is connected, and the sign-in must not depend on the dashboard.

**Independent Test**: On a fresh install, add a panel by address, sign in with a local account and then with a single sign-on account, close and reopen the app, and see the server list without signing in again.

**Acceptance Scenarios**:

1. **Given** a reachable panel, **When** the user enters its address and valid credentials, **Then** the app shows that user's servers and the device appears in the user's list of signed-in devices.
2. **Given** a panel with single sign-on, **When** the user chooses it, **Then** the sign-in happens in the device's secure sign-in sheet and returns to the app signed in, with the role the panel gives that account.
3. **Given** wrong credentials, an unknown account or a disabled sign-in method, **When** the user tries to sign in, **Then** the app shows only "invalid credentials" and the panel's sign-in rate limits apply as in the dashboard.
4. **Given** an address that is not a Gameplane panel, is unreachable, or presents a certificate the device does not trust, **When** the user adds it, **Then** the app says which of the three it is and stores nothing.
5. **Given** a signed-in device, **When** the user or an admin revokes it, resets the password, or deletes the account, **Then** the app is signed out at its next request and shows the sign-in screen.
6. **Given** a panel version the app cannot work with, **When** the user connects, **Then** the app says whether the app or the panel needs updating and does not show partial data.

---

### User Story 2 - See and control my servers from my phone (Priority: P1)

A server owner opens the app and sees their servers with live state (running, stopped, sleeping, starting, failed), players online and resource use. They open one server and start, stop or restart it.

**Why this priority**: Checking on a server and restarting it away from a computer is the main reason to want an app.

**Independent Test**: With one running and one stopped server, open the app, see both states, stop the running one and start the stopped one, and see the states change without refreshing by hand.

**Acceptance Scenarios**:

1. **Given** a signed-in user, **When** the server list opens, **Then** it shows exactly the servers that user may see, across all clusters of the panel, with the same state the dashboard shows.
2. **Given** an open server, **When** its state, player count or resource use changes, **Then** the app shows the change within 10 seconds while the screen is open.
3. **Given** a user allowed to control a server, **When** they tap start, stop or restart, **Then** the action runs, the audit trail records it under their account, and the app shows progress until the new state is reached or the failure reason.
4. **Given** a user with read-only access, **When** they open a server, **Then** control actions are not offered.
5. **Given** a failed server, **When** the user opens it, **Then** the app shows the same failure reason the dashboard shows.

---

### User Story 3 - Read the console and send commands (Priority: P2)

A server owner opens the console of a running server on the phone, reads the live output, scrolls back, and sends a command such as `say Restarting in 5 minutes`.

**Why this priority**: After start and stop, the console is the most used tool, and the phone keyboard and narrow screen need a console made for them.

**Independent Test**: Open the console of a running server, see new lines arrive live, send a command and see its output.

**Acceptance Scenarios**:

1. **Given** a running server and a user allowed to use its console, **When** the console opens, **Then** recent output is shown and new lines arrive live.
2. **Given** an open console, **When** the user sends a command, **Then** it runs on the server with the same input checks as the dashboard and the output appears.
3. **Given** the app goes to the background or the network drops, **When** the user returns, **Then** the console reconnects by itself and says that lines may have been missed.
4. **Given** a user without console access, **When** they open the server, **Then** the console is not offered.

---

### User Story 4 - Know when something goes wrong (Priority: P2)

A server owner is told on the phone when one of their servers fails, comes back, or a backup fails, without having the app open. Alerts come from an alert relay that is part of the Gameplane install and is off until the admin turns it on (OD-3, settled). On an iPhone, alerts reach a closed app only when the admin gave the relay their own Apple push key and signed the app for their users; otherwise iPhones get alerts while the app is open (OD-5, settled).

**Why this priority**: An alert is what a website cannot give. It needs the admin to turn the relay on, so it follows the core screens.

**Independent Test**: With alerts on, make a server fail while the app is closed and see an alert on the phone that opens that server.

**Acceptance Scenarios**:

1. **Given** the relay turned on by the admin and alerts turned on for a device, **When** a server the user may see fails or recovers, or one of its backups fails, **Then** the phone shows an alert within 2 minutes.
2. **Given** an alert, **When** the user taps it, **Then** the app opens on that server.
3. **Given** a locked phone, **When** an alert is shown, **Then** it names the server and the event and nothing else from the panel.
4. **Given** a user who turned alerts off, signed out, or lost access to a server, **When** an event happens, **Then** that device gets no alert for it.
5. **Given** an install whose admin has not turned the relay on, **When** a user opens the alert settings in the app, **Then** the app says alerts are not available on this panel and nothing is sent anywhere.
6. **Given** an iPhone on an install without an admin Apple key, **When** the user turns alerts on, **Then** the app says alerts arrive only while it is open, and they do.
7. **Given** an install whose admin set their own Apple push key and an iPhone running the app signed by that admin, **When** a server fails while the app is closed, **Then** the iPhone shows the alert within 2 minutes.

---

### User Story 5 - Everyday upkeep (Priority: P3)

A server owner uses the phone for the smaller jobs: see who is online and kick or ban a player, read recent logs, start a backup and see past ones. (OD-2, settled: these are in the first release; mods, modpacks, files, schedules and restore are not.)

**Why this priority**: Useful, but each one already works in the dashboard and none blocks the core use.

**Independent Test**: For each job in scope, do it in the app and see the same result in the dashboard.

**Acceptance Scenarios**:

1. **Given** a job in scope and a user allowed to do it, **When** they do it in the app, **Then** the result and the audit record are the same as from the dashboard.
2. **Given** a job that is not in the app, **When** the user looks for it, **Then** the app says it is done in the dashboard and never opens the dashboard inside the app.

---

### User Story 6 - More than one panel (Priority: P3)

A user who helps run two communities adds both panels to the app and switches between them.

**Why this priority**: Common for the people most likely to install an app, cheap once sign-in is per panel.

**Independent Test**: Add two panels with different accounts, switch between them, sign out of one and see the other still signed in.

**Acceptance Scenarios**:

1. **Given** two added panels, **When** the user switches, **Then** each shows only its own servers under its own account.
2. **Given** two added panels, **When** the user signs out of or removes one, **Then** the other is untouched and nothing of the removed panel stays on the device.

---

### User Story 7 - Server status on the home screen (Priority: P2)

A server owner adds a Gameplane widget to the phone's home screen and picks what it shows: one server (state, players online) or a short list of their servers. They see at a glance whether everything is up without opening the app; tapping the widget opens that server in the app.

**Why this priority**: Asked for by valgul on 2026-11-29. A glance at the home screen is the fastest way to answer "is my server up", and it is something a website cannot offer.

**Independent Test**: Add a one-server widget and a list widget, stop the server from the dashboard, and see both widgets show it stopped at their next refresh; tap the widget and land on that server in the app.

**Acceptance Scenarios**:

1. **Given** a signed-in app, **When** the user adds a widget, **Then** they can choose the panel and the server (or "my servers") it shows, in the sizes each platform offers.
2. **Given** a widget on the home screen, **When** the server's state or player count changes, **Then** the widget shows the change at its next refresh and always shows how old its data is.
3. **Given** a widget, **When** the user taps it, **Then** the app opens on that server (or on the server list for a list widget).
4. **Given** the user signed out, the device was revoked, or the user lost access to the server, **When** the widget next refreshes, **Then** it shows no server data, only "sign in" or "no access".
5. **Given** the panel cannot be reached, **When** the widget refreshes, **Then** it keeps the last known state, marked with its age and "cannot reach the panel".
6. **Given** the app requires the phone's unlock to open (FR-012), **When** the user adds a widget, **Then** the app says the widget shows server names and state without unlocking, and the user confirms.

### Edge Cases

- A widget for a server that was deleted or renamed: it says the server is gone and offers to pick another; it never shows another server in its place.
- Several widgets for several panels on one home screen: each uses its own panel and account.
- The platform limits how often a widget may refresh: the widget never claims to be live and shows the time of its data.

- The panel is only reachable on a private network or VPN: the app works whenever the device can reach the address and says "cannot reach the panel" otherwise; it never asks for a public address.
- The panel uses a certificate from a private authority: the app trusts what the device trusts and does not offer a "trust anyway" switch.
- The panel sits behind a proxy that replaces error pages: the app tells a Gameplane error from a proxy error and shows "the panel is not answering" for the second.
- No network: the app shows the last known server list marked with its age, and offers no action that needs the panel.
- The user's role changes while signed in: the next request shows the new rights; actions no longer allowed disappear.
- The same account is signed in on several phones and in the dashboard: each is its own entry and can be revoked alone.
- A lost phone: the user or an admin revokes the device from the dashboard; no secret that still works stays on the phone after that.
- An action is tapped twice or the answer is lost on a bad connection: start, stop and restart are safe to repeat and never run twice in a row by mistake.
- A panel upgraded past what the installed app knows: the app keeps working for what it understands and names what needs an app update.
- A multi-cluster panel with one cluster unreachable: servers of the other clusters still show; the unreachable cluster is named.
- The phone is in a language the panel offers: the app uses it; otherwise it uses the panel's default language.
- Large text, screen reader and dark mode settings of the phone are honoured.
- An iPhone user installs the GitHub build signed with their own Apple account: the app works for as long as that signature is valid and says clearly when it is about to expire; the panel sign-in survives a re-install.

## Requirements *(mandatory)*

### Functional Requirements

**The app itself**

- **FR-001**: The app MUST run on Android and iOS phones and tablets from one shared source: every screen and every rule is written once. The one exception is the layout of home-screen widgets, which each platform draws itself and which is therefore written once per platform; the data, access checks and refresh behind them are shared (OD-7).
- **FR-002**: The app MUST draw its own interface and MUST NOT contain an embedded browser or show any Gameplane screen as a web page (OD-1).
- **FR-003**: The app MUST get all data and do all actions through the Gameplane API of the panel the user added. It MUST NOT load, embed, scrape or depend on the web dashboard, and MUST work when only the API is reachable.
- **FR-004**: The app MUST NOT send panel addresses, account names, server names or any panel data to anyone but the user's own panel, except, when the admin set up iOS closed-app alerts, the wake message that install sends to Apple with the admin's own key (FR-037).

**Connect and sign in**

- **FR-005**: Users MUST be able to add a panel by its address and sign in with every sign-in method the panel offers to the dashboard (local password and single sign-on).
- **FR-006**: Before sign-in the app MUST show nothing about the panel beyond what the dashboard's sign-in page shows: no cluster names, versions, server counts or account-existence hints; failures read "invalid credentials".
- **FR-007**: Each signed-in device MUST have its own sign-in that is separate from dashboard sessions, is kept in the device's protected storage, lasts until signed out or revoked, and can be named, listed and revoked by the user in the dashboard and by an admin.
- **FR-008**: A password reset, account deletion or admin sign-out of an account MUST end that account's app sign-ins the same way it ends dashboard sessions.
- **FR-009**: Sign-in attempts from the app MUST count against the same rate limits as dashboard sign-ins.
- **FR-010**: Users MUST be able to add several panels, switch between them, and remove one together with everything stored for it on the device.
- **FR-011**: The app MUST check on connect that it and the panel can work together and say which one to update when they cannot.
- **FR-012**: Users MUST be able to require the phone's own unlock (fingerprint, face or code) to open the app.

**Servers**

- **FR-013**: The app MUST list the servers the user may see, across all clusters of the panel, with state, players online and resource use, and let the user search and filter them.
- **FR-014**: The app MUST show one server's state, address to join, failure reason and recent events, kept current while open.
- **FR-015**: Users with the right MUST be able to start, stop and restart a server; the app MUST offer only what the user's role allows and the panel MUST refuse the rest regardless of what the app offers.
- **FR-016**: Users with the right MUST be able to read a server's live console and send commands, with the same input checks as the dashboard.
- **FR-017**: Every action from the app MUST appear in the audit trail under the user's account, marked as coming from the app.
- **FR-018**: In the first release, users with the matching right MUST also be able to: read a server's recent logs; see the players online and kick or ban a player; start a backup and see the server's past backups with their outcome (OD-2). Creating servers, file management, mods, modpacks, schedules and backup restore are not in the first release.
- **FR-019**: For anything not in the app, the app MUST say it is done in the dashboard; it MUST NOT open the dashboard inside the app.

**Alerts**

- **FR-020**: The Gameplane install MUST include an alert relay that the admin can turn on at install or upgrade time and that is off by default. When it is on, alerts for the app come from that relay; when it is off, the install sends no app alerts and contacts no alert service (OD-3).
- **FR-035**: The app MUST learn from the panel whether alerts are available and register the device with that panel's relay only when the user turns alerts on; signing out, revoking the device or turning alerts off MUST remove the registration.
- **FR-036**: On Android, alerts MUST reach a closed app from the install's own relay without any service run by the Gameplane project.
- **FR-037**: On iOS, the app MUST show alerts while it is open on every install with the relay on. Alerts to a closed app on iOS MUST work when, and only when, the admin has given the relay their own Apple push key and the user runs a copy of the app signed by that admin's Apple developer account; the project runs no service and holds no Apple key for this (OD-5).
- **FR-040**: The admin's Apple push key MUST be kept like other install secrets: set by the admin, never readable back through the dashboard or API (only "set" or "not set"), and used only to wake that install's own devices.
- **FR-041**: The iOS app MUST tell the user plainly which of the two cases applies on this device ("alerts while the app is open" or "alerts also when closed") and never offer a closed-app alert switch that cannot work.
- **FR-042**: The project's documentation MUST explain how an admin sets up closed-app alerts for iOS: what Apple account is needed, how to sign the app for their users, and how to give the key to the relay.
- **FR-021**: When alerts exist, users MUST be able to turn them on and off per device and per kind of event, and a device MUST only get alerts for servers its user may see at the time of the event.
- **FR-022**: An alert MUST carry no more than the server's name and the event.

**Widgets**

- **FR-029**: The app MUST offer home-screen widgets on both Android and iOS that the user can add, configure and remove: at least one showing a single chosen server (state, players online) and one showing a list of the user's servers with their state.
- **FR-030**: A widget MUST get its data from the panel's API with the device's own sign-in, show only what that user may see at the time of the refresh, and stop showing server data once the device is signed out or revoked.
- **FR-031**: A widget MUST refresh by itself and MUST always show the age of its data. On Android it refreshes at least every 30 minutes while the panel is reachable. On iOS the system decides when a widget may refresh: the app asks for a refresh every 30 minutes and the widget refreshes when iOS grants it (plan research R3). On both, the widget also refreshes when the app is opened.
- **FR-032**: Tapping a widget MUST open the app on the server it shows (or the server list).
- **FR-033**: Widgets MUST only display: no start, stop, restart or other action runs from a widget (see Assumptions).
- **FR-034**: Widgets MUST follow the phone's light or dark setting, the app's language and the accessibility rules of FR-025.

**Fit with the rest of Gameplane**

- **FR-023**: The app MUST use the panel's language packs and offer the same languages as the dashboard.
- **FR-024**: The app MUST follow the phone's light or dark setting and the user's accent colours from their panel preferences. Custom style sheets and marketplace themes that rely on them do not apply to the app.
- **FR-025**: The app MUST meet the platform accessibility basics: screen reader labels on every control, large-text support, and sufficient contrast.
- **FR-026**: The feature MUST NOT add or change roles or permissions (owned by spec 039); the app uses the rights that exist.
- **FR-027**: The dashboard and existing API clients MUST keep working unchanged; anything added to the API for the app is additive.
- **FR-028**: The Android app MUST be published as a signed package on the project's GitHub releases and on F-Droid. The iOS app MUST be published as a build on the project's GitHub releases and nowhere else: no App Store listing and no TestFlight (OD-4).
- **FR-038**: The Android build MUST meet F-Droid's inclusion rules: built from source only, with no closed-source parts and no dependence on Google services.
- **FR-039**: The project's documentation MUST explain how to install the iOS build from GitHub on one's own device, including that the user signs it with their own Apple account and what that account allows.

### Key Entities

- **Panel connection**: a panel the user added to the app: its address, the account signed in, and the last known data. Lives on the device only.
- **Device sign-in**: one phone or tablet signed in to one account on one panel: a name, when it was created and last used, and whether alerts are on. Listed and revocable in the dashboard.
- **Widget**: one home-screen widget on one device: the panel and the server (or "my servers") it shows, and the last data it fetched with its time. Lives on the device only.
- **Alert preference**: per device, which kinds of event the user wants to be told about.
- **Alert**: one event (server failed, server recovered, backup failed) for one server, addressed to the devices of users who may see that server.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A new user goes from opening the app for the first time to seeing their server list in under 2 minutes, knowing only the panel address and their account.
- **SC-002**: A signed-in user restarts a server in under 15 seconds from opening the app.
- **SC-003**: The server list appears in under 2 seconds on a normal mobile connection, and scrolling and screen changes stay smooth on a five-year-old mid-range phone.
- **SC-004**: Every screen and feature exists on both Android and iOS in every release; no feature ships on one platform only. The one exception is alerts to a closed app, which on iOS need the admin setup of FR-037.
- **SC-005**: With the web dashboard switched off and the API reachable, every feature of the app still works.
- **SC-006**: A revoked device can do nothing on the panel within 1 minute of revocation.
- **SC-007**: On an install with the relay on, 95% of server-failure alerts reach the phone within 2 minutes.
- **SC-008**: Every action the app can perform is refused by the panel for a user without the matching right, proven for each action.
- **SC-010**: A user adds a widget for one of their servers in under 1 minute, and a change of that server's state shows on the widget without opening the app: within 30 minutes on Android, and at the next refresh iOS grants on iPhone.
- **SC-009**: The dashboard behaves the same before and after the feature for a user who never installs the app.

## Assumptions

- "Direct GPU render to Electron or other web tech" means direct rendering is chosen in preference to web technology (OD-1, settled by valgul 2026-11-29). The spec names no toolkit; planning picks one that meets FR-001 and FR-002.
- "The app" in "talk directly to the app" is the Gameplane API; "the official front end" is the web dashboard in `web/`.
- The app is for people who already have an account on a Gameplane panel. It is not a player app, has no public server browser and creates no accounts.
- Admin work (users, roles, clusters, settings, module and theme sources, DNS, storage) stays in the dashboard in the first release (OD-2).
- Creating a server, file management, mods, modpacks, schedules and backup restore stay in the dashboard in the first release (OD-2, settled by valgul 2026-11-29).
- The panel must be reachable from the phone by the user's own means (public address, VPN, tunnel). The project runs no relay for panel traffic.
- Widgets are in the first release and are display-only. Control buttons on a widget (start, stop, restart) are left out because a widget is reachable without opening the app; they can be added later if valgul asks. Lock-screen widgets and watch complications are out of scope.
- Phones and tablets only; watch, TV, car and desktop builds are out of scope.
- iOS has no public store listing (OD-4): an iPhone user installs the GitHub build by signing it with their own Apple account. With a free Apple account the signature must be renewed every 7 days and Apple does not allow push alerts at all; a paid Apple developer account lifts both limits. The project cannot change these Apple rules.
- The app supports the two most recent major versions of each platform at release time.
- The app's screens are designed before they are built, in their own design file with an export in git, under the same design-first rule as the dashboard; planning says where the file lives.
- The app lives in its own repository under GameplanePanel (planning confirms), is open source under the project licence, and has automated end-to-end coverage against a real panel like every other feature.
- The app shows no advertising, has no analytics of its own, and takes no part in the panel's usage telemetry.
- Depends on spec 039 (per-server access) only in that the app shows whatever rights the panel reports; it does not wait for 039.
