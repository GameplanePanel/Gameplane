import {httpAction, useServerActionDecisions, type ActionRequest} from "@/lib/useServerActionDecisions";
import { hasServerAction, useResourceAccess, useResourceClient, useResourceTarget, resourceKey, useResourcePermissions, resourceCan } from "@/lib/resourceTarget";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Archive, CalendarClock, Clock, HardDrive, Upload } from "lucide-react";
import { Button, Table } from "@heroui/react";
import { StatCard } from "@/components/ui/StatCard";
import { PhaseChip, backupAwaitingSnapshot } from "@/components/ui/PhaseChip";

import { APIError } from "@/lib/api";
import {located,useFleetServers} from "@/lib/fleet";
import {restoreTargets} from "@/components/backups/fleetRecovery";
import { backupReady, boundBackup, isDownloadableBackup, isSnapshotBackup, sameBackup, restoreSourceName } from "@/lib/backupArchives";
import {useManualBackup} from "@/components/backups/useManualBackup";
import { backupReadOptions, isAuthorizationError, useBackupAccessKey } from "@/lib/backupReadOptions";
import { transientReadFailure } from "@/lib/queryClient";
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
import {ServerScheduleActions} from "@/components/backups/ScheduleActions";
import {canEditSchedule} from "@/components/backups/useScheduleActions";
import type { Backup, BackupSchedule, Restore } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";

