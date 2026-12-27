# Contract: dashboard (spec 050)

Designed in `design.fig` first; these are the rules the design and code follow.

- **Where**: New Server wizard version step and Settings → Version, only when the template has `customVersion`. The "Custom version" card sits after the catalog entries, in the same radio group.
- **Per-server access.** The placement or server supplies the permitted choices. The scoped picker renders `versionChoices` and uses `runtimeTag` for the image label. It needs no launch variables or private image reference. Only a user with Version edit can submit a selection. An existing server’s image override has a separate `canOverrideImage` decision.
- **Card content when selected**: a text field "Version" (placeholder from the template's `customVersion.placeholder`, e.g. `1.7.10`; none when absent), a loader select (template loader order, display names), and a read-only line "Runs on <image tag>" (e.g. `java8-multiarch`) computed by `lib/customVersion.ts`.
- **Validation**: inline under the field, from the same rules as the API (pattern, loader, image coverage). Next/Save disabled while invalid. The pattern is limited to a syntax subset that Go RE2 and JavaScript read the same way (`gp-module validate` enforces it, research R5), so the inline check never blocks a version the API accepts. If a pattern still fails to compile in JavaScript (a template not validated by gp-module), there is no inline check and the API decides.
- **Existing server on a custom version**: the card is selected and filled. Catalog cards stay selectable for editors. Version and loader form one choice when merging drafts. The per-loader mod volume note and the downgrade warning stay as today.
- **Review step** (wizard): version row shows `1.7.10 · Forge (custom)`.
- **Modpack picker** (All loaders): show the switch only with Version view and edit. A row with a custom target names it `1.7.10 · Forge (custom)`; the confirm dialog says the server version changes from what to that custom version.
- **Strings**: all new text through the shared i18n packs (`web.routes.tabs.settings.version.custom_*`, `web.routes.create_server.custom_*`, `web.components.modpack_*custom*`).
