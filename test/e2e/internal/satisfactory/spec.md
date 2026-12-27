# Satisfactory — e2e protocol probe specification

## Coverage Status

- **Status**: blocked-doc
- **Depth**: QUERY
- **Test**: TestGameServer_SatisfactoryBot_Query
- **Bucket**: bot-heavy
- **Last Verified**: —
- **Blocker**: Undocumented proprietary HTTPS API (not standard UDP game protocol); TLS-over-UDP encryption from byte 0
- **Blocker Class**: documentation

## On-Demand Invocation

This test is part of the `bot-heavy` bucket and does not run by default in CI. To run it against an operator-provided cluster (not a local machine), use:

```bash
GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context-name> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=satisfactory make test-e2e-keep
```

A successful run is the only event that licenses updating `Last Verified` to the current date.

**Status:** pre-v1 (v0.6.4). QUERY depth is not yet measured: the probe refuses the Service address the test gives it (see Key invariants). The in-game claim gate blocks authentication.

## Purpose

Measure the join depth a headless protocol client can achieve on a Satisfactory Dedicated Server. Prove that the server's HTTPS admin API is reachable and responds to queries, and document the authentication boundary that CI cannot cross.

## Responsibilities

1. Connect to the Satisfactory HTTPS API on port 7777 (the same port the agent's RCON client uses).
2. Attempt an unauthenticated QueryServerState call to measure the deepest reachable depth.
3. Refuse any address that is not loopback, because TLS verification is skipped.
4. Document the credential gate (in-game claim requirement) that prevents reaching JOINED or PARTIAL depth.
5. Reject regressions: if the API stops responding, the probe must fail loudly.

## Non-goals / boundaries

- Does not attempt in-game server claim (out of scope for CI).
- Does not attempt authenticated functions (RunCommand, etc.) because the admin password is never seeded in CI.
- Does not measure JOINED or PARTIAL depth (not achievable without manual in-game setup).
- Does not modify server state or run commands.

## Directory & package layout

```
test/e2e/internal/satisfactory/
├── app.go          # main() and probeSatisfactory() — the headless probe binary
├── spec.md         # this file
└── satisfactory_loopback_test.go  # unit tests of the loopback guard
```

The probe builds to `/probe/satisfactory` via `test/e2e/Dockerfile` (GOWORK=off).

## External interface / contracts

### Satisfactory HTTPS API

**Endpoint:** `POST https://<host>:7777/api/v1`  
**Wire format (reference):** [satisfactory-oas/spec](https://github.com/satisfactory-oas/spec) (community OpenAPI spec)  
**Agent documentation:** [agent/internal/rcon/satisfactory.go](https://github.com/GameplanePanel/Gameplane/blob/master/agent/internal/rcon/satisfactory.go) — documents the wire format, auth flow (PasswordLogin → bearer token → RunCommand), and self-signed certificate handling.

### Unauthenticated surface (forward-looking)

**Function:** `QueryServerState`  
**Request:** `{"function":"QueryServerState"}` (POST to `/api/v1`, Content-Type: application/json)  
**Hypothesis:** The module description in `modules/satisfactory/template.yaml` states the API "exposes a player COUNT (QueryServerState)". The probe attempts this function without an `Authorization` header, testing whether it works unauthenticated.  
**Status:** Unconfirmed. The template does not explicitly document whether QueryServerState requires authentication. The probe attempts it as a forward-looking test; there is no TCP fallback: the probe retries until the deadline and fails.

### Authenticated surface (BLOCKED in CI)

**Login function:** `PasswordLogin`  
**Precondition:** Admin password must be written to `/config/gameplane/rcon-admin-password` after an in-game server claim.  
**Status in CI:** Unreachable — no in-game claim is possible, so the admin password file never exists.

## Key invariants

1. **Depth is QUERY, not PARTIAL or JOINED.** Only a successful `QueryServerState` call establishes it. No login or command execution is possible in CI.

2. **Admin password only exists after in-game claim.** This is documented in `modules/satisfactory/template.yaml` (header comment). The wolveix/satisfactory-server image provides no environment variable or pre-seeded mechanism to inject a password; it only appears after a human claims the server in the game's Server Manager UI and sets a password. CI cannot perform this step.

3. **Depth regression is enforced.** If the QueryServerState call never succeeds, the probe exits non-zero, failing the test.

4. **TLS verification is skipped for loopback connections only.** The server presents a self-signed certificate. The probe refuses any host that is not `localhost` or a loopback IP, so a cluster Service DNS name is refused and the e2e Job cannot reach the API. This matches the agent's implementation; see agent/internal/rcon/satisfactory.go for the detailed rationale.

## Dependencies

**Internal to `test/e2e/internal/`:**
- `protocol/joindepth`: depth and verdict types

**External:**
- Stdlib only: `bytes`, `context`, `crypto/tls`, `encoding/json`, `flag`, `fmt`, `log`, `net`, `net/http`, `os`, `strings`, `time`
- Go 1.27+

No external modules.

## Security considerations

1. **TLS verification is disabled only for loopback.** The code checks that the host is `localhost` or a loopback IP. For any other address it returns an error without dialling.

2. **No credentials in probe arguments.** The probe binary accepts standard flags (-addr, -deadline, -expect-depth, -expect-fail) and no game-specific flags carrying passwords or tokens. The admin password is never supplied at probe runtime; it would only come from the file written by an operator after in-game claim.

3. **Runs unprivileged in the default namespace.** Same security posture as other game probes. No special permissions needed.

## Testing & coverage

### Unit tests

`satisfactory_loopback_test.go` covers the loopback guard of `queryServerState`.

### E2E test

**Test name:** `TestGameServer_SatisfactoryBot_Query`  
**Location:** `test/e2e/satisfactory_bot_e2e_test.go`  
**Scope:** Heavy set (GAMEPLANE_E2E_GAME_BOT=1 with GAMEPLANE_E2E_GAMES=all or satisfactory); never runs in CI  
**Pattern:** Creates a real Satisfactory server (via e2e-satisfactory GameTemplate), waits for Running phase, then runs the in-cluster probe and asserts it reaches exactly QUERY depth.

## Depth measurement

| Depth | Proof | Status |
|-------|-------|--------|
| QUERY | QueryServerState responds unauthenticated | Not yet measured (the probe refuses non-loopback addresses) |
| PARTIAL | No unauthenticated login exists | Not applicable |
| JOINED | Not achievable without admin password; admin password only exists after in-game claim | Not achievable in CI |

## Configuration & budgets

**Storage:** 25Gi (as declared in modules/satisfactory/template.yaml; full game installs via steamcmd)  
**CPU request:** 2 cores (as declared)  
**Memory request:** 6Gi (as declared)  
**First boot:** Multi-gigabyte steamcmd download (progress visible in Logs tab; up to 10+ minutes on slow connections)  
**Readiness:** No explicit readiness probe configured in the e2e test. The probe runs once the pod is Running and the agent heartbeat has driven that phase. The HTTPS API becomes available shortly after the game process starts.

## References

- **Agent implementation:** [agent/internal/rcon/satisfactory.go](https://github.com/GameplanePanel/Gameplane/blob/master/agent/internal/rcon/satisfactory.go) — authoritative wire format and rationale for TLS skipping
- **Module template:** [modules/satisfactory/template.yaml](https://github.com/GameplanePanel/module/blob/master/satisfactory/template.yaml) — port config, admin password seeding, in-game claim requirement
- **Satisfactory API spec:** https://github.com/satisfactory-oas/spec (community reverse-engineered OpenAPI)
- **Wolveix Satisfactory Docker:** https://github.com/wolveix/satisfactory-server (the image used by the module)
- **Depth and verdict types:** [test/e2e/internal/protocol/joindepth](https://github.com/GameplanePanel/Gameplane/tree/master/test/e2e/internal/protocol/joindepth)
