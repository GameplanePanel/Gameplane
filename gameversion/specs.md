# gameversion — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** `github.com/GameplanePanel/gameplane/gameversion`  
**Dependencies:** stdlib only (Go 1.27+)

## Purpose

Shared resolver for custom game versions (spec 050): a server can run a typed game version (for example Minecraft `1.7.10`) that is not in its template's version catalog, through the template's `spec.customVersion` rule. Used by:
- **Operator** (`operator/internal/controller/gameserver_version.go`): turns a `GameServer.spec.customVersion` into the image, env and mod volume the server runs.
- **API** (`api/internal/handlers/custom_version.go`, `registry*.go`): refuses a selection the rule does not accept (400) and offers custom targets for modpacks.
- **gp-module** (`gp-module/internal/validator/`): refuses a broken rule in a module template.

The dashboard mirrors the same rules in `web/src/lib/customVersion.ts`.

## Responsibilities

1. Check a rule (`CheckRule`): anchored pattern that compiles and uses only syntax Go RE2 and JavaScript `RegExp` read the same way; a version env that is a valid env var name (128 characters at most); unique loaders named as lowercase labels (40 characters at most); image ranges whose bounds parse, strictly increase and leave the last entry open.
2. Resolve a selection (`Resolve`): the version is 32 characters at most and matches the pattern, the loader is offered, and an image range covers the version.
3. Order versions (`Parse`, `Compare`): releases on their dotted numbers only (a `-pre1`, `-rc-1` or `-snapshot-1` suffix sorts as its release; missing numbers count as 0), weekly snapshots `YYwNN[a-z]` on (year, week, letter). Releases use `Images`, weekly snapshots `SnapshotImages`.
4. Name a selection (`ID`, `VolumeKey`): the entry ID `<version>+<loader>` and the DNS-safe mod volume key `<folded version-loader>-<8 hex of SHA-256(ID)>`.

## Non-goals / boundaries

- No Kubernetes types: callers convert `GameTemplate.spec.customVersion` and `GameServer.spec.customVersion` to `Rule` and `Selection`.
- No env rendering: `Entry.LoaderIndex` and `Entry.VersionEnv` tell the caller which loader env to apply, followed by `<VersionEnv>=<version>`.
- No upstream lookups: whether a version really exists upstream is not checked (spec 050 OD-3).

## Directory & package layout

```
gameversion/
├── gameversion.go       # Rule, Loader, ImageRange, Selection, Entry, Resolve, CheckRule, Parse, Compare, ID, VolumeKey, errors
└── gameversion_test.go  # Unit tests (90% coverage gate)
```

## External interface / contracts

- `Resolve(rule *Rule, sel Selection) (Entry, error)`: nil rule → `ErrNotSupported`; broken rule → `ErrInvalidRule`; over 32 characters or no pattern match → `ErrPattern`; unknown loader → `ErrLoader`; no covering range (including a weekly snapshot on a rule without `SnapshotImages`) → `ErrNoImage`. Errors wrap the sentinel with `%w` and name the value.
- `CheckRule(rule Rule) error`: wraps `ErrInvalidRule`. Portable pattern syntax: literals, `.`, `[...]` classes (no `[[:x:]]`), escaped punctuation, `\d \D \w \W \s \S \b \B`, groups and `(?:...)`, `|`, `? * + {m,n}`, `^` first and `$` last. Refused: other escapes (`\A`, `\z`, `\Q…\E`, `\p{…}`, `\x{…}`), inline flags and named groups.
- Range bounds: releases are plain dotted numbers (`1.17`, `1.20.5`, `26`); weekly bounds are `YYwNN` without a letter (`21w19`).

## Testing

Unit tests in `gameversion_test.go`; coverage gate 90 (`.testcoverage.yml`). CI only (repository rule 8).
