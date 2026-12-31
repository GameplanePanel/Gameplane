# web — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** @gameplane/web  
**Build:** Vite 8.4 + React 19.3 + TypeScript 7.1 (strict)

## Purpose

The Gameplane dashboard is a React SPA providing a UI layer over the Gameplane API. It exposes Kubernetes GameServer/GameTemplate/Backup/Module operations through browser-based workflows: server creation and lifecycle, mod/player management, file browsing, backup scheduling, multi-cluster routing, RBAC configuration, and audit trails. All persistence and reconciliation logic lives in the operator and API; the dashboard is a pure UX adapter.

## Responsibilities

GameServer domain types include optional `spec.templateRollout` policy/exact
revision request and `status.templateRevision` desired/effective/running digests.
These are CRD/API contracts; no new rollout controls or visual flow are defined.

- Render all authenticated Gameplane CRDs and operations as React pages and interactive forms
- Handle user authentication (local + OIDC) and session management (cookies + CSRF tokens)
- Fetch and cache data via TanStack Query; invalidate caches on Kubernetes watch events (SSE)
- Stream console input/output (WebSocket) and pod/game logs (WebSocket) to the Console and Logs tabs
- Wrap the API client in three layers: thin fetch wrapper (`api<T>()`), typed endpoint namespaces (`Servers`, `Templates`, `Cluster`, etc.), and domain helpers (validations, RCON mode resolution, mod/modpack capability detection)
- Present authorized resources from all clusters and bind operations to an explicit cluster, namespace, name and UID
- Check route permissions, current target grants and reviewed operation-specific decisions before exposing privileged actions
- Validate form inputs against declared server/template schema before submit
- Display real-time resource status (CPU, memory, uptime) and live action metrics from RCON/agent

### Standalone panel installations

- Authenticated `GET /admin/installation` reports `standalone`, `localCluster`, the central API build `version`, and the saved `instanceName`. Both desktop and mobile sidebar headers show the saved instance name, trim surrounding whitespace, and fall back to gameplane for a missing or blank name. Unreadable or malformed general configuration also falls back to gameplane without disabling installation capabilities. Long names truncate within the header and retain the full text in a tooltip. A successful general-settings save invalidates the installation metadata immediately; failed saves retain the previous metadata. About displays that panel version even without local Kubernetes metadata. The dashboard waits for this capability response before making local infrastructure or module requests; a failed capability request does not imply a local cluster.
- A transient background failure can retain the current module view and draft with a Retry message. Withdraw privileged actions on a failed refresh and hide protected data on denial. A failed identity read has its own Retry state.
- Successful removal clears the currently selected registration to an explicit empty selection, preserved across reload, without selecting another workload. Removal errors stay inside the confirmation dialog and reset on dismissal/reopening. Remote Deploy labels use the cluster display name while navigation retains its registration ID.
- Standalone `/clusters` may be empty. The UI must not synthesize a local registration or fetch local inventory, templates, or module catalogs in that state. Existing fleet pages continue to render their empty states.
- Cluster managers can register an existing workload cluster from the Clusters page using its name, display name, and self-contained kubeconfig. Registration does not install an operator or make the panel host a workload node. Removing a registration requires confirmation and leaves running workloads intact. Agent features additionally require remote gateway configuration through the documented API.
- On standalone installations, Modules and Admin → Module sources require an explicitly selected registered cluster. Catalogs, source mutations, module installation, uploads, builder installation, and deployment use that same captured target. Switching the target remounts dialogs so pending form state cannot be submitted to another cluster.
- The Modules page exposes a source editor to users with the required source duties on the selected cluster. Central configuration rights are independent.
- Standalone backup destination settings also require an explicitly selected registered workload cluster. Destination reads and mutations retain that target; switching clusters discards open destination forms.
- Combined installations retain the local module catalog and local module deployment behavior. Account, authentication, configuration, registry, fleet, and sharing endpoints remain management APIs independent of workload selection.
- Standalone About and Updates sections do not query local Kubernetes information; upgrades use panel/API container images.
- Standalone System logs shows container-runtime guidance. On a combined installation, only primary administrators can view local API and operator logs. Discard the previous pod and output after a definitive denial. Cancel pending downloads on a source change. A transient download error leaves the displayed log available. Module reads and management controls check permissions against the selected workload cluster.
- The local-only notifications SSE subscription starts only after installation capabilities confirm a local cluster. Standalone dashboards retain polling and do not retry an unscoped `/events` stream against the panel host.
- Standalone workload grants require explicit remote selection. Keep the primary panel role separate. Remote cluster-wide roles can include permitted module, template, inventory and namespaced duties.

### Website demo

`npm run build:demo` (`vite build --mode demo`, `.env.demo` sets `VITE_DEMO=true`) builds the public demo the project website serves at `/demo/` on GitHub Pages. It is a static site with no API: `src/demo/start.ts` registers the mock service worker under the base path, and `src/demo/handlers.ts` answers every request from the screenshot dataset (`src/test/handlers.ts`) with an in-memory layer in front, so creating, editing, deleting and starting/stopping servers, schedules, restores and users show up in later reads until the tab reloads. The demo starts signed in; after sign-out any username and password sign back in. Requests no mock answers get a 501 instead of reaching the network, and navigations that would leave the demo (OIDC, downloads) get a short page linking back. `DemoBanner` (design: `Login — Demo`, `Dashboard Home — Demo`) sits above every page. `GAMEPLANE_DEMO_BASE` changes the base path (default `/demo/`). GitHub Pages answers a reload or shared link on a dashboard route (`/demo/servers`) with the website's own `404.html`, which sends it to `/demo/?route=/servers`; `src/demo/route.ts` restores that route before the router starts. Routes that reload the document use `appURL()` so they stay under the base. Other builds never include MSW, the sample data or the banner.

## Non-goals / Boundaries

**Design-first rule:** Any change to the dashboard's visual surface (new page, new form field, layout shift, color/icon change) originates in `design.fig` (OpenPencil or Figma), not in React code. The design file is the source of truth for all UI design; code-led redesigns are reverted. See docs/architecture.md and CLAUDE.md rule 1.

**API-only:** The dashboard never speaks directly to the operator or agent. All reads/writes flow through the Kubernetes API server and the REST/WebSocket API gateway (`api/`).

**Internal readiness:** Dashboard nginx returns 404 for `/readyz` and everything under it (`/readyz/postgres-ha`), also under a version such as `/api/v1`, including query strings and normalized paths, before SPA routing or API proxying. Kubelet probes reach the API directly; public traffic cannot consume its database readiness slot. The nginx proxy smoke test checks rejection against a live upstream and confirms ordinary proxying still works.

**Versioned addresses:** everything under `/api/` goes to the API, whatever the `Accept` header. `/servers/{name}/files/stream` and `/restores:upload` under any version get the same upload limits as the addresses without a version. The dashboard itself uses the addresses without a version.

**Download links:** nginx picks the SPA shell or the API by the `Accept` header, and browsers may ask for `text/html` when a link starts a download. `/servers/{name}/files/download`, `/servers/{name}/logs/download` and `/backups/{name}:download` therefore always go to the API (`$force_proxy` in `nginx.conf.template`).

**Browser hardening:** nginx sends the SPA shell with a build-generated `Content-Security-Policy` (`cspHeader` in `vite.config.ts`: inline boot scripts allowed only by hash, no third-party script, style or font hosts), `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: no-referrer` and HSTS. Fonts (Geist, JetBrains Mono) are bundled from `@fontsource/*`, so no page, the login page included, loads a third-party stylesheet or tells a font CDN who visits. nginx runs with `server_tokens off`, so neither its `Server` header nor its own error pages carry a version. Production builds drop `public/mockServiceWorker.js` (`dropMockWorker` in `vite.config.ts`); only the E2E mock mode and the website demo build serve it.

**Pre-auth privacy:** The login page and any unauthenticated screen must not leak internal state: no hostnames, cluster names, server counts, version strings, user lists, or "user not found" errors. See docs/security.md "pre-auth privacy" and CLAUDE.md rule 3.

**Cluster-bound WebSocket:** Server streams carry the open server's explicit cluster and namespace. Reconnects retain that target; leaving the server view closes its streams. Changing an infrastructure selection cannot retarget a stream. Pod logs and PTY attach use the target Kubernetes client; remote agent streams use the configured authenticated gateway and fail closed when unavailable.

## Unified cluster views

The [unified dashboard](../docs/unified-dashboard.md) combines authorized
resources across clusters. [Cluster administration](../docs/multicluster-ui.md)
retains a separate inventory selection. `design.fig` and the
[design exports](../assets/design-export/MANIFEST.md) define the visual surface.

- Dashboard, Servers, Backups and global Search consume `/fleet/*` envelopes. Exact cluster/namespace filters request narrower backend results so they can recover resources omitted by the combined result limit. Authorized scope metadata keeps filter options available for empty or unavailable clusters. Fleet lists and search results clear on the first access denial. A throttled read gets one retry after `Retry-After`. The six fleet endpoints share an account budget, so the dashboard spaces concurrent retries at least one second apart. Cancelling a query releases its place. When a backup or destination read is tied to a UID, a missing or changed target also clears its details and actions immediately. Temporary service failures still use the backup retry policy.
- Each row retains `{cluster, namespace, name, uid}`, resource data and exact target permissions. Same-named resources in different clusters remain distinct. Fleet, search and dashboard links carry `cluster`, `ns` and `uid`. Legacy routes without a cluster resolve local, independently of remembered infrastructure selection. When resolving a legacy namespace, record the returned UID as well.
- `createRequestClient`, `createResourceClient` and `ResourceTargetProvider` bind JSON requests, raw file/download paths, dialogs, chained mutations and WebSocket URLs to the original scope. Each visit waits for fresh server and access responses with matching identities before mounting actionable children. A link with a UID sends it on the first read. A replacement cannot inherit the link or trigger permission probes through it. Background refreshes for the same identity preserve active edits. Instance query keys include UID; the current server-object lookup and namespace collections use stable scope keys so a replacement object can be detected and forms remounted.
- Creation and cloning open only a response with the submitted name, the exact namespace and a new UID on the selected cluster. If the write succeeds with an empty or mismatched response, return to the refreshed server list. Never retry that write or reuse a clone source UID.
- Server controls use `/servers/{name}/access` and operation-specific previews. Direct and inherited grants can contribute to the same decision. Owner-only sharing, management of a server, full-object writes, recovery and capture have distinct checks. The API is authoritative.
- Networking links to an address conflict holder only when the detail response supplies its current UID and a valid server reference. Carry the holder’s UID, its namespace and the selected cluster. A missing identity or a message from an older panel shows the conflict without the name. Translate public failure causes independently of raw provider diagnostics.
- Fleet totals visibly distinguish complete, partial, failed and truncated reads. CPU/memory percentages use summed measured usage divided by matching capacity; missing measurements are unknown. Fleet storage totals report provisioned capacity. Player totals indicate missing server readings.
- Storage cards retain the Bound-PersistentVolume provisioned numerator and use IEC units. The optional stats `storageCapacitySource` selects the capacity caption: `openebs-lvm` is game-data capacity, `node-ephemeral` (or an omitted legacy field) is system storage, and combined inventory with different sources is combined capacity. Configured-pool read failures retain unavailable/partial inventory behavior without substituting system capacity or zero. Card layout, overcommit handling and non-storage byte formatting are unchanged.
- The Disk card on a server's Overview shows a percentage when the agent reports both usage and a positive capacity. With usage alone it shows bytes used, including zero. An em dash means usage is unknown. When a percentage is unavailable, the subtitle shows the requested volume size if configured, labeled as a request.
- Cluster registration and node selection live in infrastructure administration. Accounts, panel roles, panel-wide audit and installation settings are central. Module actions and workload assignments are bound to a specific registration.
- Creation uses eligible placements and templates supplied by `/fleet/placements`. An initial placement is captured once, changing placement resets the draft, and losing that placement does not automatically choose another. All creation follow-ups and success navigation retain the captured target. This adds no cross-cluster scheduler or data migration.

Coverage includes duplicate-name navigation, exact permission boundaries, asynchronous target retention, unavailable and capped responses, weighted metrics, and desktop/mobile filtering. Repository suites run in GitHub Actions.

## HeroUI Component Layer

The dashboard's visual surface composes its foundational atom components on `@heroui/react` (HeroUI v3) primitives, `@heroui/styles`, and Gameplane brand design tokens. These atoms reside in `web/src/components/ui/` — the Gameplane composition layer over HeroUI — and form the basis for every screen:

- **StatCard** — displays a metric with label, value, and optional trend indicator
- **PhaseChip** — status badge rendering server phase (Running/Stopped/Pending/Failed) with semantic color
- **PageHeader** — page title, description, and action button slot
- **ConfirmDialog** — high-stakes confirmation modal with warning styling
- **DropdownMenu** — contextual menu with keyboard navigation and icon support
- **FilterPopover** — filter/search popover with form controls
- **LoadingCard** — skeleton placeholder during data fetch
- **ErrorCard** — error state card with message and recovery action slot
- **ErrorBanner** — top-of-page alert for form/request errors; shows short status text instead of raw HTML when APIError.isHTML is set
- **Meter** — horizontal progress indicator with percentage display
- **Sparkline** — mini inline chart for resource trends (CPU, memory)
- **GameIcon** — cached game-specific icon with fallback

Each atom composes HeroUI's headless react-aria-components (Adobe React Aria) and applies Gameplane's brand palette — pink accent (orange in the Legacy preset), dark default mode, light mode supported — via HeroUI's semantic token layer. Token mapping from Gameplane brand values to HeroUI variables is documented in `specs/done_014-heroui-web-rebuild/contracts/theme-tokens.md` (FR-013).

Screens import HeroUI components from `@heroui/react` and atoms from `@/components/ui/`. No screen imports `@radix-ui/*` or `class-variance-authority`, and neither is in `web/package.json`.

## App shell, login and theming

### Shell components

**Composition root:**
- **`AppLayout.tsx`** — layout orchestrator: composes `AppShell` (layout), `Sidebar` (fixed or drawer variant), `TopBar` (breadcrumbs + search + notifications), and the authenticated page outlet. Owns identity loading, 401 redirects, permission-aware navigation and appearance integration. The ordinary shell has no global cluster selector; infrastructure navigation uses the registry's inventory capabilities.
- While a background identity poll retries or the service is temporarily unavailable, retain the last confirmed identity and keep editors mounted. A 401 or 403 clears that identity. Never restore it on a later failed poll. With no confirmed identity, wait for a successful read before rendering privileged views.

