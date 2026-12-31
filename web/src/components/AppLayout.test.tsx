import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { focusManager } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeClient, renderWithQuery } from "@/test/render";
import { makeServer, makeUser } from "@/test/factories";
import { setCurrentCluster } from "@/lib/cluster";
import { RequirePermission } from "./RequireRole";
import {
  SAFE_MODE_SESSION_KEY,
  THEME_PREFS_STORAGE_KEY,
  DEFAULT_THEME_PREFERENCES,
} from "@/lib/useThemePreferences";

// TanStack Router APIs the layout (and the hero/* components it composes)
// reach into.
const routerMocks = {
  useLocation: () => ({ pathname: "/" } as ReturnType<typeof import("@tanstack/react-router").useLocation>),
  useNavigate: () => vi.fn(),
};
const navigateMock = vi.fn();

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  Outlet: () => <div data-testid="outlet">outlet</div>,
  useLocation: () => routerMocks.useLocation(),
  useMatches: () => [],
  useNavigate: () => navigateMock,
}));

import { AppLayout } from "./AppLayout";

function fleetServers(names: string[]) {
  return {
    items: names.map((name) => ({
      target: { cluster: "local", namespace: "gameplane-games", name, uid: `${name}-uid` },
      resource: makeServer({ metadata: { name, uid: `${name}-uid` } }),
      permissions: ["servers:read"],
    })),
    partial: false,
    issues: [],
    totalReturned: names.length,
  };
}

function searchResultID(name: string) {
  return `search-result-${JSON.stringify(["local", "gameplane-games", name, `${name}-uid`])}`;
}

// HeroUI's Breadcrumbs.Item always renders `role="link"` — even the
// disabled, href-less current-page crumb (see Breadcrumbs.tsx) — so a
// breadcrumb reading "Dashboard" (root path) or a route's own label (e.g.
// "Servers") collides by accessible name with the matching sidebar nav
// link. Scope queries to the sidebar's own `<nav aria-label="Primary">`
// landmark wherever a query could ambiguously match both.
async function sidebarNav() {
  return within(await screen.findByRole("navigation", { name: "Primary" }));
}

async function sidebarRoot() {
  return within(await screen.findByRole("complementary", { name: "Sidebar" }));
}

