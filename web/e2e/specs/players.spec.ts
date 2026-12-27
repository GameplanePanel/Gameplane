import { test, expect, type Page } from "@playwright/test";
import { LoginPage } from "../pages/LoginPage";
import { ServerDetailPage } from "../pages/ServerDetailPage";

// A roster and Kick grant on one server, with no adjacent moderation rights.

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

test.describe("players tab", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "kick/ban actions on a live agent mutate real player state; mock mode is the safe path",
  );

  test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("gameplane-e2e-dataset", "moderation"));
    await loginIfNeeded(page);
  });

  test("renders the online list from /players", async ({ page }) => {
    const serverDetail = new ServerDetailPage(page);
    await serverDetail.goto("alpha");
    await page.waitForLoadState("domcontentloaded");

    const tabNav = page.getByRole("tablist", { name: /Server detail tabs/i });
    await tabNav.getByRole("tab", { name: /^players$/i }).click();

    await expect(page.getByText("Alice", {exact:true})).toBeVisible();
    await expect(page.getByRole("button", {name:"Kick"})).toBeEnabled();
    await expect(page.getByRole("button", {name:/ban|unban/i})).toHaveCount(0);
  });

  test("Kick action POSTs to /players/kick", async ({ page }) => {
    const serverDetail = new ServerDetailPage(page);
    await serverDetail.goto("alpha");
    await page.waitForLoadState("domcontentloaded");
    const tabNav = page.getByRole("tablist", { name: /Server detail tabs/i });
    await tabNav.getByRole("tab", { name: /^players$/i }).click();

    // Wait for the player list to load — the per-player Kick action is an
    // icon button whose accessible name comes from its title="Kick".
    const kickBtn = page.getByRole("button", { name: /^kick$/i }).first();
    await expect(kickBtn).toBeVisible({ timeout: 10_000 });

    const kicked = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === "/servers/alpha/players/kick" && req.method() === "POST",
    );
    await kickBtn.click();
    // The Kick button opens an inline confirm panel (a plain div, not a
    // role=dialog). Its confirm button is the only button with the
    // visible text "Kick" — the trigger above is icon-only. Clicking it
    // fires the POST.
    await page.getByRole("button").filter({ hasText: /^Kick$/ }).click();
    const request = await kicked;
    expect(request.postDataJSON()).toEqual({target:"kick-alice"});
    expect(await request.headerValue("X-Gameplane-Server-UID")).toBe("alpha-id");
    const requestURL = new URL(request.url());
    expect(requestURL.searchParams.get("cluster") ?? "local").toBe("local");
    expect(requestURL.searchParams.get("namespace")).toBe("gameplane-games");
  });
});
