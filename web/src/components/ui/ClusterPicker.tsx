import { useEffect, useRef, useState, type ReactNode } from "react";
import { Autocomplete, Button, Description, FieldError, Input, Label, ListBox, ListBoxItem, SearchField, Select, TextField } from "@heroui/react";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { ClusterChoice, ClusterChoiceState } from "@/lib/useClusterChoices";

// Kubernetes names never contain a colon, so these cannot match a real entry.
const NO_CHOICE = "::no-choice";
const TYPE_A_NAME = "::type-a-name";

/** With more names than this, the dropdown gets a search box. */
const SEARCH_ABOVE = 10;

export interface ClusterPickerProps {
  label: string;
  /** Classes of the label. With hideLabel, the label is only read out. */
  labelClassName?: string;
  hideLabel?: boolean;
  /** The saved name; "" means no choice. */
  value: string;
  onChange: (name: string) => void;
  /** From useClusterChoices. */
  choices: Pick<ClusterChoiceState, "status" | "partial" | "items" | "retry">;
  /** First entry of an optional field. Leave out when a name is required. */
  noChoice?: { label: string; hint?: string };
  hint?: ReactNode;
  /** Example text in the empty text box. Defaults to the no-choice label. */
  placeholder?: string;
  /** Replaces the hint with a warning. It does not block saving. */
  warning?: ReactNode;
  /** A validation or save error. */
  error?: ReactNode;
  /** Replace the general texts shown while the list loads and when it cannot be read. */
  loadingNote?: string;
  unavailableNote?: string;
  /** Shows only a text box, with this note, whatever the cluster answers. */
  textOnly?: ReactNode;
  disabled?: boolean;
  className?: string;
}

/**
 * ClusterPicker is a dropdown filled with names read from a cluster. The user can
 * always type a name instead: by choosing "Type a name", or directly when the
 * cluster has no names or does not answer.
 */
export function ClusterPicker(props: ClusterPickerProps) {
  const { label, choices, textOnly, disabled = false, className } = props;
  const intl = useOptionalIntl();
  const [typing, setTyping] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const moveFocus = useRef(false);

  // The control the user was on is gone after a switch: focus its replacement.
  useEffect(() => {
    if (!moveFocus.current) return;
    moveFocus.current = false;
    root.current?.querySelector<HTMLElement>(typing ? "input" : "button")?.focus();
  }, [typing]);
  const switchTo = (next: boolean) => {
    moveFocus.current = true;
    setTyping(next);
  };

  const listed = textOnly === undefined && (choices.status === "list" || choices.status === "loading");
  const canGoBack = textOnly === undefined && choices.status === "list" && typing;

  const notes: ReactNode[] = [];
  if (textOnly !== undefined) notes.push(textOnly);
  else if (choices.status === "loading") notes.push(props.loadingNote ?? intl.formatMessage({ id: "web.components.ui.cluster_picker.loading", defaultMessage: "Loading the list from the cluster…", description: "Cluster dropdown: note under a dropdown while its names are read from the cluster" }));
  else if (choices.status === "empty") notes.push(intl.formatMessage({ id: "web.components.ui.cluster_picker.empty", defaultMessage: "There is nothing to choose from in this cluster yet. You can type a name.", description: "Cluster dropdown: note under the text box shown when the cluster has no names for this field" }));
  else if (choices.status === "unavailable") notes.push(props.unavailableNote ?? intl.formatMessage({ id: "web.components.ui.cluster_picker.unavailable", defaultMessage: "The list is not available. You can type a name.", description: "Cluster dropdown: note under the text box shown when the names could not be read from the cluster" }));
  else if (choices.partial) notes.push(intl.formatMessage({ id: "web.components.ui.cluster_picker.partial", defaultMessage: "Some names may be missing from this list. You can type a name.", description: "Cluster dropdown: note under the dropdown when the cluster has more names than are shown" }));

  const field = { ...props, notes, disabled };
  return (
    <div ref={root} className={cn("min-w-0 space-y-1.5", className)}>
      {listed && !typing
        ? <PickerList {...field} onType={() => switchTo(true)} />
        : <PickerText {...field} />}
      {canGoBack && !disabled && (
        <PickerAction label={label} onPress={() => switchTo(false)}>{intl.formatMessage({ id: "web.components.ui.cluster_picker.back_to_the_list", defaultMessage: "Back to the list", description: "Cluster dropdown: button under the text box that goes back to the dropdown" })}</PickerAction>
      )}
      {textOnly === undefined && choices.status === "unavailable" && !disabled && (
        <PickerAction label={label} onPress={choices.retry}>{intl.formatMessage({ id: "web.components.ui.cluster_picker.retry", defaultMessage: "Retry", description: "Cluster dropdown: button that reads the names from the cluster again" })}</PickerAction>
      )}
      {/* Announces a change of state; the same text is the control's description. */}
      <span role="status" className="sr-only">{notes.length > 0 && <>{label}: {notes[0]}</>}</span>
    </div>
  );
}

type FieldProps = ClusterPickerProps & { notes: ReactNode[]; disabled: boolean };

function PickerAction({ label, onPress, children }: { label: string; onPress: () => void; children: string }) {
  const intl = useOptionalIntl();
  return (
    <Button size="sm" variant="ghost" className="h-7 px-1 text-xs text-primary" onPress={onPress}
      aria-label={intl.formatMessage({ id: "web.components.ui.cluster_picker.action_for_field", defaultMessage: "{action}: {field}", description: "Cluster dropdown: accessible name of a small button under a field; {action} is the button text and {field} the field name" }, { action: children, field: label })}
    >{children}</Button>
  );
}

