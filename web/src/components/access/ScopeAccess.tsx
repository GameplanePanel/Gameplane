import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Chip, Input } from "@heroui/react";
import { Shield, UserRound } from "lucide-react";
import { Namespaces } from "@/lib/endpoints";
import { KnownResourceField } from "./KnownResourceField";
import { AccessRow, SourceBadge } from "./AccessRow";
import { api, APIError } from "@/lib/api";
import { can, readableAccessScopes, useMe } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { DecisionChanges, type Change } from "./DecisionChanges";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import { CredentialImpact, type IssuanceEffect } from "./CredentialImpact";
import { ScopeCoverageTotals, type ScopeCounts } from "./ScopeCoverageTotals";
import type { Grant } from "@/lib/serverAccess";
import { ASSIGNED_SERVERS_ONLY, panelRoleLabel } from "@/lib/panelRole";
import { GrantList } from "./GrantEditor";
import { AccessSelect } from "./AccessSelect";
import { AccessAccountField, canLookupAccounts, isValidAccount, lookupAccount } from "./AccessAccountField";
import { AccessCheckbox } from "./AccessCheckbox";
import { matchesRoleSearch, RoleFilters, roleFilterLabels, serverRoleSource } from "./RoleFilters";
import { DutyPicker, groupsFromKeys } from "./DutyPicker";
import type { PermissionGroup } from "@/types";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";

interface Scope {
  cluster: string;
  namespace: string;
  registrationUid: string;
  namespaceUid?: string;
}
type ReviewScope = Pick<Scope, "registrationUid" | "namespaceUid">;
interface InheritedServerRole {
  id: string;
  name?: string;
  templateIdentity?: string;
  templateName?: string;
}
interface ScopeRole {
  name: string;
  description?: string;
  scope?: Scope;
  selections?: Record<string, string[]>;
  permissions: string[];
  serverRoles: (InheritedServerRole & {grants?: Grant[]})[];
}
interface Binding {
  userId: number;
  username: string;
  roleName: string;
  namespace: string;
  cluster: string;
  active: boolean;
  registrationUid?: string;
  namespaceUid?: string;
}
interface ScopeOptions {
  groups?: PermissionGroup[];
  unavailableSelections?: string[];
  selections?: Record<
    string,
    { id: string; name: string; namespace?: string }[]
  >;
  permissions: string[];
  serverRoles: InheritedServerRole[];
}
interface ScopeCoverage {
  counts?: ScopeCounts;
  credentials?: IssuanceEffect[];
  coverage?: {
    cluster: string;
    namespace: string;
    server: string;
    uid: string;
    beforeRoleIds: string[];
    afterRoleIds: string[];
    visibility?: {userId:number; change:Change}[];
  }[];
  targets?: {
    cluster: string;
    namespace: string;
    server: string;
    uid: string;
    userId: number;
    decisions: Change[];
  }[];
  partial?: boolean;
  future?: boolean;
}
interface RoleImpact extends ScopeCoverage {
  before?: ScopeRole;
  after?: ScopeRole;
  scope: Scope;
  assignments: number;
  preview: string;
}
interface BindingImpact extends ScopeCoverage {
  add?: ScopeRole;
  remove?: ScopeRole;
  scope: Scope;
  priorScope?: Scope;
  preview: string;
}
type Operation = "create" | "edit" | "delete";
const scopeRefreshInterval = 10_000;
const inheritedSources = ["builtin", "custom", "template"] as const;
const definitionSources = ["cluster", "namespace", "panel"] as const;
function definitionSource(role: ScopeRole) {
  return !role.scope ? "panel" : role.scope.namespace === "*" ? "cluster" : "namespace";
}
function definitionSourceLabel(intl: ReturnType<typeof useOptionalIntl>, source: typeof definitionSources[number]) {
  return intl.formatMessage({
    id:"web.access.definition_source",defaultMessage:"{source, select, panel {Panel roles} cluster {Cluster roles} other {Namespace roles}}",
    description:"Declaration scope of a role definition in a cluster",
  }, {source});
}
const refused = (error: unknown) => error instanceof APIError && (error.status === 401 || error.status === 403);
const canRefreshScope = (query: {state: {error: Error | null}}) => !refused(query.state.error);
const scopePolling = {
  retry: false,
  refetchInterval: (query: {state: {error: Error | null}}): number | false => canRefreshScope(query) ? scopeRefreshInterval : false,
  refetchOnWindowFocus: canRefreshScope,
  refetchOnReconnect: canRefreshScope,
};

function ScopeError({error, message, onRetry}:{error:Error; message?:string; onRetry?:()=>void}) {
  const intl=useOptionalIntl();
  return <div role="alert"><ErrorCard message={error instanceof APIError && error.args?.scopeInventory==="unknown"
    ? intl.formatMessage({id:"web.access.scope_counts.unverified",defaultMessage:"Current server counts are unknown. The workload identity must be verified before this change can be confirmed.",description:"The selected workload API is unreachable, so the panel cannot issue a confirmation for this scope."})
    : message ?? error.message} onRetry={onRetry}/></div>;
}

