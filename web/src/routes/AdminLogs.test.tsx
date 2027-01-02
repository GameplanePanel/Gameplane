import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AdminLogsPage, capBuffer } from "./AdminLogs";
import { bindBrowserSession } from "@/lib/browserSession";

// Stream behavior tests use the combined-installation capability; standalone
// capability loading and absence of log requests are covered in Standalone.test.
vi.mock("@/lib/useInstallation", () => ({
  useInstallation: () => ({ data: { standalone: false, localCluster: true }, isPending: false, isError: false }),
}));

const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

// Each call needs a fresh Response: a body stream can only be read once.
function logRes(body: string, pod: string): Response {
  return new Response(body, {
    status: 200,
    headers: {
      "Content-Type": "text/plain; charset=utf-8",
      "X-Gameplane-Pod": pod,
    },
  });
}

// pushableRes returns a Response whose body stays open so a test can feed
// chunks over time — needed to observe behavior between chunks (the
// single-string logRes stream ends before the first assertion runs).
function pushableRes(pod: string): {
  res: Response;
  push: (s: string) => void;
  close: () => void;
} {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const stream = new ReadableStream<Uint8Array>({
    start(c) {
      controller = c;
    },
  });
  const enc = new TextEncoder();
  return {
    res: new Response(stream, {
      status: 200,
      headers: {
        "Content-Type": "text/plain; charset=utf-8",
        "X-Gameplane-Pod": pod,
      },
    }),
    push: (s: string) => controller.enqueue(enc.encode(s)),
    close: () => controller.close(),
  };
}

function calledURLs(): string[] {
  return fetchMock.mock.calls.map((c) => String(c[0]));
}

