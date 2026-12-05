import { api } from "@/lib/api";
import type { Change } from "@/components/access/ServerMembers";

export interface Selector {
  field?: string;
  path?: string;
  mode?: string;
  actionId?: string;
  template?: string;
  definition?: string;
}
export interface Grant {
  action: string;
  selectors?: Selector[];
  templatePermission?: { template: string; id: string; definition: string };
}
export interface ServerAction {
  id: string;
  fields?: string[];
  selectorKind?: "field" | "path" | "action";
  required?: string[];
  check?: string;
  viewField?: string;
}
export interface ServerRole {
  id: string;
  name: string;
  grants: Grant[];
  revision: number;
  retired: boolean;
  templateIdentity?: string;
}
export interface RoleReference {
  userId?: number;
  scopeRole?: string;
  cluster?: string;
  namespace?: string;
  server?: string;
  registrationUid?: string;
  namespaceUid?: string;
  serverUid?: string;
}
export interface RoleCoverageCount {state:"exact"|"partial"|"unknown"; count?:number}
export interface RoleImpact {
  directAssignments?: number;
  coveredServers?: RoleCoverageCount;
  coveredAssignees?: RoleCoverageCount;
  before: ServerRole | null;
  after: ServerRole | null;
  references: RoleReference[] | null;
  targets: { cluster: string; namespace: string; server: string; uid: string; userId: number; decisions: Change[] }[];
  future: boolean;
  partial: boolean;
}
export type RoleOperation = "create" | "edit" | "retire" | "delete";
export interface RoleChange {
  operation: RoleOperation;
  name?: string;
  grants?: Grant[];
}
export const roleLibraryKey = ["access", "server-roles"] as const;
export const permanentRoles = new Set([
  "viewer",
  "power-user",
  "operator",
  "administrator",
]);
export const serverRoles = {
  list: () =>
    api<{ roles: ServerRole[]; actions: ServerAction[]; templateGrants?: Grant[]; roleTemplateGrants?: Record<string, Grant[]> }>("/access/roles", {
      cluster: "local",
    }),
  preview: (id: string, body: RoleChange) =>
    api<{ impact: RoleImpact; preview: string }>(
      `/access/roles/${encodeURIComponent(id)}/preview`,
      { method: "POST", body, cluster: "local" },
    ),
  save: (id: string, body: RoleChange, preview: string) =>
    api(`/access/roles/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: { ...body, preview },
      cluster: "local",
    }),
};

export function grantKey(g: Grant): string {
  const ref = g.templatePermission;
  return JSON.stringify([g.action, ref?.template, ref?.id, ref?.definition]);
}

export function expandGrantSelectors(grants: Grant[]): Grant[] {
  return grants.flatMap(grant => grant.selectors?.length
    ? grant.selectors.map(selector => ({ ...grant, selectors: [selector] }))
    : [grant]);
}

export function describeGrant(grant: Grant): string {
  const selections = (grant.selectors ?? []).map((s) =>
    [s.template, s.definition, s.field ?? s.actionId ?? s.path, s.mode]
      .filter(Boolean)
      .join(" / "),
  );
  if (grant.templatePermission)
    selections.unshift(
      [grant.templatePermission.template, grant.templatePermission.id, grant.templatePermission.definition].join(" / "),
    );
  return [grant.action, ...selections].join(" · ");
}
