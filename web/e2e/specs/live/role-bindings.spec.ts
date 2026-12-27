import { test, expect } from "@playwright/test";
import { loginIfNeeded, seedServer, seedTemplate, seedUser, deleteUser, apiSend, type Seeded } from "./_seed";
import { LoginPage } from "../../pages/LoginPage";

test.describe("live: role bindings", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET !== "live",
    "live-only: the mock suite covers the Users page against a scripted fetch shim",
  );

  const stamp = Date.now().toString(36);
  // Names are derived per test so retries never reuse leaked objects.
  let uname = "";
  let roleName = "";
  // Id of the user seeded by the test; deleted in afterEach (also removes its bindings).
  let userId: number | undefined;

  // This journey includes two browser sessions, provisioning and three reviewed writes.
  test.describe.configure({ timeout: 120_000 });

  test.beforeEach(async ({ page }) => {
    const suffix = Math.random().toString(36).slice(2, 6);
    uname = `e2e-rb-${stamp}-${suffix}`;
    roleName = `e2e-rb-role-${stamp}-${suffix}`;
    userId = undefined;
    await page.goto("/");
    await page.waitForLoadState("domcontentloaded");
    await loginIfNeeded(page);
    await page.goto("/users");
    await expect(page.getByRole("heading", { name: "Users & RBAC" })).toBeVisible({ timeout: 15_000 });
  });

  test.afterEach(async ({ request }) => {
    if (userId !== undefined) await deleteUser(request, userId);
    const body = { operation: "delete", name: roleName };
    const scopeQuery = "?namespace=gameplane-games";
    const review = await apiSend(request, "POST", "/scope-roles/preview" + scopeQuery, body);
    if (review.ok()) {
      const {preview} = await review.json();
      await apiSend(request, "DELETE", "/scope-roles/" + encodeURIComponent(roleName) + scopeQuery + "&preview=" + encodeURIComponent(preview));
    }
  });

  test("bind a namespaced custom role, prove it gates access, then revoke it", async ({ page, browser, request }) => {
    const u = await seedUser(request, {username: uname, role: "@assigned-servers-only"});
    userId = u.id;
    const ctx = await browser.newContext({
      baseURL: "http://localhost:5173",
      storageState: { cookies: [], origins: [] },
    });
    const resources: Seeded[] = [];
    try {
      const template = await seedTemplate(request, "rb-tpl-" + uname);
      resources.push(template);
      const description = "private-" + uname;
      const server = await seedServer(request, { name: "rb-" + uname, template: template.name, description });
      resources.push(server);
      const headers = { Accept: "application/json" };
      const query = "?namespace=gameplane-games";
      const path = "/servers/" + server.name + query;
      const owner = await request.get(path, { headers });
      expect(owner.status()).toBe(200);
      const { metadata } = await owner.json();
      expect(metadata.uid).toBeTruthy();
      expect(metadata.annotations["gameplane.local/description"]).toBe(description);

      const p = await ctx.newPage();
      await p.goto("/login");
      await p.waitForLoadState("domcontentloaded");
      await new LoginPage(p).login(uname, u.password);
      await p.waitForURL((x) => !x.pathname.startsWith("/login"), { timeout: 15_000 });
      const inventory = async () => {
        const res = await ctx.request.get("/servers" + query, { headers });
        expect(res.status()).toBe(200);
        const list: { items: { metadata: { uid: string } }[] } = await res.json();
        return list.items.filter(item => item.metadata.uid === metadata.uid);
      };
      const expectHidden = async () => {
        expect(await inventory()).toEqual([]);
        expect((await ctx.request.get(path, { headers })).status()).toBe(404);
      };
      await expectHidden();

      await page.goto("/clusters/local?tab=access&ns=gameplane-games");
      const reviewAndSave = async () => {
        await page.getByRole("button", {name: "Preview impact", exact: true}).click();
        await page.getByRole("button", {name: "Confirm change", exact: true}).click();
      };
      await page.getByRole("button", {name: "Create role", exact: true}).click();
      await page.getByLabel("Role name").fill(roleName);
      await page.getByRole("searchbox", {name: "Find a permission"}).fill("servers:inventory");
      await page.getByText("servers:inventory", {exact: true}).click();
      await expect(page.getByRole("checkbox", {name: /servers:inventory/})).toBeChecked();
      await reviewAndSave();
      await page.getByRole("button", {name: "Assign role", exact: true}).click();
      await page.getByLabel("Exact username").fill(uname);
      await page.getByRole("button", { name: /Role name/ }).click();
      await page.getByRole("option", { name: roleName, exact: true }).click();
      await reviewAndSave();
      const row = page.getByRole("listitem", {name: uname, exact: true}).filter({
        has: page.getByText(roleName, {exact: true}),
      });
      await expect(row).toBeVisible();
      await page.reload();
      await expect(row).toBeVisible();
      await p.goto("/users");
      await expect(p.getByText("Access denied", { exact: true })).toBeVisible({ timeout: 15_000 });
      await expect(p.getByText(/doesn.t permit access to this page/)).toBeVisible();

      const entries = await inventory();
      expect(entries).toHaveLength(1);
      expect(entries[0]).toMatchObject({ metadata: { name: server.name, namespace: "gameplane-games" } });
      expect(entries[0]).not.toHaveProperty("metadata.annotations");
      const visible = await ctx.request.get(path, { headers });
      expect(visible.status()).toBe(200);
      const detail = await visible.json();
      expect(detail.metadata.uid).toBe(metadata.uid);
      expect(JSON.stringify(detail)).not.toContain(description);
      const denied = await ctx.request.get("/users", { headers: { Accept: "application/json" } });
      expect(denied.status()).toBe(403);

      await row.getByRole("button", {name: "Remove", exact: true}).click();
      await reviewAndSave();
      await expect(row).toHaveCount(0);
      await page.reload();
      await expect(page.getByRole("button", {name: "Assign role"})).toBeVisible();
      await expect(row).toHaveCount(0);
      // Keep this session alive. The very next read must honor the revoked binding.
      await expectHidden();
    } finally {
      await ctx.close();
      for (const resource of resources.reverse()) await resource.cleanup(request);
    }
  });
});
