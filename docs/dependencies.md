# Dependency report

This is a component-by-component inventory of Gameplane's third-party
dependencies and why each one is there. It covers all 16 Go modules that
share `go.work` (`netguard`, `gameaction`, `gameproto`, `gameversion`, `modulenotes`, `addon`, `telemetryschema`, `themepkg`,
`bundlefetch`, `i18n`, `operator`, `api`, `agent`, `telemetry-receiver` [optional], `sentinel` [optional],
`gp-module`, `test/e2e`), the split component submodules `mcp-server` [optional],
`audit-syslog-bridge` [optional], `tunnel` [optional], `capture-sidecar` [optional], `dns` [optional] and `sftp` [optional]
(each the `GameplanePanel/<repo>` submodule, which keeps its own `go.mod` outside `go.work`), the
`web/` npm package, and the build/CI toolchain that isn't a code dependency
but is invoked by `make`/GitHub Actions.

Only **direct** dependencies (the `require` block entries without
`// indirect` in each `go.mod`, and `dependencies`/`devDependencies` in
`web/package.json`) get individual justifications; indirect/transitive
dependencies are mentioned only where the tree itself is notable (e.g. the
`k8s.io/*` and `sigstore`/`cosign` trees pull in a large indirect closure).
Every "why" below was verified against real import/call sites — where a
dependency's purpose couldn't be pinned to a call site, that's stated
plainly rather than guessed.

**How to regenerate/verify this report:** `cat <module>/go.mod` for the
direct `require` block, then `grep -rn "<import path>" <module>/ --include="*.go"`
to find call sites (or `go mod why -m <path>` from inside the module). For
`web/`, check `web/package.json` against `grep -rln "<package>" web/src`.
Toolchain versions come from `Makefile`, `.github/workflows/*.yaml`, and
`.devcontainer/versions.toml` (dev container pins; `.devcontainer/setup.sh` installs them).

Versions below are the ones in each module's `go.mod` and in `web/package.json`.

## At a glance

| Component | Language | Direct deps | Why it exists |
|---|---|---|---|
| `netguard/` | Go | 0 (stdlib only) | Shared SSRF dial-guard used by the operator, API and agent |
| `gameaction/` | Go | 0 (stdlib only) | Shared console-injection guard + command-template renderer used by the agent and API |
| `gameproto/` | Go | 0 (stdlib only) | Shared Minecraft/Terraria handshake classifier used by sentinel |
| `gameversion/` | Go | 0 (stdlib only) | Shared custom game version resolver (spec 050) used by the operator, API and `gp-module` |
| `modulenotes/` | Go | 2 (`golang.org/x/mod`, `gopkg.in/yaml.v3`) | Shared reader of module changelogs (spec 059) used by the operator, API and `gp-module` |
| `addon/` | Go | 0 (stdlib only) | Shared add-on presence records (spec 058): names, keys, decoder, version states and the reader of mounted records, used by the API and the operator |
| `telemetryschema/` | Go | 0 (stdlib only) | Shared telemetry report contract (types, strict decoder, official module catalog, report signing) used by the API reporter and the telemetry receiver |
| `themepkg/` | Go | 1 (`gopkg.in/yaml.v3`) | Shared theme package validator (theme.yaml, tokens and contrast, custom CSS sanitizer, previews, size limits) used by the API and `gp-module` (spec 043) |
| `i18n/` | Go | 2 (`golang.org/x/text`, `gopkg.in/yaml.v3`) | Shared language packs, ICU message formatter, pack validator and `i18n-check` |
| `bundlefetch/` | Go | 12 (oras-go, image-spec, go-digest, x/mod, x/net, go-containerregistry, cosign, sigstore-go, go-git, go-billy, x/crypto, go-logr) | Shared OCI client, cosign verifier core and git/HTTP/local/OCI fetch code (no Kubernetes imports) used by the operator's module sources and the API's theme sources (spec 043) |
| `operator/` | Go | 16 | controller-runtime reconciler for 10 of the 12 CRDs (`operator/api/v1alpha1/*_types.go`; the DNS hub reconciles `DNSZone` and `DNSRecordSet`); module OCI pull/verify, git/OCI fetch, restic-backup scheduling |
| `api/` | Go | 27 | chi REST + WebSocket gateway: auth (local + OIDC), RBAC, K8s client, SQLite/Postgres persistence, notifications |
| `agent/` | Go | 8 | In-pod sidecar: RCON/WebRcon console, chi HTTP surface, heartbeat status patch, disk usage stats; SSH helper for sftp: backup repositories |
| `audit-syslog-bridge/` (submodule) | Go | 0 (stdlib only) | Standalone HTTP-JSON → syslog relay for the audit webhook sink |
| `telemetry-receiver/` | Go | 3 | Standalone collector for the API's usage telemetry (daily counts; extended reports add a random install ID and its public key; on by default for new installs; `api.telemetry.enabled=false` turns it off) |
| `sentinel/` | Go | 2 | Wake-on-connect listener holding ports for sleeping pods |
| `capture-sidecar/` (submodule) | Go | 3 | Ephemeral AF_PACKET packet capture sidecar with BPF filtering |
| `tunnel/` (submodule) | Go | 1 (`tailscale.com`) | Relay client supervisor for frp/Tailscale/playit |
| `gp-module/` | Go | 2 | Module authoring CLI: scaffold, offline validate, dry-run preview, OCI package |
| `mcp-server/` (submodule) | Go | 5 | Standalone, strictly read-only MCP server for AI-assisted cluster diagnostics |
| `test/e2e/` | Go | 14 | kind + Helm + real-component end-to-end suite |
| `dns/` (submodule) | Go | 11 | DNS hub and per-provider DNS record managers (spec 046) |
| `sftp/` (submodule) | Go | 3 | SFTP endpoint for game server files (spec 040) |
| `web/` | TypeScript/React | 26 runtime + 36 dev | Dashboard: routing, data fetching, UI primitives, console/file editors, tests |

## Shared Go modules

Each arrow is a direct Go `require` between `go.work` modules, which resolve to
sibling directories through a local `replace`. Modules with no arrow import no
sibling module.

```mermaid
flowchart LR
    API["api"] --> GA["gameaction"]
    API --> GPM["gp-module"]
    API --> I18N["i18n"]
    API --> NG["netguard"]
    API --> TS["telemetryschema"]
    API --> TP["themepkg"]
    API --> BF
    API --> GV["gameversion"]
    API --> MN["modulenotes"]
    AG["agent"] --> GA
    AG --> NG
    OP["operator"] --> I18N
    OP --> BF["bundlefetch"]
    OP --> GV
    OP --> MN
    GPM --> GV
    GPM --> MN
    GPM --> TP
    OP --> NG
    BF --> NG
    GPM --> I18N
    SE["sentinel"] --> GP["gameproto"]
    TR["telemetry-receiver"] --> TS
    E2E["test/e2e"] --> GP
    E2E --> GPM
    E2E --> TS
```

### netguard

`netguard/go.mod` has **no `require` block at all** — it imports only the
Go standard library (`context`, `errors`, `net`, `net/http`, `net/url`, `strings`,
`syscall`, `testing`, `time`). It is a dial-time SSRF guard: `IsAllowed` (permissive,
for admin-configured infrastructure) and `IsPublic` (strict, for user-supplied
targets) both work by inspecting the resolved IP in a `net.Dialer.Control`
hook, so no client library is needed — just `net` and `syscall` for the
dial-time hook itself.

