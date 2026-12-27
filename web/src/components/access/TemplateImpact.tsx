import { MapPin, Server, TriangleAlert, Users } from "lucide-react";
import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { DecisionChanges } from "./DecisionChanges";
import { policyServerKey } from "@/lib/serverAccess";
import { accessChanged, changedTargets, distinctNames, type TemplateImpactData } from "./templatePublication";
import { PolicySubject } from "./PolicySubject";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import {
  type Candidate, type Policy, type Proposal, isQuickPermission, PermissionDetails,
  quickActionsLabel, reviewCandidate, reviewPolicy, templateBaseRoleLabel, templateGrantLabel,
} from "./TemplateAccessDecision";

const text = defineMessages({
  review: {id:"web.access.template_impact.review",defaultMessage:"Review changes",description:"Heading for a template change before confirmation"},
  effect: {id:"web.access.template_impact.effect",defaultMessage:"{operation, select, approve {Confirming enables the roles and permissions below. Changes to existing roles apply to their current members.} reject {The panel will record your decision. Access already enabled for this game stays in place.} withdraw {This game template will stop supplying roles and permissions. Members keep access provided by their other roles.} reapprove {The panel will approve the current permission definition for use on matching servers.} publish_permission {Administrators will be able to assign this permission on matching servers.} publish_role {Administrators will be able to assign this role on matching servers.} activate_recommendation {People who hold this role will receive the optional permissions on matching servers.} other {This template will stop adding these permissions to the selected role. Members keep permissions they receive elsewhere.}}",description:"Plain-language consequence of the exact template decision about to be confirmed"},
  roles: {id:"web.access.template_impact.roles",defaultMessage:"Roles available to assign",description:"Template roles available on matching servers"},
  builtIn: {id:"web.access.template_impact.built_in",defaultMessage:"Permissions for existing roles",description:"Extra rights for people holding a built-in role"},
  optional: {id:"web.access.template_impact.optional",defaultMessage:"Optional permissions enabled",description:"Optional permissions enabled for existing role holders"},
  people: {id:"web.access.template_impact.people",defaultMessage:"People gaining or losing access",description:"Count of distinct people whose permitted actions change"},
  servers: {id:"web.access.template_impact.servers",defaultMessage:"Servers with access changes",description:"Count of distinct servers where a person's allowed actions change"},
  scope: {id:"web.access.template_impact.scope",defaultMessage:"{count, plural, one {# matching server checked} other {# matching servers checked}}",description:"Number of verified current matching servers"},
  future: {id:"web.access.template_impact.future",defaultMessage:"These settings also apply to future servers that use this game template.",description:"Reach of a template policy beyond verified current servers"},
  partial: {id:"web.access.template_impact.partial",defaultMessage:"Some locations could not be checked. These counts cover only the servers the panel could verify.",description:"Scope limitation when displaying partial impact"},
  scopeDetails: {id:"web.access.template_impact.scope_details",defaultMessage:"Locations checked",description:"Expand the list of verified template installations and matching servers"},
  installs: {id:"web.access.template_impact.installs",defaultMessage:"Installed games",description:"Verified installations sharing the selected game template"},
  sources: {id:"web.access.template_impact.sources",defaultMessage:"Account-by-account details",description:"Review access changes and changes in how an account receives permissions"},
  evidence: {id:"web.access.template_impact.same_access",defaultMessage:"The allowed actions stay the same. The source or conditions of access change.",description:"Account's verified allowed actions are unchanged"},
  compare: {id:"web.access.template_impact.compare",defaultMessage:"Compare all permissions before and after",description:"Expand the full template policy comparison"},
  exact: {id:"web.access.template_impact.exact",defaultMessage:"Technical details",description:"Expand to inspect exact template identifiers, grants and policy revisions"},
  noRoles: {id:"web.access.template_impact.none",defaultMessage:"None",description:"No enabled template settings in this category"},
  assign: {id:"web.access.template_impact.assign",defaultMessage:"Assign enabled roles from the Access tab on a matching server.",description:"Where to use a newly enabled game template role"},
  included: {id:"web.access.template_impact.included",defaultMessage:"Included role changes",description:"Built-in roles or assignable game roles that change with this decision"},
  enabled: {id:"web.access.template_impact.enabled",defaultMessage:"{item} will be enabled.",description:"A new game role or grant group that the administrator will enable"},
  removed: {id:"web.access.template_impact.removed",defaultMessage:"{item} will be removed.",description:"A game role or grant group that the administrator will withdraw"},
  updated: {id:"web.access.template_impact.updated",defaultMessage:"{item} will be updated.",description:"An existing game role or grant group whose definition is changing"},
  extras: {id:"web.access.template_impact.extras",defaultMessage:"Extra permissions for {role}",description:"Template rights given to holders of a built-in server role"},
  suggested: {id:"web.access.template_impact.suggested",defaultMessage:"Optional permissions for {role}",description:"An optional set of template rights for a built-in role"},
});
const labels: Record<keyof typeof text, MessageDescriptor> = text;

