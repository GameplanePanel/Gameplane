import {httpAction, useServerActionDecisions} from "@/lib/useServerActionDecisions";
import { useResourceClient, useResourceTarget, resourceKey, useResourcePermissions, type ResourceTarget } from "@/lib/resourceTarget";
import {backupReady, boundBackup, isSnapshotBackup} from "@/lib/backupArchives";
import {useBackupDestinations} from "@/lib/destinations";
import {located,useFleetServers} from "@/lib/fleet";
import {isValidK8sName} from "@/lib/validation";
import {restoreTargets} from "./fleetRecovery";
import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Modal,
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  Button,
  Input,
  Label,
  Description,
  ListBox,
  ListBoxItem,
  Popover,
  PopoverTrigger,
  PopoverContent,
  Alert,
} from "@heroui/react";
import { ChevronDown, AlertCircle } from "lucide-react";

import { errorTextIntl } from "@/lib/errors";
import type { Backup } from "@/types";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";

interface Props {
  target?: ResourceTarget;
  permissions?: string[];
  backup: Backup | null;
  defaultServer?: string;
  ns?: string;
  onClose: () => void;
}

export function RestoreDialog(props:Props) {
  const {backup,target,ns} = props;
  if (!backup || backup.canRestore !== true || !boundBackup(backup) || !backupReady(backup) ||
      backup.metadata.namespace !== (target?.namespace ?? ns ?? backup.metadata.namespace)) return null;
  // Reset every draft and mutation on a new source, preserving in-progress
  // names and choices through ordinary refreshes of the same backup.
  const key = JSON.stringify([target?.cluster,backup.metadata.namespace,backup.metadata.uid,
    backup.metadata.generation,backup.accessTarget?.uid,backup.spec.strategy]);
  return <RestoreEditor key={key} {...props} backup={backup} />;
}

