# Tasks: New installs on a highly available PostgreSQL (spec 055)

**Input**: `specs/055-ha-postgres-default/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 to OD-7 settled, no open decision.

**Tests**: required by FR-022, FR-028 to FR-031 and the constitution (Principle I). They run in CI only; locally only `go build ./...`, `bash -n` and chart renders. Any change to an existing test, and the new test files of each pull request, need the maintainer's sign-off on a card (file, before and after, why) before they are pushed.

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**User stories**: US1 a new install survives losing a machine (P1); US2 upgrading a SQLite panel changes nothing (P1); US3 recover the bundled database (P2); US4 one machine at home (P2); US5 stay on SQLite or bring a server (P3); US6 upgrade the database itself (P3).

US2 comes last although it is P1. Until the default changes no upgrade can go wrong, and the default may change only after everything else has passed (FR-027). From US1 to US6 the bundled database is an opt-in: `api.db.driver=postgres` without a connection.

**Pull requests**: a GitHub stack in Gameplane, each part green and releasable by itself.

| PR | Branch | Tasks |
|---|---|---|
| 1 | `fix/055-1-postgres-connection` | T001 to T008 |
| 2 | `feat/055-2-bundled-database` | T009 to T026 |
| 3 | `feat/055-3-database-backups` | T027 to T036 |
| 4 | `feat/055-4-database-upgrades` | T037 to T042 |
| 5 | `test/055-5-postgres-proof` | T043 to T048 |
| 6 | `feat/055-6-postgres-default` | T049 to T064 |

T065 to T067 follow after the merges.

---

## Phase 1: Setup

- [X] T001 Create the first branch from current `master`. Check whether PR #1237 (spec 039) merged; if so, compare its `charts/gameplane/values.yaml`, `charts/gameplane/templates/api.yaml` and `api/internal/db/db_postgres.go` with the paths and names below and correct this file.
- [X] T002 Post one decision card for pull request 1 with the new and changed test files of T003 to T007 (`api/internal/db/`, `api/cmd/`), as the sign-off rule asks. Do the same at the start of each later pull request.

## Phase 2: Foundational, PostgreSQL connection fixes (blocks every story)

These also help everyone who runs their own PostgreSQL today.

- [X] T003 `api/internal/db/db_postgres.go`: a renewed CA file (`sslrootcert` in the string or `PGSSLROOTCERT`) is used by the next new connection without a restart. Done: the driver already parses the string for each connection, so this is a comment and a guarding test, with no change in behaviour (see `research.md` R3). A string that cannot be parsed fails at start, before any wait.
- [X] T004 `api/internal/db/db_postgres.go` and its caller in `api/cmd/main.go`: when the database does not accept connections at start, try again for up to 30 seconds before exiting. Do not retry a wrong password or a failed certificate check.
- [X] T005 [P] `api/cmd/main.go` and `api/cmd/bootstrap.go`: `--help` must print no connection string from the environment. Check every other subcommand in `api/cmd/` for the same pattern. Done with a flag type that never prints its value, also for `--oidc-client-secret`, `--curseforge-api-key` and `--audit-webhook-url`.
- [X] T006 [P] Tests for T003 and T004 in the new file `api/internal/db/db_postgres_connect_test.go` (build tag `postgres`): a local TLS server whose CA is replaced while the pool is open, a server that starts late, a wrong password that fails at once.
- [X] T007 [P] Test for T005 in the new file `api/cmd/dsn_help_test.go`: help output of each subcommand with a password in the environment.
- [X] T008 Update `api/specs.md`, and add `changelog/unreleased/<PR>-postgres-connection.md`. The password in `--help` is a security fix and says so.

**Checkpoint**: a panel on PostgreSQL survives a CA renewal.

---

## Phase 3: US1, a new install survives losing a machine (P1)

**Goal**: with `api.db.driver=postgres` and no connection, the chart creates a 3-copy database and the panel uses it over a verified connection.

**Independent test**: quickstart 1, 2, 3 and 5 with that value set.

### Chart

- [X] T009 [US1] `charts/gameplane/templates/_database.tpl`: helper `gameplane.database` returning driver, bundled, secret, key, dsn and reason (`data-model.md`). In this pull request only rows 1 to 3 of `contracts/database-choice.md`; an empty driver still means SQLite.
- [X] T010 [US1] `charts/gameplane/values.yaml` and `charts/gameplane/values.schema.json`: `api.db.bundled` as in `contracts/chart-values.md`, without `backup` (T027). Templates must also work when the whole block is missing (`helm upgrade --reuse-values` from v0.6.4).
- [X] T011 [US1] Replace every direct use of `.Values.api.db` in `charts/gameplane/templates/api.yaml` and `validate.yaml` by the helper. A render with the present values must not change by a byte. `api.postgresHA.enabled` accepts the bundled database in place of `existingSecret`.
- [X] T012 [US1] `charts/gameplane/templates/api.yaml`: for the bundled database set `PGSSLMODE=verify-full` and `PGSSLROOTCERT`, and mount only `ca.crt` from the Secret `gameplane-db-ca`. The key `ca.key` must never reach the Pod.
- [X] T013 [US1] `charts/gameplane/templates/database.yaml`: the `Cluster` `gameplane-db` with the settings of research R2 (copies, write confirmation per number of copies, spread, disruption budget, log limits, `keep` annotation, Argo CD annotations when `argoCD.enabled`), and an image table by major version pinned by digest for amd64 and arm64. New databases get 18.
- [X] T014 [US1] `charts/gameplane/templates/database.yaml`: stop the render when the cluster serves no `postgresql.cnpg.io/v1` `DatabaseRole`, with the message of `contracts/database-choice.md`. An offline render without that capability does not stop here.
- [X] T015 [US1] `charts/gameplane/templates/database-networkpolicy.yaml`: research R10, for combined and standalone installs, with the metrics port only when `serviceMonitors.enabled`.
- [X] T016 [P] [US1] `charts/gameplane/templates/NOTES.txt`: which database is used and why, where to look when its volumes cannot be created, a warning when there are fewer workers than copies with the setting for 1 copy.
- [X] T017 [P] [US1] `charts/tests/check_database.py`, called from the helm job in `.github/workflows/ci.yaml`: each value rule of `contracts/chart-values.md`, 1, 2 and 3 copies, only `ca.crt` mounted, no `Cluster` for SQLite or an own server, missing `bundled` block, and the packaged chart below the size limit of research R12.

### Test cluster

- [X] T018 [US1] `deploy/kind/cnpg.sh`: install the CloudNativePG chart at one pinned version (the kind nodes pull its image and the PostgreSQL images themselves). This file is the only place that names the version. `hack/check-doc-versions.sh` compares the guides with it (FR-011).
- [X] T019 [US1] `deploy/kind/e2e.sh`: profile `bundled-db` with three workers that calls `cnpg.sh` and sets `api.db.driver=postgres`. The profiles that run on SQLite set `api.db.driver=sqlite` in words, so they stay on it when the default changes (FR-018).
- [X] T020 [US1] Bucket `bundled-db` in `test/e2e/buckets.sh`, its job in `.github/workflows/ci.yaml` and its path rules in `hack/ci_scope.py`.

### End-to-end tests

- [X] T021 [US1] `test/e2e/bundled_db_e2e_test.go`: new install with 3 copies on three workers, first administrator signs in, connection encrypted and verified, Pods pass the restricted Pod security profile, `helm install --wait` returns.
- [X] T022 [US1] `test/e2e/bundled_db_failover_e2e_test.go`: users created without pause while the main copy's Pod is killed, then while its machine is stopped. Every confirmed user exists; writes return within 30 seconds and 3 minutes (SC-002, SC-003). With two copies gone no write is confirmed, and writes return with one copy back.
- [X] T023 [P] [US1] `test/e2e/bundled_db_lifecycle_e2e_test.go`: uninstall keeps the database, a new install finds the same users (FR-017); replacing the CA while the panel runs does not cut it off (quickstart 9); without CloudNativePG the install creates nothing (FR-010).
- [X] T024 [P] [US1] `test/e2e/bundled_db_network_e2e_test.go` in bucket `network-isolation` (Cilium): a foreign Pod cannot connect, the panel can. That bucket's cluster gets CloudNativePG through `cnpg.sh`.
- [X] T025 [P] [US1] `test/e2e/standalone_bundled_db_e2e_test.go`: a new standalone panel on the bundled database, first administrator, a registered cluster readable after a restart.
- [X] T026 [US1] Documentation of the opt-in: section "Database" in `docs/install.md` (install CloudNativePG, supported versions, Kubernetes 1.30 needs SQLite or an own server, how to delete the database on purpose), `docs/standalone-panel.md`, `docs/troubleshooting.md` (missing volumes, CloudNativePG gone, two copies lost), `docs/dependencies.md`, `docs/security.md`, `api/specs.md`, and `changelog/unreleased/<PR>-bundled-database.md`. PostgreSQL stays marked experimental.

**Checkpoint**: the bundled database can be tried by choice, without backups.

---

## Phase 4: US3, recover the bundled database (P2)

**Goal**: a daily backup from the first day, optional S3, and one restore procedure for every case.

**Independent test**: quickstart 4.

- [X] T027 [US3] `api.db.bundled.backup` in `charts/gameplane/values.yaml` and `values.schema.json`, on by default.
- [X] T028 [US3] `charts/gameplane/files/db-backup.sh`: steps 1 to 5 of `contracts/backup-restore.md`. A failure removes only its own unfinished file.
- [X] T029 [US3] `charts/gameplane/files/db-restore.sh`: inputs and steps of the same contract, including the check that the panel is stopped, the safety copy, and one transaction. Refuse a file name with a path in it.
- [X] T030 [US3] `charts/gameplane/templates/database-backup.yaml`: backup volume with `keep`, the daily `CronJob`, the suspended restore `CronJob`, and the job `gameplane-db-first-backup` rendered only for a new database seen on a live cluster (research R5). S3 steps use `operator.resticImage`. No Kubernetes token in any of them. Open the network policy of T015 for their labels.
- [X] T031 [P] [US3] Extend `charts/tests/check_database.py`: backup on, off and with S3; first job absent on upgrade and offline; `bash -n` on both scripts.
- [X] T032 [US3] `test/e2e/bundled_db_backup_e2e_test.go`: the backup volume is in use after a default install (the first job writes no file while the panel has no user, see research R6); the panel answers during a backup; a failing backup keeps the old files; old files go, the newest stays; the restore refuses while the panel runs, and restores users, roles, settings and an audit log that verifies.
- [X] T033 [US3] `test/e2e/bundled_db_recovery_e2e_test.go`: read the commands from `docs/panel-recovery.md` and run them as they stand, once after the database and its volumes are deleted, once in a new cluster from S3 (an S3 server in the test cluster). Record the time against SC-005. **As built:** the S3 pass runs in the same test cluster after the database, its volumes and the backup volume are deleted, so only the S3 copy is left. CloudNativePG, the S3 Secret and the panel's key stay, which are what the guide has an admin put back first on a new cluster. A pass on a separate, empty cluster is not built; the maintainer decides whether it is needed.
- [X] T034 [P] [US3] `charts/gameplane/templates/servicemonitors.yaml` and a new group in the rules for combined and standalone installs, `charts/gameplane/templates/database-rules.yaml`: metrics of the copies and the three alerts of research R11 (FR-023). Rule tests in `charts/gameplane/tests/database-rules.test.yaml`, run by `monitoring-rules.sh`. Check on a real cluster that each metric name exists before writing the rule.
- [X] T035 [US3] Documentation: `docs/panel-recovery.md` (one procedure, taking a backup by hand, S3, ending old sessions, the standalone key kept apart), `docs/disaster-recovery.md`, `docs/monitoring.md` (runbooks of the alerts). State that backups inside the cluster are lost with the cluster, here and in `charts/gameplane/templates/NOTES.txt`.
- [X] T036 [US3] Extend `changelog/unreleased/` with `<PR>-database-backups.md`, and write the measured S3 and restore results into `specs/055-ha-postgres-default/research.md` R6 and R8.
  - Review of 2026-12-24 (ten findings, six on this PR), all fixed here: the restore guide is ordered steps that leave the panel stopped until the restored sign-ins are ended (`docs/panel-recovery.md`, run step by step by `TestBundledDB_Recovery`); the alert on a confirming copy reads a count of confirming copies that the chart asks the main copy for (`gameplane-db-monitoring`), and treats no reading as none; a backup is read back to its end, not only its list of contents; one lock (`files/db-lock.sh`) serves backup, S3 step, cleanup and restore; old files are removed before the backup and without waiting for S3, and a retry of a job sends its first file; an empty database fails its backup also when only S3 holds earlier backups. Tried on PostgreSQL 17.12 and 18.7 and on CloudNativePG 1.30.2 and 1.31.0 in throwaway containers.

**Checkpoint**: the bundled database can be lost and brought back.

---

## Phase 5: US6, upgrade the database itself (P3)

**Goal**: PostgreSQL and CloudNativePG move only when the admin asks, by tested steps.

**Independent test**: quickstart 7.

- [X] T037 [US6] `charts/gameplane/templates/database.yaml`: keep the major version of a live database, accept `postgresVersion`, refuse a lower one, write both annotations of `data-model.md`.
- [X] T038 [US6] `charts/gameplane/templates/database-version-policy.yaml`: the admission policy and binding of research R7, for combined and standalone installs, limited to `gameplane-db` in the release namespace. Compare the major version in `spec.imageName` as well as the annotation, so that a hand edit of the image is refused too.
- [X] T039 [P] [US6] Extend `charts/tests/check_database.py`: unknown and lower versions stop, the annotations are right with and without the value.
- [X] T040 [US6] `test/e2e/bundled_db_upgrade_e2e_test.go`: a patch update of the image with 3 copies while users are created, no confirmed one lost; 17 to 18 on request with data compared; a later upgrade without the value stays on 18; an offline render with another major version is refused; the way back by restore; the previous CloudNativePG version to the pinned one.
- [X] T041 [US6] Documentation in `docs/install.md` or a new `docs/database.md` linked from it: patch update, major version move with the backup before and `ANALYZE` after, way back, CloudNativePG upgrade (it restarts the copies one by one, and a single copy once). Add the changelog entry.
- [X] T042 [P] [US6] Move the service image of the job `api (postgres)` in `.github/workflows/ci.yaml` and `deploy/kind/postgres.yaml` from PostgreSQL 17 to 18.

**Checkpoint**: every part of the bundled database is there, still by choice.

---

## Phase 6: US4, one machine at home (P2), and the proof

**Goal**: 1 copy works and grows to 3, and the evidence FR-027 asks for exists.

**Independent test**: quickstart 8, and the 24-hour run.

- [X] T043 [US4] `test/e2e/bundled_db_single_e2e_test.go`: a one-node cluster with 1 copy, the node can be drained, memory at rest below 150 MiB; all 3 copies start on one node when nothing is set, below 350 MiB (SC-006); 1 to 3 copies after nodes join, with data compared. Done as two tests: `TestBundledDB_SingleMachine` in the new one-node bucket `bundled-db-single`, and `TestBundledDB_GrowsWithMachines` in `bundled-db`, where workers that take no Pods at first stand for the nodes that join (a kind cluster cannot add a node).
- [X] T044 [P] [US4] Run T043 on amd64 and arm64 in `.github/workflows/ci.yaml`. Done for `bundled-db-single` (`TestBundledDB_SingleMachine`) on both. `TestBundledDB_GrowsWithMachines` is in `bundled-db`, which runs on amd64 only like the other multi-node database buckets; running it on arm64 too is open and waits for the maintainer's word.
- [X] T045 [P] Password recovery on PostgreSQL (FR-031): move the database setup of `api/cmd/bootstrap_test.go` to `api/internal/db/dbtest`, as #1365 did elsewhere. Existing test, sign-off first.
- [X] T046 [P] Key rotation on PostgreSQL (FR-031): the new file `api/cmd/panel_key_postgres_test.go` for `rotate-panel-key`, and a rotation with a registered cluster in `test/e2e/standalone_bundled_db_e2e_test.go`.
- [X] T047 24-hour run (FR-030): `.github/workflows/database-soak.yaml`, started by hand, and `test/e2e/bundled_db_soak_e2e_test.go`, unbucketed with the reason in `buckets.sh`. Steady logins and writes, the main copy killed every 30 minutes; compare confirmed writes, failed requests per hour and open connections. A GitHub-hosted job ends after 6 hours, so either split the run into stages that keep the database, or run it once on a cluster the maintainer names. Decide with the maintainer before writing it. **Decided 2026-12-24:** the maintainer chose one real 24 hours on the test cluster. So the run is the tool `test/e2e/cmd/db-soak` with its Job in `test/e2e/cmd/db-soak/job.yaml`, built and started inside the cluster, in place of a workflow and an end-to-end test file; it has no bucket.
- [ ] T048 Run T047 for 24 hours on the head that will become the default. Write the result into `specs/055-ha-postgres-default/research.md` as R13 and into `docs/stability.md`. A failure is fixed and the whole run repeated. A first run passed on 2026-12-26 at `1d2af960b` (R13), but the daily backup failed during it. The maintainer decided on 2026-12-27 to repeat the run before the default changes, with the chart of PR 6 on the `master` it goes onto. A run on the 0.7.0 code passed on 2026-12-30, backup included (R13). It had no spec 057, no spec 058 and no new default, so it is not that repeat.

**Checkpoint**: FR-028, FR-030 and FR-031 have passed. Pull request 6 may start.

---

## Phase 7: US2, upgrading an existing SQLite panel changes nothing (P1)

**Goal**: the default becomes the bundled database, and no existing panel notices.

**Independent test**: quickstart 6.

- [X] T049 [US2] `charts/gameplane/templates/_database.tpl`: rows 4 to 10 of `contracts/database-choice.md` in that order, with their messages. A lookup that is refused for missing rights stops the render; it must never count as "nothing there".
- [X] T050 [US2] `charts/gameplane/values.yaml` and `values.schema.json`: `api.db.driver` and `api.db.dsn` empty. The SQLite path moves into the helper.
- [X] T051 [US2] `charts/gameplane/templates/NOTES.txt`: say when SQLite was kept because its volume exists, and which value makes that explicit.
- [X] T052 [US2] Write the database into every offline render: the `helm lint` and `helm template` steps in `.github/workflows/ci.yaml`, `charts/tests/check_*.py`, `charts/gameplane/tests/*.sh`, `test/e2e/helm_install_e2e_test.go`, `management_placement_e2e_test.go` and `game_worker_pool_e2e_test.go`. Existing tests: one card with the full list, and only this value is added.
- [X] T053 [US2] `charts/gameplane/examples/argocd-values.yaml`, `standalone-panel-values.yaml` and `hardened-hosting-values.yaml`: leave the driver empty, with a comment on what to write (FR-015). They named `postgres` at first; that would have started a SQLite install that takes the file on an empty database.
- [X] T054 [P] [US2] Extend `charts/tests/check_database.py`: row 5 for combined, standalone and Argo CD values, row 4, and that no message leaks a connection string.
- [X] T055 [US2] `test/e2e/upgrade_sqlite_default_e2e_test.go`: install the last published release with defaults, fill in users, roles, settings, sessions and audit entries, then upgrade with each of the four values flags. Compare all of it, and check that no `Cluster` exists (FR-013, FR-029, SC-004).
- [X] T056 [US2] In the same file: applying an offline render with `driver: sqlite` keeps the data; without a driver the render stops and the old panel still answers.
- [X] T057 [US2] `test/e2e/database_choice_e2e_test.go`: rows 6 to 10 on a live cluster, a kept SQLite volume after uninstall, an own PostgreSQL that stays (FR-016), an installer without the right to read volumes. Rows 1, 3, 8 and 10 for a standalone panel too.
- [X] T058 [P] [US2] `test/e2e/argocd_upgrade_e2e_test.go`: the workload Application names SQLite; one sync without it fails and leaves the panel running. Existing test, sign-off first.
- [X] T059 [P] [US2] `Makefile` and `deploy/kind/up.sh`: `make dev-up` installs CloudNativePG through `cnpg.sh` and uses 1 copy.

## Phase 8: US4 and US5 guides, and the end of "experimental"

- [X] T060 [P] [US4] `docs/homelab.md`: install CloudNativePG, set 1 copy, say that one copy depends on backups, new memory and disk figures. Follow the guide word for word on a fresh k3s (FR-020). `docs/sizing.md` gets the measured figures. Walked on 2026-12-27 on k3s v1.34.3 in a container, with images of this branch and chart 0.30.0 of CloudNativePG.
- [X] T061 [P] [US5] `docs/install.md`, `docs/production.md` and `docs/standalone-panel.md`: the new default first, then SQLite and an own server as choices with the same steps as today; Docker Compose stays on SQLite; an existing SQLite panel cannot be moved yet (FR-019, FR-026).
- [X] T062 [P] [US5] `test/e2e/database_choice_e2e_test.go`: a cluster without CloudNativePG, once with SQLite and once with an own server, both install (SC-007). `deploy/standalone` Compose starts on SQLite as before.
- [X] T063 [US2] Upgrade notes: `docs/argocd.md`, `docs/flux.md`, `docs/release-notes.md` and `docs/install.md` tell which value to write down before upgrading, and what to set before rolling back to an older chart. `changelog/unreleased/<PR>-postgres-default.md` starts with `Breaking:` for Argo CD and `helm template` users.
- [X] T064 Remove "experimental" from PostgreSQL in `README.md`, `docs/architecture.md`, `docs/install.md`, `docs/production.md`, `docs/standalone-panel.md` and `FEATURES.md`, only with T048 passed. `api.postgresHA` keeps its own label. `docs/roadmap.md` belongs to the roadmap thread: send it the change. `FEATURES.md` titles must match the website (`hack/check-features-sync.sh`). The row in `FEATURES.md` still says experimental and off: it changes with the website pointer (T065), because the check compares both.

**Checkpoint**: a new install gets PostgreSQL with 3 copies, an old one stays as it is.

---

## Phase 9: After the merges

- [ ] T065 Website pull request in `GameplanePanel/website`: installation, homelab, production and Argo CD pages, feature list. Then the `website` pointer in Gameplane. In the same pull request the PostgreSQL row of `FEATURES.md` becomes `beta` and `on`.
- [ ] T066 Walk `quickstart.md` once on a cluster with the merged `master`, and write what differed into `specs/055-ha-postgres-default/research.md`.
- [ ] T067 When every task is done or withdrawn and all pull requests are merged: `git mv specs/055-ha-postgres-default specs/done_055-ha-postgres-default` with its references in one commit.

---

## Dependencies

```mermaid
flowchart LR
    P1[PR 1: connection fixes] --> P2[PR 2: bundled database, US1]
    P2 --> P3[PR 3: backups, US3]
    P3 --> P4[PR 4: upgrades, US6]
    P4 --> P5[PR 5: one copy and proof, US4]
    P5 --> R[24-hour run passes]
    R --> P6[PR 6: new default, US2 and US5]
```

- T009 to T011 come before every other chart task.
- US6 needs US3, because its way back is a restore.
- US2 needs all others. A release may be cut after any pull request, with SQLite still the default until the last.
- Spec 039 (#1237) blocks nothing.

## Parallel work

- PR 1: T005 and T007 beside T003, T004 and T006.
- PR 2: after T013, T016 and T017 beside T018 to T020; then T023, T024 and T025 together.
- PR 3: T034 beside T028 to T033.
- PR 5: T044, T045 and T046 together.
- PR 6: after T050, T053, T054, T058 and T059 together; T060, T061 and T062 together.

## Strategy

The first useful step is PR 1 alone: it fixes two bugs people on PostgreSQL have today. The smallest version of the feature is PR 1 to 3, a bundled database by choice that can be restored. The default changes in one small pull request at the end, which can be reverted without touching the database code.

## Requirement coverage

| Requirements | Tasks |
|---|---|
| FR-001 | T021, T025, T049, T050, T057 |
| FR-002 to FR-005, FR-008 | T010, T013, T017, T021, T022 |
| FR-006 | T003, T012, T021, T023 |
| FR-007 | T015, T021, T024, T030 |
| FR-009 to FR-011 | T014, T018, T023, T026 |
| FR-012 to FR-016 | T049 to T058, T063 |
| FR-017 | T013, T023, T030 |
| FR-018, FR-019 | T019, T061, T062 |
| FR-020 | T060 |
| FR-021 to FR-023 | T027 to T036 |
| FR-024, FR-025 | T037 to T041 |
| FR-026 | T061 |
| FR-027 to FR-031 | T022, T032, T043 to T048, T055, T064 |
