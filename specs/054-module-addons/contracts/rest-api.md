# Contract: panel routes

Base: `/servers/{name}/addons`. Namespace and cluster are chosen as for every other server route. All answers use the existing error format with a message ID.

| Method and path | Right | Purpose |
|---|---|---|
| `GET /` | `servers:read` | Addons of this server with state and abilities; empty when the module has none |
| `GET /{id}` | `servers:read` | Description, screens, settings (no secrets), state |
| `PUT /{id}` | `servers:write` | Turn on or off, approve abilities, settings, resources. Body carries the version the person saw; `409` if it changed |
| `PUT /{id}/secrets/{key}` | `servers:write` | Set or clear. Never returned |
| `GET /{id}/data/{source}` | `servers:read` | One source; parameters in the query string |
| `POST /{id}/actions/{action}` | the action's | `{params, requestId}`; answers `done`, `failed` or `unknown` |
| `GET /{id}/rules`, `/schedules` | `servers:read` | |
| `PUT`, `DELETE /{id}/rules/{rule}`, `/schedules/{schedule}` | `servers:write` + every action used | Only turning off or deleting needs `servers:write` alone |
| `POST /{id}/rules/{rule}:test` | `servers:read` | What it would have done with recent activity |
| `GET /{id}/executions` | `servers:read` | |
| `GET /{id}/contacts` | `servers:read` | Outside domains contacted (FR-058) |
| `DELETE /{id}/players/{playerId}` | `servers:write` | Erase one player |
| `DELETE /{id}/data` | `servers:write` | Delete the database |
| `GET /{id}/components/{component}/frame` | `servers:read` | Page for the sandboxed frame |
| `WS /ws/servers/{name}/addons/{id}` | `servers:read` | Live values and events for the sources the screen subscribes to |

Turning off, blocking or deleting data first answers `409 server.addons.temporary_bans` with the list of bans the game will not end, unless the body has `confirmed: true` (FR-054). If the program does not answer, the list is replaced by a general warning.

Admin routes, right `modules:manage` as for module installation: `GET`, `PUT /admin/addons/policy`; `PUT /admin/addons/secrets/{domain}/{key}`; `GET /admin/addons/clusters` (which cluster has which policy revision). The module catalog and module page answers gain `addons[]`.

## Rights per action

| Action's `as` | Right today |
|---|---|
| `kick`, `ban`, `unban`, `mute`, `unmute`, `whitelist`, `message`, `module-action` | `servers:write` |
| `console` or missing | `servers:console` |

The route table lets the action route through with `servers:read`; the handler then looks up the action and refuses unless the right is held. An unknown value refuses. A test walks every action of every official addon with a user who lacks the right (SC-008).

## Personal data

Fields of type `ip` are removed for users without `servers:console`. Answers of a program are untrusted: address-like text in any string field is masked for the same users.

## Audit

One row per action, setting, rule, secret name, approval, erase and delete, with the person. Commands sent by a program: one row each with `addon:<module>/<id>` as the actor and the rule, taken from the gate's journal; declared reading commands are left out.

## Remote clusters

The gateway accepts these additional exact paths for a UID-bound server: `/addon/v1/read`, `/addon/v1/exec`, `/addon/v1/events` (to the agent) and `/addons/{id}/query`, `/action`, `/journal`, `/health` (to that addon's gate).
