# gp-module — Specification

**Status:** Active Development  
**Module / command:** `github.com/GameplanePanel/gameplane/gp-module`  
**Dependencies:** `gopkg.in/yaml.v3`, `k8s.io/apimachinery`, in-repo `i18n`, `themepkg`, `gameversion` and `modulenotes` (Go 1.27+)

## Purpose

`gp-module` is the unified developer toolkit for authoring, validating, previewing, and packaging Gameplane game modules. It provides:
1. **Scaffolding (`init`)**: Interactive and non-interactive generation of schema-compliant module directories across `steamcmd`, `java`, and `generic` archetypes with DNS-1123 validation.
2. **Offline Validation (`validate`)**: Static offline checking of `module.yaml` metadata, CRD schemas, image digest pinning, canonical categories, port bounds/collisions, and configuration rules with exact source line-number diagnostics via `yaml.v3`.
3. **Dry-Run Preview (`preview`)**: Simulation of runtime server creation from `template.yaml`, evaluating dynamic memory limits (`autoFromMemoryLimit`) and environment variable precedence using native Kubernetes resource types.
4. **OCI Packaging (`package`)**: Asset size sanity checking (icon $\le$ 512 KiB, bundle $\le$ 1 MiB) and automated bundle export via ORAS or local `.tar.gz` archive. A `locales/<tag>.json` translation file becomes one extra OCI layer (media type `application/vnd.gameplane.module.locale.v1+json`, title `locales/<tag>.json`); the English reference `locales/en.json` is not shipped. The local `.tar.gz` export carries `locales/<tag>.json` at the same relative path (`en.json` excluded), so it also works as an HTTP or upload source. Like the OCI push, it ships only `module.yaml`, `template.yaml`, `README.md`, `icon.png` (when present) and the locales; other files in the module directory (dotfiles, notes, earlier bundles) are left out.
5. **Translations (`i18n extract`, `i18n stamp`, and `validate`)**: `gp-module i18n extract [MODULE_PATH] [--output <file>]` derives the translatable message ids from `module.yaml` and `template.yaml` (shared `i18n/modlocale` package, also used by the operator) and writes the English reference with translator descriptions to `locales/en.json`. `validate` checks every `locales/<tag>.json` against the derived ids and reports rule `locale-invalid` for bad tags, malformed files, unknown ids and placeholder or markup mismatches. Each id derived from `module.yaml` and `template.yaml` that fails `modlocale.ValidID` (for example a config key with a space) is reported as an `ERROR` with rule `locale-id-invalid`, whether or not a `locales/` directory exists. `gp-module i18n stamp [MODULE_PATH]` records a source hash (as in app packs) for translated entries that lack one in `locales/.review.json` (`tag → id → hash`), and moves any inline `sourceHash` out of `locales/<tag>.json`; when the English text later changes, `validate` reports a `WARN` with rule `locale-needs-review` (it does not fail validation).
6. **Theme packages (`theme`)**: `gp-module theme init|from-export|validate|preview|package` for spec 043 themes (colors plus a sanitized CSS overlay). Every rule is the shared `themepkg` module's, so the CLI accepts exactly what the panel accepts. See the `Theme packages` section below and [`docs/themes.md`](../docs/themes.md).

## Responsibilities

- Generate valid `module.yaml`, `template.yaml`, `README.md`, `changelog.yaml` (a first note for 1.0.0) and `icon.png` from archetype definitions.
- Enforce Kubernetes DNS-1123 label naming standards: 1–63 characters, matching `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`.
- Perform static preflight checks completely offline without network or cluster connectivity.
- Parse YAML AST to report exact file and line numbers for all diagnostic findings.
- Replicate Gameplane operator runtime logic for memory percentage calculations:
  $$\text{mib} = \lfloor \text{bytes} \times \text{percent} / 100 / (1024 \times 1024) \rfloor \implies \text{"<mib>M"}$$
