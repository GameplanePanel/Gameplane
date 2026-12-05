import { useOptionalIntl } from "@/lib/i18n/format";
import { TriangleAlert } from "lucide-react";
import { accessMessages as m } from "./accessMessages";

const effects = [
  ["console.send", m.rawConsoleEffect],
  ["files.write", m.rawFileEffect],
  ["backups.download", m.backupExportEffect],
  ["restores.applyExisting", m.restoreOverwriteEffect],
] as const;

export function GrantEffects({actions, notice = false}: {actions: readonly string[]; notice?: boolean}) {
  const intl = useOptionalIntl();
  const relevant = effects.filter(([action]) => actions.includes(action));
  if (!relevant.length) return null;
  const messages = relevant.map(([action, message]) => <p key={action} className={notice ? "text-sm" : "text-sm text-muted"}>{intl.formatMessage(message)}</p>);
  return notice ? <div role="note" className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 p-3">
    <TriangleAlert size={16} aria-hidden className="mt-0.5 shrink-0 text-warning" />
    <div className="space-y-1">{messages}</div>
  </div> : <>{messages}</>;
}