**Layout atoms:**
- **`ui/AppShell.tsx`** — pure layout wrapper: renders sidebar fixed-width, topbar + main content in flex column. No mobile logic (owned by Sidebar's drawer variant).
- **`ui/Sidebar.tsx`** — left navigation: fixed variant (always visible on desktop) or drawer variant (mobile off-canvas). Renders nav groups + items, active route highlighting, appearance toggle footer, and user-info footer with logout. Permission gating is computed by AppLayout; Sidebar renders whatever nav items it receives.
- **`ui/TopBar.tsx`** — horizontal header: hamburger (mobile), breadcrumb slot, cluster selector slot, global search slot, notifications slot, user menu (avatar + logout). All four slots are ReactNode — each slot component fetches its own data (no centralized fetching in TopBar). `AppLayout` passes no cluster selector. The user menu also links to Theme & Appearance and MCP tokens.
- **`ui/Breadcrumbs.tsx`** — route-hierarchy breadcrumbs: renders the tree path (gameplane / Servers / my-server) from `buildCrumbs`. Distinct from `ui/PageHeader.tsx`'s internal page-level breadcrumbs.
- **`ui/NotificationsPanel.tsx` (T049)** — bell icon + popover + SSE notification list: owns the `openEventStream` subscription and local state (same as today's `Notifications()` in AppLayout). Fetching moved into the component, not centralized in AppLayout. Each watch event schedules an invalidation of the queries that show its kind (`queryFilterForKind` in `lib/sse.ts`: the `["templates"]` prefix, or a predicate matching the `["fleet", <kind>, …]` lists, the per-server `["resource", …, "collection", <kind>]` lists and, for servers, the server-detail `["resource", …, "server"]` query), and events of the same kind within 500 ms (`INVALIDATE_COALESCE_MS`) share one invalidation. A MODIFIED event is ignored (no notice, no invalidation) when the object's `(metadata.generation, status.phase)` signature equals the last one seen for it, which filters out the agent's ~20 s status heartbeat patches; ADDED and DELETED are always shown, DELETED forgets the signature. If a fetch for that kind is already in flight when the timer fires, the invalidation waits for it to settle (re-checking every 500 ms) and then refetches. The in-flight read is never cancelled, which would starve it under a steady event stream, and its possibly pre-event result is never taken as current. Pending timers are cleared on unmount.
- **`ui/GlobalSearch.tsx` (T050)** filters the fleet results. Keyboard and pointer selections follow the cluster, namespace, name and server UID across refreshes. If the selected server disappears, Enter waits for a new selection or search. Copied links keep the UID and the dashboard base path, including `/demo/`. Returning to the input during the click delay keeps the results open.
- **`ui/AppearanceToggle.tsx` (T052)** — three-state appearance mode selector (light/dark/system): dispatches `onChange` to parent (AppLayout), which owns the `useTheme()` hook. Uses HeroUI `ToggleButtonGroup` or fallback three-button set.

**Page-level components:**
- **`PageHeader.tsx`** — route-level page header: thin wrapper around `ui/PageHeader`, passing through `title/subtitle/actions/breadcrumbs` unchanged. Used by route pages.
- **`ClusterSelector.tsx`** — HeroUI dropdown used by `ModuleTarget` (Modules and Module sources), with authorized registrations, phase colors and a **View all clusters** action. It changes the infrastructure selection without setting a default target for server operations.
- **`Login.tsx`** — login form on HeroUI `Label`/`Input`, `Alert` for errors and `Button` for actions, plus the SSO buttons, the language picker and a static marketing panel. SSO buttons show the provider's display name from the pre-auth `Auth.providers()` response, never an issuer URL. When that response has `autoRedirect: true` and exactly one provider, not local, `lib/ssoRedirect.ts` calls `location.replace` with its start URL, once per page load and never in the demo build. `/login?signed-out`, where both sign-out actions go, suppresses it; the 401 redirects use plain `/login`. The page is blank until the response arrives and while the redirect leaves, for 2 seconds at most, then it shows. Follows the pre-auth privacy rule (see Security considerations).
- **`Dashboard.tsx`** — landing page: renders fleet server/player summaries and inventory statistics, with optional cluster filtering and partial-coverage indicators. Missing measurements remain unknown. Recent-activity rows for audit entries whose path ends in `/auth/login` read "<actor> signed in" for a 2xx status and "<actor> failed to sign in" otherwise.

### Theme Integration & Boot Script

**Appearance selection:** Two mechanisms work together to avoid theme flicker on page load:

1. **Boot script in `index.html`** (see "User Theme Customization" below):
   - Runs as the first script in `<head>` (before any stylesheet)
   - Reads `localStorage.getItem("gameplane-theme-prefs")` first (feature 016 prefs cache, authoritative); the legacy `gameplane-theme` key (light/dark/system only) remains the fallback when the prefs cache is absent
   - Resolves system theme via `window.matchMedia("(prefers-color-scheme: dark)")`
   - Sets `document.documentElement.classList` (add/remove "dark" and "light") and `document.documentElement.dataset.theme`, plus `data-theme-preset` ("pink" | "legacy") and `data-theme-type` ("preset" | "custom_colors")
   - Boot-time unauthenticated guard (FR-011): on `/login` and `/share/*` the cached prefs are never applied — those routes force pink/no-overlay chrome for their whole lifetime
   - Gracefully handles localStorage unavailability; keeps the dark default from markup

2. **`AppearanceToggle.tsx` + `AppLayout.tsx`:**
   - AppLayout calls `useAppearance()` (custom hook) to get theme state and setter
   - Passes `theme` and `setTheme` as props to Sidebar
   - Sidebar renders `AppearanceToggle` with `value` and `onChange` callbacks
   - On toggle, AppearanceToggle calls the `onChange` callback (wired to `setTheme`)
   - `setTheme` syncs to localStorage; `useAppearance()` calls `applyThemePreferences()` (web/src/lib/useThemePreferences.ts) via useEffect on every theme change
   - `applyThemePreferences()` (web/src/lib/useThemePreferences.ts) explicitly sets both `document.documentElement.classList` (adds/removes dark/light) and `document.documentElement.dataset.theme = resolved`, ensuring consistent theme application without requiring a separate hook from HeroUI

**Shipped default:** `<html class="dark" data-theme="dark">` in markup (dark theme as the no-JavaScript fallback; overridden by boot script if a stored preference exists).

### User Theme Customization (spec 016)

Spec: `specs/done_016-user-theme-customization/`. It covers the preset tokens, the extended boot script, preferences sync, the isolation/safe-mode guards, the Theme Settings page (`ThemeSettings.tsx`), `SafeModeBanner`, the keyboard shortcut (`AppLayout.tsx`), the login-page safe-mode link (`Login.tsx`), the custom-colors derivation utility (`deriveCustomThemeTokens` in `lib/theme-derivation.ts`), and the export/import utilities (`lib/theme-export.ts`). Design specs live in `specs/done_016-user-theme-customization/contracts/` (theme-ui.md, theme-tokens-v2.md, theme-export.md). The `ThemeExport` wire type is declared in `src/types.ts` and is consumed by the export/import utilities.

**Preset token system (`web/src/styles/globals.css`):**
- The default (Pink) preset keeps the HeroUI semantic tokens: `[data-theme]` / `.dark` / `.light` blocks define `--accent` (pink `#FF4FA3` dark / `#DB2777` light), surfaces, borders, fields, focus, link, etc.
- The **Legacy preset** adds `data-theme-preset="legacy"` blocks (dark + light) that rebind the same HeroUI semantic variables to the historical Gameplane orange palette — dark accent `oklch(69.11% 0.1944 44.01)` (#F97316), light accent `oklch(62.0% 0.20 40.0)` (#EA580C), dark ground `#0F0F0F`, card `#1C1C1C`, border `#292929`. Only CSS variables rebind, so every screen adapts with zero component changes (research.md R-02)
- The old `--gp-*` HSL triplets are retained alongside (renamed to avoid HeroUI token collisions) for legacy consumers
- The active preset is selected by the `data-theme-preset` attribute on `<html>` ("pink" default | "legacy")

**Accessibility guards (globals.css):**
- `@media (forced-colors: active)` — the OS palette wins: semantic tokens are restored to CSS system colors with `!important` (beats the higher-specificity preset selectors and any runtime-injected overlay), interactive controls get `forced-color-adjust: auto`, and links use `LinkText`
- `@media (prefers-contrast: more)` — field/border strokes (`--border`, `--separator`, `--field-border`) are strengthened to `CanvasText`

**Boot script hydration contract (inline `theme-boot` script, `index.html`, first script in `<head>`):**
- Storage key: `gameplane-theme-prefs` (localStorage), JSON shape `{ themeType, presetId, appearanceMode, customColors, customCssEnabled, customCss }` (the `UserThemePreferences` type minus `updatedAt`); the legacy `gameplane-theme` key (light/dark/system only) is the appearance-mode fallback when the prefs cache is absent
- Applies everything synchronously pre-paint (FOUC-free): `.dark`/`.light` class + `data-theme` (resolved from `appearanceMode` via matchMedia; markup's dark default survives unavailable matchMedia or storage), `data-theme-preset`, `data-theme-type`
- Unauthenticated guard: on `/login` and `/share/*` cached prefs are never applied (those routes pin pink/no-overlay themselves); only the legacy appearance key applies there
- Custom CSS overlay: when `customCssEnabled` and non-empty `customCss` and NOT safe mode, injects `<style id="gameplane-custom-css">` as the **last** `<head>` child (so user rules win at equal specificity); otherwise `data-custom-css="off"`
- Safe-mode skip: `?safe-mode=1` in the URL, or sessionStorage `gameplane-safe-mode` of `"1"`/`"true"`, suspends only the overlay (base theme still applies)

**`useThemePreferences` (`web/src/lib/useThemePreferences.ts`) — AppLayout-owned preferences pipeline:**
- Reconciles the backend `preferences` from `GET /users/me` over the localStorage cache: backend wins on drift (e.g. a change made on another device), rewriting the cache and re-applying the DOM
- `updatePreferences(patch)` updates the page and cache before `Users.updatePreferences` sends `PUT /users/me/preferences`. If the request fails in the same session, the hook restores the previous settings and reports the error through `onError` and the `gameplane-theme-error` window event. Theme settings displays the error inline.
- A connectivity failure queues a retry for the next `online` event in the same session. A cookie change or a new sign-in invalidates the open editor. Discard queued writes and late results, including resets and rollbacks, so an earlier account cannot replace the active theme or restore its CSS in the shared browser cache.
- PUT body follows FR-012 retention: optional custom fields are omitted when unset — never sent as explicit nulls
- Keeps `data-theme-preset` / `data-theme-type` / `data-custom-css` and the `#gameplane-custom-css` overlay in sync on every change ((re)append keeps the overlay last in `<head>`), and re-resolves the base theme when the OS preference flips while in "system" mode (matchMedia subscription)
- `AppLayout.tsx` consumes the hook through `useAppearance()`: when a profile is loaded, AppearanceToggle changes persist through the preferences pipeline (optimistic apply + PUT, syncing across devices); without a profile it falls back to the legacy `gameplane-theme` key + direct apply. `unmountCustomCssOverlay()` runs on AppLayout unmount and on logout — the overlay is an authenticated-only surface, and the stored stylesheet is never deleted by unmounting (disable-vs-reset)

**Unauthenticated isolation (FR-011) — route-lifetime pinning:**
- `enforceUnauthenticatedTheme()` (`web/src/lib/enforceUnauthenticatedTheme.ts`) pins `data-theme-preset="pink"`, `data-theme-type="preset"`, `data-custom-css="off"` on `<html>` and strips `#gameplane-custom-css` / `#gameplane-custom-theme-vars` for the route's lifetime, via a `MutationObserver` that reverts any flip (covers residue from a previously logged-in session on the same browser). Light/dark state is deliberately untouched
- Mounted by `Login.tsx` and `Share.tsx` as a route-level `useEffect(() => enforceUnauthenticatedTheme(), [])`; complements the boot-time guard in `index.html`, which only covers the pre-paint window

**Client endpoints:** `Users.updatePreferences` / `Users.resetPreferences` (Layer 2 above); `Users.me()` returns `preferences` embedded (types.ts `User.preferences`)

### Theme marketplace (spec 043)

Spec: `specs/043-theme-marketplace/`; API contract `contracts/themes-api.md`. Client: `Themes` in `web/src/lib/endpoints.ts`; types in `src/types.ts` (`ThemeCatalogItem`, installed themes, `themeType: "installed"` with `installedThemeId` / `installedTheme` on `UserThemePreferences`).

**Screens (`router/tree.tsx`, under the app layout):**
- `/settings/theme/catalog` (`routes/ThemeCatalog.tsx`) — any signed-in user. One `Themes.catalog()` fetch; search, source and tag filters run client-side so the filter options stay complete. Cards (`components/themes/ThemeCard.tsx`) offer Preview, Install, Update and Remove for the user's own copy; Preview and Install are offered only for a valid entry (an invalid or Not verified card has no Preview and a disabled Install, as on its detail page), because the API serves tokens and previews and installs only valid entries; sources the API reports as failing are listed with their error.
- `/settings/theme/catalog/$id` (`routes/ThemeDetail.tsx`) — both previews, metadata, description and changelog (text only, never HTML; the homepage link only for http(s)), the problems list of an invalid or unverified entry, and the same actions.
- `/settings/theme` (`routes/ThemeSettings.tsx`) — lists the installed themes (select, update, remove; "Source removed" when the API says so) next to the spec 016 presets and custom colors. The Installed themes card shows once the installed list loads, also when it is empty ("No themes installed yet"), because its Browse themes button is the way into the catalog; it stays hidden when the list fails to load.
- `/settings/theme-sources` (`routes/ThemeSources.tsx`) — admin page behind `RequirePermission` with `themes:manage`: list, add, edit, enable/disable, refresh and delete sources. The built-in `official` source can be disabled and edited but not deleted. The source dialog takes a credential Secret by name (`credentialSecret`), like module sources; it never asks for or shows a credential value. An empty field sends `null` (clears a stored name), a `local` source sends no `credentialSecret`, and an unchanged edit keeps a stored signature policy, including `requireTransparencyLog`. Refresh answers 202 before indexing ends, so the list is polled every 2 seconds until that row shows a new sync result, for a minute at most. The catalog, detail and sources pages show a loading card, and an error card with Retry when the catalog or the installed-themes list fails.

**Preview (`lib/useThemePreview.ts`, `components/ThemePreviewBanner.tsx`):** a preview applies a catalog or installed theme in memory through `applyThemePreferences` and never writes localStorage or calls the API. It stays on while the user moves between pages (valgul 2026-11-27, as in the design), with the banner mounted in `AppLayout`. It ends on Exit (re-applies the saved preferences from the cache), Keep (installs and selects the theme, or selects the installed copy, then the refetched preferences apply), a reload, or the banner unmounting. In safe mode a preview is refused with a message. Only the latest Preview click starts a preview. A Keep retry after a failed save skips an update that already succeeded. While a preview is active, paths that refresh the saved theme (profile refetch, appearance changes and their rollback, OS appearance changes, leaving Theme settings) re-apply the preview instead (`applySavedThemeOrPreview`); Theme settings keeps it on screen until the draft is edited or reset, which ends it. In Theme settings every base change (another pick, reset, import, removal) bumps a revision, so a slow fetch or update for an earlier pick is dropped.

**Installed theme render order (`lib/useThemePreferences.ts`):** with `themeType: "installed"`, the theme's tokens for the resolved mode go into `#gameplane-custom-theme-vars` under `html[data-theme-type="installed"][data-theme]` (beats every preset block), then the theme's own sanitized CSS in `#gameplane-installed-theme-css`, then the user's custom CSS overlay `#gameplane-custom-css` last, so the user's overlay still wins. A theme with tokens for one mode only pins the page to that mode. Server tokens pass `normalizeInstalledRender` before they reach the DOM. The pre-paint boot script in `index.html` does not render installed themes; they apply once the app loads the cached or fetched preferences.

**Safe mode and unauthenticated views:** safe mode (`?safe-mode=1`, or the `gameplane-safe-mode` session flag) suspends the installed theme as well as the overlay and renders Modern Pink, so Settings → Theme stays reachable. Entering safe mode ends any active preview, re-applies the saved preferences and unmounts the overlay; stored preferences, the stored stylesheet and localStorage are kept. When the keyboard shortcut cannot write the session flag, safe mode is kept in memory for the page load (`markSafeModeActiveInMemory`). `enforceUnauthenticatedTheme()` also strips `#gameplane-installed-theme-css` on `/login` and `/share/*`. The spec 016 export records an installed theme as `{source, name, version}` only; importing it where that theme is not installed falls back to Modern Pink with a notice (`lib/theme-export.ts`).

## Servers list and server detail

### Screens and Routes

1. **Servers** (`web/src/routes/Servers.tsx`)
   - List authorized servers in a responsive table or stacked mobile cards. Keep the cluster and namespace alongside the name.
   - Filter by location, game and namespace. Search, phase and usage indicators apply to visible servers. Power controls require the specific verb from the matching fleet row.

2. **Server Detail** (`web/src/routes/ServerDetail.tsx`)
   - The header displays status and permitted actions. Stop during Pending or Starting still requires `power.stop`.
   - The available tabs depend on the effective template, server phase, deployment capabilities and current access.

### Tab Components

The server detail view includes the following panels and tabs.

1. **Overview** (`web/src/routes/tabs/Overview.tsx`)
   - Composes `ServerStatusCard`, `ServerSleepCard`, `ServerActionsCard`, `EventList` for status, sleep state, lifecycle actions, and recent pod events
   - Live metrics: CPU %, memory %, disk % with Sparkline
   - Uses HeroUI Card/CardHeader/CardContent/Alert; ui/ Sparkline

2. **Events on Overview** (`web/src/routes/tabs/Events.tsx`) for users with permission to view this server’s events. Previous event links open the panel on Overview.
   - Kubernetes events (image pull, scheduling, crash-loops, agent startup) rendered via `EventList` (`web/src/components/server/EventList.tsx`, imported line 6)
   - Filter state (all/info/warnings) via HeroUI Button
   - Uses HeroUI Button, Card

3. **Console** (`web/src/routes/tabs/Console.tsx`)
   - A single xterm surface combines recent output and the command bar. PTY uses the interactive channel with an optional authorized history snapshot. RCON pairs command replies with the live pod tail when allowed. Input requires both `console.send` and `logs.live`, a supported transport on this server's effective template, and a permitted preview for that transport. The console is read-only for users with output access alone. A disconnected terminal keeps the unsent draft and waits for an explicit submission after reconnecting.
   - RCON text replies normalize LF and CRLF to terminal CRLF, preserving indentation and content so each line starts in column zero. PTY output retains its raw terminal line endings and control sequences.
   - Command bar under the terminal (`ConsoleShell.tsx`): Send or Enter submits; ArrowUp/ArrowDown recall the last 100 commands sent from this tab (consecutive repeats collapsed), and ArrowDown past the newest restores the unsent line. History lives per mount and is not persisted

4. **Logs** (`web/src/routes/tabs/Logs.tsx`)
   - The server's effective actions gate live output and filters (`logs.live`), Earlier output and paging (`logs.history`), and Download (`logs.download`) independently. Losing history access drops any replayed output and reopens an authorized live stream. Losing live access closes the socket. A change to `canViewSetupLogs` discards earlier pod pages and reconnects the pod replay, even if the user keeps both log grants. The console also discards a terminal that loaded pod history. A missing flag from an older API can mean the buffer includes setup output. Treat the first explicit denial as a scope change. Game file streams and RCON sessions using only live game output keep their filters and drafts.
   - The full effective template indicates a configured log file through `spec.logPath`. The scoped projection provides `spec.hasGameLog: true` without exposing a path. Either allows the Game log choice beside Container output and makes the file eligible for download. A download-only grant shows Game log and Download, without opening a socket or reading history. No configured file means no file download. WebSocket upgrades and browser downloads carry the current server UID as `expectedUID`.

5. **Files** (`web/src/routes/tabs/Files.tsx`)
   - Monaco is lazy-loaded. Folder and file creation, deletion, upload and download require operation-specific decisions. Destructive actions ask for confirmation.
   - The new file/folder name prompt explains a rejected name inline ("Names can't contain "/" or be "." or "..".") and marks the input `aria-invalid`; Create stays disabled
   - A `file` deep link can open an authorized path directly, even without list access. A trailing slash browses a directory. Validate the exact path and requested operation before reading or writing.
   - Open tabs and drafts are scoped by cluster, namespace, name, UID and path. Serialize writes per file. Save queued changes after the current write, even during navigation, while permission remains valid. Keep a failed draft for retry in the same session. Closing a dirty file waits for saving. Deletion waits for outstanding writes, invalidates stale reads and resumes autosave if deletion fails. Browser navigation controls the visible mobile pane.
   - Check one or more paths to download a ZIP, create a ZIP in the current directory, or confirm deletion. The file manager identifies failed paths and keeps them selected.
   - New file uses POST `/files/create` with the encoded path, namespace/cluster scope, credentials and CSRF headers. The agent atomically refuses existing entries with 409; a conflict or unsupported older agent/gateway keeps the prompt open, shows the error and does not select a file or invalidate the list. Never fall back to `/files/write`; editor saves and uploads retain overwrite behavior. The folder, file and ZIP name dialogs lock the name, Cancel, Escape and outside clicks until the request settles.

6. **Players** (`web/src/routes/tabs/Players.tsx`)
   - Online player snapshot, ban list, whitelist management, and a read-only configured Operators list with its own count. Operators show names and optional UUIDs, including offline entries; loading, empty, and failed reads are distinct. Refresh reloads the snapshot and all supported lists. Failed operator reads hide previously loaded identities until a successful refresh.
   - Operators require `players.operators` and agent support. The retired `isCollaborator` response flag never permits an operator lookup, including with a legacy snapshot. A transient snapshot failure can still permit independent discovery. Authorization failures prevent discovery, and 404 or 501 hides unsupported operations.
   - The player list separates display text from action targets. Overview can show an authorized count without revealing roster identities.
   - Kick, Ban and Unban on **Players** and narrowly delegated moderation actions require positive grants and a current `GET /servers/{name}/players?projection=capabilities` response. Use each row’s opaque, action-specific target when addressing that person. An entered name is a separate input. Kick and Ban require fresh-roster support. A full console shortcut instead takes the game’s native target, such as a BattlEye connection number.

### Console and Logs Engines

Console and log WebSockets use `web/src/lib/ws.ts`. Bind each channel to the selected cluster, namespace and server UID. Review the concrete operation for each live stream, history source and download. A user may read logs even when command submission is denied.

### Server Component Helpers

The action dialogs in `web/src/components/server/` use the current server target.

- **Clone** previews the prospective name and the copy’s placement, policy and destination. Recheck the source UID and generation before submission. Capture starts off. Keep workload control pins and service credentials out of the copy.
- **Transfer** requires owner or primary panel administrator authority and effective visibility. Read eligible recipients through the server’s `access/transfer-options` endpoint. With `users:list` or `users:read`, choose from the authorized directory. With only `users:lookup`, identify the recipient by exact username. Without either form of discovery, enter a known positive, safe integer user ID. A failed directory read cannot fall back to another mode. Show the exact recipient and recheck it at confirmation. Hide an undisclosed owner. An authority or target change withdraws the review. The server rejects an ineligible recipient. Other grants determine the previous owner’s remaining access.
- **Wipe and delete** have separate confirmations. A wipe asks the operator to confirm the server name.
- **ServerStatusCard** shows a dash when the agent reports no game version.
- The **Game Template Roles** page keeps `candidate.quickActions` separate from the declaration set. A primary panel admin reviews and publishes one eligible permission at a time. For example, `quick:save-world` grants nothing until assigned to a custom role or server member. The action ID remains `save-world`. Reapprove changed definitions before reusing suspended grants.
- The role, member and Block pickers distinguish published commands by template, action ID and definition. Choosing one command in a Block sends its exact selector. A missing selector would block every command. Keep **Reapprove permission** available after rollback because restoring the old definition does not clear a server's suspension.
- **ModuleNotesNotice** sits above the tabs of a server. It shows the important release notes of a module version that the server does not run yet, and those of the last update until someone with `settings.general.edit` dismisses them. It names the version that the server really runs. An API without the route shows nothing.
- **ServerActionsCard** uses the current server decision for each [quick action](../docs/module-authoring.md#actions) and checks its transport. The API marks full console shortcuts with `consoleShortcut: true` on the authorized action. Treat it as a display hint. The API decides access again at dispatch. Delegated moderation still needs the current player capability. Console shortcuts can return raw RCON details or a short PTY excerpt including concurrent lines. Delayed output stays on **Console**. A send acknowledgement alone does not confirm the game applied the change.
  - A `currentFrom` parameter can use a live metric until the user edits it. The confirmation dialog takes its accessible name from the action heading. Escape cancels before submission. While a command is running, keep the confirmation open and disable dismissal, matching the disabled Cancel button. Permission or target changes still invalidate the selection.
- **ServerSleepCard.tsx** (158 lines) — Server sleep/idle state summary; HeroUI Card/Alert (line 2) plus a `Chip` re-exported from ui/PhaseChip (line 6)
- **EventList.tsx** renders the Kubernetes events panel on Overview.
- **PortOverridesEditor.tsx** (82 lines) — Port configuration helper used by Create Server and Settings > Networking; HeroUI Input/Button (line 1)
- **ConfigFields.tsx** — `ConfigFieldInput`/`ConfigFields`: schema-driven config field renderer shared by the Create wizard (variant `wizard`, stacked) and Settings > Game configuration (variant `settings`: label-left rows, required marker, write-only passwords with Remove/Undo via `removing`/`onRemove`/`onUndo`, file note, inline errors); native selects for enum and bool, text input with numeric keyboard for int

### File uploads

The Files tab uploads through `routes/tabs/UploadTray.tsx` (the tray) and `uploadQueue.ts` (statuses and error mapping). `Files.uploadStream` sends each file as one raw `PUT /servers/{name}/files/stream` with `XMLHttpRequest`, because `fetch` cannot report upload progress.

- Files upload one at a time into the folder that was open when they were picked. The Upload button is disabled while an upload runs, without control access, and while the files pod is starting.
- The tray sits at the bottom right. Each row shows Waiting, bytes sent with a percentage, Done, Cancelled, or "Failed at N%" with the reason: connection lost, larger than the upload limit (413, with the limit when the API names it), not enough free space (507), or the API's own message.
- **Cancel** stops one file and **Cancel all** stops the batch. The server removes the part written so far and the old file stays, unless the upload had already finished on the server; the row then still shows Cancelled although the file was replaced. **Retry** sends a failed file again from the start.
- When the batch ends, finished and cancelled rows go and failed rows stay. Leaving the tab cancels a running upload.

## Mods, Modpacks, Backups and Settings tabs

This section covers the Mods, Modpacks, Backups and Settings tabs. Spec 039 adds separate authority and identity checks to their workflows.

### Screens and Routes

1. **Mods** (`web/src/routes/tabs/Mods.tsx`)
   - Templates declare file-based or ID-list management. Installed content and registry search use separate permissions. Show only authorized installation, upload, removal and update actions.
   - ID-list editing requires a successful read and current ETag. Send the reviewed version in `If-Match`. A 412 requires a fresh review. A denied refresh withdraws the list, including an open dialog.

2. **Modpacks** (`web/src/routes/tabs/Modpacks.tsx`)
   - Show declared providers, compatible versions and the visible active pack. Review the selected pack and its effects before installation or removal.
   - “All loaders” is off by default for environment-based installs. Users with Version view and edit can turn it on to browse other game versions and loaders. The picker labels the version each pack runs on. If the template can run a pack only with a custom version, it shows the version, loader and “(custom)”. Confirm the switch before saving. The request carries either `serverVersion` or `customVersion`. Changing the version of an installed pack keeps the current filter.

3. **Backups** (`web/src/routes/tabs/Backups.tsx`)
   - Independent views cover backups, schedules and restores on this server.
   - Eligible users can edit independent schedules here. **Managed by server settings** opens Scheduled backups when the viewer is authorized. Otherwise a server-generated schedule is read-only.
   - Table columns: backup name, phase (Pending/Succeeded/Failed), size, completion time, actions
   - A successful Restic backup without a snapshot ID shows **Awaiting snapshot ID**. Restore requires a complete, currently eligible recovery point. Deletion, download and restore have separate previews and identity checks.
   - Uses HeroUI Table, Button, Modal (restore trigger), ui/ PhaseChip

4. **Settings** (`web/src/routes/tabs/Settings.tsx`)
   - Open General or the first permitted section. An authorized managed schedule link opens Scheduled backups.
   - A full editor shares the server draft. A restricted editor receives typed values and controls for its visible sections.

### Modpacks tab (specs 035 and 039)

`GET /servers/{name}/modpack` returns the visible active pack and current progress. Installation requires `content.view`, `content.browse` and the applicable install or replace operation. The active card can offer removal with `content.packRemove` even when the original provider is no longer declared. Removal needs no registry search.

- An environment provider selects a pack for the game launcher. Show a version picker, the change summary and any game version switch. The active card tracks application and removal, including backup failure. The missing-files notice offers authorized manual recovery guidance.
- A dependency provider must explicitly declare `mode: "deps"`. Resolving a pack into installed files requires `content.installUrl`. An absent mode cannot enable installation. A pack-only provider stays out of the ordinary Mods catalog.
- “Back up first” requires an authorized destination name and UID. Include it on the dependent write. A different destination, server identity, active version, provider or grant invalidates pending confirmation.
- Mods and Modpacks can keep the previous search visible while the next one loads. Keep actions tied to the original provider. Clear its results if it becomes unavailable or the cluster, namespace, server UID or content type changes. When pages overlap, show one card per provider and project ID. Use the original page sizes for the next offset.

### Settings Sub-Sections

The [Settings sections](#serverdetail-settings-sub-sections) cover the full and restricted editors. HeroUI inputs share validation across sections. Lifecycle settings hold the stop command timeout (`spec.stopGracePeriodSeconds`) and the shutdown grace period (`spec.terminationGracePeriodSeconds`; the placeholder shows the template's value, or 30). There, “Wake on connect” writes `spec.idle.wakeOnConnect`. A server can enable it only when an advertised port can wake the game. An existing setting can still be turned off.

### Registry Browser and Capture Widget

**registry-browser.tsx** is a shared composition used by both Mods and Modpacks tabs:
- Fetches mod list from configured registries (Modrinth, CurseForge, GitHub Releases and the others in `PROVIDER_LABELS`)
- Renders search field, sort control, category chips and a grid of results with **Load more**
- Each result card is drawn by the parent tab
- Handles selection and passes back to parent tab (via callback or state mutation)

`CaptureWidget.tsx` uses the selected workload’s capture capabilities. Starting, stopping, inspecting metadata, downloading and deleting each require a current decision. The warning explains that downloadable captures can contain sensitive data. Disabling new captures leaves authorized historical rows available in Settings after a successful read. A failed refresh hides stale rows. If metadata deletion succeeds without confirmation of local file cleanup, show that outcome. While the start or delete request is pending, keep Cancel and keyboard dismissal disabled. A second delete must wait for the first response, including when the selected row disappears during refresh.

The dashboard sends the reviewed `X-Gameplane-Capture-UID` as well as the
server UID for details, stop, download and delete. History actions require
a capture UID. The detail query, stop polling and delete confirmation all
follow the selected UID. A same-name replacement closes a pending delete
dialog even if its creation timestamp matches. See `CaptureWidget.test.tsx`
and `resourceClient.test.ts`.

### State Preservation Rule

The full Settings editor keeps a shared server draft and validation state across sections. Scoped settings keep a draft for each permitted section. Refreshes must preserve active edits and in-flight saves. Compare the original, proposed and latest values before changing the server. Reject a conflict or replacement identity. The full editor writes `PUT /servers/{name}`, typed editors write `PUT /servers/{name}/settings/{section}`, and dedicated operations handle protected changes. See [Settings sub-sections](#serverdetail-settings-sub-sections).

Keep the opaque settings revision header and resource version from the same read. A scoped draft uses its first edit as the baseline. A replacement tunnel credential uses the saved provider selection and its version even when the server poll advances. Removal uses the version shown by the editor. Keep the reviewed server with a dirty full draft so a newer recipient cannot silently inherit the operation. Strip the revision from a full GameServer body and send it only as `X-Gameplane-Settings-Revision`. The API can accept a newer heartbeat without a retry from the browser. Clear the secret and refresh on a real conflict, a replacement or loss of authority. Never replay the submitted secret on a new recipient.

Settings → Version uses the same picker for full and scoped access. Scoped users see only the approved choices, loader labels and runtime tags. A preview covers the version and loader together. Changing either one while another editor changes the selection requires a fresh review. Unrelated edits can still merge. General and Version offer image controls only when the selected server reports `canOverrideImage`. If the version is private, content tabs use the server’s active loader hint without guessing a version from the template default.

## Create Server wizard, Modules catalog and Backups page

### Screens and Routes

1. **Create Server Wizard** (`web/src/routes/CreateServer.tsx`)
   - Choose a template and, if offered, a version. Configure the server, network and resources before reviewing the submission.
   - A template with `customVersion` (spec 050) adds a Custom version card. Enter a version and loader. The form checks the pattern, loader and image range before continuing. Review shows the selection as custom and the request omits `version`.
   - Each step validates its fields. Returning to an earlier step preserves the draft on the same placement.
   - After creation, use server Networking settings to configure the tunnel and its credentials.

2. **Modules Catalog Page** (`web/src/routes/Modules.tsx`)
   - Display authorized catalog entries or installed modules with their names, versions and installation state.
   - Restrict installation, upload, package removal and source changes to authorized targets.
   - Filter by game type or source; search by name
   - InstallDialog, UploadModuleDialog, SourceDialog (add/edit module source) for workflow UI

3. **Backups Management Page** (`web/src/routes/Backups.tsx`)
   - Show fleet lists and eligible destination settings.
   - All three table empty states use consistent horizontal and vertical padding, centered muted text, and wrapping for longer messages, including filtered and unavailable-data states. Empty messages use the table scroll viewport width and remain visible while wide column headers scroll horizontally.
   - **Backups** lists permitted manual and scheduled backups. Open the drawer to inspect a recovery point and its authorized actions.
   - **Schedules** lists independent and server-managed jobs with their current state. Only independent schedules support direct changes.
   - **Restores tab:** List Restore operations in progress and completed; view status, source backup, destination server; no row actions (no view-details drawer, no cancel-restore)
   - BackupDetailDrawer (slide-out panel) for backup status, volume coverage, snapshot ID, size and times
   - RestoreDialog (modal) for restore workflow (pick source backup, destination server, confirm)
   - ScheduleForm supports creation and server-specific edits of independent schedules.

### HeroUI components in these pages

Every component comes straight from `@heroui/react`; see each file's import.

- **Table** — from `@heroui/react`, backup index table (Backups.tsx), schedules list (ScheduleForm.tsx scope), restores table in Backups tab 3
- **Switch** — reservation settings. The resource sliders in `ResourceInput` are native range inputs
- **Popover** — underlies the `FilterPopover` composition (`Servers.tsx`, `BackupFilters.tsx`, `NodeInventory.tsx`); the Modules page uses it directly for its Filters button
- **Alert** — feedback for backup operations and creation
- **Drawer** — `BackupDetailDrawer.tsx` displays a selected recovery point

### Create Server Form Fields & Validation

**Template**
- Select a permitted cluster and namespace and one of the templates available for creation there. A `templates:use` selection can expose a restricted schema without granting catalog access.

**Version (only for templates that offer versions)**
- Version picker (ListBox or Radio group) showing released/beta/unstable versions per template
- No changelog or version-notes display
- Validation: selected version exists for the chosen template (`isValidVersion`)

**Configure**
- The server name starts with a lowercase letter and uses up to 57 lowercase letters, digits and hyphens. It must end in a letter or digit. A collision on submission returns 409.
- Dynamic form fields rendered from template's `spec.configSchema` (slots, difficulty, world size, etc.)
- Input types: text (numeric keyboard for int) and native selects for enum and bool
- Each field carries its schema-declared label and description (helper text)
- Validate required values, enums, numeric bounds and UTF-8 byte lengths. Respect `templatesLimited` and `securityFields` from the selected placement. Limited templates supply trusted `contentControl` hints. Full templates use their declared environment mappings. A managed content value comes from the server and cannot be set as a custom selection here.
- Node placement requires `servers:write` at this placement. Creation-only users retain automatic placement.
- CPU and memory (`ResourceInput`, defaults 2 cores / 4Gi, capped at the largest node's capacity when node data is available) are written as both requests and limits (Guaranteed QoS). The "Reserve less than the limit" switch (Burstable QoS) adds "Reserved CPU" / "Reserved memory" fields, which become the requests, from 0 (reserve nothing) up to the limit; turning the switch on starts them at the limits, and lowering a limit below its reservation lowers the reservation with it
- Validation: all required fields present; values within declared ranges; CPU and memory (and, with the switch on, the reservations) are valid Kubernetes quantities, and CPU and memory do not exceed the largest node

**Network**
- Service type picker (ClusterIP/NodePort/LoadBalancer) via Select/ListBox
- Port configuration: inline port overrides (game-specific ports like 25565 for Minecraft)
- Address pool / explicit address request (if LoadBalancer mode, optional pool name + requested IP)
- Show “Configure tunnel credentials in Networking settings after creation.” New servers have no UID to own a credential yet.
- The optional LoadBalancer allowlist takes CIDRs separated by newlines or commas. The API validates the network ranges and requested address.

**Review**
- Review the selected placement, template, version, configuration, CPU, memory, reservations and network settings. Unassigned node placement reads **Auto**. Mask all stored or typed password values, including RCON aliases. Never render `__gameplane_redacted__`. Capture starts off.
- "Create server" button triggers POST to `/servers` endpoint
- Error display if creation fails (network error, validation error, server name conflict)
- On success, redirect to ServerDetail page for new server

### Modules Catalog Surface

**Modules.tsx (main page):**
- Category chips filter the catalog with `matchesAllCategories` and wrap to fit the available width. The search field and its adjacent Filters button stay together on smaller screens. Filters contains the source selector and, on standalone installations, the workload cluster selector. Each selection takes effect immediately. The cluster selector remains available when the catalog cannot load or no registered target is selected.
- Catalog permissions control browsing. Installed-only users see their installed modules, and source-only users see the sources panel. Check build, upload, install, upgrade, uninstall and source management separately. Hidden or unavailable sources cannot be selected through a direct link or an already open dialog.

**ModuleCard.tsx (reusable card):**
- Game icon (ui/GameIcon); module name, description
- Version badge (current, latest available)
- Install button (if not installed) → opens InstallDialog
- Manage button (if installed) → opens version picker or uninstall confirmation
- Verify badge (`lib/verify.ts` `verifyForEntry`/`VerifyBadge`): a solid "verified" chip only when an installed entry's `CatalogEntry.verifiedDigest` is set — i.e. the operator actually ran cosign verification for that install (`Module.status.verifiedDigest`/`status.verifyPolicy`). A source's current `spec.verify` policy alone never sets this; it only supplies the outline "policy" chip's mode, so a policy added after install shows as declared-but-unchecked, not "verified". Mixed or absent policy across candidate sources suppresses the badge entirely.

**InstallDialog.tsx**

Choose from the versions offered by the selected source for the selected package. Recheck availability and installation rights before `POST /modules`. A version from a different source cannot authorize installation.

**UpdateDialog.tsx, ChangelogDialog.tsx and ReleaseList.tsx (release notes, spec 059):**

- **Upgrade**, **Review update** and **Update to v…** only open the update window; nothing in the dashboard updates a module without it. It reads `GET /modules/{name}/update` once and starts the update with `POST /modules/{name}/update`. It never calls `PATCH /modules/{name}`.
- Important notes come first and in full. The newest ordinary note follows, older ones are folded. The window names versions without a note, says when notes are missing or unreadable, and lists the servers with what happens to each one and how many the reader cannot see.
- When the API asks for a confirmation, **Update** stays disabled until the checkbox is ticked. A refusal that carries new notes replaces the content, says so and clears the checkbox. A module that follows its source is confirmed without a version, so it keeps following.
- A version that left the catalog can be replaced by an offered one that is not newer. The window then says that there are no new notes.
- The card shows an update that waits and why, or that the offered version has important or unreadable notes, with an icon and text. **Release notes** opens the history. The link is hidden when the module has no notes.
- `ReleaseNotes.tsx` with `lib/releaseNotes.ts` shows the text of a note. It is untrusted: only React elements are built, only `https` links work and their address is always visible, pictures and HTML stay plain text.

**UploadModuleDialog.tsx and SourceDialog.tsx**

- Restrict an upload to a permitted upload source. Preview the archive before posting to `/modules/sources/{source}/upload`. Changing source identity or archive invalidates the preview. Deleting an uploaded package has its own named-source check and confirmation.
- Check source read and management rights for the selected cluster. Only a primary administrator can link a new transport Secret. A delegated editor can retain or explicitly drop an existing link. Lock recipient, transport and TLS settings while retaining it. A different recipient requires dropping the old credential or selecting a distinct permitted Secret.
- Preserve an unchanged redacted URL. Supply a fresh credential-free URL when replacing it. Keep signature verification policy separate from transport credentials.

### Backups Management Surface

The fleet page shows Backups, Schedules and Restores. A destination viewer can also reach Destinations. Use each tab’s filters and result count, including partial or unavailable states.

**Tab 1 — Backups Index:**
- Table of Backup CRs (name, server, phase, size, completed date)
- `BackupFilters`: search box, server picker, phase filter (no date-range filter)
- Open the detail drawer from the selected row. Restore is available only for an eligible source and target. The fleet list carries the source’s current download and restore decisions. The dashboard indexes restore choices by cluster and namespace on every inventory refresh. Within that location it omits a server when its name or UID is missing, duplicated or inconsistent with its metadata. A CSI source must still match the UID on the backup. A replacement server can be selected as a new Restic target only after a fresh review.

**Tab 2 — Schedules:**
- Table of BackupSchedule CRs (name, server, cron expression, last/next run, active)
- Next run displays as a future relative time (e.g., "in 2 hours"); shows "—" when schedule is suspended
- “New schedule for” lists eligible servers. For an independent schedule, use the current toggle and delete decisions, then verify the exact operation on submit.
- A server-managed schedule shows Active or Suspended. “Managed by server settings” links to the owning server’s scheduled-backups section only for authorized users. Other viewers see the text without a link.

**Tab 3 — Restores:**
- Table of Restore CRs (name, backup, target, phase, completed, message)
- `BackupFilters`: search box, server picker, phase filter
- No row actions — no view-details drawer and no cancel-restore action from this tab
- Empty state when no restores

**BackupDetailDrawer.tsx:**
- Slide-out right panel (HeroUI `Drawer`)
- Shows phase, server, achieved consistency, snapshot ID, size, and start and completion times
- Shows recorded capture coverage with archive roots and saved recovery prerequisites. Coverage guidance states that primary-only backups exclude extra data volumes and separate mod claims, and that rebuildable volumes are excluded.
- Download requires a completed Restic snapshot, an affirmative current download decision and the verified backup UID. Keep the backup’s cluster and namespace from drawer to download. A changed or denied fleet row closes the dialog. CSI snapshots remain inside the storage system.
- Deletion requires a matching action preview and a confirmation naming the backup and its location. Send the reviewed UID and resource version. A changed row or lost grant dismisses the confirmation.
- Close button or swipe-to-close

**RestoreDialog.tsx and UploadBackupDialog.tsx**

- Require a current `canRestore` decision and a complete recovery point. A Restic restore selects an eligible existing server in the same cluster and namespace. A CSI restore requires a live usable snapshot and a new server name. Preview the exact source UID, generation and intended target before `POST /restores`.
- For protected writes, send the verified server, backup and destination UIDs when applicable. A destination for an existing target comes from that target’s own approved options. A copied inline policy must qualify at the new placement.
- Upload uses `POST /restores:upload` with the server UID. Review the returned restore name and UID before confirming. A pending upload can be reopened from the server’s recent restores. Closing the dialog while the file is still uploading cancels it. A finished, unconfirmed upload expires after 30 minutes. The dashboard has no Restore DELETE operation.

**ScheduleForm.tsx**

- Create an independent schedule for an eligible server from the fleet or server view. Edit it from the server’s Backups tab. Review cron, destination, power policy, retention counts and applicable job effects. Check retention and deletion duties when a job can delete backups.
- Load `GET /servers/{name}/access/recovery-options?expectedUid=…&projection=references` for authorized destination references. Reject ambiguous identities and selections that change while the form is open. Pin a selected destination with `X-Gameplane-Destination-UID` on dependent writes. Pausing or deleting alone does not select a new destination.
- Changing a schedule, resuming it or retargeting it requires review of the complete proposed job. A stale schedule, changed owner or missing permission invalidates the operation.

### Backup-Related Components (`web/src/components/backups/`)

- **BackupRow.tsx** and **BackupDetailDrawer.tsx** render authorized backup rows and details.
- **BackupFilters.tsx** handles search, server and phase filters.
- **RestoreDialog.tsx** and **UploadBackupDialog.tsx** verify the source, destination and confirmation.
- **ScheduleForm.tsx** edits independent schedules. **ScheduleActions.tsx** renders current actions or the managed state.
- **RetentionFields.tsx** (117 lines) — Sub-component with a numeric count input per retention bucket (keep last/hourly/daily/weekly/monthly/yearly)
- **ErrorBanner.tsx** (15 lines) — Error display for backup/schedule operations
- **BackupDownloadDialog.tsx**, **DownloadAction.tsx** and **DownloadStartedNote.tsx**: backup download (below)
- **UploadBackupDialog.tsx**: restores a server from an uploaded archive (server Backups tab)

### Backup download (spec 041)

`BackupDownloadDialog` opens from the row Download button or the detail drawer, on the Backups page and on a server's Backups tab. It needs `backups:read`. Only a Succeeded restic backup with a snapshot ID can be downloaded; a volume-snapshot row shows a dash with the note that it stays inside the storage system.

- The user picks `.tar.gz` (default, keeps file permissions) or `.zip` (opens everywhere, permissions reset on restore). The dialog shows the estimated size and warns that the archive holds every server file, including configs that may contain passwords.
- Download follows a plain link to `GET /backups/{name}:download?format=<format>` (`backupDownloadURL` in `lib/api.ts`), so the browser saves the archive and the page never holds it in memory.
- The dialog then closes and "Download started." shows above the table for 30 seconds. The page cannot see a failed download; the browser's download list shows the reason.

### Modules-Related Components (`web/src/components/modules/`)

- **ModuleCard.tsx** — Card displaying module metadata, install/manage actions
- **InstallDialog.tsx** — Modal for module installation (source, destination, version selection)
- **UpdateDialog.tsx**, **ChangelogDialog.tsx**, **ReleaseList.tsx** — Update window, release notes history, and the note card they share
- **UploadModuleDialog.tsx** — Modal for uploading a module bundle
- **SourceDialog.tsx** — Modal for ModuleSource creation/edit (git URL, HTTP, local)
- **ModuleSourcesPanel.tsx** — Panel for managing module sources (CRUD operations)

### Playwright Specs

**serverDetail.spec.ts** opens every ServerDetail tab and fails on browser console errors. Console, Mods and Modpacks depend on the template, so the spec skips them when absent.

**settingsSubTabs.spec.ts** exercises the available Settings tabs, including Security, Share Links and Danger Zone.

## Directory & Package Layout

```
src/
  main.tsx                  # React entry point; bootstraps QueryClient, Router, MSW
  types.ts                  # TypeScript types mirroring Gameplane CRDs (GameServer, GameTemplate, Backup, etc.)
  router/tree.tsx           # TanStack Router route tree (root, login, app-layout, all pages)
  routes/                   # Page components: Login, Dashboard, Servers, ServerDetail, CreateServer,
                            # Modules, Cluster, Users, AdminSettings, AuditLog, AdminLogs, Backups;
                            # ServerDetail sub-pages (tabs): Overview, Console, Logs, Files,
                            # Mods, Modpacks, Players, Backups, Settings;
                            # Settings sub-sections: General, Version, Game configuration, Resources, Networking,
                            # Environment, Lifecycle, Backups (scheduled), Network capture, Placement, Security, Share links, Danger
                            # Also: Clusters, Share, ThemeSettings, ThemeCatalog, ThemeDetail, ThemeSources,
                            # ProfileSftp, McpTokens, DnsZoneDetail, ScopedAudit, NotFound
  pages/                    # ClusterDetail, Nodes
  demo/                     # Website demo start-up and mock handlers
  components/
    ui/                     # Gameplane compositions over HeroUI (@heroui/react): AppShell, Sidebar, TopBar, StatCard, PhaseChip,
                            # ConfirmDialog, DropdownMenu, FilterPopover, ErrorBanner, Meter, Sparkline, GameIcon, etc.
    server/                 # Server-detail helpers: ServerActionsMenu, action dialogs, status cards, config fields
    backups/                # Backup-flow components: restore, upload and download dialogs, schedules, filters
    modules/                # Module catalog, install flow, upload preview
    access/                 # Spec 039 roles, assignments, blocks and access reviews
    clusters/ nodes/        # Cluster configuration, security, backup destinations, node inventory
    dns/ sftp/ themes/      # DNS zones and records, SFTP access, theme catalog and sources
    settings/ demo/         # Language pickers; website demo banner
    AppLayout.tsx           # Main nav shell, user menu, breadcrumbs, fleet search
    PageHeader.tsx          # Standardized page title + action buttons
    ClusterSelector.tsx     # Infrastructure inventory selection
    RequireRole.tsx         # Permission gate; wraps routes needing specific perms
    registry-browser.tsx    # Shared mod registry search/browse UI (Mods + Modpacks tabs)
  lib/
    api.ts                  # Thin fetch wrapper: api<T>(), APIError, csrfHeaders(), cluster threading
    endpoints.ts            # Typed URL-builder namespaces: Servers, Templates, Cluster(s),
                            # Backups, Schedules, Restores, BackupDestinations, Players,
                            # Users, Roles, Auth, AuthProviders, Audit, Notifications,
                            # ModRegistries, Files, Logs, Modules, ModuleSources
    ws.ts                   # openWS(): reconnecting WebSocket helper, exponential backoff
    sse.ts                  # openEventStream(): Server-Sent Events client for /events watch
    cluster.ts              # getCurrentCluster() / setCurrentCluster() for inventory selection
    auth.ts                 # useMe() and can() permission checks
    capabilities.ts         # Server capability resolution: resolveConsoleMode(), serverHasMods(),
                            # serverHasModpacks() — drives tab visibility
    servers.ts              # Phase counting and grouping
    games.ts                # Module category helpers
    config.ts               # Admin configuration hooks and credential helpers
    errors.ts               # Error-to-text helpers
    media.ts                # useMediaQuery()
    quantity.ts             # K8s quantity parsing (CPU, memory)
    events.ts               # Event severity / reason formatting
    annotations.ts          # K8s annotation key constants
    verify.ts               # Module signature verification badge state
    destinations.ts         # Backup destination reads and permissions
    validation.ts           # Name, quantity, version and config validators
    utils.ts                # capitalize(), formatUptime(), cn(), clsx helpers
  styles/
    globals.css             # Tailwind directives, CSS variables for theme, layout resets
  test/
    setup.ts                # Vitest setup: DOM matchers, MSW server setup
    browser-msw.ts          # MSW request handlers for mock e2e tests
  __tests__/                # Cross-cutting tests; other *.test.tsx files sit beside their source
e2e/
  [*.spec.ts]               # Playwright tests in e2e/specs/ (mock mode and live mode)
  globalSetup.ts            # Live mode: spawn kubectl port-forward, bootstrap admin, save auth state
  globalTeardown.ts         # Live mode: kill port-forward
  .auth/storage.json        # Session + CSRF cookies persisted for live-mode tests

vite.config.ts              # Build config; dev proxy rules (Accept-header bypass for SPA routes)
tsconfig.json               # TS strict, noUnusedLocals, noUnusedParameters, noFallthroughCasesInSwitch
vitest.config.ts            # Coverage gates (lines 92 / functions 76 / branches 82 / statements 92)
playwright.config.ts        # Mock + live test modes, serial execution (login state is shared)
eslint.config.js            # JavaScript, React Hooks and FormatJS rules
.oxlintrc.json              # React and TypeScript rules, including type-aware promise checks
package.json                # @gameplane/web v0.7.0; dev: vite, npm scripts for build/test/lint
```

## Access management (spec 039)

### Find a person or server

`/users` shows the operations available to the signed-in person. An administrator can open Users, Panel Roles, Service Accounts, Identity Providers and Server Role Library. Identity providers are configured in Admin Settings → Authentication. At narrow widths, wrap whole tabs with single-line labels and counts. An unusually long translated label can scroll inside the tab list (OpenPencil `621384123-135`).

`users:list` provides a limited directory. `users:read` provides full rows. `users:lookup` permits an exact lookup of a grant-eligible username without directory browsing. Check profile, edit, token, SFTP and role assignment privileges independently. A change of account or authority removes obsolete editors, receipts and private data. A failed directory request cannot be treated as an empty result.

Server Detail → Access separates direct membership from inherited fleet or workload roles. Identify the contributing role, its source and scope. Distinguish duplicate names by ID. A user can hold several direct roles or individual actions. Inherited grants are managed at their source. A Block can still deny an action. Invite, edit and remove are independently gated. Current member decisions prevent self-edit, changes above the caller’s authority and changes that conflict with a pending review.

### Invite and activate an account

- In Users, choose a transferable panel role or **Assigned servers only** (`@assigned-servers-only`). That builtin grants zero panel permissions and is excluded from the Panel Roles count. An invitation can also assign access to selected servers. Review each target and its UID. A target, selection or grant change invalidates the review. Type the start of a translated role label to select it from the keyboard. The saved value is the role identifier.
- A role with `dns:publish` needs at least one connected DNS zone. The panel role editor and the scoped role form list the zones by name and save their DNSZone UIDs. A panel role offers the zones of the home cluster, a scoped role those of its own cluster.
- An invitation from one server addresses an existing account by default. It preserves the person’s panel role. Selecting **Create account with Assigned servers only** explicitly requests `newAccount.role = "@assigned-servers-only"`. The checkbox starts clear. A username collision must be resolved before proceeding. Other panel roles belong in the general invitation flow.
- An authorized creator may set an initial password in the general flow. Without a password, offer email delivery only with configured setup links and SMTP. Show a manual one-time link only to an authorized issuer. A passwordless invitation without email can remain pending when local login or the public URL is unavailable. Distinguish pending, sending, delivery failure and successful delivery.
- Links expire in one hour. The recipient sets a password through `POST /auth/accept-invitation` and then signs in. Setup accepts 12 to 1024 UTF-8 bytes. Password reset is for accounts with an existing local password. Renewal requires reviewing the current account access and invalidates the old link. If the original issuer is deleted, preserve the pending account and its assignments. Only a primary administrator may issue a replacement.

### Author roles and review changes

- The role editor has **Reset to default** for the built-in panel roles operator and viewer, and for the four included server roles in the library. It loads what the role shipped with; nothing changes until you save.
- **Panel Roles** uses `/users?tab=roles`. The catalog lists duties and which ones the caller can grant. Check both the caller’s operation and the selected role’s current transfer, edit or delete decision. Keep existing selections visible if a target disappears. A failed or incomplete catalog must never silently remove grants. Scope the catalog and target options to the current account and its authority. A refusal closes the editor and stops background catalog requests. Reopening Panel Roles or refreshing the catalog reads the latest choices without restoring a discarded proposal.
- Review changes to `cluster:manage`, registration reads, node joins, kubeconfig issuance and SFTP token read or issue permissions, including selector changes. `POST /roles/permissions/issuance-preview` shows before and after by duty and scope. Submit the matching receipt on create or edit. Refresh an expired or changed review.
- **Workload access** is available for authorized cluster and namespace scopes and from a person’s details. Binding mutations require both `bindings:read` and `scopeRoles:read` on the exact scope plus the correct write duty. A role edit must account for the affected assignees. A stale binding stays inactive. Rebind only after confirming a replacement identity and an assignable role. If the old role no longer qualifies, require a new explicit choice. During a temporary assignment or role lookup failure, keep unfinished input for the same account and scope, hide cached assignment details and discard confirmation. Resume with a new preview once the reads recover. Access denial or a replaced binding closes the editor. When editing a role, a failed assignment refresh blocks review and saving until the affected people can be checked.
- **Server Role Library** (`/users?tab=library`) is reserved for primary administrators. Preview reusable role changes against affected servers and assignees. Show dormant effects for suspended people and pending setup separately from current access.
- **Game Template Roles** (`/users?tab=template-roles`) compares the candidate with the published role. Inspect the originating template and revision, selected contribution and effects before confirming. A server-specific review uses the effective template, including a pinned revision. Changed template or server identity, a different selection or an obsolete digest requires another review.
- **Blocks** (`/users?tab=blocks`) deny matching actions for the selected subject and target. An empty selector list covers all targets of that kind. Server-local roles apply only on their server. A stale target requires explicit rebind to a verified replacement. Discard a preview when the subject, rule or identity changes.

The [live referee test](e2e/specs/live/per-server-access.spec.ts) checks existing
and future matches. It uses the CS2 permission and command IDs with a small
[PTY fixture](e2e/specs/live/_referee.ts) that records delivery. A primary
administrator blocks Pause on one server while the referee keeps the page
open. The test checks the preview, direct refusal, continued use of Unpause
and restoration of Pause after removal. Packaging and the real game's RCON
transport are separate release checks.

When replacing a fixture under the same name, wait for the operator to
record the effective template on the new UID. A terminating object can be
hidden while its finalizers still reserve its name. Only a refused create
with HTTP 409 permits a retry. The test requires a new creation receipt,
rejects cleanup using the previous UID and reads back the surviving server.
The referee checks visible server identities without template settings.

### Review access removed during the upgrade

A primary administrator sees pending people, server assignments, scope assignments and unknown targets in Users. Person details show only that person’s entries. Inspect a removed assignment, preview keeping it removed or choose a reviewed replacement. Bind a replacement to the exact review ID, person and destination identity. A resolved or changed entry closes its outstanding review. Returning inventory can add observations to the queue without granting access.

An affected account sees a generic, locally dismissible notice. Dismissing the notice leaves the administrator’s queue intact. Direct links and search results follow the same access rules as navigation.

## SSO Role Rules and Role Source (spec 034)

**Status:** built. The rule editor is `web/src/components/ui/admin/RoleRulesEditor.tsx` (used by `AdminSettings.tsx`), and `web/src/routes/Users.tsx` shows the role-source badges and the Return to SSO control action.

**Already in place:**
- `web/src/types.ts`: `UserRoleSource = "sso" | "sso_pending" | "manual"` and `roleSource?: UserRoleSource` on `User` (the API always sends it; optional only for older typed payloads).
- `web/src/lib/endpoints.ts`: `roleSource?: "sso"` on the `UserUpdate` body type (the "Return to SSO control" request body; the API refuses it together with `role`).

**Rule editor (Authentication):**
- Replaces the earlier per-role override card for dashboard providers and for the Helm provider's override (the Helm override now lives in `RoleRuleOverrideCard` in `AdminSettings.tsx`). Rules are one ordered list: each row is a group (exact, case-sensitive text) and a role picked from the existing roles, with add, remove and reorder.
- The first rule whose group matches wins. The list states this in its helper text, and a later row with a group already used above shows a warning that it can never match.
- The fallback control offers viewer, other panel roles and Refuse sign-in. A role named `deny` can appear in a group rule. In a fallback, `deny` always means Refuse sign-in.
- Both Save buttons check every submitted role, including staged providers and the Helm override. Recheck the role list and the current Helm policy before writing credentials. A failed or obsolete lookup withdraws an open confirmation while preserving the draft. Deleting a referenced role reports `server.roles.in_use_by_sso` with the provider name.
- The Helm provider: the override replaces the whole Helm rule list and fallback. "Reset to Helm default" removes the override and is shown only when one exists.
- `ConfirmAdminMappingDialog` requires explicit confirmation before a new group mapping or an active fallback grants admin access. This includes reactivating a provider, resetting an override to Helm, and moving an admin rule above a previously earlier rule for people who belong to both groups. The fallback warning explains that people who match no rule can get full control.
- A provider with both old `roleMappings` and `roleRules` cannot be saved; the form saves old-form providers in the rule form.

**Users page:**
- For SSO-linked users (`provider` is `oidc` in `GET /users`), show a role-source badge: "From SSO" for `sso`, "From SSO (applies at next sign-in)" for `sso_pending`, "Set by hand" for `manual`. Local users show no badge and no action.
- “Return to SSO control” requires an editable hand-set SSO account, `roles:read`, the ability to assign the current role, and `users:assignRole` or `users:manage`. Send `PATCH /users/{id}` with `{ roleSource: "sso" }`. The current role remains in effect until sign-in.
- Changing a role on this page marks the user "Set by hand" (the API does this on every role change).

`AdminSettings_rolerules.test.tsx` covers rule order, group reuse, missing roles, Helm overrides and confirmation. The Users tests cover source badges and the return to SSO flow.

## Routing & Pages

**Router:** TanStack Router v1.172 in `src/router/tree.tsx` defines a two-level structure:
- Root route → `<Outlet>`
- Login route (`/login`) → public sign-in and one-time invitation acceptance through `#invite=…`
- App layout (pathless route `app-layout`) → contains all authenticated pages
- Catch-all (`$` splat child of the app layout) → `NotFoundPage` ("Page not found", button "Go to dashboard") rendered inside the app shell; the layout's auth guard (401 → `/login`) applies, so unauthenticated visitors never see the page, and `/login` and `/share/$token` still match first. The breadcrumb reads "Page not found".

**Top-level Pages:**

1. **Login** (`/login`) → `LoginPage`
   - Public, pre-auth, unauthenticated
   - Local username/password form + OIDC provider buttons
   - Goes straight to the provider when it is the only method and the API reports `autoRedirect: true`. It stays on the page with `?signed-out`, while an `#invite=` link is open, and in the demo build
   - No internal metrics/hostnames (privacy rule)

2. **Dashboard** (`/`) → `DashboardPage`
   - Landing page for authenticated users
   - Server and player totals, fleet status, items needing attention, cluster resources and recent audit activity

3. **Servers** (`/servers`) → `ServersPage`
   - `GET /fleet/servers` returns visible servers and permitted actions for each cluster and namespace. Filter the fleet without changing a server already open in another view. Show incomplete coverage when reported.
   - The create wizard uses permitted placements. Lifecycle actions use each row’s current power verbs. Clone and deletion require confirmation of the exact server.

4. **ServerDetail** (`/servers/$name`) → `ServerDetailPage`
   - Capture `cluster`, `ns`, server name and UID from the selected row and access response. A different UID invalidates the old target.
   - Check each power action and current phase. Deep links for a file, events, scheduled backups or `access=members` require their corresponding view.

5. **CreateServer** (`/servers/new`) → `CreateServerWizard`
   - Multi-step form (template select, version pick, name, config, storage, networking, resources)
   - Supports query param `?template=<name>` to pre-select from Modules page Deploy link
   - Validation on each step
   - Configure tunnel credentials from Networking settings after creation, once the Secret can be bound to the new server’s UID. New, cloned and CSI-restored servers start with capture off.

6. **Modules** (`/modules`) → `ModulesPage`
   - Show authorized installed modules, catalog packages and sources independently. Installation, deployment, upgrade, upload and removal actions follow the chosen source and cluster. A source editor retains the keyed OCI transparency log setting when saving other fields.
   - **Module Builder** (`BuildModuleDialog.tsx`): 3-step modal wizard for creating, validating, simulating, and packaging custom game modules directly from the dashboard:
     - **Step 1 (Preset & Metadata)**: Choose an archetype preset (`steamcmd`, `java`, `generic`), enter DNS-1123 module name with live validation, display title, summary, the first release note with its important mark (written to `changelog.yaml` for the version in `module.yaml`), and canonical category chips.
     - **Step 2 (Container & Ports)**: Configure container image ref (with digest pinning verification badge), custom TCP/UDP ports with advertise flags, and persistent volume size and mount path.
     - **Step 3 (Review & Export)**: Dual-pane view with syntax-editable YAML manifests (`module.yaml`, `template.yaml`, `README.md`), live offline validation diagnostics, memory scaling simulation (`autoFromMemoryLimit`), and action buttons to download a `.tar.gz` archive or publish to a cluster upload `ModuleSource`. For authors without upgrade rights, preview the archive against that source before enabling publication. Invalidate the result when the draft, cluster or source changes. A refused publication leaves draft download available.

7. **Clusters** (`/clusters`) → `ClustersPage`; **Nodes** (`/nodes`) → `NodesPage`
   - Each cluster card offers **View Details**, **View Nodes** (with inventory permission), then **View Servers**. View Details opens `/clusters/$clusterId` with Overview, Nodes, Configuration and Roles & Permissions tabs.
   - Nodes combines authorized inventory by default with URL cluster, text and status filters, sortable columns and responsive stacked rows. Its compact search and Filter popover match Backups: Cluster/Status choices are drafts until Apply, Clear resets drafts, and the badge counts applied filters without search. Cluster details reuse the same inventory with a fixed target and status-only popover. Incomplete coverage and missing metrics remain visible. Offer the Nodes tab only when the registration grants inventory access. A direct link without that grant explains the denial without mounting inventory.
   - Node joins and kubeconfig downloads require a local target, a supported deployment and the corresponding registration action. Configuration also exposes storage, backup destinations, root policy and confirmed remote removal under their own checks. Discard a join command on expiry, loss of authority or a changed browser session. Check the session and expiry again at Copy.
   - Require an explicit `canRegister` to register. Check the exact `registrationUID` and `registrationActions` from `/clusters` for node enrollment, kubeconfig download and removal. Send `X-Gameplane-Registration-UID` with each request and withdraw confirmations or late credentials when the target or permission changes. A supported local registration reports `clusterOps` to authorized issuers without requiring access to health. For an older registry, use an authorized health read to verify support when possible.
   - `/cluster` remains a compatibility redirect to Nodes. Navigation and filters never retarget an existing server or pending mutation.

8. **Users** (`/users`) → `UsersPage`
   - The route accepts account duties or a panel role reader with authoring rights. A role-only writer starts in Panel Roles. The primary administrator also sees the Server Role Library and upgrade review queue.
   - Directory, profile, invitation, role, credential and destructive operations have separate checks. A token viewer sees metadata and state only. Revocation requires `userTokens:revoke` or user management. SFTP key removal and password revocation have separate duties.
   - See [Access management](#access-management-spec-039) for the complete flows.

9. **Admin Settings** (`/admin`) → `AdminSettingsPage`
   - Check `config:read` or the relevant `config:<section>:read` before showing or requesting a section, including on direct links. Mutations require the matching management or operation duty. Authentication changes are reserved for the primary administrator.
   - General, Telemetry, Authentication, Mod registries, Notifications and localization use their own section permissions. Module sources and backup destinations require their own resource grants. The legacy `section=backups` entry links to cluster Configuration.
   - **General:** Instance name is optional. It names this install in cluster configuration and in notifications, which fall back to "Gameplane" when it is blank
   - Telemetry readers see consent, destination, operator status and delivery history. Managers can change consent. The installation ID and exact report preview require `config:read`. Reset ID also requires effective telemetry management and confirmation of the current ID. An ID change or denied refresh withdraws that confirmation.
   - When `GET /admin/telemetry/notice` reports a pending choice, users with telemetry read and management rights receive the first-login notice. Acknowledging a choice refreshes both the telemetry and configuration queries. The operator can disable telemetry for the installation.
   - Authentication and notification drafts stage new managed credentials before saving their configuration. A new provider or sink uses `If-None-Match: *`. A new issuer or client needs a new provider name and a distinct credential. Verify sign-in before retiring the old provider.
   - A successful configuration update can supply `cleanupVersions` for removed managed references. Only then request deletion with `?unreferenced=true` and `If-Match` for the exact version. An absent token or failed cleanup leaves a visible warning. Keep the committed configuration and preserve externally managed references.
   - Testing a saved sink, replacing a managed credential and removing one are independent operations. Check the applicable duty even if the form is otherwise read-only. Keyed registries use the immediate save flow below.

### Immediate registry persistence

`useModRegistrySave` implements an immediate save for keyed mod registries. It
reads current configuration before writing, rejects a changed selected provider,
and preserves other providers' current entries. A key save stores its managed
Secret before the config row. Removal stores the row deletion before deleting
only the API-owned Secret. Errors remain visible to the caller; the query cache
retains a committed config write even if Secret cleanup fails. Set, replace and
remove actions persist immediately without a second section-level Save button.
The key form remains open and retains its write-only input on failure. Pending
saves disable the field, cancel and provider actions, with an event-level guard
against duplicate submissions. Only confirmed success closes the form and
clears the key; reopening Replace always starts empty. Configured badges reflect
committed configuration, including after leaving or reloading settings.

### Install-Time Settings Display & OIDC Role Mapping Overrides (AdminSettings & Cluster split)

**Pattern:** Install-time cluster configuration (set via Helm values at deploy time) is read-only in the dashboard. These settings are **never dashboard-editable**; they originate from `installTimeSettings` injected via the API's `GET /admin/config` response.

**Data source:** `GET /admin/config` returns an optional `installTimeSettings` object (absent when there is nothing to report) containing:
- `gameDataStorageClass` — the `operator.gameDataStorage.storageClassName` Helm value (a plain string; never null when the object is present)
- `oidcHelmProvider` — OIDC provider metadata: `groupsClaim` (string), `defaultRole` (string), and `roleMappings` (the **Helm-seeded** role mappings as `{ admin?, operator?, viewer? }`, each role key optionally present)

**Where installation settings appear**
1. **ClusterConfiguration.tsx** displays the **storage class card** — `gameDataStorageClass` value or "Cluster default" badge if unset; rendered with a contextual hint when unset
2. **AdminSettings.tsx** displays the **OIDC provider and role mappings overrides** — all auth-related configuration

Admin settings section drafts follow refreshed configuration while pristine,
including delayed responses after navigation. Edits and staged Secret operations
remain local until Save. If a refreshed section differs from the draft's baseline,
Save reports a conflict before any Secret or config writes; the administrator can
copy their edits and reopen the section to start from current values. A successful
save rebases on refreshed config without discarding edits made during the request.
Resetting the Helm rule override updates the draft before Save.
If the refresh following a successful PUT fails, the submitted values remain the
committed baseline and visible draft (preserving newer local edits). Stale cached
values cannot reset that draft. Save requires a successful refresh before any
further writes when the last configuration read failed.

**Access to installation settings**

- `ClusterConfiguration` requests the install-time storage setting only on the local cluster with `config:read`. Backup destinations, SFTP, security overrides and registration actions use separate target checks.
- Open the SFTP drawer only when the cluster reports `canReadSftp`. Endpoint read and edit, token read, issue and revoke are independent duties. Editing a remote endpoint requires both the current registration and endpoint versions. Keep the address and fingerprint in a single draft if a concurrent edit changes the endpoint. Require the registration version on token writes, including for callers who cannot see endpoint metadata. Discard the one-time token when access changes or the token no longer appears on the same registration. A failed refresh never restores it. Before showing or copying, check the current browser session and match the active ID, creation time and prefix to the token.
- The Admin Settings route requires at least one readable configuration section. Authentication edits and the Helm override editor require a primary panel administrator.
- Existing `helmOverride.roleMappings` data uses key presence to distinguish an omitted role from an explicitly empty group list. The editor saves `helmOverride.roleRules` as a complete ordered list plus a fallback role. See [SSO role rules](#sso-role-rules-and-role-source-spec-034). If the Helm provider is unavailable, the dashboard explains where to configure it.

**FR-015 — Admin-role mapping confirmation modal:**

Mapping users to the admin role grants full cluster control. The dashboard enforces a two-step confirmation:

- **Read-only Helm-seeded path (HelmOIDCProviderCard):** If Helm-seeded role mappings include admin mappings, show a warning banner (no confirm step; the admin already made this decision at deploy time)
- **Editable rules** use `ConfirmAdminMappingDialog` to review newly effective administrator grants. The Add provider form checks its own rules. Both section Save buttons check restored Helm rules and reactivated providers.

The confirm dialog displays:
- A warning about full cluster control. For a new admin fallback the warning covers every sign-in that matches no rule.
- Any groups being mapped to admin
- Requires explicit user confirmation before the override is saved

**Warning unconditional on group size:**  
The warning is shown regardless of how many groups are being added (single or multiple). Gameplane cannot enumerate IdP membership at the dashboard layer, so it cannot verify that a group contains only authorized personnel — the warning applies uniformly.

The Authentication section persists its draft with `PUT /admin/config/auth`. Reset to Helm default removes the override from that draft. Save commits the reset.

10. **Audit log** (`/admin/audit`) → `AuditLogRoute` ([scoped desktop and mobile views](../assets/design-export/screenshots/123759237-1.png))
    - `audit:read` opens the panel trail. It includes actors, IPs, method filters, CSV export and chain verification. Ownership transfers display as “Transferred ownership of”. If the list, chain check or export denies access, hide all previous rows, counts and export controls. Cancel a pending CSV when the reader leaves the panel trail or loses access. Discard a late response even if the download already received its headers. A retry checks the current grant.
    - `audit:scope:read` opens the same navigation item with an **Audit scope** picker. Only explicitly assigned registrations and namespaces appear. Accounts with both kinds of access can select **Entire panel**. A reviewer needs no server list or role administration grants. Hide the central-management notice and sidebar label on the scoped audit route. Link the parent Settings page in breadcrumbs only for accounts that can open it.
    - For a workload scope, call `GET /scope-audit` only. Display the server’s filtered total, timestamps, actions, subjects, methods and outcomes. Never send the scope to panel-wide audit endpoints. The dashboard activity feed still requires panel access.
    - Show 50 rows at a time. Use the extra row to enable **Older** and pass the last displayed ID as `before`. **Newer** retraces pages. **Refresh** starts with the latest page. Switching scopes cancels the outstanding request and drops the cursor history. Recheck the account every 10 seconds and the selected page every 30 seconds. Removing the selected grant clears the view until the user chooses another scope.

11. **AdminLogs** (`/admin/logs`) → `AdminLogsPage` (gated by `*` wildcard permission)
    - API and system pod logs (tail, download)
    - Diagnostic endpoint for cluster issues

12. **Backups** (`/backups`) → `BackupsPage`
    - Backups, Schedules and Restores use authorized fleet lists. Show each resource’s cluster and namespace. A list can be partial when a location is unavailable.
    - Offer manual backup and independent schedule creation only on eligible servers. Preview edits and destructive operations against the selected target. A server-managed schedule links to Settings when permitted. Restore checks the recovery point and the proposed target.

13. **Share** (`/share/$token`) → `SharePage` (public route, outside AppLayout)
    - Public, unauthenticated, no sidebar or top bar
    - Valid links show the configured instance name above the centered server name, with the optional server description immediately below the name. The online state shows the preferred published hostname and port (or the fallback IP and port) and the player count when available. The copy action uses the displayed address.
    - Rate-limited; invalid links and auth failures show neutral "Link not available" copy per FR-005, without raw error detail
    - Public responses include `manuallyStopped` and effective `canStart` booleans; clients tolerate their absence from older API versions. `Shares.start` propagates rejected requests, including uniform 404 and manually-stopped 409 responses, so only an accepted response begins wake polling. The page never displays raw response details. A manual stop takes precedence over stale observed phases, including Running, and shows Stopped with owner-must-start copy and no public action. A 409 from Start enters the same stopped state. An idle-asleep response with `canStart: false` shows the view-only card; missing fields retain compatibility with older APIs.
    - Starting polls wait at least five seconds after each completed request, with one request in flight. Transient 429/5xx/network failures retain the last public Starting view (or loading spinner during initial resolve) and retry with 10/20/40/60-second bounded backoff; a larger Retry-After (seconds or HTTP date) is honored. Successful polling responses reset the delay. After an accepted wake, stale Stopped/Suspended phases keep the Starting card and continue polling; no second Start is offered. Running, a manual stop, or a neutral invalid response stops polling. Every Starting session has a separate five-minute deadline that stops scheduled polls and aborts an outstanding request even during long Retry-After backoffs, then shows Still unavailable with check-back/owner-help copy. An observed start without a locally accepted wake may return to an asleep card. Token changes/unmount abort requests and ignore stale completions. `Shares.resolve` propagates transient errors with `APIError.retryAfter`, while invalid/expired/revoked 404s remain the same neutral response.
    - States: loading (spinner), up (server online), asleep-start (sleeping, can start), asleep-viewonly (sleeping, view-only), starting ("starting up" copy, shown both after a visitor's Start and for an ordinary start), stopped (owner must start), timed-out (startup wait ended), invalid (link unavailable)
    - Respects stored appearance preference (light/dark/system); no theme toggle shown
    - Uses HeroUI Card, Button, Chip, Spinner; brand header with ShieldCheck icon; address copy button
    - Built directly from HeroUI primitives; no ui/ atom components

14. **MCP tokens** (`/settings/mcp-tokens`) → `McpTokensPage` (`web/src/routes/McpTokens.tsx`)
    - No permission gate: every signed-in user manages their own tokens (spec 037, OD-5). Reached from the user menu and from the settings sub-nav (item under Theme)
    - List via `GET /users/me/mcp-tokens` (query key `["mcp-tokens", me.id, me.username]`, refreshed every 30 seconds) with loading, error and empty states; the empty state shows only after a successful load
    - Rows show name, prefix, created, expiry, last used (relative, or "Never") and an Active / Expired / Revoked state. Expired and revoked rows are greyed with a badge and have no Revoke
    - Enter a name and select a lifetime of 7, 30 (default), 90 or 365 days. Before showing a new token, refresh the account’s list and match its active ID, prefix, name, creation time and expiry. Both Copy buttons (token and client config) check that list and the browser session again. The token stays in the open page and never enters the query or mutation cache. Done, a lost session, an unsuccessful refresh or a token that is no longer active clears the reveal.
    - Revoke asks for confirmation, calls `DELETE /users/me/mcp-tokens/{id}`, and refetches the list

15. **SFTP access** (`/settings/sftp`) → `ProfileSftpPage` (`web/src/routes/ProfileSftp.tsx`)
    - No permission gate: every signed-in user manages their own SFTP keys, password and login name (spec 040)

## ServerDetail Tabs

The effective template, active version and verified permissions determine the visible tabs.

1. **Overview** shows status, phase, uptime, restarts and metrics. The filterable Kubernetes events panel requires permission to view events.
2. **Console** combines permitted pod output and command input in one terminal. Command permission and live or historical output are checked independently.
3. **Logs** provides pod and configured game log streams and older output.
4. **Files** provides a browser and editor for server data.
5. **Mods** supports browsing and managing compatible mods.
6. **Modpacks** supports compatible game versions and loaders.
7. **Players** shows the player snapshot and available moderation actions.
8. **Backups** includes schedules, backups and restore actions.
9. **Capture** lists packet captures and provides authorized controls.
10. **Access** lists direct and inherited server access and available delegation actions.
11. **Settings** groups draft changes and detects conflicts on reload.

On narrow screens, server actions wrap and the detail tab strip scrolls inside its navigation container. Selecting a tab keeps that tab visible without horizontally scrolling the page or moving the panel controls off-screen.

Keep account, credential, source, restore and share dialogs within the viewport. Their desktop widths are upper bounds. Let long names and footer actions wrap. The browser checks in `e2e/pages/phoneDialog.ts` measure the dialog and controls at a width of 360 pixels. Checking page width alone misses controls clipped by an overlay. Reserve space for the dropdown arrow and allow a selected role to wrap. The live French invitation check at 320 pixels checks a 64-character custom role and Assigned servers only. It measures each menu option and the selected label against the arrow and the field edges.

For a dialog opened from a separate control or an async review, put `isOpen` and `onOpenChange` on the HeroUI backdrop. A trigger wrapper expects its own pressable child. Keep the heading inside the dialog so assistive technology announces the operation and target. Use a single alert dialog for destructive changes. Test Escape before submission and while the request is pending. In the administrator SFTP and MCP dialogs, scope metadata to the operator’s current authority and the selected account. During revocation, keep focus on the heading, block dismissal and wait for the metadata refresh even after a refusal. Run each request once, without queuing a revocation for reconnect. Hide actions after a failed read and recheck access on reconnect. Focus Done or Close when the refresh settles. Check that Escape works after the previous button disappears. See `ServerActionsCard.test.tsx`, `PanelRoles.test.tsx`, `StartCaptureModal.test.tsx`, `CaptureHistory.test.tsx` and `RestoreDialog.test.tsx`.

For personal SFTP, check a generated password against the current profile’s length and exact creation timestamp before display. Clear it on failed refresh, replacement, revocation or account change and check the session again on Copy. The password stays out of both query and mutation caches.

### Permission Gates (Tab Visibility & Control Access)

`ServerDetail` verifies the selected cluster, namespace, name and UID before passing access to `ResourceTargetProvider`. Use the target’s `availableActions` and, for actions with a concrete value or resource, a matching preview. A missing or denied decision cannot enable a mutation. Ownership, deletion, member visibility and capture can also have independent explicit projections. Withdrawing a view or changing the target hides its protected data and invalidates dependent confirmations.

When opening server details or a standalone schedule editor, wait for fresh access to that server UID before showing controls or loading destinations. Server, access and preview reads retry a network error, HTTP 429, 500, 502, 503 or 504 once. A denial, missing target or UID conflict hides the controls on the first response.

- Console input requires `console.send` and a supported mode. Live logs, history and downloads each have a separate decision. A read-only viewer can follow permitted output.
- Files requires `files.list` or a permitted direct read. Check paths, operations and both ends of a move. An access refresh must preserve an authorized in-progress file save. Recheck each open file’s read and write access together. Changing a separate grant such as download or delete must leave the editor mounted and the pending save intact.
- Mods and Modpacks distinguish `content.view` from `content.browse`. Check each install, replace, remove, upload and restart effect independently. Compatible loaders and declared providers determine which features can run. A modpack version choice belongs to one server UID, provider and installation configuration. If that provider becomes unavailable or the configuration changes, choose the pack again. A change to another provider leaves the choice intact. For a dependency pack, losing the source or URL install permission stops the remaining installs. Check the Mods list for files that already finished. Removing an active pack has its own permission and can remain available after its original provider disappears.
- Players can expose a count, roster, bans, operators or allowlist independently. Moderation requires the relevant current server action and fresh capability.
- Backups, restores and schedules use `backups.view`, `restores.view` and `schedules.view` respectively. Cache each scoped result separately. Hide protected rows after a denied refresh and retry on a fresh authorized read. Show destination setup help only after a successful empty response.
- Capture requires read access and an enabled site and server for new captures. When new captures are unavailable, historical rows in Settings require a successful read for that exact server.
- Access requires `members.view`. Settings can expose allowed sections, capture, sharing or deletion independently of full edit rights.

`can(me, permission, namespace?, cluster?)` in `lib/auth.ts` checks workload grants against the selected cluster and namespace or applicable wildcards. Installation-wide checks use the local primary grant or the primary administrator’s global wildcard. Explicit cluster-wide permissions require a grant for that cluster. The legacy flat `permissions` fallback applies only without `permissionsByCluster`. The API authorizes each operation independently.

## ServerDetail Settings Sub-sections

`SettingsTab` chooses the full editor only for `fullSettings` plus `canWrite`. Otherwise `ScopedSettings` reads authorized sections through `GET /servers/{name}/settings/{section}`. A field is editable only when its control permits the change. Preview the exact edits with the server UID and submit only changed fields. A typed reset sends null. Preserve each section’s working values and save state while switching sections or refreshing access.

The full editor compares the draft with its original baseline and fetches the latest server before PUT. `lib/settingsMerge.ts` preserves unrelated edits, labels, annotations, status and resource version. Object keys merge independently and arrays are atomic. A divergent change to the same field requests reload. Save validates all affected sections before writing. A completed step remains committed if a later protected action fails. Report the remaining error and let the user retry only unfinished work. A background refresh must never replace an active draft.

The list below describes the full editor. The effective template, available fields and separate rights for capture, sharing, backup and lifecycle operations determine which sections and controls appear.

1. **General** — Server name, description, game-icon image field with placeholder from template's image or "(template image)" when no template
2. **Version** — Choose a catalog version or, where the template permits one, enter a custom version and loader. The full editor clears the other selection and validates the custom version before saving. A version change restarts the game.
    - `versionChangeRisks` (`web/src/lib/versionChange.ts`) compares the draft with the saved selection: `older` game version, other `loader`, or `unknown` order. Any risk shows an inline warning, and Save opens `VersionChangeDialog` in both editors, after the run-as warning when both apply. `spec.image` is not compared.
    - "Back up first" is the default when the user may view and create backups, stop and start the server, and a destination is available. It creates a `stop-copy-restart` Backup of the primary volume at the `approved` destination and saves only once that Backup is ready to restore (`web/src/lib/backupBeforeChange.ts`). Cancel, unmount, `pagehide` or a failure never saves. Without a backup the user must tick an acknowledgement.
    - The form is locked while the dialog is open. The backup changes the server's revision, so the save after it reads the latest server and retries a 409 or 412 up to three attempts. The full editor merges again each time. The limited editor saves only if the edited fields still have their reviewed values.
2a. **Game configuration** — `GameConfigSection` and `ConfigFields` use the effective schema and the current field controls. With a limited schema, use the typed game editor. Only a successful full schema read can identify obsolete keys for removal. Unset fields inherit a validated default or calculated value. Explicit empty values are distinct from clearing a setting. Validate required, enum, integer bounds, boolean spellings and UTF-8 byte lengths. The API repeats validation.
    - Stored passwords, RCON password aliases and sibling fields targeting the same environment variable are write-only. Keep `__gameplane_redacted__` unchanged until the user explicitly replaces or removes the value. Clearing the text input alone preserves the stored value. Optional removal supports Undo. Never render the marker as a value.
    - Content-controlled variables use Mods or Modpacks. Eligible legacy values may be cleared when `removalOnly` permits it. A protected registry credential also needs the registry removal duty. Supported append fields allow plain launch arguments without mod selection. Startup-only edits take effect at the next start. Other configuration edits can restart the server. Minecraft Java previews the resolved launcher heap sizes.
3. **Resources** — `ResourcesSection` (`web/src/routes/tabs/settings/Resources.tsx`): CPU and memory (`spec.resources`), storage size and StorageClass. The CPU and memory fields show the saved limit (falling back to the request, then the 2 cores / 4Gi dashboard default). By default each field writes the same value to the request and the limit (Guaranteed QoS). The "Reserve less than the limit" switch (Burstable QoS) is not stored: it is on when a saved request differs from its limit, or once the user turns it on. While it is on, the CPU and memory fields are the limits and "Reserved CPU" / "Reserved memory (GiB)" (`ResourceInput` with its `label` prop) are the requests, from 0 (reserve nothing) up to the saved limit (uncapped when there is no saved limit). Lowering a limit below a saved request lowers that request to the new limit, since Kubernetes rejects a request above its limit. Each control writes only its own value, so an absent limit or request stays absent: the displayed fallbacks are never written back. Switching off copies each saved limit onto its request; a resource without a saved limit keeps its request.
4. **Networking** — Service type (ClusterIP, NodePort, LoadBalancer or Hostport), hostname, DNS publication, port overrides, source ranges, address pool and explicit address. A save preserves the external `spec.networking.loadBalancerClass` setting. Address fields keep consecutive edits and follow reloaded values for the same server.
    - Save the provider on a disabled tunnel first. For FRP, save the relay address, port and at least one advertised port mapping. An unfinished mapping stays in the draft and prevents saving. Changing a mapping or clearing the whole FRP configuration requires the applicable mapping permissions and a preview of every changed networking field.
    - Both editors use the same tunnel credential panel. Store a credential for the saved provider, wait for confirmed presence, then enable the tunnel. Disabling preserves the settings and reference. Disable and save before removing a credential, then save a new recipient before configuring its credential.
    - The credential read returns presence and separate `canReplace` and `canRemove` decisions. Require those decisions and the matching operation preview. Removal can clean up a broken reference when explicitly allowed. Credentials go only to the dedicated endpoint with the selected server UID and resource version. A conflicting version clears the draft secret and refreshes the selected server.
5. **Environment** — Raw entries require full visibility of the effective template. Preserve hidden or reserved values and the position of masked entries. New Secret references must be owned exclusively by this server. Service credentials are reserved. Limited editors use the typed Environment fields.
6. **Lifecycle** — Auto-restart, stop command timeout, shutdown grace period, health probe overrides, idle auto-sleep, wake windows and wake on connect
7. **Scheduled backups** — `BackupsSection` edits the server’s inline `spec.backupPolicy`. It previews the resulting schedule, destination, retention, power and backup effects. Editing, pausing, resuming and removing a policy have independent checks. The generated schedule is read-only on schedule lists.
8. **Network capture** — `NetworkCaptureSection` records proposed changes in the draft. Save uses the dedicated enable or disable operation for the selected backend. Disabling stops active captures and asks for confirmation if needed. An injected sidecar can remain idle until pod recreation. A separate `capture.editRetention` decision controls the retention override. The minimum is 60 seconds and the maximum is the lesser of 604800 seconds and the site limit. Clearing the override restores the site default.
9. **Placement** — Raw-JSON Monaco editors for `spec.tolerations` (array) and `spec.affinity` (object), each with inline parse-error feedback. Each label and its helper description stack vertically, with a separate gap before the editor on narrow screens. Below 768px, settings navigation becomes a horizontally scrollable tab row with horizontal keyboard navigation, leaving the editors and save controls the full content width; no node-selector builder UI (`web/src/routes/tabs/settings/Placement.tsx`)
10. **Security** — Run-as user, group and volume ownership overrides follow the applicable field and root policy checks below.
11. **Danger zone** — Each available operation has its own gate and confirmation. Wipe requires the server name. Transfer confirms the exact recipient. Delete rechecks the selected target.

The server’s **Access** tab shows direct assignments, inherited access and the owner when disclosed. `access=members` opens this tab for a permitted viewer. See [Access management](#access-management-spec-039) for invitations, role changes and reviews.

**Share links:** `ShareLinksSection` in `web/src/routes/tabs/settings/ShareLinks.tsx` lets the server owner create, list, edit and revoke links. The table shows each link's non-secret ID, creation date, expiry, wake permission and status. An active row has a **Can start** switch and a **Revoke** button. Changing the switch updates wake access for everyone with the existing URL. Expired and revoked rows show a read-only capability chip. Revocation takes precedence over expiry. The create dialog sets expiry and wake permission, then shows the same link ID alongside the URL and its one-time copy prompt. The revoke dialog confirms revocation. An empty state appears when the server has no links (design xCJlu).

The owner’s current list must confirm the new ID as active before the dialog reveals its URL. The browser keeps the plaintext URL out of the query and mutation caches and clears it when the dialog closes. Ownership loss, server replacement and a denied list refresh dismiss the controls and discard late results. Refreshing server status alone preserves the dialog and the selected expiry. For a link the server accepted but the dashboard could not confirm, check the list before retrying and revoke unused links. The expiry menu supports typing the translated option labels.

The public share page refreshes settled cards every 30 seconds and on focus or page restoration. During startup it polls every five seconds, with backoff after temporary failures. It pauses during a wake request and clears the previous details after rejection or timeout. The creator’s suspension or a Block on server visibility makes the card unavailable, even to a signed-in visitor. Revocation and expiry are permanent for that URL.


**Configurable expiry (feature 017, `ShareLinks.tsx`):** The expiry selector offers exactly six choices — 15 days, 30 days, 60 days, 90 days, No expiry, Custom (date picker) — with 30 days pre-selected, replacing the old fixed 24h/7d/30d/90d menu and its "Maximum 90 days" help text. Selecting "No expiry" shows the warning "This link works until you revoke it." and sends `neverExpires: true`. Selecting "Custom" shows a date picker restricted to dates strictly after today (no maximum); choosing a date 365 days or more out additionally shows "Long-lived link — it stays valid for over a year unless you revoke it." Presets and the custom date are converted client-side to an absolute RFC3339 instant (a custom date is valid through 23:59:59 in the owner's local time) and sent as `expiresAt`; the dialog never sends the deprecated `expiresIn`. The Expires column renders "Never" for a link with `expiresAt: null`, and such a link is never shown as "Expired".

**Capture types (`src/types.ts`, built):** `CaptureConfiguration` (`{ enabled?, retentionSeconds? }`, mirrors `spec.capture` — `retentionSeconds` is bounded by the CRD's authoritative `+kubebuilder:validation:Minimum=60 / Maximum=604800` on `operator/api/v1alpha1/gameserver_types.go`'s `CaptureConfiguration.RetentionSeconds`, omit to use cluster default (86400)), `CaptureStatus` (mirrors `status.capture`: `ready`, `activeCapture`/`lastCaptureTime` typed nullable since the API's `formatOptionalTime` never omits the key), `CapturePhase` (`"Pending" | "Running" | "Completed" | "Failed" | "Expired"`), `NetworkCapture` (one capture record — merges the API's start/stop/list/get response shapes) and `NetworkCaptureList` (the `:captures` list envelope). All are implemented in the tree; the `CaptureWidget` component and `Captures` endpoint namespace are live (see Tabs and API Client sections above).

## Server security overrides (spec 030)

One shared editor, `SecurityAdvanced` (`web/src/components/SecurityAdvanced.tsx`), edits `spec.security` on a GameServer: `runAsUser`, `runAsGroup` and `fsGroup` (each a whole number 0 to 4294967295, or "use image default" where the image's own user is kept) and `volumeOwnershipCheck` (`EveryStart` or `OnlyWhenWrong`). It shows each module default from the template's `spec.security` next to the override, the desired and applied values from `status.security`, and a root-override notice. A setting shows "Applied: X" once the server has an applied record, and "Next start: X" (the desired value) before it has ever started. The "Pending: X · applies on the next restart" chip appears only when an applied record exists and the desired value differs from it, so a server that has never started shows no Pending chip (FR-009). It exports `isValidSecurityId`, `securityOverrideCount` and `securityIsValid`. The operator decides what applies; the component only edits the spec. Unset fields are left out of the payload, and an empty override is omitted entirely.

The dashboard checks security at three points.

- **Create server** uses `securityFields` at the selected placement. The wizard resets overrides when the template changes and checks IDs before continuing. A refused override shows the API’s reason.
- **Server Settings** uses `GET /servers/{name}/settings/security` to identify editable fields and previews each proposed value. A change to an applied run-as user or group requires confirmation because existing files retain their owners. The setting takes effect at the next start.
- **Cluster Security** reads `GET /security-settings?preview=disable` for the target cluster. A remote cluster requires `security:rootOverrides:read` and the corresponding enable or disable duty there. Local grants also support `config:read` and `config:manage`. A change requires the current `canEnable` or `canDisable` flag and an exact `policyVersion`. Display the restart impact before disabling. Send `X-Gameplane-Policy-Version` on PUT and pin the subsequent preview to the version returned after enabling. A stale version (412) refreshes the policy without repeating the change. A missing ConfigMap (409) disables the switch. The operator enforces the policy.

Register Cluster accepts an optional control-plane namespace (a lowercase DNS label, default `gameplane`). Remote cluster details show that namespace.

## External Interface / API Client

**Three-layer client:**

### Layer 1: Thin Fetch Wrapper (`lib/api.ts`)

```typescript
api<T>(path: string, opts?: Options): Promise<T>
```

- Base URL: relative paths (Vite proxy in dev, same-origin in prod)
- CSRF protection sends the `gameplane_csrf` cookie value in `X-Gameplane-CSRF` for all mutating methods, including DELETE.
- Cluster threading: uses the explicit `Options.cluster` or existing URL selector; defaults to local. Central endpoints do not inherit a workload cluster. Resource clients bind requests to the open target.
- Error: throws `APIError(status, body, statusText?, contentType?)` on !ok; detects HTML response bodies (text/html or body starting with `<`) and sets isHTML flag; TanStack Query treats it uniformly
- 204 No Content: returns `undefined as T`
- Credentials: `include` (send cookies)

**Helpers:**
- `csrfHeaders()` — returns `{ "X-Gameplane-CSRF": token }` for raw fetch (multipart, plaintext)
- `withClusterParam(path, clusterId)` — appends an explicit non-local cluster unless the URL is already scoped or the endpoint is centrally managed

### Layer 2: Typed Endpoint Namespaces (`lib/endpoints.ts`)

Each namespace is an object of typed functions building and fetching URLs:

- **Servers** — resource-bound methods include `list`, `get`, `create`, `update`, `remove`, lifecycle, `clonePreview`, `clone`, `wipeData`, `transfer`, `getMyServers`, status, events, named commands, effective template and content. The tunnel credential panel uses its own guarded requests. Request clients bind the selected cluster, namespace and UID. `ServerCreate.networking` supplies exposure, hostname, source ranges, port mappings and load balancer address or pool. `status.endpoints` supplies each endpoint’s name, host, port, protocol, private flag, provider and pool as available.
- **Per-server access** — read `GET /servers/{name}/access` and preview concrete actions with `POST /servers/{name}/access/preview`. Direct member and role changes have their own previews. A legacy PUT to `:collaborators` returns 410.

- **Templates** — `list()`, `get(name)`

- **Namespaces** (F-263) — `list()` → `{ namespaces: string[] }`, the namespaces the caller may read servers in on the requested cluster. The unified server list uses `/fleet/servers` and its authorized scope metadata.

- **Cluster** — `info()`, `stats()`, `view()`, `addNode()` (POST), `kubeconfig()` (blob download)

- **Clusters** — `list()`, `register(body)` and `remove(name)` (multi-cluster registry)

- **Backups** — `list(ns?, cluster?, signal?)`, `get(name, ns?)`, `create(opts, ns?, serverUid?, destinationUid?)` and `remove(name, ns, confirmedMetadata)`

- **Schedules** — `list(ns?)`, `create(opts, ns?, serverUid?, destinationUid?)`, `patchSpec(name, patch, ns?, serverUid?, destinationUid?)` and `remove(name, ns, confirmedMetadata)`. Conditional edits fetch the current resource version before applying reviewed changes.

- **Restores** — `list(ns?)`, `get(name, ns?, signal?)` and `create(opts, ns?, serverUid?, backupUid?, destinationUid?)`

- **BackupDestinations** — `list()`, `upsert(body, version?)` and `remove(name, version)`. Add requires `If-None-Match: *`. Replacement and removal send `If-Match` with the opaque version from the live list.

- **Players** — `snapshot`, `moderation`, `banned`, `operators` and the whitelist read and write methods use the selected server. `moderate(server, action, body, ns?)` takes an action-specific target or a manually entered name.

- **Users** — `me()`, `list()`, `create(body)`, `update(id, body)`, `remove(id)` and `resetPassword(id, password)`. Creation can return an account setup receipt. Access editors also call the scoped role, binding, invitation and review APIs. `updatePreferences(body)` preserves omitted custom fields. `resetPreferences(body?)` explicitly clears customizations. `setLanguage(language)` accepts an installed tag or null.

- **Roles** — `list()` returns current transfer, edit and delete decisions. `catalog()` includes `grantableKeys`. `create(body)` and `update(name, body)` accept selections and a fresh `issuancePreview` when required. `remove(name)` deletes eligible unused roles.

- **Auth** — `login(body)` (local), `logout()`, `oidcStartURL(name?)`, `providers()` (pre-auth public)

- **AuthProviders** — `putSecret(name, body, createOnly?)` and `deleteSecret(name, cleanupVersion)`

- **Audit** — `page(limit, before)` (pagination), `verify()` (hash chain), `exportCsv(filter?, signal?)` (blob)

- **Notifications** — `test(name)`, `putSecret(name, body, createOnly?)` and `deleteSecret(name, cleanupVersion?)`

- **ModRegistries** — `putSecret(provider, apiKey)`, `deleteSecret(provider, cleanupVersion?)`, `getShare()` and `putShare(share)`

- **Files** — `list(server, path, ns?)`, `read(server, path, ns?)`, `write(server, path, content, ns?)`, `create(server, path, content, ns?)`, `mkdir(server, path, ns?)`, `remove(server, path, recursive?, ns?)`, `upload(server, dir, files, ns?)`, `downloadURL(server, path, ns?)`, `uploadStream(server, dir, file, opts?, ns?)` and `archive(server, paths, dest?, ns?)`

- **Logs** — `history(server, source, before?, ns?)`, `downloadURL(server, ns?)`, `fileStreamPath(server, ns?)` (WebSocket), `podStreamPath(server, ns?)` (WebSocket)

- **Modules** — `catalog()`, `list()`, `install(body)`, `upgrade(name, version)` (not used by the dashboard itself), `updateWindow(name)`, `update(name, body)`, `changelog(name)`, `catalogChangelog(module, source)`, `uninstall(name)`

- **ModuleSources** — `list()`, `create(name, spec)`, `update(name, spec)`, `remove(name)`, `upload(source, file, opts?)` (blob), `removeUpload(source, module)`

- **ModuleBuilder** — `archetypes()`, `scaffold(body)`, `validate(body)`, `preview(body)`, `installToCluster(body)`, `downloadArchive(body)`

- **Captures** — `lib/api.ts` wraps dedicated server and node enable/disable operations and capture start, stop, list, status, download and deletion. Check each projected capability on the actual backend. Downloads go through `GET /servers/{name}:capture-file?id=…`. Follow the sidecar’s cleanup result when deleting a local capture.

- **Themes**, **ThemeSources** and **SecuritySettings** — theme marketplace and root-override calls. `lib/api.ts` also holds the config, telemetry, share, MCP token, SFTP, DNS and backup upload and download calls.

**Helpers:** `withNS(path, ns?)` appends `?namespace=<ns>` when provided; `withCluster(path, clusterId)` uses an explicit cluster, defaulting to local. `createRequestClient` binds requests to a cluster and namespace; `createResourceClient` adds the target resource identity.

### Layer 3: Domain Helpers (`lib/*.ts`)

`Players.operators(server, namespace?)` reads configured operator identities through the resource client's captured cluster and namespace. Its optional `capabilities.operators` flag is provided by the agent; the dashboard does not infer support from game names or read arbitrary game files. The method accepts the resource client's cancellation signal.

- **capabilities.ts** — `resolveConsoleMode(template)`, `serverHasMods(template, server)`, `serverHasModpacks(template, server)` — drive tab visibility
- **Effective templates** — `Servers.effectiveTemplate(name, ns)` reads `GET /servers/{name}/template`. The response reflects the server’s pinned revision and may expose only display-safe capabilities. Authoring starts from a separately authorized catalog or template read. Never round-trip a projected display template as a definition.
- **useThemePreferences.ts** — theme preferences plumbing (feature 016; full behavior documented under "User Theme Customization" above): `useThemePreferences(me?, opts?)` reconciles the backend `preferences` from `/users/me` over the `gameplane-theme-prefs` localStorage cache (backend wins on drift), exposes `preferences` + an optimistic `updatePreferences(patch)` mutation (DOM + cache first, PUT via `Users.updatePreferences`, revert-and-report on failure, replay-on-`online` after connectivity loss), and keeps the DOM attributes (`class`/`data-theme`, `data-theme-preset`, `data-theme-type`, `data-custom-css`) and the `#gameplane-custom-css` overlay (always last in `<head>`; unmounted on logout and on `/login`/`/share/:token`) in sync. Plain helpers exported for routes and the boot script's post-boot path: `isSafeModeActive()` (`?safe-mode=1` or the `gameplane-safe-mode` sessionStorage flag — suspends only the overlay), `readThemePreferences` / `writeThemePreferences`, `normalizeThemePreferences`, `themePreferencesEqual`, `applyThemePreferences`, `unmountCustomCssOverlay`, plus the storage keys/element ids and the `gameplane-theme-error` window event. The inline `theme-boot` script in `index.html` applies the same cache synchronously pre-paint and is the authoritative boot path (never applies cached prefs on `/login` or `/share/:token`).
- **servers.ts** — `countByState(items)` (running/stopped/pending/failed counts), `phaseGroups(items)` (items grouped by phase)
- **games.ts** — category helpers: `gameCategory(game)`, `resolveCategories(explicit, game)`, `matchesCategory`, `matchesAllCategories`, `categoryFilters(categories)`
- **auth.ts** — `useMe()` (current-user query hook), `can(me, perm, ns?, cluster?)`
- **config.ts** — admin-config hooks: `useConfig()`, `useUpdateConfigSection(section)`, `useResetRoleMapping()`
- **errors.ts** — `errorText(err, fallback?)`, `errorTextWithStatus(err, fallback?)`
- **cluster.ts** — `getCurrentCluster()` / `setCurrentCluster()` retain the localStorage-backed infrastructure selection; resource requests use their explicit target instead
- **validation.ts** — K8s name and quantity, version and config validation
- **events.ts** — event severity / reason → display strings
- **quantity.ts** — parse/format K8s quantities (500m → 0.5, 1Gi → 1073741824 bytes)

## Internationalization (spec 019)

- **Provider.** `src/lib/i18n/I18nProvider.tsx` wraps the whole app inside `QueryClientProvider` in `src/main.tsx`, so `/login` and `/share/*` are covered. It renders react-intl `IntlProvider` and react-aria `I18nProvider` with the same locale, and exposes `useLanguage()` (`language`, `setLanguage`, `direction`). Outside a provider `useLanguage()` and `useFormat()` fall back to English.
- **Template picker.** `PickTemplate` in `src/routes/CreateServer.tsx` uses `useOptionalIntl()` for its existing messages: it follows the active locale inside the provider and falls back to English when rendered without one.
- **App wiring** (`AppI18nProvider`, same file). `src/main.tsx` mounts `AppI18nProvider` rather than the bare provider. It supplies the two server inputs to resolution: the user's saved language, read from the cached `["me"]` profile (`preferences.language`) without starting a fetch, so the route guards stay the only `/users/me` caller and the value updates when that cache entry changes; and the instance default from `GET /auth/locale` (`Auth.locale()`, query key `["auth-locale"]`, `staleTime: Infinity`, no retry). A failed locale request leaves the instance default unset, so resolution falls through to `en`. `Users.setLanguage(tag | null)` (`PUT /users/me/language`) is the write path for the saved choice, used by `LanguagePicker` on the Theme settings page. `CompactLanguagePicker` on the login and share pages sets the browser choice.
- **Resolution order** (`src/lib/i18n/resolve.ts`): user choice, then browser choice (storage), then each `navigator.languages` entry (regional, then base language, so `fr-CA` resolves to `fr`), then the instance default, then `en`. Candidates that are not listed languages are skipped. Listing comes only from the generated manifest.
- **Storage key.** `localStorage["gameplane-language"]` holds `{choice, applied}`. `choice` is the viewer's pick on this browser; `applied` is the language last rendered. Every access is guarded, and failures mean "no preference".
- **Boot snippet.** `<script id="i18n-boot">` in `web/index.html` reads `applied` before React mounts and sets `<html lang>` (and `dir="ltr"`). It accepts only tags matching `^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`.
- **Catalogs and generated files.** Messages come from the shared `i18n/locales/<tag>/app.json`. The build writes `src/generated/i18n/` (not committed; ignored by `.gitignore`): `<tag>.json` compiled AST catalogs, `extracted.json` (reference for `formatjs extract`), and `languages.json` (the manifest computed by `i18n/cmd/i18n-check`). A missing message renders its `defaultMessage`, and `MISSING_TRANSLATION` is not logged.
- **Scripts** (`web/package.json`). `i18n:extract` runs `formatjs extract` and then `scripts/i18n-reference.mjs`. `i18n:compile` runs `scripts/i18n-compile.mjs`. It launches the installed FormatJS entry point with Node so catalog paths work on Windows and Unix without a shell. `i18n:manifest` runs `i18n-check --manifest`. `build` runs `i18n:compile` first. Vite and Vitest alias `@i18n` to `../i18n/locales`.
- **Fixture language (E2E only).** `npm run i18n:fixtures` (`scripts/i18n-fixtures.mjs`) writes `src/generated/i18n/languages.fixtures.json` (one listed row: tag `zz`, nativeName `Fixture 0%`, englishName `Fixture`, `completeness: 0`) and an empty `zz.json` catalog. `languages.ts` merges that manifest into the listing. `vite.config.ts` runs the same script only when `VITE_I18N_FIXTURES=1`. Fixtures are written only on request; release builds never request them, and `src/generated/` is gitignored, so `languages.json` never lists `zz` in a release. The Playwright i18n specs (spec 019 T037) run with the flag set.
- **Pseudo-language (testing only).** `npm run i18n:pseudo` (`scripts/i18n-pseudo.mjs`, transform in `scripts/i18n-pseudo-lib.mjs`) writes `src/generated/i18n/en-XA.json` and `languages.pseudo.json` (one listed row: tag `en-XA`, nativeName `Pseudo`, ltr). The catalog is compiled from the English reference (`i18n/locales/en/app.json`) by parsing each message with `@formatjs/icu-messageformat-parser` and rewriting only literal text in the AST: letters become accented look-alikes, each literal is padded about 40% longer, and the whole message is wrapped in `[ ]`. Placeholders, plural/select syntax, the pound sign and rich-text tags are never touched. `languages.ts` merges the pseudo manifest like the fixture manifest, and `vite.config.ts` runs the script only when `VITE_I18N_PSEUDO=1` (dev server, and the Playwright `en-XA` run below). Release builds never set the flag, `src/generated/` is gitignored, and the Go checker never lists `en-XA` (`pack.Listed` excludes it), so a release `languages.json` never contains it (FR-038). Unit tests: `src/lib/i18n/pseudo.test.ts`.
- **en-XA screenshot run (T100).** `npm run screenshots:pseudo` sets `VITE_I18N_PSEUDO=1`; `playwright.config.ts` then runs only the `en-XA` project over `e2e/screenshots/`. The specs still drive the UI in English; `e2e/screenshots/capture.ts` switches the app to `en-XA` through `window.gameplaneI18nTest.setOverride` (installed by `I18nProvider` only when `en-XA` is listed, so never in a release), waits for `<html lang>` and `data-i18n-loaded`, writes the capture to `test-results/en-XA/`, soft-fails on text that is cut off without a `title` to reveal it (FR-010, OD-019), and switches back. CI: the `en-XA screenshots` job in `.github/workflows/visual-diff.yaml`.
- **Docker.** The `web` image builds `languages.json` in a Go stage (`i18n-check`), so the listing rule lives in one place.
- **API errors.** The client sends `Accept: application/json, application/problem+json`. A problem+json body sets `APIError.messageId`, `args` and `detail`, and keeps `body`/`message` equal to the English `detail`. `serverMessageText` and `useServerMessage` (`src/lib/i18n/serverMessage.ts`) translate a `messageId` when the catalog has it. `errorTextIntl` (`src/lib/errors.ts`) falls back to `errorText`.
- **Formatting.** `useFormat()` (`src/lib/i18n/format.ts`) provides `date`, `time`, `dateTime`, `number`, `relative`, `list` and `duration`, bound to the active locale. The pure `format*In(locale, …)` helpers are for non-React code. Default options match the old no-argument `toLocale*String()` calls, so English output is unchanged.
- **Lint.** `eslint-plugin-formatjs` rules apply to all of `src/**/*.{ts,tsx}` except tests and `src/test` (`MIGRATED_I18N_PATHS` in `eslint.config.js`, T058).
- **CI.** The `web` job builds the language manifest (`npm run i18n:manifest`), runs `i18n-check` with extraction drift, server-message drift and before/after completeness in the job summary, and self-tests the checker on `i18n/testdata/defective/`. The unused-id report passes the used ids to `i18n-check --used-ids`. The used ids are the extracted dashboard ids, the API registry ids and the operator condition ids (`condition-ids -ids`). Locally the same checks run as `make check-i18n` (part of `make lint`), and that target also runs the unused-id report.
- **Operator conditions.** `conditionMessageText` / `useConditionMessage` (`src/lib/i18n/conditionMessage.ts`). The id is `condition.<type>.<reason>`, lower-cased. Args come from `status.conditionArgs[type]`. The fallback is the English message. English locales always show the operator's message. Used on ServerDetail, the Overview tab and the Networking address assignment.
- **Module text.** `useModuleText` / `useModuleTexts` and `moduleIds` (`src/lib/i18n/moduleText.ts`). They call `GET /modules/{name}/locales/{tag}` through `Modules.locales`. Ids follow `contracts/module-locales.md`, with `~0`/`~1` escaping. Used by CreateServer, ConfigFields, and the Version and Game configuration settings sections. English makes no request.
- **Audit labels.** The `audit.verb`, `audit.noun`, `audit.action` and `audit.access` ids are composed from the method and path in `AuditLog.tsx`. Unknown routes show the verb and the last path segment. The tooltip shows the raw method and path.
- **Developer workflow.** Write the English text with an `id` and a `description`. Run `npm run i18n:extract`. Commit `i18n/locales/en/app.json` with the code. See `docs/translating.md`.

## Realtime (WebSocket & SSE)

### WebSocket (`lib/ws.ts`)

```typescript
openWS(path: string, opts: WSOptions)
  → { send(data), close() }
```

**Status states:** `connecting` | `open` | `reconnecting` | `closed` (emitted via `onStatus` callback)

**Behavior:**
- Auto-reconnect with exponential backoff: 500ms × 2^attempt, capped at 30s
- A connection open for at least five seconds resets the backoff. Repeated short connections increase the delay.
- `reconnect=false` option disables auto-reconnect (e.g., for intentional closes)
- Protocol detection: `wss://` on HTTPS, `ws://` on HTTP

**Used by:**
- Console tab: streams RCON/stdin input/output (bidirectional)
- Logs tab: streams container stdout and/or game log file (read-only)
- **Earlier output** in Logs opens a bounded historical page. **Load older** follows the source cursor across completed init containers. Console shows recent output in the same terminal as command replies. It keeps connection status outside the output and never replays buffered input after reconnecting.

WebSocket paths retain the open server’s cluster, namespace and UID. Pod stdout logs and PTY attach use that cluster’s Kubernetes client. Remote RCON and game-file logs use its authenticated gateway. Reconnects retain the original target. Leaving the server view closes its streams.

### Server-Sent Events (`lib/sse.ts`)

```typescript
openEventStream(opts: EventStreamOptions)
  → () => void  // disposer
```

**Behavior:**
- Connects to `/events` (EventSource, auto-reconnect on transient close)
- Each frame is a Kubernetes watch event: `{ kind, eventType, object }`
- Frames are parsed as JSON; malformed frames are silently dropped
- Closes the stream when the tab becomes hidden (document.hidden); clears pending retries and reconnects when visible, calling onReconnect. A tab that is already hidden when `openEventStream` is called (opened in the background) does not connect at all until it first becomes visible
- Manual reconnect on onerror (after 3s backoff) if the browser closed the stream
- No-op fallback if EventSource is undefined (jsdom, ancient browser)

**Used by:**
- `NotificationsPanel`, mounted by `AppLayout`
- Invalidates the TanStack Query caches that show the event's kind (watches servers, templates, backups, schedules, restores) via `queryFilterForKind`; it never invalidates a whole `["fleet"]` or `["resource"]` prefix
- Powers notifications panel (shows recent activity)

**Note:** SSE does not thread cluster context (local only, for now).

## Key Invariants

1. **TypeScript strict mode** — `tsconfig.json` sets `strict: true`, `noUnusedLocals`, `noUnusedParameters`, `noFallthroughCasesInSwitch`
2. **No unjustified `any`** — `typescript/no-explicit-any` is an error. Explain any unavoidable `any` in a comment.
3. **No floating promises** — `typescript/no-floating-promises` is an error. Await each promise or mark it explicitly with `void`.
4. **Design-first for visuals** — all UI/layout changes start in `design.fig`, not React code
5. **Pre-auth privacy** — login page and unauthenticated screens leak no internal state (rule 3, CLAUDE.md)
6. **Fix, not silence** — ESLint / TypeScript flags are fixed at source, never suppressed inline (rule 4, CLAUDE.md)
7. **Server-side enforcement** — the API authorizes requests. The operator reconciles the accepted workload specification. Dashboard permissions and previews guide the caller.
8. **Generic, template-driven rendering** — Game configuration (Create Server steps, Settings tab) and status (Overview metrics) render via the template's declared schema (`spec.configSchema`, `spec.capabilities.status.metrics`, etc.), with no per-game branching; the surface works identically for every game type (FR-024). The Create wizard's Configure step and Settings > Game configuration share one field renderer, `ConfigFields` (`web/src/components/server/ConfigFields.tsx`)

## Add-ons (spec 058)

- **Admin settings > Add-ons** (`?section=addons` deep link): `AddonList` reads `GET /admin/addons` every 30 seconds while it is open and lists the seven add-ons with their version and state: installed, not installed, needs upgrade, newer than the panel, unreadable. A missing add-on shows its `helm install` command and one that is behind its `helm upgrade` command, each with a copy button; when the browser refuses the clipboard, a line asks to copy by hand. While the main chart runs the installer, the main admin also gets Install and Upgrade: `AddonRunDialog` asks the add-on's short form (`forms.ts`, the same keys as `addon/form.go`) or a confirmation and posts to `/admin/addons/{name}/runs`; the row then shows the run, who started it, and Helm's reason with Try again when it failed. The list refreshes every 3 seconds while something runs. Everyone else keeps the commands. A failed refresh keeps the list that is shown. The nav entry and the request need `*`, like DNS zones.
- The DNS zones card links here when the DNS add-on is not installed, and the SFTP page names the section.

## DNS zones and server DNS records (spec 046)

Admin screens for the DNS layer and the server's DNS card. Code: `src/components/dns/`, `src/routes/DnsZoneDetail.tsx`. Every `/dns` route needs the admin wildcard (`*`) on the target cluster; the API enforces it per cluster.

- **Admin settings > DNS zones** (`?section=dnsZones` deep link): `ZoneList` asks `GET /dns/zones` on every cluster the user administers and lists the zones together. It shows a loading state, an empty state, a "DNS is off" state with a button to the Add-ons section when every cluster answers 404, and one failure row per cluster whose request failed; a failed refresh keeps the cached rows and still shows its failure row. Row actions: view details, edit, pause or resume changes, disconnect. The nav entry is shown only to users who hold `*` on some cluster, because `config:manage` alone cannot use the section.
- **Add, edit and disconnect dialogs**: add takes the zone, kind (Provider or Hosted), provider credentials or hosted settings, default TTL and target clusters. Edit sends the default TTL, credentials only when typed (all fields of the provider, or none), and the hosted block only when it differs from what the dialog loaded, so a TTL-only save never overwrites hosted settings changed meanwhile. Disconnect asks whether to keep the published records.
- **Hosted settings form** (`HostedZoneFields`): SOA defaults refresh 3600, retry 600, expire 1209600, minimum 300; each is a whole number, refresh, retry and expire at least 1, minimum at least 0. Up to 16 name servers and 16 secondaries (the API limits). Blank rows are dropped; a secondary row with only one of address or TSIG secret reference blocks the save.
- **Zone detail** (`/admin/dns-zones/$name?cluster=`): summary, state and message, hosted settings, and for hosted zones the record table. The table is keyed by cluster and zone, so an open record editor never carries over to another zone. The breadcrumb label comes from the cached zone (`AppLayout`).
- **Hosted records**: add, edit and delete records of the zone's Admin record set; server-owned rows are read-only and show the owning server. A blank TTL means the zone default (on an edit the dialog sends the default, because the API reads 0 as "keep"). Zone-file import reads one file of at most 1 MiB, ignores a read that finishes after a newer selection, and shows the parsed, ignored and rejected counts.
- **Server > Settings > Networking**: the "Publish to DNS" switch writes `spec.networking.dns.publish` (on unless set to false); the DNS records card lists the server's observed records with state, reason and zone, and the handover note when a record already exists.

## Dependencies

**Runtime:**
- `react@19.3.1` — React library
- `react-dom@19.3.1` — DOM renderer
- `@tanstack/react-router@^1.172.1` — code-based routing (`router/tree.tsx`)
- `@tanstack/react-query@5.109.0` — data fetching, caching, invalidation
- `@tanstack/react-virtual@3.15.5` — virtualized lists for large tables
- `@heroui/react@3.2.9` — component library (Button, Card, Modal, Table, Tabs, etc.); underlies every atom in `web/src/components/ui/`
- `@heroui/styles` — HeroUI's semantic token / theme layer, mapped to Gameplane brand tokens (see `specs/done_014-heroui-web-rebuild/contracts/theme-tokens.md`)
- `clsx@2.1.1` — conditional classNames
- `tailwind-merge@3.7.3` — Tailwind class conflict resolution
- `tailwindcss@^4.3.3` — utility-first CSS framework
- `lucide-react@^1.96.0` — SVG icon library
- `@monaco-editor/react@^4.7.0` — code editor (lazy-loaded, file/config edit tabs)
- `@xterm/xterm@^6.0.0` — terminal emulator (Console tab)
- `@xterm/addon-fit@^0.11.0` — xterm fit-to-container addon
- `react-intl@^13.0.0` — message formatting (spec 019)

**Dev:**
- `typescript@^7.1.2` — strict type checking
- `vite@^8.4.6` — build + dev server
- `@vitejs/plugin-react@^6.4.0` — React JSX transform + fast refresh
- `vitest@^5.0.0` — unit test runner (Jest-like API, Vite-integrated)
- `@vitest/coverage-v8@^5.1.2` — V8 coverage reporter
- `@testing-library/react@16.3.3` — component test utilities
- `@testing-library/jest-dom@8.0.0` — DOM matchers
- `@testing-library/user-event@14.6.15` — user interaction simulation
- `msw@^3.0.13` — Mock Service Worker for request interception (e2e mock mode)
- `vitest-websocket-mock@0.8.0` — WebSocket mock for unit tests
- `@playwright/test@^1.66.1` — browser e2e testing (mock + live modes)
- `jsdom@^31.3.0` — DOM implementation for unit tests
- `eslint@10.17.0` and `@babel/eslint-parser` — lint JavaScript, TypeScript and TSX
- `eslint-plugin-react-hooks@7.1.1` — React Hooks and compiler diagnostics
- `oxlint` and `oxlint-tsgolint` — React rules and type-aware TypeScript linting
- `tailwindcss@^4.3.3` + `postcss@^8.5.35` + `autoprefixer@^10.7.1` — CSS processing
- `@tanstack/router-devtools@^1.167.7` — TanStack Router dev tools (optional, for debugging)

## Security considerations

- **Pre-auth privacy:** The login page and unauthenticated screens leak no internal state: no hostnames, cluster names, server counts, version strings, or user-enumeration signals. Errors are neutral ("invalid credentials" only) — see CLAUDE.md rule 3 and docs/security.md.
- Mutating requests include the double-submit CSRF token from `gameplane_csrf` in `X-Gameplane-CSRF`, including DELETE.
- **XSS surface:** User-controlled content rendered in the Monaco editor, xterm console, and log/event views is treated as untrusted. React's automatic escaping and avoiding `dangerouslySetInnerHTML` are the primary defenses.
- Keep secrets out of the bundle. Limit invitation receipts and one-time token reveals to the authorized dialog. Discard pending SFTP token reveals if the issuer loses either issue or view rights, even if the permission returns before delivery. Authentication uses session cookies.
- **Session handling:** Auth is cookie-based (credentials: include); the dashboard never stores tokens in localStorage and relies on secure, HttpOnly cookies set by the API.

## Testing & Coverage

**Framework:** Vitest 5 + Testing Library (React) + jsdom

**Test files:** Co-located with source (`src/**/*.test.tsx`, `src/**/*.test.ts`)

**Mock server:** MSW 3 in mock e2e mode (Playwright); real API in live e2e mode

**Coverage thresholds** (`vitest.config.ts`):
- Lines: 92%
- Functions: 76%
- Branches: 82%
- Statements: 92%

**Exclusions from coverage:**
- `src/main.tsx` — bootstrapping only
- `src/router/**` — route tree is configuration, not logic
- `src/**/*.d.ts` — type definitions
- `src/types.ts` — type mirrors only
- `src/test/**` — test infrastructure
- `src/styles/**` — CSS
- `src/lib/config.ts` — config types and the admin-config hooks (`useConfig`, `useUpdateConfigSection`, `useResetRoleMapping`)

**E2E testing:** Playwright in two modes (`npm run typecheck:e2e` type-checks the specs, pages and global setup):

1. **Mock mode** (`GAMEPLANE_E2E_TARGET=mock`, npm run test:e2e:mock)
   - Vite runs with `--mode mock`, loading `.env.mock` (sets `VITE_E2E_MOCK=true`)
   - Dashboard dynamically imports MSW browser worker at bootstrap
   - MSW intercepts every fetch; no cluster needed
   - Fast, deterministic, no side effects

2. **Live mode** (`GAMEPLANE_E2E_TARGET=live`, npm run test:e2e:live)
   - Tests run against a real Kubernetes cluster (gameplane-e2e, via kubectl port-forward)
   - globalSetup spawns port-forward, logs in as admin, saves session cookies
   - Tests inherit auth state from `.auth/storage.json`
   - Slower, flaky, full integration

**Execution:** Serial (workers: 1) because login state is shared across tests; retries: 0 local, 1 in CI.

## Remote server feature parity

Local and remote Mods, Modpacks and Capture screens use the resource target captured when the server was opened. Updating a mod ID list requires its current ETag. Capture controls verify the target returned by `GET /servers/{name}/capabilities`. An unavailable backend or lost permission withdraws affected controls, including an open Start dialog. When new captures are disabled, users with historical read access can still inspect existing rows and download authorized files. See [remote agent access](../docs/multicluster-agent-gateway.md#routing-and-identity) for routing and integration coverage.

## References

- **docs/architecture.md** — component overview, data flow, security boundaries, "operator is authoritative" rationale
- **docs/security.md** — auth model, RBAC, threat model, pod security, pre-auth privacy rule
- **docs/install.md** — Helm values, K8s prerequisites, OIDC setup (for deployment contexts)
- **CLAUDE.md rule 1** — Design-first: visual changes originate in design.fig, not code
- **CLAUDE.md rule 3** — Pre-auth privacy: login page must not leak internal metrics/hostnames/versions
- **CLAUDE.md rule 4** — Fix, don't silence: linter/type flags are fixed at source
- **CLAUDE.md rule 5** — TS strict; no unjustified `any`; no floating promises
- **design.fig** — Source of truth for all UI/layout (OpenPencil or Figma; read it through assets/design-export/, never as a file)
- **README.md** — Project pitch, quickstart, architecture overview
