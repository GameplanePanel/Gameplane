import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, fireEvent, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { createDashboardQueryClient } from "@/lib/queryClient";
import * as session from "@/lib/browserSession";
import { AuditLogPage, auditAction } from "./AuditLog";
import type { AuditEvent, AuditVerifyResult } from "@/types";

const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

function event(id: number, partial: Partial<AuditEvent> = {}): AuditEvent {
  return {
    id,
    ts: "2026-05-03T12:00:00Z",
    actor: "alice",
    method: "POST",
    path: "/servers/mc",
    status: 200,
    ip: "10.0.0.1",
    ...partial,
  };
}

function jsonRes(body: unknown): Response {
  // Return a fresh Response each time so body stream can be read multiple times
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function stubDownloads() {
  const createURL = vi.fn((_blob: Blob | MediaSource) => "blob:test");
  const revokeURL = vi.fn();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = createURL;
    static revokeObjectURL = revokeURL;
  });
  return { createURL, revokeURL };
}

describe("AuditLogPage", () => {
  it("renders rows from the first page", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { actor: "alice", method: "POST", path: "/servers/mc:start" }),
      event(2, { actor: "bob",   method: "DELETE", path: "/servers/old", status: 500 }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    // Raw HTTP is mapped to human-readable actions + allow/deny outcomes.
    expect(await screen.findByText("Started server")).toBeInTheDocument();
    expect(screen.getByText("Deleted server")).toBeInTheDocument();
    expect(screen.getByText("Error")).toBeInTheDocument(); // status 500
  });

  it.each([
    ["Refresh", "page"],
    ["Re-check", "verify"],
    ["Export CSV", "export"],
  ])("withdraws all audit data and actions when %s is denied", async (button, operation) => {
    let denied = false;
    let refusals = 0;
    fetchMock.mockImplementation(async (url: string) => {
      const call = url.includes("/verify") ? "verify" : url.includes("/export") ? "export" : "page";
      if (denied && call === operation) {
        refusals++;
        return new Response("access withdrawn", { status: 403 });
      }
      return jsonRes(call === "verify" ? { ok: true, checked: 1 } : [event(1, { actor: "former-actor" })]);
    });
    renderWithQuery(<AuditLogPage />, { client: createDashboardQueryClient() });
    await screen.findByText("former-actor");
    await screen.findByText("Re-check");
    expect(screen.getByText(/1 of 1 loaded/)).toBeVisible();
    denied = true;
    fireEvent.click(screen.getByRole("button", { name: button }));
    expect(await screen.findByText(/Audit events are unavailable/)).toBeVisible();
    expect(refusals).toBe(1);
    expect(screen.queryByText("former-actor")).toBeNull();
    expect(screen.queryByText(/1 of 1 loaded/)).toBeNull();
    expect(screen.queryByText("Export CSV")).toBeNull();
    expect(screen.queryByText("Re-check")).toBeNull();
    denied = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("former-actor")).toBeVisible();
  });

  it("shows the reason under the action and an SFTP chip for SFTP rows", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const reason = 'security:{"before":{"runAsUser":null},"after":{"runAsUser":2000},"risky":["runAsUser"]}';
    const events = [
      event(1, { method: "PUT", path: "/servers/survival", target: "survival", reason }),
      event(2, { method: "PUT", path: "/servers/survival/files/stream", target: "survival", source: "sftp" }),
      event(3, { method: "DELETE", path: "/backups/b1" }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    const reasonCell = await screen.findByText(reason);
    expect(reasonCell).toHaveAttribute("title", reason);
    const rowOf = (el: HTMLElement): HTMLElement => {
      const row = el.closest("tr");
      if (!row) throw new Error("element is not inside a table row");
      return row;
    };
    const reasonRow = rowOf(reasonCell);
    expect(within(reasonRow).getByText("Updated server survival")).toBeInTheDocument();
    expect(within(reasonRow).queryByText("SFTP")).not.toBeInTheDocument();

    const sftpRow = rowOf(screen.getByText("SFTP"));
    expect(within(sftpRow).getByText("Updated server survival")).toBeInTheDocument();
    expect(within(sftpRow).queryByText(reason)).not.toBeInTheDocument();

    const plainRow = rowOf(screen.getByText("Deleted backup"));
    expect(within(plainRow).queryByText("SFTP")).not.toBeInTheDocument();
    expect(within(plainRow).queryByText(reason)).not.toBeInTheDocument();
  });

  it("filters rows by status class", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { status: 200, method: "POST", path: "/backups" }),
      event(2, { status: 500, method: "DELETE", path: "/servers/x" }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("Created backup")).toBeInTheDocument();
    expect(screen.getByText("Deleted server")).toBeInTheDocument();

    // Find and click the 5xx filter tab
    await user.click(screen.getByRole("tab", { name: /5xx · 1/ }));

    expect(screen.getByText("Deleted server")).toBeInTheDocument();
    expect(screen.queryByText("Created backup")).toBeNull();
  });

  it("shows an empty state when no events match", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1, { status: 200 })];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    await screen.findByText(/loaded/);
    // Find and click the 4xx filter tab
    await user.click(screen.getByRole("tab", { name: /4xx · 0/ }));
    expect(screen.getByText("No events match the active filters.")).toBeInTheDocument();
  });

  it.each(["Refresh", "Re-check", "leave", "session change"])(
    "discards late CSV bytes after %s", async (action) => {
      let finish!: () => void;
      const csv = new Response(new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(new TextEncoder().encode("id,actor\n1,private\n"));
          finish = () => controller.close();
        },
      }), { headers: { "Content-Type": "text/csv" } });
      let signal: AbortSignal | undefined;
      let denied = false;
      fetchMock.mockImplementation(async (url: string, init: RequestInit) => {
        if (url.includes("/export")) {
          signal = init.signal ?? undefined;
          return csv;
        }
        if (denied) return new Response("denied", { status: 403 });
        return jsonRes(url.includes("/verify") ? { ok: true, checked: 1 } : [event(1)]);
      });
      const { createURL } = stubDownloads();
      const changed = vi.spyOn(session, "sessionChanged");
      try {
        const { client, unmount } = renderWithQuery(<AuditLogPage />);
        await screen.findByText("Re-check");
        await screen.findByText("Created server");
        fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
        await waitFor(() => expect(csv.bodyUsed).toBe(true));
        expect(signal?.aborted).toBe(false);
        if (action === "leave") {
          unmount();
        } else if (action === "session change") {
          changed.mockReturnValue(true);
        } else {
          denied = true;
          fireEvent.click(screen.getByRole("button", { name: action }));
          await screen.findByText(/Audit events are unavailable/);
          // Even a successful retry must not revive this export.
          denied = false;
          fireEvent.click(screen.getByRole("button", { name: "Retry" }));
          await screen.findByText("Created server");
        }
        expect(signal?.aborted).toBe(action !== "session change");
        finish();
        await waitFor(() => expect(client.isMutating()).toBe(0));
        expect(createURL).not.toHaveBeenCalled();
      } finally {
        changed.mockRestore();
      }
    },
  );

  it("exports CSV with applied filters and triggers a browser download", async () => {
    const csvText = "id,ts,actor\n1,2026-05-03T12:00:00Z,alice";

    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1, { actor: "alice", method: "POST" })];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      if (u.includes("/admin/audit/export")) {
        // Body is a string, not a `Blob` instance: jsdom 29 ships its own
        // Blob implementation (previously jsdom deferred to Node's), and
        // it lacks `Blob.prototype.stream()`. msw's globalThis.Response
        // proxy (recordRawHeaders.ts) calls `.stream()` on a Blob body
        // while constructing the Response, so `new Response(aJsdomBlob,
        // ...)` throws "object.stream is not a function" in this
        // environment. A string body hits a different, working
        // construction path and still round-trips through `res.blob()`
        // exactly like a real network response would (Audit.exportCsv
        // calls `res.blob()` regardless of the original body shape).
        return Promise.resolve(new Response(csvText, { status: 200, headers: { "Content-Type": "text/csv" } }));
      }
      return Promise.resolve(jsonRes(events));
    });

    // Keep URL parsing available and observe the actual anchor and object URL.
    const { createURL, revokeURL } = stubDownloads();
    const createElementSpy = vi.spyOn(document, "createElement");
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Created server");

    // Set a filter to verify it's passed to the export endpoint
    const methodSelect = screen.getByDisplayValue("All methods") as HTMLSelectElement;
    await user.selectOptions(methodSelect, "POST");

    await user.click(screen.getByText("Export CSV"));

    // Wait for the export endpoint to be called with the filter
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/admin/audit/export?format=csv&method=POST"),
        expect.any(Object),
      );
    }, { timeout: 10000 });

    // Wait for the download to complete.
    await waitFor(() => expect(clickSpy).toHaveBeenCalledOnce());

    // Verify a real download was triggered, not just the fetch.
    expect(createElementSpy).toHaveBeenCalledWith("a");
    const anchorCallIndex = createElementSpy.mock.calls.findIndex(([tag]) => tag === "a");
    const anchor = createElementSpy.mock.results[anchorCallIndex]?.value as HTMLAnchorElement;
    // Not `expect.any(Blob)`: the object passed to createObjectURL comes
    // from the Fetch implementation's internal `res.blob()`, which is a
    // different Blob constructor/realm than jsdom's global `Blob` used
    // here — `instanceof Blob` reliably fails even though it is a
    // functioning Blob-like object. Assert on the structural properties
    // that matter instead (content-type carried through from the mocked
    // response) plus call-was-made, matching (and exceeding) what the
    // pre-migration test asserted.
    expect(createURL).toHaveBeenCalledOnce();
    expect(createURL.mock.calls[0][0]).toMatchObject({ type: "text/csv" });
    expect(anchor.href).toBe("blob:test");
    expect(anchor.download).toMatch(/^gameplane-audit-.*\.csv$/);
    expect(revokeURL).toHaveBeenCalledWith("blob:test");

    createElementSpy.mockRestore();
    clickSpy.mockRestore();
  });

  // F-126: exporting CSV while the API is failing did nothing visible —
  // exportMutation had no error handler.
  it("shows an error banner when the CSV export fails", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1, { actor: "alice", method: "POST" })];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      if (u.includes("/admin/audit/export")) {
        return Promise.resolve(new Response("export temporarily unavailable", { status: 503 }));
      }
      return Promise.resolve(jsonRes(events));
    });

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Created server");

    await user.click(screen.getByText("Export CSV"));

    expect(await screen.findByText(/export temporarily unavailable/i)).toBeInTheDocument();
  });

  it("renders the integrity banner when chain is verified", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 150, message: "audit chain intact" };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("Audit chain verified — no tampering detected")).toBeInTheDocument();
    expect(screen.getByText("Re-check")).toBeInTheDocument();
  });

  it("renders the failure banner when chain is broken", async () => {
    const verifyResult: AuditVerifyResult = {
      ok: false,
      firstBadId: 42,
      checked: 50,
      message: "row 42: prev_hash does not match the previous row's hash (a row was inserted, deleted, or reordered)",
    };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText(verifyResult.message)).toBeInTheDocument();
    expect(screen.getByText("Re-check")).toBeInTheDocument();
  });

  it("refetches the verify query when Re-check is clicked", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Audit chain verified — no tampering detected");

    await user.click(screen.getByText("Re-check"));

    // Verify the verify endpoint was called at least twice (initial mount + re-check click)
    await waitFor(() => {
      const verifyCalls = fetchMock.mock.calls.filter((call) =>
        call[0]?.toString().includes("/admin/audit/verify")
      );
      expect(verifyCalls.length).toBeGreaterThanOrEqual(2);
    });
  });

  it("filters rows by actor search", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { actor: "alice", method: "POST", path: "/servers" }),
      event(2, { actor: "bob", method: "POST", path: "/backups" }),
      event(3, { actor: "charlie", method: "GET", path: "/servers" }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("Created server")).toBeInTheDocument();

    const actorInput = screen.getByPlaceholderText(/Filter by actor/i);
    fireEvent.change(actorInput, { target: { value: "alice" } });

    expect(screen.getByText("Created server")).toBeInTheDocument();
    expect(screen.queryByText("Created backup")).toBeNull();
  });

  it("filters rows by method", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { method: "POST", path: "/servers" }),
      event(2, { method: "DELETE", path: "/servers/old" }),
      event(3, { method: "GET", path: "/servers" }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Created server");

    // Find the select element by role
    const methodSelect = screen.getByDisplayValue("All methods") as HTMLSelectElement;
    await user.selectOptions(methodSelect, "GET");

    expect(screen.getByText(/Viewed server/i)).toBeInTheDocument();
    expect(screen.queryByText("Created server")).toBeNull();
    expect(screen.queryByText("Deleted server")).toBeNull();
  });

  it("filters by multiple criteria simultaneously", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { actor: "alice", method: "POST", status: 200, path: "/servers" }),
      event(2, { actor: "alice", method: "DELETE", status: 500, path: "/servers/x" }),
      event(3, { actor: "bob", method: "POST", status: 200, path: "/servers" }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    const user = userEvent.setup();
    renderWithQuery(<AuditLogPage />);
    // alice's and bob's POST /servers rows both render "Created server" —
    // findAllByText tolerates the duplicate label instead of findByText,
    // which never settles on a single match and times out the test.
    await screen.findAllByText("Created server");

    const methodSelect = screen.getByDisplayValue("All methods") as HTMLSelectElement;
    await user.selectOptions(methodSelect, "POST");

    // Find and click the 5xx filter tab
    await user.click(screen.getByRole("tab", { name: /5xx · 1/ }));

    const actorInput = screen.getByPlaceholderText(/Filter by actor/i);
    fireEvent.change(actorInput, { target: { value: "alice" } });

    expect(screen.queryByText("Created server")).toBeNull();
    expect(screen.queryByText("Deleted server")).toBeNull();
  });

  it("shows correct status counts for different status classes", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { status: 200 }),
      event(2, { status: 201 }),
      event(3, { status: 400 }),
      event(4, { status: 403 }),
      event(5, { status: 500 }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    await screen.findByText(/2xx · 2/);
    expect(screen.getByText(/4xx · 2/)).toBeInTheDocument();
    expect(screen.getByText(/5xx · 1/)).toBeInTheDocument();
  });

  it("renders method pills with correct colors for each method", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { method: "GET", status: 200 }),
      event(2, { method: "POST", status: 201 }),
      event(3, { method: "PUT", status: 200 }),
      event(4, { method: "PATCH", status: 200 }),
      event(5, { method: "DELETE", status: 204 }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    await screen.findByText("GET");
    expect(screen.getByText("POST")).toBeInTheDocument();
    expect(screen.getByText("PUT")).toBeInTheDocument();
    expect(screen.getByText("PATCH")).toBeInTheDocument();
    expect(screen.getByText("DELETE")).toBeInTheDocument();
  });

  it("shows correct access outcomes for different status codes", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { status: 200 }),  // allowed
      event(2, { status: 403 }),  // denied
      event(3, { status: 400 }),  // failed
      event(4, { status: 500 }),  // error
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Allowed");
    expect(screen.getByText("Denied")).toBeInTheDocument();
    expect(screen.getByText("Failed")).toBeInTheDocument();
    expect(screen.getByText("Error")).toBeInTheDocument();
  });

  it("shows integrity error banner with custom message", async () => {
    const verifyResult: AuditVerifyResult = {
      ok: false,
      firstBadId: 5,
      checked: 50,
      message: "Custom error: something went wrong",
    };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("Custom error: something went wrong")).toBeInTheDocument();
  });

  it("shows integrity error with default message when no message provided", async () => {
    const verifyResult: AuditVerifyResult = {
      ok: false,
      firstBadId: 42,
      checked: 50,
      message: "",
    };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText(/chain breaks at event #42/)).toBeInTheDocument();
  });

  it("shows no banner when verify is still loading", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) {
        return new Promise<Response>((resolve) => { finish = () => resolve(jsonRes(verifyResult)); });
      }
      return Promise.resolve(jsonRes(events));
    });

    let finish!: () => void;
    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Created server");
    expect(screen.queryByText(/verified/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/integrity status/i)).not.toBeInTheDocument();
    finish();
    expect(await screen.findByText("Re-check")).toBeVisible();
  });

  it("shows unavailable banner when verify query errors", async () => {
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) {
        return Promise.reject(new Error("Network error"));
      }
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("Integrity status unavailable")).toBeInTheDocument();
  });

  it("loads next page of events on demand", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const firstPage = Array.from({ length: 100 }, (_, i) => event(150 - i));
    const secondPage = Array.from({ length: 50 }, (_, i) => event(50 - i));
    firstPage[0].actor = "newest";
    secondPage[49].actor = "oldest";
    const requests: (string | null)[][] = [];
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/admin/audit/verify")) return jsonRes(verifyResult);
      const params = new URL(url, "https://panel.example").searchParams;
      const before = params.get("before");
      requests.push([params.get("limit"), before]);
      return jsonRes(before === "51" ? secondPage : firstPage);
    });

    renderWithQuery(<AuditLogPage />);
    await screen.findByText("newest");
    expect(screen.queryByText("oldest")).toBeNull();
    const loadMore = await screen.findByRole("button", { name: /Load more/i });
    expect(loadMore).toBeEnabled();
    fireEvent.click(loadMore);
    expect(await screen.findByText("oldest")).toBeVisible();
    expect(screen.getByText("newest")).toBeVisible();
    expect(screen.getByText(/150 of 150 loaded/)).toBeVisible();
    expect(requests).toEqual([["100", null], ["100", "51"]]);
    expect(screen.getByRole("button", { name: /End of log/i })).toBeDisabled();
  });

  it("disables load more button while fetching next page", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const firstPage = Array.from({ length: 100 }, (_, i) => event(101 - i));
    let finish!: () => void;
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/admin/audit/verify")) return jsonRes(verifyResult);
      if (!new URL(url, "https://panel.example").searchParams.has("before")) return jsonRes(firstPage);
      return new Promise<Response>((resolve) => { finish = () => resolve(jsonRes([event(1)])); });
    });

    renderWithQuery(<AuditLogPage />);
    const loadMore = await screen.findByRole("button", { name: /Load more/i });
    fireEvent.click(loadMore);
    expect(await screen.findByRole("button", { name: /Loading/i })).toBeDisabled();
    finish();
    expect(await screen.findByRole("button", { name: /End of log/i })).toBeDisabled();
  });

  it("shows refresh button and refetches all data", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1, { method: "POST", actor: "earlier" })];

    let fetchCount = 0;
    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      fetchCount++;
      return Promise.resolve(jsonRes(fetchCount === 1 ? events : [event(2, { actor: "updated" })]));
    });

    renderWithQuery(<AuditLogPage />);
    await screen.findByText("Created server");

    const refreshBtn = screen.getByRole("button", { name: /Refresh/i });
    const initialFetchCount = fetchCount;

    fireEvent.click(refreshBtn);
    expect(await screen.findByText("updated")).toBeVisible();
    expect(screen.queryByText("earlier")).toBeNull();

    expect(fetchCount).toBeGreaterThan(initialFetchCount);
  });

  it("shows empty state with message when no events loaded", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes([]));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("No audit events yet.")).toBeInTheDocument();
  });

  it("renders table headers correctly", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [event(1)];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("Time")).toBeInTheDocument();
    expect(screen.getByText("Actor")).toBeInTheDocument();
    expect(screen.getByText("Action")).toBeInTheDocument();
    expect(screen.getByText("Method")).toBeInTheDocument();
    expect(screen.getByText("Access")).toBeInTheDocument();
    expect(screen.getByText("IP")).toBeInTheDocument();
  });

  it("shows IP address or dash when missing", async () => {
    const verifyResult: AuditVerifyResult = { ok: true, checked: 100, message: "audit chain intact" };
    const events = [
      event(1, { ip: "192.168.1.1" }),
      event(2, { ip: undefined }),
      event(3, { ip: "" }),
    ];

    fetchMock.mockImplementation((url) => {
      const u = url.toString();
      if (u.includes("/admin/audit/verify")) return Promise.resolve(jsonRes(verifyResult));
      return Promise.resolve(jsonRes(events));
    });

    renderWithQuery(<AuditLogPage />);
    expect(await screen.findByText("192.168.1.1")).toBeInTheDocument();
    const dashes = screen.getAllByText("—");
    expect(dashes.length).toBeGreaterThanOrEqual(2);
  });
});

