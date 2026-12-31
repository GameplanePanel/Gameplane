import { test, expect } from "@playwright/test";
import { notLive, signIn } from "./_fixtures";

test.describe("live: custom theme contrast check", () => {
  test.skip(notLive, "live-only spec");

  // Nothing is saved: the check runs on the draft, so the shared profile is untouched.
  test("warns for an unreadable accent and surface pair, and not for a readable one", async ({ page }) => {
    await signIn(page);
    await page.goto("/settings/theme");
    await page.getByRole("radiogroup", { name: "Preset theme" }).getByText("Custom colors", { exact: true }).click();
    const surface = page.getByRole("textbox", { name: "Surface tone hex value" });
    const accent = page.getByRole("textbox", { name: "Primary accent hex value" });
    await expect(surface).toBeEnabled();
    await surface.fill("#101010");
    await surface.press("Enter");
    await accent.fill("#202020");
    await accent.press("Enter");

    const warning = page.getByRole("alert").filter({ hasText: "Contrast guard" });
    await expect(page.getByText(/Contrast 1\.\d:1 — Fails WCAG AA/)).toBeVisible();
    await expect(warning).toContainText("fails WCAG AA");

    await accent.fill("#ffffff");
    await accent.press("Enter");
    await expect(page.getByText(/— Passes WCAG AA/)).toBeVisible();
    await expect(warning).toHaveCount(0);
  });
});
