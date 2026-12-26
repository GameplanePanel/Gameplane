// The DNS routes of the real route tree (spec 046, T059): /admin/dns-zones
// redirects to the DNS zones section of Admin settings, and the zone detail
// page is gated on the admin wildcard permission, as the /dns API routes are.
// The memory-router wiring follows lib/fleetLocation.test.tsx.
import { afterEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { makeZone } from "@/test/dnsFactories";
import { routeTree } from "./tree";

function mount(path: string) {
  const history = createMemoryHistory({ initialEntries: [path] });
  const router = createRouter({ routeTree, history, defaultPendingMinMs: 0 });
  const view = renderWithQuery(<RouterProvider router={router} />);
  return { router, ...view };
}

afterEach(() => server.resetHandlers());

describe("DNS routes", () => {
  it("redirects /admin/dns-zones to the DNS zones section of Admin settings", async () => {
    server.use(http.get("/dns/zones", () => HttpResponse.json({ items: [] })));
    const view = mount("/admin/dns-zones");
    try {
      await waitFor(() => expect(view.router.state.location.pathname).toBe("/admin"));
      expect(view.router.state.location.search).toEqual({ section: "dnsZones" });
    } finally {
      view.unmount();
      view.client.clear();
    }
  });

  it("shows the zone detail to an administrator, with the domain as the last crumb", async () => {
    const clusters: Array<string | null> = [];
    server.use(
      http.get("/dns/zones/example-com", ({ request }) => {
        clusters.push(new URL(request.url).searchParams.get("cluster"));
        return HttpResponse.json(makeZone({ cluster: "edge" }));
      }),
      http.get("/dns/zones/example-com/records", () => HttpResponse.json({ items: [] })),
    );
    const view = mount("/admin/dns-zones/example-com?cluster=edge");
    try {
      expect(await screen.findByRole("heading", { name: "example.com" })).toBeInTheDocument();
      expect(clusters[0]).toBe("edge");
      const crumbs = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
      await waitFor(() => expect(crumbs.getByText("example.com")).toBeInTheDocument());
      expect(crumbs.getByText("DNS zones")).toBeInTheDocument();
      expect(crumbs.queryByText("example-com")).toBeNull();
    } finally {
      view.unmount();
      view.client.clear();
    }
  });

  it("refuses the zone detail to a user without the admin permission, and asks the API nothing", async () => {
    let asked = 0;
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "operator" }))),
      http.get("/dns/zones/example-com", () => {
        asked += 1;
        return HttpResponse.json(makeZone());
      }),
    );
    const view = mount("/admin/dns-zones/example-com");
    try {
      expect(await screen.findByText("Access denied")).toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "example.com" })).toBeNull();
      expect(asked).toBe(0);
    } finally {
      view.unmount();
      view.client.clear();
    }
  });

  it.each(["local", "edge"])("refuses the zone detail even with a workload wildcard on %s", async (workload) => {
    let asked = 0;
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role:"operator", permissionsByCluster: { [workload]: { "*": ["*"] } } }))),
      http.get("/dns/zones/example-com", () => {
        asked += 1;
        return HttpResponse.json(makeZone({ cluster: "edge" }));
      }),
    );
    const view = mount("/admin/dns-zones/example-com?cluster=edge");
    try {
      expect(await screen.findByText("Access denied")).toBeInTheDocument();
      expect(asked).toBe(0);
    } finally {
      view.unmount();
      view.client.clear();
    }
  });
});
