// Admin DNS zone detail page (spec 046, T059; design 440032010-7391). It keeps
// the Admin settings frame (title and settings nav, "DNS zones" active) around
// the zone detail. Route-gated by the admin wildcard permission, as the /dns
// API routes are (router/tree.tsx).
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { PageHeader } from "@/components/ui/PageHeader";
import { SettingsNav } from "@/components/ui/SettingsNav";
import { ZoneDetail } from "@/components/dns/ZoneDetail";
import { adminSettingsNav, can, identityDenied, useMe } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import { THEMES_MANAGE_PERM } from "@/lib/themePermissions";

export function DnsZoneDetailPage() {
  const intl = useOptionalIntl();
  const navigate = useNavigate();
  const { data: me, error } = useMe();
  const { name } = useParams({ from: "/app-layout/admin/dns-zones/$name" });
  const { cluster = "local" } = useSearch({ from: "/app-layout/admin/dns-zones/$name" });

  return (
    <div className="space-y-4 p-6">
      <PageHeader
        title={intl.formatMessage({ id: "web.routes.admin_settings.admin_settings", defaultMessage: "Admin settings", description: "Admin settings: page title at the top of the admin settings screen; keep it short" })}
        description={intl.formatMessage({ id: "web.routes.admin_settings.platform_wide_configuration_for_this", defaultMessage: "Platform-wide configuration for this Gameplane instance.", description: "Admin settings: description under the page title saying these settings apply to the whole Gameplane instance" })}
      />
      <div className="grid gap-6 lg:grid-cols-[220px_1fr]">
        <SettingsNav
          active="dnsZones"
          {...adminSettingsNav(me)}
          showThemeSources={can(me, THEMES_MANAGE_PERM)}
          onSelect={(key) => void navigate({ to: "/admin", search: { section: key } })}
        />
        <div className="min-w-0">
          {me && !identityDenied(error) && can(me, "*") && (
            <ZoneDetail key={JSON.stringify([me.id, cluster, name])} name={name} cluster={cluster} />
          )}
        </div>
      </div>
    </div>
  );
}
