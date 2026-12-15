import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { DecisionChanges } from "./DecisionChanges";
import { activeSubject, policyServerKey } from "@/lib/serverAccess";
import { PolicySubject } from "./PolicySubject";
import { serverRoleLabels } from "./ServerRoleChoices";
import { ImpactComparison } from "./ImpactPanel";
import { CredentialImpact } from "./CredentialImpact";
import { ScopeCoverageTotals } from "./ScopeCoverageTotals";
import { panelRoleLabel } from "@/lib/panelRole";
import { GrantList } from "./GrantEditor";
import type { ScopeCoverage, ScopeRole } from "./scopeTypes";

export function Coverage({ impact }: { impact: ScopeCoverage }) {
  const intl = useOptionalIntl();
  const visible = new Set(impact.targets?.filter(activeSubject).map(policyServerKey));
  return (
    <section className="space-y-2">
      {!!impact.credentials?.length && <CredentialImpact effects={impact.credentials}/>}
      {impact.counts && <ScopeCoverageTotals counts={impact.counts}/>}
      {impact.targets && (!impact.partial || visible.size > 0) && (
        <p>
          {impact.partial ? intl.formatMessage({
            id:"web.access.affected_visible_partial",
            defaultMessage:"{count, plural, one {At least # visible server affected} other {At least # visible servers affected}}",
            description:"An incomplete inventory only supplies a lower bound on verified effects.",
          }, {count:visible.size}) : intl.formatMessage(
            {
              id: "web.access.affected_visible",
              defaultMessage:
                "{count, plural, one {# visible server affected} other {# visible servers affected}}",
              description:
                "Current servers with visible effective access changes in the selected workload scope",
            },
            { count: visible.size },
          )}
        </p>
      )}
      {impact.coverage?.map((t) => (
        <div className="border-t border-border pt-2" key={JSON.stringify([t.cluster, t.namespace, t.uid])}>
          <strong className="break-words font-mono text-xs">
            {[t.cluster, t.namespace, t.server, t.uid].join(" / ")}
          </strong>
          <ImpactComparison nested
            before={t.beforeRoleIds?.join(", ") || intl.formatMessage(m.none)}
            after={t.afterRoleIds?.join(", ") || intl.formatMessage(m.none)}
          />
          {t.visibility?.map(view=><div key={view.userId}>
            <strong className="text-xs">{String(view.userId)}</strong>
            <DecisionChanges changes={[view.change]}/>
          </div>)}
        </div>
      ))}
      {impact.targets?.map((t) => (
        <div
          className="border-t border-border pt-2"
          key={policyServerKey(t) + "/" + t.userId}
        >
          <strong className="break-words font-mono text-xs">
            {[t.cluster, t.namespace, t.server, t.uid, "#" + t.userId].join(
              " / ",
            )}
          </strong>
          <PolicySubject target={t}/>
          <DecisionChanges changes={t.decisions} />
        </div>
      ))}
      {impact.partial && (
        <p>
          {intl.formatMessage({
            id: "web.access.partial_inventory",
            defaultMessage: "Some workload scopes are unavailable.",
            description:
              "The impact preview includes an unknown or offline scope",
          })}
        </p>
      )}
      {impact.future && !impact.counts && (
        <p className="text-sm text-muted">{intl.formatMessage(m.future)}</p>
      )}
    </section>
  );
}

export function RoleDetails({role, showName = true}: {role?: ScopeRole; showName?: boolean}) {
  const intl = useOptionalIntl();
  if (!role) return <p>{intl.formatMessage(m.none)}</p>;
  const labels = serverRoleLabels(intl, (role.serverRoles ?? []).map(r => ({id:r.id, name:r.name || r.id})));
  return (
    <div className="space-y-1">
      {showName && <p className="font-medium">{panelRoleLabel(intl, role.name)}</p>}
      {role.description && <p className="text-sm text-muted">{role.description}</p>}
      <details className="text-sm text-muted">
        <summary className="cursor-pointer">{intl.formatMessage({
          id:"web.access.scope_role_summary",defaultMessage:"{duties, plural, one {# permission} other {# permissions}} · {roles, plural, one {# server role} other {# server roles}}",description:"Expand to inspect the duties and server roles included in a workload role",
        }, {duties: role.permissions?.length ?? 0, roles: role.serverRoles?.length ?? 0})}</summary>
      <p className="mt-2 break-words text-xs">
        {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.duties),detail:role.permissions
          ?.map((k) => [k, ...(role.selections?.[k] ?? [])].join(" / "))
          .join(", ") || intl.formatMessage(m.none)})}
      </p>
      <p className="text-xs text-muted">
        {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.inheritedRoles),detail:role.serverRoles
          ?.map((r) => r.templateName ? intl.formatMessage(m.labelDetail, {label:labels.get(r.id), detail:r.templateName}) : labels.get(r.id))
          .join(", ") || intl.formatMessage(m.none)})}
      </p>
      {role.serverRoles?.map(r => !!r.grants?.length && (
        <details key={r.id} className="text-xs">
          <summary>{intl.formatMessage(m.labelDetail, {label: labels.get(r.id), detail: intl.formatMessage(m.actionsCount, {count: r.grants.length})})}</summary>
          <GrantList grants={r.grants} />
        </details>
      ))}
      </details>
    </div>
  );
}
