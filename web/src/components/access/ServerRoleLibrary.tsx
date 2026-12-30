import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Chip, Input } from "@heroui/react";
import { Blocks, Layers, Server, ShieldCheck, UserRound } from "lucide-react";
import { defineMessages } from "react-intl";
import { ClusterField, ClusterSection } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { useOptionalIntl } from "@/lib/i18n/format";
import { selectorFieldLabel } from "@/lib/settingFields";
import {
  serverRoles,
  roleLibraryKey,
  expandGrantSelectors,
  grantOptionKey,
  permanentRoles,
  type DefaultServerRole,
  type Grant,
  type RoleChange,
  type RoleCoverageCount,
  type RoleOperation,
  type RoleReference,
  type ServerAction,
  type ServerRole,
} from "@/lib/serverAccess";
import { GrantEditor, GrantList } from "./GrantEditor";
import { refusedPolicyRead, usePolicyAdmin, useRoleLibrary } from "./policyQueries";
import { canonicalActionName } from "./policySelectors";
import { useScopePreview } from "./useScopePreview";
import { grantChoices, matchesSharedReview, sameDefinition } from "./sharedRoleReview";
import { serverRoleLabels } from "./ServerRoleChoices";
import { DecisionChanges } from "./DecisionChanges";
import { PolicySubject } from "./PolicySubject";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import { ServerIdentityDetails } from "./ServerIdentityDetails";
import { accessMessages as m } from "./accessMessages";
import { actionLabel } from "./actionLabels";
import { matchesRoleSearch, RoleFilters, roleFilterLabels, serverRoleSource } from "./RoleFilters";
import { GrantPermissionList } from "./ProjectedGrantPicker";

const libraryLabels = defineMessages({
  customHelp: {id:"web.access.library_custom_help",defaultMessage:"Created and managed by panel administrators.",description:"Who manages custom server roles"},
  templateHelp: {id:"web.access.library_template_help",defaultMessage:"These roles come from approved game templates and are available on servers using those templates.",description:"Where template-provided roles come from and where they apply"},
});

function CoverageCount({label, value}: {label: string; value: string}) {
  return <div className="min-w-0 rounded-lg border border-border bg-surface-secondary/50 px-3 py-2.5">
    <dt className="text-xs font-medium text-muted">{label}</dt>
    <dd className="mt-1 text-lg font-semibold leading-tight tabular-nums">{value}</dd>
  </div>;
}

function AssignmentIdentity({reference}: {reference: RoleReference}) {
  const intl = useOptionalIntl();
  const {server, scopeRole, cluster, namespace, userId} = reference;
  const scopeName = namespace === "*" ? intl.formatMessage(m.clusterWide) : namespace;
  const scope = cluster && scopeName ? intl.formatMessage(m.labelDetail, {label: cluster, detail: scopeName}) : cluster || scopeName;
  return <div className="min-w-0 space-y-1.5">
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
      {server && <strong className="inline-flex min-w-0 items-center gap-1.5 text-sm"><Server aria-hidden size={15} className="shrink-0 text-muted" />{server}</strong>}
      {scopeRole && <strong className="inline-flex min-w-0 items-center gap-1.5 text-sm"><Layers aria-hidden size={15} className="shrink-0 text-muted" />{scopeRole}</strong>}
      {userId != null && <span className="inline-flex items-center gap-1 rounded-md bg-surface-secondary px-2 py-0.5 text-xs">
        <UserRound aria-hidden size={13} />
        {intl.formatMessage({id: "web.access.account_id", defaultMessage: "Account ID", description: "Exact account number for the selected person"})}
        <span className="font-medium tabular-nums">{intl.formatMessage(m.accountNumber, {id: userId})}</span>
      </span>}
    </div>
    {scope && <p className="text-xs text-muted">{scope}</p>}
    <ServerIdentityDetails uid={reference.serverUid} registrationUid={reference.registrationUid} namespaceUid={reference.namespaceUid} />
  </div>;
}

export function ServerRoleLibrary({onBrowseGames}: {onBrowseGames?: () => void} = {}) {
  const admin = usePolicyAdmin();
  return admin ? <AdminRoles key={admin.id} adminId={admin.id} onBrowseGames={onBrowseGames}/> : null;
}

