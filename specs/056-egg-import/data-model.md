# Data model: Pterodactyl egg import

Field-level contracts are in [contracts/](contracts/). This page says what exists, where it is kept and how it changes.

## Where things are kept

| Data | Place | Removed when |
|---|---|---|
| Egg while the wizard is open | The browser; each call sends it again | The wizard is left (FR-005) |
| Original egg, import record | `egg.json` or `egg.yaml`, `import.json` in the module bundle (ConfigMap of the upload source) | The module is removed |
| Install step, start script, config edits, ready text, stop signal | GameTemplate | The module is removed |
| Script files of one server | ConfigMap `<server>-launch`, owned by the GameServer | The server is deleted |
| Rendered config edits | Secret `<server>-edits`, owned by the GameServer | The server is deleted |
| "Is installed" | `.gameplane/install.json` on the server's volume; copy in `status.install` | The data is wiped |
| Install output | Log of the pod `<server>-install`; last 100 lines (at most 16 KiB) in `status.install.output` | The next install; the pod is kept 24 hours after a failure, and until the game starts after a success |
| Who imported, updated, reinstalled | Audit log | As today |

No database migration.

## Egg (in memory)

`formatVersion`, `uuid`, `name`, `author`, `description`, `images[]` (label, name), `startCommands[]` (label, command), `stop`, `readyTexts[]`, `logs`, `configEdits[]` (file, format, find map), `install` (image, shell, script), `variables[]` (name, description, env, default, viewable, editable, rules[]), `features[]`, `fileDenylist[]`, `unknown[]` (paths of fields not understood).

Limits: 1 MiB, nesting depth 32, 100 variables, 32 images, 32 start commands, 64 config edits, script 128 KiB. YAML aliases and custom tags are refused.

## Import answers

| Field | Rule |
|---|---|
| `moduleName`, `displayName` | DNS label; not the name of an official or hand-made module |
| `ports[]` | name, number 1024 to 65535, protocol `TCP`, `UDP` or both, public or not, optional setting that carries the number; exactly one main port; not 8090, 9090 or 9091 |
| `storageSize`, `memory`, `cpu` | Suggested: 10 GiB, 2 GiB, 1 processor; 30 GiB and 4 GiB for SteamCMD eggs |
| `defaultImage`, `images[]` | The egg's, plus ones typed by the admin |
| `startCommand` | One of the egg's |
| `secrets[]` | Settings treated as secret |
| `useEggInstaller` | Default from the converter (OD-4) |
| `installTimeLimit` | Default 60 minutes, 5 minutes to 12 hours |

Below port 1024 a normal user cannot listen; such a port is an error with that explanation.

## Import record (`import.json`)

`schema: 1`, `source` (`file`, `paste` or link), `eggIdentity` (uuid, or author + name), `eggSha256`, `importedBy`, `importedAt`, `answers`, `report`, `generatedTemplate` (exact text, for the next update), `converterVersion`.

## Report entry

`part` (for example `variables.SERVER_NAME.rules.regex`), `outcome` (`carried`, `changed`, `left-out`), `effect` (message ID + parameters, translated in the dashboard), `severity` (`info`, `warning`, `blocking`).

Every leaf of the egg appears in exactly one entry; a test walks each fixture and fails on a missing one (SC-004). A `blocking` entry refuses the import (FR-025).

## Install state of a server

| Field of `status.install` | Meaning |
|---|---|
| `phase` | See below |
| `reason`, `exitCode` | Why it failed; list in [install-step.md](contracts/install-step.md) |
| `startedAt`, `finishedAt`, `attempt` | |
| `scriptHash` | Hash of script and install image that produced these files |
| `reinstallAvailable` | The template's hash differs from `scriptHash` |
| `settingsHash` | Settings used; differs when a setting read only by the script was changed |
| `request` | Last handled value of the request annotation |
| `output` | Last lines |

```mermaid
stateDiagram-v2
    [*] --> NotNeeded: template has no install step
    [*] --> Pending
    Pending --> Installing: volume free, game stopped
    Pending --> Installed: marker found, or files restored
    Installing --> Installed: script ended well, files present
    Installing --> Failed: script, time, space or image
    Installing --> Pending: node lost (at most 3 times)
    Failed --> Pending: a person retries
    Installed --> Pending: a person reinstalls, or data wiped
```

- The game is held at zero in `Pending`, `Installing` and `Failed`. A person can stop the server in any of them; stopping during `Installing` ends the script and gives `Failed` with reason `Cancelled`.
- An update of the template never leaves `Installed` (FR-032).
- `Installed` is written only after the marker exists. If the operator dies in between, the next pod finds the marker.
- Server phases gain `Installing`. `Failed` keeps its name with the condition `Installed=False`.
- Sleep, scheduled backup, restore, wipe and file-only access wait while `Installing`; they and the install use the existing lifecycle lock, so only one of them owns the volume.

## Update of an imported template

Three texts are compared: `generatedTemplate` (old result), the current `template.yaml` (with the admin's edits), and the new result with the stored answers.

| Old to current | Old to new | Result |
|---|---|---|
| same | changed | taken from the egg |
| changed | same | the admin's edit is kept |
| changed | changed, equal | kept |
| changed | changed, different | conflict; the admin picks one, no default |

Compared per field, and per entry for settings (by name), ports (by name), images (by label) and config edits (by file). The new version gets the next minor number. A setting that disappears is listed, because servers may use it.

## Relationships

Egg 1:1 import record 1:1 module bundle 1:1 GameTemplate 1:n GameServer 1:1 install state.
