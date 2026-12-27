import { defineMessages, type IntlShape } from "react-intl";
import type { Grant } from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";

export function templatePermissionGroups(intl: IntlShape, grant: Grant, groupByTemplate = true): string[] {
  const command = grant.action === "actions.run";
  const label = intl.formatMessage(command ? m.quickPermissions : m.templatePermissions);
  const template = grant.templatePermission?.template;
  return template && (command || groupByTemplate) ? [label, template] : [label];
}

const labels = defineMessages({
  overview: { id: "web.access.picker.group_overview", defaultMessage: "Server overview", description: "Group of related options in the server permission picker" },
  power: { id: "web.access.picker.group_power", defaultMessage: "Power controls", description: "Group of related options in the server permission picker" },
  logs: { id: "web.access.picker.group_logs", defaultMessage: "Server logs", description: "Group of related options in the server permission picker" },
  players: { id: "web.access.picker.group_players", defaultMessage: "Players", description: "Group of related options in the server permission picker" },
  allowlist: { id: "web.access.picker.group_allowlist", defaultMessage: "Allowlist", description: "Group of related options in the server permission picker" },
  console: { id: "web.access.picker.group_console", defaultMessage: "Console", description: "Group of related options in the server permission picker" },
  actions: { id: "web.access.picker.group_actions", defaultMessage: "Game commands", description: "Group of related options in the server permission picker" },
  files: { id: "web.access.picker.group_files", defaultMessage: "Files", description: "Group of related options in the server permission picker" },
  sftp: { id: "web.access.picker.group_sftp", defaultMessage: "SFTP", description: "Group of related options in the server permission picker" },
  content: { id: "web.access.picker.group_content", defaultMessage: "Game content", description: "Group of related options in the server permission picker" },
  settings: { id: "web.access.picker.group_settings", defaultMessage: "Settings", description: "Group of related options in the server permission picker" },
  viewSettings: { id: "web.access.picker.group_view_settings", defaultMessage: "View settings", description: "Group of related options in the server permission picker" },
  editSettings: { id: "web.access.picker.group_edit_settings", defaultMessage: "Edit settings", description: "Group of related options in the server permission picker" },
  network: { id: "web.access.picker.group_network", defaultMessage: "Network mappings", description: "Group of related options in the server permission picker" },
  tunnelCredentials: { id: "web.access.picker.group_tunnel_credentials", defaultMessage: "Tunnel credentials", description: "Group of related options in the server permission picker" },
  backups: { id: "web.access.picker.group_backups", defaultMessage: "Backups", description: "Group of related options in the server permission picker" },
  restores: { id: "web.access.picker.group_restores", defaultMessage: "Restores", description: "Group of related options in the server permission picker" },
  schedules: { id: "web.access.picker.group_schedules", defaultMessage: "Backup schedules", description: "Group of related options in the server permission picker" },
  members: { id: "web.access.picker.group_members", defaultMessage: "Server members", description: "Group of related options in the server permission picker" },
  other: { id: "web.access.picker.group_other", defaultMessage: "Other permissions", description: "Group of related options in the server permission picker" },
});

// These groups describe catalog actions. Only concrete IDs from the server
// are ever sent in a grant, including when every option in a group is selected.
export function serverPermissionGroups(intl: IntlShape, id: string): string[] {
  const [family, , verb] = id.split(".");
  if (family === "settings" && (verb === "edit" || verb === "view")) {
    return [intl.formatMessage(labels.settings), intl.formatMessage(verb === "edit" ? labels.editSettings : labels.viewSettings)];
  }
  if (["server", "metrics", "activity", "events"].includes(family)) return [intl.formatMessage(labels.overview)];
  const label = Object.hasOwn(labels, family) ? labels[family as keyof typeof labels] : labels.other;
  return [intl.formatMessage(label)];
}
