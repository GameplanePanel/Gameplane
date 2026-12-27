import { useQuery } from "@tanstack/react-query";
import { can } from "@/lib/auth";
import { Cluster } from "@/lib/endpoints";
import type { ClusterRegistry, User } from "@/types";

type RegistrationAction = "cluster:joinNode" | "cluster:issueKubeconfig" | "cluster:remove";

function hasRegistrationDuty(me: User | undefined, action: RegistrationAction | "cluster:register") {
  return can(me, "cluster:manage") || (can(me, "cluster:registrations:read") && can(me, action));
}

export function canRegisterCluster(me: User | undefined, projected?: boolean) {
  return projected === true && hasRegistrationDuty(me, "cluster:register");
}

// One visible ASCII value. A comma could be joined duplicate headers.
export function validClusterVersion(value?: string): value is string {
  return typeof value === "string" && /^[!-~]+$/.test(value) && !value.includes(",");
}

// The identity can withdraw a duty before the registry refreshes. Only the
// registry can verify that both the read and the action select this UID.
export function registrationUIDFor(me: User | undefined, row: ClusterRegistry | undefined, action: RegistrationAction) {
  if (!row || (row.name === "local") === (action === "cluster:remove")) return;
  const uid = row.registrationUID;
  if (!validClusterVersion(uid)) return;
  if (!Array.isArray(row.registrationActions) || !row.registrationActions.includes(action)) return;
  return hasRegistrationDuty(me, action) ? uid : undefined;
}

// A join-only or kubeconfig-only operator does not need health access.
// Older registries can still confirm support via the authorized info route.
export function useClusterOperations(row: ClusterRegistry | undefined, uid: string | undefined) {
  const fallback = !!uid && row?.name === "local" && row.canViewHealth === true && row.clusterOps === undefined;
  const info = useQuery({
    queryKey: ["cluster-info", "local", uid],
    queryFn: ({signal}) => Cluster.info("local", signal),
    enabled: fallback,
    retry: false,
  });
  if (!row || !uid || row.name !== "local") return;
  if (!fallback) return row.clusterOps;
  if (info.isPending) return null;
  return info.isSuccess ? info.data.clusterOps : undefined;
}
