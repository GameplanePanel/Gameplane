import type { GameServer, GameTemplate } from "@/types";
import { resolveGameVersion } from "@/lib/capabilities";
import { compareVersions, customVersionId, parseVersion } from "@/lib/customVersion";

// Why switching a server's version can damage its world:
//   older   - the new game version is older than the current one
//   loader  - the mod loader changes, including to or from none
//   unknown - the two versions cannot be put in order
export type VersionRisk = "older" | "loader" | "unknown";

export type VersionOptions = Pick<GameTemplate["spec"], "versions" | "customVersion">;
export type VersionSelection = Pick<GameServer["spec"], "version" | "customVersion">;

interface Selection {
  key: string;
  // Undefined when the template does not have the selected entry.
  loader?: string;
  gameVersion?: string;
}

// A custom selection is read as typed, so one the template's rule no longer
// accepts can still be compared.
function selectionOf(options: VersionOptions | undefined, selected: VersionSelection): Selection {
  const custom = selected.customVersion;
  if (custom) {
    const version = custom.version.trim();
    return { key: `custom:${customVersionId({ version, loader: custom.loader })}`, loader: custom.loader, gameVersion: version };
  }
  const entry = resolveGameVersion(options, selected);
  if (!entry) return { key: `missing:${selected.version ?? ""}` };
  return { key: `catalog:${entry.id}`, loader: entry.loader ?? "", gameVersion: entry.gameVersion };
}

// compareGameVersions returns undefined when the order is not known. That
// includes two cases compareVersions gives an order for image ranges only: a
// weekly snapshot against a release, and versions that differ in nothing but a
// suffix (1.21-pre1 and 1.21).
function compareGameVersions(a: string | undefined, b: string | undefined): number | undefined {
  if (!a || !b) return undefined;
  if (a === b) return 0;
  const from = parseVersion(a);
  const to = parseVersion(b);
  if (!from || !to || from.weekly !== to.weekly) return undefined;
  const order = compareVersions(from, to);
  return order === 0 && (a.includes("-") || b.includes("-")) ? undefined : order;
}

// versionChangeRisks lists why saving `after` over `before` can damage the
// world; empty when the version stays the same or only gets newer on the same
// loader. spec.image is left out: the version still sets the loader and the
// game's version variables while an image override is active, and an override's
// own game version is not known.
export function versionChangeRisks(
  options: VersionOptions | undefined,
  before: VersionSelection,
  after: VersionSelection,
): VersionRisk[] {
  const from = selectionOf(options, before);
  const to = selectionOf(options, after);
  if (from.key === to.key) return [];
  if (from.loader === undefined || to.loader === undefined) return ["unknown"];
  const risks: VersionRisk[] = [];
  const order = compareGameVersions(from.gameVersion, to.gameVersion);
  if (order !== undefined && order > 0) risks.push("older");
  if (from.loader !== to.loader) risks.push("loader");
  if (order === undefined) risks.push("unknown");
  return risks;
}
