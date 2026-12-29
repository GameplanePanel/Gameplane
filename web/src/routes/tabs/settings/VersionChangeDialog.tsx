import { useEffect, useRef, useState } from "react";
import {
  Button,
  Checkbox,
  Modal,
  ModalBackdrop,
  ModalBody,
  ModalContainer,
  ModalDialog,
  ModalFooter,
  ModalHeader,
  ModalHeading,
} from "@heroui/react";
import { useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Loader2 } from "lucide-react";
import type { IntlShape } from "react-intl";

import type { Backup } from "@/types";
import { customVersionLabel } from "@/components/server/CustomVersionFields";
import { BackupFailedError, backUpAndWait, versionChangeBackup } from "@/lib/backupBeforeChange";
import { resolveGameVersion } from "@/lib/capabilities";
import { useBackupDestinations } from "@/lib/destinations";
import { errorTextIntl } from "@/lib/errors";
import { useOptionalIntl } from "@/lib/i18n/format";
import { identityText, moduleIds, type ModuleText } from "@/lib/i18n/moduleText";
import { hasServerAction, resourceKey, useResourceAccess, useResourceClient, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import type { VersionOptions, VersionRisk, VersionSelection } from "@/lib/versionChange";

function versionRiskText(intl: IntlShape, risk: VersionRisk): string {
  switch (risk) {
    case "older":
      return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.risk_older", defaultMessage: "This is an older game version. A world saved by a newer version may not open in it.", description: "Version change warning: reason shown when the chosen game version is older than the current one" });
    case "loader":
      return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.risk_loader", defaultMessage: "The loader changes. Another loader can store the same world in a different way.", description: "Version change warning: reason shown when the mod loader changes, for example from Vanilla to Paper" });
    case "unknown":
      return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.risk_unknown", defaultMessage: "Gameplane can't tell whether this version is older than the current one.", description: "Version change warning: reason shown when the two game versions cannot be compared" });
  }
}

// VersionRiskWarning is the amber box shown in Settings → Version while a risky
// version is selected, and in the dialog that confirms saving it.
export function VersionRiskWarning({ risks, note }: { risks: readonly VersionRisk[]; note: string }) {
  const intl = useOptionalIntl();
  return (
    <div className="flex items-start gap-2 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2.5">
      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
      <div className="space-y-1 text-xs text-muted">
        <p className="font-medium text-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.warning_title", defaultMessage: "This change can damage the world", description: "Version change warning: heading, shown in the dialog and under the version choices" })}</p>
        {risks.map((risk) => <p key={risk}>{versionRiskText(intl, risk)}</p>)}
        <p>{note}</p>
      </div>
    </div>
  );
}

function versionLabel(intl: IntlShape, options: VersionOptions | undefined, selected: VersionSelection, moduleText: ModuleText): string {
  if (selected.customVersion) return customVersionLabel(intl, options?.customVersion, selected.customVersion);
  const entry = resolveGameVersion(options, selected);
  if (entry) return moduleText(moduleIds.versionDisplayName(entry.id), entry.displayName) || entry.id;
  return selected.version || intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.unknown_version", defaultMessage: "Unknown version", description: "Version change dialog: shown in place of a version name when the server's version is not in the template" });
}

function progressText(intl: IntlShape, backup: Backup | undefined): string {
  const phase = backup?.status?.phase;
  if (phase === "Running") return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.progress_running", defaultMessage: "Backing up the server…", description: "Version change dialog: progress text while the backup is being copied" });
  if (phase === "Succeeded") return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.progress_checking", defaultMessage: "Checking that the backup can be restored…", description: "Version change dialog: progress text after the copy finished, while the snapshot is still being recorded" });
  return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.progress_waiting", defaultMessage: "Stopping the server and starting the backup…", description: "Version change dialog: progress text before the copy starts, while the server is being stopped" });
}

function failureText(intl: IntlShape, error: unknown): string {
  if (error instanceof BackupFailedError) {
    return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.backup_failed", defaultMessage: "The backup failed, so the version was not changed.", description: "Version change dialog: error shown when the backup failed" });
  }
  return intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.backup_unconfirmed", defaultMessage: "Gameplane could not confirm the backup, so the version was not changed: {reason}", description: "Version change dialog: error shown when the backup could not be started or its progress could not be read; {reason} is the error text" }, { reason: errorTextIntl(intl, error) });
}

