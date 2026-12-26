# Contracts: API routes for SFTP

The API uses JSON for metadata and raw bytes for file transfers. The login route returns the same `server.sftp.login_failed` message for rejected credentials, accounts and targets (core rule 3).

## Called by the SFTP server (bearer: SFTP service token `gpsftps_…`)

Each request carries one JSON object of at most 1 MiB. Unknown fields, repeated fields and trailing values return 400. The API rechecks the same service credential and registration UID before issuing, extending or ending sessions. Both active service tokens can manage sessions on their own registration during rotation.

### `POST /sftp/v1/login`

Request: `{"username": "alice" | "alice+survival" | "alice+mods/survival", "password": "…"}` or `{"username": "…", "publicKey": "<authorized_keys line>"}` (the SFTP server has already verified the client's signature for that key), plus `"remoteAddr": "203.0.113.7:51234"`.

Response 200: `{"sessionToken": "gpsftp_…", "expiresAt": "…", "user": "alice", "target": null | {"namespace": "mods", "server": "survival", "uid": "…"}}`.
Response 401: generic. Response 429: rate limited (same limiter keys as `/auth/login`: username and source address).

The API splits `username` at the last `+` after the complete login name (R4, FR-005a). A valid bare email keeps any tags before the `@`. For example, `alice+ops@example.org` opens the server tree, `alice+ops@example.org+survival` selects the default namespace and `alice+ops@example.org+mods/survival` selects the `mods` namespace.

The API checks the login name against panel usernames, chosen SFTP usernames and eligible default display names, in that order. A target login also requires the file-access check (research R8) to allow listing the target. Missing, malformed and inaccessible targets return the same generic 401.

### `POST /sftp/v1/sessions/check`

Request: `{"sessionTokens": ["gpsftp_…", …]}` (up to 500). Response: `{"revoked": ["gpsftp_…", …]}`. Called every 30 s.

### `POST /sftp/v1/sessions/end`

Request: `{"sessionTokens": ["gpsftp_…", …]}` (up to 500). Response 204, no body. Revokes each listed session issued for the service token's cluster, in one transaction; unknown, foreign-cluster and already revoked tokens are ignored without error. The SFTP server calls it when it turns away a session after login (per-user session cap reached, SSH handshake failed) so the API session does not linger. Not audited.

## Called by the SFTP server (bearer: SFTP session token `gpsftp_…`)

The daemon keeps the session token private. The API pins the token to the cluster
registration. A targeted SSH connection uses the namespace, name and UID returned
at login as its fixed root. It must reconnect to select a replacement server.
A tree connection selects a server and UID from the current inventory.
Neither login form grants access by itself.

`GET /sftp/v1/servers` returns `{namespace, server, uid, write}` items from
`VisibleServers` for the token's cluster. The API rechecks the current registration,
session, account and linked service token once after enumeration. The response
uses `Cache-Control: no-store`. The `write` value is a hint.

The [session guard](../../../api/internal/auth/sftp_guard.go) also admits the
following file operations under `/servers/{name}/files/`. Each method is exact.

| Method | Operations |
|---|---|
| GET | `list`, `stat`, `download`, `statfs`, `readlink`, `editread`, `editstat` |
| POST | `mkdir`, `rename`, `chown`, `setattr`, `symlink`, `link`, `editopen`, `edittruncate`, `editsync`, `editcommit` |
| PUT | `stream`, `editwrite` |
| DELETE | `delete`, `editabort` |

The guard rejects upgrades and dashboard-only routes, including archive requests
and multipart uploads. Admission still requires the [file policy](../../../gp-module/pkg/serveraccess/file_requests.go)
for the operation. Each edit request carries the selected path. Requests after
`editopen` also carry the edit ID. The agent verifies the original credential,
UID, path and policy before publication. See the [operation parameters](../../../api/docs/openapi.yaml).

Every file route uses the file-access check below. The daemon supplies exactly one `expectedUID` matching the live GameServer on every file request. For a listing entry younger than 5 seconds it can send `GET /servers/{name}/files/stat?path=…&expectedUID=…&listed=1`. After checking the live target, session, SFTP access and independent stat permission, the API can return 204 without contacting the agent. This authorizes reuse of that entry for the current request only. Open probes with `intent` still reach the agent. A typed delete (`type=file` or `type=dir`) verifies the current permissions and object type without requiring a separate stat.

`stat`, `rename` and `stream` are also mounted for the dashboard session. The Files tab uploads through `stream` (OD-6). The multipart `files/upload` route stays for one release. On a stopped or asleep server a request that needs the agent first ensures file-only access (R3) and answers `503` with `server.files.starting` after 60 s if it is not ready.

## Called by the dashboard (cookie session)

| Route | Permission | Purpose |
|---|---|---|
| `GET /users/me/sftp` | signed in | address, port, host key fingerprint, username (panel), `loginName` (the SFTP username, FR-005a), `customLoginName` (chosen or default), keys, password state |
| `PUT /users/me/sftp/login-name` | signed in | `{loginName}` sets the SFTP username, `""` returns to the default → `{loginName, customLoginName}`; 400 `server.sftp.login_name_invalid`, 409 `server.sftp.login_name_taken` |
| `POST /users/me/sftp/keys` | signed in | add key `{name, publicKey}` |
| `DELETE /users/me/sftp/keys/{id}` | signed in | remove key, revokes sessions using it |
| `POST /users/me/sftp/password` | signed in | generate or regenerate `{length: 20..40}` → `{password, length, createdAt}` shown once. The UTC timestamp matches the profile entry, including fractional seconds. |
| `DELETE /users/me/sftp/password` | signed in | revoke |
| `GET /users/{id}/sftp` | `userSftp:read` | Inspect key metadata and password status. Key bodies, passwords and hashes are omitted. |
| `DELETE /users/{id}/sftp/keys/{keyId}` | `userSftp:read` and `userSftp:revokeKey` | Revoke a specific key and its sessions. |
| `DELETE /users/{id}/sftp/password` | `userSftp:read` and `userSftp:revokePassword` | Revoke the password and its sessions. |
| `GET /clusters/{name}/sftp` | `sftp:endpoint:read` or `sftp:tokens:read` | Show only the sections the caller may read. |
| `PUT /clusters/{name}/sftp` | `sftp:endpoint:read` and `sftp:endpoint:edit` | Set a remote endpoint with `{address, hostKeyFingerprint}`. Returns `200 {cluster, address, hostKeyFingerprint, updatedAt}`. The local endpoint is read-only (`server.sftp.endpoint_local`). |
| `POST /clusters/{name}/sftp-token` | `sftp:tokens:read` and `sftp:tokens:issue` | Returns `201 {id, cluster, prefix, createdAt, lastUsedAt, revokedAt, token}`. The secret is shown once. Two active tokens cause 409 `server.sftp.token_limit_reached`. |
| `DELETE /clusters/{name}/sftp-token/{id}` | `sftp:tokens:read` and `sftp:tokens:revoke` | Revoke an active token on this registration and its sessions. Returns 204 on success or 404 `server.sftp.token_not_found` for a missing token. |

The existing `users:manage` and `cluster:manage` grants retain their respective account and registration operations. The API checks target account protections before any administrative revocation. Personal credential management stays with the owner. Each cluster duty applies to the same verified registration UID. See the [Spec 039 fleet permissions](../../039-per-server-access/contracts/fleet-permissions.md).

A caller with both views can receive this response from `GET /clusters/{name}/sftp`.

```json
{
  "cluster": "edge-1",
  "local": false,
  "capabilities": {
    "viewEndpoint": true,
    "editEndpoint": true,
    "viewTokens": true,
    "issueToken": false,
    "revokeToken": true
  },
  "address": "sftp.edge-1.example.com:2222",
  "hostKeyFingerprint": "SHA256:…",
  "tokens": [{"id": 12, "cluster": "edge-1", "prefix": "gpsftps_ab12…", "createdAt": "…", "lastUsedAt": null, "revokedAt": null}]
}
```

The response always includes all five capability flags. Endpoint readers receive `address` and `hostKeyFingerprint`, each `null` when unset. Token readers receive `tokens` listing active tokens only, newest first, or `[]` when none exist. The response omits all fields of a section the caller cannot read. A registration missing both views gives the same 404 as an unknown registration (`server.not_found`). A caller who can see a section but lacks a required mutation duty gets 403.

SFTP session tokens cannot call the dashboard routes (403 `server.forbidden`). The panel's own cluster (`local: true`) reads its address from Helm values (`sftp.publicAddress`, passed to the API as `GAMEPLANE_SFTP_PUBLIC_ADDRESS`) and its fingerprint from the host key Secret (`GAMEPLANE_SFTP_HOST_KEY_SECRET`, key `host_key`). Remote clusters read both from the stored endpoint in `sftp_cluster_endpoints`.

New endpoint writes require an OpenSSH `SHA256:` fingerprint containing exactly 32 digest bytes encoded as 43 unpadded standard Base64 characters. Older stored values remain available for display. Invalid encodings return `server.sftp.fingerprint_invalid`. The address accepts a host or bracketed IPv6 literal with an optional decimal port from 1 to 65535 and has a limit of 255 UTF-8 bytes. Invalid addresses return `server.sftp.endpoint_invalid`.

## Agent transport

The panel forwards file operations to `/v1/targets/{uid}/scoped/files/{operation}`
over the authenticated agent connection, directly or through the gateway.
It supplies one file policy for the same UID. Older agents cannot enforce this
scope. The panel never retries the request on an unscoped route.
See the [agent operations](../../../agent/specs.md) and
[scoped handlers](../../../agent/internal/files/scoped.go).

- `GET stat` returns metadata for an authorized path. A missing permitted path returns 404.
- `POST rename` takes `{from, to, overwrite}` for one server. Both parents must exist. Reject reserved names, the root and moves outside the data volume.
- `PUT stream` takes `path` and an optional nonnegative `offset`. For a positive offset, copy the prefix from the current file. The offset cannot exceed its size. Check free space and the upload limit before publishing the staged file.
- `statfs` and `readlink` require volume-wide stat permission. `chown` and `setattr` require volume-wide write and read permissions. A hard link may have names in multiple subtrees. Both link creation routes require volume-wide create, list, read and download permissions.

## File-access check (API-internal, research R8)

The SFTP and dashboard Files routes use the same UID-bound file policy. The agent checks the actual object, descendants and overwrite effects before making a change.

```go
// api/internal/rbac/fileaccess.go
type FileAction string // list, stat, read, download, create, write, upload, rename, mkdir, delete

type FileTarget struct{ Cluster, Namespace, Server string; Paths []string }
type ServerRef struct{ UID, Cluster, Namespace, Name string; CanUpload bool }

type FileAccess interface {
    // VisibleServers returns the servers on cluster whose files the user may list.
    VisibleServers(ctx context.Context, user *auth.User, cluster string) ([]ServerRef, error)
    // Allow decides one action on target; rename passes {from, to}.
    Allow(ctx context.Context, user *auth.User, action FileAction, target FileTarget) error
    // FilterEntries retains permitted entries and traversal to selected descendants.
    FilterEntries(ctx context.Context, user *auth.User, target FileTarget, names []string) ([]string, error)
}
```

Under Spec 039, SFTP requires effective `server.view` and `sftp.connect` plus Files grants after Blocks on this UID and path. Target login and discovery also require a reachable `files.list` path. Legacy fleet grants and owner rights contribute only their mapped operations. A service token, a personal credential or a retired collaborator assignment supplies no server rights.

Listing, stat and read are independent. Download requires read as well. Each upload requires `files.upload` and the applicable create and list or write and read grants. Resume always requires write and read on the existing file. A rename checks both paths, the source removal, destination creation, descendants and any overwritten entry. Deletion requires read on files and list on directories. The [server action catalog](../../../gp-module/pkg/serveraccess/catalog.go) records these dependencies.
