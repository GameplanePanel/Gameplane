import { test, expect } from "@playwright/test";
import type { APIRequestContext, Locator, Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  loginIfNeeded,
  seedTemplate,
  seedServer,
  seedBackupDestination,
  cleanupServerBackup,
  apiSend,
  seedHeaders,
} from "./_seed";
import type { Seeded, SeedBackupReceipt } from "./_seed";
import { ServerDetailPage } from "../../pages/ServerDetailPage";

// Live: backup and restore a real GameServer through the dashboard against the
// shared restic repository. The happy path backs up a running busybox server,
// writes a marker file, restores the backup and asserts the marker is gone.
// The second case deletes the selected destination during review and checks both
// the dialog and the persisted Restore collection. The third deletes a target
// after admission, while the restore is still pending.
//
// PREMISE NOTE (destination): the GameServer does not reference the restic Secret.
// The Backup references it through spec.repoRef, selected explicitly when
// there are multiple labelled destinations. The fixture
// Secret e2e-restic-creds is not labelled, so this spec seeds its own destination
// pointing at the same restic repository.
//
// The shared restic repository and its warm-up Job are created by
// TestE2E_ResticRepoReady, which the e2e-web-live CI job runs before Playwright.
// When the warm-up Job has not succeeded, the whole spec is skipped.

const LIVE = process.env.GAMEPLANE_E2E_TARGET === "live";

// Reads the warm-up Job status from the cluster. Returns "" when kubectl or the
// Job is unavailable, which makes the spec skip rather than fail.
function resticWarmupSucceeded(): string {
  const ctxName = `kind-${process.env.GAMEPLANE_E2E_CLUSTER ?? "gameplane-e2e"}`;
  try {
    return execFileSync(
      "kubectl",
      [
        "--context",
        ctxName,
        "get",
        "job",
        "e2e-restic-warmup",
        "-n",
        "gameplane-games",
        "-o",
        "jsonpath={.status.succeeded}",
      ],
      { encoding: "utf8" },
    ).trim();
  } catch {
    return "";
  }
}

const warm = LIVE ? resticWarmupSucceeded() : "";

test.describe.configure({ mode: "serial" });