function Coverage({ impact }: { impact: ScopeCoverage }) {
  const intl = useOptionalIntl();
  const visible = new Set(impact.targets?.map((t) => t.uid));
  return (
    <section className="space-y-2">
      {!!impact.credentials?.length && <CredentialImpact effects={impact.credentials}/>}
      {impact.counts && <ScopeCoverageTotals counts={impact.counts}/>}
      {impact.targets && (
        <p>
          {intl.formatMessage(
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
        <div className="border-t border-border pt-2" key={t.uid}>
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
          key={t.uid + "/" + t.userId}
        >
          <strong className="break-words font-mono text-xs">
            {[t.cluster, t.namespace, t.server, t.uid, "#" + t.userId].join(
              " / ",
            )}
          </strong>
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

function RoleDetails({role, showName = true}: {role?: ScopeRole; showName?: boolean}) {
  const intl = useOptionalIntl();
  if (!role) return <p>{intl.formatMessage(m.none)}</p>;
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
          ?.map((r) => r.templateName ? intl.formatMessage(m.labelDetail, {label:r.name || r.id, detail:r.templateName}) : r.name || r.id)
          .join(", ") || intl.formatMessage(m.none)})}
      </p>
      {role.serverRoles?.map(r => !!r.grants?.length && (
        <details key={r.id} className="text-xs">
          <summary>{intl.formatMessage(m.labelDetail, {label: r.name || r.id, detail: intl.formatMessage(m.actionsCount, {count: r.grants.length})})}</summary>
          <GrantList grants={r.grants} />
        </details>
      ))}
      </details>
    </div>
  );
}

export function ScopeAccess({
  cluster,
  initialNamespace,
  initialUser,
  reviewId,
  reviewScope,
  onReviewClose,
  accessScopes,
}: {
  cluster: string;
  initialNamespace?: string;
  initialUser?: number;
  reviewId?: string;
  reviewScope?: ReviewScope;
  onReviewClose?: () => void;
  accessScopes?: string[];
}) {
  const intl = useOptionalIntl();
  const principal = useMe(scopeRefreshInterval);
  const linkedScopes = reviewId && initialNamespace ? [initialNamespace] : accessScopes;
  const declared = readableAccessScopes(principal.data, cluster, linkedScopes);
  // Older registries only projected grants. Include the linked scope after
  // checking the caller, and discover other managed namespaces when allowed.
  const legacy = linkedScopes === undefined && declared.includes("*");
  const inventory = useQuery({queryKey:["namespaces",cluster],queryFn:({signal})=>Namespaces.list(cluster,signal),
    enabled:legacy && can(principal.data,"servers:read","*",cluster),retry:false});
  const scopes = legacy ? readableAccessScopes(principal.data, cluster, [...new Set([
    ...declared, ...(initialNamespace ? [initialNamespace] : []), ...(inventory.data?.namespaces ?? []),
  ])]) : declared;
  const [chosen, setNamespace] = useState(initialNamespace);
  const namespace = reviewId ? initialNamespace : chosen ?? scopes[0];
  const canOpen = namespace && scopes.includes(namespace);
  if (principal.isPending) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  if (principal.isError) return <ErrorCard message={intl.formatMessage(m.denied)} onRetry={() => void principal.refetch()} />;
  if (reviewId && (!initialUser || !reviewScope?.registrationUid || principal.data?.role !== "admin" || !can(principal.data,"*")))
    return <ErrorCard message={intl.formatMessage(m.denied)} />;
  return (
    <section className="space-y-4">
      {!reviewId && scopes.length > 0 && (
        <div className="rounded-xl border border-border bg-surface p-4">
          <div className="max-w-sm">
            <KnownResourceField label={intl.formatMessage({id:"web.access.scope_picker",defaultMessage:"Access scope",description:"Select which part of a cluster to manage"})}
              value={canOpen ? namespace : ""} onChange={setNamespace}
              options={scopes.map(ns => ({id: ns, name: ns === "*" ? intl.formatMessage(m.clusterWide) : ns}))} />
          </div>
          <p className="mt-2 text-sm text-muted">{namespace === "*" ? intl.formatMessage({
            id:"web.access.whole_cluster_hint",defaultMessage:"A whole-cluster assignment applies across all managed namespaces on this cluster.",description:"Breadth of an assignment in the whole cluster"
          }) : intl.formatMessage({
            id:"web.access.namespace_hint",defaultMessage:"Roles and assignments apply within the selected namespace.",description:"Breadth of an assignment in a single namespace"
          })}</p>
        </div>
      )}
      {canOpen ? <ScopePanel
        key={JSON.stringify([cluster, namespace, initialUser, reviewId, reviewScope])}
        scope={{ cluster, namespace }}
        principal={principal}
        initialUser={initialUser}
        reviewId={reviewId}
        reviewScope={reviewScope}
        onReviewClose={onReviewClose}
      /> : <ErrorCard message={intl.formatMessage({id:"web.access.scope_unavailable",defaultMessage:"You don’t have access to roles or assignments in this scope.",description:"Selected scope cannot be opened by this person"})}/>}
    </section>
  );
}
function ScopePanel({
  scope,
  principal,
  initialUser,
  reviewId,
  reviewScope,
  onReviewClose,
}: {
  scope: Pick<Scope, "cluster" | "namespace">;
  principal: ReturnType<typeof useMe>;
  initialUser?: number;
  reviewId?: string;
  reviewScope?: ReviewScope;
  onReviewClose?: () => void;
}) {
  const intl = useOptionalIntl(), qc = useQueryClient();
  const { cluster, namespace } = scope;
  const query = "?namespace=" + encodeURIComponent(namespace);
  const allowed = (key: string) => !principal.isError && can(principal.data, key, namespace, cluster);
  const scopeKey = ["access", "scope", cluster, namespace];
  const [edit, setEdit] = useState<{ role?: ScopeRole; operation: Operation }>();
  const [roleSearch, setRoleSearch] = useState("");
  const [roleSource, setRoleSource] = useState("all");
  const roles = useQuery({
    queryKey: [...scopeKey, "roles"],
    queryFn: () => api<ScopeRole[]>("/scope-roles" + query, { cluster }),
    enabled: allowed("scopeRoles:read"),
    ...scopePolling,
  });
  const options = useQuery<ScopeOptions>({
    queryKey: [...scopeKey, "options"],
    queryFn: () =>
      api<ScopeOptions>("/scope-roles/options" + query, { cluster }),
    enabled:
      !!edit && edit.operation !== "delete" && allowed("scopeRoles:read") && allowed("scopeRoles:" + edit.operation),
    ...scopePolling,
    refetchInterval: query => canRefreshScope(query) && !query.state.data?.unavailableSelections?.length ? scopeRefreshInterval : false,
  });
  const bindings = useQuery({
    queryKey: [...scopeKey, "bindings"],
    queryFn: () => api<Binding[]>("/scope-bindings" + query, { cluster }),
    enabled: allowed("bindings:read"),
    ...scopePolling,
  });
  const availableRoles = roles.isError || !allowed("scopeRoles:read") ? undefined : roles.data?.filter(role => role.name !== ASSIGNED_SERVERS_ONLY);
  const definitionGroups = definitionSources.map(origin => {
    const name = definitionSourceLabel(intl, origin);
    const visible = (availableRoles ?? []).filter(role => {
      if (definitionSource(role) !== origin) return false;
      const inherited = role.serverRoles ?? [];
      if (roleSource !== "all" && origin !== roleSource && !inherited.some(r => serverRoleSource(r) === roleSource)) return false;
      return matchesRoleSearch(roleSearch, intl.locale, [role.name, panelRoleLabel(intl, role.name), role.description, name,
        ...(role.permissions ?? []), ...inherited.flatMap(r => [r.name, r.templateName, intl.formatMessage(roleFilterLabels[serverRoleSource(r)])])]);
    });
    return {id:origin, name, roles:visible};
  });
  const definitionFilters = [...definitionGroups.map(({id,name}) => ({id,name})), ...inheritedSources.map(source => ({
    id:source, name:intl.formatMessage({
      id:"web.access.definition_inherits_source",defaultMessage:"{source, select, builtin {Inherits built-in server roles} custom {Inherits custom roles} other {Inherits template roles}}",
      description:"Filter role definitions by the origin of the server roles they include",
    }, {source}),
  }))];
  const availableOptions = options.isError ? undefined : options.data;
  const visibleBindings = bindings.isError || !allowed("bindings:read") ? undefined : bindings.data?.filter((binding) => initialUser === undefined || binding.userId === initialUser);
  const [assignment, setAssignment] = useState<
    | {
        role?: string;
        userId?: number;
        operation: "assign" | "revoke";
        rebind?: boolean;
        namespace?: string;
        binding?: Binding;
      }
    | undefined
  >(reviewId ? { operation: "assign" } : undefined);
  const currentRole = edit?.role && availableRoles?.find((r) => r.name === edit.role?.name);
  const canEdit =
    !!edit &&
    allowed("scopeRoles:" + edit.operation) &&
    !!availableRoles &&
    (!edit.role || !!currentRole);
  const currentBinding = assignment?.binding;
  const canLookup = !principal.isError && canLookupAccounts(principal.data);
  const bindingStillCurrent =
    !currentBinding ||
    visibleBindings?.some(
      (b) =>
        b.userId === currentBinding.userId &&
        b.roleName === currentBinding.roleName &&
        b.cluster === currentBinding.cluster &&
        b.namespace === currentBinding.namespace &&
        b.registrationUid === currentBinding.registrationUid &&
        b.namespaceUid === currentBinding.namespaceUid &&
        b.active === currentBinding.active,
    );
  const mayRebind =
    !principal.isError &&
    can(principal.data, "*") &&
    allowed("bindings:assign") &&
    allowed("bindings:revoke") &&
    !!availableRoles;
  const canBind =
    !!assignment &&
    allowed("bindings:" + assignment.operation) &&
    !!availableRoles &&
    !!visibleBindings &&
    (!assignment.rebind || mayRebind) &&
    bindingStillCurrent;
  if (edit && !canEdit) setEdit(undefined);
  if (
    assignment &&
    !canBind &&
    (principal.isError || (!principal.isPending && !roles.isLoading && !bindings.isLoading))
  ) setAssignment(undefined);
  async function refresh() {
    await qc.invalidateQueries({ queryKey: ["access"] });
    if (reviewId) onReviewClose?.();
    setEdit(undefined);
    setAssignment(undefined);
  }
  if (edit && canEdit && edit.operation !== "delete" && !availableOptions) {
    return <div className="space-y-3">
      {options.error
        ? <ScopeError error={options.error} message={intl.formatMessage({
            id:"web.access.role_options_unavailable",defaultMessage:"The panel couldn’t load the permissions and server roles you can grant in this scope.",description:"Editor choices could not be verified for the selected cluster and namespace"
          })} onRetry={() => void options.refetch()} />
        : <LoadingCard message={intl.formatMessage(m.loading)} />}
      <Button size="sm" variant="ghost" onPress={() => setEdit(undefined)}>{intl.formatMessage(m.cancel)}</Button>
    </div>;
  }
  if (edit && canEdit)
    return (
      <ScopeRoleForm
        {...edit}
        key={JSON.stringify(currentRole ?? "new")}
        role={currentRole}
        cluster={cluster}
        namespace={namespace}
        options={availableOptions}
        onReloadOptions={() => void options.refetch()}
        onCancel={() => setEdit(undefined)}
        onSave={refresh}
      />
    );
  if (assignment && canBind)
    return (
      <BindingForm
        key={JSON.stringify([assignment.operation, assignment.userId ?? initialUser, canLookup])}
        {...assignment}
        userId={assignment.userId ?? initialUser}
        username={currentBinding?.username ?? visibleBindings?.find((b) => b.userId === initialUser)?.username}
        canLookup={canLookup}
        reviewId={reviewId}
        reviewScope={reviewScope}
        roles={availableRoles ?? []}
        cluster={cluster}
        namespace={assignment.namespace ?? namespace}
        onCancel={() => reviewId ? onReviewClose?.() : setAssignment(undefined)}
        onSave={refresh}
      />
    );
  if (reviewId) {
    if (roles.isLoading || bindings.isLoading) return <LoadingCard message={intl.formatMessage(m.loading)} />;
    return <ErrorCard message={intl.formatMessage(m.denied)} />;
  }
  return (
    <div className="space-y-4">
      {(bindings.error || roles.error) && (
        <ScopeError error={(bindings.error ?? roles.error)!}
          message={refused(bindings.error ?? roles.error) ? intl.formatMessage({
            id:"web.access.scope_read_refused", defaultMessage:"The panel was denied access to {resource} in this scope. Check your role and the cluster connection, then retry.", description:"The server refused a scope read. Resource identifies which section is unavailable"
          }, {resource: bindings.error && roles.error ? intl.formatMessage({
            id:"web.access.scope_read_both",defaultMessage:"role assignments and definitions",description:"Role assignments and definitions as a phrase in the scope error"
          }) : bindings.error ? intl.formatMessage({
            id:"web.access.scope_read_assignments",defaultMessage:"role assignments",description:"Role assignments as a phrase in the scope error"
          }) : intl.formatMessage({
            id:"web.access.scope_read_definitions",defaultMessage:"role definitions",description:"Role definitions as a phrase in the scope error"
          })}) : undefined}
          onRetry={() => {
            if (roles.error && allowed("scopeRoles:read")) void roles.refetch();
            if (bindings.error && allowed("bindings:read")) void bindings.refetch();
          }} />
      )}
      {allowed("bindings:read") && (
        <Card className="space-y-3 p-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
            <h3 className="font-semibold">
              {intl.formatMessage(m.assignments)}
            </h3>
            <p className="mt-1 text-sm text-muted">{intl.formatMessage({id:"web.access.assignments_hint",defaultMessage:"See who has a role here and where their access applies.",description:"Scope assignment list explanation"})}</p>
            </div>
            {allowed("bindings:assign") && availableRoles && visibleBindings && (
              <Button
                size="sm"
                variant="outline"
                onPress={() => setAssignment({ operation: "assign" })}
              >
                {intl.formatMessage({
                  id: "web.access.assign_role",
                  defaultMessage: "Assign role",
                  description:
                    "Start assigning a workload role to an explicit person",
                })}
              </Button>
            )}
          </div>
          {bindings.isLoading && <p role="status">{intl.formatMessage(m.loading)}</p>}
          <ul className="divide-y divide-border">{visibleBindings?.map((b) => (
            <AccessRow key={[b.userId, b.roleName, b.namespace].join("/")}
              label={b.username} icon={UserRound}
              badge={<Chip size="sm" variant="soft">{panelRoleLabel(intl,b.roleName)}</Chip>}
              actions={<>
              {allowed("bindings:revoke") && availableRoles && (
                <Button
                  size="sm"
                  variant="ghost"
                  onPress={() =>
                    setAssignment({
                      operation: "revoke",
                      binding: b,
                      userId: b.userId,
                      namespace: b.namespace,
                      role: b.roleName,
                    })
                  }
                >
                  {intl.formatMessage(m.remove)}
                </Button>
              )}
              {!b.active && mayRebind && b.roleName !== ASSIGNED_SERVERS_ONLY && (
                  <Button
                    size="sm"
                    variant="outline"
                    onPress={() =>
                      setAssignment({
                        operation: "assign",
                        binding:b,
                        userId: b.userId,
                        namespace: b.namespace,
                        role: b.roleName,
                        rebind: true,
                      })
                    }
                  >
                    {intl.formatMessage({
                      id: "web.access.rebind",
                      defaultMessage: "Rebind",
                      description:
                        "Review and bind a stale assignment to a new workload identity",
                    })}
                  </Button>
                )}
              </>}>
              <p className="text-xs text-muted">{b.namespace === "*" ? intl.formatMessage(m.clusterWide) : b.namespace}
                {!b.active && <span className="ms-2 text-warning">{intl.formatMessage({id:"web.access.assignment_inactive",defaultMessage:"Inactive",description:"Binding belongs to a previous registration or namespace identity"})}</span>}
              </p>
            </AccessRow>
          ))}</ul>
          {visibleBindings?.length === 0 && <p className="border-t border-border pt-3 text-sm text-muted">{intl.formatMessage({id:"web.access.no_scope_assignments",defaultMessage:"No role assignments in this scope.",description:"A successfully loaded scope has no matching role assignments"})}</p>}
        </Card>
      )}
      {allowed("scopeRoles:read") && (
        <Card className="space-y-3 p-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
            <h3 className="font-semibold">
              {intl.formatMessage(m.scopeRoles)}
            </h3>
            <p className="mt-1 text-sm text-muted">{intl.formatMessage({id:"web.access.definitions_hint",defaultMessage:"A role groups permissions and server roles you can assign to people in this scope.",description:"Explanation of a scope role definition"})}</p>
            </div>
            {allowed("scopeRoles:create") && availableRoles && (
              <Button
                size="sm"
                variant="outline"
                onPress={() => setEdit({ operation: "create" })}
              >
                {intl.formatMessage(m.newRole)}
              </Button>
            )}
          </div>
          {roles.isLoading && <p role="status">{intl.formatMessage(m.loading)}</p>}
          {!!availableRoles?.length && <RoleFilters search={roleSearch} onSearch={setRoleSearch} source={roleSource}
            onSource={setRoleSource} sources={definitionFilters} />}
          {definitionGroups.filter(group => group.roles.length).map(group => <section key={group.id} aria-label={group.name}>
            <h4 className="pb-1 text-sm font-semibold text-muted">{group.name}</h4>
            <ul className="divide-y divide-border border-t border-border">{group.roles.map((r) => (
            <AccessRow key={r.name} label={panelRoleLabel(intl,r.name)} icon={Shield}
              badge={<SourceBadge kind={group.id} />}
              actions={r.scope?.cluster === cluster && r.scope.namespace === namespace && <>
                    {allowed("scopeRoles:edit") && (
                      <Button
                        size="sm"
                        variant="outline"
                        onPress={() => setEdit({ role: r, operation: "edit" })}
                      >
                        {intl.formatMessage(m.edit)}
                      </Button>
                    )}
                    {allowed("scopeRoles:delete") && (
                      <Button
                        size="sm"
                        variant="ghost"
                        onPress={() =>
                          setEdit({ role: r, operation: "delete" })
                        }
                      >
                        {intl.formatMessage(m.delete)}
                      </Button>
                    )}
              </>}>
              <RoleDetails role={r} showName={false}/>
            </AccessRow>
          ))}</ul></section>)}
          {!!availableRoles?.length && !definitionGroups.some(group => group.roles.length) && <p role="status" className="text-sm text-muted">{intl.formatMessage(roleFilterLabels.noMatches)}</p>}
          {availableRoles?.length === 0 && <p className="border-t border-border pt-3 text-sm text-muted">{intl.formatMessage({id:"web.access.no_scope_roles",defaultMessage:"No roles are available to assign in this scope.",description:"A successfully loaded scope has no eligible roles"})}</p>}
        </Card>
      )}
      {!(allowed("scopeRoles:read") || allowed("bindings:read")) && (
        <p>{intl.formatMessage(m.denied)}</p>
      )}
    </div>
  );
}

interface EditorProps {
  cluster: string;
  namespace: string;
  onCancel: () => void;
  onSave: () => Promise<void>;
}
// Refetches may return new object instances for the same authoring options.
// Retain the reviewed receipt only for the selected role and relevant choices.
function useScopePreview<T>(authority: string, load: () => Promise<T>) {
  const result = useMutation({ mutationFn: load });
  const [reviewed, setReviewed] = useState<string>();
  const { data, reset } = result;
  useEffect(() => {
    if (data && authority !== reviewed) reset();
  }, [authority, reviewed, data, reset]);
  return {
    ...result,
    data: authority === reviewed ? data : undefined,
    mutate: () => {
      setReviewed(authority);
      result.mutate();
    },
  };
}
function ScopeRoleForm({
  cluster,
  namespace,
  role,
  operation,
  options,
  onReloadOptions,
  onCancel,
  onSave,
}: EditorProps & {
  role?: ScopeRole;
  operation: Operation;
  options?: ScopeOptions;
  onReloadOptions: () => void;
}) {
  const intl = useOptionalIntl();
  const [name, setName] = useState(role?.name ?? ""),
    [description, setDescription] = useState(role?.description ?? "");
  const [permissions, setPermissions] = useState<string[]>(
      role?.permissions ?? [],
    ),
    [serverRoleIds, setServerRoleIds] = useState<string[]>(
      (role?.serverRoles ?? []).map((r) => r.id),
    );
  const [selections, setSelections] = useState<Record<string, string[]>>(
    role?.selections ?? {},
  );
  const body = {
    name,
    description,
    permissions,
    serverRoleIds,
    operation,
    selections: Object.fromEntries(
      Object.entries(selections).filter(([k]) => permissions.includes(k)),
    ),
  };
  const unavailable = options?.unavailableSelections ?? [];
  const unavailableRequested = operation !== "delete" && permissions.some(key => unavailable.includes(key));
  const dutyLabels = options?.groups?.flatMap(group => group.permissions);
  const query = "?namespace=" + encodeURIComponent(namespace);
  const availableSelection = JSON.stringify([
    unavailableRequested,
    permissions.map((k) => options?.permissions.includes(k)),
    serverRoleIds.map((id) => options?.serverRoles.find((r) => r.id === id)),
    Object.entries(body.selections).map(([k, ids]) =>
      ids.map((id) => options?.selections?.[k]?.find((o) => o.id === id)),
    ),
  ]);
  const preview = useScopePreview(availableSelection, () =>
    api<RoleImpact>("/scope-roles/preview" + query, {
      cluster,
      method: "POST",
      body,
    }),
  );
  const save = useMutation({
    mutationFn: () => {
      const path =
        "/scope-roles" +
        (operation === "create" ? "" : "/" + encodeURIComponent(name)) +
        query;
      return api(
        operation === "delete"
          ? path + "&preview=" + encodeURIComponent(preview.data!.preview)
          : path,
        {
          cluster,
          method:
            operation === "create"
              ? "POST"
              : operation === "edit"
                ? "PUT"
                : "DELETE",
          body:
            operation === "delete"
              ? undefined
              : { ...body, preview: preview.data!.preview },
        },
      );
    },
    onSuccess: onSave,
    onError: (err)=>{if(err instanceof APIError && [401,403,409].includes(err.status)) preview.reset()},
  });
  const flip = (a: string[], id: string) =>
    a.includes(id) ? a.filter((k) => k !== id) : [...a, id];
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">
        {role?.name ?? intl.formatMessage(m.newRole)}
      </h3>
      <p className="font-mono text-sm">
        {[cluster, namespace].join(" / ")}
      </p>
      {!preview.data && operation !== "delete" && (
        <fieldset disabled={preview.isPending} className="space-y-3">
          <ClusterField label={intl.formatMessage(m.roleName)}>
            <Input
              value={name}
              disabled={!!role}
              onChange={(e) => setName(e.target.value)}
            />
          </ClusterField>
          <ClusterField label={intl.formatMessage({
              id: "web.access.description",
              defaultMessage: "Description",
              description: "Description of a role's intended duties",
            })}>
            <Input
              value={description}
              onChange={(e) => setDescription(e.target.value)}
            />
          </ClusterField>
          <fieldset>
            <legend>{intl.formatMessage(m.duties)}</legend>
            {unavailable.length > 0 && <div role="status" className="mb-2 rounded-md border border-warning p-3 text-sm">
              <p>{intl.formatMessage({id:"web.access.scope_choices_denied",defaultMessage:"The cluster connection can’t read the choices for {permissions}. Other permissions are available.",description:"Some selected-target inventories were refused by the cluster credential"}, {
                permissions: intl.formatList(unavailable.map(key => dutyLabels?.find(duty => duty.key === key)?.label ?? key)),
              })}</p>
              <Button size="sm" variant="ghost" onPress={onReloadOptions}>{intl.formatMessage({ id: "web.components.ui.error_card.retry", defaultMessage: "Retry", description: "Error card: button that retries the failed request; keep it short" })}</Button>
            </div>}
            <DutyPicker groups={options?.groups ?? groupsFromKeys(options?.permissions ?? [])}
              permissions={permissions} disabled={preview.isPending} onChange={setPermissions} />
          </fieldset>
          {permissions.map(
            (k) =>
              options?.selections?.[k] && (
                <fieldset key={k}>
                  <legend className="font-mono text-sm">{k}</legend>
                  {options.selections[k].map((item) => (
                    <AccessCheckbox key={item.id}
                        disabled={preview.isPending}
                        selected={(selections[k] ?? []).includes(item.id)}
                        onChange={() =>
                          setSelections({
                            ...selections,
                            [k]: flip(selections[k] ?? [], item.id),
                          })
                        }
                      >
                      {item.name}
                      <span className="ml-2 text-xs text-muted">{[item.namespace, item.id].filter(Boolean).join(" / ")}</span>
                    </AccessCheckbox>
                  ))}
                </fieldset>
              ),
          )}
          <InheritedRolePicker roles={options?.serverRoles ?? []} selected={serverRoleIds} disabled={preview.isPending}
            onToggle={id => setServerRoleIds(current => flip(current,id))} />
        </fieldset>
      )}
      {preview.data && (
        <ImpactPanel title={intl.formatMessage(m.preview)}>
          <ImpactComparison before={<RoleDetails role={preview.data.before} />} after={<RoleDetails role={preview.data.after} />} />
          <p>
            {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.assignments),detail:preview.data.assignments})}
          </p>
          <Coverage impact={preview.data} />
        </ImpactPanel>
      )}
      <EditorFooter
        error={save.error ?? preview.error}
        destructive={operation === "delete"}
        busy={preview.isPending || save.isPending}
        ready={!!preview.data && !save.error}
        disabled={!name || unavailableRequested}
        onCancel={onCancel}
        onPreview={() => {
          save.reset();
          preview.mutate();
        }}
        onSave={() => save.mutate()}
      />
    </Card>
  );
}
function InheritedRolePicker({roles, selected, disabled, onToggle}: {
  roles: InheritedServerRole[]; selected: string[]; disabled: boolean; onToggle: (id:string) => void;
}) {
  const intl = useOptionalIntl();
  const [search, setSearch] = useState("");
  const [source, setSource] = useState("all");
  const groups = inheritedSources.map(id => {
    const name = intl.formatMessage(roleFilterLabels[id]);
    return {id, name, roles:roles.filter(role =>
      (source === "all" || source === id) && serverRoleSource(role) === id &&
      matchesRoleSearch(search, intl.locale, [role.name || role.id, role.templateName, name]))};
  });
  return <fieldset className="min-w-0 space-y-3">
    <legend className="font-semibold">{intl.formatMessage(m.inheritedRoles)}</legend>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <p className="text-sm text-muted">{intl.formatMessage({
        id:"web.access.inherited_picker_hint",defaultMessage:"People assigned this role receive the selected server roles on matching servers.",
        description:"How a cluster role passes on server permissions",
      })}</p>
      <Chip size="sm" variant="soft">{intl.formatMessage({
        id:"web.access.inherited_picker_selected",defaultMessage:"{count, plural, one {# role selected} other {# roles selected}}",
        description:"Full number of inherited server roles selected, including filtered-out roles",
      }, {count:selected.length})}</Chip>
    </div>
    {!!roles.length && <RoleFilters search={search} onSearch={setSearch} source={source} onSource={setSource} sources={groups.map(({id,name}) => ({id,name}))} />}
    {groups.filter(group => group.roles.length).map(group => <section className="rounded-lg border border-border" key={group.id} aria-label={group.name}>
      <h4 className="border-b border-border px-3 py-2 text-sm font-semibold">{group.name}</h4>
      <div className="divide-y divide-border px-3">{group.roles.map(role => <div key={role.id} className="py-1">
        <AccessCheckbox selected={selected.includes(role.id)} onChange={() => onToggle(role.id)} disabled={disabled} description={role.templateName}>
          {role.name || role.id}
        </AccessCheckbox>
      </div>)}</div>
    </section>)}
    {roles.length > 0 && !groups.some(group => group.roles.length) && <p role="status" className="text-sm text-muted">{intl.formatMessage(roleFilterLabels.noMatches)}</p>}
    {!roles.length && <p className="text-sm text-muted">{intl.formatMessage(m.none)}</p>}
  </fieldset>;
}

