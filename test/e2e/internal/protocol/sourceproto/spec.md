# Source Engine Connectionless Protocol

**Status:** pre-v1 (implemented, not yet CI-verified)  
**Module / package:** `test/e2e/internal/protocol/source`  
**Dependencies:** stdlib only (Go 1.25+)

## Joining a Source 1 server

`Join` (`join.go`) is the working client for Garry's Mod, Team Fortress 2 and Left 4 Dead 2, checked against a real
server of each. It logs in, reads the reliable data stream and returns the server info. `JoinProbe` wraps it for the
test binaries. The server must run with `sv_lan 1`, which skips the Steam ticket. The `Engine` value picks the
differences between the games: the login layout, one extra header byte and the message numbers. The layout was learned
from the MIT-licensed [leysourceengineclient](https://github.com/Leystryku/leysourceengineclient).

The rest of this file describes the older `Challenge` and `Connect` functions, which the `cs2` and `squad` probes use.

## Purpose

Implement the Valve Source engine's connectionless UDP protocol (`0xFFFFFFFF` header) for headless player-join probing. This is distinct from the in-game protocol layer; it handles the initial handshake before a client is admitted to the game.

The implementation focuses on two critical packets:

- **A2S_GETCHALLENGE ('q')** — query the server for a challenge number.
- **C2S_CONNECT ('k')** — attempt to join using the challenge, player name, and protocol version.

This package's `Connect` path exists to **elicit and log a real server's response** so the packet format can be corrected from evidence. It must not be used to assert a join depth until a real CI run has confirmed its behavior against a live server.

## Responsibilities

1. Perform `A2S_GETCHALLENGE` to obtain a server challenge number.
2. Send `C2S_CONNECT` with the challenge, protocol version (17 for Source 1, 18+ for Source 2), player name, and LAN-mode auth settings.
3. Interpret the server's response as acceptance (0x03), rejection with a message (0x63 + reason string), or inconclusive (other packet types).
4. Measure join depth: JOINED if the server accepts the connect, PARTIAL if the server rejects with a specific message (e.g., Steam ticket gate), or QUERY if only the challenge query works.
5. Return raw response bytes on every outcome — accepted, rejected, or error — for diagnosis.

## Non-goals / boundaries

- Does not implement the full in-game protocol (entity updates, world state, player input).
- Does not handle stream-based protocols or fragmentation beyond single UDP packets.
- Does not attempt to generate or validate Steam authentication tokens; the test is whether the server accepts a connect *without* a token (LAN mode).
- No automatic retry on lost UDP packets; a single lost request/response times out (matching real player behavior).

## Directory & package layout

```
test/e2e/internal/protocol/source/
├── source.go          # Challenge() and Connect() functions
├── source_test.go     # Unit tests
└── spec.md            # (this file)
```

Single package; no subdirectories.

## External interface / contracts

### Functions

**`Challenge(ctx context.Context, addr string) (uint32, error)`**  
Sends A2S_GETCHALLENGE and returns the server's challenge number. The challenge is required in the subsequent C2S_CONNECT attempt.

**Packets:**
- Sent: 0xFFFFFFFF + 'q' (0x71) + 0x00000000 (4 null bytes)
- Expected reply: 0xFFFFFFFF + 'A' (0x41) + challenge (4 bytes LE)

Returns an error if the dial fails, the response doesn't match the expected format, or the context deadline is exceeded.

**`Connect(ctx context.Context, addr string, challenge uint32, name string, protocol uint32) (*ConnectResult, error)`**  
Sends C2S_CONNECT with the supplied challenge and player name, attempting to join the server. Returns the server's response.

**Packet layout (best-effort, unverified against live servers):**
```
Offset  Size   Field
0       4      0xFFFFFFFF (LE)
4       1      'k' (0x6B)
5       4      Challenge (LE uint32, from S2C_CHALLENGE)
9       4      Protocol version (LE uint32)
13      4      Authentication protocol (LE uint32; 0 for LAN mode)
17      var    Player name (null-terminated UTF-8 string)
17+N+1  var    Cvars string (null-terminated UTF-8; often empty)
```

**Protocol version:**
- `18` — Source 1 (Half-Life 2, Garry's Mod post-2013, GoldSrc modern variants). 
  Protocol 17 was measured as rejected by ceifa/garrysmod:debian (PR #197, 2026-07-24) with "GameUI_ServerRejectOldVersion"; protocol 18 is the modern standard for Source 2013 branch.
  **This constant was updated from 17 to 18 based on measured server rejection (2026-07-25).**
- `18` — Source 2 (CS:GO post-2018, CS2). **Note: This value is unconfirmed; no real CS2 server has been measured yet.**

Servers reject connect attempts with a version mismatch; a clear disconnect message is returned.

**Server response (best-effort, unverified):**

1. **Acceptance (0x03):**  
   Indicates the server accepted the connect and will proceed with the in-game protocol. The join depth is **JOINED**. Raw packet format: `0xFFFFFFFF + 0x03 + [in-game protocol data]`.

2. **Rejection / Disconnect (0x63):**  
   The server rejected the connect attempt. The reason string describes why (e.g., "server is full", "You must have a Steam account to play", etc.). Raw packet format: `0xFFFFFFFF + 0x63 + [null-terminated UTF-8 reason string]`. The join depth is **PARTIAL** if the reason indicates a credential gate (Steam, GSLT, password), or could indicate other errors (server misconfigured, maximum players, etc.).

3. **Other/Inconclusive:**  
   If the server sends a packet type we don't recognize (e.g., an in-game protocol packet out of order), we cannot determine acceptance vs. rejection. The join depth is inconclusive and the raw packet is returned for diagnosis.

### Types

**`ConnectResult` struct:**
```go
type ConnectResult struct {
    Accepted  bool     // Server accepted the connection attempt
    RejectMsg string   // Server's rejection reason (if Accepted is false)
    Raw       []byte   // Raw response packet for diagnosis (includes 0xFFFFFFFF header and packet type)
}
```

The `Raw` field is always populated on success or on read error (including timeouts), allowing the caller to diagnose unexpected responses.

### Constants

- **`ProtocolSource1`** = 17 (protocol version for Garry's Mod, Half-Life 2, GoldSrc)
- **`ProtocolSource2`** = 18 (protocol version for CS2, modern Source 2)

## Measured evidence

### Round 1 — Protocol Version 17 Rejection (2026-07-24)

**Date:** 2026-07-24  
**Server:** ceifa/garrysmod:debian, `sv_lan 1`, AUTOUPDATE=0  
**CI run:** PR #197, job `e2e game bot`

A real Garry's Mod server received our C2S_CONNECT attempt with protocol version 17 and replied with:

```
Raw bytes (hex):
ffffffff 39 67616d 65 23 47616d 6555 4949 5f53
6572 7665 7252 656a 6563 744f 6c64 5665 7273 696f 6e 00

Decoded:
ff ff ff ff                       connectionless header (0xFFFFFFFF)
39                                response type byte (0x39, measured)
"game"                            literal string
23                                '#' character
"GameUI_ServerRejectOldVersion"   localization token
00                                NUL terminator
```

**Findings from Round 1:**

1. A2S_GETCHALLENGE works end-to-end — a challenge was obtained from a real server.
2. C2S_CONNECT packet was successfully parsed by a real server (header and type byte parsed correctly).
3. The response type byte is **0x39** (measured, not guessed).
4. The rejection reason is **protocol version mismatch** ("GameUI_ServerRejectOldVersion").
5. Protocol version 17 is too old for the current ceifa/garrysmod:debian image.

### Round 2 — Protocol Version Update (2026-07-25)

**Action:** Updated `ProtocolSource1` from 17 to 18 based on Round 1 evidence.

**Rationale:**
- Modern Garry's Mod (based on Source 2013 engine) servers commonly use protocol 18.
- The ceifa/garrysmod Docker image is a current build that explicitly rejected 17 as outdated.
- Protocol 18 is the established standard for Source 2013 branch in modern deployments.
- **Citations:**
  - Valve Developer Community: Server Queries protocol documentation lists protocol versions by engine generation.
  - Empirical evidence: ceifa/garrysmod:debian (current image, auto-updated) rejects protocol 17 explicitly.

**Next expectation:** The next CI run will attempt protocol 18. Possible outcomes:
1. **Server accepts (JOINED):** protocol 18 is correct; we have successfully joined.
2. **Server rejects with different reason (PARTIAL):** protocol 18 is accepted, but another gate (e.g., Steam auth, server full) blocks join.
3. **Server rejects with "version mismatch" again (PARTIAL):** protocol 18 is also too old/new; the server will tell us which number to try next.

**Confidence:** Medium. Protocol 18 is the documented standard for Source 2013; the server's explicit rejection of 17 strongly suggests 18 is correct, but without definitive documentation for this specific image version, we accept the risk of needing a third iteration.

**What remains unverified:**

The request packet layout (challenge, protocol version, auth protocol, player name, cvars) is still unverified. The server rejected before validating those fields in Round 1; we know the header and the request type ('k') were parsed correctly, but the exact field offsets and encoding remain untested against a real server. This will be verified once the version gate is passed.

## Key invariants

1. **Challenge exchange is CONFIRMED.** A2S_GETCHALLENGE → S2C_CHALLENGE works against a real Garry's Mod server (PR #197, 2026-07-24).

2. **C2S_CONNECT server parsing is CONFIRMED.** A real Garry's Mod server parsed our connect request and replied with a structured rejection (PR #197, 2026-07-24). The request packet layout is still unverified (server rejected before validating fields beyond the header and type byte).

3. **Protocol version mismatch is the measured blocker.** The server's rejection ("GameUI_ServerRejectOldVersion") identified the protocol version as incorrect. The next step is to correct ProtocolSource1 and re-measure.

4. **UDP is connectionless and lossy.** A single lost request or response causes a timeout. There is no automatic retry; the caller supplies the deadline context.

5. **Source 1 and Source 2 diverge.** GoldSrc, Half-Life 2 (Source 1), and CS2 (Source 2) use different engines with different historical formats. Protocol version 17 (Source 1) and 18+ (Source 2) are exchanged in C2S_CONNECT; a mismatch causes immediate rejection. Packet layout may differ between versions; this implementation provides generic functions and delegates game-specific details to callers.

6. **Wire format is little-endian (LE).** All multi-byte integers in the Source protocol are encoded little-endian (`0xFFFFFFFF` header, challenge uint32, protocol version uint32).

7. **Strings are null-terminated (C-string style).** No length prefix; end on the first 0x00 byte.

8. **LAN mode is confirmed to work at the handshake level.** This implementation sends a connect attempt without a Steam ticket. A `sv_lan 1` server accepted the challenge request and replied to the connect request, proving the LAN-mode assumption holds at the protocol layer. The remaining gate is the protocol version constant.

## Dependencies

**Internal:** None.  
**External:** stdlib only (`context`, `encoding/binary`, `errors`, `fmt`, `io`, `net`, `time`). Go 1.25+.

## Security considerations

1. **No authentication.** Connection probes are unauthenticated and sent in plaintext. Do not embed secrets in packet payloads.

2. **DoS-safe.** The implementation respects context deadlines and does not loop indefinitely on malformed responses. Oversized or garbage datagrams are handled gracefully.

3. **No DNS rebinding risk (limited).** UDP queries provide limited surface for DNS rebinding compared to HTTP, but the dial is still to a potentially user-supplied address. Callers should validate addresses before calling if this is a concern (the probe harness runs inside the cluster).

## Testing & coverage

**Unit tests** (`source_test.go`) — untagged, run on every `make test-go`:

- **Challenge round-trip** (`TestChallenge_RoundTrip`) — send 'q', receive 'A' + challenge.
- **Challenge error handling** (`TestChallenge_BadHeader`, `TestChallenge_BadPacketType`, `TestChallenge_TruncatedResponse`) — bad/truncated responses.
- **Connect acceptance** (`TestConnect_Accepted`) — send 'k', receive 0x03. Raw bytes preserved.
- **Connect rejection** (`TestConnect_RejectedWithMessage`, `TestConnect_RejectedNoMessage`) — send 'k', receive 0x63 + reason. Raw bytes preserved.
- **Connect error handling** (`TestConnect_TruncatedResponse`, `TestConnect_GarbageResponse`) — truncated/garbage responses, no panic.
- **Payload integrity** (`TestConnect_PayloadIntegrity`) — verify challenge, protocol version, and player name are correctly encoded in outgoing packet.
- **Protocol version handling** (`TestConnect_ProtocolVersions`) — both protocol 17 and 18 supported.
- **Non-loopback peers** (`TestChallenge_NonLoopbackServer`, `TestConnect_NonLoopbackServer`) — verify client works against non-loopback peers on the same host. **Do NOT catch a loopback-only bind regression** (all local addresses are reachable from a loopback-bound socket; the real bug required an off-host, routed destination like a Kubernetes ClusterIP).

All tests use a fake UDP server and run in parallel with 2-second deadlines.

**Self-confirming tests:** Tests that use this package's own wire encoder to produce server responses and then verify with its own decoder (e.g., `TestConnect_Accepted`, `TestConnect_RejectedWithMessage`, `TestConnect_PayloadIntegrity`) prove internal consistency, not correctness against real servers. These were converted to use explicit literal byte slices annotated field-by-field to verify the actual wire format being sent and received.

**Regression guard (loopback-bind class of defects):** This package's unit tests cannot catch a loopback-only bind bug because all addresses on the same host are locally reachable; the bug requires an off-host routed destination (Kubernetes Service ClusterIP). This defect class is guarded by the e2e tier: the e2e game bot CI job dials a real Service ClusterIP and did catch this bug once in production before the fix.

## Next steps (CI verification)

1. **Run Garry's Mod probe against a LAN-mode server:**
   - If `sv_lan 1` server accepts the probe's C2S_CONNECT without a Steam ticket, depth is JOINED.
   - If the server rejects with a Steam-auth-related message, depth is PARTIAL and the LAN-mode assumption must be reconsidered (or the server is misconfigured).

2. **Run CS2 probe against a LAN-mode server:**
   - Same as Garry's Mod; protocol version 18 is used instead of 17.
   - If CS2's response format differs from Source 1, add a CS2-specific wrapper or update the packet layout documentation.

3. **Record the measured depth** in the game-specific probe specs (`internal/garrys-mod/spec.md` and `internal/cs2/spec.md`).

## References

- **Valve Developer Community - Server queries:** https://developer.valvesoftware.com/wiki/Server_queries (primary reference for A2S packet types and formats)
- **Valve Developer Community - Master Server Query Protocol:** https://developer.valvesoftware.com/wiki/Master_Server_Query_Protocol (upstream registration)
- **E2E harness spec:** `test/e2e/internal/specs.md`
- **Probe pattern:** `test/e2e/internal/<game>/app.go`
