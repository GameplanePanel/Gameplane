import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { notLive, signIn } from "./_fixtures";

test.describe("live: admin system logs", () => {
  test.skip(notLive, "live-only spec");

  test("shows the API and operator streams separately, follows and downloads them", async ({ page }) => {
    test.setTimeout(120_000);
    await signIn(page);
    await page.goto("/admin/logs");
    await expect(page.getByRole("heading", { name: "System logs" })).toBeVisible();
    const pod = page.getByTitle("Pod currently streamed");
    const scroller = page.getByTestId("log-scroller");

    await expect(pod).toContainText("-api", { timeout: 30_000 });
    await expect(scroller).not.toBeEmpty();
    const apiPod = (await pod.innerText()).trim();

    await page.getByRole("tab", { name: "Operator" }).click();
    await expect(pod).toContainText("-operator", { timeout: 30_000 });
    await expect(scroller).not.toBeEmpty();
    const operatorPod = (await pod.innerText()).trim();
    expect(operatorPod).not.toBe(apiPod);

    const followed = page.waitForResponse((r) => {
      const url = new URL(r.url());
      return url.pathname === "/admin/system-logs/operator" && url.searchParams.get("follow") === "true";
    });
    // The input is visually hidden behind the drawn switch, so use the keyboard.
    await page.getByRole("switch", { name: "Follow" }).press("Space");
    expect((await followed).status()).toBe(200);
    await expect(scroller).not.toBeEmpty();

    const downloading = page.waitForEvent("download");
    await page.getByRole("button", { name: "Download" }).click();
    const download = await downloading;
    expect(download.suggestedFilename()).toMatch(/^gameplane-operator-.+\.log$/);
    const saved = await readFile(await download.path(), "utf8");
    // Raw records: the kubelet's timestamp, then the operator's own log line.
    expect(saved).toMatch(/^\d{4}-\S+Z \d{4}-\S+Z\s+INFO\s/m);
  });
});
