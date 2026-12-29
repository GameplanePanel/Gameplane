import { test, expect, type APIRequestContext } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  cleanupServerBackup, seedBackupDestination, type SeedBackupReceipt,
} from "../live/_seed";
import { makeServer, makeTemplate, notLive, openServer, signIn, stamp, waitForPhase } from "./_fixtures";

// The restic repository is created by TestE2E_ResticRepoReady, run by CI first.
function resticReady(): boolean {
  try {
    const context = `kind-${process.env.GAMEPLANE_E2E_CLUSTER ?? "gameplane-e2e"}`;
    return execFileSync("kubectl", ["--context", context, "-n", "gameplane-games", "get", "job",
      "e2e-restic-warmup", "-o", "jsonpath={.status.succeeded}"], { encoding: "utf8" }).trim() === "1";
  } catch {
    return false;
  }
}

test.describe("live: Backups page filters and detail drawer", () => {
  test.skip(notLive, "live-only spec");
  test.skip(!process.env.CI && !notLive && !resticReady(), "restic repo not warmed (run TestE2E_ResticRepoReady first)");

  const id = stamp();
  const server = `e2e-bk-${id}`;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];
  let receipt: SeedBackupReceipt | undefined;

  test.beforeAll(async ({ request }) => {
    const template = await makeTemplate(request, `${server}-t`);
    cleanups.push(template.cleanup);
    const made = await makeServer(request, server, template.name);
    cleanups.unshift(made.cleanup);
    cleanups.push((await seedBackupDestination(request, `${server}-d`)).cleanup);
  });

  test.afterAll(async ({ request }) => {
    if (receipt) await cleanupServerBackup(request, receipt);
    for (const cleanup of cleanups) await cleanup(request);
  });

  test("finds a backup by search, server and phase, and opens its details", async ({ page, request }) => {
    test.setTimeout(480_000);
    await signIn(page);
    await waitForPhase(request, server, "Running");
    await openServer(page, server, "Backups");
    const destination = page.getByRole("combobox", { name: "Destination" });
    if (await destination.count()) await destination.selectOption(`${server}-d`);
    const posted = page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === "/backups");
    await page.getByRole("button", { name: "Back up now", exact: true }).click();
    const response = await posted;
    expect(response.status()).toBe(201);
    const { metadata, accessTarget } = (await response.json()) as {
      metadata: { name: string; uid: string };
      accessTarget: { uid: string };
    };
    receipt = { name: metadata.name, uid: metadata.uid, server, serverUid: accessTarget.uid };

    await page.goto("/backups");
    const grid = page.getByRole("grid", { name: "Backups" });
    const mine = grid.getByRole("row").filter({ hasText: metadata.name });
    await expect(mine).toContainText("Succeeded", { timeout: 300_000 });

    const search = page.getByRole("textbox", { name: "Search backups, schedules or restores" });
    await search.fill(`nothing-${id}`);
    await expect(page.getByText("No backups match the current filters.")).toBeVisible();
    await search.fill(metadata.name);
    await expect(mine).toBeVisible();
    await search.fill("");

    const filterBy = async (field: "server" | "phase", option: string | RegExp) => {
      await page.getByRole("button", { name: /^Filter/ }).click();
      await page.getByRole("button", { name: new RegExp(`Filter by ${field}`) }).click();
      await page.getByRole("option", { name: option }).click();
      await page.getByRole("button", { name: "Apply" }).click();
    };
    await filterBy("server", new RegExp(`^${server} `));
    await expect(mine).toBeVisible();
    // Header row plus this server's single backup.
    await expect(grid.getByRole("row")).toHaveCount(2);
    await filterBy("phase", "Failed");
    await expect(page.getByText("No backups match the current filters.")).toBeVisible();
    await filterBy("phase", "Succeeded");

    await mine.getByText(metadata.name, { exact: true }).click();
    const drawer = page.getByRole("dialog");
    await expect(drawer.getByRole("heading", { name: "Backup details" })).toBeVisible();
    for (const text of [metadata.name, server, "Succeeded", "Achieved consistency", "Volume coverage"]) {
      await expect(drawer.getByText(text).first()).toBeVisible();
    }
  });
});
