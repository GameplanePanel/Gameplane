import { describe, expect, it } from "vitest";
import { makeServer, makeTemplate } from "@/test/factories";
import type { GameServer, GameTemplate } from "@/types";
import { versionChangeRisks } from "./versionChange";

const template: GameTemplate = makeTemplate({
  spec: {
    versions: [
      { id: "26.3-paper", displayName: "26.3 · Paper", loader: "paper", gameVersion: "26.3" },
      { id: "26.4-vanilla", displayName: "26.4 · Vanilla", loader: "vanilla", gameVersion: "26.4", default: true },
      { id: "26.4-vanilla-hotfix", displayName: "26.4 · Vanilla (hotfix)", loader: "vanilla", gameVersion: "26.4.0" },
      { id: "26.4.1-vanilla", displayName: "26.4.1 · Vanilla", loader: "vanilla", gameVersion: "26.4.1" },
      { id: "26.4-plain", displayName: "26.4", gameVersion: "26.4" },
      { id: "latest-vanilla", displayName: "Latest · Vanilla", loader: "vanilla" },
      { id: "beta-vanilla", displayName: "Beta · Vanilla", loader: "vanilla", gameVersion: "beta" },
    ],
  },
});

const on = (version?: string): GameServer => makeServer({ spec: { version } });
const custom = (version: string, loader = "vanilla"): GameServer => makeServer({ spec: { customVersion: { version, loader } } });
const risks = (from: GameServer, to: GameServer) => versionChangeRisks(template.spec, from.spec, to.spec);

describe("versionChangeRisks", () => {
  it("warns on both steps of 26.4.1 → Paper 26.3 → Vanilla 26.4", () => {
    expect(risks(on("26.4.1-vanilla"), on("26.3-paper"))).toEqual(["older", "loader"]);
    expect(risks(on("26.3-paper"), on("26.4-vanilla"))).toEqual(["loader"]);
  });

  it("reports an older version on the same loader", () => {
    expect(risks(on("26.4.1-vanilla"), on("26.4-vanilla"))).toEqual(["older"]);
  });

  it("accepts a newer version on the same loader", () => {
    expect(risks(on("26.4-vanilla"), on("26.4.1-vanilla"))).toEqual([]);
  });

  it("reports a loader change to and from none", () => {
    expect(risks(on("26.4-vanilla"), on("26.4-plain"))).toEqual(["loader"]);
    expect(risks(on("26.4-plain"), on("26.4-vanilla"))).toEqual(["loader"]);
  });

  it("accepts another entry with the same game version and loader", () => {
    expect(risks(on("26.4-vanilla"), on("26.4-vanilla-hotfix"))).toEqual([]);
  });

  it("reads an unset version as the template default, else the first entry", () => {
    expect(risks(on(), on("26.4-vanilla"))).toEqual([]);
    expect(risks(on(), on("26.4.1-vanilla"))).toEqual([]);
    expect(risks(on("26.4.1-vanilla"), on())).toEqual(["older"]);
    const noDefault = makeTemplate({ spec: { versions: template.spec.versions?.map((v) => ({ ...v, default: false })) } });
    expect(versionChangeRisks(noDefault.spec, on().spec, on("26.3-paper").spec)).toEqual([]);
  });

  it("warns when a game version is missing, unreadable or not in the template", () => {
    expect(risks(on("26.4-vanilla"), on("latest-vanilla"))).toEqual(["unknown"]);
    expect(risks(on("beta-vanilla"), on("26.4-vanilla"))).toEqual(["unknown"]);
    expect(risks(on("removed-entry"), on("26.4-vanilla"))).toEqual(["unknown"]);
    expect(risks(on("26.3-paper"), on("latest-vanilla"))).toEqual(["loader", "unknown"]);
  });

  it("compares custom versions with each other and with catalog entries", () => {
    expect(risks(custom("26.4.1"), custom("26.4"))).toEqual(["older"]);
    expect(risks(custom("26.4"), custom("26.4.1"))).toEqual([]);
    expect(risks(custom("26.4"), custom("26.4", "paper"))).toEqual(["loader"]);
    expect(risks(on("26.4-vanilla"), custom(" 26.4 "))).toEqual([]);
    expect(risks(custom("26.5"), on("26.4-vanilla"))).toEqual(["older"]);
  });

  it("does not guess the order of snapshots and pre-releases", () => {
    expect(risks(custom("1.21.4"), custom("24w14a"))).toEqual(["unknown"]);
    expect(risks(custom("24w14a"), custom("1.21.4"))).toEqual(["unknown"]);
    expect(risks(custom("1.21"), custom("1.21-pre1"))).toEqual(["unknown"]);
    expect(risks(custom("24w14a"), custom("24w13a"))).toEqual(["older"]);
    expect(risks(custom("24w13a"), custom("24w14a"))).toEqual([]);
  });

  it("ignores changes that leave the version alone", () => {
    const renamed = makeServer({ metadata: { annotations: { note: "x" } }, spec: { version: "26.3-paper", image: "my/image:1" } });
    expect(risks(on("26.3-paper"), renamed)).toEqual([]);
    expect(risks(on("removed-entry"), on("removed-entry"))).toEqual([]);
    expect(versionChangeRisks(makeTemplate().spec, on().spec, on().spec)).toEqual([]);
  });

  it("still checks the version while an image override is active", () => {
    const overridden = (version: string) => makeServer({ spec: { version, image: "my/image:1" } });
    expect(risks(overridden("26.4.1-vanilla"), overridden("26.3-paper"))).toEqual(["older", "loader"]);
  });
});
