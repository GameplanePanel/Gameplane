# Contract: what each part of an egg becomes

Reading never runs anything (FR-029). The result is deterministic: same egg, same answers and same digests give the same bytes.

| Egg | Template | Report |
|---|---|---|
| Name, description, author | Module name and texts, `import.json` | carried |
| Images | `versions[]`, one per image, default first, by digest | carried; `changed` when not for every processor type; `left-out` when a non-default one is missing |
| Start command | `startScript` | carried; `changed` when quotes were added (below) |
| Further start commands | Offered in the wizard | left-out |
| Ready text | `readyText` | carried; `regex:` entries as a pattern when Go accepts them |
| Log settings | none | left-out |
| Stop | `capabilities.lifecycle.stop` or `stopSignal` | carried, or changed to `SIGTERM` |
| Config edits | `configEdits[]` | carried |
| Install script | `install` | carried; `changed` when `egg-installer` is used; `warning` when a needed package is missing from both; `warning` when it asks for root in another way |
| Empty script | no `install` | carried |
| Variables, visible and editable | `configSchema[]` with `target: env` | carried |
| Variables, hidden or read-only | `env[]` | changed: "only an admin can change this in the template" |
| Feature `eula` | Setting with `acceptance` + edit of `eula.txt` | carried |
| Features `steam_disk_space`, `java_version`, `pid_limit`, `gsl_token`, `hytale_oauth` and others | none | left-out, each with its effect |
| Protected files | none | left-out |
| Icon, tags | Icon left out; tags become categories when they match one | left-out or carried |
| Anything else | none | left-out by its path |

Fixed values: `consoleMode: pty`, `rcon.protocol: none`, no probes, `storage.mountPath: /home/container`, `security` 1000:1000 with `fsGroup: 1000`, minimum Gameplane version, label `gameplane.local/imported-from: egg`. Never "official" or "verified" (FR-013).

## Placeholders

| Egg | Value |
|---|---|
| `{{NAME}}`, `{{env.NAME}}`, `{{server.build.env.NAME}}`, `{{server.environment.NAME}}` | The setting |
| `{{server.build.default.port}}`, `{{server.allocations.default.port}}`, `{{SERVER_PORT}}` | Main container port |
| `{{server.build.default.ip}}`, `{{server.allocations.default.ip}}`, `{{SERVER_IP}}` | `0.0.0.0` |
| `{{server.build.memory}}`, `{{server.build.memory_limit}}`, `{{SERVER_MEMORY}}` | Memory limit in MiB |
| `{{config.docker.interface}}`, `{{config.docker.network.interface}}` | `127.0.0.1`; reported as changed |
| Unknown | Kept as text, `warning` |

## Start script

1. First line `cd /home/container`, then the egg's command with `{{NAME}}` as `${NAME}`.
2. A placeholder outside quotes gets double quotes, unless it is an "extra arguments" setting ([research R6](../research.md#r6-start-command-and-user-text)). Inside single quotes the quotes are closed and opened again around it.
3. Settings an admin wrote as code (hidden ones such as Valheim's `STOP`) follow the same rule: they are values, and only the egg's own `trap` or `eval` runs them. When a setting that **users** can edit reaches `eval`, `trap`, `sh -c` or `bash -c`, the import turns it into an admin-only one and reports it.
4. The environment contains `STARTUP=bash /gameplane/launch/start.sh`. If the image has no `bash`, `sh` is used when the command has no bash-only syntax; otherwise the import is refused with the reason.
5. `$` is doubled where Kubernetes would read `$(NAME)` or `$$` in an environment value.

## Rules

| Rule | Setting |
|---|---|
| `required` / `nullable`, `sometimes`, `present` | `required` true / false |
| `boolean` | `bool`; values `1`/`0` are kept as the egg writes them |
| `integer`, `int`, `numeric`, `digits` | `int`; `numeric` with a decimal default stays text with a number pattern |
| `in:a,b` | `enum` |
| `min`, `max`, `between`, `size`, `gt`, `gte`, `lt`, `lte` | Value limits for numbers, length limits for text |
| `digits_between`, `alpha`, `alpha_num`, `alpha_dash`, `url`, `ip`, `starts_with` | `pattern` |
| `regex` | `pattern` when Go accepts it; else left-out |
| `string` | text |
| `not_regex`, `not_in` and any other | left-out, the setting stays |

A default that breaks its own rules is kept and reported. A required setting without default is asked for when a server is created; the wizard lists these.

**Bool values**: `bool` settings get `trueValue` and `falseValue` only when they are not `true` and `false`; see [template-fields.md](template-fields.md).

**Secret proposal**: the name contains `PASSWORD`, `PASS`, `TOKEN`, `SECRET`, `KEY`, `GSLT`, `AUTH` or `WEBHOOK` as a word part, and the setting is text.

**Port proposal**: numbers in defaults of settings whose name ends in `PORT` (1024 to 65535), then the known default of an official module for the same game. Protocol: `UDP` for Steam games, `TCP` for Java, otherwise asked. A setting that carries a port number becomes admin-only, because its port is part of the template.

## Messages

Each effect is one message ID under `module.import.*` in the shared language packs, in plain words. Text from the egg is only ever a parameter.
