# modulenotes — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** `github.com/GameplanePanel/gameplane/modulenotes`  
**Dependencies:** `golang.org/x/mod`, `gopkg.in/yaml.v3` (Go 1.27+)

## Purpose

Shared reader of a module's `changelog.yaml` (spec 059). Three components must agree on what lies between two module versions, so the rules live here once:
- **Operator**: stores the notes of offered and installed modules, and holds a module without a fixed version before an unconfirmed important note.
- **API**: builds the update window and refuses an unconfirmed important update.
- **gp-module**: reports a missing or damaged file, and writes the first note of a new module.

## Responsibilities

1. Read and check a file (`Parse`): one YAML document, `apiVersion`, known keys only, full semantic versions, no repeated version, no version above the module's own, non-empty notes, and the limits (256 KiB, 200 releases, 8 KiB for one note). Every problem is an `*Error` with its line.
2. Order releases newest first. A file in another order is accepted and `OutOfOrder` names the line, so readers work and `gp-module` can complain.
3. Answer range questions: `Between` (above the installed version, up to the target), `Missing`, `Important`, `ImportantVersions`, `ImportantBetween`.
4. Decide whether an update needs a confirmation (`NeedsConfirmation`): an important note in the range, or notes that exist but cannot be read. No file and an unknown state need none.
5. Identify shown notes (`Fingerprint`), and write a file (`Render`).

## Non-goals / boundaries

- No Kubernetes types, no network, no file access.
- No formatting: `Notes` is untrusted text. The dashboard decides what to show as a list, a link or a command.

## Directory & package layout

```
modulenotes/
├── changelog.go   # Release, Changelog, Error, Parse, Render, limits
├── ranges.go      # State, version order, ranges, NeedsConfirmation, Fingerprint
├── stored.go      # names and annotations of the stored notes
└── *_test.go
```

## External interface / contracts

- The file format is in `docs/module-authoring.md`. The limit for one note counts the trimmed text.
- `Error.Unwrap` returns the YAML library's error when the file is not valid YAML.
- `stored.go` names the ConfigMaps in which the operator stores notes and the API reads them (`OfferedName`, `InstalledName`), and their annotations for the source, the module and the bundle digest.
- `State` values are stored in `ModuleSource.status.modules[].changelogState`: empty (never indexed by an operator that knows the feature), `None`, `Available`, `Invalid`, `Unverified`.
- `ImportantVersions` returns at most 50 versions. A full list may have been cut, so `NeedsConfirmation` is also true for an update that starts below its oldest entry.
- Versions compare by semantic precedence. Build metadata is ignored, so `1.0.0+a` and `1.0.0+b` are the same version.

## Testing

Unit tests in `changelog_test.go` and `ranges_test.go`; coverage gate 90 (`.testcoverage.yml`). CI only (repository rule 8).
