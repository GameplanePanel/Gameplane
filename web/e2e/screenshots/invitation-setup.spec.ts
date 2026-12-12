import { expect, test } from "@playwright/test";
import { capture } from "./capture";

const variations = [
  { theme: "dark", form: "877666738-1", success: "877666738-9", invalid: "877666738-15", failure: "877666738-25" },
  { theme: "light", form: "877666738-35", success: "877666738-43", invalid: "877666738-49", failure: "877666738-59" },
] as const;

const states = [
  { key: "form", status: 204 },
  { key: "success", status: 204 },
  { key: "invalid", status: 403 },
  { key: "failure", status: 500 },
] as const;

for (const variation of variations) {
  test.describe(`Invitation setup (${variation.theme}) @screenshots`, () => {
    test.use({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, colorScheme: variation.theme });

    for (const state of states) {
      test(state.key, async ({ page }) => {
        await page.addInitScript(({ theme, status }) => {
          localStorage.setItem("gameplane-theme", theme);
          const fetchFromNetwork = window.fetch.bind(window);
          window.fetch = (resource, options) => {
            const url = resource instanceof Request ? resource.url : resource;
            if (new URL(url, location.href).pathname === "/auth/accept-invitation" && options?.method === "POST") {
              return Promise.resolve(new Response(null, { status }));
            }
            return fetchFromNetwork(resource, options);
          };
        }, { theme: variation.theme, status: state.status });
        await page.goto("/login#invite=screenshot-fixture");
        await expect(page.getByRole("heading", { name: "Set up your Gameplane account" })).toBeVisible();

        const submit = page.getByRole("button", { name: "Set password" });
        if (state.key === "form") {
          await expect(submit).toBeDisabled();
        } else {
          await page.getByLabel("New password").fill("fixture-test-password");
          await submit.click();
          if (state.key === "success") {
            await expect(page.getByRole("button", { name: "Go to sign in" })).toBeVisible();
          } else {
            const expected = state.key === "invalid" ? /setup link is unavailable or has expired/i : /Password setup could not finish/i;
            await expect(page.getByRole("alert")).toHaveText(expected);
          }
        }
        await capture(page, variation[state.key]);
      });
    }
  });
}
