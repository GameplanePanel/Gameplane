import {
  test,
  expect,
  type APIRequestContext,
  type Page,
} from "@playwright/test";
import { LoginPage } from "../../pages/LoginPage";
import { refereeControls, seedRefereeTemplate, type RefereePolicy } from "./_referee";
import {
  apiSend,
  deleteSeededServer,
  recreateSeededServer,
  seedHeaders,
  seedRole,
  seedServer,
  seedTemplate,
  seedUser,
  type Seeded,
  type SeededServer,
} from "./_seed";

const namespace = "gameplane-games";
const location = (name: string) =>
  "/servers/" + name + "?cluster=local&namespace=" + namespace;
const detail = (name: string, uid: string) =>
  "/servers/" +
  name +
  "?cluster=local&ns=" +
  namespace +
  "&uid=" +
  encodeURIComponent(uid);

async function read<T>(req: APIRequestContext, path: string): Promise<T> {
  const response = await req.get(path, {
    headers: { Accept: "application/json" },
  });
  expect(response.status(), path).toBe(200);
  return response.json() as Promise<T>;
}
async function change(
  req: APIRequestContext,
  path: string,
  body: Record<string, unknown>,
  method: "POST" | "PUT" = "PUT",
  previewPath = path + "/preview",
) {
  // Another test can change the shared role/review revision between calls.
  for (let attempt = 0; attempt < 5; attempt++) {
    const p = await apiSend(req, "POST", previewPath, body);
    expect(p.status(), await p.text()).toBe(200);
    const result = await apiSend(req, method, path, {
      ...body,
      preview: (await p.json()).preview,
    });
    if (result.status() === 409 && attempt < 4) continue;
    expect(result.ok(), await result.text()).toBe(true);
    return result;
  }
  throw Error("The reviewed access revision did not settle.");
}
const rolePath = (id: string) => "/access/roles/" + encodeURIComponent(id);
async function openMembers(page: Page, name: string, uid: string) {
  await page.goto(detail(name, uid) + "&access=members");
  await expect(
    page.getByRole("region", { name: "Direct memberships" }),
  ).toBeVisible();
}
async function openLibrary(page: Page) {
  await page.goto("/users");
  await page.getByRole("tab", { name: "Server Role Library", exact: true }).click();
}
test.describe("per-server access on a live panel", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET !== "live",
    "Requires a real API and verified Kubernetes UIDs.",
  );
  test("Alex restarts Survival and changes only Staging's hostname while Production stays hidden", async ({ browser, request }) => {
    test.setTimeout(240_000);
    const stamp = Date.now().toString(36);
    const resources: Seeded[] = [];
    const context = await browser.newContext({
      baseURL: "http://localhost:5173",
      storageState: { cookies: [], origins: [] },
    });
    try {
      const template = await seedTemplate(request, "access-game-" + stamp);
      resources.push(template);
      const actor = await seedUser(request, { username: "alex-ops-" + stamp, role: "@assigned-servers-only" });
      resources.push(actor);
      const targets = [];
      for (const label of ["survival", "staging", "production"]) {
        const server = await seedServer(request, { name: label + "-" + stamp, template: template.name });
        resources.push(server);
        const { metadata } = await read<{metadata: {uid: string}}>(request, location(server.name));
        targets.push({name: server.name, uid: metadata.uid});
      }
      const [survival, staging, production] = targets;
      const view = { action: "server.view" };
      const hostname = { field: "hostname" };
      for (const [target, grants] of [
        [survival, [view, { action: "power.restart" }]],
        [staging, [view, { action: "settings.networking.view", selectors: [hostname] }, { action: "settings.networking.edit", selectors: [hostname] }]],
      ] as const) {
        const members = "/servers/" + target.name + "/access/members";
        const query = "?cluster=local&namespace=" + namespace;
        await change(request, members + query, { operation: "invite", userId: actor.id, grants }, "POST", members + "/preview" + query);
      }
      const page = await context.newPage();
      await page.goto("/login");
      await new LoginPage(page).login(actor.username, actor.password);
      await page.waitForURL(url => !url.pathname.startsWith("/login"));
      await page.goto("/servers");
      await expect(page.getByText(survival.name, { exact: true }).first()).toBeVisible();
      await expect(page.getByText(staging.name, { exact: true }).first()).toBeVisible();
      await expect(page.getByText(production.name, { exact: true })).toHaveCount(0);
      expect((await context.request.get(location(production.name), { headers: { Accept: "application/json" } })).status()).toBe(404);

      await page.goto(detail(survival.name, survival.uid));
      const powerHeader = (name: string) => page.locator("header").filter({ has: page.getByRole("heading", { name, exact: true }) });
      const expectPowerDenied = async (target: typeof survival, verb: "Stop" | "Restart") => {
        const header = powerHeader(target.name);
        await expect(header).toBeVisible();
        await expect(header.getByRole("button", {name: verb, exact: true, includeHidden: true})).toHaveCount(0);
        const headers = await seedHeaders(context.request);
        expect(headers["X-Gameplane-CSRF"]).toBeTruthy();
        const denied = await context.request.post(
          "/servers/" + target.name + ":" + verb.toLowerCase() + "?cluster=local&namespace=" + namespace,
          {headers: {...headers, "X-Gameplane-Server-UID": target.uid}},
        );
        expect(denied.status(), await denied.text()).toBe(403);
      };
      const restart = powerHeader(survival.name).getByRole("button", { name: "Restart", exact: true });
      await expect(restart).toBeEnabled({ timeout: 90_000 });
      await expectPowerDenied(survival, "Stop");

      // Move Alex to the shipped Power User role without reloading the page.
      const members = "/servers/" + survival.name + "/access/members";
      const scope = "?cluster=local&namespace=" + namespace;
      await change(request, members + "/" + actor.id + scope, {
        operation: "edit", userId: actor.id, roleIds: ["power-user"],
      }, "PUT", members + "/preview" + scope);
      await expect(powerHeader(survival.name).getByRole("button", {
        name: "Stop", exact: true,
      })).toBeEnabled({ timeout: 30_000 });
      await expect(page.getByRole("tab", { name: "Settings", exact: true, includeHidden: true })).toHaveCount(0);
      const networking = await context.request.get("/servers/" + survival.name + "/settings/networking" + scope, {
        headers: { Accept: "application/json", "X-Gameplane-Server-UID": survival.uid },
      });
      expect(networking.status(), await networking.text()).toBe(404);
      const restarted = page.waitForResponse(r => new URL(r.url()).pathname === "/servers/" + survival.name + ":restart");
      await restart.click();
      expect((await restarted).status()).toBe(202);

      await page.goto(detail(staging.name, staging.uid));
      await expect(page.getByRole("tab", { name: "Settings", exact: true })).toBeVisible();
      await expectPowerDenied(staging, "Restart");
      await page.getByRole("tab", { name: "Settings", exact: true }).click();
      const input = page.getByLabel("Hostname", { exact: true });
      const value = staging.name + ".example.test";
      await expect(input).toBeEditable();
      await expect(page.getByLabel(/^expose$/i)).toHaveCount(0);
      await input.fill(value);
      const saved = page.waitForResponse(r => r.request().method() === "PUT" && new URL(r.url()).pathname === "/servers/" + staging.name + "/settings/networking");
      await page.getByRole("button", {name: "Save changes", exact: true}).click();
      const response = await saved;
      expect(response.status(), await response.text()).toBe(200);
      const current = await read<{spec: {networking: {hostname: string}}}>(request, location(staging.name));
      expect(current.spec.networking.hostname).toBe(value);

      // A second tab replaces both browser cookies. The original tab must
      // retire its editor and cached projections before showing that account.
      const next = await seedUser(request, {
        username: "unassigned-" + stamp,
        role: "@assigned-servers-only",
      });
      resources.push(next);
      await expect(input).toBeEditable();
      await input.fill("unsaved-" + stamp + ".example.test");
      await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeEnabled();
      const otherTab = await context.newPage();
      const login = new LoginPage(otherTab);
      await login.goto();
      await login.login(next.username, next.password);
      await otherTab.waitForURL(url => url.pathname === "/");
      await page.bringToFront();
      await page.waitForURL(url => url.pathname === "/", { timeout: 30_000 });
      await expect(page.getByText(next.username, { exact: true }).first()).toBeVisible();
      await expect(input).toHaveCount(0);
      await expect(page.getByText(staging.name, { exact: true })).toHaveCount(0);
      const hidden = await context.request.get(location(staging.name), { headers: { Accept: "application/json" } });
      expect(hidden.status()).toBe(404);
      const after = await read<{spec: {networking: {hostname: string}}}>(request, location(staging.name));
      expect(after.spec.networking.hostname).toBe(value);
    } finally {
      await context.close();
      for (const resource of resources.reverse()) await resource.cleanup(request);
    }
  });
  test("Alex follows distinct grants on two game templates in one namespace; role and Block changes reach the same session", async ({
    page,
    browser,
    request,
  }) => {
    test.setTimeout(240_000);
    const stamp = Date.now().toString(36),
      who = "alex-" + stamp,
      buddy = "buddy-" + stamp,
      id = "observer-" + stamp,
      block = "hold-" + stamp;
    const pwd = "Local-test-password-" + stamp;
    const clean: Seeded[] = [];
    const scopeRole = "crew-" + stamp,
      scopeQuery = "?namespace=" + namespace;
    let createdID = 0,
      roleCreated = false,
      scopeCreated = false,
      blockCreated = false;
    const ctx = await browser.newContext({
      baseURL: "http://localhost:5173",
      storageState: { cookies: [], origins: [] },
    });
    try {
      const a = await seedTemplate(request, "game-a-" + stamp),
        b = await seedTemplate(request, "game-b-" + stamp);
      clean.push(a, b);
      const targets: FleetTarget[] = [];
      for (const [i, t] of [a, b, a].entries()) {
        const srv = await seedServer(request, {
          name: ["x-", "y-", "z-"][i] + stamp,
          template: t.name,
        });
        clean.push(srv);
        const obj = await read<{ metadata: { uid: string } }>(
          request,
          location(srv.name),
        );
        targets.push({
          name: srv.name,
          uid: obj.metadata.uid,
          cluster: "local",
          namespace,
        });
      }
      const [x, y, z] = targets;
      const subject = await seedUser(request, {
        username: buddy,
        role: "@assigned-servers-only",
      });
      clean.push(subject);
      const other = await seedUser(request, {
        username: "other-" + stamp,
        role: "@assigned-servers-only",
      });
      clean.push(other);
      await change(request, rolePath(id), {
        operation: "create",
        name: id,
        grants: [{ action: "server.view" }],
      });
      roleCreated = true;
      await page.goto("/users");
      await page
        .getByRole("button", { name: "Invite user", exact: true })
        .click();
      await page.locator("#invite-username").fill(who);
      await expect(
        page.getByRole("dialog").getByRole("button", { name: /^(Send invitation|Create pending account|Create user)$/ }),
      ).toBeDisabled();

      const account = {
        username: who,
        password: pwd,
        role: "@assigned-servers-only",
      };

      const bad = await apiSend(request, "POST", "/users/invitations", {
        account,
        targets: [{ ...x, grants: [] }],
      });
      expect(bad.status()).toBe(400);
      const absent = await request.get("/users/lookup?username=" + who, {
        headers: { Accept: "application/json" },
      });
      expect(absent.status()).toBe(404);
      await page.locator("#invite-password").fill(pwd);
      await page.locator("#invite-role").click();
      await page
        .getByRole("option", { name: "Assigned servers only", exact: true })
        .click();
      await page
        .getByRole("button", { name: "Add server access", exact: true })
        .click();
      const picker = page.getByRole("group", {
        name: "Server access",
        exact: true,
      });
      const choose = async (t: typeof x) => {
        const label = [t.cluster, t.namespace, t.name].join(" / ");
        await picker.getByRole("button", {name: /Server access/i}).click();
        await page.getByPlaceholder("Server access", {exact:true}).fill(t.name);
        await page.getByRole("option", { name: label, exact: true }).click();
        await picker.getByRole("button", { name: "Add", exact: true }).click();
        return picker.getByRole("group", {
          name: label,
          exact: true,
        });
      };
      const first = await choose(x);
      await expect(
        page.getByRole("button", { name: "Preview impact", exact: true }),
      ).toBeDisabled();
      await first.getByText("Custom permissions", { exact: true }).click();
      for (const label of [
        "View server",
        "View server members",
        "Invite server members",
        "Read live logs",
      ]) {
        await first.getByRole("searchbox", { name: "Find an action" }).fill(label);
        await first.getByText(label, { exact: true }).click();
        await expect(first.getByRole("checkbox", { name: label, exact: true })).toBeChecked();
      }
      const second = await choose(y);
      await second.getByText("Named roles", { exact: true }).click();
      await second.getByText(id, { exact: true }).click();
      await page
        .getByRole("button", { name: "Preview impact", exact: true })
        .click();
      const review = page.getByRole("dialog").filter({
        has: page.getByRole("heading", { name: "Preview impact" }),
      });
      for (const target of [x, y]) {
        const item = review.getByRole("group", {
          name: [target.cluster, target.namespace, target.name].join(" / "),
          exact: true,
        });
        await expect(item.getByRole("heading", { name: target.name, exact: true })).toBeVisible();
        await item.getByText("Server identity", { exact: true }).click();
        await expect(item.getByText(target.uid, { exact: true })).toBeVisible();
      }
      const createdResponse = page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname === "/users/invitations" &&
          r.request().method() === "POST",
      );
      await page
        .getByRole("button", { name: "Confirm change", exact: true })
        .click();
      const created = await createdResponse;
      expect(created.ok(), await created.text()).toBe(true);
      createdID = (await created.json()).id;
      expect(createdID).toBeGreaterThan(0);
      const alex = await ctx.newPage();
      await alex.goto("/login");
      await new LoginPage(alex).login(who, pwd);
      await alex.waitForURL((url) => !url.pathname.startsWith("/login"));
      const expectFleet = async (...visible: typeof targets) => {
        const returned = await openServerList(alex);
        for (const server of visible) {
          expect(returned).toContainEqual(server);
          await expect(alex.getByText(server.name, { exact: true }).first()).toBeVisible();
        }
        for (const server of targets.filter((target) => !visible.includes(target))) {
          expect(returned.map((target) => target.name)).not.toContain(server.name);
          await expect(alex.getByText(server.name, { exact: true })).toHaveCount(0);
        }
      };
      await expectFleet(x, y);
      await openMembers(alex, x.name, x.uid);
      const memberPath = "/servers/" + x.name + "/access/members";
      // Server invite authority alone must not reveal which accounts exist.
      await expect(alex.getByRole("button", { name: "Invite member" })).toHaveCount(0);
      for (const username of [buddy, "missing-" + stamp]) {
        const denied = await apiSend(ctx.request, "POST", memberPath + "/preview?namespace=" + namespace, {
          operation: "invite", subject: username, grants: [{ action: "server.view" }],
        });
        expect(denied.status(), await denied.text()).toBe(403);
      }
      // Add only exact account lookup. The server grants and login stay unchanged.
      const lookup = await seedRole(request, { name: "lookup-" + stamp, permissions: ["users:lookup"] });
      clean.push(lookup);
      const assigned = await apiSend(request, "PATCH", "/users/" + createdID, { role: lookup.name });
      expect(assigned.ok(), await assigned.text()).toBe(true);
      await openMembers(alex, x.name, x.uid);
      await expect(
        alex.getByRole("button", { name: "Invite member" }),
      ).toBeVisible();
      await expect(
        alex.getByRole("button", { name: "Edit", exact: true }),
      ).toHaveCount(0);
      await expect(
        alex.getByRole("button", { name: "Remove", exact: true }),
      ).toHaveCount(0);
      await alex.getByRole("button", { name: "Invite member" }).click();
      await alex.getByLabel("Exact username").fill(buddy);
      await expect(
        alex.getByRole("button", { name: "Preview impact" }),
      ).toBeDisabled();
      await alex.getByText("Custom permissions", { exact: true }).click();
      await alex.getByRole("searchbox", { name: "Find an action" }).fill("server.view");
      await alex.getByText("View server", { exact: true }).click();
      await alex.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        alex.getByRole("button", { name: "Confirm change" }),
      ).toBeVisible();
      await alex.getByRole("button", { name: "Confirm change" }).click();
      await expect(alex.getByText(buddy, { exact: true })).toBeVisible();
      const over = await apiSend(
        ctx.request,
        "POST",
        memberPath + "/preview?namespace=" + namespace,
        {
          operation: "invite",
          subject: other.username,
          grants: [{ action: "power.stop" }],
        },
      );
      expect(over.status()).toBe(403);
      const edited = await apiSend(
        ctx.request,
        "PUT",
        memberPath + "/" + subject.id + "?namespace=" + namespace,
        { operation: "edit", userId: subject.id, roleIds: [id] },
      );
      expect([403, 404]).toContain(edited.status());
      await alex.goto(detail(y.name, y.uid));
      await expect(
        alex.getByRole("tab", { name: "Overview", exact: true }),
      ).toBeVisible();
      await expect(
        alex.getByRole("tab", { name: "Access", exact: true }),
      ).toHaveCount(0);
      const hidden = await ctx.request.get(location(z.name), {
        headers: { Accept: "application/json" },
      });
      expect([403, 404]).toContain(hidden.status());

      await openLibrary(page);
      await page
        .locator("article")
        .filter({ has: page.getByRole("heading", { name: id, exact: true }) })
        .getByRole("button", { name: "Edit", exact: true })
        .click();
      await page.getByRole("searchbox", { name: "Find an action" }).fill("events.view");
      await page.getByText("View server events", { exact: true }).click();
      await page.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        page.getByRole("heading", { name: "Before", exact: true }),
      ).toBeVisible();
      await expect(
        page.getByRole("heading", { name: "After", exact: true }),
      ).toBeVisible();
      const roleAssignment = page.getByRole("list", { name: "Affected assignments" })
        .getByRole("listitem")
        .filter({ has: page.getByText(y.name, { exact: true }) })
        .filter({ has: page.getByText(y.cluster + " · " + y.namespace, { exact: true }) });
      await roleAssignment.getByText("Server identity", { exact: true }).click();
      await expect(roleAssignment.getByText(y.uid, { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Confirm change" }).click();
      await expect(
        page.getByRole("heading", { name: "Server Role Library", exact: true }),
      ).toBeVisible();
      await page.goto("/users");
      await page.getByRole("button", { name: who, exact: true }).click();
      await expect(
        page.getByRole("heading", { name: who + " · Access", exact: true }),
      ).toBeVisible();
      await expect(
        page.getByText(x.name, { exact: false }).first(),
      ).toBeVisible();
      await expect(
        page.getByText(y.name, { exact: false }).first(),
      ).toBeVisible();

      await change(
        request,
        "/scope-roles" + scopeQuery,
        {
          operation: "create",
          name: scopeRole,
          permissions: [],
          serverRoleIds: [id],
        },
        "POST",
        "/scope-roles/preview" + scopeQuery,
      );
      scopeCreated = true;
      await page.goto("/clusters/local?tab=access&ns=" + namespace);
      await page.getByRole("button", { name: "Assign role" }).click();
      await page.getByLabel("Exact username").fill(who);
      await page.getByRole("button", { name: /Role name/ }).click();
      await page.getByRole("option", { name: scopeRole, exact: true }).click();
      await page.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        page.getByRole("heading", { name: "After", exact: true }),
      ).toBeVisible();
      await page.getByRole("button", { name: "Confirm change" }).click();
      const scopedAssignment = page.getByRole("listitem", { name: who, exact: true })
        .filter({ has: page.getByText(scopeRole, { exact: true }) });
      await expect(scopedAssignment).toBeVisible();
      await expectFleet(x, y, z);
      await page.goto("/users");
      await page.getByRole("button", { name: who, exact: true }).click();
      const personBinding = page.getByRole("listitem", {
        name: scopeRole,
        exact: true,
      });
      await personBinding
        .getByRole("button", { name: "Remove", exact: true })
        .click();
      await page.getByRole("button", { name: "Preview impact" }).click();
      await page.getByRole("button", { name: "Confirm change" }).click();
      await expect(
        page.getByRole("heading", { name: who + " · Access", exact: true }),
      ).toBeVisible();
      await expect(personBinding).toHaveCount(0);
      await page.goto("/clusters/local?tab=access&ns=" + namespace);
      await expect(
        page.getByRole("button", { name: "Assign role" }),
      ).toBeVisible();
      await expect(scopedAssignment).toHaveCount(0);
      await expectFleet(x, y);

      // Keep both direct and inherited authority effective when the UID-specific Block is applied.
      await change(
        request,
        "/users/" + createdID + "/bindings",
        {
          operation: "assign",
          roleName: scopeRole,
          kind: "workload",
          cluster: "local",
          namespace,
        },
        "POST",
      );
      for (const target of [x, y]) {
        const transferred = await apiSend(
          request,
          "POST",
          "/servers/" + target.name + ":transfer" + scopeQuery,
          { userId: createdID },
        );
        expect(transferred.ok(), await transferred.text()).toBe(true);
      }
      const stream = await ctx.newPage();
      await stream.goto("/servers");
      await expect
        .poll(
          async () => {
            return stream.evaluate(
              async (path) => {
                const state = window as Window & { accessTestWS?: WebSocket };
                if (state.accessTestWS?.readyState === WebSocket.OPEN)
                  return true;
                const ws = new WebSocket(
                  new URL(path, window.location.href.replace(/^http/, "ws")),
                );
                state.accessTestWS = ws;
                return new Promise<boolean>((resolve) => {
                  ws.onopen = () =>
                    setTimeout(
                      () => resolve(ws.readyState === WebSocket.OPEN),
                      500,
                    );
                  ws.onclose = () => resolve(false);
                  ws.onerror = () => resolve(false);
                });
              },
              "/ws/servers/" + x.name + "/logs/pod" + scopeQuery,
            );
          },
          { timeout: 60_000 },
        )
        .toBe(true);
      const rule = {
        id: block,
        cluster: "local",
        namespace,
        server: x.name,
        subjectUser: createdID,
        action: "server.view",
      };
      const denied = await apiSend(
        ctx.request,
        "POST",
        "/access/blocks/" + block + "/preview",
        { operation: "create", rule },
      );
      expect([403, 404]).toContain(denied.status());
      await change(request, "/access/blocks/" + block, {
        operation: "create",
        rule,
      });
      blockCreated = true;
      await expect
        .poll(
          () =>
            stream.evaluate(
              () =>
                (window as Window & { accessTestWS?: WebSocket }).accessTestWS
                  ?.readyState,
            ),
          { timeout: 8_000, intervals: [100, 200, 300] },
        )
        .toBe(3);
      for (const [method, suffix] of [
        ["POST", ":transfer"],
        ["POST", ":wipe-data"],
        ["DELETE", ""],
      ] as const) {
        const refused = await apiSend(
          ctx.request,
          method,
          "/servers/" + x.name + suffix + scopeQuery,
          { userId: other.id },
        );
        expect(refused.status()).toBe(404);
      }
      const siblingTransfer = await apiSend(
        ctx.request,
        "POST",
        "/servers/" + y.name + ":transfer" + scopeQuery,
        { userId: other.id },
      );
      expect(siblingTransfer.ok(), await siblingTransfer.text()).toBe(true);
      await expectFleet(y, z);
      expect([403, 404]).toContain(
        (
          await ctx.request.get(location(x.name), {
            headers: { Accept: "application/json" },
          })
        ).status(),
      );
      expect(
        (
          await ctx.request.get(location(y.name), {
            headers: { Accept: "application/json" },
          })
        ).status(),
      ).toBe(200);
      await change(request, "/access/blocks/" + block, { operation: "remove" });
      blockCreated = false;
      expect(
        (
          await ctx.request.get(location(x.name), {
            headers: { Accept: "application/json" },
          })
        ).status(),
      ).toBe(200);
      await stream.close();
    } finally {
      await ctx.close();
      if (blockCreated)
        await change(request, "/access/blocks/" + block, {
          operation: "remove",
        });
      if (createdID)
        await request.delete("/users/" + createdID, {
          headers: await seedHeaders(request),
        });
      for (const s of clean.reverse()) await s.cleanup(request);
      if (scopeCreated) {
        const p = await apiSend(
          request,
          "POST",
          "/scope-roles/preview" + scopeQuery,
          { operation: "delete", name: scopeRole },
        );
        if (p.ok())
          await apiSend(
            request,
            "DELETE",
            "/scope-roles/" +
              scopeRole +
              scopeQuery +
              "&preview=" +
              encodeURIComponent((await p.json()).preview),
          );
      }
      if (roleCreated)
        await change(request, rolePath(id), { operation: "delete" });
    }
  });

  test("a template-only referee sees existing and future matches while independent assignments survive scope edits", async ({
    page,
    browser,
    request,
  }) => {
    test.setTimeout(240_000);
    const tag = Date.now().toString(36),
      roleName = "match-crew-" + tag;
    const scopeQuery = "?namespace=" + namespace;
    const clean: Seeded[] = [];
    const ctx = await browser.newContext({
      baseURL: "http://localhost:5173",
      storageState: { cookies: [], origins: [] },
    });
    const workRolePath = "/scope-roles/" + roleName + scopeQuery;
    let roleCreated = false;
    let policyPath = "";
    try {
      const cs2 = await seedRefereeTemplate(request, tag),
        valheim = await seedTemplate(request, "valheim-" + tag);
      clean.push(cs2, valheim);
      const proposalPath = "/access/templates/" + cs2.name;
      await change(request, proposalPath, { operation: "approve" });
      policyPath = proposalPath;
      const publication = await read<{ policy: RefereePolicy }>(request, policyPath);
      const { policy } = publication;
      expect(policy.declared.administrator).toEqual(["pause", "resume"]);
      expect(policy.activatedRecommendations["power-user"]).toBeUndefined();
      const selectors = policy.permissions.pause.grant.selectors;
      expect(selectors).toEqual([expect.objectContaining({ actionId: "pause-match" })]);
      const scopeRoleId = Object.keys(publication.policy.roles).find(
        (k) => publication.policy.roles[k].id === "match-referee",
      );
      if (!scopeRoleId) throw new Error("Match referee was not published");
      expect(policy.roles[scopeRoleId].permissions).toEqual(["match-status", "pause", "resume"]);
      const ref = await seedUser(request, {
        username: "ref-" + tag,
        role: "@assigned-servers-only",
      });
      clean.push(ref);
      const createServer = async (label: string, template: string) => {
        const item = await seedServer(request, {
          name: label + "-" + tag,
          template,
        });
        clean.push(item);
        return item;
      };
      const existing = await createServer("match", cs2.name);
      let outsider = await createServer("other", valheim.name);
      const independent = await createServer("direct", valheim.name);
      const directPath = "/servers/" + independent.name + "/access/members";
      await change(
        request,
        directPath + scopeQuery,
        {
          operation: "invite",
          userId: ref.id,
          grants: [{ action: "server.view" }],
        },
        "POST",
        directPath + "/preview" + scopeQuery,
      );
      await change(
        request,
        "/scope-roles" + scopeQuery,
        {
          operation: "create",
          name: roleName,
          permissions: ["audit:scope:read"],
          serverRoleIds: [scopeRoleId],
        },
        "POST",
        "/scope-roles/preview" + scopeQuery,
      );
      roleCreated = true;
      const bindings = "/users/" + ref.id + "/bindings";
      await change(
        request,
        bindings,
        {
          operation: "assign",
          roleName,
          kind: "workload",
          cluster: "local",
          namespace,
        },
        "POST",
      );
      const reviewer = await ctx.newPage();
      await reviewer.goto("/login");
      await new LoginPage(reviewer).login(ref.username, ref.password);
      await reviewer.waitForURL((url) => !url.pathname.startsWith("/login"));
      const expectVisibility = async (seen: SeededServer[], unseen: SeededServer[]) => {
        for (const server of seen) await waitForVisibleServer(ctx.request, server);
        const returned = await openServerList(reviewer);
        expect(returned).toHaveLength(seen.length);
        for (const s of seen) {
          expect(returned).toContainEqual({ name: s.name, uid: s.uid, cluster: "local", namespace });
          await expect(reviewer.getByText(s.name, { exact: true }).first()).toBeVisible();
        }
        for (const s of unseen) {
          expect(returned.map((target) => target.name)).not.toContain(s.name);
          await expect(reviewer.getByText(s.name, { exact: true })).toHaveCount(
            0,
          );
          expect(
            (
              await ctx.request.get(location(s.name), {
                headers: { Accept: "application/json" },
              })
            ).status(),
          ).toBe(404);
        }
      };
      await expectVisibility([existing, independent], [outsider]);
      const match = await createServer("future-match", cs2.name),
        elsewhere = await createServer("future-other", valheim.name);
      await expectVisibility(
        [existing, match, independent],
        [outsider, elsewhere],
      );
      await reviewer.goto(detail(existing.name, existing.uid));
      const controls = refereeControls(request, reviewer, existing);
      await controls.beforeBlock();
      const id = "pause-" + tag;
      await change(request, "/access/blocks/" + id, {
        operation: "create",
        rule: {
          id, cluster: "local", namespace, server: existing.name, serverUid: existing.uid,
          subjectUser: ref.id, action: "actions.run", selectors,
        },
      });
      try {
        await controls.duringBlock();
      } finally {
        await change(request, "/access/blocks/" + id, { operation: "remove" });
      }
      await controls.afterBlock();

      // templateRef is immutable. The supported change creates a new UID at the same name.
      const replaceTemplate = async (server: SeededServer, template: string) => {
        const target = location(server.name);
        const old = await read<{ metadata: { uid: string } }>(request, target);
        expect(old.metadata.uid).toBe(server.uid);
        const removed = await deleteSeededServer(request, server);
        expect(removed.status(), await removed.text()).toBe(204);
        await expect
          .poll(
            async () =>
              (
                await request.get(target, {
                  headers: { Accept: "application/json" },
                })
              ).status(),
            { timeout: 60_000 },
          )
          .toBe(404);
        const next = await recreateSeededServer(request, server, template);
        clean.push(next);
        expect(next.uid).not.toBe(server.uid);
        await waitForVisibleServer(request, next, template);
        // Cleanup of the old fixture must never delete its replacement.
        const stale = await deleteSeededServer(request, server);
        expect(stale.status()).toBe(409);
        const replacement = await read<{ metadata: { uid: string; deletionTimestamp?: string } }>(request, target);
        expect(replacement.metadata.uid).toBe(next.uid);
        expect(replacement.metadata.deletionTimestamp).toBeUndefined();
        return next;
      };
      outsider = await replaceTemplate(outsider, cs2.name);
      await expectVisibility(
        [existing, match, outsider, independent],
        [elsewhere],
      );
      const previousUID = outsider.uid;
      outsider = await replaceTemplate(outsider, valheim.name);
      await expectVisibility(
        [existing, match, independent],
        [outsider, elsewhere],
      );
      // A stale pin must not disclose that a now-hidden replacement exists.
      const hidden = await ctx.request.get(location(outsider.name), {
        headers: {
          Accept: "application/json",
          "X-Gameplane-Server-UID": previousUID,
        },
      });
      expect(hidden.status()).toBe(404);
      const savedBindings = await read<{ roleName: string }[]>(
        request,
        bindings + "?cluster=local",
      );
      expect(savedBindings.filter((b) => b.roleName === roleName)).toHaveLength(
        1,
      );
      await page.goto("/clusters/local?tab=access&ns=" + namespace);
      const card = page.getByRole("listitem", { name: roleName, exact: true });
      await card.getByRole("button", { name: "Edit", exact: true }).click();
      const referee = page.getByRole("checkbox", { name: new RegExp("Match referee " + tag) });
      await expect(referee).toBeChecked();
      await referee.press("Space");
      await expect(referee).not.toBeChecked();
      await page.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        page.getByText(new RegExp(existing.name)).first(),
      ).toBeVisible();
      await expect(
        page.getByText(new RegExp(match.name)).first(),
      ).toBeVisible();
      await expect(page.getByText(/future servers/i)).toBeVisible();
      const scopeSaved = page.waitForResponse(
        (r) =>
          r.request().method() === "PUT" &&
          new URL(r.url()).pathname === "/scope-roles/" + roleName,
      );
      await page.getByRole("button", { name: "Confirm change" }).click();
      expect((await scopeSaved).ok()).toBe(true);
      await expectVisibility(
        [independent],
        [existing, match, outsider, elsewhere],
      );
      expect(
        (
          await ctx.request.get("/scope-audit" + scopeQuery, {
            headers: { Accept: "application/json" },
          })
        ).status(),
      ).toBe(200);
      await checkScopedAudit(reviewer, roleName);
    } finally {
      await ctx.close();
      if (policyPath)
        await change(request, policyPath, { operation: "withdraw" });
      for (const item of clean.reverse()) await item.cleanup(request);
      if (roleCreated) {
        const p = await apiSend(
          request,
          "POST",
          "/scope-roles/preview" + scopeQuery,
          { operation: "delete", name: roleName },
        );
        if (p.ok())
          await apiSend(
            request,
            "DELETE",
            workRolePath +
              "&preview=" +
              encodeURIComponent((await p.json()).preview),
          );
      }
    }
  });
});

