// Theme preferences data: normalizing, comparing and storing them.
import {
  CUSTOM_THEME_TOKEN_NAMES,
  customThemeTokensToCss,
  deriveCustomThemeTokens,
  surfaceAppearance,
} from "@/lib/theme-derivation";
import type {
  AppearanceMode,
  CustomColorConfig,
  InstalledThemeRender,
  ThemePresetId,
  ThemeTokens,
  ThemeType,
  UserThemePreferences,
} from "@/types";

export const THEME_PREFS_STORAGE_KEY = "gameplane-theme-prefs";
// Pre-serialized custom-color tokens for the index.html boot script, which
// cannot run the derivation itself; kept in step with the prefs cache.
export const THEME_VARS_CSS_STORAGE_KEY = "gameplane-theme-vars-css";
// D4: the resolved light/dark mode for the active custom-colors surface,
// cached so the index.html boot script never has to duplicate the
// relative-luminance math in ES5 — one source of truth (surfaceAppearance).
export const CUSTOM_MODE_STORAGE_KEY = "gameplane-theme-custom-mode";

// Pink preset + system appearance, per data-model.md §2.1 defaults.
export const DEFAULT_THEME_PREFERENCES: UserThemePreferences = {
  themeType: "preset",
  presetId: "pink",
  appearanceMode: "system",
  customColors: null,
  customCssEnabled: false,
  customCss: null,
};

const HEX_COLOR_RE = /^#([0-9a-fA-F]{6})$/;

export type InstalledMode = "light" | "dark";

function isTokenSet(v: unknown): boolean {
  if (typeof v !== "object" || v === null) return false;
  const rec = v as Record<string, unknown>;
  return CUSTOM_THEME_TOKEN_NAMES.every(
    (name) => typeof rec[name] === "string" && HEX_COLOR_RE.test(rec[name] as string),
  );
}

/** Modes an installed theme ships tokens for, light before dark. */
export function installedThemeModes(render: InstalledThemeRender): InstalledMode[] {
  const modes: InstalledMode[] = [];
  if (render.tokens.light) modes.push("light");
  if (render.tokens.dark) modes.push("dark");
  return modes;
}

/**
 * Tokens for the active mode. A single-mode theme supplies one token set, which
 * is used for both modes (spec 043 T037); null when the theme has no tokens.
 */
export function installedThemeTokens(
  render: InstalledThemeRender,
  mode: InstalledMode,
): ThemeTokens | null {
  const other: InstalledMode = mode === "light" ? "dark" : "light";
  return render.tokens[mode] ?? render.tokens[other] ?? null;
}

// Drops malformed render data so no unvalidated token value reaches the DOM.
export function normalizeInstalledRender(input: unknown): InstalledThemeRender | null {
  if (typeof input !== "object" || input === null) return null;
  const raw = input as Record<string, unknown>;
  if (typeof raw.version !== "string") return null;
  if (typeof raw.tokens !== "object" || raw.tokens === null) return null;
  const tokens = raw.tokens as Record<string, unknown>;
  const light = isTokenSet(tokens.light) ? (tokens.light as ThemeTokens) : undefined;
  const dark = isTokenSet(tokens.dark) ? (tokens.dark as ThemeTokens) : undefined;
  if (!light && !dark) return null;
  return {
    tokens: { ...(light ? { light } : {}), ...(dark ? { dark } : {}) },
    css: typeof raw.css === "string" && raw.css.length > 0 ? raw.css : null,
    version: raw.version,
  };
}

/**
 * Validates and coerces an unknown payload (localStorage cache or API
 * response) into a well-formed UserThemePreferences, defaulting invalid
 * fields. Returns null when the payload is not an object at all — callers
 * then treat it as "no prefs".
 */
export function normalizeThemePreferences(input: unknown): UserThemePreferences | null {
  if (typeof input !== "object" || input === null) return null;
  const raw = input as Record<string, unknown>;

  const installedThemeId =
    typeof raw.installedThemeId === "number" && Number.isFinite(raw.installedThemeId)
      ? raw.installedThemeId
      : null;
  const themeType: ThemeType =
    raw.themeType === "custom_colors"
      ? "custom_colors"
      : raw.themeType === "installed" && installedThemeId !== null
        ? "installed"
        : "preset";
  const presetId: ThemePresetId = raw.presetId === "legacy" ? "legacy" : "pink";
  const appearanceMode: AppearanceMode =
    raw.appearanceMode === "light" || raw.appearanceMode === "dark" ? raw.appearanceMode : "system";

  let customColors: CustomColorConfig | null = null;
  if (typeof raw.customColors === "object" && raw.customColors !== null) {
    const colors = raw.customColors as Record<string, unknown>;
    // Invalid hex never reaches the DOM: drop the whole pair back to null.
    if (
      typeof colors.accent === "string" &&
      typeof colors.surface === "string" &&
      HEX_COLOR_RE.test(colors.accent) &&
      HEX_COLOR_RE.test(colors.surface)
    ) {
      customColors = { accent: colors.accent, surface: colors.surface };
    }
  }

  const customCss =
    typeof raw.customCss === "string" && raw.customCss.length > 0 ? raw.customCss : null;

  return {
    themeType,
    presetId,
    appearanceMode,
    customColors,
    customCssEnabled: raw.customCssEnabled === true,
    customCss,
    ...(typeof raw.updatedAt === "string" ? { updatedAt: raw.updatedAt } : {}),
    // Installed-theme fields exist only on installed prefs, so other payloads
    // keep their exact shape.
    ...(themeType === "installed"
      ? { installedThemeId, installedTheme: normalizeInstalledRender(raw.installedTheme) }
      : {}),
  };
}

/** Content comparison for drift detection; updatedAt is metadata, ignored. */
export function themePreferencesEqual(
  a: UserThemePreferences,
  b: UserThemePreferences,
): boolean {
  return (
    a.themeType === b.themeType &&
    a.presetId === b.presetId &&
    a.appearanceMode === b.appearanceMode &&
    a.customCssEnabled === b.customCssEnabled &&
    a.customCss === b.customCss &&
    a.customColors?.accent === b.customColors?.accent &&
    a.customColors?.surface === b.customColors?.surface &&
    (a.installedThemeId ?? null) === (b.installedThemeId ?? null) &&
    JSON.stringify(a.installedTheme ?? null) === JSON.stringify(b.installedTheme ?? null)
  );
}

/** Reads and normalizes the cached prefs; null when absent or unreadable. */
export function readThemePreferences(): UserThemePreferences | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(THEME_PREFS_STORAGE_KEY);
    if (!raw) return null;
    return normalizeThemePreferences(JSON.parse(raw));
  } catch {
    // Storage blocked or corrupt cache — behave as "no cached prefs".
    return null;
  }
}

export function writeThemePreferences(prefs: UserThemePreferences): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(THEME_PREFS_STORAGE_KEY, JSON.stringify(prefs));
    if (prefs.themeType === "custom_colors" && prefs.customColors) {
      const tokens = deriveCustomThemeTokens(prefs.customColors.accent, prefs.customColors.surface);
      window.localStorage.setItem(THEME_VARS_CSS_STORAGE_KEY, customThemeTokensToCss(tokens));
      window.localStorage.setItem(
        CUSTOM_MODE_STORAGE_KEY,
        surfaceAppearance(prefs.customColors.surface),
      );
    } else {
      window.localStorage.removeItem(THEME_VARS_CSS_STORAGE_KEY);
      window.localStorage.removeItem(CUSTOM_MODE_STORAGE_KEY);
    }
  } catch {
    // Storage blocked — preferences still apply for this session.
  }
}
