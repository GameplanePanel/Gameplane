// Add-ons card of Admin settings (spec 058, T092; designs 757114568-523 list,
// -1216 light, -1909 problem states, -2602 mobile). It lists the seven
// add-ons with their version and state, and gives the Helm command for the
// ones that are missing or behind. The panel never runs a command itself.
import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Chip } from "@heroui/react";
import { Copy, Info } from "lucide-react";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { Addons } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useMediaQuery } from "@/lib/media";
import type { AddonEntry } from "@/types";
import { addonBadge, addonMessages as M, addonText } from "./messages";

const REFRESH_MS = 30_000;
const COPIED_MS = 2_000;

export function AddonList() {
  const intl = useOptionalIntl();
  const mobile = useMediaQuery("(max-width: 767px)");
  const query = useQuery({ queryKey: ["addons"], queryFn: Addons.list, refetchInterval: REFRESH_MS });

  if (query.isPending) return <LoadingCard />;
  // A failed refresh keeps the list that is already shown.
  if (!query.data) return <ErrorCard message={intl.formatMessage(M.loadFailed)} onRetry={() => void query.refetch()} />;

  const { addons, panelVersion } = query.data;
  if (mobile) {
    return (
      <section aria-label={intl.formatMessage(M.title)} className="space-y-4" data-testid="addons-card">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold">{intl.formatMessage(M.title)}</h2>
          <p className="text-sm text-muted">{intl.formatMessage(M.description)}</p>
        </div>
        <ul className="space-y-4">
          {addons.map((entry) => (
            <AddonRow key={entry.name} entry={entry} panelVersion={panelVersion} mobile className="rounded-xl border border-border bg-surface" />
          ))}
        </ul>
        <Footer />
      </section>
    );
  }
  return (
    <Card role="region" aria-label={intl.formatMessage(M.title)} className="gap-0 p-0" data-testid="addons-card">
      <Card.Header className="space-y-2 px-5 py-5">
        <h2 className="text-base font-medium">{intl.formatMessage(M.title)}</h2>
        <p className="text-xs text-muted">{intl.formatMessage(M.description)}</p>
      </Card.Header>
      <Card.Content className="gap-0 p-0">
        <ul className="divide-y divide-border border-y border-border">
          {addons.map((entry) => <AddonRow key={entry.name} entry={entry} panelVersion={panelVersion} />)}
        </ul>
        <div className="px-5 py-4"><Footer /></div>
      </Card.Content>
    </Card>
  );
}

function Footer() {
  const intl = useOptionalIntl();
  return (
    <p className="flex items-start gap-2 text-xs text-muted">
      <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden />
      <span>{intl.formatMessage(M.footer)}</span>
    </p>
  );
}

function AddonRow({ entry, panelVersion, mobile = false, className = "" }: {
  entry: AddonEntry;
  panelVersion: string;
  mobile?: boolean;
  className?: string;
}) {
  const intl = useOptionalIntl();
  const text = addonText[entry.name];
  const badge = addonBadge[entry.state];
  const name = intl.formatMessage(text.name);
  const command = entry.installCommand ?? entry.upgradeCommand;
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
          </div>
        )}
      </div>
      {badge.text && <p className={`text-xs ${badge.textClass}`}>{intl.formatMessage(badge.text, { version: panelVersion })}</p>}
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
