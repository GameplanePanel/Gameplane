// Breadcrumb of the DNS zone detail page (spec 046, T059; design
// 440032010-9551): the layout labels the leaf with the zone's domain once the
// page has loaded the zone, and never asks the API for it itself.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeHostedZone } from "@/test/dnsFactories";
import { makeUser } from "@/test/factories";

const route = vi.hoisted(() => ({
  location: { pathname: "/admin/dns-zones/games-example-org", search: {} as { cluster?: string } },
}));

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  Outlet: () => <div data-testid="outlet">outlet</div>,
  useLocation: () => route.location,
  useMatches: () => [],
  useNavigate: () => vi.fn(),
}));

import { AppLayout } from "./AppLayout";

// The entries below have no fetching observer, so the client keeps them
// longer than the test default (gcTime 0) would.
function client(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 60_000, staleTime: 0 }, mutations: { retry: false } },
  });
}

async function crumbs() {
  return within(await screen.findByRole("navigation", { name: "Breadcrumb" }));
}

afterEach(() => {
  server.resetHandlers();
  route.location = { pathname: "/admin/dns-zones/games-example-org", search: {} };
});

describe("AppLayout DNS zone breadcrumb", () => {
  it("shows Panel settings > DNS zones > the zone's domain", async () => {
    let asked = 0;
    server.use(http.get("/dns/zones/games-example-org", () => {
      asked += 1;
      return HttpResponse.json(makeHostedZone());
    }));
    const queryClient = client();
    const view = renderWithQuery(<AppLayout />, { client: queryClient });
    try {
      const nav = await crumbs();
      // Until the page has loaded the zone, the leaf is the object name.
      expect(nav.getByText("games-example-org")).toBeInTheDocument();
      expect(nav.getByText("Panel settings")).toBeInTheDocument();
      expect(nav.getByText("DNS zones")).toBeInTheDocument();
      // The zone detail page fills this cache entry.
      await act(() => queryClient.setQueryData(["dns-zone", "local", "games-example-org"], makeHostedZone()));
      await waitFor(() => expect(nav.getByText("games.example.org")).toBeInTheDocument());
      expect(nav.queryByText("games-example-org")).toBeNull();
      // The layout only reads the cache.
      expect(asked).toBe(0);
    } finally {
      view.unmount();
      queryClient.clear();
    }
  });

  it("withdraws a cached zone domain after primary admin access is lost", async () => {
    const queryClient = client();
    const zone = makeHostedZone();
    queryClient.setQueryData(["dns-zone","local",zone.name],zone);
    const view = renderWithQuery(<AppLayout />, {client:queryClient});
    try {
      const nav = await crumbs();
      expect(await nav.findByText(zone.zone)).toBeInTheDocument();
      await act(() => queryClient.setQueryData(["me"],makeUser({role:"operator",permissionsByCluster:{local:{"*":["*"]}}})));
      await waitFor(() => expect(nav.queryByText(zone.zone)).toBeNull());
      expect(nav.getByText(zone.name)).toBeInTheDocument();
    } finally {
      view.unmount();
      queryClient.clear();
    }
  });

  it("reads the zone of the cluster named in the URL", async () => {
    route.location = { pathname: "/admin/dns-zones/games-example-org", search: { cluster: "edge" } };
    const queryClient = client();
    queryClient.setQueryData(["dns-zone", "local", "games-example-org"], makeHostedZone({ zone: "other.example.org" }));
    queryClient.setQueryData(["dns-zone", "edge", "games-example-org"], makeHostedZone({ cluster: "edge" }));
    const view = renderWithQuery(<AppLayout />, { client: queryClient });
    try {
      const nav = await crumbs();
      expect(await nav.findByText("games.example.org")).toBeInTheDocument();
      expect(nav.queryByText("other.example.org")).toBeNull();
    } finally {
      view.unmount();
      queryClient.clear();
    }
  });

  it("leaves other pages alone", async () => {
    route.location = { pathname: "/admin", search: {} };
    const queryClient = client();
    const view = renderWithQuery(<AppLayout />, { client: queryClient });
    try {
      const nav = await crumbs();
      expect(nav.getByText("Panel settings")).toBeInTheDocument();
      expect(nav.queryByText("DNS zones")).toBeNull();
    } finally {
      view.unmount();
      queryClient.clear();
    }
  });
});
