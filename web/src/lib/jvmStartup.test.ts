import { describe, expect, it } from "vitest";
import type { GameTemplate, JVMDecl } from "@/types";
import { makeServer, makeTemplate } from "@/test/factories";
import { englishIntl } from "./i18n/format";
import { jvmStartup } from "./jvmStartup";

const jvm: JVMDecl = { initialHeapEnv: "XMS", maximumHeapEnv: "XMX", heapEnv: "HEAP", defaultHeap: "3G", optionEnvs: ["JAVA_ARGS"] };
const schema: GameTemplate["spec"]["configSchema"] = [
  { name: "XMS", type: "string" },
  { name: "XMX", type: "string" },
  { name: "JAVA_ARGS", type: "string" },
  { name: "WORLD", type: "string" },
];

function startup(spec: Partial<GameTemplate["spec"]>, config: Record<string, string> = {}, image?: string) {
  const template = makeTemplate({ spec: { game: "zomboid", image: "registry.example:5000/zomboid:42", configSchema: schema, ...spec } });
  return jvmStartup(template, makeServer({ spec: { config, image } }), englishIntl);
}

describe("declared Java startup options", () => {
  it("groups and previews them for any game", () => {
    const got = startup({ jvm }, { XMS: "1G", XMX: "2G" });
    expect(got.fields.map((f) => f.name)).toEqual(["XMS", "XMX", "JAVA_ARGS"]);
    expect(got.flags).toEqual(["-Xms1G", "-Xmx2G"]);
    expect(got.errors).toEqual([]);
  });

  it("uses the declared fallback and rejects an initial heap above the maximum", () => {
    const got = startup({ jvm }, { XMX: "2G" });
    expect(got.flags).toEqual(["-Xms3G", "-Xmx2G"]);
    expect(got.errors.map((e) => e.name)).toEqual(["XMS"]);
    expect(startup({ jvm: { ...jvm, heapEnv: undefined, defaultHeap: undefined } }, { XMX: "2G" }).flags).toEqual(["-Xmx2G"]);
  });

  it("previews only the images the module ships", () => {
    const own = "registry.example:5000/zomboid@sha256:abc";
    expect(startup({ jvm }, { XMX: "4G" }, own).flags).toContain("-Xmx4G");
    const other = startup({ jvm }, { XMX: "4G" }, "registry.example:5000/other:42");
    expect(other.flags).toEqual([]);
    expect(other.fields).toHaveLength(3);
  });

  it("shows nothing for a game that declares nothing", () => {
    expect(startup({}, { XMX: "4G" })).toEqual({ fields: [], flags: [], errors: [] });
  });
});
