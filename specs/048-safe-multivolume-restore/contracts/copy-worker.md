# Contract: archive worker `copy` and `rollback` modes

The operator starts the worker (agent image, `buildArchiveWorkerPod`) with these mounts:

- `/staging`: the upload's staging claim, **read-write** (today read-only).
- `/targets/<logicalName>`: each target volume, read-write.

## Inputs (environment)

| Variable | Mode | Meaning |
|---|---|---|
| `ARCHIVE_COPY_VOLUMES` | copy, rollback | Comma-separated logical names, in copy order (unchanged). |
| `ARCHIVE_STAGING_DIR` | copy, rollback | Default `/staging` (unchanged). |
| `ARCHIVE_COPY_DROP_TOP_FOLDER`, `ARCHIVE_COPY_ABSOLUTE_LINKS`, `ARCHIVE_SOURCE_GAME_BUILD` | copy | Unchanged. |
| `ARCHIVE_COPY_SAFETY` | copy | `true`: take the safety copy (steps 2-6). Set by every operator that has spec 048. Unset: today's copy, and the `safetyCopy` key is left out, which the operator reads as `not-taken`. A set value with a read-only `/staging` is refused before any change. |

`rollback` reads only the journal and the safety copies; it never reads `/staging/unpacked`.

## Steps of `copy`

1. Read config, check the game build, open and preflight every volume (unchanged).
2. If `/staging/safety/journal.json` exists, the run is a resume: continue from the recorded states (a journal in `copying` with any volume `Replacing`/`Replaced` goes straight to roll-back; a fresh copy never restarts over a touched volume).
3. Check the staging filesystem holds every target's used blocks and entries; refuse otherwise (no target changed).
4. For each volume: journal `Saving`, copy `/targets/<v>` → `/staging/safety/volumes/<v>` (root-scoped walk, never follows links, keeps modes, links and mtimes, skips `lost+found`), journal `Saved`. Any error: delete `/staging/safety`, report, exit 1. No target changed.
5. For each volume: journal `Replacing`, `replace()`, journal `Replaced`.
6. On an error in step 5: journal `rolling-back`; for each volume in `Replacing` or `Replaced`: `Restoring`, clear the target, copy the safety tree back, `Restored`. Then report.
7. On success: journal `done`, report. The operator deletes the staging claim.

## Steps of `rollback`

Read the journal; restore every volume in `Replacing`, `Replaced` or `Restoring` (step 6); report. A journal with no touched volume reports success with an empty list.

## Journal (`/staging/safety/journal.json`)

```json
{
  "version": 1,
  "run": "taking | copying | rolling-back | rolled-back | done",
  "volumes": [{ "name": "primary", "state": "Saved" }]
}
```

Written as temp file + `fsync` + `rename` + directory `fsync`. Unknown `version` → the worker refuses and reports; nothing is changed.

## Termination message (JSON)

```json
{
  "copiedVolumes": ["primary"],
  "error": "volume \"mods\": ...",
  "safetyCopy": "removed | rolled-back | rollback-failed | not-taken",
  "restoredVolumes": ["primary", "mods"],
  "rollbackError": ""
}
```

`copiedVolumes` and `error` keep their meaning. `removed` means no old data needs keeping: either every target was replaced, or the run failed before it changed any target (refused staging mount, preflight, no room, unreadable entry); the operator then says nothing changed. `rollbackError` is set with `rollback-failed`, which a copy run also reports when its journal cannot be read (whether a target changed is unknown, so the old data is kept). The `rollback` mode reports `removed` when there is no journal. Older operators ignore the new keys; a newer operator reading an old worker's message (no `safetyCopy`) treats it as "not taken" and fails the restore with today's message.
