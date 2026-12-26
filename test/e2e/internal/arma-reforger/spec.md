# arma-reforger — E2E Probe Specification

## Coverage Status

- **Status**: blocked-doc
- **Depth**: QUERY
- **Test**: TestGameServer_ArmaReforgerBot_Query
- **Bucket**: bot-heavy
- **Last Verified**: —
- **Blocker**: Bohemia Interactive Enfusion engine proprietary network protocol; A2S query verified but backend authentication format undocumented
- **Blocker Class**: documentation

## On-Demand Invocation

This test is part of the `bot-heavy` bucket and does not run by default in CI. To run it against an operator-provided cluster:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=arma-reforger make test-e2e-keep
```

**Status:** pre-v1; probe depth targeted: **QUERY** (A2S query response received)  
**Module / package:** `github.com/GameplanePanel/gameplane/test/e2e/internal/arma-reforger`  
**Dependencies:** `test/e2e/internal/protocol/{a2sproto,joindepth}`  
**Heavy game:** Yes (>15GB SteamCMD download)

## Purpose

End-to-end test harness for Arma Reforger, verifying that an Enfusion-engine dedicated server answers A2S queries on UDP port 17777.

## Responsibilities

1. **A2S Query Protocol:** Issue standard Steam A2S query packets over UDP to discover server name, map, and players.
2. **Verdict Reporting:** Emit standard `VERDICT` output conforming to `joindepth.ProbeVerdict`.
