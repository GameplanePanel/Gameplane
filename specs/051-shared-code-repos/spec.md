# Feature Specification: Shared code repos

**Feature**: `051-shared-code-repos`
**Status**: Draft; OD-1 to OD-3 settled by the maintainer on 2026-12-13 (see `OPEN-DECISIONS.md`). Implementation waits until spec 039 (per-server access) merges.
**Asked by**: the maintainer, 2026-12-13 ("all the other duplicate code get either a full repos if it is big things. or a new shared component for all the smaller helper and duplicate code"; "GameplanePanel/gokit -> GameplanePanel/shared"; "api-types creation will wait for spec 039 to merge"; "the shared repos also share a lot of common thing with spec 039"; "for now let just do the spec and wait for merge").

## Problem

Gameplane is split over several repositories (Gameplane, dns, tunnel, mcp,
sftp, capture-sidecar, audit-syslog-bridge). No split repository imports a
Gameplane Go module, so each one re-writes what it needs. A read-only survey
of every master on 2026-12-13 (Gameplane 72f300b, dns fb37475, tunnel 45c86f6,
mcp ba128db, sftp 1e18d04, capture-sidecar 3a671e6, audit-syslog-bridge
508a024) found:

- **CRD Go types copied by hand.** dns mirrors the operator's DNSZone and
  DNSRecordSet types with a hand-written deepcopy and scheme
  (`internal/crd/types.go`, `deepcopy.go`, `scheme.go`, ~400 lines). The
  Gameplane API mirrors NetworkCapture, GameServer, Restore and BackupExport in
  `api/internal/kube/capture.go`, `restoreupload.go` and `backupexport.go`
  (~840 lines). mcp keeps its own table of CRD kinds and resources
  (`internal/kube/client.go`), and tunnel builds the GameServer status URL by
  hand (`playit_reporter.go`). Nothing checks that these copies match the
  operator's types; a field rename in the operator breaks them silently.
- **One mTLS helper, four ways.** Gameplane `agent/internal/auth/auth.go`
  (lines 96-199) and capture-sidecar `internal/auth/tls.go` (lines 22-125) are
  the same ~104 lines. The API gateway (`api/internal/gateway/tls.go`) reloads
  per handshake in its own way. dns `internal/managerapi/tls.go` loads the
  certificate once and never sees a rotated one, so a dns manager keeps serving
  an expired certificate after cert-manager renews it (a bug). CA pool loaders
  are re-written again in tunnel `playit_reporter.go`, mcp
  `internal/panel/client.go` and sftp `internal/apiclient/client.go`.
- **Small helpers re-written with drift**: `envOr`/`envInt` and HTTP server
  defaults (audit-syslog-bridge, telemetry-receiver, sftp, capture-sidecar,
  agent, api); an error-body trimmer that redacts the token in mcp but not in
  sftp; `peerAddr`, `closeWrite`, `isLoopbackHost` (tunnel, sentinel,
  telemetry-receiver, agent, mcp); `eventTime` and the pod log-tail reader
  (mcp, API handlers).

## Rule from the maintainer

