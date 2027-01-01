// English source strings for the Add-ons section of Admin settings (spec 058,
// T092). The English pack is generated from these (npm run i18n:extract).
import { defineMessages, type MessageDescriptor } from "react-intl";
import type { AddonAction, AddonManager, AddonName, AddonState } from "@/types";

// plain() widens each entry to a MessageDescriptor, so messages with
// placeholders format without a cast.
function plain<K extends string>(messages: Record<K, MessageDescriptor>): Record<K, MessageDescriptor> {
  return messages;
}

export const addonMessages = plain(defineMessages({
  title: { id: "web.components.addons.addon_list.title", defaultMessage: "Add-ons", description: "Admin settings: title of the card that lists the optional parts of Gameplane; keep it short" },
  description: { id: "web.components.addons.addon_list.description", defaultMessage: "Optional parts of Gameplane. Each one is a Helm chart of its own that you install next to the panel, in the same namespace.", description: "Admin settings: text under the Add-ons title (Helm chart and namespace are technical terms)" },
  footer: { id: "web.components.addons.addon_list.footer", defaultMessage: "Run the commands with Helm on a machine that can reach the cluster. This list updates by itself, up to two minutes after a change.", description: "Add-ons: note under the list saying where to run the shown commands and when the list changes" },
  installerHint: { id: "web.components.addons.addon_list.installer_hint", defaultMessage: "To install add-ons from this page, set {setting} in the main chart. It adds a Pod with rights close to cluster admin.", description: "Add-ons: line under the title for the main admin while installing from the panel is off; setting is the name of a Helm setting (chart, Pod and cluster admin are technical terms)" },
  installerGuide: { id: "web.components.addons.addon_list.installer_guide", defaultMessage: "How to turn it on", description: "Add-ons: link after the line about installing from this page; opens the guide in a new tab; keep it short" },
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

export type AddonBadge = { label: MessageDescriptor; color: "default" | "success" | "warning" | "danger"; text?: MessageDescriptor; textClass?: string };

/** The badge and the explaining line of each state; "" is an add-on that is not installed. */
export const addonBadge: Record<AddonState, AddonBadge> = {
  "": { label: addonMessages.notInstalled, color: "default" },
  ok: { label: addonMessages.installed, color: "success" },
  behind: { label: addonMessages.needsUpgrade, color: "warning", text: addonMessages.behindText, textClass: "text-warning-soft-foreground" },
  ahead: { label: addonMessages.newerThanPanel, color: "warning", text: addonMessages.aheadText, textClass: "text-warning-soft-foreground" },
  unreadable: { label: addonMessages.unreadable, color: "danger", text: addonMessages.unreadableText, textClass: "text-danger-soft-foreground" },
};

export const addonRunMessages = plain(defineMessages({
  install: { id: "web.components.addons.run.install", defaultMessage: "Install", description: "Add-ons: button that installs an add-on; keep it short" },
  upgrade: { id: "web.components.addons.run.upgrade", defaultMessage: "Upgrade", description: "Add-ons: button that upgrades an add-on; keep it short" },
  retry: { id: "web.components.addons.run.retry", defaultMessage: "Try again", description: "Add-ons: button after an install or upgrade that failed; keep it short" },
  installFor: { id: "web.components.addons.run.install_for", defaultMessage: "Install {name}", description: "Add-ons: title of the install dialog and screen-reader name of the Install button; name is the add-on, such as DNS" },
  upgradeFor: { id: "web.components.addons.run.upgrade_for", defaultMessage: "Upgrade {name}", description: "Add-ons: title of the upgrade dialog and screen-reader name of the Upgrade button; name is the add-on, such as DNS" },
  retryFor: { id: "web.components.addons.run.retry_for", defaultMessage: "Try again: {name}", description: "Add-ons: screen-reader name of the Try again button; name is the add-on, such as DNS" },
  installing: { id: "web.components.addons.run.installing", defaultMessage: "Installing", description: "Add-on badge: the installation is going on" },
  upgrading: { id: "web.components.addons.run.upgrading", defaultMessage: "Upgrading", description: "Add-on badge: the upgrade is going on" },
  installFailed: { id: "web.components.addons.run.install_failed", defaultMessage: "Install failed", description: "Add-on badge: the last installation failed" },
  upgradeFailed: { id: "web.components.addons.run.upgrade_failed", defaultMessage: "Upgrade failed", description: "Add-on badge: the last upgrade failed" },
  installRunning: { id: "web.components.addons.run.install_running", defaultMessage: "Started by {user} {ago}. You can leave this page, the installation goes on.", description: "Add-ons: line under an add-on that is being installed; ago is a relative time such as 20 seconds ago" },
  upgradeRunning: { id: "web.components.addons.run.upgrade_running", defaultMessage: "Started by {user} {ago}. You can leave this page, the upgrade goes on.", description: "Add-ons: line under an add-on that is being upgraded; ago is a relative time such as 20 seconds ago" },
  failed: { id: "web.components.addons.run.failed", defaultMessage: "Helm could not finish: {error}", description: "Add-ons: line under an add-on whose installation or upgrade failed; error is the technical reason, in English" },
  behindHere: { id: "web.components.addons.run.behind_here", defaultMessage: "This add-on is older than the panel ({version}). Upgrade it here or with this command. Your settings are kept.", description: "Add-ons: line above the upgrade command of an add-on that also has an Upgrade button; version is the version of the panel" },
  behindManaged: { id: "web.components.addons.run.behind_managed", defaultMessage: "This add-on is older than the panel ({version}).", description: "Add-ons: line under an add-on that is behind but managed by another tool; version is the version of the panel" },
  footer: { id: "web.components.addons.run.footer", defaultMessage: "Install and Upgrade run Helm in the cluster and are written to the audit log. The commands do the same from your own machine. This list updates by itself.", description: "Add-ons: note under the list when add-ons can be installed from the panel" },
  unavailable: { id: "web.components.addons.run.unavailable", defaultMessage: "Installing from the panel is not possible right now: the installer in the cluster does not answer. The commands still work.", description: "Add-ons: note under the list when the installer in the cluster is down" },
  cancel: { id: "web.components.addons.run.cancel", defaultMessage: "Cancel", description: "Add-ons dialogs: button that closes the dialog without a change; keep it short" },
  installNote: { id: "web.components.addons.run.install_note", defaultMessage: "Runs Helm in the cluster with version {version}, in the namespace {namespace}. Any other setting can be changed later with helm upgrade.", description: "Add-ons: note in the install dialog (helm upgrade is a command, keep it as is)" },
  upgradeVersions: { id: "web.components.addons.run.upgrade_versions", defaultMessage: "From {from} to {to}, the version of this panel.", description: "Add-ons: first line of the upgrade dialog; both are versions such as 0.8.0" },
  upgradeTo: { id: "web.components.addons.run.upgrade_to", defaultMessage: "To {to}, the version of this panel.", description: "Add-ons: first line of the upgrade dialog when the installed version is unknown" },
  upgradeNote: { id: "web.components.addons.run.upgrade_note", defaultMessage: "Runs helm upgrade in the cluster. Your settings are kept, and settings that are new in {version} get their default. The add-on may restart.", description: "Add-ons: note in the upgrade dialog (helm upgrade is a command, keep it as is)" },
  required: { id: "web.components.addons.run.required", defaultMessage: "Fill in every field that is not marked optional.", description: "Add-ons: error in the install dialog when a required answer is missing" },
  monitoringNote: { id: "web.components.addons.run.monitoring_note", defaultMessage: "Needs the Prometheus Operator in the cluster.", description: "Add-ons: extra line in the install dialog of Monitoring (Prometheus Operator is a product)" },
  diagnosticsNote: { id: "web.components.addons.run.diagnostics_note", defaultMessage: "The workers run with host privileges.", description: "Add-ons: extra line in the install dialog of Node diagnostics" },
}));

export const addonFormMessages = plain(defineMessages({
  providers: { id: "web.components.addons.form.providers", defaultMessage: "DNS providers", description: "DNS install form: label of the list of providers" },
  providersHint: { id: "web.components.addons.form.providers_hint", defaultMessage: "Choose at least one. You enter the credentials afterwards, under DNS zones.", description: "DNS install form: text under the list of providers (DNS zones is a section of Admin settings)" },
  cloudflare: { id: "web.components.addons.form.cloudflare", defaultMessage: "Cloudflare", description: "DNS install form: provider, a company name" },
  ovh: { id: "web.components.addons.form.ovh", defaultMessage: "OVH", description: "DNS install form: provider, a company name" },
  hetzner: { id: "web.components.addons.form.hetzner", defaultMessage: "Hetzner", description: "DNS install form: provider, a company name" },
  rfc2136: { id: "web.components.addons.form.rfc2136", defaultMessage: "RFC 2136 (dynamic updates)", description: "DNS install form: provider that uses the RFC 2136 protocol" },
  zone: { id: "web.components.addons.form.zone", defaultMessage: "Hosted by Gameplane", description: "DNS install form: Gameplane serves the zone itself" },
  zoneService: { id: "web.components.addons.form.zone_service", defaultMessage: "Address of the hosted name server", description: "DNS install form: label of the choice how the name server is reachable" },
  zoneServiceHint: { id: "web.components.addons.form.zone_service_hint", defaultMessage: "Your secondary name servers reach it from outside the cluster. Only for zones hosted by Gameplane.", description: "DNS install form: text under the choice how the name server is reachable" },
  reachable: { id: "web.components.addons.form.reachable", defaultMessage: "Reachable from", description: "SFTP install form: label of the choice how the SFTP address is reachable" },
  reachableHint: { id: "web.components.addons.form.reachable_hint", defaultMessage: "LoadBalancer or NodePort lets people connect from outside the cluster.", description: "SFTP install form: text under that choice (LoadBalancer and NodePort are Kubernetes terms)" },
  clusterOnly: { id: "web.components.addons.form.cluster_only", defaultMessage: "Cluster only", description: "SFTP install form: choice, reachable only inside the cluster" },
  loadBalancer: { id: "web.components.addons.form.load_balancer", defaultMessage: "LoadBalancer", description: "Install forms: a Kubernetes Service type, keep it as is" },
  nodePort: { id: "web.components.addons.form.node_port", defaultMessage: "NodePort", description: "Install forms: a Kubernetes Service type, keep it as is" },
  publicAddress: { id: "web.components.addons.form.public_address", defaultMessage: "Public address (optional)", description: "SFTP install form: label of the address shown to users" },
  publicAddressHint: { id: "web.components.addons.form.public_address_hint", defaultMessage: "Shown to users in their profile, as host or host:port.", description: "SFTP install form: text under the public address" },
  collector: { id: "web.components.addons.form.collector", defaultMessage: "Collector address", description: "Syslog bridge install form: label of the address of the collector" },
  collectorHint: { id: "web.components.addons.form.collector_hint", defaultMessage: "Host and port of your syslog or SIEM collector.", description: "Syslog bridge install form: text under the collector address (SIEM is a technical term)" },
  protocol: { id: "web.components.addons.form.protocol", defaultMessage: "Protocol", description: "Syslog bridge install form: label of the choice of the network protocol" },
  protocolHint: { id: "web.components.addons.form.protocol_hint", defaultMessage: "UDP does not confirm delivery: a collector that is down looks as if it received the events.", description: "Syslog bridge install form: text under the choice of the protocol" },
  tcp: { id: "web.components.addons.form.tcp", defaultMessage: "TCP", description: "Syslog bridge install form: a protocol name" },
  tls: { id: "web.components.addons.form.tls", defaultMessage: "TCP with TLS", description: "Syslog bridge install form: a protocol name" },
  udp: { id: "web.components.addons.form.udp", defaultMessage: "UDP", description: "Syslog bridge install form: a protocol name" },
  storageSize: { id: "web.components.addons.form.storage_size", defaultMessage: "Storage size", description: "Telemetry receiver install form: label of the size of the volume" },
  storageSizeHint: { id: "web.components.addons.form.storage_size_hint", defaultMessage: "Volume for the totals. It is kept if you uninstall the add-on.", description: "Telemetry receiver install form: text under the storage size" },
  prometheusNamespace: { id: "web.components.addons.form.prometheus_namespace", defaultMessage: "Namespace of Prometheus", description: "Monitoring install form: label of the Kubernetes namespace of Prometheus" },
  prometheusNamespaceHint: { id: "web.components.addons.form.prometheus_namespace_hint", defaultMessage: "Its Pods get access to the metrics ports.", description: "Monitoring install form: text under the namespace of Prometheus (Pods is a Kubernetes term)" },
  releaseLabel: { id: "web.components.addons.form.release_label", defaultMessage: "Release label (optional)", description: "Monitoring install form: label of the value of the Kubernetes label named release" },
  releaseLabelHint: { id: "web.components.addons.form.release_label_hint", defaultMessage: "Added as the label release to monitors and alert rules, if your Prometheus selects on it.", description: "Monitoring install form: text under the release label (release is the name of a Kubernetes label, keep it as is)" },
  storageClass: { id: "web.components.addons.form.storage_class", defaultMessage: "Storage class (optional)", description: "Node diagnostics install form: label of the Kubernetes storage class" },
  storageClassHint: { id: "web.components.addons.form.storage_class_hint", defaultMessage: "For the capture files. Empty uses the default of the cluster.", description: "Node diagnostics install form: text under the storage class" },
}));

const managers = plain(defineMessages({
  argocd: { id: "web.components.addons.managed.argocd", defaultMessage: "Argo CD manages this add-on. Change its version there.", description: "Add-ons: line under an add-on installed by Argo CD (a product), which the panel does not change" },
  flux: { id: "web.components.addons.managed.flux", defaultMessage: "Flux manages this add-on. Change its version there.", description: "Add-ons: line under an add-on installed by Flux (a product), which the panel does not change" },
  other: { id: "web.components.addons.managed.other", defaultMessage: "Another tool manages this add-on. Change its version there.", description: "Add-ons: line under an add-on that was not installed with Helm, which the panel does not change" },
}));

export const addonManager: Record<AddonManager, MessageDescriptor> = managers;

/** The texts of a run, by what it does. */
export const addonRunText: Record<AddonAction, Record<"button" | "title" | "badge" | "failedBadge" | "running", MessageDescriptor>> = {
  install: {
    button: addonRunMessages.install, title: addonRunMessages.installFor, badge: addonRunMessages.installing,
    failedBadge: addonRunMessages.installFailed, running: addonRunMessages.installRunning,
  },
  upgrade: {
    button: addonRunMessages.upgrade, title: addonRunMessages.upgradeFor, badge: addonRunMessages.upgrading,
    failedBadge: addonRunMessages.upgradeFailed, running: addonRunMessages.upgradeRunning,
  },
};
