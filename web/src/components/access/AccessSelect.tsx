import { Label, ListBox, ListBoxItem, Select } from "@heroui/react";

export function AccessSelect({ label, value, options, placeholder, disabled, onChange }: {
  label: string;
  value: string;
  options: { id: string; name: string }[];
  placeholder?: string;
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <Select className="flex flex-col gap-1.5" value={value || null} isDisabled={disabled}
      placeholder={placeholder} onChange={(key) => onChange(String(key ?? ""))}>
      <Label className="text-xs">{label}</Label>
      <Select.Trigger className="w-full">
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox aria-label={label}>
          {options.map(({ id, name }) => <ListBoxItem key={id} id={id} textValue={name}>{name}</ListBoxItem>)}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}