const verbs = defineMessages({
  approve: {id:"web.access.template_impact.approve",defaultMessage:"Enable template access",description:"Confirm enabling a template’s declared roles, permissions and built-in role changes"},
  reject: {id:"web.access.template_impact.reject",defaultMessage:"Decline request",description:"Record the administrator’s decision and retain existing access"},
  withdraw: {id:"web.access.template_impact.withdraw",defaultMessage:"Turn off template access",description:"Confirm withdrawal of all permissions supplied by this template"},
  reapprove: {id:"web.access.template_impact.reapprove",defaultMessage:"Renew permission approval",description:"Approve the current definition of a template permission again"},
  "publish-permission": {id:"web.access.template_impact.permission",defaultMessage:"Enable permission",description:"Confirm enabling an individual template permission"},
  "publish-role": {id:"web.access.template_impact.role",defaultMessage:"Enable role",description:"Confirm enabling one assignable role"},
  "activate-recommendation": {id:"web.access.template_impact.activate_optional",defaultMessage:"Enable optional permissions",description:"Confirm applying optional permissions to an existing role"},
  "withdraw-recommendation": {id:"web.access.template_impact.remove_optional",defaultMessage:"Remove optional permissions",description:"Confirm removing optional permissions from an existing role"},
  "withdraw-declared": {id:"web.access.template_impact.remove_extra",defaultMessage:"Remove extra permissions",description:"Confirm removing template permissions from an existing role"},
});
export const confirmation: Record<Proposal["operation"], MessageDescriptor> = verbs;

function permissionName(intl: IntlShape, policy: Policy, id: string) {
  const grant = policy.permissions?.[id]?.grant;
  if (!grant) return id;
  return templateGrantLabel(intl, grant);
}

function policyRoleNames(...policies: Policy[]) {
  return distinctNames(policies.flatMap(policy => Object.entries(policy.roles ?? {}).map(([key,role]) => ({id:role.id ?? key, name:role.displayName}))));
}

function PolicySummary({policy}: {policy: Policy}) {
  const intl = useOptionalIntl();
  const roleName = policyRoleNames(policy);
  const permissions = Object.keys(policy.permissions ?? {});
  const names = (ids: string[]) => intl.formatList(ids.map(id => permissionName(intl, policy, id)));
  const roleGroups = (values: Record<string, string[]>) => Object.entries(values ?? {}).map(([role, ids]) =>
    intl.formatMessage(m.labelDetail, {label:templateBaseRoleLabel(intl, role), detail:names(ids)}));
  const groups = [
    {label:labels.roles, items:Object.entries(policy.roles ?? {}).map(([key, role]) =>
      intl.formatMessage(m.labelDetail, {label:roleName(role.id ?? key,role.displayName), detail:names(role.permissions)}))},
    {label:labels.builtIn, items:roleGroups(policy.declared)},
    {label:labels.optional, items:roleGroups(policy.activatedRecommendations)},
    {label:m.actions, items:permissions.filter(id => !isQuickPermission(id)).map(id => permissionName(intl, policy, id))},
    {label:quickActionsLabel, items:permissions.filter(isQuickPermission).map(id => permissionName(intl, policy, id))},
  ].filter(group => group.items.length);
  if (!groups.length) return <p>{intl.formatMessage(labels.noRoles)}</p>;
  return <dl className="space-y-2">{groups.map(group => <div key={group.label.id}>
    <dt className="font-medium">{intl.formatMessage(group.label)}</dt>
    {group.items.map((item, i) => <dd key={i} className="text-muted">{item}</dd>)}
  </div>)}</dl>;
}

