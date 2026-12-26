import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      "@": path.resolve(here, "./src"),
      "@i18n": path.resolve(here, "../i18n/locales"),
      // vscode-languageserver-protocol 3.18 and vscode-jsonrpc 10 export
      // "./browser" only under the "browser" condition, which Vitest's
      // Node-side resolution never uses. Point both entries at their files
      // and pre-bundle them (deps.optimizer below), so the nested
      // require("vscode-jsonrpc/browser") is bundled instead of reaching Node.
      "vscode-languageserver-protocol/browser": path.resolve(here, "node_modules/vscode-languageserver-protocol/lib/browser/main.js"),
      "vscode-jsonrpc/browser": path.resolve(here, "node_modules/vscode-jsonrpc/lib/browser/main.js"),
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    deps: {
      optimizer: {
        client: { enabled: true, include: ["vscode-languageserver-protocol/browser"] },
      },
    },
    setupFiles: ["./src/test/setup.ts"],
    // Playwright specs live under e2e/ and use @playwright/test, not
    // vitest. Exclude them so `npx vitest run` doesn't try to load
    // them and choke on test.describe() calls.
    exclude: ["e2e/**", "node_modules/**", "dist/**"],
    coverage: {
      provider: "v8",
      reporter: ["text", "lcov", "json-summary"],
      reportOnFailure: true,
      reportsDirectory: "./coverage",
      include: ["src/**/*.{ts,tsx}"],
      exclude: [
        "src/main.tsx",
        "src/router/**",
        "src/**/*.d.ts",
        "src/types.ts",
        "src/test/**",
        "src/styles/**",
        "**/*.test.{ts,tsx}",
        "src/lib/config.ts",
      ],
      // Ratchet up via follow-up PRs as more tests land.
      thresholds: {
        lines: 92,
        functions: 76,
        branches: 82,
        statements: 92,
      },
    },
  },
});
