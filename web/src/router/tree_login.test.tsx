// The /login route of the real route tree: signing out lands on
// /login?signed-out, which has to reach LoginPage in every written form.
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { screen } from "@testing-library/react";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { routeTree } from "./tree";

const redirect = vi.hoisted(() => vi.fn());
vi.mock("@/lib/ssoRedirect", () => ({ autoRedirectToSSO: redirect }));

function mount(path: string) {
  server.use(
    http.get("/auth/providers", () =>
      HttpResponse.json({ providers: [{ name: "corp", kind: "oidc", label: "Acme SSO" }], autoRedirect: true }),
    ),
  );
  const history = createMemoryHistory({ initialEntries: [path] });
  const router = createRouter({ routeTree, history, defaultPendingMinMs: 0 });
  return renderWithQuery(<RouterProvider router={router} />);
}

afterEach(() => {
  server.resetHandlers();
  redirect.mockReset();
});

describe("/login route", () => {
  it("lets a plain /login redirect to the provider", async () => {
    mount("/login");
    await screen.findByRole("button", { name: /Continue with Acme SSO/i });
    expect(redirect).toHaveBeenCalled();
  });

  it.each(["/login?signed-out", "/login?signed-out=", "/login?signed-out=1", "/login?signed-out=true"])(
    "never redirects from %s",
    async (path) => {
      mount(path);
      await screen.findByRole("button", { name: /Continue with Acme SSO/i });
      expect(redirect).not.toHaveBeenCalled();
    },
  );
});
