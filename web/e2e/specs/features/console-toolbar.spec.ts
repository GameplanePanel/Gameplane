import { test, expect, type APIRequestContext } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { makeServer, makeTemplate, notLive, openServer, signIn, stamp, waitForPhase } from "./_fixtures";

test.describe("live: console toolbar", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const server = `e2e-con-${id}`;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    const template = await makeTemplate(request, `${server}-t`, { command: ["sh"] });
    cleanups.push(template.cleanup);
    cleanups.unshift((await makeServer(request, server, template.name)).cleanup);
  });

  test.afterAll(async ({ request }) => {
    for (const cleanup of cleanups) await cleanup(request);
  });

  test("history, download, clear and fullscreen work on one live stream", async ({ page, request }) => {
    test.setTimeout(300_000);
    await signIn(page);
    await waitForPhase(request, server, "Running");
    const sockets: string[] = [];
    page.on("websocket", (ws) => {
      if (ws.url().includes("console-pty")) sockets.push(ws.url());
    });
    await openServer(page, server, "Console");

    const input = page.getByPlaceholder(/recalls history/);
    const terminal = page.locator(".xterm-rows").first();
    const send = async (text: string) => {
      await input.fill(`echo ${text}-$((40+2))`);
      await expect(page.getByRole("button", { name: "Send" })).toBeEnabled({ timeout: 30_000 });
      await input.press("Enter");
      // The expanded sum only exists in the shell's answer, not the typed line.
      await expect(terminal).toContainText(`${text}-42`, { timeout: 30_000 });
    };
    await send("first");
    // React opens the stream twice when the tab mounts in development mode.
    const opened = sockets.length;
    await send("second");

    await input.press("ArrowUp");
    await expect(input).toHaveValue("echo second-$((40+2))");
    await input.press("ArrowUp");
    await expect(input).toHaveValue("echo first-$((40+2))");
    await input.press("ArrowDown");
    await expect(input).toHaveValue("echo second-$((40+2))");
    await input.fill("");

    const downloading = page.waitForEvent("download");
    await page.getByRole("button", { name: "Download terminal buffer" }).click();
    const download = await downloading;
    expect(download.suggestedFilename()).toBe(`${server}-console.log`);
    const saved = await readFile(await download.path(), "utf8");
    expect(saved).toContain("first-42");
    expect(saved).toContain("second-42");

    await page.getByRole("button", { name: "Clear terminal" }).click();
    await expect(terminal).not.toContainText("first-42");
    await send("after-clear");

    await page.getByRole("button", { name: "Toggle fullscreen" }).click();
    await expect.poll(() => page.evaluate(() => document.fullscreenElement !== null)).toBe(true);
    await expect(terminal).toContainText("after-clear-42");
    await page.evaluate(() => document.exitFullscreen());
    await send("after-fullscreen");

    expect(sockets, "toolbar buttons must not reconnect the stream").toHaveLength(opened);
  });
});
