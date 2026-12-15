import type { ModMeta } from "@/types";
import { APIError } from "@/lib/api";
import { errorTextIntl } from "@/lib/errors";
import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";

export type Banner = { kind: "ok" | "err"; text: string };

// InstallBody is the proxied agent install request: plain URL installs,
// registry installs (meta records provenance in the agent's manifest), and
// in-place upgrades (replaces swaps out the old file).
export type InstallBody = { url: string; name?: string; replaces?: string; meta?: ModMeta };

export const INSTALL_MODE_LABELS = defineMessages({
  search: { id: "web.routes.tabs.mods.mode_browse_registry", defaultMessage: "Browse registry", description: "Mods: install panel tab that browses a mod registry" },
  url: { id: "web.routes.tabs.mods.mode_from_url", defaultMessage: "From URL", description: "Mods: install panel tab that installs a mod from a URL" },
  upload: { id: "web.routes.tabs.mods.mode_upload_file", defaultMessage: "Upload file", description: "Mods: install panel tab that uploads a mod file" },
});

// Curated Modrinth categories for the mod browser's filter chips.
const MOD_CATEGORY_LABELS = defineMessages({
  optimization: { id: "web.routes.tabs.mods.category_optimization", defaultMessage: "Performance", description: "Mods: category filter chip for performance mods" },
  utility: { id: "web.routes.tabs.mods.category_utility", defaultMessage: "Utility", description: "Mods: category filter chip for utility mods" },
  library: { id: "web.routes.tabs.mods.category_library", defaultMessage: "Library", description: "Mods: category filter chip for library mods" },
  worldgen: { id: "web.routes.tabs.mods.category_worldgen", defaultMessage: "Worldgen", description: "Mods: category filter chip for world generation mods" },
  adventure: { id: "web.routes.tabs.mods.category_adventure", defaultMessage: "Adventure", description: "Mods: category filter chip for adventure mods" },
  storage: { id: "web.routes.tabs.mods.category_storage", defaultMessage: "Storage", description: "Mods: category filter chip for storage mods" },
  technology: { id: "web.routes.tabs.mods.category_technology", defaultMessage: "Tech", description: "Mods: category filter chip for technology mods" },
  magic: { id: "web.routes.tabs.mods.category_magic", defaultMessage: "Magic", description: "Mods: category filter chip for magic mods" },
});

export const MOD_CATEGORIES: { value: string; label: MessageDescriptor }[] = [
  { value: "optimization", label: MOD_CATEGORY_LABELS.optimization },
  { value: "utility", label: MOD_CATEGORY_LABELS.utility },
  { value: "library", label: MOD_CATEGORY_LABELS.library },
  { value: "worldgen", label: MOD_CATEGORY_LABELS.worldgen },
  { value: "adventure", label: MOD_CATEGORY_LABELS.adventure },
  { value: "storage", label: MOD_CATEGORY_LABELS.storage },
  { value: "technology", label: MOD_CATEGORY_LABELS.technology },
  { value: "magic", label: MOD_CATEGORY_LABELS.magic },
];

export function errMsg(err: unknown, intl: IntlShape): string {
  if (err instanceof APIError) {
    try {
      const parsed = JSON.parse(err.body) as { error?: string };
      if (parsed.error) return parsed.error;
    } catch {
      // fall through
    }
    if (err.status === 403) return intl.formatMessage({ id: "web.routes.tabs.mods.error_not_permitted", defaultMessage: "Your role does not allow managing mods.", description: "Mods: error shown when the user's role cannot manage mods" });
    return err.body || intl.formatMessage({ id: "web.routes.tabs.mods.error_request_failed_status", defaultMessage: "request failed ({status})", description: "Mods: fallback error text for an API error with no body; {status} is the HTTP status code" }, { status: String(err.status) });
  }
  return errorTextIntl(intl, err, intl.formatMessage({ id: "web.routes.tabs.mods.error_request_failed", defaultMessage: "request failed", description: "Mods: fallback error text when the error has no message" }));
}
