import { expect, type Locator } from "@playwright/test";

// A fixed portal can clip controls on both edges without increasing the
// document's scrollWidth. Measure the dialog and its actions directly.
export async function expectPhoneDialog(dialog: Locator) {
  const page = dialog.page();
  const initial = page.viewportSize();
  if (!initial) throw new Error("A viewport is required to check phone layout");
  try {
    await page.setViewportSize({ width: 360, height: 800 });
    await expect(dialog).toBeVisible();
    await expect.poll(() => dialog.evaluate(root => {
      const boxes = [root, ...root.querySelectorAll("button, input:not([type=hidden])")]
        .map(node => node.getBoundingClientRect()).filter(rect => rect.width > 2);
      return boxes.length >= 2 && boxes.every(rect => rect.left >= -1 && rect.right <= window.innerWidth + 1);
    })).toBe(true);
  } finally {
    await page.setViewportSize(initial);
  }
}
