import { useState } from "react";
import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";
import { Check } from "lucide-react";
import { expandGrantSelectors, grantOptionKey, type Grant } from "@/lib/serverAccess";
import { useOptionalIntl } from "@/lib/i18n/format";
import { AccessCheckbox } from "./AccessCheckbox";
import { accessMessages as m } from "./accessMessages";
import { decisionStatus, grantLabel } from "./actionLabels";
import type { Decision } from "./DecisionChanges";
import { PermissionPicker, toggleChoices } from "./PermissionPicker";
import { serverPermissionGroups } from "./serverPermissionGroups";
import { GrantEffects } from "./GrantEffects";

const availabilityMessages: Record<string, MessageDescriptor> = defineMessages({
  template: {id:"web.access.availability_template", defaultMessage:"Requires a capability this template does not provide.", description:"Server permission readiness for an unsupported game capability"},
  console: {id:"web.access.availability_console", defaultMessage:"Requires a configured console transport.", description:"Server permission readiness when the previewed console transport is unavailable"},
  "wake-disabled": {id:"web.access.availability_wake", defaultMessage:"Automatic sleep is turned off for this server.", description:"Server permission readiness when idle auto-sleep is disabled"},
  path: {id:"web.access.availability_path", defaultMessage:"Checked against the file or directory when used.", description:"A file permission needs a concrete path to evaluate"},
  member: {id:"web.access.availability_member", defaultMessage:"Checked against the selected member during preview.", description:"A membership permission needs a target account to evaluate"},
  request: {id:"web.access.availability_request", defaultMessage:"Checked when the target and operation are known.", description:"Server permission requiring details of an actual operation to evaluate"},
});

function optionStatus(intl: IntlShape, decision?: Decision) {
  if (!decision) return undefined;
  const hint = decision.availabilityHint;
  if (decision.status === "unavailable" && hint && Object.hasOwn(availabilityMessages, hint))
    return intl.formatMessage(availabilityMessages[hint]);
  return decisionStatus(intl, decision.status);
}

function grantChoice(intl: IntlShape, grant: Grant) {
  return {
    id: grantOptionKey(grant),
    label: grantLabel(intl, grant),
    groups: grant.templatePermission
      ? [intl.formatMessage(m.templatePermissions), grant.templatePermission.template]
      : serverPermissionGroups(intl, grant.action),
    grant,
  };
}

export function RolePermissionDetails({summary, grants}: {summary: string; grants: Grant[] | null}) {
  const [open, setOpen] = useState(false);
  return <details className="ms-6 mt-1 min-w-0" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="cursor-pointer text-xs text-muted">{summary}</summary>
    {open && <div className="mt-2"><GrantPermissionList grants={grants} /></div>}
  </details>;
}

export function GrantPermissionList({grants}: {grants: Grant[] | null | undefined}) {
  const intl = useOptionalIntl();
  if (!grants?.length) return <span className="text-sm text-muted">{intl.formatMessage(m.none)}</span>;
  return <div className="min-w-0 space-y-2">
    <PermissionPicker choices={expandGrantSelectors(grants).map(grant => grantChoice(intl, grant))}
      searchLabel={intl.formatMessage(m.filter)}
      renderChoice={item => <div className="flex items-start gap-2 py-1 text-sm">
        <Check aria-hidden className="mt-0.5 size-4 shrink-0 text-accent" />
        <span className="min-w-0 wrap-anywhere">{item.label}</span>
      </div>} />
    <GrantEffects actions={grants.map(grant => grant.action)} />
  </div>;
}

export function ProjectedGrantPicker({options, selected, decisions, disabled, onChange}: {
  options: Grant[];
  selected: Grant[];
  decisions?: Decision[];
  disabled?: boolean;
  onChange: (grants: Grant[]) => void;
}) {
  const intl = useOptionalIntl();
  const selectedIds = new Set(selected.map(grantOptionKey));
  const choices = options.flatMap((group, index) => expandGrantSelectors([group]).map(grant => ({
    ...grantChoice(intl, grant),
    description: optionStatus(intl, decisions?.[index]),
  })));
  const offered = new Set(choices.map(choice => choice.id));
  for (const grant of selected) {
    if (!offered.has(grantOptionKey(grant))) {
      choices.push({...grantChoice(intl, grant), description: intl.formatMessage(m.selectionUnavailable)});
    }
  }
  const toggle = (grants: Grant[], checked: boolean) => onChange(toggleChoices(selected, grants, checked, grantOptionKey));
  return <PermissionPicker choices={choices} selected={selectedIds} disabled={disabled} searchLabel={intl.formatMessage(m.filter)}
    onToggle={(items, checked) => toggle(items.map(item => item.grant), checked)}
    renderChoice={item => <AccessCheckbox selected={selectedIds.has(item.id)} disabled={disabled}
      description={item.description} onChange={checked => toggle([item.grant], checked)}>
      {item.label}
    </AccessCheckbox>} />;
}