- Export valid OCI artifact bundles matching Gameplane's canonical media types and annotations.
- Provide Go library functions under `pkg/` (backed by `internal/`) reusable by `api/` for web dashboard integration. The operator also uses `pkg/serveraccess` and `pkg/validator`, and the agent `pkg/serveraccess`.
- Check the template's `spec.security` offline. `validateSecurityRisky` and `validateSecurityOwnershipCheck` in `internal/validator/rules.go` run from `validator.go` next to `validateConfigSchemaRules`. A `risky` member must be one of `runAsUser`, `runAsGroup`, `fsGroup` or `volumeOwnershipCheck` (error otherwise), a `risky` reason may be at most 200 characters (`maxSecurityRiskReasonLength`, error), and `volumeOwnershipCheck` without `fsGroup` is a warning. All three report under `RuleTemplateSchemaViolation`.
- Show the resolved security defaults, the ownership policy and the risky settings with their reasons in `preview` output. `internal/preview/security.go` (`buildSecurityPreview`) builds the block; `Result.Security` in `internal/preview/preview.go` carries it and `FormatHuman` prints it. With `fsGroup` set and no policy, the resolved ownership policy is `OnlyWhenWrong` (built-in default); a policy without `fsGroup` is flagged as having no effect.

- Check the template's `spec.customVersion` (spec 050) offline: `validateCustomVersion` in `internal/validator/custom_version.go` runs the shared `gameversion.CheckRule` (anchored, portable pattern; unique loaders; increasing bounds with an open last range) under `custom-version-invalid` (error), requires every custom version image to be pinned by digest (`image-unpinned`, error), and warns under `custom-version-loader-unknown` about a loader that no `spec.versions` entry and no `capabilities.mods.loaders` key names. The shared `VersionEnvironmentAllowed` check rejects a `versionEnv` that also controls a password, provider credential, mod ID list or modpack. The resolver enforces the CRD limits on loader IDs, environment variable names and typed versions.

- Check `changelog.yaml` (spec 059): `validateChangelog` in `internal/validator/changelog.go` runs the shared `modulenotes.Parse`. A damaged file is `changelog-invalid` (error, with the line), so is a list that is not newest first; no file or no note for the current version is `release-note-missing` (warning). `package` ships the file in the archive and as an OCI layer (`application/vnd.gameplane.module.changelog.v1+yaml`).

## Non-goals / boundaries

- Does not manage live Kubernetes clusters or CRD reconciliation (owned by `operator/`).
- Does not reverse engineer closed-source game wire protocols or network payloads (owned by game authors).
- Does not generate custom graphic art for icons (creates placeholder PNG only).
- Does not distribute proprietary game server binaries.

## Directory & package layout

```text
gp-module/
├── cmd/
│   └── gp-module/
│       ├── main.go               # Root CLI entrypoint and subcommand routing
│       ├── init.go               # 'init' command flags and interactive prompts
│       ├── validate.go           # 'validate' command flags and reporting
│       ├── preview.go            # 'preview' command flags and formatting
│       ├── package.go            # 'package' command flags and packaging
│       ├── i18n.go               # 'i18n extract' and 'i18n stamp' commands
│       └── theme.go              # 'theme' command group (spec 043)
├── pkg/                          # Public Go API exported to api/ and other modules
│   ├── archetypes/               # Archetypes and icon helpers
│   ├── packager/                 # Archive creation and size limits
│   ├── preview/                  # Runtime simulation and auto memory
│   ├── scaffold/                 # File generation from archetypes
│   ├── serveraccess/             # Server permission catalog, classification and selectors (spec 039)
│   └── validator/                # Validation and finding reports
├── internal/
│   ├── archetypes/
│   │   ├── archetypes.go         # Archetype definitions (steamcmd, java, generic) and placeholder icon generator
│   │   └── archetypes_test.go    # Archetype unit tests
│   ├── common/
│   │   ├── validation.go         # DNS-1123 validation and naming helpers
│   │   └── yaml_ast.go           # YAML AST line-number locator utilities
│   ├── scaffold/
│   │   ├── scaffold.go           # Scaffolding engine and directory builder
│   │   └── scaffold_test.go      # Scaffolding unit tests
│   ├── validator/
│   │   ├── validator.go          # Core offline validator orchestrator
│   │   ├── rules.go              # Lint rules implementation
│   │   ├── schema.go             # Schema conformance verification
│   │   ├── custom_version.go     # spec.customVersion checks (spec 050)
│   │   ├── srv.go                # spec.srv checks (spec 046)
│   │   ├── server_access.go      # server access declarations (spec 039)
│   │   ├── report.go             # Diagnostic formatter and JSON reporter
│   │   ├── changelog.go          # changelog.yaml checks (spec 059)
│   │   ├── locales.go            # locales/<tag>.json validation (rule locale-invalid)
│   │   └── validator_test.go     # Validator unit tests
│   ├── i18n/
│   │   ├── ids.go                # Extract: derive and write the English reference pack
│   │   └── stamp.go              # Stamp: record source hashes in locales/.review.json
│   ├── preview/
│   │   ├── preview.go            # Manifest simulator and env merger
│   │   ├── memory.go             # autoFromMemoryLimit calculator
│   │   ├── security.go           # Security preview: resolved defaults, ownership policy, risky settings
│   │   └── preview_test.go       # Preview unit tests
│   ├── theme/                    # Theme packages (spec 043)
│   │   ├── presets.go            # Built-in pink and legacy token sets
│   │   ├── scaffold.go           # 'theme init' and the theme.yaml writer
│   │   ├── fromexport.go         # 'theme from-export' (spec 016 export to package)
│   │   ├── validate.go           # Folder loader and validation report
│   │   ├── pack.go               # OCI layout writer and ORAS push
│   │   ├── preview.go            # Local sample page server
│   │   └── sample.html           # Embedded sample page
│   └── packager/
│       ├── packager.go           # OCI bundle packager, size checker and locale layers
│       └── packager_test.go      # Packager unit tests
├── go.mod                        # Go module declaration
├── specs.md                      # Architecture and boundaries specification
└── .testcoverage.yml             # 80% coverage threshold gate
```

