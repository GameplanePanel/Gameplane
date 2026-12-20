import { resourceKey, type ServerAccessResponse } from "@/lib/resourceTarget";
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeClient, renderWithQuery } from "@/test/render";
import { makeServer as serverFixture, makeTemplate, makeUser } from "@/test/factories";

// Router APIs the route reaches into.
const navigate = vi.fn();
let searchParams = {};
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  useParams: () => ({ name: "alpha" }),
  useSearch: () => searchParams,
  useNavigate: () => navigate,
}));

// Heavy lazy tabs (xterm / Monaco) — replace with stubs so jsdom doesn't
// have to evaluate them.
vi.mock("./tabs/Console", () => ({ ConsoleTab: () => <div>console-tab</div> }));
vi.mock("./tabs/Files", () => ({ FilesTab: () => <div>files-tab</div> }));
vi.mock("./tabs/Logs", () => ({ LogsTab: () => <div>logs-tab</div> }));
vi.mock("./tabs/Mods", () => ({ ModsTab: () => <div>mods-tab</div> }));
vi.mock("./tabs/Players", () => ({ PlayersTab: () => <div>players-tab</div> }));
vi.mock("./tabs/Backups", () => ({ BackupsTab: () => <div>backups-tab</div> }));
vi.mock("./tabs/Overview", () => ({ OverviewTab: ({revealEvents}: {revealEvents?: boolean}) => <div data-reveal-events={revealEvents}>overview-tab</div> }));
vi.mock("./tabs/Settings", () => ({ SettingsTab: ({initialSection}:{initialSection?:string}) => <div data-section={initialSection}>settings-tab</div> }));

import { ServerDetailPage } from "./ServerDetail";

function makeServer(overrides: Parameters<typeof serverFixture>[0] = {}) {
  return serverFixture({ ...overrides, metadata: { uid: "alpha-uid", ...overrides.metadata } });
}

let targetCanWrite = true;
let targetCapture = false;
let showLogs = true;
beforeEach(() => {
  searchParams = {};
  targetCanWrite = true;
  targetCapture = false;
  showLogs = true;
  navigate.mockClear();
  server.use(http.get("/servers/:name/template", () => HttpResponse.json(makeTemplate())), http.get("/servers/:name/access", ({ request, params }) => {
    const url = new URL(request.url);
    return HttpResponse.json({
      target: { cluster: url.searchParams.get("cluster") ?? "local", namespace: url.searchParams.get("namespace") ?? "gameplane-games", name: params.name, uid: "alpha-uid" },
      availableActions: ["server.view", "files.list", "content.view", "players.count", "backups.view",
        ...(showLogs ? ["logs.history", "logs.live"] : []),
        ...(targetCanWrite ? ["power.start", "power.stop", "power.restart", "power.wake", "console.send"] : [])],
      fullSettings: targetCanWrite,
      capture: {read:targetCanWrite, enabled:targetCapture, enable:targetCanWrite, disable:targetCanWrite, start:targetCanWrite},
      canWrite: targetCanWrite, canControl: targetCanWrite, canConsole: targetCanWrite,
      canDelete: targetCanWrite, isOwner: false, isCollaborator: false,
      permissions: targetCanWrite ? ["servers:read", "servers:write", "servers:console", "captures:manage"] : ["servers:read"],
    });
  }));
});

describe("server-managed schedule links",()=>{
  it.each([true,false])("checks full settings authority on the current UID (%s)",async full=>{
    const target = {cluster:"west",namespace:"games",name:"alpha",uid:"alpha-uid"};
    searchParams = {ns:"games",cluster:"west",uid:target.uid,tab:"scheduled-backups"};
    server.use(http.get("/servers/alpha",()=>HttpResponse.json(makeServer({metadata:target}))),
      http.get("/servers/alpha/access",()=>HttpResponse.json({
        target,canWrite:true,fullSettings:full,availableActions:["server.view","schedules.view"],
      })));
    renderWithQuery(<ServerDetailPage/>);
    if (full) expect(await screen.findByText("settings-tab")).toHaveAttribute("data-section","backups");
    else {
      expect(await screen.findByText("overview-tab")).toBeVisible();
      expect(screen.queryByText("settings-tab")).toBeNull();
    }
  });

  it("will not open the policy of a replacement server with the same name",async()=>{
    searchParams={ns:"gameplane-games",uid:"removed",tab:"scheduled-backups"};
    const access = vi.fn(() => new HttpResponse(null, { status: 403 }));
    const requested: (string | null)[] = [];
    server.use(http.get("/servers/alpha", ({ request }) => {
      requested.push(request.headers.get("X-Gameplane-Server-UID"));
      return HttpResponse.json(makeServer({metadata:{name:"alpha",namespace:"gameplane-games"}}));
    }), http.get("/servers/alpha/access", access));
    renderWithQuery(<ServerDetailPage/>);
    expect(await screen.findByText(/server identity has changed/i)).toBeVisible();
    expect(screen.queryByText("settings-tab")).toBeNull();
    expect(requested).toEqual(["removed"]);
    expect(access).not.toHaveBeenCalled();
  });
});

