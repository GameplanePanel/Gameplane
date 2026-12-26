import { useOptionalIntl } from "@/lib/i18n/format";
import type { PermissionGroup } from "@/types";
import { AccessCheckbox } from "./AccessCheckbox";
import { dutyLabel } from "./dutyLabels";
import { PermissionPicker, toggleChoices } from "./PermissionPicker";

function words(segment: string) {
  const text = segment.replace(/([a-z])([A-Z])/g, "$1 $2");
  return text.charAt(0).toUpperCase() + text.slice(1);
}

// Older scope-options responses contain only exact keys. The picker still
// offers that same set without needing the panel-wide permission catalog.
export function groupsFromKeys(keys: string[]): PermissionGroup[] {
  const groups = new Map<string, PermissionGroup>();
  for (const key of keys) {
    const [resource] = key.split(":");
    const group = groups.get(resource) ?? {resource, label: words(resource), permissions: []};
    group.permissions.push({key, label: key, namespaced: false});
    groups.set(resource, group);
  }
  return [...groups.values()];
}

export function DutyPicker({groups, permissions, disabled, onChange}: {
  groups: PermissionGroup[];
  permissions: string[];
  disabled?: boolean;
  onChange: (keys: string[]) => void;
}) {
  const intl = useOptionalIntl();
  const selected = new Set(permissions);
  const broadTitle = intl.formatMessage({id:"web.access.picker.broad",defaultMessage:"Broad permissions",description:"Historical grants which can also authorize some individually listed duties"});
  const covered = new Map<string, string[]>();
  for (const group of groups) {
    for (const permission of group.permissions) {
      if (!permission.broad || !selected.has(permission.key)) continue;
      for (const key of permission.overlaps ?? []) {
        covered.set(key, [...(covered.get(key) ?? []), permission.key]);
      }
    }
  }
  const descendants = new Map<string, string[]>();
  const choices = groups.flatMap(group => {
    const groupName = dutyLabel(intl, "group", group.resource, group.label);
    const labels = new Map(group.permissions.map(p => [p.key, dutyLabel(intl, "option", p.key, p.label)]));
    for (const {key, broad} of group.permissions) {
      if (broad) continue;
      const children = group.permissions.filter(p => p.key.startsWith(key + ":"));
      if (children.length) descendants.set(key, children.map(p => p.key));
    }
    return group.permissions.filter(p => !descendants.has(p.key)).map(permission => {
      const parts = permission.key.split(":");
      const subgroups = parts.slice(1, -1).map((part, i) => {
        const parent = parts.slice(0, i + 2).join(":");
        return labels.get(parent) ?? dutyLabel(intl, "section", part, words(part));
      });
      return {id: permission.key, label: labels.get(permission.key)!, groups: permission.broad
        ? [broadTitle, groupName] : [groupName, ...subgroups], permission};
    });
  }).sort((a, b) => Number(!!a.permission.broad) - Number(!!b.permission.broad));
  function toggle(keys: string[], checked: boolean, wholeGroup = false) {
    const affected = new Set(keys);
    for (const [parent, children] of descendants) {
      if (!checked && keys.some(key => key.startsWith(parent + ":"))) affected.add(parent);
      if (checked && wholeGroup && children.filter(key => !descendants.has(key)).every(key => affected.has(key))) affected.add(parent);
    }
    onChange(toggleChoices(permissions, [...affected], checked, key => key));
  }
  const partial = new Set(choices.filter(choice => !selected.has(choice.id) &&
    permissions.some(key => choice.id.startsWith(key + ":"))).map(choice => choice.id));
  // Older catalogs do not identify historical grants. Keep their individual
  // controls; bulk selection must never silently grant a compatibility alias.
  const hasMetadata = choices.every(item => item.permission.broad !== undefined);
  return <div className="space-y-2">
    {covered.size > 0 && <p className="text-sm text-muted">{intl.formatMessage({
      id:"web.access.picker.broad_hint", defaultMessage:"To narrow access, clear the broad permission first, then choose individual permissions.",
      description:"How to replace a selected broad grant that overlaps granular permissions",
    })}</p>}
    <PermissionPicker choices={choices} selected={selected} partial={partial} disabled={disabled}
    canToggleGroup={items => hasMetadata && items.every(item => !item.permission.broad && !covered.has(item.id))}
    searchLabel={intl.formatMessage({id:"web.access.picker.find_permission",defaultMessage:"Find a permission",description:"Search permission names, identifiers and groups"})}
    onToggle={(items, checked, filtered) => toggle(items.map(item => item.id), checked, !filtered)}
    renderChoice={({id, label, permission}) => <AccessCheckbox selected={selected.has(id)} mixed={!selected.has(id) && covered.has(id)}
      disabled={disabled || covered.has(id)} onChange={checked => toggle([id], checked)}
      description={covered.has(id) ? intl.formatMessage({
        id:"web.access.picker.overlap",defaultMessage:"Some or all of this access is also granted by {keys}.",
        description:"Another selected permission authorizes operations covered by this duty",
      }, {keys:intl.formatList(covered.get(id)!)}) : undefined}>
      <span className="block text-sm">{label}</span>
      {id !== label && <code className="me-2 break-all text-xs text-muted">{id}</code>}
      {permission.namespaced && <span className="text-xs text-muted">{intl.formatMessage({id:"web.access.picker.namespace_scoped",defaultMessage:"Namespace scoped",description:"This permission can be limited to a namespace"})}</span>}
    </AccessCheckbox>} /></div>;
}