Big duplicated things get their own full repository; all smaller helpers and
duplicate code go into one new shared component repository. Both wait until
spec 039 merges, because both overlap files that spec 039's open pull requests
change (Gameplane#1237, sftp#11, module#90, website#86).

## User scenarios

The users of this change are the people who maintain Gameplane's code
(the maintainer, contributors, and agents working for them).

1. **Change a CRD field once.** A maintainer adds a field to the DNSRecordSet
   type. Every component that reads it (operator, API, dns) gets it from the
   one copy of the types; no hand-written mirror or deepcopy needs editing,
   and a component that has not picked up the new version still builds.
2. **Rotate a certificate.** cert-manager renews the dns manager's serving
   certificate. New connections get the new certificate with no restart, as
   they already do for the agent and capture-sidecar.
3. **Fix a helper once.** A bug found in the mTLS reloader, the token-redacting
   error trimmer or the loopback check is fixed in one place, and every
   component gets the fix by bumping one dependency.
4. **Read the code.** A contributor looking for "how do we load a CA bundle"
   finds one implementation with its tests, not six.

## Requirements

### General

- **FR-001**: Two new public repositories exist under GameplanePanel: `api-types` (the CRD Go types) and `shared` (small shared helpers). The maintainer creates them (sessions cannot create repositories). Both use default branch `master`, the rulesets copied from Gameplane's `protect main` and tag rules, Dependabot grouped as in the other split repositories, and CI as a thin caller of Gameplane's shared `go-component.yaml` (lint with Gameplane's root `.golangci.yml`, race tests on amd64 and arm64 with a coverage gate, govulncheck). They ship no container image.
- **FR-002**: No work on this spec starts before spec 039's pull requests (Gameplane#1237, sftp#11, module#90, website#86) are merged or closed. Before the first implementation change, every file list in this spec is checked again against master, and files that spec 039 moved, renamed or changed are updated here first.
- **FR-003**: Split repositories consume each new repository as a Go module dependency at a tag the maintainer pushes with the same version as the Gameplane release (Gameplane `v0.7.1` → `api-types` and `shared` `v0.7.1`), bumped by Dependabot (OD-3 A). Split repositories therefore pick up new types or helpers at Gameplane releases. Gameplane consumes them as submodules at its root, listed in `go.work`, with `replace` directives to the submodule path exactly as its modules use `../netguard` today, so the pinned version is the submodule pointer (OD-2 A). Every consumer builds with `GOWORK=off` from its own root as today, and every image still builds from the Gameplane repository root.
- **FR-004**: Moving code changes no behaviour except the fixes named in this spec (FR-021, FR-031). Wire formats, environment variable names, defaults, log messages that operators read, and metric names stay the same.
- **FR-005**: Every test that covers moved code moves with it (or stays in the consumer if it tests the consumer's use). No test is deleted or weakened; any test change needs the maintainer's sign-off as usual. New code in both repositories meets a coverage minimum of 90 % (the level of Gameplane's other shared modules).
- **FR-006**: Neither repository adds a plain HTTP path. Helpers that build servers or clients default to TLS (TLS 1.2 minimum, 1.3 where both sides are Gameplane), and no helper makes plain HTTP easier to use than HTTPS.
- **FR-007**: Each repository has a `specs.md` (what it holds, who imports it, its rules), a `CLAUDE.md`/`AGENTS.md` like the other split repositories, and a LICENSE identical to Gameplane's (AGPL-3.0).

### api-types

- **FR-010**: `api-types` holds the Go types of every Gameplane CRD in group `gameplane.local`, version `v1alpha1` (today 12 kinds: Backup, BackupExport, BackupSchedule, Cluster, DNSRecordSet, DNSZone, GameServer, GameTemplate, Module, ModuleSource, NetworkCapture, Restore), the group-version registration, and the generated deepcopy. Its only dependency is `k8s.io/apimachinery` (true of `operator/api/v1alpha1` on master today).
- **FR-011**: The CRD types have exactly one source copy, in `api-types` (OD-1 A): `operator/api/v1alpha1/` is removed from Gameplane, the operator imports `api-types`, and deepcopy is generated in `api-types`. The CRD YAML in `operator/config/crd/`, `charts/gameplane/charts/gameplane-crds/crds/` and `charts/gameplane/crd-manifests/` is still generated from that copy and stays byte-identical to what `make manifests` produces on master for the same types.
- **FR-012**: The Gameplane operator and API use `api-types` for every CRD they read or write. The hand-written mirrors in `api/internal/kube/capture.go`, `restoreupload.go` and `backupexport.go` are removed; the client functions there stay and use the shared types.
- **FR-013**: dns uses `api-types` for DNSZone and DNSRecordSet; `internal/crd/types.go`, `deepcopy.go` and `scheme.go` are removed (the scheme comes from the shared registration).
- **FR-014**: mcp takes its kind and resource table from `api-types` (group, version, resource names, namespaced or not) instead of its own constants. Which kinds mcp exposes stays an mcp decision (today 7 of the CRDs); this spec does not change that list.
- **FR-015**: tunnel builds its GameServer status patch from the `api-types` GameServer status type and group-version, instead of a hand-built URL and an ad-hoc JSON body. It keeps calling the Kubernetes API without client-go if that is how it works today (no new heavy dependency for one patch).
- **FR-016**: A CRD field change keeps the existing workflow of Gameplane's `CLAUDE.md` (edit types, `make generate && make manifests`, commit the generated YAML in the same changeset); the Gameplane docs (`CLAUDE.md`, `AGENTS.md`, `docs/agent-architecture.md`, `docs/contributing.md`) say where the types now live and how a change reaches the split repositories.

### shared

- **FR-020**: `shared` holds small helpers in separate packages, each with no dependency on any other Gameplane code. A consumer that imports one package does not pull another package's dependencies (`kubex` alone may depend on client-go/apimachinery).
- **FR-021**: `mtls`: one certificate reloader (loads cert, key and CA at start, fails fast on bad material, picks up rotated files for new handshakes without a restart), a server config that requires and checks client certificates, a client config that checks the server against a CA bundle, and a CA pool loader that refuses an empty or partly invalid bundle. It replaces agent `internal/auth/auth.go` (96-199), capture-sidecar `internal/auth/tls.go` (22-125), the API gateway reload in `api/internal/gateway/tls.go`, dns `internal/managerapi/tls.go`, and the CA loaders in tunnel `playit_reporter.go`, mcp `internal/panel/client.go` and sftp `internal/apiclient/client.go`. The dns manager then picks up a rotated certificate (bug fix). Each caller keeps its own TLS version and ALPN choices where they differ today.
- **FR-022**: `env`: reading a string with a default, an integer, a 64-bit integer and a duration, in two forms: one that returns an error naming the variable on a bad value, and one that falls back to the default. It replaces `envOr`/`envOrDefault`/`envInt`/`envOrInt`/`envOrInt64`/`envOrDuration` in audit-syslog-bridge, capture-sidecar, sftp, telemetry-receiver, agent and api; each caller keeps the bad-value behaviour it has today (FR-004).
- **FR-023**: `httpx`: an HTTP server with Gameplane's standard timeouts and header limits (replacing `newHTTPServer` in audit-syslog-bridge and telemetry-receiver), and an error-body trimmer that caps the length and always redacts bearer tokens and the caller's token (mcp does this today, sftp does not: sftp gains redaction).
- **FR-024**: `netx`: peer address parsing (`peerAddr`), half-close of a connection (`closeWrite`) and a loopback host check (`isLoopbackHost`). It replaces the copies in tunnel `tailscale_forward.go`, sentinel `main.go`, telemetry-receiver `ratelimit.go`, agent `internal/rcon/satisfactory.go` and mcp `internal/panel/client.go`.
- **FR-025**: `kubex`: the event time picker (`eventTime`: last timestamp, then event time, then creation) and the bounded pod log-tail reader. It replaces mcp `tools.go` and `internal/kube/log_tail.go` and the API's `handlers/pod_events.go` and `handlers/pods.go` copies.
- **FR-026**: A helper only moves into `shared` when at least two repositories (or two Gameplane modules) use it. Gameplane's existing in-repo shared modules (netguard, gameaction, gameproto, telemetryschema, themepkg, bundlefetch, i18n) stay where they are.

### Rollout

- **FR-030**: Order: create `shared` and `api-types` (maintainer), land their first versions, then one pull request per consumer repository (dns, tunnel, mcp, sftp, capture-sidecar, audit-syslog-bridge), then one Gameplane pull request that switches the operator, API, agent, sentinel and telemetry-receiver and bumps the six split-repository pointers. Each pull request is green on its own.
- **FR-031**: The two behaviour fixes (dns certificate reload, sftp token redaction) ship in the consumer pull requests, each with a test and a `changelog/unreleased/` entry in the Gameplane pull request that bumps that pointer.

## Out of scope

- Go version drift between repositories (each repository's own cleanup).
- Dependabot config differences.
- Website documentation copied from Gameplane docs.
- The mobile app's Dart port of Gameplane's ICU formatter (shared test vectors could be a later change).
- Missing LICENSE files in the existing split repositories.
- Moving the API's request and response types into a shared package (a later spec once 039 settles the API).
- Plain-HTTP internal links (the internal-link TLS spec is after v1).

## Success criteria

- **SC-001**: After the rollout, a search over all seven repositories finds one implementation each of: the mTLS reloader, the CA pool loader, the env readers, the HTTP server defaults, the error trimmer, `peerAddr`, `closeWrite`, `isLoopbackHost`, `eventTime` and the log-tail reader.
- **SC-002**: No repository outside `api-types` declares a Go struct for a Gameplane CRD kind; the ~1,200 lines of hand-written mirrors and deepcopy are gone.
- **SC-003**: A dns manager whose serving certificate is replaced on disk presents the new certificate to the next client within one handshake, with no restart (test in dns).
- **SC-004**: An sftp error message built from an API error body that contains the user's token never shows the token (test in sftp).
- **SC-005**: CI is green on every repository after each rollout pull request, with coverage at or above each repository's current gate and 90 % in the two new repositories.
- **SC-006**: Generated CRD YAML is unchanged by the move (byte-identical diff of `charts/gameplane/crd-manifests/` before and after).

## Assumptions

- Both new repositories are public: every consumer is public and builds without private module access.
- The maintainer creates the repositories and pushes their tags; sessions give him the exact commands.
- Spec 039 may add CRD fields or kinds and may change `api/internal/kube/`, `api/cmd/main.go`, `api/internal/gateway/server.go`, the API handlers and sftp's API client; FR-002 covers that.
- `k8s.io/apimachinery` versions in consumers are kept aligned by Dependabot; `api-types` follows Gameplane's operator version.

## Touches

New repositories `GameplanePanel/api-types` and `GameplanePanel/shared`;
Gameplane `operator/api/v1alpha1/`, `operator/go.mod`, `Makefile`
(`generate`, `manifests`), `api/internal/kube/`, `api/internal/gateway/tls.go`,
`api/internal/handlers/{pod_events,pods}.go`, `api/cmd/main.go`,
`agent/internal/auth/`, `agent/internal/rcon/satisfactory.go`,
`agent/cmd/main.go`, `sentinel/main.go`, `telemetry-receiver/`, `go.work`,
`.gitmodules`, docs; dns `internal/crd/`,
`internal/managerapi/tls.go`; tunnel `playit_reporter.go`,
`tailscale_forward.go`; mcp `internal/kube/`, `internal/panel/client.go`,
`tools.go`; sftp `internal/apiclient/client.go`, `main.go`; capture-sidecar
`internal/auth/tls.go`, `cmd/main.go`; audit-syslog-bridge `main.go`.
