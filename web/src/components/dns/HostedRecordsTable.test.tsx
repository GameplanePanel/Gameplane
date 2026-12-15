// Records card of the zone detail page (spec 046, T059): the read-only list
// of a provider zone, and add, edit, delete and import on a hosted zone.
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import type { DNSRecordInput, DNSRecordRow } from "@/types";
import { HostedRecordsTable } from "./HostedRecordsTable";
import { makeHostedZone, makeRecord, makeZone } from "@/test/dnsFactories";

const provider = makeZone();
const hosted = makeHostedZone();

const mx = makeRecord();
const serverA = makeRecord({ id: "aaaaaaaaaaaaaaaa", name: "play.games.example.org", type: "A", ttl: 300, values: ["198.51.100.7"], owner: "gameplane" });
const serverSrv = makeRecord({
  id: "bbbbbbbbbbbbbbbb", name: "_minecraft._tcp.play.games.example.org", type: "SRV", ttl: 300,
  values: ["0 0 31234 play.games.example.org."], owner: "gameplane", state: "Pending",
});

function seedRecords(path: string, rows: DNSRecordRow[]) {
  const state = { rows };
  server.use(http.get(path, () => HttpResponse.json({ items: state.rows })));
  return state;
}

afterEach(() => server.resetHandlers());

