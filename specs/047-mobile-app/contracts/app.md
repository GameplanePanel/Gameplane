# Contract: the app

Written on OD-6 (Flutter) and OD-7 (native widget views), both settled, and on the recommended option of OD-8 (own repository); see `OPEN-DECISIONS.md`.

## Screens (all designed in `mobile.fig` first)

| Screen | Story | Notes |
|---|---|---|
| Add panel | 1 | address field; errors: not a Gameplane panel / cannot reach / certificate not trusted |
| Sign in | 1 | methods from `/auth/providers`; only "invalid credentials" on failure |
| Update needed | 1 | "update the app" or "update the panel" |
| Panels | 6 | list, switch, remove |
| Servers | 2 | state, players, resource use; search and filter; unreachable clusters named |
| Server | 2 | state, join address, failure reason, events; start / stop / restart when allowed |
| Console | 3 | live output, scroll-back, command field, reconnect notice |
| Logs | 5 | recent game and pod logs, live tail |
| Players | 5 | online list; kick and ban when allowed |
| Backups | 5 | past backups with outcome; "back up now" when allowed |
| Alerts | 4 | recent alerts; tap opens the server |
| Alert settings | 4 | per device on/off and per event; states which iOS case applies (FR-041) |
| Settings | 1, 6 | app lock (FR-012), language, about, sign out |
| "Done in the dashboard" notice | 5 | plain text, no link that opens the dashboard inside the app (FR-019) |

No screen is a web view; the app declares no web view component (checked in CI by scanning the dependency tree and both platform manifests).

## Widgets

| Widget | Sizes | Shows | Tap |
|---|---|---|---|
| Server | small, medium | name, state, players online, data time | opens that server |
| My servers | medium, large | up to 4 or 8 servers with state, data time | opens the server list |

- Configuration: panel, then server (or "my servers").
- Data: the shared code writes one snapshot per widget (`{panel, target, items:[{name,state,players}], fetchedAt, status}`) where `status` is `ok`, `sign_in`, `no_access`, `gone` or `unreachable`; the native views only lay it out.
- Refresh: requested every 30 minutes, on app open, and when an alert for a shown server arrives (research R3).
- Display only: no action runs from a widget (FR-033).
- With app lock on, adding a widget asks the user to confirm that names and state show without unlocking.

## Behaviour rules

- All requests carry the device token; none carries a cookie.
- Certificates: the platform trust store only; no "trust anyway".
- A `401` on any request signs that panel out locally and shows the sign-in screen; a proxy error page (non-JSON `5xx`) shows "the panel is not answering".
- Offline: last known server list with its age; actions are disabled.
- Nothing is sent anywhere but the user's panel and its relay (FR-004). No analytics, crash reporting or advertising library is included.

## Release artefacts (OD-4)

- Android: `gameplane-<version>.apk`, signed with the project key, attached to the GitHub release; F-Droid builds the same tag from source.
- iOS: `gameplane-<version>-unsigned.ipa`, attached to the GitHub release only.
- The app's version is its own; it declares `appLevel` and `minApiLevel` (research R9).
