import { Button, Chip } from "@heroui/react";
import { useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { CircleCheck, Clock3, Shield, TriangleAlert } from "lucide-react";
import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useFleetServers } from "@/lib/fleet";
import type { Grant, Selector } from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { actionLabel, grantLabel } from "./actionLabels";
import { GrantEffects } from "./GrantEffects";
import { distinctNames, type Installation } from "./templatePublication";

export interface Proposal {
  operation: "approve" | "reject" | "withdraw" | "reapprove" | "publish-permission" | "publish-role"
    | "activate-recommendation" | "withdraw-recommendation" | "withdraw-declared";
  id?: string;
  base?: string;
}

interface Definition {
  id: string;
  action: string;
  definition: string;
  meaning: Record<string, unknown>;
  selector?: Selector;
}
interface DeclaredRole {
  id: string;
  displayName: string;
  permissions: string[];
}
interface BaseContribution {
  baseRole: string;
  permissions: string[];
}
export interface Candidate {
  identity: string;
  permissions: Definition[];
  roles: DeclaredRole[];
  baseRoleAdditions: BaseContribution[];
  baseRoleRecommendations: BaseContribution[];
}
export interface Policy {
  identity: string;
  permissions: Record<string, { definition: string; grant: Grant; epoch: number }>;
  declared: Record<string, string[]>;
  activatedRecommendations: Record<string, string[]>;
  roles: Record<string, Omit<DeclaredRole, "id"> & {id?: string}>;
  lastDecision?: string;
}

