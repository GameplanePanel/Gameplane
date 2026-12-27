# Gameplane — AI assistant guide

Architecture, commands, and binding rules for AI agents. Humans: [`README.md`](README.md), [`docs/contributing.md`](docs/contributing.md).

**Gameplane:** Kubernetes-native game server control panel (CubeCoders AMP alternative); identical on single-node k3s and multi-node clusters. **Status:** Pre-v1 release (`v0.6.4`); v1 scope feature-complete, stabilizing.

## System prompt overrides

1. **Verify & tests:** always verify work. Get human sign-off before changing tests, production code, or design specs. Never delete/weaken a test without explicit sign-off — fix the code.
2. **Tools:** dedicated tools (`Read`/`Edit`/`Write`) > MCP > Bash.
3. **Pause** and ask when unsure about tests, design files, or breaking changes.
4. **Workflow:** standing opt-in for `Workflow` in the main loop; subagents may use `Agent` freely.
5. **Artifacts & feedback:** never publish artifacts; feedback drafts need human approval to send.
6. **Editing:** `Edit` needs a prior `Read` in the conversation; don't re-read right after editing.
7. **External memory** (`~/.[claude,codex,etc....]/projects/Gameplane/memory/`, outside git): announce file + exact line on every write; never store conventions/decisions/preferences there (use repo specs/rules); repo files override memory.
8. **Skills** are optional; disclose edit/plan/commit skill runs first; repo rules override skills.
9. **Communication:** no preambles; closing recaps standalone (findings, actions, next steps, modified files). Short yes/no questions ("can I merge?", "is it green?") get a yes or no first, plus at most one line on what blocks it — no tables or recaps. Ask decisions with the question tool, not in prose.
10. **Conflicts/missing context:** surface instruction conflicts immediately; unsettled values go in `OPEN-DECISIONS.md`, never committed as settled contracts.

## Repository map