describe("ServerDetailPage lifecycle buttons", () => {
  it.each([
    ["access", 401], ["access", 403], ["server", 404], ["server", 409],
  ] as const)("removes stale controls on the first %s denial (%i)", async (kind, status) => {
    const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" };
    searchParams = { ns: target.namespace, uid: target.uid };
    const client = makeClient();
    // Preserve the application retry behavior that test clients normally turn off.
    client.setDefaultOptions({ queries: { retry: 3, retryDelay: 1, staleTime: Infinity } });
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer())));
    renderWithQuery(<ServerDetailPage />, { client });
    expect(await screen.findByRole("button", { name: /^Stop$/i })).toBeVisible();

    const denied = vi.fn(() => new HttpResponse(null, { status }));
    server.use(http.get(kind === "server" ? "/servers/alpha" : "/servers/alpha/access", denied));
    await act(async () => { await client.invalidateQueries({ queryKey: resourceKey(target, kind) }); });
    expect(await screen.findByText(/This server could not be loaded/)).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Stop$/i })).toBeNull();
    expect(denied).toHaveBeenCalledOnce();
  });

  it("keeps the active settings editor through one transient access failure", async () => {
    const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" };
    searchParams = { ns: target.namespace, uid: target.uid };
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer())));
    const { client } = renderWithQuery(<ServerDetailPage />);
    await userEvent.click(await screen.findByRole("tab", { name: "Settings" }));
    const editor = await screen.findByText("settings-tab");
    const key = resourceKey(target, "access");
    const previous = client.getQueryData<ServerAccessResponse>(key);
    let calls = 0;
    server.use(http.get("/servers/alpha/access", () => {
      if (++calls === 1) return new HttpResponse(null, { status: 503 });
      return HttpResponse.json(previous);
    }));
    await act(async () => { await client.invalidateQueries({ queryKey: key }); });
    expect(calls).toBe(2);
    expect(screen.getByText("settings-tab")).toBe(editor);
  });

  it("waits for fresh controls on a cached server before rendering the detail page", async () => {
    const target = { name: "alpha", cluster: "local", namespace: "gameplane-games", uid: "alpha-uid" };
    searchParams = { ns: target.namespace, uid: target.uid };
    const client = makeClient();
    client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, staleTime: Infinity } });
    client.setQueryData(resourceKey(target, "server"), makeServer());
    client.setQueryData(resourceKey(target, "access"), {
      target, availableActions: ["server.view", "power.stop"], canControl: true,
    });
    let release!: () => void;
    const pending = new Promise<void>(resolve => { release = resolve; });
    const seen: string[] = [];
    server.use(
      http.get("/servers/alpha", ({request}) => {
        seen.push("server:" + request.headers.get("X-Gameplane-Server-UID"));
        return HttpResponse.json(makeServer());
      }),
      http.get("/servers/alpha/access", async ({request}) => {
        seen.push("access:" + request.headers.get("X-Gameplane-Server-UID"));
        await pending;
        return HttpResponse.json({target, availableActions: ["server.view"], canControl: false});
      }),
    );
    renderWithQuery(<ServerDetailPage />, { client });
    try {
      await waitFor(() => expect(seen).toEqual(["server:alpha-uid", "access:alpha-uid"]));
      expect(screen.queryByText("overview-tab")).toBeNull();
      expect(screen.queryByRole("button", { name: /^Stop$/i })).toBeNull();
    } finally {
      release();
    }
    expect(await screen.findByText("overview-tab")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Stop$/i })).toBeNull();
  });

  it("uses remote target permissions even when the central profile is an administrator", async () => {
    searchParams = { cluster: "remote", ns: "team-b" };
    targetCanWrite = false;
    const writes = vi.fn(() => new HttpResponse(null, { status: 202 }));
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "admin" }))),
      http.get("/servers/alpha", ({ request }) => {
        const url = new URL(request.url);
        expect(url.searchParams.get("cluster")).toBe("remote");
        expect(url.searchParams.get("namespace")).toBe("team-b");
        return HttpResponse.json(makeServer({ metadata: { namespace: "team-b" }, status: { phase: "Running" } }));
      }),
      http.post(/\/servers\/[^/]+:stop$/, writes),
    );
    renderWithQuery(<ServerDetailPage />);
    await screen.findByText("overview-tab");
    expect(screen.queryByRole("button", { name: /^Stop$/i })).toBeNull();
    expect(writes).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByRole("tab", { name: "Capture" })).not.toBeInTheDocument());
  });

  it("does not expose actions when the live permission response belongs to a replacement UID", async () => {
    searchParams = { cluster: "remote", ns: "gameplane-games" };
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { uid: "original" } }))),
      http.get("/servers/alpha/access", () => HttpResponse.json({ target: { cluster: "remote", namespace: "gameplane-games", name: "alpha", uid: "replacement" }, canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: false, isCollaborator: false, permissions: ["servers:write"] })),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText(/This server changed while it was being loaded/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Stop$/i })).not.toBeInTheDocument();
  });

  it("while Running: Stop/Restart enabled, Start hidden", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ status: { phase: "Running" } }))),
    );
    renderWithQuery(<ServerDetailPage />);
    // Wait for the loaded (Running) state — buttons exist but are disabled
    // during the initial load.
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Stop$/i })).not.toBeDisabled(),
    );
    expect(screen.queryByRole("button", { name: /^Start$/i })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Restart$/i })).not.toBeDisabled();
  });

  it("while Stopped: Start enabled, Stop/Restart disabled", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ status: { phase: "Stopped" } }))),
    );
    renderWithQuery(<ServerDetailPage />);
    const start = await screen.findByRole("button", { name: /^Start$/i });
    expect(start).not.toBeDisabled();
    expect(screen.getByRole("button", { name: /^Stop$/i })).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Restart$/i })).toBeDisabled();
  });

  it.each(["Pending", "Starting"] as const)("can stop a remote server while %s", async (phase) => {
    searchParams = { cluster: "remote", ns: "team-b" };
    const stopRequests: URL[] = [];
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { namespace: "team-b" }, status: { phase } }))),
      http.post(/\/servers\/alpha:stop$/, ({ request }) => {
        stopRequests.push(new URL(request.url));
        return new HttpResponse(null, { status: 202 });
      }),
    );
    renderWithQuery(<ServerDetailPage />);
    const stop = await screen.findByRole("button", { name: /^Stop$/i });
    await waitFor(() => expect(stop).toBeEnabled());
    expect(screen.queryByRole("button", { name: /^Start$/i })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Restart$/i })).toBeDisabled();
    await userEvent.click(stop);
    await waitFor(() => expect(stopRequests).toHaveLength(1));
    expect(stopRequests[0]?.searchParams.get("namespace")).toBe("team-b");
    expect(stopRequests[0]?.searchParams.get("cluster")).toBe("remote");
  });

  it("when asleep: Wake button shown, Start hidden", async () => {
    server.use(
      http.get(
        "/servers/alpha",
        () =>
          HttpResponse.json(
            makeServer({
              status: {
                phase: "Suspended",
                idle: { asleep: true, asleepSince: "2026-05-07T12:00:00Z" },
              },
            }),
          ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const wake = await screen.findByRole("button", { name: /^Wake$/i });
    expect(wake).not.toBeDisabled();
    expect(screen.queryByRole("button", { name: /^Start$/i })).not.toBeInTheDocument();
  });

  // C2: derivePhase reports Stopping (not Suspended) for the whole
  // graceful-drain window even after status.idle.asleep flips true —
  // players may still be connected. The badge must stay honest and Wake
  // must not appear on a server that is mid-shutdown, not actually asleep.
  it("while draining (Stopping) with idle.asleep already true: badge reads Stopping, no Wake button", async () => {
    server.use(
      http.get(
        "/servers/alpha",
        () =>
          HttpResponse.json(
            makeServer({
              status: {
                phase: "Stopping",
                idle: { asleep: true, asleepSince: "2026-05-07T12:00:00Z" },
              },
            }),
          ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    // The heading renders from the route param before the server loads, so
    // the badge has to be awaited rather than read off the first paint.
    expect(await screen.findByText("Stopping")).toBeInTheDocument();
    expect(screen.queryByText("Asleep")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Wake$/i })).not.toBeInTheDocument();
  });

  it("calls wake endpoint when Wake button clicked", async () => {
    const wakeHandler = vi.fn(() => new HttpResponse(null, { status: 202 }));
    server.use(
      http.get(
        "/servers/alpha",
        () =>
          HttpResponse.json(
            makeServer({
              status: {
                phase: "Suspended",
                idle: { asleep: true, asleepSince: "2026-05-07T12:00:00Z" },
              },
            }),
          ),
      ),
      http.post(/\/servers\/[^/]+:wake$/, wakeHandler),
    );
    const user = userEvent.setup();
    renderWithQuery(<ServerDetailPage />);
    const wake = await screen.findByRole("button", { name: /^Wake$/i });
    await user.click(wake);
    await waitFor(() => expect(wakeHandler).toHaveBeenCalled());
  });

  // F-126: the header's lifecycle mutation had no error handler — a failed
  // Restart/Stop/Wake/Start left the detail header silent.
  it("shows an error banner in the header when a lifecycle action fails", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ status: { phase: "Running" } }))),
      http.post(/\/servers\/[^/]+:restart$/, () =>
        HttpResponse.text("restart forbidden", { status: 403 }),
      ),
    );
    const user = userEvent.setup();
    renderWithQuery(<ServerDetailPage />);
    const restart = await screen.findByRole("button", { name: /^Restart$/i });
    await user.click(restart);
    expect(await screen.findByText(/restart forbidden/i)).toBeInTheDocument();
  });
});

