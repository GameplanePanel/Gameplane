# Contract: API

Shared rules for the three reads:

- Refusals (no permission, unknown cluster, namespace not managed) are the same responses as `/servers` gives and contain no name.
- A cluster read that is forbidden, not served, unreachable or slower than 4 seconds: 200 with `available: false`, `items: []`. The cause is logged without any object name.
- Items are sorted by name. After 1000 items the list stops with `partial: true`.
- MCP tokens cannot call them (the token route list is not extended).
- Each route has an explicit entry in the rule table, before the catch-all read rule.

## `GET /address-pools`

Query: `cluster`, `namespace`, resolved like `/servers`. Permission: `servers:write` there.

```json
{
  "available": true,
  "partial": false,
  "manager": "metallb",
  "items": [
    { "name": "lan", "hint": "192.168.1.200-192.168.1.220" },
    { "name": "public", "hint": "203.0.113.0/28" }
  ]
}
```

| `manager` | `available` | Items |
|---|---|---|
| `metallb` | as read | `IPAddressPool` names in the configured namespace |
| `cilium` | as read | values pools accept for `gameplane.local/lb-pool` |
| `none` | `true` | empty |
| `unknown` | `false` | empty |

## `GET /server-secrets`

Query: `cluster`, `namespace`, and `server` (required). Permission: `servers:write` in that cluster and namespace; being the server's owner or collaborator is not enough.

```json
{
  "available": true,
  "partial": false,
  "items": [{ "name": "survival-extra", "keys": ["password", "token"] }]
}
```

- Holds exactly the Secrets the save check accepts for this live server.
- Missing `server`: 400. Unknown server: 404.
- Never holds a value, a value length, a type, labels or annotations.

## `GET /managed-namespaces`

Permission: `users:manage` or `config:manage`, checked in the handler because the rule table takes one permission per route.

```json
{ "available": true, "partial": false, "items": [{ "name": "gameplane-games" }] }
```

The list is the namespaces the panel manages and is the same for every cluster. `*` is never in it; the form adds "All namespaces" itself.

## Unchanged

`POST /servers`, `PUT /servers/{name}`, `POST /users/{id}/bindings`, `PUT /admin/config/general` and `GET /namespaces` keep their inputs, checks and answers.
