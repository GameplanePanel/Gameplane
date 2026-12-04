import { Checkbox, Description } from "@heroui/react";
import type { ReactNode } from "react";

export function AccessCheckbox({ selected, disabled, description, onChange, children }: {
  selected: boolean;
  disabled?: boolean;
  description?: string;
  onChange: (selected: boolean) => void;
  children: ReactNode;
}) {
  return (
    <Checkbox isSelected={selected} isDisabled={disabled} onChange={onChange} className="flex flex-wrap items-center gap-2">
      <Checkbox.Content className="flex items-center gap-2 py-1 text-sm">
        <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
        <span className="break-words">{children}</span>
      </Checkbox.Content>
      {description && <Description className="text-xs text-muted">{description}</Description>}
    </Checkbox>
  );
}
