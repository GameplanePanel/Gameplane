import { test, expect, type Page } from "@playwright/test";
import { LoginPage } from "../pages/LoginPage";
import { ServerDetailPage } from "../pages/ServerDetailPage";

// Server detail tabs. Mock mode walks each tab and asserts no
// uncaught console errors fire during navigation. Per-tab content
// checks are intentionally light — the unit/component tests already
// cover render output. This spec proves the tab routing and lazy
// imports survive a real browser.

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

test.describe("server detail tabs", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "tab navigation against live data depends on a running server; mock mode is the deterministic path",
  );

  test.beforeEach(async ({ page }) => {
    await loginIfNeeded(page);
  });

  test("keeps both Overview columns within a narrow phone screen", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 900 });
    await new ServerDetailPage(page).goto("alpha");
    const cards = page.locator('[data-slot="card"]');
    for (const label of ["CPU", "Memory", "Disk", "Connection", "Game status"]) {
      await expect(cards.filter({ has: page.getByText(label, { exact: true }) })).toBeVisible();
    }
    // Include cards below the fold. The tab strip above them scrolls independently.
    const overflow = await cards.evaluateAll(elements => elements.flatMap(card => {
      const { left, right } = card.getBoundingClientRect();
      if (left >= 0 && right <= window.innerWidth && card.scrollWidth <= card.clientWidth) return [];
      return [{ label: card.textContent?.trim().slice(0, 48), left, right, width: card.clientWidth, scroll: card.scrollWidth }];
    }));
    expect(overflow).toEqual([]);
  });

  test("renders header and switches between tabs without errors", async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(msg.text());
    });

    const serverDetail = new ServerDetailPage(page);
    await serverDetail.goto("alpha");
    await page.waitForLoadState("domcontentloaded");

    // Header shows the server name.
    await expect(page.getByRole("heading", { name: "alpha" })).toBeVisible();

    // The tablist is accessible via its aria-label "Server detail tabs"
    // and individual tabs are accessed via their label text.
    const tabNav = page.getByRole("tablist", { name: /Server detail tabs/i });
    await expect(tabNav).toBeVisible();

    // Visit each tab in sequence. Console and Files lazy-load via
    // React.Suspense; allow time for the chunk to settle.
    // Slice 2b adds Mods and Modpacks tabs; both depend on template capabilities.
    const labels = ["Overview", "Console", "Logs", "Files", "Players", "Mods", "Modpacks", "Backups", "Capture", "Settings"];
    const optionalTabs = ["Console", "Mods", "Modpacks", "Capture"];
    await expect(page.getByRole("heading", {name: "Recent events"})).toBeVisible();
    await expect(tabNav.getByRole("tab", {name: "Events", exact: true})).toHaveCount(0);
    for (const label of labels) {
      const tab = tabNav.getByRole("tab", { name: new RegExp(`^${label}$`) });
      if (optionalTabs.includes(label)) {
        // Some tabs may not be present depending on template capabilities; tolerate that gracefully.
        if (await tab.isVisible().catch(() => false)) {
          await tab.click();
          // Tab content swap doesn't change URL — just await DOM stability.
          await page.waitForTimeout(200);
        }
      } else {
        // Required tabs must be visible; fail loudly if missing (regression detector).
        await expect(tab).toBeVisible();
        await tab.click();
        // Tab content swap doesn't change URL — just await DOM stability.
        await page.waitForTimeout(200);
      }
    }

    expect(errors.filter((e) => !isExpectedDevWarning(e))).toEqual([]);
  });

  test("settings sub-tabs render in sequence", async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));

    const serverDetail = new ServerDetailPage(page);
    await serverDetail.goto("alpha");
    await page.waitForLoadState("domcontentloaded");

    const tabNav = page.getByRole("tablist", { name: /Server detail tabs/i });
    await tabNav.getByRole("tab", { name: /^Settings$/i }).click();

    // Settings has an inner tab strip (TabBar) — sub-tabs differ in
    // styling but are also <button> elements. Match by their text and
    // require visibility before clicking. Slice 2b adds Version, Scheduled backups,
    // Network capture, and Placement tabs.
    const subTabs = ["General", "Version", "Resources", "Networking", "Environment", "Lifecycle", "Scheduled Backups", "Network Capture", "Placement", "Security", "Share Links", "Danger Zone"];
    for (const t of subTabs) {
      const btn = page.getByRole("tab", { name: t, exact: true });
      // Some sub-tabs may not be present depending on settings module
      // shape; tolerate that gracefully — but if visible, clicking
      // must not throw.
      if (await btn.isVisible().catch(() => false)) {
        await btn.click();
        await page.waitForTimeout(150);
      }
    }

    expect(errors.filter((e) => !isExpectedDevWarning(e))).toEqual([]);
  });
});

test.describe("server detail namespace scoping", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "namespace scoping against live data needs a second real namespace; mock mode is deterministic",
  );

  test.beforeEach(async ({ page }) => {
    await loginIfNeeded(page);
  });

  test("Back up now carries the page's namespace", async ({ page }) => {
    const serverDetail = new ServerDetailPage(page);
    await serverDetail.goto("alpha", "team-a");
    await page.waitForLoadState("domcontentloaded");
    await serverDetail.clickTab("Backups");

    const created = page.waitForRequest(
      (req) => req.url().includes("/backups?namespace=team-a") && req.method() === "POST",
    );
    await page.getByRole("button", { name: /^back up now$/i }).click();
    await created;
  });

  test("Mods install carries the page's namespace", async ({ page }) => {
    await page.context().addCookies([
      { name: "e2e_mods_install", value: "1", url: "http://localhost:5173" },
    ]);
    const serverDetail = new ServerDetailPage(page);
    await serverDetail.goto("alpha", "team-a");
    await page.waitForLoadState("domcontentloaded");
    await serverDetail.clickTab("Mods");

    await page.getByRole("button", { name: /^install mod$/i }).click();
    await page.getByLabel(/download url/i).fill("https://example.com/mock-mod.jar");

    const installed = page.waitForRequest(
      (req) => req.url().includes("/mods/install?namespace=team-a") && req.method() === "POST",
    );
    await page.getByRole("button", { name: /^install$/i }).click();
    await installed;
  });
});

// isExpectedDevWarning filters out noisy dev-mode warnings that aren't
// regressions: HMR notices, React strict-mode double-render notes, and
// WebSocket-handshake failures from the Console/Logs tabs (mock mode has
// no WS server). These are genuine environment artifacts of mock mode.
//
// Note: the xterm.js FitAddon "reading 'dimensions'" error used to be
// allow-listed here as a mock-mode artifact. It is no longer — the Console
// tab now guards fit() (useConsoleTerminal: deferred rAF fit, a disposed
// flag, an isConnected check, and a host-scoped ResizeObserver), so the
// crash must not fire. Walking the tabs is now a live regression guard for
// it; do not re-add it.
function isExpectedDevWarning(text: string): boolean {
  const lower = text.toLowerCase();
  return (
    lower.includes("[vite]") ||
    lower.includes("downloadable font") ||
    lower.includes("[mocks]") ||
    lower.includes("hydration") ||
    lower.includes("websocket connection to") ||
    lower.includes("ws://localhost")
  );
}
