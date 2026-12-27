import { test, expect, type Page } from "@playwright/test";
import { LoginPage } from "../pages/LoginPage";
import { expectNarrowUsersTabs } from "../pages/usersTabs";
import { pseudoLiteral } from "../../scripts/i18n-pseudo-lib.mjs";
import { expectPhoneDialog } from "../pages/phoneDialog";

// Users / RBAC / Audit-log flows. Covers:
//   - The Users page list rendering from /users.
//   - The Invite dialog driving POST /users.
//   - Tab switching to Roles and back.
//   - The Audit log page rendering rows from /admin/audit.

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

test.describe("users page", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "user create/delete in live mode would persist to the API DB; mock mode is the safe path",
  );

  test.beforeEach(async ({ page }) => {
    await loginIfNeeded(page);
  });

  test("lists users from /users", async ({ page }) => {
    await page.goto("/users");
    await page.waitForLoadState("domcontentloaded");

    await expect(page.getByRole("heading", { name: /users.*rbac/i })).toBeVisible();

    // The MSW seed returns three rows: admin, operator-bob, viewer-carol.
    await expect(page.getByText("admin").first()).toBeVisible();
    await expect(page.getByText("operator-bob")).toBeVisible();
    await expect(page.getByText("viewer-carol")).toBeVisible();
  });

  test("keeps keyboard dismissal after the revoked credential button disappears", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("gameplane-e2e-dataset", "credential-review"));
    await page.goto("/users");
    for (const [menu, exit, updated] of [
      ["SFTP access", "Done", "Not set."],
      ["MCP tokens", "Close", "Revoked"],
    ] as const) {
      await page.getByRole("button", { name: "Actions for operator-bob" }).click();
      await page.getByRole("menuitem", { name: menu }).click();
      const dialog = page.getByRole("dialog");
      const revoke = dialog.getByRole("button", { name: "Revoke" });
      await revoke.focus();
      await page.keyboard.press("Enter");
      await expect(dialog.getByText(updated, { exact: true })).toBeVisible();
      await expect(revoke).toHaveCount(0);
      await expect(dialog.getByRole("button", { name: exit })).toBeFocused();
      await page.keyboard.press("Escape");
      await expect(dialog).toHaveCount(0);
    }
  });

  test("wraps whole tabs at 390px and confines an overlong translation to the tab list", async ({page}) => {
    await page.setViewportSize({width:390, height:844});
    await page.goto("/users");
    await expectNarrowUsersTabs(page, "en");

    // A single translation may exceed the entire viewport. Exercise that
    // case separately from the ordinary en-XA run in the screenshot suite.
    const track = page.locator(".users-rbac-tabs");
    const label = "[" + pseudoLiteral("Server Role Library ".repeat(5)) + "]";
    await track.getByRole("tab").last().evaluate((tab, text) => {
      const node = document.createTreeWalker(tab, NodeFilter.SHOW_TEXT).nextNode();
      if (!node) throw new Error("Missing tab label");
      node.textContent = text;
    }, label);
    const widths = await track.evaluate(list => {
      const main = list.closest("main")!;
      list.scrollLeft = list.scrollWidth;
      return {moved: list.scrollLeft, overflow: main.scrollWidth - main.clientWidth};
    });
    expect(widths.moved).toBeGreaterThan(0);
    expect(widths.overflow).toBeLessThanOrEqual(1);
  });

  test("keeps personal SFTP dialogs and the one-time password controls within a phone viewport", async ({page}) => {
    // The mock service worker handles requests before Playwright routing.
    await page.addInitScript(() => localStorage.setItem("gameplane-e2e-dataset", "personal-sftp"));
    await page.setViewportSize({width:320, height:844});
    await page.goto("/settings/sftp");
    for (const button of ["Change", "Add key"]) {
      await page.getByRole("button",{name:button, exact:true}).click();
      const editor = page.getByRole("dialog");
      await expectPhoneDialog(editor);
      await editor.getByRole("button",{name:"Cancel"}).click();
      await expect(editor).toHaveCount(0);
    }
    await page.getByRole("button",{name:"Generate password"}).click();
    const generate = page.getByRole("dialog",{name:"Generate SFTP password"});
    await expectPhoneDialog(generate);
    await generate.getByRole("button",{name:"Generate", exact:true}).click();
    const reveal = page.getByRole("dialog",{name:"Your SFTP password"});
    await expectPhoneDialog(reveal);
    await expect(reveal.getByRole("button",{name:"Copy"})).toBeEnabled();
    await reveal.getByRole("button",{name:"Done"}).click();
    await expect(reveal).toHaveCount(0);
    await expect(page.getByRole("button",{name:"Regenerate"})).toBeVisible();
  });

  test("invite dialog submits POST /users", async ({ page }) => {
    await page.goto("/users");
    await page.waitForLoadState("domcontentloaded");

    await page.getByRole("button", { name: /invite user/i }).click();

    // Modal opens via Radix Dialog. Fill required fields. The dialog
    // has three text inputs whose placeholders all contain "alice"
    // ("alice", "Alice Operator", "alice@example.com"); anchor the
    // regex so we only match the username field's exact placeholder.
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
  await expectPhoneDialog(dialog);
    await dialog.getByPlaceholder(/^alice$/i).fill("e2e-invitee");
    // Password field: the API and client enforce a 12-byte minimum in UTF-8.
    await dialog.locator('input[type="password"]').fill("e2e-mock-pw-1234");
    await dialog.locator("#invite-role").click();
    await page.getByRole("option",{name:"viewer",exact:true}).click();

    const created = page.waitForRequest(
      (req) => req.url().endsWith("/users") && req.method() === "POST",
    );
    await dialog.getByRole("button", { name: /create user/i }).click();
    const req = await created;
    const body = req.postDataJSON() as { username?: string; role?: string };
    expect(body.username).toBe("e2e-invitee");
    expect(body.role).toBeTruthy();
  });

  test("switches between Users and Roles tabs", async ({ page }) => {
    await page.goto("/users");

    // HeroUI Tabs render each sub-tab with role="tab"; click "Roles" and
    // verify the role cards render.
    await page.getByRole("tab", { name: /^panel roles/i }).first().click();
    await expect(page.getByText(/full access to all resources/i)).toBeVisible();

    // Back to Users.
    await page.getByRole("tab", { name: /^users/i }).first().click();
    await expect(page.getByText("operator-bob")).toBeVisible();
  });
});

test.describe("audit log page", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET === "live",
    "audit log on a fresh live cluster has variable rows; mock mode is the deterministic path",
  );

  test.beforeEach(async ({ page }) => {
    await loginIfNeeded(page);
  });

  test("renders audit rows from /admin/audit", async ({ page }) => {
    await page.goto("/admin/audit");
    await page.waitForLoadState("domcontentloaded");

    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    // MSW seeds five audit events; at least one POST and one 403 row
    // appear if filters are off. The action cell shows a human-readable
    // label (M12); the raw "METHOD /path" lives in that cell's title
    // attribute, so assert on the title to track the data, not the wording.
    await expect(page.getByTitle(/\/api\/v1\/servers\/alpha/).first()).toBeVisible();
  });
});