describe("HostedRecordsTable", () => {
  it("lists the records Gameplane owns in a provider zone, all read-only", async () => {
    seedRecords("/dns/zones/example-com/records", [
      makeRecord({ id: "1111111111111111", name: "play.example.com", type: "A", ttl: 300, values: ["198.51.100.7"], owner: "gameplane" }),
    ]);
    renderWithQuery(<HostedRecordsTable zone={provider} />);
    const row = await screen.findByTestId("dns-record-row");
    expect(screen.getByRole("region", { name: "Records owned by Gameplane" })).toBeInTheDocument();
    expect(screen.getByText(/Only the records Gameplane created in this zone/)).toBeInTheDocument();
    expect(within(row).getByText("play")).toBeInTheDocument();
    expect(within(row).getByText("198.51.100.7")).toBeInTheDocument();
    expect(within(row).getByText("Gameplane")).toBeInTheDocument();
    expect(within(row).getByText("Published")).toBeInTheDocument();
    expect(within(row).getByText("Read-only")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add record" })).toBeNull();
  });

  it("shows the owning server under the Gameplane chip", async () => {
    seedRecords("/dns/zones/example-com/records", [
      makeRecord({ id: "1111111111111111", name: "play.example.com", type: "A", ttl: 300, values: ["198.51.100.7"], owner: "gameplane", server: "mc-survival" }),
    ]);
    renderWithQuery(<HostedRecordsTable zone={provider} />);
    const row = await screen.findByTestId("dns-record-row");
    expect(within(row).getByText("Gameplane")).toBeInTheDocument();
    expect(within(row).getByText("mc-survival")).toBeInTheDocument();
  });

  it("says so when a provider zone has no Gameplane records", async () => {
    seedRecords("/dns/zones/example-com/records", []);
    renderWithQuery(<HostedRecordsTable zone={provider} />);
    expect(await screen.findByText("Gameplane has not created any records in this zone yet.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Import zone file" })).toBeNull();
  });

  it("shows the load error with Retry", async () => {
    let calls = 0;
    server.use(http.get("/dns/zones/example-com/records", () => {
      calls += 1;
      return calls === 1 ? new HttpResponse("boom", { status: 500 }) : HttpResponse.json({ items: [] });
    }));
    renderWithQuery(<HostedRecordsTable zone={provider} />);
    expect(await screen.findByText("boom")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Gameplane has not created any records in this zone yet.")).toBeInTheDocument();
  });

  it("withdraws a destructive confirmation when the records read is denied", async () => {
    const path = "/dns/zones/games-example-org/records";
    seedRecords(path,[mx]);
    const {client} = renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await userEvent.click(await screen.findByRole("button",{name:"Delete MX record @"}));
    await screen.findByRole("alertdialog");
    server.use(http.get(path, () => new HttpResponse("forbidden",{status:403})));
    await act(async () => { await client.refetchQueries({queryKey:["dns-records"]}); });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByTestId("dns-record-row")).toBeNull();
    seedRecords(path,[mx]);
    await act(async () => { await client.refetchQueries({queryKey:["dns-records"]}); });
    await screen.findByTestId("dns-record-row");
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("lets admin records of a hosted zone be edited and deleted, and keeps server records read-only", async () => {
    seedRecords("/dns/zones/games-example-org/records", [mx, serverA, serverSrv]);
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    const rows = await screen.findAllByTestId("dns-record-row");
    expect(rows).toHaveLength(3);
    expect(within(rows[0]!).getByText("@")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("Admin")).toBeInTheDocument();
    expect(within(rows[0]!).getByRole("button", { name: "Edit MX record @" })).toBeInTheDocument();
    expect(within(rows[0]!).getByRole("button", { name: "Delete MX record @" })).toBeInTheDocument();
    expect(within(rows[1]!).getByText("Read-only")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("_minecraft._tcp.play")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("Pending")).toBeInTheDocument();
    // Admin records exist, so the one-time import is no longer offered.
    expect(screen.queryByRole("button", { name: "Import zone file" })).toBeNull();
  });

  it("offers the import beside Add record while a hosted zone holds only server records", async () => {
    seedRecords("/dns/zones/games-example-org/records", [serverA]);
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await screen.findByTestId("dns-record-row");
    expect(screen.getByRole("button", { name: "Import zone file" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add record" })).toBeInTheDocument();
  });

  it("adds a record", async () => {
    const state = seedRecords("/dns/zones/games-example-org/records", [mx]);
    let body: DNSRecordInput | null = null;
    server.use(http.post("/dns/zones/games-example-org/records", async ({ request }) => {
      body = (await request.json()) as DNSRecordInput;
      const row = makeRecord({ id: "cccccccccccccccc", name: "mail.games.example.org", type: "A", ttl: 300, values: ["198.51.100.20"] });
      state.rows = [...state.rows, row];
      return HttpResponse.json(row, { status: 201 });
    }));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await screen.findByTestId("dns-record-row");
    await userEvent.click(screen.getByRole("button", { name: "Add record" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Name"), "mail");
    await userEvent.type(within(dialog).getByLabelText("Values"), "198.51.100.20");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add record" }));
    await waitFor(() => expect(body).toEqual({ name: "mail.games.example.org", type: "A", ttl: 0, values: ["198.51.100.20"] }));
    await waitFor(() => expect(screen.getAllByTestId("dns-record-row")).toHaveLength(2));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("edits a record through PUT on its id, and shows a refusal in the dialog", async () => {
    seedRecords("/dns/zones/games-example-org/records", [mx]);
    let calls = 0;
    let body: DNSRecordInput | null = null;
    server.use(http.put("/dns/zones/games-example-org/records/0123456789abcdef", async ({ request }) => {
      calls += 1;
      if (calls === 1) return new HttpResponse("ttl must be between 60 and 86400 seconds", { status: 422 });
      body = (await request.json()) as DNSRecordInput;
      return HttpResponse.json({ ...mx, ttl: 7200 });
    }));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit MX record @" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save record" }));
    expect(await within(dialog).findByText("ttl must be between 60 and 86400 seconds")).toBeInTheDocument();
    await userEvent.clear(within(dialog).getByLabelText("TTL"));
    await userEvent.type(within(dialog).getByLabelText("TTL"), "7200");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save record" }));
    await waitFor(() => expect(body).toEqual({ name: "@", type: "MX", ttl: 7200, values: ["10 mail.example.org."] }));
  });

  it("deletes a record after confirmation", async () => {
    const state = seedRecords("/dns/zones/games-example-org/records", [mx, serverA]);
    let deleted = "";
    server.use(http.delete("/dns/zones/games-example-org/records/:id", ({ params }) => {
      deleted = String(params.id);
      state.rows = state.rows.filter((r) => r.id !== params.id);
      return new HttpResponse(null, { status: 204 });
    }));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await userEvent.click(await screen.findByRole("button", { name: "Delete MX record @" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Delete MX record @?")).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete record" }));
    await waitFor(() => expect(deleted).toBe("0123456789abcdef"));
    await waitFor(() => expect(screen.getAllByTestId("dns-record-row")).toHaveLength(1));
  });

  it("shows a refused delete on the card", async () => {
    seedRecords("/dns/zones/games-example-org/records", [mx]);
    server.use(http.delete("/dns/zones/games-example-org/records/:id", () => new HttpResponse("owned by gameplane", { status: 403 })));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await userEvent.click(await screen.findByRole("button", { name: "Delete MX record @" }));
    await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete record" }));
    expect(await screen.findByText("owned by gameplane")).toBeInTheDocument();
  });

  it("offers Add record and Import zone file in the empty state, and imports once", async () => {
    const state = seedRecords("/dns/zones/games-example-org/records", []);
    let sent = "";
    let contentType = "";
    server.use(http.post("/dns/zones/games-example-org/import", async ({ request }) => {
      sent = await request.text();
      contentType = request.headers.get("content-type") ?? "";
      state.rows = [mx];
      return HttpResponse.json({ parsed: 1, ignored: 2, rejected: [{ line: 9, text: "@ IN SPF x", reason: "Record type SPF is not supported." }] });
    }));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    expect(await screen.findByText("No records yet")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add record" })).toHaveLength(2);
    await userEvent.click(screen.getByRole("button", { name: "Import zone file" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Zone file"), { target: { value: "@ IN MX 10 mail.example.org.\n" } });
    await userEvent.click(within(dialog).getByRole("button", { name: "Import" }));
    const result = await screen.findByText("Zone file imported");
    expect(result).toBeInTheDocument();
    expect(sent).toBe("@ IN MX 10 mail.example.org.\n");
    expect(contentType).toContain("text/plain");
    expect(screen.getByText("line 9: @ IN SPF x")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByTestId("dns-record-row")).toBeInTheDocument();
  });

  it("shows a refused import inside the dialog", async () => {
    seedRecords("/dns/zones/games-example-org/records", []);
    server.use(http.post("/dns/zones/games-example-org/import", () => new HttpResponse("a line collides with a server record", { status: 409 })));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await userEvent.click(await screen.findByRole("button", { name: "Import zone file" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Zone file"), { target: { value: "play IN A 198.51.100.7\n" } });
    await userEvent.click(within(dialog).getByRole("button", { name: "Import" }));
    expect(await within(dialog).findByText("a line collides with a server record")).toBeInTheDocument();
  });
  it("renames a record through PUT on its old id", async () => {
    const state = seedRecords("/dns/zones/games-example-org/records", [mx]);
    const puts: Array<{ id: string; body: DNSRecordInput }> = [];
    server.use(http.put("/dns/zones/games-example-org/records/:id", async ({ params, request }) => {
      const body = (await request.json()) as DNSRecordInput;
      puts.push({ id: String(params.id), body });
      const renamed = { ...mx, id: "dddddddddddddddd", name: body.name };
      state.rows = [renamed];
      return HttpResponse.json(renamed);
    }));
    renderWithQuery(<HostedRecordsTable zone={hosted} />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit MX record @" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.clear(within(dialog).getByLabelText("Name"));
    await userEvent.type(within(dialog).getByLabelText("Name"), "mail");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save record" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    // The id in the path is the one the row had before the rename.
    expect(puts[0]).toEqual({
      id: "0123456789abcdef",
      body: { name: "mail.games.example.org", type: "MX", ttl: 3600, values: ["10 mail.example.org."] },
    });
    expect(await screen.findByRole("button", { name: "Edit MX record mail" })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows an admin record and a server record that share name, type and id as two rows", async () => {
    const errors = vi.spyOn(console, "error").mockImplementation(() => undefined);
    try {
      const sameId = "aaaaaaaaaaaaaaaa";
      const adminA = makeRecord({ id: sameId, name: "play.games.example.org", type: "A", ttl: 300, values: ["203.0.113.9"], owner: "admin" });
      const state = seedRecords("/dns/zones/games-example-org/records", [adminA, serverA]);
      let deleted = "";
      server.use(http.delete("/dns/zones/games-example-org/records/:id", ({ params }) => {
        deleted = String(params.id);
        state.rows = [serverA];
        return new HttpResponse(null, { status: 204 });
      }));
      renderWithQuery(<HostedRecordsTable zone={hosted} />);
      const rows = await screen.findAllByTestId("dns-record-row");
      expect(rows).toHaveLength(2);
      expect(within(rows[0]!).getByText("203.0.113.9")).toBeInTheDocument();
      expect(within(rows[0]!).getByText("Admin")).toBeInTheDocument();
      expect(within(rows[1]!).getByText("198.51.100.7")).toBeInTheDocument();
      expect(within(rows[1]!).getByText("Read-only")).toBeInTheDocument();
      // React and the table collection both complain on console.error about a repeated key.
      expect(errors.mock.calls.flat().filter((arg) => typeof arg === "string" && /same key|duplicate/i.test(arg))).toEqual([]);
      // The API still gets the bare record id.
      await userEvent.click(within(rows[0]!).getByRole("button", { name: "Delete A record play" }));
      await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete record" }));
      await waitFor(() => expect(deleted).toBe(sameId));
      await waitFor(() => expect(screen.getAllByTestId("dns-record-row")).toHaveLength(1));
    } finally {
      errors.mockRestore();
    }
  });
});
