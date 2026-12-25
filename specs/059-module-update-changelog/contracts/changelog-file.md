# Contract: `changelog.yaml`

Optional file beside `module.yaml`. Bundle layer title `changelog.yaml`, media type `application/vnd.gameplane.module.changelog.v1+yaml`. In an uploaded module's ConfigMap, the key is `changelog.yaml`.

```yaml
apiVersion: gameplane.local/module-changelog/v1
releases:
  - version: 2.0.0
    date: 2026-12-25
    important: true
    notes: |
      Copy the world to the server's storage **before** you update, or it is lost.

      1. With no players online, save the world.
      2. Copy it:

         ```sh
         kubectl exec -n "$NS" "$SERVER-0" -c game -- cp -a /home/steam/zomboid_data/. /home/steam/Zomboid/
         ```
  - version: 1.0.6
    notes: Refreshed the game server image.
```

## Rules

| Rule | `gp-module validate` | Panel |
|---|---|---|
| Unknown `apiVersion` or key | error | `Invalid` |
| Version missing, not semantic, or repeated | error | `Invalid` |
| Version above the one in `module.yaml` | error | `Invalid` |
| Releases not newest first | error | sorted, accepted |
| Empty note | error | `Invalid` |
| File over 256 KiB, over 200 releases, or a note over 8 KiB | error | `Invalid` |
| No entry for the current version | warning, `release-note-missing` | version named as without a note |
| No file | warning, `release-note-missing` | `None` |

`gp-module validate --strict` turns the warning into an error, as for all warnings. In the module repository, `validate.py` always fails on it.

Versions compare by semantic version precedence. Build metadata (`+…`) is ignored, so two versions that differ only there are a repeat.

## Text

Shown formatted: paragraphs, `-` and `1.` lists, `**bold**`, `` `code` ``, fenced command blocks, and `[text](https://…)` links. Links open in a new tab, are marked as leading outside, and show their host. Anything else, HTML included, shows as typed.

## When to set `important`

When the reader must do something before or after the update, can lose data, or loses something that worked. A new game version or a new setting is not important by itself. The text must say what to do, and whether it is before or after.
