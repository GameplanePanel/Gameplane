# Implementation Plan: Pterodactyl egg import

**Branch**: `spec-055/egg-import` (the branch kept its first name) | **Date**: 2026-12-23 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/056-egg-import/spec.md` (OD-1 to OD-3 settled by the maintainer 2026-12-23). Planning raised one new decision, OD-4 (a Gameplane install image). This plan is written for its recommended answer; the other answer removes one image and changes one conversion rule, nothing else.

## Summary

A new Go module, `eggpkg`, reads an egg and turns it into a normal module bundle plus a report. The dashboard wizard (through the API) and `gp-module import-egg` both call it, so they give the same result. The bundle lands in the upload source like any uploaded module. Eggs need five things that Gameplane templates cannot express today, so the GameTemplate gains them for every module: an **install step**, a **start script**, **config edits**, a **ready text** and a **stop signal**. The operator runs the install in its own pod before the first start, with the same user, storage and network limits as the game. User settings reach the start script only as environment variables, never as part of the command.

```mermaid
flowchart LR
    E[Egg: file, text or link] --> W[Import wizard / gp-module]
    W --> C[eggpkg: read, convert, report]
    C --> M[Module in the upload source]
    M --> T[GameTemplate]
    T --> I[Install pod, once]
    I -->|files on the server's volume| G[Game pod: edit config, start script]
    G -->|console text| O[Operator: ready]
```

## Technical Context

**Language/Version**: Go 1.27 (eggpkg, operator, agent, API, gp-module); TypeScript strict + React 19 (dashboard).

**Primary Dependencies**: existing ones: `yaml.v3`, `bundlefetch/oci` (image digests), `netguard.IsPublic` (links), controller-runtime. New in-repo module `eggpkg/`. New image `egg-installer` (OD-4). No new web dependency.

**Storage**: GameTemplate and GameServer fields; two extra files in the uploaded bundle (original egg, import record); one ConfigMap and one Secret per server that has an install step, start script or config edits; a marker file on the server's volume. No database migration.

**Testing**: unit tests (`eggpkg` reader, converter, report; agent config editor and install runner), envtest (install state machine, stop signal, ready text, API rights), vitest (wizard, report, install view), and a new e2e bucket `egg-import` with small egg fixtures written for it, one of them hostile. The 30-egg run is a separate, manually started workflow. Changes to existing tests need the maintainer's sign-off first.

**Target Platform**: Kubernetes (k3s and multi-node), amd64 and arm64; the panel's own cluster and registered ones. Most public eggs are amd64 only; the import checks the image and says so.

**Project Type**: Kubernetes operator + API gateway + web dashboard (monorepo).

**Performance Goals**: egg to usable template in under 3 minutes (SC-001); reading and converting an egg under 1 second without image lookups; install output on screen within 2 seconds.

**Constraints**: no root unless the panel's restricted setting is off (OD-1); no plain HTTP links; the GameTemplate CRD takes no new validation rules (its cost budget is nearly used up), so new fields are checked in Go; the chart is near its size limit, so fields get short descriptions and size is checked in the first PR; bundles stay readable for older Gameplane versions, which refuse them by minimum version.

**Scale/Scope**: egg at most 1 MiB, install script at most 128 KiB, at most 100 settings (the largest public game egg has 52); 253 public game eggs as the reference set.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Bucket `egg-import` covers US1 to US5 with a fake game; the 30-egg run measures SC-002 to SC-004. |
| II. Design-first UI | Pass | Wizard, report, install state and reinstall dialog are designed in `design.fig` and exported before React work. |
| III. Language best practice | Pass | `%w`; `make generate && make manifests`; strict TypeScript; no suppressions. |
| IV. Spec-driven | Pass | Contracts here; new `eggpkg/specs.md`; `specs.md` of operator, agent, api, web and gp-module; `docs/module-authoring.md`, `docs/security.md`, new `docs/egg-import.md`. |
| V. Delegation | Pass | Implementation through workflows with an explicit model per agent (CLAUDE.md rule 13). |
| VI. CI verifies | Pass | Locally only compile checks. |

Post-design re-check: passes. New parts are justified under Complexity Tracking.

## Project Structure

### Documentation (this feature)

```text
specs/056-egg-import/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md                    # this file
├── research.md                # measurements and choices, the 30-egg sample
├── data-model.md
├── quickstart.md
├── checklists/requirements.md
├── contracts/
│   ├── egg-mapping.md         # each part of an egg: where it goes, what is reported
│   ├── template-fields.md     # new GameTemplate and GameServer fields
│   ├── install-step.md        # pod, limits, states, failure reasons
│   ├── config-edits.md        # line-level edits per format
│   ├── rest-api.md            # panel routes, rights, audit
│   └── cli.md                 # gp-module import-egg
└── tasks.md                   # /speckit-tasks, on the maintainer's command
```

### Source Code

```text
eggpkg/                        # new Go module: formats, converter, report, update diff (coverage 90)
egg-installer/                 # new image (OD-4): Dockerfile, package stand-in
operator/
├── api/v1alpha1/              # gametemplate_types.go, gameserver_types.go
└── internal/controller/       # gameserver_install.go, gameserver_ready_text.go,
                               #   gameserver_launch.go, gameserver_stop_attach.go
