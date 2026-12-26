import { useState } from "react";
import {
  Button,
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  Input,
  Label,
  Select,
  ListBox,
  Checkbox,
  Description,
} from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";
import type { ActionParamDecl, ServerActionDecl, StatusReading } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { IntlShape } from "react-intl";

// ActionDialog collects the action's declared parameters, validates them
// client-side, and hands the values back. The server re-validates and
// sanitizes — this is just to catch obvious mistakes before the round
// trip and to render the right input per type.
export function ActionDialog({
  action,
  readings,
  pending,
  runDisabled,
  onCancel,
  onRun,
}: {
  action: ServerActionDecl;
  readings?: StatusReading[];
  pending: boolean;
  runDisabled?: boolean;
  onCancel: () => void;
  onRun: (params: Record<string, string>) => void;
}) {
  const intl = useOptionalIntl();
  const params = action.params ?? [];
  // Only the user's edits are state. Everything else is derived per render,
  // so a reading that lands after the dialog opened still pre-fills its
  // input until the user picks a value themselves.
  const [edits, setEdits] = useState<Record<string, string>>({});
  const values: Record<string, string> = Object.fromEntries(
    params.map((p) => [
      p.name,
      edits[p.name] ?? currentValue(p, readings) ?? p.default ?? defaultFor(p),
    ]),
  );

  const errors = params
    .map((p) => validate(p, values[p.name] ?? "", intl))
    .filter((e): e is string => e !== null);
  const canRun = errors.length === 0 && !pending && !runDisabled;

  return (
    <ModalBackdrop
      isOpen onOpenChange={open => { if (!open && !pending) onCancel(); }}
      isDismissable={!pending} isKeyboardDismissDisabled={pending}
    >
      <ModalContainer>
        <ModalDialog>
          <ModalHeader className="flex flex-col gap-1">
            <ModalHeading className="text-base font-semibold">{action.displayName}</ModalHeading>
          </ModalHeader>
          <ModalBody>
            {action.description && (
              <p className="text-sm text-muted">{action.description}</p>
            )}
            <div className="space-y-3">
              {params.map((p) => (
                <ParamField
                  key={p.name}
                  param={p}
                  value={values[p.name] ?? ""}
                  onChange={(v) => setEdits((prev) => ({ ...prev, [p.name]: v }))}
                />
              ))}
              {params.length === 0 && (
                <p className="text-sm text-muted">{intl.formatMessage({ id: "web.components.server.server_actions_card.run_this_action_now", defaultMessage: "Run this action now?", description: "Server actions card: question in the confirmation dialog asking whether to run the action; shown when the action has no parameters to fill in" })}</p>
              )}
            </div>
          </ModalBody>
          <ModalFooter>
            <Button variant="ghost" onPress={onCancel} isDisabled={pending}>{intl.formatMessage({ id: "web.components.server.server_actions_card.cancel", defaultMessage: "Cancel", description: "Server actions card: button that closes the action confirmation dialog without running the action; keep it short" })}</Button>
            <Button
              variant={action.danger ? "danger" : "primary"}
              isDisabled={!canRun}
              onPress={() => { if (canRun) onRun(collect(params, values)); }}
            >
              {pending ? intl.formatMessage({ id: "web.components.server.server_actions_card.running", defaultMessage: "Running…", description: "Server actions card: run button label while an action runs" }) : intl.formatMessage({ id: "web.components.server.server_actions_card.run", defaultMessage: "Run", description: "Server actions card: button label to run an action" })}
            </Button>
          </ModalFooter>
        </ModalDialog>
      </ModalContainer>
    </ModalBackdrop>
  );
}

