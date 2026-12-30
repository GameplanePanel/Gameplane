import { test, expect } from "@playwright/test";
import { notLive, signIn } from "./_fixtures";

test.describe("live: DNS zones with the DNS layer off", () => {
  test.skip(notLive, "live-only spec");

  test("Admin says DNS publishing is off and offers no way to add a zone", async ({ page }) => {
    await signIn(page);
    await page.goto("/admin?section=dnsZones");
    await expect(page.getByText("DNS publishing is not enabled")).toBeVisible({ timeout: 20_000 });
    await expect(page.getByText(/DNS add-on is not installed/)).toBeVisible();
    await expect(page.getByRole("button", { name: /add zone/i })).toHaveCount(0);
  });
});
