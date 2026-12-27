# left-4-dead-2 — E2E Probe Specification

## Coverage Status

- **Status**: covered-deferred
- **Depth**: JOINED
- **Test**: TestGameServer_Left4Dead2Bot_Joined
- **Bucket**: bot-heavy
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server as a player. The client is `internal/protocol/sourceproto` (`Join`). It logs in without a Steam account, which the server
allows with `sv_lan 1`, and waits for the server info: the map name and number of player slots that the server only sends to a
connected client.

This game has its own login layout and message numbers. The server sends its data slowly, so a join takes about
25 seconds. The image is about 10 GB, too much for a CI runner. To run the test by hand:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=left-4-dead-2 make test-e2e-keep
```
