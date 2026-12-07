# Feature Specification: Custom game version

**Feature**: `050-custom-game-version`
**Status**: Draft; OD-1 (generic template field), OD-2 (new `spec.customVersion` field) OD-3 (releases and snapshots) OD-4 (any loader, no check) and OD-5 (Mods tab and modpacks) settled, OD-6 open (see `OPEN-DECISIONS.md`)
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
   rejects shows an inline error and saving is disabled; the API and the CRD
   refuse it too.

## Requirements

- **FR-001**: A GameTemplate may declare `spec.customVersion`: a validation pattern for the typed version, the env var that receives it (`VERSION` for itzg), the loaders a custom version can use (each with its own env, e.g. `TYPE=FORGE`), and an ordered list of version ranges mapped to images (the Java runtime). Templates without it offer no custom version (see OD-1).
- **FR-002**: A GameServer selects a custom version with `spec.customVersion: {version, loader}` (OD-2). It is mutually exclusive with a catalog `spec.version` (CEL rule on the CRD).
- **FR-003**: The operator resolves a custom selection into the same internal version entry a catalog pick produces: image from the first matching range, the loader's env plus `<env>=<typed version>`, and the loader's per-(version+loader) mod volume keyed `custom-<version>-<loader>`. Everything downstream of `resolveVersion` (env order, `spec.image` override wins, mod volume mount, recovery/backup manifests) is unchanged.
- **FR-004**: A typed version that fails the template's pattern, a loader the rule does not list, or a version no range covers fails the server loudly (`unknown version`-style condition), like an unknown catalog id today. The API refuses it before writing (400, localized message).
- **FR-005**: The wizard and Settings → Version show a "Custom version" choice after the catalog entries when the template declares `customVersion`: a text field, a loader select, and a read-only line naming the image (Java runtime) it will use. A server already on a custom version shows it selected with its values.
- **FR-006**: The Mods tab and the mod registry search treat a custom version like a catalog entry whose `gameVersion` is the typed version and whose loader is the picked loader (OD-5).
- **FR-007**: Modpack matching (spec 035 FR-014 "All loaders"): a server already on a custom version matches pack versions for its typed version and loader like its catalog entry would. A pack version that no catalog entry fits, but whose loader the template's `customVersion` lists and whose game version passes its pattern, is kept and names a custom version (typed version = the pack's game version, loader = the pack's loader); the catalog entry still wins when one fits. Installing it writes `spec.customVersion` (and clears `spec.version`) in the same write as the pack, with the same `servers:write` check as a catalog switch (OD-5).
- **FR-008**: The minecraft-java module declares `customVersion`: releases, pre-releases/release candidates and weekly snapshots (OD-3), loaders vanilla, paper, purpur, spigot, bukkit, fabric, quilt, forge and neoforge with no version check (OD-4; an impossible pair fails in the server log). A pre-release or release candidate uses the image of the release it precedes (`1.21-pre1` → as `1.21`). A weekly snapshot `YYwNNx` is matched by year and week against a snapshot range list in the template (e.g. up to 20w45 → Java 8, up to 24w13 → Java 17, up to 25w99 → Java 21, later → Java 25; exact boundaries verified against Mojang's Java requirements before build). Release images: ≤1.16.5 → `java8-multiarch`, 1.17–1.20.4 → `java17`, 1.20.5–1.21.x → `java21`, 26.x and later → `java25` (same pinned digests as the catalog; ranges verified against itzg's Java guidance before build).
- **FR-009**: Picking a custom version needs the same permission as changing the catalog version (`servers:write`); no new permission (spec 039 owns roles).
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
