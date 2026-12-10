# Implementation Plan: Custom game version

**Branch**: `spec-050/plan` | **Date**: 2026-12-07 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/050-custom-game-version/spec.md` (OD-1 to OD-6 settled by the maintainer 2026-12-07; spec PR #1263 merged). Planning raised no new open decision.

## Summary

A GameTemplate may declare `spec.customVersion`: a pattern for a typed version, the env var that receives it, the loaders a custom version can use (each with its env), and image ranges (releases, and optionally weekly snapshots) that pick the Java runtime. A GameServer selects a custom version with `spec.customVersion: {version, loader}` instead of `spec.version`. One shared stdlib Go module `gameversion/` turns the pair into the same `GameVersion` entry a catalog pick gives, marked custom, so the operator (image, env, per-loader mod volume with its own `cmods-` prefix), the API (create/update validation, Mods tab filter, modpack matching) and the manifests all reuse the existing paths. The dashboard mirrors the resolver in TypeScript for the "Custom version" choice in the wizard, Settings → Version and the modpack picker. The minecraft-java module declares the rule.

## Technical Context

**Language/Version**: Go 1.27 (operator, API, gp-module); TypeScript strict + React 19 (dashboard).

**Primary Dependencies**: controller-runtime; new in-repo stdlib-only module `gameversion/` (Go `regexp`, `crypto/sha256`) required by operator, API and gp-module; HeroUI v3, TanStack Query, react-intl (dashboard). No new dependency.

**Storage**: Kubernetes resources only (two new optional CRD fields). No panel database change.

**Testing**: unit tests for the resolver (`gameversion/*_test.go`, coverage minimum 90); envtest for the operator (`gameserver_version` resolution, volume names, env order) and API (`validateAndProtectGameServer`, registry filters, modpack matching); vitest for the dashboard (`lib/customVersion`, wizard step, Settings → Version, modpack picker); e2e in the `operator` bucket (custom selection renders image/env/PVC and rolls out) and a real Minecraft join on a custom version in the minecraft bot test (research R8). gp-module validator unit tests. Every test change needs valgul's sign-off first.

**Target Platform**: Kubernetes (k3s and multi-node), amd64 and arm64.

**Project Type**: Kubernetes operator + API gateway + web dashboard (monorepo) plus the module repository.

**Performance Goals**: none beyond today's reconcile path (one regexp match and a short range scan per reconcile).

**Constraints**: CRD CEL cost budget on GameTemplate is already near its limit (spec 046 T008 lesson): template rules are checked by `gp-module validate` and the operator, not CEL. Non-admins must not reach arbitrary images (`spec.image` stays admin-only): a custom version only ever runs an image the template lists. The typed version flows into env, so its charset is fixed by the CRD.

**Scale/Scope**: one template (minecraft-java) declares the rule; ~10 loaders, 4 release ranges, 3 snapshot ranges.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Operator bucket e2e for the custom selection render + rollout; minecraft bot e2e joins a server created on a custom version (real handshake). |
| II. Design-first UI | Pass | Wizard version step, Settings → Version and the modpack picker row are designed in `design.fig` and exported before React work (task T020). |
| III. Language best practice | Pass | `%w` wrapping; `make generate && make manifests` after the CRD edit; strict TS, no `any`; no lint suppressions. |
| IV. Spec-driven | Pass | Spec merged (#1263); plan and tasks here; `operator/specs.md`, `api/specs.md`, `web/specs.md`, `gp-module/specs.md` and `docs/module-authoring.md` updated in the implementation PR. |
| V. Delegation | Pass | Implementation through workflows per CLAUDE.md rule 13 (scout brief, haiku/sonnet fix agents, review one tier up). |
| VI. CI verifies | Pass | Locally only `go build ./...` and `npx tsc --noEmit`. |

Post-design re-check: passes. No deviation to record.

## Project Structure

### Documentation (this feature)

```text
specs/050-custom-game-version/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md              # this file
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── crd.md           # GameTemplate.spec.customVersion, GameServer.spec.customVersion
│   ├── api.md           # validation errors, registry filters, modpack install body/rows
│   └── ui.md            # wizard, Settings → Version, modpack picker rules
└── tasks.md             # /speckit-tasks
```

### Source Code

```text
gameversion/                    # new stdlib-only module (go.work, Makefile GO_MODULES, replace in operator/api/gp-module go.mod, Dockerfile COPY, coverage 90)
├── go.mod
├── gameversion.go              # Rule/Selection/Entry, Resolve, ordering, CheckRule, VolumeKey
├── gameversion_test.go
└── specs.md
operator/api/v1alpha1/
├── gametemplate_types.go       # + CustomVersionSpec (+ loaders, image ranges, placeholder); GameVersion.Custom (json:"-")
└── gameserver_types.go         # + CustomVersionSelection; CEL: not both version and customVersion
operator/internal/controller/
├── gameserver_version.go       # resolveVersion: custom branch; cmods- volume/PVC names through modVolumeMount/modVolume/reconcileModPVC
├── backup_manifest.go, recovery_manifest.go   # GameVersion from the resolved entry
├── restore_upload.go           # resolved entry ID; archiveGameVersionOlder compares release numbers only
└── gameserver_version_envtest_test.go (or the existing version envtest)
api/internal/handlers/
├── resources.go                # validateAndProtectGameServer: customVersion checks (400 + i18n key)
├── registry.go                 # activeVersionEntry/activeVersion: custom entry
├── registry_server_version.go  # matchServerVersions custom fallback; serverVersionTarget custom target
└── registry_modpack.go         # install body customVersion; one write with spec.customVersion
gp-module/internal/validator/   # customVersion rules (pattern compiles, loaders, ranges, last open)
i18n/packs/                     # new en strings (+ fr via Weblate flow)
web/src/
├── types.ts                    # mirror both fields
├── lib/customVersion.ts        # TS mirror of the resolver
├── lib/capabilities.ts         # activeVersion returns the custom entry
├── routes/CreateServer.tsx     # version step: Custom version card
├── routes/tabs/settings/Version.tsx
├── components/modpack-version-picker.tsx, modpack-confirm-dialog.tsx
design.fig + assets/design-export/
modules (GameplanePanel/module): minecraft-java/template.yaml (customVersion), README.md, module.yaml 2.15.0, .schema/gametemplate.schema.json (regenerated)
test/e2e/gameserver_custom_version_e2e_test.go (operator bucket), minecraft bot test addition
docs/module-authoring.md, operator/specs.md, api/specs.md, web/specs.md, gp-module/specs.md, changelog/unreleased/
```

**Structure Decision**: the resolver lives once in the new stdlib module `gameversion/`, used by the operator, the API and gp-module, so they cannot drift (the API does not depend on the operator module, research R1); CRD types stay in `operator/api/v1alpha1` and convert to the module's plain types. The dashboard mirrors the resolver like `activeVersion` mirrors `resolveVersion` today.

## Phases

- **Phase 0 (research.md)**: R1 where the resolver lives, R2 how a custom entry is marked and its volume named, R3 version ordering and range format, R4 the Minecraft ranges and pattern (Java requirements), R5 validation layers (CRD shape, API, operator, gp-module; no CEL on the template), R6 API surfaces, R7 modpack fallback, R8 testing, R9 overlap with open PRs.
- **Phase 1**: `data-model.md`, `contracts/*`, `quickstart.md`.
- **Phase 2** (`/speckit-tasks`): one Gameplane PR (OD-6) built in order: types + resolver → operator → API → gp-module → design → dashboard → docs/changelog/e2e; one module PR; then the modules pointer bump (in the same Gameplane PR when the module PR merges first, else a follow-up bump).

## Complexity Tracking

| Deviation | Why needed | Simpler alternative rejected because |
|---|---|---|
| A new in-repo Go module `gameversion/` | One resolver for operator, API and gp-module; the API does not import the operator module | Importing the operator module into the API couples the images and pulls controller-runtime in; duplicating the logic drifts |