function ParamField({
  param,
  value,
  onChange,
}: {
  param: ActionParamDecl;
  value: string;
  onChange: (v: string) => void;
}) {
  const label = param.displayName || param.name;
  const id = `action-param-${param.name}`;
  const intl = useOptionalIntl();
  const err = validate(param, value, intl);
  return (
    <div className="space-y-2">
      {param.type === "enum" ? (
        <div className="space-y-1">
          <Select
            value={value}
            onChange={(v) => onChange(String(v))}
          >
            <Label className="text-sm">
              {label}
              {param.required && <span className="text-danger"> {intl.formatMessage({ id: "web.common.required_marker", defaultMessage: "*", description: "Asterisk shown after the label of a required field" })}</span>}
            </Label>
            <Select.Trigger id={id} className="w-full rounded border border-border bg-surface px-3 py-2 text-sm hover:bg-surface/80">
              <Select.Value />
              <Select.Indicator className="ml-auto h-4 w-4" />
            </Select.Trigger>
            <Select.Popover className="rounded border border-border">
              <ListBox className="p-0" aria-label={label}>
                {(param.enum ?? []).map((opt) => (
                  <TextOption key={opt} id={opt}>{opt}</TextOption>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
          {param.description && (
            <Description className="text-xs text-muted">{param.description}</Description>
          )}
          {err && value !== "" && (
            <p className="text-xs text-danger" role="alert">{err}</p>
          )}
        </div>
      ) : param.type === "bool" ? (
        <div className="flex items-center gap-2">
          <Checkbox
            id={id}
            isSelected={value === "true"}
            onChange={(isSelected) => onChange(isSelected ? "true" : "false")}
          >
            <Checkbox.Control>
              <Checkbox.Indicator />
            </Checkbox.Control>
            <Checkbox.Content className="text-sm">
              {label}
              {param.required && <span className="text-danger"> {intl.formatMessage({ id: "web.common.required_marker", defaultMessage: "*", description: "Asterisk shown after the label of a required field" })}</span>}
            </Checkbox.Content>
          </Checkbox>
        </div>
      ) : (
        <div className="space-y-1">
          <Label htmlFor={id} className="text-sm">
            {label}
            {param.required && <span className="text-danger"> {intl.formatMessage({ id: "web.common.required_marker", defaultMessage: "*", description: "Asterisk shown after the label of a required field" })}</span>}
          </Label>
          <Input
            id={id}
            value={value}
            inputMode={param.type === "int" ? "numeric" : undefined}
            onChange={(e) => onChange(e.target.value)}
            spellCheck={false}
          />
          {param.description && (
            <Description className="text-xs text-muted">{param.description}</Description>
          )}
          {err && value !== "" && (
            <p className="text-xs text-danger" role="alert">{err}</p>
          )}
        </div>
      )}
    </div>
  );
}

function defaultFor(p: ActionParamDecl): string {
  if (p.type === "bool") return "false";
  if (p.type === "enum") return p.enum?.[0] ?? "";
  return "";
}

// currentValue maps the live metric named by p.currentFrom onto a value the
// input accepts, or undefined when there is no usable reading. Enum options
// match case-insensitively: Minecraft reports "Easy" for the option "easy".
function currentValue(p: ActionParamDecl, readings?: StatusReading[]): string | undefined {
  if (!p.currentFrom) return undefined;
  const raw = readings?.find((r) => r.id === p.currentFrom)?.value.trim();
  if (!raw) return undefined;
  switch (p.type) {
    case "enum":
      return p.enum?.find((o) => o.toLowerCase() === raw.toLowerCase());
    case "bool": {
      const b = raw.toLowerCase();
      return b === "true" || b === "false" ? b : undefined;
    }
    case "int":
      return /^-?\d+$/.test(raw) ? raw : undefined;
    default:
      return raw;
  }
}

// validate returns an error string or null. Mirrors the agent's
// server-side checks so the UI fails fast, but the agent remains the
// source of truth (it also rejects control characters etc.).
function validate(p: ActionParamDecl, value: string, intl: IntlShape): string | null {
  const v = value.trim();
  if (p.required && v === "") return intl.formatMessage({ id: "web.components.server.server_actions_card.param_required", defaultMessage: "{name} is required", description: "Server actions card: validation error for a required action parameter; {name} is the parameter's display name" }, { name: p.displayName || p.name });
  if (v === "") return null;
  if (p.type === "int" && !/^-?\d+$/.test(v)) return intl.formatMessage({ id: "web.components.server.server_actions_card.must_be_whole_number", defaultMessage: "Must be a whole number", description: "Server actions card: validation error for an integer parameter that is not a whole number" });
  if (p.type === "enum" && p.enum && !p.enum.includes(value)) return intl.formatMessage({ id: "web.components.server.server_actions_card.pick_valid_option", defaultMessage: "Pick a valid option", description: "Server actions card: validation error for an enum parameter with a value that is not offered" });
  // Mirror the agent's control-character rejection (notably CR/LF, which
  // could chain a second console command). Spaces are fine.
  if (hasControl(value)) return intl.formatMessage({ id: "web.components.server.server_actions_card.no_control_characters", defaultMessage: "No control characters", description: "Server actions card: validation error for a parameter containing control characters" });
  return null;
}

// hasControl reports whether s contains an ASCII control character.
// Checked by code point rather than a regex to satisfy no-control-regex.
function hasControl(s: string): boolean {
  for (const ch of s) {
    const c = ch.charCodeAt(0);
    if (c < 0x20 || c === 0x7f) return true;
  }
  return false;
}

// collect builds the params payload, dropping empty optional values so
// the agent applies its declared defaults.
function collect(
  params: ActionParamDecl[],
  values: Record<string, string>,
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const p of params) {
    const v = values[p.name] ?? "";
    if (v !== "") out[p.name] = v;
  }
  return out;
}
