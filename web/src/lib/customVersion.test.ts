import { describe, it, expect } from "vitest";
import { compareVersions, customVersionId, imageTag, parseVersion, resolveCustomVersion, selectedVersion, versionChoice } from "./customVersion";
import type { CustomVersionRule } from "@/types";

// Mirror of gameversion/gameversion_test.go (spec 050 T005): the dashboard
// must order versions and pick images exactly as the API does.
const minecraftPattern =
  "^(1\\.[0-9]{1,2}(\\.[0-9]{1,2})?(-(pre|rc)-?[0-9]{1,2})?|[2-9][0-9]\\.[0-9]{1,2}(\\.[0-9]{1,2})?(-(snapshot|pre|rc)-?[0-9]{1,2})?|(1[1-9]|2[0-5])w[0-9]{2}[a-z])$";

function rule(): CustomVersionRule {
  return {
    pattern: minecraftPattern,
    versionEnv: "VERSION",
    loaders: [
      { loader: "vanilla", displayName: "Vanilla" },
      { loader: "forge", displayName: "Forge", env: [{ name: "TYPE", value: "FORGE" }] },
      { loader: "fabric", displayName: "" },
    ],
    images: [
      { below: "1.17", image: "java8" },
      { below: "1.20.5", image: "java17" },
      { below: "26", image: "java21" },
      { image: "java25" },
    ],
    snapshotImages: [
      { below: "21w19", image: "java8" },
      { below: "24w14", image: "java17" },
      { image: "java21" },
    ],
  };
}

function parsed(s: string) {
  const v = parseVersion(s);
  if (!v) throw new Error(`parseVersion(${s}) failed`);
  return v;
}

describe("compareVersions", () => {
  it.each([
    ["1.7.10", "1.16.5", -1],
    ["1.16.5", "1.16.6", -1],
    ["1.16.6", "1.17", -1],
    ["1.17", "1.17.0", 0],
    ["1.21-pre1", "1.21", 0],
    ["26.1-snapshot-1", "26.1", 0],
    ["26.1-pre-2", "26.1", 0],
    ["26.1-pre2", "26.1", 0],
    ["21w18a", "21w19a", -1],
    ["21w19", "21w19a", -1],
    ["1.20.5", "1.20.4", 1],
    ["1.21", "21w19a", -1],
    ["21w19a", "1.21", 1],
  ] as const)("%s vs %s = %d", (a, b, want) => {
    expect(compareVersions(parsed(a), parsed(b))).toBe(want);
  });

  it("refuses text that is neither a release nor a snapshot", () => {
    for (const s of ["", "latest", "1.7.10b", "1.", "1.21-", "21w1a"]) expect(parseVersion(s)).toBeUndefined();
  });
});