async function checkScopedAudit(page: Page, roleName: string) {
  const panelReads: string[] = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.resourceType() === "fetch" && path.startsWith("/admin/audit")) panelReads.push(path);
  });
  const listing = page.waitForResponse(response => new URL(response.url()).pathname === "/scope-audit");
  await page.getByRole("link", { name: "Audit log", exact: true }).click();
  const response = await listing;
  expect(response.status()).toBe(200);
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

async function waitForVisibleServer(
  request: APIRequestContext,
  server: SeededServer,
  expectedTemplate?: string,
) {
  // A change between the initial lookup and the detail projection fails
  // closed. Only absence is transient. A stale pin or wrong UID must fail.
  await expect.poll(async () => {
    const response = await request.get(location(server.name), {
      headers: { Accept: "application/json", "X-Gameplane-Server-UID": server.uid },
    });
    if (response.status() === 404) return false;
    expect(response.status(), server.name).toBe(200);
    const current: {
      metadata: { name: string; namespace: string; uid: string; annotations?: Record<string, string> };
      spec?: { templateRef?: { name: string } };
      status?: { templateRevision?: { effective?: string } };
    } = await response.json();
    expect(current.metadata).toMatchObject({ name: server.name, namespace, uid: server.uid });
    if (!expectedTemplate) return true;

    // Only the admin reads the operator's admitted snapshot. The referee
    // must be able to verify identity without access to template settings.
    expect(current.spec?.templateRef?.name).toBe(expectedTemplate);
    const pin = current.metadata.annotations?.["gameplane.local/effective-template-revision"];
    return !!pin && current.status?.templateRevision?.effective === pin;
  }, { timeout: 45_000, message: "Waiting for " + server.name + " at UID " + server.uid }).toBe(true);
}

type FleetTarget = { name: string; uid: string; cluster: string; namespace: string };

async function openServerList(page: Page): Promise<FleetTarget[]> {
  // A fleet read can outlast the UI assertion timeout. Observe the new
  // document's response so a poll from the previous page cannot win.
  const listing = page
    .waitForEvent("framenavigated", (frame) => frame === page.mainFrame())
    .then(() => page.waitForResponse((response) => {
      if (new URL(response.url()).pathname !== "/fleet/servers" ||
          response.request().method() !== "GET") return false;
      // Reloading after the dashboard can exhaust the shared fleet
      // budget. Verify the backoff signal and wait for the browser's
      // own retry. Any other response must satisfy the checks below.
      if (response.status() !== 429) return true;
      expect(response.headers()["retry-after"]).toBe("1");
      return false;
    }, { timeout: 15_000 }));
  const [response] = await Promise.all([listing, page.goto("/servers")]);
  expect(response.status()).toBe(200);
  const fleet: { items: { target: FleetTarget }[] } = await response.json();
  return fleet.items.map((item) => item.target);
}