function roleChanges(intl: IntlShape, before: Policy, after: Policy) {
  const roleName = policyRoleNames(before,after);
  const entries = (policy: Policy) => {
    const list = new Map<string, {label:string; permissions:string; actions:string[]}>();
    const add = (key: string, label: string, ids: string[]) => {
      const permissions = [...ids].sort().map(id => [id, policy.permissions?.[id]?.definition, policy.permissions?.[id]?.epoch]);
      list.set(key,{label, permissions:JSON.stringify(permissions), actions:ids.map(id => permissionName(intl, policy, id))});
    };
    for (const [key, role] of Object.entries(policy.roles ?? {})) add("role/" + key, roleName(role.id ?? key,role.displayName), role.permissions);
    for (const [key, ids] of Object.entries(policy.declared ?? {})) add("base/" + key, intl.formatMessage(labels.extras, {role:templateBaseRoleLabel(intl, key)}), ids);
    for (const [key, ids] of Object.entries(policy.activatedRecommendations ?? {})) add("optional/" + key, intl.formatMessage(labels.suggested, {role:templateBaseRoleLabel(intl, key)}), ids);
    return list;
  };
  const old = entries(before), next = entries(after);
  return [...new Set([...old.keys(), ...next.keys()])].flatMap(key => {
    const a = old.get(key), b = next.get(key);
    if (a && b && a.permissions === b.permissions && a.label === b.label) return [];
    const status = !a ? labels.enabled : !b ? labels.removed : labels.updated;
    return [{key, text:intl.formatMessage(status, {item:b?.label ?? a?.label}), actions:(b ?? a)!.actions}];
  });
}

