import type { ComponentType } from "react";
import { Link } from "@tanstack/react-router";
import {
  Bell,
  Boxes,
  Cog,
  Globe,
  Info,
  Key,
  Package,
  Layers,
  RefreshCcw,
  ShieldCheck,
  Activity,
} from "lucide-react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";

// SettingsNav is the sub-navigation of Panel settings (/admin), the settings
// of the whole installation. A person's own settings are a separate page with
// their own navigation, UserSettingsNav. "DNS zones" sits after "Mod
// registries", per Screen/Admin Settings — DNS zones (assets/design-export
// 440032010-1877), and "Add-ons" after "Telemetry", per Screen/Admin
// Settings — Add-ons (757114568-523). Most sections are in-page state (not
// routes), so their entries report their key through onSelect; Theme sources
// is a real route and renders as a router Link.

export type SettingsNavKey =
  | "general"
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

// Section keys handled by the admin settings page itself.
export type SettingsSectionKey = Exclude<SettingsNavKey, "themeSources">;

const navMessages = defineMessages({
  general: { id: "web.components.ui.settings_nav.general", defaultMessage: "General", description: "Settings nav: label of the General settings section" },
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

const items: NavItem[] = [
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

export const settingsNavLabel: MessageDescriptor = defineMessages({
  label: { id: "web.components.ui.settings_nav.settings_sections", defaultMessage: "Settings sections", description: "Settings navigation: screen-reader name of the list of settings sections; not visible on screen" },
}).label;

export const settingsNavItemClass = (active: boolean) =>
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
  /** false hides every section that needs config:manage. */
  showAdminSections: boolean;
  /** The workload source view is independent of panel configuration. */
  showModuleSources?: boolean;
  /** true (themes:manage) lists the Theme sources entry, with or without showAdminSections. */
  showThemeSources?: boolean;
  /** false hides DNS zones, which needs the admin wildcard ("*") on a cluster, not config:manage alone. */
  showDnsZones?: boolean;
  /** true lists Add-ons, which needs the admin wildcard ("*") like DNS zones. */
  showAddons?: boolean;
}) {
  const intl = useOptionalIntl();
  const visibleItems = items.filter((item) => {
    if (item.key === "themeSources") return showThemeSources;
    if (item.key === "modules") return showAdminSections && showModuleSources;
    if (item.key === "dnsZones") return showAdminSections && showDnsZones;
    if (item.key === "addons") return showAdminSections && showAddons;
    return showAdminSections;
  });
  const renderItem = ({ key, label, icon: Icon }: NavItem) =>
    key === "themeSources" ? (
      <Link key={key} to="/admin/theme-sources" className={settingsNavItemClass(active === key)} aria-current={active === key ? "page" : undefined}>
        <Icon className="h-4 w-4" />
        <span>{intl.formatMessage(label)}</span>
      </Link>
    ) : (
      <button
        key={key}
        type="button"
        onClick={() => onSelect(key)}
        aria-current={active === key ? "page" : undefined}
        className={settingsNavItemClass(active === key)}
      >
        <Icon className="h-4 w-4" />
        <span>{intl.formatMessage(label)}</span>
      </button>
    );
  return (
    <nav className="space-y-0.5" aria-label={intl.formatMessage(settingsNavLabel)}>
      {visibleItems.map(renderItem)}
    </nav>
  );
}
