import { useState } from "react";
import { useBackupDestinations } from "@/lib/destinations";
import { useRecoveryAccess } from "@/lib/recoveryAccess";
import { hasServerAction, type ResourceTarget } from "@/lib/resourceTarget";
import { scheduleChanges, scheduleProposal } from "@/lib/scheduleChanges";
import { useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import type { BackupSchedule } from "@/types";
import { canEditSchedule } from "./useScheduleActions";
import { buildRetention,validRetention,type RetentionForm } from "./RetentionFields";

type Spec = BackupSchedule["spec"];
const seed = "0 */6 * * *";

export function requiresRestic(spec?:Spec) {
  return spec?.powerPolicy === "stop-copy-restart" || spec?.volumePolicy === "all-data";
}

export function useScheduleDraft(target:ResourceTarget, serverName:string, existing?:BackupSchedule, permissions?:string[]) {
  const access = useRecoveryAccess(target);
  const may = (action:string) => hasServerAction(access,"schedules."+action);
  const original = existing?.spec;
  const active = serverName === target.name && may("view") && hasServerAction(access,"backups.create") &&
    (existing ? canEditSchedule(target,access,existing) : may("create"));
  const [form,setForm] = useState({
    schedule:original?.schedule ?? seed,
    strategy:original?.strategy ?? "restic-snapshot",
    repoName:original?.repoRef?.name ?? "",
    repoKey:original?.repoRef?.key ?? "repo",
    repoUid:undefined as string | undefined,
  });
  const [retention,setRetention] = useState<RetentionForm | undefined>(existing ? original?.retention ?? {} : undefined);
  const isVolumeSnapshot = form.strategy === "volume-snapshot";
  const {data:destinations = [],error,isSuccess,isPending} = useBackupDestinations(target,permissions,target,
    active && !isVolumeSnapshot && (!existing || may("retarget") || !!form.repoName));
  const selected = destinations.find(row=>row.name === form.repoName);
  // Redacted restic inputs belong to the persisted schedule. Do not replace
  // them with the first visible repository when editing an unrelated field.
  const hidden = !!existing && !original?.repoRef && original?.strategy !== "volume-snapshot";
  if (!form.repoUid && destinations.length && (!hidden || form.repoName)) {
    const item = form.repoName ? selected : destinations.find(row=>row.approved) ?? destinations[0];
    if (item?.uid) setForm({...form,repoName:item.name,repoUid:item.uid});
  }

  const strategyChanged = form.strategy !== (original?.strategy ?? "restic-snapshot");
  const repositoryChanged = form.repoName !== (original?.repoRef?.name ?? "") || form.repoKey !== (original?.repoRef?.key ?? "repo");
  const needsDestination = !isVolumeSnapshot && (!hidden || repositoryChanged);
  const current = !needsDestination || !!form.repoUid && selected?.uid === form.repoUid;
  const draft:Spec = {...(original ?? {serverRef:{name:serverName}}),schedule:form.schedule};
  if (!existing || strategyChanged) draft.strategy = form.strategy;
  if (!existing || repositoryChanged || strategyChanged) {
    draft.repoRef = isVolumeSnapshot ? undefined : {name:form.repoName,key:form.repoKey};
  }
  if (retention && retention !== original?.retention) draft.retention = buildRetention(retention);
  const ready = active && current && (!isVolumeSnapshot || !requiresRestic(draft));
  const probes:Record<string,ActionRequest> = {};
  if (ready && may("retention")) {
    const schedule = original?.schedule ?? seed;
    const keepLast = original?.retention?.keepLast === 7 ? 1 : 7;
    const job = {...draft,schedule,retention:{keepLast}};
    probes.retain = scheduleProposal(existing ? "retention" : "create",job,existing);
    if (original?.retention) probes.clear = scheduleProposal("retention",{...job,retention:undefined},existing);
  }
  const permits = useServerActionDecisions(target,probes,true);
  if (!existing && ready && !retention && !permits.checking) {
    // Seed the default only once. Never drop a user's retention choice on
    // refresh or create an unintended deletion job when the duty is missing.
    setRetention(permits("retain") ? {keepLast:7} : {});
  }

  const changes = scheduleChanges(original,draft);
  const valid = ready && !!retention && validRetention(retention) && !!form.schedule.trim() &&
    (!needsDestination || !!form.repoKey) && changes.length > 0 && changes.every(may);
  const requests:Record<string,ActionRequest> = {};
  if (valid) {
    // Creation has one operation. Its server preview checks the accompanying
    // retention permission and all effects before approving POST /schedules.
    for (const action of changes) {
      if (existing || action === "create") requests[action] = scheduleProposal(action,draft,existing);
    }
  }
  const allowed = useServerActionDecisions(target,requests,true);
  const canSave = valid && Object.keys(requests).every(key=>allowed(key));
  const retarget = !existing || may("retarget");
  const clearOnly = !permits("retain") && (permits("clear") || (!original?.retention && !!draft.retention));
  return {
    active,form,setForm,draft,isVolumeSnapshot,retention:retention ?? {},setRetention,
    edit:!existing || may("edit"),retarget,retain:permits("retain") || clearOnly,clearOnly,
    destinations,destinationsLoaded:isSuccess,destinationError:isVolumeSnapshot ? null : error,
    destinationUid:needsDestination ? form.repoUid : undefined,canSave,
    unavailable:(!isPending && !current) ||
      (!allowed.checking && !permits.checking && !!retention && changes.length > 0 && !canSave),
  };
}
