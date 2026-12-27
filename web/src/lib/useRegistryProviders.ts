import { useQuery } from "@tanstack/react-query";
import type { GameTemplate, RegistryProviderInfo } from "@/types";
import type { ResourceClient } from "./endpoints";
import { accessReadRetry } from "./queryClient";
import { resourceKey, type ResourceTarget } from "./resourceTarget";

// The browser, open dialogs and dependency transfers observe the same read.
export function useRegistryProviders(target: ResourceTarget, client: ResourceClient, enabled = true) {
  const query = useQuery({
    queryKey: resourceKey(target, "registry-providers"),
    queryFn: ({ signal }) => client.withSignal(signal).Servers.registryProviders(target.name, target.namespace),
    enabled,
    ...accessReadRetry,
  });
  return {
    providers: enabled && query.isSuccess && Array.isArray(query.data) ? query.data : [],
    isLoading: query.isLoading,
  };
}

export function offersModpacks(info: RegistryProviderInfo) {
  return info.available && info.modpacks && !info.modpacksBlockedReason;
}

// Only changes to the selected source or installation target invalidate a
// choice. A status refresh or an unrelated provider change leaves it intact.
export function modpackSources(template: GameTemplate | undefined, live: RegistryProviderInfo[]) {
  const mods = template?.spec.capabilities?.mods;
  const offered = new Set(live.filter(offersModpacks).map(p => p.provider));
  const sources = new Map<string, string>();
  for (const declaration of mods?.registry?.providers ?? []) {
    if (!declaration.modpacks || !offered.has(declaration.provider)) continue;
    sources.set(declaration.provider, JSON.stringify([template?.metadata.uid, declaration, mods?.loaders]));
  }
  return sources;
}
