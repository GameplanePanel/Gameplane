import type { PlayersResp } from "@/types";

export interface PlayerRow {
  /** Moderation identifier: the Steam ID for structured entries, the flat name otherwise. */
  id: string;
  /** What to render: display name, else the raw Steam ID (never blank). */
  label: string;
  faction?: string;
  /** False when label is a raw Steam ID fallback. */
  named: boolean;
  targets?: Record<string,string>;
}

export function playerRows(resp: PlayersResp | undefined, identities = true): PlayerRow[] {
  if (!resp) return [];
  if (resp.entries) {
    return resp.entries.flatMap((entry): PlayerRow[] => {
      const name = entry.displayName?.trim() || entry.name?.trim();
      const id = identities && entry.steamId ? entry.steamId : name;
      return id ? [{
        id, label:name || id, named:Boolean(name),
        faction:identities ? entry.faction || undefined : undefined,
        targets:entry.targets,
      }] : [];
    });
  }
  return (resp.players ?? []).map((p) => ({ id: p, label: p, named: true }));
}
