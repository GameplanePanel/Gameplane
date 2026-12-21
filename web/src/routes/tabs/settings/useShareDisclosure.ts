import { useLayoutEffect, useRef, useState } from "react";
import { useQueryClient, type QueryKey } from "@tanstack/react-query";
import { sessionChanged } from "@/lib/browserSession";
import type { ShareLink } from "@/types";

export function getLinkStatus(expiresAt: string | null, revokedAt?: string | null) {
  if (revokedAt != null) return "Revoked";
  return expiresAt === null || Date.parse(expiresAt) > Date.now() ? "Active" : "Expired";
}

function listed(links: ShareLink[] | undefined, link: ShareLink) {
  const row = links?.find(({ id }) => !!id && id === link.id);
  return !!row && getLinkStatus(row.expiresAt, row.revokedAt) === "Active";
}

// Only the mounted owner's dialog may hold a plaintext link. Losing the
// owner or server, or a denied list refresh, unmounts this instance.
export function useShareDisclosure(queryKey: QueryKey, links: ShareLink[] | undefined) {
  const client = useQueryClient();
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const [created, setCreated] = useState<ShareLink | null>(null);
  const [unconfirmed, setUnconfirmed] = useState(false);
  const current = () => mounted.current && !sessionChanged();

  async function confirm(link: ShareLink) {
    if (!current()) return;
    // The very first list can still be pending when the POST completes.
    // A response started before creation cannot confirm this particular ID.
    await client.cancelQueries({ queryKey, exact: true });
    if (!current()) return;
    await client.invalidateQueries({ queryKey, exact: true });
    if (!current()) return;
    const latest = client.getQueryState<ShareLink[]>(queryKey);
    if (link?.token && latest?.status === "success" && !latest.isInvalidated && listed(latest.data, link)) {
      setUnconfirmed(false);
      setCreated(link);
    } else {
      setUnconfirmed(true);
    }
  }

  // A later list may revoke the link while its copy dialog is open.
  const [previousList, setPreviousList] = useState(links);
  if (previousList !== links) {
    setPreviousList(links);
    if (created && !listed(links, created)) setCreated(null);
  }
  const visible = created && listed(links, created) && !sessionChanged() ? created : null;
  return { confirm, visible, unconfirmed, dismiss: () => setCreated(null) };
}
