import { useResourceTarget, serverLink } from "@/lib/resourceTarget";
import { settingLabels } from "@/lib/settingFields";
import {
  Input,
  Select,
  ListBox,
  Switch,
} from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";
import { AlertCircle, Megaphone } from "lucide-react";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { defineMessages, type MessageDescriptor } from "react-intl";
import type { Expose, GameServer, GameServerNetworking, GameServerTunnel } from "@/types";
import { PortOverridesEditor } from "@/components/server/PortOverridesEditor";
import { DnsRecordsCard, showsDnsRecords } from "@/components/dns/DnsRecordsCard";
import { serverDnsMessages } from "@/components/dns/messages";

import { ServiceAnnotationsEditor } from "./ServiceAnnotationsEditor";
import { FullTunnelSettings } from "./FullTunnelSettings";
import type { TunnelControls } from "./useTunnelPresence";
import { assignmentAddress } from "@/lib/connectionAddress";
import { Field } from "./Field";
import type { SectionProps } from "./types";
import { useOptionalIntl } from "@/lib/i18n/format";
import { addressConflictTarget, conditionMessageText } from "@/lib/i18n/conditionMessage";

// One CIDR per line; commas also separate entries, as the hint describes.
function parseSourceRanges(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

const EXPOSE_LABELS = defineMessages({
  clusterIp: { id: "web.routes.tabs.settings.networking.expose_cluster_ip", defaultMessage: "ClusterIP (in-cluster only)", description: "Networking: Expose option label for ClusterIP, a service reachable only inside the cluster" },
  nodePort: { id: "web.routes.tabs.settings.networking.expose_node_port", defaultMessage: "NodePort", description: "Networking: Expose option label for NodePort (Kubernetes service type name)" },
  loadBalancer: { id: "web.routes.tabs.settings.networking.expose_load_balancer", defaultMessage: "LoadBalancer", description: "Networking: Expose option label for LoadBalancer (Kubernetes service type name)" },
  hostport: { id: "web.routes.tabs.settings.networking.expose_hostport", defaultMessage: "Hostport", description: "Networking: Expose option label for Hostport, a port bound on the node host" },
});

const BADGE_LABELS = defineMessages({
  assigned: { id: "web.routes.tabs.settings.networking.badge_assigned", defaultMessage: "Assigned", description: "Networking: address status badge when the address is assigned" },
  pending: { id: "web.routes.tabs.settings.networking.badge_pending", defaultMessage: "Pending", description: "Networking: address status badge when the address assignment is still pending" },
  ignored: { id: "web.routes.tabs.settings.networking.badge_ignored", defaultMessage: "Ignored", description: "Networking: address status badge when the address preference is ignored in the current expose mode" },
  error: { id: "web.routes.tabs.settings.networking.badge_error", defaultMessage: "Error", description: "Networking: address status badge when address assignment failed" },
});

const EXPOSE_OPTIONS: Array<{ value: Expose; label: MessageDescriptor }> = [
  { value: "ClusterIP", label: EXPOSE_LABELS.clusterIp },
  { value: "NodePort", label: EXPOSE_LABELS.nodePort },
  { value: "LoadBalancer", label: EXPOSE_LABELS.loadBalancer },
  { value: "Hostport", label: EXPOSE_LABELS.hostport },
];

const HOSTNAME_HINTS = defineMessages({
  NodePort: { id: "web.routes.tabs.settings.networking.nodeport_hostname_hint", defaultMessage: "Leave blank for the template hostname or a node’s external IP.", description: "Networking: explains how the optional hostname determines the address advertised for a NodePort server" },
  LoadBalancer: { id: "web.routes.tabs.settings.networking.load_balancer_hostname_hint", defaultMessage: "Leave blank for the template hostname or load balancer address.", description: "Networking: explains which hostname a LoadBalancer server advertises when no override is set" },
  other: { id: "web.routes.tabs.settings.networking.optional_dns_name_for_ingress_external", defaultMessage: "Optional DNS name for ingress / external-dns annotations.", description: "Networking: hint under the Hostname field of the general network settings, saying it is an optional DNS name for ingress or external-dns annotations" },
});

export function NetworkingSection({ draft, onChange, onValidityChange, tunnelControls, storedTunnel }: SectionProps & {
  tunnelControls?: TunnelControls;
  storedTunnel?: GameServerTunnel;
}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name: draft.metadata.name, namespace: draft.metadata.namespace });
  const net = draft.spec.networking ?? {};
  const dnsPublish = net.dns?.publish !== false;

  // Keep the raw text while typing: a newline or comma must not be dropped
  // just because the parsed list has no empty entry to show for it.
  const storedRanges = net.sourceRanges ?? [];
  const storedRangesJoined = storedRanges.join("\n");
  const [rangeDraft, setRangeDraft] = useState({ from: storedRangesJoined, text: storedRangesJoined });
  if (rangeDraft.from !== storedRangesJoined) {
    setRangeDraft({
      from: storedRangesJoined,
      text: parseSourceRanges(rangeDraft.text).join() === storedRanges.join() ? rangeDraft.text : storedRangesJoined,
    });
  }

  const setNet = (next: GameServerNetworking) => {
    const cleaned: GameServerNetworking = {};
    if (next.expose) cleaned.expose = next.expose;
    if (next.hostname) cleaned.hostname = next.hostname;
    if (next.serviceAnnotations && Object.keys(next.serviceAnnotations).length) {
      cleaned.serviceAnnotations = next.serviceAnnotations;
    }
    if (next.portOverrides && next.portOverrides.length) {
      cleaned.portOverrides = next.portOverrides;
    }
    if (next.sourceRanges && next.sourceRanges.length) {
      cleaned.sourceRanges = next.sourceRanges;
    }
    if (next.loadBalancerClass) cleaned.loadBalancerClass = next.loadBalancerClass;
    if (next.addressPool) cleaned.addressPool = next.addressPool;
    if (next.address) cleaned.address = next.address;
    if (next.tunnel) cleaned.tunnel = next.tunnel;
    // Each field has its own grant. Dropping an explicit true or an empty
    // mapping list would turn an unrelated edit into a DNS change.
    if (next.dns && (next.dns.publish !== undefined || next.dns.publicMappings !== undefined)) {
      cleaned.dns = {
        ...(next.dns.publish !== undefined ? { publish: next.dns.publish } : {}),
        ...(next.dns.publicMappings !== undefined ? { publicMappings: next.dns.publicMappings } : {}),
      };
    }
    onChange({
      ...draft,
      spec: {
        ...draft.spec,
        networking: Object.keys(cleaned).length ? cleaned : undefined,
      },
    });
  };
  const exposeLabel = intl.formatMessage({ id: "web.routes.tabs.settings.networking.expose", defaultMessage: "Expose", description: "Networking: field label for the service type that exposes the game pod; keeps applying when a tunnel is enabled" });
  return (
    <div className="space-y-6">
      <Field
        label={exposeLabel}
        hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.service_type_fronting_the_game_pod", defaultMessage: "Service type fronting the game pod. Still applies when a tunnel is enabled.", description: "Networking: hint under the Expose field saying the service type fronts the game pod and still applies when a tunnel is enabled" })}>
        <Select aria-label={exposeLabel}
          selectedKey={net.expose ?? "ClusterIP"}
          onSelectionChange={(v) => setNet({ ...net, expose: v as Expose })}
        >
          <Select.Trigger className="w-full">
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox className="p-0">
              {EXPOSE_OPTIONS.map((opt) => (
                <TextOption key={opt.value} id={opt.value}>
                  {intl.formatMessage(opt.label)}
                </TextOption>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
      </Field>

      {tunnelControls?.read && (
        <FullTunnelSettings target={resourceTarget} controls={tunnelControls}
          stored={storedTunnel} resourceVersion={draft.metadata.resourceVersion} settingsRevision={draft.settingsRevision}
          net={net} setNet={next => onChange({...draft,spec:{...draft.spec,networking:next}})}
          onValidityChange={onValidityChange} />
      )}

      <Field
        label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.hostname", defaultMessage: "Hostname", description: "Networking: field label for an optional hostname, used for Tailscale or for ingress and external-dns annotations" })}
        hint={intl.formatMessage(HOSTNAME_HINTS[net.expose === "NodePort" || net.expose === "LoadBalancer" ? net.expose : "other"])}
      >
        <Input
          value={net.hostname ?? ""}
          onChange={(e) => setNet({ ...net, hostname: e.target.value || undefined })}
          placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.mc_example_com", defaultMessage: "mc.example.com", description: "Networking: example placeholder in the general hostname field; an example value, not a default" })}
          spellCheck={false}
        />
      </Field>

      <Field label={intl.formatMessage(serverDnsMessages.publishLabel)} hint={intl.formatMessage(serverDnsMessages.publishHint)}>
        <div className="flex items-center gap-3 sm:pt-2">
          <Switch
            isSelected={dnsPublish}
            onChange={(selected) => setNet({ ...net, dns: { ...net.dns, publish: selected ? undefined : false } })}
            aria-label={intl.formatMessage(serverDnsMessages.publishLabel)}
          >
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
            </Switch.Content>
          </Switch>
          <span className="text-xs text-muted">{intl.formatMessage(dnsPublish ? serverDnsMessages.on : serverDnsMessages.off)}</span>
        </div>
      </Field>

      {showsDnsRecords(dnsPublish, draft.status?.dns) && (
        <Field label={intl.formatMessage(serverDnsMessages.recordsLabel)} hint={intl.formatMessage(serverDnsMessages.recordsHint)}>
          <DnsRecordsCard publish={dnsPublish} status={draft.status?.dns} />
        </Field>
      )}

      <Field
        label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.service_annotations", defaultMessage: "Service annotations", description: "Networking: field label for the optional annotations added to the Kubernetes Service" })}
        hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.merged_into_the_service_useful_for", defaultMessage: "Merged into the Service. Useful for cloud LB or external-dns config.", description: "Networking: hint under the service annotations field saying they are merged into the Service and are useful for cloud load balancer or external-dns setup" })}
      >
        <ServiceAnnotationsEditor
          values={net.serviceAnnotations ?? {}}
          onChange={(v) => setNet({ ...net, serviceAnnotations: v })}
          keyPlaceholder="service.beta.kubernetes.io/…"
          valuePlaceholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.annotation_value_placeholder", defaultMessage: "value", description: "Networking: placeholder of the value input when adding a service annotation" })}
        />
      </Field>

      <Field
        label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.port_overrides", defaultMessage: "Port overrides", description: "Networking: field label for the port overrides list that pins a NodePort or changes the Service port of a template port" })}
        hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.pin_a_nodeport_or_override_the_service", defaultMessage: "Pin a NodePort or override the Service port for a named template port.", description: "Networking: hint under the port overrides label explaining that overrides pin a NodePort or change the Service port for a template port" })}
      >
        <PortOverridesEditor
          values={net.portOverrides ?? []}
          onChange={(v) => setNet({ ...net, portOverrides: v })}
        />
      </Field>

      {net.expose === "LoadBalancer" && (
        <Field label={intl.formatMessage(settingLabels.loadBalancerClass)}
          hint={intl.formatMessage({
            id: "web.routes.tabs.settings.networking.load_balancer_class_hint",
            defaultMessage: "Leave blank to use the cluster’s default load balancer.",
            description: "Explanation of the optional Kubernetes Service class for a load balancer",
          })}>
          <Input aria-label={intl.formatMessage(settingLabels.loadBalancerClass)}
            spellCheck={false} maxLength={317} value={net.loadBalancerClass ?? ""}
            onChange={event => setNet({...net, loadBalancerClass: event.target.value || undefined})} />
        </Field>
      )}

      {net.expose === "LoadBalancer" && (
        <Field
          label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.loadbalancer_ip_allow_list", defaultMessage: "LoadBalancer IP allow-list", description: "Networking: field label for the LoadBalancer IP allow-list, shown only when Expose is LoadBalancer; the accessible name of its text box is the same" })}
          hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.one_cidr_per_line_restricts_which", defaultMessage: "One CIDR per line. Restricts which clients reach the LoadBalancer; empty allows all.", description: "Networking: hint under the IP allow-list saying one CIDR goes on each line and an empty list allows all clients" })}
        >
          <textarea
            className="block w-full rounded-md border border-border bg-surface px-3 py-2 font-mono text-sm"
            rows={3}
            value={rangeDraft.text}
            onChange={(e) => {
              const text = e.target.value;
              setRangeDraft({ from: storedRangesJoined, text });
              setNet({ ...net, sourceRanges: parseSourceRanges(text) });
            }}
            placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.allow_list_placeholder", defaultMessage: "203.0.113.0/24\n10.0.0.0/8", description: "Networking: example CIDR ranges, one per line, shown as the LoadBalancer IP allow-list placeholder" })}
            aria-label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.loadbalancer_ip_allow_list", defaultMessage: "LoadBalancer IP allow-list", description: "Networking: field label for the LoadBalancer IP allow-list, shown only when Expose is LoadBalancer; the accessible name of its text box is the same" })}
          />
        </Field>
      )}

      <AddressAssignmentSection
        key={`${draft.metadata.namespace}/${draft.metadata.name}`}
        draft={draft}
        net={net}
        setNet={setNet}
      />
    </div>
  );
}

interface AddressAssignmentSectionProps {
  draft: GameServer;
  net: GameServerNetworking;
  setNet: (next: GameServerNetworking) => void;
}

function AddressAssignmentSection({
  draft,
  net,
  setNet,
}: AddressAssignmentSectionProps) {
  const intl = useOptionalIntl();
  const status = draft.status;
  const condition = status?.conditions?.find(
    (c) => c.type === "AddressAssignment",
  );

  const endpoint = status?.endpoints?.[0];
  const currentAddress = assignmentAddress(endpoint, net.expose);

  // Locally-tracked field values, seeded from the spec and re-synced whenever
  // the underlying draft changes them (e.g. switching servers, a save
  // round-trip, or SettingsTab.reload replacing draft with server-returned
  // values). Deriving these two fields from `net` alone — the way the rest
  // of this form does — breaks when a caller edits both fields back to back
  // without an intervening re-render carrying the updated draft back in as
  // props: each edit would recompute against the same stale `net` snapshot
  // and the second edit could resurrect the first one's clear. Tracking them
  // locally makes consecutive edits within one render cumulative instead of
  // independently-stale.
  //
  // The parent's `key={namespace/name}` remounts this component on identity
  // change, which re-initializes useState — but identity and value are two
  // different things (two different servers can share the same addressPool
  // string, and the same server's net.addressPool/net.address can change
  // without its identity changing, e.g. reload() or a successful save
  // echoing back a normalized value). So local state is also re-seeded
  // in-render, without an effect, whenever the incoming addressPool/address
  // values differ (by value) from what was last synced from props. This is
  // React's documented "adjust state during render" pattern rather than an
  // effect, so it neither violates react-hooks/set-state-in-effect nor needs
  // its own dependency array to get right.
  const nextAddressPool = net.addressPool ?? "";
  const nextAddress = net.address ?? "";
  const [syncedFrom, setSyncedFrom] = useState({ pool: nextAddressPool, address: nextAddress });
  const [addressPool, setAddressPool] = useState(nextAddressPool);
  const [address, setAddress] = useState(nextAddress);
  if (syncedFrom.pool !== nextAddressPool || syncedFrom.address !== nextAddress) {
    setSyncedFrom({ pool: nextAddressPool, address: nextAddress });
    setAddressPool(nextAddressPool);
    setAddress(nextAddress);
  }

  const updateAddressPool = (value: string) => {
    setAddressPool(value);
    setNet({ ...net, addressPool: value || undefined, address: address || undefined });
  };

  const updateAddress = (value: string) => {
    setAddress(value);
    setNet({ ...net, addressPool: addressPool || undefined, address: value || undefined });
  };

  return (
    <div className="space-y-4 border-t border-border pt-6">
      {currentAddress && (
        <Field
          label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.current_assignment", defaultMessage: "Current assignment", description: "Networking: field label for the address and pool the operator has currently bound to this server" })}
          hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.address_and_pool_currently_bound_to", defaultMessage: "Address and pool currently bound to this server by the operator.", description: "Networking: hint under the current assignment label saying the address and pool are bound to this server by the operator" })}
        >
          <div className="rounded-md border border-border bg-surface px-3 py-2">
            <div className="flex items-center gap-2">
              <span className="text-sm text-fg">{currentAddress}</span>
              {endpoint?.pool && (
                <span className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.from_pool_pool", defaultMessage: "from pool ''{pool}'", description: "Networking: sentence with pool in span" }, { pool: endpoint.pool })}</span>
              )}
            </div>
          </div>
        </Field>
      )}

      <Field
        label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.address_pool", defaultMessage: "Address pool", description: "Networking: field label for the load balancer address pool name; the hint says leaving it blank lets the address manager choose" })}
        hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.name_of_a_load_balancer_address_pool", defaultMessage: "Name of a load-balancer address pool configured by your cluster admin. Leave blank to let the address manager choose.", description: "Networking: hint under the address pool field saying the pool is configured by the cluster admin and blank lets the address manager choose" })}
      >
        <Input
          value={addressPool}
          onChange={(e) => updateAddressPool(e.target.value)}
          placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.pool_name", defaultMessage: "pool-name", description: "Networking: example placeholder in the address pool box; an example name, not a default" })}
          spellCheck={false}
        />
      </Field>

      <Field
        label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.requested_address", defaultMessage: "Requested address", description: "Networking: field label for an optional specific address to request from the address pool" })}
        hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.a_specific_address_to_request_from_the", defaultMessage: "A specific address to request from the pool. Must be free — the address manager rejects addresses already in use. Leave blank unless you need a specific address.", description: "Networking: hint under the requested address field saying the address must be free and should be left blank unless a specific address is needed" })}
      >
        <Input
          value={address}
          onChange={(e) => updateAddress(e.target.value)}
          placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.e_g_203_0_113_50", defaultMessage: "e.g. 203.0.113.50", description: "Networking: example placeholder in the requested address box; an example address, not a default" })}
          spellCheck={false}
        />
      </Field>

      <AddressStatusField
        condition={condition}
        messageText={conditionMessageText(intl, condition, status?.conditionArgs)}
        conflict={addressConflictTarget(status?.conditionArgs)}
        serverNamespace={draft.metadata.namespace}
      />

      {condition?.reason === "IgnoredForExposureMode" && (
        <div className="flex items-start gap-4 rounded-lg border border-warning-soft-foreground bg-warning-soft px-5 py-4 text-sm">
          <Megaphone className="mt-0.5 h-4 w-4 shrink-0 text-warning-soft-foreground" />
          <div className="flex-1">
            <div className="mb-0.5 font-medium text-warning-soft-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.address_preference_ignored", defaultMessage: "Address preference ignored", description: "Networking: notice title shown when an address preference is set but Expose is not LoadBalancer, so the preference has no effect; the line below names the Expose value" })}</div>
            <div className="text-xs text-warning-soft-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.address_pool_and_requested_address_only", defaultMessage: "Expose is set to {expose}. Address pool and requested address only take effect when Expose (above) is set to LoadBalancer.", description: "Networking: note under the ignored address preference banner; {expose} is the current Expose type, such as ClusterIP" }, { expose: net.expose || "ClusterIP" })}</div>
          </div>
        </div>
      )}

      {condition?.reason === "NoAddressManagerConfigured" && (
        <div className="rounded-md border-l-4 border-warning bg-warning/10 p-3 text-sm">
          <div className="flex gap-2">
            <AlertCircle className="h-5 w-5 shrink-0 text-warning-soft-foreground" />
            <div>
              <div className="font-medium text-warning-soft-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.no_address_manager_configured", defaultMessage: "No address manager configured", description: "Networking: warning title shown when the cluster has no address manager; the line below says the pool and address preference will be saved but not applied" })}</div>
              <div className="pt-0.5 text-xs text-warning-soft-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.this_cluster_has_no_metallb_or_cilium", defaultMessage: "This cluster has no MetalLB or Cilium address manager. Your pool and address preference will be saved but never applied.", description: "Networking: note under the no-address-manager warning; without MetalLB or Cilium the pool and address preference are saved but never applied" })}</div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function AddressStatusField({
  condition,
  messageText,
  conflict,
  serverNamespace,
}: {
  condition?: { reason?: string; message?: string; status?: string };
  messageText?: string;
  conflict?: ReturnType<typeof addressConflictTarget>;
  serverNamespace?: string;
}) {
  const intl = useOptionalIntl();
  const target = useResourceTarget({ name: "", namespace: serverNamespace });
  if (!condition) {
    return null;
  }

  const getBadgeColor = (
    reason?: string,
    status?: string,
  ): { bgColor: string; textColor: string; label: MessageDescriptor } => {
    if (status === "True") {
      return {
        bgColor: "bg-success/20",
        textColor: "text-success",
        label: BADGE_LABELS.assigned,
      };
    }

    // For False status, determine label from reason or message
    if (reason === "AssignmentPending" || reason === "ServiceNotReady") {
      return {
        bgColor: "bg-warning/20",
        textColor: "text-warning",
        label: BADGE_LABELS.pending,
      };
    }

    return {
      bgColor: "bg-danger/20",
      textColor: "text-danger",
      label: reason === "IgnoredForExposureMode"
        ? BADGE_LABELS.ignored
        : BADGE_LABELS.error,
    };
  };

  const badge = getBadgeColor(condition.reason, condition.status);
  const conflictingServer = condition.reason === "AddressInUse" ? conflict : undefined;

  return (
    <Field
      label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.address_status", defaultMessage: "Address status", description: "Networking: field label for the status of the address assignment, taken from the server's address condition" })}
      hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.reflects_the_gameserver_s", defaultMessage: "Reflects the GameServer's AddressAssignment condition.", description: "Networking: hint under the address status label saying it reflects the game server's address assignment condition" })}
    >
      <div className="space-y-4">
        <div className="flex items-start gap-3">
          <div
            className={`${badge.bgColor} rounded px-2 py-1 text-xs font-medium ${badge.textColor} shrink-0`}
          >
            {intl.formatMessage(badge.label)}
          </div>
          <div className="flex-1 pt-1 text-sm text-fg">
            {conflictingServer ? (
              <>{intl.formatMessage(
                { id: "web.routes.tabs.settings.networking.address_in_use", defaultMessage: "Requested address {address} is already in use by <link>GameServer \"{name}\"</link>.", description: "Networking: status text when the requested address is taken by another GameServer; {address} is the IP address and {name} is the other server's name; link wraps that server's name and links to it" },
                {
                  address: conflictingServer.address,
                  name: conflictingServer.name,
                  link: (chunks) => (
                    <Link
                      {...serverLink({ cluster: target.cluster, name: conflictingServer.name, namespace: conflictingServer.namespace ?? target.namespace, uid: conflictingServer.uid })}
                      className="text-primary hover:underline"
                    >
                      {chunks}
                    </Link>
                  ),
                },
              )}</>
            ) : (
              messageText ?? condition.message
            )}
          </div>
        </div>
      </div>
    </Field>
  );
}