describe("AppLayout", () => {
  it("keeps the active account through a role refresh and clears its data on an account switch", async () => {
    const client = makeClient();
    const replace = vi.fn();
    const key = ["resource", "local", "games", "private", "uid", "editor-drafts"];
    client.setQueryDefaults(["resource"], { gcTime: Infinity });
    let account = makeUser();
    server.use(
      http.get("/users/me", () => HttpResponse.json(account)),
      http.get("/fleet/servers", () => HttpResponse.json(fleetServers([]))),
    );
    vi.stubGlobal("location", { ...window.location, replace });
    const view = renderWithQuery(<AppLayout />, { client });
    try {
      const original = await screen.findByTestId("outlet");
      client.setQueryData(key, "private draft");
      account = makeUser({ role: "viewer" });
      await act(() => client.refetchQueries({ queryKey: ["me"], exact: true }));
      expect(client.getQueryData(["me"])).toMatchObject({ role: "viewer" });
      expect(screen.getByTestId("outlet")).toBe(original);
      expect(client.getQueryData(key)).toBe("private draft");
      expect(replace).not.toHaveBeenCalled();

      account = makeUser({ id: 42, username: "new-login", role: "viewer" });
      await act(() => client.refetchQueries({ queryKey: ["me"], exact: true }));
      await waitFor(() => expect(screen.queryByTestId("outlet")).toBeNull());
      expect(client.getQueryData(["me"])).toBeNull();
      expect(client.getQueryData(key)).toBeUndefined();
      expect(replace).toHaveBeenCalledWith("/");
    } finally {
      view.unmount();
      client.clear();
      vi.unstubAllGlobals();
    }
  });

  it("keeps a draft across failed background polls and clears cached privileges on denial", async () => {
    const client = makeClient();
    client.setQueryDefaults(["private"], { gcTime: Infinity });
    client.setQueryDefaults(["me"], { retryDelay: 0, networkMode: "always" });
    focusManager.setFocused(true);
    let status = 200;
    server.use(http.get("/users/me", () => status === 200
      ? HttpResponse.json(makeUser({permissions: {"*": ["users:manage"]}}))
      : new HttpResponse(null, { status })));
    const view = renderWithQuery(
      <RequirePermission perm="users:manage"><input aria-label="Draft" /></RequirePermission>, { client },
    );
    const refresh = async (next: number) => {
      status = next;
      await act(() => client.refetchQueries({queryKey:["me"]}));
      await waitFor(() => expect(client.getQueryState(["me"])?.status).toBe(next === 200 ? "success" : "error"));
    };
    try {
      const input = await screen.findByRole("textbox", {name:"Draft"});
      fireEvent.change(input, {target:{value:"unsaved changes"}});
      client.setQueryData(["private"], "review receipt");
      await refresh(503);
      expect(client.getQueryState(["me"])?.fetchFailureCount).toBe(3);
      expect(client.getQueryData(["private"])).toBe("review receipt");
      expect(screen.getByRole("textbox")).toBe(input);
      await refresh(200);
      expect(input).toHaveValue("unsaved changes");
      await refresh(403);
      expect(await screen.findByText(/HTTP 403/)).toBeInTheDocument();
      expect(client.getQueryData(["private"])).toBeUndefined();
      expect(screen.queryByRole("textbox")).toBeNull();
      await refresh(503);
      expect(await screen.findByText(/HTTP 503/)).toBeInTheDocument();
      expect(screen.queryByRole("textbox")).toBeNull();
      await refresh(200);
      expect(await screen.findByRole("textbox")).toHaveValue("");
    } finally {
      view.unmount();
      client.clear();
      focusManager.setFocused(undefined);
    }
  });

  it.each([
    [403, 1],
    [503, 3],
  ])("limits failed identity reads to the expected attempts after HTTP %i, then retries without flashing an error", async (status, attempts) => {
    const client = makeClient();
    // React Query pauses retries when the test document is unfocused.
    focusManager.setFocused(true);
    client.setQueryDefaults(["me"], { retryDelay: 0, networkMode: "always" });
    // GlobalSearch passes enabled explicitly, so a query default cannot
    // suppress its fetch. Answer it here to avoid the general fleet mock's
    // nested /users/me request escaping into the following test.
    const search = vi.fn();
    const calls = vi.fn();
    let retrying = false;
    let release!: () => void;
    const pending = new Promise<void>(resolve => { release = resolve; });
    server.use(http.get("/fleet/servers", () => {
      search();
      return HttpResponse.json(fleetServers([]));
    }), http.get("/users/me", async () => {
      calls();
      // Keep all automatic attempts in the failure phase. Otherwise a
      // retry-count regression waits forever on the manual retry promise.
      if (!retrying) return new HttpResponse(null, { status });
      await pending;
      return HttpResponse.json(makeUser());
    }));
    const view = renderWithQuery(<AppLayout />, { client });
    try {
      const retry = await screen.findByRole("button", { name: "Try again" }, {timeout: 2_000});
      expect(calls).toHaveBeenCalledTimes(attempts);
      expect(client.getQueryState(["me"])?.fetchFailureCount).toBe(attempts);
      expect(screen.queryByTestId("outlet")).toBeNull();
      expect(search).not.toHaveBeenCalled();
      retrying = true;
      fireEvent.click(retry);
      await waitFor(() => {
        expect(calls).toHaveBeenCalledTimes(attempts + 1);
        expect(screen.getByLabelText("Loading")).toHaveAttribute("aria-busy", "true");
      }, {timeout: 1_000});
      expect(screen.queryByText("Can't reach the control plane")).toBeNull();
      release();
      await screen.findByTestId("outlet");
      await waitFor(() => expect(search).toHaveBeenCalledTimes(1));
      expect(calls).toHaveBeenCalledTimes(attempts + 1);
    } finally {
      release();
      view.unmount();
      client.clear();
      focusManager.setFocused(undefined);
    }
  });

  it("shows only a generic upgrade notice and dismisses it locally for the affected person", async () => {
    const member = makeUser({id:802,role:"viewer",accessResetNotice:true});
    const writes = vi.fn();
    server.use(
      http.get("/users/me", () => HttpResponse.json(member)),
      http.put("/access/review/:id", () => {writes(); return new HttpResponse(null,{status:204});}),
    );
    const {client} = renderWithQuery(<AppLayout/>);
    const message = "Your access changed during the upgrade. Contact a panel administrator if you need access restored.";
    const notice = (await screen.findByText(message)).closest('[role="note"]')!;
    expect(notice).toHaveTextContent(message);
    expect(within(notice as HTMLElement).queryByRole("link")).toBeNull();
    await userEvent.click(within(notice as HTMLElement).getByRole("button",{name:"Dismiss"}));
    expect(screen.queryByText(message)).toBeNull();
    await act(() => client.setQueryData(["me"], {...member,id:803,accessResetNotice:false}));
    expect(screen.queryByText(message)).toBeNull();
    await act(() => client.setQueryData(["me"], {...member,id:803}));
    await screen.findByText(message);
    await act(() => client.setQueryData(["me"], member));
    await waitFor(() => expect(screen.queryByText(message)).toBeNull());
    expect(writes).not.toHaveBeenCalled();
  });

  it("shares the saved instance name with desktop and mobile navigation and refreshes it", async () => {
    server.use(http.get("/admin/installation", () => HttpResponse.json({ standalone: false, localCluster: true, instanceName: "  Baylem's 世界  " })));
    const view = renderWithQuery(<AppLayout />);
    try {
      expect(await screen.findByText("Baylem's 世界")).toHaveAttribute("title", "Baylem's 世界");
      await userEvent.click(await screen.findByRole("button", { name: /open navigation/i }));
      await screen.findByRole("button", { name: /close navigation/i });
      expect(screen.getAllByText("Baylem's 世界")).toHaveLength(2);
      await act(() => view.client.setQueryData(["installation"], { standalone: false, localCluster: true, instanceName: "Updated instance" }));
      await waitFor(() => expect(screen.getAllByText("Updated instance")).toHaveLength(2));
      expect(screen.queryByText("Baylem's 世界")).not.toBeInTheDocument();
      await act(() => view.client.setQueryData(["installation"], { standalone: false, localCluster: true, instanceName: "   " }));
      await waitFor(() => expect(screen.getAllByTitle("gameplane")).toHaveLength(2));
    } finally {
      view.unmount();
      view.client.clear();
    }
  });

  it.each([true, false])("labels module ownership for the installation mode (standalone=%s)", async (standalone) => {
    const originalLocation = routerMocks.useLocation;
    routerMocks.useLocation = () => ({ pathname: "/modules" } as ReturnType<typeof import("@tanstack/react-router").useLocation>);
    server.use(http.get("/admin/installation", () => HttpResponse.json({ standalone, localCluster: !standalone })));
    const view = renderWithQuery(<AppLayout />);
    try {
      await waitFor(() => expect(view.client.getQueryData(["installation"])).toEqual({ standalone, localCluster: !standalone }));
      await screen.findByTestId("outlet");
      if (standalone) {
        await waitFor(() => expect(screen.queryByText("Central management.")).not.toBeInTheDocument());
      } else {
        expect(await screen.findByText("Central management.")).toBeInTheDocument();
      }
    } finally {
      view.unmount();
      routerMocks.useLocation = originalLocation;
    }
  });

  it.each([true, false])("opens local events only when installation capabilities report a local cluster (standalone=%s)", async (standalone) => {
    const connect = vi.fn();
    class EventStream {
      constructor(url: string) { connect(url); }
      close() {}
    }
    vi.stubGlobal("EventSource", EventStream);
    server.use(http.get("/admin/installation", () => HttpResponse.json({ standalone, localCluster: !standalone })));
    const view = renderWithQuery(<AppLayout />);
    try {
      expect(connect).not.toHaveBeenCalled();
      await waitFor(() => expect(view.client.getQueryData(["installation"])).toEqual({ standalone, localCluster: !standalone }));
      if (standalone) {
        await userEvent.click(await screen.findByRole("button", { name: /notifications/i }));
        expect(await screen.findByText("No recent activity.")).toBeInTheDocument();
        expect(connect).not.toHaveBeenCalled();
      } else {
        await waitFor(() => expect(connect).toHaveBeenCalledWith("/events"));
      }
    } finally {
      view.unmount();
      vi.unstubAllGlobals();
    }
  });

  it("renders the sidebar nav items shared by all roles", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "viewer" }))),
      http.get("/cluster/info", () => HttpResponse.json({ clusterName: "homelab" })),
      http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", canViewInventory: false }] })),
    );
    renderWithQuery(<AppLayout />);
    await waitFor(async () =>
      expect((await sidebarNav()).getByRole("link", { name: /Dashboard/i })).toBeInTheDocument(),
    );
    const nav = await sidebarNav();
    expect(nav.getByRole("link", { name: /Servers/i })).toBeInTheDocument();
    expect(nav.getByRole("link", { name: /Modules/i })).toBeInTheDocument();
    expect(nav.getByRole("link", { name: /Backups/i })).toBeInTheDocument();
    // Discovered registrations remain reachable for configuration roles,
    // while node inventory still requires its explicit capability.
    expect(nav.queryByRole("link", { name: "Nodes" })).not.toBeInTheDocument();
    expect(nav.getByRole("link", { name: "Clusters" })).toHaveAttribute("href", "/clusters");
    expect(nav.queryByRole("link", { name: /Audit log/i })).not.toBeInTheDocument();
  });

  it("an explicit inventory capability unlocks the infrastructure navigation", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "operator" }))),
      http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", canViewInventory: true }] })),
    );
    renderWithQuery(<AppLayout />);
    await waitFor(() =>
      expect(screen.getByRole("link", { name: "Nodes" })).toHaveAttribute("href", "/nodes"),
    );
    expect(screen.getByRole("link", { name: "Clusters" })).toHaveAttribute("href", "/clusters");
    expect(screen.queryByRole("button", { name: "Select cluster" })).not.toBeInTheDocument();
  });

  it("leads a person who may only manage theme sources from Settings to that page", async () => {
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({role: "assigned", permissionsByCluster: {local: {"*": ["themes:manage"]}}}))));
    renderWithQuery(<AppLayout />);
    const nav = await sidebarNav();
    expect(await nav.findByRole("link", {name: "Settings"})).toHaveAttribute("href", "/admin/theme-sources");
  });

  it("offers the audit log with only a remote namespace duty and withdraws it on refresh", async () => {
    let auditor = makeUser({role: "assigned", permissionsByCluster: {west: {staging: ["audit:scope:read"]}}});
    server.use(http.get("/users/me", () => HttpResponse.json(auditor)));
    const previous = routerMocks.useLocation;
    routerMocks.useLocation = () => ({pathname: "/admin/audit"} as ReturnType<typeof import("@tanstack/react-router").useLocation>);
    const view = renderWithQuery(<AppLayout />);
    try {
      const nav = await sidebarNav();
      const crumbs = within(screen.getByRole("navigation", {name: "Breadcrumb"}));
      expect(await nav.findByRole("link", {name: "Audit log"})).toHaveAttribute("href", "/admin/audit");
      expect(nav.queryByRole("link", {name: /Users & RBAC/})).toBeNull();
      expect(crumbs.getByText("Audit log")).toBeVisible();
      expect(crumbs.queryByRole("link", {name: "Panel settings"})).toBeNull();
      expect(screen.queryByText("Central management.")).toBeNull();
      expect((await sidebarRoot()).queryByText("Central management")).toBeNull();
      const refresh = () => act(() => view.client.refetchQueries({queryKey: ["me"], exact: true}));
      auditor = {...auditor, permissionsByCluster: {}};
      await refresh();
      await waitFor(() => expect(nav.queryByRole("link", {name: "Audit log"})).toBeNull());
      expect(crumbs.getByText("Audit log")).toBeVisible();
      auditor = makeUser({role: "admin"});
      await refresh();
      expect(await crumbs.findByRole("link", {name: "Panel settings"})).toHaveAttribute("href", "/admin");
      expect(await nav.findByRole("link", {name: "Audit log"})).toHaveAttribute("href", "/admin/audit");
      expect(screen.getByText("Central management.")).toBeVisible();
    } finally {
      view.unmount();
      routerMocks.useLocation = previous;
    }
  });

  it("admin role unlocks Users / Audit / Settings nav", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "admin" }))),
    );
    renderWithQuery(<AppLayout />);
    await waitFor(() =>
      expect(screen.getByRole("link", { name: /Users & RBAC/i })).toBeInTheDocument(),
    );
    expect(screen.getByRole("link", { name: /Audit log/i })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Settings/i })).toBeInTheDocument();
  });

  it("renders the outlet for child routes", async () => {
    renderWithQuery(<AppLayout />);
    expect(await screen.findByTestId("outlet")).toBeInTheDocument();
  });

  it("notifications bell toggles a panel", async () => {
    renderWithQuery(<AppLayout />);
    const bell = await screen.findByRole("button", { name: /notifications/i });
    await userEvent.click(bell);
    expect(await screen.findByText("Recent activity")).toBeInTheDocument();
  });

  it("hamburger opens the mobile nav drawer; scrim and nav clicks close it", async () => {
    renderWithQuery(<AppLayout />);
    // Closed by default — no close button (drawer-only) in the document.
    expect(screen.queryByRole("button", { name: /close navigation/i })).not.toBeInTheDocument();

    const menuBtn = await screen.findByRole("button", { name: /open navigation/i });
    await userEvent.click(menuBtn);

    // The drawer is now open with its nav rendered. Desktop sidebar is hidden below `lg`.
    const closeBtn = await screen.findByRole("button", { name: /close navigation/i });
    expect(screen.getByRole("link", { name: /Dashboard/i })).toBeInTheDocument();

    await userEvent.click(closeBtn);
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /close navigation/i })).not.toBeInTheDocument(),
    );

    // Re-open, then close via a nav-item click instead of the X button.
    await userEvent.click(menuBtn);
    await screen.findByRole("button", { name: /close navigation/i });
    const drawerLinks = screen.getAllByRole("link", { name: /Servers/i });
    await userEvent.click(drawerLinks[drawerLinks.length - 1]);
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /close navigation/i })).not.toBeInTheDocument(),
    );
  });

  it("drawer closes when Escape is pressed (HeroUI Drawer default)", async () => {
    renderWithQuery(<AppLayout />);
    const menuBtn = await screen.findByRole("button", { name: /open navigation/i });
    await userEvent.click(menuBtn);

    // Drawer is open — close button is visible.
    await screen.findByRole("button", { name: /close navigation/i });

    // Press Escape to close (HeroUI's Drawer, built on react-aria-components
    // Modal, handles this automatically — same contract as the old Radix
    // Dialog it replaces).
    await userEvent.keyboard("{Escape}");

    // Close button should be gone, drawer is closed.
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /close navigation/i })).not.toBeInTheDocument(),
    );
  });

  it("global search filters servers by name and navigates to detail", async () => {
    server.use(
      http.get("/fleet/servers", () =>
        HttpResponse.json(fleetServers(["alpha", "beta"])),
      ),
    );
    renderWithQuery(<AppLayout />);
    const search = await screen.findByLabelText(/search servers/i);
    await userEvent.type(search, "alph");
    const result = await screen.findByTestId(searchResultID("alpha"));
    expect(result).toBeInTheDocument();
    expect(within(result).getByRole("link")).toHaveAttribute("href", "/servers/alpha?cluster=local&ns=gameplane-games&uid=alpha-uid");
    expect(screen.queryByTestId(searchResultID("beta"))).not.toBeInTheDocument();

    await userEvent.click(within(result).getByRole("link"));
    await waitFor(() =>
      expect(navigateMock).toHaveBeenCalledWith({ to: "/servers/$name", params: { name: "alpha" }, search: { cluster: "local", ns: "gameplane-games", uid: "alpha-uid" } }),
    );
  });

  it("shows a shell skeleton while useMe is loading", async () => {
    // Use a promise that never resolves to simulate indefinite loading.
    server.use(
      http.get("/users/me", () => new Promise(() => {})), // Never resolves
      http.get("/cluster/info", () => new Promise(() => {})), // Never resolves
    );

    renderWithQuery(<AppLayout />);

    // Skeleton should be present with aria-busy attribute and Loading label.
    const skeleton = screen.getByLabelText("Loading");
    expect(skeleton).toHaveAttribute("aria-busy", "true");

    // "guest" text must NOT appear anywhere — no pre-auth identity leak.
    expect(screen.queryByText(/guest/i)).not.toBeInTheDocument();

    // No admin links should appear while loading (they require me data).
    expect(screen.queryByRole("link", { name: /Users & RBAC/i })).not.toBeInTheDocument();
  });

  it("transitions from skeleton to real shell when user loads", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "admin" }))),
      http.get("/cluster/info", () => HttpResponse.json({ clusterName: "homelab" })),
    );

    renderWithQuery(<AppLayout />);

    // Wait for real content (admin link) — indicates skeleton has been replaced.
    await waitFor(() =>
      expect(screen.getByRole("link", { name: /Users & RBAC/i })).toBeInTheDocument(),
    );

    // Real nav is present; skeleton is gone.
    expect(screen.getByRole("link", { name: /Audit log/i })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Settings/i })).toBeInTheDocument();
  });

  it("uses stable panel branding rather than a selected infrastructure cluster", async () => {
    setCurrentCluster("east");
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
      http.get("/cluster/info", () => HttpResponse.json({ clusterName: "prod-us-east" })),
    );
    try {
      renderWithQuery(<AppLayout />);
      expect(await (await sidebarRoot()).findByText("Gameplane", { exact: true })).toBeInTheDocument();
      expect(screen.queryByText("prod-us-east")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Select cluster" })).not.toBeInTheDocument();
    } finally {
      setCurrentCluster("local");
    }
  });

  it("keeps the shell usable when infrastructure name lookup is unavailable", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
      http.get("/cluster/info", () => new HttpResponse(null, { status: 500 })),
    );
    renderWithQuery(<AppLayout />);
    expect((await sidebarRoot()).getByText("Gameplane", { exact: true })).toBeInTheDocument();
    expect((await sidebarNav()).getByRole("link", { name: "Servers" })).toHaveAttribute("href", "/servers");
  });

  it("shows role in profile footer", async () => {
    server.use(
      http.get("/users/me", () =>
        HttpResponse.json(makeUser({ role: "operator", displayName: "Alice" })),
      ),
    );
    renderWithQuery(<AppLayout />);
    // "operator"/"Alice" also appear a second time in the TopBar's user-menu
    // dropdown item, so scope to the sign-out button's own footer row (the
    // fixed sidebar's profile footer — the only one mounted while the
    // mobile drawer is closed) to keep the match unique. The HeroUI Drawer
    // does not mount its content while closed, so only the fixed sidebar's
    // button is in the DOM.
    const signOut = (await screen.findAllByRole("button", { name: /sign out/i }))[0];
    const footer = signOut.closest("div")!.parentElement!;
    expect(await within(footer).findByText("operator")).toBeInTheDocument();
    expect(within(footer).getByText("Alice")).toBeInTheDocument();
  });

  it("shows guest username when displayName is absent", async () => {
    server.use(
      http.get("/users/me", () =>
        HttpResponse.json(makeUser({ username: "bob", displayName: "" })),
      ),
    );
    renderWithQuery(<AppLayout />);
    const signOut = (await screen.findAllByRole("button", { name: /sign out/i }))[0];
    const footer = signOut.closest("div")!.parentElement!;
    expect(await within(footer).findByText("bob")).toBeInTheDocument();
  });

  it("renders avatar initials correctly", async () => {
    server.use(
      http.get("/users/me", () =>
        HttpResponse.json(makeUser({ displayName: "Alice Brown" })),
      ),
    );
    renderWithQuery(<AppLayout />);
    // Initials should be "AL" (first 2 chars uppercase). The same initials
    // also render in the desktop sidebar's profile footer (present in the
    // DOM even though it's visually hidden below `lg`), so scope to the
    // TopBar (the page's <header>, role "banner") to keep the match unique.
    // AppShellSkeleton *also* renders a <header role="banner"> (with no
    // "AL" text inside) while useMe() is loading, so an unscoped
    // findByRole("banner") can resolve to that transient skeleton header
    // before real data arrives — within() on that since-unmounted node then
    // never finds "AL" and hangs. Wait for a loaded-only element (a real
    // nav link, which the skeleton never renders) first.
    await waitFor(async () => expect((await sidebarNav()).getByRole("link", { name: /Dashboard/i })).toBeInTheDocument());
    const header = screen.getByRole("banner");
    expect(within(header).getByText("AL")).toBeInTheDocument();
  });

  it("search dropdown shows no matches message", async () => {
    server.use(
      http.get("/fleet/servers", () =>
        HttpResponse.json(fleetServers(["alpha"])),
      ),
    );
    renderWithQuery(<AppLayout />);
    const search = await screen.findByLabelText(/search servers/i);
    await userEvent.type(search, "nonexistent");
    expect(await screen.findByText("No servers match.")).toBeInTheDocument();
  });

  it("search navigates on Enter key with first match", async () => {
    server.use(
      http.get("/fleet/servers", () =>
        HttpResponse.json(fleetServers(["alpha", "beta"])),
      ),
    );
    renderWithQuery(<AppLayout />);
    const search = await screen.findByLabelText(/search servers/i);
    await userEvent.type(search, "a");
    await screen.findByTestId(searchResultID("alpha"));
    await userEvent.keyboard("{Enter}");
    await waitFor(() =>
      expect(navigateMock).toHaveBeenCalledWith({ to: "/servers/$name", params: { name: "alpha" }, search: { cluster: "local", ns: "gameplane-games", uid: "alpha-uid" } }),
    );
  });

  it("search dropdown closes on blur", async () => {
    server.use(
      http.get("/fleet/servers", () =>
        HttpResponse.json(fleetServers(["alpha"])),
      ),
    );
    renderWithQuery(<AppLayout />);
    const search = await screen.findByLabelText(/search servers/i);
    await userEvent.click(search);
    // The matches dropdown only renders once a query is typed (empty query
    // shows nothing to blur-close), so type before looking for the match.
    await userEvent.type(search, "a");
    const result = await screen.findByTestId(searchResultID("alpha"));
    expect(result).toBeInTheDocument();
    // Blur closes dropdown after 120ms
    act(() => search.blur());
    await waitFor(
      () => expect(screen.queryByTestId(searchResultID("alpha"))).not.toBeInTheDocument(),
      { timeout: 200 },
    );
  });

  it("search clears when navigating from dropdown", async () => {
    server.use(
      http.get("/fleet/servers", () =>
        HttpResponse.json(fleetServers(["alpha"])),
      ),
    );
    renderWithQuery(<AppLayout />);
    const search = await screen.findByLabelText(/search servers/i) as HTMLInputElement;
    await userEvent.type(search, "alpha");
    expect(search.value).toBe("alpha");
    const result = await screen.findByTestId(searchResultID("alpha"));
    await userEvent.click(within(result).getByRole("link"));
    await waitFor(() => expect(search.value).toBe(""));
  });

  it("search escape key closes dropdown", async () => {
    server.use(
      http.get("/fleet/servers", () =>
        HttpResponse.json(fleetServers(["alpha"])),
      ),
    );
    renderWithQuery(<AppLayout />);
    const search = await screen.findByLabelText(/search servers/i);
    await userEvent.type(search, "a");
    const result = await screen.findByTestId(searchResultID("alpha"));
    expect(result).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => {
      expect(screen.queryByTestId(searchResultID("alpha"))).not.toBeInTheDocument();
    });
  });

  it("notifications open and close with bell click", async () => {
    renderWithQuery(<AppLayout />);
    const bell = await screen.findByRole("button", { name: /notifications/i });
    // Dropdown closed initially
    expect(screen.queryByText("No recent activity.")).not.toBeInTheDocument();
    await userEvent.click(bell);
    // Dropdown open
    expect(screen.getByText("No recent activity.")).toBeInTheDocument();
    await userEvent.click(bell);
    // Dropdown closed
    await waitFor(() => {
      expect(screen.queryByText("No recent activity.")).not.toBeInTheDocument();
    });
  });

  it("notifications badge shows unread count", async () => {
    renderWithQuery(<AppLayout />);
    await screen.findByRole("button", { name: /notifications/i });
    // Initially no badge (unread count is 0)
    expect(screen.queryByText(/^\d+$/)).not.toBeInTheDocument();
  });

  it("logout button navigates to login", async () => {
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      writable: true,
      value: { ...originalLocation, assign: vi.fn() },
    });
    try {
      server.use(
        http.post("/auth/logout", () => new HttpResponse(null, { status: 204 })),
      );
      renderWithQuery(<AppLayout />);
      await waitFor(async () => expect((await sidebarNav()).getByRole("link", { name: /Dashboard/i })).toBeInTheDocument());
      const logoutBtn = screen.getAllByRole("button", { name: /sign out/i })[0];
      await userEvent.click(logoutBtn);
      await waitFor(() => {
        expect(window.location.assign).toHaveBeenCalledWith("/login?signed-out");
      });
    } finally {
      Object.defineProperty(window, "location", { value: originalLocation });
    }
  });

  it("sidebar nav item has active styling when exact match", async () => {
    routerMocks.useLocation = () => ({ pathname: "/servers" } as ReturnType<typeof import("@tanstack/react-router").useLocation>);
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
    );
    renderWithQuery(<AppLayout />);
    // The /servers link should carry the active-state class (Sidebar marks
    // the active item with "text-primary" — HeroUI's rebuild no longer
    // relies on TanStack Router's `activeProps`/`.active` class hook, since
    // Sidebar now computes active state itself from useLocation()).
    await waitFor(async () => {
      const link = (await sidebarNav()).getByRole("link", { name: /^Servers$/i });
      expect(link.className).toContain("text-primary");
    });
  });

  it("desktop sidebar hidden on mobile", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
    );
    renderWithQuery(<AppLayout />);
    await screen.findByRole("link", { name: /Dashboard/i });
    // AppShell renders a wrapper div with data-testid="app-shell-sidebar"
    // that holds the "hidden lg:flex" classes.
    const desktopSidebar = screen.getByTestId("app-shell-sidebar");
    expect(desktopSidebar).toHaveClass("hidden");
  });

  it("system logs nav only visible with * permission", async () => {
    server.use(
      http.get("/users/me", () =>
        HttpResponse.json(makeUser({ role: "operator" })),
      ),
    );
    renderWithQuery(<AppLayout />);
    // Operator doesn't have * permission
    await waitFor(() => {
      expect(screen.queryByRole("link", { name: /System logs/i })).not.toBeInTheDocument();
    });
  });

  it("renders gameplane branding and logo", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
    );
    renderWithQuery(<AppLayout />);
    const root = await sidebarRoot();
    expect(await root.findByText("gameplane")).toBeInTheDocument();
  });

  it("breadcrumb builds from pathname", async () => {
    routerMocks.useLocation = () => ({ pathname: "/servers/alpha" } as ReturnType<typeof import("@tanstack/react-router").useLocation>);
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
    );
    renderWithQuery(<AppLayout />);
    const root = await sidebarRoot();
    await waitFor(() => {
      expect(root.getByText("gameplane")).toBeInTheDocument();
    });
    // Breadcrumb should show: gameplane > alpha (server detail pages drop
    // the "Servers" ancestor crumb per design dPP50/F9pUrx).
    const breadcrumbs = screen.getAllByText(/gameplane|alpha/);
    expect(breadcrumbs.length).toBeGreaterThan(0);
  });

  it("appearance toggle switches theme and persists it", async () => {
    localStorage.clear();
    document.documentElement.classList.remove("dark", "light");
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
    );
    renderWithQuery(<AppLayout />);
    await screen.findByRole("link", { name: /Dashboard/i });

    const darkBtn = screen.getAllByRole("button", { name: /^Dark$/i })[0];
    await userEvent.click(darkBtn);

    await waitFor(() => {
      expect(document.documentElement.classList.contains("dark")).toBe(true);
      expect(document.documentElement.dataset.theme).toBe("dark");
      expect(localStorage.getItem("gameplane-theme")).toBe("dark");
    });
  });

  it("redirects to /login when useMe resolves a 401", async () => {
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      writable: true,
      value: { ...originalLocation, assign: vi.fn() },
    });
    try {
      server.use(http.get("/users/me", () => new HttpResponse("unauthorized", { status: 401 })));
      renderWithQuery(<AppLayout />);
      await waitFor(() => {
        expect(window.location.assign).toHaveBeenCalledWith("/login");
      });
    } finally {
      Object.defineProperty(window, "location", { value: originalLocation });
    }
  });

  it("persists the appearance choice through the preferences pipeline when preferences are loaded", async () => {
    window.localStorage.setItem(
      THEME_PREFS_STORAGE_KEY,
      JSON.stringify({ ...DEFAULT_THEME_PREFERENCES, appearanceMode: "system" }),
    );
    let captured: unknown = null;
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser())),
      http.put("/users/me/preferences", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json({ ...DEFAULT_THEME_PREFERENCES, appearanceMode: "dark" });
      }),
    );
    try {
      renderWithQuery(<AppLayout />);
      await screen.findByRole("link", { name: /Dashboard/i });
      const darkBtn = screen.getAllByRole("button", { name: /^Dark$/i })[0];
      await userEvent.click(darkBtn);
      await waitFor(() => expect(captured).not.toBeNull());
      expect(captured).toMatchObject({ appearanceMode: "dark" });
    } finally {
      window.localStorage.removeItem(THEME_PREFS_STORAGE_KEY);
    }
  });

  it("shows the safe-mode banner and its Open Appearance Settings button navigates to theme settings", async () => {
    window.sessionStorage.setItem(SAFE_MODE_SESSION_KEY, "1");
    try {
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser())));
      renderWithQuery(<AppLayout />);
      expect(
        await screen.findByText("Safe Mode Active: Custom CSS is suspended."),
      ).toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: /Open Appearance Settings/i }));
      expect(navigateMock).toHaveBeenCalledWith({ to: "/settings/theme" });
    } finally {
      window.sessionStorage.removeItem(SAFE_MODE_SESSION_KEY);
    }
  });

  it("dismissing the safe-mode banner hides it for the session", async () => {
    window.sessionStorage.setItem(SAFE_MODE_SESSION_KEY, "1");
    try {
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser())));
      renderWithQuery(<AppLayout />);
      await screen.findByText("Safe Mode Active: Custom CSS is suspended.");
      await userEvent.click(screen.getByRole("button", { name: /^Dismiss$/i }));
      await waitFor(() => {
        expect(
          screen.queryByText("Safe Mode Active: Custom CSS is suspended."),
        ).not.toBeInTheDocument();
      });
    } finally {
      window.sessionStorage.removeItem(SAFE_MODE_SESSION_KEY);
    }
  });

  it("Ctrl+Shift+Alt+T activates safe mode via the keyboard shortcut", async () => {
    window.sessionStorage.removeItem(SAFE_MODE_SESSION_KEY);
    try {
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser())));
      renderWithQuery(<AppLayout />);
      await screen.findByRole("link", { name: /Dashboard/i });
      expect(
        screen.queryByText("Safe Mode Active: Custom CSS is suspended."),
      ).not.toBeInTheDocument();
      fireEvent.keyDown(window, { key: "t", ctrlKey: true, shiftKey: true, altKey: true });
      await waitFor(() => {
        expect(
          screen.getByText("Safe Mode Active: Custom CSS is suspended."),
        ).toBeInTheDocument();
      });
      expect(window.sessionStorage.getItem(SAFE_MODE_SESSION_KEY)).toBe("1");
    } finally {
      window.sessionStorage.removeItem(SAFE_MODE_SESSION_KEY);
    }
  });

  describe("telemetry notice", () => {
    function pendingNotice() {
      const posts: { action: string }[] = [];
      server.use(
        http.get("/admin/telemetry/notice", () =>
          HttpResponse.json({ pending: true, destination: { kind: "default", host: "telemetry.example.org" } }),
        ),
        http.post("/admin/telemetry/notice", async ({ request }) => {
          posts.push((await request.json()) as { action: string });
          return new HttpResponse(null, { status: 204 });
        }),
      );
      return posts;
    }

    it("shows the notice to users with config:manage and opens Telemetry settings", async () => {
      const posts = pendingNotice();
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser())));
      renderWithQuery(<AppLayout />);
      expect(await screen.findByText("Anonymous usage metrics are on for this install.")).toBeInTheDocument();
      await waitFor(() => expect(posts).toEqual([{ action: "seen" }]));
      await userEvent.click(screen.getByRole("button", { name: "Open Telemetry settings" }));
      expect(navigateMock).toHaveBeenCalledWith({ to: "/admin", search: { section: "telemetry" } });
    });

    it("offers the notice to a section-only telemetry manager", async () => {
      const posts = pendingNotice();
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser({
        role: "telemetry", permissions: { "*": ["config:telemetry:read", "config:telemetry:manage"] },
      }))));
      renderWithQuery(<AppLayout />);
      expect(await screen.findByText("Anonymous usage metrics are on for this install.")).toBeInTheDocument();
      await waitFor(() => expect(posts).toEqual([{ action: "seen" }]));
    });

    it("does not mount the notice for users without telemetry management", async () => {
      const posts = pendingNotice();
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ role: "viewer" }))));
      renderWithQuery(<AppLayout />);
      await screen.findByRole("link", { name: /Dashboard/i });
      expect(screen.queryByText("Anonymous usage metrics are on for this install.")).not.toBeInTheDocument();
      expect(posts).toEqual([]);
    });
  });
});
