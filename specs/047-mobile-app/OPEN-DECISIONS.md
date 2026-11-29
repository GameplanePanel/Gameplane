# Open decisions: spec 047 Android and iOS app

Only a decision valgul answers is written here as settled. OD-1 to OD-4 were raised on 2026-11-29 with the first spec draft and asked as decision cards. OD-1 to OD-3 are settled. OD-3's answer raised OD-5 the same day. OD-4 and OD-5 are open.

## OD-1: What does "direct GPU render to Electron or other web tech" mean? (SETTLED: A, valgul 2026-11-29)

The sentence can be read two ways, and the spec's FR-002 depends on it.

- A. Direct rendering in preference to web technology: the app draws its own screens through the graphics hardware and contains no embedded browser, no Electron-style shell and no web view. (Recommended: fits "native to both" and "never go through the official front end".)
- B. Either is acceptable: direct rendering or a web-technology shell, whichever planning finds best, as long as there is one source and the app talks to the API.
- C. Web technology is wanted: the app is built with web technology in a native shell.

**Settled (valgul, decision card 2026-11-29):** A, "GPU-drawn, no web tech": the app draws its own screens and contains no web view, no Electron-style shell and no embedded browser.

## OD-2: What is in the first release? (SETTLED: A, valgul 2026-11-29)

Under every option, admin work (users, roles, clusters, settings, sources) stays in the dashboard.

- A. Daily control: connect and sign in, server list and detail, start/stop/restart, console, logs, players (see, kick, ban), start a backup and see past ones. (Recommended: covers what people do away from a computer; creating servers, files, mods and restore stay in the dashboard.)
- B. Monitor and power only: connect, server list and detail, start/stop/restart. Console and the rest come later.
- C. Everything a non-admin can do in the dashboard, including creating servers, files, mods, modpacks, schedules and restore.

**Settled (valgul, decision card 2026-11-29):** A, "Daily control": sign in, server list and detail, start/stop/restart, console, logs, players (kick, ban), start a backup and see past ones. Home-screen widgets (asked by valgul in the thread the same day) are also in the first release.

## OD-3: How do alerts reach the phone? (SETTLED: own answer, valgul 2026-11-29)

Android and iOS only deliver an alert to a closed app through Google's and Apple's push services, and those only accept messages from the app's publisher. A self-hosted panel cannot send them by itself.

- A. No push in the first release. Alerts show only while the app is open; people who want more keep using the existing notification sinks (Discord, ntfy, mail). (Recommended: no service for the project to run, no panel data leaves the install.)
- B. A small relay run by the Gameplane project: panels send it "wake device X" with no server names; the app then fetches the alert text from its own panel. Real push on both platforms, but the project must run and pay for a service, and installs depend on it.
- C. Each panel admin sets up their own push credentials (their own Apple and Google developer accounts and their own build of the app). No shared service, but out of reach for most admins.

**Settled (valgul, thread 2026-11-29):** "gameplane helm include the relay on install if turned on notification come from here". The alert relay ships in the Gameplane Helm chart, off by default; when the admin turns it on, app alerts come from that relay. Options A to C above are superseded. On Android this works from the install alone. On iOS it raises OD-5.

## OD-4: How do people get the app? (OPEN)

- A. Apple App Store and Google Play, published by the project, plus a signed Android package on the GitHub release. (Recommended: the only way most iPhone users can install it. Needs an Apple developer account, about 99 USD a year, a Google Play account, about 25 USD once, and store review for each release.)
- B. Android only through GitHub releases and F-Droid at first; iOS through TestFlight invitations until a store listing is wanted.
- C. Source and build instructions only; nobody publishes a build.

## OD-5: How does the install's relay reach a closed app on an iPhone? (OPEN)

Raised by the OD-3 answer. Android lets an app receive alerts from any server, so the relay in the chart is enough there. iOS delivers an alert to a closed app only through Apple's push service, and Apple accepts messages for an app only from whoever holds that app's Apple push key. The key is a secret of the publisher, so it cannot be shipped in a public Helm chart.

- A. A small forwarder run by the Gameplane project holds the Apple key. The install's relay sends it only "wake device X", with no panel address, server name or text; the iPhone app then fetches the alert from its own panel. (Recommended: the only way an iPhone with the store app gets alerts when closed; the forwarder stores nothing and sees no panel data, but the project must run it.)
- B. No closed-app alerts on iOS in the first release: iPhones get alerts only while the app is open, plus the widgets. Android gets full alerts. Nothing is run by the project.
- C. An admin who wants iOS alerts gives the relay their own Apple push key and uses their own build of the iOS app. Nothing is run by the project, but it is out of reach for most admins.
