# factorio — E2E Probe Specification

## Coverage Status

- **Status**: covered-in-ci
- **Depth**: JOINED
- **Test**: TestGameServer_FactorioBot_Joined
- **Bucket**: bot-fast
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server as a player: `factorioproto` logs in, waits until the server has saved the map, downloads all of it
and checks its checksum. The server runs without account checks, because CI has no factorio.com account.

A server only accepts a client with its own version, build, checksums and mod list. They are constants in `app.go`.
When the image in `factorio_bot_e2e_test.go` moves, read the new values from the server's log and change them
together. The probe names both versions when they differ.

Factorio publishes no protocol documentation. The layout was learned from
[factorio_dissector](https://github.com/Hornwitser/factorio_dissector) and checked against a real server. No code of
that project is used.
