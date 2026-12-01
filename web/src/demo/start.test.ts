// Website demo bootstrap: registers the mock service worker under the base
// the demo is served from.
import { afterEach, describe, expect, it, vi } from "vitest";

const start = vi.fn(() => Promise.resolve(undefined));
const setupWorker = vi.fn(() => ({ start }));
vi.mock("msw/browser", () => ({ setupWorker }));

afterEach(() => {
  vi.unstubAllEnvs();
});

describe("startDemo", () => {
  it("starts the worker from the app's base path with the demo handlers", async () => {
    vi.stubEnv("BASE_URL", "/demo/");
    const { startDemo } = await import("./start");
    const { buildDemoHandlers } = await import("./handlers");
    await startDemo();
    expect(setupWorker).toHaveBeenCalledOnce();
    expect(setupWorker.mock.calls[0]).toHaveLength(buildDemoHandlers("/demo/").length);
    expect(start).toHaveBeenCalledWith({
      quiet: true,
      onUnhandledFrame: "bypass",
      serviceWorker: { url: "/demo/mockServiceWorker.js", options: { scope: "/demo/" } },
    });
  });
});
