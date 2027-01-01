# Agent Architecture Index

This document is the **first stop** for AI agents modifying or extending Gameplane. Instead of performing expensive repository-wide greps, use this index to find the component responsible for the feature you are working on, and read the documentation or resource at the path listed in the table (e.g., its corresponding `specs.md`).

## Core Backend Components

| Component | `specs.md` location | Primary Responsibilities |
| --- | --- | --- |
| **API Gateway** | `api/specs.md` | REST/WebSocket gateway, Auth (Local/OIDC), RBAC, DB interactions (SQLite/Postgres), Audit logging, Multi-cluster routing. **Edits to endpoints, auth, or roles go here.** |
| **Operator** | `operator/specs.md` | K8s Controller reconciling CRDs (GameServer, GameTemplate, Backup, Module, etc.). **Edits to Kubernetes resource management, CRD behavior, and K8s API integrations go here.** |
| **Agent Sidecar** | `agent/specs.md` | In-pod sidecar handling RCON, file ops, game server logs, and pod telemetry. **Edits to how the game is interacted with directly (console/files) go here.** |

## Security & Protection Components

| Component | `specs.md` location | Primary Responsibilities |
| --- | --- | --- |
| **Netguard** | `netguard/specs.md` | SSRF dial-guard preventing malicious outbound HTTP requests (e.g., stopping metadata server access during mod downloads). |
| **Gameaction** | `gameaction/specs.md` | Validates and sanitizes RCON inputs/admin commands before they hit the game server to prevent command injection. |
| **Gameproto** | `gameproto/specs.md` | Wire-protocol parsing (Minecraft/Terraria) to safely handle ping handshakes without corrupting game server connections. |
| **Addon** | `addon/specs.md` | Add-on presence records (spec 058): the seven add-on names, record keys, decoder, version states and the reader of mounted records, and the contract of runs from the panel (short form, request, result); shared by the API, the operator and the add-on installer (`operator/cmd/addon-installer`, `operator/internal/addoninstall`). |
| **Pki** | `pki/specs.md` | Internal certificates (spec 057): identities, the issuer loop with its Kubernetes and file stores, and mTLS configurations that check the caller; shared by operator and API. |
| **Gameversion** | `gameversion/specs.md` | Custom game version resolver (spec 050): checks a typed version against a template's `customVersion` rule, picks its image range and names its mod volume; shared by operator, API and gp-module. |

## Feature Add-ons & Sidecars

| Component | `specs.md` location | Primary Responsibilities |
| --- | --- | --- |
| **Capture Sidecar** | `capture-sidecar/specs.md` (submodule `GameplanePanel/capture-sidecar`) | Ephemeral network packet capture sidecar injected into game pods to capture traffic. |
| **Sentinel** | `sentinel/specs.md` | Wake-on-connect daemon holding ports for sleeping servers and waking them up upon player connection attempts. |
| **Tunnel** | `tunnel/specs.md` (submodule `GameplanePanel/tunnel`) | Relay client supervisor for integrating with external tunnels (frp, Tailscale, playit). |
| **Audit-Syslog-Bridge** | `audit-syslog-bridge/specs.md` (submodule `GameplanePanel/audit-syslog-bridge`) | Relay forwarding HTTP JSON audit events to external syslog servers. |
| **Telemetry-Receiver** | `telemetry-receiver/specs.md` | Ingests and processes anonymous usage telemetry from the API. |
| **Telemetryschema** | `telemetryschema/specs.md` | Shared telemetry report contract (types, enumerations, strict decode, official module catalog, report signing) used by the API and the telemetry-receiver. |
| **Themepkg** | `themepkg/specs.md` | Shared theme package validator (strict `theme.yaml` decode, the 14 tokens and contrast checks, the custom CSS sanitizer, preview and size limits) used by the API and `gp-module` (spec 043). |
| **Bundlefetch** | `bundlefetch/specs.md` | Shared OCI client, cosign verifier core and git/HTTP/local/OCI fetch code used by the operator's module sources and the API's theme sources; no Kubernetes imports (spec 043). |
| **MCP-Server** | `mcp-server/specs.md` (submodule `GameplanePanel/mcp`) | Read-only Model Context Protocol server exposing cluster state to AI tools. |
| **SFTP** | `sftp/specs.md` (submodule `GameplanePanel/sftp`) | Optional SFTP endpoint for game server files. Every login and file operation goes to the API as the signed-in user ([`docs/sftp.md`](sftp.md)). |
| **DNS** | `dns/specs.md` (submodule `GameplanePanel/dns`) | Optional DNS hub and per-provider record managers that publish server hostnames (spec 046, [`docs/dns.md`](dns.md)). |

