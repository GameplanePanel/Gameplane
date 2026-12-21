import { afterEach, beforeEach, describe, it, expect, onTestFinished, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery as renderQuery } from "@/test/render";
import { ResourceTargetProvider, resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { makeServer, makeCapture } from "@/test/factories";
import { APIError, type CaptureStartBody } from "@/lib/api";
import { CaptureWidget } from "./CaptureWidget";

import { renderCaptureWidget as renderWithQuery } from "@/test/captureWidget";

const useMeMock = vi.fn();
// Target permissions come from ResourceTargetProvider; stub only identity state.
vi.mock("@/lib/auth", async (orig) => ({
  ...(await orig<typeof import("@/lib/auth")>()),
  useMe: () => useMeMock(),
}));

// Mock TanStack Router to avoid import errors in tests
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

beforeEach(() => {
  // Default: user has captures:manage permission
  useMeMock.mockReturnValue({
    data: { id: 1, username: "admin", role: "admin", permissions: { "*": ["captures:manage"] } },
    error: null,
    isLoading: false,
  });
});

afterEach(() => {
  server.resetHandlers();
  useMeMock.mockReset();
});

describe("CaptureWidget", () => {
  describe("selected-server capabilities", () => {
    const target: ResourceTarget = { cluster: "remote", namespace: "gameplane-games", name: "alpha", uid: "remote-alpha-uid" };
    const ready = { enabled: true, files: true, state: "ready" as const,
      defaultRetentionSeconds: 86400, maxRetentionSeconds: 604800,
      defaultMaxDurationSeconds: 300, defaultMaxSizeBytes: 5 * 1024 * 1024 * 1024 };
    const completed = makeCapture({ captureId: "cap-remote", phase: "Completed" });

    it("shows authorized history with independent download, delete and collection controls", async () => {
      const row = {...completed, controls: {download: false, stop: false, delete: true}};
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: ready })),
        http.get(/servers\/alpha:captures$/, () => HttpResponse.json({ captures: [row], total: 1, limit: 100, offset: 0 })),
      );
      renderQuery(
        <ResourceTargetProvider target={target} access={{
          canWrite: false, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false,
          capture: {read: true, enabled: false, start: false, enable: false, disable: false},
        }}>
          <CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer()} />
        </ResourceTargetProvider>
      );
      expect(await screen.findByRole("button", {name: "Download capture cap-remote"})).toBeDisabled();
      expect(screen.getByRole("button", {name: "Delete capture cap-remote"})).toBeEnabled();
      expect(screen.getByRole("button", {name: "Enable Capture"})).toBeDisabled();
      expect(screen.queryByRole("button", {name: "Start Capture"})).toBeNull();
    });

    function listCompleted() {
      server.use(http.get(/servers\/alpha:captures$/, () => HttpResponse.json({
        captures: [completed], total: 1, limit: 100, offset: 0,
      })));
    }

    it("withholds the current backend and collection controls from a historical reader", async () => {
      listCompleted();
      server.use(http.get("/servers/alpha/capabilities", () => HttpResponse.json({target,capture:ready})));
      renderQuery(<ResourceTargetProvider target={target} access={{
        canWrite:true, canControl:false, canConsole:false, canDelete:false, isOwner:false, isCollaborator:false,
        capture:{read:true, enable:true, disable:true, start:true},
      }}><CaptureWidget name="alpha" gs={makeServer({spec:{capture:{enabled:true}}})}/></ResourceTargetProvider>);
      expect(await screen.findByRole("button",{name:"Download capture cap-remote"})).toBeVisible();
      expect(screen.queryByRole("button",{name:/^(Start|Enable|Disable) Capture$/})).toBeNull();
      expect(screen.queryByText(/Captures will auto-delete after/)).toBeNull();
    });

    it("withdraws history, including a pending delete confirmation, after a denied refresh", async () => {
      let denied = false;
      const row = {...completed, filter: "__gameplane_redacted__"};
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: ready })),
        http.get(/servers\/alpha:captures$/, ({request}) => {
          expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
          return denied ? new HttpResponse(null,{status:403}) : HttpResponse.json({
            captures: [row], total: 1, limit: 100, offset: 0,
          });
        }),
      );
      const {client} = renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer()} />, ["captures:manage"], target);
      const remove = await screen.findByRole("button", { name:"Delete capture cap-remote" });
      expect(document.body.innerHTML).not.toContain(row.filter);
      await userEvent.click(remove);
      expect(await screen.findByRole("alertdialog")).toHaveTextContent("cap-remote");
      denied = true;
      await act(() => client.refetchQueries({queryKey: resourceKey(target,"captures")}));
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(document.body.innerHTML).not.toContain("cap-remote");
    });

    it("withdraws a deletion review on a same-name, same-timestamp replacement", async () => {
      let row = completed;
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: ready })),
        http.get(/servers\/alpha:captures$/, () => HttpResponse.json({ captures: [row], total: 1, limit: 100, offset: 0 })),
      );
      const { client } = renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer()} />, ["captures:manage"], target);
      const remove = { name: "Delete capture cap-remote" };
      await userEvent.click(await screen.findByRole("button", remove));
      expect(await screen.findByRole("alertdialog")).toHaveTextContent(row.captureId);
      const refetch = () => act(() => client.refetchQueries({ queryKey: resourceKey(target, "captures") }));
      row = { ...completed, uid: "replacement" };
      await refetch();
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(screen.getByRole("button", remove)).toBeEnabled();
      row = { ...completed, uid: "" };
      await refetch();
      await waitFor(() => expect(screen.getByRole("button", remove)).toBeDisabled());
      expect(screen.getByRole("button", { name: "Download capture cap-remote" })).toBeDisabled();
    });

    it.each(["start", "delete"])("waits for a capture %s even when a denied refresh unmounts the dialog", async operation => {
      const start = operation === "start";
      const requests: Array<string | null> = [];
      let finish!: () => void;
      const pending = new Promise<void>(resolve => { finish = resolve; });
      onTestFinished(() => finish());
      let denied = false;
      let row = completed;
      const submit = async ({ request }: { request: Request }) => {
        requests.push(request.headers.get(start ? "X-Gameplane-Server-UID" : "X-Gameplane-Capture-UID"));
        await pending;
        return HttpResponse.json(start ? { ...completed, phase: "Pending" } : { deleted: true });
      };
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: ready })),
        http.get(/servers\/alpha:captures$/, () => denied
          ? new HttpResponse(null, { status: 403 })
          : HttpResponse.json({ captures: [row], total: 1, limit: 100, offset: 0 })),
        http.post(/servers\/alpha:capture-start$/, submit),
        http.delete(/servers\/alpha:capture$/, submit),
      );
      const gs = makeServer({ spec: { capture: { enabled: true } } });
      const { client } = renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />, ["captures:manage"], target);
      const refetch = () => act(() => client.refetchQueries({ queryKey: resourceKey(target, "captures") }));
      const trigger = { name: start ? "Start Capture" : "Delete capture cap-remote" };
      const button = await screen.findByRole("button", trigger);
      await waitFor(() => expect(button).toBeEnabled());
      await userEvent.click(button);
      const role = start ? "dialog" : "alertdialog";
      const dialog = await screen.findByRole(role);
      await userEvent.click(within(dialog).getByRole("button", { name: start ? "Start Capture" : "Delete capture" }));
      await waitFor(() => expect(requests).toEqual([start ? target.uid : completed.uid]));

      denied = true;
      await refetch();
      await waitFor(() => expect(screen.queryByRole(role)).toBeNull());
      denied = false;
      row = { ...completed, uid: "replacement" };
      await refetch();
      expect(await screen.findByRole("button", trigger)).toBeDisabled();
      finish();
      await waitFor(() => expect(screen.getByRole("button", trigger)).toBeEnabled());
      expect(requests).toHaveLength(1);
    });

    it("denies legacy capture permission alone and withholds missing row actions", async () => {
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: ready })),
        http.get(/servers\/alpha:captures$/, () => HttpResponse.json({
          captures: [{...completed,controls:undefined}], total: 1, limit: 100, offset: 0,
        })),
      );
      const view = renderQuery(<ResourceTargetProvider target={target} access={{
        permissions:["captures:manage"], canWrite:true, canConsole:false, canControl:true, canDelete:false, isOwner:false, isCollaborator:false,
      }}><CaptureWidget name="alpha" gs={makeServer({spec:{capture:{enabled:true}}})}/></ResourceTargetProvider>);
      expect(screen.getByText(/don't have access to packet capture/i)).toBeVisible();
      view.unmount();
      renderWithQuery(<CaptureWidget name="alpha" gs={makeServer()} />, ["captures:manage"], target);
      expect(await screen.findByRole("button", {name:"Delete capture cap-remote"})).toBeDisabled();
      expect(screen.getByRole("button", {name:"Download capture cap-remote"})).toBeDisabled();
    });

    it("blocks Enable while the capability request is pending", async () => {
      let release!: () => void;
      const gate = new Promise<void>((resolve) => { release = resolve; });
      const enable = vi.fn(() => HttpResponse.json({}));
      server.use(
        http.get("/servers/alpha/capabilities", async () => {
          await gate;
          return HttpResponse.json({ target, capture: ready });
        }),
        http.post(/servers\/alpha:capture-enable$/, enable),
      );
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer()} />, ["captures:manage"], target);
      const button = screen.getByRole("button", { name: /Enable Capture/i });
      try {
        expect(screen.getByText("Checking capture support…")).toBeInTheDocument();
        expect(button).toBeDisabled();
        await userEvent.click(button);
        expect(enable).not.toHaveBeenCalled();
      } finally {
        release();
      }
      await waitFor(() => expect(button).not.toBeDisabled());
    });

    it.each([
      { state: "unsupported", status: 200, message: /needs a gateway update/i },
      { state: "unavailable", status: 200, message: /temporarily unavailable/i },
      { state: "unavailable", status: 503, message: /temporarily unavailable/i },
    ] as const)("disables Start and Download when capture access is $state with HTTP $status", async ({ state, status, message }) => {
      listCompleted();
      const download = vi.fn(() => new HttpResponse("unexpected download"));
      const start = vi.fn(() => HttpResponse.json({}));
      server.use(
        http.get("/servers/alpha/capabilities", () => status === 200
          ? HttpResponse.json({ target, capture: { enabled: false, files: false, state } })
          : new HttpResponse("unavailable", { status })),
        http.get(/servers\/alpha:capture-file$/, download),
        http.post(/servers\/alpha:capture-start$/, start),
      );
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer({ spec: { capture: { enabled: true } } })} />, ["captures:manage"], target);
      expect(await screen.findByText(message)).toBeInTheDocument();
      const startButton = screen.getByRole("button", { name: /Start Capture/i });
      const downloadButton = await screen.findByRole("button", { name: "Download capture cap-remote" });
      expect(startButton).toBeDisabled();
      expect(downloadButton).toBeDisabled();
      await userEvent.click(startButton);
      await userEvent.click(downloadButton);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(start).not.toHaveBeenCalled();
      expect(download).not.toHaveBeenCalled();
    });

    it.each(["unsupported", "unavailable"] as const)("disables Enable when a location is %s", async (state) => {
      const enable = vi.fn(() => HttpResponse.json({}));
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: { enabled: false, files: false, state } })),
        http.post(/servers\/alpha:capture-enable$/, enable),
      );
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer()} />, ["captures:manage"], target);
      await waitFor(() => expect(screen.queryByText("Checking capture support…")).not.toBeInTheDocument());
      const button = screen.getByRole("button", { name: /Enable Capture/i });
      expect(button).toBeDisabled();
      await userEvent.click(button);
      expect(enable).not.toHaveBeenCalled();
    });

    it("keeps existing files downloadable when the cluster disables new captures", async () => {
      listCompleted();
      const requests: URL[] = [];
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture: { ...ready, enabled: false } })),
        http.get(/servers\/alpha:capture-file$/, ({ request }) => {
          expect(request.headers.get("X-Gameplane-Capture-UID")).toBe(completed.uid);
          requests.push(new URL(request.url));
          return new HttpResponse(new Blob(["remote pcapng"]), { headers: { "Content-Type": "application/octet-stream" } });
        }),
      );
      const createURL = vi.fn(() => "blob:remote-capture");
      const revokeURL = vi.fn();
      const originalCreate = Object.getOwnPropertyDescriptor(URL, "createObjectURL");
      const originalRevoke = Object.getOwnPropertyDescriptor(URL, "revokeObjectURL");
      Object.defineProperty(URL, "createObjectURL", { configurable: true, value: createURL });
      Object.defineProperty(URL, "revokeObjectURL", { configurable: true, value: revokeURL });
      const anchorClick = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
      onTestFinished(() => {
        anchorClick.mockRestore();
        if (originalCreate) Object.defineProperty(URL, "createObjectURL", originalCreate);
        else delete (URL as { createObjectURL?: unknown }).createObjectURL;
        if (originalRevoke) Object.defineProperty(URL, "revokeObjectURL", originalRevoke);
        else delete (URL as { revokeObjectURL?: unknown }).revokeObjectURL;
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer({ spec: { capture: { enabled: true } } })} />, ["captures:manage"], target);
      expect(await screen.findByText(/New captures are disabled at this location/i)).toBeInTheDocument();
      expect(screen.getByRole("button", { name: /Start Capture/i })).toBeDisabled();
      const downloadButton = await screen.findByRole("button", { name: "Download capture cap-remote" });
      await waitFor(() => expect(downloadButton).not.toBeDisabled());
      await userEvent.click(downloadButton);
      await waitFor(() => expect(anchorClick).toHaveBeenCalledOnce());
      expect(requests).toHaveLength(1);
      expect(requests[0].pathname).toBe("/servers/alpha:capture-file");
      expect(requests[0].searchParams.get("cluster")).toBe("remote");
      expect(requests[0].searchParams.get("namespace")).toBe("gameplane-games");
      expect(requests[0].searchParams.get("id")).toBe("cap-remote");
      expect(createURL).toHaveBeenCalledOnce();
      expect(revokeURL).toHaveBeenCalledWith("blob:remote-capture");
    });

    it.each(["unsupported", "failure"] as const)("blocks an already-open Start form after capability %s", async (loss) => {
      const start = vi.fn(() => HttpResponse.json({ captureId: "must-not-start" }));
      let state: "ready" | "unsupported" | "failure" = "ready";
      listCompleted();
      server.use(
        http.get("/servers/alpha/capabilities", () => state === "failure"
          ? new HttpResponse("unavailable", { status: 503 })
          : HttpResponse.json({ target, capture: state === "ready" ? ready : { enabled: false, files: false, state } })),
        http.post(/servers\/alpha:capture-start$/, start),
      );
      const { client } = renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer({ spec: { capture: { enabled: true } } })} />, ["captures:manage"], target);
      const open = screen.getByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(open).not.toBeDisabled());
      const download = await screen.findByRole("button", { name: "Download capture cap-remote" });
      await userEvent.click(open);
      const dialog = await screen.findByRole("dialog");
      const submit = within(dialog).getByRole("button", { name: /Start Capture/i });
      expect(submit).not.toBeDisabled();
      state = loss;
      await act(async () => { await client.refetchQueries({ queryKey: resourceKey(target, "capabilities") }); });
      await waitFor(() => expect(submit).toBeDisabled());
      expect(download).toBeDisabled();
      await userEvent.click(submit);
      const form = dialog.querySelector("form");
      expect(form).not.toBeNull();
      fireEvent.submit(form!);
      expect(start).not.toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeInTheDocument();
    });

    it.each([undefined, 1800])("uses remote capture defaults, ceilings and server retention override %s", async (serverRetention) => {
      listCompleted();
      const capture = { ...ready, defaultRetentionSeconds: 7200, maxRetentionSeconds: 10800,
        defaultMaxDurationSeconds: 120, defaultMaxSizeBytes: 64 * 1024 * 1024 };
      const started: CaptureStartBody[] = [];
      server.use(
        http.get("/servers/alpha/capabilities", () => HttpResponse.json({ target, capture })),
        http.post(/servers\/alpha:capture-start$/, async ({ request }) => {
          const url = new URL(request.url);
          expect(url.searchParams.get("cluster")).toBe("remote");
          expect(url.searchParams.get("namespace")).toBe("gameplane-games");
          started.push(await request.json() as CaptureStartBody);
          return HttpResponse.json(makeCapture({ captureId: "remote-new", phase: "Pending" }), { status: 202 });
        }),
      );
      const retentionSeconds = serverRetention ?? capture.defaultRetentionSeconds;
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer({ spec: {
        capture: { enabled: true, ...(serverRetention === undefined ? {} : { retentionSeconds: serverRetention }) },
      } })} />, ["captures:manage"], target);
      const open = screen.getByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(open).not.toBeDisabled());
      expect(screen.getByText(`Captures will auto-delete after ${retentionSeconds / 3600} hours`)).toBeInTheDocument();
      await userEvent.click(open);
      const dialog = await screen.findByRole("dialog");
      const duration = within(dialog).getByLabelText(/Max duration value/i);
      const size = within(dialog).getByLabelText(/Max size value/i);
      const retention = within(dialog).getByLabelText(/Retention value/i);
      const submit = within(dialog).getByRole("button", { name: /Start Capture/i });
      expect(duration).toHaveValue(120);
      expect(size).toHaveValue(64);
      expect(size).toHaveAttribute("max", "64");
      expect(retention).toHaveValue(retentionSeconds / 3600);
      expect(retention).toHaveAttribute("min", String(60 / 3600));
      expect(retention).toHaveAttribute("max", "3");
      fireEvent.change(retention, { target: { value: String(59 / 3600) } });
      expect(submit).toBeDisabled();
      fireEvent.submit(dialog.querySelector("form")!);
      expect(started).toHaveLength(0);
      fireEvent.change(retention, { target: { value: String(60 / 3600) } });
      expect(submit).not.toBeDisabled();
      fireEvent.change(retention, { target: { value: "4" } });
      expect(submit).toBeDisabled();
      fireEvent.submit(dialog.querySelector("form")!);
      expect(started).toHaveLength(0);
      fireEvent.change(retention, { target: { value: String(retentionSeconds / 3600) } });
      fireEvent.change(size, { target: { value: "65" } });
      expect(submit).toBeDisabled();
      fireEvent.change(size, { target: { value: "64" } });
      fireEvent.change(duration, { target: { value: "3601" } });
      expect(submit).toBeDisabled();
      fireEvent.change(duration, { target: { value: "120" } });
      expect(submit).not.toBeDisabled();
      await userEvent.click(submit);
      await waitFor(() => expect(started).toHaveLength(1));
      expect(started[0]).toEqual({ maxDurationSeconds: 120, maxSizeBytes: 64 * 1024 * 1024, ttlSecondsAfterFinished: retentionSeconds });
    });
  });

  it("requires an exact capture grant even when server controls are permitted", () => {
    const read = vi.fn(() => HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }));
    const capabilities = vi.fn(() => HttpResponse.json({ capture: { enabled: true, files: true, state: "ready" } }));
    server.use(http.get(/servers\/alpha:captures(\?.*)?$/, read), http.get("/servers/alpha/capabilities", capabilities));
    renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer({ spec: { capture: { enabled: true } } })} />, ["servers:write"]);
    expect(screen.getByText(/You don't have access to packet capture on this server/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Start Capture/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Disable Capture/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(read).not.toHaveBeenCalled();
    expect(capabilities).not.toHaveBeenCalled();
  });

  it("does not infer capture management from a missing target context", () => {
    renderQuery(<CaptureWidget name="alpha" gs={makeServer()} />);
    expect(screen.getByText(/You don't have access to packet capture on this server/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Enable Capture/i })).not.toBeInTheDocument();
  });

  describe("permission gating", () => {
    it("shows access denied card when user lacks captures:manage permission", () => {
      useMeMock.mockReturnValue({
        data: { id: 1, username: "viewer", role: "viewer", permissions: { "*": ["servers:read"] } },
        error: null,
        isLoading: false,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />, ["servers:read"]);

      expect(screen.getByText(/You don't have access to packet capture on this server/i)).toBeInTheDocument();
      expect(screen.getByText(/Viewing, starting and downloading captures requires capture access/i)).toBeInTheDocument();
    });

    it("respects namespace binding", () => {
      // User has captures:manage only in test-ns, not in gameplane-games
      useMeMock.mockReturnValue({
        data: {
          id: 1,
          username: "operator",
          role: "operator",
          permissions: { "test-ns": ["captures:manage"] },
        },
        error: null,
        isLoading: false,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      // The verified gameplane-games target has no capture grant; a grant
      // elsewhere in the central profile cannot authorize this server.
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />, []);

      expect(screen.getByText(/You don't have access to packet capture on this server/i)).toBeInTheDocument();
    });

    it("shows a loading state instead of access denied while identity is unresolved", () => {
      useMeMock.mockReturnValue({
        data: undefined,
        error: null,
        isLoading: true,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText(/Checking access/i)).toBeInTheDocument();
      expect(screen.queryByText(/You don't have access to packet capture on this server/i)).not.toBeInTheDocument();
    });

    it("offers a retry instead of access denied when the identity fetch failed", async () => {
      const refetch = vi.fn();
      useMeMock.mockReturnValue({
        data: undefined,
        error: new APIError(503, "unavailable"),
        isLoading: false,
        refetch,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText("Can't reach the control plane")).toBeInTheDocument();
      expect(screen.getByText(/HTTP 503/)).toBeInTheDocument();
      expect(screen.queryByText(/You don't have access to packet capture on this server/i)).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Start Capture" })).not.toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: "Try again" }));
      expect(refetch).toHaveBeenCalledTimes(1);
    });

    it("allows access when user has namespace-scoped captures:manage permission", () => {
      useMeMock.mockReturnValue({
        data: {
          id: 1,
          username: "operator",
          role: "operator",
          permissions: { "gameplane-games": ["captures:manage"] },
        },
        error: null,
        isLoading: false,
      });
      const gs = makeServer({
        spec: { capture: { enabled: false } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should show the disabled state (not the permission denied state)
      expect(screen.getByText(/Capture is not enabled on this server/i)).toBeInTheDocument();
      expect(screen.queryByText(/You don't have access to packet capture on this server/i)).not.toBeInTheDocument();
    });
  });

  describe("disabled state", () => {
    it("shows the disabled banner when capture is not enabled on the server", () => {
      const gs = makeServer({
        spec: { capture: { enabled: false } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText(/Capture is not enabled on this server/i)).toBeInTheDocument();
      expect(screen.getByText(/Network packet capture is an optional feature/i)).toBeInTheDocument();
    });

    it("enables the Enable Capture button only after checking location support", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: false } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const button = screen.getByRole("button", { name: /Enable Capture/i });
      expect(button).toBeInTheDocument();
      expect(button).toBeDisabled();
      await waitFor(() => expect(button).not.toBeDisabled());
    });

    it("calls enable mutation when Enable Capture is clicked", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: false } },
      });
      // The response is gated on the test, not on a timer. An
      // instantly-resolving handler can settle inside the act() that
      // userEvent.click awaits, so the pending render is already gone when
      // the assertion runs; a fixed delay only narrows that window (a
      // loaded CI worker can still overrun it). Holding the response until
      // the test releases it makes the pending state deterministic, and
      // releasing it afterwards still exercises the success path.
      let releaseEnable!: () => void;
      const enableGate = new Promise<void>((resolve) => {
        releaseEnable = resolve;
      });
      server.use(
        http.post(/servers\/alpha:capture-enable(\?.*)?$/, async ({ request }) => {
          const url = new URL(request.url);
          expect(url.searchParams.get("cluster")).toBe("remote");
          expect(url.searchParams.get("namespace")).toBe("gameplane-games");
          await enableGate;
          return HttpResponse.json({ name: "alpha", status: { capture: { enabled: true } } });
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const button = screen.getByRole("button", { name: /Enable Capture/i });
      await waitFor(() => expect(button).not.toBeDisabled());
      await userEvent.click(button);

      // Button shows the loading state while the gated request is in
      // flight. Re-queried by its (now-changed) accessible name rather than
      // asserted on the captured reference — the label swaps to "Enabling…"
      // while pending, so the original name would no longer find it.
      try {
        await waitFor(() => {
          const pendingBtn = screen.getByRole("button", { name: /Enabling/i });
          expect(pendingBtn).toBeDisabled();
        });
      } finally {
        // Released in `finally`, not just on the happy path: a failed
        // assertion above would otherwise leave the handler parked on this
        // promise forever, leaking a never-settling request past the end of
        // the test. Releasing here (rather than from an onTestFinished
        // hook) keeps the settle inside the test body, while the component
        // and any per-test stubs are still alive.
        releaseEnable();
      }

      // Confirm the mutation settles back out of its pending state — which
      // also runs the mutation's onSuccess.
      await waitFor(() =>
        expect(screen.getByRole("button", { name: /Enable Capture/i })).not.toBeDisabled(),
      );
    });

    it("displays error banner when enable mutation fails", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: false } },
      });
      server.use(
        http.post(/servers\/alpha:capture-enable(\?.*)?$/, () =>
          new HttpResponse("permission denied", { status: 403 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const button = screen.getByRole("button", { name: /Enable Capture/i });
      await waitFor(() => expect(button).not.toBeDisabled());
      await userEvent.click(button);

      await waitFor(() => {
        expect(screen.getByText(/permission denied/i)).toBeInTheDocument();
      });
    });
  });

  describe("enabled state", () => {
    it("renders the caution banner by default", () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText(/Caution: network packet captures contain real player data/i)).toBeInTheDocument();
      expect(screen.getByText(/Player IP addresses and port numbers/i)).toBeInTheDocument();
    });

    it("allows dismissing the caution banner", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const dismissBtn = screen.getByRole("button", { name: /Dismiss/i });
      await userEvent.click(dismissBtn);

      expect(screen.queryByText(/Caution: network packet captures contain real player data/i)).not.toBeInTheDocument();
    });

    it("shows Ready status when no active capture", () => {
      const gs = makeServer({
        spec: { capture: { enabled: true, retentionSeconds: 86400 } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText(/Ready/i)).toBeInTheDocument();
      expect(screen.getByText(/Captures will auto-delete after 24 hours/i)).toBeInTheDocument();
    });

    it("shows empty state when no captures exist", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText(/No captures yet/i)).toBeInTheDocument();
    });

    it("renders Disable Capture and Start Capture buttons when no active capture", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByRole("button", { name: /Disable Capture/i })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: /Start Capture/i })).toBeInTheDocument();
    });

    it("disables the Disable Capture button when disable mutation is pending", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      // Gated on the test rather than on a timer, for the same reason as
      // the enable test above.
      let releaseDisable!: () => void;
      const disableGate = new Promise<void>((resolve) => {
        releaseDisable = resolve;
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () => new Promise(() => {})), // Never resolves
        http.post(/servers\/alpha:capture-disable(\?.*)?$/, async () => {
          await disableGate;
          return HttpResponse.json({ name: "alpha", status: { capture: { enabled: false } } });
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const disableBtn = await screen.findByRole("button", { name: /Disable Capture/i });
      await userEvent.click(disableBtn);

      // Re-query rather than asserting on the captured reference: the
      // button's accessible name/text is static here so the node is never
      // replaced, but waitFor still tolerates a deferred pending commit
      // instead of racing it.
      try {
        await waitFor(() => {
          expect(screen.getByRole("button", { name: /Disable Capture/i })).toBeDisabled();
        });
      } finally {
        // `finally` for the same reason as the enable test above.
        releaseDisable();
      }

      await waitFor(() =>
        expect(screen.getByRole("button", { name: /Disable Capture/i })).not.toBeDisabled(),
      );
    });
  });

  describe("active capture state", () => {
    it("shows Capturing… status when there is an active Running capture", async () => {
      const activeCap = makeCapture({ phase: "Running", captureId: "cap-active", startedAt: new Date(Date.now() - 5000).toISOString() });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText(/Capturing/i)).toBeInTheDocument();
    });

    it("displays active capture details with max duration and size meters", async () => {
      const activeCap = makeCapture({
        phase: "Running",
        captureId: "cap-active",
        maxDurationSeconds: 3600,
        maxSizeBytes: 104857600,
        bytesWritten: 10485760, // 10MB
        packetsWritten: 500,
        startedAt: new Date(Date.now() - 600000).toISOString(),
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText(/Max duration/i)).toBeInTheDocument();
      expect(screen.getByText(/Max size/i)).toBeInTheDocument();
      expect(screen.getByText(/500 packets captured/i)).toBeInTheDocument();
    });

    it("renders Stop Capture button for active captures", async () => {
      const activeCap = makeCapture({
        phase: "Running",
        captureId: "cap-active",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByRole("button", { name: /Stop Capture/i })).toBeInTheDocument();
    });

    it("calls stop mutation when Stop Capture is clicked", async () => {
      const activeCap = makeCapture({
        phase: "Running",
        captureId: "cap-active",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      // Gated on the test rather than on a timer, for the same reason as
      // the enable/disable tests above.
      let releaseStop!: () => void;
      const stopGate = new Promise<void>((resolve) => {
        releaseStop = resolve;
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
        http.post(/servers\/alpha:capture-stop(\?.*)?$/, async ({ request }) => {
          expect(request.headers.get("X-Gameplane-Capture-UID")).toBe(activeCap.uid);
          await stopGate;
          return HttpResponse.json({ ...activeCap, phase: "Completed", completedAt: new Date().toISOString() });
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const stopBtn = await screen.findByRole("button", { name: /Stop Capture/i });
      await userEvent.click(stopBtn);

      try {
        await waitFor(() => {
          expect(screen.getByRole("button", { name: /Stop Capture/i })).toBeDisabled();
        });
      } finally {
        // `finally` for the same reason as the enable test above.
        releaseStop();
      }

      await waitFor(() =>
        expect(screen.getByRole("button", { name: /Stop Capture/i })).not.toBeDisabled(),
      );
    });
  });

  describe("retention settings", () => {
    it("displays default retention hours when retentionSeconds is not set", () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Default is 86400 seconds = 24 hours
      expect(screen.getByText(/Captures will auto-delete after 24 hours/i)).toBeInTheDocument();
    });

    it("displays custom retention hours when retentionSeconds is set", () => {
      const gs = makeServer({
        spec: { capture: { enabled: true, retentionSeconds: 172800 } }, // 2 days
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText(/Captures will auto-delete after 48 hours/i)).toBeInTheDocument();
    });

    it("displays singular hour when retention is 1 hour", () => {
      const gs = makeServer({
        spec: { capture: { enabled: true, retentionSeconds: 3600 } },
      });
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(screen.getByText(/Captures will auto-delete after 1 hour$/i)).toBeInTheDocument();
    });
  });

});
