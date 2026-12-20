# Contract: modpack REST API (api/internal/handlers/registry.go)

All routes are under the existing server scope and use the same RBAC as the Modpacks tab
today: reads need server read, writes need server manage (`mods:manage` on the server).
Every write is audit-logged with action `server.modpack.install|change|remove`, the
provider, project and version. Never in any response or audit entry: the CurseForge key.

## GET /servers/{name}/mods/registry/providers (changed)

Adds two fields per provider:

```json
{ "provider": "ftb", "available": true, "modpacks": true, "modsBrowse": false, "modpacksBlockedReason": "" }
```

- `modsBrowse` false for `modpacksOnly` providers (Mods tab hides them).
- `modpacksBlockedReason`: `"curseforge_key_not_shared"` when the selected version's image
  is in `needsKeyImageTags` and sharing is off. The Modpacks switch hides such providers.

## GET /servers/{name}/mods/registry/projects/{project}/versions?provider=…&type=modpack (changed)

`type=modpack` makes FTB and CurseForge return pack versions. Only versions matching the
server's selected Minecraft version and loader are returned, newest first (Clarification Q5).

Each versions entry also carries two optional fields (both omitted when the provider does not say):

- `releaseType` (string): one of `"release"`, `"beta"`, `"alpha"`. CurseForge maps its numeric
  release type (1, 2, 3) to these; FTB passes its type through only when it is one of the three.
- `publishedAt` (string): RFC 3339, UTC (for example `"2026-11-02T14:03:09Z"`).

### `allLoaders=true` (FR-014, OD-12 C)

With `type=modpack&allLoaders=true`, versions are not filtered by the server's loader and Minecraft version.
Instead each version is matched against the template's `versions[]`: an entry matches when its `loader`
equals one of the version's `loaders` (case-insensitive) and its `gameVersion` (non-empty; moving
"Latest" entries never match) is one of the version's `gameVersions`. The server's current entry wins when
it matches, else the first matching entry in template order. A version no entry matches goes on its closest
entry (OD-15): an entry with one of its loaders whose `image` (digest dropped; the template `image` when
empty) equals the image of the template's lowest numeric-`gameVersion` entry at or above the version's
numeric game version (`1.19.2`, `26.1`; other tags are skipped), or of the newest entry when none is above.
The server's current entry wins when it is one, else the nearest at or above, else the nearest below.
Versions with neither are dropped. Each kept version carries:

- `serverVersion` (string): the matching template version id, e.g. `"26.1.2-neoforge"`.
- `serverVersionName` (string): that entry's `displayName`, e.g. `"26.1.2 · NeoForge"`.

A version neither an exact nor a closest entry runs is kept as a custom version target (spec 050
FR-007) when the template's `spec.customVersion` rule accepts one of its game versions with one of its
loaders and an image covers it. Such a version carries, instead of `serverVersion`:

- `customVersion` (object): `{ "version": "1.7.10", "loader": "forge" }`.
- `serverVersionName` (string): `"1.7.10 · Forge"`.

CurseForge versions carry `loaders` derived from their `gameVersions` tags (`Forge`, `NeoForge`, `Fabric`,
`Quilt`, lower-cased) in every mode.

## GET /servers/{name}/mods/registry/search?…&type=modpack&allLoaders=true (changed)

`allLoaders=true` with `type=modpack` drops the loader and Minecraft version filters from the search.
Ignored for `type=mod`.

## GET /servers/{name}/modpack (new)

```json
{
  "active": { "provider": "curseforge", "project": "all-the-mods-10", "version": "6512345",
              "title": "All the Mods 10", "versionName": "ATM10-2.41", "pinned": true },
  "phase": "Applied",
  "message": "",
  "backupName": "",
  "keyShared": false,
  "missingFiles": [
    { "mod": "Some Mod", "versionName": "1.2.3", "filename": "somemod-1.2.3.jar",
      "downloadPage": "https://www.curseforge.com/minecraft/mc-mods/some-mod/download/123" }
  ],
  "missingFilesUnknown": false,
  "downloadsPath": "downloads/",
  "backupAvailable": true,
  "backupDestination": "offsite"
}
```

- `active` null when no pack. `pinned` false = "Not pinned" (adopted legacy pack).
  While a removal is pending (remove annotation set, `status.modpack.applied` still set),
  `active` is the applied pack with `"pendingRemoval": true`.
