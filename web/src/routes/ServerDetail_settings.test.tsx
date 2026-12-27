import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it, vi } from "vitest";
import { resourceKey } from "@/lib/resourceTarget";
import { makeServer } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { ServerDetailPage } from "./ServerDetail";

// The shared server-detail fixture stubs Settings. Keep the real editors here.
const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" };
const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
  useParams: () => ({ name: target.name }),
  useSearch: () => ({ ns: target.namespace, uid: target.uid }),
  useNavigate: () => navigate,
}));
vi.mock("./tabs/Overview", () => ({ OverviewTab: () => null }));

describe("Server detail settings", () => {
  it("keeps Access before Settings at server level and Share Links before Danger Zone inside Settings", async () => {
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer({
      metadata: { uid: target.uid, annotations: { "gameplane.local/owner-id": "1" } },
    }))));
    renderWithQuery(<ServerDetailPage />);
    const detail = within(await screen.findByRole("tablist", { name: "Server detail tabs" }));
    const settings = detail.getByRole("tab", { name: "Settings" });
    expect(detail.getAllByRole("tab").slice(-2)).toEqual([detail.getByRole("tab", { name: "Access" }), settings]);
    await userEvent.click(settings);
    const shares = await screen.findByRole("tab", { name: "Share Links" });
    expect(screen.getByRole("tab", { name: "Access" })).toBe(detail.getByRole("tab", { name: "Access" }));
    expect(screen.getAllByRole("tab").slice(-2)).toEqual([shares, screen.getByRole("tab", { name: "Danger Zone" })]);
    await userEvent.click(shares);
    expect(await screen.findByText("No share links yet")).toBeVisible();
  });

  it("explains capture when it is off in Network Capture settings and honors the enable permission", async () => {
    let enable = true;
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { uid: target.uid } }))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target, availableActions: ["server.view"], fullSettings: false, canWrite: false,
        capture: { read: true, enabled: false, enable, disable: false, start: false },
      })),
    );
    const { client } = renderWithQuery(<ServerDetailPage />);
    await userEvent.click(await screen.findByRole("tab", { name: "Settings" }));
    expect(screen.queryByRole("tab", { name: "Capture" })).toBeNull();
    expect(await screen.findByRole("tab", { name: "Network Capture" })).toHaveAttribute("aria-selected", "true");
    const button = await screen.findByRole("button", { name: "Enable Capture" });
    await waitFor(() => expect(button).toBeEnabled());
    expect(screen.getByText("Capture is not enabled on this server.")).toBeVisible();
    expect(screen.getByText(
      "Network packet capture is an optional feature that records raw game protocol traffic. Enable it to capture packets from joining players for protocol analysis.",
    )).toBeVisible();

    enable = false;
    await act(async () => { await client.invalidateQueries({ queryKey: resourceKey(target, "access") }); });
    await waitFor(() => expect(screen.getByRole("button", { name: "Enable Capture" })).toBeDisabled());
    expect(screen.getByText("Capture is not enabled on this server.")).toBeVisible();
  });
});
