# Contract: API (spec 050)

## Create / update GameServer (`POST /servers`, `PUT /servers/{name}`)

The body may carry `spec.customVersion {version, loader}`. `validateAndProtectGameServer` resolves it against the server's template:

| Case | Status | Message key |
|---|---|---|
| template has no `customVersion` | 400 | `server.custom_version.not_supported` |
| version fails the pattern | 400 | `server.custom_version.invalid` |
| loader not listed | 400 | `server.custom_version.unknown_loader` |
| no image range covers it (e.g. weekly snapshot, no `snapshotImages`) | 400 | `server.custom_version.no_image` |
| both `spec.version` and `spec.customVersion` | 400 | `server.custom_version.both_set` |

Spec 039 applies the same permissions as for `spec.version`. On creation, check provisioning and template selection at the new placement. For changes to an existing server require `settings.version.view` and `settings.version.edit` for the field `version`. A custom version cannot set `spec.image`. Typed `GET` and `PUT /servers/{name}/settings/version` share one string field, `fields.version`. Use a catalog ID, `<version>+<loader>` for a custom selection, or clear the field for the default. A rejected field change can return 403 before template validation.

The typed read includes `controls.version.versionChoices` for the current template. The same limited choices are available to a provisioner on a selected template. The `selectionOnly` custom rule carries a pattern, optional labels, loaders and ranges. Each range supplies its exclusive `below` bound where applicable and a `runtimeTag` that can be empty. Selecting a version never supplies the image or launch environment.

## Mod registry (`GET …/registry/search`, `…/versions`, mod updates)

For a server on a custom version the filter is `loader = customVersion.loader`, `gameVersion = customVersion.version` (as a catalog entry's `loader`/`gameVersion`).

## Modpacks ("All loaders", spec 035 FR-014 as amended)

Version rows gain an optional custom target:

```json
{ "id": "…", "serverVersion": "1.12.2-forge" }                       // catalog target (unchanged)
{ "id": "…", "customVersion": { "version": "1.7.10", "loader": "forge" } }  // custom target (new)
```

Install body (`POST …/modpack`): `serverVersion` (catalog id) **or** `customVersion {version, loader}`; both → 400 `server.modpack.server_version_both_set` ("choose a catalog server version or a custom version, not both"); a custom target the pack cannot run → 400 `server.modpack.server_version_mismatch` as today. A custom target writes `spec.customVersion` and removes `spec.version` in the same update; a catalog target removes `spec.customVersion`. The same Version view and edit checks apply to both switches. Supplying either selection explicitly requires Version view even if it matches the server. The version list with `allLoaders=true` also requires Version view. Only show alternative targets permitted by both the initial and current Version edit decisions.
