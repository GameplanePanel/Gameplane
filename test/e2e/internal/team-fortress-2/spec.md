# team-fortress-2 — E2E Probe Specification

## Coverage Status

- **Status**: covered-deferred
- **Depth**: JOINED
- **Test**: TestGameServer_TeamFortress2Bot_Joined
- **Bucket**: bot-heavy
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server as a player. The client is `internal/protocol/sourceproto` (`Join`). It logs in without a Steam account, which the server
allows with `sv_lan 1`, and waits for the server info: the map and player slots that the server only sends to a
connected client.

The server downloads about 14 GB on its first start, too much for a CI runner. Run the test by hand with
`GAMEPLANE_E2E_GAMES=team-fortress-2`.
