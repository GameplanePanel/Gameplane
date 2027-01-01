// Applies theme preferences to the document, with the safe mode and preview.
import {
  customThemeTokensToCss,
  deriveCustomThemeTokens,
  surfaceAppearance,
} from "@/lib/theme-derivation";
import type { CustomColorConfig, UserThemePreferences } from "@/types";
import { installedThemeModes, installedThemeTokens } from "@/lib/themePreferencesModel";

export const SAFE_MODE_SESSION_KEY = "gameplane-safe-mode";
export const CUSTOM_CSS_ELEMENT_ID = "gameplane-custom-css";
export const CUSTOM_THEME_VARS_ELEMENT_ID = "gameplane-custom-theme-vars";
// Spec 043: the installed theme's own CSS (sanitized server-side), mounted
// between the token block and the user overlay.
export const INSTALLED_THEME_CSS_ELEMENT_ID = "gameplane-installed-theme-css";
// Same weight as CUSTOM_THEME_VARS_SELECTOR so installed tokens beat every preset block.
const INSTALLED_THEME_VARS_SELECTOR = 'html[data-theme-type="installed"][data-theme]';

// F-125: set once `?safe-mode=1` has been seen during this page load, so URL
// safe mode survives TanStack client-side navigation (which drops the query
// string, e.g. the banner's "Open Appearance Settings" link). Deliberately
// in-memory only: a full reload re-evaluates this module and clears it, so
// removing the parameter and reloading restores normal behavior
// (contracts/theme-ui.md §4). The sessionStorage flag below is a separate,
// pre-existing entry point (keyboard shortcut, login-page safe-mode link).
let urlSafeModeSeen = false;

// Set by the keyboard shortcut when the sessionStorage flag cannot be written
// (storage blocked), so safe mode still holds for the rest of this page load.
let memorySafeModeSeen = false;

/** Marks safe mode active for this page load without sessionStorage. */
export function markSafeModeActiveInMemory(): void {
  memorySafeModeSeen = true;
}

/** Test-only: clears the in-memory URL safe-mode latch, simulating a fresh page load. */
export function resetUrlSafeModeForTests(): void {
  urlSafeModeSeen = false;
  memorySafeModeSeen = false;
}

/**
 * Safe mode (FR-009) suspends only the custom CSS overlay; the base theme
 * still applies. Entry points: the `?safe-mode=1` URL parameter (kept for
 * the rest of the page load, across in-app navigation), or the
 * `gameplane-safe-mode` sessionStorage flag set by the keyboard shortcut
 * and the login-page safe-mode link.
 */
// Re-applies an active in-memory theme preview, returning false when there is
// none. Registered by useThemePreview (which imports this module), so an OS
// appearance change keeps showing the previewed theme.
let previewReapplier: (() => boolean) | null = null;

export function setThemePreviewReapplier(fn: (() => boolean) | null): void {
  previewReapplier = fn;
}

/**
 * Applies saved preferences unless a theme preview is active, in which case
 * the preview is re-applied over them (it reads the saved base, so an
 * appearance change still shows). Paths that refresh the saved theme use this
 * so a preview stays on screen until Exit or Keep.
 */
export function applySavedThemeOrPreview(prefs: UserThemePreferences | null): void {
  if (previewReapplier?.()) return;
  applyThemePreferences(prefs);
}

export function isSafeModeActive(): boolean {
  if (typeof window === "undefined") return false;
  try {
    if (new URLSearchParams(window.location.search).get("safe-mode") === "1") {
      urlSafeModeSeen = true;
    }
  } catch {
    // Malformed query string — treat the URL entry point as inactive.
  }
  if (urlSafeModeSeen || memorySafeModeSeen) return true;
  try {
    const flag = window.sessionStorage.getItem(SAFE_MODE_SESSION_KEY);
    return flag === "1" || flag === "true";
  } catch {
    return false;
  }
}

function resolveAppearanceMode(prefs: UserThemePreferences | null): "dark" | "light" {
  // D4: custom colors override appearanceMode entirely — the whole page's
  // light/dark follows the surface's own brightness, not the stored mode.
  if (prefs?.themeType === "custom_colors" && prefs.customColors) {
    return surfaceAppearance(prefs.customColors.surface);
  }
  // Spec 043: a single-mode installed theme pins the page to its only mode.
  if (prefs?.themeType === "installed" && prefs.installedTheme) {
    const modes = installedThemeModes(prefs.installedTheme);
    if (modes.length === 1) return modes[0];
  }
  const mode = prefs?.appearanceMode ?? "system";
  if (mode !== "system") return mode;
  // Mirrors the boot script: an unavailable matchMedia keeps the markup's
  // dark default rather than flipping to light.
  if (typeof window !== "undefined" && typeof window.matchMedia === "function") {
    return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }
  return "dark";
}

