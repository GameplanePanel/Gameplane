# beammp — E2E Probe Specification

## Coverage Status

- **Status**: blocked-doc
- **Depth**: QUERY
- **Test**: TestGameServer_BeamMPBot_Query
- **Bucket**: bot-heavy
- **Last Verified**: —
- **Blocker**: Undocumented custom TCP/UDP bridge protocol; the probe confirms only that the TCP port accepts connections, authentication and client vehicle synchronization formats unknown
- **Blocker Class**: documentation

## On-Demand Invocation

This test is part of the `bot-heavy` bucket and does not run by default in CI. To run it against an operator-provided cluster:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=beammp make test-e2e-keep
```

**Status:** pre-v1; probe depth targeted: **QUERY** (BeamMP TCP handshake success)  
**Module / package:** `github.com/GameplanePanel/gameplane/test/e2e/internal/beammp`  
**Dependencies:** `test/e2e/internal/protocol/joindepth`  
**Heavy game:** Yes (5Gi storage; kept out of CI for runner disk)

## Purpose

End-to-end test harness for BeamMP (BeamNG.drive multiplayer), verifying that a Gameplane-managed BeamMP dedicated server accepts network connections on port 30814.

## Responsibilities

1. **Network Handshake:** Connect over TCP to port 30814 to confirm server availability and bridge listener state.
2. **Verdict Reporting:** Emit standard `VERDICT` output conforming to `joindepth.ProbeVerdict`.
