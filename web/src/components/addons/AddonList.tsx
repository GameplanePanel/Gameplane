// Add-ons card of Admin settings (spec 058, T092; designs 757114568-523 list,
// -1216 light, -1909 problem states, -2602 mobile). It lists the seven
// add-ons with their version and state, and gives the Helm command for the
// ones that are missing or behind. When installing from the panel is on, the
// main admin also gets the buttons that do the same (User Story 6; designs
// "Add-ons (Install from the panel)"). While it is off, a line under the title
// tells the main admin that it exists (layer "panelHint").
import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Chip } from "@heroui/react";
import { Copy, Info } from "lucide-react";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { Addons } from "@/lib/api";
import { can, useMe } from "@/lib/auth";
import { useFormat, useOptionalIntl } from "@/lib/i18n/format";
import { ADDON_INSTALLER_GUIDE_URL } from "@/lib/links";
import { useMediaQuery } from "@/lib/media";
import { useInstallation } from "@/lib/useInstallation";
import type { AddonAction, AddonEntry, AddonInstall, AddonName } from "@/types";
import { AddonRunDialog } from "./AddonRunDialog";
import { addonMessages as M, addonRunMessages as R, addonRunText, addonText } from "./messages";
import { ADDONS_KEY, badgeOf, commandOf, managedBy, startedAgo } from "./model";

const REFRESH_MS = 30_000;
const RUN_REFRESH_MS = 3_000;
const COPIED_MS = 2_000;

export function AddonList() {
  const intl = useOptionalIntl();
  const mobile = useMediaQuery("(max-width: 767px)");
  const [dialog, setDialog] = useState<{ name: AddonName; action: AddonAction } | null>(null);
  const query = useQuery({
    queryKey: ADDONS_KEY,
    queryFn: Addons.list,
    refetchInterval: ({ state }) => (state.data?.addons.some((entry) => entry.run?.state === "running") ? RUN_REFRESH_MS : REFRESH_MS),
  });

  if (query.isPending) return <LoadingCard />;
  // A failed refresh keeps the list that is already shown.
  if (!query.data) return <ErrorCard message={intl.formatMessage(M.loadFailed)} onRetry={() => void query.refetch()} />;

  const { addons, panelVersion, install } = query.data;
  const usable = install?.allowed && install.available;
  const rowProps = {
    panelVersion,
    // Each refresh renders the age of a run again.
    now: query.dataUpdatedAt,
    // Installed rows keep the room of the buttons the others have.
    withButtons: usable,
    onAct: (entry: AddonEntry) => { if (entry.action) setDialog({ name: entry.name, action: entry.action }); },
  };
  const opened = dialog && addons.find((entry) => entry.name === dialog.name);
  const runDialog = dialog && opened && install && (
    <AddonRunDialog entry={opened} action={dialog.action} install={install} onClose={() => setDialog(null)} />
  );
  if (mobile) {
    return (
      <section aria-label={intl.formatMessage(M.title)} className="space-y-4" data-testid="addons-card">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold">{intl.formatMessage(M.title)}</h2>
          <p className="text-sm text-muted">{intl.formatMessage(M.description)}</p>
          {!install && <InstallerHint />}
        </div>
        <ul className="space-y-4">
          {addons.map((entry) => (
            <AddonRow key={entry.name} entry={entry} {...rowProps} mobile className="rounded-xl border border-border bg-surface" />
          ))}
        </ul>
        <Footer install={install} />
        {runDialog}
      </section>
    );
  }
  return (
    <Card role="region" aria-label={intl.formatMessage(M.title)} className="gap-0 p-0" data-testid="addons-card">
      <Card.Header className="space-y-2 px-5 py-5">
        <h2 className="text-base font-medium">{intl.formatMessage(M.title)}</h2>
        <p className="text-xs text-muted">{intl.formatMessage(M.description)}</p>
        {!install && <InstallerHint />}
      </Card.Header>
      <Card.Content className="gap-0 p-0">
        <ul className="divide-y divide-border border-y border-border">
          {addons.map((entry) => <AddonRow key={entry.name} entry={entry} {...rowProps} />)}
        </ul>
        <div className="px-5 py-4"><Footer install={install} /></div>
        {runDialog}
      </Card.Content>
    </Card>
  );
}

// Only the main admin can use the installer, and a standalone panel cannot have
// one: the chart refuses the setting there.
function InstallerHint() {
  const intl = useOptionalIntl();
  const me = useMe();
  const installation = useInstallation();
  if (!can(me.data, "*") || installation.data?.standalone !== false) return null;
  return (
    <p className="flex flex-wrap gap-x-1.5 gap-y-0.5 text-xs text-muted" data-testid="addon-installer-hint">
      <span>{intl.formatMessage(M.installerHint, { setting: "addonInstaller.enabled" })}</span>
      <a href={ADDON_INSTALLER_GUIDE_URL} target="_blank" rel="noopener noreferrer" className="font-semibold text-accent-soft-foreground underline-offset-2 hover:underline">
        {intl.formatMessage(M.installerGuide)}
      </a>
    </p>
  );
}

