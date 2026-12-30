# Implementation Plan: Split the Helm chart

**Branch**: `spec/058-split-helm-chart` | **Date**: 2026-12-24 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/058-split-helm-chart/spec.md` (OD-1 to OD-4 settled by the maintainer on 2026-12-24). Planning raised one new decision, OD-5 (whether this feature or spec 057 is built first), settled the same day: this feature first.

## Summary

Seven optional features leave the `gameplane` chart and become seven add-on charts in the same repository, each with one fixed release name and the Gameplane version. A small library chart holds what they share.

The two sides find each other through ConfigMaps. The main chart publishes an **install record** that add-on charts read when they are installed. Each add-on publishes a **presence record** that the API and the operator read every 30 seconds, so a feature turns on and off with `helm install` and `helm uninstall` and no setting in the main install.

A panel that has features on moves in one release. The main chart refuses to upgrade while an old setting is on. Once the settings are gone, a **hand-over step** in the main upgrade marks each feature's stored data, keys and outside addresses as kept and assigns them to the add-on's release, so Helm does not delete them and the add-on adopts them.

```mermaid
flowchart LR
    subgraph main["gameplane (main chart)"]
      ir[("gameplane-install<br/>install record")]
      api["API"]
      op["operator"]
      ho["hand-over step<br/>(pre-upgrade)"]
    end
    subgraph addon["gameplane-sftp, gameplane-dns, ... (add-on charts)"]
      pr[("gameplane-addon-NAME<br/>presence record")]
      parts["the feature's parts"]
    end
    ir -->|read at install| addon
    pr -->|mounted, read every 30 s| api
    pr -->|mounted, read every 30 s| op
    ho -.->|keeps and re-assigns<br/>data, keys, addresses| parts