**Callers and policies:**
- **Operator** (`operator/internal/modsrc/`, fetch code in `bundlefetch/source`): module-source HTTP/git fetches via `IsAllowed`; remote kubeconfigs (`operator/kubeconfig/loader.go`) via `IsAllowed` and https only.
- **API gateway** (`api/internal/notify/{notify,deliver}.go`, `api/internal/auth/oidc.go`, `api/internal/steam/resolver.go` and `api/internal/registry/registry.go`): admin-configured notification sinks and OIDC via `IsAllowed`; Steam name resolution and mod registries via `IsPublic`.
- **Agent** (`agent/internal/mods/mods.go` and `agent/internal/rcon/websocket.go`): user-supplied mod downloads via `IsPublic`; loopback WebSocket RCON via `IsAllowed`.

It is a local `replace` module (`replace github.com/GameplanePanel/gameplane/netguard => ../netguard` in every importer's `go.mod`), not a published module — each Dockerfile that builds an importer must `COPY netguard/` into the build context alongside the component's own source.

### gameversion

`gameversion/go.mod` has **no `require` block** — stdlib only (`regexp`,
`strconv`, `strings`, `crypto/sha256`). It resolves a typed game version
against a template's `spec.customVersion` rule (spec 050): pattern,
loader, image range, the entry ID and the mod volume key.

Imported by:
- `operator/internal/controller/gameserver_version.go` and
  `restore_upload.go` — running a custom version, the restore version warning.
- `api/internal/handlers/custom_version.go` and `registry*.go` — validating
  writes, the Mods filter and modpack custom targets.
- `gp-module/internal/validator/custom_version.go` — checking module templates.

Importers use a local `replace` module (`replace github.com/GameplanePanel/gameplane/gameversion => ../gameversion`); the same Dockerfile `COPY` requirement as netguard applies.

### modulenotes

`modulenotes/go.mod` requires two libraries: `gopkg.in/yaml.v3` for the strict
decode of a module's `changelog.yaml` with line numbers, and
`golang.org/x/mod/semver` to order versions. It answers which release notes lie
between two module versions and which of them are important (spec 059).

Imported by:
- `operator/internal/controller/`: storing notes, holding important updates.
- `api/internal/handlers/`: the update window and its confirmation.
- `gp-module/internal/{validator,scaffold}`: checking and creating the file.

Importers use a local `replace` module (`replace github.com/GameplanePanel/gameplane/modulenotes => ../modulenotes`); the same Dockerfile `COPY` requirement as netguard applies.

### gameaction

`gameaction/go.mod` also has **no `require` block** — stdlib only
(`fmt`, `strconv`, `strings`, `text/template`). It validates raw user
input against a module's declared action parameters (`Resolve`, rejecting
control characters and enforcing type/length/enum constraints — the
console-injection guard) and renders a `text/template`-based command
string from the sanitized params (`Compile`/`Render`).

Imported by:
- `agent/internal/actions/actions.go` — the RCON quick-action transport.
- `agent/internal/players/players.go` — also imports gameaction.
- `api/internal/ws/actions.go` — the stdin pod-attach quick-action transport.

Both importers call `Resolve` independently before rendering, since each
is its own trust boundary (per the package doc comment). Also a local
`replace` module; same Dockerfile `COPY` requirement as netguard.

### gameproto

`gameproto/go.mod` has **no `require` block at all** — it imports only the
Go standard library (`bufio`, `bytes`, `encoding/binary`, `encoding/json`,
`errors`, `fmt`, `io`, `sort`, `strconv`, `strings`). It is a wire-protocol parser that
classifies Minecraft (Java) and Terraria connection handshakes from the
first bytes off the wire, so a proxy can decide whether a connection is a
real client join before waking a sleeping pod.

Imported by:
- `sentinel/` — to hold a client's connection open while the sentinel wakes the target `GameServer`'s pod, replaying the buffered handshake once the pod is ready.

Also a local `replace` module (`replace github.com/GameplanePanel/gameplane/gameproto => ../gameproto` in `sentinel/go.mod`); same Dockerfile `COPY` requirement as netguard.

### telemetryschema

`telemetryschema/go.mod` has **no `require` block at all** — it imports only the
Go standard library (`bytes`, `crypto/ed25519`, `crypto/hkdf`, `crypto/rand`,
`crypto/sha256`, `embed`, `encoding/base64`, `encoding/hex`, `encoding/json`,
`errors`, `fmt`, `io`, `math`, `regexp`, `slices`, `sort`, `strings`, `time`). It
is the shared telemetry report contract: the basic and extended report types,
the fixed category enumerations and band functions, the strict decoder, the
embedded official-module catalog, and Ed25519 report signing.

Imported by (spec 022):
- `telemetry-receiver/` — to decode and validate reports (`Decode`) and to verify signatures (`Verify`).
- `api/` — to build, encode and sign the reporter's payload and the admin preview.

Both importers use a local `replace` module (`replace github.com/GameplanePanel/gameplane/telemetryschema => ../telemetryschema`); the same Dockerfile `COPY` requirement as netguard applies.

### themepkg

`themepkg/go.mod` requires one library, `gopkg.in/yaml.v3`, for the strict
`theme.yaml` decode (unknown keys refused, line numbers in problems); everything
else is the standard library. It is the theme package contract of spec 043: the
manifest schema, the 14 theme tokens, WCAG contrast checks and the token
derivation port, the custom CSS sanitizer (moved here from the API's spec 016
preferences handler), preview header checks and size limits.

Imported by (spec 043):
- `api/` — the custom CSS sanitizer for user preferences, theme indexing and installs.
- `gp-module/` — `gp-module theme validate`.

Importers use a local `replace` module (`replace github.com/GameplanePanel/gameplane/themepkg => ../themepkg`); the same Dockerfile `COPY` requirement as netguard applies.

### bundlefetch

`bundlefetch/go.mod` (spec 043) holds the shared fetch code that used to live
in `operator/internal/oci`, `operator/internal/verify` and
`operator/internal/modsrc`. Packages: `oci/` (OCI client and bundle format),
`verify/` (cosign verifier core), `source/` (git, HTTP archive, local directory
and OCI listing fetchers). It must not import Kubernetes packages, because the
API (including the standalone panel) uses it without a cluster. Its requires are
listed in the bundlefetch row above; the Kubernetes-facing parts (Secret-based
credentials, `ModuleSource` handling) stay in the operator.

Importers use a local `replace` module (`replace github.com/GameplanePanel/gameplane/bundlefetch => ../bundlefetch`) and also need `netguard` (replaced in `bundlefetch/go.mod`). The operator Dockerfile copies `bundlefetch/` after `netguard/`.

### i18n

`i18n/go.mod` requires `golang.org/x/text` v0.45.0 (language tags, in <!-- doc-versions: dependency -->
`catalog/` and `icu/`) and `gopkg.in/yaml.v3` v3.0.1 (`cmd/i18n-check`). <!-- doc-versions: dependency -->
The API, operator and `gp-module` import it.

## Services

### operator

controller-runtime operator reconciling GameServer, GameTemplate, Backup,
BackupSchedule, BackupExport, Restore, Module, ModuleSource, Cluster and NetworkCapture. Direct deps from
`operator/go.mod` (excluding the local `netguard` replace, covered above):