```
netguard/            SSRF dial-guard: IsAllowed (operator module sources, API sinks, agent loopback RCON); IsPublic (agent mod downloads, API Steam resolver)
gameaction/          console-injection guard + command renderer (api, agent)
gameproto/           Minecraft/Terraria handshake parser (sentinel)
telemetryschema/     shared telemetry report contract (api, telemetry-receiver)
gameversion/         custom game version resolver: typed version → image range, loader env, mod volume key (operator, api, gp-module; spec 050)
addon/               add-on presence records: names, keys, decoder, version states, reader of mounted records (api, operator; spec 058)
pki/                 internal certificates: identities, issuer loop (Kubernetes and file store), mTLS client and server configs with caller checks (operator, api; spec 057)
themepkg/            theme package validator: theme.yaml, tokens, contrast, CSS sanitizer, previews (api, gp-module; spec 043)
bundlefetch/         OCI client, cosign verify core, git/HTTP/local/OCI fetch, no Kubernetes (operator module sources, api theme sources; spec 043)
i18n/                shared language packs, ICU formatter, pack validator, i18n-check (api, web, operator, gp-module)
gp-module/           module authoring CLI: init/validate/preview/package
operator/            controller-runtime operator
  api/v1alpha1/      CRD types (edit here, then `make generate manifests`); zz_generated.deepcopy.go GENERATED
  internal/controller/  reconcilers + envtest suites
  cmd/main.go        entrypoint;  config/{crd,rbac}/ GENERATED
  cmd/addon-installer/, internal/addoninstall/  runs Helm for add-on installs asked for in the panel (own image; spec 058)
api/                 REST + WebSocket gateway (chi); cmd/main.go: `serve`, `gateway`, `bootstrap-admin`, `rotate-panel-key`
  internal/{audit,auth,controlplane,db,gateway,gatewayprotocol,handlers,httperr,httpmetrics,kube,kubeconfig,messages,notify,rbac,registry,scope,steam,telemetry,themes,workerconn,ws}/
agent/               in-pod sidecar; internal/{a2s,actions,archive,auth,caps,console,files,heartbeat,httpjson,lifecycle,logs,metrics,mods,players,quiesce,rcon,recoverybuild,sshshim,status,target,usage}/
audit-syslog-bridge/ SUBMODULE GameplanePanel/audit-syslog-bridge (RFC 5424 HTTP→syslog forwarder; own go.mod, not in go.work; image still built here)
telemetry-receiver/  usage telemetry ingest
sentinel/            wake-on-connect proxy for sleeping pods
capture-sidecar/     SUBMODULE GameplanePanel/capture-sidecar (AF_PACKET BPF capture sidecar; own go.mod, not in go.work; image still built here)
mcp-server/          SUBMODULE GameplanePanel/mcp (read-only MCP server; own go.mod, not in go.work; image still built here)
sftp/                SUBMODULE GameplanePanel/sftp (SFTP endpoint for game server files, spec 040; own go.mod, not in go.work; image still built here)
dns/                 SUBMODULE GameplanePanel/dns (DNS hub and per-provider DNS record managers, spec 046; own go.mod, not in go.work; images dns-hub and dns-manager still built here)
tunnel/              SUBMODULE GameplanePanel/tunnel (relay client supervisor: frp, Tailscale, playit; own go.mod, not in go.work; image still built here)
web/                 React 19 + strict TS + Vite dashboard; src/{__tests__,api,components,demo,lib,pages,router,routes,styles,test}/ (plus main.tsx and types.ts)
modules/             SUBMODULE GameplanePanel/module (OCI game templates)
website/             SUBMODULE GameplanePanel/website (Astro docs/marketing; has its own CLAUDE.md and AGENTS.md)
charts/gameplane/    main Helm chart (crd-manifests/, templates/ including the crd-apply pre-upgrade hook, files/handover.list)
charts/gameplane-<name>/  add-on charts, one per optional feature: dns, sftp, mcp-server, audit-syslog-bridge, telemetry-receiver, monitoring, node-diagnostics (docs/addons.md)
charts/gameplane-lib/     library chart the add-ons vendor; never published
deploy/kind/         local Kind scripts
test/e2e/            Kind E2E suite (//go:build e2e)
docs/                architecture, security, modules; layout.md (target folder shape per module); archive/ (read-only old designs)
design.fig           canonical dashboard design (OpenPencil/Figma); per-screen export in assets/design-export/
signing/             cosign public keys, dated legacy key + cross-signature (image + module)
.devcontainer/       dev container profiles, generated by hack/gen-devcontainers.py from versions.toml, profiles.toml, devcontainer-lock.json (full profile's feature lock), setup.sh (shared setup script, copied into the submodule copies) and each folder's system-deps.toml
go.work              links all 17 Go modules (incl. test/e2e)
Makefile             canonical task runner
```

After cloning: `git submodule update --init modules` (required for `make dev-up`) and `hack/submodules.sh init` (the split component submodules mcp-server, audit-syslog-bridge, tunnel, capture-sidecar, sftp, dns; `make images`/`make dev-up` also init them on demand); add `git submodule update --init website` only when working on the website.

## Commands (via Makefile; compile checks excepted, see rule 8)

