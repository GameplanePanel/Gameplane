# Research: Custom game version (spec 050)

## R1: Where the resolver lives

- **Decision**: one Go function `ResolveCustomVersion(spec *CustomVersionSpec, sel CustomVersionSelection) (GameVersion, error)` plus the version ordering helpers, in new `operator/api/v1alpha1/customversion.go`. The operator's `resolveVersion` and the API's `activeVersionEntry`, `validateAndProtectGameServer` and modpack matching call it. The dashboard mirrors it in `web/src/lib/customVersion.ts`, as `web/src/lib/capabilities.ts` `activeVersion` mirrors `resolveVersion` today.
- **Rationale**: the API already imports `operator/api/v1alpha1` (`resources.go`, `backup_archives.go`, `mod_ids.go`, `capture.go`), so one implementation serves both and they cannot drift. It needs only `regexp`, `strconv`, `strings`.
- **Alternatives**: a new shared Go module like `gameaction` (more go.work, Makefile and coverage wiring for ~150 lines); duplicating the logic in the API on unstructured maps (drift risk).

## R2: How a custom entry is marked and its mod volume named

- **Decision**: `GameVersion` gains `Custom bool \`json:"-"\`` (never serialized, ignored by controller-gen). The resolver returns `GameVersion{ID: "<version>-<loader>", DisplayName: "<version> · <Loader display name>", Image, Loader, Env, GameVersion: <version>, Custom: true}`. `modVolumeName`/`modPVCName` take the prefix from `Custom`: `cmods-<dnsSafe(id)>` / `<server>-cmods-<dnsSafe(id)>`; catalog entries keep `mods-`/`-mods-`. Manifests (`backup_manifest.go:194`, `recovery_manifest.go:86`, `restore_upload.go:98`) record the resolved entry's ID instead of `gs.Spec.Version`, which is the catalog id for catalog servers (no change) and `<version>-<loader>` for custom ones.
- **Rationale**: every caller of `resolveVersion` (8 sites) keeps its signature; the prefix split answers the CodeRabbit finding on PR #1263 (a catalog id `custom-1.7.10-forge` can never share a volume with a custom selection).
- **Alternatives**: changing `resolveVersion` to return a wrapper struct (touches every caller); encoding the kind in the ID (dnsSafe folds `_`/`.` to `-`, so collisions remain).

## R3: Version ordering and range format

- **Decision**: `customVersion.images` and `customVersion.snapshotImages` are ordered lists of `{below, image}`; the first entry whose `below` is greater than the version wins; the last entry has no `below` (open-ended), so every accepted version has an image. Ordering: a **release** is dotted numbers with an optional suffix starting with `-` (`1.7.10`, `1.21-pre1`, `26.1-snapshot-1`, `26.1-rc-2`); it is compared on its numeric part, so a pre-release, release candidate or new-style snapshot uses its release's image. A **weekly snapshot** is `YYwNN` plus one letter (`24w14a`); it is compared on (YY, NN) and only against `snapshotImages`. A `below` bound is parsed with the same rules (`1.20.5`, `26`, `21w19`). A weekly snapshot on a template without `snapshotImages` is refused (FR-004).
- **Rationale**: covers every Mojang naming scheme including the year-based scheme from 26.1 (snapshots are `26.1-snapshot-N` since 26.1 Snapshot 1, December 2025), with two short lists the module author can read. Missing-numbers compare as 0 (`1.17` == `1.17.0`).
- **Alternatives**: one regex per range (hard to keep contiguous, CodeRabbit's 1.16.6 gap); a Mojang version-manifest lookup (OD-3 rejected upstream checks).

## R4: Minecraft ranges and pattern

Mojang's Java requirements (Minecraft Wiki "Tutorial:Update Java"; Mojang's 24w14a notes; 26.1 Snapshot 1 notes): Java 8 up to 1.16.5; Java 16 from 1.17 (21w19a); Java 17 from 1.18 Pre-release 2 to 1.20.4; Java 21 from 1.20.5 (24w14a); Java 25 from 26.1 Snapshot 1. itzg publishes `java8-multiarch`, `java17`, `java21`, `java25` (the catalog already pins these digests); Java 17 runs the Java 16 era.

- **Decision**: release `images`: below `1.17` → java8-multiarch; below `1.20.5` → java17; below `26` → java21; open → java25. `snapshotImages`: below `21w19` → java8-multiarch; below `24w14` → java17; open → java21 (weekly snapshots end with 25w4x; 26.x snapshots use the release form). Pattern (RE2, anchored): `^(1\.[0-9]{1,2}(\.[0-9]{1,2})?(-(pre|rc)[0-9]{1,2})?|[2-9][0-9]\.[0-9]{1,2}(\.[0-9]{1,2})?(-(snapshot|pre|rc)-[0-9]{1,2})?|[0-9]{2}w[0-9]{2}[a-z])$`. Loaders: vanilla, paper, purpur, spigot, bukkit, fabric, quilt, forge, neoforge with `TYPE` VANILLA, PAPER, PURPUR, SPIGOT, BUKKIT, FABRIC, QUILT, FORGE, NEOFORGE; version env `VERSION`.
- **Note**: the itzg docs warn some old vanilla versions (e.g. 1.10) misbehave on Java 17 and recommend Java 8 for Forge before 1.17; the below-1.17 range follows that.