```

The design comes from reading the chart and the code on master `4d4ef80`. Items 1 to 4 were measured on 2026-12-25; [research.md](research.md#r12-measured-and-not-measured-yet) lists the results and what is still to measure.

## Technical Context

**Language/Version**: Helm templates (charts, one library chart); Go for the API and the operator; TypeScript and React for one dashboard section; shell for the size check and the hand-over step.

**Primary Dependencies**: Helm 3.13 or newer, as today. No new Go dependency, no new image: the hand-over step runs in the image the CRD hook already uses.

**Storage**: Kubernetes ConfigMaps (one install record, one presence record per add-on) and four annotations or labels on handed-over objects. No database migration, no CRD change.

**Testing**: chart render tests per chart (the existing ones move with their feature); unit tests for the presence reader; envtest for the API's and the operator's reaction to a record that appears and disappears; the end-to-end buckets `optional-components`, `sftp`, `dns`, `monitoring`, `telemetry`, `restricted-workloads`, `network-isolation` install add-ons instead of setting flags; a new case in the `upgrade` bucket moves a panel from the last release before the split (FR-029); the size check. Existing tests change where they set an old setting, and each such change needs the maintainer's sign-off before it is made.

**Target Platform**: Kubernetes 1.30 and newer, amd64 and arm64. The Docker Compose panel is unchanged.

**Project Type**: Helm charts, API gateway, operator, dashboard and documentation, in the main repository; documentation and component end-to-end settings in sftp, mcp and audit-syslog-bridge; the website.

**Performance Goals**: SC-004 (a full move in under 30 minutes) and SC-006 (an add-on working within 2 minutes). Not measured yet.

**Constraints**: the main chart must end at least 30,000 bytes under the embed limit (SC-001); no release may contain a feature in both forms or only some features moved (OD-4); object names of every feature stay as they are; restricted Pod security; Helm 3.13 has no `--take-ownership`.

**Scale/Scope**: 7 add-on charts and 1 library chart; about 20 chart template files move; 5 switches in the API and 2 in the operator become readable at run time; about 40 files outside `specs/` name an old setting (15 of them on the website).

## Constitution Check

*GATE: checked before Phase 0 and again after Phase 1.*

| Principle | Status | How |
|---|---|---|
| I. E2E-tested delivery | Pass | Every add-on is installed by the bucket that tests its feature today; the `upgrade` bucket moves a panel with all features on and compares data before and after. |
| II. Design-first UI | Pass, with a step | Admin Settings gains an Add-ons section. It is designed in `design.fig` and exported before any React code. |
| III. Language best practice | Pass | `%w`, no suppressions, strict TypeScript. |
| IV. Spec-driven | Pass | Contracts here; `charts/` docs, each moved part's `specs.md`, `docs/` and the website change in the same pull requests. |
| V. Delegation | Pass | Implementation through workflows with an explicit model per agent. The file moves are scripted (rule 13, scripts over fan-out). |
| VI. CI verifies | Pass | Locally only compile checks and chart renders. |
| Rule 3, login privacy | Pass | The add-ons route is admin only; nothing about add-ons before sign-in. |
| Rule 9, Kubernetes primitives first | Pass | ConfigMaps and one hook Job. No new CRD. |
| Rule 10, operator authority | Pass | The operator decides from the presence record whether to build DNS records; the API only shows state. |
| Rule 19, changelog | Pass | One entry titled "Breaking:" with the upgrade guide. |

Post-design re-check: passes. One entry under Complexity Tracking.

## Project Structure

### Documentation (this feature)

```text
specs/058-split-helm-chart/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md                     # this file
├── research.md                 # what was found, what was chosen, what is not measured
├── data-model.md               # the two records, the marks, the states
├── quickstart.md               # how to check the feature on a cluster
├── checklists/requirements.md
├── contracts/
│   ├── charts.md               # the charts, their fixed names and the rules they follow
│   ├── addon-presence.md       # presence record, install record, the API route
│   ├── panel-install.md        # installing and upgrading from the panel (User Story 6)
│   ├── handover.md             # the hand-over step and its list
│   ├── chart-values.md         # old settings, where each went, what stays
│   └── size-budget.md          # the numbers CI enforces
└── tasks.md                    # written by /speckit-tasks
```

### Source Code

```text
charts/
├── gameplane/                         # main chart: loses the files of research R7
│   └── templates/
│       ├── install-record.yaml        # new
│       ├── handover-hook.yaml         # new, pre-upgrade
│       └── validate.yaml              # gains the refusal of old settings
├── gameplane-lib/                     # new library chart: labels, image, preflight, presence record
├── gameplane-dns/                     # new, from dns.yaml, dns-tls.yaml, validate-dns.yaml, _dns.tpl
├── gameplane-sftp/                    # new, from sftp.yaml
├── gameplane-mcp-server/              # new, from mcp-server.yaml
├── gameplane-audit-syslog-bridge/     # new, from audit-syslog-bridge.yaml
├── gameplane-telemetry-receiver/      # new, from telemetry-receiver.yaml
├── gameplane-monitoring/              # new, from dashboards/ and the five monitoring templates
├── gameplane-node-diagnostics/        # new, from diagnostics.yaml
└── tests/                             # render checks learn the new chart folders

addon/                                 # new stdlib-only module in go.work: names, keys, decoding of a presence record
api/
├── cmd/main.go                        # the five switches stop being flags
├── internal/handlers/addons.go        # GET /admin/addons; the reader itself is addon.Reader in the shared addon/ module
├── internal/audit/, telemetry/        # webhook target and endpoint can change at run time
└── internal/handlers/                 # GET /api/v1/admin/addons; SFTP cards read the record
operator/
├── cmd/main.go                        # --dns-enabled and the diagnostics flags go
└── internal/controller/               # DNS record building and node captures follow the record
web/src/
├── lib/api.ts, types.ts               # add-ons client and types
└── routes/                            # Admin Settings, Add-ons section (after the design)
design.fig, assets/design-export/      # Add-ons section, before the React code