const messages = defineMessages({
  status: {id:"web.access.template_dashboard.status",defaultMessage:"{state, select, approved {Ready to assign} changed {Changes to review} pending {Awaiting a decision} rejected {Request declined} withdrawn {Access withdrawn} old {Previously approved access} other {No access requested}}",description:"Current publication status for the selected game template"},
  summary: {id:"web.access.template_dashboard.summary",defaultMessage:"{state, select, approved {Open a server’s Access tab to assign the roles and permissions available for its game version.} changed {Review what will change for people who manage this game.} pending {Review what this game asks people to be able to do on its servers.} rejected {The last request was declined. Earlier approvals still apply on matching game versions.} withdrawn {You withdrew access for this game. You can review its request again.} old {This version requests no access. You can review what was approved for earlier versions.} other {This game does not request permissions or roles.}}",description:"Explain the selected template’s publication decision without implying a server membership"},
  approve: {id:"web.access.template_dashboard.approve",defaultMessage:"Review changes",description:"Preview publishing the current template declarations before confirmation"},
  reject: {id:"web.access.template_dashboard.reject",defaultMessage:"Decline request",description:"Preview declining the request while retaining any earlier publication"},
  roles: {id:"web.access.template_dashboard.roles",defaultMessage:"Template roles",description:"Assignable roles defined by the template"},
  rolesHelp: {id:"web.access.template_dashboard.roles_help",defaultMessage:"Assign these roles from a server’s Access tab after approval.",description:"Publishing a template role does not assign it to anyone"},
  additions: {id:"web.access.template_dashboard.additions",defaultMessage:"Built-in role changes",description:"Built-in roles receiving permissions when the template is approved"},
  additionsHelp: {id:"web.access.template_dashboard.additions_help",defaultMessage:"Approval applies these changes to everyone with the listed role on matching servers.",description:"Effect of approving built-in role additions"},
  recommendations: {id:"web.access.template_dashboard.recommendations",defaultMessage:"Optional permissions",description:"Separate opt-in permission updates for individual built-in roles"},
  recommendationsHelp: {id:"web.access.template_dashboard.recommendations_help",defaultMessage:"Choose these separately. Approving the template leaves your current recommendations in place.",description:"Recommendations require a separate administrator decision"},
  state: {id:"web.access.template_dashboard.item_state",defaultMessage:"{state, select, published {Approved} changed {Changes requested} removed {No longer requested} active {Active} optional {Optional} other {Requested}}",description:"Publication status of a specific template role, permission or built-in role change"},
  current: {id:"web.access.template_dashboard.current",defaultMessage:"Currently published",description:"Label for permissions in the stored policy before a requested update"},
  requested: {id:"web.access.template_dashboard.requested",defaultMessage:"Requested permissions",description:"Label for permissions in the current template revision"},
  needsPermissions: {id:"web.access.template_dashboard.needs_permissions",defaultMessage:"Publish the requested permission definitions before applying this change.",description:"An individual role or recommendation needs current, published permission definitions"},
  reviewFirst: {id:"web.access.template_dashboard.review_first",defaultMessage:"Review the requested permissions first to make this option available.",description:"An optional recommendation needs its permissions approved first"},
  danger: {id:"web.access.template_dashboard.danger",defaultMessage:"Destructive game actions",description:"Visible list of commands the selected template marks as destructive"},
  commandTransport: {id:"web.access.template_dashboard.command_transport",defaultMessage:"{transport, select, rcon {Uses RCON.} stdin {Uses the game server’s standard input.} other {Could not verify how this command runs.}}",description:"Effective transport of a named game command or a neutral fallback when the API cannot confirm it"},
  commandUnavailable: {id:"web.access.template_dashboard.command_unavailable",defaultMessage:"This command is unavailable. Approving this permission won’t enable it.",description:"The API has no supported implementation for this named game command, even after approval"},
  advanced: {id:"web.access.template_dashboard.advanced",defaultMessage:"Advanced permissions",description:"Expand to manage permissions individually and inspect their definitions"},
  removedPermission: {id:"web.access.template_dashboard.removed_permission",defaultMessage:"This revision no longer declares this permission. Earlier approvals only apply on servers with the matching definition.",description:"A saved publication whose permission has disappeared from this revision"},
  removedRole: {id:"web.access.template_dashboard.removed_role",defaultMessage:"Approving this revision removes this role’s published permissions.",description:"An earlier named server role has disappeared from the current template declaration"},
  removedAddition: {id:"web.access.template_dashboard.removed_addition",defaultMessage:"Approving this revision removes this addition from the built-in role.",description:"An earlier built-in role contribution is absent in the current template request"},
  removedRecommendation: {id:"web.access.template_dashboard.removed_recommendation",defaultMessage:"This recommendation remains active until you withdraw it.",description:"Previously activated recommendations remain independent of template approval"},
  builtIn: {id:"web.access.template_dashboard.builtin",defaultMessage:"{key, select, viewer {Viewer} operator {Operator} power_user {Power User} administrator {Administrator} other {{role}}}",description:"Built-in server role affected by this template"},
  otherPermissions: {id:"web.access.template_dashboard.other_permissions",defaultMessage:"Individual permissions",description:"Requested template permissions outside of roles and built-in changes"},
  otherHelp: {id:"web.access.template_dashboard.other_permissions_help",defaultMessage:"Once published, these permissions can be assigned individually on matching servers.",description:"Effect of approving standalone template permission definitions"},
  chooseServer: {id:"web.access.template_dashboard.choose_server",defaultMessage:"Choose a server",description:"Expand to find a server using this installed game and open its Access tab"},
  noServer: {id:"web.access.template_dashboard.no_server",defaultMessage:"No visible servers use this game in the selected scope.",description:"No matching servers found when selecting a server to assign an approved role"},
  serverError: {id:"web.access.template_dashboard.server_error",defaultMessage:"The server list is unavailable.",description:"The request for servers using this game failed"},
  withdraw: {id:"web.access.proposal_withdraw",defaultMessage:"Withdraw published access",description:"Preview withdrawing publication of this template's access policy"},
  publishRole: {id:"web.access.proposal_publish_role",defaultMessage:"Publish role",description:"Preview publication of a template-defined server role"},
  publish: {id:"web.access.proposal_publish_permission",defaultMessage:"Publish permission",description:"Preview publication of a single template permission"},
  reapprove: {id:"web.access.proposal_reapprove",defaultMessage:"Reapprove permission",description:"Review the current definition of a previously published permission"},
  withdrawAddition: {id:"web.access.withdraw_declared",defaultMessage:"Withdraw approved addition",description:"Preview withdrawing only this base role's declared template permissions"},
  activate: {id:"web.access.template_dashboard.activate",defaultMessage:"Preview recommendation",description:"Preview enabling the recommended permissions for one built-in server role"},
  withdrawRecommendation: {id:"web.access.withdraw_recommendation",defaultMessage:"Withdraw active recommendation",description:"Preview withdrawing the currently activated recommendation for this base role"},
  technical: {id:"web.access.definition_details",defaultMessage:"Technical details",description:"Expand to inspect the exact reviewed policy or permission definition"},
  revision: {id:"web.access.approval_revision",defaultMessage:"{permission} (approval {revision})",description:"Show the approval generation for a published permission, including when it is reapproved"},
});
const labels: Record<keyof typeof messages, MessageDescriptor> = messages;

