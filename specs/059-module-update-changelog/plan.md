# Implementation Plan: Changelog when updating a module

**Branch**: `spec/059-module-update-changelog` | **Date**: 2026-12-25 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/059-module-update-changelog/spec.md` (OD-1 to OD-3 settled). Building starts after spec 039 is on `master` (OD-3).

## Summary

A module gains one optional file, `changelog.yaml`, with a note per version. Each version carries the full history, so the newest bundle is enough to show everything a reader skipped. The operator reads the file when it indexes a source and when it installs a module, and keeps both copies in the cluster. It also holds modules that follow the newest version before an important note. The API builds the update window from those copies and offers an update call that refuses an unconfirmed important update. The dashboard shows the window, the module's history and a notice on each server concerned.

```mermaid
flowchart LR
    A["changelog.yaml in the module"] --> B["Source index"]
    B --> C["Offered notes in the cluster"]
    A --> D["Module install"]
    D --> E["Installed notes in the cluster"]
    D --> H{"No fixed version and an unconfirmed important note?"}
    H -->|yes| W["Keep the version, wait"]
    H -->|no| I["Install"]
    C --> P["API"]
    E --> P
    P --> U["Update window, history, server notice"]
```

## Technical Context

**Language/Version**: Go 1.27 (new shared module, bundlefetch, gp-module, operator, API); TypeScript strict + React 19 (dashboard); Python and Bash (module repository tools).

**Primary Dependencies**: `gopkg.in/yaml.v3` and `golang.org/x/mod/semver`, both already used in the repository. No new web dependency ([R8](research.md#r8-showing-notes-safely)).

**Storage**: one ConfigMap per offered module and one per installed module, in the module namespace; new fields on Module and ModuleSource; two annotations per GameServer. No database migration.

**Testing**: unit tests (parser, range rules, API handlers), envtest (index, hold, confirm, server baseline), vitest (window, history, notice, note renderer), and an e2e test in the bucket `themes`. Changes to existing tests need the maintainer's sign-off first.

**Target Platform**: Kubernetes, single-node k3s and multi-node alike; the standalone panel manages modules of its registered clusters through the same routes.

**Project Type**: web service + operator + dashboard + author CLI.

**Performance Goals**: the catalog, polled every five seconds, makes no extra cluster read. The update window opens in under one second with 250 servers. A source refresh reads no bundle twice.

**Constraints**: a `changelog.yaml` is at most 256 KiB, 200 releases and 8 KiB per note. The packaged Helm chart has about 12 kB left before its size limit (measured 2026-12-22), so this feature adds only CRD fields to it.

**Scale/Scope**: 35 official modules; 5 screens or states to design; 7 pull requests in Gameplane and 1 in the module repository.

## Constitution Check

*Checked before research and again after the design below. No violation.*

| Principle | Result | How |
|---|---|---|
| I. E2E-tested delivery | Pass | The e2e test `TestAPI_ModuleReleaseNotes` covers the refusal, the confirmation, the hold and the server notice on a real cluster. No game module is added, so no join test. |
| II. Design first | Pass | Window, waiting card, history, server notice and phone layout are drawn in `design.fig` and exported before React work (PR 4 before PR 5). |
| III. Language practice | Pass | `%w` errors, no suppressions; CRD edits ship with `make generate && make manifests`. |
| IV. Spec-driven | Pass | `specs.md` of each touched module changes in the same PR; the new Go module gets its own. |
| V. Delegation | Pass | Tasks will be split per PR and per file set. |
| VI. CI verifies | Pass | Only compile checks run locally. |
| Rule 10, operator authority | Pass | The hold lives in the Module reconciler. The API check protects the reader; the operator does not depend on it. |

## Design

### 1. The file and its rules (`modulenotes/`, new shared Go module)

[contracts/changelog-file.md](contracts/changelog-file.md) defines the file. `modulenotes` parses it strictly, and answers three questions the operator, the API and `gp-module` must answer the same way: which notes lie between two versions, which of them are important, and which versions lack a note ([R2](research.md#r2-one-shared-parser)).

### 2. Carrying the file

| Place | Change |
|---|---|
| `bundlefetch/oci/bundle.go` | New layer title `changelog.yaml`, its media type and size cap. An oversized file is replaced by a marker, as for translations, so it never blocks an install |
| `operator/internal/modsrc` | `Bundle.Changelog`; the file is added to the lists of the folder and upload readers |
| `api/internal/handlers/module_upload.go`, `modules_builder.go` | Upload keeps the file; the module builder gets a field for the note of the version being made and writes the file |
| `gp-module/internal/{validator,packager,scaffold}` | Checks, archive, registry push, and a first note in new modules |
| Module repository `build.sh` | Pushes the file as a layer |

Older panels skip layers and files they do not know, and the file sits outside `module.yaml`, whose schema refuses unknown keys in older `gp-module` versions ([R1](research.md#r1-where-notes-live)).

### 3. Operator: index

After a successful index, the ModuleSource reconciler stores the offered notes of each module whose digest changed, then writes the catalog status. That order means the status never announces notes that are not stored. Sources with a signature rule are checked first; a failed check stores no text and sets the state `Unverified`. The bundles come from the index pass itself, through an optional interface beside `Fetcher`, so a Git source is not cloned once more per module ([R3](research.md#r3-storing-the-offered-notes)).

### 4. Operator: hold

Only modules with an empty `spec.version` and an installed version are concerned. The reconciler picks the highest offered version that can be reached without crossing an unconfirmed important note:

- nothing blocks: install the newest, as today;
- an ordinary version comes before the important one: install that ordinary version, then wait;
- the next version is important: keep the installed one.

It records what waits in `status.heldUpdate` and stays `Ready`. `spec.acceptedVersion` confirms notes up to that version and leaves `spec.version` empty, so the module keeps following. Someone who manages modules from files sets the same field there. A damaged `changelog.yaml` counts as important, and the module then stays where it is, because nobody can tell which older version is safe. A module that ships no file at all is not held ([R4](research.md#r4-holding-following-modules)).

### 5. Operator: server baseline

Two annotations on each GameServer, both under the prefix the API already protects from edits:

- `gameplane.local/module-version`: the module version the server's admitted template came from;
- `gameplane.local/module-notes-seen`: notes up to this version are settled for this server.

The first reconcile sets both to the same value. An existing server therefore starts with no old notices, and a new server never shows notes older than itself ([R5](research.md#r5-what-a-server-has-seen)).

### 6. API

[contracts/rest-api.md](contracts/rest-api.md) defines the routes: read the update window, read a history, update with a confirmation, read and dismiss a server's notice. The window is built for the source the module was installed from, because another source may offer other versions. The catalog gains one row per installed copy; today a second copy of the same module replaces the first in the list.

A confirmation names the version and a fingerprint of the notes shown. If either no longer matches, the update is refused and the answer carries the current notes. Each confirmed important update writes an audit entry `module.update_confirmed` with module, source, both versions and the fingerprint. If the entry cannot be written, the update is not sent.

### 7. Dashboard

- **Update window** (new `UpdateDialog.tsx`), opened by **Upgrade**, **Update to v…** and **Review update** on a waiting module.
- **Module card**: a "waits for you" state with the version and reason, an "important" mark on offered updates, and a link to the history.
- **History** (new `ChangelogDialog.tsx`), for installed and offered modules.
- **Server page**: a notice above the tabs, with "not installed yet" or "installed" wording, and **Dismiss** for those who may change the server.
- **Notes**: a small renderer that builds React elements, never HTML.

### 8. Official modules

The module repository gets a `changelog.yaml` for every module, with an entry for its current version, and for Project Zomboid 2.0.0 the important note with its copy steps. `validate.py` then fails when a module's current version has no entry. `validate.py --pin` writes the entry of the versions it raises.

## Project Structure

### Documentation (this feature)

```text
specs/059-module-update-changelog/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── changelog-file.md
│   ├── cluster-objects.md
│   └── rest-api.md
├── checklists/requirements.md
└── tasks.md
```

### Source Code (repository root)

```text
modulenotes/                              NEW Go module: parser, ranges, limits, specs.md
bundlefetch/oci/bundle.go                 layer title, media type, size cap
gp-module/internal/{validator,packager,scaffold}/
operator/
  api/v1alpha1/{module,modulesource}_types.go
  internal/modsrc/{bundle,dir,oci,upload,fetcher}.go
  internal/controller/
    modulesource_changelog.go             NEW: store offered notes
    module_changelog.go                   NEW: store installed notes, hold
    gameserver_module_notes.go            NEW: server annotations
