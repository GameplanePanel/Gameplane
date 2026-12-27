import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { APIError } from "./api";
import { resourceKey, type ResourceTarget, useResourceAccess, useResourceClient } from "./resourceTarget";

// Older servers silently ignore ?projection=capabilities and return a full
// roster. Only the dedicated response verifies support for fresh moderation.
export function useModerationCapabilities(target: ResourceTarget, enabled: boolean) {
  const access = useResourceAccess();
  const client = useResourceClient(target);
  const actions = access?.availableActions?.filter(id => id.startsWith("players."));
  const allowed = enabled && !!target.uid && !!target.namespace && !!actions?.length;
  const query = useQuery({
    queryKey: resourceKey(target, "moderation", actions),
    queryFn: async ({ signal }) => {
      const result = await client.withSignal(signal).Players.moderation(target.name, target.namespace);
      return Object.keys(result).length === 1 && result.capabilities ? result.capabilities : {};
    },
    enabled: query => allowed && !(query.state.error instanceof APIError && [401,403].includes(query.state.error.status)),
    refetchInterval: 10_000,
    refetchOnWindowFocus: "always",
    refetchOnMount: "always",
    gcTime: 0,
    retry: false,
  });
  const live = useFreshPlayerRead(query.dataUpdatedAt);
  return {
    isFetching: query.isFetching,
    refetch: query.refetch,
    enabled: allowed,
    current() {
      const age = Date.now() - query.dataUpdatedAt;
      if (allowed && query.isSuccess && query.isFetchedAfterMount && age >= 0 && age < 15_000) return true;
      if (allowed) void query.refetch();
      return false;
    },
    verified: allowed && live && query.isSuccess && query.isFetchedAfterMount ? query.data : undefined,
  };
}

// Invalidation alone isn't an expiry. A refresh that keeps the same grant
// should also keep any partially entered reason.
export function useFreshPlayerRead(updated: number) {
  const [expired, setExpired] = useState(0);
  useEffect(() => {
    if (!updated) return;
    const timer = window.setTimeout(() => setExpired(updated), Math.max(0, updated + 15_000 - Date.now()));
    return () => window.clearTimeout(timer);
  }, [updated]);
  return updated > 0 && updated !== expired;
}
