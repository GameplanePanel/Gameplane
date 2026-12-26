import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { hashKey, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { sessionChanged } from "@/lib/browserSession";

// The issuer must be keyed by its account and resource. Only its mounted
// dialog may retain a secret. The query holds public metadata only.
export function useConfirmedDisclosure<List, Issued>(
  queryKey: QueryKey,
  list: List | undefined,
  active: (rows: List, issued: Issued) => boolean,
) {
  const client = useQueryClient();
  const key = hashKey(queryKey);
  const changed = sessionChanged();
  const [scope, setScope] = useState({ client, key, changed });
  const [created, setCreated] = useState<Issued | null>(null);
  const [unconfirmed, setUnconfirmed] = useState(false);
  if (scope.client !== client || scope.key !== key || scope.changed !== changed) {
    setScope({ client, key, changed });
    setCreated(null);
    setUnconfirmed(false);
  }

  const mounted = useRef<typeof scope | null>(null);
  const held = useRef<Issued | null>(null);
  const current = () => mounted.current === scope && !scope.changed && !sessionChanged();
  const dismiss = useCallback(() => {
    held.current = null;
    setCreated(null);
  }, []);

  useLayoutEffect(() => {
    mounted.current = scope;
    return () => {
      mounted.current = null;
      held.current = null;
    };
  }, [scope]);

  // React can see only the restored list when two cache updates are batched.
  // Observe each result and disarm even a still-mounted Copy handler immediately.
  useLayoutEffect(() => scope.client.getQueryCache().subscribe(({ type, query }) => {
    if (query.queryHash !== scope.key || (type !== "updated" && type !== "removed")) return;
    const value = held.current;
    if (!value) return;
    const { status, data } = query.state;
    if (type === "removed" || sessionChanged() || status !== "success" ||
      data === undefined || !active(data as List, value)) dismiss();
  }), [active, dismiss, scope]);

  function confirmed(value: Issued) {
    const latest = client.getQueryState<List>(queryKey);
    return !!value && latest?.status === "success" && !latest.isInvalidated &&
      latest.data !== undefined && active(latest.data, value);
  }

  async function confirm(value: Issued) {
    if (!current()) return;
    // Require a new result from the original list. An earlier GET or a
    // replacement cache entry under the same key cannot confirm issuance.
    const filters = { queryKey, exact: true };
    const cache = client.getQueryCache();
    const source = cache.find(filters);
    await client.cancelQueries(filters);
    if (!current()) return;
    const before = source?.state.dataUpdateCount ?? 0;
    if (source && cache.find(filters) === source) await client.invalidateQueries(filters);
    if (!current()) return;
    const approved = !!source && cache.find(filters) === source &&
      source.state.dataUpdateCount > before && confirmed(value);
    held.current = approved ? value : null;
    setUnconfirmed(!approved);
    setCreated(held.current);
  }

  const visible = created && list !== undefined && active(list, created) && !changed ? created : null;
  function canCopy() {
    // A stale handler cannot copy its value or dismiss a newer disclosure.
    if (!visible || held.current !== visible) return false;
    if (current() && confirmed(visible)) return true;
    dismiss();
    return false;
  }
  return { confirm, visible, unconfirmed, dismiss, canCopy };
}
