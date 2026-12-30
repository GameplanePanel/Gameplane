// English source strings for the Add-ons section of Admin settings (spec 058,
// T092). The English pack is generated from these (npm run i18n:extract).
import { defineMessages, type MessageDescriptor } from "react-intl";
import type { AddonName, AddonState } from "@/types";

// plain() widens each entry to a MessageDescriptor, so messages with
// placeholders format without a cast.
function plain<K extends string>(messages: Record<K, MessageDescriptor>): Record<K, MessageDescriptor> {
  return messages;
}

export const addonMessages = plain(defineMessages({
  title: { id: "web.components.addons.addon_list.title", defaultMessage: "Add-ons", description: "Admin settings: title of the card that lists the optional parts of Gameplane; keep it short" },
  description: { id: "web.components.addons.addon_list.description", defaultMessage: "Optional parts of Gameplane. Each one is a Helm chart of its own that you install next to the panel, in the same namespace.", description: "Admin settings: text under the Add-ons title (Helm chart and namespace are technical terms)" },
  footer: { id: "web.components.addons.addon_list.footer", defaultMessage: "Run the commands with Helm on a machine that can reach the cluster. This list updates by itself, up to two minutes after a change.", description: "Add-ons: note under the list saying where to run the shown commands and when the list changes" },
  loadFailed: { id: "web.components.addons.addon_list.load_failed", defaultMessage: "Could not load the add-ons.", description: "Add-ons: error shown with a retry button when the list cannot be loaded" },
  installed: { id: "web.components.addons.addon_list.installed", defaultMessage: "Installed", description: "Add-on badge: installed, at the version of the panel" },
  notInstalled: { id: "web.components.addons.addon_list.not_installed", defaultMessage: "Not installed", description: "Add-on badge: not installed on this cluster" },
  needsUpgrade: { id: "web.components.addons.addon_list.needs_upgrade", defaultMessage: "Needs upgrade", description: "Add-on badge: installed, but older than the panel" },
  newerThanPanel: { id: "web.components.addons.addon_list.newer_than_panel", defaultMessage: "Newer than panel", description: "Add-on badge: installed, but newer than the panel" },
  unreadable: { id: "web.components.addons.addon_list.unreadable", defaultMessage: "Unreadable", description: "Add-on badge: installed, but the panel cannot read its version" },
  behindText: { id: "web.components.addons.addon_list.behind_text", defaultMessage: "This add-on is older than the panel ({version}). Upgrade it with this command. Your settings are kept.", description: "Add-ons: line above the upgrade command of an add-on that is behind; version is the panel's version" },
  aheadText: { id: "web.components.addons.addon_list.ahead_text", defaultMessage: "This add-on is newer than the panel ({version}). Upgrade the panel to the same version.", description: "Add-ons: line under an add-on that is newer than the panel; version is the panel's version" },
  unreadableText: { id: "web.components.addons.addon_list.unreadable_text", defaultMessage: "The panel cannot read what this add-on reports about itself. Upgrade the panel and the add-on to the same version.", description: "Add-ons: line under an add-on whose record the panel cannot read" },
  copy: { id: "web.components.addons.addon_list.copy", defaultMessage: "Copy", description: "Add-ons: button beside a command that copies it; keep it short" },
  copied: { id: "web.components.addons.addon_list.copied", defaultMessage: "Copied", description: "Add-ons: the copy button's text for a moment after the command was copied; keep it short" },
  copyCommand: { id: "web.components.addons.addon_list.copy_command", defaultMessage: "Copy command", description: "Add-ons on small screens: button under a command that copies it" },
  copyFor: { id: "web.components.addons.addon_list.copy_for", defaultMessage: "Copy the command for {name}", description: "Add-ons: screen-reader name of a copy button; name is the add-on, such as DNS" },
  copyFailed: { id: "web.components.addons.addon_list.copy_failed", defaultMessage: "Could not copy. Select the command and copy it by hand.", description: "Add-ons: shown under a command when the browser refuses access to the clipboard" },
}));

