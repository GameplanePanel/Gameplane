// Install and upgrade dialogs of the Add-ons section (spec 058, User Story 6;
// design "Install dialog" and "Upgrade dialog" screens). An install asks the
// add-on's short form, an upgrade only for a confirmation.
import { useState } from "react";
import {
  Button,
  Checkbox,
  Input,
  Modal,
  ModalBackdrop,
  ModalBody,
  ModalContainer,
  ModalDialog,
  ModalFooter,
  ModalHeader,
  ModalHeading,
  Radio,
  RadioGroup,
} from "@heroui/react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Loader2 } from "lucide-react";
import { DialogField, HINT_CLASS, LABEL_CLASS, MONO_INPUT_CLASS } from "@/components/dns/fields";
import { Addons } from "@/lib/api";
import { errorTextIntl } from "@/lib/errors";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { AddonAction, AddonEntry, AddonInstall, AddonName } from "@/types";
import { ADDON_FORMS, chosen, isShown, settingsOf, type AddonAnswers, type AddonField } from "./forms";
import { ADDONS_KEY } from "./model";
import { addonRunMessages as R, addonRunText, addonText } from "./messages";

const EXTRA_NOTE: Partial<Record<AddonName, typeof R.monitoringNote>> = {
  monitoring: R.monitoringNote,
  "node-diagnostics": R.diagnosticsNote,
};

export function AddonRunDialog({ entry, action, install, onClose }: {
  entry: AddonEntry;
  action: AddonAction;
  install: AddonInstall;
  onClose: () => void;
}) {
  const intl = useOptionalIntl();
  const queryClient = useQueryClient();
  const [answers, setAnswers] = useState<AddonAnswers>({});
  const [touched, setTouched] = useState(false);
  const fields = action === "install" ? ADDON_FORMS[entry.name] : [];
  const settings = settingsOf(fields, answers);
  const text = addonText[entry.name];
  const extra = EXTRA_NOTE[entry.name];
  const version = install.version ?? "";

  const start = useMutation({
    mutationFn: (body: AddonAnswers) => Addons.run(entry.name, action === "install" ? { action, settings: body } : { action }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ADDONS_KEY });
      onClose();
    },
  });
  const busy = start.isPending;
  const submit = () => {
    setTouched(true);
    if (settings && !busy) start.mutate(settings);
  };

  return (
    <Modal isOpen onOpenChange={(open) => { if (!open) onClose(); }}>
      <ModalBackdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <ModalContainer>
          <ModalDialog className="w-[480px] max-w-[calc(100vw-2rem)]">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage(addonRunText[action].title, { name: intl.formatMessage(text.name) })}</ModalHeading>
              <p className="text-sm text-muted">
                {action === "upgrade"
                  ? intl.formatMessage(entry.version ? R.upgradeVersions : R.upgradeTo, { from: entry.version, to: version })
                  : <>{intl.formatMessage(text.about)}{extra && <> {intl.formatMessage(extra)}</>}</>}
              </p>
            </ModalHeader>
            <ModalBody className="max-h-[70vh] gap-4 overflow-y-auto">
              {fields.filter((field) => isShown(field, answers)).map((field) => (
                <FormField
                  key={field.key}
                  field={field}
                  answer={answers[field.key]}
                  onAnswer={(answer) => setAnswers((cur) => ({ ...cur, [field.key]: answer }))}
                />
              ))}
              <p className={HINT_CLASS}>
                {action === "upgrade"
                  ? intl.formatMessage(R.upgradeNote, { version })
                  : intl.formatMessage(R.installNote, { version, namespace: install.namespace })}
              </p>
              {touched && !settings && <p role="alert" className="text-xs text-danger">{intl.formatMessage(R.required)}</p>}
              {start.error && <p role="alert" className="text-xs text-danger">{errorTextIntl(intl, start.error)}</p>}
            </ModalBody>
            <ModalFooter className="gap-2">
              <Button variant="ghost" size="sm" onPress={onClose} isDisabled={busy}>{intl.formatMessage(R.cancel)}</Button>
              <Button variant="primary" size="sm" onPress={submit} isDisabled={busy}>
                {busy && <Loader2 className="h-4 w-4 animate-spin" aria-hidden />}
                {intl.formatMessage(addonRunText[action].button)}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}

function FormField({ field, answer, onAnswer }: { field: AddonField; answer: string | undefined; onAnswer: (answer: string) => void }) {
  const intl = useOptionalIntl();
  const id = `addon-setting-${field.key}`;
  const label = intl.formatMessage(field.label);
  const hint = intl.formatMessage(field.hint);
  if (field.kind === "text") {
    return (
      <DialogField id={id} label={label} hint={hint}>
        <Input id={id} className={MONO_INPUT_CLASS} spellCheck={false} autoComplete="off" value={answer ?? ""} onChange={(e) => onAnswer(e.target.value)} placeholder={field.placeholder} />
      </DialogField>
    );
  }
  const heading = <span id={id} className={LABEL_CLASS}>{label}</span>;
  if (field.kind === "one") {
    return (
      <div className="flex flex-col gap-1.5">
        {heading}
        <RadioGroup aria-labelledby={id} orientation="horizontal" value={answer ?? field.initial} onChange={onAnswer} className="flex flex-row flex-wrap gap-x-6 gap-y-2">
          {field.options.map((option) => (
            <Radio key={option.value} value={option.value}>
              <Radio.Content className="flex items-center gap-2">
                <Radio.Control className="shrink-0" />
                <span className="text-sm">{intl.formatMessage(option.label)}</span>
              </Radio.Content>
            </Radio>
          ))}
        </RadioGroup>
        <p className={HINT_CLASS}>{hint}</p>
      </div>
    );
  }
  const values = chosen(answer);
  // The answer keeps the order of the options, whatever was ticked first.
  const toggle = (value: string, on: boolean) =>
    onAnswer(field.options.map((o) => o.value).filter((v) => (v === value ? on : values.includes(v))).join(","));
  return (
    <div className="flex flex-col gap-2" role="group" aria-labelledby={id}>
      {heading}
      {field.options.map((option) => (
        <Checkbox key={option.value} isSelected={values.includes(option.value)} onChange={(on) => toggle(option.value, on)} className="flex-row items-center gap-2">
          <Checkbox.Control>
            <Checkbox.Indicator />
          </Checkbox.Control>
          <Checkbox.Content className="text-sm font-normal text-fg">{intl.formatMessage(option.label)}</Checkbox.Content>
        </Checkbox>
      ))}
      <p className={HINT_CLASS}>{hint}</p>
    </div>
  );
}
