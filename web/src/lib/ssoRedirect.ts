import { Auth } from "@/lib/endpoints";
import type { LoginProvidersResp } from "@/types";

// In-memory only: a full page load clears it. It caps the redirect at one per
// page load, whatever remounts the login page.
let redirected = false;

/**
 * Leaves the login page for the identity provider when that provider is the
 * only way to sign in and the install allows it. A response without
 * `autoRedirect` comes from an older API and never redirects.
 */
export function autoRedirectToSSO({ autoRedirect, providers }: LoginProvidersResp): void {
  if (redirected || autoRedirect !== true || providers.length !== 1) return;
  // The website demo has no identity provider to go to.
  if (import.meta.env.VITE_DEMO === "true") return;
  const [only] = providers;
  if (only.kind === "local") return;
  redirected = true;
  // replace, not assign: Back must not return to a page that redirects again.
  location.replace(Auth.oidcStartURL(only.name));
}

/** Test-only: clears the once-per-page-load latch, simulating a fresh page load. */
export function resetSSORedirectForTests(): void {
  redirected = false;
}
