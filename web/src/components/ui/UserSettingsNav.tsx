import type { ComponentType } from "react";
import { Link } from "@tanstack/react-router";
import { Link as LinkIcon, Palette, SquareTerminal } from "lucide-react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { settingsNavItemClass, settingsNavLabel } from "@/components/ui/SettingsNav";
import { useOptionalIntl } from "@/lib/i18n/format";

// UserSettingsNav is the sub-navigation of User settings, the settings a
// signed-in person has for themselves (design: Gameplane/User Settings Nav).
// Each entry is its own page under /settings; none needs a permission. The
// settings of the installation are in Panel settings (SettingsNav).

export type UserSettingsNavKey = "theme" | "mcp" | "sftp";

const messages = defineMessages({
  theme: { id: "web.components.ui.settings_nav.theme", defaultMessage: "Theme", description: "Settings nav: label of the Theme settings page" },
  mcp: { id: "web.components.ui.settings_nav.mcp_tokens", defaultMessage: "MCP tokens", description: "Settings nav: label of the MCP tokens settings page" },
  sftp: { id: "web.components.ui.settings_nav.sftp", defaultMessage: "SFTP", description: "Settings nav: label of the personal SFTP access page; a protocol name, keep it as is" },
});

const items: { key: UserSettingsNavKey; to: string; label: MessageDescriptor; icon: ComponentType<{ className?: string }> }[] = [
  { key: "theme", to: "/settings/theme",      label: messages.theme, icon: Palette },
  { key: "mcp",   to: "/settings/mcp-tokens", label: messages.mcp,   icon: LinkIcon },
  { key: "sftp",  to: "/settings/sftp",       label: messages.sftp,  icon: SquareTerminal },
];

export function UserSettingsNav({ active }: { active: UserSettingsNavKey }) {
  const intl = useOptionalIntl();
  return (
    <nav className="space-y-0.5" aria-label={intl.formatMessage(settingsNavLabel)}>
      {items.map(({ key, to, label, icon: Icon }) => (
        <Link key={key} to={to} className={settingsNavItemClass(active === key)} aria-current={active === key ? "page" : undefined}>
          <Icon className="h-4 w-4" />
          <span>{intl.formatMessage(label)}</span>
        </Link>
      ))}
    </nav>
  );
}
