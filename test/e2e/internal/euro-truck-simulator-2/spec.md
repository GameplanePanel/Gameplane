# euro-truck-simulator-2 — E2E Probe Specification

## Coverage Status

- **Status**: blocked-doc
- **Depth**: QUERY
- **Test**: TestGameServer_EuroTruckSimulator2Bot_Query
- **Bucket**: bot-heavy
- **Last Verified**: —
- **Blocker**: Undocumented Prism3D multiplayer protocol; Steam A2S query verified but convoy join handshake requires packet capture
- **Blocker Class**: documentation

## On-Demand Invocation

This test is part of the `bot-heavy` bucket and does not run by default in CI. To run it against an operator-provided cluster:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=euro-truck-simulator-2 make test-e2e-keep
```

**Status:** pre-v1; probe depth targeted: **QUERY** (A2S query response received)  
**Module / package:** `github.com/GameplanePanel/gameplane/test/e2e/internal/euro-truck-simulator-2`  
**Dependencies:** `test/e2e/internal/protocol/{a2sproto,joindepth}`  
**Heavy game:** Yes (5Gi storage, SteamCMD download)

## Purpose

End-to-end test harness for Euro Truck Simulator 2, verifying that a Gameplane-managed ETS2 dedicated server responds to Steam A2S_INFO queries on its query port (27016).

## Responsibilities

1. **A2S Query Protocol:** Issues standard Steam A2S query packets over UDP to discover server name, map, and players.
2. **Verdict Reporting:** Emit standard `VERDICT` output conforming to `joindepth.ProbeVerdict`.
