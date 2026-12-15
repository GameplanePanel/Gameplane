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

export function eligibleServer(server:Located<GameServer>, action:string) {
  const {fleetTarget:target,metadata} = server;
  return !!target.uid && !!target.namespace && target.uid === metadata.uid && target.name === metadata.name &&
    (!metadata.namespace || metadata.namespace === target.namespace) && server.fleetAccess?.recovery?.includes(action) === true;
}

export function matchesServer(resource: Located<Backup> | Located<BackupSchedule> | Located<Restore>, key: string, servers: Located<GameServer>[]): boolean {
  const server = servers.find((item) => targetKey(item.fleetTarget) === key);
  if (!server || resource.fleetTarget.cluster !== server.fleetTarget.cluster || resource.fleetTarget.namespace !== server.fleetTarget.namespace) return false;
  // A CSI restore belongs to the source until the new target has a UID.
  if ("accessTarget" in resource && resource.accessTarget) return resource.accessTarget.uid === server.fleetTarget.uid;
  return resource.spec?.serverRef?.name === server.metadata.name;
}

export function restoreTargets(servers: Located<GameServer>[], scope: ResourceTarget) {
  return servers.filter(server => eligibleServer(server,"restores.applyExisting") &&
    server.fleetTarget.cluster === scope.cluster && server.fleetTarget.namespace === scope.namespace);
}

export function fleetBackupMatches(backup:Located<Backup>) {
  const {fleetTarget, metadata} = backup;
  return !!fleetTarget.uid && metadata.uid === fleetTarget.uid && metadata.name === fleetTarget.name &&
    metadata.namespace === fleetTarget.namespace && boundBackup(backup);
}

export function canRestoreBackup(backup:Located<Backup>, servers:Located<GameServer>[]) {
  return backup.canRestore === true && fleetBackupMatches(backup) &&
    (isSnapshotBackup(backup) || restoreTargets(servers,backup.fleetTarget).length > 0);
}
