import { StrictMode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, fireEvent, waitFor } from "@testing-library/react";
import { useNavigate } from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { makeClient, renderWithQuery } from "@/test/render";
import { resetSSORedirectForTests } from "@/lib/ssoRedirect";
import { LoginPage } from "./Login";

vi.mock("@tanstack/react-router", async () => {
  const actual = await vi.importActual("@tanstack/react-router");
  return {
    ...actual,
    useNavigate: vi.fn(),
    useSearch: () => search,
  };
});

const fetchMock = vi.fn();
const assignMock = vi.fn();
const replaceMock = vi.fn();
const navigateMock = vi.fn().mockResolvedValue(undefined);

// The login page fetches /auth/providers on mount; route fetches by URL
// so a single mock serves both the providers probe and the login POST.
let providers: Array<{ name?: string; kind: string; label: string }>;
let autoRedirect: boolean | undefined;
let loginResponse: () => Response;
let search: { "signed-out"?: true } = {};

function router(url: RequestInfo | URL): Promise<Response> {
  const u = String(url);
  if (u.includes("/auth/providers")) {
    return Promise.resolve(new Response(JSON.stringify({ providers, autoRedirect }), { status: 200 }));
  }
  if (u.includes("/auth/login")) {
    return Promise.resolve(loginResponse());
  }
  if (u.includes("/auth/accept-invitation")) {
    return Promise.resolve(new Response(null, { status: 204 }));
  }
  return Promise.resolve(new Response("{}", { status: 200 }));
}