export function BackupsTab({ name, ns, onOpenBackupSettings }: { name: string; ns?: string; onOpenBackupSettings?: () => void }) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const permissions = useResourcePermissions();
  const access = useResourceAccess();
  // The access snapshot belongs to the selected cluster and namespace. Keep
  // denied results isolated from later grants and from other resource scopes.
  const accessKey = useBackupAccessKey(resourceTarget, permissions);
  const can = (id:string) => !!resourceTarget.uid && !!resourceTarget.namespace && hasServerAction(access,id);
  const canReadBackups = can("backups.view");
  const canReadSchedules = can("schedules.view");
  const canReadRestores = can("restores.view");
  const [scheduleEditor, setScheduleEditor] = useState<"new" | BackupSchedule | null>(null);
  const [restoringBackup, setRestoringBackup] = useState<Backup | null>(null);
  const [selectedBackup, setSelectedBackup] = useState<Backup | null>(null);
  const [downloadingBackup, setDownloadingBackup] = useState<Backup | null>(null);
  // Counts started downloads; 0 hides the note. A new count remounts the note, so its timer starts over.
  const [downloadNote, setDownloadNote] = useState(0);
  const [uploading, setUploading] = useState(false);
  const [stagedRestore, setStagedRestore] = useState<{name:string;uid:string}>();

  const { data: backupsData, error: backupRequestError } = useQuery({
    queryKey: [...resourceKey(resourceTarget, "backups"), "access", accessKey, resourceTarget.uid],
    ...backupReadOptions(canReadBackups, 5000, resourceTarget.uid),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Backups.list(ns),
  });
  const { data: schedulesData, error: scheduleRequestError } = useQuery({
    queryKey: [...resourceKey(resourceTarget, "schedules"), "access", accessKey, resourceTarget.uid],
    ...backupReadOptions(canReadSchedules, 10_000, resourceTarget.uid),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Schedules.list(ns),
  });
  const { data: restoresData, error: restoreRequestError } = useQuery({
    queryKey: [...resourceKey(resourceTarget, "restores"), "access", accessKey, resourceTarget.uid],
    ...backupReadOptions(canReadRestores, 5000, resourceTarget.uid),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Restores.list(ns),
  });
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
  const backups = backupsError ? undefined : backupsData;
  const schedules = schedulesError ? undefined : schedulesData;
  const restores = restoresError ? undefined : restoresData;
  const canCreateSchedule = !!schedules && can("schedules.create") && can("backups.create");
  const canCreateBackup = canReadBackups && !backupsError && can("backups.create");
  const manual = useManualBackup(resourceTarget,canCreateBackup,permissions);
  const {create:createNow,options:destinations,selected:chosenDestination,error:destinationError} = manual;
  const backupNowHint = destinations.length > 1 && !chosenDestination
    ? intl.formatMessage({ id: "web.routes.tabs.backups.backup_now_hint_many_destinations", defaultMessage: "Multiple destinations configured. Select a destination.", description: "Backups tab: tooltip until the user picks a destination in the adjacent selector." })
    : manual.empty && resourceCan(permissions,"destinations:read") && resourceCan(permissions,"destinations:manage")
      ? intl.formatMessage({ id: "web.routes.tabs.backups.backup_now_hint_no_destination", defaultMessage: "No backup destination configured. See this server’s Settings → Scheduled backups.", description: "Backups tab: directs the user to the server settings section with the destination management link" })
      : manual.empty ? intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." }) : undefined;

  const belongs = (row:Backup|BackupSchedule|Restore) => row.accessTarget ?
    row.accessTarget.uid === resourceTarget.uid && row.accessTarget.name === name :
    row.spec?.serverRef?.name === name;
  const serverBackups = backups?.items.filter(belongs) ?? [];
  const serverSchedules = schedules?.items.filter(belongs) ?? [];
  const serverRestores = restores?.items.filter(belongs) ?? [];
  if (scheduleEditor && !(scheduleEditor === "new" ? canCreateSchedule :
    serverSchedules.some(s=>s.metadata.uid === scheduleEditor.metadata.uid && canEditSchedule(resourceTarget,access,s)))) {
    setScheduleEditor(null);
  }

  const requests:Record<string, ActionRequest> = {};
  // A transient read failure must not abort an upload that is already in flight.
  const restoresLost = !!restoresError && !transientReadFailure(restoresError);
  if (canReadRestores && !restoresLost && can("restores.upload")) requests.upload = {
    ...httpAction("restores.upload","POST /restores:upload"),resource:{name,uid:resourceTarget.uid!},
  };
  for (const b of serverBackups) {
    if (!b.metadata.uid || !boundBackup(b,resourceTarget) || !isDownloadableBackup(b)) continue;
    const resource = {name: b.metadata.name, uid: b.metadata.uid, generation: b.metadata.generation};
    requests["download/" + resource.uid] = {...httpAction("backups.download", "GET /backups/{name}:download"), resource};
  }
  const allowed = useServerActionDecisions(resourceTarget, requests);
  const hasRestic = serverBackups.some(b=>b.canRestore && !isSnapshotBackup(b) && boundBackup(b,resourceTarget));
  const fleet = useFleetServers({},hasRestic);
  const restoreServers = restoreTargets(fleet.data?.items.map(located) ?? [],resourceTarget);
  const canRestore = (backup:Backup) => backup.canRestore === true && boundBackup(backup,resourceTarget) &&
    (isSnapshotBackup(backup) ? can("restores.createNew") : restoreServers.length > 0);
  const selected = selectedBackup && serverBackups.find(b=>sameBackup(selectedBackup,b));
  if (selectedBackup && !selected) setSelectedBackup(null);
  if (restoringBackup && !serverBackups.some(b=>sameBackup(restoringBackup,b) && canRestore(b) && backupReady(b))) {
    setRestoringBackup(null);
  }
  if (downloadingBackup && (!serverBackups.some(b=>sameBackup(downloadingBackup,b) && isDownloadableBackup(b)) ||
    (!allowed.checking && !allowed("download/"+downloadingBackup.metadata.uid)))) setDownloadingBackup(null);
  const canUpload = allowed("upload");
  const reviewable = (r:Restore) => can("restores.applyExisting") && !!r.metadata.uid && !!r.metadata.generation &&
    r.metadata.namespace === resourceTarget.namespace && r.accessTarget?.uid === resourceTarget.uid && r.accessTarget?.name === name &&
    r.spec?.serverRef?.name === name && !!r.spec.upload;
  // Stage eligibility can be withdrawn by this very upload. Keep the
  // accepted receipt mounted, but abort a POST on loss of access or target.
  if (uploading && !requests.upload) setUploading(false);
  if (stagedRestore && (!canReadRestores || restoresLost || !can("restores.applyExisting") ||
    (restores && !serverRestores.some(r => reviewable(r) && r.metadata.uid === stagedRestore.uid && r.metadata.name === stagedRestore.name)))) {
    setStagedRestore(undefined);
  }
  const backupNowDisabled = !manual.ready;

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
    ? intl.formatMessage({ id: "web.routes.tabs.backups.total_size_coverage", defaultMessage: "across {covered} of {total} {total, plural, one {backup} other {backups}}", description: "Backups tab: line under the Total data size card when some successful backups have no recorded data size and are left out of the total; {covered} backups are counted out of {total} successful ones" }, { covered: withDataSize.length, total: succeeded.length })
    : undefined;
  const unavailable = intl.formatMessage({ id: "web.routes.tabs.backups.unavailable", defaultMessage: "Unavailable", description: "Backups: stat value shown when the backup or schedule data could not be loaded" });
  const emptyValue = intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" });

  return (
    <div className="space-y-6 p-6">
      {backupsError && <ErrorBanner err={backupsError} />}
      {schedulesError && <ErrorBanner err={schedulesError} />}
      {restoresError && <ErrorBanner err={restoresError} />}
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
          {canCreateSchedule && <Button
            size="sm"
            variant="outline"
            onPress={() => setScheduleEditor("new")}
            isDisabled={scheduleEditor !== null}
          >{intl.formatMessage({ id: "web.routes.tabs.backups.new_schedule", defaultMessage: "New schedule", description: "Backups tab: button that opens the form to create a new backup schedule; keep it short" })}</Button>}
        </div>
        {scheduleEditor && (
          <ScheduleForm
            key={scheduleEditor === "new" ? "new" : scheduleEditor.metadata.uid}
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
          {serverSchedules.map((s) => (
              <div
                key={s.metadata.uid ?? s.metadata.name}
                className="flex flex-wrap items-center justify-between gap-3 rounded border border-border bg-surface/30 px-4 py-2 text-sm"
              >
                <div className="flex min-w-0 flex-wrap items-center gap-3">
                  <span className="break-all font-mono">{s.metadata.name}</span>
                  <span className="text-foreground/60">{s.spec.schedule}</span>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.next", defaultMessage: "Next:", description: "Backups tab: label in front of the next run time shown on a backup schedule row" })} {formatRelativeFuture(s.status?.nextScheduleTime, intl)}</span>
                  <ServerScheduleActions schedule={s} target={resourceTarget} editing={scheduleEditor !== null}
                    onEdit={()=>setScheduleEditor(s)} onSettings={onOpenBackupSettings} />
                </div>
              </div>
          ))}
          {schedules && serverSchedules.length === 0 && !scheduleEditor && (
            <p className="text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.tabs.backups.no_schedules_yet", defaultMessage: "No schedules yet.", description: "Backups tab: empty-state text in the schedules section, shown when the server has no backup schedules" })}</p>
          )}
        </div>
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
                  {r.status?.phase === "AwaitingConfirmation" && reviewable(r) && <Button size="sm" variant="outline" onPress={() => setStagedRestore({name:r.metadata.name,uid:r.metadata.uid!})}>{intl.formatMessage({id:"web.components.backups.upload_backup_dialog.confirm",defaultMessage:"Confirm restore",description:"Upload dialog: button that confirms and starts the restore; keep it short"})}</Button>}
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
            {canCreateBackup && manual.showOptions && <select className="rounded border border-border bg-surface p-1 text-sm"
              aria-label={intl.formatMessage({ id: "web.routes.backups.destination", defaultMessage: "Destination", description: "Backups: accessible name of the backup destination dropdown in the back-up-now dialog" })}
              value={chosenDestination?.name ?? ""} disabled={createNow.isPending} onChange={e => manual.select(e.target.value)}>
              <option value="">{intl.formatMessage({ id: "web.routes.backups.select_a_destination", defaultMessage: "Select a destination…", description: "Backups: grey placeholder of the destination dropdown in the back-up-now dialog, asking the user to pick a backup destination" })}</option>
              {destinations.map(d => <option key={d.name} value={d.name}>{d.name}</option>)}
            </select>}
            {canCreateBackup && <span title={backupNowHint}>
              <Button
                size="sm"
                onPress={() => createNow.mutate()}
                isDisabled={backupNowDisabled}
              >
                {createNow.isPending
                  ? intl.formatMessage({ id: "web.routes.tabs.backups.starting", defaultMessage: "Starting…", description: "Backups: label of the Back up now button while the backup is being started" })
                  : intl.formatMessage({ id: "web.routes.tabs.backups.back_up_now", defaultMessage: "Back up now", description: "Backups: label of the button that starts a backup immediately" })}
              </Button>
            </span>}
            {canUpload && (
              <Button size="sm" variant="outline" onPress={() => setUploading(true)}>
                <Upload className="h-4 w-4" aria-hidden="true" />
                {intl.formatMessage({ id: "web.routes.tabs.backups.upload_backup", defaultMessage: "Upload backup", description: "Backups tab: button that opens the dialog for restoring this server from an uploaded .tar.gz or .zip archive; keep it short" })}
              </Button>
            )}
          </div>
        </div>
        {canCreateBackup && createNow.error && <ErrorBanner err={createNow.error} />}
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
                  const restorable = canRestore(b);
                  return (
                    <Table.Row
                      key={b.metadata.name}
                      className="cursor-pointer"
                      onAction={() => setSelectedBackup(b)}
                    >
                      <Table.Cell className="font-mono">{b.metadata.name}</Table.Cell>
                      <Table.Cell>
                        <PhaseChip phase={b.status?.phase} awaitingSnapshot={!isSnapshotBackup(b) && backupAwaitingSnapshot(b.status)} />
                      </Table.Cell>
                      <Table.Cell className="font-mono"><BackupSize backup={b} /></Table.Cell>
                      <Table.Cell className="font-mono text-foreground/60">
                        {formatRelative(b.status?.completionTime, intl)}
                      </Table.Cell>
                      <Table.Cell onClick={(e) => e.stopPropagation()}>
                        <div className="flex items-center justify-end gap-2">
                          {restorable && <Button
                            size="sm"
                            variant="outline"
                            isDisabled={!backupReady(b)}
                            onPress={() => setRestoringBackup(b)}
                          >{intl.formatMessage({ id: "web.routes.tabs.backups.restore", defaultMessage: "Restore", description: "Backups tab: row button that opens the restore dialog for one backup; disabled when the backup cannot be restored; keep it short" })}</Button>}
                          <DownloadAction backup={b} allowed={allowed("download/" + b.metadata.uid)} onDownload={setDownloadingBackup} />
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
        backup={downloadingBackup && allowed("download/"+downloadingBackup.metadata.uid) ? downloadingBackup : null}
        target={resourceTarget}
        ns={ns}
        onClose={() => setDownloadingBackup(null)}
        onStarted={() => setDownloadNote((n) => n + 1)}
      />
      {(uploading || stagedRestore) && (
        <UploadBackupDialog key={resourceTarget.uid} canStage={canUpload} serverName={name} stagedRestore={stagedRestore} target={resourceTarget} ns={ns} onClose={() => {setUploading(false); setStagedRestore(undefined);}} />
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
        name={selected?.metadata.name ?? null}
        backupUid={selected?.metadata.uid}
        restoreEligible={!!selected && canRestore(selected)}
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
