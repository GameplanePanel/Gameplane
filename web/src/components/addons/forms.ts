// The short form of each add-on (spec 058, OD-6; design "Install dialog"
// screens). The keys and answers are those addon/form.go checks; everything
// else in a chart stays out of reach of the panel.
import type { MessageDescriptor } from "react-intl";
import type { AddonName, AddonSettingKey } from "@/types";
import { addonFormMessages as F } from "./messages";

interface Common {
  key: AddonSettingKey;
  label: MessageDescriptor;
  hint: MessageDescriptor;
}

interface Option {
  value: string;
  label: MessageDescriptor;
}

export type AddonField =
  | (Common & { kind: "text"; placeholder: string; required?: true })
  // An answer of a "many" field is the chosen values, joined with commas.
  | (Common & { kind: "many"; options: readonly Option[]; required: true })
  | (Common & { kind: "one"; options: readonly Option[]; initial: string; shownWith?: { key: AddonSettingKey; value: string } });

export type AddonAnswers = Partial<Record<AddonSettingKey, string>>;

const LOAD_BALANCER: Option = { value: "LoadBalancer", label: F.loadBalancer };
const NODE_PORT: Option = { value: "NodePort", label: F.nodePort };

export const ADDON_FORMS: Record<AddonName, readonly AddonField[]> = {
  dns: [
    {
      kind: "many", key: "providers", label: F.providers, hint: F.providersHint, required: true,
      options: [
        { value: "cloudflare", label: F.cloudflare }, { value: "ovh", label: F.ovh }, { value: "hetzner", label: F.hetzner },
        { value: "rfc2136", label: F.rfc2136 }, { value: "zone", label: F.zone },
      ],
    },
    {
      kind: "one", key: "zoneServiceType", label: F.zoneService, hint: F.zoneServiceHint, initial: "LoadBalancer",
      options: [LOAD_BALANCER, NODE_PORT], shownWith: { key: "providers", value: "zone" },
    },
  ],
  sftp: [
    {
      kind: "one", key: "serviceType", label: F.reachable, hint: F.reachableHint, initial: "LoadBalancer",
      options: [{ value: "ClusterIP", label: F.clusterOnly }, LOAD_BALANCER, NODE_PORT],
    },
    { kind: "text", key: "publicAddress", label: F.publicAddress, hint: F.publicAddressHint, placeholder: "sftp.example.org:2222" },
  ],
  "mcp-server": [],
  "audit-syslog-bridge": [
    { kind: "text", key: "collectorAddress", label: F.collector, hint: F.collectorHint, placeholder: "syslog.example.org:6514", required: true },
    {
      kind: "one", key: "protocol", label: F.protocol, hint: F.protocolHint, initial: "tls",
      options: [{ value: "tcp", label: F.tcp }, { value: "tls", label: F.tls }, { value: "udp", label: F.udp }],
    },
  ],
  "telemetry-receiver": [
    { kind: "text", key: "storageSize", label: F.storageSize, hint: F.storageSizeHint, placeholder: "1Gi" },
  ],
  monitoring: [
    { kind: "text", key: "prometheusNamespace", label: F.prometheusNamespace, hint: F.prometheusNamespaceHint, placeholder: "monitoring", required: true },
    { kind: "text", key: "releaseLabel", label: F.releaseLabel, hint: F.releaseLabelHint, placeholder: "kube-prometheus-stack" },
  ],
  "node-diagnostics": [
    { kind: "text", key: "storageClass", label: F.storageClass, hint: F.storageClassHint, placeholder: "local-path" },
  ],
};

export const chosen = (answer: string | undefined): string[] => (answer ? answer.split(",") : []);

export function isShown(field: AddonField, answers: AddonAnswers): boolean {
  const on = field.kind === "one" ? field.shownWith : undefined;
  return !on || chosen(answers[on.key]).includes(on.value);
}

/** The settings to send: the shown fields that have an answer, or null when a required one has none. */
export function settingsOf(fields: readonly AddonField[], answers: AddonAnswers): AddonAnswers | null {
  const settings: AddonAnswers = {};
  for (const field of fields) {
    if (!isShown(field, answers)) continue;
    const answer = (answers[field.key] ?? (field.kind === "one" ? field.initial : "")).trim();
    if (answer) settings[field.key] = answer;
    else if (field.kind !== "one" && field.required) return null;
  }
  return settings;
}
