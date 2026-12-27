import type { Role } from "@/types";
import type { IssuanceEffect } from "./CredentialImpact";

type Grants = Pick<Role,"permissions"|"selections">;
export interface IssuanceReview {credentials: IssuanceEffect[]; preview:string}

const registrations = "cluster:registrations:read";
const serviceView = "sftp:tokens:read";
const serviceIssue = "sftp:tokens:issue";
const join = "cluster:joinNode";
const certificate = "cluster:issueKubeconfig";
const manage = "cluster:manage";

function sameChoices(left: string[] = [], right: string[] = []) {
  return Array.isArray(left) && Array.isArray(right) &&
    JSON.stringify([...left].sort()) === JSON.stringify([...right].sort());
}

// A view alone can activate an issuer granted by another role. Review it
// even when there is currently no registration that uses the permission.
export function issuanceChanged(before: Grants | null, after: Grants) {
  return [manage,join,certificate,registrations,serviceIssue,serviceView].some(key =>
    !!before?.permissions.includes(key) !== after.permissions.includes(key) ||
    !sameChoices(before?.selections?.[key],after.selections?.[key]));
}

function matches(grants: Grants | null, effect: IssuanceEffect, phase: "before"|"after") {
  const row = effect[phase];
  const broad = !!grants?.permissions.includes(manage);
  const uid = effect.scope.registrationUid;
  const selected = (key: string) => {
    if (!uid) return broad && effect.duty === serviceIssue;
    if (broad) return true;
    if (!grants?.permissions.includes(key)) return false;
    return effect.duty === serviceIssue || !!grants.selections?.[key]?.some(id => id === uid || id === "collection");
  };
  return row && !!row.broad === broad &&
    row.selected === selected(effect.duty) && row.view === selected(effect.viewDuty) &&
    sameChoices(row.selections,grants?.selections?.[effect.duty]) &&
    sameChoices(row.viewSelections,grants?.selections?.[effect.viewDuty]);
}

// The two local issuers and the local service must describe the same
// registration. A shared role may add one service row per other cluster.
export function matchesIssuance(review: IssuanceReview, before: Grants | null, after: Grants) {
  if (typeof review?.preview !== "string" || !review.preview.trim() || !Array.isArray(review.credentials)) return false;
  const rows = review.credentials;
  const local = rows.find(row => row?.duty === join)?.scope;
  if (!local?.cluster) return false;
  const seen = new Set<string>();
  for (const row of rows) {
    const {duty, viewDuty, scope} = row ?? {};
    if (!scope?.cluster || typeof scope.registrationUid !== "string" || (scope.namespace && scope.namespace !== "*")) return false;
    const localScope = scope.cluster === local.cluster && scope.registrationUid === local.registrationUid;
    if (duty === serviceIssue) {
      if (viewDuty !== serviceView || (!localScope && !scope.registrationUid)) return false;
    } else {
      if (!localScope || (duty !== join && duty !== certificate) || viewDuty !== registrations ||
          !row.lifetimeHours || row.lifetimeHours <= 0) return false;
    }
    const id = JSON.stringify([scope.cluster,scope.registrationUid,duty]);
    if (seen.has(id) || !matches(before,row,"before") || !matches(after,row,"after")) return false;
    seen.add(id);
  }
  return [join,certificate,serviceIssue].every(duty => seen.has(JSON.stringify([local.cluster,local.registrationUid,duty])));
}
