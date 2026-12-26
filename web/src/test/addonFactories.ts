// Factory of the add-ons tests (spec 058): the answer of GET /admin/addons,
// also used by the screenshot and demo data.
import type { AddonEntry, AddonList, AddonName } from "@/types";

const PANEL_VERSION = "0.8.0";

const NAMES: readonly AddonName[] = [
  "dns", "sftp", "mcp-server", "audit-syslog-bridge", "telemetry-receiver", "monitoring", "node-diagnostics",
];

export function helmCommand(verb: "install" | "upgrade", name: AddonName): string {
  const command = `helm ${verb} gameplane-${name} oci://ghcr.io/gameplanepanel/charts/gameplane-${name} --version ${PANEL_VERSION} -n gameplane-system`;
  return verb === "upgrade" ? `${command} --reuse-values` : command;
}

/** Every add-on in the API's order: those named in over are installed, the others are not. */
export function makeAddonList(over: Partial<Record<AddonName, Partial<AddonEntry>>> = {}): AddonList {
  return {
    panelVersion: PANEL_VERSION,
    addons: NAMES.map((name): AddonEntry => {
      const chart = `gameplane-${name}`;
      const changes = over[name];
      return changes
        ? { name, chart, installed: true, version: PANEL_VERSION, state: "ok", ...changes }
        : { name, chart, installed: false, version: "", state: "", installCommand: helmCommand("install", name) };
    }),
  };
}

/** The mix the design shows: two installed, one behind, the others missing. */
export function sampleAddons(): AddonList {
  return makeAddonList({
    dns: {},
    sftp: { version: "0.7.0", state: "behind", upgradeCommand: helmCommand("upgrade", "sftp") },
    monitoring: {},
  });
}