beforeEach(() => {
  resetSSORedirectForTests();
  search = {};
  autoRedirect = undefined;
  providers = [{ kind: "local", label: "Local account" }];
  loginResponse = () =>
    new Response(
      JSON.stringify({
        user: { id: 1, username: "admin", displayName: "Admin", role: "admin", permissions: {} },
        csrf: "token123",
      }),
      { status: 200 },
    );
  fetchMock.mockImplementation(router);
  vi.stubGlobal("fetch", fetchMock);
  // Record hard navigations while keeping URL fields backed by browser history.
  const documentLocation = document.location;
  vi.stubGlobal("location", {
    assign: assignMock,
    replace: replaceMock,
    get hash() { return documentLocation.hash; },
    get pathname() { return documentLocation.pathname; },
    get search() { return documentLocation.search; },
  });
  vi.mocked(useNavigate).mockReturnValue(navigateMock);
  navigateMock.mockResolvedValue(undefined);
});
afterEach(() => {
  fetchMock.mockReset();
  assignMock.mockReset();
  replaceMock.mockReset();
  navigateMock.mockReset();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

async function renderWithLoginMethods() {
  providers.push({ name: "corp", kind: "oidc", label: "Acme SSO" });
  const result = renderWithQuery(<LoginPage />);
  await screen.findByRole("button", { name: /Continue with Acme SSO/i });
  return result;
}

describe("LoginPage", () => {
  it("submits credentials, seeds cache, and navigates to / on success", async () => {
    // The default test client's gcTime is 0, so a ["me"] entry with no
    // observers (nothing in LoginPage subscribes to it) gets garbage
    // collected on the next timer tick waitFor pumps. Use a client with
    // gcTime: Infinity so the entry survives long enough to assert on.
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: Infinity } },
    });
    client.setQueryData(["access","review"], {items:[{subjectId:51}]});
    client.setQueryData(["servers","west"], [{name:"hidden-server"}]);
    renderWithQuery(<LoginPage />, { client });
    fireEvent.change(await screen.findByLabelText(/email or username/i), { target: { value: "admin" } });
    // The show/hide toggle also carries "password" in its aria-label, so
    // scope the query to the input element.
    fireEvent.change(screen.getByLabelText(/password/i, { selector: "input" }), {
      target: { value: "hunter2" },
    });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    await waitFor(() => expect(navigateMock).toHaveBeenCalledWith({ to: "/" }));
    // Verify no hard reload triggered
    expect(assignMock).not.toHaveBeenCalled();
    expect(client.getQueryData(["access","review"])).toBeUndefined();
    expect(client.getQueryData(["servers","west"])).toBeUndefined();
    expect(client.getQueryData(["me"])).toEqual({
      id: 1,
      username: "admin",
      displayName: "Admin",
      role: "admin",
      permissions: {},
    });
    const login = fetchMock.mock.calls.find((c) => String(c[0]).includes("/auth/login"));
    expect(login).toBeTruthy();
    const init = login![1] as RequestInit;
    expect(init.method).toBe("POST");
    expect(init.body).toBe(JSON.stringify({ username: "admin", password: "hunter2" }));
  });

  it("shows an error message on 401", async () => {
    loginResponse = () => new Response("nope", { status: 401 });
    renderWithQuery(<LoginPage />);
    fireEvent.change(await screen.findByLabelText(/email or username/i), { target: { value: "x" } });
    fireEvent.change(screen.getByLabelText(/password/i, { selector: "input" }), {
      target: { value: "y" },
    });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Invalid credentials");
    expect(assignMock).not.toHaveBeenCalled();
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it("reveals a reset hint when Forgot is clicked", async () => {
    await renderWithLoginMethods();
    expect(screen.queryByText(/contact your administrator/i)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Forgot?" }));
    expect(screen.getByText(/contact your administrator to reset/i)).toBeInTheDocument();
  });

  it("uses the invitation fragment for password setup and immediately clears it from the URL", async () => {
    const originalURL = document.location.href;
    const originalState = window.history.state;
    const state = { retained: true };
    window.history.replaceState(state, "", "/login?source=email#invite=opaque%2Btoken");
    try {
      renderWithQuery(<LoginPage />);
      expect(screen.getByRole("heading", { name: "Set up your Gameplane account" })).toBeVisible();
      expect(screen.queryByLabelText(/email or username/i)).not.toBeInTheDocument();
      expect(document.location.pathname + document.location.search + document.location.hash).toBe("/login?source=email");
      expect(window.history.state).toEqual(state);

      const password = "member-test-password";
      fireEvent.change(screen.getByLabelText("New password"), { target: { value: password } });
      fireEvent.click(screen.getByRole("button", { name: "Set password" }));
      expect(await screen.findByRole("status")).toHaveTextContent("Your password is ready");
      expect(fetchMock).toHaveBeenCalledWith("/auth/accept-invitation", expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ token: "opaque+token", password }),
      }));
      expect(navigateMock).not.toHaveBeenCalled();

      fireEvent.click(screen.getByRole("button", { name: "Go to sign in" }));
      expect(screen.getByRole("heading", { name: "Sign in" })).toBeVisible();
      expect(document.location.hash).toBe("");
    } finally {
      window.history.replaceState(originalState, "", originalURL);
    }
  });

  it("shows the OIDC button only when configured, using its label", async () => {
    providers = [
      { kind: "local", label: "Local account" },
      { kind: "oidc", label: "Acme SSO" },
    ];
    renderWithQuery(<LoginPage />);
    const btn = await screen.findByRole("button", { name: /Continue with Acme SSO/i });
    fireEvent.click(btn);
    expect(assignMock).toHaveBeenCalledWith("/auth/oidc/start");
  });

  it("hides the OIDC button when only local auth is enabled", async () => {
    renderWithQuery(<LoginPage />);
    await screen.findByRole("button", { name: /sign in/i });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /Continue with/i })).not.toBeInTheDocument(),
    );
  });

  it("renders one button per SSO provider, routed by name", async () => {
    providers = [
      { name: "local", kind: "local", label: "Local account" },
      { name: "corp", kind: "oidc", label: "Acme SSO" },
      { name: "helm", kind: "oidc", label: "Helm SSO" },
    ];
    renderWithQuery(<LoginPage />);
    const corp = await screen.findByRole("button", { name: /Continue with Acme SSO/i });
    fireEvent.click(corp);
    expect(assignMock).toHaveBeenCalledWith("/auth/oidc/corp/start");
    // The Helm-flag provider keeps the legacy start path — its cookies
    // and IdP-registered callback live there.
    fireEvent.click(screen.getByRole("button", { name: /Continue with Helm SSO/i }));
    expect(assignMock).toHaveBeenCalledWith("/auth/oidc/start");
  });

  it("hides the password form when local login is disabled", async () => {
    providers = [{ name: "corp", kind: "oidc", label: "Acme SSO" }];
    renderWithQuery(<LoginPage />);
    await screen.findByRole("button", { name: /Continue with Acme SSO/i });
    expect(screen.queryByLabelText(/email or username/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /sign in/i })).not.toBeInTheDocument();
  });

  it("renders the full SSO-only card (brand, heading, provider button, caption, right panel) with no username field", async () => {
    providers = [{ name: "corp", kind: "oidc", label: "Acme SSO" }];
    renderWithQuery(<LoginPage />);

    // Brand + heading render regardless of provider mix.
    expect(await screen.findByText("gameplane")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /sign in/i })).toBeInTheDocument();

    expect(screen.getByRole("button", { name: /Continue with Acme SSO/i })).toBeInTheDocument();

    // No local-login form in this state.
    expect(screen.queryByLabelText(/email or username/i)).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/^password$/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^sign in/i })).not.toBeInTheDocument();

    // Footer caption and marketing right panel still render.
    expect(screen.getByText("AGPL-3.0 licensed")).toBeInTheDocument();
    expect(screen.getByText(/Kubernetes-native/)).toBeInTheDocument();
  });

  it("keeps the password form when the providers fetch fails", async () => {
    fetchMock.mockImplementation((url: RequestInfo | URL) => {
      if (String(url).includes("/auth/providers")) {
        return Promise.reject(new Error("network down"));
      }
      return router(url);
    });
    renderWithQuery(<LoginPage />);
    expect(await screen.findByRole("button", { name: /sign in/i })).toBeInTheDocument();
  });

  it("reveals the typed password when the eye toggle is clicked", async () => {
    await renderWithLoginMethods();
    const pw = screen.getByLabelText(/password/i, { selector: "input" }) as HTMLInputElement;
    fireEvent.change(pw, { target: { value: "hunter2" } });
    expect(pw.type).toBe("password");
    fireEvent.click(screen.getByRole("button", { name: "Show password" }));
    expect(pw.type).toBe("text");
    fireEvent.click(screen.getByRole("button", { name: "Hide password" }));
    expect(pw.type).toBe("password");
  });

  it("renders no version string on the pre-auth page", async () => {
    const { container } = await renderWithLoginMethods();
    expect(container.textContent).not.toMatch(/v\d+\.\d+\.\d+/);
    expect(container.textContent).not.toMatch(/alpha/i);
  });

  it("displays the correct marketing copy on the right panel", async () => {
    const { container } = await renderWithLoginMethods();
    // Verify new marketing copy is present
    expect(container.textContent).toContain("Deploy any game. Minecraft, Valheim, Factorio, Palworld, ARK, CS2, Terraria, and more.");
    expect(container.textContent).toContain("Scale from single-node k3s to multi-node bare metal or cloud.");
    expect(container.textContent).toContain("Backups, auto-restart, rolling upgrades, RBAC. Production-grade defaults.");
    expect(container.textContent).toContain("kubectl get gameservers");
  });
});

