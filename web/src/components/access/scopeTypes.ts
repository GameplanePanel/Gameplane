import type { PermissionGroup } from "@/types";
import type { Grant, PolicyTarget } from "@/lib/serverAccess";
import type { Change } from "./DecisionChanges";
import type { IssuanceEffect } from "./CredentialImpact";
import type { ScopeCounts } from "./ScopeCoverageTotals";
import { ASSIGNED_SERVERS_ONLY } from "@/lib/panelRole";

export interface Scope {
  cluster: string;
  namespace: string;
  registrationUid: string;
  namespaceUid?: string;
}
export type ReviewScope = Pick<Scope, "registrationUid" | "namespaceUid">;
export interface InheritedServerRole {
  id: string;
  name?: string;
  retired?: boolean;
  revision?: number;
  templateIdentity?: string;
  templateName?: string;
}
export interface ScopeRole {
  name: string;
  assignable?: boolean;
  editable?: boolean;
  deletable?: boolean;
  description?: string;
  scope?: Scope;
  selections?: Record<string, string[]>;
  permissions: string[];
  serverRoles: (InheritedServerRole & {grants?: Grant[]})[];
}
export interface Binding extends Scope {
  userId: number;
  username: string;
  roleName: string;
  active?: boolean;
  revocable?: boolean;
  rebindable?: boolean;
}
export interface BindingOperation {
  operation: "assign" | "revoke";
  binding?: Binding;
  rebind?: boolean;
}
export interface ScopeOptions {
  groups?: PermissionGroup[];
  unavailableSelections?: string[];
  selections?: Record<
    string,
    { id: string; name: string; namespace?: string }[]
  >;
  permissions: string[];
  serverRoles: InheritedServerRole[];
}
export interface ScopeCoverage {
  counts?: ScopeCounts;
  credentials?: IssuanceEffect[];
  coverage?: {
    cluster: string;
    namespace: string;
    server: string;
    uid: string;
    beforeRoleIds: string[];
    afterRoleIds: string[];
    visibility?: {userId:number; change:Change}[];
  }[];
  targets?: PolicyTarget[];
  partial?: boolean;
  future?: boolean;
}
export interface RoleImpact extends ScopeCoverage {
  actorId?: number;
  before?: ScopeRole;
  after?: ScopeRole;
  scope: Scope;
  assignments: number;
  assignees?: {userId: number; scope: Scope}[];
  preview: string;
}
export interface BindingImpact extends ScopeCoverage {
  actorId?: number;
  subjectId: number;
  reviewId?: string;
  add?: ScopeRole;
  remove?: ScopeRole;
  scope: Scope;
  priorScope?: Scope;
  preview: string;
}
export type Operation = "create" | "edit" | "delete";
export const scopeRefreshInterval = 10_000;
export const inheritedSources = ["builtin", "custom", "template"] as const;
export interface EditorProps {
  cluster: string;
  namespace: string;
  onCancel: () => void;
  onSave: () => Promise<void>;
}

export function verifiedScope(scope: Scope | undefined, cluster: string, namespace: string) {
  return !!scope && !!cluster && cluster !== "*" && scope.cluster === cluster && !!namespace &&
    scope.namespace === namespace && !!scope.registrationUid && (namespace === "*" ? !scope.namespaceUid : !!scope.namespaceUid);
}

export function sameIdentity(a: ReviewScope, b: ReviewScope) {
  return a.registrationUid === b.registrationUid && (a.namespaceUid ?? "") === (b.namespaceUid ?? "");
}

export function assignableRole(role: ScopeRole) {
  return role.assignable === true && role.name !== ASSIGNED_SERVERS_ONLY && !role.serverRoles?.some(r => r.retired);
}

/** When editing one existing binding, a same-name refreshed row must
 * still represent the same assignment and current workload generation. */
export function sameBinding(row: Binding, selected: Binding) {
  return row.userId === selected.userId && row.roleName === selected.roleName &&
    row.cluster === selected.cluster && row.namespace === selected.namespace &&
    row.active === selected.active && sameIdentity(row, selected);
}

/** The account list and preview can observe different policy revisions. */
export function sameAssignees(impact: RoleImpact, rows: Binding[]) {
  const reviewed = impact.assignees ?? [];
  if (impact.assignments !== rows.length || reviewed.length !== rows.length) return false;
  const key = (userId: number, scope: Scope) => JSON.stringify([
    userId, scope.cluster, scope.namespace, scope.registrationUid, scope.namespaceUid ?? "",
  ]);
  const pending = new Set(rows.map(row => key(row.userId, row)));
  return reviewed.every(({userId, scope}) => Number.isSafeInteger(userId) && userId > 0 &&
    verifiedScope(scope, scope.cluster, scope.namespace) && pending.delete(key(userId, scope)));
}

export function currentDefinition(role: ScopeRole | undefined) {
  return role && [role.scope, role.name, role.description ?? "", role.permissions, role.selections ?? {}, role.serverRoles];
}

export function definitionChoices(permissions: string[], ids: string[], selections?: Record<string, string[]>) {
  // The API returns ordered sets, while an author can select in any order.
  return JSON.stringify([
    [...permissions].sort(), [...ids].sort(),
    Object.keys(selections ?? {}).sort().map(key => [key, [...(selections?.[key] ?? [])].sort()]),
  ]);
}
