import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

const effects = [
  ["console.send", m.rawConsoleEffect],
  ["files.write", m.rawFileEffect],
  ["backups.download", m.backupExportEffect],
  ["restores.applyExisting", m.restoreOverwriteEffect],
] as const;

export function GrantEffects({actions}: {actions: readonly string[]}) {
  const intl = useOptionalIntl();
  return <>{effects.filter(([action]) => actions.includes(action)).map(([action, message]) => (
    <p key={action} className="text-sm text-muted">{intl.formatMessage(message)}</p>
  ))}</>;
}
