# Contract: new template and server fields

All are optional, so existing modules and servers do not change (FR-035). They are for every module, not only imports. Checks are in Go (operator, `gp-module validate`, module builder); the CRD gets only type and length limits. Descriptions stay under 100 characters because of the chart's size.

## GameTemplate.spec

| Field | Type | Rules |
|---|---|---|
| `install.image` | text | By digest; checked against the registry allow list |
| `install.script` | text | At most 128 KiB |
| `install.shell` | text | Default `bash`; the egg's entry point, one word |
| `install.mountPath` | text | Default `/mnt/server` |
| `install.timeLimitMinutes` | 5 to 720 | Default 60 |
| `install.resources` | requests and limits | Default: the game's limits, at least 1 GiB |
| `startScript` | text | At most 64 KiB; needs `STARTUP` in `env` or a `command` that runs it |
| `configEdits[]` | see [config-edits.md](config-edits.md) | At most 64 |
| `readyText.contains[]`, `readyText.patterns[]` | text | At most 8 together, 512 characters each; any one is enough |
| `readyText.timeoutMinutes` | 1 to 120 | Default 10 |
| `capabilities.lifecycle.stopSignal` | `SIGINT`, `SIGTERM`, `SIGKILL` | Not together with `stop`; `SIGINT` needs `consoleMode: pty` |
| `configSchema[].pattern` | text | Go syntax, whole value, at most 512 characters; text settings only |
| `configSchema[].trueValue`, `.falseValue` | text | `bool` only |
| `configSchema[].acceptance.url` | text | `bool` only. The value must be true, there is no default, and the form shows the link |

A template with one of these fields needs `gameplaneMinVersion` in `module.yaml`; `gp-module validate` checks that.

## GameServer

| Field | Meaning |
|---|---|
| Annotation `gameplane.local/install-requested` | A new value asks for a retry or reinstall, like the existing data wipe |
| `status.install` | [data-model.md](../data-model.md#install-state-of-a-server) |
| Condition `Installed` | True, False with a reason, or Unknown while running |
| Condition `GameReady` | True: text seen. Unknown: not seen in time, with the expected text. Absent without `readyText` |
| Condition `ConfigEdits` | False with file names when a file could not be edited |
| `status.phase` | New value `Installing` |

Users of the phase to update: dashboard, API filters, MCP server, notifications, telemetry and the mobile app (which must show an unknown phase as text).

## Helm

`images.eggInstaller` (repository, tag, digest). `networkPolicies.gameEgress` also covers the install pod; no new network value.
