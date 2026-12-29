import { test, expect, type APIRequestContext, type Page } from "@playwright/test";
import { apiSend, seedHeaders, writeWithBudget } from "../live/_seed";
import { tarGz } from "./_bundle";
import { mustSend, notLive, signIn, stamp } from "./_fixtures";

test.describe("live: module catalog states, install wizard text and translations", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const source = `e2e-up-${id}`;
  const good = `e2e-mod-${id}`;
  const broken = `e2e-bad-${id}`;
  const title = `Features Module ${id}`;
  const translated = `Module traduit ${id}`;

  function bundle(name: string, displayName: string, version: string, extra: string[] = []): Buffer {
    return tarGz({
      [`${name}/module.yaml`]: [
        "apiVersion: gameplane.local/module/v1", `name: ${name}`, `displayName: ${displayName}`,
        `version: ${version}`, "game: busybox", "",
      ].join("\n"),
      [`${name}/template.yaml`]: [
        "apiVersion: gameplane.local/v1alpha1", "kind: GameTemplate", "metadata:", `  name: ${name}`, "spec:",
        `  displayName: ${displayName}`, "  game: busybox", `  version: "${version}"`, "  image: busybox:1.36",
        '  command: ["sleep", "100000"]', ...extra, "",
      ].join("\n"),
      [`${name}/locales/fr.json`]: JSON.stringify({ "template.displayName": { defaultMessage: translated } }),
    });
  }

  async function upload(request: APIRequestContext, body: Buffer) {
    const res = await writeWithBudget(async () => request.post(`/modules/sources/${source}/upload`, {
      headers: { ...(await seedHeaders(request)), "Content-Type": "application/gzip" },
      data: body,
    }));
    expect(res.status(), await res.text().catch(() => "")).toBe(201);
  }

  const card = (page: Page, name: string) => page.getByTestId("modules-grid").locator("> *").filter({ hasText: name });

  test.beforeAll(async ({ request }) => {
    await mustSend(request, "POST", "/modules/sources", { name: source, type: "upload" });
    await upload(request, bundle(good, title, "1.0.0"));
    // Accepted by the upload, refused by the CRD when the operator applies it.
    await upload(request, bundle(broken, `Broken ${id}`, "1.0.0", ["  consoleMode: bogus"]));
  });

  test.afterAll(async ({ request }) => {
    await apiSend(request, "PUT", "/users/me/language", { language: null });
    for (const name of [good, broken]) {
      await apiSend(request, "DELETE", `/modules/${name}`);
      await apiSend(request, "DELETE", `/modules/sources/${source}/upload/${name}`);
    }
    await apiSend(request, "DELETE", `/modules/sources/${source}`);
  });

  test("a module goes from available to installed to upgradable, and a bad one shows as failed", async ({ page, request }) => {
    test.setTimeout(420_000);
    await signIn(page);
    await page.goto("/modules");
    const search = page.getByRole("textbox", { name: "Search modules" });
    await search.fill(id);
    await expect(card(page, title)).toContainText("available", { timeout: 90_000 });

    const install = async (name: string) => {
      await card(page, name).getByRole("button", { name: "Install", exact: true }).click();
      const dialog = page.getByRole("dialog");
      await expect(dialog.getByRole("heading", { name: `Install ${name}` })).toBeVisible();
      await dialog.getByRole("button", { name: "Install", exact: true }).click();
      await expect(dialog).toBeHidden();
    };
    await install(title);
    await expect(card(page, title)).toContainText("installed", { timeout: 120_000 });
    await expect(card(page, title).getByRole("button", { name: "Uninstall" })).toBeVisible();

    await upload(request, bundle(good, title, "1.1.0"));
    await expect(async () => {
      await page.reload();
      await search.fill(id);
      await expect(card(page, title)).toContainText("v1.1.0 available", { timeout: 5_000 });
    }).toPass({ timeout: 120_000 });
    await expect(card(page, title).getByRole("button", { name: "Upgrade" })).toBeVisible();

    await install(`Broken ${id}`);
    await expect(card(page, `Broken ${id}`)).toContainText("failed", { timeout: 120_000 });
    await expect(card(page, `Broken ${id}`)).toContainText(/consoleMode/i);
  });

  test("the installed module's translation is what a French user sees", async ({ page, request }) => {
    await signIn(page);
    await page.goto("/servers/new?cluster=local&ns=gameplane-games");
    // Positive control: English shows the bundle's own name.
    await expect(page.getByRole("button", { name: title })).toBeVisible({ timeout: 30_000 });
    await mustSend(request, "PUT", "/users/me/language", { language: "fr" });
    await page.reload();
    await expect(page.locator("html")).toHaveAttribute("lang", "fr");
    await expect(page.getByRole("button", { name: translated })).toBeVisible({ timeout: 30_000 });
    await mustSend(request, "PUT", "/users/me/language", { language: null });
  });
});
