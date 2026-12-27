import { useMutation, useQueryClient } from "@tanstack/react-query";
import { APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useRecoveryAccess } from "@/lib/recoveryAccess";
import { hasServerAction, resourceKey, useResourceClient, type ResourceTarget, type ServerAccess } from "@/lib/resourceTarget";
import { sameSchedule, scheduleProposal, serverManaged } from "@/lib/scheduleChanges";
import { readServerActionDecisions, useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import type { BackupSchedule } from "@/types";

function boundSchedule(target: ResourceTarget, schedule: BackupSchedule) {
  const m = schedule.metadata;
  return !!target.uid && !!target.namespace && !!m.uid && !!m.generation && !!m.resourceVersion &&
    m.namespace === target.namespace && schedule.spec.serverRef.name === target.name &&
    schedule.accessTarget?.name === target.name && schedule.accessTarget.uid === target.uid;
}

export function canEditSchedule(target: ResourceTarget, access: ServerAccess | undefined, schedule: BackupSchedule) {
  return boundSchedule(target,schedule) && !serverManaged(schedule) && hasServerAction(access,"schedules.view") &&
    hasServerAction(access, "backups.create") &&
    ["schedules.edit","schedules.retarget","schedules.retention"].some(id => hasServerAction(access,id));
}

export function useScheduleActions(target: ResourceTarget, schedule: BackupSchedule, fleet = false) {
  const intl = useOptionalIntl();
  const access = useRecoveryAccess(target,!fleet);
  const { Schedules } = useResourceClient(target);
  const qc = useQueryClient();
  const managed = serverManaged(schedule);
  const owner = schedule.metadata.ownerReferences?.find(ref => ref.kind === "GameServer");
  const bound = boundSchedule(target,schedule);
  const canOpenSettings = managed && bound &&
    (fleet ? schedule.canOpenSettings === true : !!access?.fullSettings && access.canWrite && hasServerAction(access,"schedules.view")) &&
    (!owner || (owner.name === target.name && owner.uid === target.uid));

  const requests: Record<string,ActionRequest> = {};
  const action = schedule.spec.suspend ? "resume" : "pause";
  const changes = {...schedule.spec, suspend: !schedule.spec.suspend};
  if (!managed && bound && (fleet || hasServerAction(access,"schedules.view"))) {
    if (!fleet || schedule.canDelete) requests.delete = scheduleProposal("delete",schedule.spec,schedule);
    if (fleet ? schedule.canToggle : hasServerAction(access,"schedules."+action)) requests.toggle = scheduleProposal(action,changes,schedule);
  }
  // The fleet list already projects current job decisions. Only preview a
  // selected change there, so a large fleet never polls once per server.
  const allowed = useServerActionDecisions(target,fleet ? {} : requests,true);
  const permitted = (key:string) => !!requests[key] && (fleet || allowed(key));
  const verified = async (key:string) => permitted(key) &&
    (!fleet || (await readServerActionDecisions(target,{[key]:requests[key]}))[key]);
  const refresh = () => Promise.all([
    qc.invalidateQueries({ queryKey: resourceKey(target,"schedules") }),
    qc.invalidateQueries({ queryKey: ["fleet","schedules"] }),
  ]);
  const changed = () => new APIError(409, intl.formatMessage({ id: "web.components.backups.schedule_form.changed", defaultMessage: "This schedule changed. Reopen it to edit the latest version.", description: "Schedule editor: conflict while saving a changed or replaced schedule" }));
  const toggle = useMutation({
    mutationFn: async () => {
      if (!await verified("toggle")) throw changed();
      return Schedules.patchSpec(schedule.metadata.name,current => {
        if (!sameSchedule(schedule,current)) throw changed();
        return changes;
      }, target.namespace, target.uid);
    },
    onSettled: refresh,
  });
  const remove = useMutation({
    mutationFn: async (reviewed: BackupSchedule) => {
      if (!await verified("delete") || !sameSchedule(reviewed,schedule) ||
          reviewed.metadata.resourceVersion !== schedule.metadata.resourceVersion) throw changed();
      return Schedules.remove(reviewed.metadata.name,target.namespace,reviewed.metadata);
    },
    onSettled: refresh,
  });
  const stale = remove.error instanceof APIError && [404,409,412].includes(remove.error.status);
  return {
    managed, canOpenSettings, canEdit:canEditSchedule(target,access,schedule),
    canToggle:permitted("toggle"), canRemove:permitted("delete"),
    toggle, remove, stale, busy:toggle.isPending || remove.isPending,
  };
}
