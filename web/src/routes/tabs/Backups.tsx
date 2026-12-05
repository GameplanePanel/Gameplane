import {httpAction, useServerActionDecisions, type ActionRequest} from "@/lib/useServerActionDecisions";
import { hasServerAction, useResourceAccess, useResourceClient, useResourceTarget, resourceKey, useResourcePermissions, resourceCan } from "@/lib/resourceTarget";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Archive, CalendarClock, Clock, HardDrive, Upload } from "lucide-react";
import { Button, Table } from "@heroui/react";
import { StatCard } from "@/components/ui/StatCard";
import { PhaseChip, backupAwaitingSnapshot } from "@/components/ui/PhaseChip";

import { APIError } from "@/lib/api";
import { canUploadBackups, restoreSourceName } from "@/lib/backupArchives";
import { useBackupDestinations } from "@/lib/destinations";
import { backupReadOptions, isAuthorizationError, useBackupAccessKey } from "@/lib/backupReadOptions";
import { formatBytes, formatRelative, formatRelativeFuture, parseQuantityToBytes } from "@/lib/utils";
import { ErrorBanner } from "@/components/backups/ErrorBanner";
import { ScheduleForm } from "@/components/backups/ScheduleForm";
import { RestoreDialog } from "@/components/backups/RestoreDialog";
import { BackupDownloadDialog } from "@/components/backups/BackupDownloadDialog";
import { DownloadStartedNote } from "@/components/backups/DownloadStartedNote";
import { DownloadAction } from "@/components/backups/DownloadAction";
import { UploadBackupDialog } from "@/components/backups/UploadBackupDialog";
import { BackupDetailDrawer } from "@/components/backups/BackupDetailDrawer";
import { BackupSize, backupDataSize } from "@/components/backups/BackupSize";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import type { Backup, BackupSchedule } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";

function scheduleMissingOrChanged(error: unknown): boolean {
  return error instanceof APIError && (error.status === 404 || error.status === 409);
}