| Dependency | Version | Why | Status |
|---|---|---|---|
| `sigs.k8s.io/controller-runtime` | v0.25.3 | Core reconciler framework — every controller in `internal/controller/*` embeds `client.Client`; `cmd/main.go` builds the manager via `ctrl.NewManager` | direct-runtime | <!-- doc-versions: dependency -->
| `k8s.io/api` | v0.37.4 | Core/apps/batch typed API objects used across `api/v1alpha1/*_types.go` and controllers to build Pod/PVC/Job/Service/RBAC objects | direct-runtime | <!-- doc-versions: dependency -->
| `k8s.io/apimachinery` | v0.37.4 | `metav1.ObjectMeta`, `runtime.Scheme`, `types.NamespacedName`, etc. — pervasive across CRD types and controllers | direct-runtime | <!-- doc-versions: dependency -->
| `k8s.io/client-go` | v0.37.4 | `internal/controller/cluster_controller.go`, `gameserver_stop_attach.go` (pod exec/attach via `kubernetes.Clientset`), `cmd/main.go` scheme/clientset setup | direct-runtime | <!-- doc-versions: dependency -->
| `github.com/go-git/go-git/v5` | v5.19.5 | `internal/modsrc/git.go` — clones a ModuleSource's git repo/ref (HTTP or SSH) in-memory to discover module directories (the clone itself is `bundlefetch/source`) | direct-runtime |
| `github.com/go-git/go-billy/v5` | v5.9.2 | (now required via `bundlefetch`) `bundlefetch/source/git.go` — in-memory filesystem (`memfs`) backing the git clone above, avoiding disk writes for an admin-configured but externally-controlled fetch | indirect (via bundlefetch) |
| `golang.org/x/crypto` | v0.62.0 | `bundlefetch/source/git.go` (the operator itself imports it only in `internal/modsrc/git_test.go`) — SSH key/host-key handling for git-over-SSH ModuleSource cloning, alongside `go-git`'s SSH transport | **test-only** | <!-- doc-versions: dependency -->
| `github.com/google/go-containerregistry` | v0.22.1 | `internal/verify/verify.go` — `name` and `authn` types that match the pull credentials to the bundle being cosign-verified (the check itself is `bundlefetch/verify`) | direct-runtime | <!-- doc-versions: dependency -->
| `oras.land/oras-go/v2` | v2.7.1 | `bundlefetch/oci/client.go` — pulls Module OCI bundle artifacts from the registry (`registry/remote.Repository` + retry transport); the operator itself imports only its auth types (`internal/oci/auth.go`) | direct-runtime |
| `github.com/opencontainers/image-spec` | v1.1.1 | (now via `bundlefetch/oci/client.go`)  — `ocispec.Manifest`/`ocispec.Descriptor` types for parsing OCI manifests when pulling module bundles | indirect (via bundlefetch) |
| `github.com/sigstore/cosign/v3` | v3.1.7 | (now via `bundlefetch`) `bundlefetch/verify/verify.go` — `cosign.VerifyImageSignatures`/`CheckOpts` verify Module OCI bundle signatures, keyed (against `cosign.pub`) or keyless (Fulcio/Rekor) | indirect (via bundlefetch) |
| `github.com/sigstore/sigstore-go` | v1.4.2 | (now via `bundlefetch`) `bundlefetch/verify/verify.go`: `pkg/root` and `pkg/tuf` load the Sigstore trusted root for keyless cosign verification (replaces the old `sigstore/pkg/fulcioroots` path) | indirect (via bundlefetch) |
| `golang.org/x/mod` | v0.44.0 | `semver.Compare`/`semver.IsValid` in `internal/controller/semver.go`, `module_controller.go`, `bundlefetch/source/oci.go`, `bundlefetch/oci/client.go` — sorts/validates Module version tags | direct-runtime | <!-- doc-versions: dependency -->
| `sigs.k8s.io/yaml` | v1.6.0 | `internal/modsrc/bundle.go` parses `module.yaml`; `internal/controller/module_controller.go` parses the bundled `template.yaml` into JSON-tagged Go structs | direct-runtime |
| `github.com/robfig/cron/v3` | v3.0.1 | `internal/controller/backupschedule_controller.go` — parses a BackupSchedule's cron expression and computes the next run time | direct-runtime |
| `github.com/kubernetes-csi/external-snapshotter/client/v8` | v8.7.0 | `internal/controller/backup_volumesnapshot.go`/`backup_controller.go` — the CSI `VolumeSnapshot` types backing the volume-snapshot Backup/Restore strategy | direct-runtime |
| `github.com/prometheus/client_golang` | v1.25.0 | `internal/controller/metrics.go` — custom GameServer-phase and Backup Prometheus collectors registered with controller-runtime's metrics registry | direct-runtime |
| `github.com/go-logr/logr` | v1.4.4 | No non-test import found; only used in `internal/controller/helpers_envtest_test.go` (`logr.Discard()`). Runtime logging goes through controller-runtime's zap wrapper, which satisfies the `logr.Logger` interface without a direct import | **test-only** |
| `github.com/opencontainers/go-digest` | v1.0.0 | Only imported by `bundlefetch/oci/testregistry_test.go` (a fake OCI registry double for tests) | indirect (via bundlefetch) |
| `golang.org/x/sys` | v0.51.0 | Only `operator/kubeconfig/loader_linux_test.go` | **test-only** | <!-- doc-versions: dependency -->
| `k8s.io/utils` | v0.0.0-20260707023825-cf1189d6abe3 | `ptr` helpers across `internal/controller/` | direct-runtime | <!-- doc-versions: dependency -->

Also declared as a `tool` directive (Go 1.24+ syntax, not a runtime
dependency): `sigs.k8s.io/controller-tools/cmd/controller-gen` — invoked by
`make generate`/`make manifests` to regenerate `zz_generated.deepcopy.go`
and the CRD/RBAC YAML.

The indirect closure is unusually large (~150 entries) because
`sigstore/cosign` and `go-git` each pull in substantial trees of their own
(TUF, Rekor, PKCS11, credential helpers, etc.) — normal for those
libraries, not a sign of dependency sprawl in Gameplane's own code.

### api

chi-based REST + WebSocket gateway. Direct deps from `api/go.mod`
(excluding the local `netguard`/`gameaction` replaces, covered above):

