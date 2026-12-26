// Admin settings > Add-ons (spec 058, T094): the section is reachable from the
// settings nav, from /admin?section=addons and from the DNS zones card, and
// only for administrators.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { makeAddonList } from "@/test/addonFactories";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}));

import { AdminSettingsPage } from "./AdminSettings";

afterEach(() => {
  server.resetHandlers();
  window.history.replaceState(null, "", "/");
});

const serveAddons = () => server.use(http.get("/admin/addons", () => HttpResponse.json(makeAddonList())));

describe("AdminSettings add-ons", () => {
  it("opens the list from the settings nav", async () => {
    serveAddons();
    renderWithQuery(<AdminSettingsPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Add-ons" }));
    expect(await screen.findByTestId("addon-dns")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add-ons" })).toHaveAttribute("aria-current", "page");
  });

  it("opens on the section for /admin?section=addons", async () => {
    window.history.replaceState(null, "", "/admin?section=addons");
    serveAddons();
    renderWithQuery(<AdminSettingsPage />);
    expect(await screen.findByTestId("addons-card")).toBeInTheDocument();
  });

  it("leads there from DNS zones when the DNS add-on is not installed", async () => {
    window.history.replaceState(null, "", "/admin?section=dnsZones");
    serveAddons();
    server.use(http.get("/dns/zones", () => new HttpResponse("not found\n", { status: 404 })));
    renderWithQuery(<AdminSettingsPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Open Add-ons" }));
    expect(await screen.findByTestId("addons-card")).toBeInTheDocument();
  });

  it("neither shows nor asks for the list without the administrator permission", async () => {
    window.history.replaceState(null, "", "/admin?section=addons");
    let asked = false;
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        role: "settings", permissions: undefined,
        permissionsByCluster: { local: { "*": ["config:read", "config:manage"] } },
      }))),
      http.get("/admin/addons", () => { asked = true; return HttpResponse.json(makeAddonList()); }),
    );
    renderWithQuery(<AdminSettingsPage />);
    expect(await screen.findByRole("button", { name: "Telemetry" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add-ons" })).toBeNull();
    expect(screen.queryByTestId("addons-card")).toBeNull();
    expect(asked).toBe(false);
  });
});
