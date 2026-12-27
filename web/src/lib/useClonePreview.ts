import { useQuery } from "@tanstack/react-query";
import { resourceKey, useResourceClient, type ResourceTarget } from "./resourceTarget";
import { isValidK8sName } from "./validation";

export function suggestedCloneName(source: string) {
  return source.slice(0, 52) + "-copy";
}

export type CloneReview = { sourceGeneration: number; destinationUid?: string };

export function sameCloneReview(a: CloneReview, b: CloneReview) {
  return a.sourceGeneration === b.sourceGeneration && a.destinationUid === b.destinationUid;
}

export function useClonePreview(target: ResourceTarget, newName: string, active: boolean) {
  const client = useResourceClient(target);
  return useQuery({
    queryKey: resourceKey(target, "clone-preview", newName),
    enabled: active && !!target.uid && !!target.namespace && isValidK8sName(newName),
    queryFn: ({ signal }) => client.withSignal(signal).Servers.clonePreview(target.name, newName, target.namespace),
    select: (result): CloneReview | null => {
      if (result?.permitted !== true || !Number.isSafeInteger(result.sourceGeneration) || result.sourceGeneration < 1) return null;
      const { sourceGeneration, destinationUid } = result;
      if (destinationUid !== undefined && (typeof destinationUid !== "string" || !destinationUid || /\s/.test(destinationUid))) return null;
      return { sourceGeneration, destinationUid };
    },
    staleTime: 0,
    retry: false,
    refetchInterval: 5000,
  });
}
