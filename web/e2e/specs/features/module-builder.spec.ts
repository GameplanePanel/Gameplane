import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { gunzipSync } from "node:zlib";
import { apiSend } from "../live/_seed";
import { mustSend, notLive, signIn, stamp } from "./_fixtures";

test.describe("live: module builder", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const source = `e2e-build-src-${id}`;
  const name = `e2e-built-${id}`;
  // The builder accepts only an image pinned by digest; nothing here pulls it.
  const image = `busybox:1.36@sha256:${"0".repeat(64)}`;

  test.beforeAll(async ({ request }) => {
    await mustSend(request, "POST", "/modules/sources", { name: source, type: "upload" });
  });

  test.afterAll(async ({ request }) => {
    await apiSend(request, "DELETE", `/modules/sources/${source}/upload/${name}`);
    await apiSend(request, "DELETE", `/modules/sources/${source}`);
  });

  test("builds, validates, downloads and publishes a module", async ({ page }) => {
    test.setTimeout(240_000);
    await signIn(page);
    await page.goto("/modules");
    await page.getByRole("button", { name: "Create module" }).click();
    const dialog = page.getByRole("dialog").filter({ hasText: "Create game module" });
    const next = dialog.getByRole("button", { name: "Continue to Container & Ports" });
    const moduleName = dialog.getByRole("textbox", { name: /Module Name/ });

    await moduleName.fill("Not A Label");
    await expect(dialog.getByText("Must be lowercase alphanumeric with hyphens")).toBeVisible();
    await moduleName.fill(name);
    await expect(dialog.getByText(/Valid DNS-1123 label/)).toBeVisible();
    await dialog.getByRole("textbox", { name: "Display Name" }).fill(`Built ${id}`);
    await next.click();
    await dialog.getByRole("textbox", { name: /Container Image/ }).fill(image);
    await dialog.getByRole("button", { name: "Continue to Review & Export" }).click();
    await expect(dialog.getByText("Module Validated Cleanly")).toBeVisible({ timeout: 30_000 });

    const downloading = page.waitForEvent("download");
    await dialog.getByRole("button", { name: "Download .tar.gz" }).click();
    const download = await downloading;
    expect(download.suggestedFilename()).toBe(`${name}.tar.gz`);
    const tar = gunzipSync(await readFile(await download.path())).toString("utf8");
    for (const part of ["module.yaml", "template.yaml", `name: ${name}`, image]) {
      expect(tar).toContain(part);
    }

    await dialog.getByRole("button", { name: /Cluster destination source/ }).click();
    await page.getByRole("option", { name: source }).click();
    const publish = dialog.getByRole("button", { name: "Install to Cluster" });
    await expect(publish).toBeEnabled({ timeout: 30_000 });
    await publish.click();
    await expect(dialog).toBeHidden({ timeout: 30_000 });

    await expect(async () => {
      await page.reload();
      await page.getByRole("textbox", { name: "Search modules" }).fill(id);
      await expect(page.getByTestId("modules-grid")).toContainText(`Built ${id}`, { timeout: 5_000 });
    }).toPass({ timeout: 120_000 });
  });
});