function AdminRoles({adminId,onBrowseGames}:{adminId:number;onBrowseGames?:()=>void}) {
  const intl = useOptionalIntl();
  const query = useRoleLibrary(adminId);
  const [selected, setSelected] = useState<{
    role?: ServerRole;
    operation: RoleOperation;
  }>();
  const [search, setSearch] = useState("");
  const [source, setSource] = useState("all");
  const live = query.data?.roles.find(role=>role.id===selected?.role?.id);
  if (selected && (refusedPolicyRead(query.error) || (selected.role &&
      (!live || live.templateIdentity || (selected.operation==="delete" && !live.deletable) ||
        (selected.operation==="retire" && live.retired))))) setSelected(undefined);
  if (query.isError && (!selected || !query.data || refusedPolicyRead(query.error))) {
    return <ErrorCard message={query.error.message} onRetry={() => void query.refetch()} />;
  }
  if (!query.data) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  if (selected)
    return (
      <RoleForm
        key={selected.role?.id ?? "new"}
        {...selected}
        roles={query.data.roles}
        readError={query.error}
        actions={query.data.actions}
        templateGrants={query.data.templateGrants ?? []}
        defaults={selected.operation === "edit" ? query.data.defaultRoles?.find(item => item.id === selected.role?.id) : undefined}
        onDone={() => setSelected(undefined)}
      />
    );
  const groups = [
    {
      id: "builtin",
      title: intl.formatMessage(roleFilterLabels.builtin),
      subtitle: intl.formatMessage({id:"web.access.builtin_roles_hint", defaultMessage:"These roles are available on every server. Expand a role to inspect all its permissions.", description:"Help for the editable built-in server roles"}),
      roles: Array.from(permanentRoles).flatMap(id => query.data.roles.filter(role => role.id === id)),
    },
    {
      id: "custom",
      title: intl.formatMessage(roleFilterLabels.custom),
      subtitle: intl.formatMessage(libraryLabels.customHelp),
      roles: query.data.roles.filter(role => serverRoleSource(role) === "custom"),
    },
    {
      id: "template",
      title: intl.formatMessage(roleFilterLabels.template),
      subtitle: intl.formatMessage(libraryLabels.templateHelp),
      roles: query.data.roles.filter(role => serverRoleSource(role) === "template"),
    },
  ];
  const contributions = query.data.roleTemplateGrants ?? {};
  const labels = serverRoleLabels(intl,query.data.roles);
  const visible = groups.filter(group => source === "all" || group.id === source).map(group => ({
    ...group,
    roles: group.roles.filter(role => matchesRoleSearch(search, intl.locale, [
      role.name, role.id, role.templateIdentity, group.title,
      ...[...(role.grants ?? []), ...(contributions[role.id] ?? [])].flatMap(grant =>
        [actionLabel(intl, grant.action), grant.action, grant.templatePermission?.id,
          ...(grant.selectors ?? []).map(selector => selector.actionId)]),
    ])),
  })).filter(group => group.roles.length > 0);
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-56 flex-1">
          <h2 className="text-xl font-semibold">{intl.formatMessage(m.library)}</h2>
          <p className="mt-1 max-w-prose text-sm text-muted">
            {intl.formatMessage(m.roleLibraryNote)}
          </p>
        </div>
        {onBrowseGames && <Button size="sm" variant="outline" onPress={onBrowseGames}>{intl.formatMessage({
          id:"web.access.library_browse_game_roles",defaultMessage:"Browse game template roles",description:"Open the list of installed game templates and their roles",
        })}</Button>}
        <Button size="sm" onPress={() => setSelected({ operation: "create" })}>
          {intl.formatMessage(m.newRole)}
        </Button>
      </div>
      <RoleFilters search={search} onSearch={setSearch} source={source} onSource={setSource}
        sources={groups.map(group => ({id:group.id,name:group.title}))}/>
      {visible.map((group) => (
        <ClusterSection key={group.title} title={group.title} subtitle={group.subtitle} headingAs="h3" className="gap-1 space-y-0" contentClassName="space-y-0 divide-y divide-border">
          {group.roles.map((role) => (
            <RoleRow key={role.id} role={role} label={labels.get(role.id)!} contributions={query.data.roleTemplateGrants?.[role.id] ?? []}
              onSelect={(operation) => setSelected({role, operation})} />
          ))}
        </ClusterSection>
      ))}
      {!visible.length && query.data.roles.length > 0 && <p role="status" className="py-4 text-sm text-muted">{intl.formatMessage(roleFilterLabels.noMatches)}</p>}
      {query.data.roles.length === 0 && (
        <p className="text-sm text-muted">{intl.formatMessage({
          id: "web.access.no_server_roles", defaultMessage: "No server roles",
          description: "Empty state when the server role library contains no roles",
        })}</p>
      )}
    </section>
  );
}

