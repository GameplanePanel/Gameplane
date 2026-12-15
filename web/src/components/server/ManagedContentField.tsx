import { useId } from "react";
import { Button, Input } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";

interface Props {
  label: string;
  canRemove?: boolean;
  removing?: boolean;
  disabled?: boolean;
  onRemove?: () => void;
  onUndo?: () => void;
}

// A stored override may contain a token or a private location. Only indicate
// its presence. Never place it in an input, including a disabled one.
export function ManagedContentField({ label, canRemove, removing, disabled, onRemove, onUndo }: Props) {
  const intl = useOptionalIntl();
  const id = useId();
  const managed = intl.formatMessage({ id: "web.lib.validation.content_managed", defaultMessage: "Managed through Mods or Modpacks.", description: "A template configuration field controlled through the content actions" });
  const text = removing
    ? intl.formatMessage({ id: "web.server.content.pending_removal", defaultMessage: "Pending removal", description: "An existing content override will be removed after saving" })
    : canRemove
      ? intl.formatMessage({ id: "web.server.content.stored", defaultMessage: "Stored value", description: "A content override exists but is hidden" })
      : managed;
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="text-xs font-medium">{label}</label>
      <div className="flex items-center gap-2">
        <Input id={id} disabled value={text} aria-describedby={id + "-help"} />
        {canRemove && (
          <Button size="sm" variant="ghost" isDisabled={disabled} onPress={removing ? onUndo : onRemove}>
            {removing
              ? intl.formatMessage({ id: "web.server.content.undo", defaultMessage: "Undo", description: "Restore a pending removal of a content override" })
              : intl.formatMessage({ id: "web.server.content.remove", defaultMessage: "Remove", description: "Remove a stored content override when the form is saved" })}
          </Button>
        )}
      </div>
      <p id={id + "-help"} className="text-xs text-muted">
        {removing
          ? intl.formatMessage({ id: "web.server.content.undo_hint", defaultMessage: "Removed when you save. Undo to keep the stored value.", description: "Status of a pending removal of a content override" })
          : canRemove ? managed
          : intl.formatMessage({ id: "web.server.content.managed_hint", defaultMessage: "Use Mods or Modpacks to change this setting.", description: "Use the content controls for an environment field managed by mods or modpacks" })}
      </p>
    </div>
  );
}
