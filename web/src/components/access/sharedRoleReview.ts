import {
  grantOptionKey,
  type Grant, type RoleChange, type RoleImpact, type ServerAction, type ServerRole,
} from "@/lib/serverAccess";
import { validSelectors } from "./policySelectors";

function definition(role?: ServerRole | null) {
  return role ? JSON.stringify([
    role.id, role.name, role.revision, role.retired, role.templateIdentity,
    (role.grants ?? []).map(grantOptionKey),
  ]) : "";
}

export function sameDefinition(a?: ServerRole | null, b?: ServerRole | null) {
  return definition(a) === definition(b);
}

export function grantChoices(grants:Grant[], actions:ServerAction[], published:Grant[], previous?:Grant[]) {
  const prior = new Set(previous?.map(grantOptionKey));
  const current = new Set(published.map(grantOptionKey));
  const selected = [];
  for (const grant of grants) {
    if (grant.templatePermission) {
      // A withdrawn publication can remain dormant on an unrelated edit.
      const key = grantOptionKey(grant);
      if (!prior.has(key) && !current.has(key)) return;
      selected.push([key,current.has(key)]);
    } else {
      const action = actions.find(item => item.id === grant.action);
      if (!action || !validSelectors(action,grant.selectors)) return;
      selected.push(action);
    }
  }
  return selected;
}

export function matchesSharedReview(
  receipt:{preview:string;impact:RoleImpact}, id:string, before:ServerRole | undefined, change:RoleChange,
) {
  const impact=receipt?.impact;
  if (typeof receipt?.preview !== "string" || !receipt.preview.trim() ||
      !Array.isArray(impact?.targets) || !sameDefinition(impact.before,before)) return false;
  if (change.operation==="delete") return !impact.after && !impact.references?.length;
  return sameDefinition(impact.after,{
    id, revision:(before?.revision ?? 0)+1, retired:change.operation==="retire" || !!before?.retired,
    name:change.name ?? before?.name ?? "", grants:change.grants ?? before?.grants ?? [],
  });
}
