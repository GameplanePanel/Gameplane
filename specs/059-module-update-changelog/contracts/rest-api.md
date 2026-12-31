# Contract: REST API

All module routes take `?cluster=` as today. "May see modules" is `modules:installed:read`, "may see the catalog" is `modules:catalog:read`, "may update modules" is `modules:upgrade` (the older `modules:read` and `modules:manage` include them). "May see" a server is `server.view`; "may change" it is `settings.general.edit` on its description, so a delegated editor of the general settings can dismiss a notice.

## `GET /modules/{name}/update`

The update window of one installed module. Right: may see modules and the catalog; only starting the update needs the right to update them.

```json
{
  "module": "project-zomboid",
  "source": "official",
  "installedVersion": "1.0.6",
  "targetVersion": "2.0.0",
  "follows": false,
  "held": false,
  "changelogState": "Available",
  "requiresConfirmation": true,
  "notesFingerprint": "sha256:…",
  "releases": [
    { "version": "2.0.0", "date": "2026-12-25", "important": true, "notes": "Copy the world…" }
  ],
  "missingVersions": [],
  "homepage": "https://projectzomboid.com/",
  "servers": {
    "items": [
      { "namespace": "gameplane-games", "name": "my-server", "effect": "restarts" }
    ],
    "hidden": 1
  }
}
```

- `releases` is newest first; the panel lifts important ones to the top.
- `effect`: `restarts`, `next-start` or `waits`.
- `requiresConfirmation` is true with an important note in the range, and when `changelogState` is `Invalid`, `Unverified` or absent.
- `404` unknown module; `409` with code `module_up_to_date` when nothing newer is offered.

`homepage` comes from the catalog entry and is left out unless it is an `https` link.

## `GET /modules/{name}/changelog`

History of an installed module up to its installed version. Right: may see modules. Works when the source is unreachable. Answers `{ "module", "version", "changelogState", "releases" }`.

## `GET /modules/catalog/{module}/changelog?source={source}`

The same for a module that is not installed, up to the offered version of that source. Right: may see the catalog. `source` may be left out when only one source offers the module; otherwise `400`.

## `PATCH /modules/{name}`

Exactly as before this feature: it never refuses because of a note (OD-4). When the move passes over important notes, the answer gains `importantNotes`, a list of releases in the form of `GET …/update`.

## `POST /modules/{name}/update`

Right: may update modules. Answers `200` with the module, as `PATCH` does.

| Body | Effect |
|---|---|
| `{"version": "1.1.0"}` | installs 1.1.0 as a fixed version, when nothing needs a confirmation |
| `{"version": "2.0.0", "confirm": {"version": "2.0.0", "notesFingerprint": "sha256:…"}}` | installs 2.0.0 as a fixed version |
| `{"confirm": {"version": "2.0.0", "notesFingerprint": "sha256:…"}}` | following module only: sets `spec.acceptedVersion`, keeps following |

Refusals are `409` with the window content of `GET …/update` under `update`:

```json
{ "code": "module_update_confirmation_required", "message": "…", "update": { } }
```

| Code | When |
|---|---|
| `module_update_confirmation_required` | an important or unreadable note lies in the range and `confirm` is missing |
| `module_notes_changed` | `confirm` names another version or fingerprint than the current one, or a following module would confirm a version that its source does not offer |
| `module_up_to_date` | the version to confirm is already installed |

- Moving to an older version or to the installed one needs no confirmation.
- An absent `changelogState` does not refuse, so a new API with an older operator behaves as today.
- A body with neither `version` nor `confirm` is refused with `400`. Making a module follow the newest stays with `PATCH` and an empty `version`; the operator then applies the hold.
- With a confirmation, the audit entry `module.update_confirmed module=… source=… from=… to=… notes=…` is written before the change; if it cannot be written, the answer is `500` and nothing changes.

## `GET /modules/catalog`

Each entry gains `changelogState`, `updateVersion` (newest version offered by the source it was installed from), `updateImportant` and `heldUpdate`. A module installed several times has one entry per installed copy.

## `GET /servers/{name}/module-notes`

Right: may see the server.

```json
{
  "module": "project-zomboid",
  "runsVersion": "1.0.6",
  "installedVersion": "1.0.6",
  "offeredVersion": "2.0.0",
  "done": [],
  "ahead": [ { "version": "2.0.0", "important": true, "notes": "…" } ],
  "notesUnreadable": false
}
```

No other server and no source is named. A server whose template is not from a module gets empty lists.

## `POST /servers/{name}/module-notes/dismiss`

Right: may change the server. Body `{"version": "2.0.0"}`, the `runsVersion` that was shown. Answers `204`. `409` if the server runs another version by now. The normal audit row records who did it.

## Uploads and the builder

`POST /modules/sources/{name}/upload` keeps `changelog.yaml` and refuses a damaged one with `400`. The builder's `scaffold`, `validate` and `export` bodies gain an optional `changelogYaml`.
