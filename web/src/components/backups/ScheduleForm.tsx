import { useResourceClient, useResourceTarget, resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { sameSchedule } from "@/lib/scheduleChanges";
import { requiresRestic, useScheduleDraft } from "./useScheduleDraft";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Card,
  CardContent,
  Input,
  Label,
  Description,
  Select,
  ListBox,
} from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";

import { APIError } from "@/lib/api";
import type { BackupSchedule } from "@/types";
import { ErrorBanner } from "./ErrorBanner";
import { RetentionFields } from "./RetentionFields";
import { useOptionalIntl } from "@/lib/i18n/format";

interface Props {
  existing?: BackupSchedule;
  target?: ResourceTarget;
  permissions?: string[];
  serverName: string;
  ns?: string;
  onClose: () => void;
}

export function ScheduleForm({ existing, serverName, ns, onClose, target: explicitTarget, permissions: explicitPermissions }: Props) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name: serverName, namespace: ns }, explicitTarget);
  const resourceClient = useResourceClient(resourceTarget);
  const { Schedules } = resourceClient;
  const qc = useQueryClient();
  const review = useScheduleDraft(resourceTarget,serverName,existing,explicitPermissions);
  const {form,setForm,draft,isVolumeSnapshot,retention,setRetention,destinations,destinationError,canSave} = review;
  const changed = () => new APIError(409, intl.formatMessage({ id: "web.components.backups.schedule_form.changed", defaultMessage: "This schedule changed. Reopen it to edit the latest version.", description: "Schedule editor: conflict while saving a changed or replaced schedule" }));
  const save = useMutation({
    mutationFn: () => {
      if (!canSave) throw changed();
      if (!existing) return Schedules.create(draft,ns,resourceTarget.uid,review.destinationUid);
      return Schedules.patchSpec(existing.metadata.name, current => {
        if (!sameSchedule(existing,current)) throw changed();
        return draft;
      }, ns, resourceTarget.uid, review.destinationUid);
    },
    onError: error => {
      if (error instanceof APIError && [404,409,412].includes(error.status)) {
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "schedules") });
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "backup-destinations") });
      }
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "schedules", ns) });
      onClose();
    },
  });

  if (!review.active) return null;
  return (
    <Card className="space-y-3">
      <CardContent className="space-y-4 pt-6">
        <fieldset className="space-y-4" disabled={save.isPending} inert={save.isPending}>
          <div>
            <h3 className="text-sm font-medium">{existing
              ? intl.formatMessage({ id: "web.components.backups.schedule_form.edit_schedule", defaultMessage: "Edit {name}", description: "Schedule editor heading, where {name} is the existing backup schedule" }, { name: existing.metadata.name })
              : intl.formatMessage({ id: "web.components.backups.schedule_form.new_backup_schedule", defaultMessage: "New backup schedule", description: "Schedule form: heading of the card for creating a new backup schedule" })}</h3>
            <Description className="text-xs">
              {isVolumeSnapshot
                ? intl.formatMessage({ id: "web.components.backups.schedule_form.csi_hint", defaultMessage: "Cron-based recurring CSI volume snapshot. No restic repository needed.", description: "Schedule form: hint for the CSI snapshot schedule type" })
                : intl.formatMessage({ id: "web.components.backups.schedule_form.restic_hint", defaultMessage: "Cron-based recurring snapshot, stored in a configured restic repository.", description: "Schedule form: hint for the restic schedule type" })}
            </Description>
          </div>

          <div className="space-y-2">
            <Select
              value={form.strategy}
              isDisabled={!review.retarget}
              disabledKeys={requiresRestic(existing?.spec) ? ["volume-snapshot"] : undefined}
              onChange={(v) =>
                setForm({ ...form, strategy: v as typeof form.strategy })
              }
            >
              <Label className="text-xs">{intl.formatMessage({ id: "web.components.backups.schedule_form.backup_type", defaultMessage: "Backup type", description: "Schedule form: label above the backup type dropdown that chooses between a repository snapshot and a volume snapshot; also the screen-reader name of its option list" })}</Label>
              <Select.Trigger className="w-full rounded border border-border bg-surface px-3 py-2 text-sm hover:bg-surface/80">
                <Select.Value />
                <Select.Indicator className="ml-auto h-4 w-4" />
              </Select.Trigger>
              <Select.Popover className="rounded border border-border">
                <ListBox aria-label={intl.formatMessage({ id: "web.components.backups.schedule_form.backup_type", defaultMessage: "Backup type", description: "Schedule form: label above the backup type dropdown that chooses between a repository snapshot and a volume snapshot; also the screen-reader name of its option list" })}>
                  <TextOption id="restic-snapshot">{intl.formatMessage({ id: "web.components.backups.schedule_form.restic_snapshot_to_a_repository", defaultMessage: "Restic snapshot (to a repository)", description: "Schedule form: option in the backup type dropdown for backups stored in a configured restic repository; restic is a technical term, usually left untranslated; keep it short" })}</TextOption>
                  <TextOption id="volume-snapshot">{intl.formatMessage({ id: "web.components.backups.schedule_form.volume_snapshot_csi", defaultMessage: "Volume snapshot (CSI)", description: "Schedule form: option in the backup type dropdown for a cluster volume snapshot that needs no repository; CSI is a technical term, usually left untranslated; keep it short" })}</TextOption>
                </ListBox>
              </Select.Popover>
              {requiresRestic(existing?.spec) && (
                <Description className="text-xs">{intl.formatMessage({ id: "web.components.backups.schedule_form.csi_policy_hint", defaultMessage: "Volume snapshots require preserving server power and backing up only the primary volume.", description: "Schedule editor: explains why the current restic backup policies prevent switching to CSI" })}</Description>
              )}
            </Select>
          </div>

          <div className="space-y-4">
            <div className="grid gap-3 md:grid-cols-[1fr_1fr]">
              <div className="space-y-2">
                <Label htmlFor="schedule-input" className="text-xs">{intl.formatMessage({ id: "web.components.backups.schedule_form.schedule_cron", defaultMessage: "Schedule (cron)", description: "Schedule form: label above the cron schedule text field that sets when backups run; cron is a technical term, usually left untranslated" })}</Label>
                <Input
                  id="schedule-input"
                  disabled={!review.edit}
                  value={form.schedule}
                  onChange={(e) => setForm({ ...form, schedule: e.target.value })}
                  placeholder={intl.formatMessage({ id: "web.components.backups.schedule_form.cron_placeholder", defaultMessage: "0 */6 * * *", description: "Schedule form: placeholder example of a cron expression" })}
                  className="h-9"
                />
              </div>
              {!isVolumeSnapshot && (
                <div className="space-y-2">
                  <Select
                    isDisabled={!review.retarget || !destinations.length || !!destinationError}
                    value={form.repoUid && !destinations.some(row=>row.uid === form.repoUid) ? "" : form.repoName}
                    onChange={(v) => {
                      const item = destinations.find(row=>row.name === v);
                      if (!item?.uid || !review.retarget) return;
                      setForm({...form,repoName:item.name,repoUid:item.uid});
                    }}
                  >
                    <Label className="text-xs">{intl.formatMessage({ id: "web.components.backups.schedule_form.destination", defaultMessage: "Destination", description: "Schedule form: label above the dropdown that picks the backup destination" })}</Label>
                    <Select.Trigger className="w-full rounded border border-border bg-surface px-3 py-2 text-sm hover:bg-surface/80">
                      <Select.Value />
                      <Select.Indicator className="ml-auto h-4 w-4" />
                    </Select.Trigger>
                    <Select.Popover className="rounded border border-border">
                      <ListBox aria-label={intl.formatMessage({ id: "web.components.backups.schedule_form.destination", defaultMessage: "Destination", description: "Schedule form: label above the dropdown that picks the backup destination" })}>
                        {existing?.spec.repoRef?.name && !destinations.some(d => d.name === existing.spec.repoRef?.name) && (
                          <TextOption isDisabled id={existing.spec.repoRef.name}>{existing.spec.repoRef.name}</TextOption>
                        )}
                        {review.destinationsLoaded && destinations.length === 0 ? (
                          <TextOption id="" isDisabled>{intl.formatMessage({ id: "web.components.backups.schedule_form.no_destinations_configured", defaultMessage: "No destinations configured", description: "Schedule form: disabled option in the destination dropdown shown when no backup destinations have been set up" })}</TextOption>
                        ) : (
                          destinations.map((d) => (
                            <TextOption key={d.name} id={d.name}>{d.name}</TextOption>
                          ))
                        )}
                      </ListBox>
                    </Select.Popover>
                  </Select>
                </div>
              )}
            </div>

            {!isVolumeSnapshot && (
              <div className="space-y-2">
                <Label htmlFor="repo-key-input" className="text-xs">{intl.formatMessage({ id: "web.components.backups.schedule_form.repo_secret_key", defaultMessage: "Repo secret · key", description: "Schedule form: label above the field that names the key inside the repository secret; not shown for volume snapshot schedules" })}</Label>
                <Input
                  id="repo-key-input"
                  disabled={!review.retarget || !form.repoName || !destinations.length}
                  value={form.repoKey}
                  onChange={(e) => setForm({ ...form, repoKey: e.target.value })}
                  className="h-9"
                />
              </div>
            )}

            <div className="space-y-3">
              <Label className="text-xs">{intl.formatMessage({ id: "web.components.backups.schedule_form.retention_policy", defaultMessage: "Retention policy", description: "Schedule form: label above the retention settings that decide how many old backups are kept" })}</Label>
              <RetentionFields disabled={!review.retain} clearOnly={review.clearOnly} value={retention} onChange={setRetention} />
            </div>
          </div>
        </fieldset>
        {destinationError && <ErrorBanner err={destinationError} />}
        {!destinationError && !save.error && review.unavailable && <ErrorBanner err={intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." })} />}
        {save.error && <ErrorBanner err={save.error} />}

        <div className="flex justify-end gap-2 pt-2">
          <Button variant="ghost" isDisabled={save.isPending} onPress={onClose} size="sm">{intl.formatMessage({ id: "web.components.backups.schedule_form.cancel", defaultMessage: "Cancel", description: "Schedule form: button that closes the form without creating a schedule; keep it short" })}</Button>
          <Button
            onPress={() => save.mutate()}
            isDisabled={!canSave || save.isPending}
            size="sm"
          >
            {existing
              ? intl.formatMessage({ id: "web.components.backups.schedule_form.save_changes", defaultMessage: "Save changes", description: "Schedule editor: save changes to the existing schedule" })
              : save.isPending ? intl.formatMessage({ id: "web.components.backups.schedule_form.creating", defaultMessage: "Creating…", description: "Schedule form: submit button label while the schedule is created" }) : intl.formatMessage({ id: "web.components.backups.schedule_form.create_schedule", defaultMessage: "Create schedule", description: "Schedule form: submit button label" })}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