- `missingFiles` read live from `missingFilesPath` through the agent sidecar. The agent runs
  beside the game container and mounts the data volume, so the list stays readable while
  the game container exits or crash-loops on the blocked download. Empty when the file is
  absent or the provider has no `missingFilesPath`.
- `missingFilesUnknown` true when no pod exists (server stopped or asleep), so the file
  cannot be read; the tab then says to start the server to check for missing files.
- With full server and backup read access, `backupAvailable` reports the presence of a backup destination. A scoped response requires an eligible pack operation and permission to use the destination before offering a backup.
- `backupDestination` (string, omitted when there is none): the name of the backup destination
  (a Secret labelled `gameplane.local/backup-destination=true` in the server's namespace) the
  pre-change backup goes to; the alphabetically first name when several exist, matching the
  operator's choice. Only a usable destination has a `backupDestinationUid`. The API rechecks that UID on submission.
- Reads never adopt a legacy pack. The leader performs adoption during its startup sweep (spec 039).

## POST /servers/{name}/modpack (changed)

Request:

```json
{ "provider": "curseforge", "project": "all-the-mods-10", "version": "6512345",
  "title": "All the Mods 10", "versionName": "ATM10-2.41", "backupFirst": true }
```

- `version` required (400 `server.modpack.version_required`).
- `serverVersion` (optional, FR-014, OD-13 B): a template version id. When set and different from the
  server's current version, the API checks the entry exists and that `version` is among the pack's
  versions for that entry's loader and Minecraft version, or else among the pack's versions for that
  loader with that entry as a closest entry (OD-15) (400 `server.modpack.server_version_mismatch`
  otherwise; 403 `server.modpack.server_version_forbidden` without effective `settings.version.view` and `settings.version.edit` on `version` under spec 039), then writes `spec.version` together with `spec.modpack` in one update (removing `spec.customVersion`). The audit row
  records the old and new server version.
- `customVersion` (optional, spec 050 FR-007): `{ "version", "loader" }`, never with `serverVersion`
  (400 `server.modpack.server_version_both_set`). When it differs from the server's current version, the
  API checks the template's rule accepts it and that `version` is among the pack's versions for that
  loader and game version (400 `server.modpack.server_version_mismatch` otherwise; the same version access check
  above applies), then writes `spec.customVersion`, removes `spec.version` and writes `spec.modpack` in
  one update. Even when the selection stays the same, check the release against that runtime. Only catalog entries are eligible for a closest match.
- Same provider + project as the active pack = version change; else install. Neither
  empties the mods folder (OD-7 B); only DELETE does.
- 409 `server.modpack.key_required` when the provider is blocked for this server (see
  `modpacksBlockedReason`).
- 400 `server.modpack.backup_unavailable` when a caller with full server and backup read access selects `backupFirst` without a destination. Scoped requests lacking a usable destination receive 403.
- 409 `server.modpack.change_in_progress` while `phase` is `Pending`, `BackingUp` or `Applying`
  (a change the operator has not picked up yet reads `Pending`).
- 202 with the GET body (built from the server object just written, without the agent read, so
  `missingFiles` is `[]`). Its `phase` is `Pending` until the operator picks the change up.
  Writes `spec.modpack` and any authorized switch to a catalog or custom version; the operator applies it.

## DELETE /servers/{name}/modpack?backupFirst=true|false (new)

Removes the pack: deletes `spec.modpack` and sets the `gameplane.local/modpack-remove`
annotation with a new request id. Allowed when `spec.modpack` is set, or when a removal
failed (`status.modpack.applied` set, remove annotation present, `phase=BackupFailed`):
that retry replaces the annotation, so the operator runs the removal again. 404 only when
neither `spec.modpack` nor `status.modpack.applied` is set; same 400/409 rules as POST.
202 with the GET body.

## PUT /admin/registries/curseforge/share (new, admin only)

`{ "share": true }` sets/clears the share annotation on the managed key Secret. 409
`server.registry.share_needs_managed_key` when no managed key exists (only the startup flag).
GET on the same path returns the same shape, and so does a successful PUT:

```json
{ "share": false, "managedKey": true, "keySource": "admin" }
```

- `share` (bool): true only when a managed key exists and the share annotation is `"true"`.
- `managedKey` (bool): true when the managed key Secret holds a non-empty `apiKey`.
- `keySource` (string): where the CurseForge key comes from. `"admin"` when a managed key
  exists, `"startup-flag"` when only the startup flag supplies one, `""` when there is no key.
  Never the key itself.

PUT `{ "share": false }` with no managed key answers 200 with `share` and `managedKey` false.
