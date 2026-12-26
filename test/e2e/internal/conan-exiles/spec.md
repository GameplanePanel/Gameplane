# conan-exiles — E2E Probe Specification

## Coverage Status

- **Status**: blocked-doc
- **Depth**: QUERY
- **Test**: TestGameServer_ConanExilesBot_Query
- **Bucket**: bot-heavy
- **Last Verified**: —
- **Blocker**: Unreal Engine 5 custom network protocol; login handshake undocumented
- **Blocker Class**: documentation

## Purpose

Sends a Steam A2S query to UDP 27015. The server needs about 9 GB of memory, so this never runs in CI.
