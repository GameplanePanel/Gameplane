import { useQueries, useQuery } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { defineMessages } from "react-intl";
import { api } from "@/lib/api";
import { can, useMe } from "@/lib/auth";
import { accessReadRetry, transientReadFailure } from "@/lib/queryClient";
import { Templates } from "@/lib/endpoints";
import { assignGameCodesForTemplates } from "@/lib/gameIcon";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { Backup, BackupSchedule, ClusterNode, ClusterStats, ClusterView, GameServer, GameTemplate, Restore, StorageCapacitySource } from "@/types";

export interface FleetTarget {
  cluster: string;
  namespace: string;
  name: string;
  uid: string;
}

export interface FleetAccess {
  power?: string[];
  recovery?: string[];
  canViewMembers?: boolean;
  canWrite: boolean;
  canControl: boolean;
  canConsole: boolean;
  canDelete: boolean;
  isOwner: boolean;
  isCollaborator: boolean;
}

export interface FleetItem<T> {
  target: FleetTarget;
  resource: T;
  access?: FleetAccess;
  permissions: string[];
}

export interface FleetIssue {
  cluster: string;
  namespace?: string;
  code: string;
  message: string;
}

export interface FleetResult<T> {
  items: T[];
  partial: boolean;
  issues: FleetIssue[];
  totalReturned: number;
  scopes?: { cluster: string; namespace?: string }[];
}

export interface FleetInventory {
  cluster: string;
  name: string;
  view: ClusterView;
  stats: ClusterStats;
}

export interface FleetPlacement {
  cluster: string;
  namespace: string;
  templates: GameTemplate[];
  templatesLimited?: boolean;
  securityFields?: string[];
}

export interface FleetFilter { cluster?: string; namespace?: string }

export function useFleetLocation(): readonly [string, (value: string) => void] {
  const search = useLocation().search;
  const navigate = useNavigate();
  const location = typeof search.cluster === "string" ? search.cluster : "";
  const choose = useCallback((value: string) => {
    void navigate({
      to: ".",
      replace: true,
      search: (previous: Record<string, unknown>) => ({ ...previous, cluster: value || undefined }),
    });
  }, [navigate]);
  return [location, choose];
}

function path(kind: string, filter: FleetFilter): string {
  const params = new URLSearchParams();
  if (filter.cluster) params.set("cluster", filter.cluster);
  if (filter.namespace) params.set("namespace", filter.namespace);
  const query = params.toString();
  return `/fleet/${kind}${query ? `?${query}` : ""}`;
}

function read<T>(kind: string, filter: FleetFilter = {}, signal?: AbortSignal) {
  // Fleet APIs own their scope; a remembered infrastructure selection cannot narrow them.
  return api<FleetResult<T>>(path(kind, filter), { cluster: "local", signal });
}

export const Fleet = {
  placements: (filter?: FleetFilter, signal?: AbortSignal) => read<FleetPlacement>("placements", filter, signal),
  servers: (filter?: FleetFilter, signal?: AbortSignal) => read<FleetItem<GameServer>>("servers", filter, signal),
  backups: (filter?: FleetFilter, signal?: AbortSignal) => read<FleetItem<Backup>>("backups", filter, signal),
  schedules: (filter?: FleetFilter, signal?: AbortSignal) => read<FleetItem<BackupSchedule>>("schedules", filter, signal),
  restores: (filter?: FleetFilter, signal?: AbortSignal) => read<FleetItem<Restore>>("restores", filter, signal),
  inventory: (filter?: FleetFilter, signal?: AbortSignal) => read<FleetInventory>("inventory", filter, signal),
};

export function useFleetServers(filter: FleetFilter = {}, enabled = true) {
  const query = useQuery({ queryKey: ["fleet", "servers", filter.cluster ?? "", filter.namespace ?? ""],
    queryFn: ({ signal }) => Fleet.servers(filter, signal), enabled, refetchInterval: 5_000 });
  return !enabled || query.isError ? { ...query, data: undefined } : query;
}

