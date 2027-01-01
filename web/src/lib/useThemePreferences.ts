// Theme preferences plumbing (specs/done_016-user-theme-customization, research.md
// R-05): local cache, DOM application, profile reconciliation, and the
// optimistic PUT mutation with offline retry. The inline boot script in
// index.html mirrors the cache format and DOM attributes — keep the storage
// keys, element ids, and attribute values in sync with it.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { defineMessages } from "react-intl";
import { APIError } from "@/lib/api";
import { watchSession } from "@/lib/browserSession";
import { useOptionalIntl } from "@/lib/i18n/format";
import { Users, type UserPreferencesUpdate } from "@/lib/endpoints";
import { sanitizeCustomCss } from "@/lib/theme-sanitize";
import type { User, UserThemePreferences } from "@/types";
import {
  readThemePreferences,
  normalizeThemePreferences,
  themePreferencesEqual,
  writeThemePreferences,
  DEFAULT_THEME_PREFERENCES,
} from "@/lib/themePreferencesModel";
import { applySavedThemeOrPreview } from "@/lib/themePreferencesApply";
export {
  THEME_PREFS_STORAGE_KEY,
  THEME_VARS_CSS_STORAGE_KEY,
  CUSTOM_MODE_STORAGE_KEY,
  DEFAULT_THEME_PREFERENCES,
  type InstalledMode,
  installedThemeModes,
  installedThemeTokens,
  normalizeInstalledRender,
  normalizeThemePreferences,
  themePreferencesEqual,
  readThemePreferences,
  writeThemePreferences,
} from "@/lib/themePreferencesModel";
export {
  SAFE_MODE_SESSION_KEY,
  CUSTOM_CSS_ELEMENT_ID,
  CUSTOM_THEME_VARS_ELEMENT_ID,
  INSTALLED_THEME_CSS_ELEMENT_ID,
  markSafeModeActiveInMemory,
  resetUrlSafeModeForTests,
  setThemePreviewReapplier,
  applySavedThemeOrPreview,
  isSafeModeActive,
  type ApplyThemePreferencesOptions,
  applyCustomThemeVars,
  applyThemePreferences,
  unmountCustomCssOverlay,
} from "@/lib/themePreferencesApply";

// Dispatched on window when a preferences update fails, so a toast layer can
// listen without this plumbing owning any UI (the toast ships in a later
// task of this feature).
export const THEME_ERROR_EVENT = "gameplane-theme-error";

const THEME_MESSAGES = defineMessages({
  update_failed: {
    id: "web.lib.use_theme_preferences.update_failed",
    defaultMessage: "Theme update failed",
    description: "Error shown when saving theme preferences fails for an unknown reason",
  },
});

// Builds the PUT body (FR-012 retention): optional customs are omitted when
// unset so the server keeps stored values — never send an explicit null.
function toUpdateBody(prefs: UserThemePreferences): UserPreferencesUpdate {
  const body: UserPreferencesUpdate = {
    themeType: prefs.themeType,
    presetId: prefs.presetId,
    appearanceMode: prefs.appearanceMode,
    customCssEnabled: prefs.customCssEnabled,
  };
  if (prefs.customColors) body.customColors = prefs.customColors;
  if (prefs.customCss) body.customCss = prefs.customCss;
  if (prefs.themeType === "installed" && typeof prefs.installedThemeId === "number") {
    body.installedThemeId = prefs.installedThemeId;
  }
  return body;
}

// Network-level failures surface from fetch as a raw TypeError (never an
// APIError, which means the server answered — validation/auth failures are
// not worth an automatic retry).
function isConnectivityError(err: unknown): boolean {
  if (typeof navigator !== "undefined" && navigator.onLine === false) return true;
  return !(err instanceof APIError);
}

export interface UseThemePreferencesOptions {
  /**
   * Called with a human-readable message when an update fails after the
   * optimistic state was reverted. The toast UI is a later task; until then
   * failures also dispatch THEME_ERROR_EVENT on window.
   */
  onError?: (message: string) => void;
}

export interface UseThemePreferencesResult {
  /** Effective preferences (backend-reconciled cache), null before the profile loads. */
  preferences: UserThemePreferences | null;
  /**
   * Optimistically applies the patch to the DOM and localStorage, then PUTs
   * it. On failure the previous state is restored and the error is reported
   * via onError / THEME_ERROR_EVENT; a connectivity failure is queued and
   * retried when the browser fires `online`, then re-reconciled from the
   * server response.
   */
  updatePreferences: (patch: Partial<UserThemePreferences>) => void;
  /** Detect a cookie change or a new sign-in since this editor opened. */
  sessionChanged: () => boolean;
  isUpdating: boolean;
  /** Message of the last failed update, if any. */
  error: string | null;
}

interface UpdateVars {
  body: UserPreferencesUpdate;
  previous: UserThemePreferences | null;
}

/**
 * Owns the user's theme preferences for a session: reconciles the backend
 * copy from useMe() over the localStorage cache (backend wins on drift,
 * e.g. a change made on another device), keeps the DOM attributes and the
 * custom CSS overlay in sync, and persists mutations.
 */
