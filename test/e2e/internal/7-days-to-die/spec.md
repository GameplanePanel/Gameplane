# 7-days-to-die — E2E Probe Specification

## Coverage Status

- **Status**: covered-deferred
- **Depth**: JOINED
- **Test**: TestGameServer_SevenDaysToDieBot_Joined
- **Bucket**: bot-heavy
- **Last Verified**: 2026-12-25
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server as a player: `sdtdproto` logs in and asks for a player until the server has created its entity. It
speaks over `internal/protocol/litenet`, a small client for the LiteNetLib transport.

The server runs without EasyAntiCheat and allows the Local platform, which signs a player in by name. The client was
checked against V 3.5.0. Package numbers and the version come from the server, so small updates should not break it.

The layout comes from [7dtd-loadgen](https://github.com/hordeforge/7dtd-loadgen) (MIT) and
[7dtd-engine-research](https://github.com/hordeforge/7dtd-engine-research) (CC BY 4.0).

The server downloads about 17 GB on its first start, too much for a CI runner. To run the test by hand:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=7-days-to-die make test-e2e-keep
```
