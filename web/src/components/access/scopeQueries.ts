import { api, APIError } from "@/lib/api";
import { scopeRefreshInterval, type ScopeRole } from "./scopeTypes";

export const refused = (error: unknown) => error instanceof APIError && [401, 403].includes(error.status);

export type DraftPause = {error: Error; onRetry: () => void};

// Preserve an open draft through a temporary outage. A denial, missing
// target or identity conflict must instead discard the old authorization.
export function pauseOnRefresh({error, refetch}: {error: Error | null; refetch: () => Promise<unknown>}): DraftPause | undefined {
  if (!error) return;
  if (error instanceof APIError && error.status < 500 && ![0, 408, 429].includes(error.status)) return;
  return {error, onRetry: () => void refetch()};
}

export const canRefreshScope = (query: {state: {error: Error | null}}) => !refused(query.state.error);
export const scopePolling = {
  retry: false,
  refetchInterval: (query: {state: {error: Error | null}}): number | false =>
    canRefreshScope(query) ? scopeRefreshInterval : false,
  refetchOnWindowFocus: canRefreshScope,
  refetchOnReconnect: canRefreshScope,
};

export function scopeRolesQuery(cluster: string, namespace: string, actorId?: number) {
  return {
    queryKey: ["access", "scope", cluster, namespace, actorId, "roles"],
    queryFn: ({signal}: {signal: AbortSignal}) =>
      api<ScopeRole[]>("/scope-roles?namespace=" + encodeURIComponent(namespace), {cluster, signal}),
    ...scopePolling,
  };
}
