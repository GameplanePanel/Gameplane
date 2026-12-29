import { api } from "@/lib/api";
import type { Change } from "@/components/access/DecisionChanges";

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
  deletable?: boolean;
  name: string;
  grants: Grant[];
  revision: number;
  retired: boolean;
  templateIdentity?: string;
}
/** The name and grants a permanent role shipped with. */
export type DefaultServerRole = Pick<ServerRole, "id" | "name" | "grants">;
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
export interface PolicyTarget {
  cluster: string;
  namespace: string;
  server: string;
  uid: string;
  registrationUid?: string;
  namespaceUid?: string;
  userId: number;
  suspended?: boolean;
  pendingSetup?: boolean;
  decisions: Change[];
}
export function activeSubject(target: PolicyTarget) {
  return !target.suspended && !target.pendingSetup;
}
export function policyServerKey(target: PolicyTarget) {
  return JSON.stringify([target.registrationUid ?? target.cluster, target.namespaceUid ?? target.namespace, target.uid]);
}
export interface RoleImpact {
  directAssignments?: number;
  coveredServers?: RoleCoverageCount;
  coveredAssignees?: RoleCoverageCount;
  before: ServerRole | null;
  after: ServerRole | null;
  references: RoleReference[] | null;
  targets: PolicyTarget[];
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
    api<{ roles: ServerRole[]; actions: ServerAction[]; templateGrants?: Grant[]; roleTemplateGrants?: Record<string, Grant[]>; defaultRoles?: DefaultServerRole[] }>("/access/roles", {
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

/** A selectable grant includes the specific field, action or path definition. */
export function grantOptionKey(grant: Grant) {
  const selectors = (grant.selectors ?? []).map(s => [s.template, s.definition, s.field, s.path, s.mode, s.actionId]);
  return JSON.stringify([grantKey(grant), selectors]);
}

export function groupGrants(items: Grant[]) {
  const merged = new Map<string, Grant>();
  for (const grant of items) {
    const key = grantKey(grant);
    const prior = merged.get(key);
    if (!prior) merged.set(key, {...grant, selectors: grant.selectors && [...grant.selectors]});
    else if (grant.selectors) prior.selectors = [...(prior.selectors ?? []), ...grant.selectors];
  }
  return [...merged.values()];
}

/** Keep a review only while every selected option and role definition still matches. */
export function assignmentVersion(
  assignment: {roleIds: string[]; grants: Grant[]},
  options: {roles: {id: string; name: string; grants?: Grant[] | null}[]; grants: Grant[]},
  previous?: {roleIds?: string[]; grants?: Grant[]},
): string | undefined {
  const {roleIds, grants} = assignment;
  if (!!roleIds.length === !!grants.length || roleIds.length > 64 || groupGrants(grants).length > 256) return;
  if (new Set(roleIds).size !== roleIds.length) return;
  // Retired role IDs and narrower selectors can be retained on the same
  // person's assignment. They must not become choices for anyone else.
  const roles = roleIds.map(id => options.roles.find(role => role.id === id)
    ?? (previous?.roleIds?.includes(id) ? {id} : undefined));
  if (roles.some(role => !role)) return;
  const available = new Set(expandGrantSelectors(options.grants).map(grantOptionKey));
  const prior = new Set(expandGrantSelectors(previous?.grants ?? []).map(grantOptionKey));
  const selected = expandGrantSelectors(grants).map(grantOptionKey);
  if (selected.some(id => !available.has(id) && !prior.has(id)) || new Set(selected).size !== selected.length) return;
  return JSON.stringify([roles, selected.map(id => [id, available.has(id)])]);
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
