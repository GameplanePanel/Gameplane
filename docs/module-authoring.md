# Authoring a Gameplane Module

A **module** is a versioned, reusable game-server blueprint. Gameplane
distributes modules as OCI artifacts so the same registries that hold your
game-server container images also hold the templates that wire them up.

A module is one OCI artifact carrying a `GameTemplate` manifest, machine-
readable metadata, and optional README/icon. Admins point Gameplane at a
registry by creating a `ModuleSource` resource; users install a module by
creating (or clicking Install on) a `Module` resource, which the operator
materializes into an in-cluster `GameTemplate`.

A module travels from authoring to a running server through these stages:

```mermaid
flowchart LR
    A["Author module.yaml, template.yaml, README.md"] --> B["gp-module validate and preview"]
    B --> C["gp-module package or modules/build.sh (oras push)"]
    C --> D["OCI registry"]
    D --> E["ModuleSource catalog (status.modules)"]
    E --> F["Module CR (spec.source, spec.name, spec.version)"]
    F --> G["Operator pulls, verifies signature, checks digest pin and operator version"]
    G --> H["GameTemplate owned by the Module"]
    H --> I["GameServer (spec.templateRef)"]
```

## Quickstart: Authoring with `gp-module` CLI & Web Builder

A template that advertises a port isolates its wake sentinel by default: the
operator permits that server's sentinel to reach only its own advertised
container ports, preserving each port's TCP/UDP/SCTP protocol. Leave
management ports unadvertised. Setting `sentinelIsolation: true` under the
template's `spec` also applies it to running servers at once (instead of at
their next start) and requires an advertised port.
Test player joins, status queries and sleep/wake cycles with an enforcing CNI
before publishing the opt-in. See [network policy migration](networking.md#networkpolicy-isolation-and-migration).

Gameplane provides a unified toolkit for creating, verifying, previewing, and packaging modules:

- **Command-Line Interface (`gp-module`)**: First-class Go CLI with Makefile targets.
- **Web Dashboard Module Builder**: Visual 3-step modal wizard available directly on `/modules` in the web dashboard.

### 1. Scaffolding a new module (`init`)

Scaffold a complete, schema-compliant module directory with DNS-1123 validation using archetypes (`steamcmd`, `java`, or `generic`):

```sh
# Using make targets
make module-new NAME=cs2-match ARCHETYPE=steamcmd

# Or using gp-module binary directly
bin/gp-module init cs2-match \
  --archetype=steamcmd \
  --display-name="Counter-Strike 2 Match" \
  --image="ghcr.io/gameplanepanel/cs2:latest@sha256:4b9a8e23f0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7" \
  --ports="27015/udp" \
  --categories="Shooter,Co-op"
```

### 2. Instant Offline Validation (`validate`)

Run static offline linting and validation on metadata, CRD schemas, image digests, port ranges, and configuration types without requiring network or cluster access:

```sh
# Validate a single module
make module-validate MODULE=cs2-match

# Validate all modules with strict diagnostics
bin/gp-module validate modules/* --strict

# Machine-readable JSON output for CI pipelines
bin/gp-module validate modules/cs2-match --json
```

### 3. Dry-Run Config Preview (`preview`)

Simulate server creation from `template.yaml`, evaluating dynamic memory limits (`autoFromMemoryLimit`) and environment variable precedence:

```sh
# Preview runtime config with an 8Gi memory limit
make module-preview MODULE=minecraft-java MEMORY=8Gi

# Simulate with custom user configuration
bin/gp-module preview modules/minecraft-java \
  --memory=8Gi \
  --config="MOTD=My Tournament Server" \
  --json
```

### 4. Packaging and Distribution (`package`)

Check asset sizes (icon $\le$ 512 KiB, uncompressed bundle $\le$ 1 MiB; larger files produce a warning, not an error) and export to `.tar.gz` or push directly to an OCI registry:

```sh
# Package into a local tar.gz bundle
make module-package MODULE=cs2-match OUTPUT=dist/cs2-match.tar.gz

# Push OCI artifact to registry
bin/gp-module package modules/cs2-match \
  --registry=ghcr.io/gameplanepanel/gameplane-modules \
  --tag=1.0.0 \
  --tag-latest
```

### 5. Web Dashboard Module Builder

In the Gameplane web dashboard:
1. Navigate to **Modules** in the main navigation.
2. Click **"Create module"** in the top-right header actions.
3. Follow the 3-step modal wizard:
   - **Step 1 (Preset & Metadata)**: Choose an archetype card (`SteamCMD Dedicated Server`, `Java Application Server`, or `Generic Container Server`), enter the module name (validated live against DNS-1123 standards), and select category chips.
   - **Step 2 (Container & Ports)**: Configure container image (with digest pinning verification), dynamic port mappings (TCP/UDP, advertise flag), and storage volume size and mount path.
   - **Step 3 (Review & Export)** lets you edit the generated files, validate the draft, simulate memory scaling and download a `.tar.gz` archive. **Install to Cluster** publishes to the selected [upload source](#uploaded-bundles). Use **Install** in the catalog for a new installation.

---

## Theme packages

Themes (colors plus an optional sanitized CSS overlay) are a separate kind of
package with their own authoring commands, `gp-module theme init`,
`from-export`, `validate`, `preview` and `package`. See
[`docs/themes.md`](themes.md).

---

## Source layout

The official modules live in the standalone **`GameplanePanel/module`** repo, which
the main repo checks out as the `modules/` submodule. Whether you work in that
repo directly or through the submodule, a module lives on disk as a directory:

```
modules/<name>/
├── template.yaml   # GameTemplate manifest (metadata.name = module name)
├── module.yaml     # Module metadata (see schema below)
├── README.md       # rendered in the catalog detail drawer
└── icon.png        # optional, 256×256 recommended
```

`modules/build.sh` and `make modules-push` are unchanged by the split — the
submodule mounts the `GameplanePanel/module` repo root at `modules/`, so the paths
below still resolve.

### Module documentation (`specs.md`)

Each module directory should include a `specs.md` documenting the game and its
Gameplane integration. This is the canonical reference for operators authoring or
troubleshooting servers: console protocol details (message framing, authentication,
command syntax), available console modes (RCON protocol/port, telnet, WebSocket,
stdin pod-attach), configuration schema fields and their semantics, and
game-specific implementation notes (workarounds, quirks, gotchas the template
handles). Follow the structure documented in
`../specs/done_011-add-missing-module-specs/contracts/specs-md-structure.md`. Enforcement
(validation that specs.md exists and conforms to the structure) lives in the
GameplanePanel/module repo's own CI, not in this repo's `make check-specs`.

### Editor schemas

Both YAML files carry a first-line `# yaml-language-server: $schema=…` modeline
pointing at JSON Schemas under `modules/.schema/`, so editors (VS Code's
`redhat.vscode-yaml`) validate and autocomplete them instead of guessing an
unrelated schema. `module.schema.json` is hand-maintained; `gametemplate.schema.json`
is **generated from the GameTemplate CRD** — after changing CRD spec fields,
regenerate and commit it (in the submodule):

```sh
make module-schema      # hack/gen-module-schema.py → modules/.schema/gametemplate.schema.json
```

`template.yaml` is the same `GameTemplate` you would write today, including
`metadata.name`. `gp-module validate` requires `metadata.name` to be present
and non-empty, and `gp-module init` scaffolds it to match the module name.

## `module.yaml` schema

```yaml
apiVersion: gameplane.local/module/v1
name: minecraft-java                       # required, DNS-1123 label
displayName: Minecraft (Java Edition)      # required
version: 1.0.0                             # required, semver, must match the OCI tag
game: minecraft-java                       # required, free-form game family identifier
categories: [Sandbox, Survival]            # optional, catalog groupings; a module may have several
summary: Vanilla / Paper / Forge / Fabric  # required, one-line description for the card
homepage: https://minecraft.net            # optional
license: MIT                               # optional, SPDX identifier
gameplaneMinVersion: 0.1.0                   # optional, refuse install on older operators (example version)
icon: icon.png                             # optional, filename of the icon layer
```

Field rules:

- `name` is the canonical module identifier within a source. Two modules
  with the same `name` in the same `ModuleSource` are an error.
- `version` is the canonical version string and **must** match the OCI tag
  the bundle is pushed under.
- `categories` groups the module in the dashboard's Modules catalog. A module
  may belong to several at once — Minecraft is reasonably Sandbox, Survival,
  Building, Modded and Creative. The dashboard builds its filter chips from
  the distinct values across installed/available modules, so naming a new
  category here creates its filter button with no frontend change; a module
  appears under every chip it declares. Values are free-form, but the official
  modules stick to this canon:

  **Survival · Sandbox · Shooter · Simulation · Building · Adventure · Horror ·
  Co-op · PvP · Modded · Creative**

  Chips dedupe case-insensitively, so `Survival` and `survival` do not both
  appear. When `categories` is omitted, the dashboard falls back to a
  best-effort heuristic on the `game` slug, and finally to "Other".

  The singular `category: Sandbox` is still accepted for bundles authored
  before this field became a list; it is normalized to `[Sandbox]` on parse.
  New modules should use `categories`.
- `gameplaneMinVersion` is checked at install time against the operator's
  build version; a module that needs a newer operator fails the `Module`
  reconcile with an `IncompatibleOperator` condition. The check is skipped
  for `dev`/unversioned operator builds.

## Bundle format (OCI artifact)

A module bundle is a single OCI artifact:

| Layer            | Required | Media type                                            |
| ---------------- | -------- | ----------------------------------------------------- |
| `module.yaml`    | yes      | `application/vnd.gameplane.module.metadata.v1+yaml`     |
| `template.yaml`  | yes      | `application/vnd.gameplane.module.template.v1+yaml`     |
| `README.md`      | no       | `application/vnd.gameplane.module.readme.v1+md`         |
| `icon.png`       | no       | `image/png`                                           |
| `locales/<tag>.json` | no   | `application/vnd.gameplane.module.locale.v1+json`       |

Translations live in a `locales/` directory next to `module.yaml`. Each
`locales/<tag>.json` (for example `fr.json` or `pt-BR.json`) maps message ids to
`{"defaultMessage": "..."}` entries and becomes one layer titled
`locales/<tag>.json`. Run `gp-module i18n extract` to write the English
reference `locales/en.json` (every id with a translator description); it is
not shipped. `gp-module validate` checks translations against it. On install
the operator keeps the valid entries, drops invalid ones, and reports them on
the GameTemplate as the `LocalesValid` condition and a Warning event; they never
fail the install.

Every module source carries the same files:

| Source | Where `locales/<tag>.json` lives |
| --- | --- |
| OCI | one layer per file (title `locales/<tag>.json`) |
| directory, local, git, HTTP archive | `locales/<tag>.json` in the module directory |
| upload | ConfigMap key `locales.<tag>.json`; an uploaded archive may contain `locales/<tag>.json`, counted in the 900 KiB bundle limit |
| `gp-module package --output` | the `.tar.gz` contains `locales/<tag>.json` (`en.json` excluded) |

A translation file larger than 900 KiB is not read, and neither is a
language that would take all of a bundle's translation files past 4 MiB
together (languages count in file-name order); the install still
succeeds and the `LocalesValid` condition shows `LocalesTooLarge` naming the
language. The condition reasons are `Valid`, `InvalidEntries`,
`LocalesTooLarge` and `WriteFailed`; when several apply, `WriteFailed` wins,
then `LocalesTooLarge`, then `InvalidEntries`. Warning
events fire only when the list of problems changes, not on every re-pull.

Message ids may contain upper case letters (for example
`config.MAX_PLAYERS.displayName`) and `~` as the reversible escapes `~0` and
`~1`. Run `gp-module i18n stamp` after translating to record the English text
each entry was made from in `locales/.review.json`; if the English text
changes later, `gp-module validate` warns with `locale-needs-review`.

Manifest:

- `mediaType: application/vnd.oci.image.manifest.v1+json`
- `artifactType: application/vnd.gameplane.module.v1+json`
- `config: { mediaType: application/vnd.gameplane.module.config.v1+json,
  data: "e30=" }` (the empty JSON object `{}` base64-encoded; we don't use
  the config for now but reserve it for future extensions)
- Each layer carries an `org.opencontainers.image.title` annotation set
  to the filename (`module.yaml`, `template.yaml`, …) so the puller can
  identify layers by name.

Reference shape: `<registry>/<repo>/<name>:<version>`. Push every bundle
with both its semver tag and a moving `latest` tag if it's the default
channel.

## Pushing a bundle

The repo ships `modules/build.sh` which wraps `oras` and pushes a bundle
from a `modules/<name>/` directory. Install `oras` (>= 1.2.0):

```sh
brew install oras                 # macOS
# or download from https://oras.land/docs/installation
```

Then:

```sh
# push every bundle in modules/ to a registry
make modules-push MODULE_REGISTRY=ghcr.io/gameplanepanel/gameplane-modules

# push a single module to a local kind registry
modules/build.sh push --registry localhost:5001 --name minecraft-java
```

Under the hood `build.sh` runs:

```sh
oras push \
  --artifact-type application/vnd.gameplane.module.v1+json \
  ghcr.io/gameplanepanel/gameplane-modules/minecraft-java:1.0.0 \
  module.yaml:application/vnd.gameplane.module.metadata.v1+yaml \
  template.yaml:application/vnd.gameplane.module.template.v1+yaml \
  README.md:application/vnd.gameplane.module.readme.v1+md \
  icon.png:image/png \
  locales/fr.json:application/vnd.gameplane.module.locale.v1+json
```

Private registries: log in once with `oras login <registry>`. The cluster
side uses a `kubernetes.io/dockerconfigjson` secret (referenced from
`ModuleSource.spec.oci.pullSecretRef`) — the same kind kubelet uses for
private images.

## Module sources

`ModuleSource` declares where modules come from. `spec.type` selects
the store; everything except OCI auto-discovers any directory holding
a `module.yaml` (use `spec.allow` to filter by name or glob). Sources
can be managed from the dashboard (admin) or applied as CRs:

```yaml
apiVersion: gameplane.local/v1alpha1
kind: ModuleSource
metadata: { name: community }
spec:
  type: git                  # oci | git | http | local | upload
  git:
    url: https://github.com/example/gameplane-modules
    ref: master              # branch or tag; the resolved commit is the digest
    subPath: modules         # optional scan root inside the repo
    secretRef: { name: gh-creds }   # optional, in operator.moduleNamespace
  allow: ["minecraft-*"]     # optional name filter (all types)
  refreshInterval: 30m
```

Per-type config:

| type | config | versioning | auth secret keys |
|---|---|---|---|
| `oci` | `oci.url` + explicit `oci.modules` list | registry tags (semver) | dockerconfigjson via `oci.pullSecretRef` |
| `git` | `git.url`, `ref`, `subPath` | one stream: `module.yaml#version` at the ref; digest = commit | `token` or `username`+`password` (https); `ssh-privatekey` + `known_hosts` (ssh, both required) |
| `http` | `http.url` to a `.tar.gz`/`.zip` | one stream; digest = content hash | `token` (Bearer) or `username`+`password` (Basic) |
| `local` | `local.path` under the operator's `--module-local-root` mount (Helm: `operator.localModules`) | one stream; digest = content hash | — |
| `upload` | none — indexes uploaded bundles | one stream; digest = content hash | — |

**Network safety.** The operator fetches `git`/`http` sources through a
guard that refuses link-local, cloud-metadata (`169.254.169.254`),
unspecified, and multicast destinations — so a source can't be aimed at the
instance-metadata endpoint to steal the operator's credentials. Private and
loopback addresses are allowed, because self-hosted GitLab/Harbor and a
local kind registry legitimately live there.

### Module source credentials

The panel requires a primary administrator to link a credential to a new
Git, HTTP or OCI source, change the destination or replace the reference.
This includes adding a source again after removing it. A source editor can
keep an existing link when the source and recipient stay the same. These
panel permissions apply in addition to the operator's destination checks.

For a private Git or HTTP source, an administrator authorizes the destination
on the referenced Secret in `operator.moduleNamespace` (the release namespace
by default). For the Git source above, annotate its existing credential with
the exact repository URL, including the path and any `.git` suffix.

```sh
kubectl -n gameplane-system annotate secret gh-creds \
  gameplane.local/git-source-url=https://github.com/example/gameplane-modules
```

For an HTTP archive, set `gameplane.local/http-source-url` to the exact
`spec.http.url`. For Git over HTTPS or SSH, set `gameplane.local/git-source-url`
to the exact `spec.git.url`, preserving the SSH URL spelling. The operator
rejects a missing or mismatched annotation before fetching. When moving a
source, update its URL and the corresponding Secret annotation together.
An HTTP archive may redirect to a pre-signed download. Only the initial
request carries the Secret's Authorization header. For authenticated Git,
configure the final repository URL directly.

### Uploaded bundles

Publishing a new package takes `moduleSources:read` and
`moduleSources:upload` in the selected cluster. The builder also requires
draft authoring access. Downloading the archive leaves the cluster unchanged.

**Treat a replacement as an upgrade.** The operator can apply a new image or
command when the bundle digest changes, even under the same version. All
upload sources on a cluster share the same bundles. For example, if you
installed `mygame` from source A as `prod`, publishing `mygame` to source B
can change the template for `prod`. Both the preview and the write require
`modules:upgrade`, `modules:catalog:read` and `modules:installed:read`
in that cluster as well. This applies even to a first panel upload over a
hand-applied package, a pending installation or a pinned version or digest.
A digest pin still prevents the operator from applying different bytes.
Uninstall all references before removing an uploaded package.

Keep source editors and upstream publishers within the same trust boundary.
Changing a referenced source's location, signing policy or selection of an
installed package also requires upgrade access. Editors can still adjust
the refresh interval or select unrelated packages. To retain keyed OCI
verification, include the `verify` object on updates. Omitting its
`requireTransparencyLog` field preserves an existing requirement.
Only set it to `false` when you intend to disable that check.

`type: upload` sources index ConfigMaps labeled `gameplane.local/module-upload: "true"`.
On combined installations the chart sets the operator's
`--module-configmap-namespace` to the API credentials namespace.
**Upload module** calls `POST /modules/sources/{name}/upload` with a tar.gz or
zip archive. Keep the archive and the unpacked bundle files within 900 KiB.

For a canary, publish to a separate test cluster. A second upload source
shares the package. Keep the previous archive for recovery. A version pin
can stop resolving after a replacement, and the same version can carry
changed bytes. Verify the synchronized digest before updating production.

For a hand-applied ConfigMap, use `data` for plain text or `binaryData`
for base64-encoded file contents. Use each file key only once. For the panel
to replace the package, the ConfigMap name must be `module-upload-` followed
by the name in `module.yaml`. Include both labels below and use the same
package name in `gameplane.local/module-name`. Avoid duplicate ConfigMaps
for a package. Direct Kubernetes writes bypass panel permissions, so restrict
write access to this namespace.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: module-upload-mygame
  namespace: gameplane-system-credentials
  labels:
    gameplane.local/module-upload: "true"
    gameplane.local/module-name: mygame
binaryData:
  module.yaml: <base64>
  template.yaml: <base64>
```

## Installing a module

Once a `ModuleSource` is configured (Helm chart ships a default one
pointing at `ghcr.io/gameplanepanel/gameplane-modules`), modules show up in the
**Modules** page of the dashboard. Click **Install** to create a
`Module` resource:

```yaml
apiVersion: gameplane.local/v1alpha1
kind: Module
metadata:
  name: minecraft-java          # becomes GameTemplate name
spec:
  source:
    name: default               # ModuleSource name
  name: minecraft-java
  version: 1.0.0                # omit to track the source's latest
```

The operator pulls the artifact, parses `module.yaml` + `template.yaml`,
and creates a `GameTemplate` owned by this `Module`. Deleting the
`Module` deletes the `GameTemplate`. The operator refuses to delete the
module while any `GameServer` references the template; the UI surfaces
this as a clear "still in use by N servers" message. Kubernetes also refuses
to delete a `GameTemplate` itself while a `GameServer` uses it, whether the
request comes from the dashboard, `kubectl` or a GitOps tool.

If a `Module` fails to upgrade (pull error, bad signature, incompatible
operator), the previously-installed `GameTemplate` keeps running unchanged;
`status.previousVersion` records the last-known-good to roll back to by
re-pinning `spec.version`. A `Module` moves between these phases:

```mermaid
stateDiagram-v2
    [*] --> Pending: WaitingForCatalog or NoVersionAvailable
    Pending --> Pulling: catalog entry and version found
    Pulling --> Ready: bundle verified and GameTemplate applied
    Pending --> Failed: SourceNotFound, SourceConfig, VerifyConfig, VersionUnavailable
    Ready --> Failed: SourceNotFound, SourceConfig, VerifyConfig, VersionUnavailable
    Pulling --> Failed: PullFailed, SignatureInvalid, DigestMismatch, IncompatibleOperator, ApplyTemplate
    Failed --> Pulling: spec change (retries at the same generation stay Failed)
    Ready --> Pulling: spec.version or spec.digest changed
```

### Verifying and pinning bundles

Pin production `Module.spec.version` to avoid following catalog updates across
the fleet. Servers default to automatic template adoption; opt into
`GameServer.spec.templateRollout.policy: OnRequest` before installing a new
version to admit each server separately. See [template adoption and rollback](template-rollouts.md)
for baseline upgrade behavior, exact revision requests, retained PVCs and the
difference between reverting a runtime and restoring application data.

Two independent, opt-in controls harden the supply chain for OCI modules:

**Digest pin** (`Module.spec.digest`) refuses to install unless the resolved
bundle's digest matches exactly — defeating a tag that was moved to point at
new content. Set it to the OCI manifest digest shown in the catalog:

```yaml
spec:
  source: { name: default }
  name: minecraft-java
  version: 1.0.0
  digest: sha256:abc123…        # install fails (DigestMismatch) on any drift
```

**Signature verification** (`ModuleSource.spec.verify`, OCI sources only)
requires every bundle from the source to carry a valid [cosign][cosign]
signature before it is installed. A bundle that is unsigned or signed by the
wrong key/identity fails the install with a `SignatureInvalid` condition.
Keyed:

```yaml
apiVersion: gameplane.local/v1alpha1
kind: ModuleSource
metadata: { name: trusted }
spec:
  type: oci
  oci: { url: ghcr.io/gameplanepanel/gameplane-modules, modules: [{ name: minecraft-java }] }
  verify:
    key: { name: cosign-pub }    # Secret in the operator namespace,
                                 # public key under data "cosign.pub"
```

Keyed verification checks the signature offline by default. Add
`requireTransparencyLog: true` to also require Sigstore (Rekor) inclusion
evidence, so a bundle only installs if its signing event was publicly logged —
which is what makes misuse of a stolen key detectable:

```yaml
  verify:
    key: { name: cosign-pub }
    requireTransparencyLog: true   # needs outbound access to the sigstore
                                   # trust root; leave off when air-gapped
```

It is off by default because a keyed signature is complete without a log entry,
and requiring one would break air-gapped clusters and any private registry
whose bundles are signed offline. The official bundles are logged, so enabling
it against them works. The proof bundled with the signature is checked offline —
there is no live log query per install. The setting has no effect on keyless
verification, which always enforces the log.

Keyless (Fulcio certificate identity) — for sources whose author signs with a
CI OIDC identity instead of a key. The operator needs outbound access to the
sigstore trust root and Rekor:

```yaml
  verify:
    keyless:
      issuer: https://token.actions.githubusercontent.com
      identity: https://github.com/<org>/<repo>/.github/workflows/release.yaml@refs/tags/v1.0.0
```

The official Gameplane bundles are **keyed**-signed (see
[Signing official bundles](#signing-official-bundles) below), so verify them
with the keyed form above. Their signatures are also recorded in the public
Rekor log, but the operator's keyed path checks the signature offline and does
not require log inclusion — so this stays air-gap friendly.

`spec.verify` is rejected on non-OCI sources (cosign signatures are an OCI
concept); `git`/`http`/`local`/`upload` rely on the content digest plus a
`Module.spec.digest` pin instead.

[cosign]: https://docs.sigstore.dev/cosign/overview/

### Signing official bundles

The official `modules/*` bundles are signed by the release pipeline (ECDSA
P-256 key) and recorded in the public Sigstore Rekor transparency log. The
operator's keyed verify path is deliberately **offline** (no Fulcio/Rekor
connectivity required), which keeps air-gapped and self-hosted clusters
functional.

**One-time key setup (maintainer).** Generate a project signing key and store
the halves in the right places — the private key never leaves CI secrets, the
public key ships to users:

```sh
cosign generate-key-pair                 # writes cosign.key (private) + cosign.pub
# CI secrets (Settings → Environments → release-signing): paste each file
#   COSIGN_PRIVATE_KEY = <cosign.key>    COSIGN_PASSWORD = <the passphrase>
# Commit cosign.pub as signing/cosign.pub — CI drift-checks it against the
# private key on every publish, and it ships as a release asset.
```

The `release.yaml` `modules` job runs `modules/build.sh push --sign
--tlog-upload` on every `v*` tag, pushing each bundle to
`ghcr.io/<owner>/gameplane-modules` and signing it by digest with public Rekor
log recording. The default (no `--tlog-upload`) keeps signing local/offline for
air-gapped authoring. Signing is mandatory: a missing `COSIGN_PRIVATE_KEY`
fails the job rather than publishing unsigned bundles.

**Verifying the official source (operator).** Signing is an OCI concept, so it
applies to the default `type: oci` source. Verification is on by default and
the official module-signing public key already ships in the chart's
`defaultModuleSource.oci.verify.cosignPublicKey`, so these are the values an
install already has:

```yaml
# values.yaml
defaultModuleSource:
  type: oci
  oci:
    verify:
      enabled: true
      # cosignPublicKey ships with the chart (the official ECDSA P-256 key,
      # same as signing/cosign.pub);
      # override it only to pin a different signer.
```

The chart writes the key to a `gameplane-module-cosign-pub` Secret in the
operator namespace and sets `spec.verify.key` on the default source.

**Signing your own bundles.** `build.sh --sign` works for any registry; set
`COSIGN_PRIVATE_KEY` (and `COSIGN_PASSWORD` if the key is encrypted) and point a
`ModuleSource.spec.verify.key` Secret at the matching public key:

```sh
export COSIGN_PRIVATE_KEY="$(cat cosign.key)" COSIGN_PASSWORD=…
modules/build.sh push --registry ghcr.io/you/your-modules --sign
```

## Anatomy of a `GameTemplate` spec

The CRD types in `operator/api/v1alpha1/gametemplate_types.go` are the
source of truth; this section documents every author-facing block. The
official modules are the canonical examples: **minecraft-java**
(env-versioned catalog, per-loader mod volumes, four registries,
env-mode modpacks), **valheim** (channel catalog, extract-mode BepInEx
mods, deps-mode Thunderstore packs), **terraria** (tag catalog, pty
console, per-loader mod volumes), **factorio** (tag catalog, pty console,
wizard-managed server-settings.json, portal registry), **palworld**
(wrapper channels, REST admin API console, pak mods). The full
catalog also includes 7-days-to-die, ark-survival-ascended,
ark-survival-evolved, arma-reforger, beammp, conan-exiles, core-keeper, cs2, dayz, dont-starve-together,
enshrouded, euro-truck-simulator-2, farming-simulator-25, fivem, garrys-mod,
left-4-dead-2, minecraft-bedrock, mount-and-blade-2-bannerlord, nuclear-option,
project-zomboid, rust, satisfactory, squad, team-fortress-2, the-isle,
tmodloader, unturned, v-rising, vintage-story, and minecraft-proxy (see [Game Coverage](game-coverage.md) for full protocol and testing status).

### Branding

```yaml
spec:
  icon: icon.png            # bundle file or URL/data-URI shown in the catalog
  categories: [Sandbox]     # optional, catalog groupings (mirrors module.yaml)
  accentColor: "#5b9a3e"    # CSS hex; tints this game's icon + accents
```

`categories` mirrors the `module.yaml` field and drives the Create-Server
template picker's category chips. Optional; the same fallback and legacy-scalar
handling apply. The two lists should agree — `module.yaml` feeds the Modules
catalog, `template.yaml` feeds the Create-Server picker, and they are read by
different code paths.

`accentColor` is how a module carries its own brand color into the
dashboard — the app no longer hardcodes a per-game palette, so a new
game shows the right color without any frontend change. Omit it for a
neutral default.

### Server permissions (`spec.serverAccess`)

Use [the permission catalog](../specs/039-per-server-access/contracts/permission-catalog.md#gametemplate-roles)
to propose a named command, a setting, a metric or a file operation. The
catalog includes a CS2 example. Give each permission a stable local ID.
Reference that ID in `baseRoleAdditions` to propose a grant for everyone
with a particular base role. Put optional suggestions in
`baseRoleRecommendations`. Use `roles` to offer a named bundle that a
membership manager can assign separately.

Run `gp-module validate` against the module directory. When declaring
`actions.run`, set `selector.actionId` to a unique ID in
`capabilities.actions`. An explicit permission takes precedence over the
[individual quick action suggestion](#actions) for that ID.
A `metrics.view` selector needs a unique `capabilities.status.metrics`
ID in `field`. Use the key from `configSchema[].name` for a setting,
including one exported under another `envName`. A field with `target: file`
is available through Game configuration only. Before delegating a command,
review its in-game effects and grant any matching player permissions.

Choose a literal data-relative path with `mode: exact` or `mode: subtree`.
An entire subtree includes files rendered into it by `configFiles`, so
choose a narrower path that excludes them. For Operator, keep maintenance
grants away from the data root, mod and plugin directories for every loader,
startup files, passwords and mod-controlled inputs. Document how the game
uses each file or setting in your module README.

A primary panel administrator previews and approves the declarations.
Only the bases you list receive additions. An optional recommendation needs
its own activation. Test a rollout with an existing server on its previous
revision. The panel compares the implementation in use on each server.
Changing a provider policy, backing field, command or loader path can suspend
the corresponding grants until a fresh review. Rolling back a change leaves
the suspension in place.

### Version catalog (`spec.versions`)

`spec.versions` declares the selectable game versions/flavors. The "New
server" wizard shows the catalog as a picker, and an existing server can
switch entries later from **Settings → Version** (the operator re-renders
the StatefulSet and restarts the pod on the new entry).

```yaml
# Digests elided for readability — both refs below must actually be pinned
# as repo:tag@sha256:…; see §Pinning images by digest.
image: itzg/minecraft-server:java21   # fallback when no version is selected
versions:
  - id: "1.21.4-paper"        # what GameServer.spec.version stores (≤ 40 chars)
    displayName: "1.21.4 · Paper"
    image: itzg/minecraft-server:java21   # full image ref for this entry
    loader: paper             # keys into capabilities.mods.loaders (below)
    gameVersion: "1.21.4"     # upstream token passed to mod registries
    default: true             # pre-selected in the wizard (one entry)
    env:                      # appended when selected
      - { name: TYPE, value: PAPER }
      - { name: VERSION, value: "1.21.4" }
```

How authors express "a version" is up to the image (all three styles are
used by the official modules):

- **env-versioned** — one image, per-entry `env` selects the software
  (minecraft-java: itzg `TYPE`/`VERSION`; the tag only pins the Java
  runtime);
- **tag-versioned** — the image tag *is* the game version (factorio:
  `stable`/`latest`/pinned; terraria: `tmodloader-*`);
- **channel** — entries select an upstream channel via env (valheim:
  `stable` vs `public-test`).

Semantics:

- `GameServer.spec.version` selects an entry by `id`; empty falls back to
  the `default: true` entry (else the first). An id that matches no entry
  **fails the server loudly** (phase `Failed`) instead of silently using
  the template image. `GameServer.spec.image` overrides whatever image
  the entry resolves to.
- Env precedence: template `env` < the entry's `env` < schema-resolved
  config < GameServer `spec.env`.
- **Each (version + loader) combination gets its own mod volume** —
  switching entries mounts that combo's PVC and leaves the others intact,
  so a Paper plugin set survives a detour through Fabric. See §Mods.
- Set `gameVersion` on every entry you can. Before a server saves a version
  change, the dashboard compares `gameVersion` and `loader`, and warns when the
  new version is older, the loader changes or the order is unknown.
- At most 64 entries; `loader` must match a key of
  `capabilities.mods.loaders` (or be absent/`vanilla`-style for entries
  with no mod manager). Use the registry's loader token verbatim (e.g.
  Modrinth's `paper`/`fabric`/`neoforge`) so browse filtering works.

### Custom version (`spec.customVersion`)

For users: [Custom game versions](custom-game-versions.md).

`spec.customVersion` (spec 050) lets a user run a game version that is not
in `spec.versions`: the wizard and **Settings → Version** show a **Custom
version** choice where the user types the version (for example `1.7.10`)
and picks a loader. The server then runs as if that version were a
catalog entry: its image comes from the range that covers the version, its
env is the loader's `env` followed by `<versionEnv>=<version>`, and it gets
its own mod volume. minecraft-java declares it like this (digests elided):

```yaml
customVersion:
  displayName: Custom version          # optional label of the choice
  placeholder: "1.7.10"                # optional example in the empty field
  pattern: '^(1\.[0-9]{1,2}(\.[0-9]{1,2})?(-(pre|rc)-?[0-9]{1,2})?|[2-9][0-9]\.[0-9]{1,2}(\.[0-9]{1,2})?(-(snapshot|pre|rc)-?[0-9]{1,2})?|(1[1-9]|2[0-5])w[0-9]{2}[a-z])$'
  versionEnv: VERSION
  loaders:
    - { loader: vanilla, displayName: Vanilla, env: [{ name: TYPE, value: VANILLA }] }
    - { loader: forge,   displayName: Forge,   env: [{ name: TYPE, value: FORGE }] }
  images:                              # releases: first range whose `below` is above the version
    - { below: "1.17",   image: itzg/minecraft-server:java8-multiarch }
    - { below: "1.20.5", image: itzg/minecraft-server:java17 }
    - { below: "26",     image: itzg/minecraft-server:java21 }
    - { image: itzg/minecraft-server:java25 }   # last entry: no bound
  snapshotImages:                      # weekly snapshots (YYwNNx), bounds YYwNN
    - { below: "21w19", image: itzg/minecraft-server:java8-multiarch }
    - { below: "24w14", image: itzg/minecraft-server:java17 }
    - { image: itzg/minecraft-server:java21 }
```

The API, operator and `gp-module validate` share the version resolver and
the checks on environment variables.

- The typed version must fit in 32 characters. Use a loader ID of at most
  40 lowercase letters, digits and internal hyphens. Use a shell variable
  name of at most 128 characters for `versionEnv`. Reserve it for the
  version. The validator rejects a name used for a password, an RCON or
  registry credential, a mod ID list or a modpack variable. A loader can
  still supply a fixed default such as `TYPE` that a pack overrides.
- `pattern` is anchored (`^…$`) and uses only syntax Go and JavaScript
  read the same way: no inline flags (`(?i)`), named groups, `\A`, `\z`,
  `\Q…\E`, `\p{…}` or `[[:class:]]`. The dashboard checks the typed
  version with the same pattern.
- A release (`1.7.10`, `1.21-pre1`, `26.1-snapshot-1`) is ordered on its
  numbers only, so a pre-release uses its release's image; missing numbers
  count as 0 (`1.17` = `1.17.0`). A weekly snapshot (`24w14a`) uses
  `snapshotImages`; without it, weekly snapshots are refused.
- Bounds strictly increase and the last entry of each list has no
  `below`, so every accepted version has an image. Every image is pinned
  by digest.
- Loaders are unique. A loader that keys `capabilities.mods.loaders` gives
  the custom version a mods volume (`cmods-…`, separate from every catalog
  volume); a loader no catalog entry or mods entry knows is a warning.
- `GameServer.spec.customVersion {version, loader}` is never set together
  with `spec.version`. Whether the version exists upstream is not checked.

### Pinning images by digest

**Every image a user can get without choosing must be pinned to a digest.**
`validate.py` enforces this, and CI fails a module that breaks it.

```yaml
image: itzg/minecraft-server:java21@sha256:f71555873bdaa6…   # required form
```

Write the readable `repo:tag@sha256:…` form rather than a bare
`repo@sha256:…`. Kubernetes resolves by the digest either way — the tag is
decorative and carries no guarantee — but it keeps the ref legible in the
dashboard and in `kubectl describe`, and it is what the refresh tooling
re-resolves against.

*Why:* a floating tag means a pod restart can swap the game binary under a
live world, with no version bump and no changelog. This is not hypothetical.
`passivelemon/terraria-docker:terraria-latest` moved from Terraria 1.4.4.9 to
1.4.5.6, changed the network protocol version, and broke the e2e Terraria bot
— the first anyone knew of it was a red CI job.

What the rule requires, exactly:

| Field | Requirement |
|---|---|
| `spec.image` | **must** be pinned (ERROR) — it runs when no version is selected |
| a `default: true` version entry | **must** be pinned (ERROR) — it runs when the user doesn't choose |
| any other version entry | pinned by default; may float if marked (WARN) |

A non-default entry may deliberately keep moving. Mark its image line and the
pinner will leave it alone:

```yaml
  - id: latest
    displayName: "Experimental channel"
    image: factoriotools/factorio:latest  # gameplane:floating
```

Use this only where tracking upstream *is* the entry's purpose and its
`displayName` makes the drift obvious — factorio's "Experimental channel",
terraria's "tModLoader latest preview". Selecting one is then the user's
explicit, labelled choice rather than a silent default.

Pinning is mechanical; don't hand-write digests:

```sh
make module-pin        # re-pins every modules/*/template.yaml in place
```

It resolves each tag through the registry's standard bearer-token flow (any
OCI registry, not just Docker Hub), preserves the templates' comments, and
leaves any ref it cannot resolve untouched rather than guessing. The digest it
writes is the **tag manifest's** digest. For a multi-arch image, this is the
index digest covering the platforms the publisher advertises.

The pinner also bumps the patch version of each module whose pin moved, in both
`module.yaml` and `spec.version` in `template.yaml`, because installs only pick
up a changed template when the module version changes. If a module's two
versions disagree or are not plain `X.Y.Z`, it writes nothing for that module
and the run fails.

If every supported game version requires one worker architecture, set
`spec.requiredNodeArchitecture` on the GameTemplate. For example, use `amd64`
for a game that needs the Gameplane SteamCMD base. Verify the actual installer
and server on that architecture. Kubernetes intersects the resulting
`kubernetes.io/arch` requirement with the server's placement and the operator's
worker policy. Set the module's `gameplaneMinVersion` to a release that enforces
the field so older operators reject the bundle.

Because pinning stops upstream releases from arriving on their own, the
`GameplanePanel/module` repo runs `refresh-pins.yml` weekly to re-resolve every
pin and open a PR. It never auto-merges: each changed digest is a game binary
that changes for every server on its next restart, which is exactly the event
worth a human's attention.

`make module-pin` re-resolves every module in the catalog and is meant for
that periodic refresh job, not for pinning the one module you're authoring.
To pin a single `spec.image` by hand, resolve the tag to a digest with
`docker buildx imagetools inspect <image>` or `crane digest <image>` and
append `@sha256:<digest>` to the image reference yourself.

### Config schema → wizard

Declared `configSchema` fields become inputs in the "New server"
wizard. At reconcile time the operator resolves the server's
`spec.config` against this schema and sets each resolved value as an
env var on the game container.

```yaml
configSchema:
  - name: MAX_PLAYERS
    displayName: Max players
    type: int
    default: "16"
  - name: DIFFICULTY
    type: enum
    enum: [easy, normal, hard]
    default: normal
  - name: SERVER_PASS
    displayName: Password
    type: password
  - name: MAX_MEMORY
    displayName: JVM max heap
    type: string
    default: ""
    autoFromMemoryLimit:
      percent: 75
```

#### Editing configuration after creation

`configSchema` is not only used by the "New server" wizard: the server's
**Settings > Game configuration** section renders the same schema, so every
field stays editable after the server exists. Rules to keep in mind when
writing or revising a module:

- By default, changing a config value rolls the game Pod. On an environment
  field, set `applyOnRestart: true` to stage edits and clears for the next
  container start. Kubernetes reads the value from the server's config Secret
  each time it starts the container. An unset optional field has no Secret
  key. The field's `name` must be a valid Secret key: at most 253 characters,
  using letters, digits, `-`, `_`, or `.`, excluding `.` and any `..` prefix.
  `envName` changes the exported variable, not this Secret key.
  Admission rejects invalid keys. The reconciler also checks keys from
  previously admitted template revisions before creating resources.
  A rendered file may interpolate the same field. The config init
  container copies that file at the next Pod start. A container restart within
  the same Pod refreshes its environment and keeps its existing files.
- Update the Gameplane CRDs and operator before installing a template that
  opts in. Adopting the new environment references on an existing server can
  roll the Pod once. See [template rollouts](template-rollouts.md) to schedule
  adoption. Unmarked fields and other Pod template edits can still roll it.
- Only values that differ from your `default` are stored in the server's
  `spec.config`; an unset key means "use the default" (or the
  `autoFromMemoryLimit` value), so changing a default in a later template
  version flows to servers that never overrode it.
- `password` values are write-only in the dashboard: the API never returns a
  stored password, and the form shows an empty "Unchanged" input.
- Integer bounds are inclusive. For strings and passwords, `minLength`
  and `maxLength` count UTF-8 bytes. Removing an override restores the
  template default. A required field must still resolve to a value.
  The operator uses Go's `strconv.ParseBool` for booleans. Prefer
  `"true"` and `"false"` in module examples.
- **Removing or renaming a field orphans it.** A server that stored a value
  for the old name keeps that key in `spec.config`, and the operator rejects
  unknown keys: the server reports `invalid config: unknown config keys ...`
  and does not roll out changes until the key is removed. The Game
  configuration section lists such keys under "No longer in the template"
  with a Remove button. Prefer adding a new field and keeping old ones for a
  release, or document the rename in your module's upgrade notes.

#### Automatic computation from memory limit (`autoFromMemoryLimit`)

When a field's value is not supplied by the user or a default, `autoFromMemoryLimit`
computes it from the game container's effective memory limit:

```
floor(limit × percent / 100), rendered as whole mebibytes with an "M" suffix
```

This is useful for game memory settings (JVM heap, engine config) that should
scale with whatever resources the server was given:

```yaml
configSchema:
  - name: MAX_MEMORY
    displayName: JVM max heap
    description: Leave empty to size it automatically to 75% of the container memory limit.
    type: string
    autoFromMemoryLimit:
      percent: 75
  - name: INIT_MEMORY
    displayName: JVM initial heap
    type: string
    autoFromMemoryLimit:
      percent: 75
```

With `limits.memory: 4Gi` and `percent: 75`, both fields compute to `3072M`
(75% of 4096 MiB). Resizing the server's memory updates the computed values
on the next restart.

**Rules:**

- `autoFromMemoryLimit` is used only when neither `spec.config[field]` nor
  `default` provides a value — explicit values always win.
- When the template has no memory limit, the field is left unset (no default
  applied).
- The rendered value is a whole number of mebibytes with an `M` suffix
  (e.g., `3072M`).

Real-world example: Minecraft (Java Edition) sizes the JVM heap to avoid
OOM kills. The heap should leave headroom for non-heap JVM memory (metadata,
stacks, etc.), so 75% of the container limit is a safe heuristic:

```yaml
resources:
  limits:
    memory: 4Gi    # 4096 MiB

configSchema:
  - name: MAX_MEMORY
    displayName: JVM max heap
    type: string
    autoFromMemoryLimit:
      percent: 75  # → 3072M
```

| Field | Type | Min | Max | Notes |
|-------|------|-----|-----|-------|
| `percent` | int32 | 1 | 100 | percentage of memory limit |

Materialization rules:

- **Defaults apply at reconcile time.** A key absent from
  `spec.config` resolves to its `default`, so `kubectl apply` of a
  bare GameServer behaves exactly like the wizard (which pre-fills
  defaults).
- **Empty optional values are skipped** — no env var is set at all,
  letting the game image fall back to its own default. "Leave blank
  for an open server" means *unset*, not `PASSWORD=""`.
- **Validation is strict.** Unknown keys, enum violations,
  unparseable `int`/`bool` values, and empty `required` fields fail
  the GameServer (phase `Failed`, message on the `Ready` condition)
  instead of materializing a pod that ignores user intent. Fixing
  `spec.config` recovers automatically.
- **Keep credentials private.** Declare `type: password` for credentials.
  For environment fields the operator writes the value to the owned
  `<server>-config` Secret and uses `secretKeyRef`. It applies that rule
  to fields feeding `rcon.passwordEnv` or a provider's `apiKeyEnv` too.
  Use a valid Kubernetes Secret key for each such field. Keep passwords
  out of defaults, examples, choices and placeholder text.
- Before changing a populated password field's target, console variable or
  provider, clear the protected value on the old revision. Apply the revision,
  then supply a fresh credential for that recipient. Check raw environment
  overrides as well. Reusing a credential variable for a modpack project ID
  prevents legacy pack discovery.
- **Ordinary environment precedence** runs from template and version
  defaults to schema-resolved config and then explicit `spec.env` values.
  Gameplane reserves managed content and console variables. Select packs,
  IDs and passwords through their dedicated controls.
- **`target: file` fields feed `configFiles` templates** instead of
  becoming env vars — see the next section.
- **`envName` exports a field under another env var name.** By default
  the env var is named after the field. Set `envName` when the image
  reads a different variable than your config key, for example to fix a
  wrong mapping without renaming the key (renaming orphans stored
  values, see above). The value in `spec.config` stays under `name`;
  only the container env var changes. Two env fields may not export the
  same variable when either one sets `envName`.

  ```yaml
  - name: WHITELIST_ENABLED      # config key, unchanged
    displayName: Enforce whitelist
    type: bool
    default: "false"
    envName: ENABLE_WHITELIST    # what the itzg image reads
  ```

### Config files

Games that read a config *file* instead of env vars (for example
Factorio's `config/server-settings.json`) declare
`configFiles`: a list of files the operator renders from the resolved
config values and places under `storage.mountPath` before the game
starts.

```yaml
configSchema:
  - name: MOTD
    type: string
    default: Welcome!
    target: file          # consumed by templates below, never an env var
  - name: SERVER_PASS
    type: password
    target: file
configFiles:
  - path: serverconfig.txt          # relative to storage.mountPath
    template: |
      motd={{ .Values.MOTD }}
      {{ if .Values.SERVER_PASS }}password={{ .Values.SERVER_PASS }}{{ end }}
      world={{ .Server.Name }}
```

`template` is a Go [`text/template`](https://pkg.go.dev/text/template)
rendered with:

- **`.Values`** — every `configSchema` field name mapped to its
  resolved value. Unset optional fields are present as `""`, so
  `{{ if .Values.X }}` guards work; referencing a name outside the
  schema fails the GameServer (`missingkey=error`). Env-target values
  are available too — a value may drive both an env var and a file.
- **`.Server`** — `.Name` and `.Namespace` of the GameServer.

Rules and semantics:

- **Paths are relative to `storage.mountPath`.** Absolute paths,
  `..` segments, unclean paths, and duplicates fail the GameServer.
- **Rendered files live in an owned `<server>-files` Secret** —
  always a Secret, never a ConfigMap, because any template may embed
  a password value.
- **Files are copied onto the data volume by a `config-init`
  container on every pod start.** The operator's rendering wins:
  manual edits to these paths (e.g. via the dashboard's Files tab)
  are overwritten on the next restart. Games may freely rewrite the
  files at runtime — the copy is plain data on the PVC, not a
  read-only mount.
- **The copy runs as root (busybox).** Non-root game images that
  rewrite their config need permissions compatible with root-owned
  files.
- **Changes roll the pod.** Rendered contents are part of the config
  hash, so editing a template or a file-target value restarts the
  server with the new file.
- **Failures are strict.** A parse error, a missing key, or a
  file-target value supplied while the template declares no
  `configFiles` fails the GameServer (phase `Failed`, message on the
  `Ready` condition) instead of silently dropping user intent.

### RCON

The console protocol is selected via `rcon.protocol`. Ten protocols are
supported: `source`, `telnet`, `websocket`, `battleye`, `satisfactory`,
`palworld`, `nuclearoption`, `rest`, `cli`, and `none`. Each game's template declares the one(s) it uses.

#### Source (Valve / Minecraft)

Source-protocol games (Minecraft, CS2, other Valve engine titles):

```yaml
rcon:
  protocol: source
  port: 25575
  passwordEnv: RCON_PASSWORD   # env the game image reads the password from
```

#### Telnet (raw line-based TCP)

Games whose remote console is a raw line-based TCP/telnet session (7 Days
to Die is the reference implementation: connect, send the password as a
line, send a command as a line, read back whatever the server prints):

```yaml
rcon:
  protocol: telnet
  port: 8081
  passwordEnv: TELNET_PASSWORD
```

The agent's telnet client has no message framing to work with — it infers
"reply complete" from a short quiet period on the socket rather than a
length prefix or terminator, so a command that prints nothing at all
still returns (empty output) rather than hanging.

#### WebSocket (Rust WebRcon)

Rust's Facepunch WebRcon protocol (requires `+rcon.web 1` on the game server):

```yaml
rcon:
  protocol: websocket
  port: 28016
  passwordEnv: RCON_PASSWORD
```

#### BattlEye (UDP with checksums)

BattlEye RCon protocol used by DayZ and Arma-family engines (UDP, with
checksum-framed packets and a mandatory client-side keepalive):

```yaml
rcon:
  protocol: battleye
  port: 2305
  passwordEnv: BE_PASSWORD
```

#### Satisfactory (HTTPS function-call API)

Satisfactory Dedicated Server's HTTPS function-call API (POST `/api/v1`
with a JSON `"function"` body, bearer-token auth after a `PasswordLogin`
call):

```yaml
rcon:
  protocol: satisfactory
  port: 7777
  # NOT env-injected: the admin claims the password in-game once, then writes
  # it here (path is relative to the game's /config data mount).
  passwordFile: gameplane/rcon-admin-password
```

**Caveat:** Satisfactory's admin password cannot be injected by the operator
at startup — it must be set once **in-game** by the admin before the API
becomes available, which is why this is the one console that uses
`passwordFile` rather than `passwordEnv`. See the Satisfactory module's
README for the manual one-time claim procedure.

#### Palworld (REST admin API)

Palworld Dedicated Server's REST admin API (plain HTTP, not HTTPS; GET/POST
under `/v1/api/...`, HTTP Basic auth with username `admin` on every request).
Palworld's upstream deprecated its source RCON protocol in favor of this
REST API, which supports a real players list and preserves formatting in
announcements:

```yaml
rcon:
  protocol: palworld
  port: 8212
  passwordEnv: ADMIN_PASSWORD
```

#### NuclearOption (JSON request/response)

NuclearOption is a length-prefixed JSON request/response protocol on a
dedicated pod-local remote-command port with no authentication:

```yaml
rcon:
  protocol: nuclearoption
  port: 7779
  authentication: false
```

#### REST (Generic HTTP admin API)

Generic HTTP/JSON administrative console APIs (e.g. FiveM txAdmin or Farming
Simulator 25 web admin). The agent issues HTTP POST requests with either
bearer token / `X-TxAdmin-Token` or HTTP Basic credentials, parsing output
from JSON envelopes or raw response bodies:

```yaml
rcon:
  protocol: rest
  port: 40120                     # txAdmin default port (or 8080 for FS25)
  passwordEnv: TXADMIN_TOKEN     # or passwordSecretRef
```

The agent automatically selects the appropriate adapter based on game identifier or port:
- `fivem` (port 40120): txAdmin API (`POST /fxserver/commands`) with `X-TxAdmin-Token` and `Authorization: Bearer`.
- `farming-simulator-25` (port 8080): Web admin API (`POST /api/console`) with HTTP Basic auth.
- Generic REST: `POST /api/command` with JSON `{"command": "<cmd>"}`.

#### CLI (Container Stdin / Local Execution)

Console access over the container's stdin/PTY or local process execution.
Per the resolution recorded in `specs/done_015-top-steam-game-modules/OPEN-DECISIONS.md` (Option A):
- The web dashboard console continues to attach directly via Kubernetes pod-attach / PTY (`consoleMode: pty`).
- The agent executes lifecycle stop sequences, health checks, and scheduled commands locally via standard input (Unix FIFO pipe or local process execution) without requiring remote TCP networking or an external password secret:

```yaml
rcon:
  protocol: cli
consoleMode: pty
```

#### No console

For games with no usable remote console, set `protocol: none`. See
`consoleMode: pty` below for stdin-driven games that accept console
commands over standard input.

```yaml
rcon:
  protocol: none
```

#### Password handling

The operator mints a password secret per GameServer, injects it into the
game container via `passwordEnv`, and mounts the same value for the agent
— the dashboard's console tab (and every RCON-backed capability) then
works automatically.

If the template's `configSchema` also has an env field that exports the
same variable as `passwordEnv` (for example a `RCON_PASSWORD` password
field), a value the user types there becomes the server's RCON password:
the operator stores it in the `<server>-rcon` Secret, so the game and the
agent still agree. The field's `default` is never used for this, and
clearing the field switches back to a freshly generated password.

#### Password source precedence

When the game image manages its own RCON password file (e.g., Factorio's
`config/rconpw`), use `passwordFile` instead of `passwordEnv`:

```yaml
rcon:
  protocol: source
  port: 25575
  passwordFile: config/rconpw  # path relative to the game data mount
```

In this mode, the operator does not generate a Secret or inject any env var.
The agent reopens the file on every connection. Use a regular file of at most
1 MiB on the game data volume. Resolving game-managed files requires Linux 5.6+
and any relative symlinks must stay on that volume.

The password source is chosen by precedence: `passwordSecretRef` (external
Secret) > `passwordFile` (game-managed) > operator-generated Secret (default).

| Mode | Use case | Secret injected | Env var | Example |
|------|----------|-----------------|---------|---------|
| operator-generated (default) | Operator controls the password | Yes (auto-created) | Via `passwordEnv` | Minecraft with `RCON_PASSWORD` |
| `passwordSecretRef` | Use external credentials | Yes (external) | Via `passwordEnv` | Any game with your own Secret |
| `passwordFile` | Game manages the password | No | No | Factorio with `config/rconpw` |

`authentication` (default `true`) says whether the console requires a password at
all. Set `authentication: false` for a console with no authentication, such as
Nuclear Option's loopback-only remote-command port: the operator then mints no
password Secret, mounts nothing for the agent, and injects no password env var.
It cannot be combined with `passwordSecretRef`, `passwordEnv` or `passwordFile`
(the API rejects the combination). Modules that relied on the old implicit
no-password behaviour for `protocol: nuclearoption` must now set it explicitly.

For games without usable RCON set `protocol: none`. Real cases from the
official modules:

- the game simply has none (Valheim, Terraria);
- the image manages its own RCON password in a file the operator can't
  inject into — use `passwordFile` to read from the data volume.

#### Authorize an external RCON Secret

Before upgrading a server that uses `rcon.passwordSecretRef`, the Secret
owner must grant that GameServer access to the selected key. Add the grant
to the Secret in the server's namespace. For example, grant the server
`survival` access to the `console` key of `shared-rcon`:

```sh
server_uid=$(kubectl -n games get gameserver survival -o jsonpath='{.metadata.uid}')
kubectl -n games annotate secret shared-rcon "gameplane.local/rcon-server-${server_uid}=console" --overwrite
```

For a new GameServer, create the server first to obtain its UID. The
operator retries until the grant matches. Each server needs its own
annotation, including a server recreated with the same name. A template
that explicitly references `<server>-rcon` also requires a grant. Generated
credentials continue to work automatically.

Use a dedicated Secret. An unowned Secret can carry grants for several
servers. The generated name `<server>-rcon` also permits a Secret owned
solely by that GameServer. Leave the grant off automatically generated
passwords. Adding a grant reserves the Secret for explicit use and prevents
automatic rotation or removal. The operator checks the exact key, Secret UID,
resource version and type. A backup destination, tunnel credential, panel
service Secret or other server's credential cannot supply this password.

Removing the annotation blocks starts and pod-template updates that use the
reference. An existing GameServer can still stop. Its ordinary scale-down
keeps the existing pod template. Hostport and lifecycle recovery can still
fence the workload during shutdown. A pending cold wake can still be parked,
and its scheduling gate stays in place until the workload is authorized to start.
To retire a share, switch the server to
another credential, apply the template revision and wait for the old pods to terminate.
Then remove the annotation and rotate the retired credential.

### Console mode and game log

```yaml
consoleMode: pty              # attach to container stdin/stdout
logPath: /data/logs/latest.log   # agent tails this for the "Game log" view
```

With `rcon.protocol: none`, set `consoleMode: pty` if the server reads
commands on stdin (Terraria) — the Console tab then attaches
via the kubelet's pod-attach API instead. Without either, the tab shows
"no live console" and RCON-backed capabilities (players, quiesce,
actions, status) are reported unsupported.

`capabilities.lifecycle.stop` is the one exception: it works for
`consoleMode: pty` games too, since the operator (not the agent) drives
it — it writes the declared commands to the game container's stdin over
its own pod attach, the same mechanism as the Console tab, rather than
going through the agent's RCON connection. The operator picks the
transport per template: RCON when `rcon.protocol` isn't `none`, stdin
pod-attach when it's `none` and `consoleMode: pty`, and — if neither
applies — no graceful stop at all, so the server scales down immediately
on suspend/restart/stop instead of waiting out
`spec.stopGracePeriodSeconds` for a sequence it has no way to run.

### Shutdown time

For server owners: [Server shutdown time](server-shutdown.md).

The stop sequence runs only when Gameplane stops the server. When Kubernetes
removes the pod itself, for example on a node drain, the game gets SIGTERM and
a fixed time to save and exit before it is killed. That time is 30 seconds
unless the template asks for more:

```yaml
terminationGracePeriodSeconds: 120   # 1 to 600; Kubernetes default is 30
```

Set it when the game or its image needs longer than 30 seconds to save on
SIGTERM, or when the stop sequence only saves and leaves the shutdown to
SIGTERM. A game that exits sooner does not wait it out. A server owner can
override the value for one server, and a change applies at the server's next
start.

`logPath` is an absolute in-container path pointing the agent at the
game's own logfile. Omit it for games that log only to stdout; the Logs
tab's "Container output" source covers those.

### Security context

A template that sets no user runs as its image's own default user. That is often
root, so set a user whenever the image works with one: the game then runs under
the Restricted profile. Set a positive `fsGroup` with it: a template that sets a
user without one is refused on a default install. An install with `podSecurity.enforceRestricted=true`
refuses templates without a positive `runAsUser` and `fsGroup`; see
[pod security](security.md#pod-security).

Some game images refuse to run as root or require a specific uid. Use
`spec.security` in the template to set the module default for the pod and
container security context:

```yaml
security:
  runAsUser: 25000        # uid the game container runs as
  runAsGroup: 25000       # gid the game container runs as
  fsGroup: 25000          # gid the kubelet chowns the data volume to
```

The block is a default, not a lock. Every field is optional, and a server
owner can override any setting for one server (see
[Server security overrides](security.md#server-security-overrides)). Write the
default for the common case, and mark each value that breaks the game when it
changes as `risky` (see [Risky values](#risky-values)). When set, the operator applies these
values to the game container's `securityContext`; `fsGroup` is set on
the pod spec so the kubelet chowns mounted volumes on startup, letting
a non-root game user write to the PVC without additional init
containers.

Real-world example: ARK: Survival Ascended's image (mschnitzer/asa-linux-server)
runs the server as uid 25000 and cannot initialise Proton (the Windows
compatibility layer) as root — it fails with "Parent directory does not
exist" and the server never reaches readiness. Setting `runAsUser: 25000`,
`runAsGroup: 25000`, and `fsGroup: 25000` works around this:

```yaml
spec:
  security:
    runAsUser: 25000
    runAsGroup: 25000
    fsGroup: 25000
```

| Field | Type | Default | Min | Max | Notes |
|-------|------|---------|-----|-----|-------|
| `runAsUser` | int64 | omitted (image default) | 0 | 4294967295 | uid the game container runs as |
| `runAsGroup` | int64 | omitted (image default) | 0 | 4294967295 | gid the game container runs as |
| `fsGroup` | int64 | omitted (no chown) | 0 | 4294967295 | gid the kubelet chowns volumes to |
| `volumeOwnershipCheck` | enum | `OnlyWhenWrong` | n/a | n/a | `EveryStart` or `OnlyWhenWrong`; has an effect only when `fsGroup` applies |
| `risky` | object | omitted | n/a | n/a | marks settings a server owner should not change without a reason; see [Risky values](#risky-values) |

#### Ownership check

`volumeOwnershipCheck` controls how the kubelet re-applies `fsGroup` to the
data volume:

- `EveryStart` makes the kubelet re-apply the group to the volume's files on
  every start (pod `fsGroupChangePolicy: Always`). Use it when files inside the
  volume can end up owned by another uid between starts, for example files a
  helper process creates as root. The cost is a slower start on large volumes.
- `OnlyWhenWrong` (the built-in default) re-applies the group only when the
  volume root is not already owned by `fsGroup` (`OnRootMismatch`). Starts are
  faster, but files deeper in the volume keep whatever owner they have.

The built-in default changed to `OnlyWhenWrong`. A template with `fsGroup` used
to get the Kubernetes default, which re-applies the group on every start. Servers
that already run with an `fsGroup` pick up the new default at their next start.
Set `volumeOwnershipCheck: EveryStart` in the template if the module needs the
previous behavior.

#### Risky values

Mark a setting in `risky` when changing it is likely to break the server. The
dashboard shows the reason and asks the server owner to confirm before saving an
override for that setting. Mark a value risky when the image works only with that
uid or gid, or must start as root. Marking a setting risky does not lock it.

```yaml
security:
  runAsUser: 25000
  runAsGroup: 25000
  fsGroup: 25000
  risky:
    runAsUser:
      reason: "The server must run as uid 25000, or it cannot read its save files."
```

The members of `risky` are `runAsUser`, `runAsGroup`, `fsGroup` and
`volumeOwnershipCheck`. A member may be set even when the template sets no
default for it. The `reason` is one plain-text sentence of 200 characters or
fewer that says what breaks. Do not write markup in it. The module validators
(`gp-module validate` and the module repository's `validate.py`) report a `risky`
member that is not one of these four settings, and a reason longer than 200
characters, as errors. A `volumeOwnershipCheck` without an `fsGroup` is a warning.

### Ports (`spec.ports`)

```yaml
ports:
  - name: game                # referenced by spec.srv
    containerPort: 25565
    protocol: TCP             # TCP (default) or UDP
    advertise: true           # publish the game port on the server's Service
    wakeProtocol: minecraft   # see below
  - name: rcon
    containerPort: 25575
    advertise: false          # keep RCON off the server's Service
```

Set `advertise` explicitly on each port in a module bundle. The operator
decodes the bundle before submitting the GameTemplate to Kubernetes, so an
omitted flag reaches the API server as `false`. The CRD default of `true`
applies when you submit a GameTemplate directly and omit the field. Include
at least one advertised game port for the server's Service. Keep private
management ports such as RCON unadvertised.

`wakeProtocol` tells the wake sentinel how to read traffic on an advertised
port while the server is asleep and wake on connect is on (see
[Sleep an idle server](architecture.md#sleep-an-idle-server)):

| Value | What wakes the server |
|---|---|
| `minecraft`, `terraria` | A real join. A Minecraft server-list ping is answered without waking the server. TCP only. |
| `generic` (default) | Any TCP connection, or 3 UDP packets from one source within 10 seconds. |
| `none` | Nothing. The sentinel does not listen on this port. |

Use `none` on advertised ports that are not for joining, such as a query or
status port. A template whose advertised ports are all `none` can't use wake
on connect.

### Reserved in-pod ports

The agent sidecar shares the pod's network namespace with the game
container, so any TCP port the agent itself binds is reserved: a game
template that also binds one of these loses (or wins) an arbitrary bind
race with the sidecar container start order. Do not declare a game port
of **8090** (the agent's mTLS control listener) or **9090** (the agent's
Prometheus metrics listener, `agent/cmd/main.go`'s
`--metrics-addr`) in `spec.ports`.

If a template's game genuinely needs one of these ports, pick a
different port for the game and remap it at the game's own config
layer where possible — the agent's ports are not configurable per
template today.

### DNS SRV records (`spec.srv`)

When the cluster has the DNS add-on (`gameplane-dns`) and a server has a DNS
hostname, Gameplane publishes
`_service._protocol.<hostname>` SRV records for that server. A client that
looks up the record connects to the hostname without the player typing the
port. Declare the records a template needs under `spec.srv`:

```yaml
spec:
  ports:
    - name: game
      containerPort: 25565
      protocol: TCP
      advertise: true
  srv:
    - service: minecraft   # RFC 6335 service name, without the leading underscore
      protocol: tcp        # tcp or udp
      port: game           # name of an entry in spec.ports
      priority: 0          # optional, 0-65535, default 0
      weight: 0            # optional, 0-65535, default 0
```

The example publishes `_minecraft._tcp.<hostname>`, which lets a Minecraft
Java player join with the bare hostname.

Fields:

- `service`: the RFC 6335 service name (for example `minecraft`).
- `protocol`: `tcp` or `udp`, the transport the record names.
- `port`: the name of a `spec.ports` entry that the record points at.
- `priority` and `weight`: optional SRV values, each 0-65535.

`gp-module validate` checks each entry and reports a failure as
`template-schema-violation`, with the entry index in the message:

- `service` is 1 to 15 lowercase letters, digits and hyphens, with at least
  one letter and no leading, trailing or doubled hyphen.
- `protocol` is `tcp` or `udp`.
- `port` names a port in `spec.ports` with `advertise: true`.
- `protocol` equals the protocol of that port. A port that declares no
  protocol is TCP.
- Each `service` and `protocol` pair appears once in the list.
- The list holds at most 8 entries.
- `priority` and `weight`, when set, are integers from 0 to 65535.

The operator applies the same port rules when it builds the records. An entry
that names no advertised port, or a port of the other protocol, publishes no
record, and the reason appears in the server's `status.dns`.

A server pinned to an older template revision keeps that revision's
`spec.srv` declaration. Changes to `spec.srv` in a newer revision reach that
server when it moves to the newer revision.

### Installed game build

For SteamCMD games, the backup worker can read a single
`steamapps/appmanifest_<appid>.acf` directly beneath the primary volume root.
It records the App ID and build ID from a completed installation. Multiple
installations on one volume leave the writer ambiguous.

A module can identify its writer by placing a regular file called
`.gameplane-build-id` at the primary volume root. After a successful install
or update, atomically replace the file with the build identifier or artifact
checksum verified by the installer, before the game opens the world. Use one
token of up to 128 characters, starting with a letter or digit and containing
only ASCII letters, digits, dots, underscores, colons, plus signs or hyphens.
The marker takes precedence over a Steam manifest. Use a value that changes
when the installed artifact changes. Keep the artifact or record how to fetch
that exact build, including how to disable automatic updates on recovery.

### Java startup options

A game that runs on Java can name the env vars its image turns into Java
options. The Settings tab then groups the matching `configSchema` fields under
"JVM startup", shows the resulting heap options and rejects an initial heap
above the maximum.

```yaml
spec:
  jvm:
    initialHeapEnv: INIT_MEMORY
    maximumHeapEnv: MAX_MEMORY
    heapEnv: MEMORY          # optional: read for each size that is not set
    defaultHeap: 1G          # optional: the image's own default
    optionEnvs: [JVM_OPTS, JVM_XX_OPTS]
```

The heap preview covers only the images of this template. A server that sets
its own image from another repository keeps the group without the preview.

### Capabilities (moderation + backup quiesce)

Minecraft Java authors can opt into a checkpoint while writes stay enabled
with `spec.capabilities.backupFlush: minecraft-save-all`. This calls
`save-all flush`, requires the game's positive reply, and records
`flush-only`. Choose this field or the write-freeze declaration below.
Gameplane reports unsupported engines as live copies. To capture recovery
data with the server stopped, select `powerPolicy: stop-copy-restart` and
`volumePolicy: all-data`. This excludes extra volumes marked
`backupRole: rebuildable`. Document how to reconstruct each excluded volume
and verify a restore for each supported engine before claiming full recovery.

`spec.capabilities` declares the console commands behind agent
features, so a module adds full Players-tab moderation and safe
backups without any agent code. All of these commands run over RCON,
so they require `rcon.protocol` ≠ `none` — **except `lifecycle.stop`**,
which the operator itself can also run over a `consoleMode: pty` pod
attach (see "Console mode and game log" above).

```yaml
capabilities:
  players:
    kick: "kick {{.Player}}{{if .Reason}} {{.Reason}}{{end}}"
    ban: "ban {{.Player}}{{if .Reason}} {{.Reason}}{{end}}"
    unban: "pardon {{.Player}}"
    banList:
      command: "banlist players"
      entryRegex: '^\s*(?P<name>\w+)\s+was banned by\s+(?P<source>[^:]+?)(?::\s*(?P<reason>.*))?\s*$'
    whitelist:                                 # optional allow-list management
      list: "whitelist list"
      add: "whitelist add {{.Player}}"
      remove: "whitelist remove {{.Player}}"
      listRegex: 'whitelisted player[s()]*:\s*(?P<names>.+)$'
    operators:                                 # optional, read from a file
      file: ops.json                           # relative to the data mount
      nameKey: name                            # default
      idKey: uuid                              # default
  quiesce:
    quiesce: ["save-off", "save-all flush"]   # run before a backup snapshot
    unquiesce: ["save-on"]                    # run after
    failurePattern: "saving failed"           # output regex that fails the step
    replies:                                  # the reply that proves each command worked
      - { command: "save-off", pattern: 'Automatic saving is now disabled|Saving is already turned off' }
      - { command: "save-all flush", pattern: '(Saving the game \(this may take a moment!\)\s*)?Saved the game' }
      - { command: "save-on", pattern: 'Automatic saving is now enabled|Saving is already turned on' }
  lifecycle:
    stop: ["stop"]                            # graceful-stop console sequence
```

- Moderation commands are Go `text/template`s rendered with `.Player`
  and `.Reason` (reason may be empty — guard with `{{if .Reason}}`).
  The reason is validated with the same input policy as action string params (no control characters, no ; & | $ ` \ " '; max 256 bytes), so templates may interpolate it without extra escaping of those characters.
  Unset actions are reported as unsupported and the UI hides them.
- `banList.entryRegex` matches one banned player per output line via
  the named groups `name` (required), `source` and `reason`.
- `whitelist` adds allow-list management to the Players tab: `add` /
  `remove` are `.Player` templates and `listRegex` extracts the
  comma-separated tail of the `list` command's output via the named
  group `names`.
- `quiesce.replies` is what makes a backup pause the game. Name every
  `quiesce` and `unquiesce` command with a case-sensitive regex for its
  reply. The regex must match the whole reply, so a success text inside an
  error never counts, and it must not accept an empty reply. The resume
  command can be sent twice, so its pattern must also accept what the game
  prints when saving is already on. If a command has no reply entry, the
  backup copies the files live. `gp-module validate` reports both cases.
  Games whose console prints nothing cannot use this.
- `operators` shows the game's configured admins in the Players tab. The
  file must be a JSON array of objects, for example
  `[{"name": "Alex", "uuid": "…"}]`. Only the two named keys leave the
  server. A missing file is an empty list. It works without a console.
- `list` lets games with no moderation capability still report the
  online player list. `command` is the console command that prints the
  players (e.g., `/players online` on Factorio).
  `entryRegex` optionally extracts one player name per match (first
  capture group, or whole match if no group); multiline mode (`^` / `$`
  per line). When omitted, a built-in parser is used. This is useful for
  games that have no player-management RCON but do report online players
  — the Players tab then shows who is connected, without kick/ban/whitelist
  actions.

  From `modules/factorio/template.yaml`:

  ```yaml
  capabilities:
    players:
      list:
        command: "/players online"
        entryRegex: "^\\s+(.+?) \\(online\\)$"
  ```

  From `modules/palworld/template.yaml` (note: Palworld uses the REST
  admin API `protocol: palworld`, not RCON, so the players list is
  fetched via the REST endpoint, not a console command).
- `query` reads the online player count from a server query protocol
  instead of the console, for games whose console can't list players, or
  that have none. `protocol: a2s` is Valve's Steam server query (A2S_INFO),
  which most Steam dedicated servers answer; `port` is the UDP query port,
  which must be declared in `spec.ports`. The agent sends the query inside
  the pod, so the port needn't be advertised. The count drives the
  dashboard's player count and [idle sleep](architecture.md#sleep-an-idle-server):
  a server with no player count never sleeps. Bots aren't counted. The
  Players tab's list and moderation still use the console.

  Illustrative, modelled on Valheim (no RCON; it answers
  A2S on the game port plus one):

  ```yaml
  capabilities:
    players:
      query:
        protocol: a2s
        port: 2457
  ```

  When `query` is set, it is the only source of the count: the console's
  `list` isn't used for it, even as a fallback. The agent needs a reply
  in Valve's single-packet A2S_INFO format: the `FF FF FF FF` header, `I`
  (0x49), the protocol byte, the server name, map, folder and game as
  NUL-terminated strings, the two-byte app ID, then one byte each for
  players, max players and bots. Anything after the bots byte is ignored.
  A server that first answers with a challenge (`FF FF FF FF`, `A`, four
  bytes) is asked again with the challenge, up to twice. Split replies
  (`FE FF FF FF`, sent when a reply doesn't fit one UDP packet) aren't
  supported; A2S_INFO replies fit in one packet for the games that use
  this, but a server whose reply is split reports no count. So does one
  that doesn't answer within two seconds, or answers in another format:
  its count is unknown, not 0, and it doesn't sleep. Check a new module
  by watching `status.agent.playersOnline` while a player joins and
  leaves.
- The operator uses the verified agent endpoint for live backups. For
  `minecraft-java`, declare the sequence above. The agent checks the English
  vanilla response to each command, including the already-on and already-off
  replies on retries. A rejected flush triggers a save-on attempt. Unrecognized
  command sequences report unsupported before issuing a command. The legacy
  agent endpoints still execute module-declared sequences and check their
  optional failure pattern on both pause and resume.
- `lifecycle.stop` runs before the pod is scaled down (stop button,
  restarts): the operator issues the sequence — over RCON when the
  template has it, otherwise over a stdin pod-attach for `consoleMode:
  pty` — and waits for the server to exit on its own, so a SIGTERM never
  interrupts an in-progress world save (`["save", "shutdown 1"]` on
  Palworld, `["stop"]` on Minecraft, `["exit"]` for a
  stdin-driven game like Terraria). Omit it for games that save on
  SIGTERM, or for games with neither RCON nor `consoleMode: pty` — there,
  declaring it has no effect since the operator has no transport to run
  it over and scales straight down instead.

#### Actions

Define each quick action in `spec.capabilities.actions` with a unique ID
and either one `command` or a nonempty `commands` sequence.

**Full console access** means `server.view`, `console.send` and `logs.live`
on a server with an interactive console. These users can run every valid
quick action from a verified installed Module, including new game commands.
This covers primary panel admins and owners or Power Users with those
permissions. There is no separate list of action IDs to maintain and no
per-command grant or roster integration is needed. Check the target ID or
connection number in the game before using a moderation shortcut.

**Narrow delegation** lets someone run a reviewed action without granting
console access. On a verified Module installation, open
**Users → Server Role Library → Game Template Roles**
to see eligible actions separately from the module's declarations.
They use the existing `actions.run` permission. No template edit or module
release is needed. Approving the declarations leaves these suggestions
untouched.

For example, you can let someone save an ARK Survival Evolved world
using the `save-world` action, which runs `SaveWorld`.

1. Check the command and parameters in the installed template. As a
   primary panel administrator, open **Game Template Roles** and
   review the action ID, transport, effects and definition fingerprint
   for `quick:save-world`. Publish that permission individually.
2. Select the published permission on a custom role or grant it to a
   server member. Include `server.view` and any required views or effects.
   Publishing the suggestion alone gives nobody access.
3. Reapprove a changed definition before relying on the grant again.
   Rolling back the template does not restore suspended authority.

To name the permission yourself or include it in a role proposal,
[declare it explicitly](#server-permissions-specserveraccess). Your
permissions for that action replace the suggestion. Tell administrators
which IDs changed. For example, [CS2 1.3.0](https://github.com/GameplanePanel/module/blob/34bbf560d585c6b2441c63fc0f3f31bead319520/cs2/README.md#match-referee-access) names `pause-match` as `pause` and `unpause-match` as `resume`.
A grant of `quick:pause-match` cannot supply `pause`, even when both use
the same command. Review the declared permission, then update any custom
roles or memberships that should retain it. Check other sources of access
and any Blocks before confirming.

Manual templates always need a declaration. This Minecraft Java example offers two
independent permissions on a template with working RCON.

```yaml
spec:
  capabilities:
    actions:
      - id: broadcast
        displayName: Broadcast message
        description: Send a chat message to everyone.
        icon: megaphone
        group: Server
        command: "say {{.Params.message}}"
        params:
          - name: message
            displayName: Message
            type: string
            required: true
      - id: save-world
        displayName: Save world
        group: World
        command: "save-all flush"
  serverAccess:
    permissions:
      - id: send-announcement
        action: actions.run
        selector: {actionId: broadcast}
      - id: save-now
        action: actions.run
        selector: {actionId: save-world}
```

Both paths check the caller's credentials, cluster and namespace, server
UID, current action definition, parameters and transport. Explicit Blocks
on the action or a required effect still apply. To verify an installation,
the panel checks the live template or pinned revision for one controlling
Module and valid origin and access history.

**Which commands can I delegate?** Individual review is available only for
actions that pass the command and parameter checks for delegation. Commands
that require full console access, raw lists and moderation without a
verified target mapping remain console-only.

A module can supply its own game verbs.
For example, `SaveWorld` and `weather {{.Params.weather}}` can be separate
permissions. Use a fixed verb and simple arguments separated by spaces.
An argument can be a literal or a declared `{{.Params.name}}` placeholder,
optionally in double quotes. The [classifier](../gp-module/pkg/serveraccess/module_commands.go)
rejects command chaining, arbitrary template expressions and known command
dispatchers. A closed Terraria time enum and specific Don't Starve Together
expressions have dedicated checks. Verify the behavior of the game's
plugins and aliases yourself before delegating a new command.

Some commands have exact mappings. Keep the spelling, quoting and
parameter names shown here.

| Command template | Additional checks |
| --- | --- |
| `mp_pause_match`, `mp_unpause_match` | Review pause and resume individually. |
| `say {{.Params.message}}`, `say "{{.Params.message}}"`, `AdminBroadcast {{.Params.message}}` | Match the game's expected quoting and declare the message parameter. |
| `save-all flush` | Use the full Minecraft Java command, including `flush`. |
| `/kick {{.Params.player}} {{.Params.reason}}` | `players.kick` and `players.roster` |
| `/ban {{.Params.player}} {{.Params.reason}}` | `players.ban` and `players.bans`, plus `players.roster` for a connected player |
| `/unban {{.Params.player}}` | `players.unban` and `players.bans` |
| `stats` | Only `game: vintage-story`, action ID `server-stats`, Source RCON, no parameters and `players.count`. |
| `exec {{.Params.cfg}}`, `op {{.Params.player}}`, `/mute {{.Params.player}}` | Require `console.send` on the server's console and `logs.live`. |

Delegated Kick and Ban check a fresh roster before dispatch. Prefer the
[standard player controls](../specs/039-per-server-access/contracts/permission-catalog.md#operations)
for moderation and the power controls for stops and restarts. The validator
rejects attempts to delegate bare `kick`, `ban`, `pardon` or `shutdown` as
ordinary buttons. Renaming an action or putting the command in a metric
does not authorize its effects.

The panel checks every step before dispatch. A delegated sequence cannot
mix different protected effects or perform moderation. Minecraft Java's
installed announce/save/stop sequence requires `power.stop`. The supported
restart controls in Rust, Palworld and V Rising require `power.restart`.
A round restart in CS2 changes the match only. Use the dedicated power
controls when delegating server lifecycle changes.

Keep raw player and ban lists out of delegated actions. To delegate
moderation, provide a supported player lookup and an exact target mapping.
Review changed permissions again before delegating them, even if only
the panel's interpretation of the effect has changed.

**Transport and replies.** Set `transport` to `rcon` or `stdin`. If omitted,
the panel uses RCON when `rcon.protocol` is set to a value other than
`none`, otherwise stdin. Stdin requires a PTY console and uses pod attach.
The API rechecks access to the same server UID and command before returning
output.

- A console shortcut can return raw RCON output, including player IDs and
  ban details. A PTY shortcut shows up to 64 KiB from the start of the
  live output and can include unrelated lines. Capture ends about one
  second after the commands drain. With no reply, the panel confirms only
  that it sent the command. Check the live **Console** for delayed output.
- A delegated action normally returns an acknowledgement. The panel can
  return `Saved the game` for a recognized Minecraft Java flush reply or
  `Players online: N / M` for the authorized Vintage Story query.

**Parameters and presentation.** Use Go `text/template` expressions such
as `{{.Params.message}}`. The API validates declared values before dispatch.
The RCON agent also checks the command definition and validates the values
before rendering. A required parameter must have a value. A missing value
can use its declared `default`. Strings are limited to 512 characters.
String and enum values reject control characters and shell or RCON
metacharacters. Integers, booleans and enums must match their types.
If a command template fails to parse, the agent disables that action.

Use `group` to organize buttons and `icon` for a Lucide icon name. Set
`confirm: true` to require confirmation or `danger: true` to style a destructive
button. Both flags are optional booleans. Quoted values such as `"false"`
make a selected action unavailable for review and execution. A parameter's
`currentFrom` can name a live status metric. The dashboard uses an available
reading until the user edits the value. Without a usable reading it falls
back to the default. The user needs access to that metric separately.

##### Quick action exceptions

Without an interactive console, console grants alone cannot enable a
shortcut. Primary panel admins can still run classified actions from a
verified installation, such as Farming Simulator 25's `save-world`.

For delegation, only the matching verified Team Fortress 2 `broadcast`
definition has a bundled review. It still needs a grant. The
[panel checks](../api/internal/access/shipped_commands_test.go) cover
every action in the [module revision reviewed for the cutover](https://github.com/GameplanePanel/module/tree/34bbf560d585c6b2441c63fc0f3f31bead319520).

#### Status

`capabilities.status.metrics` declares live readouts on Overview. Use one
read-only query and exactly one named regex group called `value`. Both
the effective permission and the running agent must agree on the readout.
Keep the game, protocol, command and extraction rule together during rollout.
The dashboard withdraws the label and any automatic command prefill if the
user loses `metrics.view` for that ID. An edit the user typed stays in the
dialog while the command and its parameters are otherwise unchanged.

Review the effect of the query before publishing. In Minecraft, `difficulty`
reads the current setting and `difficulty hard` changes it. Use a named
action for the latter. Never use a roster, settings dump or moderation
command as a metric. This rule also applies to automatic monitoring, which
can run without an open dashboard.

```yaml
capabilities:
  status:
    metrics:
      - id: seed
        displayName: World seed
        command: "seed"
        regex: 'Seed: \[(?P<value>-?\d+)\]'
      - id: difficulty
        displayName: Difficulty
        command: "difficulty"
        regex: 'The difficulty is (?P<value>\w+)'
        unit: ""                    # optional suffix, e.g. "ms", "TPS"
```

The agent caches on-demand values for five seconds per readout. A failed
query or a missing regex match leaves an empty value. For a monitored
game, Overview uses the agent's existing samples. Opening the page does
not schedule another monitoring cycle.

Readouts that can disclose a player count need `players.count` as well as
`metrics.view`. The reviewed Minecraft Java `list` extraction captures only
the number in `There are (?P<value>\d+) of a max`. Keep the shipped
Palworld frame-rate rule when granting FPS alone. Other extractions from
that adapter's `metrics` response can include player counts. A Block on
either required action hides the readout.

Add `performance` to a metric that measures how well the game runs, so it is
also exported to Prometheus and can raise alerts:

```yaml
- id: server-fps
  displayName: Server frame rate
  command: metrics
  regex: '"serverfps"\s*:\s*(?P<value>[0-9]+)\s*[,}]'
  unit: FPS
  performance:
    signal: frame_rate          # tick_rate | tick_duration | frame_rate
    unit: per_second            # rates: per_second; tick_duration: seconds | milliseconds
    degradedThreshold: "30"     # optional decimal string, in the unit above
```

A rate below `degradedThreshold`, or a duration above it, counts as degraded.
Without it there is no degraded alert. The value must be a plain number. See
[Declaring numeric game measurements](monitoring.md#declaring-numeric-game-measurements)
for polling, limits and metric names.

#### Mods

`capabilities.mods` declares how the dashboard manages this game's
mods/plugins. Most games store mods in a directory on the data volume;
the dashboard lists, installs, uploads, updates, and removes them
generically by calling the agent — no RCON required. Some games, however,
download their own mods by ID (a Steam Workshop id, a CurseForge project id,
etc.) passed via a command-line flag or environment variable; for those,
use `idList` instead. The three layouts are mutually exclusive by convention
— the schema requires at least one but does not reject a template that sets several:

##### File-based mods (Path or Loaders) vs ID-based mods (IDList)

**File-based mods** (the default):

```yaml
# Per-loader map (use with spec.versions):
mods:
  loaders:
    paper:  { displayName: Plugins (Paper), path: plugins, extensions: [".jar"] }
# Or a single shared directory:
mods:
  path: mods
  extensions: [".jar"]
```

**ID-based mods** (games that download by id):

```yaml
mods:
  idList:
    env: ASA_START_PARAMS           # env var the id list is projected into
    separator: ","                  # joins ids; default ","
    format: " -mods={{ids}}"        # token "{{ids}}" is replaced; default "{{ids}}"
    mode: append                    # "replace" (default) or "append" this env
  registry:
    providers: [...]                # optional; curated registry browsing
  # Note: install/allowedHosts are omitted for idList games — the
  # operator projects ids, the server downloads them itself
```

**When to use each:**

- **File-based**: the agent manages the mods directory, downloads files,
  and handles installs/removal. Games like Minecraft (Forge/Fabric plugins),
  Valheim (BepInEx), and Palworld (.pak files).
- **ID-based**: the game server downloads its own mods given a list of ids.
  The operator renders the id list into an env var or flag; the agent never
  downloads anything. The dashboard can still browse a curated registry
  (e.g., CurseForge for ARK) to help users find mods, but the install is
  just projecting ids, not file transfers. Useful when the game has no
  accessible mods directory but does accept id lists.

Real-world example: ARK: Survival Ascended's image downloads mods via
CurseForge ids appended to its launch parameters. The operator renders
the user's selected ids into the `ASA_START_PARAMS` env var (append
mode, so user-supplied params survive):

```yaml
mods:
  idList:
    env: ASA_START_PARAMS
    format: " -mods={{ids}}"
    separator: ","
    mode: append
  registry:
    providers:
      - provider: curseforge
```

| Field | Type | Default | Max | Notes |
|-------|------|---------|-----|-------|
| `env` | string | required | 64 chars | env var the rendered id list is projected into |
| `separator` | string | `,` | 4 chars | string joining ids, e.g. `,` or `;` |
| `format` | string | `{{ids}}` | 128 chars | plain string replacement of the literal token `{{ids}}` — not a Go template |
| `mode` | enum | `replace` | — | `replace` (set env to format result) or `append` (concatenate onto existing env) |

File-based layouts support two patterns:

```yaml
capabilities:
  mods:
    # Per-loader map (use with spec.versions): the active version's
    # `loader` selects the directory, and every (version + loader) combo
    # gets its OWN PVC — switching versions never clobbers another
    # combo's mod set. Max 16 keys.
    loaders:
      paper:  { displayName: Plugins (Paper), path: plugins, extensions: [".jar"] }
      fabric: { displayName: Mods (Fabric),   path: mods,    extensions: [".jar"] }
      bepinex:
        path: bepinex/plugins
        extensions: [".zip"]
        extract: true               # unpack archives into per-mod folders
    install:
      allowedHosts:                 # SSRF allowlist (required for URL installs)
        - cdn.modrinth.com
        - ".curseforge.com"         # leading dot → host + subdomains
      maxSizeMB: 512                # default 256, max 4096
    registry:                       # optional in-app browse — see below
      providers:
        - provider: modrinth
```

```yaml
capabilities:
  mods:
    path: mods                      # legacy single directory, relative to
    extensions: [".jar"]            #   storage.mountPath — for games with
    install: { ... }                #   no version/loader dimension
```

- **Listing/removal** work with or without an `install` block. A version
  entry whose `loader` has no map key (e.g. vanilla) gets no Mods tab at
  all.
- **URL install** downloads a user-supplied URL into the active
  directory. It is refused unless the URL's host matches `allowedHosts`
  (exact host or a `.suffix` for domain + subdomains) *and* the resolved
  address is publicly routable — the agent blocks loopback, private
  (RFC1918/ULA), link-local, and metadata addresses so it can't be
  tricked into fetching cluster-internal services. Downloads are
  size-capped and redirects are re-checked against the allowlist.
- **Upload** (the install page's third mode) sends a local file to the
  agent as multipart. Same filename/extension/size checks; works even
  without an `install` block, since an upload carries no SSRF risk —
  handy for locally built mods (e.g. `.pak` files on Palworld).
  The default per-file limit is 256 MiB; a module's `maxSizeMB` overrides
  it. The dashboard nginx, default ingress and API allow a complete
  multipart upload request of up to 512 MiB, including framing. A file
  configured at 512 MiB cannot use all of that limit in a local upload;
  larger module limits remain usable for URL installs. Custom ingress
  limits can further restrict uploads.
- **Extract mode** (`extract: true`) unpacks downloaded/uploaded `.zip`
  archives into a per-mod folder (BepInEx-style layouts); listing and
  removal then operate on folders. Zip-slip and total-size are guarded.
- Filenames are sanitized against path traversal; each `path` must be
  relative with no `..`.

**Install manifest.** Every mod volume carries a hidden
`.gameplane-mods.json` ledger the agent maintains: registry installs
record their provider/project/version, uploads record provider
`upload`, and files placed outside the panel show as *unmanaged*. This
powers the Mods tab's provenance badges, the batch update check
(`GET /servers/{name}/mods/updates`), and one-click in-place upgrades —
module authors get all of it for free; there is nothing to declare.

##### Registry browse (`capabilities.mods.registry`)

Declaring `registry.providers` turns the install page's browse mode on:
the dashboard searches the registry filtered to the active version's
`loader` + `gameVersion` and one-click installs the chosen file through
the same allowlisted download path (so keep the registry's CDN hosts in
`allowedHosts`).

The block below shows every supported provider's declaration shape for
reference — a single `providers` list may hold **at most 8**, so declare only
the ones your module actually needs.

```yaml
registry:
  providers:
    - provider: modrinth            # Minecraft mods/plugins (keyless)
      modpacks:                     # optional Modpacks tab — see below
        refEnv: MODRINTH_MODPACK
        env: [{ name: TYPE, value: MODRINTH }]
    - provider: curseforge          # needs an admin API key + curseforgeGameID
      curseforgeGameID: 432         # required for curseforge (Minecraft 432, ARK 83374)
    - provider: hangar              # PaperMC plugins (keyless)
    - provider: thunderstore        # BepInEx games (keyless)
      community: valheim            # required: the community slug
      modpacks: {}                  # deps-mode packs (no refEnv)
    - provider: factorio            # official Factorio mod portal
    - provider: steam               # Steam Workshop; needs an admin API key
      steamAppID: 4000              # required: the app to browse (4000 = Garry's Mod)
    - provider: nexus               # Nexus Mods; needs an admin API key, browse-only
      community: skyrimspecialedition # required: the Nexus game domain slug
    - provider: spigot              # SpigotMC plugins via the Spiget API (keyless)
    - provider: github              # GitHub Releases; browses ONE repo (keyless, rate-limited)
      github:
        owner: someorg             # required: the repository owner
        repo: somemod              # required: the repository name
    - provider: umod                # uMod / Oxide plugins (keyless)
    - provider: ftb                 # FTB modpacks only (keyless)
      modpacksOnly: true
      modpacks: { refEnv: FTB_MODPACK_ID }
```

- Up to 8 providers; the first is the dashboard's default and a switch
  appears when there's more than one. A provider whose engine needs a
  key (`curseforge`, `steam`, `nexus`) is hidden until an admin sets one
  via the dashboard (`PUT /admin/registries/{provider}/secret`, backed by
  a labelled Secret) — CurseForge alone also accepts the legacy
  `--curseforge-api-key` startup flag as a fallback when no admin key is
  set.
- `thunderstore` requires `community`; `nexus` reuses the same field as
  its game domain slug (e.g. `stardewvalley`, `skyrimspecialedition` —
  see [Nexus's game list](https://nexusmods.com) for the exact slug);
  `steam` requires `steamAppID` instead; `github` requires the `github`
  block (`owner`/`repo`). The others ignore all of these.
- **`factorio` is browse-only**: the portal's downloads require the
  player's own factorio.com credentials, which Gameplane never stores —
  files are flagged `requiresAuth` and the dashboard hands the user to
  the from-URL form to append `?username=…&token=…` themselves. Keep
  `mods.factorio.com` / `.factorio.com` in `allowedHosts`.
- **`steam` is browse-only, for a different reason**: Steam Workshop
  content has no HTTP download URL at all — it's fetched by `steamcmd`
  running inside the game container, using the app's own depot
  credentials. Browsing still works (titles, thumbnails, subscriber
  counts via the Steam Web API), but `Versions` never returns an
  installable file, so the Mods tab shows "No compatible files." for it.
  Workshop Collections are the exception: declare `modpacks` with a `refEnv`
  that names the game image's collection variable, and the Modpacks tab
  installs a collection by writing its id there. Each collection has one
  version, `latest`, because Steam keeps no older ones, so leave out
  `versionEnv`. The cs2 module does this with `CS2_HOST_WORKSHOP_COLLECTION`.
- **`nexus` is browse-only too, and deliberately stays that way**: Nexus's
  real download links are minted per-caller (this API pod) and are
  premium-account-gated, but the *agent* pod in the game namespace is
  what actually performs the download — a different egress path a link
  minted for the API pod's IP is not reliably valid for. The agent's
  download path also doesn't sniff content-type, so a non-premium page
  URL would silently install as an HTML document. `Versions` therefore
  never returns a file for Nexus, on purpose — there is no
  `requiresAuth`/from-URL fallback for it the way Factorio has, because
  Nexus has no self-service URL a user could complete themselves.
- **`spigot`** browses SpigotMC's plugin catalog through the third-party
  Spiget API (SpigotMC itself has no public REST API). Most resources
  install one-click, but some are flagged "external" (hosted on the
  author's own site, not on SpigotMC) or "premium" (a paid purchase Spiget
  has no way to authorize) — those report zero files for every version, the
  same "No compatible files." fallback as Steam/Nexus/Factorio-without-
  credentials, rather than a broken or misleading download link. Keep
  `api.spiget.org` **and** `cdn.spiget.org` in `allowedHosts` — search/
  metadata calls hit the former, and a hosted download 302s to the latter.
- **`github` browses exactly one repository's Releases**, bound by the
  `github.owner`/`github.repo` fields — GitHub has no cross-repo mod
  search, unlike every other provider here. Its "search" is a client-side
  filter over that one repo's release list, not a ranked search. Anonymous
  GitHub API calls are rate-limited to 60/hour per source IP, shared by
  every module using this provider from the same cluster egress address.
  Keep **both** `github.com` **and** `.githubusercontent.com` in
  `allowedHosts` — a release asset's `browser_download_url` starts on
  `github.com` but 302s to a `*.githubusercontent.com` host, and the agent
  re-checks the allowlist on every redirect hop, so allowlisting only the
  first host makes the download fail partway through.
- **`umod`** (formerly Oxide) covers the Rust/Hurtworld/7 Days to Die
  plugin ecosystem. Downloaded files are raw `.cs` C# source — Oxide/uMod
  compiles them inside the game process at runtime, so a `.cs` file is the
  normal, complete artifact, not a build step Gameplane skipped. Keep
  `umod.org` in `allowedHosts`; downloads are served directly from that
  host with no redirect.

##### Mod-portal credentials (Factorio)

Registry providers can declare a `credentialsSecretRef` to inject
authentication into downloads. Currently used by Factorio:

```yaml
registry:
  providers:
    - provider: factorio
      credentialsSecretRef: { name: factorio-creds }
```

The Secret must live in the GameServer's namespace and contain `username`
and `token` keys:

```yaml
apiVersion: v1
kind: Secret
metadata: { name: factorio-creds, namespace: gameplane-games }
type: Opaque
data:
  username: <base64-encoded-username>
  token: <base64-encoded-api-token>
```

Use one independent namespace Secret per provider. It must have no owner
references or RCON grants. Keep it separate from server environment inputs,
tunnel and backup credentials, generated Secrets and panel infrastructure.
A missing optional Secret permits an anonymous install. An existing Secret
reserved for a different consumer prevents the workload from starting.

The agent mounts the Secret read-only at `/etc/gameplane/mod-creds/factorio/`
and transparently appends `username` and `token` query parameters to mod portal
download links (`https://mods.factorio.com/download/<mod>/<release id>`) during
install. No other URL gets them, other `factorio.com` pages included. Missing or unreadable credential files are handled
gracefully (installs proceed without credentials). The credentials are never
logged or included in error messages.

##### Modpacks (`providers[].modpacks`)

For users: [Modpacks](modpacks.md).

Declaring `modpacks` on a provider adds a Modpacks tab. Two install
modes, chosen by `refEnv`:

- **env-mode** (`refEnv` set): installing a pack pins its slug into the
  named env on the GameServer (plus any fixed `env` listed) and the
  server restarts — the game image installs the pack itself on boot
  (Modrinth packs on the itzg image). One pack active per server.
- **deps-mode** (`modpacks: {}`): the pack is resolved into its
  dependency mods, which install one-by-one through the normal install
  path (Thunderstore/BepInEx packs).

`loaders` lists the keys of `capabilities.mods.loaders` that can run this
provider's packs, and the tab is offered while the server's version uses one
of them. Without it, deps-mode packs fit every declared loader and env-mode
packs fit `fabric`, `forge`, `neoforge` and `quilt`. Templates with one flat
`mods.path` always offer the tab.

```yaml
- provider: modrinth
  modpacks:
    refEnv: MODRINTH_MODPACK
    loaders: [fabric, forge, neoforge, quilt]
```

Env-mode providers can also declare these `modpacks` fields (all optional):

| Field | Meaning |
|---|---|
| `versionEnv` | Env the operator sets to the pinned pack version id (`MODRINTH_VERSION`, `CF_FILE_ID`, `FTB_MODPACK_VERSION_ID`). Without it the chosen version is recorded but never reaches the game image. Max 64 characters, env-name pattern. |
| `apiKeyEnv` | Env that receives the admin-shared CurseForge API key (for example `CF_API_KEY`) through a `secretKeyRef` to a server-owned Secret, only while the admin has "Share the CurseForge key with game servers" on. Valid only when `provider: curseforge`. |
| `needsKeyImageTags` | Image tags (the part after `:` and before `@`) with no built-in CurseForge key, for example `[java8-multiarch, java8]`. Servers on these images get the provider only while key sharing is on (max 8). |
| `missingFilesPath` | File relative to the data mount where the image lists files that need a manual download (`MODS_NEED_DOWNLOAD.txt`). The Modpacks tab shows its rows and tells the operator to upload the files to `downloads/`. No absolute path, no `..`. |
| `adoptVersionFile` | `{ path, field }`: JSON file and top-level field where the image records the installed pack version (`.modrinth-modpack-manifest.json`, `versionId`). Lets Gameplane adopt servers that already run an unpinned pack and pin them to that version. |
| `installMarkers` | Files relative to the data mount in which the image records a finished install without checking that the mods are still there (`.ftb-installed` for itzg FTBA). The mods live on their own volume per version and loader, so removing a pack or changing the server version leaves these files next to an empty mods folder and the image would skip the install. Before each start with the pack applied, the operator deletes the listed files when the mods mount is empty (`lost+found` and its own wipe markers do not count), and the image installs the pack again. Max 4 entries, each max 128 characters, no absolute path, no `..`. Omit for installers that check their files themselves (mc-image-helper for Modrinth and CurseForge). |

Use `modpacksOnly: true` for a provider such as FTB that offers packs
through the game image. The dashboard lists it under Modpacks. The API
rejects individual installs and updates for that provider. A provider
declaring `modpacks` without `refEnv` still installs individual dependencies
through the ordinary mod workflow. The FTB example below uses the itzg
image and `installMarkers: [.ftb-installed]`.

Once a server has a pack in `spec.modpack`, the operator drops every env name declared in any provider's `modpacks` block (`refEnv`, `versionEnv`, `apiKeyEnv`, `env[].name`) from its `spec.env` and renders only the active pack's set, so a module never needs to guard against two packs. The active pack lives in `GameServer.spec.modpack`, not `spec.env`.

Reserve `idList.env`, `refEnv`, `versionEnv`, `apiKeyEnv` and pack
`env[].name` for the corresponding content controls. This also applies to
configuration keys mapped to those names through `envName`. The panel hides
a provider key even when a legacy field has `type: string`. Leave credentials
out of defaults and examples. Use the dedicated provider Secret.

For an ID list in append mode, the exact format ` -mods={{ids}}` allows a
separate, plain launch argument value. Keep mod flags, quoting, substitutions
and escapes out of that value. Use Mods to change the IDs. Migrate old raw
overrides before cloning or restoring a server. A copy must pass the
destination's current content and placement checks.

```yaml
- provider: curseforge
  curseforgeGameID: 432
  modpacks:
    refEnv: CF_SLUG
    versionEnv: CF_FILE_ID
    apiKeyEnv: CF_API_KEY
    needsKeyImageTags: [java8-multiarch, java8]
    missingFilesPath: MODS_NEED_DOWNLOAD.txt
    env:
      - { name: TYPE, value: AUTO_CURSEFORGE }
      - { name: CF_DOWNLOADS_REPO, value: /data/downloads }
- provider: ftb
  modpacksOnly: true
  modpacks:
    refEnv: FTB_MODPACK_ID
    versionEnv: FTB_MODPACK_VERSION_ID
    installMarkers: [.ftb-installed]
    env: [{ name: TYPE, value: FTBA }]
```

### Probes

```yaml
probes:
  readiness:
    httpGet: { path: /health, port: 8080 }
    initialDelaySeconds: 30
    failureThreshold: 10
```

Choose a probe that succeeds when the game has loaded its world. For example,
the `itzg/minecraft-server` image ships the `mc-health` command for an exec
probe. For a UDP game, a declared A2S player query or an RCON player-list
command can supply the startup signal when the game has no readiness probe.
A server can also set `spec.probes.readiness` for its particular image.
Fleets with a positive `operator.wakeStartLimit` use this evidence to decide
when another sleeping game can start. [Cold-wake qualification](wake-qualification.md)

On a server, only an admin can add, change or remove a probe that runs a
command (`exec`), because the command runs in the game container. An admin here
is a user with the built-in Administrator role for the whole panel. No
settings permission covers these commands, so they cannot be delegated. Other
users can set `httpGet`, `tcpSocket` and `grpc` probes, and
change the timing of a template's `exec` probe as long as its command stays the
same. When they edit the server they keep a command an admin set, and they
cannot clone a server that has one. A restore into a new server keeps the
probes of its source.

### Storage layout

`spec.storage.mountPath` is where the PVC is mounted inside the game
container. Pick the path the game writes its world/config files to —
backups copy the primary claim mounted here. By default, separate PVCs mounted
beneath that directory are not included.

Extra persistent volumes can declare their recovery role:

```yaml
spec:
  storage:
    extra:
      - name: serverfiles
        mountPath: /serverfiles
        size: 10Gi
        backupRole: rebuildable   # or data
```

`backupRole: data` identifies recovery data; `rebuildable` declares that the
contents can be downloaded or reconstructed. The default `primary-only` backup
and CSI snapshots cover neither. A Restic backup with `volumePolicy: all-data`
includes `data` volumes, reports `rebuildable` ones as excluded, and is refused
while an extra volume has no `backupRole`. Omission remains valid otherwise and
appears as unclassified/not covered. Do not mark an installation volume rebuildable if it
also contains unique configuration or mods that cannot be reconstructed.
The GameServer's existing `spec.storage.extra` override can supply the same field.

The Backup pins its volume list, claim UIDs, observed game-container mount paths
and these declarations before copying. Template changes do not rewrite that
record. Nested loader/mod claims and retained server-owned claims remain
explicitly uncovered. See [backup coverage](operator-operations.md#backup-consistency-and-volume-coverage).
The module editor schema is derived from the GameTemplate CRD by
`make module-schema`; publish its regenerated copy in the module repository
when opting modules into this field.

## Testing a new module locally

```sh
# 1. write modules/<name>/{template.yaml,module.yaml,README.md}
# 2. push to the local kind registry
modules/build.sh push --registry localhost:5001 --name <name>

# 3. wait for the default ModuleSource to pick it up (≤ refreshInterval)
kubectl get modulesource default -o jsonpath='{.status.modules[*].name}'

# 4. install via UI or CR
kubectl apply -f - <<EOF
apiVersion: gameplane.local/v1alpha1
kind: Module
metadata: { name: <name> }
spec:
  source: { name: default }
  name: <name>
EOF

# 5. verify the GameTemplate showed up
kubectl get gametemplate <name> -o yaml
```

Bump `module.yaml#version`, re-push under the new tag, and the catalog
reports an upgrade available within `refreshInterval`. Click **Upgrade**
in the UI (or `kubectl patch module <name> --type merge -p
'{"spec":{"version":"<v>"}}'`). Keep `template.yaml`'s `spec.version` in
lockstep with the bundle version — the official modules do, and drift
between the two confuses pinning.

Worth exercising manually for modules that declare `spec.versions` and
per-loader mods:

```sh
# switch the running server to another catalog entry (Settings → Version
# does the same) and watch the StatefulSet re-render
kubectl patch gameserver <gs> -n gameplane-games --type merge \
  -p '{"spec":{"version":"<other-id>"}}'

# each (version+loader) combo gets its own PVC; the previous combo's
# volume must survive the switch
kubectl get pvc -n gameplane-games | grep <gs>-mods-
```

From the dashboard, also try the Mods tab end to end: install one from
the registry (badge should show provider + version), **Check updates**,
upload a local file (badge `upload`), and remove it.
