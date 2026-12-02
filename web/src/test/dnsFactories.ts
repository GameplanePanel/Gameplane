// Factories of the DNS tests (spec 046): zones and record rows as the /dns API
// returns them. A new file beside factories.ts, which is left as it is.
import type { DNSRecordRow, DNSZoneView } from "@/types";

export function makeZone(over: Partial<DNSZoneView> = {}): DNSZoneView {
  return {
    name: "example-com",
    zone: "example.com",
    kind: "Provider",
    provider: "cloudflare",
    state: "Connected",
    message: "",
    lastSyncTime: new Date(Date.now() - 2 * 60 * 1000).toISOString(),
    ownedRecords: 12,
    credentialsSet: true,
    defaultTTL: 300,
    paused: false,
    cluster: "local",
    ...over,
  };
}

export function makeHostedZone(over: Partial<DNSZoneView> = {}): DNSZoneView {
  return makeZone({
    name: "games-example-org",
    zone: "games.example.org",
    kind: "Hosted",
    provider: undefined,
    ownedRecords: 27,
    serial: 2026112703,
    hosted: {
      soa: { mname: "ns1.example.net", rname: "hostmaster.example.org", refresh: 3600, retry: 600, expire: 1209600, minimum: 300 },
      nameservers: ["ns1.example.net", "ns2.example.net"],
      secondaries: [
        { address: "203.0.113.10/32", tsigSecretRef: "tsig-games" },
        { address: "203.0.113.11/32", tsigSecretRef: "tsig-games" },
      ],
    },
    ...over,
  });
}

export function makeRecord(over: Partial<DNSRecordRow> = {}): DNSRecordRow {
  return {
    id: "0123456789abcdef",
    name: "games.example.org",
    type: "MX",
    ttl: 3600,
    values: ["10 mail.example.org."],
    owner: "admin",
    state: "Published",
    ...over,
  };
}