| Dependency | Version | Why | Status |
|---|---|---|---|
| `github.com/go-chi/chi/v5` | v5.5.0 | `cmd/main.go` router setup and nearly every file under `internal/handlers/` and `internal/ws/` — the HTTP router/middleware stack for the whole REST surface | direct-runtime |
| `github.com/coder/websocket` | v1.8.17 | `internal/ws/attach.go`, `podlogs.go`, `dialer.go` — upgrades HTTP to WebSocket for exec/attach terminal streaming and pod-log tailing, and dials the outbound WS proxy path | direct-runtime |
| `github.com/coreos/go-oidc/v3` | v3.22.0 | `internal/auth/oidc.go` — `oidc.NewProvider` + `IDTokenVerifier` for OIDC discovery and ID-token verification in the login flow | direct-runtime |
| `golang.org/x/oauth2` | v0.38.0 | `internal/auth/oidc.go` — `oauth2.Config` drives the OIDC authorization-code exchange | direct-runtime | <!-- doc-versions: dependency -->
| `golang.org/x/crypto` | v0.62.0 | `internal/auth/password.go` — `argon2.IDKey` hashes/verifies local-login passwords (argon2id), plus a constant-time dummy-verify path to avoid a user-enumeration timing leak | direct-runtime | <!-- doc-versions: dependency -->
| `k8s.io/api`, `k8s.io/apimachinery`, `k8s.io/client-go` | v0.37.4 | `internal/kube/*.go` (client wrapper, kubeconfig loading, watches, exec streaming), `internal/handlers/*.go`, `internal/notify/sinks.go`, `internal/rbac/rbac.go` — reading/writing CRDs and core objects | direct-runtime | <!-- doc-versions: dependency -->
| `sigs.k8s.io/controller-runtime` | v0.25.3 | `cmd/main.go` — only `ctrl.GetConfig()` is used, to load the kubeconfig/in-cluster `*rest.Config` at startup; not the manager/reconciler machinery (that's the operator's job — see rule "the operator is authoritative"). `envtest.Environment` in `internal/handlers/suite_envtest_test.go` is test-only | direct-runtime (minimal) | <!-- doc-versions: dependency -->
| `sigs.k8s.io/yaml` | v1.6.0 | `internal/handlers/module_upload.go` — parses `module.yaml` metadata and `template.yaml` from uploaded module bundles | direct-runtime |
| `github.com/minio/minio-go/v7` | v7.4.1 | `internal/audit/s3.go` — S3-compatible client (`minio.New`, `PutObject`) backing the S3 audit-log sink | direct-runtime |
| `github.com/prometheus/client_golang` | v1.25.0 | `cmd/metrics.go` (`promhttp` handler at `/metrics` on the separate metrics listener); `promauto` counters in `internal/notify/notify.go`, `internal/audit/s3.go`, `internal/audit/audit.go` | direct-runtime |
| `modernc.org/sqlite` | v1.64.0 | `internal/db/db.go` — blank-imported to register the `"sqlite"` `database/sql` driver, the default persistence backend | direct-runtime |
| `github.com/jackc/pgx/v5` | v5.14.1 | `internal/db/db_postgres.go` (behind `//go:build postgres`) — wraps the `pgx/v5/stdlib` connector (rebinding `?` placeholders to `$n`) when built with `-tags postgres`; the alternative persistence backend | direct-runtime (opt-in build tag) |
| `golang.org/x/mod` | v0.44.0 | `internal/handlers/semver.go` — `semver.Compare` orders module versions for the version-switch/update-detection UI | direct-runtime | <!-- doc-versions: dependency -->
| `golang.org/x/sync` | v0.25.0 | `internal/registry/registry.go` — `singleflight.Group` collapses concurrent DB + live-Secret registry-credential lookups into one in-flight call | direct-runtime | <!-- doc-versions: dependency -->
| `github.com/go-jose/go-jose/v4` | v4.1.9 | No non-test import found; used only in `internal/auth/oidc_issuer_test.go`/`oidc_more_test.go` to build fake JWKS/signed JWTs for testing the OIDC verifier | **test-only** |
| `github.com/prometheus/client_model` | v0.6.3 | No non-test import found; used in `internal/audit/audit_webhook_test.go`/`s3_test.go` (`dto "prometheus/client_model/go"`) to assert counter values in tests | **test-only** | <!-- doc-versions: dependency -->
| `github.com/go-git/go-git/v5` | v5.19.5 | `internal/themes/credentials.go` — auth for git theme sources | direct-runtime |
| `github.com/google/go-containerregistry` | v0.22.1 | `internal/themes/indexer.go` — registry auth types for OCI theme sources | direct-runtime | <!-- doc-versions: dependency -->
| `oras.land/oras-go/v2` | v2.7.1 | `internal/themes/credentials.go` — registry credentials for OCI theme sources | direct-runtime |
| `golang.org/x/sys` | v0.51.0 | `internal/controlplane/key_file_unix.go` and related — safe handling of the standalone panel's key file | direct-runtime | <!-- doc-versions: dependency -->
| `golang.org/x/text` | v0.45.0 | `internal/notify/language.go`, `internal/messages/`, `internal/handlers/modules_locales.go` — language tags | direct-runtime | <!-- doc-versions: dependency -->
| `k8s.io/streaming` | v0.37.4 | `internal/kube/remote_spdy.go` — SPDY streaming to remote clusters | direct-runtime | <!-- doc-versions: dependency -->
| `github.com/robfig/cron/v3` | v3.0.1 | `internal/handlers/inline_policy.go`: validates a backup policy's cron expression | direct-runtime |
| `golang.org/x/net` | v0.65.0 | `internal/handlers/sftp_endpoint.go`: `idna` checks of the SFTP endpoint host name | direct-runtime | <!-- doc-versions: dependency -->
| `sigs.k8s.io/json` | v0.0.0-20250730193827-2d320260d730 | `internal/handlers/{resources,server_settings,setting_validation}.go`: strict JSON decoding that refuses duplicate fields | direct-runtime | <!-- doc-versions: dependency -->

**Confirmed policy**: `k8s.io/metrics` is not imported anywhere in `api/`
(`grep -rn "k8s.io/metrics" api/` returns nothing but the explanatory
comments). `internal/handlers/cluster.go` reads the metrics-server
aggregated API (`/apis/metrics.k8s.io/v1beta1/nodes`) via
`h.k.Typed.CoreV1().RESTClient().Get().AbsPath(...).DoRaw(ctx)` — a raw
REST call over the existing typed client-go clientset — specifically to
avoid adding a whole extra module for one read-only GET. See "Notable
policies" below.

### agent

In-pod sidecar handling console/RCON, files, logs, players, heartbeat,
and quiesce. Direct deps from `agent/go.mod` (excluding the local
`netguard`/`gameaction` replaces, covered above):

| Dependency | Version | Why | Status |
|---|---|---|---|
| `github.com/go-chi/chi/v5` | v5.5.0 | `cmd/main.go` — router for the agent's whole HTTP surface; every feature package (console, logs, files, players, status, actions, quiesce, lifecycle, mods) exposes `Mount(r chi.Router, ...)` onto it | direct-runtime |
| `github.com/coder/websocket` | v1.8.17 | Dual role: server-side WS upgrade for `internal/console/console.go` (RCON console stream) and `internal/logs/logs.go` (live log tail); client-side outbound dial in `internal/rcon/websocket.go` implementing the Rust dedicated server's WebRcon protocol | direct-runtime |
| `k8s.io/apimachinery` | v0.37.4 | `internal/heartbeat/heartbeat.go` only — `metav1.Now()`/`PatchOptions{}`, `types.MergePatchType` to build the JSON merge-patch that updates `status.agent` | direct-runtime | <!-- doc-versions: dependency -->
| `k8s.io/client-go` | v0.37.4 | `internal/heartbeat/heartbeat.go` only — `rest.InClusterConfig()` then `dynamic.NewForConfig(...).Resource(gvr).Namespace(...).Patch(...)` to patch the owning GameServer's status every tick; only the `dynamic` + `rest` subpackages are used, no typed clientset | direct-runtime | <!-- doc-versions: dependency -->
| `github.com/prometheus/client_golang` | v1.25.0 | `cmd/main.go` — serves `promhttp.Handler()` at `/metrics`; only the `promhttp` subpackage, no custom collectors | direct-runtime |
| `golang.org/x/crypto` | v0.62.0 | `internal/sshshim/sshshim.go` — the `ssh` helper restic runs for `sftp:` backup repositories: `ssh.NewClientConn` with the destination's private key, `knownhosts.New` pins the host key, then the `sftp` subsystem is piped to restic | direct-runtime | <!-- doc-versions: dependency -->
| `golang.org/x/sys` | v0.51.0 | `internal/usage/disk.go` — `unix.Statfs`/`unix.Statfs_t` to report the game data volume's disk usage over heartbeat. **Not** used for a PTY: `internal/console/console.go`'s doc comment states the agent's console is RCON-only by design ("no real PTY"); a `GameTemplate.spec.consoleMode: "pty"` game is bridged instead through `api/internal/ws/attach.go` against the Kubernetes pod-attach API, with no agent involvement at all | direct-runtime | <!-- doc-versions: dependency -->
| `sigs.k8s.io/json` | v0.0.0-20250730193827-2d320260d730 | `internal/mods/manifest.go`: strict decoding of the mod manifest | direct-runtime | <!-- doc-versions: dependency -->

