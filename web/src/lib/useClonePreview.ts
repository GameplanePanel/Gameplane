import { useQuery } from "@tanstack/react-query";
import { resourceKey, useResourceClient, type ResourceTarget } from "./resourceTarget";
import { isValidK8sName } from "./validation";

export function suggestedCloneName(source: string) {
  return source.slice(0, 52) + "-copy";
}

export function useClonePreview(target: ResourceTarget, newName: string, active: boolean) {
  const client = useResourceClient(target);
  return useQuery({
    queryKey: resourceKey(target, "clone-preview", newName),
    enabled: active && !!target.uid && !!target.namespace && isValidK8sName(newName),
    queryFn: ({ signal }) => client.withSignal(signal).Servers.clonePreview(target.name, newName, target.namespace),
    retry: false,
    refetchInterval: 5000,
  });
}
