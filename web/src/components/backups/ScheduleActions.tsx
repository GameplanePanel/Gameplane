import { useState } from "react";
import { Button } from "@heroui/react";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { targetLabel, type FleetTarget } from "@/lib/fleet";
import { useOptionalIntl } from "@/lib/i18n/format";
import { type ResourceTarget } from "@/lib/resourceTarget";
import { sameSchedule } from "@/lib/scheduleChanges";
import type { BackupSchedule } from "@/types";
import { ErrorBanner } from "./ErrorBanner";
import { useScheduleActions } from "./useScheduleActions";

interface Actions {
  schedule:BackupSchedule;
  state:ReturnType<typeof useScheduleActions>;
  fleetTarget?:FleetTarget;
  onSettings?:()=>void;
  editing?:boolean;
}

// Fleet rows render a switch in the Active column. Server rows render
// their pause and edit buttons alongside this common management control.
export function ScheduleActions({schedule,state,fleetTarget,onSettings,editing}:Actions) {
  const intl = useOptionalIntl();
  const [deleting,setDeleting] = useState<BackupSchedule|null>(null);
  const {managed,canOpenSettings,canRemove,remove,toggle,stale,busy} = state;
  if (deleting && (!canRemove || !sameSchedule(deleting,schedule) ||
      deleting.metadata.resourceVersion !== schedule.metadata.resourceVersion)) setDeleting(null);
  if (managed) {
    const label = intl.formatMessage({ id: "web.routes.tabs.backups.managed_by_server_settings", defaultMessage: "Managed by server settings", description: "Backups tab: opens the server settings that control this schedule" });
    return canOpenSettings && onSettings
      ? <Button size="sm" variant="outline" onPress={onSettings}>{label}</Button>
      : <span className="text-xs text-muted">{label}</span>;
  }
  const deleteLabel = intl.formatMessage({ id: "web.routes.backups.delete", defaultMessage: "Delete", description: "Backups: button that starts deleting a schedule row, and the confirm button of the delete schedule dialog; keep it short" });
  return <>
    {toggle.error && <ErrorBanner err={toggle.error} />}
    {canRemove && <Button size="sm" variant={fleetTarget ? "ghost" : "outline"} isDisabled={busy || editing} onPress={()=>{
      remove.reset();
      setDeleting(schedule);
    }}>{deleteLabel}</Button>}
    {!deleting && stale && <ErrorBanner err={intl.formatMessage({ id: "web.routes.tabs.backups.delete_schedule_changed", defaultMessage: "The schedule changed or was removed. Review the current schedule before deleting.", description: "Server Backups tab: the schedule changed after the user opened the delete confirmation" })} />}
    {deleting && canRemove && <ConfirmDialog
      open
      onOpenChange={open => { if (!open) setDeleting(null); }}
      title={intl.formatMessage({ id: "web.routes.backups.delete_schedule", defaultMessage: "Delete schedule?", description: "Backups: title of the dialog asking whether to delete a schedule" })}
      description={<>
        {fleetTarget ? <>
          <p>{intl.formatMessage({ id: "web.routes.backups.the_cron_schedule_will_be_removed", defaultMessage: "The cron schedule will be removed. Existing backups remain intact; new snapshots on this schedule will stop running until it's recreated.", description: "Backups: text in the delete schedule dialog: the schedule is removed, existing backups stay, and new snapshots stop until it is recreated" })}</p>
          <p className="pt-2">{intl.formatMessage({ id: "web.routes.backups.type_name_to_confirm", defaultMessage: "Type {name} ({target}) to confirm.", description: "Backups: confirmation hint under the delete-schedule dialog; {name} is the schedule name in monospace, {target} is its cluster and namespace" }, { name: <span className="font-mono">{deleting.metadata.name}</span>, target: targetLabel(fleetTarget) })}</p>
        </> : intl.formatMessage({ id: "web.routes.tabs.backups.delete_schedule_hint", defaultMessage: "Deleting this schedule stops future runs. Backups already taken are kept.", description: "Server Backups tab: explains the effect of deleting a schedule" })}
        {remove.error && <ErrorBanner err={remove.error} />}
      </>}
      confirmPhrase={deleting.metadata.name}
      confirmLabel={deleteLabel}
      destructive
      busy={remove.isPending}
      onConfirm={()=>remove.mutate(deleting,{onSuccess:()=>setDeleting(null),onError:error=>{
        if ("status" in error && [404,409,412].includes(Number(error.status))) setDeleting(null);
      }})}
    />}
  </>;
}

export function ServerScheduleActions({schedule,target,editing,onSettings,onEdit}: {
  schedule:BackupSchedule;
  target:ResourceTarget;
  editing:boolean;
  onSettings?:()=>void;
  onEdit:()=>void;
}) {
  const intl = useOptionalIntl();
  const state = useScheduleActions(target,schedule);
  const disabled = state.busy || editing;
  return <>
    {state.canToggle && <Button size="sm" variant="outline" isDisabled={disabled} onPress={()=>state.toggle.mutate()}>
      {schedule.spec.suspend
        ? intl.formatMessage({id:"web.access.resume_schedule",defaultMessage:"Resume schedule",description:"Resume future runs of this backup schedule"})
        : intl.formatMessage({id:"web.access.pause_schedule",defaultMessage:"Pause schedule",description:"Pause future runs of this backup schedule"})}
    </Button>}
    {state.canEdit && <Button size="sm" variant="outline" isDisabled={disabled} onPress={onEdit}>
      {intl.formatMessage({ id: "web.routes.tabs.backups.edit", defaultMessage: "Edit", description: "Server Backups tab: opens the selected backup schedule for editing" })}
    </Button>}
    <ScheduleActions schedule={schedule} state={state} editing={editing} onSettings={onSettings} />
  </>;
}
