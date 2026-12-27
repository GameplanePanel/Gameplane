# Feature Specification: Custom game version

**Feature**: `050-custom-game-version`
**Status**: Draft; OD-1 to OD-6 settled by the maintainer on 2026-12-07 (see `OPEN-DECISIONS.md`)
**Asked by**: the maintainer, 2026-12-07 ("a custom version field where one could type 1.7.10 for example and it set as if it was in the picker list")

## Problem

A server can only run a version that the template lists in `spec.versions`.
The Minecraft (Java) template lists about 60 entries (Latest, 26.x, 1.21.x,
1.20.x, a few older lines), so a server on 1.7.10, 1.12.2 with Forge or any
other unlisted release needs the manual workaround: a Literal `VERSION`
(and `TYPE`) env in Settings → Environment, which overrides the picker
(env order template → version → game config → `spec.env`), plus an image
override when the release needs another Java. The dashboard then still shows
the catalog entry it no longer runs: wrong Java image, wrong Mods tab
filter, wrong per-loader mod volume, and modpack matching that ignores the
real version.

## User scenarios

1. **New server on an unlisted release.** In the New Server wizard the owner
   picks "Custom version" in the Version picker, types `1.7.10`, picks
   Forge, and creates the server. It boots Forge 1.7.10 on a Java 8 image with
   no env or image edit.
2. **Snapshot.** The owner types `24w14a` with Vanilla; it runs on the image the template's snapshot ranges give for that week.
3. **Switch an existing server.** In Settings → Version the owner picks
   "Custom version", types `1.12.2`, picks Forge, saves; the server restarts on
   it, exactly as for a catalog entry (same confirm, same restart).
4. **Mods for the custom version.** The Mods tab searches Modrinth/CurseForge
   for Forge + 1.12.2 and installs into the Forge 1.12.2 mod volume, which is
   kept when the server switches away and back.
5. **Bad input.** Typing `1.7.10b`, `1.21-foo`, `latest` or a version the template's rule
   rejects shows an inline error and saving is disabled; the API refuses it
   too. A direct write (kubectl) that passes the CRD's shape check fails the
   server with a clear condition (FR-004).

## Requirements