- **Dev:** `make dev-up` (Kind + OCI registry :5001 + Helm), `make web-dev` (Vite, proxies in-cluster API), `make dev-load` (load built images; run `make images` first), `make dev-install` (Helm upgrade), `make dev-down`.
- **Build:** `make build` (all Go + web), `make build-go` (16 modules in GO_MODULES, all but test/e2e), `make build-web` (`npm ci && npm run build`), `make images`.
- **Codegen:** `make generate` (deepcopy), `make manifests` (CRD/RBAC YAML, synced to `charts/gameplane/charts/gameplane-crds/crds/` and `charts/gameplane/crd-manifests/`), `make modules-push`, `make tidy`.
- **Dev containers:** `make devcontainers` (regenerate every profile and the `website/` and `modules/` copies after editing `.devcontainer/versions.toml`, `.devcontainer/profiles.toml`, `.devcontainer/devcontainer-lock.json`, `.devcontainer/setup.sh` or a `system-deps.toml`), `make check-devcontainers` (drift check). Profile table: `docs/contributing.md`.
- **Tests (CI only — never run locally, see Rule 8):** `make test`, `make test-integration` (envtest operator+api), `make test-e2e` (~10–20 min), `make test-e2e-bucket BUCKET=(operator|api-auth|api-roles|api-rbac|api-agent|api-mods|ratelimit|bot-fast|bot-heavy|multicluster|upgrade|postgres-availability|postgres-pitr|postgres-upgrade|postgres-ha|telemetry|capture-overhead|optional-components|restricted-workloads|wake-hostport|network-isolation|management-placement|backup-preparation|backup-archives|monitoring|recovery|standalone|sftp|themes|dns|addons|bundled-db|bundled-db-single|internal-tls)`.
- **E2E conventions:** register new tests in `test/e2e/buckets.sh`; `t.Parallel()` + unique names; guard shared resources (`ociPushMu` for module pushes, `ensureResticRepo(t)` for shared backup repos). Rate limits per cluster: IP burst 10 (5/min), user burst 6 (3/min) — cap an API bucket at ~7 admin logins.
- **Lint:** `make lint` runs `check-doc-versions`, `check-links`, `check-features-sync`, `check-specs`, `check-telemetry-catalog`, `check-i18n`, `check-dev-load-images`, `check-coverage-gaps`, `check-devcontainers`, `check-chart-size`, `check-old-chart-settings`, `check-internal-tls`, `test-up-registry`, `lint-go` and `lint-web`.

**Coverage minimums:** netguard 91, gameaction 91, gameproto 90, gameversion 90, addon 90, pki 90, telemetryschema 90, themepkg 90, bundlefetch 90, i18n 90, gp-module 80, operator 72, api 80, agent 90; telemetry-receiver, sentinel 70; web 92 lines / 76 functions / 82 branches / 92 statements.

## Core rules

