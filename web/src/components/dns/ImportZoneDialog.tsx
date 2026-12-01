// Import zone file dialog of a hosted zone and its result (spec 046, T059;
// designs 440032010-12146 and -13181). The import runs once, while the zone
// has no admin records. The result lists the parsed, ignored and rejected
// counts and each rejected line with the server's reason.
import { useRef, useState } from "react";
import {
  Button,
  Chip,
  Modal,
  ModalBackdrop,
  ModalBody,
  ModalContainer,
  ModalDialog,
  ModalFooter,
  ModalHeader,
  ModalHeading,
  TextArea,
} from "@heroui/react";
import { Loader2, Upload } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSImportResult, DNSZoneView } from "@/types";
import { DialogField, HINT_CLASS, MONO_INPUT_CLASS } from "./fields";
import { dnsCommonMessages as C, importMessages as M, recordMessages as R } from "./messages";
import { DNS_IMPORT_MAX_BYTES } from "./model";

export function zoneFileTooLarge(text: string): boolean {
  return new TextEncoder().encode(text).length > DNS_IMPORT_MAX_BYTES;
}

export interface ImportZoneDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  zone: DNSZoneView;
  busy: boolean;
  error: string | null;
  /** Set once the import succeeded: the dialog then shows the result. */
  result: DNSImportResult | null;
  onSubmit: (zoneFile: string) => void;
}

export function ImportZoneDialog({ open, ...rest }: ImportZoneDialogProps) {
  if (!open) return null;
  return rest.result
    ? <ImportResult zone={rest.zone} result={rest.result} onOpenChange={rest.onOpenChange} />
    : <ImportForm {...rest} />;
}

function ImportForm({ onOpenChange, zone, busy, error, onSubmit }: Omit<ImportZoneDialogProps, "open" | "result">) {
  const intl = useOptionalIntl();
  const [text, setText] = useState("");
  const [localError, setLocalError] = useState<string | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  // Counts file selections; a read that finishes after a newer selection is dropped.
  const selection = useRef(0);

  const readFile = async (file: File) => {
    const current = ++selection.current;
    if (file.size > DNS_IMPORT_MAX_BYTES) {
      setLocalError(intl.formatMessage(M.tooLarge));
      return;
    }
    try {
      const content = await file.text();
      if (current !== selection.current) return;
      setText(content);
      setLocalError(null);
    } catch {
      if (current !== selection.current) return;
      setLocalError(intl.formatMessage(M.unreadable));
    }
  };

  const submit = () => {
    if (busy || text.trim() === "") return;
    if (zoneFileTooLarge(text)) {
      setLocalError(intl.formatMessage(M.tooLarge));
      return;
    }
    setLocalError(null);
    onSubmit(text);
  };

  return (
    <Modal isOpen onOpenChange={onOpenChange}>
      <ModalBackdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <ModalContainer>
          <ModalDialog className="w-[560px] max-w-[calc(100vw-2rem)]">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage(R.importZoneFile)}</ModalHeading>
              <p className="text-xs text-muted">{intl.formatMessage(M.description, { zone: zone.zone })}</p>
            </ModalHeader>
            <ModalBody className="max-h-[70vh] gap-4 overflow-y-auto">
              <DialogField id="dns-import-text" label={intl.formatMessage(M.zoneFile)}>
                <TextArea
                  id="dns-import-text"
                  className={`${MONO_INPUT_CLASS} text-xs`}
                  spellCheck={false}
                  rows={10}
                  value={text}
                  onChange={(e) => setText(e.target.value)}
                />
              </DialogField>
              <div className="flex flex-wrap items-center gap-3">
                <input
                  ref={fileInput}
                  type="file"
                  accept=".zone,.txt,.db,text/plain"
                  className="sr-only"
                  tabIndex={-1}
                  aria-hidden="true"
                  data-testid="dns-import-file"
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    // Clear the input so choosing the same file again fires a change.
                    e.target.value = "";
                    if (file) void readFile(file);
                  }}
                />
                <Button variant="outline" size="sm" className="text-xs" isDisabled={busy} onPress={() => fileInput.current?.click()}>
                  <Upload className="h-3.5 w-3.5" />
                  {intl.formatMessage(M.chooseFile)}
                </Button>
                <span className={HINT_CLASS}>{intl.formatMessage(M.sizeHint)}</span>
              </div>
              <p className="rounded border border-border bg-surface/40 px-3 py-2 text-xs text-muted">{intl.formatMessage(M.note)}</p>
              {localError && <p role="alert" className="text-xs text-danger">{localError}</p>}
              {error && <p role="alert" className="text-xs text-danger">{error}</p>}
            </ModalBody>
            <ModalFooter className="gap-2">
              <Button variant="ghost" size="sm" className="text-xs" onPress={() => onOpenChange(false)} isDisabled={busy}>{intl.formatMessage(C.cancel)}</Button>
              <Button variant="primary" size="sm" className="text-xs" isDisabled={busy || text.trim() === ""} onPress={submit}>
                {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {intl.formatMessage(M.submit)}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}

function ImportResult({ zone, result, onOpenChange }: { zone: DNSZoneView; result: DNSImportResult; onOpenChange: (open: boolean) => void }) {
  const intl = useOptionalIntl();
  const tile = (value: number, label: string, color: "success" | "default" | "danger") => (
    <div className="flex flex-col gap-2 rounded-lg bg-surface px-4 py-3">
      <span className="text-2xl font-semibold">{value}</span>
      <span><Chip color={color} size="sm" variant="soft">{label}</Chip></span>
    </div>
  );
  return (
    <Modal isOpen onOpenChange={onOpenChange}>
      <ModalBackdrop>
        <ModalContainer>
          <ModalDialog className="w-[560px] max-w-[calc(100vw-2rem)]">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage(M.resultTitle)}</ModalHeading>
              <p className="text-xs text-muted">{intl.formatMessage(M.resultDescription, { zone: zone.zone })}</p>
            </ModalHeader>
            <ModalBody className="max-h-[70vh] gap-4 overflow-y-auto">
              <div className="grid grid-cols-3 gap-3">
                {tile(result.parsed, intl.formatMessage(M.parsed), "success")}
                {tile(result.ignored, intl.formatMessage(M.ignored), "default")}
                {tile(result.rejected.length, intl.formatMessage(M.rejected), "danger")}
              </div>
              {result.ignored > 0 && <p className="text-xs text-muted">{intl.formatMessage(M.ignoredNote)}</p>}
              {result.rejected.length > 0 && (
                <section className="flex flex-col gap-2" aria-labelledby="dns-import-rejected">
                  <h3 id="dns-import-rejected" className="text-sm">{intl.formatMessage(M.rejectedLines)}</h3>
                  <ul className="space-y-2 rounded-lg bg-surface px-4 py-3">
                    {result.rejected.map((line) => (
                      <li key={line.line}>
                        <div className="break-all font-mono text-xs">{intl.formatMessage(M.rejectedLine, { line: line.line, text: line.text })}</div>
                        <div className="text-xs text-muted">{line.reason}</div>
                      </li>
                    ))}
                  </ul>
                </section>
              )}
            </ModalBody>
            <ModalFooter>
              <Button variant="primary" size="sm" className="text-xs" onPress={() => onOpenChange(false)}>{intl.formatMessage(M.done)}</Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
