# Implementation Plan: Module addons

**Branch**: `spec-054/module-addons` | **Date**: 2026-12-22 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/054-module-addons/spec.md` (OD-1 to OD-3 settled by the maintainer 2026-12-22). Planning raised no new open decision. It corrected one fact in the spec: FR-046, standalone panels ([research R19](research.md#r19-standalone-panel)).

## Summary

A module ships addons as extra files in its bundle: `addon.yaml` describes screens, data sources, actions, events, history and settings. The dashboard draws the screens from a fixed set of shared components; a component of the addon's own runs in a sandboxed frame. Turning an addon on creates a `ServerAddon` object. A new operator controller then runs up to three small pods beside the game: the addon's **program** (Gameplane's ready-made one, or the author's), its **database**, and Gameplane's **gate**. The gate is the program's only way out: it relays the game connection, makes calls to trusted domains and holds the secrets. The agent stays the single holder of the RCON connection and gains a shared read cache, a rate-limited command path and an event stream. The API starts every exchange, checks rights per action, and collects alerts and records from the gate. Rust and Minecraft Java ship the first addons.

```mermaid
flowchart LR
    B[Browser] --> A[API]
    A -->|mTLS| G
    A -->|mTLS| AG
    subgraph games["Games namespace"]
      G[Gate, by Gameplane] <--> P[Addon program]
      P --> D[(Addon database)]
      G -->|addon identity, few routes| AG[Agent in the game pod]
      AG --> R[Game server]
    end
    G -->|HTTPS, trusted domains only| X[Discord, Steam]
```

## Technical Context

**Language/Version**: Go 1.27 (agent, API, operator, gp-module, new modules); TypeScript strict + React 19 (dashboard); plain JavaScript for custom components.

**Primary Dependencies**: existing ones, plus `github.com/jackc/pgx/v5` (already used by the API) in the ready-made program. New in-repo module `addonpkg/`. New images `addon-gate` and `addon-runtime`, built like `sentinel`. Official `postgres` image, pinned by digest. No new web dependency.

**Storage**: new CRD `ServerAddon`; ConfigMaps for addon descriptions, component code and the policy; one PostgreSQL volume per running addon that declares a database; panel database migration 029 (policy, journal position, outside contacts).

**Testing**: unit tests (`addonpkg` parsers, matchers and rules; gate; runtime), envtest (controller, API rights), vitest (renderer, frame bridge), and e2e in three new buckets: `addons` (operator, API, rules against a fake game server), `addon-sandbox` (hostile program and hostile component, on a network plugin that enforces and on one that does not), and the existing Rust and Minecraft bot tests extended. Changes to existing tests need the maintainer's sign-off first.

**Target Platform**: Kubernetes (k3s and multi-node), amd64 and arm64; the panel's own and registered clusters.

**Project Type**: Kubernetes operator + API gateway + web dashboard (monorepo) plus the module repository.

**Performance Goals**: a join, leave or chat line on screen and in rules within 5 s for 95% (SC-003); server FPS change below 2% with 200 players and 20 rules (SC-009).

**Constraints**: program + database at most 256 MiB, gate 48 MiB; no restart of a game server when an addon is turned on or off; no plain HTTP; program and database start only where the sandbox is proven; the GameTemplate CRD takes no new validation rules (its cost budget is nearly used up); the bundle must stay readable for older Gameplane versions.

**Scale/Scope**: up to 10 addons per module, 20 screens per addon, 100 rules and schedules per server; 200 players; first addons: Rust (about 8 screens, one custom map) and Minecraft Java (about 5).

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Every user story has an e2e scenario in [quickstart.md](quickstart.md); sandbox claims are proven by hostile test programs, not by reading manifests. |
| II. Design-first UI | Pass | Addons area, every shared component, admin pages, Rust and Minecraft screens are designed in `design.fig` and exported before React work (FR-045). |
| III. Language best practice | Pass | `%w`; `make generate && make manifests` for the new CRD; strict TypeScript; no suppressions. |
| IV. Spec-driven | Pass | Contracts here; `specs.md` of agent, api, operator, web, gp-module, i18n updated and new ones for `addonpkg`, `addon-gate`, `addon-runtime`; `docs/security.md`, `docs/module-authoring.md` and a new `docs/addons.md`. |
| V. Delegation | Pass | Implementation through workflows with an explicit model per agent (CLAUDE.md rule 13). |
| VI. CI verifies | Pass | Locally only compile checks. |

Post-design re-check: passes. New parts (one CRD, one Go module, two images) are justified under Complexity Tracking.

## Project Structure

### Documentation (this feature)

```text
specs/054-module-addons/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md                    # this file
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── addon-package.md       # addon.yaml, files, limits, gp-module checks
│   ├── components.md          # shared components and their properties
│   ├── crd.md                 # ServerAddon, GameTemplate status, policy ConfigMap, Helm values
│   ├── rest-api.md            # panel routes, rights, audit
│   ├── agent-game-link.md     # /addon/v1/* on the agent
│   ├── gate-api.md            # gate for the program, gate for the panel, program protocol
│   ├── sandbox.md             # pods, network rules, identities, enforcement check
│   └── frame-bridge.md        # custom components
└── tasks.md                   # /speckit-tasks, on the maintainer's command
```

### Source Code

```text
addonpkg/                      # new Go module: format, validation, parsers, matchers, rules (coverage 90)
addon-gate/                    # new image: game link relay, outside calls, secrets, journal,
                               #   `sandbox-check` and `db-guard` subcommands
