import { resourceKey } from "@/lib/resourceTarget";
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeServer, makeTemplate, makeUser } from "@/test/factories";

// Router APIs the route reaches into. The search params stay static, so the
// assertion is on the navigation that switching to the Files tab performs.
const navigate = vi.fn();
let searchParams = {};
let filesAllowed = true;
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  useParams: () => ({ name: "alpha" }),
  useSearch: () => searchParams,
  useNavigate: () => navigate,
}));

vi.mock("./tabs/Console", () => ({ ConsoleTab: () => <div>console-tab</div> }));
vi.mock("./tabs/Files", () => ({ FilesTab: () => <div>files-tab</div> }));
vi.mock("./tabs/Logs", () => ({ LogsTab: () => <div>logs-tab</div> }));
vi.mock("./tabs/Mods", () => ({ ModsTab: () => <div>mods-tab</div> }));
vi.mock("./tabs/Players", () => ({ PlayersTab: () => <div>players-tab</div> }));
vi.mock("./tabs/Backups", () => ({ BackupsTab: () => <div>backups-tab</div> }));
vi.mock("./tabs/Overview", () => ({ OverviewTab: () => <div>overview-tab</div> }));
vi.mock("./tabs/Settings", () => ({ SettingsTab: () => <div>settings-tab</div> }));

import { ServerDetailPage } from "./ServerDetail";

beforeEach(() => {
  searchParams = {};
  navigate.mockClear();
  server.use(
    http.get("/servers/:name/access", ({ request, params }) => {
      const url = new URL(request.url);
      return HttpResponse.json({
        target: { cluster: url.searchParams.get("cluster") ?? "local", namespace: url.searchParams.get("namespace") ?? "gameplane-games", name: params.name, uid: "alpha-uid" },
        canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: false, isCollaborator: false,
        availableActions: ["server.view", "content.view", ...(filesAllowed ? ["files.list"] : [])],
        permissions: ["servers:read", "servers:write", "servers:console", "captures:manage"],
      });
    }),
    http.get("/users/me", () => HttpResponse.json(makeUser({ role: "operator" }))),
  );
});

describe("Server detail access and modpack file links", () => {
  it("withdraws cached data and controls when the action projection is lost", async () => {
    const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" };
    const access = { target, canControl: true, canWrite: true, canConsole: true, permissions: ["servers:read", "servers:write"] };
    searchParams = { ns: target.namespace };
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata:{uid:"alpha-uid"} }))),
      http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate({ spec: { capabilities: { mods: { path: "mods" } } } }))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        ...access, availableActions: ["server.view", "content.view", "power.stop", "power.wake"],
      })),
    );
    const { client } = renderWithQuery(<ServerDetailPage />);
    await userEvent.click(await screen.findByRole("tab", { name: "Mods" }));
    await screen.findByText("mods-tab");
    expect(screen.getByRole("button", { name: "Stop" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
    server.use(http.get("/servers/alpha/access", () => HttpResponse.json(access)));
    await client.refetchQueries({ queryKey: resourceKey(target, "access") });
    expect(await screen.findByText("overview-tab")).toBeVisible();
    expect(screen.getAllByRole("tab")).toHaveLength(1);
    expect(screen.queryByText("mods-tab")).toBeNull();
    expect(screen.queryByRole("button", { name: /Stop|Restart|Open console/ })).toBeNull();
  });

  it("uses the selected cluster's catalog authority, independently of namespace permissions", async () => {
    const catalog = vi.fn(() => HttpResponse.json({items:[]}));
    searchParams = {cluster:"west", ns:"gameplane-games"};
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role:"staff", permissionsByCluster:{ west:{"*":["templates:read"]} } }))),
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata:{uid:"alpha-uid"} }))),
      http.get("/templates", catalog),
      http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate())),
    );
    renderWithQuery(<ServerDetailPage />);
    await waitFor(() => expect(catalog).toHaveBeenCalled());
  });

  it("withholds every tab and operation when the server lacks an immutable identity", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target:{name:"alpha", namespace:"gameplane-games", cluster:"local"}, availableActions:["server.view","content.view"],
      })),
    );
    renderWithQuery(<ServerDetailPage />);
    await screen.findByText(/server changed while it was being loaded/i);
    expect(screen.queryByRole("tab")).toBeNull();
    expect(screen.queryByRole("button", {name:"Server actions"})).toBeNull();
  });

  it.each([false, true])("links from the missing-files notice only with list access (%s)", async (permitted) => {
    filesAllowed = permitted;
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({metadata:{uid:"alpha-uid"}}))),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: {
              versions: [{ id: "forge", displayName: "Forge", loader: "forge", default: true }],
              capabilities: {
                mods: {
                  loaders: { forge: { path: "modpacks" } },
                  registry: { providers: [{ provider: "curseforge", modpacks: { mode: "env" } }] },
                },
              },
            },
          }),
        ),
      ),
      http.get("/servers/alpha/mods/registry/providers", () =>
        HttpResponse.json([{ provider: "curseforge", available: true, modpacks: true }]),
      ),
      http.get("/servers/alpha/modpack", () =>
        HttpResponse.json({
          active: null,
          phase: "",
          message: "",
          backupName: "",
          keyShared: false,
          missingFiles: [
            { mod: "Example Mod", versionName: "1.0", filename: "example-1.0.jar", downloadPage: "https://www.curseforge.com/minecraft/mc-mods/example" },
          ],
          missingFilesUnknown: false,
          downloadsPath: "/data/downloads",
          backupAvailable: false,
        }),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const modpacksTab = await screen.findByRole("tab", { name: "Modpacks" });
    await userEvent.click(modpacksTab);

    await screen.findByText("Example Mod");
    if (!permitted) {
      expect(screen.queryByRole("button", { name: "Open Files" })).not.toBeInTheDocument();
      expect(screen.queryByRole("tab", { name: "Files" })).not.toBeInTheDocument();
      return;
    }
    await userEvent.click(await screen.findByRole("button", { name: "Open Files" }));

    await waitFor(() => expect(screen.getByText("files-tab")).toBeInTheDocument());
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ search: expect.objectContaining({ file: "/" }) }));
  });
});
