import { afterEach, describe, expect, it, vi } from "vitest";
import { appURL } from "./appURL";

afterEach(() => {
  vi.unstubAllEnvs();
});

describe("appURL", () => {
  it("is the route itself when the dashboard is served from the root", () => {
    expect(import.meta.env.BASE_URL).toBe("/");
    expect(appURL("/login")).toBe("/login");
  });

  it("keeps the route under the base the demo build is served from", () => {
    vi.stubEnv("BASE_URL", "/demo/");
    expect(appURL("/login")).toBe("/demo/login");
  });
});
