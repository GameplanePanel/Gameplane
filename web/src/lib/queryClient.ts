import { QueryClient } from "@tanstack/react-query";
import { APIError } from "./api";

export function transientReadFailure(error: unknown) {
  return error instanceof TypeError ||
    (error instanceof APIError && [429, 500, 502, 503, 504].includes(error.status));
}

// A rejected identity or grant invalidates the displayed controls immediately.
// Only a transient failure gets one retry on the same target.
export const accessReadRetry = {
  retry: (count: number, error: unknown) => count === 0 && transientReadFailure(error),
  retryDelay: 300,
};

export function createDashboardQueryClient() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { staleTime: 10_000, refetchOnWindowFocus: false },
    },
  });
  // Dashboard, search, pickers and filtered collections share these keys.
  // A denial must drop the old rows whichever observer started the read.
  client.setQueryDefaults(["fleet"], accessReadRetry);
  return client;
}
