import { describe, expect, it, vi, afterEach } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { setCurrentCluster } from "@/lib/cluster";
const route = vi.hoisted(() => ({ clusterId: "east", tab: "overview", ns: undefined as string | undefined }));
const navigate = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", () => ({ useParams: () => ({ clusterId: route.clusterId }), useSearch: () => ({ tab: route.tab, ns: route.ns }), useNavigate: () => navigate }));
vi.mock("@/components/nodes/NodeInventory", () => ({ NodeInventory: ({ clusterId }: { clusterId?: string }) => <div>Inventory for {clusterId}</div> }));
import { ClusterDetailPage } from "./ClusterDetail";

afterEach(() => { navigate.mockReset(); route.clusterId = "east"; route.tab = "overview"; route.ns = undefined; setCurrentCluster("local"); });
describe("ClusterDetailPage", () => {
  it.each([403,503])("withdraws a pending removal after a registry refresh fails with %s", async status => {
    route.tab = "configuration";
    let failed = false;
    const east = {name:"east", displayName:"East", registrationActions:["cluster:remove"], registrationUID:"east-uid"};
    server.use(http.get("/clusters", () => failed
      ? new HttpResponse(null,{status}) : HttpResponse.json({items:[east]})));
    const {client} = renderWithQuery(<ClusterDetailPage />);
    await userEvent.click(await screen.findByRole("button",{name:"Remove cluster East"}));
    expect(await screen.findByRole("alertdialog")).toBeVisible();
    const refresh = () => act(async () => { await client.refetchQueries({queryKey:["clusters"],exact:true}); });
    failed = true;
    await refresh();
    await screen.findByText("Couldn't load registered clusters.");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByRole("button",{name:"Remove cluster East"})).toBeNull();
    if (status===403) expect(screen.queryByRole("heading",{name:"East"})).toBeNull();
    failed = false;
    await refresh();
    expect(await screen.findByRole("button",{name:"Remove cluster East"})).toBeEnabled();
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });
  it("opens the first readable scope for a namespace-only operator and queries only assigned duties", async () => {
    route.tab = "access";
    const roles = vi.fn(({ request }: { request: Request }) => {
      const params = new URL(request.url).searchParams;
      return HttpResponse.json([{ name: params.get("cluster") + "/" + params.get("namespace"), permissions: [], serverRoles: [] }]);
    });
    const unexpected = vi.fn(() => new HttpResponse(null, { status: 403 }));
    server.use(
      http.get("/users/me", () => HttpResponse.json({ id: 23, permissionsByCluster: { east: { games: ["scopeRoles:read"] } } })),
      http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", displayName: "East", accessScopes: ["games"] }] })),
      http.get("/scope-roles", roles), http.get("/scope-bindings", unexpected), http.get("/scope-roles/options", unexpected),
    );
    renderWithQuery(<ClusterDetailPage />);
    expect(await screen.findByRole("tab", { name: "Roles & Permissions" })).toBeVisible();
    expect(screen.queryByRole("tab", { name: "Nodes" })).toBeNull();
    expect(await screen.findByText("east/games")).toBeVisible();
    expect(roles).toHaveBeenCalledTimes(1);
    expect(unexpected).not.toHaveBeenCalled();
  });
  it("uses its route registration independently of remembered selection", async () => {
    setCurrentCluster("west");
    server.use(http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", displayName: "East", phase: "Healthy", canViewInventory: true }] })));
    route.tab = "nodes";
    renderWithQuery(<ClusterDetailPage />);
    expect(await screen.findByRole("heading", { name: "East", level: 1 })).toBeInTheDocument();
    expect(screen.getByText("Inventory for east")).toBeInTheDocument();
  });

  it("opens the cluster's own Nodes tab from the overview View nodes button", async () => {
    server.use(http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", displayName: "East", phase: "Healthy", canViewInventory: true }] })));
    renderWithQuery(<ClusterDetailPage />);
    await userEvent.click(await screen.findByRole("button", { name: "View nodes" }));
    expect(screen.getByRole("tab", { name: "Nodes" })).toBeVisible();
    expect(navigate).toHaveBeenCalledWith({ to: "/clusters/$clusterId", params: { clusterId: "east" }, search: { tab: "nodes" } });
  });

  it("opens destination configuration in the namespace from a server link", async () => {
    route.tab = "configuration";
    route.ns = "games-east";
    server.use(
      http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", displayName: "East", phase: "Healthy" }] })),
      http.get("/backup-destinations", ({ request }) => {
        const params = new URL(request.url).searchParams;
        return HttpResponse.json({ items: [{ name: params.get("cluster") + "/" + params.get("namespace") }] });
      }),
    );
    renderWithQuery(<ClusterDetailPage />);
    expect(await screen.findByText("east/games-east")).toBeInTheDocument();
  });

  it("does not mount inventory for a registry entry without its explicit capability", async () => {
    server.use(http.get("/clusters", () => HttpResponse.json({ items: [{ name: "east", displayName: "East", phase: "Healthy", canViewInventory: false }] })));
    route.tab = "nodes";
    renderWithQuery(<ClusterDetailPage />);
    expect(await screen.findByText(/permission to view node inventory/)).toBeInTheDocument();
    expect(screen.queryByText("Inventory for east")).not.toBeInTheDocument();
  });

  it("never invents a local registration on an empty standalone installation", async () => {
    route.clusterId = "local";
    route.tab = "configuration";
    const destinations = vi.fn(() => HttpResponse.json({ items: [] }));
    server.use(http.get("/admin/installation", () => HttpResponse.json({ standalone: true, localCluster: false })), http.get("/clusters", () => HttpResponse.json({ items: [] })), http.get("/backup-destinations", destinations));
    renderWithQuery(<ClusterDetailPage />);
    expect(await screen.findByText("Cluster unavailable")).toBeInTheDocument();
    expect(destinations).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Download kubeconfig" })).not.toBeInTheDocument();
  });

  it("shows a retryable registry error instead of treating a failed registry as an absent cluster", async () => {
    server.use(http.get("/clusters", () => HttpResponse.text("unavailable", { status: 503 })));
    renderWithQuery(<ClusterDetailPage />);
    expect(await screen.findByText(/Couldn't load registered clusters/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByText("Cluster unavailable")).not.toBeInTheDocument();
  });
});
