# agent — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** `github.com/GameplanePanel/gameplane/agent`

## Purpose

### Kubernetes token projection (#714)

Game Pods disable automatic credentials. The agent alone mounts a rotating
projected token plus kube-root CA and namespace at client-go's standard path;
`rest.InClusterConfig` preserves `BearerTokenFile` refresh. No token is mounted
into game/config-init. Shared PID remains intentional for process metrics and
is residual in-Pod trust; mount isolation does not make the agent safe from
all processes in its Pod. CI exercises live projection rotation and a heartbeat
after the original short token expires.

The agent is a per-pod HTTP/HTTPS sidecar that runs inside every game pod to expose the game server's operations to the control plane and dashboard. It translates dashboard requests into game-protocol actions (RCON, file I/O, container logs, player queries) and reports liveness, resource usage, and player metrics back to the operator via Kubernetes API patches, decoupling game-specific behavior from the cluster control plane.

## Responsibilities

The v2 identity response advertises `Gameplane-Backup-Mode: flush-only`
for a configured Minecraft Java checkpoint adapter. Its pod-bound
`POST /v2/pods/{uid}/flush` checks the game's acknowledgment of
`save-all flush` and keeps automatic saving enabled.

- **Request authentication**: Verify the calling part in the mTLS handshake and check that it may use the route. The agent does not start without a certificate.
- **Console & RCON**: Duplex WebSocket forwarding user commands to the game via RCON and echoing responses; supports Valve/Source, Telnet, WebSocket, BattlEye, Satisfactory, and Palworld protocols.
- **File I/O**: List, read, download, upload, write, mkdir, delete within the `/data` volume; also set attributes (mode, times, size), report volume statistics, make symbolic and hard links, and write through edit sessions. Paths resolve like a chroot: a symlink resolves inside the data root and never leaves it; reserved names (`.gameplane*` and temporary write names) are refused. Every operation runs through directory descriptors rooted at the data directory, so it cannot be redirected by a concurrent filesystem change.

  GET `/files/list` returns directories before non-directory entries, with each
  group sorted by name. The same ordering applies to every directory and repeat
  request; a symlink is listed as itself, as a non-directory entry, and reserved names are not listed.

  GET `/files/archive` builds a downloadable ZIP of repeated `path` parameters.
  POST with a `dest` creates a new ZIP atomically. Archive names are relative to
  the common parent and retain directory structure. The agent skips reserved
  entries and refuses symlinks, special files, duplicate or overlapping selections and an
  existing destination. One archive can run at a time per file handler, with
  up to 256 selected paths, 10,000 entries and 1 GiB of input.

  Uploads, downloads and archives have no router-level total-duration timeout. The
  remaining file operations retain a 30-second timeout. Authentication, body
  size limits and path checks apply to transfers as well as short operations.
