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

export function useBackupDestinations(scope?: ResourceScope, explicitPermissions?: readonly string[], server?: ResourceTarget) {
  const intl = useOptionalIntl();
  const target = useResourceTarget({ name: "" }, scope ? { ...scope, name: "" } : undefined);
  const client = useResourceClient(target);
  const permissions = useResourcePermissions(explicitPermissions);
  const accessKey = useBackupAccessKey(target, permissions, "backup-destinations");
  const access = useResourceAccess();
  const perServer = !!server?.uid && access?.availableActions !== undefined;
  const allowed = perServer || resourceCan(permissions, "destinations:read");
  const query = useQuery({
    queryKey: [...resourceKey(target, "backup-destinations"), "access", accessKey, perServer ? server.uid : null, perServer && access?.availableActions],
    queryFn: async ({ signal }) => {
      if (!perServer) return client.withSignal(signal).BackupDestinations.list();
      const params = new URLSearchParams({namespace: server.namespace ?? "", expectedUid: server.uid!});
      const names = await api<string[]>("/servers/" + encodeURIComponent(server.name) + "/access/recovery-options?" + params, {cluster: server.cluster, signal});
      return {items: names.map(name => ({name, url: "", hasPassword: false}))};
    },
    select: (resp): BackupDestination[] => resp.items,
    ...backupReadOptions(allowed, false),
  });
  const denied = !allowed || isAuthorizationError(query.error);
  return {
    ...query,
    data: denied ? undefined : query.data,
    error: denied ? new APIError(403, intl.formatMessage({ id: "web.lib.destinations.access_denied", defaultMessage: "You do not have permission to view backup destinations in this cluster and namespace.", description: "Backup destination lookup: access denied message for the selected cluster and namespace" })) : query.error,
    isSuccess: !denied && query.isSuccess,
  };
}
