import { test, expect, type Page } from "@playwright/test";
import { LoginPage } from "../pages/LoginPage";
import { expectPhoneDialog } from "../pages/phoneDialog";

// Create-server wizard. Mock mode walks the four-step wizard against
// MSW handlers; live mode is skipped because the wizard creates real
// CRDs and we don't want this spec to leave debris on the cluster (the
// dedicated live spec under live/ owns end-to-end create+cleanup).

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

test.describe("create-server wizard", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "live mode is covered by specs/live/createAndCleanupServer.spec.ts",
  );

  test.beforeEach(async ({ page }) => {
    await loginIfNeeded(page);
  });

  test("walks step 1 → step 2 → step 4 and submits", async ({ page }) => {
    await page.goto("/servers/new");
    await page.waitForLoadState("domcontentloaded");
    await expect(page.getByText(/new game server/i)).toBeVisible();

    // Step 1: Pick a template. The first MSW template has displayName
    // "Minecraft (Vanilla)" — clicking the card selects it. Continue
    // unlocks once a card is selected.
    const continueBtn = page.getByRole("button", { name: /continue/i });
    await expect(continueBtn).toBeDisabled();
  await expectPhoneDialog(page.getByRole("dialog"));

    await page.getByRole("button", { name: /minecraft \(vanilla\)/i }).click();
    await expect(continueBtn).toBeEnabled();
    await continueBtn.click();

    // Step 2: Configure. Empty name fails validation; the page surfaces
    // the reason in data-testid="step-reason" and disables Continue.
    await expect(page.locator('[data-testid="step-reason"]')).toBeVisible();
    await page.getByPlaceholder(/mc-hardcore/i).fill("e2e-mock-srv");

    // Step 3: Network — defaults are fine. Click through.
    await continueBtn.click(); // configure → network
    await continueBtn.click(); // network → review

    // Step 4: Review shows the row table; submit creates the server and
    // navigates to /servers/<name>.
    const createBtn = page.getByRole("button", { name: /create server/i });
    const apiCall = page.waitForRequest(
      (req) => new URL(req.url()).pathname === "/servers" && req.method() === "POST",
    );
    await createBtn.click();
    const requestURL = new URL((await apiCall).url());
    expect(requestURL.searchParams.get("cluster") ?? "local").toBe("local");
    expect(requestURL.searchParams.get("namespace")).toBe("gameplane-games");

    // The canonical link retains the exact placement used by creation.
    await page.waitForURL((url) => url.pathname === "/servers/e2e-mock-srv", { timeout: 10_000 });
    const detailURL = new URL(page.url());
    expect(detailURL.searchParams.get("cluster")).toBe("local");
    expect(detailURL.searchParams.get("ns")).toBe("gameplane-games");
    expect(detailURL.searchParams.get("uid")).toBe("local/gameplane-games/e2e-mock-srv");
  });

  test("rejects an invalid kubernetes name", async ({ page }) => {
    await page.goto("/servers/new");
    await page.getByRole("button", { name: /minecraft \(vanilla\)/i }).click();
    await page.getByRole("button", { name: /continue/i }).click();

    // Uppercase isn't a valid k8s DNS label. Continue must stay disabled
    // and step-reason must explain why.
    await page.getByPlaceholder(/mc-hardcore/i).fill("Bad_Name");
    const reason = page.locator('[data-testid="step-reason"]');
    await expect(reason).toBeVisible();
    await expect(reason).toContainText(/lowercase|name/i);
    await expect(page.getByRole("button", { name: /continue/i })).toBeDisabled();
  });

  for (const [answer, title, other] of [
    ["complete", "No game templates", "No available cluster"],
    ["partial", "No available cluster", "No game templates"],
  ]) {
    test(`explains a cluster without game templates after a ${answer} answer`, async ({ page }) => {
      await page.context().addCookies([
        { name: "e2e_no_templates", value: answer, url: "http://localhost:5173" },
      ]);
      await page.goto("/servers/new");
      await expect(page.getByText(title, { exact: true })).toBeVisible();
      await expect(page.getByText(other, { exact: true })).toHaveCount(0);
      await expect(page.getByRole("button", { name: /continue/i })).toHaveCount(0);
    });
  }
});
