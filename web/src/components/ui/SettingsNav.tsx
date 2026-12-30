import type { ComponentType } from "react";
import { Link } from "@tanstack/react-router";
import {
  Bell,
  Boxes,
  Cog,
  Globe,
  Info,
  Key,
  Link as LinkIcon,
  Package,
  Palette,
  Layers,
  RefreshCcw,
  ShieldCheck,
  Activity,
  SquareTerminal,
} from "lucide-react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";

// SettingsNav is the settings sub-navigation shared by the admin settings
// page (/admin) and the per-user pages (/settings/theme, /settings/mcp-tokens
// and /settings/sftp). It has two labelled groups, per the
// Screen/Settings — SFTP design (assets/design-export 1006926387-249):
// "Account" (Theme, MCP tokens, SFTP; every signed-in user) and "Server" (the admin
// sections; only when showAdminSections). "DNS zones" sits after "Mod
// registries", per Screen/Admin Settings — DNS zones (assets/design-export
// 440032010-1877), and "Add-ons" after "Telemetry", per Screen/Admin
// Settings — Add-ons (757114568-523). Admin settings sections are
// in-page state (not routes), so ordinary entries report their key through
// onSelect; the Account entries are real routes and render as router Links.

export type SettingsNavKey =
  | "general"
  | "theme"
  | "mcp"
  | "sftp"
  | "auth"
  | "modules"
  | "themeSources"
  | "modRegistries"
  | "dnsZones"
  | "notifications"
  | "telemetry"
  | "addons"
  | "updates"
  | "about";

// Section keys handled by the admin settings page itself (every key except
// the routed entries "theme", "mcp", "sftp" and "themeSources").
export type SettingsSectionKey = Exclude<SettingsNavKey, "theme" | "mcp" | "sftp" | "themeSources">;

// Account and theme-source entries navigate to their own page instead of an admin section.
type RoutedKey = "theme" | "mcp" | "sftp" | "themeSources";
const routeByKey: Record<RoutedKey, string> = {
  theme: "/settings/theme",
  mcp: "/settings/mcp-tokens",
  sftp: "/settings/sftp",
  themeSources: "/settings/theme-sources",
};
const isRouted = (key: SettingsNavKey): key is RoutedKey =>
  key === "theme" || key === "mcp" || key === "sftp" || key === "themeSources";

const navMessages = defineMessages({
  general: { id: "web.components.ui.settings_nav.general", defaultMessage: "General", description: "Settings nav: label of the General settings section" },
  account: { id: "web.components.ui.settings_nav.account", defaultMessage: "Account", description: "Settings nav: heading of the group of per-user settings (Theme, MCP tokens, SFTP); shown in uppercase" },
  server: { id: "web.components.ui.settings_nav.server", defaultMessage: "Server", description: "Settings nav: heading of the group of admin server settings; shown in uppercase" },
  theme: { id: "web.components.ui.settings_nav.theme", defaultMessage: "Theme", description: "Settings nav: label of the Theme settings page" },
  mcp: { id: "web.components.ui.settings_nav.mcp_tokens", defaultMessage: "MCP tokens", description: "Settings nav: label of the MCP tokens settings page" },
  sftp: { id: "web.components.ui.settings_nav.sftp", defaultMessage: "SFTP", description: "Settings nav: label of the personal SFTP access page; a protocol name, keep it as is" },
  auth: { id: "web.components.ui.settings_nav.authentication", defaultMessage: "Authentication", description: "Settings nav: label of the Authentication settings section" },
  modules: { id: "web.components.ui.settings_nav.module_sources", defaultMessage: "Module sources", description: "Settings nav: label of the Module sources settings section" },
  themeSources: { id: "web.components.ui.settings_nav.theme_sources", defaultMessage: "Theme sources", description: "Settings nav: label of the Theme sources settings page (admins with themes:manage)" },
  modRegistries: { id: "web.components.ui.settings_nav.mod_registries", defaultMessage: "Mod registries", description: "Settings nav: label of the Mod registries settings section" },
  dnsZones: { id: "web.components.ui.settings_nav.dns_zones", defaultMessage: "DNS zones", description: "Settings nav: label of the DNS zones settings section (administrators)" },
  notifications: { id: "web.components.ui.settings_nav.notifications", defaultMessage: "Notifications", description: "Settings nav: label of the Notifications settings section" },
  telemetry: { id: "web.components.ui.settings_nav.telemetry", defaultMessage: "Telemetry", description: "Settings nav: label of the Telemetry settings section" },
  addons: { id: "web.components.ui.settings_nav.addons", defaultMessage: "Add-ons", description: "Settings nav: label of the Add-ons settings section (administrators), the optional parts of Gameplane" },
  updates: { id: "web.components.ui.settings_nav.updates", defaultMessage: "Updates", description: "Settings nav: label of the Updates settings section" },
  about: { id: "web.components.ui.settings_nav.about", defaultMessage: "About", description: "Settings nav: label of the About settings section" },
});

