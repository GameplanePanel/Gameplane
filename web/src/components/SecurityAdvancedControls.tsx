import { useEffect, useId, useState, type ReactNode } from "react";
import { Chip, Input, ListBox, ListBoxItem, Select } from "@heroui/react";
import type { IntlShape } from "react-intl";
import type { SecurityIDOverride, SecuritySource, VolumeOwnershipCheck } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";

// Spec 030: per-server security overrides (runAsUser, runAsGroup, fsGroup,
// volumeOwnershipCheck) with module defaults, applied status and root-override
// notices. The operator is the authority; this panel only edits spec.security.

export type IdSetting = "runAsUser" | "runAsGroup" | "fsGroup";
const MAX_SECURITY_ID = 4294967295;

export function isValidSecurityId(v: number): boolean {
  return Number.isInteger(v) && v >= 0 && v <= MAX_SECURITY_ID;
}

function parseSecurityId(text: string): number | undefined {
  const s = text.trim();
  if (!/^\d+$/.test(s)) return undefined;
  const n = Number(s);
  return isValidSecurityId(n) ? n : undefined;
}

export function checkLabel(intl: IntlShape, c: VolumeOwnershipCheck): string {
  return c === "EveryStart"
    ? intl.formatMessage({ id: "web.routes.server_settings.security_check_every_start", defaultMessage: "Every start", description: "Advanced security: volume ownership check that runs on every start" })
    : intl.formatMessage({ id: "web.routes.server_settings.security_check_only_when_wrong", defaultMessage: "Only when wrong", description: "Advanced security: volume ownership check that runs only when the data volume's group is wrong" });
}

function sourceLabel(intl: IntlShape, source: SecuritySource): string {
  switch (source) {
    case "ModuleDefault":
      return intl.formatMessage({ id: "web.routes.server_settings.security_source_module_default", defaultMessage: "Module default", description: "Advanced security: source chip for a value that comes from the game module's default" });
    case "Override":
      return intl.formatMessage({ id: "web.routes.server_settings.security_source_override", defaultMessage: "Override", description: "Advanced security: source chip for a value the server owner overrode" });
    case "ImageDefaultOverride":
      return intl.formatMessage({ id: "web.routes.server_settings.security_source_image_default_override", defaultMessage: "Image default (override)", description: "Advanced security: source chip for an override that asks for the container image's default user or group" });
    case "ImageDefault":
      return intl.formatMessage({ id: "web.routes.server_settings.security_source_image_default", defaultMessage: "Image default", description: "Advanced security: source chip for the container image's default user or group" });
    case "BuiltInDefault":
      return intl.formatMessage({ id: "web.routes.server_settings.security_source_built_in_default", defaultMessage: "Built-in default", description: "Advanced security: source chip for the default built into Gameplane" });
  }
}

interface StatusEntry {
  value?: number | VolumeOwnershipCheck;
  source: SecuritySource;
}

function entryText(intl: IntlShape, e: StatusEntry): string {
  if (typeof e.value === "number") return String(e.value);
  if (e.value === "EveryStart" || e.value === "OnlyWhenWrong") return checkLabel(intl, e.value);
  return intl.formatMessage({ id: "web.routes.server_settings.security_value_image_default", defaultMessage: "image default", description: "Advanced security: value shown when a security ID is the container image's default, not a number" });
}

function entryKey(e: StatusEntry | undefined): string | undefined {
  if (e === undefined) return undefined;
  return e.value === undefined ? "image" : String(e.value);
}

export function SettingRow({ label, help, moduleDefault, children, status, chips }: {
  label: string;
  help: string;
  moduleDefault: string;
  children: ReactNode;
  status?: ReactNode;
  chips?: ReactNode;
}) {
  return (
    <div className="grid gap-4 sm:grid-cols-[200px_1fr]">
      <div className="space-y-1">
        <p className="text-sm font-medium">{label}</p>
        <p className="text-xs text-muted">{help}</p>
      </div>
      <div className="space-y-2">
        <p className="text-xs text-muted">{moduleDefault}</p>
        {children}
        {status}
        {chips}
      </div>
    </div>
  );
}

export function SettingStatus({ applied, desired }: { applied?: StatusEntry; desired?: StatusEntry }) {
  const intl = useOptionalIntl();
  const shown = applied ?? desired;
  if (shown === undefined) return null;
  const shownText = entryText(intl, shown);
  // Pending means a saved change the running server has not applied yet, so a
  // server that has never started (no applied record) shows none (FR-009).
  const pending = applied !== undefined && desired !== undefined && entryKey(desired) !== entryKey(applied);
  return (
    <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
      <span>
        {applied !== undefined
          ? intl.formatMessage({ id: "web.routes.server_settings.security_applied", defaultMessage: "Applied: {value}", description: "Advanced security: status line showing the value the running server applied; {value} is the value, a number or a word such as image default" }, { value: shownText })
          : intl.formatMessage({ id: "web.routes.server_settings.security_next_start", defaultMessage: "Next start: {value}", description: "Advanced security: status line showing the value the server will use on its next start, before it has ever started; {value} is the value" }, { value: shownText })}
      </span>
      <Chip size="sm" variant="soft">{sourceLabel(intl, shown.source)}</Chip>
      {pending && desired !== undefined && (
        <Chip size="sm" variant="soft" color="warning">
          {intl.formatMessage({ id: "web.routes.server_settings.security_pending", defaultMessage: "Pending: {value} · applies on the next restart", description: "Advanced security: warning chip for a saved value that is not applied yet; {value} is the saved value; the middle dot separates it from the rest of the sentence" }, { value: entryText(intl, desired) })}
        </Chip>
      )}
    </div>
  );
}

