# tmodloader — E2E Probe Specification

## Coverage Status

- **Status**: covered-in-ci
- **Depth**: JOINED
- **Test**: TestGameServer_TModLoaderBot_Joined
- **Bucket**: bot-fast
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## On-Demand Invocation

CI runs this test in the `bot-fast` bucket. By hand, against a test cluster:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=tmodloader make test-e2e-keep
```

**Module / package:** `github.com/GameplanePanel/gameplane/test/e2e/internal/tmodloader`  
**Dependencies:** `test/e2e/internal/terraria/terrariaproto`, `test/e2e/internal/protocol/joindepth`

## Purpose

Proves that a Gameplane-managed tModLoader server accepts a joining client: the probe completes the login over TCP port 7777 and receives the world header (WorldData), the same bar as the Terraria probe.

## Handshake

tModLoader uses Terraria's framing. The client is `ConnectTModLoader` in `terrariaproto`.

1. **Version.** The server only accepts clients of its own release, so the probe first sends a version no server runs. The kick names the server's version, for example `tModLoader v2026.10.3.1`.
2. **ConnectRequest** (1) with `tModLoader v2026.10.3.1!2026.10.3`: the version name, `!`, and the release without its patch number.
3. **SyncMods** (251) from the server: the mods the client needs, each with name, version, 20-byte hash and server-side configs.
4. **SyncMods** (251), empty, from the client: the mods are loaded. The server does not check this.
5. **ModPacket** (250) with the server's mod IDs, then **ContinueConnecting** (3) with the player slot.
6. **RequestWorldData** (6) from the client, **WorldData** (7) from the server.

## Limits

- The probe does not load mods. It reports how many the server requires, but the test server runs without any.
- It stops at WorldData and does not spawn a player.
- If a tModLoader release declares an incompatible patch in the middle of a month, that server expects the full patch version after the `!` and refuses the probe with a version kick.
- The image downloads the .NET runtime when it starts, so the test needs public egress.
