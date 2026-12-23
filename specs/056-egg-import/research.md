# Research: Pterodactyl egg import

**Date**: 2026-12-23 | **Spec**: [spec.md](spec.md) | **Plan**: [plan.md](plan.md)

Facts marked *measured* come from the public library ([eggs.pterodactyl.io](https://eggs.pterodactyl.io/), 320 eggs, 253 of them games, read on 2026-12-23) and from running real install scripts and servers in Docker as user 1000 with every capability dropped and no privilege escalation, which matches Gameplane's restricted mode. That machine could not reach every site: GitHub's release API and some download mirrors were blocked, so failures caused by that say nothing about the egg. Facts marked *code* were read in this repository.

## R1. Formats

**Decision**: `eggpkg` reads the version from `meta.version` and accepts exactly `PTDL_v1`, `PTDL_v2`, `PLCN_v1`, `PLCN_v2` and `PLCN_v3`, as JSON or YAML. All are read into one internal form. Fields it does not know are kept by name and reported.

| Difference | Handling |
|---|---|
| Images: one `image`, a list `images`, or a map `docker_images` | Named list; a missing name becomes the image tag |
| Start commands: `startup`, or a map `startup_commands` | Named list, first is the default |
| Rules: text with `\|`, or a list | List. Text is split outside `regex:` patterns |
| `config.files`, `config.startup`, `config.logs`: JSON inside a text, or real objects | Both |
| Placeholders `server.build.default.port`, `server.build.env.X`, `env.X` (Pterodactyl), `server.allocations.default.port`, `server.environment.X` (Pelican) | One internal name each |

**Rationale**: read `PTDL_v2` and `PLCN_v3` files differ in these points; the two placeholder spellings are in both documentations.

**Open until fixtures exist**: `PTDL_v1`, `PLCN_v1` and `PLCN_v2` were not seen as files; no public description of them was found. The table comes from what older eggs are known to contain. Phase 0 exports one real file per version before the reader is written, and corrects this table.

**Alternatives considered**: guessing the version from the fields present: FR-003 forbids it.

## R2. What public game eggs use

*Measured*, 253 game eggs:

| Part | Finding | Consequence |
|---|---|---|
| Install image | 209 use Pterodactyl's Debian installer, 23 its Alpine one, the rest official Java, Node, .NET or Linux images | Any image must work |
| Steam | 139 mention SteamCMD | Downloads of many GB; 60-minute default is needed |
| Stop | 134 by Ctrl+C, the rest by a command; 2 by `^SIGKILL`, 1 by `^X` | Stop by signal is not optional |
| Config edits | 162 eggs edit files: plain lines 50, properties 47, json 31, ini 22, yaml 6, xml 6. TOML: none | All seven are still built (FR-018), TOML last |
| Ready text | All but one egg | |
| Settings | 2,066; at most 52 in one egg; 406 hidden, 176 read-only | Hidden and read-only ones go to the template's own environment |
| Rules | `required`, `string`, `max`, `nullable`, `in`, `boolean`, `numeric`, `integer`, `between`, `min`, `regex` (37 eggs), `digits_between`, `alpha_dash`, `alpha_num`, `url`, and a few used at most 4 times | See [egg-mapping.md](contracts/egg-mapping.md) |
| Required settings with no default | 65 eggs | The create form must ask; the wizard lists them |
| Shell syntax in the start command | 77 eggs (`$( … )`, `&`, `;`, `> >( … )`) | The command needs a shell; it cannot be split into arguments |
| Wine or Proton image | 49 | Nothing special |
| Ports | The egg file has none; 226 library pages list them, the file does not | The wizard asks |
| Steam account | 23 | Two secret settings |

## R3. Does it run without root?

**Decision**: OD-1 stands. Scripts run as the server's user. On its own that is enough for most eggs; the group it is not enough for is the reason for OD-4 (R5).

*Measured*, install scripts as a normal user:

| Result | Eggs |
|---|---|
| Installed | Paper, Purpur, Velocity, Nukkit, Vanilla Bedrock, vanilla Terraria, Vintage Story, Cuberite, Valheim (2.4 GB through SteamCMD) |
| Downloading correctly when the test's time limit ended | Unturned, Counter-Strike 1.6, Xonotic, Cube 2 |
| Failed only for a missing package; worked as root or with the image of R5 | Factorio, OpenTTD, Fabric, Forge, StarMade |
| Failed for a missing tool, still open | NeoForge (`xq`) |
| Failed the same way as root, because GitHub's API or a mirror was blocked | TShock, Mindustry, Impostor, tModLoader, OpenRA; also AssaultCube, OpenArena and SpongeVanilla, by their error text (not repeated as root) |
| Unclear: ended early, few files, not repeated as root | Minetest; PocketMine ran out of the test's time |

`chown` and `apt` errors appear in most logs and are harmless: only one of 253 scripts stops at the first error.

*Measured*, servers started from those files, same limits:

| Server | Result |
|---|---|
| Paper (Java 25) | Ready after about 36 s. Stopped cleanly with `stop`, and in a second run with Ctrl+C |
| Vanilla Terraria | Ready after 42 s, stopped with `exit` |
| Factorio | Ready after 3 s, stopped with `/quit` |
| Vintage Story | Did not start: the current game needs .NET 10, the egg's image has .NET 8. The egg is out of date |
| Vanilla Bedrock | Started, then waited for Minecraft's online services, which were not reachable here. Unknown |
| Valheim | Crashed while loading a library, and in the same way with the egg's own start method. Cause not found; not caused by this design |

No player joined any of them. SC-002 is therefore not proven by this plan; phase 6 proves it.

## R4. What goes wrong in install scripts

**Decision**: the runner, not the script, decides whether an install worked.

- **Exit code 0 means little.** Seven scripts ended with 0 and left an empty folder. Three more left only small leftovers; Fabric's launcher had 0 bytes. An install that leaves no file on an empty volume counts as failed (`NothingInstalled`), with the last output. One that leaves less than 1 MiB counts as installed with a visible warning, because a few eggs really are that small.
- **Scripts can run away.** The Teeworlds script, given an empty download address, began moving the whole container's file system onto the volume: 33 GB in 90 seconds. The runner checks used space every few seconds and stops the script at the server's storage size.
- **Values matter.** Some generic eggs stop at once when a setting is empty; their own message is good and is shown.

**Alternatives considered**: trusting the storage class to enforce size: local storage on k3s does not.

## R5. Packages without root (OD-4)

**Decision (recommended, waits for OD-4)**: publish one image, `egg-installer`: Pterodactyl's own Debian tools plus the packages scripts ask for most (`xz`, `bzip2`, `file`, `p7zip`, `rsync`, `zstd`, `dos2unix`, `git-lfs`, `python3`, `xq`, a Java runtime and others). `apt`, `apt-get` and `apk` are replaced by a small program that says whether the package is already there. The converter uses it only when the egg's script asks for a package that its own image lacks and `egg-installer` has. The report shows the change, and the admin can switch back.

*Measured* by reading the scripts: 85 of 253 eggs call a package manager; for 32 the packages are already in their image. **53 (21%)** ask for something missing. With the image, **10 (4%)** remain: AssaultCube, BetterCrewLink, Clusterio, LeviLamina, LiteLoader Bedrock, Open Fortress, OpenRCT2, Path of Titans, PocketMine and SuperTuxKart, mostly because they compile. Some of the 53 finish anyway. *Measured* by running a trial image: Factorio, OpenTTD, Fabric and Forge installed; StarMade was downloading when time ended; the Modrinth egg got past its package check and then asked for its project ID; NeoForge still lacked `xq`, which the final image must include.

The trial image was 0.96 GB on disk; the final one should be smaller without the full installer base.

**Alternatives considered**: root for the install step (refused in OD-1). Unpacking packages without installing them: fragile, scripts call the package manager themselves. Only the egg's image: the other answer to OD-4.

## R6. Start command and user text

**Decision**: the egg's command becomes a **start script** file, mounted read-only. `{{NAME}}` becomes `${NAME}`. The image's own start program is kept and gets the fixed text `bash /gameplane/launch/start.sh` in `STARTUP`. Values exist only as environment variables.

**Rationale**: *measured*: Pterodactyl's Java image evaluates the command twice, so a server name of `$(touch file)` ran `touch`. With the fixed text and the script, a name made of quotes, `;` and `$( … )` was printed as plain text, and Ctrl+C still reached the script. The image's start program must stay because it updates Steam games and prepares Wine, Proton and Java.

An unquoted `{{NAME}}` would still split at spaces, so one setting could add arguments. The converter puts quotes around it, except when the setting is meant to hold several arguments: its default has a space, or its name ends in `ARGS`, `ARGUMENTS`, `FLAGS`, `OPTIONS` or `PARAMS`. Those are listed in the report as "extra start arguments".

Kubernetes itself replaces `$(NAME)` and `$$` in environment values. The converter doubles the `$` in values it writes, and the operator does the same for user values of templates that have a start script.

**Alternatives considered**: replacing the start program entirely: loses Steam updates and Wine setup. Escaping values inside `STARTUP`: cannot be right for both single and double evaluation.

## R7. Where the install runs

**Decision**: a separate pod `<server>-install`, before the first start, with the game held at zero. Contract: [install-step.md](contracts/install-step.md).

**Rationale**: *code*: `gameserver_files.go` already runs a separate pod on a server's volume, holds the game until it is gone, and copes with storage that only one node can mount. The install pod follows it. The pod has no Kubernetes token, no agent identity and its own label; the chart's public egress rule is extended to it and the API server rule is not. *Code*: a game may reach the public internet on TCP 443 and 80; SteamCMD worked over those.

The runner is the agent's static binary, copied into a shared folder by an init container and started inside the egg's image. It checks the marker, runs the script, watches time and space, and writes the marker.

**Alternatives considered**: init container in the game pod: runs again with every pod. Kubernetes Job: retries by itself, which FR-015 forbids, and adds an object for nothing.

## R8. Remembering that a server is installed

**Decision**: a marker file on the volume, `.gameplane/install.json`, is the truth; `status.install` is its copy. A pod that finds the marker ends at once with "already installed".

**Rationale**: a marker travels with backups, clones and panel recovery, where a status does not (SC-005). When a restore or a clone brings files without a marker (a plain archive), the operator records the server as installed. Wiping a server's data removes the marker, so the install runs again: the person asked for an empty server.

## R9. Config edits

**Decision**: a small editor in the agent, run as an init container after `config-init`, as the server's user. Contract: [config-edits.md](contracts/config-edits.md).

**Rationale**: *code*: `configFiles` writes whole files, which would erase a user's other lines (SC-007). Values come from a Secret the operator renders; text formats are edited in place so that comments and order stay. An unreadable file is left alone and the server starts with a warning condition.

**Alternatives considered**: `sed` in a shell: unsafe with user text. Doing it from the API at save time: misses files the game creates later.

## R10. Ready text

**Decision**: the operator follows the game container's log while the server starts, removes colour codes, and looks for the text in each line. Found: condition `GameReady`, phase `Running`. Not found within the start limit (default 10 minutes): phase `Running`, `GameReady=Unknown` with the expected text. The pod is never restarted for it.

**Rationale**: *code*: the operator already has `pods/log`. The agent cannot read the game's output for console games, and no Kubernetes probe can. A lost connection starts again from the container's start time. At most 50 logs are followed at once; others wait their turn.

**Alternatives considered**: a pod readiness gate: would keep players out if the text changes with a game update, and FR-020 wants the server usable. A wrapper around the game: gets between the game and its terminal.

## R11. Stop by signal

**Decision**: new optional `stopSignal`. `SIGINT` is sent as Ctrl+C through the game's terminal, the way stop commands are sent today. `SIGTERM` means deleting the pod with its grace time, as Kubernetes does. `SIGKILL` means deleting it with none.

**Rationale**: *measured*: Ctrl+C through a terminal stopped Paper cleanly in half a second. The operator cannot signal a process in another container, and the agent runs as another user without that right. `^C`, `^^C`, `^c` and `^SIGINT` all mean Ctrl+C. `^SIGABRT`, `^X` and unknown ones become `SIGTERM` and are reported as changed. A game that ignores Ctrl+C gets `SIGTERM` when its grace time ends.

**Alternatives considered**: Kubernetes' own container stop signal: not available on 1.30, the minimum version. A `preStop` hook: needs a shell and the right process number in every image.

## R12. Memory, port and address

**Decision**: the converter writes these into the template's environment: `SERVER_PORT` (the main container port), `SERVER_IP=0.0.0.0`, `SERVER_MEMORY` (from the container's memory limit in MiB, a native Kubernetes reference), `TZ`, `P_SERVER_UUID`, `P_SERVER_LOCATION`, `STARTUP`. The install pod gets the same values, computed from the game's limits rather than its own.

**Rationale**: *code*: template `env` takes full Kubernetes variables, so no new field is needed. 122 eggs use `SERVER_PORT` and 33 `SERVER_MEMORY` in the start command.

## R13. Settings

**Decision**: visible and editable settings become `configSchema` entries. Hidden and read-only ones become plain template environment, which an admin can edit (FR-011), so no "locked" field is needed. `configSchema` gains `pattern` and, for licences, `acceptance`. Patterns are kept when Go's safe expression engine accepts them; otherwise the setting stays and the lost check is reported.

**Rationale**: Go's engine cannot be made slow by a hostile pattern. The licence question comes from the egg's `eula` feature: public eggs have no EULA setting. The accepted answer writes `eula.txt` through a config edit.

## R14. Images

**Decision**: the panel looks up every image's digest and processor types at import, through `bundlefetch/oci`, and writes `name@sha256:…`. Each image becomes a selectable version of the template. An image that cannot be found and is the default refuses the import; another one is dropped and reported. Private registries are not supported in the wizard.

**Rationale**: *code*: the operator already checks template images against the admin's registry allow list; install images are added to that check. The Vintage Story case (R3) shows that admins also need to type another image, so the wizard allows it.

`gp-module` looks up digests too, unless `--offline` is given; then names stay without digest, the report says so and validation fails until they are pinned. FR-007 is met for reading and converting; a digest cannot be known offline.

## R15. Where an import lives

**Decision**: the bundle gets two more files: `egg.json` or `egg.yaml` (unchanged) and `import.json` (source, author, person, date, answers, report, and the generated template). Versions start at 1.0.0 and each update raises the minor number.

**Rationale**: *code*: the upload route keeps only known file names, so these are added to its list; the operator and older readers ignore them. The size limit of 900 KiB holds: the longest public install script is about 17 KB. The stored generated template is what makes an update comparable: old result, new result and the admin's edits (FR-031). The identity of the egg is its `uuid`, or author and name when it has none.

**Alternatives considered**: a new object kind: FR-008 wants a normal module.

## R16. Suggesting an official module

**Decision**: compare the Steam app ID first, then the normalised name, with the installed catalog's official modules. A suggestion only, never a block.

## R17. The sample

Fixed for SC-002 to SC-004. The library's files change, so phase 0 stores a checksum of each egg. "Own" means the official modules already cover the game.

| # | Egg | Kind | Stop | Config edits | Own | Known before phase 6 |
|---|---|---|---|---|---|---|
| 1 | Paper | Java | command | properties | yes | installs, runs, stops |
| 2 | Purpur | Java | command | properties | yes | installs |
| 3 | Fabric | Java | command | properties | yes | installs with OD-4 |
| 4 | Forge | Java | command | properties | yes | installs with OD-4 |
| 5 | NeoForge | Java | command | properties | yes | needs `xq` (OD-4) |
| 6 | Mindustry | Java | command | none | no | |
| 7 | Vanilla Bedrock | download | command | properties | no | installs |
| 8 | Vanilla Terraria | download | command | properties | yes | installs, runs, stops |
| 9 | TShock | download | command | none | yes | |
| 10 | Factorio | download | command | json | yes | installs with OD-4, runs, stops |
| 11 | OpenTTD | download | command | ini | no | installs with OD-4 |
| 12 | Teeworlds | download | Ctrl+C | lines | no | |
| 13 | Xonotic | download | command | none | no | |
| 14 | Minetest | download | command | lines | no | |
| 15 | Vintage Story | download | command | none | no | installs; image out of date |
| 16 | Among Us (Impostor) | download | Ctrl+C | json | no | |
| 17 | Valheim | Steam | Ctrl+C | none | yes | installs; crashed here |
| 18 | 7 Days to Die | Steam | command | none | yes | |
| 19 | Project Zomboid | Steam | command | none | yes | password must be given |
| 20 | Palworld | Steam | command | none | yes | password must be given |
| 21 | Satisfactory | Steam | Ctrl+C | ini | yes | |
| 22 | Garry's Mod | Steam | command | none | yes | |
| 23 | Team Fortress 2 | Steam | command | lines | yes | |
| 24 | Unturned | Steam | command | none | no | needs a Steam server token |
| 25 | Barotrauma | Steam | Ctrl+C | none | no | |
| 26 | Core Keeper | Steam | Ctrl+C | none | no | |
| 27 | V Rising | Wine | Ctrl+C | none | yes | |
| 28 | Enshrouded | Proton | Ctrl+C | json | yes | |
| 29 | Sons of the Forest | Wine | Ctrl+C | json | no | |
| 30 | Astroneer | Proton | Ctrl+C | ini | no | needs address, owner name and ID |

The sample was chosen for spread, not for success. With the other answer to OD-4, five of these (Fabric, Forge, NeoForge, Factorio, OpenTTD) cannot install on a default panel. Then all 25 others would have to work to reach SC-002, and Vintage Story and Valheim already show problems.

## Sources

- [Public egg library](https://eggs.pterodactyl.io/)
- [Pterodactyl: creating a custom egg](https://docs.pterodactyl.io/v2/guides/egg-creation/creating-custom-egg)
- [Pelican: creating a custom egg](https://pelican.dev/docs/eggs/creating-a-custom-egg/)
