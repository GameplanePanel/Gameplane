# garrys-mod — E2E Probe Specification

## Coverage Status

- **Status**: covered-in-ci
- **Depth**: JOINED
- **Test**: TestGameServer_GarrysModBot_Joined
- **Bucket**: bot-fast
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server as a player. The client is `internal/protocol/sourceproto` (`Join`). It logs in without a Steam account, which the server
allows with `sv_lan 1`, and waits for the server info: the map name and number of player slots that the server only sends to a
connected client.