describe("ServerDetailPage", () => {
  it("renders the server name and overview tab by default", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { name: "alpha" } }))),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByRole("heading", { level: 1, name: "alpha" })).toBeInTheDocument();
    expect(await screen.findByText("overview-tab")).toBeInTheDocument();
  });

  it("opens the Logs tab by default for a freshly provisioning server", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(makeServer({ status: { phase: "Starting", startedAt: undefined } })),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    // Never been Running (no startedAt) → land on the install logs.
    expect(await screen.findByText("logs-tab")).toBeInTheDocument();
  });

  it("stays on Overview for a restart (Starting but already started before)", async () => {
    server.use(
      // makeServer keeps the default startedAt, so this reads as a restart.
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ status: { phase: "Starting" } }))),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText("overview-tab")).toBeInTheDocument();
  });

  it("shows the provisioning sub-status under the phase badge while starting", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              phase: "Starting",
              conditions: [
                {
                  type: "Progressing",
                  status: "True",
                  reason: "PullingImage",
                  message: "pulling the game image",
                },
              ],
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText("Pulling the game image")).toBeInTheDocument();
  });

  it("shows the failure reason under the phase badge when Failed", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              phase: "Failed",
              conditions: [
                {
                  type: "Ready",
                  status: "False",
                  reason: "ImagePullFailed",
                  message: "cannot pull the image — check the image reference",
                },
              ],
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(
      await screen.findByText("Cannot pull the image — check the image reference"),
    ).toBeInTheDocument();
  });

  it("warns that autosave may be paused while backup recovery is pending", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              phase: "Running",
              conditions: [
                {
                  type: "RecoveryIntervention",
                  status: "True",
                  reason: "OrphanBackupRecoveryPending",
                  message: "Backup alpha-1: waiting to confirm autosave recovery",
                },
              ],
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const title = await screen.findByText("Autosave may be paused");
    const banner = title.closest("[role=status]");
    if (!(banner instanceof HTMLElement)) throw new Error("autosave warning is not in a status region");
    expect(
      within(banner).getByText(
        "A backup was removed before saving was turned back on. Gameplane keeps retrying. Restart the server to restore saving right away.",
      ),
    ).toBeInTheDocument();
  });

  it("shows no autosave warning for other or resolved recovery conditions", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              phase: "Running",
              conditions: [
                { type: "RecoveryIntervention", status: "True", reason: "ProvenanceUnavailable", message: "x" },
                { type: "Progressing", status: "True", reason: "OrphanBackupRecoveryPending", message: "x" },
                { type: "RecoveryIntervention", status: "False", reason: "OrphanBackupRecoveryPending", message: "x" },
                { type: "Ready", status: "True", reason: "Running", message: "" },
              ],
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText("overview-tab")).toBeInTheDocument();
    expect(screen.queryByText("Autosave may be paused")).not.toBeInTheDocument();
  });

  it("switches to Logs tab on click", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
    );
    renderWithQuery(<ServerDetailPage />);
    const logsTab = await screen.findByRole("tab", { name: /Logs/i });
    await userEvent.click(logsTab);
    await waitFor(() => expect(screen.getByText("logs-tab")).toBeInTheDocument());
  });

  it("loads Console as a lazy chunk", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
    );
    renderWithQuery(<ServerDetailPage />);
    // Two "console"-named buttons exist: the "Open console" header
    // action and the "Console" tab. Match the tab via its exact label.
    const consoleTab = await screen.findByRole("tab", { name: "Console" });
    await userEvent.click(consoleTab);
    await waitFor(() => expect(screen.getByText("console-tab")).toBeInTheDocument());
  });

  it("loads Files as a lazy chunk", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
    );
    renderWithQuery(<ServerDetailPage />);
    const filesTab = await screen.findByRole("tab", { name: /Files/i });
    await userEvent.click(filesTab);
    await waitFor(() => expect(screen.getByText("files-tab")).toBeInTheDocument());
  });

  it("passes namespace query param to server API when ns search param is set", async () => {
    let requestUrl = "";
    server.use(
      http.get("/servers/:name", ({ request }) => {
        requestUrl = request.url;
        return HttpResponse.json(makeServer({ metadata: { name: "alpha", namespace: "other-ns" } }));
      }),
    );
    searchParams = { ns: "other-ns" };
    renderWithQuery(<ServerDetailPage />);
    await screen.findByRole("heading", { level: 1, name: "alpha" });
    expect(requestUrl).toContain("namespace=other-ns");
  });

  it("resolves a legacy local link before recording its canonical namespace", async () => {
    const requestURLs: string[] = [];
    server.use(
      http.get("/servers/:name", ({ request }) => {
        requestURLs.push(request.url);
        return HttpResponse.json(makeServer());
      }),
    );
    searchParams = {};
    renderWithQuery(<ServerDetailPage />);
    await screen.findByRole("heading", { level: 1, name: "alpha" });
    expect(requestURLs[0]).not.toContain("namespace=");
    expect(navigate).toHaveBeenCalledWith({ to: "/servers/$name", params: { name: "alpha" }, search: { cluster: "local", ns: "gameplane-games", uid: "alpha-uid" }, replace: true });
  });
});

