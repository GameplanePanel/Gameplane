import { Auth } from "@/lib/endpoints";
import type { LoginProvidersResp } from "@/types";

// In-memory only: a full page load clears it. It caps the redirect at one per
// page load, whatever remounts the login page.
let redirected = false;

/**
 * Leaves the login page for the identity provider when that provider is the
 * only way to sign in and the install allows it. A response without
 * `autoRedirect` comes from an older API and never redirects. Returns whether
 * the browser is now leaving.
 */
export function autoRedirectToSSO({ autoRedirect, providers }: LoginProvidersResp): boolean {
  if (redirected || autoRedirect !== true || providers.length !== 1) return false;
  // The website demo has no identity provider to go to.
  if (import.meta.env.VITE_DEMO === "true") return false;
  const [only] = providers;
  if (only.kind === "local") return false;
  redirected = true;
  // replace, not assign: Back must not return to a page that redirects again.
  location.replace(Auth.oidcStartURL(only.name));
  return true;
}

/** Test-only: clears the once-per-page-load latch, simulating a fresh page load. */
export function resetSSORedirectForTests(): void {
  redirected = false;
}
