import { useQuery, type QueryKey } from "@tanstack/react-query";

/** One name a field accepts, as shown in a ClusterPicker. */
export interface ClusterChoice {
  /** The value that gets saved. */
  name: string;
  /** Text shown instead of the name, when the two differ. */
  label?: string;
  /** Second line under the name. */
  hint?: string;
  /** Short mark at the end of the row. */
  tag?: string;
}

/** An answer of the API that fills a dropdown from a cluster. */
export interface ClusterChoiceList {
  /** False when the cluster could not be read. */
  available: boolean;
  /** True when more names exist than were returned. */
  partial?: boolean;
  items: ClusterChoice[];
}

export interface ClusterChoiceState<T extends ClusterChoiceList = ClusterChoiceList> {
  status: "loading" | "list" | "empty" | "unavailable";
  partial: boolean;
  items: ClusterChoice[];
  /** The whole answer, once one arrived. */
  data?: T;
  retry: () => void;
}

/** A form waits this long for a list before it lets the user type instead. */
export const CLUSTER_CHOICE_WAIT_MS = 5_000;

/**
 * Reads the names a cluster offers for one field. A slow, failed or refused read
 * ends as "unavailable" and stays so until retry() is called or the form is
 * opened again, so a late answer never replaces a text box the user types in.
 */
export function useClusterChoices<T extends ClusterChoiceList>({ queryKey, queryFn, enabled = true }: {
  queryKey: QueryKey;
  /** Must pass the signal to its request: it ends the wait. */
  queryFn: (signal: AbortSignal) => Promise<T>;
  enabled?: boolean;
}): ClusterChoiceState<T> {
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => withinWait(queryFn, signal),
    enabled,
    // Run even when the browser reports being offline: a paused read would never
    // reach the end of its wait and keep the field on "loading".
    networkMode: "always",
    retry: false,
    retryOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    staleTime: Infinity,
    gcTime: 0,
  });
  const data = query.data;
  const read = data?.available === true;
  return {
    status: read ? (data.items.length > 0 ? "list" : "empty") : query.isFetching || query.isPending ? "loading" : "unavailable",
    partial: read && data.partial === true,
    items: read ? data.items : [],
    data,
    retry: () => void query.refetch(),
  };
}

async function withinWait<T>(read: (signal: AbortSignal) => Promise<T>, signal: AbortSignal): Promise<T> {
  const controller = new AbortController();
  const stop = () => controller.abort(signal.reason);
  signal.addEventListener("abort", stop, { once: true });
  const timer = setTimeout(() => controller.abort(new Error("cluster list timed out")), CLUSTER_CHOICE_WAIT_MS);
  try {
    return await read(controller.signal);
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort", stop);
  }
}
