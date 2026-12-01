// Edit DNS zone dialog (spec 046, T059; design 440032010-6564). The zone name,
// kind and provider are fixed. Saved credentials are never shown: blank fields
// keep them, and a replacement must fill every field of the provider because
// PATCH credentials replaces the whole Secret. A hosted zone edits its SOA,
// name servers and secondaries instead.
import { useState } from "react";
import {
  Button,
  Chip,
  Input,
  Modal,
  ModalBackdrop,
  ModalBody,
  ModalContainer,
  ModalDialog,
  ModalFooter,
  ModalHeader,
  ModalHeading,
} from "@heroui/react";
import { Loader2 } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSZonePatch, DNSZoneView } from "@/types";
import { DialogField, LABEL_CLASS, MONO_INPUT_CLASS } from "./fields";
import { HostedZoneFields, hostedFromForm, initialHostedForm, type HostedForm } from "./HostedZoneFields";
import { dnsCommonMessages as C, zoneDialogMessages as M } from "./messages";
import { CREDENTIAL_FIELDS, PROVIDER_LABEL, parseTTL } from "./model";

export interface EditZoneFormState {
  credentials: Record<string, string>;
  ttl: string;
  hosted: HostedForm;
}

export type ZonePatchResult =
  | { ok: true; patch: DNSZonePatch }
  | { ok: false; reason: "required" | "partial" };

// buildZonePatch maps the form onto the PATCH body. The default TTL and, for a
// hosted zone, the hosted block are always sent; credentials only when typed.
export function buildZonePatch(zone: DNSZoneView, f: EditZoneFormState): ZonePatchResult {
  const ttl = parseTTL(f.ttl);
  if (ttl === null || Number.isNaN(ttl)) return { ok: false, reason: "required" };
  const patch: DNSZonePatch = { defaultTTL: ttl };
  if (zone.kind === "Hosted") {
    const hosted = hostedFromForm(f.hosted);
    if (!hosted) return { ok: false, reason: "required" };
    patch.hosted = hosted;
    return { ok: true, patch };
  }
  const fields = zone.provider ? CREDENTIAL_FIELDS[zone.provider] : [];
  const typed = fields.map((field) => (f.credentials[field.key] ?? "").trim());
  if (typed.some((v) => v !== "")) {
    if (typed.some((v) => v === "")) return { ok: false, reason: "partial" };
    patch.credentials = Object.fromEntries(fields.map((field, i) => [field.key, typed[i] ?? ""]));
  }
  return { ok: true, patch };
}

export interface EditZoneDialogProps {
  /** The zone to edit; null closes the dialog. */
  zone: DNSZoneView | null;
  onOpenChange: (open: boolean) => void;
  busy: boolean;
  error: string | null;
  onSubmit: (zone: DNSZoneView, patch: DNSZonePatch) => void;
}

export function EditZoneDialog({ zone, ...rest }: EditZoneDialogProps) {
  if (!zone) return null;
  return <EditZoneForm key={`${zone.cluster}/${zone.name}`} zone={zone} {...rest} />;
}