function PickerLabel({ label, labelClassName, hideLabel }: FieldProps) {
  return <Label className={hideLabel ? "sr-only" : labelClassName ?? "block text-xs text-muted"}>{label}</Label>;
}

function PickerNotes({ hint, warning, error, notes }: FieldProps) {
  return (
    <>
      <Description className="space-y-0.5 text-[11px] text-muted">
        {notes.map((note, i) => <span key={i} className="block">{note}</span>)}
        {warning ? <span className="block text-warning">{warning}</span> : hint && <span className="block">{hint}</span>}
      </Description>
      {error && <FieldError className="text-xs text-danger">{error}</FieldError>}
    </>
  );
}

function PickerText(props: FieldProps) {
  const { value, onChange, noChoice, placeholder = noChoice?.label, error, disabled } = props;
  return (
    <TextField className="min-w-0 space-y-1.5" value={value} onChange={onChange} isDisabled={disabled} isInvalid={!!error}>
      <PickerLabel {...props} />
      <Input className="w-full" placeholder={placeholder} autoComplete="off" spellCheck={false} />
      <PickerNotes {...props} />
    </TextField>
  );
}

function PickerList(props: FieldProps & { onType: () => void }) {
  const { label, value, onChange, choices, noChoice, error, disabled, onType } = props;
  const intl = useOptionalIntl();
  const loading = choices.status === "loading";
  const known = choices.items.some((item) => item.name === value);
  const saved: ClusterChoice[] = value !== "" && !known
    ? [{
        name: value,
        // Nothing can be said about a name while the list is not complete.
        hint: loading || choices.partial ? undefined : intl.formatMessage({ id: "web.components.ui.cluster_picker.not_found", defaultMessage: "Not found in the cluster", description: "Cluster dropdown: second line of the saved name when the cluster no longer has it" }),
      }]
    : [];
  const items = [...saved, ...choices.items];
  const typeLabel = intl.formatMessage({ id: "web.components.ui.cluster_picker.type_a_name", defaultMessage: "Type a name", description: "Cluster dropdown: last entry, which opens a text box to type a name that is not in the list" });

  const list = (
    <ListBox aria-label={label} className="max-h-72 overflow-y-auto">
      {noChoice && <PickerOption key={NO_CHOICE} id={NO_CHOICE} choice={{ name: noChoice.label, hint: noChoice.hint }} />}
      {items.map((item) => <PickerOption key={item.name} id={item.name} choice={item} />)}
      <PickerOption key={TYPE_A_NAME} id={TYPE_A_NAME} choice={{ name: typeLabel }} className="border-t border-border" />
    </ListBox>
  );

  return (
    <Select className="min-w-0 space-y-1.5" isDisabled={disabled || loading} isInvalid={!!error}
      placeholder={noChoice?.label}
      value={value || (noChoice ? NO_CHOICE : null)}
      onChange={(key) => {
        if (key === TYPE_A_NAME) onType();
        else if (key !== null) onChange(key === NO_CHOICE ? "" : String(key));
      }}>
      <PickerLabel {...props} />
      {/* The open field stands out from the ones next to it. */}
      <Select.Trigger className="w-full has-[[data-open=true]]:border-primary has-[[data-open=true]]:ring-1 has-[[data-open=true]]:ring-primary">
        <Select.Value>{({ selectedText, defaultChildren, isPlaceholder }) => isPlaceholder ? defaultChildren : selectedText}</Select.Value>
        <Select.Indicator />
      </Select.Trigger>
      <PickerNotes {...props} />
      <Select.Popover>
        {items.length > SEARCH_ABOVE ? (
          <Autocomplete.Filter filter={(text, input, option) => {
            if (option.key === NO_CHOICE || option.key === TYPE_A_NAME) return true;
            return text.toLocaleLowerCase(intl.locale).includes(input.trim().toLocaleLowerCase(intl.locale));
          }}>
            <SearchField aria-label={intl.formatMessage({ id: "web.components.ui.cluster_picker.search", defaultMessage: "Search {field}", description: "Cluster dropdown: accessible name and placeholder of the search box above a long list; {field} is the field name" }, { field: label })} autoFocus fullWidth>
              <SearchField.Group><SearchField.SearchIcon /><SearchField.Input placeholder={intl.formatMessage({ id: "web.components.ui.cluster_picker.search", defaultMessage: "Search {field}", description: "Cluster dropdown: accessible name and placeholder of the search box above a long list; {field} is the field name" }, { field: label })} /></SearchField.Group>
            </SearchField>
            {list}
          </Autocomplete.Filter>
        ) : list}
      </Select.Popover>
    </Select>
  );
}

function PickerOption({ id, choice, className }: { id: string; choice: ClusterChoice; className?: string }) {
  const text = choice.label ?? choice.name;
  return (
    <ListBoxItem id={id} textValue={text} className={className}>
      <span className="flex w-full min-w-0 items-center gap-2">
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm">{text}</span>
          {choice.hint && <span className="block truncate text-xs text-muted">{choice.hint}</span>}
        </span>
        {choice.tag && <span className="shrink-0 rounded-full bg-accent-soft px-2 py-0.5 text-[11px] font-medium text-accent-soft-foreground">{choice.tag}</span>}
      </span>
    </ListBoxItem>
  );
}
