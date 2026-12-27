import { beforeEach, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { server } from "./server";
import { makeServer as serverFixture, makeTemplate } from "./factories";

export const detailView = {
  search: {} as Record<string, string>,
  canWrite: true,
  captureEnabled: false,
  canReadCapture: true,
  showLogs: true,
};
export const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  useParams: () => ({ name: "alpha" }),
  useSearch: () => detailView.search,
  useNavigate: () => navigate,
}));

// Heavy lazy tabs (xterm / Monaco) — replace with stubs so jsdom doesn't
// have to evaluate them.
vi.mock("@/routes/tabs/Console", () => ({ ConsoleTab: () => <div>console-tab</div> }));
vi.mock("@/routes/tabs/Files", () => ({ FilesTab: () => <div>files-tab</div> }));
vi.mock("@/routes/tabs/Logs", () => ({ LogsTab: () => <div>logs-tab</div> }));
vi.mock("@/routes/tabs/Mods", () => ({ ModsTab: () => <div>mods-tab</div> }));
vi.mock("@/routes/tabs/Players", () => ({ PlayersTab: () => <div>players-tab</div> }));
vi.mock("@/routes/tabs/Backups", () => ({ BackupsTab: () => <div>backups-tab</div> }));
vi.mock("@/routes/tabs/Overview", () => ({ OverviewTab: ({revealEvents}: {revealEvents?: boolean}) => <div data-reveal-events={revealEvents}>overview-tab</div> }));
vi.mock("@/routes/tabs/Settings", () => ({ SettingsTab: ({initialSection}:{initialSection?:string}) => <div data-section={initialSection}>settings-tab</div> }));

// A static re-export loads the route before Vitest installs the router and tab mocks.
export const { ServerDetailPage } = await import("@/routes/ServerDetail");

export function makeServer(overrides: Parameters<typeof serverFixture>[0] = {}) {
  return serverFixture({ ...overrides, metadata: { uid: "alpha-uid", ...overrides.metadata } });
}

beforeEach(() => {
  detailView.search = {};
  detailView.canWrite = true;
  detailView.captureEnabled = false;
  detailView.canReadCapture = true;
  detailView.showLogs = true;
  navigate.mockClear();
  server.use(http.get("/servers/:name/template", () => HttpResponse.json(makeTemplate())), http.get("/servers/:name/access", ({ request, params }) => {
    const url = new URL(request.url);
    return HttpResponse.json({
      target: { cluster: url.searchParams.get("cluster") ?? "local", namespace: url.searchParams.get("namespace") ?? "gameplane-games", name: params.name, uid: "alpha-uid" },
      availableActions: ["server.view", "files.list", "content.view", "players.count", "backups.view",
        ...(detailView.showLogs ? ["logs.history", "logs.live"] : []),
        ...(detailView.canWrite ? ["power.start", "power.stop", "power.restart", "power.wake", "console.send"] : [])],
      canViewSetupLogs: detailView.showLogs,
      fullSettings: detailView.canWrite,
      capture: {read:detailView.canWrite && detailView.canReadCapture, enabled:detailView.captureEnabled, enable:detailView.canWrite, disable:detailView.canWrite, start:detailView.canWrite},
      canWrite: detailView.canWrite, canControl: detailView.canWrite, canConsole: detailView.canWrite,
      canDelete: detailView.canWrite, isOwner: false, isCollaborator: false,
      permissions: detailView.canWrite ? ["servers:read", "servers:write", "servers:console", "captures:manage"] : ["servers:read"],
    });
  }));
});
