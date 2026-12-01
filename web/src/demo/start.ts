// Starts the demo's mock service worker. main.tsx imports this module only
// when VITE_DEMO is "true" (`vite build --mode demo`), so other builds never
// ship MSW or the sample data.

import { setupWorker } from "msw/browser";
import { buildDemoHandlers } from "./handlers";

export async function startDemo(): Promise<void> {
  const base = import.meta.env.BASE_URL;
  const worker = setupWorker(...buildDemoHandlers(base));
  await worker.start({
    quiet: true,
    // Every request is answered by buildDemoHandlers (its last handler
    // refuses anything else), so unhandled requests cannot happen.
    onUnhandledFrame: "bypass",
    serviceWorker: { url: `${base}mockServiceWorker.js`, options: { scope: base } },
  });
}
