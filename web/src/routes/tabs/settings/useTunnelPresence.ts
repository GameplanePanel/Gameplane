import { useIsMutating, useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import type { GameServerNetworking, GameServerTunnel } from "@/types";

interface TunnelPresence {
  configured: boolean;
  canRemove?: boolean;
  canReplace?: boolean;
}

export function useTunnelPresence(target: ResourceTarget, enabled: boolean) {
  const params = new URLSearchParams({ namespace: target.namespace ?? "", expectedUid: target.uid ?? "" });
  const path = "/servers/" + encodeURIComponent(target.name) + ":tunnel-credentials?" + params;
  const queryKey = resourceKey(target, "tunnel-credential-presence");
  const saving = useIsMutating({mutationKey: queryKey}) > 0;
  const read = enabled && !!target.uid && !!target.namespace;
  const query = useQuery({
    queryKey,
    enabled: read,
    queryFn: ({ signal }) => api<TunnelPresence>(path, { cluster: target.cluster, signal }),
    retry: false,
    refetchInterval: 10000,
    gcTime: 0,
  });
  // A cached successful read is no longer proof of authority after a denial.
  const status = read && query.isSuccess && typeof query.data?.configured === "boolean" ? query.data : undefined;
  const bound = status?.configured === true || status?.canRemove === true;
  return { path, queryKey, status, saving, read, bound, loading: read && query.isPending };
}

export type TunnelControls = ReturnType<typeof useTunnelPresence>;

export function tunnelRecipient(field: string) {
  return field === "tunnel.provider" || field === "tunnel.frp.serverAddr" ||
    field === "tunnel.frp.serverPort" || field === "tunnel.frp.caCertificate";
}

function tunnelFields(value?: GameServerTunnel) {
  // Never copy the write-only credential reference into a preview or cache key.
  return {
    "tunnel.enabled": value?.enabled,
    "tunnel.provider": value?.provider,
    "tunnel.frp.serverAddr": value?.frp?.serverAddr,
    "tunnel.frp.serverPort": value?.frp?.serverPort,
    "tunnel.frp.caCertificate": value?.frp?.caCertificate,
    "tunnel.frp.remotePorts": value?.frp?.remotePorts,
    "tunnel.tailscale.hostname": value?.tailscale?.hostname,
    "tunnel.tailscale.tags": value?.tailscale?.tags,
    "tunnel.playit.tunnelName": value?.playit?.tunnelName,
  };
}

export function sameTunnel(before?: GameServerTunnel, after?: GameServerTunnel) {
  return JSON.stringify(tunnelFields(before)) === JSON.stringify(tunnelFields(after));
}

function networkingFields(value?: GameServerNetworking): Record<string, unknown> {
  return {
    ...tunnelFields(value?.tunnel),
    expose: value?.expose, hostname: value?.hostname, sourceRanges: value?.sourceRanges,
    address: value?.address, addressPool: value?.addressPool, portOverrides: value?.portOverrides,
    loadBalancerClass: value?.loadBalancerClass,
    "dns.publish": value?.dns?.publish, "dns.publicMappings": value?.dns?.publicMappings,
  };
}

export function networkingChanges(before?: GameServerNetworking, after?: GameServerNetworking) {
  const previous = networkingFields(before);
  const changes: Record<string, ActionRequest> = {};
  for (const [field, value] of Object.entries(networkingFields(after))) {
    if (JSON.stringify(value) === JSON.stringify(previous[field])) continue;
    changes["networking." + field] = {
      action: "settings.networking.edit",
      operation: {transport:"HTTP",name:"PUT /servers/{name}"},
      selector: {field},
      value: value ?? null,
    };
  }
  return changes;
}
