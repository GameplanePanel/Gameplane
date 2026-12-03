import { type Selector, describeGrant } from "@/lib/serverAccess";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

export interface Decision {
  request: { action: string; selector?: Selector };
  status: string;
  missing?: string[];
  grants?: { kind: string; id: string; role?: string; scope?: string }[];
  blocks?: { id: string }[];
}
export interface Change {
  before: Decision;
  after: Decision;
}

export function DecisionChanges({ changes }: { changes: Change[] }) {
  const intl = useOptionalIntl();
  return (
    <div className="max-h-96 space-y-2 overflow-y-auto">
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
                {d.grants?.map((s, j) => (
                  <p key={j} className="text-xs text-muted">
                    {[s.kind, s.id, s.role, s.scope]
                      .filter(Boolean)
                      .join(" / ")}
                  </p>
                ))}
                {!!d.missing?.length && (
                  <p className="text-xs">
                    {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.prerequisites),detail:d.missing.join(", ")})}
                  </p>
                )}
                {!!d.blocks?.length && (
                  <p className="text-xs">
                    {intl.formatMessage(m.blockIds, {ids: d.blocks.map((b) => b.id).join(", ")})}
                  </p>
                )}
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}