function RestoreEditor({ backup, defaultServer, ns, onClose, target: explicitTarget, permissions: explicitPermissions }: Props & {backup:Backup}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name: backup?.metadata.name ?? "", namespace: ns ?? backup?.metadata.namespace }, explicitTarget);
  const resourceClient = useResourceClient(resourceTarget);
  const { Restores } = resourceClient;
  const permissions = useResourcePermissions(explicitPermissions);
  const qc = useQueryClient();
  const isVolumeSnapshot = isSnapshotBackup(backup);
  const fleet = useFleetServers();
  const servers = (fleet.data?.items ?? []).map(located).filter(server=>
    server.fleetTarget.cluster === resourceTarget.cluster && server.fleetTarget.namespace === resourceTarget.namespace &&
    server.metadata.uid && server.metadata.uid === server.fleetTarget.uid && server.metadata.name === server.fleetTarget.name &&
    (!server.metadata.namespace || server.metadata.namespace === resourceTarget.namespace));
  const options = restoreTargets(servers,resourceTarget);
  const [target, setTarget] = useState(isVolumeSnapshot ? backup.spec.serverRef.name+"-restored" : defaultServer ?? "");
  const [reviewedUID, setReviewedUID] = useState(isVolumeSnapshot ? backup.accessTarget?.uid :
    defaultServer && explicitTarget?.name === defaultServer ? explicitTarget.uid : undefined);
  const [recipient,setRecipient] = useState<string>();
  const [popoverOpen, setPopoverOpen] = useState(false);

  const authorityName = isVolumeSnapshot ? backup?.accessTarget?.name : target;
  const currentServer = (isVolumeSnapshot ? servers : options).find(s => s.metadata.name === authorityName);
  const currentUID = currentServer?.metadata.uid;
  if (!isVolumeSnapshot && target && currentUID && !reviewedUID) setReviewedUID(currentUID);
  const selectedServer = currentUID && reviewedUID === currentUID ? currentServer : undefined;
  const actionTarget = {...resourceTarget, name:authorityName ?? "", uid:selectedServer?.metadata.uid};
  const nameTaken = isVolumeSnapshot && servers.some(s => s.metadata.name === target);
  const policy = isVolumeSnapshot && selectedServer?.spec?.backupPolicy?.repoRef?.name;
  const needsOptions = !!selectedServer && (!isVolumeSnapshot || !!policy);
  const destinations = useBackupDestinations(resourceTarget,permissions,actionTarget,needsOptions);
  // Restic protects the *destination's* current data. CSI only copies an
  // inline policy when one is present on the verified source.
  const approved = destinations.data?.filter(row=>row.approved) ?? [];
  const reference = !isVolumeSnapshot || policy === approved[0]?.name ? approved[0] : undefined;
  const recipientKey = !needsOptions ? "" : destinations.isSuccess && approved.length <= 1
    ? JSON.stringify([reference?.name,reference?.uid]) : undefined;
  if (needsOptions && recipient === undefined && recipientKey !== undefined) setRecipient(recipientKey);
  const changedDestination = recipient !== undefined && recipient !== recipientKey;
  if (!isVolumeSnapshot && target && (fleet.isError ||
      (fleet.isSuccess && (!currentUID || (reviewedUID && reviewedUID !== currentUID))) || changedDestination)) {
    setTarget("");
    setReviewedUID(undefined);
    setRecipient(undefined);
  }
  const invalid = changedDestination || !selectedServer || !target || !backup?.metadata.uid || nameTaken ||
    (isVolumeSnapshot && !isValidK8sName(target)) || (needsOptions && recipient === undefined);
  const spec = {backupRef: {name: backup?.metadata.name ?? ""}, serverRef: {name: target}};
  const review = "restore/"+(reference?.uid ?? "");
  const allowed = useServerActionDecisions(actionTarget, !invalid && backup?.metadata.uid ? {[review]: {
    ...httpAction(isVolumeSnapshot ? "restores.createNew" : "restores.applyExisting", "POST /restores"),
    resource: {name: backup.metadata.name, uid: backup.metadata.uid, generation: backup.metadata.generation},
    value: {apiVersion: "gameplane.local/v1alpha1", kind: "Restore", metadata: {generateName: "restore-"}, spec},
  }} : {}, true);
  const canSave = !invalid && allowed(review);
  const unavailable = intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." });
  const create = useMutation({
    mutationFn: () => {
      if (!canSave || !backup?.metadata.uid || !reviewedUID) throw new Error(unavailable);
      return Restores.create(spec, resourceTarget.namespace, reviewedUID, backup.metadata.uid, reference?.uid);
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "restores", ns) });
      onClose();
    },
  });

  return (
    <Modal isOpen onOpenChange={(o) => !o && onClose()}>
      <ModalBackdrop isDismissable={!create.isPending} isKeyboardDismissDisabled={create.isPending}>
        <ModalContainer>
          <ModalDialog className="w-[480px] max-w-[480px]">
          <ModalHeader>
            <ModalHeading>{intl.formatMessage({ id: "web.components.backups.restore_dialog.restore_backup", defaultMessage: "Restore backup", description: "Restore dialog: title of the dialog for restoring a backup onto a server" })}</ModalHeading>
            <Description className="text-sm text-muted">
              {isVolumeSnapshot
                ? intl.formatMessage({ id: "web.components.backups.restore_dialog.new_server_note", defaultMessage: "A new server will be provisioned from this snapshot. The original server is left untouched.", description: "Restore dialog: explains that restoring creates a new server" })
                : intl.formatMessage({ id: "web.components.backups.restore_dialog.in_place_note", defaultMessage: "The target server will be suspended, the volume restored from the snapshot, then resumed.", description: "Restore dialog: explains an in-place restore" })}
            </Description>
          </ModalHeader>

          <ModalBody className="gap-4">

            <div className="space-y-4">
              <div>
                <Label htmlFor="source-backup" className="text-xs">{intl.formatMessage({ id: "web.components.backups.restore_dialog.source_backup", defaultMessage: "Source backup", description: "Restore dialog: field label above the read-only name of the backup being restored" })}</Label>
                <div className="mt-1.5 flex items-center rounded-lg border border-[var(--field-border)] bg-[var(--field-background)] px-3 py-2 font-mono text-xs text-fg">
                  {backup?.metadata.name}
                </div>
              </div>

              {isVolumeSnapshot ? (
                <div>
                  <Label htmlFor="new-server-name" className="text-xs">{intl.formatMessage({ id: "web.components.backups.restore_dialog.new_server_name", defaultMessage: "New server name", description: "Restore dialog: field label for the name of the new server to create from the backup; shown in the volume snapshot restore mode" })}</Label>
                  <Input
                    disabled={create.isPending}
                    id="new-server-name"
                    autoFocus
                    value={target}
                    onChange={(e) => setTarget(e.target.value)}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder={intl.formatMessage({ id: "web.components.backups.restore_dialog.my_restored_server", defaultMessage: "my-restored-server", description: "Restore dialog: example value shown inside the empty new server name field; a sample name, not a default value" })}
                    className="mt-1"
                  />
                  {nameTaken && (
                    <p role="alert" className="mt-2 text-xs text-danger">{intl.formatMessage({ id: "web.components.backups.restore_dialog.a_server_named_target_already_exists", defaultMessage: "A server named \"{target}\" already exists — choose a new name.", description: "Restore dialog: sentence with target in p" }, { target: target })}</p>
                  )}
                </div>
              ) : (
                <div>
                  <Label htmlFor="target-server" className="text-xs">{intl.formatMessage({ id: "web.components.backups.restore_dialog.target_game_server", defaultMessage: "Target game server", description: "Restore dialog: field label for choosing the existing server to restore the backup onto" })}</Label>
                  <Popover isOpen={popoverOpen} onOpenChange={next=>{if (!create.isPending) setPopoverOpen(next);}}>
                    <PopoverTrigger
                      id="target-server"
                      aria-disabled={create.isPending}
                      className={cn(
                        "mt-1.5 flex items-center justify-between gap-2 rounded-lg border border-[var(--field-border)] bg-[var(--field-background)] px-3 py-2 text-sm",
                        "hover:bg-surface transition-colors cursor-pointer",
                      )}
                    >
                      <span className={target ? "text-fg" : "text-muted"}>
                        {selectedServer?.metadata.name || intl.formatMessage({ id: "web.components.backups.restore_dialog.select_server", defaultMessage: "Select a server…", description: "Restore dialog: placeholder of the target server select when none is chosen" })}
                      </span>
                      <ChevronDown className="h-4 w-4 text-muted shrink-0" />
                    </PopoverTrigger>
                    <PopoverContent className="min-w-[200px]">
                      <ListBox
                        aria-label={intl.formatMessage({ id: "web.components.backups.restore_dialog.select_target_server", defaultMessage: "Select target server", description: "Restore dialog: screen-reader name of the list of existing servers shown when picking the restore target; not visible on screen" })}
                        selectionMode="single"
                        onSelectionChange={(selected) => {
                          const [id] = selected;
                          const chosen = options.find(s => s.metadata.uid === id);
                          if (chosen?.metadata.uid) {
                            setTarget(chosen.metadata.name);
                            setReviewedUID(chosen.metadata.uid);
                            setRecipient(undefined);
                          }
                          setPopoverOpen(false);
                        }}
                      >
                        {options.map((s) => (
                          <ListBoxItem key={s.metadata.uid} id={s.metadata.uid}>
                            {s.metadata.name}
                          </ListBoxItem>
                        ))}
                      </ListBox>
                    </PopoverContent>
                  </Popover>
                </div>
              )}

              {isVolumeSnapshot ? (
                <div className="rounded-md border border-border bg-surface/40 p-3 text-xs text-muted">{intl.formatMessage({ id: "web.components.backups.restore_dialog.the_new_server_copies_name_s", defaultMessage: "The new server copies {name}'s configuration and starts with the snapshot's data. Nothing on the original server changes.", description: "Restore dialog: sentence with name in div" }, { name: backup?.spec.serverRef.name })}</div>
              ) : (
                <Alert status="danger" className="text-xs">
                  <div className="flex gap-2">
                    <AlertCircle className="h-4 w-4 flex-shrink-0 text-danger" />
                    <span className="text-danger">{intl.formatMessage({ id: "web.components.backups.restore_dialog.this_will_overwrite_all_data_on_the", defaultMessage: "This will overwrite all data on the target server. Players will be disconnected during the restore.", description: "Restore dialog: red warning under the restore mode choice saying the target server's data will be overwritten and players will be disconnected during the restore" })}</span>
                  </div>
                </Alert>
              )}

              {!create.isError && (changedDestination || (needsOptions && destinations.isError) || fleet.isError ||
                (!invalid && !allowed.checking && !canSave)) && <p role="alert" className="text-sm text-danger">{unavailable}</p>}
              {create.isError && (
                <div className="rounded-md border border-danger/60 bg-danger/10 p-2 text-xs text-danger">
                  {errorTextIntl(intl, create.error, intl.formatMessage({ id: "web.components.backups.restore_dialog.restore_failed", defaultMessage: "Restore failed", description: "Restore dialog: fallback error text when the restore request fails without a server message" }))}
                </div>
              )}
            </div>
          </ModalBody>

          <ModalFooter className="flex items-center justify-end gap-2">
            <Button
              variant="ghost"
              size="sm"
              className="text-xs"
              onPress={onClose}
              isDisabled={create.isPending}
            >{intl.formatMessage({ id: "web.components.backups.restore_dialog.cancel", defaultMessage: "Cancel", description: "Restore dialog: button that closes the restore dialog without restoring; keep it short" })}</Button>
            <Button
              size="sm"
              variant={isVolumeSnapshot ? "primary" : "danger"}
              className="text-xs"
              isDisabled={!canSave || create.isPending || create.isSuccess}
              onPress={() => create.mutate()}
            >
              {create.isPending
                ? intl.formatMessage({ id: "web.components.backups.restore_dialog.starting", defaultMessage: "Starting…", description: "Restore dialog: submit button label while the restore starts" })
                : isVolumeSnapshot
                  ? intl.formatMessage({ id: "web.components.backups.restore_dialog.restore_to_new_server", defaultMessage: "Restore to new server", description: "Restore dialog: submit button label when restoring to a new server" })
                  : intl.formatMessage({ id: "web.components.backups.restore_dialog.restore", defaultMessage: "Restore", description: "Restore dialog: submit button label for an in-place restore" })}
            </Button>
          </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
