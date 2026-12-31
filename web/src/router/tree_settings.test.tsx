// The addresses of User settings and Panel settings in the real route tree:
// /settings opens the first personal page, and the old address of the theme
// sources page leads to its place in Panel settings.
import { afterEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { waitFor } from "@testing-library/react";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { routeTree } from "./tree";

afterEach(() => server.resetHandlers());

describe("settings routes", () => {
  it.each([
    ["/settings", "/settings/theme"],
    ["/settings/theme-sources", "/admin/theme-sources"],
  ])("redirects %s to %s", async (from, to) => {
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser())));
    const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [from] }), defaultPendingMinMs: 0 });
    const view = renderWithQuery(<RouterProvider router={router} />);
    try {
      await waitFor(() => expect(router.state.location.pathname).toBe(to));
    } finally {
      view.unmount();
      view.client.clear();
    }
  });
});