Note `k8s.io/apimachinery`/`k8s.io/client-go` are at v0.37.4 here, as in every other <!-- doc-versions: dependency -->
client-go consumer in `go.work` today (`mcp-server` pins v0.38.0 in its own `go.mod`). <!-- doc-versions: dependency -->
Each Go module in the workspace resolves its own client-go version
independently (there's no shared root `go.mod`), so patch versions can
drift between modules as Dependabot bumps them one module at a time.

### audit-syslog-bridge

Lives in the `GameplanePanel/audit-syslog-bridge` submodule; Dependabot runs there.

`audit-syslog-bridge/go.mod` has **no `require` block** — stdlib only
(`crypto/subtle`, `crypto/tls`, `log/slog`, `net`, `net/http`, etc.). It's
a small, schema-agnostic HTTP-JSON → syslog (RFC 5424) relay: it accepts
one JSON POST body, frames it as an RFC 5424/6587 message, and forwards it
over a lazily-dialed TCP/TCP+TLS/UDP connection (`main.go`'s `forwarder`
type). Sits behind the API's audit webhook sink
(add-on chart `gameplane-audit-syslog-bridge`). No third-party library needed
because the entire job is HTTP-in, hand-formatted-string-out.

### telemetry-receiver

`telemetry-receiver/go.mod` has three external direct dependencies, and the
table lists the first one. The other two are `modernc.org/sqlite` (the store
in `store.go`) and `golang.org/x/mod` (version ordering in `versionorder.go`).
The in-repo `telemetryschema` module is the shared report contract (see above).

| Dependency | Version | Why |
|---|---|---|
| `github.com/prometheus/client_golang` | v1.25.0 | `main.go` — `prometheus.NewRegistry()` + `CounterVec`/`Histogram` for `gameplane_telemetry_reports_total`/`_servers`/`_templates`, exposed via `promhttp.HandlerFor` at `/metrics` |

Kept to a small dependency set so it can be deployed standalone on a public
host collecting reports from many installs, independent of Gameplane's release
cadence. It decodes and verifies each report with `telemetryschema`
(`ingest.go`, `ingest_ext.go`), counts it into daily aggregates in SQLite
(`store.go`), and serves the metrics above and the public summary. Extended
reports also keep per-install activity records under a transformed install ID.

### mcp-server

Strictly read-only Model Context Protocol server for AI-assisted cluster
diagnostics. Direct deps from `mcp-server/go.mod`:

| Dependency | Version | Why |
|---|---|---|
| `github.com/modelcontextprotocol/go-sdk` | v1.9.1 | `main.go`/`tools.go` — `mcp.NewServer`, `mcp.AddTool`, `mcp.StdioTransport` implement the MCP (JSON-RPC 2.0) protocol itself; every core tool (`list_gameplane_resources`, `get_gameplane_resource`, `list_pods`, `get_pod`, `list_events`, `get_pod_logs`, `propose_fix`) is built against this SDK's types |
| `k8s.io/client-go` | v0.38.0 | `internal/kube/client.go` — `kubernetes.NewForConfig`/`dynamic.NewForConfig` build the typed and dynamic clientsets, kept as unexported fields on `Client` so no exported method can reach a mutating verb | <!-- doc-versions: dependency -->
| `k8s.io/api` | v0.38.0 | `internal/kube/client.go` — `corev1` types for the typed Pod/Event reads (`ListPods`, `GetPod`, `ListEvents`, `PodLogs`) | <!-- doc-versions: dependency -->
| `k8s.io/apimachinery` | v0.38.0 | `internal/kube/client.go` — `unstructured.Unstructured(List)`, `runtime.Scheme`, `schema.GroupVersionResource` back the dynamic-client reads of 7 of Gameplane's 12 CRDs (not Cluster, NetworkCapture, BackupExport, DNSZone or DNSRecordSet) (redeclared GVK/GVR locally rather than importing the operator module's generated types, to stay standalone) | <!-- doc-versions: dependency -->
| `sigs.k8s.io/controller-runtime` | v0.25.3 | `main.go` — only `ctrl.GetConfig()`, to load the kubeconfig (in-cluster, falling back to `KUBECONFIG`/`~/.kube/config`) that builds the `kube.Client` above | <!-- doc-versions: dependency -->

The read-only guarantee has two layers: the handler boundary (only
read methods are on `reader.Reader` (`internal/reader`), the only thing
the tool handlers hold) and a backstop outside the handlers: RBAC
(`get`/`list`/`watch` only) in break-glass mode, or the API's `GET`/`HEAD`
allow-list for MCP tokens in per-user mode. The go-sdk itself has no bearing
on that guarantee; it's purely the protocol transport.

### sentinel

Wake-on-connect proxy that holds a listener open for a sleeping
`GameServer`'s port, classifies the first bytes of an inbound connection
via `gameproto`, and triggers a pod wake before replaying the buffered
handshake. Direct deps from `sentinel/go.mod` (excluding the local
`gameproto` replace, covered above):

| Dependency | Version | Why |
|---|---|---|
| `k8s.io/apimachinery` | v0.37.4 | `main.go` — typed/unstructured plumbing for reading the target `GameServer`'s status and idle/wake fields | <!-- doc-versions: dependency -->
| `k8s.io/client-go` | v0.37.4 | `main.go` — in-cluster client used to read `GameServer` status and patch it to trigger a wake | <!-- doc-versions: dependency -->

### capture-sidecar

Lives in the `GameplanePanel/capture-sidecar` submodule; Dependabot runs there.

Ephemeral, on-demand AF_PACKET packet capture container that runs
alongside a `GameServer` pod with `CAP_NET_RAW` (see
[`docs/security.md`](security.md) for the capability/PodSecurity
trade-off). Direct deps from `capture-sidecar/go.mod`:

| Dependency | Version | Why |
|---|---|---|
| `github.com/gopacket/gopacket` | v1.8.1 | `internal/capture/writer.go`/`afpacket.go` — `AF_PACKET` socket capture via `gopacket/afpacket`, plus pcapng frame writing via `pcapgo`/`layers` |
| `golang.org/x/sys` | v0.51.0 | `internal/nodecapture/worker.go`: Linux system calls of the node diagnostic worker | <!-- doc-versions: dependency -->
| `golang.org/x/net` | v0.65.0 | `internal/capture/program.go`/`afpacket.go` — `x/net/bpf`: the BPF instructions a capture filter compiles to, their assembly for the AF_PACKET socket, and the userspace check | <!-- doc-versions: dependency -->

### tunnel

Lives in the `GameplanePanel/tunnel` submodule; Dependabot runs there.

`tunnel/go.mod` has one direct dependency, `tailscale.com` (used by `tunnel/tailscale.go`
and `tunnel/tailscale_forward.go`); the rest is stdlib (`os/exec`, `encoding/json`, `net/http`, `context`, etc.). It's the relay
client supervisor: it launches and monitors the `frp` or `playitd` client binary
as a subprocess, or runs Tailscale inside its own process (`tsnet`), configured by env vars
(`GAMESERVER_NAME`, `TUNNEL_TYPE`, etc.) that the operator renders from
`spec.networking.tunnel`. For `playit`, `playit_reporter.go` polls
`playitd`'s local Unix-socket IPC (newline-delimited JSON `get_state`
frames) for the assigned public addresses, then PATCHes the `GameServer`
resource's `status.tunnelEndpoints` directly against the Kubernetes API
server (`https://kubernetes.default.svc`, using the pod's service-account
token) with a stdlib `net/http` client — nothing is reported to the
agent. The `frp` and Tailscale addresses are computed by the operator
itself rather than polled by the supervisor. No third-party library is
needed because process supervision, JSON/Unix-socket IPC, and HTTP status
patching are all stdlib jobs.