function RoleRow({role, label, contributions, onSelect}: {role: ServerRole; label:string; contributions: Grant[]; onSelect: (operation: RoleOperation) => void}) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(false);
  const permanent = permanentRoles.has(role.id);
  const Icon = permanent ? ShieldCheck : role.templateIdentity ? Blocks : Layers;
  const direct = role.grants ?? [];
  const examples = (direct.length ? direct : contributions).slice(0, 3).map(grant => {
    const label = actionLabel(intl, grant.action);
    const selector = grant.selectors?.length === 1 ? grant.selectors[0] : undefined;
    const detail = selector?.actionId || (selector?.field && selectorFieldLabel(intl, grant.action, selector.field)) || selector?.path;
    if (detail) return intl.formatMessage(m.labelDetail, {label, detail});
    return grant.selectors?.length ? intl.formatMessage({
      id: "web.access.limited_action", defaultMessage: "{action} (restricted)", description: "The grant applies only to selected paths, fields or commands",
    }, {action: label}) : label;
  });
  const actionCount = new Set(expandGrantSelectors([...direct, ...contributions]).map(grant =>
    grant.action === "actions.run" ? grantOptionKey(grant) : grant.action)).size;
  return (
    <article className="grid min-w-0 grid-cols-[1.25rem_minmax(0,1fr)] content-start gap-x-3 py-3">
      <Icon className="mt-0.5 size-4 text-muted" aria-hidden />
      <div className="min-w-0 space-y-2">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-medium">{label}</h3>
          {!permanent && (
            <Chip size="sm" variant="soft">{role.templateIdentity ? intl.formatMessage({
              id: "web.access.template_role_source", defaultMessage: "Template role",
              description: "Library badge for a read-only role supplied by a GameTemplate",
            }) : intl.formatMessage({
              id: "web.access.panel_created_role", defaultMessage: "Panel-created",
              description: "Library badge for a server role created by a panel administrator",
            })}</Chip>
          )}
          {role.retired && <Chip size="sm" variant="soft">{intl.formatMessage(m.retired)}</Chip>}
        </div>
        {!role.templateIdentity && (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="outline" onPress={() => onSelect("edit")}>{intl.formatMessage(m.edit)}</Button>
            {!permanent && !role.retired && (
              <Button size="sm" variant="ghost" onPress={() => onSelect("retire")}>{intl.formatMessage(m.retire)}</Button>
            )}
              {!permanent && role.deletable && (
              <Button size="sm" variant="ghost" onPress={() => onSelect("delete")}>{intl.formatMessage(m.delete)}</Button>
            )}
          </div>
        )}
      </div>
      <p className="break-words text-sm text-muted">{direct.length ? intl.formatMessage({
        id: "web.access.role_examples", defaultMessage: "Grants include {actions}.", description: "Examples of the current server permissions in this role",
      }, {actions: intl.formatList(examples)}) : contributions.length ? intl.formatMessage({
        id: "web.access.template_role_examples", defaultMessage: "On matching servers, this role grants {actions}.", description: "Examples of conditional permissions in a role supplied by approved game templates",
      }, {actions: intl.formatList(examples)}) : intl.formatMessage({
        id: "web.access.empty_role", defaultMessage: "This role has no directly assigned permissions.", description: "Summary of a server role without direct grants",
      })}</p>
      <details className="space-y-2 text-sm" onToggle={event => setOpen(event.currentTarget.open)}>
        <summary className="cursor-pointer">{intl.formatMessage(m.actionsCount, {count: actionCount})}</summary>
        {open && (!!direct.length || !contributions.length) && <GrantPermissionList grants={direct} />}
        {open && !!contributions.length && <section className="space-y-1 border-s border-border ps-3">
          <h4 className="font-medium">{intl.formatMessage({
            id: "web.access.template_grant_source", defaultMessage: "From approved templates", description: "Heading for the conditional permissions a template supplies to a server role",
          })}</h4>
          <p className="text-xs text-muted">{intl.formatMessage({
            id: "web.access.template_grant_scope", defaultMessage: "Each permission applies on servers running the matching approved template definition.", description: "Clarifies when the template contributions in a server role apply",
          })}</p>
          <GrantPermissionList grants={contributions} />
        </section>}
        <dl className="grid grid-cols-[auto_1fr] gap-x-2 gap-y-1 text-xs text-muted">
          <dt>{intl.formatMessage(m.roleId)}</dt><dd className="break-all font-mono">{role.id}</dd>
          {role.templateIdentity && <>
            <dt>{intl.formatMessage(m.template)}</dt><dd className="break-all font-mono">{role.templateIdentity}</dd>
          </>}
        </dl>
      </details>
      </div>
    </article>
  );
}

