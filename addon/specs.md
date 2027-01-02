# addon — Specification

**Status:** pre-v1 (v0.7.1)  
**Module / package:** `github.com/GameplanePanel/gameplane/addon`  
**Dependencies:** stdlib only (Go 1.27+)

## Purpose

Shared contract of the add-on presence records (spec 058). Each add-on chart (`gameplane-dns`, `gameplane-sftp`, `gameplane-mcp-server`, `gameplane-audit-syslog-bridge`, `gameplane-telemetry-receiver`, `gameplane-monitoring`, `gameplane-node-diagnostics`) renders one ConfigMap `gameplane-addon-<name>` in the control-plane namespace. The main chart mounts those ConfigMaps as optional volumes into the parts that need them, and this module reads them. Used by:
- **API** (`api/cmd/main.go`, `api/internal/handlers/addons.go`): follows all seven; `GET /api/v1/admin/addons` lists them.
- **Add-on installer** (`operator/internal/addoninstall`): decodes requests and reports runs.
- **Operator** (`operator/internal/controller/addons.go`): follows `dns`, `sftp` (only for the name of its host key Secret) and `node-diagnostics`.

## Responsibilities

1. Name things (`Names`, `Known`, `RecordName`, `ChartName`, `Keys`, `Label`): the seven add-ons, their record and chart names and the data keys of each record.
2. Decode a record (`Decode`): schema `1` only, a version is required, the add-on's own keys go into a typed part (`SFTPRecord`, `BridgeRecord`, `TelemetryRecord`, `DiagnosticsRecord`).
3. Compare versions (`State`): `ok`, `behind` or `ahead` by semantic version, pre-releases included; `unreadable` when a side is not a version (two equal strings are always `ok`). A reader whose own version is not a release (`dev`, `edge`) takes every readable record as `ok`.
4. Follow mounted records (`Reader`): reads `<dir>/<name>/<key>` files every 30 seconds, reads a record again until two reads agree (a record can be replaced mid-read), keeps the last known state when a read fails, and tells subscribers when something changed.
5. Check a run asked for in the panel (`DecodeRequest`, `SettingValues`): the action, and the answers of each add-on's short form, which it turns into Helm values. `RunRequest`, `Run` and `InstallerStatus` are what the API and the installer exchange in two ConfigMaps.
6. Read the add-ons an upgrade across the split could not install (`ReadMigration`), from the mounted ConfigMap `MigrationConfigMap`.

## Non-goals / boundaries

- No Kubernetes client: the records arrive as files. That is why a standalone panel, whose API has no access to Kubernetes, sees add-ons too.
- No decision about features: a caller turns a feature on while `Status.Usable()` is true (installed and decoded, at any version).
- The install record `gameplane-install` is read by charts at render time, never by this module.

## Directory & package layout

```
addon/
├── addon.go        # Name, keys, Record and its parts, Decode, State, version comparison
├── form.go         # Settings, the short form of each add-on, SettingValues
├── migration.go    # ReadMigration: failed moves of the upgrade across the split
├── run.go          # Action, RunRequest, Run, InstallerStatus, ConfigMap names, DecodeRequest
├── reader.go       # Status, Reader (Run, Refresh, Get, Snapshot, Subscribe)
└── *_test.go       # Unit tests, one file for each source file above (90% coverage gate)
```

## External interface / contracts

- Record layout and keys: `specs/058-split-helm-chart/contracts/addon-presence.md`. Runs from the panel: `contracts/panel-install.md` there.
- `SFTPRecord` names the host key Secret and the local service token Secret (`hostKeySecret`, `serviceTokenSecret`); no record holds a secret value.
- `Decode(n Name, data map[string]string) (Record, error)`: wraps `ErrUnknownName`, `ErrUnknownSchema` or `ErrNoVersion` with `%w`; an SFTP `port` outside 1 to 65535 is an error.
- `NewReader(dir, ownVersion, logger, names...)`: `dir` defaults to `DefaultDir` (`/etc/gameplane/addons`), `names` to all seven. A missing or empty folder means "not installed"; a file that cannot be read, or a value over 4096 bytes, is a failed read and changes nothing.
- A kubelet syncs a ConfigMap volume about once a minute, so a record that appears, changes or disappears is seen within about 90 seconds (measured 67 to 92 seconds), inside the 2 minutes of FR-008.

## Testing

Unit tests in the `*_test.go` files beside the code; coverage gate 90 (`.testcoverage.yml`). CI only (repository rule 8).
