import { startTransition, type ComponentProps } from "react";
import { flushSync } from "react-dom";
import { ResourceTargetProvider, useResourceTarget } from "@/lib/resourceTarget";
import { bindBrowserSession } from "@/lib/browserSession";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// Each call to openWS pushes a new fake socket onto sockets[]; tests
// reach into the latest one to drive messages/lifecycle and assert cleanup.
type StatusInfo = { attempt: number; nextRetryMs?: number };
type FakeSock = {
  path: string;
  close: ReturnType<typeof vi.fn>;
  send: ReturnType<typeof vi.fn>;
  sendMsg: (s: string) => void;
  open: () => void;
  closeEv: () => void;
  statusEv: (status: string, info: StatusInfo) => void;
};
const sockets: FakeSock[] = [];

vi.mock("@/lib/ws", () => ({
  openWS: vi.fn(
    (
      path: string,
      opts: {
        onMessage: (d: string) => void;
        onOpen?: () => void;
        onClose?: () => void;
        onStatus?: (status: string, info: StatusInfo) => void;
      },
    ) => {
      const sock: FakeSock = {
        path,
        close: vi.fn(),
        send: vi.fn(),
        sendMsg: opts.onMessage,
        open: () => opts.onOpen?.(),
        closeEv: () => opts.onClose?.(),
        statusEv: (status, info) => opts.onStatus?.(status, info),
      };
      sockets.push(sock);
      return { send: sock.send, close: sock.close };
    },
  ),
}));

import { setCurrentCluster } from "@/lib/cluster";
import { LogsTab, parseLogLevel } from "./Logs";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";

function GrantedLogs({ actions = ["logs.live","logs.history","logs.download"], setup, ...props }:
  ComponentProps<typeof LogsTab> & { actions?: string[]; setup?: boolean }) {
  const target = useResourceTarget({name:props.name, namespace:props.ns});
  return <ResourceTargetProvider
    target={{...target, namespace:target.namespace ?? "games", uid:target.uid ?? props.name+"-uid"}}
    access={{
      availableActions:actions, canViewSetupLogs:setup, permissions:["servers:read"], canWrite:false,
      canControl:false, canDelete:false, canConsole:false, isOwner:false, isCollaborator:false,
    }}>
    <LogsTab {...props} />
  </ResourceTargetProvider>;
}

