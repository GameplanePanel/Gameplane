import { Input, Label, TextField, Description } from "@heroui/react";
import { ClusterPicker } from "@/components/ui/ClusterPicker";
import type { AddressPoolState } from "@/lib/clusterChoices";
import { useOptionalIntl } from "@/lib/i18n/format";

/** Chooses the load balancer pool a server's address comes from. Empty lets the address manager choose. */
export function AddressPoolField({ label, labelClassName, hideLabel, value, onChange, choices, placeholder, hint, disabled, className }: {
  label: string;
  labelClassName?: string;
  hideLabel?: boolean;
  value: string;
  onChange: (name: string) => void;
  choices: AddressPoolState;
  placeholder?: string;
  hint?: string;
  disabled?: boolean;
  className?: string;
}) {
  const intl = useOptionalIntl();
  // There is no list to wait for or to retry: the form says why beside the field.
  if (choices.data?.manager === "none") {
    return (
      <TextField className={className ?? "min-w-0 space-y-1.5"} value={value} onChange={onChange} isDisabled={disabled}>
        <Label className={hideLabel ? "sr-only" : labelClassName}>{label}</Label>
        <Input className="w-full" placeholder={placeholder} autoComplete="off" spellCheck={false} />
        {hint && <Description className="text-[11px] text-muted">{hint}</Description>}
      </TextField>
    );
  }
  return (
    <ClusterPicker
      label={label}
      labelClassName={labelClassName}
      hideLabel={hideLabel}
      value={value}
      onChange={onChange}
      choices={choices}
      noChoice={{ label: intl.formatMessage({ id: "web.components.server.address_pool_field.no_choice", defaultMessage: "Let the address manager choose", description: "Address pool dropdown: first entry, for not asking for a pool. The cluster's address manager (MetalLB or Cilium) then picks one" }) }}
      placeholder={placeholder}
      hint={hint}
      disabled={disabled}
      className={className}
    />
  );
}