export function BackupsTab({ name, ns, onOpenBackupSettings }: { name: string; ns?: string; onOpenBackupSettings?: () => void }) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const { Backups } = resourceClient;
  const qc = useQueryClient();
  const permissions = useResourcePermissions();
  const access = useResourceAccess();
  // The access snapshot belongs to the selected cluster and namespace. Keep
  // denied results isolated from later grants and from other resource scopes.
  const accessKey = useBackupAccessKey(resourceTarget, permissions);
  const canReadBackups = hasServerAction(access, "backups.view", resourceCan(permissions, "backups:read"));
  const canReadSchedules = hasServerAction(access, "schedules.view", resourceCan(permissions, "schedules:read"));
  const canReadRestores = hasServerAction(access, "restores.view", resourceCan(permissions, "backups:read"));
  const [scheduleEditor, setScheduleEditor] = useState<"new" | BackupSchedule | null>(null);
  const [deleting, setDeleting] = useState<BackupSchedule | null>(null);
  const [restoringBackup, setRestoringBackup] = useState<Backup | null>(null);
  const [selectedBackup, setSelectedBackup] = useState<string | null>(null);
  const [downloadingBackup, setDownloadingBackup] = useState<Backup | null>(null);
  // Counts started downloads; 0 hides the note. A new count remounts the note, so its timer starts over.
  const [downloadNote, setDownloadNote] = useState(0);
  const [uploading, setUploading] = useState(false);
  const [stagedRestore, setStagedRestore] = useState<string>();

  const { data: backupsData, error: backupRequestError } = useQuery({
    queryKey: [...resourceKey(resourceTarget, "backups"), "access", accessKey, resourceTarget.uid, access?.availableActions],
    ...backupReadOptions(canReadBackups, 5000),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Backups.list(ns),
  });
  const { data: schedulesData, error: scheduleRequestError } = useQuery({
    queryKey: [...resourceKey(resourceTarget, "schedules"), "access", accessKey, resourceTarget.uid, access?.availableActions],
    ...backupReadOptions(canReadSchedules, false),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Schedules.list(ns),
  });
  const { data: restoresData, error: restoreRequestError } = useQuery({
    queryKey: [...resourceKey(resourceTarget, "restores"), "access", accessKey, resourceTarget.uid, access?.availableActions],
    ...backupReadOptions(canReadRestores, 5000),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Restores.list(ns),
  });
  const { data: destinations = [], error: destinationError, isSuccess: destinationsLoaded } = useBackupDestinations(resourceTarget, permissions, resourceTarget);
  const backupsDenied = !canReadBackups || isAuthorizationError(backupRequestError);
  const schedulesDenied = !canReadSchedules || isAuthorizationError(scheduleRequestError);
  const restoresDenied = !canReadRestores || isAuthorizationError(restoreRequestError);
  const backupDenied = intl.formatMessage({ id: "web.routes.tabs.backups.backups_access_denied", defaultMessage: "You do not have permission to view backups in this cluster and namespace.", description: "Backups tab: access denied message for the selected server's backups" });
  const scheduleDenied = intl.formatMessage({ id: "web.routes.tabs.backups.schedules_access_denied", defaultMessage: "You do not have permission to view schedules in this cluster and namespace.", description: "Backups tab: access denied message for the selected server's schedules" });
  const restoreDenied = intl.formatMessage({ id: "web.routes.tabs.backups.restores_access_denied", defaultMessage: "You do not have permission to view restores in this cluster and namespace.", description: "Backups tab: access denied message for the selected server's restores" });
  const backupsError = backupsDenied ? new APIError(403, backupDenied) : backupRequestError;
  const schedulesError = schedulesDenied ? new APIError(403, scheduleDenied) : scheduleRequestError;
  const restoresError = restoresDenied ? new APIError(403, restoreDenied) : restoreRequestError;
  // A denied refetch must not keep displaying a previous successful response.
  const backups = backupsDenied ? undefined : backupsData;
  const schedules = schedulesDenied ? undefined : schedulesData;
  const restores = restoresDenied ? undefined : restoresData;
  const writeSchedule = resourceCan(permissions, "schedules:write");
  const canManageSchedules = !schedulesDenied && ["schedules.edit", "schedules.retention", "schedules.retarget"].some(id => hasServerAction(access, id, writeSchedule));
  const canCreateSchedule = hasServerAction(access, "schedules.create", writeSchedule);
  const removeSchedule = useMutation({
    mutationFn: (schedule: BackupSchedule) => resourceClient.Schedules.remove(schedule.metadata.name, ns, schedule.metadata),
    onError: async error => {
      if (scheduleMissingOrChanged(error)) {
        await qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "schedules") });
        setDeleting(null);
      }
    },
    onSuccess: () => {
      setDeleting(null);
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "schedules") });
      void qc.invalidateQueries({ queryKey: ["fleet", "schedules"] });
    },
  });

  const [destinationChoice, setDestinationChoice] = useState("");
  const scopedDestinations = access?.availableActions !== undefined && hasServerAction(access, "backups.create");
  const chosenDestination = destinations.length === 1 ? destinations[0]
    : scopedDestinations ? destinations.find(d => d.name === destinationChoice) : undefined;

  const createNow = useMutation({
    mutationFn: (destinationName: string) =>
      Backups.create(
        {
          serverRef: { name },
          repoRef: { name: destinationName, key: "repo" },
        },
        ns, resourceTarget.uid,
      ),
    onSuccess: () => Promise.all([qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "backups", ns) }), qc.invalidateQueries({ queryKey: ["fleet"] })]),
  });

  const backupNowHint =
    destinationsLoaded && destinations.length === 0
      ? intl.formatMessage({ id: "web.routes.tabs.backups.backup_now_hint_no_destination", defaultMessage: "No backup destination configured. See this server’s Settings → Scheduled backups.", description: "Backups tab: directs the user to the server settings section with the destination management link" })
      : destinations.length > 1 && !scopedDestinations
        ? intl.formatMessage({ id: "web.routes.tabs.backups.backup_now_hint_many_destinations", defaultMessage: "Multiple destinations configured — use the Backups page to pick one.", description: "Backups tab: hint under the Back up now button when several backup destinations exist; points to the dashboard Backups page to choose one" })
        : undefined;

  const serverBackups = backups?.items.filter((b) => b.spec.serverRef.name === name) ?? [];
  const serverSchedules = schedules?.items.filter((s) => s.spec.serverRef.name === name) ?? [];
  const serverRestores = restores?.items.filter(r => r.accessTarget ? r.accessTarget.uid === resourceTarget.uid : r.spec?.serverRef?.name === name) ?? [];

  const requests: Record<string, ActionRequest> = {
    upload: {...httpAction("restores.upload", "POST /restores:upload"), resource: {name, uid: resourceTarget.uid ?? ""}},
  };
  if (chosenDestination) requests.create = {...httpAction("backups.create", "POST /backups"), value: {
    apiVersion: "gameplane.local/v1alpha1", kind: "Backup", metadata: {generateName: name + "-manual-"},
    spec: {serverRef: {name}, repoRef: {name: chosenDestination.name, key: "repo"}},
  }};
  for (const schedule of serverSchedules) {
    const m = schedule.metadata;
    if (m.uid) {
      const resource = {name: m.name, uid: m.uid, generation: m.generation};
      requests["delete/" + m.uid] = {...httpAction("schedules.delete", "DELETE /schedules/{name}"), resource};
      requests["toggle/" + m.uid] = {...httpAction(schedule.spec.suspend ? "schedules.resume" : "schedules.pause", "PUT /schedules/{name}"), resource, value: {...schedule, spec: {...schedule.spec, suspend: !schedule.spec.suspend}}};
    }
  }
  for (const b of serverBackups) {
    if (!b.metadata.uid) continue;
    const resource = {name: b.metadata.name, uid: b.metadata.uid, generation: b.metadata.generation};
    requests["download/" + resource.uid] = {...httpAction("backups.download", "GET /backups/{name}:download"), resource};
    requests["restore/" + resource.uid] = {...httpAction(b.spec.strategy === "volume-snapshot" ? "restores.createNew" : "restores.applyExisting", "POST /restores"), resource, value: {
      apiVersion: "gameplane.local/v1alpha1", kind: "Restore", metadata: {generateName: "restore-"},
      spec: {serverRef: {name: b.spec.strategy === "volume-snapshot" ? name + "-restored" : name}, backupRef: {name: b.metadata.name}},
    }};
  }
  const allowed = useServerActionDecisions(resourceTarget, requests);
  const canUpload = allowed("upload", canUploadBackups(permissions));
  const backupNowDisabled = !chosenDestination || createNow.isPending || !allowed("create", resourceCan(permissions, "backups:write"));
  const toggleSchedule = useMutation({
    mutationFn: (s: BackupSchedule) => resourceClient.Schedules.patchSpec(s.metadata.name, current => {
      if (current.metadata.uid !== s.metadata.uid || current.spec.suspend !== s.spec.suspend) throw new APIError(409, intl.formatMessage({id:"web.components.backups.schedule_form.changed",defaultMessage:"This schedule changed. Reopen it to edit the latest version.",description:"Schedule editor: conflict while saving a changed or replaced schedule"}));
      return {...current.spec, suspend: !s.spec.suspend};
    }, ns),
    onSettled: () => qc.invalidateQueries({queryKey: resourceKey(resourceTarget, "schedules")}),
  });

  // Summary tiles, derived from the same lists the table renders.
  const succeeded = serverBackups.filter((b) => b.status?.phase === "Succeeded");
  const completions = succeeded
    .map((b) => b.status?.completionTime)
    .filter((t): t is string => Boolean(t))
    .sort();
  const lastBackupAt = completions[completions.length - 1];
  const nextRuns = serverSchedules
    .filter((s) => !s.spec.suspend)
    .map((s) => s.status?.nextScheduleTime)
    .filter((t): t is string => Boolean(t))
    .sort();
  const nextBackupAt = nextRuns[0];
  // Only backups with a known data size count; older volume snapshots are left out (OD-8).
  const withDataSize = succeeded.filter((b) => Boolean(backupDataSize(b)));
  const totalBytes = withDataSize.reduce((acc, b) => acc + parseQuantityToBytes(backupDataSize(b)), 0);
  const totalCoverage = totalBytes > 0 && withDataSize.length < succeeded.length
    ? intl.formatMessage({ id: "web.routes.tabs.backups.total_size_coverage", defaultMessage: "across {covered} of {total} {total, plural, one {backup} other {backups}}", description: "Backups tab: line under the Total data size card when some successful backups have no recorded data size and are left out of the total; {covered} backups are counted out of {total} successful ones" }, { covered: String(withDataSize.length), total: String(succeeded.length) })
    : undefined;
  const unavailable = intl.formatMessage({ id: "web.routes.tabs.backups.unavailable", defaultMessage: "Unavailable", description: "Backups: stat value shown when the backup or schedule data could not be loaded" });
  const emptyValue = intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" });

  return (
    <div className="space-y-6 p-6">
      {backupsError && <ErrorBanner err={backupsError} />}
      {schedulesError && <ErrorBanner err={schedulesError} />}
      {restoresError && <ErrorBanner err={restoresError} />}
      {toggleSchedule.error && <ErrorBanner err={toggleSchedule.error} />}
      {destinationError && <ErrorBanner err={destinationError} />}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <StatCard
          label={intl.formatMessage({ id: "web.routes.tabs.backups.last_backup", defaultMessage: "Last backup", description: "Backups tab: stat card label for the time of the most recent backup; the value shows that time relative to now, or Unavailable" })}
          value={backupsError ? unavailable : formatRelative(lastBackupAt, intl)}
          icon={<Clock size={16} />}
          accent="primary"
        />
        <StatCard
          label={intl.formatMessage({ id: "web.routes.tabs.backups.next_backup", defaultMessage: "Next backup", description: "Backups tab: stat card label for when the next scheduled backup will run; the value shows a relative time or a dash" })}
          value={schedulesError ? unavailable : nextBackupAt ? formatRelativeFuture(nextBackupAt, intl) : emptyValue}
          icon={<CalendarClock size={16} />}
          accent="success"
        />
        <StatCard
          label={intl.formatMessage({ id: "web.routes.tabs.backups.backups", defaultMessage: "Backups", description: "Backups tab: stat card label for the number of backups; also the section heading above the backup list" })}
          value={backups ? serverBackups.length : emptyValue}
          icon={<Archive size={16} />}
          accent="violet"
        />
        <StatCard
          label={intl.formatMessage({ id: "web.routes.tabs.backups.total_size", defaultMessage: "Total data size", description: "Backups tab: stat card label for the sum of the data sizes recorded by successful backups of this server" })}
          value={backupsError ? unavailable : totalBytes ? formatBytes(totalBytes) : emptyValue}
          sub={backupsError ? undefined : totalCoverage}
          icon={<HardDrive size={16} />}
          accent="warning"
        />
      </div>

      <section>
        <div className="flex items-center justify-between pb-3">
          <h2 className="text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.schedules", defaultMessage: "Schedules", description: "Backups tab: section heading above the list of backup schedules for this server" })}</h2>
          <Button
            size="sm"
            variant="outline"
            onPress={() => setScheduleEditor("new")}
            isDisabled={scheduleEditor !== null || !canCreateSchedule}
          >{intl.formatMessage({ id: "web.routes.tabs.backups.new_schedule", defaultMessage: "New schedule", description: "Backups tab: button that opens the form to create a new backup schedule; keep it short" })}</Button>
        </div>
        {scheduleEditor && (scheduleEditor === "new" ? canCreateSchedule : canManageSchedules) && (
          <ScheduleForm
            key={scheduleEditor === "new" ? "new" : scheduleEditor.metadata.name}
            existing={scheduleEditor === "new" ? undefined : scheduleEditor}
            serverName={name}
            target={resourceTarget}
            ns={ns}
            onClose={() => setScheduleEditor(null)}
          />
        )}
        {serverSchedules.length > 1 && (
          <div className="mb-3 rounded border border-warning/30 bg-warning/5 px-3 py-2 text-xs text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.this_server_has_multiple_backup", defaultMessage: "This server has multiple backup schedules — consider consolidating to avoid duplicate backups.", description: "Backups tab: warning note shown when the server has more than one backup schedule, advising to combine them to avoid duplicate backups" })}</div>
        )}
        <div className="space-y-1 pt-2">
          {serverSchedules.map((s) => {
            const serverOwner = s.metadata.ownerReferences?.find(owner =>
              owner.controller && owner.kind === "GameServer" && owner.name === name);
            const canOpenSettings = access?.canWrite && onOpenBackupSettings &&
              (!resourceTarget.uid || serverOwner?.uid === resourceTarget.uid);
            return (
              <div
                key={s.metadata.name}
                className="flex flex-wrap items-center justify-between gap-3 rounded border border-border bg-surface/30 px-4 py-2 text-sm"
              >
                <div className="flex min-w-0 flex-wrap items-center gap-3">
                  <span className="break-all font-mono">{s.metadata.name}</span>
                  <span className="text-foreground/60">{s.spec.schedule}</span>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.next", defaultMessage: "Next:", description: "Backups tab: label in front of the next run time shown on a backup schedule row" })} {formatRelativeFuture(s.status?.nextScheduleTime, intl)}</span>
                  {serverOwner ? (
                    <Button size="sm" variant="outline" isDisabled={!canOpenSettings} onPress={onOpenBackupSettings}>
                      {intl.formatMessage({ id: "web.routes.tabs.backups.managed_by_server_settings", defaultMessage: "Managed by server settings", description: "Backups tab: opens the server settings that control this schedule" })}
                    </Button>
                  ) : (
                    <>
                      {access?.availableActions && allowed("toggle/" + s.metadata.uid) && <Button size="sm" variant="outline" isDisabled={toggleSchedule.isPending} onPress={() => toggleSchedule.mutate(s)}>{s.spec.suspend ? intl.formatMessage({id:"web.access.resume_schedule",defaultMessage:"Resume schedule",description:"Resume future runs of this backup schedule"}) : intl.formatMessage({id:"web.access.pause_schedule",defaultMessage:"Pause schedule",description:"Pause future runs of this backup schedule"})}</Button>}
                      <Button size="sm" variant="outline" isDisabled={!canManageSchedules || scheduleEditor !== null} onPress={() => setScheduleEditor(s)}>
                        {intl.formatMessage({ id: "web.routes.tabs.backups.edit", defaultMessage: "Edit", description: "Server Backups tab: opens the selected backup schedule for editing" })}
                      </Button>
                      <Button size="sm" variant="outline" isDisabled={!allowed("delete/" + s.metadata.uid, writeSchedule) || scheduleEditor !== null || !s.metadata.uid || !s.metadata.resourceVersion} onPress={() => {
                        removeSchedule.reset();
                        setDeleting(s);
                      }}>
                        {intl.formatMessage({ id: "web.routes.backups.delete", defaultMessage: "Delete", description: "Backups: button that starts deleting a schedule row, and the confirm button of the delete schedule dialog; keep it short" })}
                      </Button>
                    </>
                  )}
                </div>
              </div>
            );
          })}
          {schedules && serverSchedules.length === 0 && !scheduleEditor && (
            <p className="text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.no_schedules_yet", defaultMessage: "No schedules yet.", description: "Backups tab: empty-state text in the schedules section, shown when the server has no backup schedules" })}</p>
          )}
        </div>
        {!deleting && scheduleMissingOrChanged(removeSchedule.error) && (
          <ErrorBanner err={intl.formatMessage({ id: "web.routes.tabs.backups.delete_schedule_changed", defaultMessage: "The schedule changed or was removed. Review the current schedule before deleting.", description: "Server Backups tab: the schedule changed after the user opened the delete confirmation" })} />
        )}
        {deleting && allowed("delete/" + deleting.metadata.uid, writeSchedule) && (
          <ConfirmDialog
            open
            onOpenChange={open => { if (!open) setDeleting(null); }}
            title={intl.formatMessage({ id: "web.routes.backups.delete_schedule", defaultMessage: "Delete schedule?", description: "Backups: title of the dialog asking whether to delete a schedule" })}
            description={<>
              {intl.formatMessage({ id: "web.routes.tabs.backups.delete_schedule_hint", defaultMessage: "Deleting this schedule stops future runs. Backups already taken are kept.", description: "Server Backups tab: explains the effect of deleting a schedule" })}
              {removeSchedule.error && <ErrorBanner err={removeSchedule.error} />}
            </>}
            confirmPhrase={deleting.metadata.name}
            confirmLabel={intl.formatMessage({ id: "web.routes.backups.delete", defaultMessage: "Delete", description: "Backups: button that starts deleting a schedule row, and the confirm button of the delete schedule dialog; keep it short" })}
            destructive
            busy={removeSchedule.isPending}
            onConfirm={() => removeSchedule.mutate(deleting)}
          />
        )}
      </section>

      {serverRestores.length > 0 && (
        <section>
          <h2 className="pb-3 text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.recent_restores", defaultMessage: "Recent restores", description: "Backups tab: section heading above the list of recent restores; shown only when there are restores" })}</h2>
          <div className="space-y-1">
            {serverRestores.map((r) => (
              <div
                key={r.metadata.name}
                className="flex justify-between rounded border border-border bg-surface/30 px-4 py-2 text-sm"
              >
                <span className="font-mono">{restoreSourceName(r) || r.metadata.name}</span>
                <span className="text-foreground/60">
                  <PhaseChip phase={r.status?.phase} />
                  {r.status?.phase === "AwaitingConfirmation" && hasServerAction(access, "restores.applyExisting") && <Button size="sm" variant="outline" onPress={() => setStagedRestore(r.metadata.name)}>{intl.formatMessage({id:"web.components.backups.upload_backup_dialog.confirm",defaultMessage:"Confirm restore",description:"Upload dialog: button that confirms and starts the restore; keep it short"})}</Button>}
                  {r.status?.completionTime &&
                    <> {intl.formatMessage({ id: "web.routes.tabs.backups.restore_completed_relative", defaultMessage: "· {time}", description: "Backups: restore row suffix; {time} is how long ago the restore completed" }, { time: formatRelative(r.status.completionTime, intl) })}</>}
                </span>
              </div>
            ))}
          </div>
        </section>
      )}

      <section>
        <div className="flex items-center justify-between pb-3">
          <h2 className="text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.backups", defaultMessage: "Backups", description: "Backups tab: stat card label for the number of backups; also the section heading above the backup list" })}</h2>
          {/* The disabled reason lives on a wrapping element's title
              (react-aria's Button strips a bare `title` prop) so the
              button's accessible name stays its visible text. */}
          <div className="flex items-center gap-2">
            {scopedDestinations && destinations.length > 1 && <select className="rounded border border-border bg-surface p-1 text-sm"
              aria-label={intl.formatMessage({ id: "web.routes.backups.destination", defaultMessage: "Destination", description: "Backups: accessible name of the backup destination dropdown in the back-up-now dialog" })}
              value={chosenDestination?.name ?? ""} onChange={e => setDestinationChoice(e.target.value)}>
              <option value="">{intl.formatMessage({ id: "web.routes.backups.select_a_destination", defaultMessage: "Select a destination…", description: "Backups: grey placeholder of the destination dropdown in the back-up-now dialog, asking the user to pick a backup destination" })}</option>
              {destinations.map(d => <option key={d.name} value={d.name}>{d.name}</option>)}
            </select>}
            <span title={backupNowHint}>
              <Button
                size="sm"
                onPress={() => chosenDestination && createNow.mutate(chosenDestination.name)}
                isDisabled={backupNowDisabled}
              >
                {createNow.isPending
                  ? intl.formatMessage({ id: "web.routes.tabs.backups.starting", defaultMessage: "Starting…", description: "Backups: label of the Back up now button while the backup is being started" })
                  : intl.formatMessage({ id: "web.routes.tabs.backups.back_up_now", defaultMessage: "Back up now", description: "Backups: label of the button that starts a backup immediately" })}
              </Button>
            </span>
            {canUpload && (
              <Button size="sm" variant="outline" onPress={() => setUploading(true)}>
                <Upload className="h-4 w-4" aria-hidden="true" />
                {intl.formatMessage({ id: "web.routes.tabs.backups.upload_backup", defaultMessage: "Upload backup", description: "Backups tab: button that opens the dialog for restoring this server from an uploaded .tar.gz or .zip archive; keep it short" })}
              </Button>
            )}
          </div>
        </div>
        {createNow.error && <ErrorBanner err={createNow.error} />}
        {downloadNote > 0 && <DownloadStartedNote key={downloadNote} onDismiss={() => setDownloadNote(0)} />}
        <Table.Root>
          <Table.ScrollContainer>
            <Table.Content aria-label={intl.formatMessage({ id: "web.routes.tabs.backups.backups_table", defaultMessage: "Backups table", description: "Backups tab: accessible label of the backups table, read by screen readers; not shown as text" })} keyboardNavigationBehavior="arrow">
              <Table.Header>
                <Table.Column key="name" isRowHeader>{intl.formatMessage({ id: "web.routes.tabs.backups.name", defaultMessage: "Name", description: "Backups tab: column heading for the backup name in the backups table; keep it short" })}</Table.Column>
                <Table.Column key="phase">{intl.formatMessage({ id: "web.routes.tabs.backups.phase", defaultMessage: "Phase", description: "Backups tab: column heading for the current phase of each backup in the backups table; keep it short" })}</Table.Column>
                <Table.Column key="size">{intl.formatMessage({ id: "web.routes.tabs.backups.size", defaultMessage: "Size", description: "Backups tab: column heading for the size of each backup in the backups table; keep it short" })}</Table.Column>
                <Table.Column key="completed">{intl.formatMessage({ id: "web.routes.tabs.backups.completed", defaultMessage: "Completed", description: "Backups tab: column heading for when each backup finished in the backups table; keep it short" })}</Table.Column>
                <Table.Column key="actions" id="actions" className="text-end">{intl.formatMessage({ id: "web.routes.tabs.backups.actions", defaultMessage: "Actions", description: "Backups tab: column heading for the row action buttons at the end of the backups table; keep it short" })}</Table.Column>
              </Table.Header>
              <Table.Body>
                {serverBackups.map((b) => {
                  const restorable =
                    b.status?.phase === "Succeeded" && !backupAwaitingSnapshot(b.status);
                  return (
                    <Table.Row
                      key={b.metadata.name}
                      className="cursor-pointer"
                      onAction={() => setSelectedBackup(b.metadata.name)}
                    >
                      <Table.Cell className="font-mono">{b.metadata.name}</Table.Cell>
                      <Table.Cell>
                        <PhaseChip phase={b.status?.phase} awaitingSnapshot={backupAwaitingSnapshot(b.status)} />
                      </Table.Cell>
                      <Table.Cell className="font-mono"><BackupSize backup={b} /></Table.Cell>
                      <Table.Cell className="font-mono text-foreground/60">
                        {formatRelative(b.status?.completionTime, intl)}
                      </Table.Cell>
                      <Table.Cell onClick={(e) => e.stopPropagation()}>
                        <div className="flex items-center justify-end gap-2">
                          <Button
                            size="sm"
                            variant="outline"
                            isDisabled={!restorable || !allowed("restore/" + b.metadata.uid, resourceCan(permissions, "backups:restore"))}
                            onPress={() => setRestoringBackup(b)}
                          >{intl.formatMessage({ id: "web.routes.tabs.backups.restore", defaultMessage: "Restore", description: "Backups tab: row button that opens the restore dialog for one backup; disabled when the backup cannot be restored; keep it short" })}</Button>
                          <DownloadAction backup={b} allowed={access?.availableActions ? allowed("download/" + b.metadata.uid) : undefined} permissions={permissions} onDownload={setDownloadingBackup} />
                        </div>
                      </Table.Cell>
                    </Table.Row>
                  );
                })}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table.Root>
      </section>

      <BackupDownloadDialog
        backup={backupsDenied ? null : downloadingBackup}
        target={resourceTarget}
        ns={ns}
        onClose={() => setDownloadingBackup(null)}
        onStarted={() => setDownloadNote((n) => n + 1)}
      />
      {((uploading && hasServerAction(access, "restores.upload", canUpload)) || stagedRestore) && (
        <UploadBackupDialog serverName={name} stagedRestore={stagedRestore} target={resourceTarget} ns={ns} onClose={() => {setUploading(false); setStagedRestore(undefined);}} />
      )}
      <RestoreDialog
        backup={backupsDenied ? null : restoringBackup}
        target={resourceTarget}
        defaultServer={name}
        ns={ns}
        onClose={() => setRestoringBackup(null)}
      />
      <BackupDetailDrawer
        target={resourceTarget}
        name={backupsDenied ? null : selectedBackup}
        ns={ns}
        onClose={() => setSelectedBackup(null)}
        onRestore={(b) => {
          setSelectedBackup(null);
          setRestoringBackup(b);
        }}
        onDownload={(b) => {
          setSelectedBackup(null);
          setDownloadingBackup(b);
        }}
      />
    </div>
  );
}
