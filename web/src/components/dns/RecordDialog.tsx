// Add / edit record dialog of a hosted zone (spec 046, T059; designs
// 440032010-11080 add and -11613 edit). Names are typed relative to the zone
// (@ for the zone itself) and sent as full names; a blank TTL takes the zone
// default on the server.
import { useState } from "react";
import {
  Button,
  Input,
  Label,
  ListBox,
  ModalBackdrop,
  ModalBody,
  ModalContainer,
  ModalDialog,
  ModalFooter,
  ModalHeader,
  ModalHeading,
  Select,
  TextArea,
} from "@heroui/react";
import { Loader2 } from "lucide-react";
import { TextOption } from "@/components/ui/TextOption";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSRecordInput, DNSRecordRow, DNSRecordType, DNSZoneView } from "@/types";
import { DialogField, HINT_CLASS, LABEL_CLASS, MONO_INPUT_CLASS } from "./fields";
import { dnsCommonMessages as C, recordMessages as M } from "./messages";
import { DNS_RECORD_TYPES, absoluteRecordName, parseTTL, relativeRecordName } from "./model";

export interface RecordFormState {
  name: string;
  type: DNSRecordType;
  ttl: string;
  values: string;
}

// buildRecordInput maps the form onto the record body, or null when the name
// or the values are missing or the TTL is out of range. ttl 0 asks the server
// for the zone default.
export function buildRecordInput(f: RecordFormState, zone: string): DNSRecordInput | null {
  const name = absoluteRecordName(f.name, zone);
  const ttl = parseTTL(f.ttl);
  const values = f.values.split("\n").map((v) => v.trim()).filter((v) => v !== "");
  if (name === "" || Number.isNaN(ttl) || values.length === 0) return null;
  return { name, type: f.type, ttl: ttl ?? 0, values };
}

export interface RecordDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  zone: DNSZoneView;
  /** null adds a record; a row edits it. */
  record: DNSRecordRow | null;
  busy: boolean;
  error: string | null;
  onSubmit: (input: DNSRecordInput, editing: DNSRecordRow | null) => void;
}

export function RecordDialog({ open, ...rest }: RecordDialogProps) {
  if (!open) return null;
  return <RecordForm key={rest.record?.id ?? "new"} {...rest} />;
}

function RecordForm({ onOpenChange, zone, record, busy, error, onSubmit }: Omit<RecordDialogProps, "open">) {
  const intl = useOptionalIntl();
  const editing = record !== null;
  const [f, setF] = useState<RecordFormState>(() => ({
    name: record ? relativeRecordName(record.name, zone.zone) : "",
    type: record?.type ?? "A",
    ttl: record ? String(record.ttl) : "",
    values: record ? record.values.join("\n") : "",
  }));
  const [touched, setTouched] = useState(false);
  const set = (patch: Partial<RecordFormState>) => setF((cur) => ({ ...cur, ...patch }));
  const input = buildRecordInput(f, zone.zone);
  const zoneSuffix = `.${zone.zone}`;

  const submit = () => {
    setTouched(true);
    if (!input || busy) return;
    // On an edit the API reads ttl 0 as "keep the record's TTL"; a blank TTL
    // means the zone default, as the hint says, so send that value.
    onSubmit(editing && input.ttl === 0 ? { ...input, ttl: zone.defaultTTL } : input, record);
  };

  return (
    <ModalBackdrop
      isOpen onOpenChange={onOpenChange}
      isDismissable={!busy} isKeyboardDismissDisabled={busy}
    >
        <ModalContainer>
          <ModalDialog className="w-[480px] max-w-[calc(100vw-2rem)]">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage(editing ? M.editTitle : M.addRecord)}</ModalHeading>
              <p className="text-xs text-muted">{intl.formatMessage(editing ? M.editDescription : M.addDescription, { zone: zone.zone })}</p>
            </ModalHeader>
            <ModalBody className="max-h-[70vh] gap-4 overflow-y-auto">
              <DialogField id="dns-record-name" label={intl.formatMessage(M.name)} hint={intl.formatMessage(M.nameHint)}>
                <div className="flex min-w-0 items-center gap-2">
                  <Input id="dns-record-name" className={`min-w-0 flex-1 ${MONO_INPUT_CLASS}`} spellCheck={false} autoFocus={!editing} value={f.name} onChange={(e) => set({ name: e.target.value })} />
                  <span className="min-w-0 truncate font-mono text-xs text-muted">{zoneSuffix}</span>
                </div>
              </DialogField>

              <div className="flex flex-col gap-1.5">
                <Select
                  className="flex flex-col gap-1.5"
                  value={f.type}
                  onChange={(v) => set({ type: v as DNSRecordType })}
                  aria-label={intl.formatMessage(M.type)}
                >
                  <Label className={LABEL_CLASS}>{intl.formatMessage(M.type)}</Label>
                  <Select.Trigger className="w-full items-center rounded border border-border bg-surface px-3 py-2 text-sm hover:bg-surface/80">
                    <Select.Value />
                    <Select.Indicator className="ml-auto h-4 w-4" />
                  </Select.Trigger>
                  <Select.Popover className="rounded border border-border">
                    <ListBox aria-label={intl.formatMessage(M.type)}>
                      {DNS_RECORD_TYPES.map((t) => (
                        <TextOption key={t} id={t}>{t}</TextOption>
                      ))}
                    </ListBox>
                  </Select.Popover>
                </Select>
                <p className={HINT_CLASS}>{intl.formatMessage(M.typeHint)}</p>
              </div>

              <DialogField id="dns-record-ttl" label={intl.formatMessage(M.ttl)} hint={intl.formatMessage(M.ttlHint, { ttl: zone.defaultTTL })}>
                <Input id="dns-record-ttl" inputMode="numeric" value={f.ttl} onChange={(e) => set({ ttl: e.target.value })} placeholder={String(zone.defaultTTL)} />
              </DialogField>

              <DialogField id="dns-record-values" label={intl.formatMessage(M.values)} hint={intl.formatMessage(M.valuesHint)}>
                <TextArea id="dns-record-values" className={MONO_INPUT_CLASS} spellCheck={false} rows={3} value={f.values} onChange={(e) => set({ values: e.target.value })} />
              </DialogField>

              {touched && !input && <p role="alert" className="text-xs text-danger">{intl.formatMessage(M.invalid)}</p>}
              {error && <p role="alert" className="text-xs text-danger">{error}</p>}
            </ModalBody>
            <ModalFooter className="gap-2">
              <Button variant="ghost" size="sm" className="text-xs" onPress={() => onOpenChange(false)} isDisabled={busy}>{intl.formatMessage(C.cancel)}</Button>
              <Button variant="primary" size="sm" className="text-xs" isDisabled={busy} onPress={submit}>
                {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {intl.formatMessage(editing ? M.saveRecord : M.addRecord)}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
    </ModalBackdrop>
  );
}
