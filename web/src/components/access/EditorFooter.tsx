import { Button } from "@heroui/react";
import { APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { ErrorCard } from "@/components/ui/ErrorCard";

export function ScopeError({error, message, onRetry}:{error:Error; message?:string; onRetry?:()=>void}) {
  const intl=useOptionalIntl();
  return <div role="alert"><ErrorCard message={error instanceof APIError && error.args?.scopeInventory==="unknown"
    ? intl.formatMessage({id:"web.access.scope_counts.unverified",defaultMessage:"Current server counts are unknown. The workload identity must be verified before this change can be confirmed.",description:"The selected workload API is unreachable, so the panel cannot issue a confirmation for this scope."})
    : message ?? error.message} onRetry={onRetry}/></div>;
}

export function EditorFooter({
  ready,
  busy,
  disabled,
  destructive,
  error,
  onPreview,
  onSave,
  onCancel,
}: {
  ready: boolean;
  busy: boolean;
  disabled?: boolean;
  destructive?: boolean;
  error: Error | null;
  onPreview: () => void;
  onSave: () => void;
  onCancel: () => void;
}) {
  const intl = useOptionalIntl();
  return (
    <>
      {error && <ScopeError error={error}/>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="ghost" isDisabled={busy} onPress={onCancel}>
          {intl.formatMessage(m.cancel)}
        </Button>
        <Button
          size="sm"
          variant={ready && destructive ? "danger" : "primary"}
          isDisabled={busy || disabled}
          onPress={ready ? onSave : onPreview}
        >
          {intl.formatMessage(ready ? m.confirm : m.preview)}
        </Button>
      </div>
    </>
  );
}
