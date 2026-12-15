import { grantOptionKey, type PolicyTarget, type Selector } from "@/lib/serverAccess";

export interface Rule {
  id: string;
  cluster: string;
  namespace: string;
  server?: string;
  serverUid?: string;
  registrationUid?: string;
  namespaceUid?: string;
  subjectUser?: number;
  subjectRole?: string;
  action: string;
  selectors?: Selector[];
}
export interface BlockRow extends Rule {editable?: boolean; rebindable?: boolean}
export type BlockOperation = "create" | "edit" | "remove" | "rebind";
export interface BlockReview {
  preview: string;
  impact: {before?: Rule; after?: Rule; partial: boolean; future: boolean; targets: PolicyTarget[]};
}

function scopeIdentity(rule: Rule) {
  return JSON.stringify([rule.registrationUid,rule.namespaceUid,rule.serverUid]);
}

export function sameBlock(left?: Rule, right?: Rule, checkIdentity=true) {
  if (!left || !right) return !left && !right;
  return left.id === right.id && left.cluster === right.cluster && left.namespace === right.namespace &&
    left.server === right.server && left.subjectRole === right.subjectRole && left.subjectUser === right.subjectUser &&
    grantOptionKey(left) === grantOptionKey(right) && (!checkIdentity || scopeIdentity(left) === scopeIdentity(right));
}

export function matchesBlock(review:BlockReview, operation:BlockOperation, before?:Rule, proposed?:Rule, uid?:string) {
  const impact=review?.impact;
  if (typeof review?.preview !== "string" || !review.preview.trim() || !Array.isArray(impact?.targets) ||
      !sameBlock(before,impact.before) || !sameBlock(proposed,impact.after,false) ||
      impact.future !== !(before ?? proposed)?.server || typeof impact.partial !== "boolean") return false;
  if (operation === "remove") return !!before && !impact.after;
  const next=impact.after;
  if (!next?.registrationUid || !next.namespaceUid ||
      (next.server ? !uid || next.serverUid !== uid : !!next.serverUid)) return false;
  if (operation === "create") return !before;
  return !!before && (operation === "edit") === (scopeIdentity(before) === scopeIdentity(next));
}
