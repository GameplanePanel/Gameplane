import { test, expect, type APIRequestContext } from "@playwright/test";
import { makeModuleTemplate, makeServer, notLive, openServer, signIn, stamp, waitForPhase } from "./_fixtures";

test.describe("live: typed admin actions", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const server = `e2e-act-${id}`;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    test.setTimeout(300_000);
    const template = await makeModuleTemplate(request, `${server}-t`, {
      command: ["sh", "-c", "while read -r line; do echo got:$line; done"],
      capabilities: {
        actions: [{
          id: "announce",
          displayName: "Announce",
          command: "say {{.Params.message}} {{.Params.times}} {{.Params.tone}}",
          transport: "stdin",
          params: [
            { name: "message", displayName: "Message", type: "string", required: true },
            { name: "times", displayName: "Times", type: "int", required: true, default: "1" },
            { name: "tone", displayName: "Tone", type: "enum", enum: ["calm", "loud"], default: "calm" },
          ],
        }],
      },
    });
    cleanups.push(template.cleanup);
    cleanups.unshift((await makeServer(request, server, template.name)).cleanup);
  });

  test.afterAll(async ({ request }) => {
    for (const cleanup of cleanups) await cleanup(request);
  });

  test("the dialog is built from the parameters and sends the typed command", async ({ page, request }) => {
    test.setTimeout(300_000);
    await signIn(page);
    await waitForPhase(request, server, "Running");
    await openServer(page, server, "Overview");

    await page.getByRole("button", { name: "Announce" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("heading", { name: "Announce" })).toBeVisible();
    const run = dialog.getByRole("button", { name: "Run" });
    await expect(run).toBeDisabled();

    await dialog.getByLabel("Message").fill("dinner");
    await dialog.getByLabel("Times").fill("soon");
    await expect(dialog.getByRole("alert").first()).toBeVisible();
    await expect(run).toBeDisabled();
    await dialog.getByLabel("Times").fill("3");
    await dialog.getByRole("button", { name: /Tone/ }).click();
    await page.getByRole("option", { name: "loud" }).click();
    await run.click();
    await expect(page.getByText("Announce sent", { exact: true })).toBeVisible();

    await page.getByRole("tablist", { name: "Server detail tabs" }).getByRole("tab", { name: "Console" }).click();
    await expect(page.locator(".xterm-rows").filter({ hasText: "got:say dinner 3 loud" }).first())
      .toBeVisible({ timeout: 30_000 });
  });
});
