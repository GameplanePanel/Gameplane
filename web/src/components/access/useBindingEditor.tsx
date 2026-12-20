import { useState } from "react";
import { useQueries, useQueryClient } from "@tanstack/react-query";
import { Button } from "@heroui/react";
import { can } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { User } from "@/types";
import { canLookupAccounts } from "./AccessAccountField";
import { accessMessages as m } from "./accessMessages";
import { BindingForm } from "./BindingForm";
import { ScopeError } from "./EditorFooter";
import { pauseOnRefresh, scopeRolesQuery, type DraftPause } from "./scopeQueries";
import {
  assignableRole, sameBinding, verifiedScope,
  type Binding, type BindingOperation, type ReviewScope, type Scope, type ScopeRole,
} from "./scopeTypes";

type Location = Pick<Scope, "cluster" | "namespace">;
interface OpenScope extends Location {
  roles?: ScopeRole[];
  rolesPause?: DraftPause;
  initialUser?: number;
  reviewId?: string;
  reviewScope?: ReviewScope;
  onReviewClose?: () => void;
}
const locationKey = ({cluster, namespace}: Location) => JSON.stringify([cluster, namespace]);

function mayBind(actor: User | undefined, location: Location, action: "assign" | "revoke", userId?: number) {
  const {cluster, namespace} = location;
  return !!actor && (actor.id !== userId || can(actor, "*")) &&
    can(actor, "bindings:read", namespace, cluster) && can(actor, "scopeRoles:read", namespace, cluster) &&
    (can(actor, "bindings:" + action, namespace, cluster) || can(actor, "users:manage"));
}

function mayRemove(actor: User | undefined, row: Binding) {
  return verifiedScope(row, row.cluster, row.namespace) && mayBind(actor, row, "revoke", row.userId) &&
    (row.active === true ? row.revocable === true :
      row.active === false && row.rebindable === true && actor?.role === "admin" && can(actor, "*"));
}

/**
 * A whole-cluster list also contains namespace assignments. Load choices
 * once per distinct actionable scope so a change can never borrow options
 * from a parent scope or a different cluster on the same person's page.
 */
export function useBindingEditor(actor: User | undefined, bindings: Binding[] | undefined, open?: OpenScope, bindingsPause?: DraftPause) {
  const intl = useOptionalIntl();
  const queryClient = useQueryClient();
  const [choice, setChoice] = useState<BindingOperation | undefined>(
    open?.reviewId ? {operation: "assign"} : undefined,
  );
  const scopes = new Map<string, Location>();
  for (const row of bindings ?? []) {
    if (!mayRemove(actor, row) || (open && locationKey(open) === locationKey(row))) continue;
    scopes.set(locationKey(row), row);
  }
  const keys = Array.from(scopes.keys());
  const queries = useQueries({
    queries: Array.from(scopes.values(), ({cluster, namespace}) => scopeRolesQuery(cluster, namespace, actor?.id)),
  });
  const inventories = new Map<string, ScopeRole[] | undefined>();
  const pauses = new Map<string, DraftPause>();
  if (open) {
    inventories.set(locationKey(open), open.roles);
    if (open.rolesPause) pauses.set(locationKey(open), open.rolesPause);
  }
  keys.forEach((key, index) => {
    const query = queries[index];
    const pause = pauseOnRefresh(query);
    if (pause) pauses.set(key, pause);
    inventories.set(key, query.isError && !pause ? undefined : query.data);
  });

  function eligible(location: Location, userId?: number, rebind?: Binding) {
    const existing = bindings?.filter(row => row.userId === userId && locationKey(row) === locationKey(location));
    return inventories.get(locationKey(location))?.filter(role => assignableRole(role) &&
      !existing?.some(row => row.roleName === role.name && !(rebind && sameBinding(row, rebind)))) ?? [];
  }

  function actions(row: Binding) {
    if (bindingsPause || pauses.has(locationKey(row)) || !mayRemove(actor, row) || !inventories.get(locationKey(row))) return null;
    const rebind = row.active === false;
    const replace = mayBind(actor, row, "assign", row.userId) && eligible(row, row.userId, rebind ? row : undefined).length > 0;
    return <>
      {replace && <Button size="sm" variant="outline"
        onPress={() => setChoice({operation: "assign", binding: row, rebind: rebind || undefined})}>
        {intl.formatMessage(rebind ? m.rebind : m.changeRole)}
      </Button>}
      {!rebind && <Button size="sm" variant="ghost" onPress={() => setChoice({operation: "revoke", binding: row})}>
        {intl.formatMessage(m.remove)}
      </Button>}
    </>;
  }

  const original = choice?.binding;
  const current = original && bindings?.find(row => sameBinding(row, original));
  const location = current ?? open;
  const userId = current?.userId ?? open?.initialUser;
  const roles = location && inventories.get(locationKey(location));
  const choices = location ? eligible(location, userId, choice?.rebind ? current : undefined) : [];
  const lookup = canLookupAccounts(actor);
  const mayAssign = bindings && open && !bindingsPause && !open.rolesPause && mayBind(actor, open, "assign", open.initialUser) &&
    eligible(open, open.initialUser).length > 0;
  const allowed = !!choice && !!actor && !!bindings && !!location && !!roles &&
    (!choice.binding || (!!current && mayRemove(actor, current))) &&
    (choice.operation === "revoke" ? current?.active === true :
      mayBind(actor, location, "assign", userId) && choices.length > 0);
  if (choice && !allowed && !open?.reviewId) setChoice(undefined);

  const close = () => {
    setChoice(undefined);
    open?.onReviewClose?.();
  };
  const editor = allowed && <BindingForm
    key={JSON.stringify([actor.id, userId, choice.operation, lookup, current?.roleName, locationKey(location)])}
    cluster={location.cluster}
    namespace={location.namespace}
    actor={actor}
    pause={bindingsPause ?? pauses.get(locationKey(location))}
    userId={userId}
    username={current?.username || bindings.find(b => b.userId === userId)?.username}
    operation={choice.operation}
    binding={current}
    rebind={choice.rebind}
    existing={bindings}
    previousRole={current && roles.find(role => role.name === current.roleName)}
    canLookup={lookup}
    reviewId={open?.reviewId}
    reviewScope={open?.reviewScope}
    roles={choices}
    onCancel={close}
    onSave={async () => {
      await queryClient.invalidateQueries({queryKey: ["access"]});
      close();
    }}
  />;
  const errors = queries.map((query, index) => query.isError &&
    <ScopeError key={keys[index]} error={query.error} onRetry={() => void query.refetch()}/>);
  return {actions, editor, errors, assign: mayAssign ? () => setChoice({operation: "assign"}) : undefined};
}
