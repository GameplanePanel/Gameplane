import { Autocomplete, Label, ListBox, ListBoxItem, SearchField, Select } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";

// Search text lives inside the popover. Only an item returned by the inventory
// can become the value used in a preview or save request.
export function KnownResourceField({label, value, options, onChange, placeholder, disabled}: {
  label: string;
  value: string;
  options: {id: string; name: string}[];
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
}) {
  const intl = useOptionalIntl();
  return <Select className="min-w-0 space-y-1" value={value || null} isDisabled={disabled}
    placeholder={placeholder} onChange={key => {
      const match = options.find(option => option.id === key);
      if (match) onChange(match.id);
    }}>
    <Label className="text-xs">{label}</Label>
    <Select.Trigger className="w-full"><Select.Value /><Select.Indicator /></Select.Trigger>
    <Select.Popover>
      <Autocomplete.Filter filter={(text, input, option) => {
        const search = input.trim().toLocaleLowerCase(intl.locale);
        return text.toLocaleLowerCase(intl.locale).includes(search) || String(option.key).toLocaleLowerCase(intl.locale).includes(search);
      }}>
        <SearchField aria-label={label} autoFocus fullWidth>
          <SearchField.Group><SearchField.SearchIcon /><SearchField.Input placeholder={label} /></SearchField.Group>
        </SearchField>
        <ListBox aria-label={label} renderEmptyState={() => <p className="p-2 text-sm text-muted">{intl.formatMessage({
          id:"web.access.no_resource_matches", defaultMessage:"No matching options", description:"No known resources match the current search",
        })}</p>}>
          {options.map(item => <ListBoxItem key={item.id} id={item.id} textValue={item.name}>{item.name}</ListBoxItem>)}
        </ListBox>
      </Autocomplete.Filter>
    </Select.Popover>
  </Select>;
}