beforeEach(() => {
  setCurrentCluster("local");
  sockets.length = 0;
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("LogsTab", () => {
  it("does not infer log access from a full baseline, missing projection or mismatched target", () => {
    const {rerender} = render(<LogsTab name="alpha" hasGameLog />);
    expect(screen.queryByTestId("logs-toolbar-source-row")).toBeNull();
    rerender(<GrantedLogs name="alpha" hasGameLog actions={[]} />);
    expect(screen.queryByRole("button")).toBeNull();
    expect(sockets).toHaveLength(0);
    rerender(<ResourceTargetProvider target={{name:"different", cluster:"east",namespace:"games",uid:"other"}}
      access={{ canWrite:true, canControl:true, canConsole:true, canDelete:true, isOwner:true, isCollaborator:false,
        availableActions:["logs.live","logs.history","logs.download"] }}>
      <LogsTab name="alpha" hasGameLog />
    </ResourceTargetProvider>);
    expect(screen.queryByRole("button")).toBeNull();
    expect(sockets).toHaveLength(0);
  });

  it.each([false, true])("starts UID-bound downloads only in the original session (rebound=%s)", async rebound => {
    const user = userEvent.setup();
    const urls: string[] = [];
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      urls.push(this.href);
    });
    bindBrowserSession();
    try {
      render(<GrantedLogs name="alpha" ns="games" hasGameLog actions={["logs.download"]} />);
      const download = screen.getByRole("button", { name: "Download" });
      await user.click(download);
      expect(urls).toHaveLength(1);
      const url = new URL(urls[0]);
      expect(url.pathname).toBe("/servers/alpha/logs/download");
      expect(url.searchParams.get("namespace")).toBe("games");
      expect(url.searchParams.get("expectedUID")).toBe("alpha-uid");
      document.cookie = "gameplane_csrf=other-session; Path=/";
      if (rebound) bindBrowserSession();
      await user.click(download);
      expect(urls).toHaveLength(1);
    } finally {
      click.mockRestore();
      document.cookie = "gameplane_csrf=; Max-Age=0; Path=/";
      bindBrowserSession();
    }
  });

  it("gates live output, history, and game log download independently", async () => {
    const {rerender} = render(<GrantedLogs name="alpha" hasGameLog actions={["logs.history"]} />);
    expect(screen.getByRole("button",{name:"Earlier output"})).toBeVisible();
    expect(screen.getByRole("tab",{name:"Game log"})).toBeVisible();
    expect(screen.queryByRole("button",{name:"Download"})).toBeNull();
    expect(screen.queryByTestId("logs-toolbar-filter-row")).toBeNull();
    expect(screen.queryByText(/Connecting to/)).toBeNull();
    expect(sockets).toHaveLength(0);
    rerender(<GrantedLogs name="alpha" hasGameLog actions={["logs.live"]} />);
    expect(screen.queryByRole("button",{name:"Earlier output"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Download"})).toBeNull();
    expect(sockets).toHaveLength(1);
    act(() => sockets[0].sendMsg("log text"));
    expect(await screen.findByText("1 line")).toBeVisible();
    rerender(<GrantedLogs name="alpha" hasGameLog actions={["logs.download"]} />);
    expect(sockets[0].close).toHaveBeenCalledOnce();
    expect(screen.queryByText("1 line")).toBeNull();
    expect(screen.getByRole("button",{name:"Download"})).toBeEnabled();
    expect(screen.getByText("Game log")).toBeVisible();
    expect(screen.queryByRole("tab")).toBeNull();
    expect(screen.queryByText("Container output")).toBeNull();
    expect(screen.queryByRole("button",{name:"Earlier output"})).toBeNull();
    rerender(<GrantedLogs name="alpha" actions={["logs.download"]} />);
    expect(screen.queryByText("Game log")).toBeNull();
    expect(screen.queryByRole("button",{name:"Download"})).toBeNull();
    expect(sockets).toHaveLength(1);
  });

  it("preserves the active socket and history across unrelated changes but clears replay when authority changes", async () => {
    const logs = ["logs.live","logs.history"];
    server.use(http.get("/servers/alpha/logs/pod/history", () => HttpResponse.json({ text:"older text" })));
    const {rerender} = render(<GrantedLogs name="alpha" hasGameLog actions={logs}/>);
    act(() => sockets[0].sendMsg("replay"));
    await userEvent.type(screen.getByLabelText("Filter log lines"), "rep");
    await userEvent.click(screen.getByRole("button",{name:"Earlier output"}));
    await screen.findByText("older text");
    rerender(<GrantedLogs name="alpha" hasGameLog actions={[...logs,"files.read","logs.download"]}/>);
    expect(screen.getByLabelText("Filter log lines")).toHaveValue("rep");
    expect(screen.getByText("older text")).toBeVisible();
    expect(sockets[0].close).not.toHaveBeenCalled();
    expect(sockets).toHaveLength(1);
    rerender(<GrantedLogs name="alpha" hasGameLog actions={["logs.live"]} />);
    expect(screen.queryByText("older text")).toBeNull();
    expect(screen.getByText("0 lines")).toBeVisible();
    expect(sockets[0].close).toHaveBeenCalledOnce();
    expect(sockets).toHaveLength(2);
    expect(sockets[1].path).toBe("/ws/servers/alpha/logs/pod?from=end&namespace=games&expectedUID=alpha-uid");
    act(() => sockets[0].sendMsg("delayed response"));
    expect(screen.getByText("0 lines")).toBeVisible();
  });

  it.each([true, undefined])("discards queued and paged setup replay when the prior hint was %s", async (setup) => {
    let pages = 0;
    server.use(http.get("/servers/alpha/logs/pod/history", () =>
      HttpResponse.json(++pages === 1 ? {text: "install page", source: "setup"} : {text: "game page", source: "game"})));
    const {rerender} = render(<GrantedLogs name="alpha" setup={setup} phase="Starting" />);
    if (setup) expect(screen.getByTitle(/setup \+ game container/)).toBeVisible();
    else expect(screen.queryByTitle(/setup \+ game container/)).toBeNull();
    act(() => sockets[0].sendMsg("install replay"));
    expect(screen.getByText("1 line")).toBeVisible();
    await userEvent.click(screen.getByRole("button", {name: "Earlier output"}));
    expect(await screen.findByText("install page")).toBeVisible();

    await act(async () => {
      startTransition(() => sockets[0].sendMsg("queued install output"));
      flushSync(() => rerender(<GrantedLogs name="alpha" setup={false} phase="Starting" />));
    });
    expect(screen.queryByTitle(/setup \+ game container/)).toBeNull();
    expect(screen.queryByText(/install output appears here/i)).toBeNull();
    expect(screen.queryByText("install page")).toBeNull();
    expect(sockets[0].close).toHaveBeenCalledOnce();
    expect(sockets).toHaveLength(2);
    expect(sockets[1].path).toBe(sockets[0].path);
    act(() => sockets[0].sendMsg("late install output"));
    expect(screen.getByText("0 lines")).toBeVisible();
    act(() => sockets[1].sendMsg("game"));
    expect(screen.getByText("1 line")).toBeVisible();
    await userEvent.click(screen.getByRole("button", {name: "Earlier output"}));
    expect(await screen.findByText("game page")).toBeVisible();
    expect(screen.queryByText("install page")).toBeNull();
  });

  it("keeps a game file stream and its filter when only setup access changes", async () => {
    const {rerender} = render(<GrantedLogs name="alpha" setup hasGameLog />);
    await userEvent.click(screen.getByRole("tab", {name: "Game log"}));
    const file = sockets.at(-1)!;
    act(() => file.sendMsg("match"));
    await userEvent.type(screen.getByLabelText("Filter log lines"), "mat");
    rerender(<GrantedLogs name="alpha" setup={false} hasGameLog />);
    expect(screen.getByLabelText("Filter log lines")).toHaveValue("mat");
    expect(screen.getByText("1 line")).toBeVisible();
    expect(sockets.at(-1)).toBe(file);
    expect(file.close).not.toHaveBeenCalled();
  });

  it("does not ask for a tail on a live-only file socket or when reconnecting after history is revoked", async () => {
    const {rerender} = render(<GrantedLogs name="alpha" hasGameLog />);
    await userEvent.click(screen.getByRole("tab",{name:"Game log"}));
    const previous = sockets.at(-1)!;
    expect(previous.path).toContain("?tail=500");
    rerender(<GrantedLogs name="alpha" hasGameLog actions={["logs.live"]} />);
    expect(previous.close).toHaveBeenCalledOnce();
    await userEvent.click(screen.getByRole("tab",{name:"Game log"}));
    expect(sockets.at(-1)!.path).toBe("/ws/servers/alpha/logs?from=end&namespace=games&expectedUID=alpha-uid");
    expect(sockets.slice(2).every(socket => !socket.path.includes("tail=") && !socket.path.includes("from=start"))).toBe(true);
  });

  it("drops a selected file when a new capability projection omits it", async () => {
    const {rerender} = render(<GrantedLogs name="alpha" hasGameLog />);
    await userEvent.click(screen.getByRole("tab",{name:"Game log"}));
    const file = sockets.at(-1)!;
    expect(file.path).toContain("/logs?tail=");
    rerender(<GrantedLogs name="alpha" />);
    expect(file.close).toHaveBeenCalledOnce();
    expect(screen.queryByRole("tab",{name:"Game log"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Download"})).toBeNull();
    expect(sockets.at(-1)!.path).toContain("/logs/pod?");
    rerender(<GrantedLogs name="alpha" hasGameLog />);
    expect(screen.getByRole("tab",{name:"Container output"})).toHaveAttribute("aria-selected","true");
  });

  it("opens earlier pages on a short viewport and keeps the live socket attached", async () => {
    const requests: string[] = [];
    server.use(http.get("/servers/alpha/logs/pod/history", ({ request }) => {
      const cursor = new URL(request.url).searchParams.get("before") ?? "";
      requests.push(cursor);
      return HttpResponse.json(cursor ? { text: "oldest row", source: "setup" } : { text: "recent row", source: "game", before: "stable-boundary" });
    }));
    render(<GrantedLogs name="alpha" setup />);
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    expect(await screen.findByText("recent row")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Load older" }));
    expect(await screen.findByText("oldest row recent row")).toBeInTheDocument();
    expect(requests).toEqual(["", "stable-boundary"]);
    expect(sockets[0].close).not.toHaveBeenCalled();
  });
  it("resets file history on a source change and reports a rotated file", async () => {
    let release!: () => void;
    const pending = new Promise<void>((resolve) => { release = resolve; });
    const queries: URL[] = [];
    server.use(
      http.get("/servers/alpha/logs/pod/history", async () => {
        await pending;
        return HttpResponse.json({ text: "stale pod response" });
      }),
      http.get("/servers/alpha/logs/history", ({ request }) => {
        const url = new URL(request.url);
        queries.push(url);
        return url.searchParams.get("before") ? new HttpResponse(null, { status: 409 }) :
          HttpResponse.json({ text: "file row", before: "file-cursor" });
      }),
    );
    render(<ResourceTargetProvider target={{ cluster: "remote", namespace: "games", name: "alpha", uid: "target" }}>
      <GrantedLogs name="alpha" ns="games" hasGameLog />
    </ResourceTargetProvider>);
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    await userEvent.click(screen.getByRole("tab", { name: /game log/i }));
    release();
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    expect(await screen.findByText("file row")).toBeInTheDocument();
    expect(screen.queryByText("stale pod response")).not.toBeInTheDocument();
    expect(queries[0].searchParams.get("cluster")).toBe("remote");
    expect(queries[0].searchParams.get("namespace")).toBe("games");
    await userEvent.click(screen.getByRole("button", { name: "Load older" }));
    expect(await screen.findByText(/earlier output expired/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Hide history" }));
    expect(screen.queryByText("file row")).not.toBeInTheDocument();
  });
  it("keeps filters independent and clears output when its resource route changes", async () => {
    const { unmount, rerender } = render(<GrantedLogs name="alpha" />);
    const old = sockets[0];
    act(() => old.sendMsg("old cluster line"));
    await waitFor(() => expect(screen.getByText(/1 line\b/)).toBeInTheDocument());
    act(() => setCurrentCluster("remote-1"));
    expect(sockets).toHaveLength(1);
    expect(old.close).not.toHaveBeenCalled();
    rerender(<ResourceTargetProvider target={{ cluster: "remote-1", namespace: "games", name: "alpha", uid: "remote-instance" }}><GrantedLogs name="alpha" ns="games" /></ResourceTargetProvider>);
    await waitFor(() => expect(sockets).toHaveLength(2));
    const remote = new URL(sockets[1].path, "http://test");
    expect(remote.searchParams.get("cluster")).toBe("remote-1");
    expect(remote.searchParams.get("namespace")).toBe("games");
    expect(old.close).toHaveBeenCalled();
    expect(screen.queryByText(/1 line\b/)).not.toBeInTheDocument();
    unmount();
    setCurrentCluster("local");
  });

  it("counts incoming lines", async () => {
    // jsdom doesn't lay out the virtualized rows so we assert against
    // the line counter rather than the row text content. The rendering
    // path (via useVirtualizer) is exercised in real browsers and e2e.
    render(<GrantedLogs name="alpha" />);
    act(() => sockets[0].sendMsg("first line\nsecond line\n"));
    // Two newlines produce three split entries (first, second, "").
    await waitFor(() => expect(screen.getByText(/3 lines/)).toBeInTheDocument());
  });

  it("counts each newline-terminated frame as its own lines", async () => {
    render(<GrantedLogs name="alpha" />);
    act(() => sockets[0].sendMsg("first line\n"));
    act(() => sockets[0].sendMsg("second line\r\n"));
    await waitFor(() => expect(screen.getByText("2 lines")).toBeInTheDocument());
  });

  it("shows one copy of the replay after a reconnect in replay mode", async () => {
    render(<GrantedLogs name="alpha" />);
    act(() => sockets[0].sendMsg("only line\n"));
    await waitFor(() => expect(screen.getByText("1 line")).toBeInTheDocument());
    act(() => sockets[0].closeEv());
    act(() => sockets[0].open());
    act(() => sockets[0].sendMsg("only line\n"));
    await waitFor(() => expect(screen.getByText("1 line")).toBeInTheDocument());
  });

  it("keeps earlier lines when a live socket reconnects", async () => {
    render(<GrantedLogs name="alpha" actions={["logs.live"]} />);
    act(() => sockets[0].sendMsg("first line\n"));
    await waitFor(() => expect(screen.getByText("1 line")).toBeInTheDocument());
    act(() => sockets[0].closeEv());
    act(() => sockets[0].open());
    act(() => sockets[0].sendMsg("later line\n"));
    await waitFor(() => expect(screen.getByText("2 lines")).toBeInTheDocument());
  });

  it("filters lines by user-typed substring", async () => {
    render(<GrantedLogs name="alpha" />);
    act(() => sockets[0].sendMsg("error: bad config\ninfo: starting up"));
    await waitFor(() => expect(screen.getByText(/2 lines/)).toBeInTheDocument());
    const filter = screen.getByPlaceholderText(/filter/i);
    await userEvent.type(filter, "error");
    await waitFor(() => expect(screen.getByText(/1 line\b/)).toBeInTheDocument());
  });

  it("filters lines by log level via the level pills", async () => {
    render(<GrantedLogs name="alpha" />);
    act(() => sockets[0].sendMsg(
      "[Server thread/INFO]: ok\n[Server thread/WARN]: hmm\n[Server thread/ERROR]: boom",
    ));
    await waitFor(() => expect(screen.getByText(/3 lines/)).toBeInTheDocument());
    // The Error tab advertises its count and filters to just that level.
    const errorTab = screen.getByRole("tab", { name: /Error 1/ });
    await userEvent.click(errorTab);
    await waitFor(() => expect(screen.getByText(/1 line\b/)).toBeInTheDocument());
  });

  it("downloads the selected UID's log without leaving a link in the dashboard", async () => {
    render(<GrantedLogs name="alpha" hasGameLog actions={["logs.download"]} />);
    const links: HTMLAnchorElement[] = [];
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      links.push(this);
    });
    try {
      await userEvent.click(screen.getByRole("button", { name: /download/i }));
      expect(links).toHaveLength(1);
      expect(links[0]).toHaveAttribute("href", "/servers/alpha/logs/download?namespace=games&expectedUID=alpha-uid");
      expect(links[0]).toHaveAttribute("download", "");
      expect(links[0]).toHaveAttribute("rel", "noopener");
      expect(links[0]).not.toBeInTheDocument();
    } finally {
      click.mockRestore();
    }
  });

  it("splits the toolbar into a source row and a filter row", () => {
    render(<GrantedLogs name="alpha" hasGameLog />);
    const sourceRow = screen.getByTestId("logs-toolbar-source-row");
    const filterRow = screen.getByTestId("logs-toolbar-filter-row");
    expect(within(sourceRow).getByRole("tab", { name: /container output/i })).toBeInTheDocument();
    expect(within(sourceRow).getByRole("tab", { name: /game log/i })).toBeInTheDocument();
    expect(within(sourceRow).getByRole("button", { name: /download/i })).toBeInTheDocument();
    expect(within(sourceRow).queryByPlaceholderText("Filter lines…")).not.toBeInTheDocument();
    expect(within(filterRow).getByPlaceholderText("Filter lines…")).toBeInTheDocument();
    expect(within(filterRow).getByRole("tab", { name: /^Error/ })).toBeInTheDocument();
    expect(within(filterRow).getByText(/0 lines/)).toBeInTheDocument();
    expect(within(filterRow).queryByRole("button", { name: /download/i })).not.toBeInTheDocument();
  });

  it("shows the plain container output label in the source row when there is no game log", () => {
    render(<GrantedLogs name="alpha" />);
    const sourceRow = screen.getByTestId("logs-toolbar-source-row");
    expect(within(sourceRow).getByText("Container output")).toBeInTheDocument();
    expect(within(sourceRow).queryByRole("tab")).not.toBeInTheDocument();
  });

  it("colours each level in the filter and shows its count in a badge", async () => {
    render(<GrantedLogs name="alpha" />);
    act(() => sockets[0].sendMsg(
      "[Server thread/INFO]: ok\n[Server thread/INFO]: ok2\n[Server thread/WARN]: hmm\n[Server thread/ERROR]: boom\n[main/DEBUG]: verbose",
    ));
    await waitFor(() => expect(screen.getByText(/5 lines/)).toBeInTheDocument());
    expect(screen.getByText("Info")).toHaveClass("text-level-info");
    expect(screen.getByText("Warn")).toHaveClass("text-warning");
    expect(screen.getByText("Error")).toHaveClass("text-danger");
    expect(screen.getByText("Debug")).toHaveClass("text-level-debug");
    expect(screen.getByText("All")).not.toHaveClass("text-level-info");
    expect(screen.getByText("All")).not.toHaveClass("text-warning");
    expect(screen.getByText("All")).not.toHaveClass("text-danger");
    expect(screen.getByText("All")).not.toHaveClass("text-level-debug");
    expect(screen.getByTestId("logs-level-count-INFO")).toHaveTextContent("2");
    expect(screen.getByTestId("logs-level-count-INFO")).toHaveClass("bg-level-info/15");
    expect(screen.getByTestId("logs-level-count-WARN")).toHaveTextContent("1");
    expect(screen.getByTestId("logs-level-count-WARN")).toHaveClass("bg-warning/15");
    expect(screen.getByTestId("logs-level-count-ERROR")).toHaveTextContent("1");
    expect(screen.getByTestId("logs-level-count-ERROR")).toHaveClass("bg-danger/15");
    expect(screen.getByTestId("logs-level-count-DEBUG")).toHaveTextContent("1");
    expect(screen.getByTestId("logs-level-count-DEBUG")).toHaveClass("bg-level-debug/15");
    expect(screen.getByTestId("logs-level-count-all")).toHaveTextContent("5");
  });

  it("uses a sentence-case placeholder with a labelled search box", () => {
    render(<GrantedLogs name="alpha" />);
    expect(screen.getByPlaceholderText("Filter lines…")).toBeInTheDocument();
    expect(screen.getByLabelText("Filter log lines")).toBeInTheDocument();
  });

  it("closes the socket on unmount", async () => {
    const { unmount } = render(<GrantedLogs name="alpha" />);
    unmount();
    expect(sockets[0].close).toHaveBeenCalled();
  });

  it("reconnects when the server name changes", async () => {
    const { rerender } = render(<GrantedLogs name="alpha" />);
    rerender(<GrantedLogs name="beta" />);
    expect(sockets[0].close).toHaveBeenCalled();
    expect(sockets).toHaveLength(2);
  });

  it("defaults to the container-output (pod) stream so startup logs show", () => {
    render(<GrantedLogs name="alpha" />);
    expect(sockets[0].path).toBe("/ws/servers/alpha/logs/pod?from=start&namespace=games&expectedUID=alpha-uid");
  });

  it("switches to the game-log file stream when toggled (template has a logPath)", async () => {
    render(<GrantedLogs name="alpha" hasGameLog />);
    await userEvent.click(screen.getByRole("tab", { name: /game log/i }));
    expect(sockets[0].close).toHaveBeenCalled();
    expect(sockets[sockets.length - 1].path).toBe("/ws/servers/alpha/logs?tail=500&namespace=games&expectedUID=alpha-uid");
  });

  it("offers only container output (no toggle) when the template has no logPath", () => {
    render(<GrantedLogs name="alpha" />);
    // The "Game log" tab is absent and only the pod stream is opened.
    expect(screen.queryByRole("tab", { name: /game log/i })).not.toBeInTheDocument();
    expect(sockets).toHaveLength(1);
    expect(sockets[0].path).toBe("/ws/servers/alpha/logs/pod?from=start&namespace=games&expectedUID=alpha-uid");
  });

  it("shows the provisioning placeholder with the operator message while starting", () => {
    render(<GrantedLogs name="alpha" setup phase="Starting" progressMessage="pulling the game image" />);
    // Lowercase operator message is capitalized for display.
    expect(screen.getByText("Pulling the game image")).toBeInTheDocument();
    expect(screen.getByText(/install output appears here/i)).toBeInTheDocument();
  });

  it("shows a failure placeholder (no spinner) when the server has Failed", () => {
    render(
      <GrantedLogs name="alpha" phase="Failed" progressMessage="cannot pull the image — check the image reference" />,
    );
    expect(screen.getByText("Cannot pull the image — check the image reference")).toBeInTheDocument();
    expect(screen.getByText(/check the overview events/i)).toBeInTheDocument();
    // Not the "starting" install copy.
    expect(screen.queryByText(/install output appears here/i)).not.toBeInTheDocument();
  });

  it("hides the placeholder once log lines arrive", async () => {
    render(<GrantedLogs name="alpha" phase="Starting" progressMessage="installing server files" />);
    expect(screen.getByText("Installing server files")).toBeInTheDocument();
    act(() => sockets[0].sendMsg("Downloading server-1.21.jar…\n"));
    await waitFor(() =>
      expect(screen.queryByText("Installing server files")).not.toBeInTheDocument(),
    );
  });

  it("shows a connecting message when running with no output yet", () => {
    render(<GrantedLogs name="alpha" phase="Running" />);
    expect(screen.getByText(/connecting to the log stream/i)).toBeInTheDocument();
  });

  it("switches to waiting-for-output once the socket opens while running", async () => {
    render(<GrantedLogs name="alpha" phase="Running" />);
    act(() => sockets[0].open());
    await waitFor(() => expect(screen.getByText(/waiting for output/i)).toBeInTheDocument());
  });

  it("offers container output when the game-log stream keeps failing", async () => {
    render(<GrantedLogs name="alpha" hasGameLog phase="Running" />);
    // Switch from container output to the agent-backed game-log file stream.
    await userEvent.click(screen.getByRole("tab", { name: /game log/i }));
    const sock = sockets[sockets.length - 1];
    expect(sock.path).toBe("/ws/servers/alpha/logs?tail=500&namespace=games&expectedUID=alpha-uid");
    // Repeated reconnect attempts mean the agent is unreachable: show the
    // actionable notice instead of an endless spinner.
    act(() => sock.statusEv("reconnecting", { attempt: 2, nextRetryMs: 2000 }));
    await waitFor(() => expect(screen.getByText(/game log unavailable/i)).toBeInTheDocument());
    // The fallback returns to the always-available container output stream.
    await userEvent.click(screen.getByRole("button", { name: /use container output/i }));
    await waitFor(() =>
      expect(sockets[sockets.length - 1].path).toBe("/ws/servers/alpha/logs/pod?from=start&namespace=games&expectedUID=alpha-uid"),
    );
  });
});

describe("parseLogLevel", () => {
  it.each([
    ["[Server thread/INFO]: started", "INFO"],
    ["[Server thread/WARN]: deprecated", "WARN"],
    ["[Server thread/ERROR]: crash", "ERROR"],
    ["[main/DEBUG]: verbose", "DEBUG"],
    ["2026-01-01 SEVERE something", "ERROR"],
    ["plain line with no level", null],
  ])("maps %s -> %s", (line, want) => {
    expect(parseLogLevel(line)).toBe(want);
  });
});
