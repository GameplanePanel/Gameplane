import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { cleanup, act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeClient, renderWithQuery } from "@/test/render";
import { setCurrentCluster } from "@/lib/cluster";
import { ClustersPage } from "./Clusters";
import { ModulesPage } from "./Modules";
import { AdminLogsPage } from "./AdminLogs";
import { AdminSettingsPage } from "./AdminSettings";
import { ModuleSourcesPanel } from "@/components/modules/ModuleSourcesPanel";
import { makeCatalog, makeModuleSource, makeUser } from "@/test/factories";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}));

function standalone(clusters: Array<{ name: string; displayName?: string; canViewInventory?: boolean }> = []) {
  server.use(
    http.get("/admin/installation", () => HttpResponse.json({ standalone: true, localCluster: false })),
    http.get("/clusters", () => HttpResponse.json({ canRegister:true, items: clusters })),
  );
}

afterEach(() => {
  cleanup();
  setCurrentCluster("local");
});

describe("standalone panel", () => {
  it.each([
    { resource: "me", status: 503, retained: true },
    { resource: "clusters", status: 503, retained: true },
    { resource: "installation", status: 503, retained: true },
    { resource: "me", status: 401, retained: false },
    { resource: "me", status: 403, retained: false },
  ])("handles a cached $resource failure ($status) without assuming another target", async ({ resource, status, retained }) => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    let unavailable = false;
    const path = resource === "me" ? "/users/me" : resource === "installation" ? "/admin/installation" : "/clusters";
    const success = resource === "me" ? makeUser() : resource === "installation"
      ? { standalone: true, localCluster: false, version: "dev" } : { items: [{ name: "east" }] };
    server.use(http.get(path, () => unavailable ? HttpResponse.text("unavailable", { status }) : HttpResponse.json(success)),
      http.get("/modules/catalog", () => HttpResponse.json({ items: [makeCatalog({ installed: false })] })));
    const client = makeClient();
    client.setQueryDefaults(["me"], { retryDelay: 0 });
    renderWithQuery(<ModulesPage />, { client });
    await userEvent.click(await screen.findByRole("button", { name: "Install" }));
    await userEvent.clear(screen.getByLabelText("Install as"));
    await userEvent.type(screen.getByLabelText("Install as"), "retained-draft");
    unavailable = true;
    await act(async () => { await client.refetchQueries({ queryKey: [resource] }); });
    expect(client.getQueryState([resource])?.status).toBe("error");
    // The fetch settles before TanStack's scheduled observer notification commits.
    await waitFor(() => {
      expect(screen.getByText(resource === "me" ? "Couldn't load your permissions." : resource === "clusters"
        ? "Couldn't load registered clusters." : "Couldn't load installation capabilities.")).toBeInTheDocument();
      if (retained) expect(screen.getByLabelText("Install as")).toHaveValue("retained-draft");
      else expect(screen.queryByLabelText("Install as")).not.toBeInTheDocument();
    });
  });
  it.each(["catalog", "sources"])("retains an open draft through failed background %s refreshes", async (kind) => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    let unavailable = false;
    server.use(http.get(`/modules/${kind}`, () => unavailable
      ? HttpResponse.text("unavailable", { status: 503 })
      : HttpResponse.json({ items: kind === "catalog" ? [makeCatalog({ installed: false })] : [makeModuleSource()] })));
    const { client } = renderWithQuery(kind === "catalog" ? <ModulesPage /> : <ModuleSourcesPanel />);
    await userEvent.click(await screen.findByRole("button", { name: kind === "catalog" ? "Install" : "Add source" }));
    const field = kind === "catalog" ? screen.getByLabelText("Install as") : screen.getByPlaceholderText("community");
    await userEvent.clear(field);
    await userEvent.type(field, "my-draft");
    unavailable = true;
    const queryKey = [kind === "catalog" ? "modules-catalog" : "module-sources", "east"];
    await act(async () => { await client.refetchQueries({ queryKey }); });
    expect(client.getQueryCache().find({queryKey, exact:false})?.state.status).toBe("error");
    await waitFor(() => {
      expect(screen.getByText(`Failed to load module ${kind}.`)).toBeInTheDocument();
      expect(field).toHaveValue("my-draft");
      expect(field).toBeInTheDocument();
    });
    unavailable = false;
    await act(async () => { await client.refetchQueries({ queryKey }); });
    expect(client.getQueryCache().find({queryKey, exact:false})?.state.status).toBe("success");
    await waitFor(() => {
      expect(screen.queryByText(`Failed to load module ${kind}.`)).not.toBeInTheDocument();
      expect(field).toHaveValue("my-draft");
      expect(field).toBeInTheDocument();
    });
  });

  it("distinguishes failed identity loading from denied permission and retries", async () => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    let unavailable = true;
    const catalog = vi.fn(() => HttpResponse.json({ items: [] }));
    server.use(http.get("/users/me", () => unavailable
      ? HttpResponse.text("unavailable", { status: 401 }) : HttpResponse.json(makeUser())),
      http.get("/modules/catalog", catalog));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText("Couldn't load your permissions.")).toBeInTheDocument();
    expect(screen.queryByText("You don't have permission to view modules on this cluster.")).not.toBeInTheDocument();
    expect(catalog).not.toHaveBeenCalled();
    unavailable = false;
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "Modules" })).toBeInTheDocument();
  });


  it("shows the panel build in About without fetching local cluster metadata", async () => {
    standalone();
    const info = vi.fn(() => HttpResponse.json({ gameplaneVersion: "wrong-local-version" }));
    server.use(http.get("/admin/installation", () => HttpResponse.json({ standalone: true, localCluster: false, version: "0.3.0-review" })),
      http.get("/cluster/info", info));
    renderWithQuery(<AdminSettingsPage />);
    await userEvent.click(await screen.findByRole("button", { name: "About" }));
    expect(await screen.findByText("0.3.0-review")).toBeInTheDocument();
    expect(screen.queryByText("Kubernetes")).not.toBeInTheDocument();
    expect(info).not.toHaveBeenCalled();
  });
  it.each(["catalog", "sources"])("shows and retries an unavailable remote module %s", async (kind) => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    let unavailable = true;
    const paths: string[] = [];
    server.use(http.get(`/modules/${kind}`, ({ request }) => {
      paths.push(request.url);
      return unavailable ? HttpResponse.text("Cluster unavailable", { status: 503 }) : HttpResponse.json({ items: [] });
    }));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText(kind === "catalog" ? "Failed to load module catalog." : "Failed to load module sources.")).toBeInTheDocument();
    if (kind === "catalog") expect(screen.queryByText(/No modules in any catalog/)).not.toBeInTheDocument();
    unavailable = false;
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByText(/Failed to load module/)).not.toBeInTheDocument());
    expect(await screen.findByRole("heading", { name: "Modules" })).toBeInTheDocument();
    expect(paths.length).toBeGreaterThanOrEqual(2);
    expect(paths.every((path) => new URL(path).searchParams.get("cluster") === "east")).toBe(true);
  });



  it("lets remote module managers edit sources without panel configuration access", async () => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    const remove = vi.fn(({ request }: { request: Request }) => {
      expect(new URL(request.url).searchParams.get("cluster")).toBe("east");
      return new HttpResponse(null, { status: 204 });
    });
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({
      permissions: {}, permissionsByCluster: { east: { "*": ["modules:read", "modules:manage"] } },
    }))), http.get("/modules/catalog", () => HttpResponse.json({ items: [] })),
    http.get("/modules/sources", () => HttpResponse.json({ items: [makeModuleSource({ metadata: { name: "upstream" } })] })),
    http.delete("/modules/sources/upstream", remove));
    renderWithQuery(<ModulesPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Manage sources" }));
    expect(await screen.findByRole("button", { name: "Add source" })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "Delete upstream" }));
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
  });


  it("shows container runtime log guidance without opening a local log stream", async () => {
    standalone();
    const logs = vi.fn(() => HttpResponse.text("unexpected local logs"));
    server.use(http.get("/admin/system-logs/:component", logs));
    renderWithQuery(<AdminLogsPage />);
    expect(await screen.findByText("View logs through your container runtime")).toBeInTheDocument();
    expect(screen.getByText("docker compose logs --follow")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
    expect(logs).not.toHaveBeenCalled();
  });

  it("does not grant module mutations from a different cluster's permissions", async () => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({
      permissionsByCluster: { west: { "*": ["modules:read", "modules:manage"] }, east: { "*": ["modules:read"] } },
    }))),
    http.get("/modules/catalog", () => HttpResponse.json({ items: [makeCatalog({ installed: false })] })),
    http.get("/modules/sources", () => HttpResponse.json({ items: [makeModuleSource({ metadata: { name: "upstream" } })] })));
    const catalog = renderWithQuery(<ModulesPage />);
    await screen.findByRole("heading", { name: "Modules" });
    expect(screen.queryByRole("button", { name: "Create module" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Install" })).toBeNull();
    catalog.unmount();
    renderWithQuery(<ModuleSourcesPanel />);
    await screen.findByText("upstream");
    expect(screen.queryByRole("button", { name: "Add source" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit upstream" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete upstream" })).toBeNull();
  });

  it("does not request module data without read permission on the selected target", async () => {
    standalone([{ name: "east" }]);
    setCurrentCluster("east");
    const catalog = vi.fn(() => HttpResponse.json({ items: [] }));
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ permissionsByCluster: { west: { "*": ["modules:read", "modules:manage"] } } }))),
      http.get("/modules/catalog", catalog));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText("You don't have permission to view modules on this cluster.")).toBeInTheDocument();
    expect(catalog).not.toHaveBeenCalled();
  });
  it("does not assume a local module catalog when capabilities cannot be loaded", async () => {
    const catalog = vi.fn(() => HttpResponse.json({ items: [] }));
    server.use(http.get("/admin/installation", () => HttpResponse.text("unavailable", { status: 503 })),
      http.get("/modules/catalog", catalog));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText("Couldn't load installation capabilities.")).toBeInTheDocument();
    expect(catalog).not.toHaveBeenCalled();
  });
  it("does not request local module resources on an empty installation", async () => {
    standalone();
    setCurrentCluster("local");
    const workload = vi.fn(() => HttpResponse.json({ items: [] }));
    server.use(http.get("/cluster", workload), http.get("/cluster/info", workload),
      http.get("/modules/catalog", workload), http.get("/modules/sources", workload), http.get("/templates", workload));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText("Select a workload cluster")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Manage clusters" })).toHaveAttribute("href", "/clusters");
    expect(workload).not.toHaveBeenCalled();
  });

  it("requires a registered selection and scopes module queries to that remote", async () => {
    standalone([{ name: "east", displayName: "East" }, { name: "west", displayName: "West" }]);
    setCurrentCluster("deleted");
    const paths: string[] = [];
    server.use(http.get("/modules/catalog", ({ request }) => {
      paths.push(request.url);
      const cluster = new URL(request.url).searchParams.get("cluster");
      return HttpResponse.json({ items: [makeCatalog({ displayName: `Minecraft on ${cluster}`, sources: [{ name: `${cluster}-modules`, type: "oci" }] })] });
    }),
      http.get("/modules/sources", ({ request }) => { paths.push(request.url); return HttpResponse.json({ items: [] }); }));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText("Select a workload cluster")).toBeInTheDocument();
    expect(paths).toEqual([]);
    expect(screen.getByRole("textbox", { name: "Search modules" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Filters" }));
    expect(screen.getByRole("button", { name: /Source/ })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Select cluster" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "East" }));
    expect(await screen.findByRole("heading", { name: "Modules" })).toBeInTheDocument();
    await waitFor(() => expect(paths.length).toBeGreaterThanOrEqual(2));
    expect(paths.every((path) => new URL(path).searchParams.get("cluster") === "east")).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "Filters" }));
    expect(screen.getByRole("button", { name: "Select cluster" })).toHaveTextContent("East");
    await userEvent.click(screen.getByRole("button", { name: /Source/ }));
    await userEvent.click(await screen.findByRole("option", { name: "east-modules" }));
    await userEvent.click(screen.getByRole("button", { name: "Select cluster" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "West" }));
    expect(await screen.findByText("Minecraft on west")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Filters" }));
    expect(screen.getByRole("button", { name: /Source/ })).toHaveTextContent("All sources");
  });

  it("registers a remote from an empty panel and does not synthesize local", async () => {
    standalone();
    let registered = false;
    const body = vi.fn();
    server.use(http.get("/clusters", () => HttpResponse.json({ canRegister:true, items: registered ? [{ name: "east", displayName: "East", phase: "Unknown" }] : [] })),
      http.post("/clusters", async ({ request }) => {
        body(await request.json()); registered = true;
        return HttpResponse.json({ name: "east" }, { status: 201 });
      }));
    renderWithQuery(<ClustersPage />);
    expect(await screen.findByText("No clusters available")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Register cluster" }));
    await userEvent.type(screen.getByLabelText("Name"), "east");
    await userEvent.type(screen.getByLabelText("Display name"), "East");
    await userEvent.type(screen.getByLabelText("Kubeconfig"), "apiVersion: v1");
    await userEvent.click(screen.getByRole("button", { name: "Register" }));
    expect(await screen.findByRole("heading", { name: "East" })).toBeInTheDocument();
    expect(body).toHaveBeenCalledWith({ name: "east", displayName: "East", kubeconfig: "apiVersion: v1" });
    expect(screen.queryByText("Central cluster")).not.toBeInTheDocument();
  });

  it("keeps registration validation failures visible for correction", async () => {
    standalone();
    server.use(http.post("/clusters", () => HttpResponse.text("invalid kubeconfig", { status: 400 })));
    renderWithQuery(<ClustersPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Register cluster" }));
    expect(screen.getByRole("button", { name: "Register" })).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Name"), "east");
    await userEvent.type(screen.getByLabelText("Kubeconfig"), "invalid");
    await userEvent.click(screen.getByRole("button", { name: "Register" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("invalid kubeconfig");
    expect(screen.getByLabelText("Kubeconfig")).toHaveValue("invalid");
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByLabelText("Kubeconfig")).not.toBeInTheDocument();
  });


});
