# Implementation Plan: New installs on a highly available PostgreSQL

**Branch**: `spec/055-ha-postgres-default` | **Date**: 2026-12-23 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/055-ha-postgres-default/spec.md` (OD-1 to OD-6 settled by the maintainer on 2026-12-23). Planning raised one new decision, OD-7 (what a render that cannot see the cluster does), settled the same day: it stops until the database is named.

## Summary

The chart gains a *bundled database*: one CloudNativePG `Cluster` named `gameplane-db`, a daily backup job and a restore job. `api.db.driver` becomes empty by default, and an empty value means "look at what exists": a SQLite volume keeps SQLite, a bundled database keeps being used, and a cluster with neither gets a new bundled database. The API keeps its PostgreSQL code and needs three small fixes found while testing. The default changes last, in its own pull request, after the bundled database has passed its tests as an opt-in.

```mermaid
flowchart TD
    H[helm install or upgrade] --> S{api.db.driver set?}
    S -->|sqlite| Q[SQLite volume]
    S -->|postgres + own connection| O[Own PostgreSQL]
    S -->|postgres, no connection| B[Bundled database]
    S -->|empty| L{Can the render see the cluster?}
    L -->|no| F[Stop and name the setting, OD-7]
    L -->|yes| E{What exists?}
    E -->|SQLite only| Q
    E -->|bundled only| B
    E -->|both| F
    E -->|neither| N{CloudNativePG installed?}
    N -->|yes| B
    N -->|no| F
```

The design was tried on a 3-worker kind cluster with a prototype chart and the released v0.6.4 images. What was measured, and what was not tried, is in [research.md](research.md).

## Technical Context

**Language/Version**: Helm templates (Helm 3 and 4), Bash in the backup and restore jobs, Go for the API fixes and the end-to-end tests.

**Primary Dependencies**: CloudNativePG 1.30 or newer, installed by the user; PostgreSQL 18 from `ghcr.io/cloudnative-pg/postgresql` (minimal image, pinned by digest); the restic image the operator already uses, for S3. No new Go module and no new Gameplane image.

**Storage**: one `Cluster` with 3 volumes of 4 GiB, one backup volume of 2 GiB. No database migration, no CRD of ours changes.

**Testing**: chart render tests; Go unit tests for the API fixes; a new end-to-end bucket `bundled-db`; new cases in the upgrade and standalone suites; a separate, manually started 24-hour workflow. The API suite's PostgreSQL job (#1365) moves to PostgreSQL 18. Changes to existing tests need the maintainer's sign-off first.

**Target Platform**: Kubernetes 1.31 and newer for the bundled database, amd64 and arm64. Gameplane itself still supports 1.30, where no supported CloudNativePG release runs, so 1.30 uses SQLite or an own PostgreSQL ([R9](research.md#r9-versions)).

**Project Type**: Helm chart, API gateway and documentation (monorepo).

**Performance Goals**: SC-001, SC-003 and SC-006. Measured so far: the panel was ready 45 seconds after `helm install` and the third copy about a minute later.

**Constraints**: the packaged chart has about 12 kB left before Helm's size limit, and the prototype adds 2.9 kB. Restricted Pod security. Nothing cluster-wide except the admission policy the chart already uses elsewhere.

**Scale/Scope**: one panel database per release, usually far below 1 GiB.

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Bucket `bundled-db`, plus upgrade cases for every way in [database-choice.md](contracts/database-choice.md). |
| II. Design-first UI | Not applicable | No screen changes. |
| III. Language best practice | Pass | `%w`, no suppressions, scripts are checked files under `charts/gameplane/files/`. |
| IV. Spec-driven | Pass | Contracts here; `api/specs.md` and the documentation change in the same pull requests. |
| V. Delegation | Pass | Implementation through workflows with an explicit model per agent. |
| VI. CI verifies | Pass | Locally only compile checks and chart renders. The prototype ran on a disposable cluster and is not evidence for merging. |
| Rule 9, Kubernetes primitives first | Pass | A `CronJob`, a `PersistentVolumeClaim`, a `NetworkPolicy` and an admission policy. The one foreign kind is CloudNativePG's `Cluster` (OD-1). |

Post-design re-check: passes, no entry needed under Complexity Tracking.

## Project Structure

### Documentation (this feature)

```text
specs/055-ha-postgres-default/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md                     # this file
├── research.md                 # what was tried, what was chosen
├── data-model.md               # objects the chart creates and who owns them
├── quickstart.md               # how to check the feature on a cluster
├── checklists/requirements.md
├── contracts/
│   ├── chart-values.md         # values and their rules
│   ├── database-choice.md      # every starting point and its result
│   └── backup-restore.md       # jobs, files, retention, restore rules
└── tasks.md                    # written by /speckit-tasks
```

### Source Code

```text
charts/gameplane/
├── templates/_database.tpl          # new: the database choice, one helper used by all templates
├── templates/database.yaml          # new: the Cluster
├── templates/database-*.yaml        # new: backup and restore jobs, network policy, version guard, alerts
├── templates/{api,validate,crd-apply-hook,NOTES}  # read the helper instead of .Values.api.db
├── templates/servicemonitors.yaml   # database metrics
├── files/db-{backup,restore}.sh     # new
├── examples/                        # driver left empty, with a comment on what to write
└── values.yaml, values.schema.json
api/
├── internal/db/db_postgres.go       # read the CA file again for each new connection
└── cmd/{main,bootstrap}.go          # wait for the database at start; no password in --help
test/e2e/                            # bucket bundled-db, upgrade and standalone cases
deploy/kind/                         # install CloudNativePG, load its images
.github/workflows/                   # bucket in ci.yaml; 24-hour run
docs/                                # install, homelab, production, standalone-panel, argocd, flux,
                                     #   panel-recovery, disaster-recovery, monitoring, troubleshooting, sizing
