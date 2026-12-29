import { test, expect, type APIRequestContext } from "@playwright/test";
import { deleteSeededServer } from "../live/_seed";
import { getServer, makeTemplate, notLive, openServer, signIn, stamp } from "./_fixtures";

test.describe("live: forms generated from configSchema", () => {
  test.skip(notLive, "live-only spec");

  const id = stamp();
  const template = `e2e-cfg-t-${id}`;
  const server = `e2e-cfg-${id}`;
  let uid = "";
  let removeTemplate: (request: APIRequestContext) => Promise<void> = async () => {};

  test.beforeAll(async ({ request }) => {
    const made = await makeTemplate(request, template, {
      configSchema: [
        { name: "motd", displayName: "Message of the day", type: "string", required: true, target: "env", envName: "MOTD" },
        { name: "slots", displayName: "Player slots", type: "int", min: 1, max: 20, default: "4", target: "env", envName: "SLOTS" },
        { name: "mode", displayName: "Game mode", type: "enum", enum: ["survival", "creative"], default: "survival", target: "env", envName: "MODE" },
        { name: "pvp", displayName: "Allow PvP", type: "bool", default: "false", target: "env", envName: "PVP" },
      ],
    });
    removeTemplate = made.cleanup;
  });

  test.afterAll(async ({ request }) => {
    if (uid) await deleteSeededServer(request, { name: server, uid });
    await removeTemplate(request);
  });

  test.beforeEach(async ({ page }) => {
    await signIn(page);
  });

  test.describe.configure({ mode: "serial" });

  test("the install wizard renders and validates the schema, and creates that config", async ({ page, request }) => {
    await page.goto(`/servers/new?cluster=local&ns=gameplane-games`);
    await page.getByRole("button", { name: `E2E features ${template}` }).click();
    const next = page.getByRole("button", { name: /^Continue/ });
    await next.click();
    await page.getByPlaceholder(/mc-hardcore/i).fill(server);
    for (const [label, value] of [["CPU value", "0.25"], ["Memory value", "0.5"]] as const) {
      const spin = page.getByRole("spinbutton", { name: label });
      if (await spin.count()) {
        await spin.fill(value);
        await spin.blur();
      }
    }
    // Required field still empty.
    await expect(next).toBeDisabled();
    await expect(page.getByTestId("step-reason")).toContainText("Message of the day");

    await page.getByLabel("Message of the day").fill("hello from the wizard");
    await page.getByLabel("Player slots").fill("99");
    await expect(next).toBeDisabled();
    await page.getByLabel("Player slots").fill("8");
    await page.getByLabel("Game mode").selectOption("creative");
    await page.getByLabel("Allow PvP").selectOption("true");

    await next.click();
    await next.click();
    const posted = page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === "/servers");
    await page.getByRole("button", { name: "Create server" }).click();
    const response = await posted;
    expect(response.status()).toBe(201);
    uid = ((await response.json()) as { metadata: { uid: string } }).metadata.uid;
    expect((await getServer(request, server)).spec.config).toMatchObject({
      motd: "hello from the wizard", slots: "8", mode: "creative", pvp: "true",
    });
  });

  test("the Settings tab edits the config and refuses an invalid value", async ({ page, request }) => {
    await openServer(page, server, "Settings");
    await page.getByRole("tab", { name: "Game Configuration" }).click();
    const slots = page.getByLabel("Player slots");
    await expect(slots).toHaveValue("8");
    await expect(page.getByLabel("Game mode")).toHaveValue("creative");
    const save = page.getByRole("button", { name: "Save changes" });

    await slots.fill("many");
    await expect(page.getByRole("alert").filter({ hasText: "Must be a whole number." })).toBeVisible();
    await expect(save).toBeDisabled();

    await slots.fill("12");
    await page.getByLabel("Game mode").selectOption("survival");
    await save.click();
    await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
    await expect
      .poll(async () => (await getServer(request, server)).spec.config)
      .toMatchObject({ slots: "12", motd: "hello from the wizard" });
    // "survival" is the default, which the form leaves out of the config.
    expect((await getServer(request, server)).spec.config?.mode ?? "survival").toBe("survival");

    await page.reload();
    await openServer(page, server, "Settings");
    await page.getByRole("tab", { name: "Game Configuration" }).click();
    await expect(page.getByLabel("Player slots")).toHaveValue("12");
  });
});
