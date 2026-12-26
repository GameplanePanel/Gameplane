import { test, expect, type Page } from "@playwright/test";
import { capture } from "./capture";

// All-Screens: Screenshot verification for remaining 22 uncovered design frames.
// These tests capture screens that weren't covered by prior slices, including
// light theme variants, Settings sub-tabs, Mods and Capture tabs, and their
// associated dialogs. Mirrors slice2a/2b structure and is selected via
// GAMEPLANE_SCREENSHOTS=1 (playwright.config.ts grep/grepInvert on @screenshots tag).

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

async function setTheme(page: Page, theme: "light" | "dark"): Promise<void> {
  await page.addInitScript((t: string) => {
    try {
      window.localStorage.setItem("gameplane-theme", t);
    } catch {
      // localStorage unavailable
    }
  }, theme);
}

// Light theme login test
test.describe("All-Screens: Light theme variants (Desktop — 1440x900) @screenshots", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: "light",
  });

  test("gX7um: Login (Light)", async ({ page }) => {
    await setTheme(page, "light");
    await page.goto("/login");
    await page.waitForLoadState("domcontentloaded");
    
    // Verify the form is visible
    const usernameInput = page.getByRole("textbox", { name: /email or username/i });
    const passwordInput = page.locator('input[name="password"]');
    await expect(usernameInput).toBeVisible();
    await expect(passwordInput).toBeVisible();
    
    await usernameInput.fill("admin");
    await passwordInput.fill("kestrel-admin-dev");
    await passwordInput.blur();
    
    await capture(page, "gX7um");
  });
});

// Light theme authenticated screens
test.describe("All-Screens: Light theme authenticated (Desktop — 1440x900) @screenshots", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: "light",
  });

  test.beforeEach(async ({ page }) => {
    await setTheme(page, "light");
    await useScreenshotDataset(page);
  });

  test("oyoTs: Dashboard Home (Light)", async ({ page }) => {
    await page.goto("/");
    await page.waitForLoadState("networkidle");
    
    // Wait for the layout to fully load
    await expect(page.locator('nav[aria-label="Primary"]')).toBeVisible({ timeout: 5000 });
    await expect(page.locator("main")).toBeVisible();
    
    await page.waitForTimeout(200);
    await capture(page, "oyoTs");
  });

  test("zFiOW: Servers (Light)", async ({ page }) => {
    await page.goto("/servers");
    await expect(page.getByRole("heading", { name: /^servers$/i })).toBeVisible();
    await expect(page.getByRole("link", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await page.waitForTimeout(200);
    await capture(page, "zFiOW");
  });

  test("sSISK: Server Detail — Overview (Light)", async ({ page }) => {
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({
      timeout: 10_000,
    });
    await expect(page.getByText("Connection")).toBeVisible();
    await page.waitForTimeout(200);
    await capture(page, "sSISK");
  });
});

// Mobile light theme
test.describe("All-Screens: Mobile light theme (390x844) @screenshots", () => {
  test.use({
    viewport: { width: 390, height: 844 },
    deviceScaleFactor: 2,
    colorScheme: "light",
  });

  test.beforeEach(async ({ page }) => {
    await setTheme(page, "light");
    await useScreenshotDataset(page);
  });

  test("DWztv: Mobile — Servers (Light)", async ({ page }) => {
    await page.goto("/servers");
    
    // Verify the topbar hamburger is present
    await expect(page.getByRole("button", { name: /open navigation/i })).toBeVisible();
    await expect(page.locator("main")).toBeVisible();
    
    await page.waitForTimeout(200);
    await capture(page, "DWztv");
  });
});

