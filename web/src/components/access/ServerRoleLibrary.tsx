import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Chip, Input } from "@heroui/react";
import { ClusterField, ClusterSection } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { useOptionalIntl } from "@/lib/i18n/format";
import {
  serverRoles,
  roleLibraryKey,
  permanentRoles,
  type Grant,
  type RoleChange,
  type RoleCoverageCount,
  type RoleOperation,
  type ServerAction,
  type ServerRole,
} from "@/lib/serverAccess";
import { GrantEditor, GrantList } from "./GrantEditor";
import { DecisionChanges } from "./ServerMembers";
import { accessMessages as m } from "./accessMessages";
import { actionLabel } from "./actionLabels";

export function ServerRoleLibrary() {
  const intl = useOptionalIntl();
  const query = useQuery({
    queryKey: roleLibraryKey,
    queryFn: serverRoles.list,
  });
  const [selected, setSelected] = useState<{
    role?: ServerRole;
    operation: RoleOperation;
  }>();
  if (query.isError) return <ErrorCard message={query.error.message} onRetry={() => void query.refetch()} />;
  if (!query.data) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  if (selected)
    return (
      <RoleForm
        key={selected.role?.id ?? "new"}
        {...selected}
        actions={query.data.actions}
        templateGrants={query.data.templateGrants ?? []}
        onDone={() => setSelected(undefined)}
      />
    );
  const groups = [
    {
      title: intl.formatMessage({
        id: "web.access.permanent_server_roles", defaultMessage: "Built-in server roles",
        description: "Role library section for permanent built-in server roles",
      }),
      subtitle: intl.formatMessage({id:"web.access.builtin_roles_hint", defaultMessage:"These roles are available on every server. Expand a role to inspect all its permissions.", description:"Help for the editable built-in server roles"}),
      roles: Array.from(permanentRoles).flatMap(id => query.data.roles.filter(role => role.id === id)),
    },
    {
      title: intl.formatMessage({
        id: "web.access.created_server_roles", defaultMessage: "Custom and template roles",
        description: "Role library section for custom roles and roles published by templates",
      }),
      subtitle: intl.formatMessage({id:"web.access.custom_roles_hint", defaultMessage:"Administrators can edit custom roles here. Template roles come from an approved game template.", description:"Explains which server roles the administrator can edit"}),
      roles: query.data.roles.filter((role) => !permanentRoles.has(role.id)),
    },
  ];
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-56 flex-1">
          <h2 className="text-xl font-semibold">{intl.formatMessage(m.library)}</h2>
          <p className="mt-1 max-w-prose text-sm text-muted">
            {intl.formatMessage(m.roleLibraryNote)}
          </p>
        </div>
        <Button size="sm" onPress={() => setSelected({ operation: "create" })}>
          {intl.formatMessage(m.newRole)}
        </Button>
      </div>
      {groups.filter((group) => group.roles.length > 0).map((group) => (
        <ClusterSection key={group.title} title={group.title} subtitle={group.subtitle} headingAs="h3" className="gap-1 space-y-0" contentClassName="space-y-0 divide-y divide-border">
          {group.roles.map((role) => (
            <RoleRow key={role.id} role={role} contributions={query.data.roleTemplateGrants?.[role.id] ?? []}
              onSelect={(operation) => setSelected({role, operation})} />
          ))}
        </ClusterSection>
      ))}
      {query.data.roles.length === 0 && (
        <p className="text-sm text-muted">{intl.formatMessage({
          id: "web.access.no_server_roles", defaultMessage: "No server roles",
          description: "Empty state when the server role library contains no roles",
        })}</p>
      )}
    </section>
  );
}

