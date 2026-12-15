import type { Selector } from "@/lib/serverAccess";
import { ArrowRight, Check, CircleHelp, Minus } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { GrantEffects } from "./GrantEffects";
import { actionLabel, decisionStatus, grantLabel } from "./actionLabels";

export interface Decision {
  request: { action: string; selector?: Selector };
  status: string;
  availabilityHint?: string;
  missing?: string[];
  grants?: { kind: string; id: string; role?: string; scope?: string; template?: string; permission?: string; definition?: string }[];
  blocks?: { id: string }[];
  needed?: Decision[];
}
export interface Change {
  before: Decision;
  after: Decision;
}

function DecisionRestrictions({decision}: {decision: Decision}) {
  const intl = useOptionalIntl();
  return <>
    {!!decision.missing?.length && <p className="wrap-anywhere text-xs">
      {intl.formatMessage(m.labelDetail, {label: intl.formatMessage(m.prerequisites), detail: intl.formatList(decision.missing.map(id => actionLabel(intl, id)))})}
    </p>}
    {!!decision.blocks?.length && <p className="wrap-anywhere text-xs">
      {intl.formatMessage(m.blockIds, {ids: decision.blocks.map(b => b.id).filter(Boolean).join(", ")})}
    </p>}
  </>;
}

function DecisionEvidence({decision}: {decision: Decision}) {
  const intl = useOptionalIntl();
  return <>
    {decision.grants?.map((s, j) =>
      <p key={j} className="wrap-anywhere font-mono text-xs text-muted">
        {[s.kind, s.id, s.role, s.scope, s.template, s.permission, s.definition].filter(Boolean).join(" / ")}
      </p>
    )}
    {!!decision.needed?.length && <details className="text-xs">
      <summary className="cursor-pointer">{intl.formatMessage(m.prerequisites)}</summary>
      <ul className="ms-1 mt-2 space-y-2 border-s border-border ps-3">
        {decision.needed.map((d, i) => <li key={i}>
          {intl.formatMessage(m.labelDetail, {label: grantLabel(intl, {action: d.request.action, selectors: d.request.selector ? [d.request.selector] : []}), detail: decisionStatus(intl, d.status)})}
          <DecisionRestrictions decision={d} />
          <DecisionEvidence decision={d} />
        </li>)}
      </ul>
    </details>}
  </>;
}

function StatusBadge({phase, status, previous}: {phase: "before" | "after"; status: string; previous?: string}) {
  const intl = useOptionalIntl();
  const allowed = status === "permitted";
  const denied = status === "denied" || status === "blocked";
  const Icon = allowed ? Check : denied ? Minus : CircleHelp;
  let tone = "bg-default/50 text-muted";
  if (phase === "after" && previous !== status) {
    if (allowed) tone = "bg-success/15 text-foreground [&>svg]:text-success";
    else if (denied && previous === "permitted") tone = "bg-danger/10 text-foreground [&>svg]:text-danger";
    else if (status === "unavailable") tone = "bg-warning/15 text-foreground [&>svg]:text-warning";
  }
  return <span className={`inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium ${tone}`}>
    <Icon size={13} aria-hidden className="shrink-0" />
    {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m[phase]), detail:decisionStatus(intl, status)})}
  </span>;
}

export function DecisionChanges({ changes }: { changes: Change[] }) {
  const intl = useOptionalIntl();
  if (!changes.length) return null;
  return (
    <div className="min-w-0 space-y-2">
      <GrantEffects notice actions={changes.filter(c => c.before.status === "permitted" || c.after.status === "permitted").map(c => c.after.request.action)} />
      <ul className="max-h-[28rem] overflow-y-auto rounded-lg border border-border divide-y divide-border">
        {changes.map(({before, after}, i) => {
          const phases = [["before", before], ["after", after]] as const;
          const restricted = phases.filter(([, d]) => d.missing?.length || d.blocks?.length);
          const evidence = phases.filter(([, d]) => d.grants?.length || d.needed?.length);
          return <li key={i} className="space-y-2 px-3 py-3">
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
              <strong className="min-w-0 wrap-anywhere text-sm">{grantLabel(intl, {
                action:after.request.action, selectors:after.request.selector ? [after.request.selector] : undefined,
              })}</strong>
              <div className="flex flex-wrap items-center gap-1">
                <StatusBadge phase="before" status={before.status} />
                <ArrowRight size={14} aria-hidden className="text-muted rtl:rotate-180" />
                <StatusBadge phase="after" status={after.status} previous={before.status} />
              </div>
            </div>
            {restricted.map(([phase, d]) => <div key={phase} className="border-s-2 border-warning/50 ps-2 text-sm">
              <span className="text-xs font-medium text-muted">{intl.formatMessage(m[phase])}</span>
              <DecisionRestrictions decision={d} />
            </div>)}
            {evidence.length > 0 && <details className="min-w-0 text-xs">
              <summary className="w-fit cursor-pointer text-muted hover:text-foreground">{intl.formatMessage({
                id:"web.access.impact.evidence", defaultMessage:"Permission details", description:"Expand the sources and required views behind a permission decision",
              })}</summary>
              <div className="mt-2 grid gap-2 rounded-md bg-surface-secondary p-2 sm:grid-cols-2">
                {evidence.map(([phase, d]) => <div key={phase} className="min-w-0 space-y-1">
                  <p className="font-semibold">{intl.formatMessage(m[phase])}</p>
                  <DecisionEvidence decision={d} />
                </div>)}
              </div>
            </details>}
          </li>;
        })}
      </ul>
    </div>
  );
}