const names = plain(defineMessages({
  dns: { id: "web.components.addons.name.dns", defaultMessage: "DNS", description: "Add-ons: name of the DNS add-on" },
  sftp: { id: "web.components.addons.name.sftp", defaultMessage: "SFTP", description: "Add-ons: name of the SFTP add-on; a protocol name, keep it as is" },
  mcpServer: { id: "web.components.addons.name.mcp_server", defaultMessage: "MCP server", description: "Add-ons: name of the MCP server add-on (MCP is a protocol name)" },
  syslogBridge: { id: "web.components.addons.name.audit_syslog_bridge", defaultMessage: "Syslog bridge", description: "Add-ons: name of the add-on that forwards audit events to syslog" },
  telemetryReceiver: { id: "web.components.addons.name.telemetry_receiver", defaultMessage: "Telemetry receiver", description: "Add-ons: name of the self-hosted telemetry receiver add-on" },
  monitoring: { id: "web.components.addons.name.monitoring", defaultMessage: "Monitoring", description: "Add-ons: name of the monitoring add-on" },
  nodeDiagnostics: { id: "web.components.addons.name.node_diagnostics", defaultMessage: "Node diagnostics", description: "Add-ons: name of the node diagnostics add-on" },
}));

const about = plain(defineMessages({
  dns: { id: "web.components.addons.about.dns", defaultMessage: "Publishes server addresses as DNS records, through a provider or a hosted zone.", description: "Add-ons: what the DNS add-on does" },
  sftp: { id: "web.components.addons.about.sftp", defaultMessage: "Lets people open their server files with an SFTP client.", description: "Add-ons: what the SFTP add-on does" },
  mcpServer: { id: "web.components.addons.about.mcp_server", defaultMessage: "Lets an AI assistant read the cluster state. It cannot change anything.", description: "Add-ons: what the MCP server add-on does" },
  syslogBridge: { id: "web.components.addons.about.audit_syslog_bridge", defaultMessage: "Forwards audit events to a syslog or SIEM collector.", description: "Add-ons: what the syslog bridge add-on does (SIEM is a technical term)" },
  telemetryReceiver: { id: "web.components.addons.about.telemetry_receiver", defaultMessage: "Collects the usage reports of your own panels.", description: "Add-ons: what the telemetry receiver add-on does" },
  monitoring: { id: "web.components.addons.about.monitoring", defaultMessage: "Prometheus monitors, alert rules and Grafana dashboards.", description: "Add-ons: what the monitoring add-on holds (Prometheus and Grafana are products)" },
  nodeDiagnostics: { id: "web.components.addons.about.node_diagnostics", defaultMessage: "Network captures taken on the node, in a separate namespace.", description: "Add-ons: what the node diagnostics add-on does" },
}));

export const addonText: Record<AddonName, { name: MessageDescriptor; about: MessageDescriptor }> = {
  dns: { name: names.dns, about: about.dns },
  sftp: { name: names.sftp, about: about.sftp },
  "mcp-server": { name: names.mcpServer, about: about.mcpServer },
  "audit-syslog-bridge": { name: names.syslogBridge, about: about.syslogBridge },
  "telemetry-receiver": { name: names.telemetryReceiver, about: about.telemetryReceiver },
  monitoring: { name: names.monitoring, about: about.monitoring },
  "node-diagnostics": { name: names.nodeDiagnostics, about: about.nodeDiagnostics },
};

type Badge = { label: MessageDescriptor; color: "default" | "success" | "warning" | "danger"; text?: MessageDescriptor; textClass?: string };

/** The badge and the explaining line of each state; "" is an add-on that is not installed. */
export const addonBadge: Record<AddonState, Badge> = {
  "": { label: addonMessages.notInstalled, color: "default" },
  ok: { label: addonMessages.installed, color: "success" },
  behind: { label: addonMessages.needsUpgrade, color: "warning", text: addonMessages.behindText, textClass: "text-warning-soft-foreground" },
  ahead: { label: addonMessages.newerThanPanel, color: "warning", text: addonMessages.aheadText, textClass: "text-warning-soft-foreground" },
  unreadable: { label: addonMessages.unreadable, color: "danger", text: addonMessages.unreadableText, textClass: "text-danger-soft-foreground" },
};