function EditZoneForm({ zone, onOpenChange, busy, error, onSubmit }: Omit<EditZoneDialogProps, "zone"> & { zone: DNSZoneView }) {
  const intl = useOptionalIntl();
  const [f, setF] = useState<EditZoneFormState>(() => ({
    credentials: {},
    ttl: String(zone.defaultTTL),
    hosted: initialHostedForm(zone.hosted),
  }));
  const [touched, setTouched] = useState(false);
  const set = (patch: Partial<EditZoneFormState>) => setF((cur) => ({ ...cur, ...patch }));
  const result = buildZonePatch(zone, f);
  const hosted = zone.kind === "Hosted";
  const fields = zone.provider ? CREDENTIAL_FIELDS[zone.provider] : [];
  const single = fields.length === 1;

  const submit = () => {
    setTouched(true);
    if (!result.ok || busy) return;
    // A save that left the hosted settings as loaded does not send them, so a
    // TTL-only edit cannot overwrite hosted settings another admin changed
    // since this dialog opened.
    const { hosted: hostedPatch, ...rest } = result.patch;
    const unchanged = hostedPatch !== undefined && zone.hosted !== undefined &&
      JSON.stringify(hostedFromForm(initialHostedForm(zone.hosted))) === JSON.stringify(hostedPatch);
    onSubmit(zone, unchanged ? rest : result.patch);
  };

  return (
    <Modal isOpen onOpenChange={onOpenChange}>
      <ModalBackdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <ModalContainer>
          <ModalDialog className="w-[480px] max-w-[calc(100vw-2rem)]">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage(M.editTitle, { zone: zone.zone })}</ModalHeading>
              <p className="text-xs text-muted">{intl.formatMessage(hosted ? M.editHostedDescription : M.editProviderDescription)}</p>
            </ModalHeader>
            <ModalBody className="max-h-[70vh] gap-4 overflow-y-auto">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="flex min-w-0 flex-col gap-1.5">
                  <span className={LABEL_CLASS}>{intl.formatMessage(M.zone)}</span>
                  <span className="break-all font-mono text-sm">{zone.zone}</span>
                </div>
                {!hosted && zone.provider && (
                  <div className="flex min-w-0 flex-col gap-1.5">
                    <span className={LABEL_CLASS}>{intl.formatMessage(M.provider)}</span>
                    <span className="text-sm">{intl.formatMessage(PROVIDER_LABEL[zone.provider])}</span>
                  </div>
                )}
              </div>

              {!hosted && fields.map((field, i) => (
                <DialogField
                  key={field.key}
                  id={`dns-edit-cred-${field.key}`}
                  label={intl.formatMessage(field.label)}
                  hint={i === fields.length - 1 ? intl.formatMessage(single ? M.editTokenHint : M.editCredentialsHint) : undefined}
                >
                  <div className="flex items-center gap-2">
                    {i === 0 && (
                      <Chip color={zone.credentialsSet ? "success" : "default"} size="sm" variant="soft" className="shrink-0">
                        {intl.formatMessage(zone.credentialsSet ? M.credentialsSet : M.credentialsNotSet)}
                      </Chip>
                    )}
                    <Input
                      id={`dns-edit-cred-${field.key}`}
                      type={field.plain ? "text" : "password"}
                      autoComplete={field.plain ? "off" : "new-password"}
                      className={`min-w-0 flex-1 ${field.plain ? MONO_INPUT_CLASS : ""}`}
                      spellCheck={false}
                      value={f.credentials[field.key] ?? ""}
                      onChange={(e) => set({ credentials: { ...f.credentials, [field.key]: e.target.value } })}
                      placeholder={intl.formatMessage(single ? M.keepTokenPlaceholder : M.keepValuePlaceholder)}
                    />
                  </div>
                </DialogField>
              ))}

              {hosted && <HostedZoneFields value={f.hosted} onChange={(next) => set({ hosted: next })} />}

              <DialogField id="dns-edit-ttl" label={intl.formatMessage(M.defaultTtl)} hint={intl.formatMessage(M.defaultTtlHint)}>
                <Input id="dns-edit-ttl" inputMode="numeric" value={f.ttl} onChange={(e) => set({ ttl: e.target.value })} />
              </DialogField>

              {touched && !result.ok && (
                <p role="alert" className="text-xs text-danger">
                  {intl.formatMessage(result.reason === "partial" ? M.editCredentialsPartial : M.required)}
                </p>
              )}
              {error && <p role="alert" className="text-xs text-danger">{error}</p>}
            </ModalBody>
            <ModalFooter className="gap-2">
              <Button variant="ghost" size="sm" className="text-xs" onPress={() => onOpenChange(false)} isDisabled={busy}>{intl.formatMessage(C.cancel)}</Button>
              <Button variant="primary" size="sm" className="text-xs" isDisabled={busy} onPress={submit}>
                {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {intl.formatMessage(M.submitSave)}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
