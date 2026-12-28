import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, renderHook, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import type { ReactNode } from "react";
import { server } from "@/test/server";
import { api, APIError } from "@/lib/api";
import { useMe } from "@/lib/auth";
import { bindBrowserSession, takeSignInTurn } from "@/lib/browserSession";
import { SignInRefusedError, signInWithJWT } from "@/lib/jwtSignIn";
import { IdentityUnavailable } from "@/components/RequireRole";
import { signOut } from "@/lib/signOut";

const user = { id: 1, username: "ann", displayName: "Ann", email: "ann@example.com", role: "admin" };
const unauthorized = (offer: boolean) =>
  new HttpResponse("unauthenticated", { status: 401, headers: offer ? { "X-Gameplane-Sign-In": "jwt" } : {} });

const originalLocation = window.location;
let client: QueryClient;
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={client}>{children}</QueryClientProvider>
);

/** Serves /users/me and /clusters once signed in, and counts sign-ins. */
function panel({ offer = true, signIn = 204 } = {}) {
  const state = { signedIn: false, signIns: 0 };
  server.use(
    http.get("/users/me", () => (state.signedIn ? HttpResponse.json(user) : unauthorized(offer))),
    http.get("/clusters", () => (state.signedIn ? HttpResponse.json({ items: [] }) : unauthorized(offer))),
    http.post("/auth/jwt", () => {
      state.signIns += 1;
      if (signIn !== 204) return new HttpResponse("no", { status: signIn });
      state.signedIn = true;
      document.cookie = `gameplane_csrf=token-${state.signIns}; path=/`;
      return new HttpResponse(null, { status: 204 });
    }),
  );
  return state;
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  bindBrowserSession();
  Object.defineProperty(window, "location", {
    configurable: true, writable: true,
    value: { ...originalLocation, href: originalLocation.href, assign: vi.fn(), replace: vi.fn(), reload: vi.fn() },
  });
});

afterEach(() => {
  client.clear();
  Object.defineProperty(window, "location", { configurable: true, writable: true, value: originalLocation });
  document.cookie = "gameplane_csrf=; path=/; max-age=0";
  bindBrowserSession();
});

describe("JWT sign-in", () => {
  it("signs in without leaving the page, and reloads what was refused meanwhile", async () => {
    const state = panel();
    const { result } = renderHook(
      () => ({ me: useMe(), clusters: useQuery({ queryKey: ["clusters"], queryFn: () => api("/clusters") }) }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.me.data).toEqual(user));
    await waitFor(() => expect(result.current.clusters.data).toEqual({ items: [] }));
    expect(state.signIns).toBe(1);
    expect(window.location.assign).not.toHaveBeenCalled();
    expect(window.location.replace).not.toHaveBeenCalled();
    expect(window.location.reload).not.toHaveBeenCalled();
  });

  it("does not try when the API made no offer", async () => {
    const state = panel({ offer: false });
    const { result } = renderHook(() => useMe(), { wrapper });
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(state.signIns).toBe(0);
  });

  it.each([401, 403])("reports a %i from the sign-in itself", async (status) => {
    panel({ signIn: status });
    const { result } = renderHook(() => useMe(), { wrapper });
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect((result.current.error as APIError).status).toBe(status);
  });

  it("finishes before a sign-in that the person starts meanwhile", async () => {
    const order: string[] = [];
    let respond = () => {};
    server.use(http.post("/auth/jwt", async () => {
      order.push("jwt starts");
      await new Promise<void>((resolve) => { respond = resolve; });
      order.push("jwt ends");
      return new HttpResponse(null, { status: 204 });
    }));
    const background = signInWithJWT();
    await waitFor(() => expect(order).toEqual(["jwt starts"]));
    const password = takeSignInTurn(() => { order.push("password"); return Promise.resolve(); });
    respond();
    await Promise.all([background, password]);
    expect(order).toEqual(["jwt starts", "jwt ends", "password"]);
  });

  it("does not sign in once the page has given up on it", async () => {
    const state = panel();
    const controller = new AbortController();
    let finish = () => {};
    const response = new Promise<void>((resolve) => { finish = resolve; });
    const password = takeSignInTurn(() => response);
    const background = signInWithJWT(controller.signal);
    controller.abort();
    finish();
    await password;
    await expect(background).rejects.toThrow();
    expect(state.signIns).toBe(0);
  });

  it("tells someone without a role that access is denied", () => {
    render(<IdentityUnavailable error={new SignInRefusedError(403, "login not permitted")} onRetry={vi.fn()} />);
    expect(screen.getByText("Access denied")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("keeps its page when another tab signs in while it loads", async () => {
    server.use(http.get("/users/me", () => {
      document.cookie = "gameplane_csrf=other-tab; path=/";
      return unauthorized(true);
    }));
    renderHook(() => useMe(), { wrapper });
    await waitFor(() => expect(window.location.reload).toHaveBeenCalled());
    expect(window.location.replace).not.toHaveBeenCalled();
  });

  it("starts the page over when the session ended while it was open", async () => {
    const state = panel();
    client.setQueryData(["me"], { ...user, id: 2 });
    renderHook(() => useMe(), { wrapper });
    await waitFor(() => expect(window.location.reload).toHaveBeenCalled());
    expect(state.signIns).toBe(1);
  });
});

describe("signOut", () => {
  it("finishes at the proxy's logout page when the API names one", async () => {
    server.use(http.post("/auth/logout", () => HttpResponse.json({ redirect: "/proxy/logout" })));
    await signOut();
    expect(window.location.assign).toHaveBeenCalledWith("/proxy/logout");
  });

  it.each([204, 503])("goes to the login page after a %i", async (status) => {
    server.use(http.post("/auth/logout", () => new HttpResponse(null, { status })));
    await signOut();
    expect(window.location.assign).toHaveBeenCalledWith("/login");
  });
});
