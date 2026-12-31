# Research: Changelog when updating a module

Read on Gameplane `e70a80926` and module `94a9fa2e7`, 2026-12-25. Nothing was run on a cluster.

## R1: Where notes live

**Decision**: a separate optional file, `changelog.yaml`, in the module's folder and bundle.

**Rationale**: older panels ignore bundle files they do not know: `Pull` skips unknown layer titles (`bundlefetch/oci/client.go`, `TestPull_SkipsUnknownLayerTitles`) and `FromFiles` ignores unknown keys (`operator/internal/modsrc/bundle.go`). A structured file lets the panel pick versions and find important notes without guessing.

**Alternatives considered**:
- *A field in `module.yaml`, as themes do*: `module.yaml` is capped at 256 KiB with everything else in it, and `gp-module validate` refuses unknown keys, so older tools would reject the module.
- *`CHANGELOG.md`*: familiar, but the versions and the important mark would have to be read from headings.
- *The README*: already there, mixes lasting documentation with one-time steps, and has no versions.
- *Registry annotations*: only for one of the five kinds of source.

## R2: One shared parser

**Decision**: a new small Go module, `modulenotes/`, used by the operator, the API and `gp-module`.

**Rationale**: the hold (operator), the refusal (API) and the author's check must agree on what lies between two versions. `gameversion/` and `themepkg/` set the precedent. `gp-module` does not depend on `bundlefetch`, which brings registry and signature libraries with it, so the parser does not go there.

**Alternatives considered**: putting it in `gameversion/`, which is about game versions and uses only the standard library; copying it, which would drift.

## R3: Storing the offered notes

**Decision**: one ConfigMap per source and module in the module namespace, owned by the ModuleSource, rewritten when the offered digest changes. The catalog status carries only a state and the list of important versions.

**Rationale**: the API never fetches bundles, and the operator is the only component with the source credentials. The operator already downloads each newest bundle on every index. The catalog status of all modules shares one Kubernetes object, so the text cannot go there. Translations already use this pattern (`<template>-locales`).

The index returns entries without the bundles, and calling `Pull` again would clone a Git source once per module. An optional second interface returns both. Test doubles that only know `Fetcher` keep working and fall back to `Pull`.

The index does not check signatures today; only the install does (`module_controller.go`). Notes are shown before the install, so the index checks the signature of a new digest before it stores its notes (FR-026).

**Alternatives considered**: storing in the status (too large); fetching on demand from the API (credentials, slow, fails when the source is down).

## R4: Holding following modules

**Decision**: the Module reconciler holds; `spec.acceptedVersion` confirms.

**Rationale**: these updates start in the reconciler, so only it can stop them. A field works from the panel, from `kubectl` and from a file in Git. It names a version, so a confirmation cannot cover later notes (FR-017).

If 1.1.0 (ordinary) and 2.0.0 (important) are both new, the module takes 1.1.0 and holds 2.0.0: no important note lies before 1.1.0. This needs the older version to still be offered, which is true for registries and never for the other sources, which offer one version.

The reconciler sets `Pulling` before it downloads. For a following module it downloads first and sets `Pulling` only when it will install, so a held module does not flicker. The result is kept in the status with the digest, so a held module is not downloaded on every pass.

**Alternatives considered**:
- *Writing the installed version into `spec.version`*: the module would stop following, and a file in Git would undo it.
- *An annotation*: works, but is not validated or documented by the CRD.

## R5: What a server has seen

**Decision**: two operator-written annotations, `module-version` and `module-notes-seen`.

**Rationale**: a server set to wait keeps an older template, so the module's installed version is not always the server's. The template snapshot a server is pinned to is identified by a hash of the name and spec only (`gameserver_template_revision.go`). Adding the version there would change every hash and restart every server.

When a server's admitted content equals the installed template, its version is the template's `gameplane.local/module-version` label. Otherwise the last known value stays. When there is none, the snapshot's `spec.version` is used, which official modules keep equal to the module version (`validate.py`, rule 11).

Annotations rather than status, because the panel must write "dismissed" and does not write status, and because the operator already keeps lasting state for template updates in annotations. The API already strips `gameplane.local/` annotations from edits (`server_annotations.go`).

**Alternatives considered**: per-person dismissal in the panel database (FR-020 wants one dismissal per server); a table per server (a second source of truth).

## R6: Refusing an unconfirmed update

**Decision** (changed 2026-12-31, OD-4): a new route `POST /modules/{name}/update` takes an optional confirmation and answers `409 Conflict` with a code and the full window content when it is missing or outdated. The existing `PATCH /modules/{name}` never refuses for this reason.

**Rationale**: v1 may not start refusing what it accepted (`docs/api-versioning.md`). `409` is already how this handler reports "not in this state". The content in the answer lets a script or the mobile app show the notes with no second call (FR-013).

The check needs only the catalog status: `importantVersions` between the installed and the requested version. It still works if the notes text cannot be read.

**Alternatives considered**: a refusal on the existing route, which breaks v1; a v2 of the route, which protects scripts on v1 no better; an admission webhook, which would also stop deliberate versions from Git (FR-018).

## R7: Which servers restart

**Decision**: list servers whose template is the module's, in three groups: restarts now (running, automatic), takes it at the next start (stopped or asleep), waits for a request.

**Rationale**: `spec.templateRollout.policy` decides it today (`docs/template-rollouts.md`). Names are filtered by the reader's right to see each server; the rest are counted.

**Limit**: an update that leaves the template unchanged restarts nothing. The window says "may restart" when it cannot tell.

## R8: Showing notes safely

**Decision**: a small renderer in the dashboard that builds React elements for paragraphs, lists, bold, inline code, command blocks and `https` links. Everything else appears as typed.

**Rationale**: the dashboard has no Markdown library, and the wanted subset is small. Building elements means no HTML is ever inserted. Images are not in the subset, so nothing loads from outside.

**Alternatives considered**: `react-markdown` with an allow list. It is well tested, but adds a dependency tree and drops or rewrites what it does not allow, where FR-004 asks for plain text.

## R9: Making official notes compulsory

**Decision**: `validate.py` fails when `changelog.yaml` has no entry for the version in `module.yaml`. The same pull request adds the file to all 35 modules.

**Rationale**: checking the current version needs no comparison with the previous commit, and every version change is caught because the new version has no entry yet. Adding the file does not need a version change: applied content with the same version is compared by digest and re-applied with an identical template, which restarts nothing (to be confirmed in e2e). No hold can start, because no version lies between.

**Weekly image refresh**: `--pin` already raises the version in both files; it adds an ordinary entry that names the refreshed images.

## R10: Several copies and several sources of one module

**Finding**: the catalog keeps one row per module name. Two installed copies overwrite each other in that row, and the newest version is taken across all sources, even when the module was installed from another one (`modules.go`, `catalog`).

**Decision**: one row per installed copy, and an update target taken from the copy's own source. Without this, the window could show notes for a version that copy cannot install.
