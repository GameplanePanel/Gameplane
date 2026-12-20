import {defineMessages, type MessageDescriptor} from "react-intl";
import {boundBackup,isSnapshotBackup} from "@/lib/backupArchives";
import type {ResourceTarget} from "@/lib/resourceTarget";
import {targetKey,type Located} from "@/lib/fleet";
import type {Backup, BackupSchedule, GameServer, Restore} from "@/types";

// Option label in the server pickers: "<server name> · <cluster> / <namespace>".
export const SERVER_OPTION_LABEL: Record<string, MessageDescriptor> = defineMessages({
  label: { id: "web.routes.backups.server_option_label", defaultMessage: "{name} · {target}", description: "Backups: server picker option; {name} is the server name, {target} is its cluster and namespace" },
});

// Count shown after the filters, e.g. "1 of 2 backups".
export const TRAILING_COUNT: Record<"backups" | "schedules" | "restores", MessageDescriptor> = defineMessages({
  backups: { id: "web.routes.backups.trailing_backups", defaultMessage: "{shown} of {total} {total, plural, one {backup} other {backups}}", description: "Backups: count shown after the filters on the backups tab; {shown} is the number listed, {total} the number loaded" },
  schedules: { id: "web.routes.backups.trailing_schedules", defaultMessage: "{shown} of {total} {total, plural, one {schedule} other {schedules}}", description: "Backups: count shown after the filters on the schedules tab; {shown} is the number listed, {total} the number loaded" },
  restores: { id: "web.routes.backups.trailing_restores", defaultMessage: "{shown} of {total} {total, plural, one {restore} other {restores}}", description: "Backups: count shown after the filters on the restores tab; {shown} is the number listed, {total} the number loaded" },
});

export type LocationFilterProps = { location: string; onLocationChange: (location: string) => void; locations: string[]; servers: Located<GameServer>[] };

function boundFleetRow({ fleetTarget: target, metadata }: Located<GameServer | Backup>) {
  return [target.cluster, target.namespace, target.name, target.uid].every(
    value => typeof value === "string" && value.length > 0 && value === value.trim(),
  ) && target.uid === metadata.uid && target.name === metadata.name &&
    (!metadata.namespace || metadata.namespace === target.namespace);
}

export function eligibleServer(server: Located<GameServer>, action: string) {
  return boundFleetRow(server) && server.fleetAccess?.recovery?.includes(action) === true;
}

export function matchesServer(resource: Located<Backup> | Located<BackupSchedule> | Located<Restore>, key: string, servers: Located<GameServer>[]): boolean {
  const server = servers.find((item) => targetKey(item.fleetTarget) === key);
  if (!server || resource.fleetTarget.cluster !== server.fleetTarget.cluster || resource.fleetTarget.namespace !== server.fleetTarget.namespace) return false;
  // A CSI restore belongs to the source until the new target has a UID.
  if ("accessTarget" in resource && resource.accessTarget) return resource.accessTarget.uid === server.fleetTarget.uid;
  return resource.spec?.serverRef?.name === server.metadata.name;
}

// A name or UID must identify one row in this placement, including when
// only one of two conflicting rows advertises restore rights.
export function restorePlacement(items: Located<GameServer>[], scope: ResourceTarget) {
  const names = new Map<string, number>();
  const uids = new Map<string, number>();
  const local = items.filter(({ fleetTarget }) =>
    fleetTarget.cluster === scope.cluster && fleetTarget.namespace === scope.namespace);
  for (const { fleetTarget: { name, uid } } of local) {
    names.set(name, (names.get(name) ?? 0) + 1);
    uids.set(uid, (uids.get(uid) ?? 0) + 1);
  }
  const servers = local.filter(row => boundFleetRow(row) &&
    names.get(row.fleetTarget.name) === 1 && uids.get(row.fleetTarget.uid) === 1);
  const options = servers.filter(server => eligibleServer(server, "restores.applyExisting"));
  return { servers, options, names };
}

export function restoreTargets(servers: Located<GameServer>[], scope: ResourceTarget) {
  return restorePlacement(servers, scope).options;
}

export function fleetBackupMatches(backup:Located<Backup>) {
  return boundFleetRow(backup) && boundBackup(backup);
}

// Build the placement index once per inventory refresh. A long list of
// backups must not scan the entire fleet again for each action menu.
export function restoreEligibility(servers: Located<GameServer>[]) {
  const location = ({cluster, namespace}: ResourceTarget) => JSON.stringify([cluster, namespace]);
  const groups = new Map<string, Located<GameServer>[]>();
  for (const row of servers) {
    const key = location(row.fleetTarget);
    const group = groups.get(key);
    if (group) group.push(row);
    else groups.set(key, [row]);
  }
  const existing = new Set<string>();
  const sources = new Set<string>();
  for (const [key, rows] of groups) {
    const current = restorePlacement(rows, rows[0].fleetTarget);
    if (current.options.length) existing.add(key);
    for (const server of current.servers) sources.add(targetKey(server.fleetTarget));
  }
  return (backup: Located<Backup>) => {
    if (backup.canRestore !== true || !fleetBackupMatches(backup)) return false;
    if (!isSnapshotBackup(backup)) return existing.has(location(backup.fleetTarget));
    const source = backup.accessTarget;
    return !!source && sources.has(targetKey({...backup.fleetTarget, name: source.name, uid: source.uid}));
  };
}
