import { describe, expect, it } from "vitest";
import type { ModpackDecl } from "@/types";
import { makeServer, makeTemplate } from "@/test/factories";
import { serverHasModpacks } from "./capabilities";

function offered(loader: string, ...packs: ModpackDecl[]): boolean {
  const template = makeTemplate({
    spec: {
      versions: [{ id: "stable", displayName: "Stable", image: "img", loader, default: true }],
      capabilities: {
        mods: {
          loaders: { [loader]: { path: "mods" } },
          registry: { providers: packs.map((modpacks) => ({ provider: "thunderstore", modpacks })) },
        },
      },
    },
  });
  return serverHasModpacks(template, makeServer({ spec: { version: "stable" } }));
}

describe("modpack loaders", () => {
  it("offers packs of dependency mods on any declared loader (Valheim on BepInEx)", () => {
    expect(offered("bepinex", {})).toBe(true);
    expect(offered("bepinex", { mode: "deps" })).toBe(true);
  });

  it("follows the loaders the module declares, for both kinds of pack", () => {
    expect(offered("sponge", { refEnv: "PACK", loaders: ["sponge"] })).toBe(true);
    expect(offered("fabric", { refEnv: "PACK", loaders: ["sponge"] })).toBe(false);
    expect(offered("bepinex", { mode: "deps", loaders: ["melonloader"] })).toBe(false);
  });

  it("keeps the previous loaders for an image-installed pack without a declaration", () => {
    for (const loader of ["fabric", "forge", "neoforge", "quilt"]) expect(offered(loader, { mode: "env" }), loader).toBe(true);
    expect(offered("bepinex", { mode: "env" })).toBe(false);
    expect(offered("paper", { refEnv: "PACK" })).toBe(false);
  });

  it("needs only one provider that fits", () => {
    expect(offered("paper", { mode: "env" }, { mode: "env", loaders: ["paper"] })).toBe(true);
  });
});
