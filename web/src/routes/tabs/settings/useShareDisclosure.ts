import type { QueryKey } from "@tanstack/react-query";
import { useConfirmedDisclosure } from "@/lib/useConfirmedDisclosure";
import type { ShareLink } from "@/types";

export function getLinkStatus(expiresAt: string | null, revokedAt?: string | null) {
  if (revokedAt != null) return "Revoked";
  return expiresAt === null || Date.parse(expiresAt) > Date.now() ? "Active" : "Expired";
}

function listed(links: ShareLink[], link: ShareLink) {
  const row = links?.find(({ id }) => !!id && id === link.id);
  return !!link.token && !!row && getLinkStatus(row.expiresAt, row.revokedAt) === "Active";
}

// Only the mounted owner's dialog may hold a plaintext link. Losing the
// owner or server, or a denied list refresh, unmounts this instance.
export function useShareDisclosure(queryKey: QueryKey, links: ShareLink[] | undefined) {
  return useConfirmedDisclosure(queryKey, links, listed);
}
