import type { IntlShape } from "react-intl";

import type { GameServer, GameTemplate, JVMDecl } from "@/types";
import { activeVersion } from "./capabilities";
import { memQuantityBytes } from "./quantity";
import { credentialEnvironment } from "./configCredentials";
import { CONFIG_REDACTED_MARKER, validateConfig, type ConfigError, type ConfigField } from "./validation";

const heapKinds = ["initial", "maximum"] as const;
type HeapKind = (typeof heapKinds)[number];

// The itzg/minecraft-server launcher, for Minecraft Java modules older than
// spec.jvm. It holds only for that image and its own start command.
const itzgJvm: JVMDecl = {
  initialHeapEnv: "INIT_MEMORY",
  maximumHeapEnv: "MAX_MEMORY",
  heapEnv: "MEMORY",
  defaultHeap: "1G",
  optionEnvs: ["JVM_OPTS", "JVM_XX_OPTS", "USE_AIKAR_FLAGS"],
};

function jvmDeclaration(template: GameTemplate | undefined): JVMDecl | undefined {
  return template?.spec.jvm ?? (template?.spec.game === "minecraft-java" ? itzgJvm : undefined);
}

// The repository an image reference names, without its tag or digest.
function imageRepository(image: string): string {
  return image
    .replace(/@.*$/, "")
    .replace(/:[^:/]*$/, "")
    .replace(/^(?:index\.)?docker\.io\//, "")
    .replace(/^library\//, "");
}

// A server can run an image of its own. The declaration describes only the
// images the module ships.
function launcherKnown(template: GameTemplate, server: GameServer): boolean {
  const own = server.spec.image;
  if (!template.spec.jvm) {
    const image = own || activeVersion(template, server)?.image || template.spec.image;
    return imageRepository(image) === "itzg/minecraft-server" && !template.spec.command?.length;
  }
  if (!own) return true;
  const repository = imageRepository(own);
  return [template.spec.image, ...(template.spec.versions ?? []).map((v) => v.image)]
    .some((shipped) => !!shipped && imageRepository(shipped) === repository);
}

function configEnvName(field: ConfigField): string {
  return field.envName || field.name;
}

function isJvmField(field: ConfigField, jvm: JVMDecl): boolean {
  if (field.target === "file" || field.contentControl) return false;
  const name = configEnvName(field);
  if (name === jvm.initialHeapEnv || name === jvm.maximumHeapEnv) return field.type === "string";
  return !!jvm.optionEnvs?.includes(name) && field.type !== "password";
}

interface Heap {
  flag?: string;
  bytes?: number;
  invalid?: boolean;
}

function parseHeap(kind: HeapKind, value: string, limit: number): Heap {
  const initial = kind === "initial";
  const percentage = /^(\d+(?:\.\d+)?)\s*%$/.exec(value);
  if (percentage && Number(percentage[1]) <= 100) {
    return {
      flag: `-XX:${initial ? "Initial" : "Max"}RAMPercentage=${percentage[1]}`,
      bytes: limit ? limit * Number(percentage[1]) / 100 : undefined,
    };
  }
  const fixed = /^(\d+)([kmgt]?)$/i.exec(value);
  if (!fixed || Number(fixed[1]) === 0) return { invalid: true };
  return {
    flag: `-Xm${initial ? "s" : "x"}${value}`,
    bytes: Number(fixed[1]) * 1024 ** ["", "k", "m", "g", "t"].indexOf(fixed[2].toLowerCase()),
  };
}

export function jvmStartup(template: GameTemplate | undefined, server: GameServer, intl: IntlShape) {
  const jvm = jvmDeclaration(template);
  const fields = jvm ? (template?.spec.configSchema ?? []).filter((f) => isJvmField(f, jvm)) : [];
  const version = activeVersion(template, server);
  const limit = memQuantityBytes(server.spec.resources?.limits?.memory ?? template?.spec.resources?.limits?.memory);
  const flags: string[] = [];
  const errors: ConfigError[] = [];
  const heaps: Partial<Record<HeapKind, Heap>> = {};
  if (!template || !jvm || !launcherKnown(template, server)) return { fields, flags, errors };
  const heapEnvs = { initial: jvm.initialHeapEnv, maximum: jvm.maximumHeapEnv };
  if (!fields.some((f) => heapKinds.some((kind) => configEnvName(f) === heapEnvs[kind]))) return { fields, flags, errors };

  // Resolve the operator's environment layers before applying the launcher's
  // fallback. null means a valueFrom or expansion is unknown here.
  const base = [...(template.spec.env ?? []), ...(version?.env ?? [])];
  const secrets = credentialEnvironment(template);
  const envField = (name: string) => template.spec.configSchema?.find((f) => f.target !== "file" && configEnvName(f) === name);
  const resolveEnv = (name: string, fallback: string | null): string | null => {
    const supplied = [...(server.spec.env ?? [])].reverse().find((e) => e.name === name);
    const field = envField(name);
    if (field?.contentControl || secrets.has(name)) return null;
    let configured = field ? server.spec.config?.[field.name] ?? field.default ?? "" : "";
    if (!configured && field?.autoFromMemoryLimit) {
      const mib = Math.floor(limit * field.autoFromMemoryLimit.percent / 100 / 1024 ** 2);
      if (mib > 0) configured = `${mib}M`;
    }
    const inherited = [...base].reverse().find((e) => e.name === name);
    const env = supplied ?? (configured ? { value: configured } : inherited);
    if (!env) return fallback;
    if ("valueFrom" in env && env.valueFrom) return null;
    const value = env.value ?? "";
    return value === CONFIG_REDACTED_MARKER || value.includes("$(") ? null : value;
  };
  const heapFallback = jvm.heapEnv ? resolveEnv(jvm.heapEnv, jvm.defaultHeap ?? "") : jvm.defaultHeap ?? "";
  const values = { initial: resolveEnv(heapEnvs.initial, heapFallback), maximum: resolveEnv(heapEnvs.maximum, heapFallback) };
  for (const kind of heapKinds) {
    const other = kind === "initial" ? values.maximum : values.initial;
    const value = values[kind] === "" && other ? heapFallback : values[kind];
    if (!value) continue;
    const heap = parseHeap(kind, value, limit);
    heaps[kind] = heap;
    if (heap.flag) flags.push(heap.flag);
    if (heap.invalid) {
      const text = intl.formatMessage({ id: "web.jvm.heap_format", defaultMessage: "Enter a JVM heap size such as 512M or 2G, or a percentage from 0% to 100%.", description: "Settings: invalid Minecraft Java heap value" });
      errors.push({ name: envField(heapEnvs[kind])?.name ?? heapEnvs[kind], text, message: text });
    }
  }
  const initial = heaps.initial?.bytes;
  const maximum = heaps.maximum?.bytes;
  if (initial !== undefined && maximum !== undefined && initial > maximum) {
    const text = intl.formatMessage({ id: "web.jvm.heap_order", defaultMessage: "The initial heap exceeds the maximum heap. Lower the initial heap or raise the maximum.", description: "Settings: the independently resolved initial Java heap is larger than the maximum heap" });
    errors.push({ name: (envField(heapEnvs.initial) ?? envField(heapEnvs.maximum))!.name, text, message: text });
  }
  return { fields, flags, errors };
}

export function settingsConfigErrors(template: GameTemplate, server: GameServer, intl: IntlShape, stored?: Record<string, string>): ConfigError[] {
  return [
    ...validateConfig(template.spec.configSchema ?? [], server.spec.config ?? {}, intl, stored),
    ...jvmStartup(template, server, intl).errors,
  ];
}
