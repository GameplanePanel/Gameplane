# Contract: config edits

```yaml
configEdits:
  - file: server.properties
    format: properties
    create: true
    set:
      - path: server-port
        value: "{{server.port}}"
      - path: "servers.*.address"
        when: "localhost"          # optional: only change this value
        value: "{{config.HOST}}"
```

`agent config-edit` runs as the server's user before each start, after `config-init`. Placeholders are filled by the operator: `{{config.NAME}}`, `{{env.NAME}}`, `{{server.port}}`, `{{server.ip}}`, `{{server.memoryMiB}}`. A filled value is never searched for placeholders again.

| Format | Path | Kept as it was |
|---|---|---|
| `properties` | Key | Comments, order, other lines |
| `ini` | `section.key`; `[a.b]key` for names with dots | Comments, order |
| `json` | Dots, `[0]`, `*` for each entry | Order of keys, unknown keys; layout is written again |
| `yaml` | As json | Comments, order |
| `toml` | As json, `*` supported | Comments, order |
| `xml` | Elements with dots, `@attribute`, `[name='x'].@value`, `*` | Comments, order |
| `lines` (Pterodactyl's `file`) | Beginning of a line | Every other line; the whole matching line is replaced |

Rules:

- Values are written with the format's own quoting. A line break in a value is refused for `properties`, `ini` and `lines` (FR-019).
- JSON, YAML and TOML keep the type: a value for an existing number or yes/no stays one if it can be read as such; otherwise text. New keys: `true`, `false` and whole numbers become typed.
- A missing key is added; a missing `*` match adds nothing.
- A missing file is created when `create` is true (imports: always), except for `lines`, where only the given lines would exist: reported as a warning.
- Unreadable file, or larger than 10 MiB: left alone, condition `ConfigEdits=False`, start continues.
- Files are opened below the server's folder without following links out of it, and replaced by rename with the old mode.
- Applying the same edits twice changes nothing.
