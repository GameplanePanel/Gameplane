import { useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useResourceAccess, type ResourceTarget } from "./resourceTarget";
import { APIError } from "@/lib/api";
import { transientReadFailure } from "./queryClient";

export function isAuthorizationError(error: unknown): boolean {
  return error instanceof APIError && (error.status === 401 || error.status === 403);
}

export function retryBackupRead(failureCount: number, error: Error): boolean {
  return !isAuthorizationError(error) && failureCount < 3;
}

// An authorization failure is definitive for this access snapshot. Disabling
// its observer also stops focus, reconnect, mount and invalidation refetches.
// The caller includes the scoped permissions in the key, so changed access
// starts a fresh query while ordinary rerenders preserve the denial.
export function backupReadOptions(allowed: boolean, interval: number | false, expectedUID?: string) {
  return {
    enabled: (query: { state: { error: Error | null } }) => allowed && !isAuthorizationError(query.state.error),
    // A missing UID-pinned target may be hidden or replaced. Keep the
    // ordinary retry budget for temporary service failures only.
    retry: expectedUID
      ? (count: number, error: Error) => count < 3 && transientReadFailure(error)
      : retryBackupRead,
    refetchInterval: (query: { state: { error: Error | null } }) =>
      allowed && !isAuthorizationError(query.state.error) ? interval : false,
  };
}

// Shared with standalone backup drawers: permission restoration must also work
// when the server Backups tab is not mounted and the cache retains an old denial.
// Opening a surface again permits one fresh read; rerenders keep a denial stopped.
export function useBackupAccessKey(target: ResourceTarget, permissions: readonly string[], kind: "collections" | "backup" | "backup-destinations" = "collections"): string {
  const qc = useQueryClient();
  // React Query replaces a collection on key changes. Ignore unrelated
  // navigation updates so a game or console refresh cannot discard a draft.
  const access = useResourceAccess();
  const relevant = kind === "backup-destinations" ? /^(backups:create|backups:write|backups\.create|destinations:)/ :
    kind === "backup" ? /^(backups|restores)[:.]/ : /^(backups|restores|schedules)[:.]/;
  const accessKey = [...permissions,...(access?.availableActions ?? [])]
    .filter(id=>id === "*" || relevant.test(id)).sort().join(",");
  const scopeKey = JSON.stringify([target.cluster, target.namespace, accessKey, kind, kind === "backup" ? target.name : ""]);
  const previousAccess = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (previousAccess.current === scopeKey) return;
    previousAccess.current = scopeKey;
    void qc.resetQueries({
      queryKey: ["resource", target.cluster, target.namespace ?? ""],
      predicate: (query) => isAuthorizationError(query.state.error) && (
        kind === "backup"
          ? query.queryKey[3] === target.name && query.queryKey[5] === "backup"
          : query.queryKey[3] === "collection" && (
            kind === "backup-destinations"
              ? query.queryKey[4] === kind
              : ["backups", "schedules", "restores"].includes(String(query.queryKey[4]))
          )
      ),
    });
  }, [scopeKey, qc, target.cluster, target.namespace, target.name, kind]);
  return accessKey;
}
