import type { JSX } from "react";
import { Breadcrumbs as HeroBreadcrumbs } from "@heroui/react";
import { ChevronRight } from "lucide-react";
import { defineMessages, type IntlShape } from "react-intl";
import { englishIntl, useOptionalIntl } from "@/lib/i18n/format";

export interface Crumb {
  label: string;
  to?: string;
}

// Crumb labels for route parts. Route parts themselves are URL segments and
// are never translated; only the label shown for a known part is.
const routeLabelMessages = defineMessages({
  servers: { id: "web.components.ui.breadcrumbs.servers", defaultMessage: "Servers", description: "Breadcrumb: label for the servers list crumb" },
  modules: { id: "web.components.ui.breadcrumbs.modules", defaultMessage: "Modules", description: "Breadcrumb: label for the modules crumb" },
  cluster: { id: "web.components.ui.breadcrumbs.cluster", defaultMessage: "Cluster", description: "Breadcrumb: label for the cluster crumb" },
  clusters: { id: "web.components.ui.breadcrumbs.clusters", defaultMessage: "Clusters", description: "Breadcrumb: label for the clusters crumb" },
  nodes: { id: "web.components.ui.breadcrumbs.nodes", defaultMessage: "Nodes", description: "Breadcrumb: label for the node inventory crumb" },
  users: { id: "web.components.ui.breadcrumbs.users_rbac", defaultMessage: "Users & RBAC", description: "Breadcrumb: label for the users and roles crumb" },
  admin: { id: "web.components.ui.breadcrumbs.settings", defaultMessage: "Panel settings", description: "Breadcrumb: label for the panel settings crumb, the settings of the whole installation" },
  audit: { id: "web.components.ui.breadcrumbs.audit_log", defaultMessage: "Audit log", description: "Breadcrumb: label for the audit log crumb" },
  "dns-zones": { id: "web.components.ui.breadcrumbs.dns_zones", defaultMessage: "DNS zones", description: "Breadcrumb: label for the DNS zones crumb above a zone's detail page" },
  logs: { id: "web.components.ui.breadcrumbs.system_logs", defaultMessage: "System logs", description: "Breadcrumb: label for the system logs crumb" },
  backups: { id: "web.components.ui.breadcrumbs.backups", defaultMessage: "Backups", description: "Breadcrumb: label for the backups crumb" },
  new: { id: "web.components.ui.breadcrumbs.new", defaultMessage: "New", description: "Breadcrumb: label for the create-new crumb" },
});

// Labels below /settings (a person's own settings) and for the theme sources
// page. Kept apart from routeLabelMessages, where a server named "theme" would
// pick them up.
const settingsLabelMessages = defineMessages({
  settings: { id: "web.components.ui.breadcrumbs.user_settings", defaultMessage: "User settings", description: "Breadcrumb: label for the crumb of a person's own settings (theme, MCP tokens, SFTP)" },
  theme: { id: "web.components.ui.settings_nav.theme", defaultMessage: "Theme", description: "Settings nav: label of the Theme settings page" },
  catalog: { id: "web.components.ui.breadcrumbs.theme_catalog", defaultMessage: "Catalog", description: "Breadcrumb: label for the theme catalog crumb" },
  themeSources: { id: "web.components.ui.settings_nav.theme_sources", defaultMessage: "Theme sources", description: "Settings nav: label of the Theme sources settings page (admins with themes:manage)" },
});

const dashboardLeafMessage = defineMessages({
  dashboard: { id: "web.components.ui.breadcrumbs.dashboard", defaultMessage: "Dashboard", description: "Breadcrumb: label of the leaf crumb on the root (dashboard) page" },
}).dashboard;

const clusterTabMessages = defineMessages({
  overview: { id: "web.cluster_detail.overview", defaultMessage: "Overview", description: "Cluster detail overview tab" },
  nodes: { id: "web.cluster_detail.nodes", defaultMessage: "Nodes", description: "Cluster detail nodes tab" },
  configuration: { id: "web.cluster_detail.configuration", defaultMessage: "Configuration", description: "Cluster detail configuration tab" },
  access: { id: "web.access.role_permissions", defaultMessage: "Roles & Permissions", description: "Cluster access administration tab" },
});

