import { execFileSync } from "node:child_process";
import { copyFileSync, mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { expect, test } from "vitest";

test("compiles a filtered catalog with spaces in its path and no local executable shim", () => {
  const scripts = path.dirname(fileURLToPath(import.meta.url));
  // Resolve the real package from the parent dashboard. The fixture has
  // neither a node_modules/.bin directory nor an executable named formatjs.
  const root = mkdtempSync(path.join(scripts, "..", "node_modules", "gameplane locale "));
  try {
    const script = path.join(root, "web", "scripts", "i18n-compile.mjs");
    const packs = path.join(root, "i18n", "locales");
    mkdirSync(path.dirname(script), { recursive: true });
    mkdirSync(path.join(packs, "fr"), { recursive: true });
    copyFileSync(path.join(scripts, "i18n-compile.mjs"), script);
    writeFileSync(path.join(packs, "fr", "app.json"), JSON.stringify({
      "audit.scope": { defaultMessage: "Périmètre d’audit" },
    }));
    execFileSync(process.execPath, [script], { env: { ...process.env, GAMEPLANE_I18N_VALID: packs } });
    const target = path.join(root, "web", "src", "generated", "i18n", "fr.json");
    expect(JSON.parse(readFileSync(target, "utf8"))).toEqual({
      "audit.scope": [{ type: 0, value: "Périmètre d’audit" }],
    });
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
