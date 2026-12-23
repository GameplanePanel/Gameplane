# Contract: gp-module import-egg

```text
gp-module import-egg <egg.json|egg.yaml|-> [--out <dir>] [--answers <file.yaml>]
    [--name <name>] [--port <number>/<tcp|udp|both>[:<name>]]... [--storage <size>]
    [--memory <size>] [--image <label>] [--offline] [--json] [--overwrite]
```

- Writes `module.yaml`, `template.yaml`, `README.md`, the original egg and `import.json` to `<dir>` (default: the module name), then runs `validate` on it. `package` includes the two extra files.
- Prints the report as a table, or with `--json` as one object with `report`, `module` and `template` (the exact file texts).
- Reads files only; it does not fetch links. Image digests are looked up unless `--offline`; then the report says that images are not pinned, and `validate` fails until they are.
- Never asks questions. A missing required answer is named with the option that gives it.
- Same egg, answers and digests as the panel: same `template.yaml`, byte for byte. Only person, date and source in `import.json` differ. A test compares both.

| Exit code | Meaning |
|---|---|
| 0 | Imported |
| 1 | Refused: blocking report entry or failed validation |
| 2 | Wrong usage or missing answer |