export function TemplateImpact({impact, candidate, selection}: {impact: TemplateImpactData; candidate: Candidate; selection: Proposal}) {
  const intl = useOptionalIntl();
  const targets = changedTargets(impact.targets);
  const totals = [
    {label:labels.people, count:new Set(targets.map(t => t.userId)).size, Icon:Users},
    {label:labels.servers, count:new Set(targets.map(policyServerKey)).size, Icon:Server},
  ];
  const changes = roleChanges(intl, impact.before, impact.after);
  const reviewed = reviewCandidate(candidate);
  const quick = reviewed.quickActions?.find(d => d.id === selection.id);
  const role = candidate.roles?.find(r => r.id === selection.id);
  const subject = selection.base ? templateBaseRoleLabel(intl, selection.base) : selection.operation === "publish-role"
    ? role && role.displayName + " (" + role.id + ")" : selection.id && permissionName(intl, impact.after, selection.id) + " (" + selection.id + ")";
  const verb = intl.formatMessage(confirmation[selection.operation]);
  const subtitle = subject ? intl.formatMessage(m.labelDetail,{label:verb,detail:subject}) : verb;
  return <ImpactPanel title={intl.formatMessage(labels.review)} subtitle={subtitle}>
    <p className="text-sm">{intl.formatMessage(labels.effect,{operation:selection.operation.replaceAll("-","_")})}</p>
    {quick && <div className="space-y-1 text-sm"><PermissionDetails definition={quick}/></div>}
    {impact.partial && <p role="note" className="flex items-start gap-2 rounded-lg bg-warning/10 p-3 text-sm">
      <TriangleAlert size={16} aria-hidden className="mt-0.5 shrink-0 text-warning"/>{intl.formatMessage(labels.partial)}</p>}
    {!!changes.length && <section><h4 className="mb-1.5 text-sm font-semibold">{intl.formatMessage(labels.included)}</h4>
      <ul className="divide-y divide-border rounded-lg border border-border text-sm">{changes.map(item => <li key={item.key} className="px-3 py-2">
        <span className="font-medium">{item.text}</span>
        {!!item.actions.length && <p className="mt-0.5 text-muted">{intl.formatList(item.actions)}</p>}
      </li>)}</ul></section>}
    <dl className="grid grid-cols-2 gap-2">{totals.map(({label,count,Icon}) =>
      <div key={label.id} className="flex min-w-0 flex-col gap-1 rounded-lg border border-border bg-surface-secondary/50 p-3">
        <dt className="flex items-start gap-2 text-xs text-muted"><Icon size={15} aria-hidden className="shrink-0"/>{intl.formatMessage(label)}</dt>
        <dd className="text-xl font-semibold tabular-nums">{intl.formatNumber(count)}</dd>
      </div>)}</dl>
    <div className="space-y-1 text-sm">
      {impact.matchingServers && <p className="flex items-center gap-2"><MapPin size={15} aria-hidden/>{intl.formatMessage(labels.scope,{count:impact.matchingServers.length})}</p>}
      {impact.future && selection.operation !== "reject" && <p className="text-muted">{intl.formatMessage(labels.future)}</p>}
      {["approve","publish-role"].includes(selection.operation) && Object.keys(impact.after.roles ?? {}).length > 0 &&
        <p className="text-muted">{intl.formatMessage(labels.assign)}</p>}
    </div>
    {!!impact.targets.length && <details className="rounded-lg border border-border p-3 text-sm">
      <summary className="cursor-pointer font-medium">{intl.formatMessage(labels.sources)}</summary>
      <div className="mt-3 space-y-4">{impact.targets.map(t => <section key={policyServerKey(t) + "/" + t.userId}>
        <h5 className="font-medium">{intl.formatMessage(m.labelDetail, {
          label: impact.usernames?.[t.userId] ?? intl.formatMessage(m.accountNumber, {id: t.userId}),
          detail: t.server,
        })}</h5>
        <PolicySubject target={t}/>
        <p className="mb-2 text-xs text-muted">{intl.formatMessage(m.scopeLocation, {cluster: t.cluster, namespace: t.namespace})}</p>
        {!t.decisions.some(accessChanged) && <p className="mb-2 text-sm">{intl.formatMessage(labels.evidence)}</p>}
        <DecisionChanges changes={t.decisions}/>
      </section>)}</div>
    </details>}
    <details className="text-sm"><summary className="w-fit cursor-pointer font-medium">{intl.formatMessage(labels.compare)}</summary>
      <div className="mt-2"><ImpactComparison before={<PolicySummary policy={impact.before}/>} after={<PolicySummary policy={impact.after}/>}/></div>
    </details>
    <details className="text-sm"><summary className="w-fit cursor-pointer font-medium">{intl.formatMessage(labels.scopeDetails)}</summary>
      <ul className="my-2 list-disc ps-5">{impact.matchingServers?.map(s => <li key={JSON.stringify([s.cluster,s.uid])}>
        {intl.formatMessage(m.labelDetail, {
          label: s.server,
          detail: intl.formatMessage(m.scopeLocation, {cluster: s.cluster, namespace: s.namespace}),
        })}
      </li>)}</ul>
      {!!impact.installations?.length && <p>{intl.formatMessage(m.labelDetail, {
        label: intl.formatMessage(labels.installs),
        detail: intl.formatList(impact.installations.map(i => i.template + " (" + i.cluster + ")")),
      })}</p>}
    </details>
    <details className="text-xs text-muted"><summary className="w-fit cursor-pointer">{intl.formatMessage(labels.exact)}</summary>
      <pre className="mt-2 max-h-64 overflow-auto">{JSON.stringify({candidate:reviewed, selection, templateUid:impact.templateUid, serverUid:impact.serverUid, installations:impact.installations,
        matchingServers:impact.matchingServers, before:reviewPolicy(impact.before), after:reviewPolicy(impact.after)}, null, 2)}</pre>
    </details>
  </ImpactPanel>;
}