```

**Structure Decision**: everything sits in the existing chart. A separate chart for the database would mean two installs to keep in step.

## Delivery

Six stacked pull requests, each releasable without the next. Details and branches: [tasks.md](tasks.md).

1. **API fixes.** CA reload, wait at start, no password in `--help`. They also help people on their own PostgreSQL today.
2. **Bundled database as an opt-in.** `api.db.driver=postgres` without a connection creates it, with its network policy, documentation and bucket `bundled-db`. The default stays SQLite.
3. **Backup and restore**, S3 and the alerts.
4. **Version guard** and the PostgreSQL and CloudNativePG upgrade procedures.
5. **Proof.** One copy, password recovery and key rotation on PostgreSQL, and the 24-hour run (FR-028, FR-030, FR-031).
6. **The new default.** The empty `driver`, the SQLite upgrade tests by every method, all guides and example values, the "experimental" label removed, a `Breaking:` changelog entry for Argo CD users. It merges only after the 24-hour run passed.

A release may be cut after any of them.

**Spec 039 (#1237)** changes `values.yaml`, `api.yaml` and `api/internal/db`. This feature adds no migration, so nothing waits for it. Whichever merges second resolves plain text conflicts, and pull request 1 is small on purpose.

## Risks

| Risk | What is done |
|---|---|
| An existing panel comes up empty | The choice looks at the volume, not at values; a render without cluster access stops; both databases present stops. Each case has an end-to-end test on populated data. |
| `helm install --wait` never ends | A backup volume that nothing uses stays unbound on most clusters. The first backup job is part of a new install and binds it ([R5](research.md#r5-default-backups)). |
| The panel loses its database after about 90 days | CloudNativePG renews its CA, and the API reads the CA only at start. Fixed in pull request 1 ([R3](research.md#r3-encrypted-and-verified-connection)). |
| A chart upgrade moves PostgreSQL by itself | An admission policy refuses the change unless the admin asked for that version ([R7](research.md#r7-postgresql-versions)). |
| A dead copy fills the disk of the others | The kept write-ahead log is capped ([R2](research.md#r2-the-database-object)). |

## Complexity Tracking

No constitution violation to justify.
