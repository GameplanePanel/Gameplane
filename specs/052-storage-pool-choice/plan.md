# Implementation Plan: Storage choice for game servers

**Branch**: `spec-052/storage-pool-choice` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/052-storage-pool-choice/spec.md`. OD-1 to OD-3 were settled by the maintainer on 2026-12-21. Planning raised no new open decision.

## Summary

The operator can already place a server on a named StorageClass; the dashboard never asks. This plan adds a small API read that lists the target cluster's StorageClasses to anyone who may create servers there, a dropdown in the New Server wizard, and a check at creation. The operator gains a status field that names the storage in use, and keeps a server's later volumes and snapshot restores on the storage of its data. Settings shows the storage read-only.

## Technical Context

**Language/Version**: Go (operator, API), TypeScript strict + React 19 (dashboard), at the versions pinned on `master`.

**Primary Dependencies**: controller-runtime, client-go, chi, HeroUI v3, TanStack Query. No new dependency.

**Storage**: Kubernetes PVCs and StorageClasses. No panel database change.

**Testing**: operator envtest, API unit and envtest, vitest, Kind e2e; all in CI only.

**Target Platform**: Kubernetes, single-node k3s and multi-node, home and registered remote clusters.

**Project Type**: operator + API gateway + web dashboard.

**Performance Goals**: one StorageClass list per wizard visit and cluster (cached 30 s in the browser); one extra get per creation with an explicit class.

**Constraints**: servers created on the default must stay identical; remote clusters without the grant must keep working; no change for GitOps manifests.

**Scale/Scope**: a handful of StorageClasses per cluster; one new route, one status field, two screens.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | An e2e test lists the classes, creates a server on the non-default one through the API and checks its PVC and status; an unknown name is refused. Kind already has two classes (`standard` and `gameplane-e2e-install-default`). |
| II. Design-first UI | Pass | The wizard step and Settings → Resources are designed in `design.fig` and exported before React work. |
| III. Language best practice | Pass | `%w`, codegen in the same commit, strict TS, no suppressions. |
| IV. Spec-driven | Pass | Spec and plan here; `operator/specs.md`, `api/specs.md` and `web/specs.md` change with the code. |
| V. Delegation | Pass | Implementation through workflows per CLAUDE.md rule 13. |
| VI. CI verifies | Pass | Locally only `go build ./...` and `npx tsc --noEmit`. |

Post-design re-check: passes, no deviation. Test edits: only the three named in OD-3, signed off there.

## Project Structure

### Documentation (this feature)

```text
specs/052-storage-pool-choice/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── checklists/requirements.md
├── contracts/{api,operator,ui}.md
└── tasks.md             # /speckit-tasks, not created yet
```

### Source Code

```text
operator/api/v1alpha1/gameserver_types.go          # + status.storageClassName (+ codegen, CRD copies)
operator/internal/controller/
├── gameserver_storageclass.go                     # new: one resolver for data, extra and mod PVCs
├── gameserver_controller.go                       # reconcilePVC uses it
├── gameserver_extravolumes.go                     # reconcileExtraPVCs uses it
├── gameserver_version.go                          # reconcileModPVC uses it
├── gameserver_status.go                           # writes status.storageClassName
└── restore_volumesnapshot.go                      # source PVC's class on the restored server
api/internal/handlers/
├── storage_classes.go                             # new: GET /storage-classes and the lookup used at creation
└── resources.go                                   # validateAndProtectGameServer: unknown and changed class
api/internal/rbac/rbac.go                          # rule: GET storage-classes needs servers:write
api/cmd/main.go                                    # mount, passing the install-time default
web/src/
├── types.ts, lib/endpoints.ts                     # status field, StorageClasses.list
├── components/server/StorageClassField.tsx        # new: dropdown with the text fallback
├── routes/CreateServer.tsx                        # state, request, review row, YAML preview
└── routes/tabs/settings/Resources.tsx             # read-only row; size edit keeps other fields
i18n/packs/                                        # new strings and the two API messages
design.fig, assets/design-export/
test/e2e/                                          # API test, registered in buckets.sh within the login budget
docs/install.md, docs/gateway-install.md           # default + dropdown + manual move; optional remote grant
operator/specs.md, api/specs.md, web/specs.md, changelog/unreleased/
```

**Structure Decision**: the three copies of the class precedence in the operator become one function, because FR-007 changes that order and three copies would drift. The API route gets its own file to stay clear of PR #1237.

## Phases

- **Phase 0**: [research.md](research.md), no unknown left.
- **Phase 1**: [data-model.md](data-model.md), [contracts/](contracts/), [quickstart.md](quickstart.md).
- **Phase 2** (`/speckit-tasks`, on the maintainer's command): one Gameplane PR, in order: operator → API → design → dashboard → e2e, docs and changelog. No module or component repository changes.

## Risks

| Risk | Handling |
|---|---|
| PR #1237 rewrites the wizard and permissions | Isolated component and handler file; merge `master` in after it lands and re-check the permission |
| Existing remote registrations cannot list classes | Text fallback; documented optional grant |
| The typed fallback differs from spec 053's pickers | 053 is asking whether typing is always offered; align the one component if the answer differs |
| A client sends a PUT without the class | Refused rather than silently dropped; the dashboard keeps the field |

## Complexity Tracking

No violation to justify.
