import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "@heroui/react";
import { Trash2, Upload } from "lucide-react";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { ModuleSources } from "@/lib/endpoints";
import { errorTextIntl } from "@/lib/errors";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { ModulePermissions } from "@/lib/modulePermissions";
import type { ModuleSource } from "@/types";
import { UploadModuleDialog } from "./UploadModuleDialog";

export function useRefreshUploads(cluster: string) {
  const client = useQueryClient();
  return async () => {
    await Promise.all([
      client.invalidateQueries({queryKey: ["module-sources", cluster]}),
      client.invalidateQueries({queryKey: ["modules-catalog", cluster]}),
    ]);
  };
}

export function RemoveUploadDialog({ cluster, source, name, onClose }: {
  cluster: string; source: string; name: string; onClose: () => void;
}) {
  const intl = useOptionalIntl();
  const refresh = useRefreshUploads(cluster);
  const remove = useMutation({
    mutationFn: () => ModuleSources.removeUpload(source, name, cluster),
    onSuccess: async () => { onClose(); await refresh(); },
  });
  return <ConfirmDialog
    open
    onOpenChange={open => { if (!open && !remove.isPending) onClose(); }}
    title={intl.formatMessage({ id: "web.routes.modules.remove_uploaded_module", defaultMessage: "Remove uploaded module?", description: "Modules: title of the remove-upload ConfirmDialog" })}
    description={<>
      <p className="wrap-anywhere">{intl.formatMessage({
        id: "web.routes.modules.remove_uploaded_bundle",
        defaultMessage: "Delete the uploaded bundle for {name} from {source} on {cluster}. You can upload it again later.",
        description: "Confirm deleting one named package from one upload source on the selected workload cluster.",
      }, {name, source, cluster})}</p>
      {remove.error && <p className="text-danger" role="alert">{errorTextIntl(intl, remove.error)}</p>}
    </>}
    confirmLabel={intl.formatMessage({ id: "web.routes.modules.remove_upload", defaultMessage: "Remove upload", description: "Modules: confirm button of the remove-upload dialog; keep it short" })}
    destructive busy={remove.isPending}
    onConfirm={() => remove.mutate()}
  />;
}

/** Source-only operators use the package metadata of this one upload source. */
export function ModuleUploadActions({ cluster, source, access, disabled }: {
  cluster: string; source: ModuleSource; access: ModulePermissions; disabled: boolean;
}) {
  const intl = useOptionalIntl();
  const refresh = useRefreshUploads(cluster);
  const [upload, setUpload] = useState(false);
  const entries = source.status?.modules ?? [];
  return <div className="mt-2 flex w-full flex-col gap-2">
    {access.upload && <div>
      <Button size="sm" variant="outline" isDisabled={disabled} onPress={() => setUpload(true)}>
        <Upload aria-hidden className="size-4" />{intl.formatMessage({ id: "web.routes.modules.upload_module", defaultMessage: "Upload module", description: "Modules: button that opens the dialog to upload a module bundle; keep it short" })}
      </Button>
      {upload && <UploadModuleDialog cluster={cluster} open disabled={disabled}
        onOpenChange={setUpload} sources={[source.metadata.name]} onUploaded={refresh} />}
    </div>}
    {access.removeUpload && entries.map(entry =>
      <RemovePackage key={JSON.stringify(entry)} name={entry.name} source={source.metadata.name} cluster={cluster} disabled={disabled} />)}
  </div>;
}

function RemovePackage({cluster, source, name, disabled}: {
  cluster: string; source: string; name: string; disabled: boolean;
}) {
  const intl = useOptionalIntl();
  const [confirming, setConfirming] = useState(false);
  if (disabled && confirming) setConfirming(false);
  return <div className="flex flex-wrap items-center justify-between gap-2">
    <span className="wrap-anywhere font-mono text-xs">{name}</span>
    <Button size="sm" variant="outline" isDisabled={disabled} onPress={() => setConfirming(true)}>
      <Trash2 aria-hidden className="size-4" />{intl.formatMessage({ id: "web.routes.modules.remove_upload", defaultMessage: "Remove upload", description: "Modules: confirm button of the remove-upload dialog; keep it short" })}
    </Button>
    {confirming && !disabled && <RemoveUploadDialog cluster={cluster} source={source} name={name} onClose={() => setConfirming(false)} />}
  </div>;
}
