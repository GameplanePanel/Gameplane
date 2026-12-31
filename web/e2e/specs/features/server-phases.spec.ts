import { test, expect, type APIRequestContext, type Page } from "@playwright/test";
import { makeServer, makeTemplate, notLive, openServer, signIn, stamp, waitForPhase } from "./_fixtures";

test.describe("live: server phases, conditions and events", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const good = `e2e-ph-ok-${id}`;
  const badImage = `e2e-ph-img-${id}`;
  const badConfig = `e2e-ph-cfg-${id}`;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    const specs: Array<[string, Record<string, unknown>]> = [
      [good, {}],
      [badImage, { image: "busybox:gameplane-no-such-tag" }],
      [badConfig, { configSchema: [{ name: "motd", type: "string", required: true, target: "env", envName: "MOTD" }] }],
    ];
    for (const [name, spec] of specs) {
      const template = await makeTemplate(request, `${name}-t`, spec);
      cleanups.push(template.cleanup);
      const server = await makeServer(request, name, template.name);
      cleanups.unshift(server.cleanup);
    }
  });

  test.afterAll(async ({ request }) => {
    for (const cleanup of cleanups) await cleanup(request);
  });

  test.beforeEach(async ({ page }) => {
    await signIn(page);
  });

  async function showTab(page: Page, tab: "Running" | "Stopped") {
    await page.goto("/servers");
    await page.getByRole("tablist", { name: "Server status filter" }).getByRole("tab", { name: tab }).click();
    await page.getByRole("textbox", { name: "Search servers" }).fill(id);
  }

  const row = (page: Page, name: string) => page.getByRole("grid", { name: "Server list" }).getByText(name, { exact: true });

  test("a server moves from the Running tab to the Stopped tab as Suspended", async ({ page, request }) => {
    test.setTimeout(360_000);
    await waitForPhase(request, good, "Running");

    await showTab(page, "Running");
    await expect(row(page, good)).toBeVisible();
    await expect(row(page, badImage)).toHaveCount(0);

    await openServer(page, good);
    await page.getByRole("button", { name: "Stop", exact: true }).first().click();
    await expect(page.locator('[data-phase="Suspended"]').first()).toBeVisible({ timeout: 120_000 });
    await expect(page.getByRole("button", { name: "Start", exact: true }).first()).toBeEnabled();

    await showTab(page, "Stopped");
    await expect(row(page, good)).toBeVisible();
    await showTab(page, "Running");
    // Positive control: the grid has answered for this search before asserting absence.
    await expect(page.getByRole("textbox", { name: "Search servers" })).toHaveValue(id);
    await expect(row(page, good)).toHaveCount(0);
  });

  test("a missing required setting is shown as the failure reason", async ({ page, request }) => {
    test.setTimeout(240_000);
    await waitForPhase(request, badConfig, "Failed");
    await openServer(page, badConfig);
    await expect(page.getByText(/required config field "motd" has no value/i).first()).toBeVisible();
  });

  test("an image that cannot be pulled shows its reason and filterable Kubernetes events", async ({ page, request }) => {
    test.setTimeout(420_000);
    await waitForPhase(request, badImage, "Failed");
    await openServer(page, badImage);
    await expect(page.getByText(/cannot pull the image/i).first()).toBeVisible({ timeout: 60_000 });
    await page.getByRole("tablist", { name: "Server detail tabs" }).getByRole("tab", { name: "Overview" }).click();

    const events = page.getByRole("region", { name: "Recent events" });
    const scheduled = events.getByRole("listitem").filter({ hasText: /^.*Scheduled:/ });
    const failed = events.getByRole("listitem").filter({ hasText: /Failed|BackOff/ });
    await expect(scheduled.first()).toBeVisible({ timeout: 60_000 });
    await expect(failed.first()).toBeVisible({ timeout: 60_000 });

    await events.getByRole("button", { name: "Warnings" }).click();
    await expect(events.getByRole("button", { name: "Warnings" })).toHaveAttribute("aria-pressed", "true");
    await expect(failed.first()).toBeVisible();
    await expect(scheduled).toHaveCount(0);

    await events.getByRole("button", { name: "Info" }).click();
    await expect(scheduled.first()).toBeVisible();
    // The kubelet records BackOff as a normal event, but the failed pull as a warning.
    await expect(events.getByRole("listitem").filter({ hasText: /Failed:/ })).toHaveCount(0);
  });
});