function sameIDs(a?: string[], b?: string[]) {
  return !!a && !!b && a.length === b.length && a.every(id => b.includes(id));
}

export function templateGrantLabel(intl: IntlShape, grant: Grant) {
  return grantLabel(intl, {
    action: grant.action,
    selectors: grant.selectors?.map(({actionId, field, path, mode}) => ({actionId, field, path, mode})),
  });
}

export function templateBaseRoleLabel(intl: IntlShape, role: string) {
  return intl.formatMessage(labels.builtIn, {key:role.replaceAll("-", "_"),role});
}

function StateBadge({state}: {state: string}) {
  const intl = useOptionalIntl();
  return <Chip size="sm" variant="soft" color={state === "published" || state === "active" ? "success" : "default"}>
    {intl.formatMessage(labels.state, {state})}
  </Chip>;
}

// Limit command details to the public review fields, including in the
// technical disclosure. A transport or diagnostic string is never a label.
function reviewDefinition(d: Definition): Definition {
  if (d.action !== "actions.run") return d;
  const {id,action,definition,meaning} = d;
  const actionId = d.selector?.actionId;
  const selector = typeof actionId === "string" ? {actionId} : undefined;
  const transport = meaning?.transport;
  return {id,action,definition,selector,meaning:{
    action:meaning?.action === action ? action : undefined,
    selector:meaning?.selector ? selector : undefined,
    commandId:meaning?.commandId === actionId ? selector?.actionId : undefined,
    viewField:meaning?.viewField === "" ? "" : undefined,
    transport:transport === "rcon" || transport === "stdin" ? transport : undefined,
    classified:typeof meaning?.classified === "boolean" ? meaning.classified : undefined,
    danger:typeof meaning?.danger === "boolean" ? meaning.danger : undefined,
    check:meaning?.check === "reviewed-command-and-effects" ? meaning.check : undefined,
    // Keep unfamiliar action IDs for a newer API, as actionLabel does.
    requires:Array.isArray(meaning?.requires)
      ? meaning.requires.filter((value): value is string => typeof value === "string" && /^[a-z][a-zA-Z0-9]*(?:\.[a-z][a-zA-Z0-9]*)+$/.test(value))
      : undefined,
  }};
}

function commandNote(intl: IntlShape, d?: Definition) {
  if (d?.action !== "actions.run") return null;
  const {classified,transport} = d.meaning;
  if (classified === false) {
    return <span className="block text-xs font-medium">{intl.formatMessage(labels.commandUnavailable)}</span>;
  }
  return <span className="block text-xs text-muted">{intl.formatMessage(labels.commandTransport, {
    transport:classified === true && typeof transport === "string" ? transport : "unknown",
  })}</span>;
}

