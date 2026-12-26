import { expect, test, type Request, type Response } from "@playwright/test";

const target = {
  cluster: "local", namespace: "gameplane-games", name: "mc-survival", uid: "c61f171c-6304-4e0c-a2aa-20983fb2bfe2",
};
const server = "/servers/" + target.name;

function expectScope(request: Request) {
  const query = new URL(request.url()).searchParams;
  expect(query.get("cluster") ?? "local").toBe(target.cluster);
  expect(query.get("namespace")).toBe(target.namespace);
}

test("Overview hides a blocked metric and submits only the reviewed broadcast message", async ({ page }) => {
  test.skip(process.env.GAMEPLANE_E2E_TARGET === "live", "The scoped-actions scenario uses the browser mock only.");
  await page.addInitScript(() => localStorage.setItem("gameplane-e2e-dataset", "scoped-actions"));
  const previews: Response[] = [];
  const runs: Request[] = [];
  page.on("response", response => {
    if (new URL(response.url()).pathname === server + "/access/preview") previews.push(response);
  });
  page.on("request", request => {
    if (new URL(request.url()).pathname === server + "/actions/run") runs.push(request);
  });
  const access = page.waitForResponse(response => new URL(response.url()).pathname === server + "/access");
  const status = page.waitForResponse(response => new URL(response.url()).pathname === server + "/status");
  await page.goto(server + "?" + new URLSearchParams({ cluster: target.cluster, ns: target.namespace, uid: target.uid }));
  const grant = await access;
  expect(grant.fromServiceWorker()).toBe(true);
  expect(await grant.json()).toMatchObject({
    target, availableActions: expect.arrayContaining(["metrics.view", "actions.run"]),
  });
  await expect(page.getByRole("heading", { name: target.name, exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Game status" })).toBeVisible();
  const readings = await status;
  expectScope(readings.request());
  expect(readings.request().headers()["x-gameplane-server-uid"]).toBe(target.uid);
  // A lagging response still includes both values. Only Difficulty is permitted.
  expect(await readings.json()).toEqual(expect.arrayContaining([
    { id: "world-seed", value: "3825002917346286791" }, { id: "difficulty", value: "Easy" },
  ]));
  await expect(page.getByText("Difficulty", { exact: true })).toBeVisible();
  await expect(page.getByText("Easy", { exact: true })).toBeVisible();
  await expect(page.getByText("World seed", { exact: true })).toHaveCount(0);
  await expect(page.getByText("3825002917346286791", { exact: true })).toHaveCount(0);
  const broadcast = page.getByRole("button", { name: /Broadcast message/ });
  await expect(broadcast).toBeEnabled();
  await expect(page.getByRole("button", { name: /Save world/ })).toHaveCount(0);

  const decisions: unknown[] = [];
  for (const response of previews) {
    const request = response.request();
    expectScope(request);
    const { expectedUid, requests } = request.postDataJSON() as { expectedUid: string; requests: object[] };
    expect(expectedUid).toBe(target.uid);
    const results = await response.json() as { status: string }[];
    for (const [i, intent] of requests.entries()) decisions.push({ ...intent, status: results[i].status });
  }
  const operation = { transport: "HTTP", name: "GET /servers/{name}/status" };
  expect(decisions).toEqual(expect.arrayContaining([
    { action: "metrics.view", operation, selector: { field: "world-seed" }, status: "denied" },
    { action: "metrics.view", operation, selector: { field: "difficulty" }, status: "permitted" },
    { action: "actions.run", operation: { transport: "HTTP", name: "POST /servers/{name}/actions/run" },
      selector: { actionId: "broadcast" }, status: "permitted" },
  ]));

  await broadcast.click();
  const dialog = page.getByRole("dialog", { name: "Broadcast message" });
  const input = dialog.getByRole("textbox", { name: /Message/ });
  const run = dialog.getByRole("button", { name: "Run", exact: true });
  await expect(input).toHaveValue("");
  await expect(run).toBeDisabled();
  const message = "Welcome to the server";
  await input.fill(message);
  await expect(run).toBeEnabled();
  expect(runs).toHaveLength(0);
  const result = page.waitForResponse(response => new URL(response.url()).pathname === server + "/actions/run");
  await run.click();
  const reply = await result;
  expect(reply.fromServiceWorker()).toBe(true);
  expect(reply.status()).toBe(200);
  expect(await reply.json()).toEqual({ ok: true });
  expect(runs).toHaveLength(1);
  expectScope(runs[0]);
  expect(runs[0].method()).toBe("POST");
  expect(runs[0].headers()["x-gameplane-server-uid"]).toBe(target.uid);
  expect(runs[0].postDataJSON()).toEqual({ id: "broadcast", params: { message } });
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText("Broadcast message ran", { exact: true })).toBeVisible();
  await expect(page.getByText("World seed", { exact: true })).toHaveCount(0);
});
