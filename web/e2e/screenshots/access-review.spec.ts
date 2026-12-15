import { expect, test, type Page } from "@playwright/test";
import { capture } from "./capture";

async function useAccessReviewFixture(page: Page, screen: "blocks" | "support" | "inventory" | "target"): Promise<void> {
  await page.addInitScript((state) => {
    localStorage.setItem("gameplane-e2e-dataset", "screenshots");
    const fetchFromNetwork = window.fetch.bind(window);
    const namespace = "gameplane-games";
    const registrationUid = "9ad40495-e398-4b47-87ed-c00ed3fb7c33";
    const namespaceUid = "50ef5718-da03-497a-b7ef-8f58aac8d2e1";
    const server = "mc-survival";
    const serverUid = "7cbc9453-8571-4c72-a321-0be3e63931fd";
    window.fetch = async (resource, options) => {
      const request = new Request(resource, options);
      const path = new URL(request.url).pathname;
      if (state === "blocks" && path === "/access/blocks") {
        return Response.json([
          { id: "server-block", cluster: "local", namespace, registrationUid, namespaceUid, server, serverUid, subjectUser: 42, action: "power.restart", editable:true, rebindable:false },
          { id: "role-block", cluster: "remote-lab", namespace, registrationUid:"previous-registration", namespaceUid, subjectRole: "shift-lead", action: "console.send", editable:false, rebindable:true },
        ]);
      }
      if (state === "support" && path === "/users/me") {
        const me = await (await fetchFromNetwork(request)).json() as object;
        return Response.json({ ...me, role: "helpdesk", permissions: { "*": ["users:profile:read", "users:edit", "users:disable", "users:delete", "users:resetPassword", "userTokens:read", "userSftp:read"] } });
      }
      if (state === "support" && path === "/users/42/profile") {
        return Response.json({ id: 42, username: "casey", displayName: "Casey Morgan", email: "casey@example.test", editable:true, localCredential: true, suspended: false });
      }
      if (path === "/access/review") {
        const row = state === "inventory"
          ? { id: "returning", source: "inventory", cluster: "west-lab", namespace: "", unknown: true }
          : {
            id: "removed", source: "collaborator", subjectId: 42, cluster: "local",
            registrationUid, namespace, namespaceUid, server, serverUid, priorRole: "editor",
            retainedPrimary: "@assigned-servers-only", disposition: "pending",
            currentServers: 1, futureServers: false, unknown: false,
          };
        return Response.json({ people: 3, servers: 2, scopes: 1, unknown: 1, observations: 0, items: state === "inventory" || state === "target" ? [row] : [] });
      }
      if (state === "inventory" && path === "/access/review/returning/returning/preview") {
        return Response.json({ preview: "inventory-fixture", review: {
          scopes: [{ namespace, registrationUid, namespaceUid, status: "namespace-matched", partial: false, observedServers: 2 }],
          items: [{ id: "new", subjectId: 42, namespace, server, serverUid, unverified: "relationship-unverified" }],
        } });
      }
      return fetchFromNetwork(request);
    };
  }, screen);
}

test.describe("Access administration review states @screenshots", () => {
  test.use({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, colorScheme: "dark" });

  test("877666738-69: Blocks", async ({ page }) => {
    await useAccessReviewFixture(page, "blocks");
    await page.goto("/users?tab=blocks");
    await expect(page.getByRole("button", { name: "Create Block" })).toBeVisible();
    await expect(page.getByText("local / gameplane-games / mc-survival", { exact: true })).toBeVisible();
    await capture(page, "877666738-69");
  });

  test("877666738-248: Account support", async ({ page }) => {
    await useAccessReviewFixture(page, "support");
    await page.goto("/users");
    await page.getByRole("spinbutton", { name: "Account ID" }).fill("42");
    await page.getByRole("button", { name: "Find account" }).click();
    await expect(page.getByRole("button", { name: "Reset password" })).toBeVisible();
    await capture(page, "877666738-248");
  });

  test("877666738-502: Returning inventory review", async ({ page }) => {
    await useAccessReviewFixture(page, "inventory");
    await page.goto("/users");
    await page.getByRole("button", { name: "Review assignments" }).click();
    await page.getByRole("button", { name: "Inspect returning inventory" }).click();
    await expect(page.getByRole("button", { name: "Record observations for review" })).toBeVisible();
    await capture(page, "877666738-502");
  });

  test("877666738-754: Review target and identity details", async ({ page }) => {
    await useAccessReviewFixture(page, "target");
    await page.goto("/users");
    await page.getByRole("button", { name: "Review assignments" }).click();
    await page.getByText("Identity details", { exact: true }).click();
    await expect(page.getByText("Cluster registration UID", { exact: true })).toBeVisible();
    await expect(page.getByText("Namespace UID", { exact: true })).toBeVisible();
    await expect(page.getByText("7cbc9453-8571-4c72-a321-0be3e63931fd", { exact: true })).toBeVisible();
    const review = page.getByRole("button", { name: "Review target" });
    await expect(review).toBeVisible();
    await expect(review).toBeEnabled();
    await capture(page, "877666738-754");
  });
});
