import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeConfig } from "@/test/factories";
import type { AuthCfg } from "@/lib/config";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

import { AdminSettingsPage } from "./AdminSettings";

describe("AdminSettings: SSO provider without role rules", () => {
  it("shows Refuse sign-in as the fallback and saves a chosen fallback role", async () => {
    const user = userEvent.setup();
    let saved: AuthCfg | undefined;
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json(makeConfig({ auth: { providers: [{ name: "local", kind: "local", enabled: true }] } })),
      ),
      http.put("/admin/config/auth", async ({ request }) => {
        saved = (await request.json()) as AuthCfg;
        return new HttpResponse(null, { status: 204 });
      }),
      http.put("/admin/auth/providers/:name/secret", ({ params }) =>
        HttpResponse.json({ name: `gameplane-auth-${String(params.name)}`, keys: ["clientSecret"] }),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await screen.findByRole("heading", { name: /Admin settings/i });
    await user.click(await screen.findByRole("button", { name: /Authentication/i }));
    await user.click(await screen.findByRole("button", { name: /Add provider/i }));
    await user.type(screen.getByPlaceholderText("corp-sso"), "corp");
    await user.type(screen.getByPlaceholderText(/idp\.example/i), "https://idp.corp.example");
    await user.type(screen.getByLabelText(/Client ID/i), "gameplane");
    await user.type(screen.getByLabelText(/Client secret/i), "s3cret");

    const fallback = screen.getByRole("button", { name: /Fallback role/ });
    expect(fallback).toBeEnabled();
    expect(fallback).toHaveTextContent("Refuse sign-in");
    await user.click(fallback);
    await user.click(await screen.findByRole("option", { name: "viewer" }));

    await user.click(screen.getByRole("button", { name: /^Add provider$/i }));
    await user.click(screen.getByRole("button", { name: /^Save changes$/i }));
    await waitFor(() => expect(saved).toBeDefined());
    const corp = saved?.providers.find((p) => p.name === "corp");
    expect(corp).toMatchObject({ defaultRole: "viewer" });
    expect(corp).not.toHaveProperty("roleRules");
  });
});
