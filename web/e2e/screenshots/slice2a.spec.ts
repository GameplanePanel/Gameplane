import { test, expect, type Page } from "@playwright/test";

// T086 (specs/done_014-heroui-web-rebuild/tasks.md): Slice 2a — Servers list +
// Server Detail core tabs. Screenshot verification tests for the HeroUI
// rebuild, capturing the design frames listed in
// specs/done_014-heroui-web-rebuild/contracts/component-map.md /
// assets/design-export/MANIFEST.md's "Incremental export — Slice 2a" section at
// 1440px, for comparison against assets/design-export/screenshots/<id>.png per
// contracts/screen-verification.md.
//
// Mirrors slice1.spec.ts's structure (viewport, capture() helper, id-named
// PNGs) and is selected the same way — only when GAMEPLANE_SCREENSHOTS=1
// (via playwright.config.ts's grep/grepInvert on the @screenshots tag).
//
// The five Overview state variants (idle armed / asleep / never sleeps /
// PVC provisioning failed) and the running baseline need named, stateful
// GameServer fixtures — screenshotServers (web/src/test/screenshotData.ts)
// is the enriched dataset the mock worker serves when
// localStorage["gameplane-e2e-dataset"] === "screenshots" (see
// browser-msw.ts). Three of those fixtures (test-server-06/07/08) were
// added by this task — additively — because no existing fixture covered
// idle-armed, never-sleeps, or PVC-provisioning-failed.

import { capture, captureLocator } from "./capture";

// Selects the enriched screenshot dataset before the app's first fetch.
async function useScreenshotDataset(page: Page): Promise<void> {
  await page.addInitScript(() => {
    try {
      window.localStorage.setItem("gameplane-e2e-dataset", "screenshots");
    } catch {
      // localStorage unavailable (sandboxed) — falls back to default handlers.
    }
  });
}

async function clickTab(page: Page, name: string): Promise<void> {
  const tab = page.getByRole("tab", { name: new RegExp(`^${name}$`, "i") });
  await expect(tab).toBeVisible({ timeout: 10_000 });
  await tab.click();
}

async function useRestrictedServerAccess(page: Page, events: boolean): Promise<void> {
  await page.addInitScript((maySeeEvents) => {
    const fetchFromNetwork = window.fetch.bind(window);
    const actions = ["logs.live", "logs.history", "logs.download", "files.list", "content.view", "players.count", "backups.view"];
    if (maySeeEvents) actions.push("events.view");
    window.fetch = async (resource, options) => {
      const request = new Request(resource, options);
      const path = new URL(request.url).pathname;
      if (path === "/servers/mc-survival/access/preview" && request.method === "POST") {
        const preview = await request.json() as { requests: { action: string }[] };
        return Response.json(preview.requests.map(({ action }) => ({ status: actions.includes(action) ? "permitted" : "denied" })));
      }
      const response = await fetchFromNetwork(request);
      if (path !== "/servers/mc-survival/access" || !response.ok) return response;
      const access = await response.json() as object;
      return Response.json({
        ...access,
        availableActions: actions,
        canConsole: false,
        fullSettings: true,
        capture: { read: false, enabled: true, enable: false, disable: false, start: false },
      });
    };
  }, events);
}