## Shared Libraries & Tooling

| Component | `specs.md` location | Primary Responsibilities |
| --- | --- | --- |
| **i18n** | `i18n/specs.md` | Shared language packs (`go:embed`), the ICU MessageFormat subset, the pack validator and the `i18n-check` CI tool. Imported by the API, the operator and `gp-module`. |
| **gp-module** | `gp-module/specs.md` | Module authoring CLI: scaffold, offline validate, dry-run preview and OCI package. Its `pkg/` packages are imported by the API and `test/e2e`. |

## Frontend & Other

| Component | `specs.md` location | Primary Responsibilities |
| --- | --- | --- |
| **Web Dashboard** | `web/specs.md` | The React SPA frontend. |
| **Design Export** | `assets/design-export/MANIFEST.md` | Per-screen snapshot (standalone .fig, JSON, screenshot) of `design.fig`, the product's designed screens. |
| **Images** | `docs/img/` | Screenshot gallery for documentation and testing. |
| **Website** | `website/` (submodule) | Public marketing and documentation site. |
| **Modules** | `modules/<game>/specs.md` | OCI bundle templates for deploying specific games (e.g., Minecraft, Rust). |
| **Test e2e** | `test/e2e/specs.md` | E2E integration test suite covering operator and API flows. |

## Task to doc map