function Actions({ids, resolve}: {ids: string[]; resolve: (id: string) => ReactNode}) {
  return <ul className="space-y-1 text-sm">
    {ids.map(id => <li key={id} className="flex min-w-0 items-baseline gap-2">
      <span aria-hidden className="relative -top-0.5 size-1 shrink-0 rounded-full bg-muted" />
      <span className="wrap-anywhere">{resolve(id)}</span>
    </li>)}
  </ul>;
}

function MatchingServers({installation}: {installation: Installation}) {
  const intl = useOptionalIntl();
  const query = useFleetServers({cluster:installation.cluster,namespace:installation.namespace});
  if (query.isError) return <p role="alert" className="text-sm">{intl.formatMessage(labels.serverError)}</p>;
  if (!query.data) return <p role="status" className="text-sm text-muted">{intl.formatMessage(m.loading)}</p>;
  const servers = query.data.items.filter(({resource,target,access}) => access?.canViewMembers === true &&
    resource?.spec?.templateRef?.name === installation.template &&
    target.cluster === installation.cluster && target.uid && (!installation.namespace || installation.namespace === target.namespace)
    && (!installation.server || installation.server === target.name && installation.serverUid === target.uid));
  return <>
    {servers.length ? <ul className="mt-2 space-y-1">{servers.map(({target}) =>
      <li key={JSON.stringify([target.cluster,target.namespace,target.uid])}>
        <Link className="text-sm text-accent underline-offset-2 hover:underline" to="/servers/$name" params={{name:target.name}}
          search={{cluster:target.cluster,ns:target.namespace,uid:target.uid,access:"members"}}>
          {intl.formatMessage(m.labelDetail,{label:target.name,detail:target.namespace})}
        </Link>
      </li>)}</ul> : <p className="mt-1 text-sm text-muted">{intl.formatMessage(labels.noServer)}</p>}
    {query.data.partial && <p className="text-sm text-muted">{intl.formatMessage({
      id:"web.access.partial_inventory",defaultMessage:"Some workload scopes are unavailable.",description:"The impact preview includes an unknown or offline scope",
    })}</p>}
  </>;
}

function ChooseServer({installation}: {installation: Installation}) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(false);
  return <details className="min-w-0" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="cursor-pointer rounded-lg border border-border px-3 py-1.5 text-sm font-semibold">{intl.formatMessage(labels.chooseServer)}</summary>
    {open && <MatchingServers installation={installation} />}
  </details>;
}