agent/internal/
├── installrun/                # new: `agent install-run`, copied into the egg's image
└── configedit/                # new: `agent config-edit`, init container before the game
api/internal/handlers/         # modules_import.go, server_install.go, module_upload.go
gp-module/cmd/gp-module/       # import_egg.go
web/src/
├── routes/ModuleImport.tsx    # wizard and update view
└── routes/tabs/               # install output and reinstall on the server page
charts/gameplane/              # CRDs, install pod in the public egress policy, image value
test/e2e/                      # bucket egg-import, fixture eggs and fake game
.github/workflows/             # egg-sample.yaml, started by hand
docs/egg-import.md             # guide for people coming from Pterodactyl (FR-037)
```

**Structure Decision**: the converter is its own module because the API and `gp-module` must give the same result. The install runner and the config editor are subcommands of the agent, whose image is already on every node with a game and whose binary is static, so it runs inside any egg's image.

## Phases

Delivered as stacked pull requests, each green and useful by itself.

| Phase | Content | Proves |
|---|---|---|
| 0. Fixtures | One egg per format version and per edit format, exported from real panels or written by hand; the sample list frozen with a checksum per egg | Older formats (R1 open row) |
| 1. Design | Wizard, report, install state, reinstall and update in `design.fig` | The maintainer approves the look |
| 2. Template abilities | Install step, start script, config edits, ready text, stop signal: CRD, operator, agent, chart, validator, builder | US2, with a hand-written module |
| 3. Reading and converting | `eggpkg`, `gp-module import-egg`, `egg-installer` image | US3 and US4 without a panel |
| 4. Wizard | API routes, dashboard, audit, remote clusters | US1 |
| 5. Update and guide | Three-way update, export, documentation | US5, US6 |
| 6. Sample run | All 30 eggs on a default panel, a person or bot joins each | SC-002 to SC-004 |

Phase 6 needs game clients. Several sample games already have a join test in `test/e2e`; the rest need a person who owns the game.

## Risks

| Risk | Handling |
|---|---|
| Fewer than 25 of 30 eggs work | Only part of the sample was tried for this plan (R3). Phase 6 runs before the release, and the number goes back to the maintainer if it is missed |
| Eggs are out of date: Vintage Story's now needs a newer .NET image than its egg names, and Valheim crashed here even when started the Pterodactyl way (R3) | The image can be changed in the wizard and per server; the last console lines stay visible |
| A script says "done" but downloaded nothing (seen 7 times, R4) | An empty volume counts as a failed install; a nearly empty one shows a warning |
| A script fills the disk (seen once: 33 GB in 90 seconds, R4) | The runner stops it at the server's storage size |
| The CRD or the chart gets too large | Sizes checked in the first PR of phase 2, before anything builds on the fields |
| Overlap with spec 039 (unmerged) | No permission is added; reinstall uses `servers:write`, which 039 can make finer |
| The operator already slows down above about 100 servers | Console watching runs outside the reconcile loop, only while a server starts, with a fixed maximum |

## Complexity Tracking

| Addition | Why needed | Simpler alternative rejected because |
|---|---|---|
| Five template abilities | Without them most eggs give a server that cannot start, stop or be configured | Hiding them in shell scripts inside the template: no states, no limits, no report |
| New Go module `eggpkg` | API and CLI must agree (FR-007) | Two converters would drift |
| Separate install pod | Different image, limits and lifetime; a failed install must not look like a crashing game | An init container reruns with every pod and cannot be kept from repeating safely |
| Image `egg-installer` (OD-4) | 53 of 253 public game eggs install packages, which needs root | Root by default was refused in OD-1; leaving them broken puts SC-002 at risk |
