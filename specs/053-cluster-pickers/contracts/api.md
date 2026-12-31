# Contract: API

All four routes extend v1 and are described in `api/docs/openapi.yaml`. Shared rules:

- Refusals (no permission, unknown cluster, namespace not managed) are the same responses as `/servers` gives and contain no name.
- A cluster read that is forbidden, not served, unreachable or slower than 4 seconds: 200 with `available: false`, `items: []`. The cause is logged without any object name.
- Items are sorted by name. After 1000 items the list stops with `partial: true`.
- Only a dashboard session can call them: no MCP token, no SFTP session. The permission is checked again after the read.
- A server the caller cannot see answers 404, a missing permission 403.
- Each route has an explicit entry in the rule table, before the catch-all read rule.

## `GET /address-pools`

For a server about to be created. Query: `cluster`, `namespace`, resolved like `/servers`. Permission: the one of `POST /servers` there.

## `GET /servers/{name}/address-pools`

For an existing server. Permission: `settings.networking.edit` on the field `addressPool` of that server, so it also serves people who may change only that field.

Both answer:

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

## `GET /servers/{name}/secrets`

Permission: `servers:write` in that cluster and namespace plus the full view of the server, which is what saving the environment needs. Being the server's owner or a member is not enough.

```json
{
  "available": true,
  "partial": false,
  "items": [{ "name": "survival-extra", "keys": ["password", "token"] }]
}
```

- Holds exactly the Secrets the save check accepts as a new environment reference of this live server.
- Never holds a value, a value length, a type, labels or annotations.

## `GET /admin/config/general/namespaces`

Permission: manage access to the general settings section, the one of `PUT /admin/config/general`.

```json
{ "available": true, "partial": false, "items": [{ "name": "gameplane-games" }] }
```

The list is the namespaces the panel manages and is the same for every cluster. `*` is never in it.

## Unchanged

`POST /servers`, `PUT /servers/{name}`, `PUT /servers/{name}/settings/{section}`, `PUT /admin/config/general` and `GET /namespaces` keep their inputs, checks and answers.
