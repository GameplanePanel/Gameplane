// How a row of the Add-ons section looks (spec 058): a run, when there is one,
// speaks before the state of the add-on.
import type { MessageDescriptor } from "react-intl";
import type { AddonEntry } from "@/types";
import { addonBadge, addonManager, addonRunMessages as R, addonRunText, type AddonBadge } from "./messages";

export const ADDONS_KEY = ["addons"];

/** The badge and the line under the name of an add-on. */
export function badgeOf(entry: AddonEntry): AddonBadge {
  const { run } = entry;
  if (run?.state === "running") {
    return { label: addonRunText[run.action].badge, color: "warning", text: addonRunText[run.action].running, textClass: "text-muted" };
  }
  if (run) return { label: addonRunText[run.action].failedBadge, color: "danger", text: R.failed, textClass: "text-danger-soft-foreground" };
  const badge = addonBadge[entry.state];
  if (entry.state !== "behind") return badge;
  if (entry.manager) return { ...badge, text: R.behindManaged };
  return entry.action === "upgrade" ? { ...badge, text: R.behindHere } : badge;
}

/** Who to ask for a change of an add-on that Helm does not manage. */
export function managedBy(entry: AddonEntry): MessageDescriptor | undefined {
  return entry.manager && entry.state === "behind" ? addonManager[entry.manager] : undefined;
}

/** The Helm command, unless a run or another tool would be in its way. */
export function commandOf(entry: AddonEntry): string | undefined {
  if (entry.manager || entry.run?.state === "running") return undefined;
  return entry.installCommand ?? entry.upgradeCommand;
}

/** "20 seconds ago"; a clock that is behind the cluster reads as now. */
export function startedAgo(startedAt: string, now: number): [number, "second" | "minute"] {
  const seconds = Math.max(0, Math.floor((now - Date.parse(startedAt)) / 1000)) || 0;
  // "0 - x" and not "-x": a run that has just started is 0, never -0.
  return seconds < 60 ? [0 - seconds, "second"] : [0 - Math.floor(seconds / 60), "minute"];
}