type NavItem = { key: SettingsNavKey; label: MessageDescriptor; icon: ComponentType<{ className?: string }> };

const accountItems: NavItem[] = [
  { key: "theme", label: navMessages.theme, icon: Palette },
  { key: "mcp",   label: navMessages.mcp,   icon: LinkIcon },
  { key: "sftp",  label: navMessages.sftp,  icon: SquareTerminal },
];

const serverItems: NavItem[] = [
  { key: "general",       label: navMessages.general,       icon: Cog },
  { key: "auth",          label: navMessages.auth,          icon: ShieldCheck },
  { key: "modules",       label: navMessages.modules,       icon: Boxes },
  { key: "themeSources",  label: navMessages.themeSources,  icon: Layers },
  { key: "modRegistries", label: navMessages.modRegistries, icon: Key },
  { key: "dnsZones",      label: navMessages.dnsZones,      icon: Globe },
  { key: "notifications", label: navMessages.notifications, icon: Bell },
  { key: "telemetry",     label: navMessages.telemetry,     icon: Activity },
  { key: "addons",        label: navMessages.addons,        icon: Package },
  { key: "updates",       label: navMessages.updates,       icon: RefreshCcw },
  { key: "about",         label: navMessages.about,         icon: Info },
];

const itemClass = (active: boolean) =>
  cn(
    "flex w-full items-center gap-2 rounded-md px-3 py-2 text-sm transition-colors",
    "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-primary",
    active ? "bg-surface text-accent-soft-foreground" : "text-muted hover:bg-surface/60 hover:text-fg",
  );

export function SettingsNav({
  active,
  onSelect,
  showAdminSections,
  showModuleSources = false,
  showThemeSources = false,
  showDnsZones = true,
  showAddons = false,
}: {
  active?: SettingsNavKey;
  onSelect: (key: SettingsSectionKey) => void;
  /** false hides the Server group (it needs config:manage), leaving only the Account group. */
  showAdminSections: boolean;
  /** The workload source view is independent of panel configuration. */
  showModuleSources?: boolean;
  /** true (themes:manage) lists the Theme sources entry in the Server group, with or without showAdminSections. */
  showThemeSources?: boolean;
  /** false hides DNS zones, which needs the admin wildcard ("*") on a cluster, not config:manage alone. */
  showDnsZones?: boolean;
  /** true lists Add-ons, which needs the admin wildcard ("*") like DNS zones. */
  showAddons?: boolean;
}) {
  const intl = useOptionalIntl();
  const visibleServerItems = serverItems.filter((item) => {
    if (item.key === "themeSources") return showThemeSources;
    if (item.key === "modules") return showAdminSections && showModuleSources;
    if (item.key === "dnsZones") return showAdminSections && showDnsZones;
    if (item.key === "addons") return showAdminSections && showAddons;
    return showAdminSections;
  });
  const renderItem = ({ key, label, icon: Icon }: NavItem) =>
    isRouted(key) ? (
      <Link key={key} to={routeByKey[key]} className={itemClass(active === key)} aria-current={active === key ? "page" : undefined}>
        <Icon className="h-4 w-4" />
        <span>{intl.formatMessage(label)}</span>
      </Link>
    ) : (
      <button
        key={key}
        type="button"
        onClick={() => onSelect(key)}
        aria-current={active === key ? "page" : undefined}
        className={itemClass(active === key)}
      >
        <Icon className="h-4 w-4" />
        <span>{intl.formatMessage(label)}</span>
      </button>
    );
  const groupHeading = "px-3 pb-1 pt-3 text-xs uppercase tracking-wide text-muted first:pt-0";
  return (
    <nav className="space-y-0.5" aria-label={intl.formatMessage({ id: "web.components.ui.settings_nav.settings_sections", defaultMessage: "Settings sections", description: "Settings navigation: screen-reader name of the list of settings sections; not visible on screen" })}>
      <div role="group" aria-labelledby="settings-nav-account">
        <p id="settings-nav-account" className={groupHeading}>{intl.formatMessage(navMessages.account)}</p>
        {accountItems.map(renderItem)}
      </div>
      {visibleServerItems.length > 0 && (
        <div role="group" aria-labelledby="settings-nav-server">
          <p id="settings-nav-server" className={groupHeading}>{intl.formatMessage(navMessages.server)}</p>
          {visibleServerItems.map(renderItem)}
        </div>
      )}
    </nav>
  );
}
