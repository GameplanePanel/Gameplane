import { useState } from "react";
import { validRetention } from "@/components/backups/RetentionFields";
import { useBackupDestinations } from "@/lib/destinations";
import { hasServerAction, resourceCan, useResourceAccess, type ResourceTarget } from "@/lib/resourceTarget";
import { samePolicy, scheduleChanges, scheduleRequest } from "@/lib/scheduleChanges";
import { useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import type { GameServer, InlineBackupPolicy } from "@/types";

type Policy = InlineBackupPolicy | undefined;
type Operation = Parameters<typeof scheduleRequest>[0];

function proposal(action:Operation, next:Policy):ActionRequest {
  return {...scheduleRequest(action),value:{backupPolicy:next ?? null}};
}

export function useInlineBackupPolicy(target:ResourceTarget, selected:boolean, baseline:GameServer | null, draft:GameServer | null) {
  const access = useResourceAccess();
  const old = baseline?.spec.backupPolicy;
  const next = draft?.spec.backupPolicy;
  const changed = !samePolicy(old,next);
  const current = !!target.uid && !!target.namespace && target.uid === baseline?.metadata.uid &&
    target.uid === draft?.metadata.uid && access?.fullSettings === true && access.canWrite &&
    hasServerAction(access,"schedules.view");
  const active = current && (selected || changed);
  const may = (action:Operation) => active && hasServerAction(access,"schedules."+action);
  const canRun = active && hasServerAction(access,"backups.create");
  const options = useBackupDestinations(target, undefined, target, canRun);
  const destinations = options.data ?? [];
  const lookup = (policy:Policy) => destinations.find(row => row.name === policy?.repoRef?.name);
  const first = destinations[0];
  const initial = old ?? (first && {schedule:"0 */6 * * *",repoRef:{name:first.name,key:"repo"}});
  const [pinned,setPinned] = useState<string>();
  const destination = lookup(next);
  const matches = !!destination?.uid && (!changed || pinned === destination.uid);

  // Capture the selection when an edit starts, never from a background
  // refresh. A same-name replacement needs an explicit new selection.
  function select(policy:Policy, reselect:boolean) {
    if (!changed || reselect || !policy || policy.repoRef?.name !== next?.repoRef?.name) {
      setPinned(lookup(policy)?.uid);
    }
  }

  const changes = scheduleChanges(old,next);
  const needsDestination = !!next && changed && !(changes.length === 1 && changes[0] === "pause");
  const validInput = !needsDestination || matches && validRetention(next?.retention);
  const requests:Record<string,ActionRequest> = {};
  if (active && changed && validInput) {
    for (const action of changes) requests[action] = proposal(action,next);
  }
  const controls:Record<string,ActionRequest> = {};
  if (active && old) {
    // Direct schedule deletion requires a child UID. An inline removal
    // instead needs a preview against the parent with an explicit null.
    controls.remove = proposal("delete",undefined);
    const action = old.suspend ? "resume" : "pause";
    if (may(action) && (!old.suspend || lookup(old))) {
      controls.suspend = proposal(action,{...old,suspend:!old.suspend});
    }
  }
  if (!old && initial && may("create")) controls.seed = proposal("create",initial);
  // An entry point alone does not cover the effects of this particular job.
  // Probe with a valid different cron and a retention change. A permitted
  // retention clear may make a previously blocked edit possible.
  const probes:Record<string,ActionRequest> = {};
  // The names and UIDs come from the approved projection. Check the common
  // job effects once, then preview the complete selection before save.
  const alternative = destinations.find(row => row.name !== old?.repoRef?.name);
  const retained = next?.retention && (old?.retention ?? {keepLast:1});
  if (old && alternative && may("retarget")) {
    probes.retargetable = proposal("retarget",{...old,retention:retained,repoRef:{name:alternative.name,key:"repo"}});
  }
  if (next && initial && matches) {
    const job = {...initial,repoRef:next.repoRef};
    if (old && may("edit")) {
      const schedule = old.schedule === "0 0 * * *" ? "0 1 * * *" : "0 0 * * *";
      probes.editable = proposal("edit",{...job,schedule,retention:retained});
    }
    if (may("retention")) {
      const keepLast = old?.retention?.keepLast === 1 ? 2 : 1;
      probes.retainable = proposal("retention",{...job,retention:{keepLast}});
      if (old?.retention) probes.clearable = proposal("retention",{...job,retention:undefined});
    }
  }
  // The preview for the exact draft has a separate query key. Typing a
  // partial cron expression must not invalidate the editable controls.
  const allowed = useServerActionDecisions(target,[controls,probes,requests]);
  const checking = allowed.checking || canRun && options.isPending;
  const permitted = changes.length > 0 && changes.every(key =>
    (key === "delete" || may(key)) && allowed(key));
  const valid = !changed || active && validInput && permitted;
  const permissions = access?.permissions ?? [];
  const manager = resourceCan(permissions,"destinations:read") && resourceCan(permissions,"destinations:manage");
  const unconfigured = !old && may("create") && manager && options.isSuccess && !destinations.length;
  const toggle = active && (!!old !== !!next || allowed(old ? "remove" : "seed"));
  const edit = matches && allowed(old ? "editable" : "seed");
  const clearOnly = !allowed("retainable") && allowed("clearable");
  const retention = matches && (allowed("retainable") || clearOnly) && (!!old || may("create"));
  const retarget = destinations.length > 0 && allowed(old ? "retargetable" : "seed");
  const suspend = !!next && (old ? !!old.suspend !== !!next.suspend || allowed("suspend") : may("create"));
  const unavailable = !checking && !unconfigured && !changed &&
    (!toggle || !!next && (!edit || !retention || clearOnly || !!alternative && !retarget || !suspend));
  return {
    changed,valid,checking,toggle,edit,retention,clearOnly,retarget,suspend,unavailable,unconfigured,
    initial,originalSuspend:old?.suspend,destinations,select,destinationUid:needsDestination ? pinned : undefined,
    error:canRun ? options.error : null,
  };
}
