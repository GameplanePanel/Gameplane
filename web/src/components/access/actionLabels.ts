import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";
import { type Grant, describeGrant } from "@/lib/serverAccess";
import { selectorFieldLabel } from "@/lib/settingFields";
import { publishedCommand } from "./policySelectors";

// Display names for the ordinary actions in gp-module/pkg/serveraccess/catalog.go.
// Keep an unfamiliar ID visible when a newer server adds an action.
const actions: Record<string, MessageDescriptor> = defineMessages({
  "server.view": { id: "web.access.action_label.server_view", defaultMessage: "View server", description: "Permission to perform this action on a game server" },
  "events.view": { id: "web.access.action_label.events_view", defaultMessage: "View server events", description: "Permission to perform this action on a game server" },
  "activity.view": { id: "web.access.action_label.activity_view", defaultMessage: "View server activity", description: "Permission to perform this action on a game server" },
  "metrics.view": { id: "web.access.action_label.metrics_view", defaultMessage: "View server metrics", description: "Permission to perform this action on a game server" },
  "power.start": { id: "web.access.action_label.power_start", defaultMessage: "Start server", description: "Permission to perform this action on a game server" },
  "power.stop": { id: "web.access.action_label.power_stop", defaultMessage: "Stop server", description: "Permission to perform this action on a game server" },
  "power.restart": { id: "web.access.action_label.power_restart", defaultMessage: "Restart server", description: "Permission to perform this action on a game server" },
  "power.wake": { id: "web.access.action_label.power_wake", defaultMessage: "Wake server", description: "Permission to perform this action on a game server" },
  "logs.live": { id: "web.access.action_label.logs_live", defaultMessage: "Read live logs", description: "Permission to perform this action on a game server" },
  "logs.history": { id: "web.access.action_label.logs_history", defaultMessage: "Read log history", description: "Permission to perform this action on a game server" },
  "logs.download": { id: "web.access.action_label.logs_download", defaultMessage: "Download logs", description: "Permission to perform this action on a game server" },
  "console.send": { id: "web.access.action_label.console_send", defaultMessage: "Send console commands", description: "Permission to perform this action on a game server" },
  "players.count": { id: "web.access.action_label.players_count", defaultMessage: "View player count", description: "Permission to perform this action on a game server" },
  "players.roster": { id: "web.access.action_label.players_roster", defaultMessage: "View player list", description: "Permission to perform this action on a game server" },
  "players.bans": { id: "web.access.action_label.players_bans", defaultMessage: "View banned players", description: "Permission to perform this action on a game server" },
  "players.operators": { id: "web.access.action_label.players_operators", defaultMessage: "View player operators", description: "Permission to perform this action on a game server" },
  "players.identityDetails": { id: "web.access.action_label.players_identity_details", defaultMessage: "View player identities", description: "Permission to perform this action on a game server" },
  "players.banDetails": { id: "web.access.action_label.players_ban_details", defaultMessage: "View ban details", description: "Permission to perform this action on a game server" },
  "players.kick": { id: "web.access.action_label.players_kick", defaultMessage: "Kick players", description: "Permission to perform this action on a game server" },
  "players.ban": { id: "web.access.action_label.players_ban", defaultMessage: "Ban players", description: "Permission to perform this action on a game server" },
  "players.unban": { id: "web.access.action_label.players_unban", defaultMessage: "Unban players", description: "Permission to perform this action on a game server" },
  "allowlist.view": { id: "web.access.action_label.allowlist_view", defaultMessage: "View allowlist", description: "Permission to perform this action on a game server" },
  "allowlist.add": { id: "web.access.action_label.allowlist_add", defaultMessage: "Add players to the allowlist", description: "Permission to perform this action on a game server" },
  "allowlist.remove": { id: "web.access.action_label.allowlist_remove", defaultMessage: "Remove players from the allowlist", description: "Permission to perform this action on a game server" },
  "actions.run": { id: "web.access.action_label.actions_run", defaultMessage: "Run named commands", description: "Permission to perform this action on a game server" },
  "files.list": { id: "web.access.action_label.files_list", defaultMessage: "List directory contents", description: "Permission to perform this action on a game server" },
  "files.stat": { id: "web.access.action_label.files_stat", defaultMessage: "View file information", description: "Permission to perform this action on a game server" },
  "files.read": { id: "web.access.action_label.files_read", defaultMessage: "Read files", description: "Permission to perform this action on a game server" },
  "files.download": { id: "web.access.action_label.files_download", defaultMessage: "Download files", description: "Permission to perform this action on a game server" },
  "files.create": { id: "web.access.action_label.files_create", defaultMessage: "Create files", description: "Permission to perform this action on a game server" },
  "files.mkdir": { id: "web.access.action_label.files_mkdir", defaultMessage: "Create directories", description: "Permission to perform this action on a game server" },
  "files.write": { id: "web.access.action_label.files_write", defaultMessage: "Write files", description: "Permission to perform this action on a game server" },
  "files.upload": { id: "web.access.action_label.files_upload", defaultMessage: "Upload files", description: "Permission to perform this action on a game server" },
  "files.rename": { id: "web.access.action_label.files_rename", defaultMessage: "Rename or move files", description: "Permission to perform this action on a game server" },
  "files.delete": { id: "web.access.action_label.files_delete", defaultMessage: "Delete files", description: "Permission to perform this action on a game server" },
  "files.archiveDownload": { id: "web.access.action_label.files_archive_download", defaultMessage: "Download file archives", description: "Permission to perform this action on a game server" },
  "files.archiveCreate": { id: "web.access.action_label.files_archive_create", defaultMessage: "Create file archives", description: "Permission to perform this action on a game server" },
  "sftp.connect": { id: "web.access.action_label.sftp_connect", defaultMessage: "Connect using SFTP", description: "Permission to perform this action on a game server" },
  "content.view": { id: "web.access.action_label.content_view", defaultMessage: "View installed content", description: "Permission to perform this action on a game server" },
  "content.browse": { id: "web.access.action_label.content_browse", defaultMessage: "Browse available content", description: "Permission to perform this action on a game server" },
  "content.install": { id: "web.access.action_label.content_install", defaultMessage: "Install content", description: "Permission to perform this action on a game server" },
  "content.update": { id: "web.access.action_label.content_update", defaultMessage: "Update content", description: "Permission to perform this action on a game server" },
  "content.installUrl": { id: "web.access.action_label.content_install_url", defaultMessage: "Install content from a URL", description: "Permission to perform this action on a game server" },
  "content.upload": { id: "web.access.action_label.content_upload", defaultMessage: "Upload content", description: "Permission to perform this action on a game server" },
  "content.remove": { id: "web.access.action_label.content_remove", defaultMessage: "Remove content", description: "Permission to perform this action on a game server" },
  "content.packInstall": { id: "web.access.action_label.content_pack_install", defaultMessage: "Install modpacks", description: "Permission to perform this action on a game server" },
  "content.packReplace": { id: "web.access.action_label.content_pack_replace", defaultMessage: "Replace modpacks", description: "Permission to perform this action on a game server" },
  "content.packRemove": { id: "web.access.action_label.content_pack_remove", defaultMessage: "Remove modpacks", description: "Permission to perform this action on a game server" },
  "tunnelCredentials.replace": { id: "web.access.action_label.tunnel_credentials_replace", defaultMessage: "Replace tunnel credentials", description: "Permission to perform this action on a game server" },
  "tunnelCredentials.remove": { id: "web.access.action_label.tunnel_credentials_remove", defaultMessage: "Remove tunnel credentials", description: "Permission to perform this action on a game server" },
  "network.mappings.add": { id: "web.access.action_label.network_mappings_add", defaultMessage: "Add port mappings", description: "Permission to perform this action on a game server" },
  "network.mappings.edit": { id: "web.access.action_label.network_mappings_edit", defaultMessage: "Edit port mappings", description: "Permission to perform this action on a game server" },
  "network.mappings.remove": { id: "web.access.action_label.network_mappings_remove", defaultMessage: "Remove port mappings", description: "Permission to perform this action on a game server" },
  "backups.view": { id: "web.access.action_label.backups_view", defaultMessage: "View backups", description: "Permission to perform this action on a game server" },
  "backups.create": { id: "web.access.action_label.backups_create", defaultMessage: "Create backups", description: "Permission to perform this action on a game server" },
  "backups.delete": { id: "web.access.action_label.backups_delete", defaultMessage: "Delete backups", description: "Permission to perform this action on a game server" },
  "backups.download": { id: "web.access.action_label.backups_download", defaultMessage: "Download backups", description: "Permission to perform this action on a game server" },
  "restores.view": { id: "web.access.action_label.restores_view", defaultMessage: "View restores", description: "Permission to perform this action on a game server" },
  "restores.upload": { id: "web.access.action_label.restores_upload", defaultMessage: "Upload restore archives", description: "Permission to perform this action on a game server" },
  "restores.applyExisting": { id: "web.access.action_label.restores_apply_existing", defaultMessage: "Restore to an existing server", description: "Permission to perform this action on a game server" },
  "restores.createNew": { id: "web.access.action_label.restores_create_new", defaultMessage: "Restore to a new server", description: "Permission to perform this action on a game server" },
  "schedules.view": { id: "web.access.action_label.schedules_view", defaultMessage: "View backup schedules", description: "Permission to perform this action on a game server" },
  "schedules.create": { id: "web.access.action_label.schedules_create", defaultMessage: "Create backup schedules", description: "Permission to perform this action on a game server" },
  "schedules.edit": { id: "web.access.action_label.schedules_edit", defaultMessage: "Edit backup schedules", description: "Permission to perform this action on a game server" },
  "schedules.pause": { id: "web.access.action_label.schedules_pause", defaultMessage: "Pause backup schedules", description: "Permission to perform this action on a game server" },
  "schedules.resume": { id: "web.access.action_label.schedules_resume", defaultMessage: "Resume backup schedules", description: "Permission to perform this action on a game server" },
  "schedules.retention": { id: "web.access.action_label.schedules_retention", defaultMessage: "Change backup retention", description: "Permission to perform this action on a game server" },
  "schedules.retarget": { id: "web.access.action_label.schedules_retarget", defaultMessage: "Change a backup schedule’s server or destination", description: "Permission to perform this action on a game server" },
  "schedules.delete": { id: "web.access.action_label.schedules_delete", defaultMessage: "Delete backup schedules", description: "Permission to perform this action on a game server" },
  "members.view": { id: "web.access.action_label.members_view", defaultMessage: "View server members", description: "Permission to perform this action on a game server" },
  "members.invite": { id: "web.access.action_label.members_invite", defaultMessage: "Invite server members", description: "Permission to perform this action on a game server" },
  "members.edit": { id: "web.access.action_label.members_edit", defaultMessage: "Edit member access", description: "Permission to perform this action on a game server" },
  "members.remove": { id: "web.access.action_label.members_remove", defaultMessage: "Remove server members", description: "Permission to perform this action on a game server" },
  "settings.general.view": { id: "web.access.action_label.settings_general_view", defaultMessage: "View general settings", description: "Permission to perform this action on a game server" },
  "settings.general.edit": { id: "web.access.action_label.settings_general_edit", defaultMessage: "Edit general settings", description: "Permission to perform this action on a game server" },
  "settings.version.view": { id: "web.access.action_label.settings_version_view", defaultMessage: "View version settings", description: "Permission to perform this action on a game server" },
  "settings.version.edit": { id: "web.access.action_label.settings_version_edit", defaultMessage: "Edit version settings", description: "Permission to perform this action on a game server" },
  "settings.game.view": { id: "web.access.action_label.settings_game_view", defaultMessage: "View game settings", description: "Permission to perform this action on a game server" },
  "settings.game.edit": { id: "web.access.action_label.settings_game_edit", defaultMessage: "Edit game settings", description: "Permission to perform this action on a game server" },
  "settings.resources.view": { id: "web.access.action_label.settings_resources_view", defaultMessage: "View resource settings", description: "Permission to perform this action on a game server" },
  "settings.resources.edit": { id: "web.access.action_label.settings_resources_edit", defaultMessage: "Edit resource settings", description: "Permission to perform this action on a game server" },
  "settings.networking.view": { id: "web.access.action_label.settings_networking_view", defaultMessage: "View network settings", description: "Permission to perform this action on a game server" },
  "settings.networking.edit": { id: "web.access.action_label.settings_networking_edit", defaultMessage: "Edit network settings", description: "Permission to perform this action on a game server" },
  "settings.environment.view": { id: "web.access.action_label.settings_environment_view", defaultMessage: "View environment settings", description: "Permission to perform this action on a game server" },
  "settings.environment.edit": { id: "web.access.action_label.settings_environment_edit", defaultMessage: "Edit environment settings", description: "Permission to perform this action on a game server" },
  "settings.lifecycle.view": { id: "web.access.action_label.settings_lifecycle_view", defaultMessage: "View lifecycle settings", description: "Permission to perform this action on a game server" },
  "settings.lifecycle.edit": { id: "web.access.action_label.settings_lifecycle_edit", defaultMessage: "Edit lifecycle settings", description: "Permission to perform this action on a game server" },
  "settings.placement.view": { id: "web.access.action_label.settings_placement_view", defaultMessage: "View placement settings", description: "Permission to perform this action on a game server" },
  "settings.placement.edit": { id: "web.access.action_label.settings_placement_edit", defaultMessage: "Edit placement settings", description: "Permission to perform this action on a game server" },
  "settings.security.view": { id: "web.access.action_label.settings_security_view", defaultMessage: "View security settings", description: "Permission to perform this action on a game server" },
  "settings.security.edit": { id: "web.access.action_label.settings_security_edit", defaultMessage: "Edit security settings", description: "Permission to perform this action on a game server" },
});

