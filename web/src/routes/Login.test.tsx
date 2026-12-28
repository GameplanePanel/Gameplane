import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, fireEvent, waitFor } from "@testing-library/react";
import { useNavigate } from "@tanstack/react-router";
import { QueryClient } from "@tanstack/react-query";
import { renderWithQuery } from "@/test/render";
import { LoginPage } from "./Login";

vi.mock("@tanstack/react-router", async () => {
  const actual = await vi.importActual("@tanstack/react-router");
  return {
    ...actual,
    useNavigate: vi.fn(),
  };
});

const fetchMock = vi.fn();
const assignMock = vi.fn();
const navigateMock = vi.fn().mockResolvedValue(undefined);

// The login page fetches /auth/providers on mount; route fetches by URL
// so a single mock serves both the providers probe and the login POST.
let providers: Array<{ name?: string; kind: string; label: string }>;
let loginResponse: () => Response;

function router(url: RequestInfo | URL): Promise<Response> {
  const u = String(url);
  if (u.includes("/auth/providers")) {
    return Promise.resolve(new Response(JSON.stringify({ providers }), { status: 200 }));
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
  navigateMock.mockReset();
  vi.unstubAllGlobals();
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
    fireEvent.change(screen.getByLabelText(/email or username/i), { target: { value: "admin" } });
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
    fireEvent.change(screen.getByLabelText(/email or username/i), { target: { value: "x" } });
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

  it("offers only the proxy's sign-in when JWT is the only method", async () => {
    providers = [{ name: "jwt", kind: "jwt", label: "Company sign-in" }];
    renderWithQuery(<LoginPage />);
    fireEvent.click(await screen.findByRole("button", { name: /Continue with Company sign-in/i }));
    expect(assignMock).toHaveBeenCalledWith("/");
    expect(screen.queryByLabelText(/^password$/i)).not.toBeInTheDocument();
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
    expect(screen.getByText("gameplane")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /sign in/i })).toBeInTheDocument();

    // The SSO provider button renders once the providers fetch resolves.
    expect(
      await screen.findByRole("button", { name: /Continue with Acme SSO/i }),
    ).toBeInTheDocument();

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