- Check that `capabilities.players.query.port` is one of the template's declared UDP ports (`validatePlayerQuery`); the CRD bounds the port's range but can't see `spec.ports`, so a query aimed at a TCP port or an undeclared one is an `ERROR` (rule `template-schema-violation`) rather than a server that silently never reports a count.
- Check `spec.srv` (`validateSRV`, spec 046): each entry needs an RFC 6335 service name, protocol `tcp` or `udp`, and a named `spec.ports` entry that is advertised and uses the same protocol (TCP when the port declares none); the `service` and `protocol` pair must be unique, at most 8 entries, priority and weight 0 to 65535. These are the checks the operator repeats before it publishes an SRV record, so a bad declaration is an `ERROR` (rule `template-schema-violation`) at authoring time instead of a record that is silently never published.

## Server access declarations

`internal/validator/server_access.go` validates local identifiers and
references against the same [server action catalog](../specs/039-per-server-access/contracts/permission-catalog.md#gametemplate-roles)
used for dispatch. `ValidateAccessSpec` checks declarations on the effective
template. Missing or ambiguous targets, incompatible environment selectors,
managed file paths and excessive base grants produce schema findings.
`pkg/validator.EffectiveAccess` keeps independently valid permissions usable
during a partial rollout. Only a complete declaration is reviewable.

`pkg/serveraccess.TemplateCandidate` binds each definition to its effective
operation and implementation. It includes the applicable module provider
and storage policy for content and files, and marks environment aliases
that serve as provider credentials. The preview omits private inputs to
the digest. Loader display names can change without revoking a grant.
The panel owns approvals and Blocks. The CLI never publishes a grant.

The settings field names come from `pkg/serveraccess.StaticFields`. A
`settings.version` grant can select the game version or the server's
template update policy independently. The [selector table](../specs/039-per-server-access/contracts/permission-catalog.md#settings-and-module-selectors)
also distinguishes process stop and Pod shutdown timers, load balancer
selection, public DNS mappings and the frp trust bundle.

Use `ClassifyNamedCommand` for approval and dispatch. The original mappings
keep their existing hashes. A newly recognized gameplay verb binds its
transport and effects to the definition, so a previously unavailable
command needs fresh approval for delegation. The preview lists its
classification and unconditional prerequisites. See the [command grammar
and examples](../docs/module-authoring.md#actions).

`EffectiveTemplateAccess` includes `quickActions` only for a verified
installed Module with a reviewable declaration set. Each eligible action
without an explicit permission gets its own `quick:<actionId>` choice.
The colon separates these IDs from module declarations. An individual
approval binds the action, parameters, runtime and effects. Only a
separate assignment grants that choice. The operator tracks both
declared and optional definitions through changes and rollback.

For delegation, the exact `/kick`, `/ban` and `/unban` forms require
independent player permissions and views. The API checks them for
the grantor during delegation and the caller at dispatch. A delegated
kick or online ban also needs a verified live target. Metrics
and command sequences cannot stand in for moderation. Vintage Story's
`server-stats` mapping accepts only the argument-free `stats` command
over Source RCON. It also requires `players.count`. Only the anonymous
count reaches a delegated caller.

A user with full console access on that server may run installed
shortcuts and see the game's live replies, including native lists and
moderation without structured roster support. `ConsoleEffects` checks
known effects for Blocks. It never supplies a delegation mapping.
Primary panel admins can also use supported actions on installed
Modules without an interactive console.

Showing existing prerequisites and inferred transports preserves prior
approvals. Review changes to command IDs, implementations, parameters,
transport settings or authority before use. An approval of Vintage Story
stats from before the count check needs reapproval. Once a changed definition
has been observed, reverting the module cannot lift that UID's suspension.
Replace invalid aliases and disguised metric operations with supported
declarations before submitting them for review.

The API and agent use `pkg/serveraccess.FilePolicy.AllowsRename` for the
source, destination and any replacement. Moving a directory requires
coverage of both subtrees, including children that can appear during the
walk. The [move preview](../docs/sftp.md#preview-a-move) evaluates the
proposed effects. The agent checks the actual entries before committing.

`pkg/serveraccess.TemplatePasswords` maps schema keys and their effective
environment names to password, RCON and mod-provider credential inputs. A
file-only field has no environment alias. The panel and operator both use
these classifications. Missing or ambiguous bindings cannot declassify a
stored credential. `CredentialReserved` screens infrastructure names, types
and purpose labels before a Secret can supply a game. `ServerCredentialReserved`
keeps controller outputs separate from incoming references.

## Theme packages (`theme`)

- **Commands** (`cmd/gp-module/theme.go`, logic in `internal/theme/`): `init <name> [--dark] [--light] [--from-preset pink|legacy]` scaffolds `<name>/theme.yaml` and an empty `theme.css` and never overwrites an existing `theme.yaml`; `from-export <export.json> --name <name> [--version]` converts a spec 016 `gameplane-theme` v1 export, expanding custom colors with `themepkg.Derive` into the mode the derivation implies (dark for a dark surface) and copying `customCss` to `theme.css` only when the overlay is enabled; `validate [dir] [--json]` prints each failure with its rule id and line, and `lowContrast` as a warning; `preview <dir> [--port 8787] [--mode light|dark]` validates, then serves the embedded sample page on `127.0.0.1` until stopped; `package <dir> [--out <oci-layout-dir>] [--push <registry>]` validates, then writes an OCI image layout or pushes `<registry>/<name>:<version>` through ORAS with the Docker config credentials.
- **Exit codes**: 0 success, 1 validation or runtime failure, 2 usage error.
- **Validation is shared**: the CLI reads the folder into a `path -> bytes` map and calls `themepkg.Validate`; `package` and `preview` refuse a package with any problem. Symbolic links inside a package are refused.
- **Packaging contract**: artifact type `application/vnd.gameplane.theme.v1+json`, config `application/vnd.gameplane.theme.config.v1+json` (`{}`), one layer per file titled with its path, `theme.yaml` first, then `theme.css`, then the previews in sorted order, so the layout is reproducible.
- **Preview is local only**: it binds to loopback, renders the page and stylesheets in memory, and publishes nothing.
- **Contracts**: `specs/043-theme-marketplace/contracts/gp-module-theme-cli.md` and `contracts/theme-package.md`.

## Key Invariants

1. **Strictly Offline First.** Scaffolding, validation, and preview operations NEVER make outbound network calls or require a running Kubernetes cluster.
2. **Zero Code Duplication with Web UI.** Core scaffolding, validation, and preview engines are exported via `pkg/` as pure Go libraries directly imported by `api/internal/handlers/modules_builder.go`.
3. **Deterministic Memory Arithmetic.** Memory calculations derived from `autoFromMemoryLimit` use identical integer arithmetic and rounding to the Gameplane operator.
4. **Non-destructive Directory Creation.** Scaffolding refuses to overwrite an existing directory unless `--overwrite` is explicitly specified.
5. **Non-root Preset Defaults.** The `steamcmd` archetype renders a `spec.security` block (`runAsUser`, `runAsGroup` and `fsGroup` set to `1000`, the image's `steam` user), so a scaffolded template runs its game container as a non-root user. The block stays when the author supplies another image, and the generated README says to adjust it for that image.
6. **Themes Reuse the Shared Contract.** Theme commands never re-implement a theme rule. `themepkg` owns the schema, token, CSS, preview and size rules, and `gp-module` only reads, derives, writes and serves.
