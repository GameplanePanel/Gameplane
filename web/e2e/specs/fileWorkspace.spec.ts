import { expect, test } from "@playwright/test";

test("keeps Files controls in view on a narrow phone", async ({ page }) => {
  test.skip(process.env.GAMEPLANE_E2E_TARGET === "live", "Uses the mock server volume.");
  await page.setViewportSize({ width: 320, height: 900 });
  const buttonsInView = async (...names: string[]) => {
    for (const name of names) {
      // Visibility alone accepts buttons clipped by the editor or outside
      // the viewport. Do not scroll the toolbar to reach them.
      await expect(page.getByRole("button", { name, exact: true })).toBeInViewport({ ratio: 1 });
    }
  };
  const files = "/servers/alpha?cluster=local&ns=gameplane-games&file=";
  await page.goto(files + "%2F");
  await buttonsInView("New file", "New folder", "Upload", "Refresh");
  await page.getByRole("checkbox", { name: /^Select .*server\.properties$/ }).check();
  await buttonsInView("Download ZIP", "Create ZIP", "Delete selected");

  const folder = "configuration".repeat(4);
  const filename = "serverconfiguration".repeat(3) + ".properties";
  await page.goto(files + encodeURIComponent("/" + folder + "/" + filename));
  await buttonsInView(folder, "Back to files", "Download", "Delete", "Save");
  await expect(page.getByText(filename, { exact: true })).toBeInViewport({ ratio: 1 });
});

test("opens an unlisted file directly and autosaves it in the local editor", async ({ page }) => {
  test.skip(process.env.GAMEPLANE_E2E_TARGET === "live", "Uses the mock server volume.");
  await page.goto("/servers/alpha?cluster=local&ns=gameplane-games&file=%2Fconfig%2F%2Funlisted.txt");
  await expect(page.getByRole("tab", { name: "Files", exact: true })).toHaveAttribute("aria-selected", "true");
  const editor = page.locator(".monaco-editor");
  await expect(editor.locator(".view-line").first()).toContainText("# mock file body");
  const saved = page.waitForRequest(req => new URL(req.url()).pathname === "/servers/alpha/files/write");
  await editor.locator(".view-line").first().click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.insertText("motd=hello");
  const write = await saved;
  expect(new URL(write.url()).searchParams.get("path")).toBe("/config/unlisted.txt");
  expect(new URL(write.url()).searchParams.get("namespace")).toBe("gameplane-games");
  expect(write.postData()).toBe("motd=hello");
  await expect(page.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
  await page.setViewportSize({width: 390, height: 844});
  await page.getByRole("button", {name: "Back to files"}).click();
  const tabs = page.getByRole("navigation", {name: "Open files"});
  await tabs.getByRole("button", {name: "/config/unlisted.txt", exact: true}).click();
  await expect(editor.locator(".view-line").first()).toContainText("motd=hello");
  await page.setViewportSize({width: 1280, height: 720});
  await page.getByRole("button", { name: "Close /config/unlisted.txt" }).click();
  await expect(page.getByText("Select a file to edit.")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("file")).toBe("/config/");
});
