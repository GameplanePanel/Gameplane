import { expect, type ElementHandle, type Locator, type Page } from "@playwright/test";
import path from "node:path";
import { fileURLToPath } from "node:url";
import fs from "node:fs";
import sharp from "sharp";

const here = path.dirname(fileURLToPath(import.meta.url));
// en-XA run (spec 019 T100, OD-018, OD-019): VITE_I18N_PSEUDO=1 selects the
// en-XA Playwright project. The specs still drive the UI in English; each
// capture switches the app to the pseudo-language, writes the screenshot to
// web/test-results/en-XA, soft-fails on text that is cut off without a way to
// read it in full (FR-010), and switches back.
const PSEUDO = process.env.VITE_I18N_PSEUDO === "1";
const SCREENSHOTS_DIR = PSEUDO ? path.resolve(here, "../../test-results/en-XA") : here;
if (PSEUDO) fs.mkdirSync(path.join(SCREENSHOTS_DIR, "clipping"), { recursive: true });
const DESIGN_EXPORT_DIR = path.resolve(here, "../../../assets/design-export/screenshots");

type I18nTestHook = { gameplaneI18nTest?: { setOverride: (tag: string | null) => void } };

// switchLanguage sets (tag) or clears (null) the app's test language override
// and waits until the page shows that language with its catalog loaded.
export async function switchLanguage(page: Page, tag: string | null): Promise<void> {
  const installed = await page.evaluate((t) => {
    const hook = (window as unknown as I18nTestHook).gameplaneI18nTest;
    hook?.setOverride(t);
    return hook !== undefined;
  }, tag);
  expect(installed, "the en-XA run needs a dev server started with VITE_I18N_PSEUDO=1").toBe(true);
  await page.waitForFunction((t) => {
    const html = document.documentElement;
    const switched = t === null ? html.lang !== "en-XA" : html.lang === t;
    return switched && html.dataset.i18nLoaded === html.lang;
  }, tag);
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  await page.waitForTimeout(150);
}

interface ClippedText {
  text: string;
  element: string;
}

// auditClipping lists elements whose own text is cut off by overflow hidden,
// clip, an ellipsis or a line clamp, unless the element or one of its three
// nearest ancestors has a title that shows the full text on hover. It writes
// the list to clipping/<id>.json and soft-fails when it is not empty.
async function auditClipping(page: Page, id: string, scope?: ElementHandle<Node>): Promise<void> {
  const clipped = await page.evaluate((root: Node | null): ClippedText[] => {
    const base = root instanceof Element ? root : document.body;
    const out: ClippedText[] = [];
    const describe = (el: Element): string => {
      const parts: string[] = [];
      for (let n: Element | null = el; n && n !== document.body && parts.length < 4; n = n.parentElement) {
        let s = n.tagName.toLowerCase();
        if (n.id) s += "#" + n.id;
        const cls = typeof n.className === "string" ? n.className.trim().split(/\s+/).filter(Boolean).slice(0, 3).join(".") : "";
        if (cls) s += "." + cls;
        parts.unshift(s);
      }
      return parts.join(" > ");
    };
    const revealed = (el: Element): boolean => {
      let n: Element | null = el;
      for (let i = 0; n && i < 4; i += 1, n = n.parentElement) {
        if (n.getAttribute("title")) return true;
      }
      return false;
    };
    const hides = (v: string): boolean => v === "hidden" || v === "clip";
    for (const el of Array.from(base.querySelectorAll("*"))) {
      if (!(el instanceof HTMLElement)) continue;
      if (el.closest(".xterm, .monaco-editor, [aria-hidden='true']")) continue;
      const own = Array.from(el.childNodes)
        .filter((n) => n.nodeType === Node.TEXT_NODE)
        .map((n) => n.textContent ?? "")
        .join("")
        .trim();
      if (!own) continue;
      const cs = getComputedStyle(el);
      if (cs.display === "inline" || cs.display === "contents" || cs.visibility !== "visible") continue;
      const rect = el.getBoundingClientRect();
      if (rect.width <= 2 || rect.height <= 2) continue; // visually hidden text
      const clamp = cs.getPropertyValue("-webkit-line-clamp");
      const cutX = el.scrollWidth > el.clientWidth + 1 && (hides(cs.overflowX) || cs.textOverflow === "ellipsis");
      const cutY = el.scrollHeight > el.clientHeight + 1 && (hides(cs.overflowY) || (clamp !== "" && clamp !== "none"));
      if ((cutX || cutY) && !revealed(el)) out.push({ text: own.slice(0, 120), element: describe(el) });
    }
    return out;
  }, scope ?? null);
  const report = path.join(SCREENSHOTS_DIR, "clipping", `${id}.json`);
  fs.mkdirSync(path.dirname(report), { recursive: true });
  fs.writeFileSync(report, JSON.stringify(clipped, null, 2) + "\n");
  expect.soft(clipped, `${id}: text cut off without a hover reveal (FR-010)`).toEqual([]);
}