export function useThemePreferences(
  me?: User,
  { onError }: UseThemePreferencesOptions = {},
): UseThemePreferencesResult {
  const [preferences, setPreferences] = useState<UserThemePreferences | null>(() =>
    readThemePreferences(),
  );
  const [error, setError] = useState<string | null>(null);
  const intl = useOptionalIntl();
  // A late rollback writes shared storage and can remount the previous user's CSS.
  const [sessionChanged] = useState(watchSession);
  const pendingRetryRef = useRef<UpdateVars | null>(null);
  // Pulled into its own binding (rather than the optional-chain expression
  // inline) so the memo has a single, stable dependency to key off.
  const rawPrefs = me?.preferences;
  const mePreferences = useMemo(
    () => (rawPrefs ? normalizeThemePreferences(rawPrefs) : null),
    [rawPrefs],
  );

  // Profile reconciliation (research.md R-05 §3): the backend copy wins on
  // drift. Adopting the new value into `preferences` happens here, during
  // render, via React's "adjust state when a prop changes" pattern (comparing
  // against the last-seen mePreferences) rather than in an effect — only the
  // DOM/localStorage side effects below stay in the effect.
  // Starting from null (rather than mePreferences) makes the first non-null
  // profile get adopted on mount, e.g. right after login when ["me"] is
  // already cached.
  const [prevMePreferences, setPrevMePreferences] = useState<UserThemePreferences | null>(null);
  if (mePreferences !== prevMePreferences) {
    setPrevMePreferences(mePreferences);
    if (mePreferences) {
      setPreferences(mePreferences);
    }
  }
  useEffect(() => {
    if (!mePreferences || sessionChanged()) return;
    const cached = readThemePreferences();
    if (!cached || !themePreferencesEqual(cached, mePreferences)) {
      writeThemePreferences(mePreferences);
    }
    // An active preview stays on screen over the refreshed saved theme.
    applySavedThemeOrPreview(mePreferences);
  }, [mePreferences, sessionChanged]);

  // Re-resolve the base theme when the OS preference flips while in
  // "system". This subscribes for custom-colors themes too: a catalog
  // preview over them still follows the OS mode, and without a preview the
  // re-apply resolves to the same custom-colors appearance.
  useEffect(() => {
    if (preferences?.appearanceMode !== "system") return;
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const handleChange = () => {
      if (!sessionChanged()) applySavedThemeOrPreview(readThemePreferences());
    };
    mq.addEventListener("change", handleChange);
    return () => mq.removeEventListener("change", handleChange);
  }, [preferences?.appearanceMode, sessionChanged]);

  const reportError = useCallback(
    (message: string) => {
      setError(message);
      onError?.(message);
      if (typeof window !== "undefined") {
        window.dispatchEvent(new CustomEvent<string>(THEME_ERROR_EVENT, { detail: message }));
      }
    },
    [onError],
  );

  const { mutate, isPending } = useMutation({
    mutationFn: (vars: UpdateVars) => {
      if (sessionChanged()) throw new DOMException("Session changed", "AbortError");
      return Users.updatePreferences(vars.body);
    },
    onSuccess: (server) => {
      if (sessionChanged()) return;
      pendingRetryRef.current = null;
      setError(null);
      const next = normalizeThemePreferences(server) ?? readThemePreferences();
      if (!next) return;
      writeThemePreferences(next);
      setPreferences(next);
      applySavedThemeOrPreview(next);
    },
    onError: (err: unknown, vars) => {
      if (sessionChanged()) return;
      // Revert the optimistic application.
      setPreferences(vars.previous);
      if (vars.previous) {
        writeThemePreferences(vars.previous);
        applySavedThemeOrPreview(vars.previous);
      }
      const message =
        err instanceof APIError
          ? err.body || intl.formatMessage({
              id: "web.lib.use_theme_preferences.request_failed",
              defaultMessage: "Request failed ({status})",
              description: "Error shown when saving theme preferences fails with an HTTP error that has no message; {status} is the HTTP status code",
            }, { status: String(err.status) })
          : err instanceof Error
            ? err.message
            : intl.formatMessage(THEME_MESSAGES.update_failed);
      reportError(message);
      // Offline resilience: queue the PUT and replay it when connectivity
      // returns; onSuccess then re-reconciles cache and DOM from the
      // authoritative response.
      if (isConnectivityError(err)) {
        pendingRetryRef.current = vars;
      }
    },
  });

  // Replay a queued PUT once the browser reports connectivity again.
  useEffect(() => {
    if (typeof window === "undefined") return;
    const handleOnline = () => {
      const pending = pendingRetryRef.current;
      if (!pending) return;
      pendingRetryRef.current = null;
      if (!sessionChanged()) mutate(pending);
    };
    window.addEventListener("online", handleOnline);
    return () => window.removeEventListener("online", handleOnline);
  }, [mutate, sessionChanged]);

  const updatePreferences = useCallback(
    (patch: Partial<UserThemePreferences>) => {
      if (sessionChanged()) return;
      const current = readThemePreferences() ?? preferences ?? DEFAULT_THEME_PREFERENCES;
      const next: UserThemePreferences = {
        ...current,
        ...patch,
        customColors:
          patch.customColors !== undefined ? patch.customColors : current.customColors,
        customCss: patch.customCss !== undefined ? patch.customCss : current.customCss,
      };
      // Optimistic: DOM + cache first… unless the custom CSS fails the client
      // sanitizer (a hand-edited theme import). That CSS is never mounted or
      // cached before the server has judged it: the PUT goes out alone, and
      // the server's 400 names the rule (contracts/theme-export.md §4.4).
      const cssRefused = next.customCss != null && next.customCss !== "" && !sanitizeCustomCss(next.customCss).ok;
      if (!cssRefused) {
        setPreferences(next);
        writeThemePreferences(next);
        applySavedThemeOrPreview(next);
      }
      // …then the authoritative PUT.
      mutate({ body: toUpdateBody(next), previous: current });
    },
    [preferences, mutate, sessionChanged],
  );

  return {
    preferences,
    updatePreferences,
    sessionChanged,
    isUpdating: isPending,
    error,
  };
}
