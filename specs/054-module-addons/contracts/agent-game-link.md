# Contract: agent game link

Served on the agent's existing port. Clients: the API and gateway (any route, as today) and a gate (these routes only).

A gate is recognised by a certificate of the CA in `addon-ca.crt` next to the agent's own certificate, with the URI name `gameplane://server/<server uid>/addon/<id>`. Another server's UID, or any other path, answers `403`. Without that file no gate can connect. The file is reread when it changes.

| Route | Body | Answer |
|---|---|---|
| `POST /addon/v1/read` | `{command, maxAgeSeconds}` | `{text, readAt}` |
| `POST /addon/v1/exec` | `{command, requestId}` | `{result: done\|failed\|unknown, text}` |
| `GET /addon/v1/events?after=<n>` (WebSocket) | | `{n, time, source: rcon\|console, type, text, origin}` |

Rules:

- `read` shares one answer: callers with the same command within `maxAgeSeconds` (at least 2) get the stored one; callers at the same moment wait for one command.
- A gate's `read` accepts only commands the addon declared as sources; the gate checks this too.
- `exec` limits per server and addon: 60 commands a minute, bursts of 20; `429` with the wait time beyond that. People's actions through the API do not count.
- `exec` refuses a `requestId` seen in the last 10 minutes.
- Command text: at most 1,000 characters, no line breaks or control characters.
- Any answer or event text that contains the RCON password has it replaced.
- `events` starts reading the RCON socket when the first listener connects, and stops with the last. The ring holds 1,000 events; a gap is announced as `{gap: <count>}`.
- `connected` becomes true only after the game has answered a command. The stream sends `{state: connected|lost}`.
- Existing users of the connection (heartbeat, players, console, quiesce, actions) keep working unchanged on the same connection.
