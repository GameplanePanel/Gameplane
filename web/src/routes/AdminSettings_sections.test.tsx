import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeConfig, makeUser } from "@/test/factories";
import { IntlProvider } from "react-intl";
import type { AuthProvider } from "@/lib/config";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

import { AdminSettingsPage } from "./AdminSettings";

async function gotoSection(name: RegExp) {
  await screen.findByRole("heading", { name: /Admin settings/i });
  await userEvent.click(await screen.findByRole("button", { name }));
}

async function enterProvider(name = "corp") {
  await userEvent.click(await screen.findByRole("button", { name: "Add provider" }));
  fireEvent.change(screen.getByPlaceholderText("corp-sso"), { target: { value: name } });
  fireEvent.change(screen.getByPlaceholderText(/idp\.example/i), { target: { value: "https://new.example" } });
  fireEvent.change(screen.getByLabelText("Client ID"), { target: { value: "new-client" } });
  fireEvent.change(screen.getByLabelText("Client secret"), { target: { value: "test-only" } });
  return screen.getByRole("button", { name: "Add provider" });
}

describe("AdminSettings sections", () => {
  it.each(["modules", "backups"])("does not use panel configuration authority to open the %s workload bookmark", async section => {
    const previous = window.location.href;
    const read = vi.fn(() => HttpResponse.json({items:[]}));
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        permissionsByCluster: {local: {"*": ["config:read", "config:manage"]}},
      }))),
      http.get("/modules/sources", read),
      http.get("/clusters", read),
    );
    window.history.replaceState({}, "", "/admin?section=" + section);
    try {
      renderWithQuery(<AdminSettingsPage />);
      await screen.findByRole("button", {name: "General"});
      expect(screen.queryByRole("button", {name: "Module sources"})).toBeNull();
      expect(screen.queryByRole("button", {name: "Add source"})).toBeNull();
      expect(screen.queryByText("Backup destinations moved")).toBeNull();
      expect(read).not.toHaveBeenCalled();
    } finally {
      window.history.replaceState({}, "", previous);
    }
  });

  it("does not read unrelated sections or expose auth writes to an editor with one section view", async () => {
    const share = vi.fn();
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        role: "editor", permissionsByCluster: { local: { "*": ["config:manage", "config:i18n:read"] } },
      }))),
      http.get("/admin/registries/curseforge/share", () => { share(); return HttpResponse.json({}); }),
    );
    renderWithQuery(<AdminSettingsPage />);
    const language = await screen.findByRole("region", { name: "Language" });
    expect(within(language).getByRole("button", { name: "Save changes" })).toBeEnabled();
    expect(screen.queryByRole("region", { name: "General" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Authentication" })).toBeNull();
    expect(share).not.toHaveBeenCalled();
  });

  it("unmounts the cached settings after the server stops authorizing the read", async () => {
    let allowed = true;
    server.use(http.get("/admin/config", () => allowed
      ? HttpResponse.json(makeConfig()) : new HttpResponse(null, { status: 403 })));
    renderWithQuery(<AdminSettingsPage />);
    await screen.findByDisplayValue("Gameplane (mock)");
    allowed = false;
    await userEvent.click(screen.getByRole("button", { name: "General" }));
    expect(await screen.findByText(/Failed to load configuration/)).toBeVisible();
    expect(screen.queryByDisplayValue("Gameplane (mock)")).toBeNull();
  });

  it("does not fetch the CurseForge share or expose settings changes with only config:read", async () => {
    const share = vi.fn();
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        role: "reader", permissionsByCluster: { local: { "*": ["config:read"] } },
      }))),
      http.get("/admin/registries/curseforge/share", () => { share(); return HttpResponse.json({}); }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await screen.findByRole("region", { name: "Mod registries" });
    expect(screen.queryByRole("button", { name: "Set API key" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add sink" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Save changes" })).toBeNull();
    expect(share).not.toHaveBeenCalled();
  });

  it("waits for the current identity and clears authentication controls after authority is withdrawn", async () => {
    const me = makeUser();
    server.use(http.get("/users/me", () => HttpResponse.json(me)));
    const { client } = renderWithQuery(<AdminSettingsPage />);
    expect(screen.queryByRole("button", { name: "Authentication" })).toBeNull();
    await gotoSection(/Authentication/i);
    await enterProvider();
    Object.assign(me, { role: "editor", permissionsByCluster: {local: {"*": ["config:read", "config:manage"]}} });
    await act(async () => { await client.invalidateQueries({queryKey: ["me"]}); });
    await waitFor(() => expect(screen.queryByLabelText("Client secret")).toBeNull());
    await gotoSection(/Authentication/i);
    expect(await screen.findByText("Authentication providers")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Add provider" })).toBeNull();
  });

  it("reserves provider names and references across a staged removal and rejects unencrypted issuers", async () => {
    const providers: AuthProvider[] = [
      { name: "local", kind: "local", enabled: true },
      { name: "corp", kind: "oidc", enabled: true, configRef: "gameplane-auth-legacy" },
    ];
    server.use(http.get("/admin/config", () => HttpResponse.json(makeConfig({ auth: { providers } }))));
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await userEvent.click(await screen.findByRole("button", { name: "Delete provider corp" }));
    const submit = await enterProvider("corp");
    expect(submit).toBeDisabled();
    expect(screen.getByText(/verify sign-in/i)).toBeVisible();
    const name = screen.getByPlaceholderText("corp-sso");
    fireEvent.change(name, { target: { value: "legacy" } });
    expect(submit).toBeDisabled();
    fireEvent.change(name, { target: { value: "replacement" } });
    expect(submit).toBeEnabled();
    fireEvent.change(screen.getByLabelText("Issuer URL"), { target: { value: "http://example.com" } });
    expect(submit).toBeDisabled();
  });

  it.each(["collision", "different receipt", "cancel unsaved", "config retry"])(
    "does not claim or delete the wrong provider secret on %s", async scenario => {
      const secret = vi.fn(), remove = vi.fn(), save = vi.fn();
      server.use(
        http.put("/admin/auth/providers/corp/secret", ({ request }) => {
          secret(request.headers.get("If-None-Match"));
          if (scenario === "collision") return new HttpResponse(null, { status: 412 });
          return HttpResponse.json({ name: scenario === "different receipt" ? "unexpected" : "gameplane-auth-corp", keys: ["clientSecret"] });
        }),
        http.delete("/admin/auth/providers/corp/secret", () => { remove(); return new HttpResponse(null, {status: 204}); }),
        http.put("/admin/config/auth", () => {
          save();
          if (scenario === "config retry" && save.mock.calls.length === 1) return HttpResponse.text("Try later", { status: 503 });
          return new HttpResponse(null, { status: 204 });
        }),
      );
      renderWithQuery(<AdminSettingsPage />);
      await gotoSection(/Authentication/i);
      await userEvent.click(await enterProvider());
      const drop = await screen.findByRole("button", { name: "Delete provider corp" });
      if (scenario === "cancel unsaved") await userEvent.click(drop);
      const persist = screen.getByRole("button", { name: "Save changes" });
      await userEvent.click(persist);
      if (scenario === "config retry") {
        await screen.findByText(/Try later/);
        await userEvent.click(persist);
      }
      if (scenario === "cancel unsaved" || scenario === "config retry") {
        await screen.findByText("Saved");
        expect(save).toHaveBeenCalledTimes(scenario === "cancel unsaved" ? 1 : 2);
      } else {
        await screen.findByText(/Choose a different name/);
        expect(save).not.toHaveBeenCalled();
      }
      if (scenario === "cancel unsaved") expect(secret).not.toHaveBeenCalled();
      else {
        expect(secret).toHaveBeenCalledExactlyOnceWith("*");
      }
      expect(remove).not.toHaveBeenCalled();
    },
  );

  it.each([undefined, "*", '"corp-v1"'])("warns after failed cleanup and never retries unconditionally (token %s)", async version => {
    let removed = false;
    const cleanup = vi.fn();
    const local: AuthProvider = { name: "local", kind: "local", enabled: true };
    const corp: AuthProvider = { name: "corp", kind: "oidc", enabled: true };
    server.use(
      http.get("/admin/config", () => HttpResponse.json({auth: {providers: removed ? [local] : [local, corp]}})),
      http.put("/admin/config/auth", () => {
        removed = true;
        return HttpResponse.json({ section: "auth", value: {providers: [local]}, cleanupVersions: {corp: version} });
      }),
      http.delete("/admin/auth/providers/corp/secret", ({request}) => {
        cleanup(new URL(request.url).search, request.headers.get("If-Match"));
        return new HttpResponse(null, {status: 409});
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await userEvent.click(await screen.findByRole("button", {name: "Delete provider corp"}));
    await userEvent.click(screen.getByRole("button", {name: "Save changes"}));
    expect(await screen.findByText(/saved, but a credential could not be removed/i)).toBeVisible();
    expect(screen.queryByText("Saved")).toBeNull();
    expect(screen.queryByRole("button", {name: "Delete provider corp"})).toBeNull();
    await userEvent.click(screen.getByRole("button", {name: "Save changes"}));
    await screen.findByText("Saved");
    if (version === '"corp-v1"') expect(cleanup).toHaveBeenCalledExactlyOnceWith("?unreferenced=true", version);
    else expect(cleanup).not.toHaveBeenCalled();
  });

  it("saves an edited General field", async () => {
    renderWithQuery(<AdminSettingsPage />);
    const nameInput = await screen.findByDisplayValue("Gameplane (mock)");
    await userEvent.clear(nameInput);
    await userEvent.type(nameInput, "gameplane-prod");
    await userEvent.click(within(screen.getByRole("region", { name: "General" })).getByRole("button", { name: /Save changes/i }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
  });

  it("surfaces a save error from the server", async () => {
    server.use(
      http.put("/admin/config/general", () => HttpResponse.text("namespace invalid", { status: 400 })),
    );
    renderWithQuery(<AdminSettingsPage />);
    const nameInput = await screen.findByDisplayValue("Gameplane (mock)");
    await userEvent.clear(nameInput);
    await userEvent.type(nameInput, "x");
    await userEvent.click(within(screen.getByRole("region", { name: "General" })).getByRole("button", { name: /Save changes/i }));
    expect(await screen.findByText(/namespace invalid/i)).toBeInTheDocument();
  });

  it("refuses to toggle off the last enabled authentication provider", async () => {
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    // The seeded local provider is the only enabled one: its toggle is
    // disabled and the lockout hint is shown.
    const toggle = await screen.findByRole("button", { name: /^Enabled$/i });
    expect(toggle).toBeDisabled();
    expect(
      screen.getByText(/At least one identity provider must stay enabled/i),
    ).toBeInTheDocument();
  });

  it("toggles an authentication provider when another stays enabled", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json(
          makeConfig({
            auth: {
              providers: [
                { name: "local", kind: "local", enabled: true },
                { name: "corp-sso", kind: "oidc", enabled: true },
              ],
            },
          }),
        ),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    const toggles = await screen.findAllByRole("button", { name: /^Enabled$/i });
    expect(toggles).toHaveLength(2);
    await userEvent.click(toggles[1]);
    expect(await screen.findByRole("button", { name: /^Disabled$/i })).toBeInTheDocument();
    // The remaining enabled provider is now locked.
    expect(screen.getByRole("button", { name: /^Enabled$/i })).toBeDisabled();
  });

  it("adds an identity provider: on Save changes the secret is stored first, then the row references it", async () => {
    const calls: string[] = [];
    let secretBody: Record<string, string> | undefined;
    let saved: { providers: Array<Record<string, unknown>> } | undefined;
    server.use(
      http.put("/admin/auth/providers/:name/secret", async ({ params, request }) => {
        expect(request.headers.get("If-None-Match")).toBe("*");
        calls.push("secret");
        secretBody = (await request.json()) as Record<string, string>;
        return HttpResponse.json({ name: `gameplane-auth-${String(params.name)}`, keys: ["clientSecret"] });
      }),
      http.put("/admin/config/auth", async ({ request }) => {
        calls.push("config");
        saved = (await request.json()) as { providers: Array<Record<string, unknown>> };
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await userEvent.click(await screen.findByRole("button", { name: /Add provider/i }));
    await userEvent.type(screen.getByPlaceholderText("corp-sso"), "corp");
    await userEvent.type(screen.getByPlaceholderText("Acme SSO"), "Acme SSO");
    await userEvent.type(screen.getByPlaceholderText(/idp\.example/i), "https://idp.corp.example");
    const [clientID, clientSecret] = [
      screen.getByLabelText(/Client ID/i),
      screen.getByLabelText(/Client secret/i),
    ];
    await userEvent.type(clientID, "gameplane");
    await userEvent.type(clientSecret, "s3cret");
    await userEvent.click(screen.getByRole("button", { name: /^Add provider$/i }));
    expect(await screen.findByText(/oidc · https:\/\/idp\.corp\.example/i)).toBeInTheDocument();
    // Nothing is stored until the section's Save changes.
    expect(calls).toEqual([]);
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    expect(secretBody).toEqual({
      kind: "oidc", issuer: "https://idp.corp.example", clientID: "gameplane", clientSecret: "s3cret",
    });
    expect(calls).toEqual(["secret", "config"]);
    expect(saved?.providers).toContainEqual({
      name: "corp",
      kind: "oidc",
      displayName: "Acme SSO",
      enabled: true,
      issuer: "https://idp.corp.example",
      clientID: "gameplane",
      configRef: "gameplane-auth-corp",
    });
  });

  it("renders the role rule editor with the fallback unlocked", async () => {
    const user = userEvent.setup();
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await user.click(await screen.findByRole("button", { name: /Add provider/i }));
    expect(screen.getByLabelText(/Scopes/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Groups claim/i)).toBeInTheDocument();
    expect(screen.getByText("Role rules")).toBeInTheDocument();
    expect(screen.getByText("No rules. New SSO users get the fallback role, if one is set. Existing users keep their role.")).toBeInTheDocument();
    // Without rules the fallback decides whether a new user may sign in.
    const fallback = screen.getByRole("button", { name: /Fallback role/i });
    expect(fallback).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Add rule" }));
    await user.type(screen.getByRole("textbox", { name: "Rule 1 group" }), "gp-admins");
    expect(screen.getByRole("button", { name: /Fallback role/i })).toBeEnabled();
  });

  it("serializes scopes, groups claim, role rules, and Refuse sign-in into the saved provider", async () => {
    const user = userEvent.setup();
    let saved: { providers: Array<Record<string, unknown>> } | undefined;
    server.use(
      http.put("/admin/auth/providers/:name/secret", ({ params }) =>
        HttpResponse.json({ name: `gameplane-auth-${String(params.name)}`, keys: ["clientSecret"] }),
      ),
      http.put("/admin/config/auth", async ({ request }) => {
        saved = (await request.json()) as { providers: Array<Record<string, unknown>> };
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await user.click(await screen.findByRole("button", { name: /Add provider/i }));
    await user.type(screen.getByPlaceholderText("corp-sso"), "corp");
    await user.type(screen.getByPlaceholderText(/idp\.example/i), "https://idp.corp.example");
    await user.type(screen.getByLabelText(/Client ID/i), "gameplane");
    await user.type(screen.getByLabelText(/Client secret/i), "s3cret");
    // Scopes accept space or comma separators; group lists are
    // comma-separated with whitespace trimmed around each name.
    await user.type(screen.getByLabelText(/Scopes/i), "groups, offline_access");
    await user.type(screen.getByLabelText(/Groups claim/i), "memberOf");
    for (let i = 0; i < 3; i++) await user.click(screen.getByRole("button", { name: "Add rule" }));
    await user.type(screen.getByRole("textbox", { name: "Rule 1 group" }), " GP Admins ");
    await user.type(screen.getByRole("textbox", { name: "Rule 2 group" }), "platform-admins");
    await user.type(screen.getByRole("textbox", { name: "Rule 3 group" }), "gp-view");
    for (const n of [1, 2]) {
      await user.click(screen.getByRole("button", { name: new RegExp(`Rule ${n} role`) }));
      await user.click(await screen.findByRole("option", { name: "admin" }));
    }
    await user.click(screen.getByRole("button", { name: /Fallback role/i }));
    await user.click(await screen.findByRole("option", { name: "Refuse sign-in" }));
    await user.click(screen.getByRole("button", { name: /^Add provider$/i }));
    // FR-015: a non-empty admin-group mapping gates the add behind an
    // explicit confirmation dialog before the provider is actually saved.
    await screen.findByText(/Mapping users to the admin role grants full cluster control/i);
    await userEvent.click(screen.getByRole("button", { name: /Map to admin role/i }));
    await screen.findByText(/oidc · https:\/\/idp\.corp\.example/i);
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    // Exact object: empty inputs (display name, operator groups) stay
    // absent — never "" or [""].
    expect(saved?.providers).toContainEqual({
      name: "corp",
      kind: "oidc",
      enabled: true,
      issuer: "https://idp.corp.example",
      clientID: "gameplane",
      configRef: "gameplane-auth-corp",
      scopes: ["groups", "offline_access"],
      groupsClaim: "memberOf",
      roleRules: [
        { group: "GP Admins", role: "admin" },
        { group: "platform-admins", role: "admin" },
        { group: "gp-view", role: "viewer" },
      ],
      defaultRole: "deny",
    });
  }, 15000);

  it("rewrites a stored old-form provider as roleRules on an unrelated save, keeping its other fields", async () => {
    const corp: AuthProvider = {
      name: "corp-sso",
      kind: "oidc",
      enabled: true,
      issuer: "https://idp.corp.example",
      clientID: "gameplane",
      configRef: "gameplane-auth-corp-sso",
      scopes: ["groups"],
      groupsClaim: "memberOf",
      roleMappings: { admin: ["gp-admins"] },
      defaultRole: "deny",
    };
    let saved: { providers: Array<Record<string, unknown>> } | undefined;
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json(
          makeConfig({
            auth: {
              providers: [{ name: "local", kind: "local", enabled: true }, corp],
            },
          }),
        ),
      ),
      http.put("/admin/config/auth", async ({ request }) => {
        saved = (await request.json()) as { providers: Array<Record<string, unknown>> };
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    const toggles = await screen.findAllByRole("button", { name: /^Enabled$/i });
    await userEvent.click(toggles[1]);
    await waitFor(() => expect(screen.getByRole("button", { name: /Save changes/i })).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    // The toggle flipped enabled; every mapping field survived untouched.
    const { roleMappings, ...rest } = corp;
    expect(roleMappings).toEqual({ admin: ["gp-admins"] });
    expect(saved?.providers).toContainEqual({
      ...rest,
      enabled: false,
      roleRules: [{ group: "gp-admins", role: "admin" }],
    });
  });

  it("prefills the issuer for the Google preset", async () => {
    const user = userEvent.setup();
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await user.click(await screen.findByRole("button", { name: /Add provider/i }));
    await user.click(screen.getByRole("button", { name: /Provider kind/i }));
    await user.click(await screen.findByRole("option", { name: /Google/i }));
    expect(screen.getByPlaceholderText(/idp\.example/i)).toHaveValue("https://accounts.google.com");
  });

  it("shows the Helm-flag provider as a locked row and relaxes the last-toggle guard", async () => {
    server.use(
      http.get("/auth/providers", () =>
        HttpResponse.json({
          providers: [
            { name: "local", kind: "local", label: "Local account" },
            { name: "helm", kind: "oidc", label: "Corp SSO" },
          ],
        }),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    expect(await screen.findByText(/configured via Helm/i)).toBeInTheDocument();
    // With the always-on Helm provider present, even the last dashboard
    // toggle may be turned off — login stays possible.
    const toggle = await screen.findByRole("button", { name: /^Enabled$/i });
    expect(toggle).toBeEnabled();
  });

  it("shows JWT authentication as a locked row and lets every other method be turned off", async () => {
    server.use(
      http.get("/auth/providers", () =>
        HttpResponse.json({
          providers: [
            { name: "local", kind: "local", label: "Local account" },
            { name: "jwt", kind: "jwt", label: "Company sign-in" },
          ],
        }),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    expect(await screen.findByText(/jwt · configured via Helm/i)).toBeInTheDocument();
    expect(screen.getByText("Company sign-in")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /^Enabled$/i })).toBeEnabled();
  });

  it("does not claim there is no provider when JWT authentication is the only one", async () => {
    server.use(
      http.get("/admin/config", () => HttpResponse.json(makeConfig({ auth: { providers: [] } }))),
      http.get("/auth/providers", () =>
        HttpResponse.json({ providers: [{ name: "jwt", kind: "jwt", label: "Company sign-in" }] }),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    expect(await screen.findByText("Company sign-in")).toBeInTheDocument();
    expect(screen.queryByText("No identity providers configured yet.")).not.toBeInTheDocument();
  });

  it("warns when adding a provider without an External URL", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json(
          makeConfig({
            general: { instanceName: "x", externalURL: "", defaultNamespace: "g" },
          }),
        ),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    await userEvent.click(await screen.findByRole("button", { name: /Add provider/i }));
    expect(screen.getByText(/External URL/)).toBeInTheDocument();
  });

  it("surfaces a backend rejection when saving the auth section", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json(
          makeConfig({
            auth: {
              providers: [
                { name: "local", kind: "local", enabled: true },
                { name: "corp-sso", kind: "oidc", enabled: true },
              ],
            },
          }),
        ),
      ),
      http.put("/admin/config/auth", () =>
        HttpResponse.text("auth config rejected by server", { status: 422 }),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Authentication/i);
    const toggles = await screen.findAllByRole("button", { name: /^Enabled$/i });
    await userEvent.click(toggles[1]);
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    expect(await screen.findByText(/auth config rejected by server/i)).toBeInTheDocument();
  });

  it("toggles telemetry and saves", async () => {
    let body: unknown;
    server.use(
      http.put("/admin/config/telemetry", async ({ request }) => {
        body = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Telemetry/i);
    const sw = await screen.findByRole("switch", { name: "Enable telemetry" });
    await userEvent.click(sw);
    expect(screen.getByRole("switch", { name: "Disable telemetry" })).toHaveAttribute("aria-checked", "true");
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(body).toEqual({ sendMetrics: true, extended: false });
  });

  it("shows the read-only update channel from /cluster/info", async () => {
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Updates/i);
    // The default handler reports updateChannel: "stable"; the section is
    // informational — no select, no save button.
    expect(await screen.findByText("stable")).toBeInTheDocument();
    expect(screen.getByText(/Informational only/i)).toBeInTheDocument();
    expect(screen.queryByTestId("hidden-select-container")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Save changes/i })).not.toBeInTheDocument();
  });

  it("toggles a configured notification sink", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json(
          makeConfig({ notifications: { sinks: [{ name: "ops-slack", kind: "slack", enabled: false }] } }),
        ),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/Notifications/i);
    expect(await screen.findByText("ops-slack")).toBeInTheDocument();
    await userEvent.click(await screen.findByRole("switch", { name: /Enable sink/i }));
    expect(await screen.findByRole("switch", { name: /Disable sink/i })).toBeInTheDocument();
  });

  it("renders the About section with the license", async () => {
    renderWithQuery(<AdminSettingsPage />);
    await gotoSection(/About/i);
    expect(await screen.findByText("AGPL-3.0")).toBeInTheDocument();
    expect(screen.getByText("Gameplane")).toBeInTheDocument();
  });

  it.each([true, false])("cleans up only managed sinks after a delegated save (managed=%s)", async (managed) => {
    const calls: string[] = [];
    const sink = {
      name: "alerts", kind: "webhook", enabled: true,
      credentialReferenceConfigured: true, credentialReferenceManaged: managed,
    };
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        role: "editor",
        permissionsByCluster: { local: { "*": [
          "config:notifications:read", "config:notifications:manage", "config:notifications:removeCredential",
        ] } },
      }))),
      http.get("/admin/config", () => HttpResponse.json({ notifications: { sinks: calls.includes("save") ? [] : [sink] } })),
      http.put("/admin/config/notifications", async ({ request }) => {
        expect(await request.json()).toEqual({ sinks: [] });
        calls.push("save");
        return HttpResponse.json({ section: "notifications", value: {sinks: []}, cleanupVersions: {alerts: '"v1"'} });
      }),
      http.delete("/admin/notifications/sinks/alerts/secret", () => {
        calls.push("delete");
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    const section = within(await screen.findByRole("region", { name: "Notifications" }));
    await userEvent.click(section.getByRole("button", { name: "Delete sink alerts" }));
    expect(calls).toEqual([]);
    await userEvent.click(section.getByRole("button", { name: /Save changes/i }));
    expect(await section.findByText("Saved")).toBeVisible();
    await waitFor(() => expect(calls).toEqual(managed ? ["save", "delete"] : ["save"]));
  });

  it("lets a notification tester test a saved sink without offering credential replacement",async()=>{
    const sent=vi.fn();
    server.use(
      http.get("/users/me",()=>HttpResponse.json(makeUser({role:"tester",permissionsByCluster:{local:{"*":["config:notifications:read","config:notifications:test"]}}}))),
      http.get("/admin/config",()=>HttpResponse.json({notifications:{sinks:[{name:"alerts",kind:"webhook",enabled:true,credentialReferenceConfigured:true}]}})),
      http.post("/admin/notifications/sinks/alerts/test",()=>{sent();return HttpResponse.json({delivered:true})}),
    );
    renderWithQuery(<AdminSettingsPage/>);
    await userEvent.click(await screen.findByRole("button",{name:"Test delivery"}));
    await waitFor(()=>expect(sent).toHaveBeenCalledOnce());
    expect(screen.queryByRole("button",{name:"Replace credential"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Remove credential"})).toBeNull();
  });

  it("allows a language-only editor to save without mounting another settings section", async () => {
    const put = vi.fn();
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({role:"translator",permissionsByCluster:{local:{"*":["config:i18n:read","config:i18n:manage"]}}}))),
      http.get("/admin/config",() => HttpResponse.json({i18n:{defaultLanguage:"en"}})),
      http.put("/admin/config/i18n",async ({request})=>{put(await request.json());return new HttpResponse(null,{status:204})}),
    );
    renderWithQuery(<AdminSettingsPage/>);
    const card=await screen.findByRole("region",{name:"Language"});
    expect(screen.queryByRole("region",{name:"General"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Authentication"})).toBeNull();
    await userEvent.click(within(card).getByRole("button",{name:/Save changes/i}));
    await waitFor(()=>expect(put).toHaveBeenCalledWith({defaultLanguage:"en"}));
  });

  it("saves the instance default language to the i18n section", async () => {
    let body: unknown;
    server.use(
      http.put("/admin/config/i18n", async ({ request }) => {
        body = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    const languageCard = await screen.findByRole("region", { name: "Language" });
    await userEvent.click(within(languageCard).getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(body).toEqual({ defaultLanguage: "en" }));
    expect(await within(languageCard).findByText("Saved")).toBeInTheDocument();
  });

  it("shows the catalog text for a server message id when the i18n save is refused", async () => {
    server.use(
      http.put("/admin/config/i18n", () =>
        HttpResponse.json(
          {
            type: "about:blank",
            status: 400,
            title: "Bad Request",
            detail: 'language "xx" is not available',
            messageId: "server.i18n.unlisted_language",
            args: { language: "xx" },
          },
          { status: 400, headers: { "Content-Type": "application/problem+json" } },
        ),
      ),
    );
    renderWithQuery(
      <IntlProvider
        locale="en"
        messages={{ "server.i18n.unlisted_language": 'Language "{language}" is not available in this build.' }}
      >
        <AdminSettingsPage />
      </IntlProvider>,
    );
    const languageCard = await screen.findByRole("region", { name: "Language" });
    await userEvent.click(within(languageCard).getByRole("button", { name: /Save changes/i }));
    expect(
      await within(languageCard).findByText('Language "xx" is not available in this build.'),
    ).toBeInTheDocument();
  });
});