- **FR-001**: A GameTemplate may declare `spec.customVersion`: a validation pattern for the typed version, the env var that receives it (`VERSION` for itzg), the loaders a custom version can use (each with its own env, e.g. `TYPE=FORGE`), and an ordered list of version ranges mapped to images (the Java runtime). Ranges are given by exclusive upper bound and the last one is open-ended, so every version the pattern accepts maps to an image; `gp-module validate` refuses a `customVersion` whose last range has an upper bound, and the operator treats such a rule as invalid; the CRD checks only the shape (the GameTemplate CRD is near its CEL cost budget, plan research R5). Templates without it offer no custom version (see OD-1).
- **FR-002**: A GameServer selects a custom version with `spec.customVersion: {version, loader}` (OD-2). It is mutually exclusive with a catalog `spec.version` (CEL rule on the CRD). The CRD checks only the shape (allowed characters, lengths, both fields set); it cannot read the GameTemplate, so the template's pattern, loader list and ranges are checked by the API before writing and by the operator after admission (FR-004). No admission webhook is added.
- **FR-003**: The operator resolves a custom selection into the same internal version entry a catalog pick produces: image from the first matching range, the loader's env plus `<env>=<typed version>`, and the loader's per-(version+loader) mod volume. Custom mod volumes use their own name prefix (`cmods-<key>` for the pod volume, `<server>-cmods-<key>` for the PVC, where the key is the version and loader plus a short hash of the pair, so two different pairs never share a volume) where catalog entries use `mods-<id>`, so a custom selection never shares a volume with a catalog id, even one spelled like it. Env order, the `spec.image` override and the mod volume mount are unchanged. Backup, recovery and archive manifests record the custom selection as `<version>+<loader>` where a catalog server records its id, and the upload-restore "archive is older" warning (`archiveGameVersionOlder`) compares only the release number of either form, so the same release never warns whatever the loader; pre-releases and weekly snapshots are not semver-comparable and never warn, as for any non-semver version today.
- **FR-004**: A typed version that fails the template's pattern, a loader the rule does not list, or a version no range covers fails the server loudly (`unknown version`-style condition), like an unknown catalog id today. The API refuses it before writing (400, localized message).
- **FR-005**: The wizard and Settings → Version show a "Custom version" choice after the catalog entries when the template declares `customVersion`: a text field, a loader select, and a read-only line naming the image (Java runtime) it will use. A server already on a custom version shows it selected with its values.
- **FR-006**: The Mods tab and the mod registry search treat a custom version like a catalog entry whose `gameVersion` is the typed version and whose loader is the picked loader (OD-5).
- **FR-007**: Modpack matching (spec 035 FR-014 "All loaders"): a server already on a custom version matches pack versions for its typed version and loader like its catalog entry would. A pack version that no catalog entry can run (neither an exact match nor a closest entry, spec 035 OD-15), but whose loader the template's `customVersion` lists, whose game version passes its pattern and which an image range covers (FR-004), is kept and names a custom version (typed version = the pack's game version, loader = the pack's loader); an exact or closest catalog entry still wins when one exists. Installing it writes `spec.customVersion` (and clears `spec.version`) in the same write as the pack, with the same `servers:write` check as a catalog switch (OD-5). This amends spec 035 FR-014, which now names this exception.
- **FR-008**: The minecraft-java module declares `customVersion`: releases, pre-releases/release candidates and weekly snapshots (OD-3), loaders vanilla, paper, purpur, spigot, bukkit, fabric, quilt, forge and neoforge with no version check (OD-4; an impossible pair fails in the server log). A pre-release or release candidate uses the image of the release it precedes (`1.21-pre1` → as `1.21`). A weekly snapshot `YYwNNx` (Mojang's scheme up to 2025) is matched by year and week against a snapshot range list in the template (before 21w19 → Java 8, before 24w14 → Java 17, later → Java 21; 26.x snapshots use the release form `26.1-snapshot-N` and the release ranges, plan research R4). Release images, as contiguous ranges by exclusive upper bound so every release the pattern accepts (`1.16.6` included) has an image: below 1.17 → `java8-multiarch`, below 1.20.5 → `java17`, below 26 → `java21`, 26 and later (open-ended) → `java25` (same pinned digests as the catalog; ranges verified against itzg's Java guidance before build).
- **FR-009**: Picking a custom version needs the same permission as changing the catalog version under [spec 039](../039-per-server-access/contracts/permission-catalog.md#settings-and-module-selectors). A fleet grant is subject to the same Blocks as a direct grant.
- **FR-010**: Docs (`docs/module-authoring.md`, the template schema in `modules/.schema/`, the minecraft-java README) describe the field and the custom choice.

## Out of scope

- Checking that a typed version really exists upstream before the server boots (unless OD-3 picks it); itzg's own error shows in the Logs tab.
- Custom versions for games other than those whose module declares `customVersion`.
- Changing the existing catalog entries.

## Touches

`operator/api/v1alpha1/{gametemplate,gameserver}_types.go` (+ codegen),
`operator/internal/controller/gameserver_version.go`, `api/internal/handlers/`
(server create/update validation, `registry.go` `activeVersion`,
`registry_server_version.go`), `web/src/routes/CreateServer.tsx`,
`web/src/routes/tabs/settings/Version.tsx`, `web/src/types.ts`, i18n packs,
`design.fig` (+ export), `modules/minecraft-java/template.yaml` and the
module schema (module repo), docs.

The modpack fix in flight (thread "Install any modpack version with all
loaders") edits `registry_server_version.go`; this spec's PR stacks on it or
waits for it to merge.
