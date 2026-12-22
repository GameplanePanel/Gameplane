# Contract: gate and program

All connections use TLS with certificates on both sides ([sandbox.md](sandbox.md)). Version prefix `/v1`; additions only within a version.

## Program to gate

| Route | Purpose |
|---|---|
| `GET /v1/game/events?after=<n>` (WebSocket) | The agent's event stream |
| `POST /v1/game/read` `{source, params}` | A declared source, parsed; not free text |
| `POST /v1/game/exec` `{command \| action + params, reason, rule?}` | A command. A program may send any command (FR-004 says so); it is journaled |
| `POST /v1/outbound/{service}` `{method, path, query, headers, body}` | An outside call |
| `POST /v1/alerts` `{title, text, level}` | An alert through Gameplane's notification channels; 20 an hour |

`outbound` answers `{status, body?}`; `body` is missing for services whose address is the secret. Errors: `domain_not_trusted`, `domain_not_approved`, `secret_missing`, `limit_reached`, `address_refused`, `redirect_refused`, `timeout`. Header names the program may set: `Accept`, `Content-Type`, `Accept-Language`.

## Panel to gate

| Route | Purpose |
|---|---|
| `POST /v1/panel/query` | Passed to the program |
| `POST /v1/panel/action` | Passed to the program, with the person's name and request ID |
| `GET /v1/panel/journal?after=<n>&wait=25s` | Commands, alerts, contacts, limit hits; entries up to `after` are deleted |
| `GET /v1/panel/health` | Program, database, game connection |

## Gate to program

| Route | Purpose |
|---|---|
| `GET /v1/info` | `{protocol: 1, name, version}`; must answer within 30 s after start |
| `PUT /v1/config` | Description, settings (secret settings only as "set" or "not set"), rules, schedules, retention, storage limit. Sent at start and on change |
| `POST /v1/query` `{query, params, limit, cursor}` | Rows for a screen; at most 1 MiB, 5 s |
| `POST /v1/action` `{action, params, actor, requestId}` | A `program` action, or notice of a `command` action that is done (`done: true`) |
| `POST /v1/test` `{rule}` | Dry run |
| `POST /v1/erase` `{playerId}` | |
| `GET /v1/health` | |

Answers are checked against the declared fields; unknown fields are dropped, wrong types become "could not read". A program that fails its health check three times in a row is restarted by the operator, with growing pauses.

## Queries of the ready-made program

`players.list`, `players.get`, `sessions.list`, `notes.list|add|remove`, `bans.list`, `actions.list`, `chat.search`, `events.list`, `samples.range`, `executions.list`. All page with `cursor`; `samples.range` returns at most 500 points per line.

Its actions: `timed-ban`, `lift-ban`, `add-note`, `remove-note`.
