import { defineMessages } from "react-intl";
import type { GameServer, GameTemplate } from "@/types";
import { hasServerAction, type ServerAccess } from "@/lib/resourceTarget";

const SECTION_LABELS = defineMessages({
  general: { id: "web.routes.tabs.settings.section_general", defaultMessage: "General", description: "Settings: name of the General section in the settings tab list" },
  version: { id: "web.routes.tabs.settings.section_version", defaultMessage: "Version", description: "Settings: name of the Version section in the settings tab list" },
  config: { id: "web.routes.tabs.settings.section_game_configuration", defaultMessage: "Game Configuration", description: "Settings: name of the Game configuration section in the settings tab list" },
  resources: { id: "web.routes.tabs.settings.section_resources", defaultMessage: "Resources", description: "Settings: name of the Resources section in the settings tab list" },
  networking: { id: "web.routes.tabs.settings.section_networking", defaultMessage: "Networking", description: "Settings: name of the Networking section in the settings tab list" },
  env: { id: "web.routes.tabs.settings.section_environment", defaultMessage: "Environment", description: "Settings: name of the Environment section in the settings tab list" },
  lifecycle: { id: "web.routes.tabs.settings.section_lifecycle", defaultMessage: "Lifecycle", description: "Settings: name of the Lifecycle section in the settings tab list" },
  backups: { id: "web.routes.tabs.settings.section_scheduled_backups", defaultMessage: "Scheduled Backups", description: "Settings: name of the Scheduled backups section in the settings tab list" },
  capture: { id: "web.routes.tabs.settings.section_network_capture", defaultMessage: "Network Capture", description: "Settings: name of the Network capture section in the settings tab list" },
  placement: { id: "web.routes.tabs.settings.section_placement", defaultMessage: "Placement", description: "Settings: name of the Placement section in the settings tab list" },
  security: { id: "web.routes.tabs.settings.section_security", defaultMessage: "Security", description: "Settings: name of the Security section in the settings tab list" },
  sharelinks: { id: "web.routes.tabs.settings.section_share_links", defaultMessage: "Share Links", description: "Settings: name of the Share links section in the settings tab list" },
  danger: { id: "web.routes.tabs.settings.section_danger_zone", defaultMessage: "Danger Zone", description: "Settings: name of the Danger zone section in the settings tab list" },
});

export type SectionKey = keyof typeof SECTION_LABELS;
const SECTIONS = (Object.keys(SECTION_LABELS) as SectionKey[]).map(key => ({ key, label: SECTION_LABELS[key] }));

export const sectionActions: Partial<Record<SectionKey, string>> = { version: "version", config: "game", env: "environment" };

export function visibleSections(access: ServerAccess, full?: { draft: GameServer; template?: GameTemplate; raw: boolean; projectedVersion?: boolean }) {
  return SECTIONS.filter(({key}) => {
    switch (key) {
      case "danger": return access.canDelete;
      case "sharelinks": return access.isOwner;
      case "backups": return hasServerAction(access, "schedules.view");
      case "capture": return access.capture?.read === true;
    }
    const typed = hasServerAction(access, "settings." + (sectionActions[key] ?? key) + ".view");
    if (!full) return typed;
    const { draft, template, raw } = full;
    if (key === "version") return typed && (full.projectedVersion || !!template?.spec.versions?.length || !!template?.spec.customVersion);
    if (key === "config") return raw ? !!template?.spec.configSchema?.length ||
      Object.keys(draft.spec.config ?? {}).length > 0 : !!template && typed;
    if (key === "env") return raw || (!!template && typed);
    return true;
  });
}
