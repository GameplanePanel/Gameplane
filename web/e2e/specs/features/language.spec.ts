import { test, expect, type Browser, type Page } from "@playwright/test";
import { apiSend } from "../live/_seed";
import { mustSend, notLive, signIn, stamp } from "./_fixtures";

test.describe("live: instance default language and translated server errors", () => {
  test.skip(notLive, "live-only spec");
  test.describe.configure({ mode: "serial" });

  const tokenName = `e2e-dup-${stamp()}`;

  // No language choice, no stored one, and a browser language we do not ship.
  async function loginPageLang(browser: Browser): Promise<string | null> {
    const context = await browser.newContext({ locale: "ja-JP", storageState: { cookies: [], origins: [] } });
    try {
      const page = await context.newPage();
      await page.goto("/login");
      await expect(page.locator("html")).toHaveAttribute("data-i18n-loaded", /.*/);
      await expect(page.getByRole("textbox").first()).toBeVisible();
      return await page.locator("html").getAttribute("lang");
    } finally {
      await context.close();
    }
  }

  // General and Language cards each have their own Save; Language comes last.
  async function setDefault(page: Page, option: string) {
    await page.goto("/admin?section=general");
    await page.getByRole("button", { name: /Default language/ }).click();
    await page.getByRole("option", { name: option }).click();
    const saved = page.waitForResponse((r) => r.request().method() !== "GET" && r.url().includes("i18n"));
    await page.getByRole("button", { name: "Save changes" }).last().click();
    expect((await saved).ok()).toBe(true);
  }

  test("the default the admin picks changes the dashboard for an undecided visitor", async ({ page, browser }) => {
    await signIn(page);
    expect(await loginPageLang(browser)).toBe("en");
    await setDefault(page, "Français");
    try {
      await expect.poll(() => loginPageLang(browser), { timeout: 30_000 }).toBe("fr");
    } finally {
      await setDefault(page, "English");
    }
    await expect.poll(() => loginPageLang(browser), { timeout: 30_000 }).toBe("en");
  });

  test("a server error is shown in the user's language", async ({ page, request }) => {
    await signIn(page);
    const made = await mustSend(request, "POST", "/users/me/mcp-tokens", { name: tokenName, expiresInDays: 30 });
    const { id } = (await made.json()) as { id: number };
    try {
      await mustSend(request, "PUT", "/users/me/language", { language: "fr" });
      await page.goto("/settings/mcp-tokens");
      await expect(page.locator("html")).toHaveAttribute("lang", "fr");
      await page.getByRole("button", { name: "Créer un jeton" }).first().click();
      const dialog = page.getByRole("dialog", { name: "Créer un jeton MCP" });
      await dialog.getByRole("textbox", { name: "Nom" }).fill(tokenName);
      await dialog.getByRole("button", { name: "Créer", exact: true }).click();
      await expect(dialog.getByRole("alert")).toContainText("un jeton portant ce nom existe déjà");
    } finally {
      await apiSend(request, "PUT", "/users/me/language", { language: null });
      await apiSend(request, "DELETE", `/users/me/mcp-tokens/${id}`);
    }
  });
});
