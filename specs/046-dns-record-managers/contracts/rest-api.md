# Contract: panel API routes (spec 046)

Mounted in `api/cmd/main.go`, all behind the existing admin role check (OD-3), all with `?cluster=` like other per-cluster resources, all audited (FR-025, `api/internal/audit`). The API only creates and edits `DNSZone`, credential Secrets and Admin `DNSRecordSet`s; it never calls a manager.

| Method + path | Body / result | Notes |
|---|---|---|
| `GET /dns/zones` | `{items: [{name, zone, kind, provider, state, message, lastSyncTime, ownedRecords, credentialsSet}]}` | `credentialsSet` is a bool; secret values are never returned |
| `POST /dns/zones` | `{zone, kind, provider, credentials{...}, defaultTTL, hosted{...}, clusters[]}` | creates the Secret then the DNSZone in each listed cluster; 409 if the zone exists there; a Hosted zone can exist in one cluster only. A failure part-way removes what this request wrote, bound to the UIDs it created; the audit row says `rollback=complete`, or `rollback=incomplete` with `left=` listing every object it could not remove (review 3, F15) |
| `GET /dns/zones/{name}` | zone + status | |
| `PATCH /dns/zones/{name}` | `{defaultTTL?, credentials?, hosted?, paused?}` | `credentials` replaces the Secret data. All or nothing: when the credentials write fails after the zone fields were saved, the zone spec is put back; if that also fails, 500 `server.dns.zone_saved_credentials_not_saved` names the saved fields (review 3, F16) |
| `POST /dns/zones/{name}/test` | `{state, message}` | sets an annotation the hub reacts to by re-running the check |
| `DELETE /dns/zones/{name}?keep_records=false` | | `keep_records=true` sets `paused` first so the hub leaves records |
| `GET /dns/zones/{name}/records` | `{items: [{id, name, type, ttl, values, owner, server?, state}]}` (`server`: the owning GameServer's name, on `owner: gameplane` rows only) | hosted zones: every record; provider zones: Gameplane-owned only |
| `POST /dns/zones/{name}/records` | `{name, type, ttl, values}` | hosted zones only (OD-5); written to the zone's Admin DNSRecordSet |
| `PUT` / `DELETE /dns/zones/{name}/records/{id}` | | 403 `owned_by_gameplane` on a server-owned record |
| `POST /dns/zones/{name}/import` | zone file text, 1 MiB max | hosted zones, only while the zone has no Admin records yet (one-time import); SOA and apex NS lines ignored; returns parsed count and rejected lines |

Server records need no new route: `GET` of a GameServer already returns `status.dns`. Turning publication off is the existing server update with `spec.networking.dns.publish=false` (permission: whoever may edit the server's networking today).

Settled details (OPEN-DECISIONS.md OD-9, valgul 2026-11-30): routes sit under `/dns` like every other API route (no `/api/v1` prefix); lists return `{items: [...]}`; a create on several clusters is all or nothing; the caller must be admin of each target cluster; with the DNS CRDs absent every route returns 404; a record `id` is the first 16 hex characters of sha256(name + type); `/test` returns the current state at once and does not wait for the hub.
