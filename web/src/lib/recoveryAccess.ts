import { useQuery } from "@tanstack/react-query";
import { createRequestClient } from "./api";
import { accessReadRetry } from "./useServerActionDecisions";
import { resourceKey, useResourceAccess, useResourceTarget, type ResourceTarget, type ServerAccessResponse } from "./resourceTarget";

// The Fleet page has no server context. Only fetch detailed authority for a
// selected server. Reuse server detail's verified snapshot for that exact UID.
export function useRecoveryAccess(target:ResourceTarget, enabled = true) {
  const parent = useResourceTarget({name:target.name,namespace:target.namespace});
  const context = useResourceAccess();
  const local = context && parent.cluster === target.cluster && parent.uid === target.uid;
  const valid = enabled && !!target.name && !!target.namespace && !!target.uid;
  const query = useQuery({
    queryKey:resourceKey(target,"access"),
    queryFn:({signal}) => createRequestClient(target,signal).api<ServerAccessResponse>(
      "/servers/"+encodeURIComponent(target.name)+"/access"),
    enabled:valid && !local,
    ...accessReadRetry,
    refetchOnMount:"always",
    staleTime:0,
    refetchInterval:5000,
  });
  if (!valid) return undefined;
  if (local) return context;
  const resolved = query.data?.target;
  return query.isSuccess && query.isFetchedAfterMount && resolved?.cluster === target.cluster && resolved.namespace === target.namespace &&
    resolved.name === target.name && resolved.uid === target.uid ? query.data : undefined;
}
