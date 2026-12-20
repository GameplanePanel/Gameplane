import {useEffect} from "react";
import {focusManager, hashKey, useQueries, useQueryClient, type QueryClient} from "@tanstack/react-query";
import {api, APIError} from "./api";
import {resourceKey,useResourceAccess,type ResourceTarget} from "./resourceTarget";
import type {Selector} from "./serverAccess";

// A rejected identity or grant invalidates the displayed controls immediately.
// Only a transient failure gets one retry on the same target.
export const accessReadRetry = {
  retry: (count: number, error: unknown) => count === 0 && (error instanceof TypeError ||
    (error instanceof APIError && [429, 500, 502, 503, 504].includes(error.status))),
  retryDelay: 300,
};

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
  const params = new URLSearchParams({ namespace: target.namespace });
  const path = "/servers/" + encodeURIComponent(target.name) + "/access/preview?" + params;
  // Include the JSON envelope, escaping, separators and multibyte path names
  // in the same 256 KiB limit enforced by the typed request decoder.
  const encoder = new TextEncoder();
  const limit = 256 * 1024;
  const overhead = encoder.encode(JSON.stringify({ expectedUid: target.uid, requests: [] })).length;
  let bytes = overhead;
  const batch: [string, ActionRequest][] = [];
  async function send() {
    const decisions = await api<{ status: string }[]>(path, {
      method: "POST", cluster: target.cluster, signal,
      body: { expectedUid: target.uid, requests: batch.map(([, request]) => request) },
    });
    batch.forEach(([key], i) => { permitted[key] = decisions[i]?.status === "permitted"; });
    batch.length = 0;
    bytes = overhead;
  }
  for (const entry of Object.entries(requests)) {
    const size = encoder.encode(JSON.stringify(entry[1])).length;
    if (size + overhead > limit) {
      permitted[entry[0]] = false;
      continue;
    }
    if (batch.length === 256 || (batch.length && bytes + 1 + size > limit)) await send();
    bytes += size + (batch.length ? 1 : 0);
    batch.push(entry);
  }
  if (batch.length) await send();
  return permitted;
}

type Requests = Record<string, ActionRequest>;
type Decisions = Record<string, boolean>;

// Each mounted consumer keeps an independent cache entry. On initial render
// and refresh, collect simultaneous reads for the same session and server UID.
interface PendingRead {
  requests: Requests;
  signal: AbortSignal;
  resolve: (value: Decisions) => void;
  reject: (error: unknown) => void;
}
const pending = new WeakMap<QueryClient, Map<string, PendingRead[]>>();

function enqueue(client: QueryClient, target: ResourceTarget, requests: Requests, signal: AbortSignal) {
  const key = hashKey(resourceKey(target, "decisions"));
  const queues = pending.get(client) ?? new Map<string, PendingRead[]>();
  pending.set(client, queues);
  return new Promise<Decisions>((resolve, reject) => {
    const read = { requests, signal, resolve, reject };
    const queue = queues.get(key);
    if (queue) {
      queue.push(read);
      return;
    }
    const reads = [read];
    queues.set(key, reads);
    // Include retries dispatched from separate query timers in this batch.
    window.setTimeout(() => {
      queues.delete(key);
      void flush(target, reads);
    }, 5);
  });
}

async function flush(target: ResourceTarget, reads: PendingRead[]) {
  const controller = new AbortController();
  const abortIfUnused = () => {
    if (reads.every((read) => read.signal.aborted)) controller.abort();
  };
  const combined: Requests = {};
  try {
    for (const read of reads) {
      if (read.signal.aborted) continue;
      read.signal.addEventListener("abort", abortIfUnused);
      for (const request of Object.values(read.requests)) combined[hashKey([request])] = request;
    }
    const results = await readServerActionDecisions(target, combined, controller.signal);
    for (const read of reads) {
      read.resolve(Object.fromEntries(Object.entries(read.requests).map(([key, request]) =>
        [key, results[hashKey([request])] === true])));
    }
  } catch (error) {
    for (const read of reads) read.reject(error);
  } finally {
    for (const read of reads) read.signal.removeEventListener("abort", abortIfUnused);
  }
}

const refreshes = new WeakMap<QueryClient, Map<string, {users: number; timer: number}>>();

function useDecisionRefresh(client: QueryClient, {cluster, namespace, name, uid}: ResourceTarget, enabled: boolean) {
  useEffect(() => {
    if (!enabled) return;
    const queryKey = resourceKey({cluster, namespace, name, uid}, "decisions");
    const key = hashKey(queryKey);
    const active = refreshes.get(client) ?? new Map<string, {users: number; timer: number}>();
    refreshes.set(client, active);
    const refresh = active.get(key) ?? {
      users: 0,
      timer: window.setInterval(() => {
        if (focusManager.isFocused()) void client.invalidateQueries({queryKey}, {cancelRefetch: false});
      }, 10_000),
    };
    active.set(key, refresh);
    refresh.users++;
    return () => {
      if (--refresh.users === 0) {
        window.clearInterval(refresh.timer);
        active.delete(key);
      }
    };
  }, [client, cluster, namespace, name, uid, enabled]);
}

// A file's exact write decision stays valid across unrelated navigation updates.
// Changing that query key would temporarily clear the writable set and drop a
// pending autosave on exit. File policy is still rechecked on every refresh.
function navigationActions(group: Requests, available?: string[]) {
  const actions = Object.values(group).map(request => request.action);
  if (actions.every(action => action === "files.read" || action === "files.write")) {
    // Overwriting an existing file requires read access to the same file.
    return available?.filter(id => id === "files.read" || (id === "files.write" && actions.includes(id))).sort();
  }
  if (actions.every(action => action === "actions.run")) {
    // Each command's current selector is independently reviewed. An
    // unrelated tab appearing or disappearing must not discard typed fields.
    return available?.filter(action => action === "actions.run");
  }
  if (actions.every(action => action.startsWith("logs.") || action === "console.send")) {
    // A separate download decision must not reset an active command or stream.
    return available?.filter(action => actions.includes(action)).sort();
  }
  return actions.every(action => action.startsWith("files."))
    ? available?.filter(id => id.startsWith("files."))
    : available;
}

export function useServerActionDecisions(target: ResourceTarget, requests: Requests | Requests[], verifyExplicitTarget = false) {
  const access = useResourceAccess();
  const client = useQueryClient();
  const modern = verifyExplicitTarget || access?.availableActions !== undefined;
  const groups = modern && target.uid && target.namespace
    ? (Array.isArray(requests) ? requests : [requests]).filter(group => Object.keys(group).length)
    : [];
  useDecisionRefresh(client, target, groups.length > 0);
  const queries = useQueries({queries: groups.map(group => ({
    queryKey: [...resourceKey(target, "decisions"), group, navigationActions(group, access?.availableActions)],
    gcTime: 0,
    ...accessReadRetry,
    staleTime: 5_000,
    refetchOnWindowFocus: true,
    queryFn: ({ signal }: { signal: AbortSignal }) => enqueue(client, target, group, signal),
  }))});
  const decisions: Decisions = {};
  for (const query of queries) {
    if (!query.isError && query.data) Object.assign(decisions, query.data);
  }
  const allowed = (key: string, legacy = false) => modern ? decisions[key] === true : legacy;
  // A pending preview must not initialize an editable choice as if it were denied.
  return Object.assign(allowed, { checking: queries.some(query => query.isPending) });
}
