# Contract: dashboard (spec 050)

Designed in `design.fig` first; these are the rules the design and code follow.

- **Where**: New Server wizard version step and Settings → Version, only when the template has `customVersion`. The "Custom version" card sits after the catalog entries, in the same radio group.
- **Card content when selected**: a text field "Version" (placeholder from the module, e.g. `1.7.10`), a loader select (template loader order, display names), and a read-only line "Runs on <image tag>" (e.g. `java8-multiarch`) computed by `lib/customVersion.ts`.
- **Validation**: inline under the field, from the same rules as the API (pattern, loader, image coverage). Next/Save disabled while invalid. If the template pattern does not compile in JavaScript, no inline check; the API decides.
- **Existing server on a custom version**: the card is selected and filled; catalog cards stay selectable. The per-loader mod volume note and the downgrade warning stay as today.
- **Review step** (wizard): version row shows `1.7.10 · Forge (custom)`.
- **Modpack picker** (All loaders): a row with a custom target names it `1.7.10 · Forge (custom)`; the confirm dialog says the server version changes from what to that custom version.
- **Strings**: all new text through the shared i18n packs (`web.routes.tabs.settings.version.custom_*`, `web.routes.create_server.custom_*`, `web.components.modpack_*custom*`).
