// The line on the Add-ons card that says add-ons can also be installed from
// the panel: only for the main admin, and only while that is off and possible.
import { afterEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor } from "@testing-library/react";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { makeAddonList, withInstaller } from "@/test/addonFactories";
import { ADDON_INSTALLER_GUIDE_URL } from "@/lib/links";
import type { AddonList as AddonListBody, User } from "@/types";
import { AddonList } from "./AddonList";

afterEach(() => server.resetHandlers());

const mainAdmin = makeUser({ permissionsByCluster: { "*": { "*": ["*"] } } });

function setup({ body = makeAddonList(), user = mainAdmin, standalone = false }: { body?: AddonListBody; user?: User; standalone?: boolean } = {}) {
  const answered = new Set<string>();
  server.use(
    http.get("/admin/addons", () => { answered.add("addons"); return HttpResponse.json(body); }),
    http.get("/users/me", () => { answered.add("me"); return HttpResponse.json(user); }),
    http.get("/admin/installation", () => { answered.add("installation"); return HttpResponse.json({ version: "0.8.0", standalone, localCluster: !standalone }); }),
  );
  const { client } = renderWithQuery(<AddonList />);
  return { answered, settled: () => waitFor(() => { expect(answered.size).toBe(3); expect(client.isFetching()).toBe(0); }) };
}

describe("installer hint", () => {
  it("tells the main admin how to turn on installing from the panel, and what it costs", async () => {
    setup();
    const hint = await screen.findByTestId("addon-installer-hint");
    expect(hint).toHaveTextContent("set addonInstaller.enabled in the main chart");
    expect(hint).toHaveTextContent("rights close to cluster admin");
    const link = screen.getByRole("link", { name: "How to turn it on" });
    expect(link).toHaveAttribute("href", ADDON_INSTALLER_GUIDE_URL);
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", expect.stringContaining("noopener"));
  });

  it("is gone once installing from the panel is on", async () => {
    setup({ body: withInstaller(makeAddonList()) });
    expect(await screen.findByRole("button", { name: "Install DNS" })).toBeInTheDocument();
    expect(screen.queryByTestId("addon-installer-hint")).toBeNull();
  });

  it("is not shown to an administrator of one cluster", async () => {
    const { settled } = setup({ user: makeUser({ permissionsByCluster: { local: { "*": ["*"] } } }) });
    await screen.findByTestId("addon-dns");
    await settled();
    expect(screen.queryByTestId("addon-installer-hint")).toBeNull();
  });

  it("is not shown on a standalone panel, which cannot run the installer", async () => {
    const { settled } = setup({ standalone: true });
    await screen.findByTestId("addon-dns");
    await settled();
    expect(screen.queryByTestId("addon-installer-hint")).toBeNull();
  });
});