/**
 * Capture a screenshot matching the reference frame dimensions and save to web/e2e/screenshots/<id>.png
 *
 * Automatically sizes the viewport to match the reference design frame's dimensions (at 2x scale)
 * so scrollable tall pages (e.g. 1440x1300 in Pencil -> 2880x2600 PNG) and mobile viewports
 * render and capture with exact dimension alignment without scrollbar gutter artifacts.
 */
export async function capture(page: Page, id: string): Promise<void> {
  const screenshotPath = path.join(SCREENSHOTS_DIR, `${id}.png`);
  const refPath = path.join(DESIGN_EXPORT_DIR, `${id}.png`);

  if (fs.existsSync(refPath)) {
    const meta = await sharp(refPath).metadata();
    if (meta.width && meta.height) {
      // Pencil exports frames at 2x scale. Set viewport to match the reference frame.
      const targetWidth = Math.round(meta.width / 2);
      const targetHeight = Math.round(meta.height / 2);
      const current = page.viewportSize();
      if (!current || current.width !== targetWidth || current.height !== targetHeight) {
        await page.setViewportSize({ width: targetWidth, height: targetHeight });
        await page.waitForTimeout(200);
      }
    }
  }

  await page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null;
    if (el && !el.closest('[role="dialog"],[role="listbox"],[role="menu"],[data-open="true"]')) el.blur();
  });
  if (PSEUDO) await switchLanguage(page, "en-XA");
  await page.screenshot({ path: screenshotPath, animations: "disabled" });
  if (PSEUDO) {
    await auditClipping(page, id);
    await switchLanguage(page, null);
  }
}

/**
 * Capture a screenshot of a single element (dialog, drawer, badge, chip, ...) rather
 * than the full page, and save to web/e2e/screenshots/<id>.png.
 *
 * Use this instead of `capture()` when the reference design frame is a tight crop of
 * one component rather than a full viewport — comparing a small element crop against
 * a full-page capture otherwise reads as a near-total diff (mismatched canvas sizes),
 * not a real rendering difference.
 *
 * Waits for web fonts to finish loading before waiting for the target to be visible,
 * scrolls it into view, then screenshots just that element with animations disabled
 * and the text caret hidden so the capture is deterministic.
 */
