// DNS zone detail (spec 046, T059): the summary of a provider and of a hosted
// zone, the header actions (Test, Edit, Pause or Resume, Disconnect) and the
// load failures.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import type { DNSZonePatch, DNSZoneView } from "@/types";
import { makeHostedZone, makeZone } from "@/test/dnsFactories";

const navigate = vi.fn();

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  Link: ({ children, to, params, search, ...rest }: { children: ReactNode; to: string; params?: Record<string, string>; search?: Record<string, string> } & Record<string, unknown>) => {
    let href = to;
    for (const [key, value] of Object.entries(params ?? {})) href = href.replace(`$${key}`, value);
    const query = new URLSearchParams(search ?? {}).toString();
    return <a href={query ? `${href}?${query}` : href} {...rest}>{children}</a>;
  },
}));

import { ZoneDetail } from "./ZoneDetail";

function seed(zone: DNSZoneView) {
  const state = { zone };
  server.use(
    http.get(`/dns/zones/${zone.name}`, () => HttpResponse.json(state.zone)),
    http.get(`/dns/zones/${zone.name}/records`, () => HttpResponse.json({ items: [] })),
  );
  return state;
}

afterEach(() => {
  server.resetHandlers();
  navigate.mockReset();
});

describe("ZoneDetail", () => {
  it("shows the summary of a connected provider zone", async () => {
    seed(makeZone());
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    expect(await screen.findByRole("heading", { name: "example.com" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to DNS zones" })).toHaveAttribute("href", "/admin?section=dnsZones");
    const summary = within(screen.getByTestId("dns-zone-summary"));
    expect(summary.getByText("Cloudflare")).toBeInTheDocument();
    expect(summary.getByText("API token")).toBeInTheDocument();
    expect(summary.getByText("Set")).toBeInTheDocument();
    expect(summary.getByText("12")).toBeInTheDocument();
    expect(summary.getByText("Write test passed")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(await screen.findByTestId("dns-records-panel")).toBeInTheDocument();
  });

  it("shows the provider's message and a failed check when the credentials are rejected", async () => {
    seed(makeZone({
      provider: "ovh", state: "CredentialsRejected", credentialsSet: false, lastSyncTime: null,
      message: "OVH rejected the credentials: invalid consumer key.",
    }));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("OVH rejected the credentials: invalid consumer key.");
    const summary = within(screen.getByTestId("dns-zone-summary"));
    expect(summary.getByText("OVH")).toBeInTheDocument();
    expect(summary.getByText("Not set")).toBeInTheDocument();
    expect(summary.getByText("Never")).toBeInTheDocument();
    expect(summary.getByText("Failed")).toBeInTheDocument();
  });

  it("names the credential kinds of an RFC 2136 zone that was not checked yet", async () => {
    seed(makeZone({ provider: "rfc2136", state: "Pending" }));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await screen.findByRole("heading", { name: "example.com" });
    const summary = within(screen.getByTestId("dns-zone-summary"));
    expect(summary.getByText("Server, TSIG key name, TSIG algorithm, TSIG secret")).toBeInTheDocument();
    expect(summary.getByText("Not checked yet")).toBeInTheDocument();
  });

  it("shows SOA, name servers and secondaries of a hosted zone", async () => {
    seed(makeHostedZone());
    renderWithQuery(<ZoneDetail name="games-example-org" cluster="local" />);
    expect(await screen.findByRole("heading", { name: "games.example.org" })).toBeInTheDocument();
    const summary = within(screen.getByTestId("dns-zone-summary"));
    expect(summary.getByText("Hosted by Gameplane")).toBeInTheDocument();
    expect(summary.getByText("2026112703")).toBeInTheDocument();
    expect(summary.getByText("ns1.example.net. hostmaster.example.org.")).toBeInTheDocument();
    expect(summary.getByText("ns2.example.net")).toBeInTheDocument();
    expect(summary.getByText("203.0.113.10/32 · Secret tsig-games")).toBeInTheDocument();
    expect(summary.queryByText("Credentials")).toBeNull();
  });

  it("shows a dash for a hosted zone without secondaries", async () => {
    const zone = makeHostedZone();
    seed({ ...zone, hosted: { ...zone.hosted!, secondaries: [] } });
    renderWithQuery(<ZoneDetail name="games-example-org" cluster="local" />);
    await screen.findByRole("heading", { name: "games.example.org" });
    expect(within(screen.getByTestId("dns-zone-summary")).getByText("—")).toBeInTheDocument();
  });

  it("requests a check and says so", async () => {
    seed(makeZone());
    let tested = 0;
    server.use(http.post("/dns/zones/example-com/test", () => {
      tested += 1;
      return HttpResponse.json({ accepted: true }, { status: 202 });
    }));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", { name: "Test" }));
    expect(await screen.findByText(/Check requested for example\.com\./)).toBeInTheDocument();
    expect(tested).toBe(1);
  });

  it("shows the error when the check cannot be requested", async () => {
    seed(makeZone());
    server.use(http.post("/dns/zones/example-com/test", () => new HttpResponse("hub is down", { status: 502 })));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", { name: "Test" }));
    expect(await screen.findByText("hub is down")).toBeInTheDocument();
  });

  it("pauses a zone and then offers Resume", async () => {
    const state = seed(makeZone());
    const patches: DNSZonePatch[] = [];
    server.use(http.patch("/dns/zones/example-com", async ({ request }) => {
      const patch = (await request.json()) as DNSZonePatch;
      patches.push(patch);
      state.zone = { ...state.zone, paused: patch.paused ?? state.zone.paused };
      return HttpResponse.json(state.zone);
    }));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", { name: "Pause" }));
    expect(await screen.findByRole("button", { name: "Resume" })).toBeInTheDocument();
    expect(screen.getByText(/Paused: the 12 records stay as they are/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Resume" }));
    expect(await screen.findByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(patches).toEqual([{ paused: true }, { paused: false }]);
  });

  it("does not reopen a zone editor after a denied read recovers", async () => {
    seed(makeZone());
    const {client} = renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", {name:"Edit"}));
    await screen.findByRole("dialog");
    server.use(http.get("/dns/zones/example-com", () => new HttpResponse("forbidden",{status:403})));
    await act(async () => { await client.refetchQueries({queryKey:["dns-zone"]}); });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByTestId("dns-zone-summary")).toBeNull();
    seed(makeZone());
    await act(async () => { await client.refetchQueries({queryKey:["dns-zone"]}); });
    await screen.findByTestId("dns-zone-summary");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("saves an edit from the header", async () => {
    const state = seed(makeZone());
    const patches: DNSZonePatch[] = [];
    server.use(http.patch("/dns/zones/example-com", async ({ request }) => {
      const patch = (await request.json()) as DNSZonePatch;
      patches.push(patch);
      state.zone = { ...state.zone, defaultTTL: patch.defaultTTL ?? state.zone.defaultTTL };
      return HttpResponse.json(state.zone);
    }));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit" }));
    const dialog = within(await screen.findByRole("dialog"));
    const ttl = dialog.getByLabelText(/Default TTL/);
    await userEvent.clear(ttl);
    await userEvent.type(ttl, "600");
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(patches).toEqual([{ defaultTTL: 600 }]);
    expect(await within(screen.getByTestId("dns-zone-summary")).findByText("600 seconds")).toBeInTheDocument();
  });

  it("keeps the edit dialog open with the API error", async () => {
    seed(makeZone());
    server.use(http.patch("/dns/zones/example-com", () => new HttpResponse("defaultTTL out of range", { status: 400 })));
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit" }));
    const dialog = within(await screen.findByRole("dialog"));
    const ttl = dialog.getByLabelText(/Default TTL/);
    await userEvent.clear(ttl);
    await userEvent.type(ttl, "600");
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    expect(await dialog.findByText("defaultTTL out of range")).toBeInTheDocument();
  });

  it("disconnects the zone, keeping the records when asked, and returns to the list", async () => {
    seed(makeZone());
    const urls: string[] = [];
    server.use(http.delete("/dns/zones/example-com", ({ request }) => {
      urls.push(new URL(request.url).search);
      return new HttpResponse(null, { status: 204 });
    }));
    renderWithQuery(<ZoneDetail name="example-com" cluster="edge" />);
    await userEvent.click(await screen.findByRole("button", { name: "Disconnect" }));
    const dialog = within(await screen.findByRole("alertdialog"));
    await userEvent.click(dialog.getByRole("radio", { name: /Keep records/ }));
    await userEvent.click(dialog.getByRole("button", { name: "Disconnect zone" }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: "/admin", search: { section: "dnsZones" } }));
    expect(urls).toHaveLength(1);
    const query = new URLSearchParams(urls[0]);
    expect(query.get("keep_records")).toBe("true");
    expect(query.get("cluster")).toBe("edge");
  });

  it("says the zone does not exist on a 404", async () => {
    server.use(http.get("/dns/zones/missing", () => new HttpResponse("not found", { status: 404 })));
    renderWithQuery(<ZoneDetail name="missing" cluster="local" />);
    expect(await screen.findByText("This DNS zone does not exist, or DNS publishing is not enabled on its cluster.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to DNS zones" })).toBeInTheDocument();
  });

  it("shows another load error and retries", async () => {
    let calls = 0;
    server.use(
      http.get("/dns/zones/example-com", () => {
        calls += 1;
        return calls === 1 ? new HttpResponse("boom", { status: 500 }) : HttpResponse.json(makeZone());
      }),
      http.get("/dns/zones/example-com/records", () => HttpResponse.json({ items: [] })),
    );
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    expect(await screen.findByText("boom")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "example.com" })).toBeInTheDocument();
  });
  it("removes the records by default and does not read the deleted zone again", async () => {
    let zoneGets = 0;
    let recordGets = 0;
    let deleted = false;
    const urls: string[] = [];
    server.use(
      http.get("/dns/zones/example-com", () => {
        zoneGets += 1;
        return deleted ? new HttpResponse("not found", { status: 404 }) : HttpResponse.json(makeZone());
      }),
      http.get("/dns/zones/example-com/records", () => {
        recordGets += 1;
        return deleted ? new HttpResponse("not found", { status: 404 }) : HttpResponse.json({ items: [] });
      }),
      http.delete("/dns/zones/example-com", ({ request }) => {
        urls.push(new URL(request.url).search);
        deleted = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
    await userEvent.click(await screen.findByRole("button", { name: "Disconnect" }));
    await screen.findByTestId("dns-records-panel");
    await waitFor(() => expect(recordGets).toBe(1));
    const dialog = within(await screen.findByRole("alertdialog"));
    // "Remove records" is the preselected choice.
    expect(dialog.getByRole("radio", { name: /Remove records/ })).toBeChecked();
    await userEvent.click(dialog.getByRole("button", { name: "Disconnect zone" }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: "/admin", search: { section: "dnsZones" } }));
    expect(new URLSearchParams(urls[0]).get("keep_records")).toBe("false");
    // Give a wrong refetch the time to show up.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(zoneGets).toBe(1);
    expect(recordGets).toBe(1);
    expect(screen.queryByText(/This DNS zone does not exist/)).toBeNull();
  });

  it("reads the zone again 3 and 10 seconds after a check, and never after it unmounts", async () => {
    let zoneGets = 0;
    server.use(
      http.get("/dns/zones/example-com", () => {
        zoneGets += 1;
        return HttpResponse.json(makeZone());
      }),
      http.get("/dns/zones/example-com/records", () => HttpResponse.json({ items: [] })),
      http.post("/dns/zones/example-com/test", () => HttpResponse.json({ accepted: true }, { status: 202 })),
    );
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const view = renderWithQuery(<ZoneDetail name="example-com" cluster="local" />);
      fireEvent.click(await screen.findByRole("button", { name: "Test" }));
      await screen.findByText(/Check requested for example\.com\./);
      // Once right after the request...
      await waitFor(() => expect(zoneGets).toBe(2));
      // ...and again when the first recheck timer fires.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
      await waitFor(() => expect(zoneGets).toBe(3));
      // The second timer (10 s) is cancelled with the page.
      view.unmount();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10000);
      });
      expect(zoneGets).toBe(3);
    } finally {
      vi.useRealTimers();
    }
  });
});
