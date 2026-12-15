import { useQuery, type QueryClient } from "@tanstack/react-query";
import { useResourceClient, useResourceTarget, resourceKey, useResourcePermissions, useResourceAccess, resourceCan, type ResourceScope, type ResourceTarget } from "./resourceTarget";
import { api, APIError } from "./api";
import { can } from "./auth";
import { backupReadOptions, isAuthorizationError, useBackupAccessKey } from "./backupReadOptions";
import { useOptionalIntl } from "./i18n/format";
import type { BackupDestination, User } from "@/types";

// Cluster Configuration defaults to this workload namespace when opened directly.
export const DESTINATION_NAMESPACE = "gameplane-games";

export function invalidateBackupDestinations(client: QueryClient, cluster: string, namespace: string) {
  void client.invalidateQueries({ queryKey: ["backup-destinations", cluster, namespace] });
  void client.invalidateQueries({ queryKey: resourceKey({ cluster, namespace, name: "" }, "backup-destinations") });
}

export function destinationPermissions(user: User | undefined, cluster: string, namespace: string) {
  const read = can(user, "destinations:read", namespace, cluster);
  const manage = can(user, "destinations:manage", namespace, cluster);
  const allows = (key: string) => read && (manage || can(user, key, namespace, cluster));
  return {
    read,
    create: allows("destinations:create"),
    edit: allows("destinations:edit"),
    replaceCredential: allows("destinations:replaceCredential"),
    remove: allows("destinations:delete"),
  };
}

export interface DestinationReference {
  name: string;
  uid: string;
  approved?: boolean;
}

// Old endpoints returned bare names. They cannot establish the identity of a
// destination selected for an operation, even when there is only one option.
export function destinationReferences(rows: readonly Partial<DestinationReference>[]) {
  const refs = rows.filter((row):row is DestinationReference =>
    typeof row?.name === "string" && !!row.name && typeof row.uid === "string" && !!row.uid);
  if (refs.length !== rows.length || new Set(refs.map(row => row.name)).size !== refs.length) return undefined;
  return refs;
}

export function useBackupDestinations(scope?: ResourceScope, explicitPermissions?: readonly string[], server?: ResourceTarget, enabled = true) {
  const intl = useOptionalIntl();
  const target = useResourceTarget({ name: "" }, scope ? { ...scope, name: "" } : undefined);
  const client = useResourceClient(target);
  const permissions = useResourcePermissions(explicitPermissions);
  const accessKey = useBackupAccessKey(target, permissions, "backup-destinations");
  const access = useResourceAccess();
  const allowed = enabled && (server
    ? !!server.uid && !!server.namespace && server.cluster === target.cluster && server.namespace === target.namespace
    : resourceCan(permissions, "destinations:read"));
  const query = useQuery({
    queryKey: [...resourceKey(target, "backup-destinations"), "access", accessKey, server?.name, server?.uid, server && access?.availableActions],
    queryFn: async ({ signal }) => {
      if (!server) return client.withSignal(signal).BackupDestinations.list();
      const params = new URLSearchParams({namespace: server.namespace ?? "", expectedUid: server.uid!, projection:"references"});
      const rows = await api<DestinationReference[]>("/servers/" + encodeURIComponent(server.name) + "/access/recovery-options?" + params, {cluster: server.cluster, signal});
      const refs = destinationReferences(rows);
      if (!refs) return {items:undefined};
      return {items: refs.map(({name,uid,approved}) => ({name,uid,approved,url:"",hasPassword:false}))};
    },
    select: (resp): (BackupDestination & {approved?:boolean})[] | undefined => resp.items,
    ...backupReadOptions(allowed, server ? 10_000 : false),
  });
  const denied = enabled && (!allowed || isAuthorizationError(query.error));
  return {
    ...query,
    data: allowed && query.isSuccess ? query.data : undefined,
    error: denied ? new APIError(403, intl.formatMessage({ id: "web.lib.destinations.access_denied", defaultMessage: "You do not have permission to view backup destinations in this cluster and namespace.", description: "Backup destination lookup: access denied message for the selected cluster and namespace" })) : query.error,
    isSuccess: allowed && query.isSuccess && !!query.data,
  };
}