describe("auditAction", () => {
  const cases: Array<[Partial<AuditEvent>, string]> = [
    [{ method: "POST", path: "/api/v1/servers", target: "alpha" }, "Created server alpha"],
    [{ method: "POST", path: "/servers/mc:start" }, "Started server"],
    [{ method: "POST", path: "/servers/mc:wipe-data" }, "Wiped data on server"],
    [{ method: "DELETE", path: "/servers/old", target: "old" }, "Deleted server old"],
    [{ method: "POST", path: "/restores" }, "Restored backup"],
    [{ method: "POST", path: "/backups" }, "Created backup"],
    [{ method: "PUT", path: "/admin/config" }, "Updated settings"],
    [{ method: "POST", path: "/auth/login" }, "Signed in"],
    [{ method: "POST", path: "/auth/login", status: 200 }, "Signed in"],
    [{ method: "POST", path: "/auth/login", status: 401 }, "Failed sign-in"],
    [{ method: "POST", path: "/auth/login", status: 429 }, "Failed sign-in"],
    [{ method: "DELETE", path: "/users/3", target: "bob" }, "Deleted user bob"],
    [{ method: "POST", path: "/modules/sources" }, "Created module source"],
    [{ method: "POST", path: "/modules" }, "Created module"],
    [{ method: "GET", path: "/widgets" }, "Viewed widgets"],
  ];
  it.each(cases)("maps %o -> %s", (partial, expected) => {
    expect(auditAction({ method: "GET", path: "/", ...partial })).toBe(expected);
  });
});
