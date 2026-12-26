import { useLayoutEffect, useRef } from "react";
import { useMutation, useQueryClient, type QueryKey } from "@tanstack/react-query";

// A paused refetch can resolve invalidateQueries before it has any new data.
// Try once now, including when the browser reports a network change. A failed
// read withholds the actions. Only the metadata read runs again on reconnect.
export const credentialQueryOptions = {
  networkMode: "always",
  retry: false,
  refetchOnReconnect: "always",
  refetchInterval: 10_000,
  gcTime: 0,
} as const;

// A revocation can disable or remove the button that had keyboard focus.
// Keep Escape inside the dialog while the write and the fresh permission
// check run, then focus the non-destructive close button.
export function useCredentialRevocation<T>(queryKey: QueryKey, revoke: (target: T) => Promise<void>) {
  const client = useQueryClient();
  const heading = useRef<HTMLHeadingElement>(null);
  const close = useRef<HTMLButtonElement>(null);
  const { mutate, status, isPending, error } = useMutation({
    mutationFn: revoke,
    networkMode: "always",
    retry: false,
    onSettled: () => client.invalidateQueries({ queryKey, exact: true }),
  });
  useLayoutEffect(() => {
    if (status === "pending") heading.current?.focus();
    else if (status !== "idle") close.current?.focus();
  }, [status]);
  return { mutate, isPending, error, heading, close };
}