function Footer({ install }: { install: AddonInstall | undefined }) {
  const intl = useOptionalIntl();
  const text = !install?.allowed ? M.footer : install.available ? R.footer : R.unavailable;
  return (
    <p className="flex items-start gap-2 text-xs text-muted">
      <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden />
      <span>{intl.formatMessage(text)}</span>
    </p>
  );
}

function AddonRow({ entry, panelVersion, now, withButtons = false, onAct, mobile = false, className = "" }: {
  entry: AddonEntry;
  panelVersion: string;
  now: number;
  withButtons?: boolean;
  onAct: (entry: AddonEntry) => void;
  mobile?: boolean;
  className?: string;
}) {
  const intl = useOptionalIntl();
  const { relative } = useFormat();
  const text = addonText[entry.name];
  const badge = badgeOf(entry);
  const name = intl.formatMessage(text.name);
  const command = commandOf(entry);
  const managed = managedBy(entry);
  const { action, run } = entry;
  const button = action && (
    <Button
      variant="primary"
      size="sm"
      className={mobile ? "w-full" : ""}
      aria-label={intl.formatMessage(run ? R.retryFor : addonRunText[action].title, { name })}
      onPress={() => onAct(entry)}
    >
      {intl.formatMessage(run ? R.retry : addonRunText[action].button)}
    </Button>
  );
  const chip = <Chip color={badge.color} size="sm" variant={badge.color === "default" ? "secondary" : "soft"} className="shrink-0">{intl.formatMessage(badge.label)}</Chip>;
  const version = entry.version && <span className="font-mono text-xs text-muted">{entry.version}</span>;
  return (
    <li className={`space-y-3 px-5 py-4 ${className}`} data-testid={`addon-${entry.name}`}>
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0 space-y-1">
          <h3 className="text-sm font-medium">{name}</h3>
          <p className="text-xs text-muted">{intl.formatMessage(text.about)}</p>
          {mobile && version}
        </div>
        {mobile ? chip : (
          <div className="flex shrink-0 items-center gap-4">
            {version}
            <div className="flex min-w-28 justify-end">{chip}</div>
            {withButtons && <div className="flex min-w-24 justify-end">{button}</div>}
          </div>
        )}
      </div>
      {badge.text && (
        <p className={`text-xs [overflow-wrap:anywhere] ${badge.textClass}`}>
          {intl.formatMessage(badge.text, {
            version: panelVersion,
            user: run?.requestedBy,
            ago: run && relative(...startedAgo(run.startedAt, now)),
            error: run?.error,
          })}
        </p>
      )}
      {managed && <p className="text-xs text-muted">{intl.formatMessage(managed)}</p>}
      {mobile && button}
      {command && <CommandBlock command={command} name={name} mobile={mobile} />}
    </li>
  );
}

function CommandBlock({ command, name, mobile }: { command: string; name: string; mobile: boolean }) {
  const intl = useOptionalIntl();
  const [result, setResult] = useState<"copied" | "failed" | null>(null);
  useEffect(() => {
    if (result !== "copied") return;
    const timer = setTimeout(() => setResult(null), COPIED_MS);
    return () => clearTimeout(timer);
  }, [result]);

  // The clipboard is missing outside a secure context and can refuse a write.
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setResult("copied");
    } catch {
      setResult("failed");
    }
  };

  const label = result === "copied" ? M.copied : mobile ? M.copyCommand : M.copy;
  return (
    <div>
      <div className={`rounded-lg bg-background px-3 py-2 ${mobile ? "space-y-2" : "flex items-center gap-3"}`}>
        <code className="block min-w-0 flex-1 font-mono text-xs [overflow-wrap:anywhere]">{command}</code>
        <Button
          variant={mobile ? "outline" : "ghost"}
          size="sm"
          className={mobile ? "w-full" : "shrink-0"}
          aria-label={intl.formatMessage(M.copyFor, { name })}
          onPress={() => void copy()}
        >
          <Copy className="h-3.5 w-3.5 text-muted" aria-hidden />
          {intl.formatMessage(label)}
        </Button>
      </div>
      <p role="status" className={result === "failed" ? "pt-1.5 text-xs text-danger" : "sr-only"}>
        {result === "failed" ? intl.formatMessage(M.copyFailed) : result === "copied" ? intl.formatMessage(M.copied) : ""}
      </p>
    </div>
  );
}
