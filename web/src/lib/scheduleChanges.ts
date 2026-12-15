import { hashKey } from "@tanstack/react-query";
import type { BackupSchedule } from "@/types";
import { httpAction } from "./useServerActionDecisions";

type Policy = Partial<BackupSchedule["spec"]>;
type Action = "create" | "edit" | "retarget" | "retention" | "pause" | "resume" | "delete";

export function samePolicy(a?:Policy, b?:Policy) {
  return hashKey([a]) === hashKey([b]);
}

// Mirror access.ScheduleChanges so the review covers every affected duty.
// The API checks the complete job, including power effects and any deletion.
export function scheduleChanges(before?:Policy, after?:Policy): Action[] {
  if (!after) return before ? ["delete"] : [];
  const actions = new Set<Action>();
  if (!before) actions.add("create");
  const defaults = {
    strategy:"restic-snapshot", powerPolicy:"preserve", volumePolicy:"primary-only",
    concurrencyPolicy:"Forbid", suspend:false, quiesce:true,
  };
  const old = {...defaults,...before};
  const next = {...defaults,...after};
  const changed = (key:keyof Policy) => hashKey([old[key]]) !== hashKey([next[key]]);
  if (changed("retention")) actions.add("retention");
  if (changed("concurrencyPolicy")) {
    if (old.concurrencyPolicy === "Replace" || next.concurrencyPolicy === "Replace") actions.add("retention");
    else if (before) actions.add("edit");
  }
  if (before) {
    if (changed("serverRef") || changed("repoRef") || changed("strategy")) actions.add("retarget");
    if (changed("suspend")) actions.add(next.suspend ? "pause" : "resume");
    if (changed("schedule") || changed("powerPolicy") || changed("volumePolicy") || changed("quiesce") ||
        changed("volumeSnapshotClassName") || changed("startingDeadlineSeconds")) actions.add("edit");
  }
  return [...actions];
}

export function scheduleRequest(action:Action) {
  return httpAction("schedules."+action,action === "create" ? "POST /schedules" :
    action === "delete" ? "DELETE /schedules/{name}" : "PUT /schedules/{name}");
}

export function serverManaged(schedule:BackupSchedule) {
  return schedule.metadata.ownerReferences?.some(ref => ref.kind === "GameServer") === true;
}
