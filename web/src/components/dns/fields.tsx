// Small form pieces shared by the DNS dialogs (spec 046).
import type { ReactNode } from "react";
import { Description, Label } from "@heroui/react";

export const LABEL_CLASS = "text-xs leading-4 font-normal text-muted";
export const HINT_CLASS = "text-[11px] leading-[14px] text-muted";
export const MONO_INPUT_CLASS = "font-mono";

// DialogField is a labelled control with an optional hint under it.
export function DialogField({
  id,
  label,
  hint,
  children,
  className,
}: {
  id: string;
  label: string;
  hint?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={`flex min-w-0 flex-col gap-1.5 ${className ?? ""}`}>
      <Label htmlFor={id} className={LABEL_CLASS}>{label}</Label>
      {children}
      {hint ? <Description className={HINT_CLASS}>{hint}</Description> : null}
    </div>
  );
}
