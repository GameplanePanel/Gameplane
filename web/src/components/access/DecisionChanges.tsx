import { type Selector, describeGrant } from "@/lib/serverAccess";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

export interface Decision {
  request: { action: string; selector?: Selector };
  status: string;
  missing?: string[];
  grants?: { kind: string; id: string; role?: string; scope?: string; template?: string; permission?: string; definition?: string }[];
  blocks?: { id: string }[];
  needed?: Decision[];
}
export interface Change {
  before: Decision;
  after: Decision;
}

function DecisionEvidence({decision}: {decision: Decision}) {
  const intl = useOptionalIntl();
  return <>
    {decision.grants?.map((s, j) =>
      <p key={j} className="break-words text-xs text-muted">
        {[s.kind, s.id, s.role, s.scope, s.template, s.permission, s.definition].filter(Boolean).join(" / ")}
      </p>
    )}
    {!!decision.missing?.length && <p className="text-xs">
      {intl.formatMessage(m.labelDetail, {label: intl.formatMessage(m.prerequisites), detail: decision.missing.join(", ")})}
    </p>}
    {!!decision.blocks?.length && <p className="text-xs">
      {intl.formatMessage(m.blockIds, {ids: decision.blocks.map(b => b.id).filter(Boolean).join(", ")})}
    </p>}
    {!!decision.needed?.length && <details className="text-xs">
      <summary>{intl.formatMessage(m.prerequisites)}</summary>
      <ul className="ml-3 space-y-1">
        {decision.needed.map((d, i) => <li key={i}>
          {intl.formatMessage(m.labelDetail, {label: describeGrant({action: d.request.action, selectors: d.request.selector ? [d.request.selector] : []}), detail: d.status})}
          <DecisionEvidence decision={d} />
        </li>)}
      </ul>
    </details>}
  </>;
}

export function DecisionChanges({ changes }: { changes: Change[] }) {
  const intl = useOptionalIntl();
  return (
    <div className="max-h-96 space-y-2 overflow-y-auto">
      {changes.some(c => c.after.request.action === "console.send" &&
        (c.before.status === "permitted" || c.after.status === "permitted")) &&
        <p className="text-sm text-muted">{intl.formatMessage(m.rawConsoleEffect)}</p>}
      {changes.map(({ before, after }, i) => (
        <div key={i} className="border-t border-border py-2">
          <strong className="break-words font-mono text-xs">
            {describeGrant({
              action: after.request.action,
              selectors: after.request.selector
                ? [after.request.selector]
                : undefined,
            })}
          </strong>
          <div className="grid grid-cols-2 gap-2">
            {(
              [
                ["before", before],
                ["after", after],
              ] as const
            ).map(([key, d]) => (
              <div key={key} className="text-sm">
                <p>
                  {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m[key]),detail:d.status})}
                </p>
                <DecisionEvidence decision={d} />
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}
