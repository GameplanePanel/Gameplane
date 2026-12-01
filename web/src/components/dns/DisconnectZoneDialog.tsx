// Disconnect DNS zone dialog (spec 046, T059; design 440032010-10599). The
// admin chooses whether Gameplane removes the records it owns or leaves them
// (DELETE /dns/zones/{name}?keep_records=).
import { useState } from "react";
import {
  AlertDialog,
  AlertDialogBackdrop,
  AlertDialogBody,
  AlertDialogContainer,
  AlertDialogDialog,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogHeading,
  Button,
  Radio,
  RadioGroup,
} from "@heroui/react";
import { Loader2 } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSZoneView } from "@/types";
import { dnsCommonMessages as C, zoneDialogMessages as M, zoneListMessages as L } from "./messages";

export interface DisconnectZoneDialogProps {
  /** The zone to disconnect; null closes the dialog. */
  zone: DNSZoneView | null;
  onOpenChange: (open: boolean) => void;
  busy: boolean;
  error: string | null;
  onConfirm: (zone: DNSZoneView, keepRecords: boolean) => void;
}

export function DisconnectZoneDialog({ zone, ...rest }: DisconnectZoneDialogProps) {
  if (!zone) return null;
  return <DisconnectZoneForm key={`${zone.cluster}/${zone.name}`} zone={zone} {...rest} />;
}

function DisconnectZoneForm({ zone, onOpenChange, busy, error, onConfirm }: Omit<DisconnectZoneDialogProps, "zone"> & { zone: DNSZoneView }) {
  const intl = useOptionalIntl();
  const [choice, setChoice] = useState<"remove" | "keep">("remove");
  const count = zone.ownedRecords;
  return (
    <AlertDialog isOpen onOpenChange={onOpenChange}>
      <AlertDialogBackdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <AlertDialogContainer>
          <AlertDialogDialog className="w-[480px] max-w-[calc(100vw-2rem)] gap-0 rounded-[12px] p-5">
            <AlertDialogHeader className="m-0 p-0">
              <AlertDialogHeading>{intl.formatMessage(M.disconnectTitle, { zone: zone.zone })}</AlertDialogHeading>
            </AlertDialogHeader>
            <AlertDialogBody className="m-0 space-y-4 p-0 pt-3">
              <p className="text-sm text-muted">{intl.formatMessage(M.disconnectDescription, { count })}</p>
              <RadioGroup
                aria-label={intl.formatMessage(M.disconnectChoice)}
                value={choice}
                onChange={(v) => setChoice(v === "keep" ? "keep" : "remove")}
                className="space-y-2"
              >
                <Radio value="remove" className="rounded-lg border border-border p-3">
                  <Radio.Content className="flex w-full items-start gap-3">
                    <Radio.Control className="mt-0.5 shrink-0" />
                    <div>
                      <div className="text-sm font-medium">{intl.formatMessage(M.removeRecords)}</div>
                      <div className="text-xs text-muted">{intl.formatMessage(M.removeRecordsHint, { count })}</div>
                    </div>
                  </Radio.Content>
                </Radio>
                <Radio value="keep" className="rounded-lg border border-border p-3">
                  <Radio.Content className="flex w-full items-start gap-3">
                    <Radio.Control className="mt-0.5 shrink-0" />
                    <div>
                      <div className="text-sm font-medium">{intl.formatMessage(M.keepRecords)}</div>
                      <div className="text-xs text-muted">{intl.formatMessage(M.keepRecordsHint)}</div>
                    </div>
                  </Radio.Content>
                </Radio>
              </RadioGroup>
              <p className="text-xs text-muted">{intl.formatMessage(M.disconnectNote)}</p>
              {error && <p role="alert" className="text-xs text-danger">{error}</p>}
            </AlertDialogBody>
            <AlertDialogFooter className="m-0 flex items-center justify-end gap-2 p-0 pt-5">
              <Button variant="ghost" size="sm" isDisabled={busy} onPress={() => onOpenChange(false)}>{intl.formatMessage(C.cancel)}</Button>
              <Button variant="danger" size="sm" isDisabled={busy} onPress={() => onConfirm(zone, choice === "keep")}>
                {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {intl.formatMessage(L.disconnectZone)}
              </Button>
            </AlertDialogFooter>
          </AlertDialogDialog>
        </AlertDialogContainer>
      </AlertDialogBackdrop>
    </AlertDialog>
  );
}