describe("LoginPage automatic SSO redirect", () => {
  const local = { name: "local", kind: "local", label: "Local account" };
  const corp = { name: "corp", kind: "oidc", label: "Acme SSO" };
  const helm = { name: "helm", kind: "oidc", label: "Helm SSO" };

  beforeEach(() => {
    providers = [corp];
    autoRedirect = true;
  });

  it("goes to the only SSO provider without showing the login page", async () => {
    const { container } = renderWithQuery(<LoginPage />);
    expect(container).toHaveTextContent(/^$/);
    await waitFor(() => expect(replaceMock).toHaveBeenCalledWith("/auth/oidc/corp/start"));
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
    expect(container).toHaveTextContent(/^$/);
    expect(assignMock).not.toHaveBeenCalled();
  });

  it("shows the provider's button when the redirect hasn't left after two seconds", async () => {
    renderWithQuery(<LoginPage />);
    await waitFor(() => expect(replaceMock).toHaveBeenCalledTimes(1));
    expect(await screen.findByRole("button", { name: /Continue with Acme SSO/i }, { timeout: 3000 })).toBeEnabled();
    expect(replaceMock).toHaveBeenCalledTimes(1);
  });

  it("shows the password form when the login methods take over two seconds to load", async () => {
    fetchMock.mockImplementation((url: RequestInfo | URL) =>
      String(url).includes("/auth/providers") ? new Promise<Response>(() => {}) : router(url),
    );
    renderWithQuery(<LoginPage />);
    expect(screen.queryByLabelText(/email or username/i)).not.toBeInTheDocument();
    expect(await screen.findByLabelText(/email or username/i, {}, { timeout: 3000 })).toBeEnabled();
  });

  it("uses the legacy start path for the Helm provider", async () => {
    providers = [helm];
    renderWithQuery(<LoginPage />);
    await waitFor(() => expect(replaceMock).toHaveBeenCalledWith("/auth/oidc/start"));
  });

  it("redirects once when StrictMode runs the effect twice", async () => {
    // React only runs the effects twice when StrictMode is the outermost element.
    render(
      <StrictMode>
        <QueryClientProvider client={makeClient()}>
          <LoginPage />
        </QueryClientProvider>
      </StrictMode>,
    );
    await waitFor(() => expect(replaceMock).toHaveBeenCalled());
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
    expect(fetchMock.mock.calls.filter((c) => String(c[0]).includes("/auth/providers"))).toHaveLength(2);
    expect(replaceMock).toHaveBeenCalledTimes(1);
  });

  it("does not redirect again when the page mounts a second time in one page load", async () => {
    const first = renderWithQuery(<LoginPage />);
    await waitFor(() => expect(replaceMock).toHaveBeenCalledTimes(1));
    first.unmount();
    renderWithQuery(<LoginPage />);
    await screen.findByRole("button", { name: /Continue with Acme SSO/i });
    expect(replaceMock).toHaveBeenCalledTimes(1);
  });

  it.each([
    { name: "the install opted out", setup: () => { autoRedirect = false; } },
    { name: "an older API omits the field", setup: () => { autoRedirect = undefined; } },
    { name: "the user just signed out", setup: () => { search = { "signed-out": true }; } },
    { name: "two SSO providers are enabled", setup: () => { providers = [corp, helm]; } },
    { name: "local accounts are enabled too", setup: () => { providers = [local, corp]; } },
    { name: "it is the demo build", setup: () => { vi.stubEnv("VITE_DEMO", "true"); } },
  ])("stays on the page when $name", async ({ setup }) => {
    setup();
    renderWithQuery(<LoginPage />);
    expect(await screen.findByRole("button", { name: /Continue with Acme SSO/i })).toBeInTheDocument();
    expect(replaceMock).not.toHaveBeenCalled();
    expect(assignMock).not.toHaveBeenCalled();
  });

  it("lets an invited person set a password before redirecting", async () => {
    const originalURL = document.location.href;
    window.history.replaceState({}, "", "/login#invite=opaque-token");
    try {
      renderWithQuery(<LoginPage />);

      expect(await screen.findByRole("heading", { name: "Set up your Gameplane account" })).toBeInTheDocument();
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
      expect(replaceMock).not.toHaveBeenCalled();
    } finally {
      window.history.replaceState({}, "", originalURL);
    }
  });

  it("stays on the page when local accounts are the only method", async () => {
    providers = [local];
    renderWithQuery(<LoginPage />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(await screen.findByRole("button", { name: /sign in/i })).toBeInTheDocument();
    expect(replaceMock).not.toHaveBeenCalled();
  });

  it("stays on the page when the providers fetch fails", async () => {
    fetchMock.mockImplementation((url: RequestInfo | URL) =>
      String(url).includes("/auth/providers") ? Promise.reject(new Error("network down")) : router(url),
    );
    renderWithQuery(<LoginPage />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(await screen.findByRole("button", { name: /sign in/i })).toBeInTheDocument();
    expect(replaceMock).not.toHaveBeenCalled();
  });
});
