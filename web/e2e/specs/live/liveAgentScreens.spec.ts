import { test, expect } from "@playwright/test";
import type { APIRequestContext } from "@playwright/test";
import { loginIfNeeded, seedServer, seedTemplate, type SeededServer } from "./_seed";
import { ServerDetailPage } from "../../pages/ServerDetailPage";

// One busybox pod supplies the heartbeat, log output, file listing and
// player snapshot. The Go suite cleans up its own templates before this run.

test.describe("live: agent-backed screens render real pod data", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET !== "live",
    "live-only — needs a real pod + agent sidecar",
  );

  const stamp = Date.now().toString(36);
  const tmplName = `e2e-pw-agent-tmpl-${stamp}`;
  const serverName = `e2e-pw-agent-${stamp}`;
  let server: SeededServer;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    const tmpl = await seedTemplate(request, tmplName);
    cleanups.push(tmpl.cleanup);
    server = await seedServer(request, { name: serverName, template: tmplName });
    cleanups.unshift(server.cleanup);
  });

  // afterAll gets its own live `request` — beforeAll's is disposed by now.
  test.afterAll(async ({ request }) => {
    for (const c of cleanups) await c(request);
  });

  test.beforeEach(async ({ page }) => {
    await page.goto("/");
    await page.waitForLoadState("domcontentloaded");
    await loginIfNeeded(page);
  });

  test("Overview shows real agent metrics once the pod is Running", async ({ page }) => {
    test.setTimeout(300_000);

    // Unmounting tabs can interrupt an in-flight WebSocket handshake. Catch
    // uncaught client exceptions and assert the data on each tab below.
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));

    const detail = new ServerDetailPage(page);
    await detail.goto(serverName);
    await expect(page.getByRole("heading", { name: serverName })).toBeVisible({ timeout: 30_000 });
    await detail.waitForRunning();
    await detail.clickTab("Overview");
    await expect(page.getByText("Recent events")).toBeVisible({ timeout: 15_000 });
    await expect(page.getByText("Connection")).toBeVisible();
    await expect(page.getByText("CPU", { exact: true })).toBeVisible();
    // CPU has no value before the first agent heartbeat.
    await expect(page.getByText(/\d+(?:\.\d+)? cores$/).first()).toBeVisible({ timeout: 45_000 });

    const logs = await detail.openStream(server, "Logs");
    expect(logs.searchParams.get("from")).toBe("start");
    await expect(page.getByText(/gameplane-ready/).first()).toBeVisible({ timeout: 30_000 });

    await detail.clickTab("Files");
    await expect(async () => {
      await detail.refreshRootFiles(server);
    }).toPass({ timeout: 30_000 });

    const [players] = await Promise.all([
      page.waitForResponse(r => {
        const url = new URL(r.url());
        return r.request().method() === "GET" && url.pathname === `/servers/${serverName}/players` &&
          !url.searchParams.has("projection");
      }),
      detail.clickTab("Players"),
    ]);
    expect(players.status()).toBe(200);
    expect(players.request().headers()["x-gameplane-server-uid"]).toBe(server.uid);
    expect(await players.json()).toMatchObject({ online: expect.any(Number) });
    await expect(page.getByRole("button", { name: "Refresh players" })).toBeVisible();

    expect(errors).toEqual([]);
  });
});
