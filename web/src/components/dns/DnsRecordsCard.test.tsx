// "DNS records" card of the server Networking tab (spec 046, T060): each
// state of the approved design.
import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import type { DNSRecordStatus } from "@/types";
import { DnsRecordsCard, handoverRecord, showsDnsRecords } from "./DnsRecordsCard";

const A: DNSRecordStatus = { name: "play.example.com", type: "A", zone: "example.com", state: "Published", appliedValues: ["198.51.100.7"] };
const AAAA: DNSRecordStatus = { name: "play.example.com", type: "AAAA", zone: "example.com", state: "Published", appliedValues: ["2001:db8::7"] };
const SRV: DNSRecordStatus = { name: "_minecraft._tcp.play.example.com", type: "SRV", zone: "example.com", state: "Published", appliedValues: ["0 0 31234 play.example.com."] };

describe("showsDnsRecords", () => {
  it("shows the card when publishing is off or the operator reported something", () => {
    expect(showsDnsRecords(false, undefined)).toBe(true);
    expect(showsDnsRecords(true, undefined)).toBe(false);
    expect(showsDnsRecords(true, {})).toBe(false);
    expect(showsDnsRecords(true, { records: [] })).toBe(false);
    expect(showsDnsRecords(true, { reason: "Not published: no connected zone for play.other.net" })).toBe(true);
    expect(showsDnsRecords(true, { records: [A] })).toBe(true);
  });
});

describe("handoverRecord", () => {
  it("is the address record that is present but not owned", () => {
    expect(handoverRecord([A, SRV])).toBeUndefined();
    const present = { ...A, state: "Present" as const };
    expect(handoverRecord([present, SRV])).toBe(present);
    // A present SRV record is not an address record.
    expect(handoverRecord([A, { ...SRV, state: "Present" }])).toBeUndefined();
  });
});

describe("DnsRecordsCard", () => {
  it("lists published records with their values and the zone", () => {
    render(<DnsRecordsCard publish status={{ records: [A, AAAA, SRV] }} />);
    const rows = screen.getAllByTestId("dns-record-status");
    expect(rows).toHaveLength(3);
    expect(within(rows[0]!).getByText("A")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("play.example.com")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("198.51.100.7")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("Published")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("_minecraft._tcp.play.example.com")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("0 0 31234 play.example.com.")).toBeInTheDocument();
    expect(screen.getByText("Published through zone example.com")).toBeInTheDocument();
    expect(screen.queryByTestId("dns-handover-note")).toBeNull();
  });

  it("shows why a record is pending or not published", () => {
    render(
      <DnsRecordsCard
        publish
        status={{
          records: [
            A,
            { ...AAAA, state: "Pending", reason: "Pending: provider not accepting changes since 14:02" },
            { name: SRV.name, type: "SRV", zone: "example.com", state: "NotPublished", reason: "Not published: public port unknown" },
          ],
        }}
      />,
    );
    const rows = screen.getAllByTestId("dns-record-status");
    expect(within(rows[1]!).getByText("Pending")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("Pending: provider not accepting changes since 14:02")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("Not published")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("Not published: public port unknown")).toBeInTheDocument();
  });

  it("treats a record without a state as pending, with no reason line", () => {
    render(<DnsRecordsCard publish status={{ records: [{ name: "play.example.com", type: "A" }] }} />);
    const row = screen.getByTestId("dns-record-status");
    expect(within(row).getByText("Pending")).toBeInTheDocument();
    expect(screen.queryByText(/Published through zone/)).toBeNull();
  });

  it("explains the ExternalDNS hand-over when the address record is present but not owned", () => {
    render(<DnsRecordsCard publish status={{ records: [{ ...A, state: "Present" }, SRV] }} />);
    const rows = screen.getAllByTestId("dns-record-status");
    expect(within(rows[0]!).getByText("Present")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("Present (not owned by Gameplane)")).toBeInTheDocument();
    const note = screen.getByTestId("dns-handover-note");
    expect(within(note).getByText("ExternalDNS also publishes play.example.com")).toBeInTheDocument();
    expect(within(note).getByText(/Stop ExternalDNS managing example.com/)).toBeInTheDocument();
    expect(within(note).getByText("Remove the ExternalDNS record for play.example.com at the provider.")).toBeInTheDocument();
    expect(within(note).getAllByRole("listitem")).toHaveLength(3);
  });

  it("uses the operator's reason for a present record, and a zone-less first step", () => {
    render(<DnsRecordsCard publish status={{ records: [{ name: "play.example.com", type: "A", state: "Present", reason: "Present: managed elsewhere" }] }} />);
    expect(screen.getByText("Present: managed elsewhere")).toBeInTheDocument();
    expect(screen.getByText(/Stop ExternalDNS managing this domain/)).toBeInTheDocument();
  });

  it("shows the reason when nothing is published", () => {
    render(<DnsRecordsCard publish status={{ reason: "Not published: no connected zone for play.other.net" }} />);
    expect(screen.getByText("Not published: no connected zone for play.other.net")).toBeInTheDocument();
    expect(screen.getByText("The hostname is still written as an ExternalDNS hint on the Service, as before.")).toBeInTheDocument();
    expect(screen.queryByTestId("dns-record-status")).toBeNull();
  });

  it("adds the overall reason under the records when both are reported", () => {
    render(<DnsRecordsCard publish status={{ records: [A], reason: "Not published: public port unknown" }} />);
    expect(screen.getByText("Not published: public port unknown")).toBeInTheDocument();
    expect(screen.getByText("Published through zone example.com")).toBeInTheDocument();
  });

  it("says publishing is off, whatever the status still holds", () => {
    render(<DnsRecordsCard publish={false} status={{ records: [A] }} />);
    expect(screen.getByText("Publishing is off for this server")).toBeInTheDocument();
    expect(screen.getByText(/Turn publishing on to create them again/)).toBeInTheDocument();
    expect(screen.queryByTestId("dns-record-status")).toBeNull();
  });

  it("renders nothing when publishing is on and nothing was reported", () => {
    const { container } = render(<DnsRecordsCard publish status={undefined} />);
    expect(container).toBeEmptyDOMElement();
  });
  it("lists two records that share type and name, one per zone", () => {
    const errors = vi.spyOn(console, "error").mockImplementation(() => undefined);
    try {
      const inner: DNSRecordStatus = { ...A, zone: "play.example.com", appliedValues: ["203.0.113.9"] };
      render(<DnsRecordsCard publish status={{ records: [A, inner] }} />);
      const rows = screen.getAllByTestId("dns-record-status");
      expect(rows).toHaveLength(2);
      expect(within(rows[0]!).getByText("198.51.100.7")).toBeInTheDocument();
      expect(within(rows[1]!).getByText("203.0.113.9")).toBeInTheDocument();
      expect(errors.mock.calls.flat().filter((arg) => typeof arg === "string" && /same key/i.test(arg))).toEqual([]);
    } finally {
      errors.mockRestore();
    }
  });
});