describe("ServerDetailPage dynamic tabs", () => {
  it("does not let namespace servers:write change membership without member management access", async () => {
    const target = {name: "alpha", cluster: "remote", namespace: "games", uid: "alpha-uid"};
    searchParams = {cluster: target.cluster, ns: target.namespace, uid: target.uid, access: "members"};
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({metadata:{namespace:target.namespace, uid:target.uid}}))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target, canWrite:true, availableActions:["server.view", "members.view"], permissions:["servers:read","servers:write"],
      })),
      http.get("/servers/alpha/access/members/options", () => HttpResponse.json({
        uid:target.uid, roles:[], grants:[], decisions:[], management:{view:true}, inherited:[],
      })),
      http.get("/servers/alpha/access/members", () => HttpResponse.json([{userId:39, username:"casey", assignment:{roleIds:[]}}])),
      http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate())),
    );
    renderWithQuery(<ServerDetailPage />);
    const direct = within(await screen.findByRole("region", {name:"Direct memberships"}));
    expect(await direct.findByText("casey")).toBeVisible();
    expect(screen.queryByRole("button", {name:"Invite member"})).toBeNull();
    expect(direct.queryByRole("button", {name:/^(Edit|Remove)/})).toBeNull();
  });

  it("opens memberships from an Access deep link for a member without settings permissions", async () => {
    const target = {name: "alpha", cluster: "remote", namespace: "games", uid: "alpha-uid"};
    searchParams = {cluster: target.cluster, ns: target.namespace, uid: target.uid, access: "members"};
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({metadata: {namespace: target.namespace, uid: target.uid}}))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target, availableActions: ["server.view", "members.view"], permissions: [],
      })),
      http.get("/servers/alpha/access/members/options", () => HttpResponse.json({
        uid: target.uid, roles: [], grants: [], decisions: [], management: {view: true}, inherited: [],
      })),
      http.get("/servers/alpha/access/members", () => HttpResponse.json([])),
      http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate())),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByRole("heading", {name: "Direct memberships"})).toBeVisible();
    expect(screen.getByRole("tab", {name: "Access"})).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("tab", {name: "Settings"})).toBeNull();
    expect(screen.queryByRole("button", {name: "Invite member"})).toBeNull();
  });

  it.each([
    { path: "/saves/notes.txt", allowed: true },
    { path: "/saves/other.txt", allowed: false },
  ])("requires file read on the exact deep link $path without catalog or directory read", async ({ path, allowed }) => {
    searchParams = { cluster: "remote", ns: "games", file: path };
    const target = { name: "alpha", cluster: "remote", namespace: "games", uid: "alpha-uid" };
    const catalog = vi.fn(() => HttpResponse.json({ items: [] }));
    const template = vi.fn(() => HttpResponse.json(makeTemplate()));
    const previews: string[] = [];
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { namespace: target.namespace, uid: target.uid } }))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target, availableActions: ["server.view", "files.read", "players.count"], canControl:false, canWrite:false,
        canDelete:false, canConsole:false, isOwner:false, isCollaborator:false, permissions:[],
      })),
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "assigned", permissions: {} }))),
      http.get("/templates", catalog),
      http.get("/servers/alpha/template", template),
      http.post("/servers/alpha/access/preview", async ({ request }) => {
        const { expectedUid, requests } = await request.json() as { expectedUid: string; requests: {action:string; selector:{path:string}}[] };
        expect(expectedUid).toBe(target.uid);
        previews.push(requests[0].selector.path);
        return HttpResponse.json(requests.map((r) => ({ status: r.action === "files.read" && r.selector.path === "saves/notes.txt" ? "permitted" : "denied" })));
      }),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByRole("tab", {name:"Players"})).toBeInTheDocument();
    await waitFor(() => {
      expect(template).toHaveBeenCalled();
      expect(previews).toContain(path.slice(1));
    });
    if (allowed) {
      expect(await screen.findByText("files-tab")).toBeInTheDocument();
    } else {
      expect(screen.queryByRole("tab", {name:"Files"})).not.toBeInTheDocument();
      expect(screen.getByText("overview-tab")).toBeInTheDocument();
    }
    expect(catalog).not.toHaveBeenCalled();
    expect(screen.queryByRole("tab", {name:"Console"})).not.toBeInTheDocument();
  });

  it("hides the Console tab and button when the template has no console and no log grant is present", async () => {
    showLogs = false;
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: { consoleMode: "none", rcon: { protocol: "none" } },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    await screen.findByRole("heading", { level: 1, name: "alpha" });
    // A stale console.send entry cannot substitute for the required output grant.
    await waitFor(() =>
      expect(screen.queryByRole("tab", { name: "Console" })).not.toBeInTheDocument(),
    );
    expect(screen.queryByRole("button", { name: /Open console/i })).not.toBeInTheDocument();
  });

  it("hides the Mods tab unless the template declares the capability", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      // default template has no capabilities.mods
    );
    renderWithQuery(<ServerDetailPage />);
    await screen.findByRole("tab", { name: "Console" });
    await waitFor(() =>
      expect(screen.queryByRole("tab", { name: "Mods" })).not.toBeInTheDocument(),
    );
  });

  it("shows the Mods tab when the template declares mods", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: { capabilities: { mods: { path: "mods" } } },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const modsTab = await screen.findByRole("tab", { name: "Mods" });
    await userEvent.click(modsTab);
    await waitFor(() => expect(screen.getByText("mods-tab")).toBeInTheDocument());
  });

  it("shows the Mods tab to a member who cannot read the template catalog", async () => {
    // A member without templates:read gets 403 from the catalog; the
    // server-scoped template read still gives the tabs their template (#1063).
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target: { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" },
        canWrite: false, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false,
        availableActions: ["server.view", "content.view"], permissions: [],
      })),
      http.get("/templates/:name", () => HttpResponse.json({ detail: "forbidden" }, { status: 403 })),
      http.get("/servers/alpha/template", () =>
        HttpResponse.json(
          makeTemplate({ spec: { capabilities: { mods: { path: "mods" } } } }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const modsTab = await screen.findByRole("tab", { name: "Mods" });
    await userEvent.click(modsTab);
    await waitFor(() => expect(screen.getByText("mods-tab")).toBeInTheDocument());
  });

  it.each(["projected", "full"])("offers download-only Logs while the %s template supports it", async kind => {
    const target = {cluster:"west", namespace:"games",name:"alpha",uid:"alpha-uid"};
    searchParams = {cluster:"west", ns:"games"};
    let ready = true;
    server.use(
      http.get("/servers/alpha",()=>HttpResponse.json(makeServer({metadata:target}))),
      http.get("/servers/alpha/access",()=>HttpResponse.json({target,availableActions:["server.view","logs.download"]})),
      http.get("/servers/alpha/template",()=>HttpResponse.json({
        ...makeTemplate(), spec:ready ? kind === "projected" ? {hasGameLog:true} : {logPath:"/game/server.log"} : {},
      })),
    );
    const {client} = renderWithQuery(<ServerDetailPage/>);
    await userEvent.click(await screen.findByRole("tab",{name:"Logs"}));
    expect(screen.getByText("logs-tab")).toBeVisible();
    expect(screen.queryByRole("tab",{name:"Console"})).toBeNull();
    ready = false;
    await client.invalidateQueries({queryKey:resourceKey(target,"template")});
    await waitFor(() => expect(screen.queryByRole("tab",{name:"Logs"})).toBeNull());
    expect(screen.queryByText("logs-tab")).toBeNull();
  });

  it("keeps the Logs tab available even when the template logs only to stdout", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: { logPath: undefined },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    // Container stdout (install/startup output) is always streamable via
    // the pod-log API, so Logs stays even without a configured logPath.
    await screen.findByRole("tab", { name: "Console" });
    expect(screen.getByRole("tab", { name: /^Logs$/i })).toBeInTheDocument();
  });
});

