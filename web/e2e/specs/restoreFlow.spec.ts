import { test, expect, type Page } from "@playwright/test";
import { LoginPage } from "../pages/LoginPage";

// Restore-flow e2e. The Backups page renders one row per backup with a
// "Restore" button on Succeeded backups. Clicking it opens the
// RestoreDialog (a HeroUI dialog) which submits POST /restores with
// {backupRef:{name}, serverRef:{name}}.

async function loginIfNeeded(page: Page): Promise<void> {
  await page.goto("/");
  await page.waitForLoadState("domcontentloaded");
  if (new URL(page.url()).pathname.startsWith("/login")) {
    const login = new LoginPage(page);
    const username =
      process.env.ADMIN_USERNAME ?? process.env.GAMEPLANE_E2E_ADMIN_USERNAME ?? "e2e-admin";
    const password =
      process.env.ADMIN_PASSWORD ?? process.env.GAMEPLANE_E2E_ADMIN_PASSWORD ?? "any-non-empty";
    await login.login(username, password);
    await page.waitForURL((u) => !u.pathname.startsWith("/login"), { timeout: 10_000 });
  }
}

test.describe("restore from backup", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "restoring on a live cluster mutates real volume contents; mock mode is the safe path",
  );

  test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => window.localStorage.setItem("gameplane-e2e-dataset", "restore"));
    await loginIfNeeded(page);
  });

  test("opens RestoreDialog from a Succeeded backup row and submits POST /restores", async ({ page }) => {
    await page.goto("/backups");
    await page.waitForLoadState("domcontentloaded");

    // The MSW seed has alpha-2026-05-07 (Succeeded) and alpha-2026-05-06
    // (Failed). The Succeeded one's row carries an enabled Restore
    // button; the Failed one's button is disabled.
    const succeededRow = page
      .locator("tr", { has: page.getByText("alpha-2026-05-07") });
    await expect(succeededRow).toBeVisible();
    await succeededRow.getByRole("button", { name: /^restore$/i }).click();

    // Radix Dialog mounts at the document root.
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.getByText(/restore backup/i)).toBeVisible();

    // Pick the target server from the HeroUI Popover + ListBox. MSW seeds
    // two servers, alpha and beta — we restore alpha→alpha (the typical case).
    // RestoreDialog.tsx lines 135-146 (PopoverTrigger with id="target-server").
    await dialog.locator("#target-server").click();
    await page.getByRole("option", { name: "alpha" }).click();

    const created = page.waitForRequest(
      (req) => new URL(req.url()).pathname === "/restores" && req.method() === "POST",
    );
    await dialog.getByRole("button", { name: /^restore$/i }).click();
    const req = await created;
    expect(req.headers()["x-gameplane-server-uid"]).toBe("server-uid");
    expect(req.headers()["x-gameplane-backup-uid"]).toBe("backup-uid");
    const requestURL = new URL(req.url());
    expect(requestURL.searchParams.get("cluster") ?? "local").toBe("local");
    expect(requestURL.searchParams.get("namespace")).toBe("gameplane-games");
    const body = req.postDataJSON() as {
      spec?: { backupRef?: { name?: string }; serverRef?: { name?: string } };
    };
    expect(body.spec?.backupRef?.name).toBe("alpha-2026-05-07");
    expect(body.spec?.serverRef?.name).toBe("alpha");
  });

  test("Restore button is disabled on Failed backups", async ({ page }) => {
    await page.goto("/backups");
    await page.waitForLoadState("domcontentloaded");

    const failedRow = page
      .locator("tr", { has: page.getByText("alpha-2026-05-06") });
    await expect(failedRow).toBeVisible();
    await expect(failedRow.getByRole("button", { name: /^restore$/i })).toBeDisabled();
  });
});