describe("resolveCustomVersion", () => {
  it.each([
    ["1.7.10", "java8"],
    ["1.16.5", "java8"],
    ["1.17", "java17"],
    ["1.20.4", "java17"],
    ["1.20.5", "java21"],
    ["26.1", "java25"],
    ["21w18a", "java8"],
    ["21w19a", "java17"],
    ["24w13a", "java17"],
    ["24w14a", "java21"],
  ])("%s runs on %s", (version, image) => {
    const r = resolveCustomVersion(rule(), { version, loader: "forge" });
    expect(r.ok && r.image).toBe(image);
  });

  it("builds the entry: id, display name, loader env then the version env", () => {
    const r = resolveCustomVersion(rule(), { version: " 1.7.10 ", loader: "forge" });
    expect(r).toEqual({
      ok: true,
      image: "java8",
      entry: {
        id: "1.7.10+forge",
        displayName: "1.7.10 · Forge",
        image: "java8",
        loader: "forge",
        gameVersion: "1.7.10",
        env: [{ name: "TYPE", value: "FORGE" }, { name: "VERSION", value: "1.7.10" }],
        custom: true,
      },
    });
    const fabric = resolveCustomVersion(rule(), { version: "1.21", loader: "fabric" });
    expect(fabric.ok && fabric.entry.displayName).toBe("1.21 · fabric");
  });

  it.each([
    ["no rule", undefined, "1.7.10", "forge", "not_supported"],
    ["empty version", rule(), "  ", "forge", "empty"],
    ["pattern refuses", rule(), "26w01a", "forge", "invalid"],
    ["unknown loader", rule(), "1.7.10", "spigot", "unknown_loader"],
  ] as const)("%s", (_name, r, version, loader, problem) => {
    expect(resolveCustomVersion(r, { version, loader })).toEqual({ ok: false, problem });
  });

  it("refuses a version no range covers", () => {
    const r = rule();
    r.snapshotImages = undefined;
    expect(resolveCustomVersion(r, { version: "24w14a", loader: "forge" })).toEqual({ ok: false, problem: "no_image" });
    r.pattern = "^.+$";
    expect(resolveCustomVersion(r, { version: "latest", loader: "forge" })).toEqual({ ok: false, problem: "no_image" });
  });

  it("projects only selection metadata and displays a runtime tag without launch settings", () => {
    const projected: CustomVersionRule = {
      selectionOnly: true, pattern: minecraftPattern,
      loaders: [{ loader: "forge", displayName: "Forge" }],
      images: [{ below: "1.17", runtimeTag: "java8" }, { runtimeTag: "java17" }],
      snapshotImages: [{ runtimeTag: "weekly" }],
    };
    const result = resolveCustomVersion(projected, { version: "1.17", loader: "forge" });
    expect(result).toMatchObject({ ok: true, runtimeTag: "java17", image: "", entry: { id: "1.17+forge" } });
    if (result.ok) {
      expect(result.entry).not.toHaveProperty("image");
      expect(result.entry).not.toHaveProperty("env");
    }
    expect(resolveCustomVersion(projected, { version: "24w14a", loader: "forge" })).toMatchObject({ runtimeTag: "weekly" });
    delete projected.selectionOnly;
    expect(resolveCustomVersion(projected, { version: "1.17", loader: "forge" })).toMatchObject({ problem: "not_supported" });
  });

  it("enforces the API lengths and round-trips incomplete custom drafts", () => {
    const custom = { version: "1-" + "a".repeat(30), loader: "forge" };
    const config = { ...rule(), pattern: "^.+$" };
    expect(resolveCustomVersion(config, custom).ok).toBe(true);
    expect(resolveCustomVersion(config, { ...custom, version: custom.version + "a" })).toMatchObject({ problem: "invalid" });
    for (const id of ["", "stable", "+forge", "1.12.2+forge", "invalid+text+forge"]) {
      expect(selectedVersion(versionChoice(id))).toBe(id);
    }
    const invalid = { ...config, loaders: [{ loader: "a".repeat(41), displayName: "Example" }] };
    expect(resolveCustomVersion(invalid, custom)).toMatchObject({ problem: "not_supported" });
    expect(resolveCustomVersion({ ...config, versionEnv: "A".repeat(129) }, custom)).toMatchObject({ problem: "not_supported" });
  });

  it("leaves a pattern this browser cannot compile to the API", () => {
    const r = rule();
    r.pattern = "^(?<v";
    const res = resolveCustomVersion(r, { version: "1.7.10", loader: "forge" });
    expect(res.ok).toBe(true);
  });
});

describe("helpers", () => {
  it("customVersionId joins version and loader with +", () => {
    expect(customVersionId({ version: "1.7.10", loader: "forge" })).toBe("1.7.10+forge");
  });

  it("imageTag drops the repository and digest", () => {
    expect(imageTag("itzg/minecraft-server:java8-multiarch@sha256:abc")).toBe("java8-multiarch");
    expect(imageTag("localhost:5001/game@sha256:abc")).toBe("");
    expect(imageTag("game")).toBe("");
  });
});
