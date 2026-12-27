import type { IntlShape } from "react-intl";
import { CONFIG_REDACTED_MARKER } from "@/lib/validation";

export function formatDuration(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  if (h) return `${h}h ${m}m`;
  if (m) return `${m}m ${sec}s`;
  return `${sec}s`;
}

export function captureFilter(filter: string | undefined, intl: IntlShape) {
  if (filter === CONFIG_REDACTED_MARKER) return intl.formatMessage({ id: "web.routes.tabs.settings.gameconfig.hidden", defaultMessage: "Hidden", description: "GameConfig: placeholder of a redacted config value input that is hidden from view" });
  return filter;
}
