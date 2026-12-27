import { QueryClient } from "@tanstack/react-query";
import { APIError } from "./api";
import { retryAfterMs } from "./retryAfter";

export function transientReadFailure(error: unknown) {
  return error instanceof TypeError ||
    (error instanceof APIError && [429, 500, 502, 503, 504].includes(error.status));
}

// A rejected identity or grant invalidates the displayed controls immediately.
// Only a transient failure gets one retry on the same target.
export const accessReadRetry = {
  retry: (count: number, error: unknown) => count === 0 && transientReadFailure(error),
  retryDelay: (_count: number, error: unknown) =>
    error instanceof APIError && error.status === 429 ? retryAfterMs(error.retryAfter, 1_000) : 300,
};

// All fleet endpoints spend the same account budget, which refills one
// request per second. Stagger simultaneous 429s, counting only queries
// still waiting on this client. Cancelled reads must not hold a place.
function fleetRetryDelay(client: QueryClient) {
  const scheduled = new WeakMap<Error, number>();
  return (count: number, error: unknown) => {
    if (count !== 0 || !(error instanceof APIError) || error.status !== 429) {
      return accessReadRetry.retryDelay(count, error);
    }
    const now = Date.now();
    let next = now;
    for (const query of client.getQueryCache().findAll({ queryKey: ["fleet"], fetchStatus: "fetching" })) {
      const reason = query.state.fetchFailureReason;
      if (reason) next = Math.max(next, scheduled.get(reason) ?? 0);
    }
    const delay = retryAfterMs(error.retryAfter, next - now + 1_000);
    scheduled.set(error, now + delay);
    return delay;
  };
}

export function createDashboardQueryClient() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { staleTime: 10_000, refetchOnWindowFocus: false },
    },
  });
  // Dashboard, search, pickers and filtered collections share these keys.
  // A denial must drop the old rows whichever observer started the read.
  client.setQueryDefaults(["fleet"], { ...accessReadRetry, retryDelay: fleetRetryDelay(client) });
  return client;
}
