// appURL turns an app route such as "/login" into the document URL to load
// it. Installs serve the dashboard from "/", so it is the route itself; the
// website demo build (`vite build --mode demo`) serves it from a sub-path.
export function appURL(route: string): string {
  return import.meta.env.BASE_URL.replace(/\/$/, "") + route;
}