export async function captureLocator(page: Page, id: string, locator: Locator): Promise<void> {
  const screenshotPath = path.join(SCREENSHOTS_DIR, `${id}.png`);

  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  await expect(locator).toBeVisible();
  await locator.scrollIntoViewIfNeeded();
  await page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null;
    if (el && !el.closest('[role="dialog"],[role="listbox"],[role="menu"],[data-open="true"]')) el.blur();
  });
  // Chrome paints box edges snapped to whole device pixels, but the element
  // screenshot crops the *unsnapped* layout rect rounded outward: a chip at a
  // fractional y is captured with a strip of page background above it
  // (R65Xyx: 338x36 capture vs a 338x34 reference, whole chip 2 device px low,
  // which alone scored 24.91%/44.44%). Trim only fully uniform edge rows and
  // columns — a row holding any border, fill or glyph pixel stops the trim, so
  // this can never eat real content — and never by more than 2 device px, so a
  // genuine size regression still reaches the scale gate.
  // Resolve the element before switching: its English accessible name stops
  // matching in en-XA.
  const handle = PSEUDO ? await locator.elementHandle() : null;
  if (PSEUDO && !handle) throw new Error(`${id}: element not found`);
  if (handle) await switchLanguage(page, "en-XA");
  const element = handle ?? await locator.elementHandle();
  if (!element) throw new Error(`${id}: element not found`);
  const buf = await element.screenshot({animations:"disabled",caret:"hide"});
  const before = await sharp(buf).metadata();
  const trimmed = await sharp(buf).trim({ threshold: 0 }).toBuffer({ resolveWithObject: true });
  const overTrimmed =
    (before.width ?? 0) - trimmed.info.width > 2 || (before.height ?? 0) - trimmed.info.height > 2;
  let out = overTrimmed ? buf : trimmed.data;
  const heightAlreadyRemoved = overTrimmed ? 0 : (before.height ?? 0) - trimmed.info.height;

  // A dialog at a fractional y can still start or end with 1-2 CSS px of modal
  // backdrop that the threshold-0 trim above leaves behind, because the
  // backdrop rows are dithered rather than one exact colour (NLDDv rows 0-1 are
  // rgb 72-74,64-66,68-70; E9EEv0 has a 75/76 grey strip top and bottom).
  // Strip rows at the top and bottom only, and only rows whose every pixel is
  // within a small tolerance of that edge's corner pixel. A row holding any
  // border, fill or glyph pixel stops the strip, so real content is never
  // removed. Together with the trim above, never remove more than 2 CSS px
  // (4 device px) per edge, so a genuine size regression still reaches the
  // scale gate.
  //
  // This is specifically a *modal backdrop* artifact: only whole-dialog
  // captures can include the backdrop outside the panel. A nested content
  // crop (such as backup volume coverage) contains the panel's own pixels,
  // which must be preserved. A non-dialog element crop (a chip, a badge, an
  // alert banner) has no backdrop, and its top/bottom edge is frequently a solid
  // fill or border that legitimately matches its corner pixel — stripping it
  // would eat real content (m1hP1j: the alert's own uniform red top/bottom
  // edge was mistaken for backdrop and trimmed, moving the crop out of
  // alignment with the design reference). Gate the strip on the capture
  // actually being a dialog.
  const isDialogCapture = handle
    ? await handle.evaluate((el) => el.matches('[role="dialog"],[role="alertdialog"]'))
    : await locator.evaluate((el) => el.matches('[role="dialog"],[role="alertdialog"]'));
  if (isDialogCapture) {
    const NEAR_UNIFORM_TOLERANCE = 6; // per RGB channel, 0-255
    const stripBudget = Math.max(0, 4 - heightAlreadyRemoved); // device px per edge
    const { data: raw, info } = await sharp(out).raw().toBuffer({ resolveWithObject: true });
    const { width, height, channels } = info;
    const rowIsNearUniform = (y: number, refY: number): boolean => {
      const ref = refY * width * channels;
      const rowStart = y * width * channels;
      for (let x = 0; x < width; x++) {
        const i = rowStart + x * channels;
        for (let c = 0; c < 3; c++) {
          if (Math.abs(raw[i + c] - raw[ref + c]) > NEAR_UNIFORM_TOLERANCE) return false;
        }
      }
      return true;
    };
    let top = 0;
    while (top < stripBudget && height - top > 4 && rowIsNearUniform(top, 0)) top++;
    let bottom = 0;
    while (
      bottom < stripBudget &&
      height - top - bottom > 4 &&
      rowIsNearUniform(height - 1 - bottom, height - 1)
    ) {
      bottom++;
    }
    if (top > 0 || bottom > 0) {
      out = await sharp(out).extract({ left: 0, top, width, height: height - top - bottom }).toBuffer();
    }
  }

  await fs.promises.mkdir(path.dirname(screenshotPath), { recursive: true });
  // A centered dialog can sit between CSS pixels. If the ordinary backdrop
  // strip still leaves a taller image than the measured element, repeat the
  // crop at an integral origin. Keep it only when its size matches the DOM.
  if (isDialogCapture) {
    const painted = await element.evaluate(el => {
      const box = el.getBoundingClientRect();
      return {width:Math.round(box.width*devicePixelRatio),height:Math.round(box.height*devicePixelRatio)};
    });
    const size = await sharp(out).metadata();
    const extra = (size.height ?? 0) - painted.height;
    if (size.width===painted.width && extra>0 && extra<=2) {
      const prior = await element.evaluate(el => {
        const e=el as HTMLElement;
        const box=e.getBoundingClientRect();
        const transform=getComputedStyle(e).transform;
        const matrix=new DOMMatrix(transform === "none" ? undefined : transform);
        const original=e.style.transform;
        matrix.e+=Math.round(box.x)-box.x;
        matrix.f+=Math.round(box.y)-box.y;
        e.style.transform=matrix.toString();
        return original;
      });
      const aligned=await element.screenshot({animations:"disabled",caret:"hide"}).finally(
        () => element.evaluate((el, transform) => {(el as HTMLElement).style.transform=transform;},prior),
      );
      const bounds=await sharp(aligned).metadata();
      if (bounds.width===painted.width && bounds.height===painted.height) out=aligned;
    }
  }
  if (!handle) await element.dispose();
  await fs.promises.writeFile(screenshotPath, out);
  if (handle) {
    await auditClipping(page, id, handle);
    await switchLanguage(page, null);
    await handle.dispose();
  }
}
