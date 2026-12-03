import {
  test,
  expect,
  type APIRequestContext,
  type Page,
} from "@playwright/test";
import { LoginPage } from "../../pages/LoginPage";
import {
  apiSend,
  seedHeaders,
  seedServer,
  seedTemplate,
  seedUser,
  type Seeded,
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
    page.getByRole("heading", { name: "Direct memberships" }),
  ).toBeVisible();
}
async function openLibrary(page: Page) {
  await page.goto("/users");
  await page.getByRole("tab", { name: "Server role library" }).click();
}
test.describe("per-server access on a live panel", () => {
  test.skip(
    process.env.GAMEPLANE_E2E_TARGET !== "live",
    "Requires a real API and verified Kubernetes UIDs.",
  );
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
      const targets = [] as {
        name: string;
        uid: string;
        cluster: string;
        namespace: string;
      }[];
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
        page.getByRole("button", { name: "Create user", exact: true }),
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
      await page.getByRole("option",{name:"Assigned servers only",exact:true}).click();
      await page.getByRole("button",{name:"Add server access",exact:true}).click();
      const picker=page.getByRole("group",{name:"Server access",exact:true});
      const choose=async(t:typeof x)=>{
        await picker.getByRole("combobox").selectOption({label:[t.cluster,t.namespace,t.name].join(" / ")});
        await picker.getByRole("button",{name:"Add",exact:true}).click();
        return picker.locator("div").filter({has:page.locator("strong").filter({hasText:t.uid})}).filter({has:page.getByRole("radio",{name:"Custom permissions"})}).last();
      };
      const first=await choose(x);
      await expect(page.getByRole("button",{name:"Preview impact",exact:true})).toBeDisabled();
      await first.getByRole("radio",{name:"Custom permissions"}).check();
      for(const key of ["server.view","members.view","members.invite","logs.live"]){
        await first.getByRole("checkbox",{name:key,exact:true}).check();
      }
      const second=await choose(y);
      await second.getByRole("radio",{name:"Named roles"}).check();
      await second.getByRole("checkbox",{name:id,exact:true}).check();
      await page.getByRole("button",{name:"Preview impact",exact:true}).click();
      await expect(page.getByRole("heading",{name:new RegExp(x.uid)})).toBeVisible();
      await expect(page.getByRole("heading",{name:new RegExp(y.uid)})).toBeVisible();
      const createdResponse=page.waitForResponse(r=>new URL(r.url()).pathname==="/users/invitations"&&r.request().method()==="POST");
      await page.getByRole("button",{name:"Confirm change",exact:true}).click();
      const created=await createdResponse;
      expect(created.ok(),await created.text()).toBe(true);
      createdID=(await created.json()).id;
      expect(createdID).toBeGreaterThan(0);
      const alex = await ctx.newPage();
      await alex.goto("/login");
      await new LoginPage(alex).login(who, pwd);
      await alex.waitForURL((url) => !url.pathname.startsWith("/login"));
      await alex.goto("/servers");
      await expect(
        alex.getByText(x.name, { exact: true }).first(),
      ).toBeVisible();
      await expect(
        alex.getByText(y.name, { exact: true }).first(),
      ).toBeVisible();
      await expect(alex.getByText(z.name, { exact: true })).toHaveCount(0);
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
      await alex.getByLabel("Custom permissions").check();
      await alex.getByRole("checkbox", { name: /^server\.view\b/ }).check();
      await alex.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        alex.getByRole("button", { name: "Confirm change" }),
      ).toBeVisible();
      await alex.getByRole("button", { name: "Confirm change" }).click();
      await expect(alex.getByText(buddy, { exact: true })).toBeVisible();
      const memberPath = "/servers/" + x.name + "/access/members";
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
      await page
        .getByRole("checkbox", { name: "events.view", exact: true })
        .check();
      await page.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        page.getByRole("heading", { name: "Before", exact: true }),
      ).toBeVisible();
      await expect(
        page.getByRole("heading", { name: "After", exact: true }),
      ).toBeVisible();
      await expect(page.getByText(new RegExp(y.uid)).first()).toBeVisible();
      await page.getByRole("button", { name: "Confirm change" }).click();
      await expect(
        page.getByRole("heading", { name: "Server role library", exact: true }),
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
      await page.getByLabel("Account ID").fill(String(createdID));
      await page.getByLabel("Role name").selectOption(scopeRole);
      await page.getByRole("button", { name: "Preview impact" }).click();
      await expect(
        page.getByRole("heading", { name: "After", exact: true }),
      ).toBeVisible();
      await page.getByRole("button", { name: "Confirm change" }).click();
      const scopedAssignment = page
        .locator("div.border-t")
        .filter({ hasText: who })
        .filter({ hasText: scopeRole });
      await expect(scopedAssignment).toBeVisible();
      await alex.goto("/servers");
      await expect(
        alex.getByText(z.name, { exact: true }).first(),
      ).toBeVisible();
      await scopedAssignment
        .getByRole("button", { name: "Remove", exact: true })
        .click();
      await page.getByRole("button", { name: "Preview impact" }).click();
      await page.getByRole("button", { name: "Confirm change" }).click();
      await expect(scopedAssignment).toHaveCount(0);
      await alex.goto("/servers");
      await expect(
        alex.getByText(y.name, { exact: true }).first(),
      ).toBeVisible();
      await expect(alex.getByText(z.name, { exact: true })).toHaveCount(0);

      // Keep both direct and inherited authority effective when the UID-specific Block is applied.
      await change(request,"/users/"+createdID+"/bindings",{operation:"assign",roleName:scopeRole,kind:"workload",cluster:"local",namespace},"POST");
      for (const target of [x,y]){
        const transferred=await apiSend(request,"POST","/servers/"+target.name+":transfer"+scopeQuery,{userId:createdID});
        expect(transferred.ok(),await transferred.text()).toBe(true);
      }
      const stream=await ctx.newPage();
      await stream.goto("/servers");
      await expect.poll(async()=>{
        return stream.evaluate(async path=>{
          const state=window as Window & {accessTestWS?:WebSocket};
          if(state.accessTestWS?.readyState===WebSocket.OPEN)return true;
          const ws=new WebSocket(new URL(path,window.location.href.replace(/^http/,"ws")));
          state.accessTestWS=ws;
          return new Promise<boolean>(resolve=>{
            ws.onopen=()=>setTimeout(()=>resolve(ws.readyState===WebSocket.OPEN),500);
            ws.onclose=()=>resolve(false);ws.onerror=()=>resolve(false);
          });
        },"/ws/servers/"+x.name+"/logs/pod"+scopeQuery);
      },{timeout:60_000}).toBe(true);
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
      await expect.poll(()=>stream.evaluate(()=>(window as Window & {accessTestWS?:WebSocket}).accessTestWS?.readyState),{timeout:8_000,intervals:[100,200,300]}).toBe(3);
      for(const [method,suffix] of [["POST",":transfer"],["POST",":wipe-data"],["DELETE",""]] as const){
        const refused=await apiSend(ctx.request,method,"/servers/"+x.name+suffix+scopeQuery,{userId:other.id});
        expect(refused.status()).toBe(404);
      }
      const siblingTransfer=await apiSend(ctx.request,"POST","/servers/"+y.name+":transfer"+scopeQuery,{userId:other.id});
      expect(siblingTransfer.ok(),await siblingTransfer.text()).toBe(true);
      await alex.goto("/servers");
      await expect(
        alex.getByText(y.name, { exact: true }).first(),
      ).toBeVisible();
      await expect(alex.getByText(x.name, { exact: true })).toHaveCount(0);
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
      await change(request,"/access/blocks/"+block,{operation:"remove"});
      blockCreated=false;
      expect((await ctx.request.get(location(x.name),{headers:{Accept:"application/json"}})).status()).toBe(200);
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
});
