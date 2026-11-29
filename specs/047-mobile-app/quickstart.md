# Quickstart: validating spec 047

Manual walk for the maintainer once implementation is merged. Automated coverage: e2e bucket `mobile` in this repository, and the emulator suite in the app repository. Contracts: `contracts/`; data: `data-model.md`.

## Prerequisites

- A panel on Kind (`make dev-up`) or a real install, reachable from the phone (same network, VPN or tunnel) over HTTPS with a certificate the phone trusts.
- An Android phone with the release APK installed; an iPhone with the GitHub build signed with your own Apple account (`docs/mobile-app.md`).
- Two accounts: one admin, one with read-only access to one server.

## 1. Connect and sign in (story 1)

1. Add the panel address; sign in with the local account. Expect the server list, and the device listed under Account → Devices in the dashboard.
2. Sign out, sign in with single sign-on. Expect the system sign-in sheet, then the server list.
3. Enter a wrong password. Expect "invalid credentials" and nothing else.
4. Enter an address that is not a panel. Expect "not a Gameplane panel" and nothing stored.
5. Revoke the device in the dashboard. Expect the sign-in screen in the app within a minute.

## 2. Servers and power (story 2)

1. Compare the list with the dashboard: same servers, same states.
2. Stop a running server from the app; expect progress, then "stopped", and an audit row with source `app`.
3. With the read-only account, open the server: no power buttons.

## 3. Console, logs, players, backups (stories 3 and 5)

1. Open the console, send `list` (or the game's equivalent); expect the output.
2. Switch to another app for a minute and return; expect a reconnect notice.
3. Kick a test player; start a backup; see both in the dashboard.

## 4. Dashboard switched off (SC-005)

Scale the dashboard's serving off (or block `/` at the ingress, leaving the API paths). Repeat steps 1 to 3; everything still works.

## 5. Widgets (story 7)

1. Add the Server widget for one server and the My servers widget.
2. Stop that server from the dashboard; open the app once, or wait for the next refresh; both widgets show "stopped" with a data time.
3. Tap the widget; the app opens on that server.
4. Sign out in the app; the widgets show "sign in" and no server names.

## 6. Alerts (story 4)

1. With `pushRelay.enabled=false`: the app says alerts are not available on this panel.
2. Upgrade with `pushRelay.enabled=true`. Turn alerts on in the app on Android. Close the app, make a server fail (for example a bad image tag). Expect an alert within 2 minutes naming the server and the event; tap it and land on the server.
3. On the iPhone without an Apple key: the alert settings say "alerts while the app is open"; with the app open, the same failure shows an alert.
4. Optional, needs a paid Apple developer account: set `pushRelay.apns.*`, sign the app with that account, and repeat step 2 on the iPhone with the app closed.
5. Remove the read-only account's access to the server, make it fail again: that account's device gets no alert.

## 7. Two panels (story 6)

Add a second panel with another account, switch between them, remove one; the other stays signed in.

## 8. Nothing changed for the dashboard (SC-009)

Sign in to the dashboard with an account that never used the app: no new prompts, same behaviour; Account shows an empty Devices list.