export interface ApplyThemePreferencesOptions {
  /**
   * false suppresses the custom CSS overlay (logout, /login, /share/:token).
   * Only the mounted element is removed — the stored stylesheet is never
   * deleted (disable-vs-reset, contracts/theme-tokens-v2.md §5.6).
   */
  overlay?: boolean;
}

/**
 * Mounts (or removes, when colors is null) the derived custom-color tokens in
 * <style id="gameplane-custom-theme-vars"> (contracts/theme-tokens-v2.md §4).
 * applyThemePreferences re-appends the custom CSS overlay afterwards, so an
 * enabled overlay still wins over these tokens.
 */
// Mounts (or removes, when css is null) the token block in
// #gameplane-custom-theme-vars. Appending keeps it ahead of the later style elements.
function mountThemeVarsCss(css: string | null): void {
  if (typeof document === "undefined") return;
  const existing = document.getElementById(CUSTOM_THEME_VARS_ELEMENT_ID);
  if (css === null) {
    existing?.remove();
    return;
  }
  const el = existing ?? document.createElement("style");
  el.id = CUSTOM_THEME_VARS_ELEMENT_ID;
  el.textContent = css;
  document.head.appendChild(el);
}

// Mounts (or removes) the installed theme's own CSS between the token block and the user overlay.
function mountInstalledThemeCss(css: string | null): void {
  if (typeof document === "undefined") return;
  const existing = document.getElementById(INSTALLED_THEME_CSS_ELEMENT_ID);
  if (css === null) {
    existing?.remove();
    return;
  }
  const el = existing ?? document.createElement("style");
  el.id = INSTALLED_THEME_CSS_ELEMENT_ID;
  el.textContent = css;
  document.head.appendChild(el);
}

export function applyCustomThemeVars(colors: CustomColorConfig | null | undefined): void {
  if (!colors) {
    mountThemeVarsCss(null);
    return;
  }
  const tokens = deriveCustomThemeTokens(colors.accent, colors.surface);
  mountThemeVarsCss(customThemeTokensToCss(tokens));
}

/**
 * Applies preferences to the DOM: the dark/light class + data-theme,
 * data-theme-preset, data-theme-type, data-custom-css, and the
 * #gameplane-custom-css overlay mounted as the LAST child of document.head
 * (after the preset tokens, #gameplane-custom-theme-vars and
 * #gameplane-installed-theme-css) so user rules win at equal specificity.
 * Safe mode suspends the overlay; an installed theme is suspended too and
 * renders Modern Pink (spec 043 T037).
 */
export function applyThemePreferences(
  prefs: UserThemePreferences | null,
  options: ApplyThemePreferencesOptions = {},
): void {
  if (typeof document === "undefined") return;
  const root = document.documentElement;
  const active: UserThemePreferences | null =
    prefs?.themeType === "installed" && isSafeModeActive()
      ? { ...prefs, themeType: "preset", presetId: "pink", installedTheme: null }
      : prefs;
  const resolved = resolveAppearanceMode(active);

  root.classList.remove("dark", "light");
  root.classList.add(resolved);
  root.dataset.theme = resolved;
  root.dataset.themePreset = active?.presetId ?? "pink";
  root.dataset.themeType = active?.themeType ?? "preset";
  if (active?.themeType === "installed") {
    const tokens = active.installedTheme ? installedThemeTokens(active.installedTheme, resolved) : null;
    mountThemeVarsCss(tokens ? customThemeTokensToCss(tokens, INSTALLED_THEME_VARS_SELECTOR) : null);
    mountInstalledThemeCss(active.installedTheme?.css || null);
  } else {
    applyCustomThemeVars(active?.themeType === "custom_colors" ? active.customColors : null);
    mountInstalledThemeCss(null);
  }

  const css = prefs?.customCssEnabled === true ? prefs.customCss : null;
  const inject =
    (options.overlay ?? true) && typeof css === "string" && css.length > 0 && !isSafeModeActive();

  root.dataset.customCss = inject ? "on" : "off";
  const existing = document.getElementById(CUSTOM_CSS_ELEMENT_ID);
  if (inject && typeof css === "string") {
    const el = existing ?? document.createElement("style");
    el.id = CUSTOM_CSS_ELEMENT_ID;
    el.textContent = css;
    document.head.appendChild(el); // (re)append keeps it last in <head>
  } else if (existing) {
    existing.remove();
  }
}

/** Removes only the mounted overlay element and flips data-custom-css=off. */
export function unmountCustomCssOverlay(): void {
  if (typeof document === "undefined") return;
  document.getElementById(CUSTOM_CSS_ELEMENT_ID)?.remove();
  document.documentElement.dataset.customCss = "off";
}