- **Logs**: Tail the game container's log file over WebSocket (text frames per line); supports streaming from start or end.
- **Players**: Query online count, names, ban lists, and moderation actions (kick, ban, unban) via RCON; capabilities advertise per-game support.
- **Quiesce**: Pause auto-saves and flush in-flight state before snapshots; run module-declared sequences over RCON and handle games that don't support it gracefully.
- **Lifecycle**: Run module-declared stop sequences over RCON before the operator scales the server to zero.
- **Actions**. Execute [reviewed RCON commands](../docs/module-authoring.md#actions) after matching the loaded implementation and validating the parameters. The API authorizes the caller and filters the game reply.
- **Status metrics**: Query live game metrics (TPS, world time, etc.) via RCON and regex extraction; module-declared in `capabilities.status.metrics[]`. Optional `performance` declarations add closed numeric signal/unit semantics and decimal degradation thresholds. One shared source serves both protected route mounts and Prometheus: opted-in templates use a 30-second interval cache, 3-second command/10-second cycle budgets, one outstanding legacy RCON call, and 75-second sample freshness. Scrapes issue no commands; invalid or stale values are absent and valid zero is retained. See `docs/monitoring.md` for bounds and metric families.
- **Mods**: List, install, and uninstall game mods from a registry; track per-volume metadata; guard downloads with strict SSRF egress validation.
- **Heartbeat**: Periodically patch the owning GameServer's status with lastHeartbeat, playersOnline, playersMax, gameVersion, and resource usage (CPU, memory, disk).

## Non-goals / boundaries

- The agent does **not** expose a PTY or attach the game container directly. Games with consoleMode "pty" (e.g., Unity servers) are handled by the Gameplane API bridging the browser WebSocket to Kubernetes pod-attach; the agent is uninvolved.
- The agent does **not** manage game processes or containers — all process/container control is the operator's job (scaling, restarts, resource limits).
- The agent parses supported player-list responses and configured metric formats; it does not otherwise validate arbitrary RCON output for correctness.
- The agent does **not** require a cluster metrics pipeline for its own resource-usage reporting (no metrics-server dependency); usage is sourced in-pod from `/proc` or cgroups. A Prometheus scrape of `/metrics` (via the `gameplane-monitoring` add-on's PodMonitor) is supported but not required.
- The agent does **not** implement game-specific business logic. Commands are declared in the module's template (`spec.capabilities`); built-in protocol adapters include player-list parsers and the read-only Minecraft Java operator-file reader. New games using supported command protocols require no agent code change.

## Directory & package layout

```
agent/
├── cmd/main.go              # Entry point: flag parsing, auth setup, chi router, heartbeat goroutine
├── cmd/metrics.go           # Separate mTLS /metrics listener (--metrics-addr) for the monitoring certificate, off the control mux
├── internal/
│   ├── a2s/                 # Valve A2S_INFO client for player counts (capabilities.players.query)
│   ├── actions/             # Module-declared operator actions (templated RCON)
│   ├── archive/             # Archive workers (spec 041): export, receive, copy; manifest; safe unpack
│   ├── auth/                # Request authenticator (mTLS, caller check per route)
│   ├── caps/                # Mirrors GameTemplate.spec.capabilities schema (JSON unmarshaling)
│   ├── console/             # Duplex WebSocket console bridge (RCON stdin/stdout)
│   ├── files/               # File-browser HTTP API (list, read, write, upload, mkdir, delete)
│   ├── filepublish/         # No-replace publication for filesystems without rename flags
│   ├── heartbeat/           # GameServer status patcher (lastHeartbeat, players, version, usage)
│   ├── httpjson/            # Shared JSON response helpers
│   ├── lifecycle/           # Stop sequence execution before scale-to-zero
│   ├── logs/                # Log file streaming over WebSocket (tail from start or end)
│   ├── metrics/             # Per-server Prometheus metrics collected by the heartbeat loop
│   ├── mods/                # Mod list, install, uninstall (manifest tracking, SSRF guard)
│   ├── players/             # Player count, names, ban lists, moderation (kick, ban, unban)
│   ├── quiesce/             # Pause auto-saves and flush state before snapshots
│   ├── rcon/                # RCON wire protocols (source, telnet, websocket, battleye, satisfactory, palworld, nuclearoption, rest, cli)
│   ├── sshshim/             # "ssh" helper restic runs for sftp: backup repositories (pinned known_hosts)
│   ├── recoverybuild/       # Installed game build identity from the primary volume (recovery-build subcommand)
│   ├── status/              # Live metrics extraction via RCON + regex
│   ├── target/              # Binds versioned agent routes to an immutable resource UID
│   └── usage/               # Resource usage reader (/proc or cgroups; asynchronous per-directory disk usage)
├── openapi.yaml             # Machine-readable HTTP contract of every route
└── .testcoverage.yml        # Coverage gate (90% total, unit-only)
```

Per-package roles:

- **`actions`** compares the scoped request's `gameaction.Definition` digest with the loaded commands and parameter declarations before rendering a module's RCON command.
- **`auth`**: mTLS on the control port. A certificate that names this agent (spec 057, `pki`) makes it check callers: TLS 1.3, only the parts `api`, `operator` and `gateway` pass the handshake, and each route group has its own list (`operator`: `/quiesce`, `/unquiesce`, `/lifecycle/`, `/v1/pods/`, `/v2/pods/`; `api` and `gateway`: `/v1/targets/`; `api`: the rest); another part gets `403`. The identity answer then carries `Gameplane-Caller-Check: true`. A certificate without a name comes from an older operator: any client certificate of `--tls-client-ca` is accepted, as before.
  mTLS validates the serving certificate/key and client CA at startup and
  reloads them for every new TLS handshake. The operator mounts all three
  files in one projected Secret; the loader pins its `..data` generation
  before reading, so a concurrent projection update cannot mix material.
  Invalid, missing or mismatched rotated material rejects new handshakes
  until repaired, without falling back to cached credentials or trust.
  Every decoded `CERTIFICATE` block in the client CA bundle must contain
  valid DER, even when other CA certificates in that bundle are valid.
  Fully valid bundles may contain multiple trusted CAs.
  TLS remains at least 1.2 with a required verified client certificate.
  The control server advertises HTTP/2 and HTTP/1.1 across TLS renewal.
  Session tickets are disabled to reverify client trust on every new
  connection. Established connections keep their existing TLS state.
  Regular PEM files are also supported; replace the set consistently to
  avoid temporary handshake failures during updates.
- **`a2s`**: `QueryInfo(ctx, addr, timeout)` sends Valve's A2S_INFO request over UDP and parses the single-packet reply (`FF FF FF FF 'I'`, protocol byte, four NUL-terminated strings, app ID, then the players, max players and bots bytes). A challenge reply (`FF FF FF FF 'A'` + 4 bytes) is answered by resending the request with the challenge appended, at most twice; a server still challenging after that is an error. The timeout bounds the whole exchange. Split replies (`FE FF FF FF`), any other header, truncated strings and short replies are errors; nothing after the bots byte is read. `Info.Humans()` is players minus bots, never below 0.
- **`caps`**: Unmarshals JSON capabilities blob from `GAMEPLANE_CAPABILITIES` env; exposes `Spec` with `Players`, `Quiesce`, `Lifecycle`, `Actions`, `Status`, `Mods`.
- **`console`**: Accepts `{ kind: "cmd", body: "<rcon cmd>" }` JSON over WebSocket, runs it via RCON, replies with `{ kind: "out"|"err", body: "<response>" }`. On an RCON failure the `err` body is the generic `upstream unavailable`; the detailed error is logged with every occurrence of the submitted command replaced by `<redacted>`, since RCON clients embed the command in their errors and it may carry a secret.
- **`files`**: Walks the filesystem under `--data-root`, validates paths lexically, resolves them like a chroot with `openat2(RESOLVE_IN_ROOT|RESOLVE_NO_MAGICLINKS)`, then performs every operation relative to a directory descriptor on the root with `openat(O_NOFOLLOW)` per component of the resolved path (a link swapped in afterwards is refused), handles multipart uploads, attributes, volume statistics, links and edit sessions.
- **`heartbeat`**: Runs a background goroutine that every 20 seconds patches `gameservers/<name>/status` with `status.agent.lastHeartbeat`, `status.agent.playersOnline`, `status.agent.playersMax`, `status.agent.gameVersion`, and resource usage via the pod's ServiceAccount. `gameVersion` is currently always patched `null` ("unknown") — the agent has no source for the game's actual running version; it must never be filled in with the game/template identifier (e.g. `minecraft-java`), which is a different value.
  - **Player-count source precedence:** when the capabilities declare `players.query`, the heartbeat's count comes only from that query (`queryPlayerCountsA2S`), sent to `--rcon-host` (loopback) on the declared port with a 2-second timeout; the console `players.list` command is not consulted for the count, even when RCON is configured, and is never a fallback. Without `players.query`, the count comes from the console list, as before. `players.query` affects only the heartbeat: the `/players` route, the Players tab list and moderation still use the console.
  - A successful module-declared `players.query` or `players.list` also records `status.agent.playerQuery` with the reporting Pod UID and the time the query began. The operator uses this observation to qualify a cold start for games without a readiness probe. RCON qualification accepts a recognized count, a match for the module's player-entry expression, an empty JSON player list, or a BattlEye `players` table reporting zero players. A failed or unrecognized reply, an undeclared fallback command, or a missing Pod UID clears the observation. Games whose empty lists use another format can supply `spec.probes.readiness`. The fleet qualification drill records the first successful real-client join separately.
  - **Bots:** an A2S count is `players − bots` (clamped at 0), so a server with only bots on it reports 0 and can sleep. `playersMax` is the reply's max players; 0 is patched as unknown (null).
  - **Failure:** an unsupported protocol, a dial, write or read error, a timeout, a malformed or split reply, or a server that keeps challenging makes the query fail for that heartbeat, and `playersOnline` and `playersMax` are patched null ("unknown"), clearing any earlier count. A count above the int32 range of the status fields is unknown too, whichever source reported it, because the API server would refuse the whole patch. Unknown is never reported as 0, so a failing query keeps the server awake (see the operator's idle rule); the next heartbeat queries again.
- **`lifecycle`**: HTTP handler for the operator's `/lifecycle/stop` call; runs module-declared stop commands over RCON before the game process terminates.
- **`logs`**: Tails a game log file (path from `--game-log-path`) over WebSocket; supports streaming from end (default, "live") or start ("backlog"). Absolute paths must be inside `--data-root`; relative paths resolve beneath it. Downloads and all tail opens, rotation probes, and reopens use regular-file descriptors confined to the trusted data root. Symlinks in any component below the root and nonregular files are rejected; FIFO rejection does not block. Downloads serve the opened descriptor even if the path changes. Ordinary rename rotation and missing-file retries remain supported. Filesystem failures use generic client errors.
- **`mods`**: Tracks installed mods in a per-volume manifest (`.gameplane-mods.json`); downloads from registry with strict egress validation via `netguard.IsPublic`.
- **`players`**: Queries player count, names, ban lists, and runs moderation actions over RCON; a single template-driven `commander` renders each moderation command from the module's declared `capabilities.players` templates (no per-game Go implementations), and reports capabilities from what the template declares.
- **`quiesce`**: Runs module-declared sequences (e.g., Minecraft's `save-off` + `save-all flush`) over RCON; responds `quiesced: false` + reason when unsupported (not an error).
- **`rcon`**: Factory pattern for wire-protocol clients (`Valve/Source`, `Telnet`, `WebSocket`, `BattlEye`, `Satisfactory`, `Palworld`, `NuclearOption`, `REST`, `CLI`, `Disabled`); `Exec(cmd) (string, error)` interface. RCON reply packets are accepted up to 16394 bytes (a 4096-character Minecraft chunk at its worst-case UTF-8 byte length, plus the 10-byte packet header) and rejected as malformed outside `[10, 16394]` (F-104). Source RCON also caps aggregate response text at 8 MiB and enforces an absolute 30-second command exchange deadline after connection/authentication; each 400-ms fragment idle window is clamped to that deadline. Exceeding the aggregate cap or hard deadline drops the connection and returns an error without partial output. The status collector separately accepts at most 64 KiB.
- **`status`**: Runs module-declared metrics queries over RCON; each metric specifies a command and a regex with named group `"value"` for extraction.
- **`usage`**: Reads CPU/memory from `/proc` (proc mode, default) or cgroup v2; disk from kernel CephFS recursive logical byte counts and the local directory quota, or a bounded asynchronous allocated-block scan on Linux 5.6+ (an unreadable entry makes the usage unknown, except the filesystem's own root-only `lost+found` at the top); exposes `Sample` with `Known` flags so callers distinguish "unknown" from "zero".

## External interface / contracts

### Entry point

Entry: `agent/cmd/main.go`  
Mode: In-pod HTTP/HTTPS sidecar (runs as a container sidecar or as a pod share-process-namespace helper)

### Command-line flags

| Flag | Default | Env var | Purpose |
|------|---------|---------|---------|
| `--addr` | `:8090` | — | HTTP listen address for the mTLS control mux (e.g., `:8090` for all interfaces) |
| `--metrics-addr` | `:9090` | `GAMEPLANE_METRICS_ADDR` | Listen address for the separate Prometheus metrics listener, mTLS for the role `monitoring` only (empty disables it). Never shares `--addr`'s control mux, so the certificate of a scraper opens no control route |
| `--data-root` | `/data` | — | Root path for file operations (agent restricts all I/O here) |
| `--rcon-host` | `127.0.0.1` | — | RCON server host (loopback in-pod) |
| `--rcon-port` | `25575` | — | RCON server port (game-specific default) |
| `--rcon-password-file` | `` | — | Regular file of up to 1 MiB, reopened on authentication. Paths under the game data mount resolve on that volume with Linux 5.6+ `openat2`. Separate Kubernetes Secret mounts support projected key rotation. When the Secret mount lies under the data directory, the operator sets `GAMEPLANE_RCON_PROJECTED_PASSWORD=true` so the agent opens `/etc/gameplane/rcon/password` from the Secret mount. |
| `--rcon-enabled` | `true` (from env) | `GAMEPLANE_RCON_ENABLED` | Whether the game exposes RCON; `false` degrades RCON-backed endpoints gracefully |
| `--rcon-protocol` | `source` (from env) | `GAMEPLANE_RCON_PROTOCOL` | RCON wire protocol: `source` (Valve/Minecraft), `telnet` (7 Days to Die), `websocket` (Rust), `battleye` (DayZ/Arma), `satisfactory` (Satisfactory), `palworld` (Palworld), `nuclearoption` (Nuclear Option), `rest` (generic HTTP/JSON admin API, e.g. FiveM txAdmin or Farming Simulator 25), `cli` (container stdin/PTY); unrecognized falls back to `source` |
| `--game-log-path` | `` | — | Regular game log file for `/logs/tail` and `/logs/download`; absolute inside `--data-root`, or relative to it; no symlinks below root |
| `--tls-cert` | `` | — | Server TLS cert (PEM); if set, requires `--tls-key` and enables HTTPS + mTLS; exits with error if set without `--tls-key` or vice versa |
| `--tls-key` | `` | — | Server TLS key (PEM); must be set together with `--tls-cert` |
| `--tls-client-ca` | `` | — | CA bundle that signs API client certs (required if `--tls-cert` is set) |
| `--chown-uid` | `-1` | — | Game uid `/files/chown` may set; 0 or -1 disables chown (the operator adds it with the CHOWN capability and starts `/agent-chown`, the image's copy of the binary with the CHOWN file capability, because a non-root process loses capabilities the pod adds) |
| `--chown-gid` | `-1` | — | Game gid `/files/chown` may set besides the agent's own groups |
| `--chown-from-uid` | `` | — | Comma-separated former game uids whose entries go to `--chown-uid` at start, besides the agent ids that always do (see **Owner hand-over**) |
| `--hand-over-only` | `false` | — | Run the owner hand-over once in the foreground and exit: 0 when every entry moved, 1 otherwise. The operator's `agent-owner-move` init container uses it (see **Owner hand-over**) |
| `--server-uid` | `` | `GAMEPLANE_SERVER_UID` | Immutable owning GameServer UID; required for versioned gateway routes |
| `--server-name` | `` | `GAMEPLANE_SERVER_NAME` | Owning GameServer name (for status patches) |
| `--template` | `` | `GAMEPLANE_TEMPLATE` | GameTemplate name |
| `--game` | `` | `GAMEPLANE_GAME` | Game identifier (e.g., `minecraft`, `rust`, `satisfactory`) |
| `--capabilities` | `` | `GAMEPLANE_CAPABILITIES` | Declared game capabilities (JSON, from `GameTemplate.spec.capabilities`) |
| `--log-level` | `info` (from env) | `GAMEPLANE_LOG_LEVEL` | Log verbosity: `debug`, `info`, `warn`, `error` |
| `--cli-pipe` | `/var/run/gameplane/console.pipe` (from env) | `GAMEPLANE_CLI_PIPE` | Named FIFO pipe used by the `cli` RCON protocol to drive commands via container stdin/PTY |
| `--max-upload-bytes` | `21474836480` (20 GiB) | — | Size limit in bytes for one `/files/stream` upload, counting the resume offset plus the body (Helm `files.maxUploadSize`) |
| `--files-only` | `false` | — | Serve only `/files/*`, UID-scoped file operations, `/healthz` and metrics; console, logs, mods, players, RCON-backed routes, status, quiesce and the heartbeat are not started (see the file-only pod paragraph below) |

Resource usage env vars (set by the operator):

| Env var | Purpose |
|---------|---------|
| `GAMEPLANE_USAGE_PROC` | When `"1"`, enables proc mode (reads game process CPU/memory from `/proc`); otherwise falls back to cgroup mode |
| `GAMEPLANE_CPU_LIMIT_MILLICORES` | Game container's CPU limit (for usage percentage calculation) |
| `GAMEPLANE_MEM_LIMIT_BYTES` | Game container's memory limit |

**File-only pod (`--files-only`, spec 040)**

While a GameServer is stopped, the operator can run a short-lived `<gs>-files` pod. Its agent serves file routes, including [UID-scoped readiness](#versioned-gateway-targets), `/healthz` and the metrics listener. The agent runs no heartbeat, RCON polling or status writer. The pod mounts the data volume, agent TLS Secret and active mod volume. It has no RCON password, mod-portal credentials or service-account token.

### Endpoint groups (from mounted routes in cmd/main.go; openapi.yaml documents them in full)

**Outside the auth middleware, on the `--addr` control mux:**
- `GET /healthz` — Liveness probe; returns `200 ok`. Registered outside the auth middleware. In mTLS mode (always used by the operator) the TLS handshake requires a verified client certificate for every path, including this one.

**mTLS for the role `monitoring` only, on the separate `--metrics-addr` listener, not the control mux above:**
- `GET /metrics` — Prometheus metrics exposition. (F-216, canonical rationale;
  other mentions of F-216 elsewhere in the repo point back here.) A scraper
  must not hold a certificate that opens the control routes (console, files,
  RCON), so metrics have a listener of their own, and since spec 057 a
  certificate of their own: the control mux refuses the role `monitoring` and
  this listener refuses every other one. A refused caller is counted in
  `gameplane_tls_refused_callers_total{reason}`. An agent that still holds a
  certificate of the old agent CA refuses every scrape until the operator has
  given it a new one. `buildAgentContainer`
  (`operator/internal/controller/gameserver_controller.go`) declares the port
  as `metrics-tls` (9090); the plain port of earlier releases was named
  `metrics`, so Prometheus never tries TLS on a Pod that does not speak it. The network
  opens the port through the add-on's `serviceMonitors.scrapeNamespaceSelector`
  (`allow-prometheus-to-agent`).

**Protected (all require the certificate of a part that may use the route):**

| Endpoint | Method | Purpose |
|----------|--------|---------|
| `/files/list` | GET | List directory entries (`Entry` as in `/files/stat`); query param `path` (default `/`). New files and folders made by `/files/*` writes join the shared group (below). |
| `/files/read` | GET | Read file inline (small files only); query param `path` |
| `/files/download` | GET | Download file as attachment; query param `path` |
| `/files/write` | POST | Save an editor change at query parameter `path` within 30 seconds. The raw body is capped at 64 MiB. An oversized request returns 413. A failed body read leaves the previous file intact. Use `/files/upload` for longer transfers. |
| `/files/create` | POST | Create only; query param `path`; raw body capped at 64 MiB. An oversized request returns 413 without publishing the file. Atomically refuses any existing final entry with 409 `file already exists`, including directories, symlinks and concurrent creators. Shares rooted traversal and 0644 (0664 in the shared group)/no inherited access-ACL new-file policy. See [publication on shared storage](#publication-on-shared-storage) for filesystems without rename flags. Older agents return 404; clients must never fall back to `/files/write`. |
| `/files/upload` | POST | Upload one or more files to a directory; query param `path`; body is `multipart/form-data` with `files[]`; returns HTTP 400 if the destination directory or a destination file name is, or is reached through, a symlink |
| `/files/stat` | GET | One `Entry` (`name, path, size, mode, dir, modTime, uid, gid`) for query param `path`; a symlink is reported as itself unless `follow=true` follows the last component; 404 when missing; reserved names 400. 30 s bounded group. |
| `/files/chown` | POST | Query `path`, optional `uid` and `gid`; changes the owner and/or group of that one entry (never recursive). A symlink as the last component is followed inside the data root unless `nofollow=true` (SFTP lsetstat), which changes the link itself; the change itself is `fchownat(AT_SYMLINK_NOFOLLOW)` on the resolved entry. Allowed owners: `--chown-uid` and the agent's own uid; allowed groups: `--chown-gid`, the shared group and the agent's own gid; anything else (root included) is 403 `owner not allowed`. 501 when the agent has no `--chown-uid` (the operator passes it with the CHOWN capability, never under the restricted workload profile or for an unknown or root game uid). 30 s bounded group. |
| `/files/rename` | POST | Send `{from, to, overwrite}`. Both parents must exist (404). The scoped agent checks both canonical paths, moved descendants and any replacement with `FilePolicy.AllowsRename` and the live entry types. Root and reserved names are invalid (400). With `overwrite=false`, `RENAME_NOREPLACE` returns 409 if the destination exists. The rooted rename uses file descriptors and a 30 s timeout. |
| `/files/stream` | PUT | Raw body to query param `path`, optional `offset=N` (resume): the first N bytes of the existing file (N ≤ its size, else 416) are copied into a temp file in the target directory, then the body is appended; the agent syncs the staged file before publication. Any error or client cancel removes the temp file and leaves an existing file unchanged. Limit `--max-upload-bytes` (default 20 GiB) counts offset + body (413); every upload must leave 64 MiB (`streamHeadroomBytes`) free beyond the bytes other in-flight uploads have reserved. With a Content-Length it reserves offset + Content-Length and is refused with 507 before writing when that does not fit above the floor; the reservation shrinks by each byte written and the rest is released when the upload finishes. Without a Content-Length (chunked, as SFTP writes are) it reserves the resume offset plus one 8 MiB chunk (`streamRecheckBytes`) under the same rule, then claims each further 8 MiB chunk before copying it, and is aborted with 507 mid-copy when a chunk does not fit. The floor is best-effort: the game and other writers are not counted and quotas are not visible. No request timeout (transfer route). Spec 040. |
| `/files/setattr` | POST | Query `path` plus optional `mode` (octal, at most 0777; setuid, setgid and sticky are not settable and a folder keeps its setgid bit), `atime` and `mtime` (Unix seconds), `size` (truncate or extend a regular file; extending reserves disk space like uploads; the root or a folder is 409) and `nofollow` (default false: the last component is followed). Applied in the order size, mode, times; times use `AT_SYMLINK_NOFOLLOW`. A bad attribute is 400 `invalid attribute`; a size over `--max-upload-bytes` is 413. The agent has no `CAP_FOWNER`, so chmod and utime on a file it does not own fail with a permission error (403). 30 s bounded group. |
| `/files/statfs` | GET | Query `path`; JSON `{blockSize, fragmentSize, blocks, blocksFree, blocksAvailable, files, filesFree, nameMax, readOnly, id}` of the volume that holds the path. |
| `/files/symlink` | POST | Query `path` (the new link) and `target` (non-empty, at most 4096 bytes, no NUL). The target must be relative, may not climb above the data root when read from the link's real folder, and may not name a reserved entry (400 `path escapes root` / `dotfile access denied`). An existing name is 409. |
| `/files/link` | POST | Hard link: query `path` (the new name) and `target` (an existing entry). Both must be inside the data root; a folder is 409; an existing name is 409. |
| `/files/readlink` | GET | Query `path`; JSON `{"target"}`. 409 when the entry is not a link. |
| `/files/editopen` | POST | Open an edit session for writes that are not one sequential upload. Query `path`, `keep` (copy the existing file into the temp copy) and `excl` (refuse an existing file with 409). Returns `{"id"}`. At most 256 open sessions per agent (503); a session idle 15 minutes is aborted. Nothing is visible at the target until commit. Reserved names are 400. |
| `/files/editwrite` | PUT | Query `path`, `id`, `offset`; writes the raw body at that offset. No request timeout (streams). Limit `--max-upload-bytes` (413); disk space is reserved per chunk like `/files/stream` (507). Unknown id or a different path is 404. |
| `/files/editread` | GET | Query `path`, `id`, `offset`, `length` (at most 1 MiB); reads from the temp copy. |
| `/files/editstat` | GET | Query `path`, `id`; the size of the temp copy. |
| `/files/edittruncate` | POST | Query `path`, `id`, `size`; truncates or extends the temp copy (413 over the limit, 507 when disk space is short). |
| `/files/editsync` | POST | Query `path`, `id`; fsync of the temp copy. |
| `/files/editcommit` | POST | Query `path`, `id`. Replaces existing contents by atomic rename under the usual write checks. An exclusive create uses [no-replace publication](#publication-on-shared-storage) and returns 409 on collision. |
| `/files/editabort` | DELETE | Query `path`, `id`; drops the session and leaves the old file unchanged. A session nobody uses for 15 minutes is aborted the same way; a dropped connection does not end it by itself (the SFTP server sends `editabort` when its client goes away). A commit after a failed write or truncate is refused (409) and aborts the session. |
| `/files/mkdir` | POST | Create directory (recursive); query param `path` |
| `/files/delete` | DELETE | Delete file or directory; query param `path`, optional `recursive` (boolean), optional `type` (`file` or `dir`, not with `recursive`): `type=file` refuses a directory and `type=dir` refuses anything else with 409, checked by the one `unlinkat` call that removes the entry, so the type cannot change between check and delete (SFTP `rm` and `rmdir` send it); any other `type` is 400. A removal the kernel refuses answers 403 `permission denied: <path>`, naming the entry that blocked it; a folder on the way to `path` that refuses access answers a plain 403 `forbidden` |
| `/logs/tail` | GET | Follow the game log over WebSocket. `from=start` begins at the first line and `from=end` (default) begins at EOF. A positive `tail` replays the last N lines once, capped at 20,000 lines and 4 MiB. |
| `/logs/live` | GET | Follow new game log lines only. Ignore replay parameters and seek to EOF on every open, including after rotation. |
| `/console` | GET | Duplex console over WebSocket; client sends `{ kind: "cmd", body: "<command>" }` (JSON), server replies `{ kind: "out"\|"err", body: "<response>" }` |
| `/players` | GET | Current online player count and names; response: `{ online, max, players[], asOf, capabilities }`. `online`/`max` are `-1` when unknown (RCON disabled, or no recognized player-list format) — the sole "unknown" representation, never `0`. |
| `/players/kick` | POST | Kick a player; request: `{ name, reason? }`; response: `{ ok, raw? }`; 501 if unsupported; reason is validated with the gameaction input policy (no control characters, no ``; & \| $ ` \ " '``), max 256 bytes (excess truncated); 400 on violation |
| `/players/ban` | POST | Ban a player; request: `{ name, reason? }`; response: `{ ok, raw? }`; 501 if unsupported; reason is validated with the gameaction input policy (no control characters, no ``; & \| $ ` \ " '``), max 256 bytes (excess truncated); 400 on violation |
| `/players/unban` | POST | Lift a ban; request: `{ name }`; response: `{ ok, raw? }`; 501 if unsupported |
| `/players/banned` | GET | Currently banned players; response: `[ { name, reason?, source? } ]`; 502 if RCON unavailable |
| `/players/operators` | GET | Configured operators as `[ { name, uuid? } ]`, alphabetically by name, from the JSON file the module declares in `players.operators` (`ops.json` for a Minecraft Java module that declares none), under the data root and independent of RCON. Missing file gives `[]`; malformed, oversized or unsafe files give generic 502. Other games return 501. No caller-supplied path or operator writes. |
| `/quiesce` | POST | Pause auto-saves before snapshot; response: `{ quiesced, reason? }` (boolean, reason optional); unsupported games return `quiesced: false` with a reason |
| `/unquiesce` | POST | Resume auto-saves after snapshot; response: `{ quiesced, reason? }` |
| `/v2/pods/{uid}/identity`, `/v1/pods/{uid}/identity` | GET | Operator preflight: 204 only when `{uid}` matches `GAMEPLANE_POD_UID`; never mutates game state |
| `/v1/pods/{uid}/quiesce`, `/v1/pods/{uid}/unquiesce` | POST | Pod-bound backup RPCs with the same response contract as the legacy routes; reject missing/mismatched Pod UID with 404 before RCON |
| `/v2/pods/{uid}/quiesce`, `/v2/pods/{uid}/unquiesce` | POST | Verified backup RPCs. HTTP 200 requires `outcome: paused` with `quiesced: true`, or `outcome: resumed` with `quiesced: false`. Each reply must match, as a whole, the pattern the module declares for that command in `quiesce.replies`; a Minecraft Java module that declares none gets the built-in vanilla English replies, including already-on/off retries. Sequences with a command whose reply is unknown return `outcome: unsupported`, `quiesced: false` and a reason without issuing commands. The whole sequence, including rollback, excludes other agent RCON calls. |
| `/v2/pods/{uid}/flush` | POST | Minecraft Java checkpoint without pausing saves; mounted only when the template declares `backupFlush: minecraft-save-all` and no quiesce sequence |
| `/lifecycle/stop` | POST | Run stop sequence before scale-to-zero; RCON connection drop is the expected outcome |
| `/scoped/actions/run` | POST | The API sends `{ id, definition, params? }`. An unknown ID returns 404. A missing or mismatched definition or an explicit non-RCON transport returns 409. Duplicate JSON keys, nulls, non-string parameter values and undeclared parameters return 400 before dispatch. Omitted parameters use their declared defaults. The agent returns `{ ok, raw? }` internally. The [public API](../api/specs.md#named-game-actions-spec-039) limits the reply. |
| `/actions/run` | POST | Legacy agent route accepting `{ id, params? }` without a definition check. Scoped requests never retry here. |
| `/status` | GET | Legacy game metrics as `[ { id, displayName?, value, unit? } ]`. |
| `/v1/targets/{uid}/scoped/status/v1` | GET | The panel sends one `metric={id}:{definition}` query parameter per selected readout. Returns `[ { id, definition, value } ]`, or 204 when no samples are available. |
| `/mods` | GET | List installed mods; response: bare JSON array `[ { name, size, modTime, meta? } ]` |
| `/mods/install` | POST | Install a mod; request: `{ url, name?, replaces?, meta? }` (no `version` field; `meta` carries the registry identity) |
| `/mods` | DELETE | Uninstall a mod; query param `?name=` (not a JSON body) |
| `/mods/upload` | POST | Upload a mod archive; body is multipart/form-data |
| `/logs/download` | GET | Download the full game log file as an attachment |
| `/logs/history` | GET | Read back from EOF or the opaque `before` cursor. Each page returns up to 100 lines and 64 KiB of text. A long line may span pages. The cursor binds to the file identity, byte offset and full preceding 64 KiB window. A different inode, missing range or changed window returns 409. An in-place rewrite that leaves the observed bytes identical is indistinguishable from an append. Live records over 32 KiB carry a truncation marker; initial live replay reads the last 4 MiB. |
| `/players/whitelist` | GET | Currently whitelisted players; response: bare JSON array of names (`[]` if whitelist management isn't supported or RCON is disabled) |
| `/players/whitelist/add` | POST | Add a player to the whitelist; request: `{ name }`; response: `{ ok, raw? }` |
| `/players/whitelist/remove` | POST | Remove a player from the whitelist; request: `{ name }`; response: `{ ok, raw? }` |

All endpoints on the `--addr` control mux, except `/healthz`, return `403 Forbidden` to a part that may not use the route. `/healthz` is outside the auth middleware: in mTLS mode (always used by the operator) the TLS handshake still requires a verified client certificate for it, as for every path. `/metrics` is not on that mux at all — it lives on the separate `--metrics-addr` listener, which has no auth of its own.

## Archive workers (spec 041)

Entry: `agent/cmd/main.go` dispatches `agent archive-worker <mode> ...` to `archive.Main` (`agent/internal/archive/main.go`) before the sidecar's own flags are parsed. The operator starts these short-lived workers in its own Pods (`BackupExport` and upload Restore); they are not part of the game pod's sidecar. Modes: `export`, `receive`, `copy`, `rollback`.

Common flags: `--uid` (required; the worker serves only paths carrying its own UID), `--addr` (default `:9443`), `--cert`, `--key`, `--client-ca` (mTLS; with a named certificate only `api` and `gateway` are let in), `--idle-timeout` (default 10m), `--termination-log` (default `/dev/termination-log`). Each run writes one JSON outcome to the termination log, success or failure. `server.go` routes only the exact expected path; anything else is 404.

- **export** (`export.go`, `transcode.go`): serves `GET /export/<uid>` once. Environment: `ARCHIVE_SNAPSHOT_ID`, `ARCHIVE_FORMAT` (`tar.gz` or `zip`), `ARCHIVE_MANIFEST` (the operator-built manifest, written first in the archive as `gameplane-backup.json`), plus the restic repository variables. The worker runs `restic dump <snapshot> / --archive tar --retry-lock 10m` and transcodes the tar stream into the requested format, laying each captured volume under its own folder. The first bytes are held back so an early failure is a 502, not a truncated 200. A failure after the response starts aborts the connection. The worker exits 0 only after a complete download. The error in the termination log also carries restic's exit error and the tail of its stderr, never sent to the client.
- **receive** (`receive.go`): accepts one `PUT /upload/<restore UID>` with a required `Content-Length`. Environment: `ARCHIVE_FORMAT`, `ARCHIVE_DECLARED_BYTES`, `ARCHIVE_MAX_UNPACKED_BYTES`, `ARCHIVE_STAGING_DIR`, optional `ARCHIVE_PLAIN_TEMPLATE` (set for a plain archive). The body must be exactly the declared size; a longer body aborts the request. The file is written and fsynced to the staging volume, then unpacked by the safe unpacker. The summary goes to the termination log: `kind` (`gameplane` or `plain`), `manifest`, `unpackedBytes`, `volumes`, `zipPermissionsReset`, `error`. The operator reads that summary and applies the FR-013 checks.
- **copy** (`copy.go`): environment `ARCHIVE_COPY_VOLUMES`, `ARCHIVE_STAGING_DIR`, optional `ARCHIVE_COPY_ABSOLUTE_LINKS` (`true` copies symlinks with an absolute target, otherwise they stop the copy) and optional `ARCHIVE_COPY_DROP_TOP_FOLDER` (one folder name, valid with exactly one volume: the copy source is then `<staging>/volumes/<name>/<folder>`, so the folder's contents land at the top of the target). Every named volume is opened and checked before any target is emptied, so a volume that is missing or does not fit leaves every target as it was. A staged tree is measured in the target filesystem's blocks: regular files count their size rounded up to whole blocks, directories and symlinks one block each, every entry one inode. It must fit the mount's total blocks and inodes. Then the replacement is replayed in order, per filesystem (targets on one device share its space): starting from the blocks and inodes the worker can use (statfs `f_bavail` and `f_ffree`, which leave out root-reserved blocks), each target adds what clearing it frees (the allocated blocks and inodes of its current entries, a hard link counted once, the root `lost+found` left out), and its staged tree must fit in what is left at that point. A mount reporting no inodes gets no inode check. Quotas and other writers are not visible, so a copy can still run out of space after its target was cleared; the check refuses every restore that cannot fit. With a dropped top folder, every symlink in that folder must keep its target inside the folder (a `..` may not climb above it) and may not point through another symlink, even one that stays inside, otherwise the copy is refused before the target is touched. For each named volume it empties the target mount (entries are removed through the mount's descriptor, so a symlink is removed, not followed), then copies `<staging>/volumes/<name>` into it, preserving modes, symlinks and mtimes. The mount point keeps its own mode and times when the worker may not change them (it is often owned by root). Owner is left to the Pod's fsGroup. Every operation goes through root-scoped handles, so no name resolves outside source or target. Failure writes the reason to the termination log; the operator then leaves the server stopped.
- **Safety copy and rollback** (`safety.go`, spec 048): with `ARCHIVE_COPY_SAFETY=true` the copy run first refuses a read-only staging mount, then opens and preflights every volume as above, and only then copies each target's current tree to `<staging>/safety/volumes/<name>` (the same root-scoped copy, absolute symlinks kept as they are, named pipes recreated, Unix sockets left out, the root `lost+found` skipped), then opens every saved file, so a copy the worker cannot read back fails the run before any target changes. Before that it checks that the staging filesystem's usable blocks and inodes hold the allocated blocks and inodes of every target, else it fails with `the temporary upload volume has no room for a safety copy of <volume>`. A target entry the worker cannot read fails the run as `volume "<name>": safety copy: ...` naming the entry; the safety folder is deleted and no target has changed. Progress is kept in `<staging>/safety/journal.json` (`version` 1; run `taking`, `copying`, `rolling-back`, `rolled-back`, `done`; per volume `Saving`, `Saved`, `Replacing`, `Replaced`, `Restoring`, `Restored`), written to a temp file, synced, renamed and the folder synced. A volume is `Replacing` before its target is cleared. When a replace fails, every `Replacing` or `Replaced` volume is cleared and copied back from its safety tree. The `ARCHIVE_SOURCE_GAME_BUILD` check runs after the journal is read, only for a fresh run. A staging volume that cannot be opened, or a journal that cannot be read, reports `rollback-failed`: whether a target changed is unknown. A run that finds a journal resumes it: `done` reports success, `taking` or an untouched `copying` starts again, anything that touched a target rolls back and never copies over it. The termination message adds `safetyCopy` (`removed`: no target changed or all were replaced; `rolled-back`; `rollback-failed`, with `rollbackError`) and `restoredVolumes`; a run without `ARCHIVE_COPY_SAFETY` leaves the key out. The `rollback` mode reads only the journal and the safety trees: it restores every `Replacing`, `Replaced` or `Restoring` volume, reports `rolled-back` (exit 0) or `rollback-failed` (exit 1), reports `removed` when there is no journal (no target was touched), and refuses a journal of another version, with an unknown state, or naming a volume outside `ARCHIVE_COPY_VOLUMES`.

**Manifest** (`manifest.go`): `gameplane-backup.json` with `formatVersion` 1. Reading is capped at `maxManifestBytes`. A `formatVersion` above 1 fails with `ErrNewerFormat` ("made by a newer Gameplane"), so the upload is refused.

**Unpack safety rules** (`unpack.go` and `unpack_extract.go`, applied to tar.gz and zip alike; SC-005):

- Refused with an error that names the entry: absolute names, names containing `..`, symlinks whose target escapes the unpacked root (absolute or out-of-tree `..` chains; for absolute targets see the next rule), hard links to anything outside the archive, device files and FIFOs, content above `ARCHIVE_MAX_UNPACKED_BYTES`, and more entries than the staging volume has inodes (the cap is the staging filesystem's total inode count; a filesystem reporting none gets no cap). A hard link to a file extracted earlier counts against the cap again, because the copy is made on restore.
- An archive with a Gameplane manifest keeps symlinks with an absolute target as they are, inside a volume folder only (`volumes` and `volumes/<name>` can never be such links): the export copies the links of the server's volume unchanged. A plain archive with one is refused. The operator passes the same choice to the copy worker as `ARCHIVE_COPY_ABSOLUTE_LINKS=true`. The manifest is not signed, so a hand-made archive can carry one; safety does not rest on it. Neither worker follows a link, and the agent resolves every link of a data volume inside the data root.
- Every write walks from the root directory descriptor with `openat(O_NOFOLLOW)`, so an earlier entry's symlink cannot redirect a later write. An existing entry of the same name is unlinked, never followed.
- Symlink targets are checked against the tree extracted so far. A `..` step that follows a missing component or a symlink is refused, because a later entry could still change it.
- Layout: a Gameplane archive (manifest first) is placed under `volumes/<name>/` as the manifest lists. Any other archive goes under `volumes/data/` as it is. When every entry sits in one top folder, the summary names it in `topFolder` and the folder stays in place: the user chooses at review whether to keep it, and the copy applies that choice.
- Zip archives carry no Unix modes: files and directories get the fixed defaults (`zipFileMode`, `zipDirMode`), and the summary sets `zipPermissionsReset`.
- Directory modes from the archive are applied last, deepest first, so a restrictive parent cannot block its children.

**Tests:** `*_test.go` and `*_gaps_test.go` next to each file; the unsafe-archive cases of spec SC-005 are covered by the unpack tests.

### SSH helper for sftp: backup repositories

restic reaches an `sftp:` repository by running `ssh <host> [-p port] [-l user] -s sftp`. OpenSSH's client exits when the process user id has no `/etc/passwd` entry (the restic Jobs run as 65532 or the server's applied user), and the archive worker image has no `ssh`. The operator therefore runs `/agent install-ssh <dir>` in an init container, which copies the agent binary to `<dir>/ssh`, and puts `<dir>` first on `PATH` in every restic container (`operator/internal/controller/backup_repo_access.go`). When the binary runs as `ssh`, `cmd/main.go` hands its arguments to `internal/sshshim`:

- Only the command line above is accepted; any other option, or a subsystem other than `sftp`, exits 255. A user is required.
- It authenticates with `/gameplane-ssh/ssh-privatekey` and accepts only a host key listed for `host:port` in `/gameplane-ssh/known_hosts` (`knownhosts.New`), limiting the negotiated host key algorithms to the pinned key types. There is no trust-on-first-use and no way to skip the check.
- It pipes the `sftp` subsystem to stdin/stdout and exits 0 when the session ends.

### Installed game build

`/agent recovery-build <primary-mount>` calls `internal/recoverybuild` to read the installed build. A valid module marker takes precedence over a completed Steam app manifest. The command prints the identity on success. Missing or ambiguous evidence yields empty output. Malformed evidence makes a live or restore inspection fail. Backup capture can record the build as unavailable and still preserve the world. [Module marker and Steam manifest contract](../docs/module-authoring.md#installed-game-build)

For an uploaded archive with `ARCHIVE_SOURCE_GAME_BUILD`, the copy worker inspects the target primary volume before it clears any destination. An inspection error or a different build of the same identity kind returns a failed copy with an empty `copiedVolumes` list. A blank target or two different identity kinds permit the copy with compatibility unknown.

## Key invariants

- **Every protected request is authenticated**: The `auth` package gates all protected game-data routes (`/files`, `/logs`, `/console`, `/players`, RCON) by the certificate of the caller. The documented public endpoints (`/healthz` on the control mux, `/metrics` on its separate listener, for the role `monitoring`) are the only exceptions; see above.
- **File write access**: `files.write` and `files.savePart` publish replacements owned by the unprivileged agent. For a different original owner, a Linux POSIX access ACL preserves that exact UID's owner permissions. The original group and all existing effective named-user, named-group and other permissions are retained; widening the ACL mask never revives previously masked grants. Subsequent edits retain this ACL. New files use `0o644` (`0o664` when the agent has a shared group, see **New files join the game's group**) and do not inherit extra named grants. Replacing another UID's file requires POSIX ACL support; preserving the original group requires that group to be available to the agent. Unsupported access metadata, a refused group change, or a detected concurrent regular-file replacement returns a conflict and leaves the previous file intact. This does not add privileges or grant access to other users. As with ordinary rename-based writes, an external process can still replace the destination after the final metadata check; callers must coordinate concurrent writers.
- **Cross-UID file access regression**: The amd64 agent CI job runs `TestFileAccessAcrossUIDs` from a compiled test binary under a root harness. The harness launches capability-free agent UID 65532 and game UID 1000 subprocesses, checks writes and multipart uploads over real game-owned `0600`/`0644` files, verifies masked named-user/group access, and verifies atomic failure. The normal unprivileged suite skips this harness; production privileges are unchanged.
- **Direct mod file permissions**: Non-extracted mod uploads and downloads are set to `mods.moduleFileMode` (`0o644`) before publication. Extracted mod files remain covered by the existing world-readable invariant.
- **RCON is a lower-trust boundary**: The agent uses `netguard.IsAllowed()` for WebRcon dial operations (permissive, allows loopback and private addresses on the assumption game servers run inside the cluster), and `netguard.IsPublic()` (strict, public addresses only) for mod-install downloads, assuming modules are less trusted than the operator.
- **Independent validation**. The API uses `gameaction.DecodeScopedRequest` and `gameaction.ResolveScoped` before dispatch on either transport. The agent repeats both checks on scoped RCON requests. It rejects ambiguous JSON, undeclared inputs and duplicate parameter declarations, checks required fields, and enforces the length and character limits. Kick and Ban reasons use `gameaction.CheckText` too.
- **No persistent storage**: The agent has no database. GameServer status patches flow through the operator; all transient state (WebSocket streams, RCON sessions) is in-memory.
- **Path confinement via chroot-style resolution and per-component validation**: The `files` package validates the requested path lexically in `resolve()` (direct traversal: `..`, `/`, absolute paths; reserved names are rejected with HTTP 400 `dotfile access denied`: names starting with `.gameplane` and the temp names `.write-`, `.create-`, `.upload-`, `.stream-`, `.edit-`, `.archive-`, `.manifest-`, `.ex-`, `.up-`, `.dl-`). Other dotfiles such as `.env` are ordinary files. It then resolves the path with `openat2` on the data-root descriptor using `RESOLVE_IN_ROOT|RESOLVE_NO_MAGICLINKS`, so a symlink with an absolute target or `..` resolves inside the root and never leaves it. Intermediate components are always followed; the last component is followed by operations that act on the target (list, read, download, write, upload, stream, setattr, `stat` with `follow=true`, statfs) and not by operations on the entry itself (delete, rename, mkdir, chown with nofollow, lstat, readlink, create-only writes). A resolved path that lands on a reserved name is refused too, also as a link target. The resolved real path is then walked with `openat(O_NOFOLLOW)` per component (directories also `O_DIRECTORY`) on a directory descriptor opened on the data root (`rooted_linux.go`), so a link swapped in after resolution is refused with HTTP 400 (`path escapes root (symbolic link in path)`) instead of followed. A kernel without `openat2` (before 5.6) answers 400 for any path through a link. Reads, writes, creates, deletes and listings use the descriptors they obtained (`fstatat`, `mkdirat`, `unlinkat`, `renameat`, `ServeContent` on the opened fd) and never re-open a path string, so replacing a checked directory or file with a symlink between validation and use cannot move the operation outside the root; a delete removes a symlink as the link it is and a recursive delete never follows links. The data-root path itself is the one trusted, followed component (it may be a symlink). `savePart` rejects reserved upload filenames; `/files/list` excludes reserved names from its output and a delete refuses trees containing them. For mod files, see [Scoped mod installs](#scoped-mod-installs).
- **WebRcon dials through netguard**: `rcon/websocket.go`'s `ensureLocked()` method dials the Rust WebSocket using `netguard.IsAllowed()` dial policy for defense-in-depth, allowing loopback and private addresses (since game servers legitimately run inside the cluster) while blocking the ranges `netguard.IsAllowed` rejects (link-local, multicast, NAT64/6to4).
- **WebRcon dial errors are redacted**: On dial failure, `ensureLocked()` strips the URL path (which carries the escaped password) from any `*url.Error` via `redactURLErr`. If the redacted message still contains the password in raw, path-escaped, or query-escaped form (`errorLeaksSecret`; passwords shorter than three characters are not checked), it returns a generic `connection failed` error without the original cause; otherwise it wraps the redacted error with `%w` so `errors.Is`/`errors.As` still work.
- **Agent-created directories are 0755 without a shared group**: `files` (mkdir, upload and write ancestors) and `mods` (mods dir, archive extraction dirs) create directories 0o755, matching the 0o644 files (a `files` write with a shared group then sets 0o775, see the next invariant), because the game container runs as a different uid and on templates without an fsGroup reaches the shared volume only through the "other" bits. The gosec G301 finding for these two files is scoped in `.golangci.yml`.
- **New files join the game's group**: at start the agent takes its one supplementary group other than its primary group as the game's filesystem group (the pod `fsGroup`; the operator sets no other supplementary group). When there is one, every file and folder a `files` write creates (mkdir, upload, stream, create, write, and folders made on the way) gets that group with mode 0o664 (files) or 0o775 (folders), so the game container (another uid in the same group) can change, rename or delete what was uploaded. A new folder keeps the set-group-ID bit it inherited (Kubernetes sets it on `fsGroup` volumes), so what the game creates inside also joins the group. Without a shared group, new entries stay 0o644 and 0o755. Replaced files keep their group, mode and owner access as described under **File write access**. The agent changes an owner only through `/files/chown` and the owner hand-over below, both off unless the operator passed `--chown-uid`.
- **Owner hand-over**: with `--chown-uid`, the agent walks the data root once in the background at start (`files.HandOver`): entries owned by an agent uid (65532, 643143, its own) or a `--chown-from-uid` take `--chown-uid`, and entries in an agent group take `--chown-gid` when set. It never follows a symbolic link, skips reserved names, keeps going past an entry it cannot change and logs how many it changed. A folder whose content was not all handed over keeps its owner and group, so a 0700 folder still lets the agent in when a later walk finishes the job. A folder it moves but cannot enter (a 0700 folder of a former game uid) first becomes the agent's own, then goes to the game once its content is done; a folder it cannot enter and does not move (the game's own, including one a walk already finished) is skipped while the game runs, so repeating the walk never fails on finished work. Before the game starts (`--hand-over-only`, `files.HandOverBeforeStart`) a game folder it cannot enter is taken for the time of the walk and given back, so former-uid files an older walk left inside one are moved too. After a change of game uid the same walk first runs to completion with `--hand-over-only` in the `agent-owner-move` init container, so the game never starts on files of the former uid: a failed walk exits 1 and the kubelet retries it.
- **Partial uploads never linger, and never destroy an existing file**: `files.savePart` writes to a temp file in the destination directory and publishes it at the final name only once the copy succeeds. A save that fails after the temp file is opened — a source read error, an `io.ErrUnexpectedEOF` from a truncated multipart body, or an over-the-limit part — removes only the temp file, so a client abort mid-upload can't leave a half-written file where a later `/files/read` or `/files/download` would serve it as complete, and can't delete a file that already existed at that name. `/files/stream` follows the same staging rule, including resumed uploads.
- **Symlink handling on upload**: `files.savePart` (multipart `/files/upload`) refuses a symlink as the destination file name with HTTP 400 (`errLinkTraversal`, or `errDotfile` when the link points at a reserved name), leaving the link untouched; links in the destination folder path are followed inside the root (chroot-style resolution). This differs from `/files/stream`, `/files/write` and edit sessions, which follow a final link inside the root and write its target. Regular (non-symlink) files are overwritten by a successful upload through an atomic `renameat` in the same directory descriptor.
- **Extracted mod files stay world-readable**: `mods.moduleFileMode` is `0o644`, not a tighter `0o600`, because the mods volume is shared with the game container, which runs as whatever uid its image needs — a different uid than the agent's own. At `0o600` the game process couldn't read its own mods. This is the rationale behind the `.golangci.yml` gosec G302 exclusion scoped to `agent/internal/mods/mods.go`.
- **Uploaded backup archives are checked end to end**: the archive worker (`archive.Unpack`, spec 041) reads a tar.gz to its gzip trailer, so a bad CRC32 or size, a missing trailer, or non-zero data after the tar end marker refuses the archive; zero padding after the end marker is accepted up to 1 MiB (`maxTarTrailerBytes`), so trailing padding cannot cost more decompression than that. A hard link entry must name an already extracted regular file: a name later replaced by a symlink or directory is forgotten, and the on-disk target is checked with `fstatat` before `linkat`.
- **Resource usage is in-pod**: The `usage` package reads from `/proc` or cgroups; no external metrics pipeline required. Cgroup mode is a fallback for older clusters; proc mode (default in production) requires the operator to set `ShareProcessNamespace: true`.
- **Module capabilities drive commands**: Game-specific commands (players, quiesce, lifecycle, status, actions) read their config from `--capabilities` (JSON unmarshaled into `caps.Spec`). New games using the supported command protocols require no agent code change. Player-list format parsers are built-in protocol adapters.
- **Operator identities:** the reader is enabled when the module declares `players.operators` (`file`, `nameKey`, `idKey`), or for `minecraft-java` with the built-in `ops.json`, and an agent data root. Player snapshots advertise `capabilities.operators` even when RCON is disabled; other moderation remains template-driven. Reads reuse the file browser's descriptor-relative confinement, reject symlinks and non-regular files, and are capped at 1 MiB. Only the declared name and ID keys leave the agent, not permission levels or any other key.
- **Backup process identity**: The operator injects `GAMEPLANE_POD_UID` from `metadata.uid` through the DownwardAPI. Pod-bound backup routes require the existing mTLS authentication and check this UID at the final network hop, including when the Service resolves to a replacement pod. Missing UID fails closed. Deploy the updated agent image and allow pod rollout when upgrading the operator; older agents return 404 and the operator does not fall back to unbound routes. Legacy endpoints remain available to existing callers during rollout.
- **RCON connection errors are graceful**: A lost RCON connection does not crash the agent. `console`, `players`, `quiesce`, and `lifecycle` handlers catch connection errors and return appropriate HTTP status (e.g., `502 Bad Gateway`).
- **Source RCON sends complete frames**: Each AUTH or command frame is submitted in one socket write, with its existing byte-size limit, request ID, type, body, and two NUL terminators preserved. This avoids separate header-only writes rejected by vanilla Minecraft's RCON reader. A short write is an error and drops the connection without replaying the command. Dialing has a five-second limit; authentication has an absolute ten-second limit including continuous preamble packets. Healthy idle completion permits connection reuse; aggregate response overflow or absolute command deadline exhaustion discards partial output and drops the connection.
- **Log streams are tail-only**: The `logs` package does not support random-access reads. It streams from the current end (live mode) or from file start (backlog mode); clients must handle partial output and reconnection.

## Dependencies

### Internal

- **`netguard`** (sibling module): SSRF dial-guard for egress validation. Agent uses `IsPublic()` for mod downloads and `IsAllowed()` for WebRcon dials. Operator uses `IsAllowed()` (permissive for git/http ModuleSource fetches).
- **`gameaction`** (sibling module): Console-injection guard and command-template renderer. Agent calls `Resolve()` on RCON action inputs independently.
- **`gp-module`** (sibling module): `pkg/serveraccess`, the server access definitions and file policy the access-checked routes apply.

### External

| Module | Version | Purpose |
|--------|---------|---------|
| `github.com/go-chi/chi/v5` | v5.5.0 | HTTP router |
| `github.com/coder/websocket` | v1.8.17 | WebSocket library for the console, log tail and Rust WebRcon |
| `k8s.io/apimachinery` | v0.37.4 | Kubernetes types for status patches |
| `k8s.io/client-go` | v0.37.4 | Kubernetes client for heartbeat (GameServer status patches) |
| `github.com/prometheus/client_golang` | v1.25.0 | Prometheus metrics (`/metrics` endpoint) |
| `golang.org/x/sys` | v0.51.0 | Linux system calls (`openat2`, `renameat2`, `linkat`) |
| `golang.org/x/crypto` | v0.62.0 | SSH client and `known_hosts` check for the sftp: repository helper |
| `sigs.k8s.io/json` | v0.0.0-20250730193827-2d320260d730 | Strict JSON decoding of the installed-mods manifest |

The agent, operator and api modules all use `k8s.io/apimachinery`/`k8s.io/client-go` v0.37.4; each module resolves its own version, so patch versions can drift between them as Dependabot bumps one module at a time.

## Data & persistence

- **Game data volume** (`--data-root`, typically `/data`): A PVC mounted read-write. The agent's file I/O operations are confined here; no access to system paths or other volumes.
- **GameServer status**: Patched periodically by the `heartbeat` goroutine via the Kubernetes API. The agent holds no local copy; the operator is the source of truth.
- **RCON sessions**: In-memory only. Each RCON protocol implementation holds a connection pool or singleton:
  - `source`: Single TCP stream with Valve request ID sequencing.
  - `telnet`: Line-based TCP console.
  - `websocket`: Rust WebRcon protocol.
  - `battleye`: UDP-based CRC32 packet framing.
  - `satisfactory`: HTTPS JSON function-call API with session token.
  - `palworld`: HTTP Basic REST admin API.
  - `nuclearoption`: Dedicated TCP stream for Nuclear Option remote command protocol. One 30-second deadline bounds dialing, request writes, and response reads; responses are capped at 10 MiB. A timed-out partial exchange closes the connection before the next command.
  - `rest`: Generic HTTP/JSON REST console client with lazy auth (`PassFn`), 1 MiB bounded body read, configurable timeouts, auth failure cooldown, and loopback TLS protection. Provides adapters for FiveM (txAdmin: `POST /fxserver/commands`, bearer/X-TxAdmin-Token, `{"action":"console","parameter":"<cmd>"}`), Farming Simulator 25 (`POST /api/console`, Basic auth, `{"command":"<cmd>"}`), and generic REST (`POST /api/command`).
  - `cli`: Container stdin/PTY / local execution client (Option A in [OPEN-DECISIONS.md](../specs/done_015-top-steam-game-modules/OPEN-DECISIONS.md)). Drives commands via named FIFO pipe (`GAMEPLANE_CLI_PIPE`) without requiring remote TCP networking or password secrets, while web console continues to attach via pod-attach PTY.

## Security considerations

- **mTLS only**: every connection to the control port needs a client certificate signed by `--tls-client-ca`. There is no token and no plain HTTP fallback.
- **SSRF guard on mod downloads**: `netguard.IsPublic()` gates every mod download dial; private or loopback registries are rejected regardless of `allowedHosts`, which only narrows the host allowlist.
- **Console-injection guard on RCON actions**: `gameaction.Resolve()` validates action inputs independently on the agent side; control characters, oversized inputs, and required-parameter validation prevent blind command injection. Kick/ban reasons go through the same guard (gameaction.CheckText) before being rendered into the module's .Reason template variable.
- **Path-traversal protection**: The `files` package rejects `..` and reserved names, resolves symlinks inside `--data-root` only (chroot-style, never out of it); all I/O goes through descriptors rooted at the data directory, so it is also safe against a path being swapped for a symlink after validation (race-oriented tests cover this).
- **No half-written uploads, and no lost files on a failed write**: see *Partial uploads never linger* under [Key invariants](#key-invariants). The temp file is created, chmodded, fsynced and renamed through the same parent directory descriptor.
- **Extracted mod files are 0o644, not 0o600**: see *Extracted mod files stay world-readable* under [Key invariants](#key-invariants).
- **Low privilege within pod**: The agent is a sidecar container (not privileged, not root unless the game container is). It reads `/proc` only for the game process and the pause process; it cannot access other pods' data.
- **No unauthenticated game-data exposure**: `/metrics` is on its own listener and answers only to the role `monitoring`, and `/healthz` is outside the auth middleware on the control mux (in mTLS mode the TLS handshake still requires a verified client certificate for it); all game data (`/files`, `/logs`, `/console`, `/players`) requires authentication. `/metrics` is deliberately never reachable through the mTLS control mux, and the control mux refuses the role `monitoring`, so a Prometheus scraper never holds a certificate that unlocks those routes.
- **Network context**: The agent runs inside the game pod and is reached via service DNS (e.g., `gameserver-pod-0.gameplane-games.svc.cluster.local:8090`). The pod's NetworkPolicy may restrict egress (e.g., games namespace has default-deny-egress); the agent's mod downloads and heartbeat calls must be compatible with that policy.

## Testing & coverage

- **Unit tests**: All packages have `*_test.go` files covering happy paths, error cases, and protocol edge cases (e.g., RCON packet framing, BattlEye CRC32, Satisfactory HTTP auth).
- **e2e tests**: The `api-agent` bucket in `test/e2e/` runs real agent sidecars on a kind cluster, testing the console round trip, file I/O, players, log tail, and server stop, start and restart.
- **Coverage gate**: `agent/.testcoverage.yml` enforces **90% total line coverage** (re-baselined down from 91% after the SSRF dial guard moved to `netguard`). Excluded: `cmd/` (flag/signal wiring) and `proto/` (if present). The remaining ~10% gap is in `heartbeat.Run()`'s in-cluster `rest.InClusterConfig` path (only meaningful in a real pod with ServiceAccount) and a few bookkeeping branches in `logs.streamFile` (sleep/return logic), both exercised by the e2e tier.

## References

- **`agent/openapi.yaml`** — Machine-readable HTTP contract of every route (security schemes, endpoint paths, request/response schemas).
- **`docs/architecture.md`** — System overview, data flow, and the "operator is authoritative" design principle.
- **`docs/security.md`** — Auth model, threat boundaries, pod security defaults, and the module-trust relationship.
- **`go.mod`** (agent) — Dependency versions and workspace references.


## Versioned gateway targets

The scoped status route requires the server UID on both local and remote
requests. It checks the full selection before querying the game. Each
definition covers the game, RCON protocol, metric ID, command, extraction
regex, display name, unit and optional performance declaration. Duplicate
IDs, missing declarations and mismatched definitions fail with 409.
The scoped route requires a single named `value` group in the extraction
regex. The agent excludes known writes and protected player lists before
compiling readouts for any route or automatic polling. It checks each
statement, including adapter aliases. The Minecraft Java Source command
`list` permits only the reviewed numeric online-count extraction. The
Palworld adapter rejects `settings` and `players`. Its `metrics` response
contains player counts alongside FPS. The API requires `players.count`
for the Minecraft count and for Palworld metrics other than the exact
bundled FPS extraction. This prerequisite participates in the readout
definition. Module authors must ensure custom queries are read-only and
their selected values respect separate visibility rules.
On-demand reads execute only selected commands and cache their values for
five seconds per readout. Games with automatic monitoring use the existing
sample cache. A panel request cannot start or reschedule a monitoring cycle.

Panel file requests use `/v1/targets/{uid}/scoped/files/{operation}`. The
panel sends the effective path selectors for that server over mTLS. The agent
filters listings, returns minimal ancestor directory entries, and checks the
source, destination and file type at the descriptor that performs the I/O.
Uploads validate all multipart destinations before writing the selected files.
Each recursive deletion and archive checks the entries it visits. Directory
moves also require subtree rights covering new children that a running game
could create before the rename. Scoped paths have at most 128 components
below the data root. The agent checks every existing source path and the
resulting path of each moved descendant. If either exceeds the limit, the
agent returns 413 before moving the directory. Older agents return 404 on
the scoped route.

For a stopped server, the API waits until the game pod is gone, then calls
`GET /v1/targets/{uid}/scoped/files/ready` over mTLS. The probe takes no
query or body and requires exactly one `X-Gameplane-File-Policy` header
encoding the selected UID with an empty allow map and no other grants.
The UID guard rejects a replacement agent. The scoped handler returns
`200` with `{"uid":"<server UID>"}` without opening the volume. An error,
a generic health response or a different UID leaves the transfer waiting.
The API rechecks the original session and file policy separately before
forwarding the requested operation.

The optional private cluster gateway uses `/v1/targets/{uid}` followed by an
existing protected agent route. These endpoints apply the same authentication,
input validation, and operation handlers as local routes, then reject any UID
other than the immutable `GAMEPLANE_SERVER_UID` injected by the operator.
An empty configured UID also fails closed. Legacy unprefixed routes remain
available to local API/operator callers during upgrades.

A gateway must never retry a failed versioned request through the legacy path:
older agents deliberately return 404. This binds the final network hop to the
actual server incarnation even if the name-based agent Service changes between
the gateway's Kubernetes lookup and connection. Existing operator-owned game
Pod templates gain the UID environment variable on reconciliation, which can
roll existing game workloads during an operator upgrade.

Disk scans run every five minutes, with a one-minute budget, a two-million-entry ceiling, and at most 128 nested directories. A failed or incomplete scan clears the reading. A blocked filesystem call can delay cancellation of the single reader. The heartbeat continues and expires stale usage. On shared filesystems a scan counts allocated blocks, so sparse files can use less space than their logical length.

The access-checked routes, in one list. The panel calls them directly or under `/v1/targets/{uid}`. The API decides whether the caller may use them. The agent only checks what each route needs:

- `/scoped/files/{operation}`: the `/files/*` operations, plus `GET /scoped/files/ready` and `GET /scoped/files/review`. The agent enforces the file policy that the panel sends in `X-Gameplane-File-Policy`.
- `/scoped/players`: `GET`, the player count and names, always read fresh. No policy check in the agent.
- `/scoped/content/v1/mods`: list and remove, plus `/install` and `/upload` (see [Scoped mod installs](#scoped-mod-installs)). `/scoped/mods/install` and `/scoped/mods/upload` are served too. Installs need a matching `intent`; list and removal have no extra check.
- `/scoped/actions/run`: `POST`, one named action.
- `/scoped/status/v1`: `GET`, the selected status readings. Served only under `/v1/targets/{uid}`, and not by a file-only pod.

## Scoped mod installs

The panel uses `/v1/targets/{uid}/scoped/content/v1/mods` for the installed
list and removal. It adds `/install` or `/upload` for writes. Both the
local agent and the paired gateway must support these paths. A missing
route ends the request. See the [panel permissions](../api/specs.md#mod-installation-and-updates-spec-039).

The agent opens the configured mods directory from the data root, checks
each component and confirms the identity of each opened directory.
A link or a non-directory in that path returns 400. When the directory
is missing, listing returns an empty array, removal returns 404 and
update returns 409. New installs and uploads can create it. All four
operations keep the directory handle through the manifest read or write.
The agent rejects a symlink at the entry being removed and never follows
links inside a recursively removed directory.

A new download to an occupied name returns 409 before contacting the
download host. Another writer can claim the name during transfer, so
publication also checks for collisions. For an update, the agent verifies
the installed project and file identity before fetching and again at
publication. Manifest writes are best effort and use a temporary file
in the open directory.

The download client can repeat an anonymous HTTPS GET once on a
502, 503 or 504 from the original URL. It closes the failed response
before waiting 250 ms. Both attempts share the two-minute timeout
and the caller's cancellation. A redirect, URL user information, query,
fragment, authorization header, cookie or `Retry-After` prevents a retry.
Transport errors and interrupted bodies also end the download. Both
attempts use the same host and network checks. The agent never retries
the installation request or the filesystem operation.

When installation returns 502, the agent logs a failure category such
as `dns`, `tls`, `storage` or `upstream-503`. The public response stays
generic. The category excludes the download URL, credentials, file path
and underlying error message.

### Publication on shared storage

Linux tries `RENAME_NOREPLACE` for new files and mods, and `RENAME_EXCHANGE`
for same-name mod updates. The Linux 6.12 [NFS](https://github.com/torvalds/linux/blob/v6.12/fs/nfs/dir.c#L2550-L2561)
and [CephFS](https://github.com/torvalds/linux/blob/v6.12/fs/ceph/dir.c#L1358-L1369)
clients reject rename flags. The agent uses the following alternatives
only when the flagged rename returns `EINVAL`, `EOPNOTSUPP` or `ENOSYS`.

- For a regular file, the agent pins the completed staging inode and
  rechecks the original operation. It [links the open descriptor](https://man7.org/linux/man-pages/man2/linkat.2.html)
  into the selected directory and drops the temporary name. A competing
  entry, including a symlink, wins the name and remains untouched. The
  volume must support hard links and the agent needs its own `/proc/self/fd`.
  This also covers new scoped writes, uploads and exclusive SFTP edits.
- For an extracted mod, the agent reserves the folder name with `mkdir` and
  moves the staged tree over the empty reservation. A populated reservation
  stops the move. Other processes may briefly see an empty directory.
- A same-name mod update on these volumes can briefly leave the installed
  name absent. The agent saves the previous entry as `.ex-rollback-*` in
  the same directory, checks the project again and restores the entry on
  failure if the name remains available. If a competing writer claims
  the name, rollback fails or the agent stops during the move, preserve
  both entries. Stop writers, compare the installed project and manifest
  with the saved contents, and recover the verified version before retrying.

Coordinate external writers during installs. Without either safe method
the agent refuses publication. An explicit no-overwrite move between user
paths still requires the native no-replace rename operation.
