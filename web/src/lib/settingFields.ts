import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";

export const settingLabels = defineMessages({
  shutdown: {
    id: "web.routes.tabs.settings.lifecycle.shutdown_grace_period",
    defaultMessage: "Shutdown grace period",
    description: "Lifecycle: field label for the number of seconds the game gets to save and exit before its pod is killed; the same text is its accessible name",
  },
  shutdownRange: {
    id: "web.routes.tabs.settings.lifecycle.must_be_an_integer_between_1_and_600",
    defaultMessage: "Must be an integer between 1 and 600.",
    description: "Lifecycle: validation error under the shutdown grace period field when the value is not a whole number from 1 to 600",
  },
  loadBalancerClass: {
    id: "web.routes.tabs.settings.networking.load_balancer_class",
    defaultMessage: "Load balancer class",
    description: "Kubernetes Service loadBalancerClass setting and permission selector",
  },
  caCertificate: {
    id: "web.routes.tabs.settings.networking.frp_ca_certificate",
    defaultMessage: "frp CA certificate",
    description: "PEM certificate for verifying the frp relay and the corresponding permission selector",
  },
  caHint: {
    id: "web.routes.tabs.settings.networking.frp_ca_certificate_hint",
    defaultMessage: "Paste the relay’s CA certificate in PEM format. Disable the tunnel and remove its credentials before changing the certificate.",
    description: "Trust anchor for the frp relay, locked while credentials are bound",
  },
  caInvalid: {
    id: "web.routes.tabs.settings.networking.frp_ca_invalid",
    defaultMessage: "Enter only public PEM certificates, up to 16 KiB total. Never paste a private key.",
    description: "A relay trust bundle contains malformed PEM, a private key, or too much data",
  },
  publicMappings: {
    id: "web.routes.tabs.settings.networking.dns_public_mappings",
    defaultMessage: "Public DNS port mappings",
    description: "Per-port public addresses and ports for DNS publishing",
  },
  rollout: {
    id: "web.routes.tabs.settings.version.template_updates",
    defaultMessage: "Template updates",
    description: "Policy and requested revision for adopting updates to the server template",
  },
});

// A template's own configuration keys can have the same names. Translate
// only the built-in field for its precise section, and retain wire IDs.
const fields = new Map<string, MessageDescriptor>([
  ["lifecycle.terminationGracePeriodSeconds", settingLabels.shutdown],
  ["networking.loadBalancerClass", settingLabels.loadBalancerClass],
  ["networking.tunnel.frp.caCertificate", settingLabels.caCertificate],
  ["networking.dns.publicMappings", settingLabels.publicMappings],
  ["version.templateRollout", settingLabels.rollout],
]);

export function settingFieldLabel(intl: IntlShape, section: string, field: string) {
  const message = fields.get(section + "." + field);
  return message && intl.formatMessage(message);
}

export function selectorFieldLabel(intl: IntlShape, action: string, field: string) {
  const match = /^settings\.([a-z]+)\.(?:view|edit)$/.exec(action);
  return match ? settingFieldLabel(intl, match[1], field) ?? field : field;
}

export function validShutdownGrace(value: unknown) {
  return value == null || typeof value === "number" && Number.isInteger(value) && value >= 1 && value <= 600;
}

// Keep private keys and incomplete PEM out of authorization previews and
// their query keys. The server parses and validates each X.509 certificate.
export function publicCertificatePem(value: unknown) {
  if (value == null) return true;
  if (typeof value !== "string" || new TextEncoder().encode(value).length > 16384) return false;
  const blocks = value.trim().split("-----END CERTIFICATE-----");
  if (blocks.length < 2 || blocks.pop() !== "") return false;
  return blocks.every(block => {
    if (!block.endsWith("\n")) return false;
    const lines = block.trim().split(/\r?\n/);
    if (lines.shift() !== "-----BEGIN CERTIFICATE-----") return false;
    const encoded = lines.join("").replace(/[ \t]/g, "");
    return encoded.length % 4 === 0 && /^[A-Za-z0-9+/]+={0,2}$/.test(encoded);
  });
}
