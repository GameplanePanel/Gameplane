import { test, expect } from "@playwright/test";
import { ServerDetailPage } from "../../pages/ServerDetailPage";
import { seededServer, seedTemplate, type SeededServer } from "./_seed";

test.describe("live: create and cleanup a busybox server", () => {
  test.skip(process.env.GAMEPLANE_E2E_TARGET !== "live", "live-only spec");

  test("creates a busybox server, sees it on detail, deletes it", async ({ page, request }) => {
    test.setTimeout(360_000);
    const stamp = Date.now().toString(36);
    const name = `e2e-pw-live-${stamp}`;
    const template = await seedTemplate(request, `e2e-wizard-${stamp}`);
    let server: SeededServer | undefined;
    try {
      await page.goto("/servers/new?cluster=local&ns=gameplane-games");
      await page.getByRole("button", { name: `E2E live ${template.name}` }).click();
      const next = page.getByRole("button", { name: /^Continue to / });
      await next.click();
      await page.getByPlaceholder(/mc-hardcore/i).fill(name);
      // Keep the guaranteed CPU and memory requests small enough for kind.
      await page.getByRole("spinbutton", { name: "CPU value" }).fill("0.25");
      await page.getByRole("spinbutton", { name: "Memory value" }).fill("0.5");
      await page.getByRole("spinbutton", { name: "Memory value" }).blur();
      await next.click();
      await next.click();
      const [created] = await Promise.all([
        page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === "/servers"),
        page.getByRole("button", { name: "Create server", exact: true }).click(),
      ]);
      expect(created.status()).toBe(201);
      server = await seededServer(name, created);
      const requestURL = new URL(created.url());
      expect(requestURL.searchParams.get("cluster") ?? "local").toBe("local");
      expect(requestURL.searchParams.get("namespace")).toBe("gameplane-games");
      expect(created.request().postDataJSON()).toMatchObject({ spec: { templateRef: { name: template.name } } });

      const path = `/servers/${name}`;
      await page.waitForURL(url => url.pathname === path, { timeout: 30_000 });
      const detailURL = new URL(page.url());
      expect(detailURL.searchParams.get("cluster")).toBe("local");
      expect(detailURL.searchParams.get("ns")).toBe("gameplane-games");
      expect(detailURL.searchParams.get("uid")).toBe(server.uid);
      await expect(page.getByRole("heading", { name })).toBeVisible({ timeout: 15_000 });
      const detail = new ServerDetailPage(page);
      await detail.waitForRunning();
      for (const label of ["Overview", "Logs", "Settings"]) {
        await detail.clickTab(label);
        await expect(detail.tablist.getByRole("tab", { name: label, exact: true })).toHaveAttribute("aria-selected", "true");
      }

      await page.getByRole("tab", { name: "Danger Zone", exact: true }).click();
      await page.locator('[data-danger-zone="delete"]').getByRole("button", { name: "Delete", exact: true }).click();
      const dialog = page.getByRole("alertdialog", { name: `Delete ${name}?` });
      const confirm = dialog.getByRole("button", { name: "Delete server", exact: true });
      await dialog.getByRole("textbox").fill(name + "-wrong");
      await expect(confirm).toBeDisabled();
      await dialog.getByRole("textbox").fill(name);
      const [deleted] = await Promise.all([
        page.waitForResponse(r => r.request().method() === "DELETE" && new URL(r.url()).pathname === path),
        confirm.click(),
      ]);
      expect(deleted.status()).toBe(204);
      expect(deleted.request().headers()["x-gameplane-server-uid"]).toBe(server.uid);
      expect(new URL(deleted.url()).searchParams.get("namespace")).toBe("gameplane-games");
      await page.waitForURL(url => url.pathname === "/servers", { timeout: 30_000 });
      await expect.poll(async () => (await request.get(path + "?namespace=gameplane-games", {
        headers: { Accept: "application/json" },
      })).status(), { timeout: 90_000 }).toBe(404);
      server = undefined;
      await expect(page.getByText(name, { exact: true })).toHaveCount(0, { timeout: 15_000 });
    } finally {
      await server?.cleanup(request);
      await template.cleanup(request);
    }
  });
});
