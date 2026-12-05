import { useId, useState, type ReactNode } from "react";
import { Input } from "@heroui/react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { AccessCheckbox } from "./AccessCheckbox";

export interface PermissionChoice {
  id: string;
  label: string;
  groups: string[];
}

// Existing selections may include unavailable items or narrower selectors.
// Keep the original values when toggling other checkboxes.
export function toggleChoices<T>(current: T[], choices: T[], checked: boolean, key: (choice: T) => string): T[] {
  if (checked) {
    const selected = new Set(current.map(key));
    return [...current, ...choices.filter(choice => !selected.has(key(choice)))];
  }
  const removed = new Set(choices.map(key));
  return current.filter(choice => !removed.has(key(choice)));
}

type PickerProps<T extends PermissionChoice> = {
  choices: T[];
  selected?: ReadonlySet<string>;
  partial?: ReadonlySet<string>;
  onToggle?: (items: T[], checked: boolean, filtered: boolean) => void;
  canToggleGroup?: (items: T[]) => boolean;
  disabled?: boolean;
  renderChoice: (item: T) => ReactNode;
};

export function PermissionPicker<T extends PermissionChoice>({
  searchLabel, ...props
}: PickerProps<T> & { searchLabel: string }) {
  const intl = useOptionalIntl();
  const [search, setSearch] = useState("");
  const query = search.trim().toLocaleLowerCase(intl.locale);
  const choices = props.choices.filter(choice =>
    [choice.id, choice.label, ...choice.groups].some(text => text.toLocaleLowerCase(intl.locale).includes(query)),
  );
  return <div className="min-w-0 space-y-2">
    <Input fullWidth type="search" value={search} onChange={event => setSearch(event.target.value)}
      aria-label={searchLabel} placeholder={searchLabel} />
    <div className="max-h-96 overflow-y-auto rounded-lg border border-border bg-surface">
      {choices.length > 0
        ? <PermissionLevel key={query ? "search" : "browse"} {...props} choices={choices} depth={0}
            expanded={Boolean(query) || props.choices.length <= 24} filtered={Boolean(query)} />
        : <p className="p-3 text-sm text-muted">{intl.formatMessage({id:"web.access.picker.no_matches",defaultMessage:"No matching permissions",description:"Empty permission picker or search result"})}</p>}
    </div>
  </div>;
}

type LevelProps<T extends PermissionChoice> = PickerProps<T> & { depth: number; expanded: boolean; filtered: boolean };

function PermissionLevel<T extends PermissionChoice>(props: LevelProps<T>) {
  const groups = new Map<string, T[]>();
  const leaves: T[] = [];
  for (const choice of props.choices) {
    const label = choice.groups[props.depth];
    if (!label) {
      leaves.push(choice);
      continue;
    }
    const group = groups.get(label);
    if (group) group.push(choice);
    else groups.set(label, [choice]);
  }
  return <>
    {leaves.map(choice => <div key={choice.id} className="min-w-0 border-b border-border/60 py-1 last:border-0">{props.renderChoice(choice)}</div>)}
    {[...groups].map(([label, choices]) => <PermissionBranch key={label} {...props} label={label} choices={choices} />)}
  </>;
}

function PermissionBranch<T extends PermissionChoice>({label, ...props}: LevelProps<T> & {label: string}) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(props.expanded);
  const listId = useId();
  const count = props.choices.filter(item => props.selected?.has(item.id)).length;
  const mixed = (count > 0 && count < props.choices.length) || props.choices.some(item => props.partial?.has(item.id));
  return <div className="border-b border-border last:border-0">
    <div className="flex items-center gap-2 px-3 py-1">
      {props.onToggle && (props.canToggleGroup?.(props.choices) ?? true) && <AccessCheckbox
        selected={count === props.choices.length} mixed={mixed} disabled={props.disabled}
        onChange={() => props.onToggle?.(props.choices, count < props.choices.length, props.filtered)}>
        <span className="sr-only">{props.filtered
          ? intl.formatMessage({id:"web.access.picker.select_matching",defaultMessage:"Select matching permissions in {group}",description:"Toggle the visible search results in this permission group"}, {group:label})
          : intl.formatMessage({id:"web.access.picker.select_group",defaultMessage:"Select all in {group}",description:"Toggle every permission offered in this group"}, {group:label})}</span>
      </AccessCheckbox>}
      <button type="button" aria-expanded={open} aria-controls={listId} aria-labelledby={listId + "-label " + listId + "-count"} onClick={() => setOpen(!open)}
        className="flex min-w-0 flex-1 items-center gap-2 rounded py-1.5 text-start text-sm font-semibold hover:bg-default/40">
        <span id={listId + "-label"} className="min-w-0 flex-1 wrap-anywhere">{label}</span>
        <span id={listId + "-count"} className="shrink-0 text-xs font-normal tabular-nums text-muted">{props.selected
          ? intl.formatMessage({id:"web.access.picker.selected_count",defaultMessage:"{selected} of {total}",description:"Number of selected permissions in a group"}, {selected:count,total:props.choices.length})
          : intl.formatNumber(props.choices.length)}</span>
        {open ? <ChevronDown size={16} aria-hidden /> : <ChevronRight size={16} aria-hidden />}
      </button>
    </div>
    <div id={listId} hidden={!open} className="ms-5 border-s border-border ps-3 pe-2">
      {open && <PermissionLevel {...props} depth={props.depth + 1} expanded={true} />}
    </div>
  </div>;
}