// VersionChangeDialog confirms a risky version change before it is saved.
// With "Back up first" it takes a backup and calls onProceed only once that
// backup can be restored; cancelling, unmounting or leaving the page while it
// waits means onProceed is never called. Mount it only while it is open.
export function VersionChangeDialog({ target, options, moduleText = identityText, from, to, risks, onCancel, onProceed }: {
  target: ResourceTarget;
  options?: VersionOptions;
  moduleText?: ModuleText;
  from: VersionSelection;
  to: VersionSelection;
  risks: readonly VersionRisk[];
  onCancel: () => void;
  onProceed: (opts: { backedUp: boolean }) => void;
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const client = useResourceClient(target);
  const access = useResourceAccess();
  const canBackUp = hasServerAction(access, "backups.create") && hasServerAction(access, "backups.view");
  const { data: destinations, error: destinationsError } = useBackupDestinations(target, undefined, target, canBackUp);
  const [backupWanted, setBackupWanted] = useState(true);
  const [understood, setUnderstood] = useState(false);
  const [waiting, setWaiting] = useState<{ backup?: Backup } | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const running = useRef<AbortController | null>(null);

  useEffect(() => {
    // A page restored from the browser's back/forward cache would otherwise
    // carry on waiting and save.
    const leave = () => {
      running.current?.abort();
      running.current = null;
      setWaiting(null);
    };
    window.addEventListener("pagehide", leave);
    return () => {
      window.removeEventListener("pagehide", leave);
      running.current?.abort();
    };
  }, []);

  // The API marks the destination of the server's own backup schedule, else
  // the first by name.
  const choice = destinations?.find((row) => row.approved) ?? destinations?.[0];
  const destination = choice?.uid ? { name: choice.name, uid: choice.uid } : undefined;
  // Stopping and starting the server for the copy needs its own permission.
  const { generateName, ...spec } = versionChangeBackup(target.name, destination?.name ?? "");
  const allowed = useServerActionDecisions(target, destination ? {
    create: { ...httpAction("backups.create", "POST /backups"), value: {
      apiVersion: "gameplane.local/v1alpha1", kind: "Backup", metadata: { generateName }, spec,
    } },
  } : {}, true);
  const blockedReason = !canBackUp || (destination && !allowed.checking && !allowed("create"))
    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.no_permission", defaultMessage: "You don't have permission to stop and back up this server.", description: "Version change dialog: why Back up first is unavailable when the user may not create or read backups, or may not stop and start the server" })
    : destinationsError
    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.destinations_failed", defaultMessage: "The backup destinations could not be loaded: {reason}", description: "Version change dialog: why Back up first is unavailable when loading the backup destinations failed; {reason} is the error text" }, { reason: errorTextIntl(intl, destinationsError) })
    : destinations && !destination
    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.no_destination", defaultMessage: "No backup destination is set up for this server.", description: "Version change dialog: why Back up first is unavailable when there is no backup destination" })
    : undefined;
  const backupFirst = backupWanted && !blockedReason;
  const ready = !!destination && allowed("create");
  const busy = waiting !== null;

  const cancel = () => {
    running.current?.abort();
    onCancel();
  };

  const backUpThenProceed = async (repo: { name: string; uid: string }) => {
    if (running.current) return;
    const controller = new AbortController();
    running.current = controller;
    setFailure(null);
    setWaiting({});
    try {
      await backUpAndWait(client, {
        target,
        destination: repo,
        signal: controller.signal,
        onProgress: (backup) => setWaiting({ backup }),
      });
    } catch (error) {
      if (controller.signal.aborted) return;
      running.current = null;
      setWaiting(null);
      setFailure(error);
      return;
    } finally {
      void qc.invalidateQueries({ queryKey: resourceKey(target, "backups") });
      void qc.invalidateQueries({ queryKey: ["fleet"] });
    }
    if (controller.signal.aborted) return;
    onProceed({ backedUp: true });
  };

  const confirm = () => {
    if (!backupFirst) onProceed({ backedUp: false });
    else if (destination) void backUpThenProceed(destination);
  };

  const confirmLabel = busy
    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.backing_up", defaultMessage: "Backing up…", description: "Version change dialog: label of the disabled confirm button while the backup runs" })
    : !backupFirst
    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.change_without_backup", defaultMessage: "Change without a backup", description: "Version change dialog: confirm button that changes the version without taking a backup" })
    : failure !== null
    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.try_again", defaultMessage: "Try the backup again", description: "Version change dialog: confirm button after a failed backup; it takes a new backup and then changes the version" })
    : intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.back_up_and_change", defaultMessage: "Back up and change", description: "Version change dialog: confirm button that takes a backup and then changes the version" });

  return (
    <Modal isOpen onOpenChange={(open) => { if (!open) cancel(); }}>
      <ModalBackdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <ModalContainer>
          <ModalDialog className="w-[480px] max-w-full">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.title", defaultMessage: "Change the game version?", description: "Version change dialog: title of the confirmation shown before saving a risky version change" })}</ModalHeading>
            </ModalHeader>
            <ModalBody className="gap-4">
              <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 rounded-lg border border-border px-3 py-2 text-sm">
                <dt className="text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.from", defaultMessage: "From", description: "Version change dialog: label in front of the version the server runs now; keep it short" })}</dt>
                <dd className="break-words font-medium">{versionLabel(intl, options, from, moduleText)}</dd>
                <dt className="text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.to", defaultMessage: "To", description: "Version change dialog: label in front of the version the server changes to; keep it short" })}</dt>
                <dd className="break-words font-medium">{versionLabel(intl, options, to, moduleText)}</dd>
              </dl>
              <VersionRiskWarning
                risks={risks}
                note={intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.warning_consequence", defaultMessage: "The server may not start afterwards, and changing the version back may not repair the world.", description: "Version change dialog: last sentence of the warning, after the reasons" })}
              />
              <div className="space-y-1">
                <Checkbox
                  isSelected={backupFirst}
                  onChange={(selected) => {
                    setBackupWanted(selected);
                    setUnderstood(false);
                  }}
                  isDisabled={!!blockedReason || busy}
                  className="flex-row items-center gap-2"
                >
                  <Checkbox.Control>
                    <Checkbox.Indicator />
                  </Checkbox.Control>
                  <Checkbox.Content className="text-sm font-normal">
                    {intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.back_up_first", defaultMessage: "Back up first", description: "Version change dialog: checkbox that takes a backup before the version changes" })}
                  </Checkbox.Content>
                </Checkbox>
                <p className="text-xs text-muted">
                  {blockedReason ?? (ready
                    ? intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.backup_help", defaultMessage: "Stops the server and backs it up to {destination}. The version changes only after the backup succeeds.", description: "Version change dialog: help text under the Back up first checkbox; {destination} is the name of the backup destination" }, { destination: destination.name })
                    : intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.loading_destinations", defaultMessage: "Looking for a backup destination…", description: "Version change dialog: help text under the Back up first checkbox while the backup destinations load" }))}
                </p>
              </div>
              {!backupFirst && (
                <Checkbox isSelected={understood} onChange={setUnderstood} className="flex-row items-center gap-2">
                  <Checkbox.Control>
                    <Checkbox.Indicator />
                  </Checkbox.Control>
                  <Checkbox.Content className="text-sm font-normal">
                    {intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.understand", defaultMessage: "I understand this can break the world", description: "Version change dialog: checkbox that must be ticked before the version can change without a backup" })}
                  </Checkbox.Content>
                </Checkbox>
              )}
              {waiting && (
                <div role="status" className="flex gap-2 text-sm">
                  <Loader2 className="mt-0.5 h-4 w-4 shrink-0 animate-spin text-primary" aria-hidden="true" />
                  <div className="min-w-0 space-y-1">
                    <p>{progressText(intl, waiting.backup)}</p>
                    {waiting.backup && <p className="break-all font-mono text-xs text-muted">{waiting.backup.metadata.name}</p>}
                    <p className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.progress_hint", defaultMessage: "Keep this page open. If you cancel, the version stays the same, but the backup still finishes before the server can start again.", description: "Version change dialog: hint under the progress text while the backup runs" })}</p>
                  </div>
                </div>
              )}
              {failure !== null && <p role="alert" className="break-words text-sm text-danger">{failureText(intl, failure)}</p>}
            </ModalBody>
            <ModalFooter>
              <Button variant="outline" onPress={cancel}>
                {intl.formatMessage({ id: "web.routes.tabs.settings.version_change_dialog.cancel", defaultMessage: "Cancel", description: "Version change dialog: button that closes the dialog without changing the version" })}
              </Button>
              <Button variant="primary" isDisabled={busy || (backupFirst ? !ready : !understood)} onPress={confirm}>
                {confirmLabel}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
