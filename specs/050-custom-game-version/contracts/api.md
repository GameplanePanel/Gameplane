# Contract: API (spec 050)

## Create / update GameServer (`POST`/`PUT /api/…/gameservers`)

The body may carry `spec.customVersion {version, loader}`. `validateAndProtectGameServer` resolves it against the server's template:

| Case | Status | Message key |
|---|---|---|
| template has no `customVersion` | 400 | `server.custom_version.not_supported` |
| version fails the pattern | 400 | `server.custom_version.invalid` |
| loader not listed | 400 | `server.custom_version.unknown_loader` |
| no image range covers it (e.g. weekly snapshot, no `snapshotImages`) | 400 | `server.custom_version.no_image` |
| both `spec.version` and `spec.customVersion` | 400 | `server.custom_version.both_set` |

Permission: the same as changing `spec.version` (servers:write in the namespace). `spec.image` stays admin-only; a custom version never sets it.

## Mod registry (`GET …/registry/search`, `…/versions`, mod updates)

For a server on a custom version the filter is `loader = customVersion.loader`, `gameVersion = customVersion.version` (as a catalog entry's `loader`/`gameVersion`).

## Modpacks ("All loaders", spec 035 FR-014 as amended)

Version rows gain an optional custom target:

```json
{ "id": "…", "serverVersion": "1.12.2-forge" }                       // catalog target (unchanged)
{ "id": "…", "customVersion": { "version": "1.7.10", "loader": "forge" } }  // custom target (new)
```

Install body (`POST …/modpack`): `serverVersion` (catalog id) **or** `customVersion {version, loader}`; both → 400 `server.modpack.server_version_both_set` ("choose a catalog server version or a custom version, not both"); a custom target the pack cannot run → 400 `server.modpack.server_version_mismatch` as today. A custom target writes `spec.customVersion` and removes `spec.version` in the same update; a catalog target removes `spec.customVersion`. The servers:write check of OD-14 A applies to both.
