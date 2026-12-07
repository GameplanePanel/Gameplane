# Open decisions: custom game version (spec 050)

All decisions (OD-1 to OD-6) are settled by the maintainer on decision cards, 2026-12-07. Each is asked on a decision card; only the maintainer's answer settles one.

## OD-1: Generic template field or Minecraft-only? (SETTLED: A, maintainer 2026-12-07)

- A. Generic `GameTemplate.spec.customVersion` that any module can declare; only minecraft-java declares it now. (Recommended: one code path in operator/API/web, modules opt in.)
- B. Minecraft-only: hard-code the rule for the minecraft-java template.

**Settled (maintainer picked "Generic template field" on the decision card, 2026-12-07):** `GameTemplate.spec.customVersion`, declared only by minecraft-java for now.

## OD-2: How is the choice stored on the GameServer? (SETTLED: A, maintainer 2026-12-07)

- A. New field `spec.customVersion: {version, loader}`, exclusive with `spec.version`. (Recommended: never collides with a catalog id, readable in kubectl.)
- B. Encode it in `spec.version` as `custom-<version>-<loader>`, no new field.

**Settled (maintainer picked "New field customVersion" on the decision card, 2026-12-07):** `GameServer.spec.customVersion: {version, loader}`, exclusive with `spec.version`.

## OD-3: Which typed versions are accepted? (SETTLED: B, maintainer 2026-12-07)

- A. Release numbers only (`1.x`, `1.x.y`, `26.x`, `26.x.y`), checked by the template pattern. (Recommended)
- B. Also snapshots and pre-releases (`24w14a`, `1.21-pre1`, `1.21-rc1`).
- C. A, plus the API checks Mojang's version list before saving (an outbound call per save).

**Settled (maintainer picked "Releases and snapshots" on the decision card, 2026-12-07):** releases (`1.x`, `1.x.y`, `26.x`, `26.x.y`), pre-releases and release candidates (`1.21-pre1`, `1.21-rc1`, `26.1-pre2`) and weekly snapshots (`24w14a`). No upstream check. Image choice for these is in FR-008.

## OD-4: Which loaders can a custom version use? (SETTLED: A, maintainer 2026-12-07)

- A. Every loader the template has (vanilla, paper, purpur, spigot, bukkit, fabric, quilt, forge, neoforge), no compatibility check; an impossible pair (Fabric on 1.7.10) fails in the server log. (Recommended)
- B. Per-loader minimum versions in the template (e.g. Fabric from 1.14, NeoForge from 1.20.1), refused in the form.

**Settled (maintainer picked "Any loader, no check" on the decision card, 2026-12-07):** every loader the template's `customVersion` lists is offered for any typed version; an impossible pair fails in the server log.

## OD-5: Do the Mods tab and modpacks understand custom versions? (SETTLED: A, maintainer 2026-12-07)

- A. Mods tab: yes (typed version + loader as the registry filter). Modpacks: "All loaders" may offer a custom version when no catalog entry fits the pack (e.g. a 1.7.10 Forge pack). (Recommended)
- B. Mods tab only; modpack matching stays catalog-only.

**Settled (maintainer picked "Mods tab and modpacks" on the decision card, 2026-12-07):** the Mods tab filters by the typed version and loader; the "All loaders" modpack browse offers a custom version when no catalog entry fits a pack version, and installing it writes `spec.customVersion` in the same write as the pack.

## OD-6: One PR or a stack? (SETTLED: A, maintainer 2026-12-07)

- A. One Gameplane PR (CRD, operator, API, web, design export, docs) plus one module PR and its pointer bump. (Recommended)
- B. Stack: CRD/operator/API first, then web.

**Settled (maintainer picked "One PR + module PR" on the decision card, 2026-12-07):** one Gameplane PR with CRD, operator, API, web, design export and docs, plus one module PR (minecraft-java `customVersion`) and its pointer bump.
