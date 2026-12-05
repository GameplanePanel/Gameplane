import { useState } from "react";
import type { IntlShape } from "react-intl";
import { Check } from "lucide-react";
import { expandGrantSelectors, grantKey, type Grant } from "@/lib/serverAccess";
import { useOptionalIntl } from "@/lib/i18n/format";
import { AccessCheckbox } from "./AccessCheckbox";
import { accessMessages as m } from "./accessMessages";
import { decisionStatus, grantLabel } from "./actionLabels";
import type { Decision } from "./DecisionChanges";
import { PermissionPicker, toggleChoices } from "./PermissionPicker";
import { serverPermissionGroups } from "./serverPermissionGroups";
import { GrantEffects } from "./GrantEffects";

function optionKey(grant: Grant) {
  const selectors = (grant.selectors ?? []).map(s => [s.template, s.definition, s.field, s.path, s.mode, s.actionId]);
  return JSON.stringify([grantKey(grant), selectors]);
}

function grantChoice(intl: IntlShape, grant: Grant) {
  return {
    id: optionKey(grant),
    label: grantLabel(intl, grant),
    groups: grant.templatePermission
      ? [intl.formatMessage(m.templatePermissions), grant.templatePermission.template]
      : serverPermissionGroups(intl, grant.action),
    grant,
  };
}

export function RolePermissionDetails({summary, grants}: {summary: string; grants: Grant[] | null}) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(false);
  return <details className="ms-6 mt-1 min-w-0" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="cursor-pointer text-xs text-muted">{summary}</summary>
    {open && <div className="mt-2 space-y-2">
      {grants?.length ? <>
        <PermissionPicker choices={expandGrantSelectors(grants).map(grant => grantChoice(intl, grant))}
          searchLabel={intl.formatMessage(m.filter)}
          renderChoice={item => <div className="flex items-start gap-2 py-1 text-sm">
            <Check aria-hidden className="mt-0.5 size-4 shrink-0 text-accent" />
            <span className="min-w-0 wrap-anywhere">{item.label}</span>
          </div>} />
        <GrantEffects actions={grants.map(grant => grant.action)} />
      </> : <span className="text-sm text-muted">{intl.formatMessage(m.none)}</span>}
    </div>}
  </details>;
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
    ...grantChoice(intl, grant),
    status: decisions?.[index]?.status,
  }));
  const toggle = (grants: Grant[], checked: boolean) => onChange(toggleChoices(selected, grants, checked, optionKey));
  return <PermissionPicker choices={choices} selected={selectedIds} disabled={disabled} searchLabel={intl.formatMessage(m.filter)}
    onToggle={(items, checked) => toggle(items.map(item => item.grant), checked)}
    renderChoice={item => <AccessCheckbox selected={selectedIds.has(item.id)} disabled={disabled}
      description={item.status && decisionStatus(intl, item.status)} onChange={checked => toggle([item.grant], checked)}>
      {item.label}
    </AccessCheckbox>} />;
}