| Task | Read |
| --- | --- |
| Translations, language packs, localized server or module messages (i18n) | `docs/translating.md`, `specs/done_019-localization-language-packs/contracts/` (`pack-format.md`, `server-messages.md`, `i18n-api.md`, `module-locales.md`, `check-tool.md`), and the Internationalization section of `web/specs.md` |
| CI test selection: which jobs, packages and tests a PR runs (`hack/ci_scope.py`, `hack/check_changed_coverage.py`, `test/e2e/suite-components.json`, the `changes` job in `.github/workflows/ci.yaml`) | `docs/contributing.md` ("How CI picks tests"), `specs/done_023-change-based-test-selection/contracts/` (`ci-scope-cli.md`, `suite-components.md`, `changed-coverage.md`) |
| Add a CRD field | `operator/specs.md`, `AGENTS.md` (rule 7 and "Common workflows"), `docs/architecture.md` |
| Change modpacks (`operator/internal/controller/gameserver_modpack.go`, `api/internal/handlers/registry_modpack.go`, `web/src/routes/tabs/Modpacks.tsx`) | `docs/modpacks.md`, `docs/module-authoring.md` ("Modpacks") |
| Change custom game versions (`gameversion/`, `operator/internal/controller/gameserver_version.go`) | `docs/custom-game-versions.md`, `gameversion/specs.md` |
| Change idle sleep or shutdown time (`operator/internal/controller/gameserver_idle.go`, `web/src/routes/tabs/settings/Lifecycle.tsx`) | `docs/idle-sleep.md`, `docs/server-shutdown.md`, `docs/architecture.md` |
| Change network capture (`capture-sidecar/`, `operator/internal/controller/networkcapture_*.go`, `api/internal/handlers/capture*.go`) | `docs/network-capture.md`, `docs/security.md` ("Network Capture Security Exception") |
| Change per-server access, roles, permissions, Blocks or invitations (`api/internal/access/`, `api/internal/rbac/`) | `docs/security.md` ("Per-server access"), `api/specs.md`, `web/specs.md`, `specs/039-per-server-access/` |
| Add an API route | `api/specs.md`, `docs/security.md`, `web/specs.md` (client-side code in `web/src/lib/api.ts`) |
| Add or change a dashboard screen | `web/specs.md`, `docs/layout.md` (web app), `assets/design-export/MANIFEST.md`, `docs/contributing.md` ("Design first for UI changes") |
| Add or change a game module | `docs/module-authoring.md`, `modules/<game>/specs.md` (module repo) |
| Change the website | `website/AGENTS.md` (submodule) |
| Change a certificate between Gameplane's parts, a role or an allowed caller | `pki/specs.md`, `docs/certificates.md`, `docs/security.md` ("Between Gameplane's parts"), `specs/057-encrypt-internal-connections/contracts/allowed-callers.md` |
| Add a DB migration | `api/specs.md`, `api/internal/db/migrations/README.md` |
| Change CI or a workflow | `docs/contributing.md` ("CI and workflows", "How CI picks tests") |
| Server security overrides (run-as user or group, fsGroup, ownership check, root rule, per-cluster allow-root setting) | `docs/security.md` ("Server security overrides"), `docs/module-authoring.md` ("Security context"), `operator/specs.md`, `api/specs.md`, `operator/internal/controller/security_overrides.go`, `operator/internal/controller/security_settings.go`, `api/internal/handlers/security_overrides.go`, `api/internal/handlers/security_settings.go`, `web/src/components/SecurityAdvanced.tsx`, `web/src/components/clusters/SecuritySettingsPanel.tsx` |
| Change personal MCP tokens or the MCP read routes (`api/internal/auth/mcptokens.go`, `api/internal/handlers/mcp_tokens.go`, `api/internal/handlers/pods.go`, `web/src/routes/McpTokens.tsx`, the MCP tokens dialog in `web/src/routes/Users.tsx`) | `api/specs.md`, `web/specs.md`, `docs/security.md` ("mcp-server (optional)") |
| Change MCP server RBAC or namespace scope (`charts/gameplane-mcp-server/templates/mcp-server.yaml`, `charts/gameplane-mcp-server/tests/mcp-server-rbac.sh`) | `docs/security.md` ("mcp-server (optional)"), `mcp-server/specs.md` |
| Add or change an optional feature (`charts/gameplane-<name>/`, `charts/gameplane-lib/`, `addon/`, `charts/gameplane/files/handover.list`, `api/internal/handlers/addons.go`) | `docs/addons.md`, `addon/specs.md`, `specs/058-split-helm-chart/contracts/` |
| Change SFTP access (`sftp/`, `api/internal/auth/sftp*.go`, `api/internal/handlers/sftp*.go`, `charts/gameplane-sftp/`, the SFTP profile page and Clusters drawer) | `docs/sftp.md`, `sftp/specs.md`, `specs/done_040-sftp-access/` |
| Change DNS publishing (`operator/internal/controller/gameserver_dns.go`, `operator/api/v1alpha1/dns*_types.go`, the DNS hub and managers in `GameplanePanel/dns`, `charts/gameplane-dns/`) | `docs/dns.md`, `operator/specs.md` ("GameServer DNS record sets"), `specs/046-dns-record-managers/` |
| Decide where new code goes | `docs/layout.md` |

## How to use this index
1. Identify the domain of your task (e.g., "Add an auth provider").
2. Find the component handling this domain (e.g., "API Gateway").
3. Read the documentation or resource at the path listed in the table (e.g., `api/specs.md`) to understand its architecture, boundaries, and specific rules before modifying code.
4. Adding a file, package or screen? Check `docs/layout.md` for the target folder shape of that module.