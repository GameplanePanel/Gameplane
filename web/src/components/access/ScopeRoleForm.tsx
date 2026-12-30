import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, Card, Chip, Input } from "@heroui/react";
import { api, APIError } from "@/lib/api";
import { dutyLabel } from "./dutyLabels";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import { AccessCheckbox } from "./AccessCheckbox";
import { matchesRoleSearch, RoleFilters, roleFilterLabels, serverRoleSource } from "./RoleFilters";
import { DutyPicker, groupsFromKeys } from "./DutyPicker";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { Coverage, RoleDetails } from "./ScopeImpact";
import { EditorFooter } from "./EditorFooter";
import { useScopePreview } from "./useScopePreview";
import {
  currentDefinition, definitionChoices, inheritedSources, sameAssignees, sameIdentity, verifiedScope,
  type Binding, type EditorProps, type InheritedServerRole, type Operation,
  type RoleImpact, type ScopeOptions, type ScopeRole,
} from "./scopeTypes";
import { serverRoleLabels } from "./ServerRoleChoices";

const targetedDuties = new Set(["templates:use", "destinations:use", "servers:security", "dns:publish"]);

export function ScopeRoleForm({
  cluster,
  namespace,
  role,
  currentRole,
  actorId,
  assignments,
  unavailable: unavailableRead,
  operation,
  options,
  onReloadOptions,
  onCancel,
  onSave,
}: EditorProps & {
  role?: ScopeRole;
  currentRole?: ScopeRole;
  actorId?: number;
  assignments: Binding[];
  unavailable: boolean;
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
  const changed = JSON.stringify(currentDefinition(role)) !== JSON.stringify(currentDefinition(currentRole));
  const unavailablePermissions = permissions.filter(key => !options?.permissions.includes(key));
  const requestedTargets = permissions.filter(key => targetedDuties.has(key));
  const missingTargets = (key: string) => (selections[key] ?? [])
    .filter(id => !options?.selections?.[key]?.some(o => o.id === id));
  const missingRoles = serverRoleIds.filter(id => !options?.serverRoles.some(r => r.id === id && !r.retired));
  const canPreview = !unavailableRead && !changed && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(name) &&
    (operation === "delete" || (unavailablePermissions.length === 0 &&
      !permissions.some(key => unavailable.includes(key)) &&
      requestedTargets.every(k => selections[k]?.length && missingTargets(k).length === 0) &&
      missingRoles.every(id => role?.serverRoles.some(r => r.id === id && r.retired))));
  const dutyLabels = options?.groups?.flatMap(group => group.permissions);
  const query = "?namespace=" + encodeURIComponent(namespace);
  const availableSelection = JSON.stringify([
    canPreview, actorId, cluster, namespace, body, currentDefinition(currentRole),
    assignments.map(({userId, username, cluster, namespace, registrationUid, namespaceUid}) =>
      [userId, username, cluster, namespace, registrationUid, namespaceUid]),
    permissions.map((k) => [options?.permissions.includes(k),dutyLabels?.find(duty=>duty.key===k)]),
    serverRoleIds.map((id) => options?.serverRoles.find((r) => r.id === id)),
    Object.entries(body.selections).map(([k, ids]) =>
      ids.map((id) => options?.selections?.[k]?.find((o) => o.id === id)),
    ),
  ]);
  const preview = useScopePreview(availableSelection, async () => {
    if (!canPreview) throw new Error(intl.formatMessage(m.denied));
    const impact = await api<RoleImpact>("/scope-roles/preview" + query, {
      cluster,
      method: "POST",
      body: operation === "delete" ? {operation, name} : body,
    });
    const after = impact.after;
    if (!impact.preview || !verifiedScope(impact.scope, cluster, namespace) ||
        (impact.actorId !== undefined && impact.actorId !== actorId) ||
      (role?.scope && !sameIdentity(impact.scope, role.scope)) || !sameAssignees(impact, assignments) ||
        JSON.stringify(currentDefinition(impact.before)) !== JSON.stringify(currentDefinition(role)) ||
        (operation === "delete" ? !!after : !after || after.name !== name || (after.description ?? "") !== description ||
          !after.scope || !verifiedScope(after.scope, cluster, namespace) || !sameIdentity(after.scope, impact.scope) ||
          definitionChoices(after.permissions, after.serverRoles.map(r => r.id), after.selections) !==
            definitionChoices(permissions, serverRoleIds, body.selections) ||
          after.serverRoles.some(r => {
            const expected = options?.serverRoles.find(option => option.id === r.id);
            return expected?.revision !== undefined && expected.revision !== r.revision;
          }))) {
      throw new Error(intl.formatMessage({
        id:"web.access.scope_review_changed", defaultMessage:"The role or assignments changed. Check the latest details and preview again.",
        description:"The returned scoped role proposal or affected account count no longer matches the editor.",
      }));
    }
    return impact;
  });
  const save = useMutation({
    mutationFn: () => {
      if (!canPreview || !preview.data?.preview) throw new Error(intl.formatMessage(m.denied));
      const path =
        "/scope-roles" +
        (operation === "create" ? "" : "/" + encodeURIComponent(name)) +
        query;
      return api(
        operation === "delete"
          ? path + "&preview=" + encodeURIComponent(preview.data.preview)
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
              : { ...body, preview: preview.data.preview },
        },
      );
    },
    onSuccess: onSave,
    onError: (err)=>{if(err instanceof APIError && [401,403,409].includes(err.status)) preview.reset()},
  });
  const flip = (a: string[], id: string) =>
    a.includes(id) ? a.filter((k) => k !== id) : [...a, id];
  const locked = changed || unavailableRead || preview.isPending || save.isPending;
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">
        {role?.name ?? intl.formatMessage(m.newRole)}
      </h3>
      <p className="font-mono text-sm">
        {[cluster, namespace].join(" / ")}
      </p>
      {changed && <p role="alert" className="text-danger">{intl.formatMessage({
        id:"web.access.scope_role_changed", defaultMessage:"This role changed while you were editing it. Cancel and reopen it to review the latest definition.",
        description:"A workload role has a different saved definition. The existing editor remains visible for reference.",
      })}</p>}
      {!preview.data && operation !== "delete" && (
        <fieldset disabled={locked} className="space-y-3">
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
                permissions: intl.formatList(unavailable.map(key =>
                  dutyLabel(intl,"option",key,dutyLabels?.find(duty=>duty.key===key)?.label ?? key))),
              })}</p>
              <Button size="sm" variant="ghost" onPress={onReloadOptions}>{intl.formatMessage({ id: "web.components.ui.error_card.retry", defaultMessage: "Retry", description: "Error card: button that retries the failed request; keep it short" })}</Button>
            </div>}
            <DutyPicker groups={options?.groups ?? groupsFromKeys(options?.permissions ?? [])}
              permissions={permissions} disabled={locked} onChange={setPermissions} />
            {unavailablePermissions.map(k => <AccessCheckbox key={k} selected disabled={locked}
              description={intl.formatMessage(m.selectionUnavailable)}
              onChange={() => setPermissions(permissions.filter(key => key !== k))}>{k}</AccessCheckbox>)}
          </fieldset>
          {requestedTargets.map(k => (
                <fieldset key={k}>
                  <legend className="font-mono text-sm">{k}</legend>
                  {!options?.selections?.[k]?.length && !unavailable.includes(k) && (
                    <p className="text-sm text-muted">{intl.formatMessage(m.selectionUnavailable)}</p>
                  )}
                  {missingTargets(k).map(id => <AccessCheckbox key={id} selected disabled={locked}
                    description={intl.formatMessage(m.selectionUnavailable)}
                    onChange={() => setSelections(s => ({...s,[k]:flip(s[k] ?? [],id)}))}>{id}</AccessCheckbox>)}
                  {options?.selections?.[k]?.map((item) => (
                    <AccessCheckbox key={item.id}
                        disabled={locked}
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
          <InheritedRolePicker roles={options?.serverRoles.filter(r => !r.retired) ?? []} selected={serverRoleIds} disabled={locked}
            missing={missingRoles.map(id => role?.serverRoles.find(r => r.id === id) ?? {id})}
            onToggle={id => setServerRoleIds(current => flip(current,id))} />
        </fieldset>
      )}
      {preview.data && (
        <ImpactPanel title={intl.formatMessage(m.preview)}>
          <ImpactComparison before={<RoleDetails role={preview.data.before} />} after={<RoleDetails role={preview.data.after} />} />
          <p>
            {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.assignments),detail:intl.formatNumber(preview.data.assignments)})}
          </p>
          {assignments.length > 0 && <ul className="text-sm text-muted">
            {assignments.map(a => <li key={JSON.stringify([a.userId,a.cluster,a.namespace])} className="wrap-anywhere">
              {intl.formatMessage(m.labelDetail, {label:a.username, detail:intl.formatMessage(m.scopeLocation, {
                cluster:a.cluster, namespace:a.namespace === "*" ? intl.formatMessage(m.clusterWide) : a.namespace,
              })})}
            </li>)}
          </ul>}
          <Coverage impact={preview.data} />
        </ImpactPanel>
      )}
      <EditorFooter
        error={save.error ?? preview.error}
        destructive={operation === "delete"}
        busy={preview.isPending || save.isPending}
        ready={!!preview.data && !save.error}
        disabled={!canPreview}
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
function InheritedRolePicker({roles, missing, selected, disabled, onToggle}: {
  missing: InheritedServerRole[];
  roles: InheritedServerRole[]; selected: string[]; disabled: boolean; onToggle: (id:string) => void;
}) {
  const intl = useOptionalIntl();
  const [search, setSearch] = useState("");
  const [source, setSource] = useState("all");
  const labels = serverRoleLabels(intl, [...roles,...missing].map(r => ({id:r.id, name:r.name || r.id})));
  const groups = inheritedSources.map(id => {
    const name = intl.formatMessage(roleFilterLabels[id]);
    return {id, name, roles:roles.filter(role =>
      (source === "all" || source === id) && serverRoleSource(role) === id &&
      matchesRoleSearch(search, intl.locale, [role.id, role.name, role.templateName, name]))};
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
    {missing.map(role => <AccessCheckbox key={role.id} selected disabled={disabled}
      description={intl.formatMessage(role.retired ? m.retired : m.selectionUnavailable)}
      onChange={() => onToggle(role.id)}>{labels.get(role.id)}</AccessCheckbox>)}
    {!!roles.length && <RoleFilters search={search} onSearch={setSearch} source={source} onSource={setSource} sources={groups.map(({id,name}) => ({id,name}))} />}
    {groups.filter(group => group.roles.length).map(group => <section className="rounded-lg border border-border" key={group.id} aria-label={group.name}>
      <h4 className="border-b border-border px-3 py-2 text-sm font-semibold">{group.name}</h4>
      <div className="divide-y divide-border px-3">{group.roles.map(role => <div key={role.id} className="py-1">
        <AccessCheckbox selected={selected.includes(role.id)} onChange={() => onToggle(role.id)} disabled={disabled} description={role.templateName}>
          {labels.get(role.id)}
        </AccessCheckbox>
      </div>)}</div>
    </section>)}
    {roles.length > 0 && !groups.some(group => group.roles.length) && <p role="status" className="text-sm text-muted">{intl.formatMessage(roleFilterLabels.noMatches)}</p>}
    {!roles.length && !missing.length && <p className="text-sm text-muted">{intl.formatMessage(m.none)}</p>}
  </fieldset>;
}