const MESSAGES = defineMessages({
  results_unavailable: {
    id: "web.lib.fleet.results_unavailable",
    defaultMessage: "Server results unavailable.",
    description: "Fleet view issue shown for a cluster or namespace whose server list failed to load",
  },
});

export function useFleetServerSelection(cluster: string, namespaces: Set<string>) {
  const intl = useOptionalIntl();
  const selected = useMemo(() => namespaces.size ? [...namespaces].sort() : [undefined], [namespaces]);
  const results = useQueries({ queries: selected.map((namespace) => ({
    queryKey: ["fleet", "servers", cluster, namespace ?? ""],
    queryFn: ({ signal }: { signal: AbortSignal }) => Fleet.servers({ cluster: cluster || undefined, namespace }, signal),
    refetchInterval: 5_000,
  })) });
  const items = new Map<string, FleetItem<GameServer>>();
  const issues: FleetIssue[] = [];
  let partial = false;
  for (const [index, result] of results.entries()) {
    if (result.isSuccess) {
      for (const item of result.data.items) items.set(targetKey(item.target), item);
      issues.push(...result.data.issues ?? []);
    }
    if (result.error) issues.push({ cluster, namespace: selected[index], code: "unavailable", message: intl.formatMessage(MESSAGES.results_unavailable) });
    partial ||= result.data?.partial === true || !!result.error;
  }
  return {
    data: { items: [...items.values()], issues, partial, totalReturned: items.size },
    isLoading: results.some((result) => result.isLoading),
    error: results.every((result) => !!result.error) ? results[0]?.error : undefined,
  };
}

export function targetKey(target: FleetTarget): string {
  return JSON.stringify([target.cluster, target.namespace, target.name, target.uid]);
}

export function targetSearch(target: FleetTarget): { cluster: string; ns: string; uid: string } {
  return { cluster: target.cluster, ns: target.namespace, uid: target.uid };
}

export function targetLabel(target: Pick<FleetTarget, "cluster" | "namespace">): string {
  return `${target.cluster} / ${target.namespace}`;
}

export type Located<T> = T & { fleetTarget: FleetTarget; fleetAccess?: FleetAccess; fleetPermissions: string[] };

export function located<T>(item: FleetItem<T>): Located<T> {
  return { ...item.resource, fleetTarget: item.target, fleetAccess: item.access, fleetPermissions: item.permissions };
}

export function resourceTarget(resource: { metadata: { name: string; namespace?: string; uid?: string }; fleetTarget?: FleetTarget }): FleetTarget {
  return resource.fleetTarget ?? { cluster: "local", namespace: resource.metadata.namespace ?? "gameplane-games", name: resource.metadata.name, uid: resource.metadata.uid ?? "" };
}

export function sumNodeUsage(nodes: ClusterNode[], key: "cpu" | "memory") {
  const complete = nodes.length > 0 && nodes.every((node) =>
    typeof node[key]?.used === "number" && Number.isFinite(node[key]?.used) &&
    typeof node[key]?.capacity === "number" && (node[key]?.capacity ?? 0) > 0);
  if (!complete) return { known: false, used: 0, capacity: 0, pct: 0 };
  const used = nodes.reduce((sum, node) => sum + (node[key]?.used ?? 0), 0);
  const capacity = nodes.reduce((sum, node) => sum + (node[key]?.capacity ?? 0), 0);
  return { known: true, used, capacity, pct: (used / capacity) * 100 };
}

function fleetUsage(items: FleetInventory[], key: "cpu" | "memory") {
  let used = 0;
  let capacity = 0;
  let known = items.length > 0;
  for (const item of items) {
    const aggregate = item.stats.usage?.[key];
    if (aggregate) {
      capacity += aggregate.capacity;
      if (typeof aggregate.used !== "number" || aggregate.capacity <= 0 || aggregate.measuredCapacity !== aggregate.capacity) known = false;
      else used += aggregate.used;
    } else {
      const nodes = item.view.nodes ?? [];
      const reading = sumNodeUsage(nodes, key);
      capacity += nodes.reduce((sum, node) => sum + (node[key]?.capacity ?? 0), 0);
      used += reading.used;
      known &&= reading.known;
    }
  }
  return { used, capacity, known, pct: known && capacity > 0 ? (used / capacity) * 100 : 0 };
}

