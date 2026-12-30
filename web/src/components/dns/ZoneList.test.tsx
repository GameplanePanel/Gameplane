// DNS zones card of Admin settings (spec 046, T059): the list and its states,
// Test, the row menu, and the add, edit and disconnect flows against the
// /dns/zones API.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import type { DNSZoneCreate, DNSZonePatch, DNSZoneView } from "@/types";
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

import { ZoneList } from "./ZoneList";

const connected = makeZone();
const rejected = makeZone({
  name: "play-example-net", zone: "play.example.net", provider: "ovh", state: "CredentialsRejected", ownedRecords: 4,
  message: "OVH rejected the credentials: invalid consumer key. Nothing is published to this zone until they are fixed.",
});
const hosted = makeHostedZone();
const unreachable = makeZone({
  name: "lab-example-dev", zone: "lab.example.dev", provider: "rfc2136", state: "ManagerUnreachable", ownedRecords: 6,
  message: "The RFC 2136 manager has not answered since 14:02.",
});
const neverSynced = makeZone({
  name: "eu-example-com", zone: "eu.example.com", provider: "hetzner", state: "ZoneNotFound", ownedRecords: 0, lastSyncTime: null,
  message: "Hetzner has no zone eu.example.com for this API token.",
});
const paused = makeZone({ name: "old-example-com", zone: "old.example.com", paused: true, ownedRecords: 3 });

function seed(zones: DNSZoneView[]) {
  const state = { zones };
  server.use(http.get("/dns/zones", () => HttpResponse.json({ items: state.zones })));
  return state;
}

function rowOf(zone: string): HTMLElement {
  const row = screen.getAllByTestId("dns-zone-row").find((r) => within(r).queryByText(zone));
  if (!row) throw new Error(`no row for ${zone}`);
  return row;
}

afterEach(() => {
  server.resetHandlers();
  navigate.mockReset();
  vi.restoreAllMocks();
});

