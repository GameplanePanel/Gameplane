import { useLayoutEffect, useRef, useState } from "react";
import { useQueryClient, type QueryKey } from "@tanstack/react-query";
import { sessionChanged } from "@/lib/browserSession";

// The issuer must be keyed by its account and resource. Only its mounted
// dialog may retain a secret. The query holds public metadata only.
export function useConfirmedDisclosure<List, Issued>(
  queryKey: QueryKey,
  list: List | undefined,
  active: (rows: List, issued: Issued) => boolean,
) {
  const client = useQueryClient();
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const [created, setCreated] = useState<Issued | null>(null);
  const [unconfirmed, setUnconfirmed] = useState(false);
  const current = () => mounted.current && !sessionChanged();

  function confirmed(value: Issued) {
    const latest = client.getQueryState<List>(queryKey);
    return !!value && latest?.status === "success" && !latest.isInvalidated &&
      latest.data !== undefined && active(latest.data, value);
  }

  async function confirm(value: Issued) {
    if (!current()) return;
    // A GET started before creation cannot confirm the new identity.
    await client.cancelQueries({ queryKey, exact: true });
    if (!current()) return;
    await client.invalidateQueries({ queryKey, exact: true });
    if (!current()) return;
    const approved = confirmed(value);
    setUnconfirmed(!approved);
    setCreated(approved ? value : null);
  }

  // Never redisplay an old value if access returns after a denied refresh.
  const [previousList, setPreviousList] = useState(list);
  if (previousList !== list) {
    setPreviousList(list);
    if (created && (list === undefined || !active(list, created))) setCreated(null);
  }
  const visible = created && list !== undefined && active(list, created) && !sessionChanged() ? created : null;
  const dismiss = () => setCreated(null);
  function canCopy() {
    // Query events can precede the next render, and another tab can sign in.
    if (current() && visible && confirmed(visible)) return true;
    dismiss();
    return false;
  }
  return { confirm, visible, unconfirmed, dismiss, canCopy };
}