function RoleSnapshot({role}: {role: ServerRole | null}) {
  const intl = useOptionalIntl();
  return <div className="min-w-0 space-y-2">
    {role && <p>{intl.formatMessage(m.labelDetail, {label:role.name,detail:role.retired ? intl.formatMessage(m.retired) : role.id})}</p>}
    <GrantList grants={role?.grants} />
  </div>;
}

function sameGrants(a: Grant[], b: Grant[]) {
  const keys = new Set(a.map(grantOptionKey));
  return a.length === b.length && b.every(grant => keys.has(grantOptionKey(grant)));
}

function RoleForm({
  role,
  roles,
  readError,
  operation,
  actions,
  templateGrants,
  defaults,
  onDone,
}: {
  role?: ServerRole;
  roles: ServerRole[];
  readError: Error | null;
  operation: RoleOperation;
  actions: ServerAction[];
  templateGrants: Grant[];
  defaults?: DefaultServerRole;
  onDone: () => void;
}) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const [id, setID] = useState(role?.id ?? ""),
    [name, setName] = useState(role?.name ?? "");
  const [grants, setGrants] = useState<Grant[]>(role?.grants ?? []);
  const [resetDone, setResetDone] = useState(false);
  const atDefaults = !!defaults && name === defaults.name && sameGrants(grants, defaults.grants);
  const changesGrants = operation === "create" || operation === "edit";
  const proposal: RoleChange = changesGrants
    ? { operation, name, grants }
    : { operation };
  const currentRole = roles.find(item=>item.id===id);
  const duplicate = operation==="create" && (!!currentRole || permanentRoles.has(id));
  const changed = !!role && !sameDefinition(role,currentRole);
  const selection = changesGrants ? grantChoices(grants,actions,templateGrants,role?.grants) : [];
  const ready = !readError && !changed && !duplicate && canonicalActionName.test(id) &&
    !!selection && (!changesGrants || (!!name.trim() && [...name].length <= 128));
  const authority = JSON.stringify([ready,id,proposal,selection,role?.revision]);
  const preview = useScopePreview(authority,async()=>{
    if (!ready) throw new Error(intl.formatMessage(m.denied));
    const receipt = await serverRoles.preview(id,proposal);
    if (!matchesSharedReview(receipt,id,role,proposal)) throw new Error(intl.formatMessage({
      id:"web.access.scope_review_changed", defaultMessage:"The role or assignments changed. Check the latest details and preview again.",
      description:"The returned scoped role proposal or affected account count no longer matches the editor.",
    }));
    return receipt;
  });
  const save = useMutation({
    mutationFn: async () => {
      if (!ready || !preview.data?.preview) throw new Error(intl.formatMessage(m.denied));
      return serverRoles.save(id,proposal,preview.data.preview);
    },
    onError: ()=>preview.reset(),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: roleLibraryKey });
      onDone();
    },
  });
  const current = preview.data?.impact;
  const locked = !!readError || changed || preview.isPending || save.isPending;
  const countText = (value: RoleCoverageCount) => value.state === "unknown" || value.count === undefined
    ? intl.formatMessage({id:"web.access.scope_counts.unknown", defaultMessage:"Unknown", description:"Current server count cannot be verified."})
    : value.state === "partial"
      ? intl.formatMessage({id:"web.access.scope_counts.partial", defaultMessage:"At least {count, number}", description:"Only authorized matching servers that were verified are counted."},{count:value.count})
      : intl.formatNumber(value.count);
  return (
    <Card className="space-y-4 p-5">
      <h2 className="text-lg font-semibold">
        {role?.name ?? intl.formatMessage(m.newRole)}
      </h2>
      {operation === "retire" && <p className="text-sm text-muted">{intl.formatMessage({
        id: "web.access.retire_explanation", defaultMessage: "Retiring this role closes it to new assignments. People who already have it keep their access.", description: "Effect of retiring a reusable server role",
      })}</p>}
      {operation === "delete" && <p className="text-sm text-muted">{intl.formatMessage({
        id: "web.access.delete_explanation", defaultMessage: "Deletion permanently removes this role. First remove any assignments, scoped role definitions or blocks that reference it.", description: "Prerequisites and effect of deleting a server role",
      })}</p>}
      {changed && <p role="alert" className="text-danger">{intl.formatMessage({
        id:"web.access.scope_role_changed", defaultMessage:"This role changed while you were editing it. Cancel and reopen it to review the latest definition.",
        description:"A workload role has a different saved definition. The existing editor remains visible for reference.",
      })}</p>}
      {!current && changesGrants && (
        <fieldset disabled={locked} className="space-y-3">
          {operation === "create" && (
            <ClusterField label={intl.formatMessage(m.roleId)} hint={intl.formatMessage({
              id:"web.access.role_id_hint", defaultMessage:"Choose a permanent ID, such as backup-crew. Use up to 63 lowercase letters, numbers and internal hyphens.", description:"Allowed format of a custom server role identifier",
            })}>
              <Input
                fullWidth
                value={id}
                onChange={(e) => setID(e.target.value)}
              />
            </ClusterField>
          )}
          <label className="block text-sm">
            {intl.formatMessage(m.roleName)}
            <Input
              fullWidth
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <GrantEditor grants={grants} actions={actions} templateGrants={templateGrants} onChange={setGrants} disabled={locked} />
        </fieldset>
      )}
      {current && (
        <ImpactPanel title={intl.formatMessage(m.preview)}>
          <ImpactComparison before={<RoleSnapshot role={current.before} />} after={<RoleSnapshot role={current.after} />} />
          {current.directAssignments !== undefined && current.coveredServers && current.coveredAssignees && (
            <dl className="grid min-w-0 gap-2 sm:grid-cols-3">
              <CoverageCount label={intl.formatMessage({id:"web.access.role_count.direct",defaultMessage:"Direct assignments",description:"Exact number of stored assignments of this server role to people on specific servers."})} value={intl.formatNumber(current.directAssignments)} />
              <CoverageCount label={intl.formatMessage({id:"web.access.role_count.servers",defaultMessage:"Servers covered by this role",description:"Distinct current servers with a verified direct or inherited assignment."})} value={countText(current.coveredServers)} />
              <CoverageCount label={intl.formatMessage({id:"web.access.role_count.people",defaultMessage:"People covered by this role",description:"Distinct people with a verified direct or inherited assignment on a current server."})} value={countText(current.coveredAssignees)} />
            </dl>
          )}
          <div className="space-y-2">
            <h4 className="text-sm font-semibold">{intl.formatMessage(m.references)}</h4>
            {current.references?.length ? (
              <ul aria-label={intl.formatMessage(m.references)} className="divide-y divide-border rounded-lg border border-border">
                {current.references.map(reference => <li key={JSON.stringify(reference)} className="px-3 py-2.5">
                  <AssignmentIdentity reference={reference} />
                </li>)}
              </ul>
            ) : <p className="text-sm text-muted">{intl.formatMessage(m.none)}</p>}
          </div>
          {current.targets?.map((target) => (
            <div key={JSON.stringify([target.cluster, target.namespace, target.uid, target.userId])} className="min-w-0 space-y-2 rounded-lg border border-border p-3">
              <AssignmentIdentity reference={{...target, serverUid: target.uid}} />
              <PolicySubject target={target}/>
              <DecisionChanges changes={target.decisions} />
            </div>
          ))}
          {current.partial && <p>{intl.formatMessage({
            id: "web.access.partial_inventory",
            defaultMessage: "Some workload scopes are unavailable.",
            description: "The impact preview includes an unknown or offline scope",
          })}</p>}
          {current.future && (
            <p className="text-sm text-muted">{intl.formatMessage(m.future)}</p>
          )}
        </ImpactPanel>
      )}
      {(readError || preview.error || save.error) && (
        <p role="alert" className="text-danger">
          {(readError ?? save.error ?? preview.error)?.message}
        </p>
      )}
      <div className="flex flex-wrap items-center justify-end gap-2">
        {defaults && !current && <div className="me-auto flex flex-wrap items-center gap-2">
          <Button variant="ghost" isDisabled={locked || atDefaults} onPress={() => {
            setName(defaults.name);
            setGrants(defaults.grants);
            setResetDone(true);
          }}>{intl.formatMessage(m.resetToDefault)}</Button>
          <span role="status" className="text-xs text-muted">{resetDone && atDefaults && intl.formatMessage({
            id: "web.access.server_role_defaults_loaded", defaultMessage: "Defaults loaded. Preview and confirm to apply.",
            description: "Server role editor: note after Reset to default filled the form; nothing is saved yet",
          })}</span>
        </div>}
        <Button variant="ghost" isDisabled={save.isPending} onPress={onDone}>
          {intl.formatMessage(m.cancel)}
        </Button>
        {current && !save.error ? (
          <Button isDisabled={!ready || locked} onPress={() => save.mutate()}>
            {intl.formatMessage(m.confirm)}
          </Button>
        ) : (
          <Button
            isDisabled={!ready || locked}
            onPress={() => {
              save.reset();
              preview.mutate();
            }}
          >
            {intl.formatMessage(m.preview)}
          </Button>
        )}
      </div>
    </Card>
  );
}
