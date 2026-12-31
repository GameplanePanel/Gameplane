import { describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { sampleClusterChoices } from "@/test/clusterChoiceHandlers";
import { makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: string }) => <a href="/">{children}</a>,
}));

import { AdminSettingsPage } from "./AdminSettings";

const general = { instanceName: "lab", externalURL: "https://panel.example.com", defaultNamespace: "gameplane-games" };
const readConfig = http.get("/admin/config", () => HttpResponse.json({ general }));

describe("AdminSettingsPage default namespace", () => {
  it("offers the managed namespaces and saves the chosen one", async () => {
    const saved = vi.fn();
    server.use(readConfig, ...sampleClusterChoices, http.put("/admin/config/general", async ({ request }) => {
      saved(await request.json());
      return new HttpResponse(null, { status: 204 });
    }));
    const user = userEvent.setup();
    renderWithQuery(<AdminSettingsPage />);
    const field = await screen.findByRole("button", { name: /Default namespace/ });
    await waitFor(() => expect(field).toBeEnabled());
    await user.click(field);
    await user.click(screen.getByRole("option", { name: "gameplane-events" }));
    await user.click(within(screen.getByRole("region", { name: "General" })).getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toHaveBeenCalledWith({ ...general, defaultNamespace: "gameplane-events" }));
  });

  it("shows a read-only box and does not ask for the list without permission to change it", async () => {
    const listed = vi.fn();
    server.use(
      readConfig,
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "auditor", permissions: { "*": ["config:read"] } }))),
      http.get("/admin/config/general/namespaces", () => { listed(); return new HttpResponse(null, { status: 403 }); }),
    );
    renderWithQuery(<AdminSettingsPage />);
    expect(await screen.findByDisplayValue("gameplane-games")).toHaveAttribute("readonly");
    expect(listed).not.toHaveBeenCalled();
  });
});
