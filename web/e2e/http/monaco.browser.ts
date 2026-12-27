import { expect, test } from "@playwright/test";
import { makeFileEntry, makePlayers, makeServer, makeTemplate, makeUser } from "../../src/test/factories";

function browserCapabilities() {
  return {
    secure: self.isSecureContext,
    isolated: self.crossOriginIsolated,
    sharedMemory: typeof SharedArrayBuffer !== "undefined",
    jspi: "Suspending" in WebAssembly && "promising" in WebAssembly,
  };
}

test("checks and completes a TypeScript file over plain LAN HTTP", async ({ page }) => {
  const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" };
  const content = 'const port: number = "25565";';
  const file = makeFileEntry({ name: "server.ts", path: "/server.ts", size: content.length });
  const availableActions = ["server.view", "files.list", "files.read", "files.write"];
  const fixtures: Record<string, unknown> = {
    "/auth/locale": { defaultLanguage: "en" },
    "/users/me": makeUser(),
    "/users/me/servers": { items: [] },
    "/clusters": { items: [] },
    "/fleet/servers": { items: [], partial: false, issues: [], totalReturned: 0 },
    "/admin/installation": { standalone: false, localCluster: false },
    "/admin/telemetry/notice": { pending: false },
    "/servers/alpha": makeServer({ metadata: { uid: target.uid } }),
    "/servers/alpha/template": makeTemplate(),
    "/servers/alpha/access": {
      target, availableActions, permissions: [], canWrite: false, canControl: false, canConsole: false,
      canDelete: false, fullSettings: false, isOwner: false, isCollaborator: false,
    },
    "/servers/alpha/events": [],
    "/servers/alpha/players": makePlayers(),
    "/servers/alpha/files/list": [file],
    "/templates": { items: [makeTemplate()] },
    "/templates/minecraft-vanilla": makeTemplate(),
    "/modules": { items: [] },
  };
  await page.route(url => url.pathname in fixtures || url.pathname.startsWith("/servers/alpha/files/") ||
    url.pathname === "/servers/alpha/access/preview", async route => {
    if (route.request().isNavigationRequest()) return route.continue();
    const { pathname: path, searchParams } = new URL(route.request().url());
    if (path === "/servers/alpha/access/preview") {
      const preview = route.request().postDataJSON() as {
        expectedUid: string;
        requests: { action: string; selector?: {path?: string; mode?: string} }[];
      };
      expect(preview.expectedUid).toBe(target.uid);
      expect(searchParams.get("namespace")).toBe(target.namespace);
      return route.fulfill({ json: preview.requests.map(({action, selector}) => {
        const allowed = selector?.mode === "exact" && (action === "files.list"
          ? selector.path === "." || selector.path === file.name
          : ["files.read", "files.write"].includes(action) && selector.path === file.name);
        return { status: allowed ? "permitted" : "denied" };
      }) });
    }
    if (path.startsWith("/servers/alpha/files/") && !(path in fixtures)) {
      expect(searchParams.get("path")).toBe(file.path);
      expect(route.request().headers()["x-gameplane-server-uid"]).toBe(target.uid);
    }
    if (path === "/servers/alpha/files/read") return route.fulfill({ contentType: "text/plain", body: content });
    if (path === "/servers/alpha/files/write") return route.fulfill({ status: 204 });
    if (!(path in fixtures)) return route.fulfill({status:403});
    return route.fulfill({ json: fixtures[path] });
  });
  await page.goto("/servers/alpha?cluster=local&ns=gameplane-games");
  const expected = { secure: false, isolated: false, sharedMemory: false, jspi: true };
  expect(await page.evaluate(browserCapabilities)).toEqual(expected);
  await page.getByRole("tab", { name: "Files", exact: true }).click();
  const workerStarted = page.waitForEvent("worker", worker => /\/monaco-ts-worker-[^/]+\.js$/.test(new URL(worker.url()).pathname));
  const openedAt = performance.now();
  await page.getByText("server.ts", { exact: true }).click();
  const worker = await workerStarted;
  expect(await worker.evaluate(browserCapabilities)).toEqual(expected);

  const editor = page.locator(".monaco-editor");
  await expect(editor.locator(".squiggly-error").first()).toBeVisible({ timeout: 60_000 });
  const startupMs = Math.round(performance.now() - openedAt);
  await editor.locator(".view-line").first().click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.insertText("const port: number = 25565;");
  await expect(editor.locator(".squiggly-error")).toHaveCount(0);
  await page.keyboard.press("End");
  await page.keyboard.press("Enter");
  await page.keyboard.insertText("port.toF");
  const requestedAt = performance.now();
  await page.keyboard.press("Control+Space");
  await expect(editor.getByRole("listbox", { name: "Suggest" }).getByText("toFixed", { exact: true })).toBeVisible();
  console.log(`Plain HTTP TS7: file click to first error ${startupMs} ms, completion shortcut to suggestion ${Math.round(performance.now() - requestedAt)} ms`);
});
