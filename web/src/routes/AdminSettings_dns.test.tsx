// Admin settings > DNS zones (spec 046, T059): the section is reachable from
// the settings nav and from /admin?section=dnsZones.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeZone } from "@/test/dnsFactories";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ children, to, params, search, ...rest }: { children: ReactNode; to: string; params?: Record<string, string>; search?: Record<string, string> } & Record<string, unknown>) => {
    let href = to;
    for (const [key, value] of Object.entries(params ?? {})) href = href.replace(`$${key}`, value);
    const query = new URLSearchParams(search ?? {}).toString();
    return <a href={query ? `${href}?${query}` : href} {...rest}>{children}</a>;
  },
}));

import { AdminSettingsPage } from "./AdminSettings";

afterEach(() => {
  server.resetHandlers();
  window.history.replaceState(null, "", "/");
});

describe("AdminSettings DNS zones", () => {
  it("opens the DNS zones card from the settings nav", async () => {
    server.use(http.get("/dns/zones", () => HttpResponse.json({ items: [makeZone()] })));
    renderWithQuery(<AdminSettingsPage />);
    await screen.findByRole("heading", { name: /Admin settings/i });
    await userEvent.click(await screen.findByRole("button", { name: "DNS zones" }));
    // The list withdraws the old card when the set of authorized destinations changes.
    await screen.findByTestId("dns-zone-row");
    const card = within(screen.getByTestId("dns-zones-card"));
    expect(card.getByText("example.com")).toBeInTheDocument();
    expect(card.getByRole("button", { name: "Add zone" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "DNS zones" })).toHaveAttribute("aria-current", "page");
  });

  it("opens on the DNS zones section for /admin?section=dnsZones", async () => {
    window.history.replaceState(null, "", "/admin?section=dnsZones");
    server.use(http.get("/dns/zones", () => HttpResponse.json({ items: [] })));
    renderWithQuery(<AdminSettingsPage />);
    expect(await screen.findByText("No DNS zones yet")).toBeInTheDocument();
  });

  it("explains that DNS publishing is off when the cluster has no DNS layer", async () => {
    window.history.replaceState(null, "", "/admin?section=dnsZones");
    server.use(http.get("/dns/zones", () => new HttpResponse("not found", { status: 404 })));
    renderWithQuery(<AdminSettingsPage />);
    expect(await screen.findByText("DNS publishing is not enabled")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add zone" })).toBeNull();
  });
});
