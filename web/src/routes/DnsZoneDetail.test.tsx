// Admin DNS zone detail page (spec 046, T059): the Admin settings frame with
// "DNS zones" active around the zone, and the cluster taken from ?cluster=.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeZone } from "@/test/dnsFactories";

const navigate = vi.fn();
const route = vi.hoisted(() => ({ search: {} as { cluster?: string } }));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  useParams: () => ({ name: "example-com" }),
  useSearch: () => route.search,
  Link: ({ children, to, params, search, ...rest }: { children: ReactNode; to: string; params?: Record<string, string>; search?: Record<string, string> } & Record<string, unknown>) => {
    let href = to;
    for (const [key, value] of Object.entries(params ?? {})) href = href.replace(`$${key}`, value);
    const query = new URLSearchParams(search ?? {}).toString();
    return <a href={query ? `${href}?${query}` : href} {...rest}>{children}</a>;
  },
}));

import { DnsZoneDetailPage } from "./DnsZoneDetail";

afterEach(() => {
  server.resetHandlers();
  navigate.mockReset();
  route.search = {};
});

describe("DnsZoneDetailPage", () => {
  it("frames the zone with the Admin settings title and nav, DNS zones active", async () => {
    const clusters: (string | null)[] = [];
    server.use(
      http.get("/dns/zones/example-com", ({ request }) => {
        clusters.push(new URL(request.url).searchParams.get("cluster"));
        return HttpResponse.json(makeZone());
      }),
      http.get("/dns/zones/example-com/records", () => HttpResponse.json({ items: [] })),
    );
    renderWithQuery(<DnsZoneDetailPage />);
    expect(screen.getByRole("heading", { name: "Admin settings" })).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "example.com" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "DNS zones" })).toHaveAttribute("aria-current", "page");
    // No ?cluster= means the local cluster, which the client sends without the parameter.
    expect(clusters[0]).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "General" }));
    expect(navigate).toHaveBeenCalledWith({ to: "/admin", search: { section: "general" } });
  });

  it("does not fetch zone details for a workload administrator awaiting a panel decision", async () => {
    const reads: string[] = [];
    server.use(
      http.get("/users/me", () => HttpResponse.json({
        id: 9, username: "workload-admin", role: "scoped",
        permissionsByCluster: { local: { "*": ["config:manage", "config:read"] }, edge: { "*": ["*"] } },
      })),
      http.get("/dns/zones/example-com", ({ request }) => {
        reads.push(request.url);
        return HttpResponse.json(makeZone());
      }),
      http.get("/dns/zones/example-com/records", ({ request }) => {
        reads.push(request.url);
        return HttpResponse.json({ items: [] });
      }),
    );
    route.search = { cluster: "edge" };
    renderWithQuery(<DnsZoneDetailPage />);
    expect(await screen.findByRole("button", { name: "General" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "DNS zones" })).toBeNull();
    expect(screen.queryByText("example.com")).toBeNull();
    expect(reads).toEqual([]);
  });

  it("reads the zone from the cluster named in the URL", async () => {
    route.search = { cluster: "edge" };
    const clusters: (string | null)[] = [];
    server.use(
      http.get("/dns/zones/example-com", ({ request }) => {
        clusters.push(new URL(request.url).searchParams.get("cluster"));
        return HttpResponse.json(makeZone({ cluster: "edge" }));
      }),
      http.get("/dns/zones/example-com/records", () => HttpResponse.json({ items: [] })),
    );
    renderWithQuery(<DnsZoneDetailPage />);
    expect(await screen.findByRole("heading", { name: "example.com" })).toBeInTheDocument();
    expect(clusters[0]).toBe("edge");
  });
});
