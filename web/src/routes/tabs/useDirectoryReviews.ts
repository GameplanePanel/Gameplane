import { useQueries, useQueryClient } from "@tanstack/react-query";
import { createResourceClient, type DirectoryReview, type FileEntry } from "@/lib/endpoints";
import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";

// Only a checked directory or an open delete confirmation needs an actual tree
// review. A policy refresh reuses the agent's opaque tag. Manual refresh and
// reselecting a directory inspect the current entries again.
export function useDirectoryReviews(target: ResourceTarget, entries: FileEntry[], enabled: boolean) {
  const client = useQueryClient();
  const paths = enabled && target.uid ? [...new Set(entries.filter(entry => entry.dir).map(entry => entry.path))] : [];
  const results = useQueries({queries: paths.map(path => {
    const queryKey = resourceKey(target, "directory-review", path);
    return {
      queryKey, gcTime: 0, retry: false, refetchInterval: 5000,
      queryFn: async ({signal}: {signal: AbortSignal}) => {
        const cached = client.getQueryState<DirectoryReview>(queryKey);
        const previous = cached?.isInvalidated ? undefined : cached?.data;
        const next = await createResourceClient(target, signal).Files.reviewDirectory(target.name, path, previous?.policyTag, target.namespace);
        if (next?.policyTag && next.actions) return next;
        if (previous && previous.policyTag === next?.policyTag) return previous;
        return {policyTag: "", actions: {}};
      },
    };
  })});
  return (action: string, path: string): boolean | undefined => {
    const i = paths.indexOf(path);
    if (i < 0) return undefined;
    return !results[i]?.isError && results[i]?.data?.actions?.[action] === true;
  };
}
