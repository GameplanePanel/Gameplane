// Shared pieces of the DNS screens (spec 046): labels, state colours, record
// name conversion, the cluster list and the zone queries.
import { useQueries, useQuery } from "@tanstack/react-query";
import type { IntlShape, MessageDescriptor } from "react-intl";
import { APIError, getDNSZone, listDNSZones } from "@/lib/api";
import { Clusters } from "@/lib/endpoints";
import { errorTextIntl } from "@/lib/errors";
import { useInstallation } from "@/lib/useInstallation";
import type { DNSProvider, DNSRecordState, DNSRecordType, DNSZoneState, DNSZoneView } from "@/types";
import { dnsCommonMessages as C, zoneDialogMessages as D } from "./messages";

export const DNS_ZONES_KEY = "dns-zones";
export const DNS_ZONE_KEY = "dns-zone";
export const DNS_RECORDS_KEY = "dns-records";

// The query of one zone. The zone detail page fetches it; the layout reads
// the same cache entry for the breadcrumb (components/AppLayout.tsx).
export const dnsZoneQuery = (name: string, cluster: string) => ({
  queryKey: [DNS_ZONE_KEY, cluster, name] as const,
  queryFn: () => getDNSZone(name, cluster),
  gcTime: 0,
  refetchInterval: 30_000,
  retry: false as const,
});

export const DNS_MIN_TTL = 60;
export const DNS_MAX_TTL = 86400;
export const DNS_DEFAULT_TTL = 300;
/** POST /dns/zones/{name}/import accepts at most 1 MiB. */
export const DNS_IMPORT_MAX_BYTES = 1024 * 1024;

export const DNS_PROVIDERS: readonly DNSProvider[] = ["cloudflare", "ovh", "hetzner", "rfc2136"];
export const DNS_RECORD_TYPES: readonly DNSRecordType[] = ["A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA", "NS"];

export const PROVIDER_LABEL: Record<DNSProvider, MessageDescriptor> = {
  cloudflare: C.providerCloudflare,
  ovh: C.providerOvh,
  hetzner: C.providerHetzner,
  rfc2136: C.providerRfc2136,
};

// One credential field of a provider. `key` is the exact Secret key the API
// expects (api/internal/handlers/dns_zone_model.go, dnsCredentialKeys).
export interface CredentialField {
  key: string;
  label: MessageDescriptor;
  placeholder?: MessageDescriptor;
  /** Shown as typed (an endpoint or a key name), not masked. */
  plain?: boolean;
  /** Value a new zone starts with. */
  initial?: string;
  hint?: MessageDescriptor;
}

export const CREDENTIAL_FIELDS: Record<DNSProvider, readonly CredentialField[]> = {
  cloudflare: [{ key: "apiToken", label: D.apiToken, placeholder: D.apiTokenPlaceholder, hint: D.cloudflareHint }],
  hetzner: [{ key: "apiToken", label: D.apiToken, placeholder: D.apiTokenPlaceholder, hint: D.hetznerHint }],
  ovh: [
    { key: "endpoint", label: D.ovhEndpoint, plain: true, initial: "ovh-eu" },
    { key: "applicationKey", label: D.ovhApplicationKey, placeholder: D.ovhApplicationKeyPlaceholder },
    { key: "applicationSecret", label: D.ovhApplicationSecret, placeholder: D.ovhApplicationSecretPlaceholder },
    { key: "consumerKey", label: D.ovhConsumerKey, placeholder: D.ovhConsumerKeyPlaceholder, hint: D.ovhHint },
  ],
  rfc2136: [
    { key: "server", label: D.rfcServer, placeholder: D.rfcServerPlaceholder, plain: true, hint: D.rfcServerHint },
    { key: "tsigName", label: D.rfcTsigName, placeholder: D.rfcTsigNamePlaceholder, plain: true },
    { key: "tsigAlgorithm", label: D.rfcTsigAlgorithm, plain: true, initial: "hmac-sha256" },
    { key: "tsigSecret", label: D.rfcTsigSecret, placeholder: D.rfcTsigSecretPlaceholder, hint: D.rfcHint },
  ],
};

export type ChipColor = "success" | "danger" | "warning" | "accent" | "default";

const ZONE_STATE: Record<DNSZoneState, { label: MessageDescriptor; color: ChipColor }> = {
  Connected: { label: C.stateConnected, color: "success" },
  ManagerUnreachable: { label: C.stateManagerUnreachable, color: "warning" },
  CredentialsRejected: { label: C.stateCredentialsRejected, color: "danger" },
  ZoneNotFound: { label: C.stateZoneNotFound, color: "danger" },
  NoWritePermission: { label: C.stateNoWritePermission, color: "danger" },
  Pending: { label: C.statePending, color: "default" },
};

// zoneBadge is the state badge of a zone. A paused zone shows Paused whatever
// its last check said, as in the design.
export function zoneBadge(zone: Pick<DNSZoneView, "state" | "paused">): { label: MessageDescriptor; color: ChipColor } {
  if (zone.paused) return { label: C.statePaused, color: "default" };
  return ZONE_STATE[zone.state] ?? ZONE_STATE.Pending;
}