// Settings tabs
test.describe("All-Screens: Settings tabs (Desktop — 1440x900) @screenshots", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: "dark",
  });

  test.beforeEach(async ({ page }) => {
    await useScreenshotDataset(page);
  });

  async function openSetting(page: Page, section: string, server = "mc-survival") {
    await page.goto("/servers/" + server);
    await expect(page.getByRole("heading", { name: server })).toBeVisible({ timeout: 10_000 });
    await clickTab(page, "Settings");
    if (section !== "General") await clickTab(page, section);
    await expect(page.getByRole("tab", { name: section, exact: true })).toHaveAttribute("aria-selected", "true");
  }

  test("hLB9Z: Server Detail — Settings (root)", async ({ page }) => {
    await openSetting(page, "General");
    await expect(page.getByPlaceholder("Long-standing survival realm. Invite-only.")).toBeVisible();
    await capture(page, "hLB9Z");
  });

  test("E0ypH: Server Detail — Settings · Resources", async ({ page }) => {
    await openSetting(page, "Resources");
    await expect(page.getByRole("spinbutton", { name: "Memory value" })).toBeVisible();
    await capture(page, "E0ypH");
  });

  test("swxkJ: Server Detail — Settings · Version", async ({ page }) => {
    await openSetting(page, "Version");
    await expect(page.getByRole("heading", { name: "Game version", exact: true })).toBeVisible();
    await capture(page, "swxkJ");
  });

  test("ugDSa: Server Detail — Settings · Environment", async ({ page }) => {
    await openSetting(page, "Environment");
    await expect(page.getByRole("button", { name: "Add variable", exact: true })).toBeEnabled();
    await capture(page, "ugDSa");
  });

  test("i8wib: Server Detail — Settings · Danger zone", async ({ page }) => {
    await openSetting(page, "Danger Zone");
    await expect(page.getByRole("button", { name: "Transfer…", exact: true })).toBeEnabled();
    await expect(page.getByRole("button", { name: "Delete", exact: true })).toBeEnabled();
    await capture(page, "i8wib");
  });

  test("xCJlu: Server Detail — Settings · Share links", async ({ page }) => {
    await openSetting(page, "Share Links");
    const links = page.getByRole("grid", { name: "Share links" });
    const active = links.getByRole("row", { name: "share-1", exact: true });
    await expect(active.getByRole("switch")).toBeChecked();
    await expect(active.getByRole("button", { name: "Revoke" })).toBeEnabled();
    await expect(links.getByRole("row", { name: "share-2", exact: true })).toContainText("Expired");
    await capture(page, "xCJlu");
  });

  test("dQV9N: Server Detail — Settings · Share links (Empty)", async ({ page }) => {
    await openSetting(page, "Share Links", "test-server-no-shares");
    await expect(page.getByRole("heading", { name: "No share links yet" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Create link", exact: true }).last()).toBeEnabled();
    await expect(page.getByRole("button", { name: "Revoke", exact: true })).toHaveCount(0);
    await capture(page, "dQV9N");
  });
});

// Mods tabs — test-server-09 (template minecraft-modded, screenshotData.ts:196)
// declares capabilities.mods with an install allowlist AND a registry
// provider, so its Mods tab is the FileModsTab (list + "Install mod" ->
// in-tab InstallPage with Browse registry / From URL / Upload file modes).
// test-server-02 (valheim-default) also has mods, and was tried first by a
// prior attempt, but it makes no observable difference here — both templates
// render the same FileModsTab component. Kept on test-server-09 per the
// design frames, which show a minecraft-family server name ("mc-survival"
// in the Ss0Yr/V1VhGE exports) rather than test-server-02/Valheim.
//
// KhYNc ("Mods (by ID)") is NOT reachable with the current mock fixtures:
// its design frame (assets/design-export/screenshots/KhYNc.png) shows a distinct
// server "ark-island" running ModsByIdTab (Mods.tsx:56, gated on
// tmpl.spec.capabilities.mods.idList). No template in screenshotData.ts
// declares `idList` (grep confirms zero hits) and no "ark-island" server
// exists in screenshotServers — so no route in this build can render that
// component; FileModsTab (the only Mods UI any current fixture reaches) has
// no "by ID" mode at all. This is a fixture gap, not a selector problem —
// the KhYNc test below documents the attempt and its real failure rather
// than papering over it with a soft `if (isVisible)` capture of the wrong UI.
test.describe("All-Screens: Mods tabs (Desktop — 1440x900) @screenshots", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: "dark",
  });

  test.beforeEach(async ({ page }) => {
    await useScreenshotDataset(page);
  });

  test("KhYNc: Server Detail — Mods (by ID)", async ({ page }) => {
    await page.goto("/servers/ark-island?ns=gameplane-demo");
    await expect(page.getByRole("heading", { name: "ark-island" })).toBeVisible({
      timeout: 10_000,
    });
    await clickTab(page, "Mods");
    // ModsByIdTab renders for templates with capabilities.mods.idList.
    // ark-island uses minecraft-modlist template which declares idList,
    // so this test captures the ID-based mods editor (KhYNc design frame).
    // Scope on the template name to avoid false matches in instructions.
    const modListHeader = page.getByText(/Minecraft \(Mod List\)/i);
    await expect(modListHeader).toBeVisible({ timeout: 10_000 });

    await page.waitForTimeout(200);
    await capture(page, "KhYNc");
  });

  test("GayoL: Server Detail — Mods — Browse (added)", async ({ page }) => {
    await page.goto("/servers/test-server-09");
    await expect(page.getByRole("heading", { name: "test-server-09" })).toBeVisible({
      timeout: 10_000,
    });
    await clickTab(page, "Mods");

    const installButton = page.getByRole("button", { name: "Install mod" });
    await expect(installButton).toBeVisible({ timeout: 10_000 });
    await installButton.click();

    // canBrowse is true (registry declared) so "search" is the default mode
    // — Browse registry is already selected, matching the design frame.
    await expect(page.getByRole("heading", { name: /^install mods$/i })).toBeVisible({
      timeout: 10_000,
    });
    await expect(page.getByText(/browse a registry and install/i)).toBeVisible({
      timeout: 10_000,
    });
    // NOTE: the design frame (assets/design-export/screenshots/GayoL.png) shows
    // Modrinth/Minecraft results ("Fabric API", "Sodium", …), but the MSW
    // registry-search handler (src/test/handlers.ts) returns
    // screenshotRegistryProjects unconditionally regardless of provider —
    // that fixture is hardcoded to Thunderstore/Valheim mods
    // (BepInExPack_Valheim, Jotunn, …), so any server's Browse view shows
    // the same Valheim list. This is a fixture-data gap (mock isn't
    // provider-aware), not a rendering bug — assert on what actually
    // renders instead of the design's mod names.
    await expect(page.getByText("BepInExPack_Valheim")).toBeVisible({ timeout: 10_000 });

    await page.waitForTimeout(200);
    await capture(page, "GayoL");
  });

  test("Ss0Yr: Server Detail — Mods — Install mod (from URL)", async ({ page }) => {
    await page.goto("/servers/test-server-09");
    await expect(page.getByRole("heading", { name: "test-server-09" })).toBeVisible({
      timeout: 10_000,
    });
    await clickTab(page, "Mods");

    const installButton = page.getByRole("button", { name: "Install mod" });
    await expect(installButton).toBeVisible({ timeout: 10_000 });
    await installButton.click();

    const urlModeButton = page.getByRole("button", { name: "From URL", exact: true });
    await expect(urlModeButton).toBeVisible({ timeout: 10_000 });
    await urlModeButton.click();

    await expect(page.getByLabel(/download url/i)).toBeVisible({ timeout: 10_000 });
    await expect(page.getByPlaceholder(/mod\.jar/i)).toBeVisible({ timeout: 10_000 });

    await page.waitForTimeout(200);
    await capture(page, "Ss0Yr");
  });

  test("V1VhGE: Server Detail — Mods — Install mod (upload)", async ({ page }) => {
    await page.goto("/servers/test-server-09");
    await expect(page.getByRole("heading", { name: "test-server-09" })).toBeVisible({
      timeout: 10_000,
    });
    await clickTab(page, "Mods");

    const installButton = page.getByRole("button", { name: "Install mod" });
    await expect(installButton).toBeVisible({ timeout: 10_000 });
    await installButton.click();

    const uploadModeButton = page.getByRole("button", { name: "Upload file", exact: true });
    await expect(uploadModeButton).toBeVisible({ timeout: 10_000 });
    await uploadModeButton.click();

    await expect(page.getByText(/drop a mod file here/i)).toBeVisible({ timeout: 10_000 });

    await page.waitForTimeout(200);
    await capture(page, "V1VhGE");
  });
});

