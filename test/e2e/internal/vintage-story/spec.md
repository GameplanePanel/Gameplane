# vintage-story — E2E Probe Specification

## Coverage Status

- **Status**: covered-in-ci
- **Depth**: JOINED
- **Test**: TestGameServer_VintageStoryBot_Joined
- **Bucket**: bot-fast
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server on TCP port 42420 as a player and waits until the server sends terrain. The server does
that only for a player it has let into the world, and logs `gameplane-bot ... joins.` at the same moment.

The client is `vintageproto`. It was written from the public protocol description
[vs-protocol](https://github.com/bluelightning32/vs-protocol) (GPL-2, reference only: nothing was copied)
and from the replies of real servers.

## Protocol

Each packet is a 4-byte big-endian length and a protobuf message. The top bit of the length marks a
message compressed with zstd. A client packet has its type in field 1, a server packet in field 90. The
server leaves the type out of its identification.

1. **Version.** The server refuses a client with another network version, and the refusal names its own.
   The probe first sends version `0` and reads, for example, `Server: v1.22.8 (nv: 1.22.6)`. It follows
   new game versions this way.
2. **Identification** (1) with the player's name, player ID and both versions. The server answers with
   its identification, then **ServerReady** (73).
3. **RequestJoin** (11). The server sends the block and item list, the player's data and
   **LevelFinalize** (6).
4. **ClientLoaded** (26) and **ClientPlaying** (29). The server puts the player in the world and sends
   **Chunks** (10).

## Limits

- The test server runs with `VerifyPlayerAuth` off, because CI has no game account. The image has no
  setting for it, so the test edits `server-config.yaml` before the image's entrypoint reads it.
- The probe does not use the game's UDP port. The server then moves player positions to TCP.
- It does not move or build, and it leaves as soon as the terrain arrives.
