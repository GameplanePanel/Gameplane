# Implementation Plan: Cluster pickers with live data

**Branch**: `spec-053/cluster-pickers` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/053-cluster-pickers/spec.md`. OD-1 and OD-2 were settled by the maintainer on 2026-12-21. Planning raised no new open decision.

## Summary

> 2026-12-31: re-checked against `master` after spec 039. The fields, routes and files that changed are in [research.md](research.md) R11, which wins over this page.

Seven text boxes become dropdowns filled from the cluster, with typing always possible. Three small API reads supply the names: address pools, the Secrets a server may use with their key names, and the namespaces Gameplane manages. One shared dashboard component, `ClusterPicker`, handles every field and its fallback. The chart publishes which address manager each cluster runs, because today only the operator knows.

## Technical Context

**Language/Version**: Go (API), TypeScript strict + React 19 (dashboard), Helm; at the versions pinned on `master`.

**Primary Dependencies**: client-go dynamic client, chi, HeroUI v3, TanStack Query. No new dependency.

**Storage**: none. Saved values keep their format.

**Testing**: API unit and envtest, vitest, Kind e2e; all in CI only.

**Target Platform**: Kubernetes, single-node k3s and multi-node, home and registered remote clusters, MetalLB or Cilium or neither.

**Project Type**: API gateway + web dashboard + chart.

**Performance Goals**: lists shown within 2 s with 500 Secrets in the namespace; no form waits more than 5 s.

**Constraints**: no Secret value leaves the API; read-only permissions; clusters without the new permission keep working by typing; unchanged request bodies.

**Scale/Scope**: seven fields on five screens, three routes, one ConfigMap.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | An e2e test on the MetalLB cluster reads the pools, creates a server on a listed one, checks a server Secret is listed without its value and an unowned one is not, and that a read-only user is refused. |
| II. Design-first UI | Pass | The picker states and the five screens are designed in `design.fig` and exported before React work. |
| III. Language best practice | Pass | `%w`, strict TS, no suppressions. |
| IV. Spec-driven | Pass | Spec and plan here; `api/specs.md` and `web/specs.md` change with the code. |
| V. Delegation | Pass | Implementation through workflows per CLAUDE.md rule 13. |
| VI. CI verifies | Pass | Locally only `go build ./...` and `npx tsc --noEmit`. |

Post-design re-check: passes, no deviation. Existing tests that need edits are listed in [research.md](research.md) R9; their exact before/after is shown to the maintainer for sign-off before the dashboard step.

## Project Structure

### Documentation (this feature)

```text
specs/053-cluster-pickers/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── checklists/requirements.md
├── contracts/{api,ui,chart}.md
└── tasks.md
```

### Source Code

```text
charts/gameplane/templates/
├── address-manager.yaml                   # new: ConfigMap gameplane-address-manager
├── api.yaml                               # pool read rules, by address manager
└── api-credentials.yaml                   # get on that ConfigMap
api/internal/handlers/
├── cluster_choices.go                     # new: shared answer type, timeout, sorting
├── address_pools.go                       # new: GET /address-pools
├── server_secrets.go                      # new: GET /server-secrets
└── managed_namespaces.go                  # new: GET /managed-namespaces
api/internal/rbac/rbac.go                  # one rule per route
api/cmd/main.go                            # mounts
web/src/
├── components/ui/ClusterPicker.tsx        # new, shared with spec 052
├── lib/useClusterChoices.ts               # new: query, 5 s limit, retry
├── lib/endpoints.ts, types.ts             # three reads
├── routes/CreateServer.tsx                # fields 1 and 3
├── routes/tabs/settings/Networking.tsx    # field 2
├── routes/tabs/settings/EnvVars.tsx       # fields 4 and 5
├── routes/Users.tsx                       # field 6
├── routes/AdminSettings.tsx               # field 7
└── demo/handlers.ts                       # sample names
i18n/locales/                             # new strings
design.fig, assets/design-export/
test/e2e/                                  # one test, registered in buckets.sh within the login budget
docs/networking.md, docs/gateway-install.md, docs/security.md
api/specs.md, web/specs.md, changelog/unreleased/
```

**Structure Decision**: each read has its own handler file and the picker its own component, so PR #1237 (spec 039) and this work meet only at the seven call sites.

## Phases

- **Phase 0**: [research.md](research.md), no unknown left.
- **Phase 1**: [data-model.md](data-model.md), [contracts/](contracts/), [quickstart.md](quickstart.md).
- **Phase 2** (`/speckit-tasks`, on the maintainer's command): one Gameplane PR, in order: chart → API → design → `ClusterPicker` → address pools (US1, US2) → server Secrets (US3) → namespaces (US4) → e2e, docs and changelog. No module or component repository changes.

## Risks

| Risk | Handling |
|---|---|
| PR #1237 rewrites four of the five screens | Small call sites, separate files; merge `master` in after it lands and re-check permissions and the Secret exclusions |
| Spec 052 needs the same dropdown | `ClusterPicker` is named here; whichever ships first creates it |
| Remote clusters lack the ConfigMap or the grant | Text box, as today; optional grant documented |
| A Secret value leaks through the new read | The answer type has no field for one; a test searches the whole response for a known value |
| Field 3 has nothing to list in the wizard | Known and outside this spec; it shows the empty state |

## Complexity Tracking

No violation to justify.
