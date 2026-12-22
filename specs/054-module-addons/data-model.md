# Data model: Module addons

Field-level contracts are in [contracts/](contracts/). This page says what exists, where it is kept and how it changes.

## Where things are kept

| Data | Place | Removed when |
|---|---|---|
| Addon description, component code | ConfigMaps owned by the GameTemplate | The module is removed or drops the addon |
| Server addon state, settings, rules, schedules | `ServerAddon` | The server is deleted |
| Secrets of one server | Secret `<addon object>-secrets`, mounted by the gate only | The server is deleted, or on request |
| Secrets shared by an admin | Secret in the control-plane namespace; copied by the operator into gate Secrets that need them | The admin removes them |
| Players, notes, sessions, bans, chat, events, numbers, execution log | The addon's PostgreSQL | Retention, "erase player", "delete data", server deletion |
| Policy, journal position, outside contacts | Panel database, migration 029 | Contacts after 30 days |
| Commands and human actions | Audit log | As today |

## Addon (in the module)

Identity: module + `id` (`^[a-z][a-z0-9-]{1,30}$`). Has `version`, `gameplaneMinVersion`, name, description, icon, and lists of screens, sources, actions, events, history kinds, settings, outside services, components, plus optional `program` and `database`.

**Abilities** are derived from the description, never written by the author: `reads:<class>`, `acts:<action>`, `stores:<kind>`, `unattended`, `anyCommand` (has a program), `component:<name>`, `domain:<name>`, `sendsIp:<domain>`. The sorted list is what a person approves, and what an update is compared with (FR-004, FR-039).

Validation: every reference resolves (component to source, action or event); every player action uses `playerId` when the game's player list has one; every pattern compiles; every text has an ID; sizes within limits; `program: custom` has an image digest.

## ServerAddon

Name `<server>-<addon id>`, shortened with a hash when longer than 50 characters. Owner: the GameServer.

| Field | Meaning |
|---|---|
| `spec.serverRef`, `spec.addon` | Immutable |
| `spec.enabled` | On or off |
| `spec.approved` | Approved abilities and the addon version they were read from |
| `spec.settings` | Values of the addon's settings; no secrets |
| `spec.secretKeys` | Which secrets are set, names only |
| `spec.rules[]`, `spec.schedules[]` | See below; at most 100 together |
| `spec.resources` | Limits for program and database, within the admin's maximum |
| `status.phase`, `status.conditions` | See the state table |
| `status.version`, `status.pendingAbilities` | Running version; what waits for approval |
| `status.storageBytes`, `status.programHealthy` | Shown on the addon's page |

### States

| Phase | Meaning | Leaves when |
|---|---|---|
| `Off` | Not enabled. No pods; data kept | Enabled |
| `Blocked` | The admin policy forbids it. As `Off` | Policy changes |
| `Unsupported` | Needs a newer Gameplane | Gameplane or module updated |
| `Starting` | Pods being created, sandbox being checked | Check passes or fails |
| `On` | Everything declared is running | Any change below |
| `Limited` | Screens and actions work, the program does not. Reason in the condition: `SandboxNotEnforced`, `ForeignNetworkPolicy`, `StorageFull`, `ProgramFailing`, `ImageNotAllowed`, `AgentTooOld` | Cause fixed |

An addon without program and database goes from `Off` straight to `On`. A stopped or sleeping game server does not change the phase: the program keeps running, sees "game not connected", and history stays readable.

## Rule and schedule

| Field | Rule | Schedule |
|---|---|---|
| `id`, `name`, `enabled`, `savedBy`, `savedAt` | yes | yes |
| `when` | event, chat match (words or pattern), or limit crossed (source, field, comparison, value) | cron expression + time zone, or once at a time |
| `if` | conditions on fields; exempt player IDs | server running; player count |
| `count` | fire on the n-th time within a period, per player or server | no |
| `cooldown` | per player or server, at least 1 s | no |
| `then[]` | 1 to 5 effects: `action`, `message` (everyone, or one player where the game can), `outbound`, `alert` | same |

Rules:

- Saving needs `servers:write` and the right of every action it uses. A change to anything but `enabled: false` checks again (FR-029).
- An event caused by a command of the panel or of this addon carries `origin: self` and never fires a rule (FR-028).
- A limit fires on crossing, once, not on every reading.
- Schedules due while the server is not running are logged as `skipped` and never made up.
- There is no server clone today. If one comes, it copies rules and schedules with `enabled: false`.

## Panel database, migration 029

- `addon_policy`: one row: blocked addons, the three switches, trusted domains, retention days per kind, revision.
- `addon_journal_position`: server addon UID, last sequence number. The position moves in the same transaction as the rows written from it, so nothing is counted twice.
- `addon_contacts`: server addon UID, domain, service, time, result, bytes.

## Database of the ready-made program

| Table | Key | Content | Kept |
|---|---|---|---|
| `players` | game player ID | names seen, first and last seen, last address (type `ip`) | While referenced |
| `sessions` | player, start | end, end reason | 7 days |
| `notes` | id | player, author, text | Until removed |
| `bans` | id | player, reason, author, start, end, state, source (`addon` or `game`) | Until lifted, then as an action |
| `actions` | id | player, action, actor (person, rule or "game"), result | Until removed |
| `chat` | time, sequence | player, channel, text | 7 days |
| `events` | time, sequence | kind, player, other player, details | 7 days |
| `samples` | time, metric | value; 5-minute averages after a day | 30 days |
| `executions` | id | rule, cause, player, result, effects | 7 days |
| `counters` | rule, subject | count, window start, last fired | Window |

A ban goes `active` to `expired` or `lifted`. `lifted` needs the game's confirmation; until then the state is `lifting` and is retried when the game answers again. Bans found in the game but not in the table are added with source `game` and an unknown author.

"Erase player" removes everything with that player ID except an active ban, and blanks the name inside other rows.

## Relationships

```mermaid
erDiagram
    Module ||--o{ Addon : ships
    GameServer ||--o{ ServerAddon : owns
    Addon ||--o{ ServerAddon : "is turned on as"
    ServerAddon ||--o{ Rule : holds
    ServerAddon ||--o{ Schedule : holds
    ServerAddon ||--o| Program : runs
    Program ||--o| Database : uses
    ServerAddon ||--|| Gate : "runs with a program"
    Policy ||--o{ ServerAddon : limits
```
