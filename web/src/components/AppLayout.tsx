import { Outlet, useLocation, useMatches, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  Archive,
  LayoutDashboard,
  Network,
  Package,
  ScrollText,
  Server,
  Settings,
  Terminal,
  Users,
} from "lucide-react";
import { APIError } from "@/lib/api";
import { Clusters, Auth } from "@/lib/endpoints";
import { canRegisterCluster, registrationUIDFor } from "@/lib/registration";
import { THEMES_MANAGE_PERM } from "@/lib/themePermissions";
import { useMe, auditScopes, can, canOpenAdminSettings, canOpenAudit, canOpenModules, canOpenUsers, canUseConfigSection } from "@/lib/auth";
import { useInstallation } from "@/lib/useInstallation";
import type { User } from "@/types";
import { useEffect, useState } from "react";
import { AppShell } from "@/components/ui/AppShell";
import { Sidebar, type SidebarNavGroup } from "@/components/ui/Sidebar";
import { TopBar } from "@/components/ui/TopBar";
import { Breadcrumbs, buildCrumbs } from "@/components/ui/Breadcrumbs";
import { dnsZoneQuery } from "@/components/dns/model";
import { GlobalSearch } from "@/components/ui/GlobalSearch";
import { NotificationsPanel } from "@/components/ui/NotificationsPanel";
import { AppLoadingSkeleton } from "@/components/ui/AppLoadingSkeleton";
import { IdentityUnavailable } from "@/components/RequireRole";
import type { AppearanceMode } from "@/components/ui/AppearanceToggle";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import {
  applyThemePreferences,
  DEFAULT_THEME_PREFERENCES,
  isSafeModeActive,
  markSafeModeActiveInMemory,
  readThemePreferences,
  SAFE_MODE_SESSION_KEY,
  unmountCustomCssOverlay,
  useThemePreferences,
} from "@/lib/useThemePreferences";
import { exitThemePreview } from "@/lib/useThemePreview";
import { SafeModeBanner } from "@/components/ui/SafeModeBanner";
import { ThemePreviewBanner } from "@/components/ThemePreviewBanner";
import { TelemetryNotice } from "@/components/ui/TelemetryNotice";
import { useOptionalIntl } from "@/lib/i18n/format";
import { appURL } from "@/lib/appURL";

// The localStorage key the theme boot script in index.html reads before
// React mounts — must stay in sync (see index.html and theme-tokens.md).
// The prefs cache (gameplane-theme-prefs, owned by useThemePreferences) is
// authoritative once it exists; this legacy key (light/dark/system only)
// remains for backwards compatibility.
// Note: HeroUI's own `useTheme()` hook hardcodes a different key
// ("heroui-theme"), which would silently diverge from the boot script, so
// theme state is owned here rather than via that hook (deviation from the
// contract's preferred approach, flagged for the maintainer).
const THEME_STORAGE_KEY = "gameplane-theme";

function readStoredTheme(): AppearanceMode {
  try {
    const saved = localStorage.getItem(THEME_STORAGE_KEY);
    if (saved === "light" || saved === "dark" || saved === "system") return saved;
  } catch {
    // localStorage unavailable — fall back to system default.
  }
  return "system";
}

function useAppearance(
  me: User | undefined,
): [AppearanceMode, (mode: AppearanceMode) => void, boolean] {
  const { preferences, updatePreferences } = useThemePreferences(me);
  const [legacyTheme, setLegacyTheme] = useState<AppearanceMode>(readStoredTheme);

  const theme: AppearanceMode = preferences?.appearanceMode ?? legacyTheme;
  // D4: the sidebar footer toggle is meaningless (and disabled) while a
  // custom-colors theme is active — light/dark follows the surface color.
  const isCustomColorsActive =
    preferences?.themeType === "custom_colors" && !!preferences.customColors;

  const setTheme = (mode: AppearanceMode) => {
    setLegacyTheme(mode);
    try {
      localStorage.setItem(THEME_STORAGE_KEY, mode);
    } catch {
      // localStorage unavailable — theme still applies for this session.
    }
    if (preferences) {
      // Persist through the preferences pipeline (optimistic DOM apply +
      // PUT) so the choice syncs across devices; the hook also owns the
      // system-mode media-query subscription.
      updatePreferences({ appearanceMode: mode });
    } else {
      applyThemePreferences({ ...DEFAULT_THEME_PREFERENCES, appearanceMode: mode });
    }
  };

  return [theme, setTheme, isCustomColorsActive];
}