describe("AdminLogsPage", () => {
  it("renders controls and streams the api log by default", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(logRes("api line one\napi line two\n", "gameplane-api-0")),
    );
    render(<AdminLogsPage />);

    expect(screen.getByRole("tab", { name: /api server/i })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: /operator/i })).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Follow" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /download/i })).toBeInTheDocument();

    expect(await screen.findByText(/api line one/)).toBeInTheDocument();
    expect(screen.getByText("gameplane-api-0")).toBeInTheDocument();

    const url = calledURLs()[0];
    expect(url).toContain("/admin/system-logs/api?");
    expect(url).toContain("tailLines=500");
    expect(url).toContain("follow=false");
  });

  it("switching component starts a new stream", async () => {
    fetchMock.mockImplementation((input: RequestInfo | URL) =>
      Promise.resolve(
        String(input).includes("/operator")
          ? logRes("operator says hi\n", "gameplane-operator-0")
          : logRes("api says hi\n", "gameplane-api-0"),
      ),
    );
    render(<AdminLogsPage />);
    await screen.findByText(/api says hi/);

    fireEvent.click(screen.getByText("Operator"));

    expect(await screen.findByText(/operator says hi/)).toBeInTheDocument();
    expect(screen.getByText("gameplane-operator-0")).toBeInTheDocument();
    expect(calledURLs().some((u) => u.includes("/admin/system-logs/operator?"))).toBe(true);
    // The old scrollback is cleared on switch.
    expect(screen.queryByText(/api says hi/)).toBeNull();
  });

  it("ignores a final chunk from a reader that outlives a source switch", async () => {
    const prior = pushableRes("api-pod");
    fetchMock.mockResolvedValueOnce(prior.res).mockResolvedValueOnce(logRes("now operator\n", "operator-pod"));
    render(<AdminLogsPage />);
    await screen.findByText("api-pod");
    fireEvent.click(screen.getByText("Operator"));
    await screen.findByText("now operator");
    await act(async () => {
      prior.push("obsolete data\n");
      prior.close();
    });
    expect(screen.queryByText(/obsolete/)).toBeNull();
    expect(screen.getByText("operator-pod")).toBeInTheDocument();
  });

  it("drops a log chunk and scrubs earlier output when a new login rebinds the tab", async () => {
    const prior = pushableRes("old-pod");
    fetchMock.mockResolvedValueOnce(prior.res);
    bindBrowserSession();
    try {
      render(<AdminLogsPage />);
      await screen.findByText("old-pod");
      await act(async () => prior.push("before login\n"));
      await screen.findByText("before login");
      document.cookie = "gameplane_csrf=next; Path=/";
      bindBrowserSession();
      await act(async () => prior.push("private old output\n"));
      await waitFor(() => expect(screen.queryByText("old-pod")).toBeNull());
      expect(screen.queryByText(/before login|private old output/)).toBeNull();
      expect(fetchMock).toHaveBeenCalledTimes(1);
    } finally {
      document.cookie = "gameplane_csrf=; Max-Age=0; Path=/";
      bindBrowserSession();
    }
  });

  it("renders non-object JSON log lines as text", async () => {
    fetchMock.mockResolvedValueOnce(logRes("null\n[1,2]\n", "api-pod"));
    render(<AdminLogsPage />);
    await screen.findByText("null");
    expect(screen.getByText("[1,2]")).toBeInTheDocument();
  });

  it.each([401, 403, 404, 409])("withdraws the current pod, output and download on %d", async status => {
    const live = pushableRes("private-pod");
    fetchMock.mockResolvedValueOnce(live.res).mockResolvedValueOnce(new Response("withdrawn", { status }));
    render(<AdminLogsPage />);
    live.push("before refusal\n");
    await screen.findByText("before refusal");
    const download = screen.getByRole("button", { name: /download/i });
    fireEvent.click(download);
    await waitFor(() => expect(download).toBeDisabled());
    expect(screen.queryByText("private-pod")).not.toBeInTheDocument();
    expect(screen.queryByText("before refusal")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls[0][1].signal.aborted).toBe(true);
    await act(async () => {
      live.push("after refusal\n");
      live.close();
    });
    expect(screen.queryByText(/after refusal/)).toBeNull();
  });

  it("does not download a late response from a previous source", async () => {
    const delayed = pushableRes("api-pod");
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
    try {
      fetchMock.mockResolvedValueOnce(logRes("api output\n", "api-pod"))
        .mockResolvedValueOnce(delayed.res)
        .mockResolvedValueOnce(logRes("operator output\n", "operator-pod"));
      render(<AdminLogsPage />);
      await screen.findByText("api output");
      fireEvent.click(screen.getByRole("button", { name: /download/i }));
      await waitFor(() => expect(delayed.res.bodyUsed).toBe(true));
      fireEvent.click(screen.getByText("Operator"));
      await screen.findByText("operator output");
      await act(async () => {
        delayed.push("old output\n");
        delayed.close();
      });
      expect(fetchMock.mock.calls[1][1].signal.aborted).toBe(true);
      expect(click).not.toHaveBeenCalled();
    } finally {
      click.mockRestore();
    }
  });

  it("changing tail refetches with the new tailLines", async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(() =>
      Promise.resolve(logRes("some output\n", "gameplane-api-0")),
    );
    render(<AdminLogsPage />);
    await screen.findByText(/some output/);

    // Find and click the Select trigger (initially showing "500 lines")
    await user.click(screen.getByRole("button", { name: /tail lines/i }));

    // Find and click the 1000 lines option
    await user.click(await screen.findByRole("option", { name: "1000 lines" }));

    await waitFor(() =>
      expect(calledURLs().some((u) => u.includes("tailLines=1000"))).toBe(true),
    );
  });

  it("toggling follow reconnects with follow=true", async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(() =>
      Promise.resolve(logRes("streamed line\n", "gameplane-api-0")),
    );
    render(<AdminLogsPage />);
    await screen.findByText(/streamed line/);

    await user.click(screen.getByRole("switch", { name: "Follow" }));

    await waitFor(() =>
      expect(calledURLs().some((u) => u.includes("follow=true"))).toBe(true),
    );
  });

  it("shows an error when the stream fails", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(new Response("no pods found", { status: 404 })),
    );
    render(<AdminLogsPage />);
    expect(await screen.findByText(/404: no pods found/)).toBeInTheDocument();
    expect(screen.getByText("No output.")).toBeInTheDocument();
  });

  it("downloads the current tail as a .log file", async () => {
    const createURL = vi.fn(() => "blob:test");
    const revokeURL = vi.fn();
    Object.defineProperty(URL, "createObjectURL", {
      configurable: true, writable: true, value: createURL,
    });
    Object.defineProperty(URL, "revokeObjectURL", {
      configurable: true, writable: true, value: revokeURL,
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => undefined);

    fetchMock.mockImplementation(() =>
      Promise.resolve(logRes("dump line\n", "gameplane-api-0")),
    );
    render(<AdminLogsPage />);
    await screen.findByText(/dump line/);

    fireEvent.click(screen.getByRole("button", { name: /download/i }));

    await waitFor(() => expect(createURL).toHaveBeenCalledOnce());
    expect(clickSpy).toHaveBeenCalledOnce();
    expect(revokeURL).toHaveBeenCalledWith("blob:test");
    // The download re-fetches without follow, pinned to the streamed pod.
    const url = calledURLs()[fetchMock.mock.calls.length - 1];
    expect(url).toContain("follow=false");
    expect(url).toContain("pod=gameplane-api-0");
    clickSpy.mockRestore();
  });

  it("shows an error when the download fetch fails", async () => {
    fetchMock
      .mockImplementationOnce(() =>
        Promise.resolve(logRes("ok line\n", "gameplane-api-0")),
      )
      .mockImplementationOnce(() => Promise.reject(new Error("network down")));
    render(<AdminLogsPage />);
    await screen.findByText(/ok line/);

    fireEvent.click(screen.getByRole("button", { name: /download/i }));

    expect(await screen.findByText("network down")).toBeInTheDocument();
    expect(screen.getByText("ok line")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /download/i })).toBeEnabled();
  });

  it("parses the timestamp from slog's `time` key", async () => {
    const line = JSON.stringify({
      time: "2026-09-26T00:00:00Z",
      level: "INFO",
      msg: "api started",
    });
    fetchMock.mockImplementation(() =>
      Promise.resolve(logRes(`${line}\n`, "gameplane-api-0")),
    );
    render(<AdminLogsPage />);

    expect(await screen.findByText(/api started/)).toBeInTheDocument();
    expect(screen.getByText("2026-09-26T00:00:00Z")).toBeInTheDocument();
    // The timestamp is not also rendered among the trailing structured fields.
    expect(screen.queryByText(/time=/)).toBeNull();
  });

  it("replaces the replayed tail on a follow reconnect instead of repeating it", async () => {
    const user = userEvent.setup();
    const first = pushableRes("gameplane-api-0");
    const second = pushableRes("gameplane-api-0");
    fetchMock.mockResolvedValueOnce(logRes("old line\n", "gameplane-api-0"))
      .mockResolvedValueOnce(first.res)
      .mockResolvedValueOnce(second.res);
    render(<AdminLogsPage />);
    await screen.findByText("old line");

    await user.click(screen.getByRole("switch", { name: "Follow" }));
    await act(async () => {
      first.push("old line\n");
      first.close();
    });
    // The reconnect replays the tail from the server, so "old line" must not be appended a second time.
    await act(async () => {
      second.push("old line\nnew line\n");
    });
    expect(await screen.findByText("new line", undefined, { timeout: 5000 })).toBeInTheDocument();
    expect(screen.getAllByText("old line")).toHaveLength(1);
  });

  it("reads the Kubernetes timestamp prefix ahead of a structured log line", async () => {
    const line = '2026-01-01T00:00:00.000000000Z {"level":"ERROR","msg":"boom"}';
    fetchMock.mockImplementation(() => Promise.resolve(logRes(`${line}\n`, "gameplane-api-0")));
    render(<AdminLogsPage />);

    expect(await screen.findByText("boom")).toHaveClass("text-[var(--danger)]");
    expect(screen.getByText("2026-01-01T00:00:00.000000000Z")).toBeInTheDocument();
  });

  it("stops auto-scrolling when the user scrolls up and resumes at the bottom", async () => {
    const stream = pushableRes("gameplane-api-0");
    fetchMock.mockImplementation(() => Promise.resolve(stream.res));
    render(<AdminLogsPage />);

    stream.push("first chunk\n");
    await screen.findByText(/first chunk/);
    const scroller = screen.getByTestId("log-scroller") as HTMLDivElement;

    // Give the panel scrollable geometry (jsdom does no layout) and a
    // plain-value scrollTop so the component's writes are observable.
    Object.defineProperty(scroller, "scrollHeight", { configurable: true, value: 1000 });
    Object.defineProperty(scroller, "clientHeight", { configurable: true, value: 100 });
    Object.defineProperty(scroller, "scrollTop", {
      configurable: true, writable: true, value: 0,
    });

    // Scroll far above the bottom: auto-scroll disengages, so new output
    // must not move the viewport.
    scroller.scrollTop = 100;
    fireEvent.scroll(scroller);
    stream.push("second chunk\n");
    await screen.findByText(/second chunk/);
    expect(scroller.scrollTop).toBe(100);

    // Return to the bottom: auto-scroll re-engages and pins to the end.
    scroller.scrollTop = 900;
    fireEvent.scroll(scroller);
    stream.push("third chunk\n");
    await screen.findByText(/third chunk/);
    expect(scroller.scrollTop).toBe(1000);

    stream.close();
  });
});

describe("capBuffer", () => {
  it("returns strings under the cap unchanged", () => {
    expect(capBuffer("abc", 10)).toBe("abc");
  });

  it("trims the head to the cap at a line boundary", () => {
    expect(capBuffer("aaa\nbbb\nccc", 8)).toBe("bbb\nccc");
  });

  it("falls back to a plain cut when no newline is in range", () => {
    expect(capBuffer("abcdefghij", 4)).toBe("ghij");
  });
});