describe("ServerDetailPage clone action", () => {
  async function openMenu(user: ReturnType<typeof userEvent.setup>) {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { name: "alpha" } }))),
      http.get("/servers/alpha/access/clone", () => HttpResponse.json({ permitted: targetCanWrite, sourceGeneration: 1 })),
    );
    renderWithQuery(<ServerDetailPage />);
    await user.click(await screen.findByRole("button", { name: "Server actions" }));
    if (targetCanWrite) await waitFor(() => expect(screen.getByText("Clone server").closest("[role=menuitem]")).not.toHaveAttribute("aria-disabled", "true"));
  }

  it("shows Clone server in the actions menu", async () => {
    const user = userEvent.setup();
    await openMenu(user);
    expect(screen.getByText("Clone server")).toBeInTheDocument();
  });

  it("disables Clone server for viewers", async () => {
    targetCanWrite = false;
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "viewer" }))),
    );
    const user = userEvent.setup();
    await openMenu(user);
    const item = screen.getByText("Clone server").closest("[role='menuitem']");
    await waitFor(() => expect(item).toHaveAttribute("aria-disabled", "true"));
    expect(item?.querySelector("[title]")).toHaveAttribute("title", "Your role does not allow cloning servers.");
  });

  it("opens the dialog prefilled and validates the name", async () => {
    const user = userEvent.setup();
    await openMenu(user);
    await user.click(screen.getByText("Clone server"));
    const input = await screen.findByLabelText("New name");
    expect(input).toHaveValue("alpha-copy");

    await user.clear(input);
    await user.type(input, "Bad_Name");
    expect(
      screen.getByText("Name must start with a letter and use lowercase letters, digits, dashes (max 57)"),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Clone server" })).toBeDisabled();
  });

  it("clones and navigates to the new server", async () => {
    const user = userEvent.setup();
    await openMenu(user);
    await user.click(screen.getByText("Clone server"));
    await screen.findByLabelText("New name");
    await waitFor(() => expect(screen.getByRole("button", { name: "Clone server" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Clone server" }));
    await waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: "/servers/$name",
        params: { name: "alpha-copy" },
        search: { cluster: "local", ns: "gameplane-games", uid: "local/gameplane-games/alpha-copy" },
      }),
    );
    expect(screen.queryByLabelText("New name")).not.toBeInTheDocument();
  });

  it("surfaces a 409 conflict and keeps the dialog open", async () => {
    server.use(
      http.post(/\/servers\/[^/]+:clone$/, () =>
        new HttpResponse("already exists", { status: 409 }),
      ),
    );
    const user = userEvent.setup();
    await openMenu(user);
    await user.click(screen.getByText("Clone server"));
    await screen.findByLabelText("New name");
    await waitFor(() => expect(screen.getByRole("button", { name: "Clone server" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Clone server" }));
    expect(
      await screen.findByText("A server named alpha-copy already exists."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("New name")).toBeInTheDocument();
  });
});

describe("ServerDetailPage failure states", () => {
  it("shows default failure message when Ready condition has no message", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              phase: "Failed",
              conditions: [
                {
                  type: "Ready",
                  status: "False",
                  reason: "CrashLoopBackOff",
                  message: undefined,
                },
              ],
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(
      await screen.findByText("The server failed to start."),
    ).toBeInTheDocument();
  });

  it("renders server version and uptime metadata", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              agent: { gameVersion: "1.20.1" },
              startedAt: "2026-05-07T00:00:00Z",
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText("1.20.1")).toBeInTheDocument();
  });

  it("shows the Modpacks tab when the template supports it", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: {
              // serverHasModpacks gates on the active version's loader
              // being modpack-capable (fabric/forge/neoforge/quilt) — a
              // template with no versions[] has no resolvable loader, so
              // a default forge version is required for the tab to show.
              versions: [{ id: "forge", displayName: "Forge", loader: "forge", default: true }],
              capabilities: {
                mods: {
                  loaders: {
                    forge: { path: "modpacks" },
                  },
                  registry: {
                    providers: [
                      {
                        provider: "modrinth",
                        modpacks: { refEnv: "MODRINTH_MODPACK" },
                      },
                    ],
                  },
                },
              },
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const modpacksTab = await screen.findByRole("tab", { name: "Modpacks" });
    expect(modpacksTab).toBeInTheDocument();
  });

  it("hides Modpacks when the template does not declare the capability", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: { capabilities: {} },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    await screen.findByRole("tab", { name: "Console" });
    await waitFor(() =>
      expect(screen.queryByRole("tab", { name: "Modpacks" })).not.toBeInTheDocument(),
    );
  });

  it("falls back to Overview tab when the requested tab becomes unavailable", async () => {
    let consoleAvailable = true;
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: consoleAvailable
              ? { consoleMode: "rcon", rcon: { protocol: "rcon" } }
              : { consoleMode: "none", rcon: { protocol: "none" } },
          }),
        ),
      ),
    );
    const { client } = renderWithQuery(<ServerDetailPage />);
    // Click Console tab which should show
    const consoleTab = await screen.findByRole("tab", { name: "Console" });
    await userEvent.click(consoleTab);
    await waitFor(() => expect(screen.getByText("console-tab")).toBeInTheDocument());

    // Simulate the template being updated to remove console support
    consoleAvailable = false;
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer())),
      http.get("/servers/:name/template", ({ params }) =>
        HttpResponse.json(
          makeTemplate({
            metadata: { name: String(params.name) },
            spec: { consoleMode: "none", rcon: { protocol: "none" } },
          }),
        ),
      ),
    );
    // Read-only output stays available with a console-disabled template.
    const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" };
    await client.invalidateQueries({ queryKey: resourceKey(target, "template") });
    expect(screen.getByText("console-tab")).toBeVisible();
    showLogs = false;
    await client.invalidateQueries({ queryKey: resourceKey(target, "access") });

    // Wait for template refetch and fallback to overview
    await waitFor(() =>
      expect(screen.getByText("overview-tab")).toBeInTheDocument(),
    );
  });

  it("renders Stop button for asleep servers without showing Wake after a stop", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            status: {
              phase: "Suspended",
              idle: { asleep: true, asleepSince: "2026-05-07T12:00:00Z" },
            },
          }),
        ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    // The Stop button renders (disabled) before /servers/alpha resolves —
    // findByRole can resolve during that initial disabled render, so wait
    // for the loaded, asleep-aware disabled state like the other lifecycle
    // button tests in this file do.
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Stop$/i })).not.toBeDisabled(),
    );
  });
});