export function TemplateAccessDecision({candidate, policy, onPreview, installation}: {
  candidate: Candidate; policy: Policy; onPreview: (proposal: Proposal) => void;
  installation?: Installation;
}) {
  const intl = useOptionalIntl();
  const [advanced, setAdvanced] = useState(false);
  const definitions = new Map((candidate.permissions ?? []).map(p => [p.id, reviewDefinition(p)]));
  const requestedRoles = new Map((candidate.roles ?? []).map(r => [r.id, r]));
  const publishedRoles = new Map(Object.entries(policy.roles ?? {}).map(([key, role]) => [role.id ?? key, role]));
  const roleName = distinctNames([...requestedRoles, ...publishedRoles].map(([id,role]) => ({id,name:role.displayName})));
  const published = new Map(Object.entries(policy.permissions ?? {}));
  const declared = policy.declared ?? {};
  const recommendations = policy.activatedRecommendations ?? {};
  const additions = new Map((candidate.baseRoleAdditions ?? []).map(b => [b.baseRole, b.permissions]));
  const suggested = new Map((candidate.baseRoleRecommendations ?? []).map(b => [b.baseRole, b.permissions]));
  const hasPublished = published.size + publishedRoles.size + Object.keys(declared).length + Object.keys(recommendations).length > 0;
  const hasRequest = definitions.size + requestedRoles.size + additions.size + suggested.size > 0;
  const isCurrent = (id: string) => published.has(id) && definitions.has(id) && published.get(id)?.definition === definitions.get(id)?.definition;
  const permissionsReady = (ids: string[]) => ids.length > 0 && ids.every(isCurrent);
  const publishedRoleMatches = (r: DeclaredRole) => {
    const previous = publishedRoles.get(r.id);
    return previous?.displayName === r.displayName && sameIDs(previous.permissions, r.permissions);
  };
  const approved = [...definitions.keys()].every(isCurrent) && requestedRoles.size === publishedRoles.size
    && [...requestedRoles.values()].every(publishedRoleMatches) && additions.size === Object.keys(declared).length
    && [...additions].every(([base, ids]) => sameIDs(declared[base], ids));
  let state = "empty";
  if (policy.lastDecision === "reject") state = "rejected";
  else if (policy.lastDecision === "withdraw") state = "withdrawn";
  else if (!hasRequest && hasPublished) state = "old";
  else if (hasRequest) state = !hasPublished ? "pending" : approved ? "approved" : "changed";
  const resolvePublished = (id: string) => {
    const stored = published.get(id);
    return stored ? templateGrantLabel(intl, stored.grant) : id;
  };
  const resolveRequested = (id: string) => {
    const definition = definitions.get(id);
    return definition ? grantLabel(intl, {action: definition.action, selectors: definition.selector ? [definition.selector] : []}) : resolvePublished(id);
  };
  const requestedRow = (id: string) => <>{resolveRequested(id)}{commandNote(intl,definitions.get(id))}</>;
  const dangerous = [...definitions.values()].filter(d => d.meaning?.danger === true);
  const usedInRoles = new Set([...requestedRoles.values()].flatMap(role => role.permissions)
    .concat(...additions.values(), ...suggested.values()));
  const standalone = [...definitions.keys()].filter(id => !usedInRoles.has(id));
  const showPermissionLists = (requested?: string[], current?: string[]) => {
    const changes = requested && current && (!sameIDs(requested, current) || requested.some(id => !isCurrent(id)));
    return <>
      {current && (!requested || changes) && <div>
        <p className="mb-1 text-xs font-medium text-muted">{intl.formatMessage(labels.current)}</p>
        <Actions ids={current} resolve={resolvePublished} />
      </div>}
      {requested && <div>
        {changes && <p className="mb-1 text-xs font-medium text-muted">{intl.formatMessage(labels.requested)}</p>}
        <Actions ids={requested} resolve={requestedRow} />
      </div>}
    </>;
  };
  const baseSection = (optional: boolean) => {
    const requested = optional ? suggested : additions;
    const current = optional ? recommendations : declared;
    const bases = new Set([...requested.keys(), ...Object.keys(current)]);
    if (!bases.size) return null;
    return <section className="space-y-2">
      <h4 className="font-semibold">{intl.formatMessage(optional ? labels.recommendations : labels.additions)}</h4>
      <p className="text-sm text-muted">{intl.formatMessage(optional ? labels.recommendationsHelp : labels.additionsHelp)}</p>
      <div className="divide-y divide-border rounded-lg border border-border">
        {[...bases].map(base => {
          const ids = requested.get(base), active = current[base];
          const matches = sameIDs(active, ids);
          const needsApproval = !!ids && !permissionsReady(ids);
          const status = !ids ? "removed" : !active ? (optional ? "optional" : "requested") : matches && !needsApproval ? "active" : "changed";
          return <div key={base} className="min-w-0 space-y-2 p-3">
            <div className="flex flex-wrap items-center gap-2"><strong className="text-sm">{templateBaseRoleLabel(intl, base)}</strong><StateBadge state={status} /></div>
            {showPermissionLists(ids, active)}
            {!ids && <p className="text-xs text-muted">{intl.formatMessage(optional ? labels.removedRecommendation : labels.removedAddition)}</p>}
            {optional && ids && !matches && needsApproval && <p className="text-xs text-muted">{intl.formatMessage(labels.reviewFirst)}</p>}
            <div className="flex flex-wrap gap-2">
              {optional && ids && !matches && <Button size="sm" variant="outline" isDisabled={needsApproval}
                onPress={() => onPreview({operation:"activate-recommendation",base})}>{intl.formatMessage(labels.activate)}</Button>}
              {optional && active && <Button size="sm" variant="ghost" onPress={() => onPreview({operation:"withdraw-recommendation",base})}>
                {intl.formatMessage(labels.withdrawRecommendation)}
              </Button>}
            </div>
          </div>;
        })}
      </div>
    </section>;
  };
  const StatusIcon = state === "approved" ? CircleCheck : Clock3;
  return <div className="min-w-0 space-y-5">
    <section className="flex flex-wrap items-start justify-between gap-3 rounded-xl border border-border bg-surface-secondary/40 p-4">
      <div className="min-w-0 flex-1 basis-64">
        <h4 className="flex items-center gap-2 text-base font-semibold"><StatusIcon size={17} aria-hidden />{intl.formatMessage(labels.status, {state})}</h4>
        <p className="mt-1 text-sm text-muted">{intl.formatMessage(labels.summary, {state})}</p>
      </div>
      {state !== "approved" && (hasRequest || hasPublished) && <Button size="sm" onPress={() => onPreview({operation:"approve"})}>{intl.formatMessage(labels.approve)}</Button>}
      {state === "approved" && installation && <ChooseServer installation={installation} />}
    </section>
    {!!dangerous.length && <section className="space-y-2 rounded-lg border border-warning/40 bg-warning/10 p-3">
      <h4 className="flex items-center gap-2 text-sm font-semibold"><TriangleAlert size={16} aria-hidden className="text-warning" />{intl.formatMessage(labels.danger)}</h4>
      <Actions ids={dangerous.map(d => d.id)} resolve={resolveRequested} />
    </section>}
    <GrantEffects actions={[...definitions.values()].map(d => d.action).concat([...published.values()].map(p => p.grant.action))} notice />
    {(requestedRoles.size > 0 || publishedRoles.size > 0) && <section className="space-y-2">
      <h4 className="font-semibold">{intl.formatMessage(labels.roles)}</h4>
      <p className="text-sm text-muted">{intl.formatMessage(labels.rolesHelp)}</p>
      <div className="grid min-w-0 gap-3 md:grid-cols-2">
        {[...new Set([...requestedRoles.keys(), ...publishedRoles.keys()])].map(id => {
          const role = requestedRoles.get(id), active = publishedRoles.get(id);
          const isReady = !!role && permissionsReady(role.permissions);
          const matches = !!role && publishedRoleMatches(role) && isReady;
          return <article key={id} className="min-w-0 space-y-3 rounded-lg border border-border p-3">
            <div className="flex flex-wrap items-center gap-2"><Shield size={16} aria-hidden className="text-accent" />
              <h5 className="wrap-anywhere font-semibold">{roleName(id,role?.displayName ?? active?.displayName ?? id)}</h5>
              <StateBadge state={!role ? "removed" : !active ? "requested" : matches ? "published" : "changed"} />
            </div>
            {role && active && role.displayName !== active.displayName && <p className="text-sm text-muted">
              {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(labels.current),detail:roleName(id,active.displayName)})}
            </p>}
            {showPermissionLists(role?.permissions, active?.permissions)}
            {!role && <p className="text-xs text-muted">{intl.formatMessage(labels.removedRole)}</p>}
          </article>;
        })}
      </div>
    </section>}
    {baseSection(false)}
    {baseSection(true)}
    {!!standalone.length && <section className="space-y-2">
      <h4 className="font-semibold">{intl.formatMessage(labels.otherPermissions)}</h4>
      <p className="text-sm text-muted">{intl.formatMessage(labels.otherHelp)}</p>
      <Actions ids={standalone} resolve={requestedRow} />
    </section>}
    <details className="rounded-lg border border-border px-3 py-2" onToggle={event => setAdvanced(event.currentTarget.open)}>
      <summary className="cursor-pointer text-sm font-semibold">{intl.formatMessage(labels.advanced)}</summary>
      {advanced && <div className="mt-3 space-y-3">
        {[...requestedRoles].map(([id, role]) => <div key={id} className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
          <div className="min-w-0"><strong className="text-sm">{roleName(id,role.displayName)}</strong>
            {!permissionsReady(role.permissions) && <p className="text-xs text-muted">{intl.formatMessage(labels.needsPermissions)}</p>}</div>
          <Button size="sm" variant="outline" isDisabled={!permissionsReady(role.permissions)} onPress={() => onPreview({operation:"publish-role",id})}>{intl.formatMessage(labels.publishRole)}</Button>
        </div>)}
        {Object.keys(declared).map(base => <div key={base} className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
          <strong className="text-sm">{templateBaseRoleLabel(intl,base)}</strong>
          <Button size="sm" variant="outline" onPress={() => onPreview({operation:"withdraw-declared",base})}>{intl.formatMessage(labels.withdrawAddition)}</Button>
        </div>)}
        {[...new Set([...definitions.keys(), ...published.keys()])].map(id => {
          const d = definitions.get(id), stored = published.get(id);
          return <div key={id} className="min-w-0 space-y-2 border-t border-border pt-3">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="wrap-anywhere text-sm">{d ? resolveRequested(id) : resolvePublished(id)}</strong>
              <StateBadge state={!d ? "removed" : !stored ? "requested" : isCurrent(id) ? "published" : "changed"} />
            </div>
            <p className="wrap-anywhere font-mono text-xs text-muted">{stored ? intl.formatMessage(labels.revision, {permission:id,revision:stored.epoch}) : id}</p>
            {!d && <p className="text-sm text-muted">{intl.formatMessage(labels.removedPermission)}</p>}
            {d && stored && !isCurrent(id) && <p className="text-sm text-muted">
              {intl.formatMessage(m.labelDetail,{label:intl.formatMessage(labels.current),detail:resolvePublished(id)})}
            </p>}
            {commandNote(intl,d)}
            {!!d?.meaning?.requires && Array.isArray(d.meaning.requires) && d.meaning.requires.length > 0 &&
              <p className="text-xs text-muted">{intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.prerequisites),
                detail:intl.formatList(d.meaning.requires.filter((value): value is string => typeof value === "string").map(value => actionLabel(intl, value)))})}</p>}
            {d && <Button size="sm" variant="outline" onPress={() => onPreview({operation:stored ? "reapprove" : "publish-permission",id})}>
              {intl.formatMessage(stored ? labels.reapprove : labels.publish)}
            </Button>}
            <details className="text-xs text-muted"><summary className="cursor-pointer">{intl.formatMessage(labels.technical)}</summary>
              {stored && <div className="mt-2"><strong>{intl.formatMessage(labels.current)}</strong><pre className="max-h-56 overflow-auto whitespace-pre-wrap wrap-anywhere">{JSON.stringify(stored,null,2)}</pre></div>}
              {d && <div className="mt-2"><strong>{intl.formatMessage(labels.requested)}</strong><pre className="max-h-56 overflow-auto whitespace-pre-wrap wrap-anywhere">{JSON.stringify(d,null,2)}</pre></div>}
            </details>
          </div>;
        })}
        <div className="border-t border-border pt-2 text-xs text-muted">{intl.formatMessage(m.template)}<code className="mt-1 block wrap-anywhere">{candidate.identity}</code></div>
        <div className="flex flex-wrap gap-2">
          {state === "approved" && <Button size="sm" variant="outline" onPress={() => onPreview({operation:"approve"})}>{intl.formatMessage(labels.approve)}</Button>}
          {(hasRequest || hasPublished) && <Button size="sm" variant="outline" onPress={() => onPreview({operation:"reject"})}>{intl.formatMessage(labels.reject)}</Button>}
          {hasPublished && <Button size="sm" variant="danger-soft" onPress={() => onPreview({operation:"withdraw"})}>{intl.formatMessage(labels.withdraw)}</Button>}
        </div>
      </div>}
    </details>
  </div>;
}
