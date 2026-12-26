import { useState } from "react";
import { Chip } from "@heroui/react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { DecisionChanges, type Change } from "./DecisionChanges";

const summaryMessages = defineMessages({
  noChanges: { id: "web.access.members.no_changes", defaultMessage: "No visible permissions change status.", description: "The decisions visible to this reviewer have the same before and after status" },
  permissionChanges: { id:"web.access.members.permission_changes", defaultMessage:"Permission changes", description:"Effective permissions whose status changes with the member assignment" },
  effectCount: { id:"web.access.members.effect_count", defaultMessage:"{kind, select, gained {Newly allowed} other {No longer allowed}} ({count, number})", description:"Number of visible permission decisions that gain or lose allowed status" },
  otherDecisions: { id: "web.access.members.other_decisions", defaultMessage: "Permissions with unchanged status ({count})", description: "Expands permission evidence for decisions with the same before and after outcome" },
});
const copy: Record<keyof typeof summaryMessages, MessageDescriptor> = summaryMessages;

export function MemberDecisionSummary({changes}: {changes: Change[]}) {
  const intl = useOptionalIntl();
  const [showUnchanged, setShowUnchanged] = useState(false);
  const changed = changes.filter(({before,after}) => before.status !== after.status);
  const unchanged = changes.filter(({before,after}) => before.status === after.status);
  const gained = changed.filter(({after}) => after.status === "permitted").length;
  const lost = changed.filter(({before}) => before.status === "permitted").length;
  return <section className="min-w-0 space-y-3">
    <div className="flex flex-wrap items-center gap-2">
      <h3 className="font-semibold">{intl.formatMessage(copy.permissionChanges)}</h3>
      {gained > 0 && <Chip size="sm" variant="soft" color="success">{intl.formatMessage(copy.effectCount,{kind:"gained",count:gained})}</Chip>}
      {lost > 0 && <Chip size="sm" variant="soft" color="danger">{intl.formatMessage(copy.effectCount,{kind:"lost",count:lost})}</Chip>}
    </div>
    {changed.length ? <DecisionChanges changes={changed} /> : <p className="text-sm text-muted">{intl.formatMessage(copy.noChanges)}</p>}
    {unchanged.length > 0 && <details className="min-w-0 rounded-lg border border-border px-3 py-2 text-sm"
      onToggle={event => setShowUnchanged(event.currentTarget.open)}>
      <summary className="cursor-pointer font-medium">{intl.formatMessage(copy.otherDecisions,{count:unchanged.length})}</summary>
      {showUnchanged && <div className="mt-2"><DecisionChanges changes={unchanged} /></div>}
    </details>}
  </section>;
}
