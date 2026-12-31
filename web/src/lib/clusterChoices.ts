import { api } from "@/lib/api";
import { useClusterChoices, type ClusterChoiceList, type ClusterChoiceState } from "@/lib/useClusterChoices";
import type { ResourceClient } from "@/lib/endpoints";
import type { ResourceTarget } from "@/lib/resourceTarget";
import type { AddressPoolChoices, ClusterChoices } from "@/types";

export type AddressPoolState = ClusterChoiceState<AddressPoolChoices>;

/** Reads the load balancer pools a new server can ask for. */
export function useAddressPools(client: ResourceClient, scope: { cluster: string; namespace: string }, enabled: boolean): AddressPoolState {
  return useClusterChoices<AddressPoolChoices>({
    queryKey: ["address-pools", scope.cluster, scope.namespace],
    enabled,
    queryFn: (signal) => client.withSignal(signal).AddressPools.list(scope.namespace),
  });
}

/** Reads the load balancer pools an existing server can ask for. */
export function useServerAddressPools(client: ResourceClient, target: ResourceTarget, enabled: boolean): AddressPoolState {
  return useClusterChoices<AddressPoolChoices>({
    queryKey: ["server-address-pools", target.cluster, target.namespace, target.name, target.uid],
    enabled,
    queryFn: (signal) => client.withSignal(signal).Servers.addressPools(target.name, target.namespace),
  });
}

/** One Secret of a server. Its keys are names only: no value leaves the cluster. */
interface ServerSecret {
  name: string;
  hint?: string;
  keys: string[];
}

interface ServerSecretList extends ClusterChoiceList {
  items: ServerSecret[];
}

export type ServerSecretState = ClusterChoiceState<ServerSecretList>;

/** Reads the Secrets that belong to one server, for its environment variables. */
export function useServerSecrets(client: ResourceClient, target: ResourceTarget, enabled: boolean): ServerSecretState {
  return useClusterChoices<ServerSecretList>({
    queryKey: ["server-secrets", target.cluster, target.namespace, target.name, target.uid],
    enabled,
    queryFn: async (signal) => {
      const { available, partial, items } = await client.withSignal(signal).Servers.secrets(target.name, target.namespace);
      return { available, partial, items: items.map(({ name, keys = [] }) => ({ name, hint: keys.join(", "), keys })) };
    },
  });
}

/** Reads the namespaces Gameplane manages, for the default namespace setting. */
export function useManagedNamespaces(enabled: boolean): ClusterChoiceState<ClusterChoices> {
  return useClusterChoices<ClusterChoices>({
    queryKey: ["managed-namespaces"],
    enabled,
    queryFn: (signal) => api<ClusterChoices>("/admin/config/general/namespaces", { signal }),
  });
}