addon-runtime/                 # new image: ready-made program (rules, schedules, timed bans, history)
agent/internal/
├── rcon/                      # continuous read loop and fan-out for WebSocket RCON
└── gamelink/                  # new: read cache, exec limits, event ring, addon identity check
operator/
├── api/v1alpha1/serveraddon_types.go, gametemplate_types.go (status.addons)
└── internal/controller/       # serveraddon_controller.go, serveraddon_{pods,network,pki,policy}.go,
                               #   module_addons.go (bundle to ConfigMaps)
bundlefetch/oci/               # addon layer names and size caps
api/internal/
├── addons/                    # new: catalog, rights per action, queries, journal collector, policy sync
├── handlers/addons.go         # routes
├── ws/addons.go               # live channel; gateway/ and gatewayprotocol/: addon routes
├── notify/events.go           # event type addon.alert
└── db/migrations/common/029_addons.sql
gp-module/internal/            # init --addon, validate, preview with samples, package
i18n/                          # addon texts in the module's locale files
web/src/
├── components/addons/         # renderer, shared components, frame host
├── routes/tabs/Addons.tsx     # server tab; addon screens as sub-routes
└── routes/…                   # admin policy page; addon section on the module page
charts/gameplane/              # CRD, RBAC, images, DNS rule exclusion, policy ConfigMap, values
test/e2e/                      # buckets addons, addon-sandbox; hostile program and component fixtures
modules/rust/addons/rust-admin/            # module repository
modules/minecraft-java/addons/moderation/  # module repository
```

**Structure Decision**: new code sits in the monorepo. `addon-gate` and `addon-runtime` share `addonpkg` with four existing modules and change together with them; splitting them out can follow spec 051 later.

## Phases

Delivered as stacked pull requests, each green and useful by itself.

| Phase | Content | Proves |
|---|---|---|
| 0. Recording | Real traffic with a connected player: Rust (R1 open rows), Minecraft (R2). Anonymised samples become fixtures and preview data. | Every "Rust addon" row is possible, or goes back to the maintainer |
| 1. Design | Addons area, shared components, admin pages, Rust and Minecraft screens in `design.fig` | Maintainer approves the look |
| 2. Format and game link | `addonpkg`, bundle layers, operator storage, agent game link, `gp-module` | US4 checks and preview |
| 3. Screens and actions | `ServerAddon`, API routes and rights, renderer, live channel, admin policy | US1 without timed bans on Minecraft; US6 |
| 4. Sandbox and program | gate, sandbox check, database, journal, trusted domains, secrets, ready-made program | US2, US3 |
| 5. Custom components | frame, bridge, hostile tests | US5 |
| 6. First addons | Rust, Minecraft Java, author documentation, load measurement | SC-001 to SC-010 |

Phase 0 needs a person with a Rust client to join a test server once; a session cannot do that.

## Risks

| Risk | Handling |
|---|---|
| Rust does not report deaths, or changes a line's wording with a monthly update | Phase 0 recording; each matcher reports "could not read" instead of guessing; the fix is a module update, not a Gameplane release |
| A browser hole lets a component send data out | Hostile test in three browsers; only addons whose files the admin installed; components can be blocked panel-wide |
| Memory per server grows | Program and database exist only while the addon is on; limits shown before turning it on |
| Overlap with spec 039 (unmerged) | No permission added here; the action-to-permission mapping is one table that 039 can repoint |

## Complexity Tracking

| Addition | Why needed | Simpler alternative rejected because |
|---|---|---|
| Three pods per addon | OD-2 and OD-3: the database reaches only the addon, secrets stay with the panel's sidecar | Containers in one pod share their network, so the rules could not differ (R4) |
| New CRD `ServerAddon` | Own lifecycle, own controller, rules follow a clone | GameServer fields would tie addon faults to the game server's loop (R10) |
| New Go module `addonpkg` | Six consumers must read the format in the same way | Copies would drift; the offline check would lie |
| Ready-made program | FR-049: authors without a program of their own | Without it every addon with a rule needs code |
