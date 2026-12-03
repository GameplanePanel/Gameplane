// Website demo deep links: the website's 404 page sends /demo/<route> to
// /demo/?route=<route>; restoreRoute puts the route back before the router starts.
import { afterEach, describe, expect, it } from "vitest";
import { restoreRoute } from "./route";

afterEach(() => {
  history.replaceState(null, "", "/");
});

describe("restoreRoute", () => {
  it("restores the route under the base, with its query and hash", () => {
    history.replaceState(null, "", `/demo/?route=${encodeURIComponent("/servers/mc-survival?ns=gameplane-games#top")}`);
    restoreRoute("/demo/");
    expect(location.pathname).toBe("/demo/servers/mc-survival");
    expect(location.search).toBe("?ns=gameplane-games");
    expect(location.hash).toBe("#top");
  });

  it("ignores a missing route and anything that is not an app path", () => {
    for (const url of ["/demo/", "/demo/?route=servers", `/demo/?route=${encodeURIComponent("//evil.example/x")}`]) {
      history.replaceState(null, "", url);
      restoreRoute("/demo/");
      expect(location.pathname + location.search).toBe(url);
    }
  });
});
