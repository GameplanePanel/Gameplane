# Gameplane agent guide

## CI before completion

**Never force a full CI run**, unless the maintainer asks for one (“full ci”): then start `gh api -X POST repos/GameplanePanel/Gameplane/actions/workflows/ci.yaml/dispatches -f ref=<branch>` and report its [feature report](docs/contributing.md#testing-every-feature). Push the feature branch and let [CI select tests](docs/contributing.md#how-ci-picks-tests). A `partial` selection is valid. Jobs excluded by design do not block completion.

**Zero failures.** Before calling work done, verified, green or ready to merge, wait for every selected test and check on the latest PR commit to pass, including `ci gate` and `code health`. A single failure blocks sign-off even if the gate passes. Human approval is separate.

Report the commit SHA, run link and results. Report **failed** for any failure or **unverified** if a selected check is pending, missing, skipped, cancelled or stale. Include the blocker and next step. Recheck after every push.

## Before editing

Gameplane manages game servers on k3s and multi-node Kubernetes. Read the [architecture index](docs/agent-architecture.md) before editing code. Use it instead of repo-wide searches. Check [layout](docs/layout.md) for new files. Use [architecture](docs/architecture.md), [security](docs/security.md) and [module authoring](docs/module-authoring.md) for details.

- Get human sign-off before changing tests, production code or design specs. Never weaken or delete tests without explicit sign-off. Fix the code. Pause and ask if unsure about tests, designs or breaking changes.
- Surface conflicting instructions immediately. Record unsettled values in `OPEN-DECISIONS.md`. Never commit them as settled contracts.
- Prefer `Read`, `Edit` and `Write` over MCP, then Bash. `Edit` requires a prior `Read` in this conversation. Never reread immediately after editing.
- Skills are optional. Announce editing, planning or commit skills before use. Repository rules override skills.
- Keep external memory outside Git (`~/.<tool>/projects/Gameplane/memory/`). Repository files take precedence. Announce file and exact line on every write. Keep conventions, decisions and preferences only in repository specs or rules.
- Never publish artifacts. Obtain human approval before sending feedback drafts.
- Skip preambles. Use the question tool for decisions. End with standalone findings, actions, changed files and next steps. For short yes/no questions, lead with yes or no, then at most one line on blockers without tables or recaps.

## Code Review Rules

1. **Design first.** Update the design before writing UI code. After each design change run `hack/design/fig-export.ts` (see header, `--all` for every screen). Commit exports with the design. On same-repo PRs `design export` fills gaps for dashboard and telemetry.
2. **Design files.** Use any editor that supports `.fig`, including Figma and [OpenPencil](https://github.com/ValgulNecron/open-pencil), or the editor’s API, MCP server or CLI. Never read or modify the raw binary with `Read`, `Grep`, `cat`, `sed` or other tools. Never delete `.fig` files. Inspect exported JSON and screenshots. Limit `.fig` diffs to `git diff --stat`.
3. **Privacy.** Hide cluster names, versions, server counts and account existence on all unauthenticated views including `/login`. Use “invalid credentials” or other generic errors.
4. **Fix lint failures.** No `//nolint`, `eslint-disable` or relaxed configs. Exempt only `_test.go` from `errcheck`, `gosec` and `unparam` and `operator/internal/controller/` from revive `exported:`.
5. **TypeScript.** Keep strict mode. Justify unavoidable `any` in a comment. Use `await` or `void` for every promise.
6. **Go.** Wrap errors with `%w`. Keep `telemetryschema`, `gameversion` and `addon` stdlib-only and `bundlefetch` free of Kubernetes imports. In `pki` only `kubestore` imports Kubernetes.
7. **CRDs.** After editing `operator/api/v1alpha1/*_types.go` run `make generate && make manifests`. Commit `zz_generated.deepcopy.go` and generated YAML in `operator/config/{crd,rbac}/`, `charts/gameplane/charts/gameplane-crds/crds/` and `charts/gameplane/crd-manifests/` together with the source.
8. **Verification.** [CI](#ci-before-completion) alone verifies work. Limit local checks to compilation (`go build ./...`, `npx tsc --noEmit`). Never run tests, lint or coverage locally, including `go test`, `npm test`, envtest or E2E.
9. **Kubernetes.** Prefer StatefulSets, Services, PVCs, Jobs, ConfigMaps, Secrets and CRDs before custom abstractions.
10. **Authority.** Business logic belongs in `operator/internal/controller/` reconcilers. The API is a UX gateway. Never bypass reconciliation.

For dial-time SSRF checks in `netguard`, use `IsAllowed` for operator module sources, API sinks and agent loopback RCON. Use `IsPublic` for agent mod downloads and API Steam resolution.

## Delivery and delegation

11. **Commits.** Sign off each logical unit (`git commit -s`). Use `feat:`, `fix:`, `chore:` etc. Keep `Co-Authored-By: <current model>`. Never amend pushed commits or use `--no-verify`.
12. **Branches.** Use one branch per unit. Delete it locally and remotely on merge. `master` (ruleset `18692396`, “protect main”) requires one human approval. Pushes dismiss approvals. No direct pushes, self-approval or agent merges. Check `gh api repos/GameplanePanel/Gameplane/rules/branches/master`.
13. **Delegation.** The main loop orchestrates and reviews. `Workflow` has standing approval. Implement through `Workflow` scripts using `parallel()` or `pipeline()`. Subagents may use `Agent` freely.
    - Start at `haiku`. Escalate only on functional failure through `sonnet` → `opus` → `fable`. Always get explicit human permission for `fable`. Set `model:` on every `agent()` call (defaults to session Opus). Check with `grep -c "model:"`.
    - Assign one reviewer per batch, one tier up. Send fixes to small agents in a fresh workflow. Use one agent with a deterministic script for mechanical changes. For UI, run a `sonnet` Chrome MCP smoke test alongside review.
14. **PR labels.** Use REST only under `repos/GameplanePanel/Gameplane` (`POST /issues/<pr>/labels`, `PATCH /pulls/<pr>` for body edits). Never use `gh pr edit`. Require ≥1 `type:` (feature, fix, refactor, test, ci, chore, docs, security) and ≥1 `area:` (operator, api, agent, web, modules, chart, e2e, specs, shared, optional-components). Add `breaking` when applicable.
15. **Specs.** Keep change designs in `specs/NNN-<slug>/` and current behavior in `<module>/specs.md` only. Read the whole feature folder, including `data-model.md`, `contracts/` and `OPEN-DECISIONS.md`, for exemptions before flagging violations. Mark obsolete tasks withdrawn with citations in `tasks.md`. Never delete tasks. Keep `docs/archive/` read-only.
16. **Archival.** After all tasks are complete or withdrawn and the PR merges to `master`, run `git mv specs/NNN-<slug> specs/done_NNN-<slug>` and update all repository references in the same commit.
17. **Design token changes.** Use `grep`/`jq` on `assets/design-export/json/<id>.json`, mapping `screens.json` and layer IDs to `design.fig`. Have `haiku` apply the precomputed edits blind in one script using the editor’s API, e.g. `openpencil eval -w` with the Figma plugin API. Re-export and compare screenshots to committed PNGs. JSON alone cannot verify the result.
18. **Brief once.** One scout reads code, docs and failures, verifies facts once and supplies exact `file:line`, before/after code and rationale. Have `haiku` fix agents edit from the brief alone. Never ask them to reread files, suites, `CLAUDE.md` or `AGENTS.md`. Review `git diff` against the brief for the whole batch.
19. **Changelog.** For changes users, operators or module authors notice, include one [entry](changelog/unreleased/README.md) per PR in `changelog/unreleased/<PR number>-<slug>.md`. Cover features, settings, Helm values, CRD fields, routes, behavior, upgrades, visible or security fixes and module pointer changes. Prefix breaking titles with `Breaking:`. Skip refactors, tests, CI-only, specs and behavior-neutral docs. Never edit `CHANGELOG.md` directly. Maintainers consolidate entries at release.

## Common workflows

| UI | Design | Committed export |
|---|---|---|
| Dashboard | `design.fig` | `assets/design-export/{fig,json,screenshots}/` plus `screens.json` and `parts.json` |
| Telemetry | `telemetry-receiver/telemetry-dashboard.fig` | `telemetry-receiver/design-export/` |
| Website | `website/website.fig` | `website/website-export/` |

- **Optional feature.** Add a chart, never an on/off block in `charts/gameplane`. Build `charts/gameplane-<name>/` on `charts/gameplane-lib` (release name = chart name, presence record, `ci/lint-values.yaml`) and add the name to `addon/`. API and operator follow the mounted record at run time. Add `charts/tests/check_addon_<name>.py`, an e2e test in the `addons` bucket and a row in `docs/addons.md`. See the [chart rules](specs/058-split-helm-chart/contracts/charts.md).
- **CRD field.** Follow rule 7, then update `<kind>_controller.go`, `web/src/types.ts`, affected `web/src/routes/` and `<kind>_envtest_test.go`.
- **API route.** Add `api/internal/handlers/` handler and `<name>_envtest_test.go`. Mount in `api/cmd/main.go` with `api/internal/rbac/` middleware. Never break v1: extend it, or give that route a v2 (a v3 only if it already has its own v2) ([API versioning](docs/api-versioning.md)). Describe the route in `api/docs/openapi.yaml`. Update `web/src/lib/api.ts`.
- **Dashboard.** After design and export, add `web/src/routes/<name>.tsx` and `<name>.test.tsx`. Register in `web/src/router/tree.tsx`. Use TanStack Query with `web/src/lib/api.ts`.
- **DB.** Append sequential `api/internal/db/migrations/common/<NNN>_<name>.sql` from 013. Dialect sets 001–012 stay frozen. SQL runs unchanged on SQLite and PostgreSQL at API startup. Bind timestamps in Go. Never use `datetime('now')`, `strftime`, `AUTOINCREMENT`, `INSERT OR …` or `COLLATE NOCASE`. See the [migration guide](api/internal/db/migrations/README.md).

### Submodules

Run `git submodule update --init modules` before `make dev-up`. Run `hack/submodules.sh init` for split components (`make images` and `make dev-up` also do this on demand). Run `git submodule update --init website` only for website work. After each upstream change below, `git add <path>` and commit the pointer in the root repo.

- **Modules.** Edit `modules/<name>/{module.yaml,template.yaml,README.md}`, run `make modules-push` and commit in `GameplanePanel/module`.
- **Website.** Follow `website/CLAUDE.md` and `website/AGENTS.md`, design and export first, then commit, push and open a PR against `GameplanePanel/website` `master`.
- **Split components.** `mcp-server` (repo `mcp`), `audit-syslog-bridge`, `tunnel`, `capture-sidecar`, `sftp` and `dns` have separate `go.mod` files outside `go.work`. Images build here. Follow upstream docs, commit, push and open a PR against `GameplanePanel/<repo>` `master` (shared `go-component.yaml` CI). After merge run `git -C <path> fetch origin master && git -C <path> checkout <merged-sha>`. For new splits add `component = true` in `.gitmodules` and the path filters requested by `hack/submodules.sh check`.

## Commands and thresholds

Use the [Makefile](Makefile) except for compile checks. See [contributing](docs/contributing.md) for setup and profiles.

- **Dev.** `make dev-up` (Kind, OCI registry on port 5001, Helm), `make web-dev` (Vite proxy), `make images` before `make dev-load`, `make dev-install`, `make dev-down`.
- **Build in CI.** `make build` combines `make build-go` and `make build-web`. `make tidy` updates Go modules.
- **Dev containers.** Run `make devcontainers` for all profiles and website/module copies after editing `.devcontainer/{versions.toml,profiles.toml,devcontainer-lock.json,setup.sh}` or any `system-deps.toml`. CI checks drift with `make check-devcontainers`.
- **CI only.** `make lint`, `make test`, `make cover`, `make test-integration`, `make test-e2e`, `make test-e2e-bucket BUCKET=<name>` and `make test-join`.
- **E2E.** Exercise real user or operator paths for each feature and protocol-level joins for games per the [constitution](.specify/memory/constitution.md). Register tests in [buckets.sh](test/e2e/buckets.sh) and [suite-components.json](test/e2e/suite-components.json). Use `t.Parallel()`, unique names, `ociPushMu` for module pushes and `ensureResticRepo(t)` for shared backup repos. Cap each API bucket at ~7 admin logins per cluster (IP burst 10 at 5/min, user burst 6 at 3/min).
- **Minimum coverage.** 91% netguard, gameaction. 90% gameproto, gameversion, addon, pki, telemetryschema, themepkg, bundlefetch, i18n, agent. 80% gp-module, api. 72% operator. 70% telemetry-receiver, sentinel. Web requires 92% lines, 76% functions, 82% branches and 92% statements.
