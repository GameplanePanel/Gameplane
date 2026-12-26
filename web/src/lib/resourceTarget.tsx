import { createContext, useContext, useMemo, type ReactNode } from "react";
import * as endpoints from "./endpoints";
import { type ResourceScope } from "./api";
import type { ResourceClient } from "./endpoints";
import type { ObjectMeta } from "@/types";

export type { ResourceScope } from "./api";

export interface ResourceTarget extends ResourceScope {
  readonly name: string;
  readonly uid?: string;
}

export interface ServerAccess {
  capture?: { read: boolean; enabled?: boolean; enable: boolean; disable: boolean; start: boolean; editRetention?: boolean };
  availableActions?: string[];
  fullSettings?: boolean;
  canViewSetupLogs?: boolean;
  canOverrideImage?: boolean;
  canViewMembers?: boolean;
  canWrite: boolean;
  canControl: boolean;
  canConsole: boolean;
  canDelete: boolean;
  isOwner: boolean;
  isCollaborator: boolean;
  permissions?: string[];
}

export interface ServerAccessResponse extends ServerAccess {
  target: ResourceTarget;
}

export function hasServerAction(access: ServerAccess | undefined, action: string, legacyFallback = false): boolean {
  return access?.availableActions?.includes(action) ?? legacyFallback;
}

export function serverLink(target: ResourceTarget) {
  return {
    to: "/servers/$name" as const,
    params: { name: target.name },
    search: { cluster: target.cluster, ns: target.namespace, ...(target.uid ? { uid: target.uid } : {}) },
  };
}

// A write may succeed after the caller loses permission to read the result.
// Only open the returned UID at the submitted placement. A clone must have
// an identity distinct from the source.
export function createdServerLink(
  scope: ResourceScope & { uid?: string },
  name: string,
  created?: { metadata: ObjectMeta },
) {
  const meta = created?.metadata;
  const uid = meta?.uid;
  if (!scope.cluster || !scope.namespace || meta?.namespace !== scope.namespace || meta.name !== name ||
      typeof uid !== "string" || !uid || uid.trim() !== uid || uid === scope.uid) {
    return { to: "/servers" as const };
  }
  return serverLink({ cluster: scope.cluster, namespace: scope.namespace, name, uid });
}

export function resourceKey(target: ResourceTarget, ...parts: readonly unknown[]) {
  const kind = parts[0];
  if (kind === "server") return ["resource", target.cluster, target.namespace ?? "", target.name, "", "server"] as const;
  if (["servers", "backups", "schedules", "restores", "backup-destinations"].includes(String(kind))) {
    return ["resource", target.cluster, target.namespace ?? "", "collection", kind] as const;
  }
  return ["resource", target.cluster, target.namespace ?? "", target.name, target.uid ?? "", ...parts] as const;
}

interface ResourceContextValue {
  target: ResourceTarget;
  access?: ServerAccess;
  client: ResourceClient;
}

const ResourceContext = createContext<ResourceContextValue | null>(null);

export function ResourceTargetProvider({ target, access, children }: {
  target: ResourceTarget;
  access?: ServerAccess;
  children: ReactNode;
}) {
  const { cluster, namespace, name, uid } = target;
  // A permission poll changes the context without restarting unrelated reads,
  // sockets or saves. Only a change of target needs a new request client.
  const captured = useMemo(() => Object.freeze({ cluster, namespace, name, uid }), [cluster, namespace, name, uid]);
  const client = useMemo(() => endpoints.createResourceClient(captured), [captured]);
  const value = useMemo(() => ({ target: captured, access, client }), [captured, access, client]);
  return <ResourceContext.Provider value={value}>{children}</ResourceContext.Provider>;
}

export function useResourceTarget(fallback: { name: string; namespace?: string }, explicit?: ResourceTarget): ResourceTarget {
  const context = useContext(ResourceContext);
  const cluster = explicit?.cluster ?? context?.target.cluster ?? "local";
  const namespace = explicit?.namespace ?? fallback.namespace ?? context?.target.namespace;
  const name = explicit?.name ?? fallback.name;
  const parent = context?.target;
  const uid = explicit?.uid ?? (parent && name === parent.name && namespace === parent.namespace && cluster === parent.cluster ? parent.uid : undefined);
  return useMemo(() => Object.freeze({ cluster, namespace, name, uid }), [cluster, namespace, name, uid]);
}

export function useResourceClient(explicit?: ResourceScope & Partial<ResourceTarget>): ResourceClient {
  const context = useContext(ResourceContext);
  const cluster = explicit?.cluster;
  const namespace = explicit?.namespace;
  const name = explicit?.name;
  const uid = explicit?.uid;
  const client = context?.client;
  return useMemo(
    () => cluster !== undefined ? endpoints.createResourceClient({ cluster, namespace, name, uid }) : client ?? endpoints.createResourceClient({ cluster: "local" }),
    [cluster, namespace, name, uid, client],
  );
}

export function useResourceAccess(explicit?: ServerAccess): ServerAccess | undefined {
  const context = useContext(ResourceContext);
  return explicit ?? context?.access;
}

export function useResourcePermissions(explicit?: readonly string[]): readonly string[] {
  const context = useContext(ResourceContext);
  return explicit ?? context?.access?.permissions ?? [];
}
export function resourceCan(permissions: readonly string[], permission: string): boolean {
  return permissions.includes("*") || permissions.includes(permission);
}