1. **Design-first UI:** dashboard changes are designed in `design.fig` before React code, website changes in `website/website.fig`, telemetry dashboard changes in `telemetry-receiver/telemetry-dashboard.fig` (OpenPencil: the desktop app or its MCP server `openpencil-mcp`, or headless `openpencil eval -w`/`tool call` from the [ValgulNecron/open-pencil](https://github.com/ValgulNecron/open-pencil) `master` build; Figma also opens them). After every design change run `hack/design/fig-export.ts` (see its header; it renders only changed screens, `--all` renders every one) and commit the regenerated export with the change (on same-repository PRs the `design export` workflow commits what is missing for `design.fig` and `telemetry-dashboard.fig`): `assets/design-export/{fig,json,screenshots}/` with `screens.json` and `parts.json`, `telemetry-receiver/design-export/`, or `website/website-export/`.
2. **Never hand-edit design files:** `.fig` is binary; no edit/delete/`Read`/`Grep`/`cat`/`sed` on it. Change it only through OpenPencil (app, MCP or CLI) or Figma. Read the design through the export's JSON and screenshots; inspect `.fig` diffs only via `git diff --stat`.
3. **Login privacy:** `/login` and unauthenticated views never expose cluster names, versions, server counts, or account-existence errors — generic messages ("invalid credentials").
4. **Fix, don't silence:** no `//nolint`, `eslint-disable`, or loosened configs. Allowed: `_test.go` exempt from `errcheck`/`gosec`/`unparam`; `operator/internal/controller/` exempt from revive `exported:`.
5. **TypeScript:** strict; no unjustified `any` (explain in a comment if unavoidable); every promise `await`ed or `void`-prefixed.
6. **Go errors:** wrap with `%w`.
7. **CRD sync:** after editing `operator/api/v1alpha1/*_types.go` run `make generate && make manifests`; commit deepcopy, `operator/config/{crd,rbac}/*.yaml`, `charts/gameplane/charts/gameplane-crds/crds/*.yaml`, and `charts/gameplane/crd-manifests/*.yaml` in the same changeset.
8. **Verification:** locally only compile checks (`go build ./...`, `npx tsc --noEmit`); never test/lint suites (`make test|lint|cover`, `go test`, `npm test`, envtest, E2E). Push a feature branch; CI is the sole verification authority.
9. **Kubernetes primitives first** (StatefulSet, Service, PVC, Job, ConfigMap, Secret, CRDs) before custom abstractions.
10. **Operator authority:** business logic lives in reconcilers (`operator/internal/controller/`); the API is a UX gateway and never bypasses reconciliation.
11. **Commits:** commit each completed logical unit (`feat:`/`fix:`/`chore:`…), signed (`git commit -s`); never amend pushed commits or use `--no-verify`; keep trailers `Co-Authored-By: <current model>`.
12. **Branches:** one per unit of work; delete remote + local branch right after merge. `master` is protected by ruleset `18692396` ("protect main"): 1 human approval, no self-approval, no direct pushes, approvals dismissed on push — agents cannot merge PRs. Check: `gh api repos/GameplanePanel/Gameplane/rules/branches/master`.
13. **Multi-agent delegation:** main loop orchestrates/reviews; implementation goes through `Workflow` scripts (`parallel()`/`pipeline()`).
    - Start at `haiku`; escalate only on functional failure `haiku` → `sonnet` → `opus` → `fable`. `fable` needs explicit human permission.
    - Set `model:` on every `agent()` call (default is session Opus); check with `grep -c "model:"`.
    - Review one tier up (haiku→sonnet, sonnet→opus, opus→fable); fixes go to small agents in a new workflow.
    - Review diffs, not items: one reviewer per batch checks `git diff` against the brief (facts are verified once, in the brief) — never one reviewer per page/file.
    - Scripts over fan-out: rule-shaped changes (token swaps, version strings, frontmatter, renames) are a deterministic script run by one agent, not many agents.
    - UI changes: browser smoke test via Chrome MCP at `sonnet`, parallel with reviews.
14. **PR labels (REST only — `gh pr edit` is broken by the Projects-classic deprecation):** ≥1 `type:` (`feature|fix|refactor|test|ci|chore|docs|security`) and ≥1 `area:` (`operator|api|agent|web|modules|chart|e2e|specs|shared|optional-components`); `breaking` when applicable.
    ```sh
    gh api -X POST repos/GameplanePanel/Gameplane/issues/<pr>/labels -f "labels[]=type: fix" -f "labels[]=area: api"
    gh api -X PATCH repos/GameplanePanel/Gameplane/pulls/<pr> --input <payload_with_body.json>
    ```
15. **Specs:** a feature's spec is its whole `specs/<feature>/` folder (`data-model.md`, `contracts/`, `OPEN-DECISIONS.md`, …) — check it for explicit exemptions before flagging violations. Mark obsolete tasks withdrawn in `tasks.md` with citations; never delete them. Design docs have two homes only: a change → `specs/NNN-<slug>/`; how a module works today → `<module>/specs.md`; old designs are read-only in `docs/archive/`.
16. **Archival:** once every task is complete/withdrawn and the PR is merged into `master`, `git mv specs/<NNN>-<slug> specs/done_<NNN>-<slug>` and update in-repo references in the same commit.
17. **Mechanical design waves** (token re-skins): scripted, blind updates at `haiku`. Precompute change lists with `grep`/`jq` on `assets/design-export/json/<id>.json` (IDs map to `design.fig` through `screens.json` and each layer's `id`); apply them in one `openpencil eval -w` script (Figma plugin API) rather than node-by-node edits. Verify by screenshot comparison (re-run `hack/design/fig-export.ts` and diff against the committed PNGs), not JSON dumps.
18. **Scout once, brief many:** one scout reads code/docs/failures and writes a factual brief (exact `file:line`, before/after code, justification). Fix agents get only the brief and edit blind at `haiku` — never tell them to re-read files, test suites, or `CLAUDE.md` and `AGENTS.md`. Reviewers check git diffs against the brief.
19. **Changelog entries:** every PR with a change users, operators or module authors will notice (feature, setting/Helm value/CRD field/API route, behaviour change, upgrade step, user-visible or security fix, module changes in a `modules` pointer bump) adds one file `changelog/unreleased/<PR number>-<slug>.md` in the same PR, per `changelog/unreleased/README.md`. Never edit `CHANGELOG.md` directly (one file per PR avoids merge conflicts); the maintainer folds the folder into `CHANGELOG.md` at release. Breaking changes start the title with `Breaking:`. Skip refactors, tests, CI-only, specs and no-behaviour docs.

## Architecture

| Component | Stack | Role |
|---|---|---|
| netguard | Go | dial-time SSRF prevention: `IsAllowed` (operator/API module sources and sinks, agent loopback RCON), `IsPublic` (agent mod downloads, API Steam resolver) |
| gameaction | Go | validates console input against schemas; escapes injection |
| gameproto | Go | Minecraft/Terraria wire parser for connection filtering |
| telemetryschema | Go | stdlib-only shared telemetry report contract: types, strict decode, official module catalog, report signing (api, telemetry-receiver) |
| gameversion | Go | stdlib-only custom game version resolver (spec 050): pattern, loader and image range checks, entry ID and mod volume key (operator, api, gp-module) |
| addon | Go | stdlib-only add-on presence records (spec 058): the seven add-on names, record keys, decoder, version states and the reader of mounted records (api, operator) |
| pki | Go | internal certificates (spec 057): certificate identities, issuer loop, mTLS configurations that check the caller in the handshake; only `kubestore` imports Kubernetes (operator, api) |
| themepkg | Go | shared theme package validator: strict `theme.yaml` decode, 14 tokens + contrast, the custom CSS sanitizer, preview and size limits (api, gp-module) |
| bundlefetch | Go | shared bundle fetching: OCI client, cosign verifier core, git/HTTP/local/OCI sources, no Kubernetes imports (operator, api) |
| i18n | Go | shared language packs (`go:embed`), ICU MessageFormat subset, pack validator, `i18n-check` CI tool (api, web, operator, gp-module) |
| gp-module | Go | module CLI: scaffold, offline validate, dry-run preview, OCI package |
| operator | Go, controller-runtime | authoritative reconciler for 12 CRDs (`GameServer`, `GameTemplate`, `BackupExport`, …) |
| api | Go, chi | REST/WS UX gateway; PostgreSQL (default for new installs) or SQLite |
| agent | Go | pod sidecar: console (RCON), files, logs, heartbeats |
| audit-syslog-bridge | Go (submodule GameplanePanel/audit-syslog-bridge) | webhook audit events → RFC 5424 syslog |
| telemetry-receiver | Go | opt-in anonymous usage stats |
| sentinel | Go | holds ports while asleep, wakes pods on connect |
| capture-sidecar | Go (submodule GameplanePanel/capture-sidecar) | ephemeral BPF packet capture |
| mcp-server | Go (submodule GameplanePanel/mcp) | read-only MCP daemon (stdio) for cluster debugging |
| sftp | Go (submodule GameplanePanel/sftp) | optional SFTP endpoint for game server files, through the API (spec 040) |
| dns | Go (submodule GameplanePanel/dns) | optional DNS hub and per-provider record managers (spec 046) |
| tunnel | Go (submodule GameplanePanel/tunnel) | relay client supervisor: frp, Tailscale, playit |
| web | React 19, Vite, TS | dashboard (TanStack Router/Query, Tailwind, HeroUI v3) |
| modules/ | OCI / oras | game templates (Minecraft, Terraria, Valheim, …) |

## Common workflows

- **CRD field:** edit `operator/api/v1alpha1/<kind>_types.go` → `make generate && make manifests` → reconciler `operator/internal/controller/<kind>_controller.go` → mirror in `web/src/types.ts` + affected `web/src/routes/` → envtest `<kind>_envtest_test.go`.
- **API route:** handler in `api/internal/handlers/` → mount in `api/cmd/main.go` with RBAC middleware (`api/internal/rbac/`) → `api/internal/handlers/<name>_envtest_test.go` → client method in `web/src/lib/api.ts`.
- **Dashboard screen:** design in `design.fig` + `hack/design/fig-export.ts` export to `assets/design-export/` → `web/src/routes/<name>.tsx`, register in `web/src/router/tree.tsx` → data via `web/src/lib/api.ts` + TanStack Query → `web/src/routes/<name>.test.tsx`.
- **Game module:** edit `modules/<name>/` (`module.yaml`, `template.yaml`, `README.md`) → `make modules-push` → commit in `GameplanePanel/module` → `git add modules` + commit pointer bump in root.
- **Optional feature = add-on chart:** never an on/off block in `charts/gameplane`. New chart `charts/gameplane-<name>/` on `charts/gameplane-lib` (release name = chart name, presence record, `ci/lint-values.yaml`) → name in `addon/` → API and operator follow the mounted record at run time → `charts/tests/check_addon_<name>.py` → e2e in the `addons` bucket → row in `docs/addons.md`. Rules: `specs/058-split-helm-chart/contracts/charts.md`; sizes: `hack/check-chart-size.sh`.
- **Website:** design in `website/website.fig` + `hack/design/fig-export.ts` export to `website/website-export/` → change `website/` per its own CLAUDE.md and AGENTS.md → commit/push/PR in `GameplanePanel/website` (default branch `master`) → `git add website` + commit pointer bump in root.
- **Split component** (`mcp-server/`, `audit-syslog-bridge/`, `tunnel/`, `capture-sidecar/`, `sftp/`, `dns/`): change it per that repo's own docs → commit/push/PR in `GameplanePanel/<repo>` (`mcp` for mcp-server; default branch `master`; CI there is the shared `.github/workflows/go-component.yaml`) → after it merges, `git -C <path> fetch origin master && git -C <path> checkout <merged sha on master>` → `git add <path>` + commit pointer bump in root. A new split = one `.gitmodules` entry with `component = true` plus the path filters `hack/submodules.sh check` asks for.
- **DB migration:** new sequential `api/internal/db/migrations/common/<NNN>_<name>.sql` (013 onward) — portable SQL both SQLite and PostgreSQL run unchanged (no `datetime('now')`/`strftime`, `AUTOINCREMENT`, `INSERT OR …`, `COLLATE NOCASE`; bind timestamps from Go). `migrations/sqlite/` and `migrations/postgres/` hold the frozen per-dialect 001–012 sets; see `api/internal/db/migrations/README.md`. Append-only, applied on API startup.

## Reference docs

- `docs/agent-architecture.md` — read before editing code; maps tasks/features to docs (use instead of repo-wide greps).
- `docs/architecture.md`, `docs/security.md` (threat model); `docs/module-authoring.md`; [`GameplanePanel/mcp` README](https://github.com/GameplanePanel/mcp/blob/master/README.md); [`GameplanePanel/audit-syslog-bridge` README](https://github.com/GameplanePanel/audit-syslog-bridge/blob/master/README.md).
- Configs: `.golangci.yml`, `web/eslint.config.js`, `web/.oxlintrc.json`, `.editorconfig`.
