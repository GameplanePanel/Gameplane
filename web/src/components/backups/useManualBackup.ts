import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { APIError } from "@/lib/api";
import { useBackupDestinations } from "@/lib/destinations";
import { useOptionalIntl } from "@/lib/i18n/format";
import { resourceKey, useResourceClient, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";

// Only the server's approved references can be used for a new backup. A
// refresh must never silently choose another recipient, even by the same name.
export function useManualBackup(target:ResourceTarget, enabled:boolean, permissions:readonly string[], onCreated?:()=>void) {
  const intl = useOptionalIntl();
  const { Backups } = useResourceClient(target);
  const qc = useQueryClient();
  const destinations = useBackupDestinations(target,permissions,target,enabled);
  const options = destinations.data ?? [];
  const key = JSON.stringify([target.cluster,target.namespace,target.name,target.uid]);
  const [selection,setSelection] = useState<{target:string; name:string; uid?:string}>();
  const select = (name:string) => {
    const row = options.find(item=>item.name === name);
    setSelection({target:key,name,uid:row?.uid});
  };
  if (selection && (!enabled || selection.target !== key)) setSelection(undefined);
  if (enabled && !selection && options.length === 1) select(options[0].name);
  const selected = selection?.target === key && selection.uid
    ? options.find(row=>row.name === selection.name && row.uid === selection.uid) : undefined;
  const spec = {serverRef:{name:target.name},repoRef:{name:selected?.name ?? "",key:"repo"}};
  const allowed = useServerActionDecisions(target,selected ? {
    create:{...httpAction("backups.create", "POST /backups"),value:{
      apiVersion:"gameplane.local/v1alpha1", kind:"Backup", metadata:{generateName:target.name+"-manual-"}, spec,
    }},
  } : {},true);
  const denied = intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." });
  const create = useMutation({
    mutationFn: () => {
      if (!enabled || !selected?.uid || !allowed("create")) throw new APIError(403,denied);
      return Backups.create(spec,target.namespace,target.uid,selected.uid);
    },
    onSuccess: () => {
      void qc.invalidateQueries({queryKey:resourceKey(target,"backups")});
      void qc.invalidateQueries({queryKey:["fleet","backups"]});
      onCreated?.();
    },
    onError: error => {
      if (error instanceof APIError && [404,409,412].includes(error.status)) {
        void qc.invalidateQueries({queryKey:resourceKey(target,"backup-destinations")});
      }
    },
  });
  const rejected = selected && !allowed.checking && !allowed("create");
  return {
    create, select, selected, options, ready:!!selected && allowed("create") && !create.isPending,
    showOptions:options.length > 1 || (options.length === 1 && !selected),
    empty:destinations.isSuccess && !options.length,
    error:enabled ? destinations.error ?? (rejected || (!destinations.isPending && !destinations.isSuccess) ? denied : null) : null,
  };
}
