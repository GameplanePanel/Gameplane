import type { ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import type { IntlShape } from "react-intl";
import { Chip } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";

export function AccessRow({label, icon: Icon, heading, badge, actions, children, details}: {
  label: string; icon: LucideIcon; heading?: ReactNode; badge?: ReactNode; actions?: ReactNode; children?: ReactNode;
  details?: ReactNode;
}) {
  return <li aria-label={label} className="grid min-w-0 grid-cols-[1.25rem_minmax(0,1fr)_auto] items-start gap-x-3 gap-y-1 py-3 text-sm">
    <Icon aria-hidden className="mt-0.5 size-4 text-muted" />
    <div className="min-w-0 space-y-1">
      <div className="flex flex-wrap items-center gap-2"><strong className="wrap-anywhere">{heading ?? label}</strong>{badge}</div>
      {children}
    </div>
    {actions && <div className="flex flex-wrap justify-end gap-1">{actions}</div>}
    {details && <div className="col-span-full min-w-0 sm:col-start-2">{details}</div>}
  </li>;
}

export type InheritedKind = "panel" | "cluster" | "namespace";
const sourceColors: Record<InheritedKind, string> = {
  panel: "bg-[#eee6fa] text-[#49276e] dark:bg-[#342946] dark:text-[#d7baf2]",
  cluster: "bg-[#ddf1fa] text-[#17465e] dark:bg-[#233743] dark:text-[#a3ddf2]",
  namespace: "bg-[#ddf2e7] text-[#17543a] dark:bg-[#233b33] dark:text-[#b1e6c7]",
};

export function assignmentOrigin(intl: IntlShape, kind: InheritedKind) {
  return intl.formatMessage({id:"web.access.assignment_origin", defaultMessage:"{kind, select, panel {Panel role} cluster {Cluster role} other {Namespace role}}", description:"Source of an inherited access assignment"}, {kind});
}

export function SourceBadge({kind, roleName}: {kind: InheritedKind; roleName?: string}) {
  const intl = useOptionalIntl();
  return <Chip size="sm" variant="soft" className={`h-auto min-h-5 max-w-full whitespace-normal wrap-anywhere ${sourceColors[kind]}`}>
    {roleName ?? assignmentOrigin(intl, kind)}
  </Chip>;
}
