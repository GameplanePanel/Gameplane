import { grantKey, type Grant } from "@/lib/serverAccess";
import { useOptionalIntl } from "@/lib/i18n/format";
import { AccessCheckbox } from "./AccessCheckbox";
import { accessMessages as m } from "./accessMessages";
import { decisionStatus, grantLabel } from "./actionLabels";
import type { Decision } from "./DecisionChanges";
import { PermissionPicker, toggleChoices } from "./PermissionPicker";
import { serverPermissionGroups } from "./serverPermissionGroups";

function optionKey(grant: Grant) {
  const selectors = (grant.selectors ?? []).map(s => [s.template, s.definition, s.field, s.path, s.mode, s.actionId]);
  return JSON.stringify([grantKey(grant), selectors]);
}

export function ProjectedGrantPicker({options, selected, decisions, disabled, onChange}: {
  options: Grant[];
  selected: Grant[];
  decisions?: Decision[];
  disabled?: boolean;
  onChange: (grants: Grant[]) => void;
}) {
  const intl = useOptionalIntl();
  const selectedIds = new Set(selected.map(optionKey));
  const choices = options.map((grant, index) => ({
    id: optionKey(grant),
    label: grantLabel(intl, grant),
    groups: grant.templatePermission
      ? [intl.formatMessage(m.templatePermissions), grant.templatePermission.template]
      : serverPermissionGroups(intl, grant.action),
    grant, status: decisions?.[index]?.status,
  }));
  const toggle = (grants: Grant[], checked: boolean) => onChange(toggleChoices(selected, grants, checked, optionKey));
  return <PermissionPicker choices={choices} selected={selectedIds} disabled={disabled} searchLabel={intl.formatMessage(m.filter)}
    onToggle={(items, checked) => toggle(items.map(item => item.grant), checked)}
    renderChoice={item => <AccessCheckbox selected={selectedIds.has(item.id)} disabled={disabled}
      description={item.status && decisionStatus(intl, item.status)} onChange={checked => toggle([item.grant], checked)}>
      {item.label}
    </AccessCheckbox>} />;
}
