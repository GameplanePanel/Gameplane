# Open decisions: spec 047 Android and iOS app

Only a decision valgul answers is written here as settled. OD-1 to OD-4 were raised on 2026-11-29 with the first spec draft and asked as decision cards. OD-1 to OD-4 are settled. OD-3's answer raised OD-5 the same day, and OD-4's answer narrowed it. OD-5 is settled. Planning raised OD-6 to OD-8 on 2026-11-29, asked as decision cards; OD-6 to OD-8 are settled. No decision is open.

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

## OD-4: How do people get the app? (SETTLED: own answer, valgul 2026-11-29)

- A. Apple App Store and Google Play, published by the project, plus a signed Android package on the GitHub release. (Recommended: the only way most iPhone users can install it. Needs an Apple developer account, about 99 USD a year, a Google Play account, about 25 USD once, and store review for each release.)
- B. Android only through GitHub releases and F-Droid at first; iOS through TestFlight invitations until a store listing is wanted.
- C. Source and build instructions only; nobody publishes a build.

**Settled (valgul, thread 2026-11-29):** "android github ,f droid / ios release on github nothing public beside". Android: signed package on GitHub releases, plus F-Droid. iOS: a build on GitHub releases only; no App Store, no TestFlight. Options A to C above are superseded. Consequence on iOS, set by Apple and not by this spec: each user signs the GitHub build with their own Apple account (free account: renew every 7 days, no push alerts allowed; paid developer account: one year, push allowed).

## OD-5: How does the install's relay reach a closed app on an iPhone? (SETTLED: C, valgul 2026-11-29)

Raised by the OD-3 answer. Android lets an app receive alerts from any server, so the relay in the chart is enough there. iOS delivers an alert to a closed app only through Apple's push service, and Apple accepts messages for an app only from whoever holds that app's Apple push key. The key is a secret of the publisher, so it cannot be shipped in a public Helm chart.

- A. (No longer possible after OD-4: with no project-published iOS app there is no project Apple key, and each user's self-signed copy is a different app to Apple.) A small forwarder run by the Gameplane project holds the Apple key. The install's relay sends it only "wake device X", with no panel address, server name or text; the iPhone app then fetches the alert from its own panel.
- B. No closed-app alerts on iOS in the first release: iPhones get alerts only while the app is open, plus the widgets. Android gets full alerts. Nothing is run by the project. (Recommended: the only choice that works for every iPhone user under OD-4.)
- C. B, plus: an admin with a paid Apple developer account can give the relay their own Apple push key and sign the iOS app for their users themselves; then their iPhones get closed-app alerts. More to build and document, used by few.

**Settled (valgul, decision card 2026-11-29):** C, asked on the card as "Also allow admin's own Apple key" (the card offered B and C only, A being ruled out by OD-4). iPhones get alerts while the app is open on every install with the relay on. An admin with a paid Apple developer account can give the relay their own Apple push key and sign the iOS app for their users; those iPhones also get alerts when the app is closed. The project runs no service and holds no Apple key.

## OD-6: Which toolkit is the app written in? (SETTLED: A, valgul 2026-11-29)

Research R1. Every option is one source for both platforms with no web view.

- A. Flutter (language: Dart). Draws everything itself on the GPU on both platforms; the most mature of the three on phones; already built from source by F-Droid for many apps. (Recommended.)
- B. Compose Multiplatform (language: Kotlin). Android's own toolkit on Android, GPU-drawn on iOS; shares its language with the Android widget views; younger on iOS.
- C. A Rust GPU toolkit (Slint or similar). One source and GPU-drawn, but keyboard, accessibility, background work and widgets are not mature on phones.

**Settled (valgul, decision card 2026-11-29):** A, "Flutter (Dart)".

## OD-7: Home-screen widget views are written once per platform (SETTLED: A, valgul 2026-11-29)

Research R2. Android and iOS draw home-screen widgets themselves, from their own widget frameworks, outside the app. No toolkit can draw them from shared code. FR-001 ("every screen and every rule is written once") therefore needs an exception for the widget views.

- A. Accept it: the widget layout is written twice (a small Kotlin part and a small Swift part); everything behind it (data, access, refresh) stays shared. (Recommended: the widgets keep screen-reader labels, dark mode and text size.)
- B. The shared code paints the widget into a picture that a minimal native stub shows. One drawing source, but no screen-reader labels and no automatic dark mode or text size; a small native stub is still needed.
- C. Drop home-screen widgets from the first release.

**Settled (valgul, decision card 2026-11-29):** A, "Accept two small layouts": the widget layout is a small Kotlin part and a small Swift part; data, access checks and refresh stay shared. FR-001 carries this exception.

## OD-8: Where does the app's source live? (SETTLED: A, valgul 2026-11-29)

- A. A new repository `GameplanePanel/mobile` (valgul creates it). (Recommended: own toolchain, own CI with a macOS runner, own releases and F-Droid recipe; nothing in the chart builds it. The API additions and the alert relay stay in the Gameplane repository.)
- B. A `mobile/` folder in the Gameplane repository. One repository, but every Gameplane PR carries the app's CI rules and F-Droid would build from the whole monorepo.

**Settled (valgul, decision card 2026-11-29):** A, "New repo GameplanePanel/mobile". valgul creates the repository; the API additions and the alert relay stay in the Gameplane repository.