export function actionLabel(intl: IntlShape, id: string): string {
  return Object.hasOwn(actions, id) ? intl.formatMessage(actions[id]) : id;
}

export function grantLabel(intl: IntlShape, grant: Grant): string {
  const ref = grant.templatePermission;
  const command = publishedCommand(grant);
  if (ref && command) {
    // Lead with the actual command choice. Show the revision once so an
    // older selection remains distinguishable from a new publication.
    return [actionLabel(intl, grant.action), command.actionId, [ref.template, ref.id, ref.definition].join(" / ")].join(" · ");
  }
  return describeGrant({
    ...grant,
    action: actionLabel(intl, grant.action),
    selectors: grant.selectors?.map(s => s.field
      ? {...s, field: selectorFieldLabel(intl, grant.action, s.field)} : s),
  });
}

const statuses: Record<string, MessageDescriptor> = defineMessages({
  permitted: { id: "web.access.decision.allowed", defaultMessage: "Allowed", description: "The access evaluator allows this action" },
  denied: { id: "web.access.decision.denied", defaultMessage: "Denied", description: "The access evaluator denies this action" },
  unavailable: { id: "web.access.decision.unavailable", defaultMessage: "Unavailable", description: "The access evaluator cannot verify this action" },
});

export function decisionStatus(intl: IntlShape, status: string): string {
  return Object.hasOwn(statuses, status) ? intl.formatMessage(statuses[status]) : status;
}
