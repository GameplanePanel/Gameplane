// Model the existing built-in fixtures. Tests for selectors, alternative
// assignments and Blocks supply their own target projections and previews.
const operations: Record<string, string[]> = {
  "servers:read": [
    "server.view", "events.view", "metrics.view", "logs.live", "logs.history", "logs.download",
    "players.count", "players.roster", "players.identityDetails", "players.bans", "players.banDetails",
    "players.operators", "allowlist.view", "content.view", "content.browse",
    "files.list", "files.stat", "files.read", "files.download", "files.archiveDownload",
  ],
  "servers:console": ["console.send"],
  "servers:write": [
    "power.start", "power.stop", "power.restart", "power.wake", "actions.run",
    "players.kick", "players.ban", "players.unban", "allowlist.add", "allowlist.remove",
    "content.install", "content.update", "content.installUrl", "content.upload", "content.remove",
    "content.packInstall", "content.packReplace", "content.packRemove",
    "files.create", "files.upload", "files.write", "files.rename", "files.mkdir", "files.delete", "files.archiveCreate",
    "network.mappings.add", "network.mappings.edit", "network.mappings.remove",
    "tunnelCredentials.replace", "tunnelCredentials.remove",
  ],
  "backups:read": ["backups.view", "backups.download", "restores.view"],
  "backups:write": ["backups.create", "backups.delete"],
  "backups:restore": ["restores.upload", "restores.createNew", "restores.applyExisting"],
  "schedules:read": ["schedules.view"],
  "schedules:write": [
    "schedules.create", "schedules.edit", "schedules.pause", "schedules.resume",
    "schedules.retention", "schedules.retarget", "schedules.delete",
  ],
};

export function fixtureActions(has: (key: string) => boolean, owner: boolean) {
  const actions = Object.entries(operations).flatMap(([key, values]) => has(key) ? values : []);
  for (const section of ["general", "version", "game", "resources", "networking", "environment", "lifecycle", "placement", "security"]) {
    if (has("servers:read")) actions.push("settings." + section + ".view");
    if (has("servers:write")) actions.push("settings." + section + ".edit");
  }
  if (owner || has("*")) actions.push("members.view", "members.edit", "members.invite", "members.remove");
  return actions;
}
