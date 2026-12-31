import {
  Navigate, RootRoute, Route, Outlet, useNavigate, useSearch,
} from "@tanstack/react-router";
import { AppLayout } from "@/components/AppLayout";
import { RequirePermission } from "@/components/RequireRole";
import { canOpenAdminSettings, canOpenAudit, canOpenUsers } from "@/lib/auth";
import { LoginPage } from "@/routes/Login";
import { SharePage } from "@/routes/Share";
import { DashboardPage } from "@/routes/Dashboard";
import { ServersPage } from "@/routes/Servers";
import { ServerDetailPage } from "@/routes/ServerDetail";
import { ModulesPage } from "@/routes/Modules";
import { ClusterPage } from "@/routes/Cluster";
import { NodesPage } from "@/pages/Nodes";
import { ClusterDetailPage } from "@/pages/ClusterDetail";
import { ClustersPage } from "@/routes/Clusters";
import { UsersPage, type UsersLocation } from "@/routes/Users";
import { AdminSettingsPage } from "@/routes/AdminSettings";
import { ThemeSettingsPage } from "@/routes/ThemeSettings";
import { ThemeCatalogPage } from "@/routes/ThemeCatalog";
import { ThemeDetailPage } from "@/routes/ThemeDetail";
import { ThemeSourcesPage } from "@/routes/ThemeSources";
import { THEMES_MANAGE_PERM } from "@/lib/themePermissions";
import { ProfileSftpPage } from "@/routes/ProfileSftp";
import { McpTokensPage } from "@/routes/McpTokens";
import { CreateServerWizard } from "@/routes/CreateServer";
import { BackupsPage } from "@/routes/Backups";
import { AuditLogRoute } from "@/routes/ScopedAudit";
import { AdminLogsPage } from "@/routes/AdminLogs";
import { DnsZoneDetailPage } from "@/routes/DnsZoneDetail";
import { NotFoundPage } from "@/routes/NotFound";

const rootRoute = new RootRoute({ component: Outlet });

const loginRoute = new Route({
  getParentRoute: () => rootRoute,
  path: "/login",
  component: LoginPage,
  // /login?signed-out, with or without a value, keeps the page from
  // redirecting to the only SSO provider.
  validateSearch: (search: Record<string, unknown>): { "signed-out"?: true } => ({
    "signed-out": search["signed-out"] === undefined ? undefined : true,
  }),
});

const shareRoute = new Route({
  getParentRoute: () => rootRoute,
  path: "/share/$token",
  component: SharePage,
});

const appLayoutRoute = new Route({
  getParentRoute: () => rootRoute,
  id: "app-layout",
  component: AppLayout,
});

const dashboardRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/",
  component: DashboardPage,
  validateSearch: (search: Record<string, unknown>): { cluster?: string } => ({
    cluster: typeof search.cluster === "string" && search.cluster !== "" ? search.cluster : undefined,
  }),
});

const serversRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/servers",
  component: ServersPage,
  validateSearch: (search: Record<string, unknown>): { cluster?: string } => ({
    cluster: typeof search.cluster === "string" && search.cluster !== "" ? search.cluster : undefined,
  }),
});

const serverDetailRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/servers/$name",
  component: ServerDetailPage,
  validateSearch: (search: Record<string, unknown>): { ns?: string; cluster?: string; file?: string; access?: "members"; uid?: string; tab?: "events" | "scheduled-backups" } => {
    for (const key of ["cluster", "ns"] as const) {
      if (search[key] !== undefined && (typeof search[key] !== "string" || !search[key])) throw new Error(`Invalid server ${key}`);
    }
    const file = search.file;
    if (file !== undefined && (typeof file !== "string" || !file.startsWith("/") || file.split("/").some(part => part === "." || part === ".."))) throw new Error("Invalid file path");
    return { ns: search.ns as string | undefined, cluster: search.cluster as string | undefined, file: file as string | undefined, access: search.access === "members" ? "members" : undefined, uid: typeof search.uid === "string" ? search.uid : undefined, tab: search.tab === "events" || search.tab === "scheduled-backups" ? search.tab : undefined };
  },
});

const createServerRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/servers/new",
  component: CreateServerWizard,
  // Lets the Modules catalog "Deploy" link pre-select a template via
  // /servers/new?template=<name>.
  validateSearch: (search: Record<string, unknown>): { template?: string; cluster?: string; ns?: string } => {
    for (const key of ["cluster", "ns"] as const) {
      if (search[key] !== undefined && (typeof search[key] !== "string" || !search[key])) throw new Error(`Invalid placement ${key}`);
    }
    return { template: typeof search.template === "string" ? search.template : undefined, cluster: search.cluster as string | undefined, ns: search.ns as string | undefined };
  },
});

const modulesRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/modules",
  component: ModulesPage,
});

const clusterRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/cluster",
  component: ClusterPage,
});

const nodesRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/nodes",
  component: NodesPage,
  validateSearch: (search: Record<string, unknown>): { cluster?: string } => ({
    cluster: typeof search.cluster === "string" && search.cluster !== "" ? search.cluster : undefined,
  }),
});

const clusterDetailRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/clusters/$clusterId",
  component: ClusterDetailPage,
  validateSearch: (search: Record<string, unknown>): { tab?: "overview" | "nodes" | "configuration" | "access"; ns?: string } => {
    const ns = search.ns;
    if (ns !== undefined && (typeof ns !== "string" || !/^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/.test(ns))) {
      throw new Error("Invalid destination namespace");
    }
    return { tab: search.tab === "nodes" || search.tab === "configuration" || search.tab === "access" ? search.tab : "overview", ns };
  },
});

const clustersRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/clusters",
  component: ClustersPage,
});

const usersRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/users",
  validateSearch: (search: Record<string,unknown>): UsersLocation => {
    const tab = search.tab;
    if (tab === "template-roles") return {tab,
      cluster:typeof search.cluster === "string" && search.cluster ? search.cluster : undefined,
      template:typeof search.template === "string" && search.template ? search.template : undefined,
    };
    return tab === "roles" || tab === "service" || tab === "idp" || tab === "library" || tab === "blocks" ? {tab} : {};
  },
  component: RoutedUsersPage,
});

function RoutedUsersPage() {
  const location = useSearch({from:"/app-layout/users"});
  const navigate = useNavigate();
  return (
    <RequirePermission perm={canOpenUsers}>
      <UsersPage location={location} onNavigate={next => void navigate({to:"/users",search:next.tab === "users" ? {} : next})}/>
    </RequirePermission>
  );
}

const adminRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/admin",
  // Lets other pages deep-link a section via
  // /admin?section=<key>; AdminSettingsPage reads it on mount.
  validateSearch: (search: Record<string, unknown>): { section?: string } => ({
    section: typeof search.section === "string" ? search.section : undefined,
  }),
  component: () => (
    <RequirePermission perm={canOpenAdminSettings}>
      <AdminSettingsPage />
    </RequirePermission>
  ),
});

// User settings: a person's own settings, one page per entry of
// UserSettingsNav. /settings itself opens the first one.
const userSettingsRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings",
  component: () => <Navigate to="/settings/theme" replace />,
});

// Per-user theme preferences need no special permission (any authenticated
// user styles their own dashboard), so the route has no RequirePermission
// gate — same as /backups.
const themeSettingsRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings/theme",
  component: ThemeSettingsPage,
});

// Theme marketplace (spec 043). Catalog and detail are per-user (any signed-in
// user); theme sources are admin pages gated by themes:manage.
const themeCatalogRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings/theme/catalog",
  component: ThemeCatalogPage,
});

const themeDetailRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings/theme/catalog/$id",
  component: ThemeDetailPage,
});

const themeSourcesRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/admin/theme-sources",
  component: () => (
    <RequirePermission perm={THEMES_MANAGE_PERM}>
      <ThemeSourcesPage />
    </RequirePermission>
  ),
});

// The address of the theme sources page before 0.7.2.
const oldThemeSourcesRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings/theme-sources",
  component: () => <Navigate to="/admin/theme-sources" replace />,
});

// Personal SFTP credentials (spec 040): every signed-in user manages their own
// keys and password, so no RequirePermission gate, same as /settings/theme.
const profileSftpRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings/sftp",
  component: ProfileSftpPage,
});

// Personal MCP tokens (spec 037): every signed-in user manages their own
// tokens, so like Theme the route has no RequirePermission gate.
const mcpTokensRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/settings/mcp-tokens",
  component: McpTokensPage,
});

const auditLogRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/admin/audit",
  component: () => (
    <RequirePermission perm={canOpenAudit}>
      <AuditLogRoute />
    </RequirePermission>
  ),
});

// The API guards /admin/system-logs with the admin wildcard permission
// ("*"), so the page gates on the same — not a narrower named permission.
const adminLogsRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/admin/logs",
  component: () => (
    <RequirePermission perm="*">
      <AdminLogsPage />
    </RequirePermission>
  ),
});

// DNS zones (spec 046). The list is the "DNS zones" section of /admin; this
// path only exists so the breadcrumb above a zone leads back to it.
const dnsZonesRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/admin/dns-zones",
  component: () => <Navigate to="/admin" search={{ section: "dnsZones" }} replace />,
});

// The cluster query selects the workload. DNS administration itself requires
// the primary panel administrator, even for a single workload.
function DnsZoneDetailGate() {
  return (
    <RequirePermission perm="*">
      <DnsZoneDetailPage />
    </RequirePermission>
  );
}

const dnsZoneDetailRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/admin/dns-zones/$name",
  validateSearch: (search: Record<string, unknown>): { cluster?: string } => ({
    cluster: typeof search.cluster === "string" && search.cluster !== "" ? search.cluster : undefined,
  }),
  component: DnsZoneDetailGate,
});

const backupsRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "/backups",
  component: BackupsPage,
  validateSearch: (search: Record<string, unknown>): { cluster?: string; tab?: string } => ({
    cluster: typeof search.cluster === "string" && search.cluster !== "" ? search.cluster : undefined,
    tab: typeof search.tab === "string" ? search.tab : undefined,
  }),
});

// Catch-all: any URL no other route claims renders the 404 page inside the
// authenticated shell. AppLayout owns the auth guard (401 -> /login), and
// /login and /share/$token are siblings that match first, so neither ever
// gets the shell.
const notFoundRoute = new Route({
  getParentRoute: () => appLayoutRoute,
  path: "$",
  component: NotFoundPage,
});

export const routeTree = rootRoute.addChildren([
  loginRoute,
  shareRoute,
  appLayoutRoute.addChildren([
    dashboardRoute,
    createServerRoute,
    serversRoute,
    serverDetailRoute,
    modulesRoute,
    clusterRoute,
    nodesRoute,
    clustersRoute,
    clusterDetailRoute,
    usersRoute,
    adminRoute,
    userSettingsRoute,
    themeSettingsRoute,
    themeCatalogRoute,
    themeDetailRoute,
    themeSourcesRoute,
    oldThemeSourcesRoute,
    profileSftpRoute,
    mcpTokensRoute,
    auditLogRoute,
    adminLogsRoute,
    dnsZonesRoute,
    dnsZoneDetailRoute,
    backupsRoute,
    notFoundRoute,
  ]),
]);