### gp-module

Module authoring CLI (`init`, `validate`, `preview`, `package`) used by
module authors to scaffold, offline-validate, dry-run preview, and OCI
package a game module before publishing it. Direct deps from
`gp-module/go.mod`:

| Dependency | Version | Why |
|---|---|---|
| `gopkg.in/yaml.v3` | v3.0.1 | `internal/common/yaml_ast.go`, `internal/validator/`, `internal/scaffold/`, `internal/preview/`, `internal/packager/` — parses/round-trips `module.yaml`/`template.yaml` while preserving comments and key order for scaffold output |
| `k8s.io/apimachinery` | v0.37.4 | `internal/preview/memory.go` — `resource.Quantity` parsing, to preview a template's resource requests/limits the same way the operator would | <!-- doc-versions: dependency -->

### sftp

Lives in the `GameplanePanel/sftp` submodule; Dependabot runs there.

| Dependency | Version | Why |
|---|---|---|
| `github.com/pkg/sftp` | v1.13.13 | `internal/sshserver/server.go`: the SFTP protocol server |
| `golang.org/x/crypto` | v0.62.0 | `internal/sshserver/server.go`: the SSH server | <!-- doc-versions: dependency -->
| `github.com/prometheus/client_golang` | v1.25.0 | `main.go`, `internal/sshserver/metrics.go`: metrics |

### dns

Lives in the `GameplanePanel/dns` submodule; Dependabot runs there.

| Dependency | Version | Why |
|---|---|---|
| `github.com/libdns/libdns` | v1.1.1 | The record types the provider adapters share (`internal/providers/`) |
| `github.com/libdns/cloudflare` | v0.2.2 | Cloudflare adapter | <!-- doc-versions: dependency -->
| `github.com/libdns/ovh` | v1.1.1 | OVH adapter |
| `github.com/libdns/rfc2136` | v1.0.1 | RFC 2136 adapter |
| `github.com/ovh/go-ovh` | v1.10.0 | OVH API client, `internal/providers/ovh` |
| `github.com/miekg/dns` | v1.1.74 | The hosted zone server and RFC 2136 messages |
| `k8s.io/api`, `k8s.io/apimachinery`, `k8s.io/client-go` | v0.37.4 | Cluster access in the hub and managers | <!-- doc-versions: dependency -->
| `sigs.k8s.io/controller-runtime` | v0.25.3 | Hub reconcilers and the managers' clients | <!-- doc-versions: dependency -->
| `sigs.k8s.io/yaml` | v1.6.0 | CRD tests only |

## Frontend

### web

React 19 + TypeScript strict + Vite dashboard (`web/package.json` version
`0.7.0`, matching the repo version):

**Framework / core**
- `react` `^19.3.1`, `react-dom` `^19.3.1` — base UI framework, rendered via `createRoot` in `src/main.tsx`, used throughout every component.

**Routing / data fetching**
- `@tanstack/react-router` `^1.172.1` — file-based route tree; `createRouter`/`RouterProvider` in `src/main.tsx`, tree built in `src/router/tree.tsx`, `Link`/`useNavigate` used across `src/routes/*.tsx`.
- `@tanstack/react-query` `^5.109.0` — server-state cache; `QueryClient`/`QueryClientProvider` in `src/main.tsx`, `useQuery`/`useMutation` used pervasively across routes and `src/lib/` — the dominant data-fetching layer.
- `@tanstack/react-virtual` `^3.15.5` — `useVirtualizer` in `src/routes/tabs/Logs.tsx`, virtualizes the log-line list.
- `react-intl`: dashboard translations; `@formatjs/cli`, `@formatjs/icu-messageformat-parser` and `eslint-plugin-formatjs` (dev) extract, check and lint the messages.
- `@tanstack/router-devtools` (dev) — **no import found anywhere in `src/`**. Installed but apparently unused; flag as a candidate for removal or an intentionally-deferred addition.

