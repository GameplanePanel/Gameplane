import type { Grant, Selector, ServerAction } from "@/lib/serverAccess";

const qualifiedFields = new Set([
  "metrics.view", "settings.game.view", "settings.game.edit", "settings.environment.view", "settings.environment.edit",
]);
export const canonicalActionName = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

// Match the selector shapes in gp-module/pkg/serveraccess/selectors.go. A
// valid shape alone is never evidence of authority over a target.
function validSelector(action:ServerAction, selection:Selector) {
  const {field,path,actionId,mode,template,definition}=selection;
  if (!!template !== !!definition) return false;
  switch(action.selectorKind) {
    case "action":
      return !!template && !!actionId && canonicalActionName.test(actionId) && !path && !field && !mode;
    case "field":
      return !!field && !path && !mode && !actionId && !/[\p{Cc}\p{Cs}]/u.test(field) &&
        ![...field].some(char=>"*?[]/\\".includes(char)) &&
        (qualifiedFields.has(action.id) ? !!template : !action.fields || action.fields.includes(field));
    case "path":
      if (!path || field || actionId || (mode!=="exact" && mode!=="subtree")) return false;
      if (path===".") return mode==="subtree";
      return !/[\p{Cc}\p{Cs}]/u.test(path) && !/%(25)*2f/i.test(path) &&
        path.split("/").every(part=>part && !/^(\.|%(25)*2e){1,2}$/i.test(part));
    default:
      return false;
  }
}

// Blocks store selectors, not permission references. An empty selector list
// would block every command, so a shortcut must identify exactly one.
export function publishedCommand(grant: Grant) {
  const ref = grant.templatePermission;
  const selector = grant.selectors?.length === 1 ? grant.selectors[0] : undefined;
  if (grant.action !== "actions.run" || !ref?.id || !selector?.actionId ||
      selector.template !== ref.template || selector.definition !== ref.definition ||
      !validSelector({id:grant.action, selectorKind:"action"},selector) ||
      (ref.id.startsWith("quick:") && ref.id !== "quick:" + selector.actionId)) return;
  return selector;
}

export function validSelectors(action:ServerAction, selectors: Selector[] = []) {
  const seen=new Set<string>();
  return selectors.every(selector=>{
    const {field, path, mode, actionId, template, definition}=selector;
    const identity=JSON.stringify([field, path, mode, actionId, template, definition]);
    if (seen.has(identity) || !validSelector(action, selector)) return false;
    seen.add(identity);
    return true;
  });
}