// Capture tab tests
test.describe("All-Screens: Capture tab (Desktop — 1440x900) @screenshots", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: "dark",
  });

  test.beforeEach(async ({ page }) => {
    await useScreenshotDataset(page);
  });

  test("Bbnga: Server Detail — Overview (Capture disabled)", async ({ page }) => {
    await page.goto("/servers/test-server-capture-disabled");
    await expect(page.getByRole("heading", { name: "test-server-capture-disabled" })).toBeVisible({
      timeout: 10_000,
    });

    await expect(page.getByRole("tab", { name: "Overview" })).toHaveAttribute("aria-selected", "true");
    await expect(page.getByRole("tab", { name: "Capture", exact: true })).toHaveCount(0);

    await page.waitForTimeout(200);
    await capture(page, "Bbnga");
  });

  async function openCapture(page: Page, variant?: "list" | "running") {
    if (variant) {
      // One minute into the running capture, before the completed files expire.
      await page.clock.setFixedTime(new Date("2026-09-13T12:31:00Z"));
      await page.addInitScript(value => {
        document.cookie = "e2e_capture_variant=" + value + "; path=/";
      }, variant);
    }
    await page.goto("/servers/mc-survival");
    await expect(page.getByRole("heading", { name: "mc-survival" })).toBeVisible({ timeout: 10_000 });
    await clickTab(page, "Capture");
    await expect(page.getByRole("tab", { name: "Capture", exact: true })).toHaveAttribute("aria-selected", "true");
  }

  async function openStartDialog(page: Page) {
    await openCapture(page);
    await page.getByRole("button", { name: "Start Capture", exact: true }).click();
    const modal = page.getByRole("dialog", { name: "Start Capture" });
    await expect(modal).toBeVisible({ timeout: 5000 });
    await expect(modal.getByLabel("Packet Filter")).toBeVisible();
    return modal;
  }

  test("dBILX: Server Detail — Capture (Empty)", async ({ page }) => {
    await openCapture(page);
    await expect(page.getByText("No captures yet.", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Start Capture", exact: true })).toBeEnabled();
    await capture(page, "dBILX");
  });

  test("O08uaD: Server Detail — Capture — Start capture", async ({ page }) => {
    await openStartDialog(page);
    await capture(page, "O08uaD");
  });

  test("b4eaUf: Server Detail — Capture — Start capture (Invalid filter)", async ({ page }) => {
    const modal = await openStartDialog(page);
    await modal.getByLabel("Packet Filter").fill("tcp prot 8080 foo");
    await modal.getByRole("button", { name: "Start Capture" }).click();
    await expect(modal.getByRole("alert")).toBeVisible({ timeout: 5000 });
    await expect(modal.getByRole("alert")).toContainText("Invalid BPF filter syntax");
    await expect(modal.getByRole("button", { name: "Start Capture" })).toBeDisabled();
    await capture(page, "b4eaUf");
  });

  test("m5kOm4: Server Detail — Capture (List)", async ({ page }) => {
    await openCapture(page, "list");
    for (const id of ["cap-001", "cap-002"]) {
      const row = page.getByRole("row", { name: id, exact: true });
      await expect(row).toContainText("Completed");
      await expect(row.getByRole("button", { name: "Download capture " + id })).toBeEnabled();
      await expect(row.getByRole("button", { name: "Delete capture " + id })).toBeEnabled();
    }
    await capture(page, "m5kOm4");
  });

  test("xvlB6: Server Detail — Capture (Running)", async ({ page }) => {
    await openCapture(page, "running");
    await expect(page.getByText("cap-running", { exact: true })).toBeVisible();
    // Only the detail response with both UID headers supplies the limit.
    await expect(page.getByText(/^Time remaining: ~4m/)).toBeVisible();
    await expect(page.getByRole("button", { name: "Stop Capture", exact: true })).toBeEnabled();
    await expect(page.getByRole("button", { name: "Start Capture", exact: true })).toHaveCount(0);
    await capture(page, "xvlB6");
  });
});
