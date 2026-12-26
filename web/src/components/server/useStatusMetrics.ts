import { useQuery } from "@tanstack/react-query";
import { rconAvailable } from "@/lib/capabilities";
import { hasServerAction, resourceKey, useResourceAccess, useResourceClient, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import type { GameTemplate, ServerActionDecl } from "@/types";

// Both overview cards review the same declared fields. Only the status card
// polls. The action editor shares the readings when a parameter needs one.
export function useStatusMetrics(
  target: ResourceTarget,
  tmpl: GameTemplate | undefined,
  running: boolean,
  actions?: ServerActionDecl[],
) {
  const client = useResourceClient(target);
  const access = useResourceAccess();
  const declared = hasServerAction(access, "metrics.view") && rconAvailable(tmpl)
    ? tmpl?.spec.capabilities?.status?.metrics ?? [] : [];
  const permitted = useServerActionDecisions(target, Object.fromEntries(declared.map(({ id }) => [
    "metric:" + id, { ...httpAction("metrics.view", "GET /servers/{name}/status"), selector: { field: id } },
  ])));
  const metrics = declared.filter(({ id }) => permitted("metric:" + id));
  const visible = new Set(metrics.map(({ id }) => id));
  const enabled = running && visible.size > 0 && (!actions || actions.some(action =>
    action.params?.some(param => param.currentFrom && visible.has(param.currentFrom))));
  const query = useQuery({
    queryKey: resourceKey(target, "server-status", target.name, enabled ? [...visible].sort() : []),
    queryFn: async ({ signal }) => {
      const rows = await client.withSignal(signal).Servers.status(target.name, target.namespace);
      return Array.isArray(rows) ? rows.filter(row => visible.has(row?.id) && typeof row.value === "string") : [];
    },
    enabled,
    refetchInterval: actions ? false : 10_000,
    staleTime: 10_000,
    gcTime: 0,
    retry: false,
  });
  return {
    metrics: query.isError ? [] : metrics,
    readings: enabled && query.isSuccess ? query.data : [],
  };
}