function AccessResetNotice({account}: {account:number}) {
  const intl = useOptionalIntl();
  const key = "gameplane-access-notice:" + account;
  const [dismissed,setDismissed] = useState(() => {
    try { return window.sessionStorage.getItem(key) === "dismissed"; }
    catch { return false; }
  });
  if (dismissed) return null;
  return <div role="note" className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-4 py-3 text-sm text-muted sm:px-6">
    <span>{intl.formatMessage({
      id:"web.components.app_layout.access_reset_notice",
      defaultMessage:"Your access changed during the upgrade. Contact a panel administrator if you need access restored.",
      description:"Generic upgrade notice for an affected account without identifying other people or hidden resources",
    })}</span>
    <button type="button" className="font-medium text-accent hover:underline" onClick={() => {
      setDismissed(true);
      try { window.sessionStorage.setItem(key,"dismissed"); }
      catch { /* Dismiss for the mounted session when storage is unavailable. */ }
    }}>{intl.formatMessage({
      id:"web.components.app_layout.dismiss_access_reset",defaultMessage:"Dismiss",description:"Hide the access-change notice for this account in the current tab",
    })}</button>
  </div>;
}

export function AppLayout() {
  const intl = useOptionalIntl();
  const { data: me, error, isLoading, refetch } = useMe(10_000);
  const installation = useInstallation();
  const registryQuery = useQuery({ queryKey: ["clusters"], queryFn: () => Clusters.list(), refetchInterval: 30_000 });
  const registry = registryQuery.isError ? undefined : registryQuery.data;
  const canViewInventory = registry?.items.some((item) => item.canViewInventory === true || !!registrationUIDFor(me, item, "cluster:joinNode")) === true;
  const canManageInfrastructure = canRegisterCluster(me, registry?.canRegister) || (registry?.items.length ?? 0) > 0;
  const { pathname, search } = useLocation();
  // DNS zone detail (/admin/dns-zones/<object>): the leaf crumb is the zone's
  // domain (design 440032010-9551), not the object name in the URL. The page
  // fetches the zone; this observer only reads the same cache entry.
  const dnsZoneName = /^\/admin\/dns-zones\/([^/]+)\/?$/.exec(pathname)?.[1] ?? "";
  const dnsZoneCluster = typeof search?.cluster === "string" && search.cluster !== "" ? search.cluster : "local";
  const dnsAccess = !error && can(me, "*");
  const zone = useQuery({ ...dnsZoneQuery(dnsAccess ? dnsZoneName : "", dnsZoneCluster), enabled: false });
  const dnsZone = dnsAccess && zone.isSuccess ? zone.data : undefined;
  const matches = useMatches();
  const navigate = useNavigate();
  const [theme, setTheme, isCustomColorsActive] = useAppearance(me);
  // Below `lg`, the fixed sidebar becomes an off-canvas drawer toggled by
  // the TopBar's hamburger button. Desktop (`lg`+) keeps the always-on
  // sidebar and never mounts the drawer.
  const [drawerOpen, setDrawerOpen] = useState(false);
  // Safe mode (FR-009, contracts/theme-ui.md §4): ?safe-mode=1 in the URL,
  // the Ctrl+Shift+Alt+T shortcut, or the sessionStorage flag planted by the
  // safe-mode login link. Suspends only the custom CSS overlay.
  const [safeMode, setSafeMode] = useState(() => isSafeModeActive());
  const [safeModeBannerDismissed, setSafeModeBannerDismissed] = useState(false);
  const showSkeleton = useDelayedLoading(isLoading);

  useEffect(() => {
    if (error instanceof APIError && error.status === 401) {
      location.assign(appURL("/login"));
    }
  }, [error]);

  // The keyboard safe-mode entry point: plant the same sessionStorage flag
  // as the login-page link so safe mode (and the banner) survive reloads,
  // then activate it for the current view.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (!e.ctrlKey || !e.shiftKey || !e.altKey || e.repeat) return;
      if (e.key.toLowerCase() !== "t") return;
      try {
        window.sessionStorage.setItem(SAFE_MODE_SESSION_KEY, "1");
      } catch {
        // sessionStorage blocked: keep safe mode in memory for this page load,
        // so the theme renderer and the preview guard see it too.
        markSafeModeActiveInMemory();
      }
      setSafeMode(true);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  // Safe mode ends any theme preview, re-applies the saved preferences (an
  // installed theme then renders Modern Pink) and unmounts the custom CSS
  // overlay: unmountCustomCssOverlay flips data-custom-css="off" and removes
  // the mounted <style> element. Stored preferences, the stored stylesheet
  // and localStorage are never deleted.
  useEffect(() => {
    if (!safeMode) return;
    exitThemePreview();
    applyThemePreferences(readThemePreferences());
    unmountCustomCssOverlay();
  }, [safeMode]);

  // The custom CSS overlay is authenticated-only surface: unmount it when
  // the layout unmounts (navigation to /login or /share/:token) as well as
  // on logout. The stored stylesheet itself is never deleted.
  useEffect(() => () => unmountCustomCssOverlay(), []);

  if (isLoading || showSkeleton || (error instanceof APIError && error.status === 401)) return <AppLoadingSkeleton />;
  if (!me || (error instanceof APIError && error.status === 403))
    return <IdentityUnavailable error={error} onRetry={() => void refetch()} />;

  const onLogout = async () => {
    unmountCustomCssOverlay();
    await Auth.logout().catch(() => {});
    location.assign(appURL("/login?signed-out"));
  };

  // Sidebar is deliberately router-free (its tests mock the router module),
  // so the footer's customize-theme button reports through this callback.
  const openThemeSettings = () => {
    void navigate({ to: "/settings/theme" });
  };

  const openTelemetrySettings = () => {
    void navigate({ to: "/admin", search: { section: "telemetry" } });
  };

  const navItems: SidebarNavGroup[] = [
    {
      label: intl.formatMessage({ id: "web.components.app_layout.general", defaultMessage: "General", description: "Sidebar: heading of the general navigation group" }),
      items: [
        { to: "/", label: intl.formatMessage({ id: "web.components.app_layout.dashboard", defaultMessage: "Dashboard", description: "Sidebar: navigation link to the dashboard" }), icon: LayoutDashboard },
        { to: "/servers", label: intl.formatMessage({ id: "web.components.app_layout.servers", defaultMessage: "Servers", description: "Sidebar: navigation link to the servers list" }), icon: Server },
        ...(canOpenModules(me, installation.data?.standalone === false ? "local" : undefined)
          ? [{ to: "/modules", label: intl.formatMessage({ id: "web.components.app_layout.modules", defaultMessage: "Modules", description: "Sidebar: navigation link to modules" }), icon: Package }]
          : []),
        { to: "/backups", label: intl.formatMessage({ id: "web.components.app_layout.backups", defaultMessage: "Backups", description: "Sidebar: navigation link to backups" }), icon: Archive },
      ],
    },
    {
      label: intl.formatMessage({ id: "web.components.app_layout.admin", defaultMessage: "Admin", description: "Sidebar: heading of the admin navigation group" }),
      items: [
        ...(canManageInfrastructure ? [{ to: "/clusters", label: intl.formatMessage({ id: "web.components.app_layout.clusters", defaultMessage: "Clusters", description: "Sidebar: navigation link to the clusters page" }), icon: Network }] : []),
        ...(canViewInventory
          ? [{ to: "/nodes", label: intl.formatMessage({ id: "web.components.app_layout.nodes", defaultMessage: "Nodes", description: "Sidebar: navigation link to nodes across all authorized clusters" }), icon: Server }]
          : []),
        ...(canOpenUsers(me)
          ? [{ to: "/users", label: intl.formatMessage({ id: "web.components.app_layout.users_rbac", defaultMessage: "Users & RBAC", description: "Sidebar: navigation link to users and roles" }), icon: Users }]
          : []),
        ...(canOpenAudit(me)
          ? [{ to: "/admin/audit", label: intl.formatMessage({ id: "web.components.app_layout.audit_log", defaultMessage: "Audit log", description: "Sidebar: navigation link to the audit log" }), icon: ScrollText }]
          : []),
        // System logs match the API's /admin/system-logs guard: the admin
        // wildcard permission, not a narrower named one.
        ...(can(me, "*")
          ? [{ to: "/admin/logs", label: intl.formatMessage({ id: "web.components.app_layout.system_logs", defaultMessage: "System logs", description: "Sidebar: navigation link to system logs" }), icon: Terminal }]
          : []),
        // Someone who may only manage theme sources has no other panel setting.
        ...(canOpenAdminSettings(me) || can(me, THEMES_MANAGE_PERM)
          ? [{ to: canOpenAdminSettings(me) ? "/admin" : "/admin/theme-sources", label: intl.formatMessage({ id: "web.components.app_layout.settings", defaultMessage: "Settings", description: "Sidebar: navigation link to the panel settings, in the Admin group" }), icon: Settings }]
          : []),
      ],
    },
  ];

  // The splat route under this layout (see router/tree.tsx) is the 404 page;
  // its crumb is fixed instead of echoing the unknown URL segments.
  const onNotFound = matches.some((m) => m.routeId.endsWith("$"));
  const crumbLabels = dnsZoneName && dnsZone ? { [`/admin/dns-zones/${dnsZoneName}`]: dnsZone.zone } : undefined;
  const crumbs = onNotFound
    ? [{ label: "gameplane", to: "/" }, { label: intl.formatMessage({ id: "web.components.app_layout.page_not_found", defaultMessage: "Page not found", description: "Breadcrumb for the 404 page" }) }]
    : buildCrumbs(pathname, intl, search?.tab, crumbLabels).filter((item, i, path) =>
        i === path.length - 1 || item.to !== "/admin" || canOpenAdminSettings(me));
  // Extract the last breadcrumb label as the mobile title
  const mobileTitle = crumbs.length > 0 ? crumbs[crumbs.length - 1].label : "";
  const scopedAudit = /^\/admin\/audit\/?$/.test(pathname) && auditScopes(me).length > 0;
  const centralManagement = !scopedAudit && ["/users", "/admin", "/settings", ...(installation.data?.standalone === false ? ["/modules"] : [])].some(
    (prefix) => pathname === prefix || pathname.startsWith(prefix + "/"),
  );

  return (
    <>
      {/* Theme preview banner (spec 043): shown only while a theme is previewed. */}
      <ThemePreviewBanner />
      {/* Safe-mode banner: sticky at the top of the viewport so it stays
          reachable while recovering from broken custom CSS. Dismiss only
          hides it — safe mode remains active for the session. */}
      {safeMode && !safeModeBannerDismissed && (
        <div className="sticky top-0 z-50">
          <SafeModeBanner
            onOpenSettings={openThemeSettings}
            onDismiss={() => setSafeModeBannerDismissed(true)}
          />
        </div>
      )}
      <AppShell
        sidebar={
          <Sidebar
            navItems={navItems}
            instanceName={installation.data?.instanceName}
            clusterName={centralManagement ? intl.formatMessage({ id: "web.components.app_layout.central_management", defaultMessage: "Central management", description: "Sidebar: cluster name shown on central-management pages" }) : "Gameplane"}
            user={me}
            variant="fixed"
            onLogout={onLogout}
            theme={theme}
            onThemeChange={setTheme}
            onCustomizeTheme={openThemeSettings}
            isCustomColorsActive={isCustomColorsActive}
          />
        }
        topBar={
          <TopBar
            breadcrumbs={<Breadcrumbs items={crumbs} />}
            clusterSelector={null}
            search={<GlobalSearch />}
            notifications={<NotificationsPanel enabled={installation.data?.localCluster === true} />}
            mobileTitle={mobileTitle}
            user={me}
            onMenuClick={() => setDrawerOpen(true)}
          />
        }
      >
        {/* The notice changes consent, which requires the telemetry section's read and manage duties. */}
        {canUseConfigSection(me, "telemetry", "manage") &&
          <TelemetryNotice key={me.id} accountId={me.id} onOpenSettings={openTelemetrySettings} />}
        {me.accessResetNotice && <AccessResetNotice key={me.id} account={me.id} />}
        {centralManagement && (
          <div role="note" className="border-b border-border bg-surface px-4 py-3 text-sm text-muted sm:px-6">
            <strong className="font-medium text-foreground">{intl.formatMessage({ id: "web.components.app_layout.central_management_lead", defaultMessage: "Central management.", description: "Bold lead-in of the central-management note shown above page content" })}</strong> {intl.formatMessage({ id: "web.components.app_layout.this_catalog_account_or_installation", defaultMessage: "This catalog, account or installation setting belongs to the central Gameplane installation. Server actions use each server’s cluster.", description: "App layout: note shown when central management applies; catalog, account or installation settings belong to the central installation, while server actions use each server's cluster" })}</div>
        )}
        <Outlet />
      </AppShell>

      {/* Mobile off-canvas drawer — rendered outside AppShell so it never
          nests inside the <main> landmark; HeroUI's Drawer portals its
          content regardless, but keeping it a sibling here avoids
          confusing the accessibility tree in source order too. */}
      <Sidebar
        navItems={navItems}
        instanceName={installation.data?.instanceName}
        clusterName={centralManagement ? intl.formatMessage({ id: "web.components.app_layout.central_management", defaultMessage: "Central management", description: "Sidebar: cluster name shown on central-management pages" }) : "Gameplane"}
        user={me}
        variant="drawer"
        isOpen={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        onNavigate={() => setDrawerOpen(false)}
        onLogout={onLogout}
        theme={theme}
        onThemeChange={setTheme}
        onCustomizeTheme={openThemeSettings}
        isCustomColorsActive={isCustomColorsActive}
      />
    </>
  );
}