export function inventoryTotals(items: FleetInventory[]) {
  const nodes = items.flatMap((item) => (item.view.nodes ?? []).map((node) => ({ ...node, name: `${item.cluster} / ${node.name}` })));
  const storageKnown = items.length > 0 && items.every((item) =>
    typeof item.stats.usedStorageBytes === "number" && typeof item.stats.totalStorageBytes === "number" && item.stats.totalStorageBytes > 0);
  const storageSources = new Set(items.map((item) => item.stats.storageCapacitySource ?? "node-ephemeral"));
  const storageCapacitySource: StorageCapacitySource | "mixed" | undefined = storageKnown
    ? storageSources.size > 1 ? "mixed" : storageSources.values().next().value
    : undefined;
  return {
    nodes,
    hasNodes: items.some((item) => Array.isArray(item.view.nodes) || item.view.total !== undefined),
    usage: { cpu: fleetUsage(items, "cpu"), memory: fleetUsage(items, "memory") },
    ready: items.reduce((sum, item) => sum + (item.view.ready ?? 0), 0),
    total: items.reduce((sum, item) => sum + (item.view.total ?? item.view.nodes?.length ?? 0), 0),
    usedStorageBytes: storageKnown ? items.reduce((sum, item) => sum + (item.stats.usedStorageBytes ?? 0), 0) : undefined,
    totalStorageBytes: storageKnown ? items.reduce((sum, item) => sum + (item.stats.totalStorageBytes ?? 0), 0) : undefined,
    storageCapacitySource,
  };
}

export function useFleetPlacements(keepWizardDraft = false) {
  const query = useQuery({ queryKey: ["fleet", "placements"], queryFn: ({ signal }) => Fleet.placements({}, signal),
    staleTime: 30_000, refetchInterval: 30_000 });
  // The wizard must not drop active inputs when a temporary refresh fails.
  // Its submit button stays locked until the next successful read.
  return query.isError && (!keepWizardDraft || !transientReadFailure(query.error))
    ? { ...query, data: undefined } : query;
}

export function templateKey(cluster: string, name: string): string {
  return JSON.stringify([cluster, name]);
}

export function useFleetGameCodes(items: FleetItem<GameServer>[] = []) {
  const me = useMe(10_000);
  const clusters = [...new Set(items.map((item) => item.target.cluster))]
    .filter(cluster => me.isSuccess && can(me.data, "templates:read", "*", cluster)).sort();
  const queries = useQueries({ queries: clusters.map((cluster) => ({
    queryKey: ["templates", cluster], queryFn: ({ signal }: { signal: AbortSignal }) => Templates.list(cluster, signal),
    ...accessReadRetry, staleTime: 30_000, refetchInterval: 30_000,
  })) });
  const gameCodes = new Map<string, string>();
  const byName = new Map<string, GameTemplate>();
  const templatesByCluster = new Map<string, GameTemplate[]>();
  for (const [index, query] of queries.entries()) {
    if (!query.isSuccess) continue;
    const templates = query.data?.items ?? [];
    templatesByCluster.set(clusters[index], templates);
    for (const [name, code] of assignGameCodesForTemplates(templates)) gameCodes.set(templateKey(clusters[index], name), code);
    for (const template of templates) byName.set(templateKey(clusters[index], template.metadata.name), template);
  }
  return { gameCodes, byName, templatesByCluster };
}

export function playerCoverage(servers: GameServer[]) {
  const unknown = servers.filter((server) => {
    if (["Stopped", "Suspended"].includes(server.status?.phase ?? "")) return false;
    const players = server.status?.agent?.playersOnline;
    return typeof players !== "number" || !Number.isFinite(players) || players < 0;
  }).length;
  return { known: servers.length === 0 || unknown < servers.length, unknown };
}
