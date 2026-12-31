import { expect, type Page } from "@playwright/test";

// The reviewer has a namespace duty and no panel audit or settings grant.
export async function checkScopedAudit(page: Page, namespace: string, roleName: string) {
  const panelReads: string[] = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (["fetch", "xhr"].includes(request.resourceType()) && path.startsWith("/admin/audit")) panelReads.push(path);
  });
  const listing = page.waitForResponse(response => new URL(response.url()).pathname === "/scope-audit");
  const nav = page.getByRole("navigation", {name: "Primary", exact: true});
  await nav.getByRole("link", {name: "Audit log", exact: true}).click();
  const response = await listing;
  expect(response.status()).toBe(200);
  const trail = page.getByRole("navigation", {name: "Breadcrumb", exact: true});
  await expect(trail.getByText("Audit log", {exact: true})).toBeVisible();
  await expect(trail.getByRole("link", {name: "Panel settings"})).toHaveCount(0);
  await expect(page.getByText("Central management.", {exact: true})).toHaveCount(0);
  const query = new URL(response.url()).searchParams;
  expect(query.get("cluster")).toBe("local");
  expect(query.get("namespace")).toBe(namespace);
  const result = await response.json() as { total: number; items: {subject: string; operation: string}[] };
  const edit = result.items.find(entry => entry.subject === roleName && entry.operation === "scopeRoles:edit");
  expect(edit).toMatchObject({ method: "PUT", status: 200 });
  for (const entry of result.items) {
    expect(Object.keys(entry).sort()).toEqual(["id", "method", "operation", "status", "subject", "ts"]);
  }
  const row = page.getByRole("listitem").filter({hasText: roleName}).filter({hasText: "scopeRoles:edit"});
  await expect(row).toHaveCount(1);
  await expect(row.getByText("Edit a scoped role", {exact: true})).toBeVisible();
  const total = result.total.toLocaleString("en-US") + (result.total === 1 ? " event" : " events");
  await expect(page.getByText(total + " in this scope", {exact: true})).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  const subject = row.getByText(roleName, {exact: true});
  await expect(subject).toBeVisible();
  const layout = await subject.evaluate(label => ({
    lines: label.getClientRects().length,
    overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
  }));
  expect(layout.lines).toBeGreaterThan(0);
  expect(layout.lines).toBeLessThanOrEqual(3);
  expect(layout.overflow).toBeLessThanOrEqual(0);
  await expect(page.getByRole("button", {name: "Export CSV"})).toHaveCount(0);
  await expect(page.getByText("Re-check", {exact: true})).toHaveCount(0);
  expect(panelReads).toEqual([]);
  for (const path of ["/scope-audit?cluster=local&namespace=*", "/admin/audit", "/admin/audit/verify", "/admin/audit/export?format=csv"]) {
    const denied = await page.request.get(path, { headers: { Accept: "application/json" } });
    expect(denied.status(), path).toBe(403);
  }
}
