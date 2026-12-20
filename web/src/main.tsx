import React from "react";
import ReactDOM from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider, createRouter } from "@tanstack/react-router";
import { RouterProvider as AriaRouterProvider } from "react-aria-components";

import { routeTree } from "@/router/tree";
import { bindBrowserSession } from "@/lib/browserSession";
import { createAriaNavigate, createAriaUseHref } from "@/lib/ariaRouter";
import { AppI18nProvider } from "@/lib/i18n/I18nProvider";
import { DemoBanner } from "@/components/demo/DemoBanner";
import { restoreRoute } from "@/demo/route";
// Fonts are bundled, not loaded from Google Fonts: a third-party stylesheet
// would run in the dashboard origin on every page, the login page included,
// and the CSP would have to allow it (see cspHeader in vite.config.ts).
// The weights match what the design uses (Geist 400-700, JetBrains Mono 400-600).
import "@fontsource/geist/400.css";
import "@fontsource/geist/500.css";
import "@fontsource/geist/600.css";
import "@fontsource/geist/700.css";
import "@fontsource/jetbrains-mono/400.css";
import "@fontsource/jetbrains-mono/500.css";
import "@fontsource/jetbrains-mono/600.css";
import "@/styles/globals.css";

// Website demo only (VITE_DEMO, see bootstrap below): a deep link arrives as
// ?route=…; restore it before the router reads the address bar.
if (import.meta.env.VITE_DEMO === "true") restoreRoute(import.meta.env.BASE_URL);

// basepath is "/" for installs; the website demo build serves the dashboard
// from a sub-path (vite --mode demo, see vite.config.ts).
const router = createRouter({ routeTree, basepath: import.meta.env.BASE_URL });

declare module "@tanstack/react-router" {
  interface Register { router: typeof router }
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { staleTime: 10_000, refetchOnWindowFocus: false },
  },
});

async function bootstrap(): Promise<void> {
  bindBrowserSession();
  // Dynamic-import the MSW worker only when the E2E mock flag is set.
  // VITE_E2E_MOCK comes from web/.env.mock, loaded by `vite --mode mock`
  // (Playwright's webServer in mock target). The branch is statically
  // dead in production (vite resolves import.meta.env at build time),
  // so the bundle never ships MSW.
  if (import.meta.env.VITE_E2E_MOCK === "true") {
    const { startMSW } = await import("@/test/browser-msw");
    await startMSW();
  }
  // VITE_DEMO comes from web/.env.demo (`vite build --mode demo`): the public
  // demo on the project website, answered entirely by an in-browser mock API.
  // Statically dead in every other build, like the branch above.
  const demo = import.meta.env.VITE_DEMO === "true";
  if (demo) {
    const { startDemo } = await import("@/demo/start");
    await startDemo();
  }

  const app = (
    <AriaRouterProvider
      navigate={createAriaNavigate(router)}
      useHref={createAriaUseHref(router)}
    >
      <RouterProvider router={router} />
    </AriaRouterProvider>
  );

  ReactDOM.createRoot(document.getElementById("root")!).render(
    <React.StrictMode>
      <QueryClientProvider client={queryClient}>
        <AppI18nProvider>
          {demo ? (
            // The banner stays above every page; the page fills the rest of
            // the viewport, as the root fills all of it in other builds.
            <div className="flex h-full flex-col">
              <DemoBanner />
              <div className="min-h-0 flex-1 overflow-auto">{app}</div>
            </div>
          ) : app}
        </AppI18nProvider>
      </QueryClientProvider>
    </React.StrictMode>,
  );
}

void bootstrap();