## R5: Validation layers

- **CRD (GameServer)**: `customVersion.version` pattern `^[0-9a-z]([0-9a-z.-]*[0-9a-z])?$`, max 32; `loader` same pattern as `GameVersion.loader`, max 40; CEL on spec `!(has(self.version) && self.version != '' && has(self.customVersion))` (two `has` checks, negligible cost).
- **CRD (GameTemplate)**: shape only (required `pattern`, `versionEnv`, `loaders` 1..32, `images` 1..16, `snapshotImages` 0..16, string length caps). No CEL: the GameTemplate CRD is close to its CEL cost budget (spec 046 T008 had two rules withdrawn for exceeding it by 100x).
- **API**: `validateAndProtectGameServer` resolves the selection against the server's template and returns 400 with `server.custom_version.invalid` (pattern), `server.custom_version.unknown_loader`, `server.custom_version.no_image`, `server.custom_version.not_supported` (template has no rule). Permission: changing `spec.customVersion` follows the same rule as `spec.version` today (servers:write; no new permission, spec 039 owns roles).
- **Operator**: `resolveVersion` returns an error for the same cases (condition like `unknown version` today), so a kubectl write fails loudly.
- **gp-module validate**: pattern compiles (RE2), loaders unique, each loader in `capabilities.mods.loaders` or explicitly loader-less (vanilla), every `below` parses, bounds strictly increasing, last entry of each list has no `below`, every image is a pinned reference like catalog entries.

## R6: API surfaces

- `registry.go` `activeVersionEntry(tmpl, server)` gets the server object (today it takes the selected id); when `spec.customVersion` is set it returns the resolved entry as a map (`loader`, `gameVersion`, `id`), so the Mods tab filter, `mod_updates.go` and `registry_modpack.go` need no further change.
- `registry_server_version.go`: `matchServerVersions` names a custom target (`{"customVersion": {"version", "loader"}}`) for a pack version no exact or closest entry can run (spec 035 OD-15 order first), only if the template rule accepts loader, version and an image covers it. `serverVersionTarget` accepts `body.customVersion` and checks the pack version with that loader and game version.
- `registry_modpack.go` install writes `spec.customVersion` and removes `spec.version` in the same update when the target is custom; switching back to a catalog target removes `spec.customVersion`.

## R7: Modpack fallback order

Exact catalog entry (current first) → closest catalog entry (spec 035 OD-15) → custom version (spec 050 FR-007). With OD-15 merged, the custom target appears only for packs whose loader has no catalog entry at a usable image, for example a Forge pack on a Minecraft version whose image range has no Forge entry. It is still needed for exactness: a closest entry runs the pack's own Minecraft version through the pack installer, while a custom version records the real version on the server.

## R8: Testing

- Unit: `customversion_test.go` table for ordering, pattern, ranges, loaders, errors (coverage target operator 72).
- envtest: operator (custom selection → image, env order, `cmods-` PVC, unknown loader condition, catalog/custom switch keeps both volumes); API (400 codes, servers:write, Mods filter, modpack rows and install write).
- web: vitest for `lib/customVersion.ts`, wizard step, Settings → Version, modpack picker row and confirm dialog.
- e2e: operator bucket `TestGameServer_CustomVersion` (busybox template with a customVersion rule: render, rollout, switch back to catalog). Real join: new `TestGameServer_MinecraftJavaCustomVersionBot_Joined` in `bot-heavy` that boots the trimmed vanilla template with a customVersion rule and `spec.customVersion {version: "1.21.4", loader: "vanilla"}` (the protocol bot speaks only protocol 769 = 1.21.4, `test/e2e/internal/minecraft-java/minecraftproto/minecraft.go:15`), so the join proves the custom path end to end.
- Every new or changed test is shown to valgul on a card (file, before/after, why) before it is pushed, plus a fresh-agent review of only the test diff.

## R9: Overlap with open PRs

Baylem's #1237 (spec 039, held, 1145 files) also edits `api/internal/handlers/{registry.go,registry_modpack.go,resources.go}`, `operator/api/v1alpha1/gametemplate_types.go`, `operator/internal/controller/restore_upload.go`, `web/src/types.ts`, `web/src/routes/tabs/{Mods,Modpacks}.tsx`, the module specs and **`design.fig`**. Text files will need a merge by whichever lands second; `design.fig` is binary, so the design pass must be redone on top of the other if #1237 merges first. Report the overlap on the implementation PR; never edit #1237.
