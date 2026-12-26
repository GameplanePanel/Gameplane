import { Input } from "@heroui/react";
import { defineMessages } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { permanentRoles } from "@/lib/serverAccess";
import { AccessSelect } from "./AccessSelect";

export const roleFilterLabels = defineMessages({
  search: {id:"web.access.library_search",defaultMessage:"Search roles",description:"Find server roles by name, source or permission"},
  source: {id:"web.access.library_source",defaultMessage:"Role source",description:"Filter the library by where a role is managed"},
  all: {id:"web.access.library_source_all",defaultMessage:"All sources",description:"Show roles from every source"},
  builtin: {id:"web.access.permanent_server_roles",defaultMessage:"Built-in server roles",description:"Role library section for permanent built-in server roles"},
  custom: {id:"web.access.library_source_custom",defaultMessage:"Custom roles",description:"Server roles created by panel administrators"},
  template: {id:"web.access.library_source_template",defaultMessage:"Template roles",description:"Server roles published by approved game templates"},
  noMatches: {id:"web.access.library_no_matches",defaultMessage:"No roles match your search and source.",description:"Empty result after filtering server roles"},
});

export function serverRoleSource(role: {id: string; templateIdentity?: string}) {
  return permanentRoles.has(role.id) ? "builtin" : role.templateIdentity ? "template" : "custom";
}

export function matchesRoleSearch(search: string, locale: string, values: (string | undefined)[]) {
  const needle = search.trim().toLocaleLowerCase(locale);
  return !needle || values.some(value => value?.toLocaleLowerCase(locale).includes(needle));
}

export function RoleFilters({search, onSearch, source, onSource, sources}: {
  search: string; onSearch: (value: string) => void; source: string; onSource: (value: string) => void;
  sources: {id: string; name: string}[];
}) {
  const intl = useOptionalIntl();
  return <div className="grid items-end gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(12rem,18rem)]">
    <Input fullWidth type="search" aria-label={intl.formatMessage(roleFilterLabels.search)} placeholder={intl.formatMessage(roleFilterLabels.search)}
      value={search} onChange={event => onSearch(event.target.value)} />
    <AccessSelect label={intl.formatMessage(roleFilterLabels.source)} value={source} onChange={onSource}
      options={[{id:"all",name:intl.formatMessage(roleFilterLabels.all)}, ...sources]} />
  </div>;
}
