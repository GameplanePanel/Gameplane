import {useQuery} from "@tanstack/react-query";
import {api, APIError} from "./api";
import {resourceKey,useResourceAccess,type ResourceTarget} from "./resourceTarget";
import type {Selector} from "./serverAccess";

export interface ActionRequest {
  action:string;
  operation:{transport:"HTTP"|"WebSocket";name:string};
  selector?:Selector;
  resource?:{name:string;uid:string;generation?:number;dropTopFolder?:boolean};
  value?:unknown;
}
export const httpAction = (action:string,name:string):ActionRequest => ({action,operation:{transport:"HTTP",name}});

export async function readServerActionDecisions(
  target: ResourceTarget,
  requests: Record<string, ActionRequest>,
  signal?: AbortSignal,
): Promise<Record<string, boolean>> {
  const permitted: Record<string, boolean> = {};
  if (!target.uid || !target.namespace) return permitted;
  const entries = Object.entries(requests);
  const params = new URLSearchParams({ namespace: target.namespace });
  const path = "/servers/" + encodeURIComponent(target.name) + "/access/preview?" + params;
  for (let offset = 0; offset < entries.length; offset += 256) {
    const batch = entries.slice(offset, offset + 256);
    const decisions = await api<{ status: string }[]>(path, {
      method: "POST", cluster: target.cluster, signal,
      body: { expectedUid: target.uid, requests: batch.map(([, request]) => request) },
    });
    batch.forEach(([key], i) => { permitted[key] = decisions[i]?.status === "permitted"; });
  }
  return permitted;
}

export function useServerActionDecisions(target: ResourceTarget, requests: Record<string, ActionRequest>, verifyExplicitTarget = false) {
  const access = useResourceAccess();
  const modern = verifyExplicitTarget || access?.availableActions !== undefined;
  const query = useQuery({
    queryKey: [...resourceKey(target, "decisions"), requests, access?.availableActions],
    enabled: modern && !!target.uid && !!target.namespace && Object.keys(requests).length > 0,
    // Keep the current result during one bounded retry of the same scoped
    // request. Denials, identity conflicts, and exhausted retries fail closed.
    retry: (count, error) => count === 0 && (error instanceof TypeError ||
      (error instanceof APIError && [429, 500, 502, 503, 504].includes(error.status))),
    retryDelay: 300,
    staleTime: 5_000,
    refetchInterval: 10_000,
    queryFn: ({ signal }) => readServerActionDecisions(target, requests, signal),
  });
  return (key: string, legacy = false) => modern ? !query.isError && query.data?.[key] === true : legacy;
}