test.describe("live: backup and restore a running server", () => {
  test.skip(!LIVE, "live-only — needs a real pod, agent sidecar and restic repository");
  test.skip(LIVE && warm !== "1", "restic repo not warmed (run TestE2E_ResticRepoReady first)");

  const stamp = Date.now().toString(36);
  const tmplName = `e2e-pw-br-tmpl-${stamp}`;
  const serverName = `e2e-pw-br-${stamp}`;
  const destName = `e2e-pw-restic-${stamp}`;
  const markerName = `e2e-marker-${stamp}.txt`;

  let receipt: SeedBackupReceipt | undefined;
  let destinationUID: string;
  let multipleDestinations: boolean;
  const cleanups: Array<(request: APIRequestContext) => Promise<void>> = [];

  test.beforeAll(async ({ request }) => {
    const tmpl: Seeded = await seedTemplate(request, tmplName);
    cleanups.push(tmpl.cleanup);
    const server: Seeded = await seedServer(request, { name: serverName, template: tmplName });
    cleanups.unshift(server.cleanup);
    const dest: Seeded = await seedBackupDestination(request, destName);
    cleanups.splice(1,0,dest.cleanup);
    const res = await request.get("/backup-destinations", { headers: { Accept: "application/json" } });
    if (!res.ok()) {
      throw new Error(`list backup destinations failed: ${res.status()}`);
    }
    const {items} = await res.json() as {items:{name:string;uid:string}[]};
    const destination = items.find(item=>item.name===destName);
    if (!destination?.uid) throw new Error("missing seeded backup destination UID");
    destinationUID = destination.uid;
    multipleDestinations = items.length > 1;
  });

  // afterAll gets its own live `request`; beforeAll's is disposed by now.
  test.afterAll(async ({ request }) => {
    if (receipt) await cleanupServerBackup(request,receipt);
    for (const c of cleanups) await c(request);
  });

  test.beforeEach(async ({ page }) => {
    await page.goto("/");
    await page.waitForLoadState("domcontentloaded");
    await loginIfNeeded(page);
  });

  // Waits for the server header to show a running phase. Returns false when the
  // pod does not reach Running within budget on this runner.
  async function waitForRunning(page: Page): Promise<boolean> {
    try {
      await expect(page.locator("header").getByText(/running/i).first()).toBeVisible({
        timeout: 150_000,
      });
      return true;
    } catch {
      return false;
    }
  }

  // The Backups tab on the server page holds the backup and restore controls.
  function backupsGrid(page: Page): Locator {
    return page.getByRole("grid", { name: "Backups table" });
  }

  test("backs up a running server, then restores it and the marker file is gone", async ({
    page,
  }) => {
    test.setTimeout(480_000);

    const detail = new ServerDetailPage(page);
    await detail.goto(serverName);
    await expect(page.getByRole("heading", { name: serverName })).toBeVisible({ timeout: 30_000 });

    const running = await waitForRunning(page);
    test.skip(!running, "pod did not reach Running within budget on this runner");

    await detail.clickTab("Backups");
    if (multipleDestinations) await page.getByRole("combobox",{name:"Destination"}).selectOption(destName);
    const backUp = page.getByRole("button", { name: "Back up now", exact: true });
    await expect(backUp).toBeEnabled({ timeout: 20_000 });
    const created = page.waitForResponse(r=>r.request().method()==="POST" && new URL(r.url()).pathname==="/backups");
    await backUp.click();
    const response = await created;
    expect(response.status()).toBe(201);
    const {metadata,accessTarget} = await response.json() as {
      metadata:{name:string;uid:string};
      accessTarget:{name:string;uid:string};
    };
    expect(accessTarget.name).toBe(serverName);
    expect(accessTarget.uid).toBeTruthy();
    expect(metadata.uid).toBeTruthy();
    receipt={name:metadata.name,uid:metadata.uid,server:serverName,serverUid:accessTarget.uid};
    expect(response.request().headers()["x-gameplane-server-uid"]).toBe(receipt.serverUid);
    expect(response.request().headers()["x-gameplane-destination-uid"]).toBe(destinationUID);

    // The backup phase text is "Succeeded". The list polls every 5 s.
    await expect(backupsGrid(page).getByRole("row").filter({ hasText: "Succeeded" }).first()).toBeVisible({
      timeout: 240_000,
    });

    // Positive control: create a marker file after the backup was taken.
    await detail.clickTab("Files");
    await page.getByRole("button", { name: "New file", exact: true }).click();
    const newFileDialog = page.getByRole("dialog");
    await newFileDialog.getByPlaceholder("config.yaml").fill(markerName);
    await newFileDialog.getByRole("button", { name: "Create", exact: true }).click();
    await expect(page.locator("aside li").filter({ hasText: markerName })).toBeVisible({
      timeout: 30_000,
    });

    // Restore the Succeeded backup onto this server. The operator suspends the
    // server, runs the restic restore Job and resumes it.
    await detail.clickTab("Backups");
    const succeededRow = backupsGrid(page).getByRole("row").filter({ hasText: "Succeeded" }).first();
    await succeededRow.getByRole("button", { name: "Restore", exact: true }).click();

    const restoreDialog = page.getByRole("dialog");
    await expect(restoreDialog.getByRole("heading", { name: "Restore backup" })).toBeVisible();
    const restored = page.waitForRequest(r=>r.method()==="POST" && new URL(r.url()).pathname==="/restores");
    await restoreDialog.getByRole("button", { name: "Restore", exact: true }).click();
    const post = await restored;
    expect(post.headers()["x-gameplane-server-uid"]).toBe(receipt.serverUid);
    expect(post.headers()["x-gameplane-backup-uid"]).toBe(receipt.uid);
    await expect(restoreDialog).toBeHidden({ timeout: 30_000 });

    const recentRestores = page
      .locator("section")
      .filter({ has: page.getByRole("heading", { name: "Recent restores" }) });
    await expect(recentRestores.getByText("Succeeded", { exact: true })).toBeVisible({
      timeout: 240_000,
    });

    // The restore suspends and resumes the pod, so reload and wait for it to run again.
    await page.reload();
    const runningAgain = await waitForRunning(page);
    // The pod was Running before the backup, so not coming back after a
    // successful restore is a regression, not a slow runner: fail, don't skip.
    expect(runningAgain, "pod did not return to Running after restore within budget").toBe(true);

    // The marker file was created after the backup, so the restore must remove it.
    // The file list can error while the agent restarts, so retry the refresh.
    await detail.clickTab("Files");
    await expect(async () => {
      await page.getByRole("button", { name: "Refresh" }).click();
      await expect(page.locator("aside li").filter({ hasText: markerName })).toHaveCount(0, {
        timeout: 5_000,
      });
    }).toPass({ timeout: 60_000 });
  });

  test("withdraws a deleted restore destination and rejects its reviewed UID", async ({
    page,
    request,
  }) => {
    test.setTimeout(360_000);

    // This test needs the Succeeded backup from the happy path. Skip when that
    // backup does not exist, which means the happy path was skipped.
    const backupsRes = await request.get("/backups", { headers: { Accept: "application/json" } });
    expect(backupsRes.ok()).toBeTruthy();
    const backups = (await backupsRes.json()) as {
          items?: Array<{metadata: {name: string; uid: string}; spec: {serverRef: {name: string}}; status?: {phase?: string}}>;
        };
    const backup = backups.items?.find(b => b.metadata.uid === receipt?.uid && b.spec.serverRef.name === serverName && b.status?.phase === "Succeeded");
    test.skip(!backup, "the happy path did not produce a Succeeded backup");
    const destination = await seedServer(request, {name: serverName + "-target", template: tmplName});
    cleanups.unshift(destination.cleanup);
    const response = await request.get("/servers/" + destination.name, {headers: {Accept: "application/json"}});
    expect(response.ok()).toBeTruthy();
    const target = (await response.json()) as {metadata: {uid: string}};
    expect(target.metadata.uid).toBeTruthy();

    // Open the Restore dialog from the global Backups page and pick the target
    // server explicitly, since the dialog has no default target outside a server tab.
    await page.goto("/backups");
    const backupsTable = page.getByRole("grid", { name: "Backups" });
    const row = backupsTable.getByRole("row").filter({ hasText: serverName }).filter({ hasText: "Succeeded" }).first();
    await expect(row).toBeVisible({ timeout: 30_000 });
    await row.getByRole("button", { name: "Restore", exact: true }).click();

    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("heading", { name: "Restore backup" })).toBeVisible();
    await dialog.locator("#target-server").click();
    await page
      .getByRole("listbox", { name: "Select target server" })
      .getByRole("option")
      .filter({hasText: destination.name})
      .click();
    const confirm = dialog.getByRole("button", {name: "Restore", exact: true});
    await expect(confirm).toBeEnabled();

    // Delete the target while the dialog is still open. Restoring onto a server
    // that is being deleted reports a different message, so wait until the server
    // is fully gone.
    const del = await apiSend(request, "DELETE", `/servers/${destination.name}`);
    expect(del.ok()).toBeTruthy();
    await expect
      .poll(
        async () =>
          (await request.get(`/servers/${destination.name}`, { headers: { Accept: "application/json" } })).status(),
        { timeout: 120_000 },
      )
      .toBe(404);

    await expect(confirm).toBeDisabled({timeout: 30_000});
    await expect(dialog.locator("#target-server")).toHaveText(/Select a server/, {timeout: 30_000});
    await dialog.locator("#target-server").click();
    await expect(page.getByRole("listbox").getByRole("option", {name: destination.name, exact: true})).toHaveCount(0);

    const restoreName = "e2e-stale-" + stamp;
    const denied = await request.post("/restores", {
      headers: {...await seedHeaders(request), "X-Gameplane-Server-UID": target.metadata.uid, "X-Gameplane-Backup-UID": backup!.metadata.uid},
      data: {apiVersion: "gameplane.local/v1alpha1", kind: "Restore", metadata: {name: restoreName},
        spec: {backupRef: {name: backup!.metadata.name}, serverRef: {name: destination.name}}},
    });
    expect(denied.status()).toBe(403);
    const context = `kind-${process.env.GAMEPLANE_E2E_CLUSTER ?? "gameplane-e2e"}`;
    const persisted = execFileSync("kubectl", ["--context", context, "-n", "gameplane-games", "get", "restores.gameplane.local", restoreName, "--ignore-not-found", "-o", "name"], {encoding: "utf8"});
    expect(persisted.trim()).toBe("");
  });

  test("shows Failed in fleet history when a restore loses its destination after admission", async ({ page, request }) => {
    test.setTimeout(360_000);
    const response = await request.get("/backups", { headers: { Accept: "application/json" } });
    expect(response.ok()).toBeTruthy();
    const list = await response.json() as {
      items: Array<{ metadata: { name: string; uid: string }; spec: { serverRef: { name: string } }; status?: { phase?: string } }>;
    };
    const backup = list.items.find(b => b.metadata.uid === receipt?.uid && b.spec.serverRef.name === serverName && b.status?.phase === "Succeeded");
    test.skip(!backup, "the happy path did not produce a Succeeded backup");

    const destination = await seedServer(request, { name: serverName + "-lost", template: tmplName });
    cleanups.unshift(destination.cleanup);
    await new ServerDetailPage(page).goto(destination.name);
    expect(await waitForRunning(page)).toBe(true);
    const detail = await request.get(`/servers/${destination.name}`, { headers: { Accept: "application/json" } });
    expect(detail.ok()).toBeTruthy();
    const { metadata } = await detail.json() as { metadata: { uid: string } };
    const restoreName = "e2e-lost-" + stamp;
    const created = await request.post("/restores", {
      headers: { ...await seedHeaders(request), "X-Gameplane-Server-UID": metadata.uid, "X-Gameplane-Backup-UID": backup!.metadata.uid },
      data: {
        apiVersion: "gameplane.local/v1alpha1", kind: "Restore", metadata: { name: restoreName },
        spec: { backupRef: { name: backup!.metadata.name }, serverRef: { name: destination.name } },
      },
    });
    expect(created.status()).toBe(201);
    const args = ["--context", `kind-${process.env.GAMEPLANE_E2E_CLUSTER ?? "gameplane-e2e"}`, "-n", "gameplane-games"];
    try {
      // Simulate removal by a cluster operator, independent of dashboard
      // preconditions. Wait for actual deletion before loading fleet history.
      execFileSync("kubectl", [...args, "delete", "gameservers.gameplane.local", destination.name, "--timeout=120s"]);
      await page.goto("/backups?tab=restores");
      const row = page.getByRole("grid", { name: "Restores" }).getByRole("row").filter({ hasText: restoreName });
      await expect(row.getByText("Failed", { exact: true })).toBeVisible({ timeout: 60_000 });
      const message = execFileSync("kubectl", [...args, "get", "restores.gameplane.local", restoreName, "-o", "jsonpath={.status.message}"], { encoding: "utf8" });
      expect(message).toMatch(/target server|destination server/i);
    } finally {
      execFileSync("kubectl", [...args, "delete", "restores.gameplane.local", restoreName, "--ignore-not-found", "--wait=false"]);
    }
  });
});
