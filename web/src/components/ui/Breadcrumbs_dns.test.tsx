// Breadcrumbs above a DNS zone's detail page (spec 046, T059; design
// 440032010-9551): Settings > DNS zones > <the zone's domain>.
import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { buildCrumbs } from "./Breadcrumbs";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  useLocation: () => ({ pathname: "/" } as ReturnType<typeof import("@tanstack/react-router").useLocation>),
}));

describe("buildCrumbs for DNS zones", () => {
  it("labels the leaf with the domain the page supplies", () => {
    const path = "/admin/dns-zones/games-example-org";
    expect(buildCrumbs(path, undefined, undefined, { [path]: "games.example.org" })).toEqual([
      { label: "gameplane", to: "/" },
      { label: "Panel settings", to: "/admin" },
      // /admin/dns-zones redirects to /admin?section=dnsZones (router/tree.tsx).
      { label: "DNS zones", to: "/admin/dns-zones" },
      { label: "games.example.org", to: path },
    ]);
  });

  it("falls back to the object name until the zone is known", () => {
    expect(buildCrumbs("/admin/dns-zones/games-example-org").at(-1)).toEqual({
      label: "games-example-org", to: "/admin/dns-zones/games-example-org",
    });
  });

  it("ignores a label supplied for another path", () => {
    const crumbs = buildCrumbs("/admin", undefined, undefined, { "/admin/dns-zones/x": "x.example.org" });
    expect(crumbs).toEqual([{ label: "gameplane", to: "/" }, { label: "Panel settings", to: "/admin" }]);
  });

  it("adds no section crumb to the list, like every other Panel settings section", () => {
    expect(buildCrumbs("/admin")).toEqual([{ label: "gameplane", to: "/" }, { label: "Panel settings", to: "/admin" }]);
  });
});
