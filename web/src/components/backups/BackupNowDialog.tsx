import {useState} from "react";
import {
  Button, Select, ListBox, ListBoxItem, Modal, ModalBackdrop, ModalContainer, ModalDialog,
  ModalHeader, ModalHeading, ModalBody, ModalFooter,
} from "@heroui/react";
import {targetKey, targetLabel, type Located} from "@/lib/fleet";
import {resourceCan} from "@/lib/resourceTarget";
import {useOptionalIntl} from "@/lib/i18n/format";
import type {GameServer} from "@/types";
import {ErrorBanner} from "./ErrorBanner";
import {ManageDestinationsLink} from "./ManageDestinationsLink";
import {useManualBackup} from "./useManualBackup";
import {SERVER_OPTION_LABEL} from "./fleetRecovery";

export function BackupNowDialog({servers,onClose}:{servers:Located<GameServer>[];onClose:()=>void}) {
  const intl = useOptionalIntl();
  const [createServer,setCreateServer] = useState("");
  const selectedServer = servers.find(item=>targetKey(item.fleetTarget) === createServer);
  if (createServer && !selectedServer) setCreateServer("");
  const permissions = selectedServer?.fleetPermissions ?? [];
  const manager = resourceCan(permissions,"destinations:read") && resourceCan(permissions,"destinations:manage");
  const manual = useManualBackup(selectedServer?.fleetTarget ?? {cluster:"local",name:""},!!selectedServer,permissions,onClose);
  const {options:destinations,selected:selectedDestination,error:destinationError,create:createNow} = manual;
  return (
    <Modal isOpen onOpenChange={(open) => { if (!open) onClose(); }}>
      <ModalBackdrop isDismissable={!createNow.isPending} isKeyboardDismissDisabled={createNow.isPending}>
        <ModalContainer>
          <ModalDialog>
            <ModalHeader>
              <ModalHeading>{intl.formatMessage({ id: "web.routes.backups.back_up_now", defaultMessage: "Back up now", description: "Backups: button that opens the dialog for a one-off snapshot, and the heading of that dialog; keep it short" })}</ModalHeading>
            </ModalHeader>
            <ModalBody className="gap-4">
              <p className="text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.backups.run_a_one_off_snapshot_outside_any", defaultMessage: "Run a one-off snapshot outside any schedule.", description: "Backups: text in the back-up-now dialog explaining that it runs a one-off snapshot outside any schedule" })}</p>
              <div className="space-y-4">
                <div>
                  <Select
                    value={createServer}
                    isDisabled={createNow.isPending}
                    onChange={(v) => { createNow.reset(); setCreateServer(v as string); }}
                    placeholder={intl.formatMessage({ id: "web.routes.backups.select_a_server", defaultMessage: "Select a server…", description: "Backups: grey placeholder of the server dropdown, asking the user to pick a server in the backup dialog or the new schedule form" })}
                    aria-label={intl.formatMessage({ id: "web.routes.backups.server", defaultMessage: "Server", description: "Backups: column heading for the server a row belongs to, and the accessible name of the server dropdown in the backup dialog; keep it short" })}
                    className="mt-1"
                  >
                    <Select.Trigger>
                      <Select.Value />
                      <Select.Indicator className="ml-auto h-4 w-4" />
                    </Select.Trigger>
                    <Select.Popover>
                      <ListBox aria-label={intl.formatMessage({ id: "web.routes.backups.server_options", defaultMessage: "Server options", description: "Backups: accessible name of the list of servers shown when the server dropdown is open" })}>
                        {servers.map((s) => (
                          <ListBoxItem key={targetKey(s.fleetTarget)} id={targetKey(s.fleetTarget)} textValue={intl.formatMessage(SERVER_OPTION_LABEL.label, { name: s.metadata.name, target: targetLabel(s.fleetTarget) })}>
                            {intl.formatMessage(SERVER_OPTION_LABEL.label, { name: s.metadata.name, target: targetLabel(s.fleetTarget) })}
                          </ListBoxItem>
                        ))}
                      </ListBox>
                    </Select.Popover>
                  </Select>
                </div>
                {manual.showOptions && (
                  <div>
                    <Select
                      value={selectedDestination?.name ?? ""}
                      isDisabled={createNow.isPending}
                      onChange={(v) => manual.select(v as string)}
                      placeholder={intl.formatMessage({ id: "web.routes.backups.select_a_destination", defaultMessage: "Select a destination…", description: "Backups: grey placeholder of the destination dropdown in the back-up-now dialog, asking the user to pick a backup destination" })}
                      aria-label={intl.formatMessage({ id: "web.routes.backups.destination", defaultMessage: "Destination", description: "Backups: accessible name of the backup destination dropdown in the back-up-now dialog" })}
                      className="mt-1"
                    >
                      <Select.Trigger>
                        <Select.Value />
                        <Select.Indicator className="ml-auto h-4 w-4" />
                      </Select.Trigger>
                      <Select.Popover>
                        <ListBox aria-label={intl.formatMessage({ id: "web.routes.backups.destination_options", defaultMessage: "Destination options", description: "Backups: accessible name of the list of backup destinations shown when the destination dropdown is open" })}>
                          {destinations.map((d) => (
                            <ListBoxItem key={d.name} id={d.name} textValue={d.name}>{d.name}</ListBoxItem>
                          ))}
                        </ListBox>
                      </Select.Popover>
                    </Select>
                  </div>
                )}
                {destinationError && <ErrorBanner err={destinationError} />}
                {selectedServer && manual.empty && manager && (
                  <div>
                    <p className="text-xs text-foreground/60">{intl.formatMessage({ id: "web.routes.backups.no_backup_destinations_configured_add", defaultMessage: "No backup destinations configured.", description: "Back up now dialog: the selected server has no backup destinations" })}</p>
                    <ManageDestinationsLink cluster={selectedServer.fleetTarget.cluster} namespace={selectedServer.fleetTarget.namespace} />
                  </div>
                )}
                {manual.empty && !manager && <ErrorBanner err={intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." })} />}
                {selectedServer && createNow.error && <ErrorBanner err={createNow.error} />}
              </div>
            </ModalBody>
            <ModalFooter>
              <Button variant="ghost" onPress={onClose} isDisabled={createNow.isPending}>{intl.formatMessage({ id: "web.routes.backups.cancel", defaultMessage: "Cancel", description: "Backups: button that closes the back-up-now dialog without starting a snapshot; keep it short" })}</Button>
              <Button
                variant="primary"
                isDisabled={!selectedServer || !manual.ready}
                onPress={() => createNow.mutate()}
              >
                {createNow.isPending
                  ? intl.formatMessage({ id: "web.routes.backups.starting", defaultMessage: "Starting…", description: "Backups: label of the Run snapshot button while the request is in flight" })
                  : intl.formatMessage({ id: "web.routes.backups.run_snapshot", defaultMessage: "Run snapshot", description: "Backups: label of the button that starts a snapshot now" })}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
