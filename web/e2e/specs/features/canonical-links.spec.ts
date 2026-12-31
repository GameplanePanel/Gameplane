import { test, expect, type APIRequestContext } from "@playwright/test";
import { makeServer, makeTemplate, notLive, openServer, signIn, stamp } from "./_fixtures";

test.describe("live: canonical server links", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const server = `e2e-link-${id}`;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    const template = await makeTemplate(request, `${server}-t`);
    cleanups.push(template.cleanup);
    cleanups.unshift((await makeServer(request, server, template.name)).cleanup);
  });

  test.afterAll(async ({ request }) => {
    for (const cleanup of cleanups) await cleanup(request);
  });

  test("the link's cluster and namespace win over the stored cluster selection", async ({ page }) => {
    await signIn(page);
    await page.evaluate(() => localStorage.setItem("gameplane.cluster", "ghost-cluster"));
    const paths: string[] = [];
    page.on("request", (r) => {
      const url = new URL(r.url());
      if (url.pathname.includes(server)) paths.push(url.pathname + url.search);
    });

    await openServer(page, server);
    await page.goto(`/servers/${server}?cluster=local&ns=gameplane-games`);
    await expect(page.getByRole("heading", { level: 1, name: server })).toBeVisible({ timeout: 30_000 });
    // Positive control: the stale selection really was in place.
    expect(await page.evaluate(() => localStorage.getItem("gameplane.cluster"))).not.toBeNull();
    expect(paths.length).toBeGreaterThan(0);
    expect(paths.filter((p) => p.includes("ghost-cluster"))).toEqual([]);
  });
});
