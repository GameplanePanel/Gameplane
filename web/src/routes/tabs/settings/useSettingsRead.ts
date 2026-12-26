import { useQuery, type QueryKey } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type { ResourceTarget } from "@/lib/resourceTarget";

// The same server UID can lose individual settings or credential permissions.
// Require one fresh read per visit, then keep the editor mounted during polls.
export function useSettingsRead<T>(target: ResourceTarget, queryKey: QueryKey, path: string, enabled: boolean) {
  const active = enabled && !!target.uid && !!target.namespace;
  const query = useQuery({
    // Detach disabled observers so re-enabling also starts a new visit.
    queryKey: active ? queryKey : [...queryKey, "inactive"],
    enabled: active,
    staleTime: 0,
    gcTime: 0,
    refetchOnMount: "always",
    retry: false,
    refetchInterval: 10_000,
    queryFn: ({ signal }) => api<T>(path, { cluster: target.cluster, signal, captureSettingsRevision: true }),
  });
  return {
    active,
    loading: active && !query.isFetchedAfterMount,
    data: active && query.isFetchedAfterMount && query.isSuccess ? query.data : undefined,
    refetch: query.refetch,
  };
}