interface IdControlsProps {
  setting: IdSetting;
  label: string;
  override: SecurityIDOverride | undefined;
  readOnly: boolean;
  onPropose: (next: SecurityIDOverride | undefined) => void;
  onValidity: (setting: IdSetting, valid: boolean) => void;
}

export function IdControls({ setting, label, override, readOnly, onPropose, onValidity }: IdControlsProps) {
  const intl = useOptionalIntl();
  const errorId = useId();
  const isImage = override?.useImageDefault === true;
  const committed = isImage ? undefined : override?.value;
  const [drafting, setDrafting] = useState(false);
  const [text, setText] = useState(() => (committed === undefined ? "" : String(committed)));
  const [seen, setSeen] = useState(committed);
  // Follow the saved value when it changes from outside this row (or after our own commit).
  if (seen !== committed) {
    setSeen(committed);
    setText(committed === undefined ? "" : String(committed));
    setDrafting(false);
  }
  const custom = drafting || (override !== undefined && !isImage);
  const parsed = parseSecurityId(text);
  const valid = !custom || parsed !== undefined;
  useEffect(() => {
    onValidity(setting, valid);
  }, [valid, setting, onValidity]);

  const defaultText = intl.formatMessage({ id: "web.routes.server_settings.security_mode_module_default", defaultMessage: "Module default", description: "Advanced security: option in the setting's dropdown that keeps the module's default value" });
  const customText = intl.formatMessage({ id: "web.routes.server_settings.security_mode_custom_value", defaultMessage: "Custom value", description: "Advanced security: option in the setting's dropdown that lets the owner type a numeric ID" });
  const imageText = intl.formatMessage({ id: "web.routes.server_settings.security_mode_use_image_default", defaultMessage: "Use image default", description: "Advanced security: option in the setting's dropdown that uses the container image's default user or group" });

  if (readOnly) {
    return (
      <p className="text-sm">{isImage ? imageText : committed !== undefined ? String(committed) : defaultText}</p>
    );
  }

  const commit = () => {
    if (parsed === undefined) return;
    if (parsed === committed) {
      setDrafting(false);
      return;
    }
    onPropose({ value: parsed });
  };

  const choose = (key: string) => {
    if (key === "custom") {
      setDrafting(true);
      setText("");
      return;
    }
    setDrafting(false);
    onPropose(key === "image" ? { useImageDefault: true } : undefined);
  };

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <Select
          aria-label={label}
          selectedKey={custom ? "custom" : isImage ? "image" : "default"}
          onSelectionChange={(key) => choose(String(key))}
          className="w-48"
        >
          <Select.Trigger>
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox aria-label={label}>
              <ListBoxItem id="default" textValue={defaultText}>{defaultText}</ListBoxItem>
              <ListBoxItem id="custom" textValue={customText}>{customText}</ListBoxItem>
              <ListBoxItem id="image" textValue={imageText}>{imageText}</ListBoxItem>
            </ListBox>
          </Select.Popover>
        </Select>
        {custom && (
          <Input
            type="number"
            inputMode="numeric"
            value={text}
            onChange={(e) => setText(e.target.value)}
            onBlur={commit}
            onKeyDown={(e) => {
              if (e.key === "Enter") commit();
            }}
            aria-label={intl.formatMessage({ id: "web.routes.server_settings.security_value_input_label", defaultMessage: "{setting} value", description: "Advanced security: accessible label of the number box for a setting's numeric ID; {setting} is the setting name, such as Run-as user" }, { setting: label })}
            aria-invalid={parsed === undefined}
            aria-describedby={parsed === undefined ? errorId : undefined}
            className="w-36"
          />
        )}
      </div>
      {custom && parsed === undefined && (
        <p id={errorId} className="text-xs text-danger">
          {intl.formatMessage({ id: "web.routes.server_settings.security_id_range_error", defaultMessage: "Enter a whole number from 0 to 4294967295.", description: "Advanced security: error under a numeric ID box when the entry is not a whole number from 0 to 4294967295" })}
        </p>
      )}
    </div>
  );
}

export function OwnershipControls({ label, value, readOnly, onPropose }: {
  label: string;
  value: VolumeOwnershipCheck | undefined;
  readOnly: boolean;
  onPropose: (next: VolumeOwnershipCheck | undefined) => void;
}) {
  const intl = useOptionalIntl();
  const defaultText = intl.formatMessage({ id: "web.routes.server_settings.security_mode_module_default", defaultMessage: "Module default", description: "Advanced security: option in the setting's dropdown that keeps the module's default value" });
  if (readOnly) {
    return <p className="text-sm">{value === undefined ? defaultText : checkLabel(intl, value)}</p>;
  }
  const everyText = checkLabel(intl, "EveryStart");
  const onceText = checkLabel(intl, "OnlyWhenWrong");
  return (
    <Select
      aria-label={label}
      selectedKey={value ?? "default"}
      onSelectionChange={(key) => {
        const k = String(key);
        onPropose(k === "EveryStart" ? "EveryStart" : k === "OnlyWhenWrong" ? "OnlyWhenWrong" : undefined);
      }}
      className="w-48"
    >
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox aria-label={label}>
          <ListBoxItem id="default" textValue={defaultText}>{defaultText}</ListBoxItem>
          <ListBoxItem id="EveryStart" textValue={everyText}>{everyText}</ListBoxItem>
          <ListBoxItem id="OnlyWhenWrong" textValue={onceText}>{onceText}</ListBoxItem>
        </ListBox>
      </Select.Popover>
    </Select>
  );
}