export function BindingForm({
  cluster,
  namespace,
  userId,
  username,
  canLookup = false,
  role,
  operation,
  rebind,
  reviewId,
  reviewScope,
  roles,
  onCancel,
  onSave,
}: EditorProps & {
  userId?: number;
  username?: string;
  canLookup?: boolean;
  role?: string;
  operation: "assign" | "revoke";
  rebind?: boolean;
  reviewId?: string;
  reviewScope?: ReviewScope;
  roles: ScopeRole[];
}) {
  const intl = useOptionalIntl();
  const [subject, setSubject] = useState(""),
    [selected, setSelected] = useState(role ?? "");
  const lookupByName = userId === undefined && canLookup;
  const validSubject = userId !== undefined || isValidAccount(subject, lookupByName);
  const body = {
    roleName: selected,
    namespace,
    cluster,
    kind: "workload",
    operation,
    rebind,
    reviewId,
  };
  const authority = JSON.stringify([cluster, namespace, userId, lookupByName, subject, selected, roles.find(r => r.name === selected), reviewId, reviewScope]);
  const preview = useScopePreview(authority, async () => {
    const account = lookupByName
      ? await lookupAccount(subject)
      : {id: userId ?? Number(subject), username};
    if (!Number.isSafeInteger(account.id) || account.id <= 0) throw new Error(intl.formatMessage(m.denied));
    const impact = await api<BindingImpact>(`/users/${account.id}/bindings/preview`, {method: "POST", cluster, body});
    if (!impact.preview || impact.scope.cluster !== cluster || impact.scope.namespace !== namespace ||
        (reviewId && (!reviewScope || impact.scope.registrationUid !== reviewScope.registrationUid ||
          (impact.scope.namespaceUid ?? "") !== (reviewScope.namespaceUid ?? "")))) throw new Error(intl.formatMessage(m.denied));
    return {...impact, account};
  });
  const save = useMutation({
    mutationFn: () => {
      const path = `/users/${preview.data!.account.id}/bindings`;
      return operation === "revoke"
        ? api(
            path +
              "/" +
              encodeURIComponent(selected) +
              "/" +
              encodeURIComponent(namespace) +
              "?kind=workload&cluster=" +
              encodeURIComponent(cluster) +
              "&preview=" +
              encodeURIComponent(preview.data!.preview),
            { method: "DELETE", cluster },
          )
        : api(path, {
            method: "POST",
            cluster,
            body: { ...body, preview: preview.data!.preview },
          });
    },
    onSuccess: onSave,
    onError: (err)=>{if(err instanceof APIError && [401,403,409].includes(err.status)) preview.reset()},
  });
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">{intl.formatMessage(m.assignments)}</h3>
      <p className="text-sm text-muted">
        {[cluster, namespace === "*" ? intl.formatMessage(m.clusterWide) : namespace].join(" / ")}
      </p>
      {!preview.data && (
        <fieldset disabled={preview.isPending} className="space-y-3">
          {userId !== undefined ? (
            <p className="font-medium">{username ?? intl.formatMessage(m.accountNumber, {id: userId})}</p>
          ) : (
            <AccessAccountField byName={lookupByName} value={subject} onChange={setSubject} />
          )}
          <AccessSelect label={intl.formatMessage(m.roleName)} value={selected} onChange={setSelected}
            disabled={role !== undefined || preview.isPending}
            placeholder={intl.formatMessage({
                  id: "web.access.choose_access",
                  defaultMessage: "Choose access",
                  description: "Placeholder before selecting a person's access",
            })}
            options={(role && !roles.some((r) => r.name === role) ? [{name: role}, ...roles] : roles)
              .map(({name}) => ({id: name, name: panelRoleLabel(intl, name)}))} />
        </fieldset>
      )}
      {preview.data && (
        <ImpactPanel title={intl.formatMessage(m.preview)}
          subtitle={intl.formatMessage(m.labelDetail, {
            label: preview.data.account.username ?? intl.formatMessage(m.accountNumber, {id: preview.data.account.id}),
            detail: panelRoleLabel(intl, selected),
          })}>
          <p className="font-mono text-xs">
            {[
              preview.data.scope.registrationUid,
              preview.data.scope.namespaceUid,
            ]
              .filter(Boolean)
              .join(" / ")}
          </p>
          <ImpactComparison before={<RoleDetails role={preview.data.remove} />} after={<RoleDetails role={preview.data.add} />} />
          <Coverage impact={preview.data} />
        </ImpactPanel>
      )}
      <EditorFooter
        ready={!!preview.data && !save.error}
        busy={preview.isPending || save.isPending}
        destructive={operation === "revoke"}
        disabled={!selected || !validSubject || (operation === "assign" && !roles.some(r => r.name === selected))}
        error={save.error ?? preview.error}
        onPreview={() => {
          save.reset();
          preview.mutate();
        }}
        onSave={() => save.mutate()}
        onCancel={onCancel}
      />
    </Card>
  );
}
export function EditorFooter({
  ready,
  busy,
  disabled,
  destructive,
  error,
  onPreview,
  onSave,
  onCancel,
}: {
  ready: boolean;
  busy: boolean;
  disabled?: boolean;
  destructive?: boolean;
  error: Error | null;
  onPreview: () => void;
  onSave: () => void;
  onCancel: () => void;
}) {
  const intl = useOptionalIntl();
  return (
    <>
      {error && <ScopeError error={error}/>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="ghost" isDisabled={busy} onPress={onCancel}>
          {intl.formatMessage(m.cancel)}
        </Button>
        <Button
          size="sm"
          variant={ready && destructive ? "danger" : "primary"}
          isDisabled={busy || disabled}
          onPress={ready ? onSave : onPreview}
        >
          {intl.formatMessage(ready ? m.confirm : m.preview)}
        </Button>
      </div>
    </>
  );
}