// zoneMessageClass colours the message line under a zone: warning while the
// manager is unreachable, danger for the other failures.
export function zoneMessageClass(state: DNSZoneState): string {
  return state === "ManagerUnreachable" ? "text-warning" : "text-danger";
}

/** True when the zone has a problem message worth a line of its own. */
export function zoneHasProblem(zone: Pick<DNSZoneView, "state" | "paused" | "message">): boolean {
  return !zone.paused && zone.state !== "Connected" && zone.state !== "Pending" && zone.message !== "";
}

const RECORD_STATE: Record<DNSRecordState, { label: MessageDescriptor; color: ChipColor }> = {
  Published: { label: C.recordPublished, color: "success" },
  Present: { label: C.recordPresent, color: "accent" },
  Pending: { label: C.statePending, color: "warning" },
  NotPublished: { label: C.recordNotPublished, color: "danger" },
};

export function recordBadge(state: DNSRecordState | undefined): { label: MessageDescriptor; color: ChipColor } {
  return RECORD_STATE[state ?? "Pending"] ?? RECORD_STATE.Pending;
}

// The API names records as FQDNs without a trailing dot; the design shows
// them relative to the zone, with @ for the zone itself.
export function relativeRecordName(fqdn: string, zone: string): string {
  if (fqdn === zone) return "@";
  const suffix = `.${zone}`;
  return fqdn.endsWith(suffix) ? fqdn.slice(0, -suffix.length) : fqdn;
}

export function absoluteRecordName(relative: string, zone: string): string {
  const name = relative.trim().toLowerCase().replace(/\.$/, "");
  if (name === "@" || name === "") return name;
  if (name === zone || name.endsWith(`.${zone}`)) return name;
  return `${name}.${zone}`;
}

/** Parses a TTL field: null when blank, NaN when not a whole number in range. */
export function parseTTL(text: string): number | null {
  const trimmed = text.trim();
  if (trimmed === "") return null;
  if (!/^\d+$/.test(trimmed)) return Number.NaN;
  const n = Number(trimmed);
  return n >= DNS_MIN_TTL && n <= DNS_MAX_TTL ? n : Number.NaN;
}

export function dnsErrorText(intl: IntlShape, err: unknown): string {
  return errorTextIntl(intl, err);
}

/** With the DNS CRDs absent every /dns route answers 404 (OD-9 #11). */
export function isDnsDisabled(err: unknown): boolean {
  return err instanceof APIError && err.status === 404;
}

export interface DnsCluster {
  name: string;
  label: string;
}

// useDnsClusters lists the clusters a zone can live in: the registered
// clusters of a standalone control plane, or the panel's own cluster.
export function useDnsClusters() {
  const installation = useInstallation();
  const standalone = installation.data?.standalone === true;
  const registry = useQuery({
    queryKey: ["clusters"],
    queryFn: () => Clusters.list(),
    enabled: standalone,
  });
  const clusters: DnsCluster[] = !installation.isSuccess || (standalone && !registry.isSuccess)
    ? []
    : standalone
      ? (registry.data?.items ?? []).map((c) => ({ name: c.name, label: c.displayName || c.name }))
      : [{ name: "local", label: installation.data.instanceName || "local" }];
  return {
    clusters,
    isPending: installation.isPending || (standalone && registry.isPending),
    error: installation.error ?? (standalone ? registry.error : null),
    refetch: () => {
      void installation.refetch();
      if (standalone) void registry.refetch();
    },
  };
}

export interface ClusterZoneFailure {
  cluster: DnsCluster;
  error: unknown;
}

// useDnsZones loads the zones of every cluster. A cluster that answers 404 has
// no DNS layer; when every cluster does, the list shows "not enabled".
export function useDnsZones(clusters: readonly DnsCluster[], enabled: boolean) {
  const results = useQueries({
    queries: clusters.map((c) => ({
      queryKey: [DNS_ZONES_KEY, c.name],
      queryFn: () => listDNSZones(c.name),
      gcTime: 0,
      refetchInterval: 30_000,
      enabled,
      retry: false,
    })),
  });
  const zones: DNSZoneView[] = [];
  const failures: ClusterZoneFailure[] = [];
  let disabled = 0;
  results.forEach((r, i) => {
    const cluster = clusters[i];
    if (!cluster) return;
    if (enabled && r.isSuccess) {
      // The cluster of a row is the one that was asked, whatever the body says.
      zones.push(...r.data.items.map((z) => ({ ...z, cluster: cluster.name })));
    }
    // A failed refresh withdraws the rows and their mutation controls together.
    if (r.error) {
      if (isDnsDisabled(r.error)) disabled += 1;
      else failures.push({ cluster, error: r.error });
    }
  });
  zones.sort((a, b) => a.zone.localeCompare(b.zone) || a.cluster.localeCompare(b.cluster));
  return {
    zones,
    failures,
    isPending: results.some((r) => r.isPending),
    /** Every cluster answered 404: the DNS layer is off. */
    allDisabled: clusters.length > 0 && disabled === clusters.length,
    /** Clusters whose DNS layer answers, for the add-zone dialog. */
    enabledClusters: clusters.filter((_, i) => enabled && results[i]?.isSuccess),
    refetch: () => results.forEach((r) => void r.refetch()),
  };
}
