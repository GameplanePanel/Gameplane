import { defineMessages, type MessageDescriptor } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages } from "./accessMessages";
import { serverRoleLabels } from "./ServerRoleChoices";

interface Count {
  state: "exact" | "partial" | "unknown";
  count?: number;
}
interface TemplateCount {
  templateIdentity: string;
  installations: string[];
  matches: Count;
}
interface RoleCount {
  id: string;
  name: string;
  templateIdentity?: string;
  matches: Count;
  templates: TemplateCount[];
}
interface Side {
  matches: Count;
  templates: TemplateCount[];
  roles: RoleCount[];
}
export interface ScopeCounts {
  servers: Count;
  newlyVisible: Count;
  losingVisibility: Count;
  before: Side;
  after: Side;
}

const descriptors = defineMessages({
  before: {
    id: "web.access.scope_counts.before",
    defaultMessage: "Coverage before the change",
    description: "Current matches under the previous inherited role selection.",
  },
  after: {
    id: "web.access.scope_counts.after",
    defaultMessage: "Coverage after the change",
    description: "Projected matches under the proposed inherited role selection.",
  },
  servers: {
    id: "web.access.scope_counts.servers",
    defaultMessage: "Servers in the reviewed scope",
    description: "Authorized inventory count for the selected cluster or namespace.",
  },
  matched: {
    id: "web.access.scope_counts.matched",
    defaultMessage: "Distinct matching servers",
    description: "Each observed server that matches one or more selected roles is counted once.",
  },
  gained: {
    id: "web.access.scope_counts.gained",
    defaultMessage: "Servers newly visible to an assignee",
    description: "Distinct servers gaining basic visibility for at least one affected member.",
  },
  lost: {
    id: "web.access.scope_counts.lost",
    defaultMessage: "Servers losing visibility for an assignee",
    description: "Distinct servers losing basic visibility for at least one affected member.",
  },
  partial: {
    id: "web.access.scope_counts.partial",
    defaultMessage: "At least {count, number}",
    description: "Only authorized matching servers that were verified are counted.",
  },
  unknown: {
    id: "web.access.scope_counts.unknown",
    defaultMessage: "Unknown",
    description: "Current server count cannot be verified.",
  },
  noRoles: {
    id: "web.access.scope_counts.no_roles",
    defaultMessage: "No inherited server roles",
    description: "An infrastructure-only definition or an absent assignment contributes no server roles.",
  },
  allGames: {
    id: "web.access.scope_counts.all_games",
    defaultMessage: "All future servers in this scope inherit this role.",
    description: "The selected server role has no game restriction.",
  },
  futureMatch: {
    id: "web.access.scope_counts.future_match",
    defaultMessage: "Future servers inherit this role only when their effective template matches {template}.",
    description: "The server role requires a verified effective template identity.",
  },
  otherGames: {
    id: "web.access.scope_counts.other_games",
    defaultMessage: "Other games receive no access from this role.",
    description: "A template role contributes no permissions outside its declared game.",
  },
});

const labels: Record<keyof typeof descriptors, MessageDescriptor> = descriptors;

export function ScopeCoverageTotals({ counts }: { counts: ScopeCounts }) {
  const intl = useOptionalIntl();
  const names = serverRoleLabels(intl, [...counts.before.roles, ...counts.after.roles]);
  const format = (value: Count) =>
    value.count === undefined || value.state === "unknown"
      ? intl.formatMessage(labels.unknown)
      : value.state === "partial"
      ? intl.formatMessage(labels.partial, { count: value.count })
      : intl.formatNumber(value.count);
  const line = (label: string, count: Count) =>
    intl.formatMessage(accessMessages.labelDetail, { label, detail: format(count) });
  const byTemplate = (groups: TemplateCount[]) =>
    groups.length > 0 && (
      <ul className="list-disc pl-5 text-xs">
        {groups.map((g) => (
          <li className="break-words" key={g.templateIdentity}>
            {line([g.installations.join(", "), g.templateIdentity].filter(Boolean).join(" / "), g.matches)}
          </li>
        ))}
      </ul>
    );
  return (
    <div className="space-y-3">
      <p>{line(intl.formatMessage(labels.servers), counts.servers)}</p>
      <p>{line(intl.formatMessage(labels.gained), counts.newlyVisible)}</p>
      <p>{line(intl.formatMessage(labels.lost), counts.losingVisibility)}</p>
      {(["before", "after"] as const).map((side) => {
        const summary = counts[side];
        return (
          <div key={side} className="space-y-1 border-l border-border pl-3">
            <h4 className="font-semibold">{intl.formatMessage(labels[side])}</h4>
            <p>{line(intl.formatMessage(labels.matched), summary.matches)}</p>
            {byTemplate(summary.templates)}
            {summary.roles.length === 0 && <p>{intl.formatMessage(labels.noRoles)}</p>}
            {summary.roles.map((role) => (
              <div key={role.id} className="space-y-1">
                <p>{line(names.get(role.id) || role.id, role.matches)}</p>
                {byTemplate(role.templates)}
                <p className="break-words text-xs text-muted">
                  {role.templateIdentity
                    ? intl.formatMessage(labels.futureMatch, { template: role.templateIdentity })
                    : intl.formatMessage(labels.allGames)}
                </p>
                {role.templateIdentity && (
                  <p className="text-xs text-muted">{intl.formatMessage(labels.otherGames)}</p>
                )}
              </div>
            ))}
          </div>
        );
      })}
    </div>
  );
}