**UI primitives (HeroUI v3)**
- `@heroui/react` `3.2.9` — foundational component library (Button, Input, Select, Modal, Table, etc.); composed and themed in `src/components/ui/` (Gameplane's composition layer over HeroUI).
- `@heroui/styles` `3.2.9` — companion style package with semantic token infrastructure for light/dark modes and brand customization; `@heroui/styles` is imported in `src/styles/globals.css` for global theme setup.
- `clsx` `^2.1.1` + `tailwind-merge` `^3.7.3` — combined into the `cn()` helper in `src/lib/utils.ts`, used app-wide for conditional/merged Tailwind classes and with HeroUI's theme tokens.
- `lucide-react` `^1.96.0` — icon set, imported in roughly 137 non-test files (`AppLayout`, `Dashboard`, `Login`, dialogs, etc.).
- `react-aria` — peer dependency of HeroUI, providing accessibility primitives (via `react-aria-components`) used by HeroUI atoms. `react-aria-components`, `@react-aria/i18n`, `@react-aria/ssr` and `@react-aria/utils` are listed directly too.
- `@fontsource/geist`, `@fontsource/jetbrains-mono`: self-hosted fonts, imported in `src/main.tsx`.

**Editors / terminals**
- `@monaco-editor/react` wraps Monaco for the Files and Placement editors. Vite bundles their language support and workers as same-origin assets. `monaco-editor` and `@monaco-editor/loader` supply the editor (`src/lib/monaco-loader.ts`); `vscode-languageserver-protocol` and `@bjorn3/browser_wasi_shim` run the TypeScript language server in its worker.
- `@xterm/xterm` `^6.0.0` + `@xterm/addon-fit` `^0.11.0` — `Terminal`/`FitAddon` in `src/routes/tabs/useConsoleTerminal.ts`, driving the live server console (`Console.tsx`); also chunked separately in `vite.config.ts`. <!-- doc-versions: dependency -->

**Styling / build**
- `tailwindcss` `^4.3.3`, `autoprefixer` `^10.7.1`, `postcss` `^8.5.35` (dev) — `postcss.config.js` wires Tailwind + autoprefixer; there is no `tailwind.config.ts`; design tokens live in `src/styles/globals.css`, which imports `@heroui/styles`.
- `vite` `^8.4.6`, `@vitejs/plugin-react` `^6.4.0` (dev) — `vite.config.ts` drives the dev server (with the API/WS proxy to the in-cluster API used by `make web-dev`), production build, and is the engine behind `vitest.config.ts`.
- `@tailwindcss/postcss` (dev): the Tailwind PostCSS plugin.
- `@babel/core`, `@babel/parser`, `@babel/types`, `@babel/eslint-parser` (dev): lint parsing and the i18n migration script.
- `pixelmatch`, `sharp` (dev): screenshot comparison; `globals` (dev): ESLint global lists.
- `typescript` `^7.1.2` (dev) provides the native `tsc` used for the dashboard build and Playwright type checks. The i18n migration script reads TSX syntax with Babel.
- Opening a JavaScript or TypeScript file starts Microsoft's TypeScript language server in a WebAssembly worker. The browser package is pinned to `7.1.2`. The worker checks the open file against TypeScript's standard library in browser memory. [Microsoft's Playground implementation](https://github.com/microsoft/TypeScript-Website/pull/3653)
- On plain HTTP, the editor sends changes to the worker with ordinary browser messages. Autocomplete and type checking require WebAssembly JavaScript Promise Integration (Chrome and Edge 137+, Firefox 153+, or Safari 27+). A secure, cross-origin-isolated page can also use shared memory, including on older browsers. With neither capability, users can still edit, highlight, and save files. [Browser support](https://developer.mozilla.org/en-US/docs/WebAssembly/Reference/JavaScript_interface/Suspending#browser_compatibility)

**Lint** (dev, all wired directly in `eslint.config.js`)
- `eslint` `^10.17.0` and `@eslint/js` `^10.0.1` check JavaScript. Babel parses TypeScript and JSX for `eslint-plugin-react-hooks` and `eslint-plugin-formatjs`.
- `oxlint` and `oxlint-tsgolint` check React and TypeScript code, including unhandled promises. Run both linters with `npm run lint` in `web/`. [Oxlint configuration](../web/.oxlintrc.json)

**Testing — unit tier (Vitest)**
- `vitest` `^5.0.0`, `@vitest/coverage-v8` `^5.1.2` (dev) — `vitest.config.ts` (jsdom environment, coverage thresholds), run via `npm test`/`test:cover`.
- `jsdom` `^31.3.0` (dev) — the test environment itself.
- `@testing-library/react` `^16.3.3`, `@testing-library/user-event` `^14.6.15`, `@testing-library/jest-dom` `^8.0.0`, `@testing-library/dom` `^10.4.2` (dev) — `render`/`screen`, interaction simulation, and DOM matchers used across the co-located `*.test.tsx` files.
- `msw` `^3.0.13` — dual role: unit-test request mocking (`src/test/server.ts`/`handlers.ts`, used via `setupServer` in most `*.test.tsx` files) **and** browser-mode mocking for Playwright's mock tier (`src/test/browser-msw.ts` uses `msw/browser`'s `setupWorker`, loaded by `main.tsx` when `VITE_E2E_MOCK` is set).
- `vitest-websocket-mock` `^0.8.0` (dev) — `src/test/ws.ts`, mocks the WebSocket used by `src/lib/ws.ts`/console streaming in unit tests. <!-- doc-versions: dependency -->

**Testing — e2e tier (Playwright)**
- `@playwright/test` `^1.66.1` (dev) — `playwright.config.ts` defines mock vs. live run modes (`GAMEPLANE_E2E_TARGET`), driven by `make test-web-e2e-mock`/`test-web-e2e-live`. Live mode hits a real kind cluster via a `kubectl port-forward` globalSetup; mock mode reuses the same `msw` handlers as the unit tier.

**Types**
- `@types/react` `^19.3.4`, `@types/react-dom` `^19.3.0`, `@types/node` `^26.6.12` (dev) — type definitions consumed implicitly by TypeScript, no direct import.

## Test-only

### test/e2e

kind + Helm + real-component end-to-end suite (build tag `e2e`), run
against a throwaway kind cluster per CI bucket or a reused
test cluster via `GAMEPLANE_E2E_REUSE_CLUSTER`. Direct deps from
`test/e2e/go.mod`:

| Dependency | Version | Why |
|---|---|---|
| `github.com/coder/websocket` | v1.8.17 | `api_ws_e2e_test.go` — a real WebSocket client dialing the API's WS endpoints (console/logs) end-to-end, exercising the same protocol the dashboard's `web/src/lib/ws.ts` uses |
| `k8s.io/client-go` | v0.37.4 | Used across most `*_e2e_test.go` files to build a real cluster client, apply/watch objects, and assert on cluster state after driving the API/dashboard | <!-- doc-versions: dependency -->
| `k8s.io/apimachinery` | v0.37.4 | 128 files reference it — `metav1`, `types`, `runtime` types used throughout the assertions and helper builders (`env.go`, `test_helpers_e2e_test.go`) | <!-- doc-versions: dependency -->
| `k8s.io/api` | v0.37.4 | Core/apps typed objects used to construct and inspect Pods/Deployments/etc. during the e2e flows | <!-- doc-versions: dependency -->
| `github.com/sandertv/gophertunnel` | v1.64.1 | `internal/minecraft-bedrock/app.go` — a real Minecraft Bedrock client that joins the server in the Bedrock join test |
| `github.com/klauspost/compress` | v1.21.0 | `internal/protocol/sourceproto/bits.go` (snappy, Source engine join clients) and `internal/vintage-story/vintageproto/vintage.go` (zstd, Vintage Story join client) |
| `google.golang.org/protobuf` | v1.36.12 | `internal/vintage-story/vintageproto/vintage.go` — `protowire` encodes and decodes the Vintage Story client's packets |
| `github.com/minio/minio-go/v7` | v7.4.1 | `s3_audit_delivery_e2e_test.go` — reads the audit objects the S3 audit sink wrote to the test's S3 server |
| `github.com/pkg/sftp` | v1.13.13 | SFTP client in the `sftp_*` e2e tests |
| `golang.org/x/crypto` | v0.62.0 | SSH client in the same tests | <!-- doc-versions: dependency -->
| `github.com/gopacket/gopacket` | v1.8.1 | Reads captured packets in the capture e2e tests |
| `k8s.io/apiextensions-apiserver` | v0.37.4 | CRD objects in `upgrade_identity_e2e_test.go` | <!-- doc-versions: dependency -->
| `k8s.io/utils` | v0.0.0-20260707023825-cf1189d6abe3 | `ptr` helpers | <!-- doc-versions: dependency -->
| `sigs.k8s.io/yaml` | v1.6.0 | YAML decoding in the Helm install and upgrade tests |

The `k8s.io/*` trio here is on v0.37.4, like every other client-go consumer in the workspace; <!-- doc-versions: dependency -->
each module in the workspace resolves its own <!-- doc-versions: dependency -->
client-go version independently (there's no shared root `go.mod`), so
patch versions can drift between modules.

## Toolchain / build-time

These aren't code dependencies of any component; they're invoked by
`Makefile` targets and GitHub Actions workflows.

- **`sigs.k8s.io/controller-tools/cmd/controller-gen`** (`tool` directive in `operator/go.mod`, pulling in `sigs.k8s.io/controller-tools v0.23.0` indirect) — `make generate`/`make manifests` regenerate `zz_generated.deepcopy.go` and the CRD/RBAC YAML. <!-- doc-versions: dependency -->
- **`github.com/vladopajic/go-test-coverage/v2@v2.18.9`** — pinned in `Makefile`'s `GO_TEST_COVERAGE_PKG`, run via `go run` (no install step) by `make cover-go-check` and CI's `go` job to enforce each module's `.testcoverage.yml` threshold.
- **`github.com/wadey/gocovmerge@v0.0.0-20160331181800-b5bfa59ec0ad`** — pinned in `Makefile`'s `GOCOVMERGE_PKG`, merges each module's `unit.out` + `envtest.out` coverage profiles before the threshold gate. <!-- doc-versions: dependency -->
- **`sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.24`** — installed by `make envtest-bin`; downloads the K8s 1.36.2 envtest binaries (`kube-apiserver`, `etcd`) that back `operator`'s and `api`'s `-tags=envtest` integration tests.
- **`golangci-lint` v2.14.0** — pinned in `.github/workflows/ci.yaml`, `.devcontainer/versions.toml` (`golangci_lint`, installed by `.devcontainer/setup.sh`), and the exact-version guard in `test/e2e/lint-gate-verify.sh`. Its `golang.org/x/tools v0.50.0` importer supports the export-data version 5 emitted by Go 1.27.3; v2.13.2's importer does not. CI uses the published binary and the devcontainer builds the same release from source. The CI `lint` matrix gates every selected workspace module with `.golangci.yml`, using `envtest` tags for operator/API and `e2e` tags for test/e2e. Update the verifier's valid fixtures with the pin; unsupported or unpinned versions must still fail. Tests and general lint run only in CI under repository policy. <!-- doc-versions: dependency -->
- **`oras` CLI ≥ 1.2.0** (pinned `1.2.0` in `.devcontainer/versions.toml`; `oras-project/setup-oras@v2.0.5` action in `release.yaml`) — `modules/build.sh` pushes each `modules/<name>/` directory as an OCI module bundle (`make modules-push`); this is a *different* thing from `operator`'s `oras.land/oras-go/v2` **library** dependency, which is the operator's own pull-side client, not the CLI.
- **`cosign` CLI v3.1.2** (`sigstore/cosign-installer@v4.1.4`) — used in `publish-edge.yaml`/`release.yaml` to sign published container images, the Helm chart, and module bundles against `COSIGN_PRIVATE_KEY`, recording each signature in the public Rekor transparency log, and to round-trip-verify against the derived public key before publishing. Signatures use the classic format (`--new-bundle-format=false --use-signing-config=false`), which is what keeps them readable by the operator's `sigstore/cosign/v3` library; cosign's newer Rekor v2 flow additionally requires an RFC3161 timestamp authority that keyed signing cannot satisfy. `modules/build.sh` gates the same behaviour behind its own `--tlog-upload` flag so local and air-gapped authoring stays offline. Distinct from `operator`'s `sigstore/cosign/v3` **library** dependency, which only ever *verifies* (never signs) at reconcile time.
- **`kind`** v0.32.0 (pinned in `.devcontainer/versions.toml`) / `helm/kind-action@v1.15.2` (`install_only: true` in CI) — spins up the ephemeral clusters for `make dev-up`, `make test-e2e`, and every `e2e-*` CI job. <!-- doc-versions: dependency -->
- **`helm`** (`azure/setup-helm@v5.1.0` in CI; `helm` 4.3.1 pinned in `.devcontainer/versions.toml` and installed by the full dev container profile) — chart lint (`helm lint`), chart render sanity-check, `helm template`, and `helm upgrade --install` in `deploy/kind/*.sh`/`Makefile`'s `dev-install`.
- **`docker buildx bake`** (`containers/docker-bake.hcl`, `docker/bake-action@v7.3.0`) — builds the e2e images concurrently with a shared GitHub Actions layer cache (`.github/actions/build-e2e-images`); also builds the `e2e-gameprobe` headless bot image used only by the game-bot CI job.
- **`docker/build-push-action@v7.4.0` + `docker/metadata-action@v6.2.0`** — the actual multi-arch (`linux/amd64,linux/arm64`) image builds and GHCR tagging in `publish-edge.yaml` (`master` → `:edge`) and `release.yaml` (`v*` tags → versioned images + `oci://ghcr.io/<owner>/charts` Helm push).

The Helm chart itself (`charts/gameplane/Chart.yaml`) declares no chart dependencies. `charts/gameplane/charts/gameplane-crds` is published as its own chart and is excluded from the parent by `charts/gameplane/.helmignore`.

## Notable policies

- **No `k8s.io/metrics` module.** `api/` deliberately avoids adding
  `k8s.io/metrics` as a dependency for the one place it needs
  metrics-server data (`internal/handlers/cluster.go`'s node CPU/mem
  panel): it issues a raw `GET /apis/metrics.k8s.io/v1beta1/nodes` through
  the existing typed client-go clientset's `RESTClient()` instead. Adding a
  new module for a single read-only GET was judged not worth the extra
  dependency surface — the same reasoning that keeps `netguard`,
  `gameaction`, `audit-syslog-bridge`, and `telemetry-receiver` this lean.
- **Persistence drivers.** The release API image includes pgx and modernc SQLite.
  SQLite is the default at runtime. The PostgreSQL kind lane exercises the same
  API build used by the SQLite lane. Custom Go builds may omit the `postgres`
  tag to produce a SQLite-only binary.
- **CloudNativePG is installed by the administrator, not by the chart.** The
  bundled panel database (`api.db.driver=postgres` without a connection of
  your own) is a `postgresql.cnpg.io/v1` `Cluster` the chart renders. It needs
  CloudNativePG 1.30 or newer in the cluster, and no Go module depends on it.
  `deploy/kind/cnpg.sh` is the one place that pins the version CI installs,
  CloudNativePG 1.31.0 through the cloudnative-pg chart 0.30.0, and
  `hack/check-doc-versions.sh` fails when a guide names another one. The PostgreSQL images are CloudNativePG's own
  (`ghcr.io/cloudnative-pg/postgresql`), pinned by digest in the chart for
  PostgreSQL 17 and 18.
- **netguard's two policies, three importers.** Both `IsAllowed` (permissive,
  for admin-configured infrastructure) and `IsPublic` (strict, for user-supplied
  targets) are used by operator (module sources), API gateway
  (notification sinks via `IsAllowed`; Steam resolver and module registry via `IsPublic`), and agent
  (mod downloads via `IsPublic`; loopback WebSocket RCON via `IsAllowed`). The
  split prevents private-registry access from being broken (if strict rules
  apply to the operator) or agent SSRF from being introduced (if permissive rules
  apply to the agent).
- **Local `replace` modules need explicit Docker `COPY`s.** `netguard` and
  `gameaction` are both resolved via `replace ... => ../netguard` /
  `../gameaction` directives, not published modules. Every Dockerfile that
  builds an importer (`operator/Dockerfile`, `api/Dockerfile`,
  `agent/Dockerfile`) must `COPY` those directories into the build context;
  a Dockerfile edit that forgets this breaks the build with an unresolved
  module error, not a subtle bug — but it's a manual step to remember when
  adding a new local module.
- **Signing has two independent code paths that must be kept in sync.**
  Verification (`operator`'s `sigstore/cosign/v3` **library**, checked at
  Module-reconcile time against `cosign.pub`) and signing (the `cosign` **CLI**
  v3.1.2, `sigstore/cosign-installer@v4.1.4` in CI) both use classic cosign
  signature format (`--new-bundle-format=false --use-signing-config=false`) for
  mutual compatibility. A bump to either side needs to preserve that format
  compatibility and the ability to sign with `--tlog-upload` (Rekor logging).
- **Lint is enforced in CI.** `.golangci.yml` and
  `web/eslint.config.js` are both real, actively-maintained rule sets (see
  "Fix, don't silence" in `CLAUDE.md`). `.github/workflows/ci.yaml` runs
  `golangci-lint` v2.14.0 in its `lint` job and `npm run lint` (ESLint and
  Oxlint) for the dashboard; `make lint` runs the same checks locally.
- **Workspace-wide `k8s.io/*` versions.** The client-go consumers
  (`operator`, `api`, `agent`, `sentinel`, `gp-module`, `test/e2e` and the `dns` submodule)
  are all on `k8s.io/*` v0.37.4 today; the `mcp-server` submodule is on v0.38.0. <!-- doc-versions: dependency --> Because `go.work`
  links independent modules rather than a single root `go.mod`, Dependabot
  bumps them one module at a time and patch versions drift between bumps.