api/internal/handlers/
  modules.go                              update with confirmation, catalog rows
  module_changelog.go                     NEW: window and history
  server_module_notes.go                  NEW: notice and dismiss
api/internal/audit/modules.go             NEW: event name and target
web/src/
  components/modules/{UpdateDialog,ChangelogDialog,ModuleCard}.tsx
  components/server/ModuleNotesNotice.tsx
  components/ui/ReleaseNotes.tsx          NEW: safe renderer
  routes/{Modules,ServerDetail}.tsx
  types.ts, lib/endpoints.ts
design.fig, assets/design-export/
test/e2e/module_notes_e2e_test.go, buckets.sh
docs/{module-authoring,template-rollouts}.md

GameplanePanel/module:
  */changelog.yaml, .schema/changelog.schema.json, build.sh, validate.py
```

**Structure Decision**: extend the existing components; the only new unit is `modulenotes/`, for the rules three of them share. It joins `go.work`, the Makefile's `GO_MODULES`, the CI, publish and weekly race lists, Dependabot, `hack/auto_label.py` and the operator and API Dockerfiles, as `gameversion/` did.

## Delivery

GitHub stacked pull requests, each green by itself. Mergeable only as a stack.

| PR | Content | Useful alone |
|---|---|---|
| 1 | `modulenotes`, bundlefetch, `gp-module`, authoring guide | Authors can write and check notes |
| 2 | Operator: store notes, hold, `acceptedVersion`, server baseline | Following modules wait |
| 3 | API routes, audit, upload, builder | Scripts and the mobile app get the notes |
| 4 | Design and export | |
| 5 | Dashboard: window, card, history | Main request done |
| 6 | Dashboard: server notice | OD-2 done |
| 7 | e2e bucket, remaining docs | |
| module repo | Notes for all modules, `validate.py`, `build.sh`, `--pin` | After PR 1 merges, with its commit as `GAMEPLANE_REF`; then the `modules` pointer bump |

PR 2 and the module repository change must be in the same Gameplane release, or the hold has nothing to act on. PRs 1, 2, 3, 5 and 6 each add a file to `changelog/unreleased/`. PR 3's describes the new update call and says that scripts on the existing one keep working.

### Spec 039 (OD-3)

Spec 039 rewrites the Modules page, the server page, the module API handlers and part of the Module reconciler, and moves `gp-module/internal` to `gp-module/pkg`. It lands first, so the paths above and the permission of each new route are checked again before work starts. The rights in the contract are written as meaning ("may update modules", "may change this server") so they carry over to the new permissions.

## Risks

| Risk | Answer |
|---|---|
| A held module stays old for months | The Modules page shows it, and a metric counts held modules. Notifications are out of scope in the spec. |
| Authors forget to mark a note important | The guide gives the rule. For official modules, review of the note is part of the pull request. |
| Someone updates Project Zomboid before this ships | Not covered. Gameplane's own changelog entry (#1433) is the only warning until then. |
| New API with an older operator on another cluster | Notes read as "not loaded". The panel asks for the confirmation, and the API lets the update through as today. |
| Existing tests that list bundle files exactly | Asked for sign-off before they change. |

## Complexity Tracking

No violation to justify.
