# Contract: cluster objects

## Module

```yaml
apiVersion: gameplane.local/v1alpha1
kind: Module
metadata: { name: project-zomboid }
spec:
  source: { name: official }
  name: project-zomboid
  # no version: follows the newest one
  acceptedVersion: 2.0.0        # important notes up to 2.0.0 are confirmed
status:
  phase: Ready
  appliedVersion: 1.0.6
  heldUpdate:                   # present only while an update waits
    version: 2.0.0
    digest: sha256:…
    reason: ImportantNotes      # or NotesInvalid
    importantVersions: [2.0.0]
  conditions:
    - type: UpdateHeld
      status: "True"
      reason: ImportantNotes
```

- `acceptedVersion` must be a semantic version. It has no effect while `version` is set.
- Confirming from the command line: `kubectl patch module project-zomboid --type merge -p '{"spec":{"acceptedVersion":"2.0.0"}}'`
- `gameplane_modules_held` (gauge, operator) counts modules with `heldUpdate`.

## ModuleSource

```yaml
status:
  modules:
    - name: project-zomboid
      latestVersion: 2.0.0
      homepage: https://projectzomboid.com/
      changelogState: Available   # None | Invalid | Unverified | absent
      importantVersions: [2.0.0]
```

## Stored notes

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: module-changelog-3f9a0c1e5b7d2468   # first 16 hex of sha256("<source>/<module>")
  labels: { gameplane.local/module-changelog: offered }   # "installed" on <template>-changelog
  annotations:
    gameplane.local/module-source: official
    gameplane.local/module-name: project-zomboid
    gameplane.local/module-digest: sha256:…
data:
  changelog.yaml: |
    …
```

- Written only when the content differs. A ConfigMap of the same name that Gameplane does not own is left alone, and the state becomes `Invalid`.
- The offered ConfigMap is written before the status that announces it. If the two digests differ, readers treat the text as unreadable until the next index.
- The label is not the upload label, so it does not trigger a new index.

## GameServer annotations

| Annotation | Written by |
|---|---|
| `gameplane.local/module-version` | operator |
| `gameplane.local/module-version-revision` | operator: content hash of the template that the version was recorded for |
| `gameplane.local/module-notes-seen` | operator once, then the API on dismiss |

None is an input of the game's workload, so a change restarts nothing.