test.describe("Slice 2a: Servers + core tabs (Desktop — 1440x900) @screenshots", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: "dark",
  });

  test.beforeEach(async ({ context, page }) => {
    await context.clearCookies();
    await useScreenshotDataset(page);
  });

  test("F9pUrx: Servers — list", async ({ page }) => {
    await page.goto("/servers");
    await expect(page.getByRole("heading", { name: /^servers$/i })).toBeVisible();
    await expect(page.getByRole("link", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await page.waitForTimeout(200);
    await capture(page, "F9pUrx");
  });

  test("EZFW0: Server Detail — Overview (running)", async ({ context, page }) => {
    await context.addCookies([
      { name: "e2e_server_variant", value: "shared-storage", domain: "localhost", path: "/" },
    ]);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await expect(page.getByText("Connection")).toBeVisible();
    await expect(page.getByText("Recent events")).toBeVisible();
    await page.waitForTimeout(200);
    await expect(page.getByText("3.7 GB", { exact: true })).toBeVisible();
    await expect(page.getByText("30Gi requested", { exact: true })).toBeVisible();
    await capture(page, "EZFW0");
  });

  test("Hy9r0: Server Detail — Overview (Idle armed)", async ({ context, page }) => {
    await context.addCookies([
      { name: "e2e_server_variant", value: "idle", domain: "localhost", path: "/" },
    ]);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    // ServerSleepCard's "counting down" state (spec.idle.enabled, status.idle.emptySince set).
    await expect(page.getByText("Counting down")).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText("Empty since")).toBeVisible();
    await page.waitForTimeout(200);
    await capture(page, "Hy9r0");
  });

  test("TE2jI: Server Detail — Overview (Asleep)", async ({ context, page }) => {
    await context.addCookies([
      { name: "e2e_server_variant", value: "asleep", domain: "localhost", path: "/" },
    ]);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await expect(page.getByText("Asleep", { exact: true }).first()).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText("Asleep since")).toBeVisible();
    await page.waitForTimeout(200);
    await expect(page.getByText("30Gi requested", { exact: true })).toBeVisible();
    await capture(page, "TE2jI");
  });

  test("IzuY2: Server Detail — Overview (Never sleeps)", async ({ context, page }) => {
    await context.addCookies([
      { name: "e2e_server_variant", value: "never-sleeps", domain: "localhost", path: "/" },
    ]);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    // ServerSleepCard's neverSleeps warning banner.
    await expect(page.getByText("Will never sleep")).toBeVisible({ timeout: 10_000 });
    await page.waitForTimeout(200);
    await capture(page, "IzuY2");
  });

  test("o4LH8W: Server Detail — Overview (PVC Provisioning Failed)", async ({ context, page }) => {
    await context.addCookies([
      { name: "e2e_server_variant", value: "pvc-failed", domain: "localhost", path: "/" },
    ]);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await clickTab(page, "Overview");
    // Overview.tsx's provisioning-failure warning banner (matches condition
    // reason "PVCProvisioningFailed" against /Provisioning|Storage|PVC/).
    await expect(page.getByText(/waiting on storage/i)).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText(/PVCProvisioningFailed/)).toBeVisible();
    await page.waitForTimeout(200);
    const stopButtons = page.getByRole("button", { name: "Stop", exact: true });
    await expect(stopButtons).toHaveCount(2);
    await expect(stopButtons.first()).toBeEnabled();
    await expect(stopButtons.last()).toBeEnabled();
    const restartButtons = page.getByRole("button", { name: "Restart", exact: true });
    await expect(restartButtons).toHaveCount(2);
    await expect(restartButtons.first()).toBeDisabled();
    await expect(restartButtons.last()).toBeDisabled();
    await capture(page, "o4LH8W");
  });

  test("P08Uw: Server Detail — Overview events", async ({ page }) => {
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "Recent events" })).toBeVisible({ timeout: 10_000 });
    await expect(page.getByRole("tab", { name: "Events", exact: true })).toHaveCount(0);
    await expect(page.getByText(/successfully pulled image/i).first()).toBeVisible({
      timeout: 10_000,
    });
    await page.waitForTimeout(200);
    await capture(page, "P08Uw");
  });

  test("akr4I: Server Detail — Overview without Events or Capture access", async ({ page }) => {
    await useRestrictedServerAccess(page, false);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("tab", { name: "Overview" })).toHaveAttribute("aria-selected", "true");
    await expect(page.getByRole("heading", { name: "Recent events" })).toHaveCount(0);
    await expect(page.getByRole("tab", { name: "Capture", exact: true })).toHaveCount(0);
    await capture(page, "akr4I");
  });

  test("Xn5ns: Server Detail — Console", async ({ page }) => {
    await page.goto("/servers/mc-survival");
    await clickTab(page, "Console");
    await expect(page.getByRole("heading", { name: "Recent pod output" })).toBeVisible();
    await expect(page.getByText("LIVE", { exact: true })).toBeVisible({ timeout: 15_000 });
    await expect(page.getByText(/Starting minecraft server version/i).first()).toBeVisible();
    await expect(page.getByRole("button", { name: "Send", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Load older" })).toHaveCount(0);
    await capture(page, "Xn5ns");
  });

  test("1131070046-4: Server Detail — Console (read-only output)", async ({ page }) => {
    await useRestrictedServerAccess(page, true);
    await page.goto("/servers/mc-survival");
    await clickTab(page, "Console");
    await expect(page.getByRole("heading", { name: "Recent pod output" })).toBeVisible();
    await expect(page.getByText("Read-only", { exact: true })).toBeVisible();
    await expect(page.getByText(/Starting minecraft server version/i).first()).toBeVisible({ timeout: 15_000 });
    await expect(page.getByRole("button", { name: "Send", exact: true })).toHaveCount(0);
    await capture(page, "1131070046-4");
  });

  test("kPmoo: Server Detail — Logs", async ({ page }) => {
    await page.goto("/servers/mc-survival");
    await clickTab(page, "Logs");
    const live = page.getByText(/Starting minecraft server version/i).first();
    await expect(live).toBeVisible({ timeout: 15_000 });
    const earlier = page.getByRole("button", { name: "Earlier output" });
    await expect(earlier).toHaveAttribute("aria-expanded", "false");
    await expect(page.getByText(/Server empty for 60 seconds/i)).toBeVisible();
    await capture(page, "kPmoo");
    await earlier.click();
    await expect(page.getByText("[Server thread/INFO] Preparing level world", { exact: true })).toBeVisible();
    const older = page.getByRole("button", { name: "Load older" });
    await expect(older).toBeEnabled();
    await older.click();
    const history = page.locator("pre").filter({ hasText: "[Server thread/INFO] Loading properties" });
    await expect(history).toHaveText("[Server thread/INFO] Loading properties\n[Server thread/INFO] Preparing level world");
    await expect(older).toHaveCount(0);
    await expect(live).toBeVisible();
  });

  test("FtdkI: Server Detail — Logs (Failed)", async ({ context, page }) => {
    await context.addCookies([
      { name: "e2e_server_variant", value: "failed", domain: "localhost", path: "/" },
    ]);
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await clickTab(page, "Logs");
    await expect(page.getByText(/The server failed to start/i).first()).toBeVisible({ timeout: 10_000 });
    await page.waitForTimeout(500);
    await capture(page, "FtdkI");
  });

  test("Burtr: Server Detail — Files", async ({ page }) => {
    await page.goto("/servers/mc-survival");
    await clickTab(page, "Files");
    await page.getByRole("button", { name: "Expand /logs" }).click();
    await expect(page.getByRole("button", { name: "latest.log", exact: true })).toBeVisible();
    for (const name of ["eula.txt", "server.properties"]) {
      await page.getByRole("checkbox", { name: "Select /" + name, exact: true }).check();
      await page.getByRole("button", { name, exact: true }).click();
      await expect(page.getByRole("button", { name: "Close /" + name, exact: true })).toBeVisible();
    }
    await expect(page.getByText("2 selected", { exact: true })).toBeVisible();
    await expect(page.locator(".monaco-editor .view-line").first()).toContainText("#Minecraft server properties");
    await capture(page, "Burtr");
  });

  test("o1uEP: Create ZIP dialog", async ({ page }) => {
    await page.addInitScript(() => { localStorage.setItem("gameplane-theme", "light"); });
    await page.goto("/servers/mc-survival");
    await clickTab(page, "Files");
    await page.getByRole("checkbox", { name: "Select /eula.txt", exact: true }).check();
    await page.getByRole("button", { name: "Create ZIP", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Create ZIP", exact: true });
    const filename = dialog.getByRole("textbox", { name: "Archive filename (.zip)", exact: true });
    await expect(dialog.getByRole("button", { name: "Create", exact: true })).toBeDisabled();
    await filename.click();
    await captureLocator(page, "o1uEP", dialog);
    await filename.fill("selected.zip");
    await expect(dialog.getByRole("button", { name: "Create", exact: true })).toBeEnabled();
  });

  test("dPP50: Server Detail — Players", async ({ page }) => {
    await page.goto("/servers/mc-survival");
    await clickTab(page, "Players");
    // makePlayers() fixture's roster renders once the tab's query resolves.
    await expect(page.getByRole("heading", { name: /online/i })).toBeVisible({
      timeout: 10_000,
    });
    await page.waitForTimeout(200);
    await capture(page, "dPP50");
  });
});
