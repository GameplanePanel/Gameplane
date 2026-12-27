import { expect, type Page } from "@playwright/test";

/** Verify the whole tabs wrap, with each count staying next to its title. */
export async function expectNarrowUsersTabs(page: Page, locale: "en" | "fr" | "en-XA") {
  await expect(page.locator("html")).toHaveAttribute("data-i18n-loaded", locale);
  const track = page.locator(".users-rbac-tabs");
  const tabs = track.getByRole("tab");
  await expect(tabs).toHaveCount(5);
  await expect(tabs.nth(0)).toContainText(/[1-9]/);
  await expect(tabs.nth(1)).toContainText(/[1-9]/);
  if (locale === "en") {
    await expect(tabs).toHaveText([/^Users\s*\(\d+\)$/, /^Panel Roles\s*\(\d+\)$/,
      "Service Accounts", "Identity Providers", "Server Role Library"]);
  } else if (locale === "fr") {
    await expect(tabs).toHaveText([/^Utilisateurs\s*\(\d+\)$/, /^Rôles du panneau\s*\(\d+\)$/,
      "Comptes de service", "Fournisseurs d’identité", "Bibliothèque de rôles serveur"]);
  } else {
    await expect(tabs.last()).toContainText("~");
  }
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  const bounds = await track.evaluate(list => {
    const frame = list.getBoundingClientRect();
    const search = list.parentElement?.querySelector("input")?.getBoundingClientRect();
    const rows = new Set<number>();
    const items = Array.from(list.querySelectorAll<HTMLElement>('[role="tab"]'));
    const labels = items.map(tab => {
      const rect = tab.getBoundingClientRect();
      rows.add(Math.round(rect.top));
      return {
        singleLine: getComputedStyle(tab).whiteSpace === "nowrap",
        visible: tab.scrollWidth <= tab.clientWidth + 1 && tab.scrollHeight <= tab.clientHeight + 1,
        inside: rect.left >= frame.left && rect.right <= frame.right + 1,
      };
    });
    return {
      labels, rows: rows.size, fits: list.scrollWidth <= list.clientWidth + 1,
      aboveSearch: !!search && frame.bottom <= search.top,
      inViewport: frame.left >= 0 && frame.right <= window.innerWidth,
    };
  });
  expect(bounds.rows).toBeGreaterThan(1);
  expect(bounds.inViewport).toBe(true);
  expect(bounds.aboveSearch).toBe(true);
  expect(bounds.fits).toBe(true);
  for (const label of bounds.labels) expect(label).toEqual({singleLine:true, visible:true, inside:true});
}

// The menu and the selected text have different width constraints. Check
// both, including the space occupied by HeroUI's absolute chevron.
export async function expectNarrowPanelRole(page: Page, name: string) {
  const role = page.locator("#invite-role");
  await role.click();
  const option = page.getByRole("option", { name, exact: true });
  await expect(option).toBeVisible();
  await expect.poll(() => option.evaluate(item => {
    const bounds = item.getBoundingClientRect();
    return bounds.left >= 0 && bounds.right <= innerWidth && item.scrollWidth <= item.clientWidth + 1;
  })).toBe(true);
  await option.click();
  await expect(role.locator(".select__value")).toHaveText(name);
  await expect.poll(() => role.evaluate(trigger => {
    const value = trigger.querySelector(".select__value");
    const arrow = trigger.querySelector(".select__indicator")?.getBoundingClientRect();
    if (!value || !arrow?.width) return false;
    const bounds = trigger.getBoundingClientRect();
    const text = document.createRange();
    text.selectNodeContents(value);
    const label = text.getBoundingClientRect();
    return label.width > 0 && label.left >= bounds.left && label.right < arrow.left &&
      label.top >= bounds.top && label.bottom <= bounds.bottom && arrow.right <= bounds.right &&
      bounds.left >= 0 && bounds.right <= innerWidth;
  })).toBe(true);
}
