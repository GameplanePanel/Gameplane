import { test, expect, type APIRequestContext } from "@playwright/test";
import { apiSend } from "../live/_seed";
import {
  getServer, makeServer, makeTemplate, mustSend, notLive, openServer, putToSleep, signIn, stamp, waitForPhase,
} from "./_fixtures";

test.describe("live: idle sleep and wake", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const server = `e2e-slp-${id}`;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    const template = await makeTemplate(request, `${server}-t`);
    cleanups.push(template.cleanup);
    const made = await makeServer(request, server, template.name, { idle: { enabled: true, afterMinutes: 60 } });
    cleanups.unshift(made.cleanup);
  });

  test.afterAll(async ({ request }) => {
    for (const cleanup of cleanups) await cleanup(request);
  });

  test.beforeEach(async ({ page }) => {
    await signIn(page);
  });

  test.describe.configure({ mode: "serial" });

  async function sleep(request: APIRequestContext) {
    await waitForPhase(request, server, "Running");
    putToSleep(server);
    await expect
      .poll(async () => (await getServer(request, server)).status?.idle?.asleep, { timeout: 120_000 })
      .toBe(true);
    await waitForPhase(request, server, "Suspended");
  }

  test("the overview explains idle sleep, labels the server Asleep and wakes it", async ({ page, request }) => {
    test.setTimeout(480_000);
    await waitForPhase(request, server, "Running");
    await openServer(page, server, "Overview");
    await expect(page.getByText("Will never sleep")).toBeVisible({ timeout: 60_000 });
    await expect(page.getByText(/idle auto-sleep needs a live player count/i)).toBeVisible();
    await expect(page.getByRole("button", { name: "Wake", exact: true })).toHaveCount(0);

    await sleep(request);
    await expect(page.locator("[data-asleep]").first()).toBeVisible({ timeout: 30_000 });
    await expect(page.getByText("Asleep", { exact: true }).first()).toBeVisible();
    await expect(page.getByText(/waking takes normal boot time/i)).toBeVisible();

    await page.getByRole("button", { name: "Wake", exact: true }).first().click();
    await waitForPhase(request, server, "Running");
    await expect(page.getByRole("button", { name: "Wake", exact: true })).toHaveCount(0);
  });

  test("a share link can wake the server only when it was given that permission", async ({ page, request, browser }) => {
    test.setTimeout(480_000);
    await sleep(request);
    const links: { id: string; token: string }[] = [];
    for (const canStart of [false, true]) {
      const res = await mustSend(page.request, "POST", `/servers/${server}:shares`, { canStart, expiresIn: "24h" });
      links.push((await res.json()) as { id: string; token: string });
    }
    const [viewOnly, canWake] = links;
    const anonymous = await browser.newContext({ storageState: { cookies: [], origins: [] } });
    try {
      const visitor = await anonymous.newPage();
      await visitor.goto(`/share/${viewOnly.token}`);
      await expect(visitor.getByText(/this server is asleep right now/i)).toBeVisible({ timeout: 30_000 });
      await expect(visitor.getByRole("button", { name: "Start server" })).toHaveCount(0);
      // The API refuses too: hiding the button is not the permission check.
      const refused = await visitor.request.post(`/shares/${viewOnly.token}/start`, {
        headers: { Accept: "application/json" },
      });
      expect(refused.status()).toBe(404);
      expect((await getServer(request, server)).status?.idle?.asleep).toBe(true);

      await visitor.goto(`/share/${canWake.token}`);
      await visitor.getByRole("button", { name: "Start server" }).click();
      await waitForPhase(request, server, "Running");
      await expect(visitor.getByText("Online", { exact: true })).toBeVisible({ timeout: 90_000 });
    } finally {
      await anonymous.close();
      for (const link of links) await apiSend(request, "DELETE", `/servers/${server}/shares/${link.id}`);
    }
  });
});