hack/check-chart-size.sh               # new, in the chart job of CI and in make lint
.github/workflows/release.yaml         # packages, pushes, signs every chart
.github/workflows/ci.yaml              # lint, render and size per chart
Makefile, deploy/kind/                 # dev and e2e installs learn add-ons
test/e2e/                              # buckets install add-ons; upgrade case for the move
docs/                                  # add-ons page, upgrade guide, every guide that names an old setting
changelog/unreleased/                  # one "Breaking:" entry
```

User Story 6 adds:

```text
addon/form.go, run.go                  # the short form, a request, a run: one contract for the API and the installer
operator/cmd/addon-installer/          # the installer's entrypoint
operator/internal/addoninstall/        # reads requests, runs Helm, writes the status
operator/Dockerfile.addon-installer    # the installer, Helm 4 and the seven packaged charts
hack/package-addons.sh                 # packages the charts for that image
charts/gameplane/templates/addon-installer.yaml   # Deployment, rights, the two ConfigMaps; only with addonInstaller.enabled
api/internal/handlers/addon_runs.go    # POST /admin/addons/{name}/runs, the state of runs, audit rows
web/src/components/addons/             # buttons, forms, confirmation, run states
```

Outside the main repository: `sftp`, `mcp` and `audit-syslog-bridge` (docs and settings that name an old setting), and `website` (15 pages, the add-ons page, the upgrade guide).

**Structure Decision**: the add-on charts stay in `charts/` of the main repository, next to the main chart, because the images of every component are built and released there and the charts must carry the same version. The split component repositories keep their code and gain no chart.

## Phases of the build

Stacked pull requests (GitHub stack), merged together between two releases so that no release holds a half-finished split (OD-4). `/speckit-tasks` turns them into tasks.

| # | Branch | Content | Can be checked alone by |
|---|---|---|---|
| 1 | `feat/058-1-foundation` | Size check with today's size as the first budget; library chart; install record; `addon/` module; presence readers in the API and the operator, with the old flags still winning; the add-ons route; the design of the Add-ons section | Renders, unit tests, envtest. No behaviour change |
| 2 | `feat/058-2-handover` | Hand-over step, refusal check, release and CI loops over chart folders, the upgrade test's frame. First add-on: telemetry receiver (it has the unprotected volume) | Quickstart 1 and 2 for one feature |
| 3 | `feat/058-3-monitoring` | Monitoring add-on, with own-part scraping and rules as settings in the other add-ons' shape | `monitoring` bucket |
| 4 | `feat/058-4-dns` | DNS add-on | `dns` bucket, no record changed at the provider |
| 5 | `feat/058-5-sftp` | SFTP add-on | `sftp` bucket, same host key and address |
| 6 | `feat/058-6-small-addons` | Bridge, MCP server, node diagnostics; the old flags and the old settings are removed everywhere; the size budget drops to 166,608 | `optional-components` bucket, quickstart 2 in full |
| 7 | `feat/058-7-dashboard` | Admin Settings, Add-ons section; texts that named an old setting | Web tests, browser smoke test |
| 8 | `docs/058-8-guides` | Add-ons page, upgrade guide, every guide, changelog; then the component and website pull requests | Quickstart 6 and 7, SC-008 search |
| 9 | `feat/058-9-panel-install` | Install and upgrade from the panel (User Story 6): the installer and its image, the chart setting, the API with its audit rows, the dashboard after its approved drawings, docs | `TestAddon_PanelInstall` in the `addons` bucket (SC-009, SC-010) |
| 10 | `feat/058-10-auto-migrate` | The automatic move of old settings (OD-7): the installer's migration mode, the hooks of the main chart, failures in the Add-ons section, docs | `TestUpgrade_SplitCharts` in the `upgrade-split` bucket, `TestAddon_UpgradeSplit_PartFails` in the `addons` bucket |

Before pull request 2 relies on them, the eight items of [research R12](research.md#r12-measured-and-not-measured-yet) are measured on a kind cluster.

## Complexity Tracking

| Addition | Why needed | Simpler alternative rejected because |
|---|---|---|
| One more image, `addon-installer`, with rights close to cluster admin | FR-035: the API may not hold them, and an install needs them | A Job started by the API needs the same rights one step away: whoever may create Pods with that account holds them |
| A library chart vendored into seven charts | The add-ons share labels, image rules, the preflight and the presence record | Copying them seven times fails the duplicate-code check and lets the charts drift apart |
