import { Checkbox, Description } from "@heroui/react";
import type { ReactNode } from "react";

export function AccessCheckbox({ selected, mixed, disabled, description, onChange, children }: {
  selected: boolean;
  mixed?: boolean;
  disabled?: boolean;
  description?: string;
  onChange: (selected: boolean) => void;
  children: ReactNode;
}) {
  return (
    <Checkbox isSelected={selected} isIndeterminate={mixed} isDisabled={disabled} onChange={onChange} className="flex w-fit max-w-full flex-col items-start justify-start gap-0">
      <Checkbox.Content className="flex w-fit max-w-full flex-row items-center justify-start gap-2 py-1 text-start text-sm">
        <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
        <span className="break-words">{children}</span>
      </Checkbox.Content>
      {description && <Description className="ms-7 text-start text-xs text-muted">{description}</Description>}
    </Checkbox>
  );
}
