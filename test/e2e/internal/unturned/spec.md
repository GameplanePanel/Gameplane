# unturned — E2E Probe Specification

## Coverage Status

- **Status**: blocked-doc
- **Depth**: QUERY
- **Test**: TestGameServer_UnturnedBot_Query
- **Bucket**: bot-heavy
- **Last Verified**: —
- **Blocker**: Steam networking handshake with an auth ticket; wire format undocumented
- **Blocker Class**: documentation

## Purpose

Sends a Steam A2S query to UDP 27015. The server only starts with a Steam Game Server Login Token, read from
`GAMEPLANE_E2E_UNTURNED_GSLT`; the test is skipped without one.