describe("ServerDetailPage capture tab", () => {
  beforeEach(() => { targetCapture = true; });
  it("lands a legacy Events link on the Overview event section, including during startup", async () => {
    searchParams = {ns: "gameplane-games", tab: "events"};
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer({status: {phase: "Starting", startedAt: undefined}}))));
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText("overview-tab")).toHaveAttribute("data-reveal-events", "true");
    expect(screen.getByRole("tab", {name: "Overview"})).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("tab", {name: "Events"})).not.toBeInTheDocument();
  });

  it("renders the Capture tab between Backups and Settings", async () => {
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec: {capture: {enabled: true}}}))));
    renderWithQuery(<ServerDetailPage />);
    const nav = await screen.findByRole("tablist", { name: "Server detail tabs" });
    await screen.findByRole("tab", { name: "Capture" });
    const labels = within(nav)
      .getAllByRole("tab")
      .map((b) => b.textContent);
    const backupsIdx = labels.indexOf("Backups");
    const captureIdx = labels.indexOf("Capture");
    const settingsIdx = labels.indexOf("Settings");
    expect(backupsIdx).toBeGreaterThanOrEqual(0);
    expect(captureIdx).toBe(backupsIdx + 1);
    expect(settingsIdx).toBe(captureIdx + 1);
  });

  it("does not derive capture access from old broad permissions if the server projection is absent", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec:{capture:{enabled:true}}}))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target:{cluster:"local",namespace:"gameplane-games",name:"alpha",uid:"alpha-uid"},
        permissions:["*"],canWrite:true,canControl:true,canDelete:false,isOwner:false,canConsole:false,
      })),
    );
    renderWithQuery(<ServerDetailPage/>);
    expect(await screen.findByRole("tab", {name:"Overview"})).toBeVisible();
    expect(screen.queryByRole("tab", {name:"Capture"})).toBeNull();
    expect(screen.queryByRole("tab", {name:"Settings"})).toBeNull();
  });

  it("keeps the Capture tab reachable with a retry, not a denial, when /users/me fails", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec: {capture: {enabled: true}}}))),
      http.get("/users/me", () => new HttpResponse("unavailable\n", { status: 503 })),
    );
    // useMe retries non-401 failures; drop the backoff so its retries are
    // exhausted within findBy's timeout.
    const client = makeClient();
    client.setDefaultOptions({
      ...client.getDefaultOptions(),
      queries: { ...client.getDefaultOptions().queries, retryDelay: 0 },
    });
    renderWithQuery(<ServerDetailPage />, { client });
    await userEvent.click(await screen.findByRole("tab", { name: "Capture" }));
    expect(await screen.findByText("Can't reach the control plane")).toBeInTheDocument();
    expect(screen.getByText(/HTTP 503/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    expect(
      screen.queryByText(/You don't have access to packet capture on this server/i),
    ).not.toBeInTheDocument();
  });

  it("hides the Capture tab when the workload is not enabled and keeps Settings reachable", async () => {
    targetCapture = false;
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer())));
    renderWithQuery(<ServerDetailPage />);
    await userEvent.click(await screen.findByRole("tab", {name: "Settings"}));
    expect(await screen.findByText("settings-tab")).toBeVisible();
    expect(screen.queryByRole("tab", {name: "Capture"})).not.toBeInTheDocument();
  });

  it("hides Capture for an opted-in server when its cluster disables capture", async () => {
    const capabilities = vi.fn(() => HttpResponse.json({
      target: {cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid"},
      capture: {enabled: false, files: false, state: "unsupported"},
    }));
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec: {capture: {enabled: true}}}))),
      http.get("/servers/alpha/capabilities", capabilities),
    );
    renderWithQuery(<ServerDetailPage />);
    await waitFor(() => expect(capabilities).toHaveBeenCalled());
    expect(screen.queryByRole("tab", {name: "Capture"})).not.toBeInTheDocument();
  });

  it("shows the empty-captures state (dBILX copy) once capture is enabled", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            spec: { templateRef: { name: "minecraft-vanilla" }, capture: { enabled: true } },
          }),
        ),
      ),
      http.get(/\/servers\/alpha:captures$/, () =>
        HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const captureTab = await screen.findByRole("tab", { name: "Capture" });
    await userEvent.click(captureTab);
    expect(await screen.findByText("No captures yet.")).toBeInTheDocument();
    expect(screen.getByText("Ready")).toBeInTheDocument();
  });

  it("shows the invalid-BPF-filter error state in the start-capture modal (b4eaUf)", async () => {
    const user = userEvent.setup();
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            spec: { templateRef: { name: "minecraft-vanilla" }, capture: { enabled: true } },
          }),
        ),
      ),
      http.get(/\/servers\/alpha:captures$/, () =>
        HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
      ),
      http.post(
        /\/servers\/alpha:capture-start$/,
        () =>
          new HttpResponse(
            "invalid filter: syntax error at position 12 (invalid token 'foo')",
            { status: 400 },
          ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const captureTab = await screen.findByRole("tab", { name: "Capture" });
    await user.click(captureTab);

    const openBtn = await screen.findByRole("button", { name: "Start Capture" });
    await waitFor(() => expect(openBtn).toBeEnabled());
    await user.click(openBtn);

    const dialog = await screen.findByRole("dialog");
    const filterInput = within(dialog).getByLabelText("Packet Filter");
    await user.type(filterInput, "tcp prot 8080 foo");

    const submitBtn = within(dialog).getByRole("button", { name: "Start Capture" });
    await user.click(submitBtn);

    expect(
      await screen.findByText("invalid filter: syntax error at position 12 (invalid token 'foo')"),
    ).toBeInTheDocument();
    expect(filterInput).toHaveAttribute("aria-invalid", "true");
    await waitFor(() => expect(submitBtn).toBeDisabled());
  });
});