function routeLabel(intl: IntlShape, part: string): string {
  return Object.prototype.hasOwnProperty.call(routeLabelMessages, part)
    ? intl.formatMessage(routeLabelMessages[part as keyof typeof routeLabelMessages])
    : part;
}

// The label of the part at depth i (0 = first), for the settings pages.
function settingsLabel(intl: IntlShape, parts: string[], i: number): string | undefined {
  if (parts[0] === "admin" && i === 1 && parts[i] === "theme-sources") return intl.formatMessage(settingsLabelMessages.themeSources);
  if (parts[0] !== "settings") return undefined;
  // A page directly under /settings shows one "User settings" crumb, like /admin.
  if (i === 0 || parts.length === 2) return intl.formatMessage(settingsLabelMessages.settings);
  if (i === 1 && parts[i] === "theme") return intl.formatMessage(settingsLabelMessages.theme);
  if (i === 2 && parts[i] === "catalog") return intl.formatMessage(settingsLabelMessages.catalog);
  return undefined;
}

/**
 * Builds breadcrumb items from the current pathname.
 * Maps route parts to human-readable labels per the label map,
 * with "gameplane" as the home link and "Dashboard" as the leaf
 * when on the root path. Pass the app's intl to translate the labels;
 * without it the English labels are returned. `labels` maps a path to the
 * label its page supplies (a DNS zone's domain instead of its object name).
 */
export function buildCrumbs(
  pathname: string,
  intl: IntlShape = englishIntl,
  clusterTab?: string,
  labels?: Readonly<Record<string, string>>,
): Crumb[] {
  const crumbs: Crumb[] = [{ label: "gameplane", to: "/" }];
  const parts = pathname.split("/").filter(Boolean);
  let acc = "";
  for (const [i, p] of parts.entries()) {
    acc += "/" + p;
    // Server detail pages ("/servers/:name/...") drop the "Servers" ancestor
    // crumb per design (dPP50, F9pUrx) — the list page itself still shows it.
    if (p === "servers" && parts.length > 1) continue;
    if (i === 0 && p === "settings" && parts.length === 2) continue;
    const label = settingsLabel(intl, parts, i) ?? routeLabel(intl, p);
    crumbs.push({ label: labels?.[acc] ?? label, to: acc });
  }
  if (parts.length === 0) crumbs.push({ label: intl.formatMessage(dashboardLeafMessage) });
  if (parts[0] === "clusters" && parts.length === 2) {
    const tab = clusterTab === "nodes" || clusterTab === "configuration" || clusterTab === "access" ? clusterTab : "overview";
    crumbs.push({ label: intl.formatMessage(clusterTabMessages[tab]) });
  }
  return crumbs;
}

/**
 * Route-hierarchy breadcrumb component.
 * Renders the provided crumbs array as navigable links (except the last item,
 * which is marked as the current page via aria-current).
 * Uses HeroUI Breadcrumbs with ChevronRight separator.
 */
export function Breadcrumbs({ items }: { items: Crumb[] }): JSX.Element {
  const intl = useOptionalIntl();
  return (
    <nav aria-label={intl.formatMessage({ id: "web.components.ui.breadcrumbs.breadcrumb", defaultMessage: "Breadcrumb", description: "Breadcrumbs: screen-reader name of the navigation area holding the breadcrumb trail; not visible on screen" })}>
      <HeroBreadcrumbs separator={<ChevronRight className="h-3.5 w-3.5 text-muted" />}>
        {items.map((crumb, index) => {
          const isLast = index === items.length - 1;
          return (
            <HeroBreadcrumbs.Item
              key={crumb.to ?? crumb.label}
              href={crumb.to && !isLast ? crumb.to : undefined}
              className={isLast ? "text-sm text-foreground" : "text-sm text-muted hover:text-foreground"}
              style={isLast ? { color: "var(--foreground)" } : undefined}
            >
              {crumb.label}
            </HeroBreadcrumbs.Item>
          );
        })}
      </HeroBreadcrumbs>
    </nav>
  );
}
