# Tasks: Split the Helm chart (spec 058)

**Input**: `specs/058-split-helm-chart/` (spec.md, plan.md, research.md, data-model.md, contracts/, quickstart.md). OD-1 to OD-5 settled, no open decision.

**Tests**: required by the constitution (Principle I) and FR-029. They run in CI only; locally only `go build ./...`, `npx tsc --noEmit`, `helm template` and `helm package`. Any change to an existing test, and the new test files of each PR, need the maintainer's sign-off on a card (file, before and after, why) before they are pushed. No test is deleted or weakened: a test that sets an old setting installs the add-on instead and keeps every assertion.

**Format**: `- [ ] Tnnn [P] [USn] description with path`. `[P]` = different files, no dependency on an unfinished task.

**User stories**: US1 a panel with optional features moves without losing anything (P1); US2 the main chart fits where it is embedded (P1); US3 a new install adds only the features it wants (P2); US4 versions stay in step (P2); US5 the docs match the split (P3).

The phases follow the pull request stack, not the priority order. US1 (the move) needs the add-on charts of US3 to exist, and every add-on needs the foundation, so each phase carries tasks of several stories; the label on each task says which story it serves.

**Pull requests**: a GitHub stack in Gameplane (use the GitHub stack feature), each part green by itself. **None is merged alone**: all eight merge together between two releases, because no release may hold a feature in both forms or only some features moved (OD-4). The whole build starts only after spec 039 (#1237) is merged, and before spec 057 (OD-5).

| PR | Branch | Tasks | Other repositories |
|---|---|---|---|
| 1 | `feat/058-1-foundation` | T001 to T024 | |
| 2 | `feat/058-2-handover` | T025 to T044 | |
| 3 | `feat/058-3-monitoring` | T045 to T054 | |
| 4 | `feat/058-4-dns` | T055 to T064 | #1442 |
| 5 | `feat/058-5-sftp` | T065 to T073 | |
| 6 | `feat/058-6-small-addons` | T074 to T091 | |
| 7 | `feat/058-7-dashboard` | T092 to T097 | |
| 8 | `docs/058-8-guides` | T098 to T112 | sftp, mcp, audit-syslog-bridge, website |

After the stack merges: T113 to T116.

---

## Phase 1: Setup (PR 1)

- [X] T001 Create `feat/058-1-foundation`. The maintainer decided on 2026-12-25 to build on the spec 039 branch before it merges: the base is `fix/039-merge-master` (spec 039 with master merged in, PR #1426), and the stack still cannot merge before PR #1237. Check what spec 055's stack and any other merge changed in `charts/gameplane/`, and correct `specs/058-split-helm-chart/research.md` and the tasks below before writing code.
- [X] T002 Measure on a kind cluster and write the results into `specs/058-split-helm-chart/research.md` R12, items 1 to 4: packaged sizes with Helm; that a live `helm.sh/resource-policy: keep` set by a pre-upgrade hook stops the deletion in the same upgrade, on Helm 3.13 and on the Helm pinned in `.devcontainer/versions.toml`; that rewritten `meta.helm.sh/release-name` lets `helm install` adopt a Secret, ConfigMap, PersistentVolumeClaim, Service and Namespace; that a LoadBalancer Service keeps its address through both. All four hold (2026-12-25, sample charts on the spec 039 head).
- [x] T003 [P] Measure R12 items 5 and 6 on the same cluster with Argo CD and Flux (one application or HelmRelease per chart, pruning on) using a throwaway two-chart sample, and write the results and the exact annotations needed into `specs/058-split-helm-chart/research.md` R12 and `contracts/handover.md`.
- [x] T004 [P] List every existing test that sets an old setting of `contracts/chart-values.md` (start from `test/e2e/optional_components_e2e_test.go`, `optional_components_scope_e2e_test.go`, `sftp_e2e_test.go`, `multicluster_sftp_e2e_test.go`, `dns_e2e_test.go`, `dns_providers_e2e_test.go`, `monitoring_e2e_test.go`, `restricted_workloads_e2e_test.go`, `telemetry_e2e_helpers_test.go`, `charts/tests/*.py`, `charts/gameplane/tests/*`, `charts/gameplane/testdata/`, `deploy/kind/e2e.sh`, `.github/workflows/ci.yaml`) into the project file `notes/058/test-edits.md` with the planned change for each, and ask the maintainer's sign-off on one card before any of them is edited.

## Phase 2: Foundation (PR 1; blocks every story)

**Goal**: the two records, the shared chart code and the size check exist. No behaviour changes: the old settings still decide everything.

### Size check (US2)

- [X] T005 [US2] `hack/check-chart-size.sh`: package every folder of `charts/` that has a `Chart.yaml` and is not a library chart, the way `release.yaml` does (run `helm dependency build` first where a chart has dependencies), print one line per chart with size, budget and room left, and exit non-zero over budget. Budgets per `contracts/size-budget.md`, except that the main chart's budget in this PR is the embed limit 196,608 (it drops in T089).
- [X] T006 [US2] Run the script in the `chart render` job of `.github/workflows/ci.yaml` and add a `check-chart-size` target to `Makefile`, listed in `make lint`. Add `hack/check-chart-size.sh` to the path filters that select the chart jobs.

### Shared chart code

- [X] T007 `charts/gameplane-lib/` (`Chart.yaml` with `type: library`, `templates/_labels.tpl`, `_image.tpl`, `_preflight.tpl`, `_presence.tpl`, `_security.tpl`): labels equal to `gameplane.labels`; the image rules of `charts/gameplane/templates/_helpers.tpl` (registry, tag, full override, `image.digests`); the restricted security context the main chart uses.
- [X] T008 `charts/gameplane-lib/templates/_preflight.tpl`: rules 2 and 3 of `contracts/charts.md`: stop on a release name other than the chart name; read `gameplane-install` with `lookup`; on a live cluster stop when it is missing, when the namespace differs, when the minor version differs, or when a `requires` argument (`apiEnabled`, `operatorEnabled`, `notStandalone`) is not met; offline, use `.Values.main.*` and stop naming each missing value. Every message gives the right command.
- [X] T009 `charts/gameplane-lib/templates/_presence.tpl`: render `gameplane-addon-<name>` with the label, `version`, `schema: "1"` and the keys passed in, per `contracts/addon-presence.md`.
- [X] T010 [P] `charts/tests/check_addon_lib.py`: render a minimal test chart in `charts/tests/testdata/addon-sample/` that uses the library, and assert each preflight refusal, the offline path and the presence record. Add it to the `chart render` job.

### Install record

- [X] T011 `charts/gameplane/templates/install-record.yaml`: the ConfigMap `gameplane-install` with the keys of `contracts/addon-presence.md` (reuse the existing helpers for namespaces, standalone, API and operator enabled, registry and tag). No secret in it.
- [X] T012 [P] `charts/tests/check_install_record.py` (a new script, so no existing check is edited): the install record is present in the default, custom-namespace and standalone renders with the right values, and the API and operator mount the presence records.

### Presence records in Go

- [X] T013 Create the Go module `addon/` (`addon/go.mod`, standard library only): the seven names, the record name for a name, the keys, `Decode(map[string]string)` into a typed record with the unknown-schema case, and `State(recordVersion, ownVersion)` returning `ok`, `behind`, `ahead`. Add it to `go.work`, to `GO_MODULES` in `Makefile`, to the repository map and coverage list in `CLAUDE.md` and `AGENTS.md` with a minimum of 90, and to the Dockerfiles of the API and the operator.
- [X] T014 [P] `addon/addon_test.go`: every name, every key, unknown name, unknown schema, empty data, version states including pre-release versions.
- [X] T015 The reader `addon/reader.go` in the shared module (one piece of code for the API and the operator): read the mounted records below `/etc/gameplane/addons` every 30 seconds, keep the last known state on a failed read and log it, expose a snapshot and a subscription for changes. Start it from `api/cmd/main.go`. In this PR nothing consumes it except the route of T017.
- [X] T016 `operator/internal/controller/addons.go`: the same reader for `dns` and `node-diagnostics`, started from `operator/cmd/main.go`, running on every replica. Nothing consumes it yet.
- [X] T017 `api/internal/handlers/addons.go`: `GET /api/v1/admin/addons` per `contracts/addon-presence.md`, admin only through the `/admin` rule of the permission table, mounted in `api/cmd/main.go`; the install command for each absent add-on is built from the API's own version and namespace. The client method in `web/src/lib/api.ts` and its types move to T092, where they are used and tested.
- [X] T018 Mount the presence records as optional ConfigMap volumes: seven in the API Deployment of `charts/gameplane/templates/api.yaml`, two in the operator Deployment of `charts/gameplane/templates/operator.yaml` (helpers `gameplane.addonMounts` and `gameplane.addonVolumes`). No permission on ConfigMaps. The API's SFTP Role for `gameplane-sftp-host-key` and `gameplane-sftp-service-token` by name moves to T065, with the SFTP add-on.
- [X] T019 [P] `addon/reader_test.go` (record appears, changes, disappears, unreadable schema, failed read keeps state), `api/internal/handlers/addons_test.go` (the route's answer and the install command) and `api/internal/rbac/addons_test.go` (administrators only, refused without a user). The reader has no Kubernetes client, so these are unit tests, not envtest.
- [X] T020 [P] `operator/internal/controller/addons_test.go`: the operator follows `dns` and `node-diagnostics` only, runs on every replica and stops with its context (unit test, for the same reason).

### Publishing and CI loops

- [X] T021 `.github/workflows/release.yaml`: replace the two fixed chart names by a loop over the chart folders except libraries (dependency build, package with the tag's version, push, digest, signature, attestation, release notes lines). With only the main and CRD charts present the output must be identical to today.
- [X] T022 `.github/workflows/ci.yaml` and `Makefile`: `helm lint` loops over the add-on charts (`hack/list-charts.sh`, each with its `ci/lint-values.yaml`); `charts/tests/check_addon_lib.py` checks that every chart's `version` and `appVersion` equal the main chart's (FR-024).

### Design

- [x] T023 Design the Admin Settings, Add-ons section in `design.fig` through OpenPencil (rows for the seven add-ons: installed or not, version, "behind", the install command with a copy button; desktop, mobile, light and dark), following the `pen-canvas-layout` and `pen-componentize` skills, then run `hack/design/fig-export.ts` and commit `assets/design-export/` in the same commit. If OpenPencil cannot run in the session, write the local prompt with the `local-prompt` skill and wait. *(Done in PR 7, not PR 1: the design file cannot be merged between branches.)*
- [x] T024 Ask the maintainer's approval of the Add-ons design on a card with the exported screenshots, then open PR 1 with labels `type: feature`, `area: chart`, `area: api`, `area: operator`. *(Approved on a card on 2026-12-26; the export is in PR 7.)*

**Checkpoint**: PR 1 is green and changes no behaviour.

---

## Phase 3: Hand-over, refusal and the first add-on, telemetry receiver (PR 2)

**Goal**: one feature moves end to end, with the mechanism every other feature reuses.

### Mechanism (US1)

- [x] T025 [US1] `charts/gameplane/templates/handover-hook.yaml`: a pre-upgrade hook Job (not pre-install) with its own ServiceAccount, Role and, for the namespaces on the list, ClusterRole, limited to `get` and `patch` on the named objects; it runs with the image the CRD hook uses and whether or not `crds.autoApply.enabled` is on. The script takes the list from a ConfigMap rendered beside it (`kind namespace name addon` per line) and applies the four marks of `contracts/handover.md` to each object that exists and is still owned by the main release. Hook weight below the CRD hook. It never deletes.
- [x] T026 [US1] The hand-over list file `charts/gameplane/files/handover.list` with the telemetry receiver's line only (`PersistentVolumeClaim gameplane-telemetry-receiver-data gameplane-telemetry-receiver`); the other add-ons add their lines in their own PR.
- [x] T027 [US1] `charts/gameplane/templates/validate.yaml`: the refusal of `contracts/chart-values.md` as one helper that collects every old setting that is true and fails once with all of them, each with its add-on command and the upgrade guide's address. In this PR it knows `api.telemetry.receiver.enabled` only.
- [x] T028 [P] [US1] `charts/tests/check_handover.py`: the hook renders on upgrade only, its permissions name only listed objects, the refusal fires for the old setting set by value and stays silent for `false` (the `--reuse-values` case). Add to the `chart render` job.

### Telemetry receiver add-on (US3)

- [x] T029 [US3] `charts/gameplane-telemetry-receiver/` (`Chart.yaml` with the library dependency, `values.yaml`, `values.schema.json`, `templates/`): move `charts/gameplane/templates/telemetry-receiver.yaml` and its ServiceMonitor from `servicemonitors.yaml` with `git mv` and edits, keeping every object name, label and port. Settings per `contracts/chart-values.md`. The data volume gets `helm.sh/resource-policy: keep`. Preflight requires the API in this cluster.
- [x] T030 [US3] Presence record with `ingestURL`; network rules of rule 6 of `contracts/charts.md` (API to receiver, the scraper to the dashboard port), taken from `charts/gameplane/templates/networkpolicies.yaml`, rendered only when the install record says rules are on.
- [x] T031 [US3] API: the telemetry endpoint follows the record. `api/internal/telemetry/` takes the endpoint from a function instead of a fixed string; order: `api.telemetry.endpoint`, then the record's `ingestURL`, then the project default; "bundled" in the report and in Admin Settings comes from the record. Remove `GAMEPLANE_TELEMETRY_BUNDLED` and the receiver branch of `--telemetry-endpoint` from `charts/gameplane/templates/api.yaml` and from `api/cmd/main.go`.
- [x] T032 [US3] Remove `api.telemetry.receiver.*` from `charts/gameplane/values.yaml`, `values.schema.json`, `validate.yaml`, `poddisruptionbudgets.yaml`, `NOTES.txt` and the example values. `api.telemetry.enabled`, `endpoint`, `interval` and `authSecretRef` stay.
- [x] T033 [P] [US3] Tests for T031 in `api/internal/telemetry/*_test.go` and envtest: record appears and the next report goes to it within the reader's period; record disappears; an explicit endpoint wins.
- [x] T034 [P] [US3] `charts/tests/check_addon_telemetry_receiver.py` (beside the other chart checks, so it shares their helpers) render checks: default render, offline render with `main.*`, wrong release name, network rules off, replicas refused with persistence as today.

### Dev and end-to-end

- [x] T035 `Makefile` and `deploy/kind/`: an `ADDONS` variable for `make dev-install` and the e2e install script that installs the named add-on charts from the working tree after the main chart; `make dev-down` uninstalls them first. Add add-on images to `check-dev-load-images` handling where needed.
- [x] T036 [US3] After the sign-off of T004: `test/e2e/telemetry_e2e_helpers_test.go` and the `telemetry` bucket install `gameplane-telemetry-receiver` instead of setting the old value; every assertion stays.
- [x] T037 [US3] New `test/e2e/addons_e2e_test.go`, `TestAddon_TelemetryReceiver_InstallRemove` (quickstart 1 for this add-on: install, the route shows it within 2 minutes, main values unchanged, uninstall, the volume is still there, wrong name and namespace refused). New bucket `addons` in `test/e2e/buckets.sh`, in `Makefile`'s bucket list, in `CLAUDE.md` and `AGENTS.md`, and in the CI matrix.
- [x] T038 [US1] Upgrade frame in `test/e2e/upgrade_addons_e2e_test.go`: helpers that install the last published release with given old settings, record a feature's data, upgrade the main chart to the working tree, and compare. Register in the `upgrade` bucket. *(Built as one ordered test, `TestAddon_UpgradeSplit_TelemetryReceiver` in the `addons` bucket: a panel-only release in its own namespace, installed from a copy of the working-tree chart that still renders the receiver and its volume, so the shared upgrade cluster and `TestUpgrade_FromPreviousRelease` stay untouched. The same volume, by UID and bound volume name, stands for the stored history.)*
- [x] T039 [US1] `TestUpgradeSplit_Refuses`: the upgrade with the old setting on fails, names the feature and the add-on command, and no object's `resourceVersion` changed.
- [x] T040 [US1] `TestUpgradeSplit_TelemetryReceiver`: a stored report before; old setting removed; main upgrade succeeds; the volume exists with the four marks; the add-on installs and adopts it; the history is shown again.
- [x] T041 [US1] `TestUpgradeSplit_NothingToMove`: defaults before, unchanged settings, no refusal, the hand-over Job changes nothing (SC-005). *(`TestAddon_UpgradeSplit_NothingToMove`, a panel-only release upgraded with unchanged values.)*
- [x] T042 [US1] `TestUpgradeSplit_Interrupted`: main upgrade done, add-on not installed: the panel works, a second main upgrade changes nothing, the add-on install then succeeds (FR-020).
- [x] T043 [P] Update `telemetry-receiver/specs.md`, `api/specs.md` and `charts` references in `docs/telemetry-provider.md` for the add-on (the full docs pass is PR 8; here only what would be wrong the moment this PR merges).
- [x] T044 Open PR 2 on the stack, labels `type: feature`, `area: chart`, `area: api`, `area: e2e`, `breaking`.

**Checkpoint**: quickstart sections 1, 2 and 3 pass for the telemetry receiver.

---

## Phase 4: Monitoring add-on (PR 3)

- [x] T045 [US3] `charts/gameplane-monitoring/`: move `charts/gameplane/dashboards/`, `templates/grafana-dashboard.yaml`, `servicemonitors.yaml`, `prometheusrule.yaml`, `monitoring-rules.yaml`, `platform-rules.yaml` and `monitoring-validation.yaml`, keeping every object name, rule name and label. Settings per `contracts/chart-values.md` (`dashboards.enabled`, `rules.enabled`, `serviceMonitors.enabled`, all default true).
- [x] T046 [US3] Move the scraper's network rules (`allow-prometheus-to-*`) from `charts/gameplane/templates/networkpolicies.yaml` into the add-on, with `scrapeNamespaceSelector` and `externallyManagedPolicy` and today's validation.
- [x] T047 [US3] Take the `sftp` and `dns` groups out of `platform-rules.yaml` and the SFTP and DNS hub entries out of `servicemonitors.yaml`; keep them aside for T058 and T068. Presence record without keys. The preflight accepts every kind of install that has Gameplane parts; rules that need the API or the operator follow the install record instead of `.Values`. Done as: the SFTP and DNS parts stay in the main chart under `sftp.*` and `dns.*` settings of their own, so T058 and T068 move whole files. The bundled database monitoring of spec 055 moves with this PR; the install record gained `databaseInstances` and `databaseBackup` for it.
- [x] T048 [US3] Add `serviceMonitor.enabled` and `prometheusRule.enabled` to `charts/gameplane-telemetry-receiver/` (rule 8), with a small library helper in `charts/gameplane-lib/templates/_monitoring.tpl` for the scraper rule so add-ons do not repeat it.
- [x] T049 [US1] Refusal: `grafanaDashboards.enabled`, `prometheusRules.enabled`, `serviceMonitors.enabled`. No hand-over line (nothing stored). Remove the three blocks from `charts/gameplane/values.yaml` and `values.schema.json`.
- [x] T050 [P] [US3] Move `charts/gameplane/tests/dashboards.sh`, `monitoring-rules.sh`, `monitoring-rules.test.yaml` and `platform-rules.test.yaml` to `charts/gameplane-monitoring/tests/` and point the `helm lint` job's promtool step at them (after the sign-off of T004; assertions unchanged).
- [x] T051 [US3] After the sign-off: `test/e2e/monitoring_e2e_test.go` and the `monitoring` bucket install the add-on.
- [x] T052 [US1] `TestAddon_UpgradeSplit_Monitoring`: rules, monitors and dashboards exist with the same names after the move; the refusal lists all three old settings when all are on.
- [x] T053 [P] Update `docs/monitoring.md` commands that would be wrong on merge, and `charts/gameplane-monitoring/README.md`.
- [x] T054 Open PR 3 on the stack.

## Phase 5: DNS add-on (PR 4)

- [x] T055 [US3] `charts/gameplane-dns/`: move `templates/dns.yaml`, `dns-tls.yaml`, `validate-dns.yaml` and `_dns.tpl`, keeping every name, the credential namespaces, the CA and certificate Secret names, and the identity ConfigMap. `dns.clusterID` becomes `clusterID` with today's rules (explicit value, then the install record's `clusterID`, then the UID of `kube-system`; refused when it differs from the stored identity). Preflight requires the operator in this cluster.
- [x] T056 [US3] Presence record without keys. Operator: DNS record building follows the record. In `operator/cmd/main.go` remove `--dns-enabled`; the controllers that read it (`operator/internal/controller/`, search `dnsEnabled`) ask the reader on each reconcile. When the record disappears the operator stops building and leaves existing DNSRecordSet objects alone, as with the flag off today. Remove the flag from `charts/gameplane/templates/operator.yaml`.
- [x] T057 [US3] Network rules of rule 6 (hub to managers, managers to providers and to the update server ports, zone manager's port 53, the API's and the operator's access as today) move from the main chart's templates into the add-on.
- [x] T058 [US3] The `dns` rule group and the hub's ServiceMonitor set aside in T047 become `prometheusRule.enabled` and `serviceMonitor.enabled` of `charts/gameplane-dns/`.
- [x] T059 [US1] Hand-over lines for DNS per `contracts/handover.md`: the identity ConfigMap, the CA and each certificate Secret, each credential namespace, Service `gameplane-dns-zone-dns`. The names come from the release namespace and `api.credentialsNamespace`; render them into the list with the helpers that stay in the main chart for the purpose, and remove every other DNS helper and the `dns` block from `charts/gameplane/values.yaml` and `values.schema.json`. Refusal: `dns.enabled`.
- [x] T060 [P] [US3] Render checks in `charts/gameplane-dns/tests/` (each manager alone, zone manager Service types, operator-only remote install with `panelSubjects`, offline render without identity refused). Envtest `operator/internal/controller/dns_addon_envtest_test.go` for T056.
- [x] T061 [US3] After the sign-off: `test/e2e/dns_e2e_test.go`, `dns_providers_e2e_test.go` and the `dns` bucket install the add-on.
- [x] T062 [US1] `TestDNS_UpgradeSplit` (in the `dns` bucket, whose release has the operator and the test provider): a zone and a server record before, the provider's record list captured from the test provider; after the main upgrade the hub is gone and the provider's list is unchanged; after the add-on install zones, record sets, credentials, identity and the zone Service address are equal and no record was deleted, changed or duplicated (SC-003).
- [x] T063 [P] Update the commands in `docs/dns.md` that would be wrong on merge. The chart paths in the dns repository's `specs.md` are checked in T106.
- [x] T064 Open PR 4 on the stack.

## Phase 6: SFTP add-on (PR 5)

- [x] T065 [US3] `charts/gameplane-sftp/`: move `templates/sftp.yaml`, keeping the Service, Secret and Deployment names, the generated-once host key and the local service token. Settings move to the top level. Preflight: local mode requires the API in this cluster; remote mode requires `apiURL` with `https://`. The API's Role for the SFTP Secrets names `gameplane-sftp-host-key` and `gameplane-sftp-service-token`, or the names set in the add-on, and is part of the add-on, which knows them (moved here from T018). Local mode is refused beside a standalone panel, whose API has no Kubernetes access.
- [x] T066 [US3] Presence record with `publicAddress`, `port`, `hostKeySecret`, `local`. API: `api/cmd/main.go` stops reading `GAMEPLANE_SFTP_*`; `api/internal/handlers/` (SFTP cards, profile) take the settings from the reader; the local service token is read from the Secret the record names when the record says `local`, and no longer read when the record disappears (never revoked: a revoked token cannot be registered again, so the kept Secret would be useless to the next install). Remove the environment block from `charts/gameplane/templates/api.yaml`.
- [x] T067 [US3] Network rules of rule 6 (SFTP endpoint to the API, clients to the endpoint) move into the add-on.
- [x] T068 [US3] The `sftp` rule group and the SFTP ServiceMonitor set aside in T047 become `prometheusRule.enabled` and `serviceMonitor.enabled`; the metrics Service is rendered only with `serviceMonitor.enabled`, as today with `serviceMonitors.enabled`.
- [x] T069 [US1] Hand-over lines: both Secrets and Service `gameplane-sftp`. Refusal: `sftp.enabled`. Remove the `sftp` block from `charts/gameplane/values.yaml` and `values.schema.json`; `files.*` stays.
- [x] T070 [P] [US3] Move `charts/gameplane/tests/sftp.sh` to `charts/gameplane-sftp/tests/` (after the sign-off); tests for T066 in `api/internal/handlers/` (record appears, changes address, disappears; token read and forgotten).
- [x] T071 [US3] After the sign-off: `test/e2e/sftp_e2e_test.go`, `multicluster_sftp_e2e_test.go` and the `sftp` bucket install the add-on. The multicluster test never used the chart for its endpoint, so it is unchanged; remote mode is covered by the render checks.
- [x] T072 [US1] `TestSFTP_UpgradeSplit` (in the `sftp` bucket): host key fingerprint and Service address (cluster IP and node port; kind has no load balancer) before and after are equal, and a client with the old `known_hosts` entry connects without a warning.
- [x] T073 Open PR 5 on the stack (include the `docs/sftp.md` commands that would be wrong on merge).

## Phase 7: Bridge, MCP server, node diagnostics, and the end of the old settings (PR 6)

- [x] T074 [P] [US3] `charts/gameplane-audit-syslog-bridge/`: move `templates/audit-syslog-bridge.yaml`; presence record with `webhookURL`; network rule API to bridge; the collector address stays required.
- [x] T075 [US3] API: the audit webhook target follows the record. `api/internal/audit/` takes the target from a function; order: `api.audit.webhook.url`, then the record's `webhookURL`, then none; the delivery queue keeps undelivered events when the target changes or disappears. Remove `GAMEPLANE_AUDIT_WEBHOOK_BUNDLED` and the bridge branch from `charts/gameplane/templates/api.yaml`, `_helpers.tpl` and `api/cmd/main.go`.
- [x] T076 [P] [US3] `charts/gameplane-mcp-server/`: move `templates/mcp-server.yaml` and `charts/gameplane/tests/mcp-server-rbac.sh` (after the sign-off); presence record without keys; preflight refuses a standalone panel.
- [x] T077 [P] [US3] `charts/gameplane-node-diagnostics/`: move `templates/diagnostics.yaml`; presence record with `namespace` and `storageClass`; preflight requires the operator.
- [x] T078 [US3] Operator: node diagnostics follow the record. Remove `--diagnostics-namespace` and `--diagnostics-storage-class` from `operator/cmd/main.go` and `charts/gameplane/templates/operator.yaml`; `ValidateNodeDiagnosticsNamespace` runs on the record's value each time it changes, and a refused value is logged and leaves node captures off.
- [x] T079 [US1] Hand-over lines: `gameplane-audit-syslog-bridge-token`; the diagnostics namespace and its capture storage. Refusal: `api.audit.webhook.syslogBridge.enabled`, `mcpServer.enabled`, `capture.nodeDiagnostics.enabled`. Remove the three blocks from `charts/gameplane/values.yaml` and `values.schema.json`; `capture.enabled` and its limits stay.
- [x] T080 [P] [US3] Tests: `api/internal/audit/*_test.go` for T075 (target appears with events queued, disappears, explicit URL wins); envtest for T078; render checks in each of the three charts' `tests/`.
- [x] T081 [US3] After the sign-off: `test/e2e/optional_components_e2e_test.go`, `optional_components_scope_e2e_test.go` and `restricted_workloads_e2e_test.go` install add-ons; every assertion stays. Extend `test/e2e/addons_e2e_test.go` with one install-and-remove test per add-on and one test that installs all seven together and removes them in another order (FR-010).
- [x] T082 [US3] `TestAddon_NetworkRules`: with rules on, each add-on reaches what its feature reaches today and a probe Pod with the add-on's labels in another namespace does not; with the add-on absent the main chart opens none of those paths (FR-011). Put it in the `network-isolation` bucket.
- [x] T083 [US1] `TestUpgradeSplit_Everything` (quickstart 2 in full, FR-029): the last published release with all seven features on and data in each; refusal lists all; move; SC-002 and SC-003 comparisons; total time logged against SC-004. _As built: `TestAddon_UpgradeSplit_Everything` in the `addons` bucket. It starts from a copy of the chart that renders all seven features itself, not from the published release: v0.6.4 needs the spec 039 access reset before any upgrade, which the `upgrade` bucket covers. T130 makes the same move from the published release (FR-029)._
- [x] T084 [US1] `TestUpgradeSplit_Remote`: a central panel and a remote cluster with DNS and remote-mode SFTP, moved in the order the guide gives. _Moved to PR 8, with the guide whose order it follows._
- [x] T085 [US1] `test/e2e/argocd_upgrade_e2e_test.go`: a case that moves an Argo CD managed panel with one application per chart and pruning on, and checks nothing on the hand-over list was pruned (uses T003's findings). _Moved to PR 8, with the guide; T003 comes first._
- [x] T086 [US4] Version rules: the main chart's `templates/NOTES.txt` lists add-ons whose record shows another version, with the upgrade command for each (live clusters only); the API route's `behind` and `ahead` states; the library preflight's minor-version refusal. Tests: `charts/tests/check_addon_lib.py` cases and `TestAddon_VersionBehind` in `test/e2e/addons_e2e_test.go` (main chart upgraded alone to a build with a higher version; quickstart 4).
- [x] T087 Remove what is now dead in the main chart and the code: unused helpers in `charts/gameplane/templates/_helpers.tpl`, the old settings in `charts/gameplane/values-production.example.yaml`, `examples/`, `testdata/` and `charts/tests/*.py` (after the sign-off), and the fields in `api/cmd/main.go` and `operator/cmd/main.go` that held the removed flags. `grep` for each old setting name in `charts/`, `api/`, `operator/`, `web/`, `deploy/`, `hack/`, `Makefile` and `.github/` must find only the refusal helper and tests of it.
- [x] T088 [US2] `hack/check-chart-size.sh`: add a check that every add-on chart is present in the loop and print the total. Record the measured sizes in `specs/058-split-helm-chart/research.md` R8.
- [x] T089 [US2] Lower the main chart's budget in `hack/check-chart-size.sh` to 166,608 bytes per `contracts/size-budget.md`. If the measured size is over it, stop and report the numbers instead of raising the budget.
- [x] T090 [US2] `TestEmbeddedChart_Applies` in `test/e2e/` (bucket `upgrade`, or `addons` if it owns a k3s-free cluster): build a `HelmChart`-shaped object whose annotation carries the base64 of the packaged main chart and apply it client-side to the API server; it is accepted (quickstart 5). The object is not reconciled; the test only proves the size.
- [x] T091 Open PR 6 on the stack, labels include `breaking`.

**Checkpoint**: no old setting is left; quickstart sections 1 to 5 pass.

---

## Phase 8: Dashboard (PR 7)

- [x] T092 [US3] `web/src/routes/` Admin Settings: the Add-ons section built from the approved export of T023, data from `GET /api/v1/admin/addons` through TanStack Query, refreshed every 30 seconds while open. Strings in `i18n/` packs with `make check-i18n` clean. Includes the client method in `web/src/lib/api.ts` and the types in `web/src/types.ts` (moved here from T017).
- [x] T093 [US3] Replace every dashboard and API text that names an old setting (search `web/src/components`, `web/src/routes`, `api/internal/handlers`, `i18n/`) with the add-on's name and a link to the Add-ons section.
- [x] T094 [P] [US3] `web/src/routes/*.test.tsx` for the section: absent, installed, behind, unreadable, copy command, non-admin sees nothing. Demo data in `web/src/demo/`.
- [x] T095 [US4] The "behind" state shows the add-on's upgrade command (FR-026).
- [x] T096 Browser smoke test of the section on a kind cluster with one add-on installed and one behind (Chrome, at `sonnet`), screenshots to the project file `notes/058/smoke/`. *(The real API on a kind cluster with the MCP server add-on at the panel's version and the SFTP add-on one patch behind; Playwright instead of Chrome.)*
- [x] T097 Open PR 7 on the stack, labels `type: feature`, `area: web`.

## Phase 9: Docs, guides and the other repositories (PR 8)

- [x] T098 [US5] `docs/addons.md`: one page listing every add-on, what it does, its command and its settings table (from `contracts/charts.md` and `chart-values.md`); link it from `docs/install.md` and `README.md`.
- [x] T099 [US5] `docs/upgrades/split-charts.md`, the upgrade guide (FR-019): what the refusal means; per feature the old values block, the add-on command with the same values, how to check, and the way back; the order for remote clusters; sections for Helm, Argo CD and Flux; the give-back commands of `contracts/handover.md`. Mark each command block with the `<!-- e2e:... -->` markers the recovery docs use, so T083 and T085 run the guide as written.
- [x] T100 [US1] `TestUpgradeSplit_WayBack` (quickstart 7): add-ons uninstalled, give-back commands from the guide, `helm upgrade` to the version before (not `helm rollback`, research R12 item 8), features work from the main chart with the same data.
- [x] T101 [P] [US5] Replace old settings by add-on commands in `docs/install.md`, `production.md`, `homelab.md`, `argocd.md`, `flux.md`, `monitoring.md`, `sftp.md`, `dns.md`, `telemetry-provider.md`, `networking.md`, `security.md`, `architecture.md`, `dependencies.md`, `comparison-sources.md`, `gateway-install.md`, `standalone-panel.md` and `FEATURES.md`; run `make check-features-sync` and `check-links` in CI.
- [x] T102 [P] [US5] `docs/agent-architecture.md`, `docs/layout.md`, `CLAUDE.md` and `AGENTS.md`: the `charts/` map with the add-on charts and the library, the `addon/` module, the `addons` bucket, and the common workflow "optional feature = add-on chart".
- [x] T103 [P] [US5] `specs.md` of `api/`, `operator/`, `telemetry-receiver/` and `test/e2e/`: the presence reader, the removed flags, the new tests.
- [x] T104 [US5] `changelog/unreleased/<PR number>-split-helm-chart.md`, title starting with `Breaking:`, with the upgrade guide's link and the list of old settings (FR-028).
- [x] T105 [US5] `docs/release-notes.md` and the release workflow's notes template: every chart's install line.
- [ ] T106 [P] [US5] Component repositories, one PR each on its own branch: `sftp`, `mcp`, `audit-syslog-bridge` (docs, `specs.md` and any workflow value that names an old setting; `dns` and `capture-sidecar` had none on 2026-12-24, check again). After each merges, bump its pointer in the Gameplane PR with the `submodule-bump` skill.
- [ ] T107 [US5] Website PR in `GameplanePanel/website`: the 15 pages that name an old setting, an Add-ons page, the upgrade guide, the page "Component communication" and the roadmap, per that repository's rules; then the pointer bump in Gameplane.
- [x] T108 [US5] SC-008 check as a CI step in `hack/` (`check-old-chart-settings.sh`, part of `make lint`): the old setting names appear only in `docs/upgrades/split-charts.md`, `changelog/`, `specs/`, `docs/archive/`, the refusal helper and its tests.
- [ ] T109 Run quickstart sections 1 to 7 on the test cluster by hand, including Flux (R12 item 6), and write the results and the measured times (R12 item 7, SC-004, SC-006) into `specs/058-split-helm-chart/research.md`.
- [x] T110 Update `specs/057-encrypt-internal-connections/tasks.md` and `contracts/chart-values.md` there: the chart paths of the DNS, SFTP, bridge, telemetry and monitoring parts become the add-on charts' paths, and its issuer's part list covers parts installed by add-ons (OD-5). Mark changed tasks with a citation of spec 058; delete none.
- [x] T111 Mark every finished task in `specs/058-split-helm-chart/tasks.md`, and note in `specs/055-ha-postgres-default/OPEN-DECISIONS.md` OD-8 that the split settled the size question, with the measured numbers.
- [x] T112 Open PR 8 on the stack, labels `type: docs`, `area: chart`, `breaking`. Tell the maintainer the stack is complete and must merge together before the next release tag.

## Phase 10: After the stack merges

- [ ] T113 Confirm on `master` that publish-edge pushed every chart, that `hack/check-chart-size.sh` is green, and that the `upgrade` and `addons` buckets passed on the merge commit.
- [ ] T114 After the split release is tagged: run `TestUpgradeSplit_Everything` against the published charts through the release qualification workflow and add the result to the release report.
- [ ] T115 Ask the walk thread to walk `specs/058-split-helm-chart/quickstart.md` on the test cluster against the published release.
- [ ] T116 Archive: `git mv specs/058-split-helm-chart specs/done_058-split-helm-chart` with its reference updates in one commit (the `spec-archive` skill), once every task is done or withdrawn.

## Phase 11: Install and upgrade from the panel (PR 9, User Story 6)

**Goal**: with `addonInstaller.enabled`, the main admin installs and upgrades the seven add-ons in the dashboard. **Independent test**: `TestAddon_PanelInstall`.

- [x] T117 [US6] Design of the Install and Upgrade buttons, the seven forms, the confirmation and the run states in `design.fig` with its export in `assets/design-export/` (approved by the maintainer on 2026-12-26).
- [x] T118 [US6] The short form, a request and a run as one shared contract with tests: `addon/form.go`, `addon/run.go`.
- [x] T119 [US6] The installer: `operator/cmd/addon-installer/`, `operator/internal/addoninstall/` with tests (FR-030, FR-034, FR-035, FR-037 to FR-039).
- [x] T120 [US6] Its image with Helm and the charts: `operator/Dockerfile.addon-installer`, `hack/package-addons.sh`, and the build, release and edge lists.
- [x] T121 [US6] The setting, the rights and the network rule: `charts/gameplane/templates/addon-installer.yaml`, `values.yaml`, `api.yaml`, and `charts/tests/check_addon_installer.py`, which compares the rights with what the add-on charts need (FR-031, FR-035).
- [x] T122 [US6] The API: `api/internal/handlers/addon_runs.go`, `addons.go`, migration 043, audit rows for the request and the result, with tests (FR-032, FR-033, FR-034a).
- [x] T123 [US6] The dashboard: `web/src/components/addons/`, English and French texts, tests (FR-036, FR-038, FR-039).
- [x] T124 [US6] `TestAddon_PanelInstall` in `test/e2e/upgrade_addons_panel_e2e_test.go` (SC-009, SC-010).
- [x] T125 [P] [US6] `docs/addons.md`, `docs/security.md`, `docs/architecture.md`, the `specs.md` of `addon/`, `api/`, `operator/`, `web/` and `test/e2e/`, and `changelog/unreleased/`.


## Phase 12: The upgrade moves the features by itself (PR 10, User Story 1, OD-7)

- [x] T126 [US1] `contracts/migration.md`, OD-7 and the changed requirements in `spec.md`.
- [x] T127 [US1] `operator/internal/addoninstall/`: old settings to add-on values (`oldvalues.go`), the move with its retries, cleanup and failure record (`migrate.go`), and the two modes of `operator/cmd/addon-installer/`.
- [x] T128 [US1] `charts/gameplane/templates/{_split.tpl,addon-migration.yaml}` and `addonMigration.enabled` in `values.yaml`.
- [x] T129 [US1] `addon/migration.go`, `api/internal/handlers/addons.go` and the optional mount of the API: a failed move in the Add-ons section.
- [x] T130 [US1] `TestUpgrade_SplitCharts` on a cluster with the published previous release (`upgrade-split` bucket, `deploy/kind/upgrade.sh`, `ci.yaml`) and `TestAddon_UpgradeSplit_PartFails` (`addons` bucket).
- [x] T131 [P] [US1] `docs/upgrades/split-charts.md`, `docs/addons.md`, `docs/security.md`, the `specs.md` files and `changelog/unreleased/`.

---

## Dependencies

- Phase 1 and Phase 2 block everything. T002 blocks T025; T003 blocks T085; T004's sign-off blocks every task marked "after the sign-off".
- PR 2 blocks PRs 3 to 6 (they add lines to the hand-over list and the refusal, and tests to the frame). PRs 3, 4 and 5 do not depend on each other, except that T047 (PR 3) sets aside what T058 and T068 use; in a different order, the PR that comes first takes its own group out of the monitoring templates.
- PR 6 comes after 3, 4 and 5 (T087 to T090 need every feature moved). PR 7 needs T017 and T023. PR 8 comes last.
- PR 9 comes on top of PR 8 and needs T017 (the route) and T023 (the section). The rest of the split does not depend on it.
- US1 is complete after T100; US2 after T090; US3 after T097; US4 after T095; US5 after T108; US6 after T125. The automatic move (OD-7) is T126 to T131, on top of PR 9, because it uses its installer.

## Parallel examples

- Phase 2: T007 to T010 (library chart), T013 and T014 (`addon/` module), T023 (design) can run side by side; T015 and T016 after T013.
- PR 6: T074, T076 and T077 are three charts in three folders.
- PR 8: T101, T102, T103 and T106 touch different files and repositories.

## Implementation strategy

There is no smaller release than the whole stack (OD-4), so "MVP" here means the first point where the design is proven: **PR 1 and PR 2**. After them one feature has moved end to end with its data, through the same mechanism the other six reuse, and every unknown of research R12 that can stop the design has been measured. If T002 or the tests of PR 2 show the hand-over does not hold, the work stops there, before six more charts depend on it.

From there each of PRs 3 to 6 adds charts, a few lines of hand-over list and refusal, and its upgrade test. The size budget drops to its final value only in T089, when the main chart is actually small.

Rules that hold for every task: a file move is `git mv` plus edits, done by one script per chart (rule 13, scripts over fan-out); object names never change; `%w` on Go errors; no suppression; CI is the only test run.