function RoleRow({role, contributions, onSelect}: {role: ServerRole; contributions: Grant[]; onSelect: (operation: RoleOperation) => void}) {
  const intl = useOptionalIntl();
  const permanent = permanentRoles.has(role.id);
  const direct = role.grants ?? [];
  const examples = (direct.length ? direct : contributions).slice(0, 3).map(grant => {
    const label = grant.templatePermission?.id ?? actionLabel(intl, grant.action);
    return grant.selectors?.length ? intl.formatMessage({
      id: "web.access.limited_action", defaultMessage: "{action} (restricted)", description: "The grant applies only to selected paths, fields or commands",
    }, {action: label}) : label;
  });
  const actionCount = new Set([...direct, ...contributions].map(grant => grant.action)).size;
  return (
    <article className="space-y-2 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="font-medium">{role.name}</h3>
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
            {!role.retired && (
              <Button size="sm" variant="outline" onPress={() => onSelect("edit")}>{intl.formatMessage(m.edit)}</Button>
            )}
            {!permanent && !role.retired && (
              <Button size="sm" variant="ghost" onPress={() => onSelect("retire")}>{intl.formatMessage(m.retire)}</Button>
            )}
            {!permanent && (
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
      <details className="space-y-2 text-sm">
        <summary className="cursor-pointer">{intl.formatMessage(m.actionsCount, {count: actionCount})}</summary>
        {!!direct.length && <GrantList grants={direct} />}
        {!!contributions.length && <section className="space-y-1 border-s border-border ps-3">
          <h4 className="font-medium">{intl.formatMessage({
            id: "web.access.template_grant_source", defaultMessage: "From approved templates", description: "Heading for the conditional permissions a template supplies to a server role",
          })}</h4>
          <p className="text-xs text-muted">{intl.formatMessage({
            id: "web.access.template_grant_scope", defaultMessage: "Each permission applies on servers running the matching approved template definition.", description: "Clarifies when the template contributions in a server role apply",
          })}</p>
          <GrantList grants={contributions} />
        </section>}
        <dl className="grid grid-cols-[auto_1fr] gap-x-2 gap-y-1 text-xs text-muted">
          <dt>{intl.formatMessage(m.roleId)}</dt><dd className="break-all font-mono">{role.id}</dd>
          {role.templateIdentity && <>
            <dt>{intl.formatMessage(m.template)}</dt><dd className="break-all font-mono">{role.templateIdentity}</dd>
          </>}
        </dl>
      </details>
    </article>
  );
}

function RoleForm({
  role,
  operation,
  actions,
  templateGrants,
  onDone,
}: {
  role?: ServerRole;
  operation: RoleOperation;
  actions: ServerAction[];
  templateGrants: Grant[];
  onDone: () => void;
}) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const [id, setID] = useState(role?.id ?? ""),
    [name, setName] = useState(role?.name ?? "");
  const [grants, setGrants] = useState<Grant[]>(role?.grants ?? []);
  const changesGrants = operation === "create" || operation === "edit";
  const proposal: RoleChange = changesGrants
    ? { operation, name, grants }
    : { operation };
  const preview = useMutation({
    mutationFn: () => serverRoles.preview(id, proposal),
  });
  const save = useMutation({
    mutationFn: () => serverRoles.save(id, proposal, preview.data!.preview),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: roleLibraryKey });
      onDone();
    },
  });
  const current = preview.data?.impact;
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
      {!current && changesGrants && (
        <fieldset disabled={preview.isPending} className="space-y-3">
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
          <GrantEditor grants={grants} actions={actions} templateGrants={templateGrants} onChange={setGrants} disabled={preview.isPending} />
        </fieldset>
      )}
      {current && (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            {(["before", "after"] as const).map((k) => (
              <section className="rounded-xl border border-border p-3" key={k}>
                <h3 className="font-semibold">{intl.formatMessage(m[k])}</h3>
                {current[k] && (
                  <p>
                    {intl.formatMessage(m.labelDetail, {label:current[k].name,detail:current[k].retired
                      ? intl.formatMessage(m.retired)
                      : current[k].id})}
                  </p>
                )}
                <GrantList grants={current[k]?.grants} />
              </section>
            ))}
          </div>
          {current.directAssignments !== undefined && current.coveredServers && current.coveredAssignees && (
            <dl className="grid grid-cols-[auto_1fr] gap-x-3 text-sm">
              <dt>{intl.formatMessage({id:"web.access.role_count.direct",defaultMessage:"Direct assignments",description:"Exact number of stored assignments of this server role to people on specific servers."})}</dt>
              <dd>{intl.formatNumber(current.directAssignments)}</dd>
              <dt>{intl.formatMessage({id:"web.access.role_count.servers",defaultMessage:"Servers covered by this role",description:"Distinct current servers with a verified direct or inherited assignment."})}</dt>
              <dd>{countText(current.coveredServers)}</dd>
              <dt>{intl.formatMessage({id:"web.access.role_count.people",defaultMessage:"People covered by this role",description:"Distinct people with a verified direct or inherited assignment on a current server."})}</dt>
              <dd>{countText(current.coveredAssignees)}</dd>
            </dl>
          )}
          <h3 className="font-semibold">{intl.formatMessage(m.references)}</h3>
          <ul>
            {current.references?.map((r, i) => (
              <li key={i}>
                {[
                  r.userId != null && "#" + r.userId,
                  r.scopeRole,
                  r.cluster,
                  r.namespace,
                  r.server,
                  r.serverUid,
                ]
                  .filter(Boolean)
                  .join(" / ")}
              </li>
            ))}
          </ul>
          {!current.references?.length && <p>{intl.formatMessage(m.none)}</p>}
          {current.targets?.map((target) => (
            <div key={target.uid + "/" + target.userId}>
              <strong>{[target.cluster, target.namespace, target.server, target.uid, "#" + target.userId].join(" / ")}</strong>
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
        </>
      )}
      {(preview.error || save.error) && (
        <p role="alert" className="text-danger">
          {(save.error ?? preview.error)?.message}
        </p>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="ghost" isDisabled={save.isPending} onPress={onDone}>
          {intl.formatMessage(m.cancel)}
        </Button>
        {current && !save.error ? (
          <Button isDisabled={save.isPending} onPress={() => save.mutate()}>
            {intl.formatMessage(m.confirm)}
          </Button>
        ) : (
          <Button
            isDisabled={
              (operation === "create" && !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(id)) || (changesGrants && !name.trim()) || preview.isPending
            }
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