describe("ZoneList", () => {
  it("lists each zone with kind, provider, cluster, state, records and last sync", async () => {
    seed([connected, rejected, hosted, unreachable, neverSynced, paused]);
    renderWithQuery(<ZoneList />);
    expect(await screen.findAllByTestId("dns-zone-row")).toHaveLength(6);

    const first = rowOf("example.com");
    expect(within(first).getByText("Provider")).toBeInTheDocument();
    expect(within(first).getByText("Cloudflare")).toBeInTheDocument();
    expect(within(first).getByText("Connected")).toBeInTheDocument();
    expect(within(first).getByText("12")).toBeInTheDocument();
    expect(within(first).getByText("2m ago")).toBeInTheDocument();
    expect(within(first).getByRole("link", { name: "example.com" })).toHaveAttribute("href", "/admin/dns-zones/example-com?cluster=local");

    expect(within(rowOf("play.example.net")).getByText("Credentials rejected")).toBeInTheDocument();
    expect(within(rowOf("play.example.net")).getByText(/OVH rejected the credentials/)).toHaveClass("text-danger");
    expect(within(rowOf("games.example.org")).getByText("Hosted")).toBeInTheDocument();
    expect(within(rowOf("games.example.org")).getByText("—")).toBeInTheDocument();
    expect(within(rowOf("lab.example.dev")).getByText("RFC 2136")).toBeInTheDocument();
    expect(within(rowOf("lab.example.dev")).getByText(/has not answered since 14:02/)).toHaveClass("text-warning");
    expect(within(rowOf("eu.example.com")).getByText("Never")).toBeInTheDocument();
    expect(within(rowOf("old.example.com")).getByText("Paused")).toBeInTheDocument();
    expect(within(rowOf("old.example.com")).getByText("Paused: the 3 records stay as they are and no changes are made.")).toBeInTheDocument();
    expect(screen.getByText(/Each hostname goes to the connected zone with the longest matching suffix/)).toBeInTheDocument();
  });

  it("shows the empty state with its own Add zone button", async () => {
    seed([]);
    renderWithQuery(<ZoneList />);
    expect(await screen.findByText("No DNS zones yet")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add zone" })).toHaveLength(2);
    expect(screen.queryByText(/Each hostname goes to the connected zone/)).toBeNull();
  });

  it("says DNS publishing is not enabled when the API answers 404, and offers no Add zone", async () => {
    server.use(http.get("/dns/zones", () => new HttpResponse("not found\n", { status: 404 })));
    renderWithQuery(<ZoneList />);
    expect(await screen.findByText("DNS publishing is not enabled")).toBeInTheDocument();
    expect(screen.getByText(/The DNS add-on is not installed/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add zone" })).toBeNull();
  });

  it("warns when a cluster's zones cannot be loaded", async () => {
    server.use(http.get("/dns/zones", () => new HttpResponse("boom", { status: 500 })));
    renderWithQuery(<ZoneList />);
    expect(await screen.findByText(/Could not load the zones of local: boom/)).toBeInTheDocument();
  });

  it("tells a user without the admin permission that the list is admin only", async () => {
    let asked = false;
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "operator" }))),
      http.get("/dns/zones", () => {
        asked = true;
        return HttpResponse.json({ items: [] });
      }),
    );
    renderWithQuery(<ZoneList />);
    expect(await screen.findByText("Only primary panel administrators can manage DNS zones.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add zone" })).toBeNull();
    expect(asked).toBe(false);
  });

  it("lists the zones of every registered cluster on a standalone control plane", async () => {
    const seen: Array<string | null> = [];
    server.use(
      http.get("/admin/installation", () => HttpResponse.json({ standalone: true, localCluster: false, version: "0.5.0" })),
      http.get("/clusters", () => HttpResponse.json({ items: [
        { name: "homelab-01", displayName: "Homelab", phase: "Healthy" },
        { name: "remote-lab", displayName: "", phase: "Healthy" },
      ] })),
      http.get("/dns/zones", ({ request }) => {
        const cluster = new URL(request.url).searchParams.get("cluster");
        seen.push(cluster);
        if (cluster === "remote-lab") return new HttpResponse("not found\n", { status: 404 });
        return HttpResponse.json({ items: [connected] });
      }),
    );
    renderWithQuery(<ZoneList />);
    const rows = await screen.findAllByTestId("dns-zone-row");
    expect(rows).toHaveLength(1);
    expect(within(rows[0]!).getByText("Homelab")).toBeInTheDocument();
    expect(within(rows[0]!).getByRole("link", { name: "example.com" })).toHaveAttribute("href", "/admin/dns-zones/example-com?cluster=homelab-01");
    expect(seen.sort()).toEqual(["homelab-01", "remote-lab"]);
    // Only the cluster whose DNS layer answers is offered in the add dialog.
    await userEvent.click(screen.getByRole("button", { name: "Add zone" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("checkbox", { name: "Homelab" })).toBeInTheDocument();
    expect(within(dialog).queryByRole("checkbox", { name: "remote-lab" })).toBeNull();
  });

  it("requests a check with Test and shows the notice", async () => {
    seed([connected]);
    let tested = "";
    server.use(http.post("/dns/zones/:name/test", ({ params }) => {
      tested = String(params.name);
      return HttpResponse.json({ state: "Connected", message: "" });
    }));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Test example.com" }));
    await waitFor(() => expect(tested).toBe("example-com"));
    expect(await screen.findByText(/Check requested for example\.com\./)).toBeInTheDocument();
  });

  it("shows the error when Test fails", async () => {
    seed([connected]);
    server.use(http.post("/dns/zones/:name/test", () => new HttpResponse("hub offline", { status: 503 })));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Test example.com" }));
    // The API error text is shown in the page's alert, whatever wraps it.
    await waitFor(() => expect(
      within(screen.getByTestId("dns-zones-card")).getAllByRole("alert").some((a) => /hub offline/.test(a.textContent ?? "")),
    ).toBe(true));
    expect(screen.queryByText(/Check requested/)).toBeNull();
  });

  it("pauses a zone from the row menu, and resumes a paused one", async () => {
    const state = seed([connected, paused]);
    const patches: Array<{ name: string; body: DNSZonePatch }> = [];
    server.use(http.patch("/dns/zones/:name", async ({ params, request }) => {
      const body = (await request.json()) as DNSZonePatch;
      patches.push({ name: String(params.name), body });
      state.zones = state.zones.map((z) => (z.name === params.name ? { ...z, paused: body.paused ?? z.paused } : z));
      return HttpResponse.json(state.zones.find((z) => z.name === params.name));
    }));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Pause changes" }));
    await waitFor(() => expect(patches).toEqual([{ name: "example-com", body: { paused: true } }]));
    await waitFor(() => expect(within(rowOf("example.com")).getByText("Paused")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Actions for old.example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Resume changes" }));
    await waitFor(() => expect(patches).toHaveLength(2));
    expect(patches[1]).toEqual({ name: "old-example-com", body: { paused: false } });
  });

  it("opens the detail page from the row menu", async () => {
    seed([connected]);
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "View details" }));
    expect(navigate).toHaveBeenCalledWith({ to: "/admin/dns-zones/$name", params: { name: "example-com" }, search: { cluster: "local" } });
  });

  it("adds a zone and reloads the list", async () => {
    const state = seed([]);
    let body: DNSZoneCreate | null = null;
    server.use(http.post("/dns/zones", async ({ request }) => {
      body = (await request.json()) as DNSZoneCreate;
      state.zones = [connected];
      return HttpResponse.json(connected, { status: 201 });
    }));
    renderWithQuery(<ZoneList />);
    await screen.findByText("No DNS zones yet");
    await userEvent.click(screen.getAllByRole("button", { name: "Add zone" })[0]!);
    const dialog = await screen.findByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Zone"), "example.com");
    await userEvent.type(within(dialog).getByLabelText("API token"), "cf-token");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add zone" }));
    await waitFor(() => expect(body).not.toBeNull());
    expect(body).toEqual({
      zone: "example.com", kind: "Provider", provider: "cloudflare",
      credentials: { apiToken: "cf-token" }, defaultTTL: 300, clusters: ["local"],
    });
    expect(await screen.findAllByTestId("dns-zone-row")).toHaveLength(1);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("keeps the add dialog open with the server's message when the zone exists", async () => {
    seed([connected]);
    server.use(http.post("/dns/zones", () => new HttpResponse("zone example.com already exists", { status: 409 })));
    renderWithQuery(<ZoneList />);
    await screen.findAllByTestId("dns-zone-row");
    await userEvent.click(screen.getByRole("button", { name: "Add zone" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Zone"), "example.com");
    await userEvent.type(within(dialog).getByLabelText("API token"), "cf-token");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add zone" }));
    expect(await within(dialog).findByText("zone example.com already exists")).toBeInTheDocument();
  });

  it("edits a zone from the row menu", async () => {
    seed([connected]);
    let patch: DNSZonePatch | null = null;
    server.use(http.patch("/dns/zones/:name", async ({ request }) => {
      patch = (await request.json()) as DNSZonePatch;
      return HttpResponse.json({ ...connected, defaultTTL: 600 });
    }));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Edit zone" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.clear(within(dialog).getByLabelText("Default TTL"));
    await userEvent.type(within(dialog).getByLabelText("Default TTL"), "600");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(patch).toEqual({ defaultTTL: 600 }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows a failed edit inside the dialog", async () => {
    seed([connected]);
    server.use(http.patch("/dns/zones/:name", () => new HttpResponse("defaultTTL must be between 60 and 86400 seconds", { status: 422 })));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Edit zone" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(await within(dialog).findByText("defaultTTL must be between 60 and 86400 seconds")).toBeInTheDocument();
  });

  it("disconnects a zone, keeping its records when asked", async () => {
    const state = seed([connected]);
    let keep: string | null = null;
    server.use(http.delete("/dns/zones/:name", ({ request }) => {
      keep = new URL(request.url).searchParams.get("keep_records");
      state.zones = [];
      return new HttpResponse(null, { status: 204 });
    }));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Disconnect zone" }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("radio", { name: /Keep records/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Disconnect zone" }));
    await waitFor(() => expect(keep).toBe("true"));
    expect(await screen.findByText("No DNS zones yet")).toBeInTheDocument();
  });

  it("shows a failed disconnect inside the dialog", async () => {
    seed([connected]);
    server.use(http.delete("/dns/zones/:name", () => new HttpResponse("forbidden", { status: 403 })));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Disconnect zone" }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Disconnect zone" }));
    expect(await within(dialog).findByText("forbidden")).toBeInTheDocument();
  });

  it("renders cards instead of the table on a small screen", async () => {
    vi.spyOn(window, "matchMedia").mockImplementation((query: string) => ({
      matches: true, media: query, onchange: null,
      addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn(), dispatchEvent: vi.fn(),
    }));
    seed([connected, hosted, neverSynced, paused]);
    renderWithQuery(<ZoneList />);
    expect(await screen.findByRole("list", { name: "DNS zones" })).toBeInTheDocument();
    expect(screen.queryByRole("grid")).toBeNull();
    expect(screen.getAllByText("Provider · Cloudflare · local")).toHaveLength(2);
    expect(screen.getByText("12 records · synced 2m ago")).toBeInTheDocument();
    expect(screen.getByText("Hosted by Gameplane · local")).toBeInTheDocument();
    expect(screen.getByText("0 records · never synced")).toBeInTheDocument();
    expect(screen.getByText("Hetzner has no zone eu.example.com for this API token.")).toBeInTheDocument();
    expect(screen.getByText("Paused: the 3 records stay as they are and no changes are made.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Test example.com" })).toBeInTheDocument();
  });
  it("removes the records by default when a zone is disconnected", async () => {
    const state = seed([connected]);
    let keep: string | null = null;
    server.use(http.delete("/dns/zones/:name", ({ request }) => {
      keep = new URL(request.url).searchParams.get("keep_records");
      state.zones = [];
      return new HttpResponse(null, { status: 204 });
    }));
    renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Disconnect zone" }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Disconnect zone" }));
    await waitFor(() => expect(keep).toBe("false"));
    expect(await screen.findByText("No DNS zones yet")).toBeInTheDocument();
  });

  it("loads zones from registered clusters for a primary administrator", async () => {
    const seen: Array<string | null> = [];
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({role:"admin", permissionsByCluster: {"*": {"*": ["*"]}}}))),
      http.get("/admin/installation", () => HttpResponse.json({standalone:true, localCluster:false, version:"0.6.1"})),
      http.get("/clusters", () => HttpResponse.json({items:[
        {name:"homelab-01", displayName:"Homelab", phase:"Healthy"},
        {name:"remote-lab", displayName:"", phase:"Healthy"},
      ]})),
      http.get("/dns/zones", ({request}) => {
        const cluster = new URL(request.url).searchParams.get("cluster");
        seen.push(cluster);
        return HttpResponse.json({items:cluster === "homelab-01" ? [{...connected, cluster}] : []});
      }),
    );
    renderWithQuery(<ZoneList />);
    await waitFor(() => expect(rowOf(connected.zone)).toBeInTheDocument());
    expect(seen.sort()).toEqual(["homelab-01", "remote-lab"]);
  });

  it("omits a cluster that denies access from the Add zone dialog and create request", async () => {
    const create = vi.fn();
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({role: "admin", permissionsByCluster: {"*": {"*": ["*"]}}}))),
      http.get("/admin/installation", () => HttpResponse.json({standalone: true, localCluster: false, version: "0.6.1"})),
      http.get("/clusters", () => HttpResponse.json({items: [
        {name: "denied", displayName: "Restricted cluster", phase: "Healthy"},
        {name: "homelab-01", displayName: "Homelab", phase: "Healthy"},
      ]})),
      http.get("/dns/zones", ({request}) => new URL(request.url).searchParams.get("cluster") === "denied"
        ? new HttpResponse("forbidden", {status: 403})
        : HttpResponse.json({items: [connected]})),
      http.post("/dns/zones", async ({request}) => {
        const body = await request.json() as DNSZoneCreate;
        create(new URL(request.url).searchParams.get("cluster"), body.clusters);
        return HttpResponse.json(connected, {status: 201});
      }),
    );
    const user = userEvent.setup();
    renderWithQuery(<ZoneList />);
    expect(await screen.findByText(/Restricted cluster/)).toBeVisible();
    await user.click(await screen.findByRole("button", {name: "Add zone"}));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByRole("checkbox", {name: "Homelab"})).toBeChecked();
    expect(dialog.queryByRole("checkbox", {name: "Restricted cluster"})).toBeNull();
    expect(dialog.getAllByRole("checkbox")).toHaveLength(1);
    await user.type(dialog.getByLabelText("Zone"), "new.example.com");
    await user.type(dialog.getByLabelText("API token"), "cf-token");
    await user.click(dialog.getByRole("button", {name: "Add zone"}));
    await waitFor(() => expect(create).toHaveBeenCalledWith("homelab-01", ["homelab-01"]));
    expect(create).toHaveBeenCalledTimes(1);
  });

  it("does not query DNS for a workload-scoped wildcard", async () => {
    const seen: Array<string | null> = [];
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        role: "operator",
        permissionsByCluster: {
          "homelab-01": { "*": ["*"] },
          "remote-lab": { "*": ["servers:read"] },
        },
      }))),
      http.get("/admin/installation", () => HttpResponse.json({ standalone: true, localCluster: false, version: "0.5.0" })),
      http.get("/clusters", () => HttpResponse.json({ items: [
        { name: "homelab-01", displayName: "Homelab", phase: "Healthy" },
        { name: "remote-lab", displayName: "", phase: "Healthy" },
      ] })),
      http.get("/dns/zones", ({ request }) => {
        seen.push(new URL(request.url).searchParams.get("cluster"));
        return HttpResponse.json({ items: [connected] });
      }),
    );
    renderWithQuery(<ZoneList />);
    expect(await screen.findByText(/Only primary panel administrators/)).toBeInTheDocument();
    expect(seen).toEqual([]);
    expect(screen.queryByTestId("dns-zone-row")).toBeNull();
  });

  it.each(["account", "zones"])("closes the edit dialog when the %s refresh withdraws access", async (scope) => {
    seed([connected]);
    const {client} = renderWithQuery(<ZoneList />);
    await userEvent.click(await screen.findByRole("button", { name: "Actions for example.com" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Edit zone" }));
    await screen.findByRole("dialog");
    if (scope === "account") {
      await act(() => client.setQueryData(["me"],makeUser({role:"operator",permissionsByCluster:{local:{"*":["*"]}}})));
    } else {
      server.use(http.get("/dns/zones", () => new HttpResponse("forbidden",{status:403})));
      await act(async () => { await client.refetchQueries({queryKey:["dns-zones"]}); });
    }
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByTestId("dns-zone-row")).toBeNull();
    expect(screen.queryByRole("button",{name:"Add zone"})).toBeNull();
    seed([connected]);
    await act(async () => {
      client.setQueryData(["me"],makeUser());
      await client.refetchQueries({queryKey:["dns-zones"]});
    });
    await screen.findByTestId("dns-zone-row");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("creates a provider zone in several clusters with one request", async () => {
    const posts: Array<{ cluster: string | null; body: DNSZoneCreate }> = [];
    server.use(
      http.get("/admin/installation", () => HttpResponse.json({ standalone: true, localCluster: false, version: "0.5.0" })),
      http.get("/clusters", () => HttpResponse.json({ items: [
        { name: "homelab-01", displayName: "", phase: "Healthy" },
        { name: "remote-lab", displayName: "", phase: "Healthy" },
      ] })),
      http.get("/dns/zones", () => HttpResponse.json({ items: [] })),
      http.post("/dns/zones", async ({ request }) => {
        posts.push({ cluster: new URL(request.url).searchParams.get("cluster"), body: (await request.json()) as DNSZoneCreate });
        return HttpResponse.json(connected, { status: 201 });
      }),
    );
    renderWithQuery(<ZoneList />);
    await screen.findByText("No DNS zones yet");
    await userEvent.click(screen.getAllByRole("button", { name: "Add zone" })[0]!);
    const dialog = await screen.findByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Zone"), "example.com");
    await userEvent.type(within(dialog).getByLabelText("API token"), "cf-token");
    expect(within(dialog).getByRole("checkbox", { name: "homelab-01" })).toBeChecked();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "remote-lab" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Add zone" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    // One request, sent to the first selected cluster, naming both.
    expect(posts[0]?.cluster).toBe("homelab-01");
    expect(posts[0]?.body.clusters).toEqual(["homelab-01", "remote-lab"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});
