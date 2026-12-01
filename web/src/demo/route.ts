// Kept apart from start.ts so main.tsx can import it statically: it runs
// before the router reads the address bar, and pulls in no MSW code.

/**
 * The website's 404 page sends a reload or a shared link on a demo route
 * (GitHub Pages has no file for /demo/servers) to the demo's root as
 * ?route=/servers. Put that route back in the address bar before the router
 * reads it. Only app-relative paths are taken.
 */
export function restoreRoute(base: string): void {
  const route = new URLSearchParams(location.search).get("route");
  if (!route?.startsWith("/") || route.startsWith("//")) return;
  history.replaceState(history.state, "", base.replace(/\/$/, "") + route);
}
