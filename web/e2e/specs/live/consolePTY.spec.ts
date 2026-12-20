import { test, expect } from "@playwright/test";
import { ServerDetailPage } from "../../pages/ServerDetailPage";
import { seedServer, seedTemplate, type Seeded } from "./_seed";

test.describe("live: PTY console", () => {
  test.skip(process.env.GAMEPLANE_E2E_TARGET !== "live", "live-only spec");

  test("executes a command in the selected server's PTY", async ({ page, request }) => {
    test.setTimeout(240_000);
    const stamp = Date.now().toString(36);
    const name = `e2e-pw-pty-${stamp}`;
    const template = await seedTemplate(request, `${name}-tmpl`, undefined, "shell");
    const fixtures: Seeded[] = [template];
    try {
      const server = await seedServer(request, { name, template: template.name });
      fixtures.unshift(server);
      const detail = new ServerDetailPage(page);
      await detail.goto(name, "gameplane-games");
      await expect(page.getByRole("heading", { name })).toBeVisible({ timeout: 30_000 });
      await detail.waitForRunning();
      await detail.openStream(server, "Console");

      // The terminal can echo typed input. Only shell execution produces
      // the joined marker, which must arrive in the terminal output.
      const cmd = page.getByPlaceholder(/type a command/i);
      await cmd.fill(`printf 'gameplane-%s\\n' 'live-${stamp}'`);
      await expect(page.getByRole("button", { name: "Send", exact: true })).toBeEnabled({ timeout: 30_000 });
      await cmd.press("Enter");
      await expect(page.locator(".xterm-rows")).toContainText(`gameplane-live-${stamp}`, { timeout: 30_000 });
    } finally {
      for (const fixture of fixtures) await fixture.cleanup(request);
    }
  });
});
