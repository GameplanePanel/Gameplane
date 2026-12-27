import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Chip } from "@heroui/react";
import { Shield, UserRound } from "lucide-react";
import { Namespaces } from "@/lib/endpoints";
import { KnownResourceField } from "./KnownResourceField";
import { AccessRow, SourceBadge } from "./AccessRow";
import { api } from "@/lib/api";
import { can, readableAccessScopes, identityDenied, useMe } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { ASSIGNED_SERVERS_ONLY, panelRoleLabel } from "@/lib/panelRole";
import { matchesRoleSearch, RoleFilters, roleFilterLabels, serverRoleSource } from "./RoleFilters";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { RoleDetails } from "./ScopeImpact";
import { ScopeError } from "./EditorFooter";
import { ScopeRoleForm } from "./ScopeRoleForm";
import { useBindingEditor } from "./useBindingEditor";
import { canRefreshScope, pauseOnRefresh, refused, scopePolling, scopeRolesQuery } from "./scopeQueries";
import { inheritedSources, scopeRefreshInterval, sameIdentity, verifiedScope, type Binding, type Operation, type ReviewScope, type Scope, type ScopeOptions, type ScopeRole } from "./scopeTypes";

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
  const inventory = useQuery({queryKey:["namespaces",cluster,principal.data?.id],queryFn:({signal})=>Namespaces.list(cluster,signal),
    enabled:legacy && !identityDenied(principal.error) && can(principal.data,"servers:read","*",cluster),retry:false});
  const scopes = legacy ? readableAccessScopes(principal.data, cluster, [...new Set([
    ...declared, ...(initialNamespace ? [initialNamespace] : []), ...(!inventory.isError && can(principal.data,"servers:read","*",cluster) ? inventory.data?.namespaces ?? [] : []),
  ])]) : declared;
  const [chosen, setNamespace] = useState(initialNamespace);
  const namespace = reviewId ? initialNamespace : chosen ?? scopes[0];
  const canOpen = namespace && scopes.includes(namespace);
  if (principal.isPending) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  if (!principal.data || identityDenied(principal.error)) return <ErrorCard message={intl.formatMessage(m.denied)} onRetry={() => void principal.refetch()} />;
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
        key={JSON.stringify([principal.data.id, cluster, namespace, initialUser, reviewId, reviewScope])}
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
  const allowed = (key: string) => !identityDenied(principal.error) && can(principal.data, key, namespace, cluster);
  const scopeKey = ["access", "scope", cluster, namespace, principal.data?.id];
  const [edit, setEdit] = useState<{ role?: ScopeRole; operation: Operation }>();
  const [roleSearch, setRoleSearch] = useState("");
  const [roleSource, setRoleSource] = useState("all");
  const roles = useQuery({
    ...scopeRolesQuery(cluster, namespace, principal.data?.id),
    enabled: allowed("scopeRoles:read"),
  });
  const options = useQuery<ScopeOptions>({
    queryKey: [...scopeKey, "options"],
    queryFn: ({signal}) => api<ScopeOptions>("/scope-roles/options" + query, { cluster, signal }),
    enabled:
      !!edit && edit.operation !== "delete" && allowed("scopeRoles:read") && allowed("scopeRoles:" + edit.operation),
    ...scopePolling,
    refetchInterval: query => canRefreshScope(query) && !query.state.data?.unavailableSelections?.length ? scopeRefreshInterval : false,
  });
  const bindings = useQuery({
    queryKey: [...scopeKey, "bindings"],
    queryFn: ({signal}) => api<Binding[]>("/scope-bindings" + query, { cluster, signal }),
    enabled: allowed("bindings:read"),
    ...scopePolling,
  });
  const rolesPause = pauseOnRefresh(roles);
  const draftRoles = !allowed("scopeRoles:read") || (roles.isError && !rolesPause)
    ? undefined : roles.data?.filter(role => role.name !== ASSIGNED_SERVERS_ONLY);
  const availableRoles = roles.isError ? undefined : draftRoles;
  const definitionGroups = definitionSources.map(origin => {
    const name = definitionSourceLabel(intl, origin);
    const visible = (availableRoles ?? []).filter(role => {
      if (definitionSource(role) !== origin) return false;
      const inherited = role.serverRoles ?? [];
      if (roleSource !== "all" && origin !== roleSource && !inherited.some(r => serverRoleSource(r) === roleSource)) return false;
      return matchesRoleSearch(roleSearch, intl.locale, [role.name, panelRoleLabel(intl, role.name), role.description, name,
        ...(role.permissions ?? []), ...inherited.flatMap(r => [r.id, r.name, r.templateName, intl.formatMessage(roleFilterLabels[serverRoleSource(r)])])]);
    });
    return {id:origin, name, roles:visible};
  });
  const definitionFilters = [...definitionGroups.map(({id,name}) => ({id,name})), ...inheritedSources.map(source => ({
    id:source, name:intl.formatMessage({
      id:"web.access.definition_inherits_source",defaultMessage:"{source, select, builtin {Inherits built-in server roles} custom {Inherits custom roles} other {Inherits template roles}}",
      description:"Filter role definitions by the origin of the server roles they include",
    }, {source}),
  }))];
  const bindingsPause = pauseOnRefresh(bindings);
  const draftBindings = !allowed("bindings:read") || (bindings.isError && !bindingsPause) ? undefined :
    bindings.data?.filter(b => b.cluster === cluster && (namespace === "*" || b.namespace === namespace) &&
      (initialUser === undefined || b.userId === initialUser));
  const visibleBindings = bindings.isError ? undefined : draftBindings;
  const assignment = useBindingEditor(principal.data, draftBindings, {
    cluster, namespace, initialUser, roles: draftRoles, rolesPause, reviewId, reviewScope, onReviewClose,
  }, bindingsPause);
  const currentRole = edit?.role && roles.data?.find(r => r.name === edit.role?.name && r.scope &&
    edit.role.scope && verifiedScope(r.scope, cluster, namespace) && sameIdentity(r.scope, edit.role.scope));
  const affected = !currentRole || !allowed("bindings:read") || bindings.isError ? [] :
    bindings.data?.filter(b => b.active === true && b.roleName === currentRole.name && b.cluster === cluster &&
      (namespace === "*" || b.namespace === namespace) && verifiedScope(b, b.cluster, b.namespace)) ?? [];
  const canEdit = !!edit && allowed("scopeRoles:read") && allowed("scopeRoles:" + edit.operation) &&
    !refused(roles.error) && (edit.operation === "create" ||
      (edit.operation === "edit" ? currentRole?.editable === true : currentRole?.deletable === true));
  if (edit && !canEdit) setEdit(undefined);
  async function refresh() {
    await qc.invalidateQueries({queryKey: ["access"]});
    setEdit(undefined);
  }
  if (edit && canEdit) {
    const needsOptions = edit.operation !== "delete";
    const optionsError = needsOptions && options.error;
    const assignmentsError = currentRole && allowed("bindings:read") && bindings.error;
    const readError = roles.error || assignmentsError;
    const availableOptions = needsOptions && !refused(options.error) ? options.data : undefined;
    const retry = () => {
      if (roles.error) void roles.refetch();
      if (assignmentsError) void bindings.refetch();
      if (optionsError) void options.refetch();
    };
    return <div className="space-y-3">
      {readError ? <ScopeError error={readError} message={assignmentsError ? intl.formatMessage(m.denied) : undefined} onRetry={retry} /> :
        optionsError && <ScopeError error={optionsError} message={intl.formatMessage({
          id:"web.access.role_options_unavailable",defaultMessage:"The panel couldn’t load the permissions and server roles you can grant in this scope.",description:"Editor choices could not be verified for the selected cluster and namespace"
        })} onRetry={retry} />}
      {needsOptions && !availableOptions ? <>
        {!optionsError && <LoadingCard message={intl.formatMessage(m.loading)} />}
        <Button size="sm" variant="ghost" onPress={() => setEdit(undefined)}>{intl.formatMessage(m.cancel)}</Button>
      </> : <ScopeRoleForm
        {...edit}
        key={JSON.stringify([edit.operation, edit.role?.name, edit.role?.scope])}
        currentRole={currentRole}
        actorId={principal.data?.id}
        assignments={affected}
        unavailable={!!readError || !!optionsError || (!!currentRole && bindings.isLoading)}
        cluster={cluster}
        namespace={namespace}
        options={availableOptions}
        onReloadOptions={() => void options.refetch()}
        onCancel={() => setEdit(undefined)}
        onSave={refresh}
      />}
    </div>;
  }
  if (assignment.editor) return assignment.editor;
  if (reviewId) {
    if (roles.isLoading || bindings.isLoading) return <LoadingCard message={intl.formatMessage(m.loading)} />;
    if (roles.error || bindings.error) return <ScopeError error={(roles.error ?? bindings.error)!} onRetry={() => {
      if (roles.error) void roles.refetch();
      if (bindings.error) void bindings.refetch();
    }}/>;
    return <ErrorCard message={intl.formatMessage(m.denied)} />;
  }
  return (
    <div className="space-y-4">
      {assignment.errors}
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
            <p className="mt-1 text-sm text-muted">{intl.formatMessage({id:"web.access.assignments_hint",defaultMessage:"People with a role in this scope. Primary panel administrators inherit access to all workload clusters.",description:"Scope assignment list explanation"})}</p>
            </div>
            {assignment.assign && (
              <Button
                size="sm"
                variant="outline"
                onPress={assignment.assign}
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
              actions={assignment.actions(b)}>
              <p className="text-xs text-muted">{b.namespace === "*" ? intl.formatMessage(m.clusterWide) : b.namespace}
                {b.active === false && <span className="ms-2 text-warning">{intl.formatMessage(m.inactive)}</span>}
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
              actions={verifiedScope(r.scope, cluster, namespace) && <>
                    {r.editable === true && allowed("scopeRoles:edit") && (
                      <Button
                        size="sm"
                        variant="outline"
                        onPress={() => setEdit({ role: r, operation: "edit" })}
                      >
                        {intl.formatMessage(m.edit)}
                      </Button>
                    )}
                    {r.deletable === true && allowed("scopeRoles:delete") && (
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
