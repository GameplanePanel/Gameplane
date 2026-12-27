import type { IntlShape } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { AccessCheckbox } from "./AccessCheckbox";
import { RolePermissionDetails } from "./ProjectedGrantPicker";
import type { MemberOptions } from "./ServerMembers";
import { accessMessages as m } from "./accessMessages";

/** Display names can coincide across the library, templates and local roles. */
export function serverRoleLabels(intl: IntlShape, roles: {id: string; name: string}[]) {
  const unique = new Map(roles.map(r => [r.id, r.name]));
  const count = new Map<string, number>();
  for (const name of unique.values()) count.set(name, (count.get(name) ?? 0) + 1);
  for (const [id, name] of unique) {
    if ((count.get(name) ?? 0) > 1) unique.set(id, intl.formatMessage(m.labelDetail, {label:name, detail:id}));
  }
  return unique;
}

export function ServerRoleChoices({options, selected, disabled, onChange}: {
  options: MemberOptions;
  selected: string[];
  disabled?: boolean;
  onChange: (ids: string[]) => void;
}) {
  const intl = useOptionalIntl();
  const labels = serverRoleLabels(intl, [...options.roles, ...(options.unassignableLocalRoles ?? [])]);
  const current = new Set(options.roles.map(role => role.id));
  const remove = (id: string) => onChange(selected.filter(existing => existing !== id));
  return <div className="divide-y divide-border rounded-lg border border-border px-3">
    {selected.filter(id => !current.has(id)).map(id => (
      <AccessCheckbox key={id} selected disabled={disabled} onChange={() => remove(id)}
        description={intl.formatMessage(m.selectionUnavailable)}>
        {labels.get(id) ?? id}
      </AccessCheckbox>
    ))}
    {options.roles.map(r => (
      <div key={r.id} className="py-2">
        <AccessCheckbox selected={selected.includes(r.id)}
          disabled={disabled || (selected.length >= 64 && !selected.includes(r.id))}
          onChange={checked => checked ? onChange([...selected, r.id]) : remove(r.id)}>
          {labels.get(r.id)}
        </AccessCheckbox>
        {r.grants !== undefined && <RolePermissionDetails summary={intl.formatMessage({
          id:"web.access.members.permissions", defaultMessage:"View permissions", description:"Expands the actual permissions in a role or assignment",
        })} grants={r.grants} />}
      </div>
    ))}
    {!options.roles.length && <p className="py-3 text-sm text-muted">{intl.formatMessage({
      id:"web.access.members.no_roles", defaultMessage:"You have no assignable roles on this server.", description:"Empty list of server roles within the viewer's permissions",
    })}</p>}
  </div>;
}
