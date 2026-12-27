import { Description, Label, ListBox, Select } from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";
import { useOptionalIntl } from "@/lib/i18n/format";
import { ASSIGNED_SERVERS_ONLY, assignedServersOnlyHint, panelRoleLabel } from "@/lib/panelRole";

interface PanelRoleSelectProps {
  id: string;
  label: string;
  roles: readonly string[];
  value: string;
  onChange: (role: string) => void;
  disabled?: boolean;
  placeholder?: string;
}

export function PanelRoleSelect({
  id, label, roles, value, onChange, disabled, placeholder,
}: PanelRoleSelectProps) {
  const intl = useOptionalIntl();
  return (
    <Select
      className="flex flex-col gap-1.5"
      value={roles.includes(value) ? value : null}
      onChange={key => {
        if (typeof key === "string" && roles.includes(key)) onChange(key);
      }}
      isDisabled={disabled}
      placeholder={placeholder}
    >
      <Label htmlFor={id} className="text-xs">{label}</Label>
      <Select.Trigger id={id} className="w-full items-center rounded border border-border bg-surface px-3 py-2 text-sm hover:bg-surface/80">
        <Select.Value />
        <Select.Indicator className="ml-auto h-4 w-4" />
      </Select.Trigger>
      <Select.Popover className="rounded border border-border">
        <ListBox className="p-0" aria-label={label}>
          {roles.map(role => (
            <TextOption key={role} id={role}>{panelRoleLabel(intl, role)}</TextOption>
          ))}
        </ListBox>
      </Select.Popover>
      {value === ASSIGNED_SERVERS_ONLY && <Description>{assignedServersOnlyHint(intl)}</Description>}
    </Select>
  );
}
