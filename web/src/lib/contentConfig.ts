import type { GameTemplate } from "@/types";
import type { ConfigField } from "./validation";
import { CONFIG_REDACTED_MARKER, credentialEnvironment } from "./configCredentials";

export type ContentControl = NonNullable<ConfigField["contentControl"]>;

// Keep this in sync with serveraccess.plainLaunchArguments. Punctuation and
// spaces may separate letters of a flag, even if the input looks innocuous.
export function plainLaunchArguments(value: string): boolean {
  return !/[^a-zA-Z0-9 ._:?=+,/-]/.test(value) &&
    !value.toLowerCase().replace(/[^a-z0-9]/g, "").includes("mods");
}

export function contentEnvironment(template: GameTemplate) {
  const env = new Map<string, ContentControl>();
  const mods = template.spec.capabilities?.mods;
  const list = mods?.idList;
  if (list) {
    if (!list.env || (list.mode && !["replace", "append"].includes(list.mode))) return;
    env.set(list.env, list.mode !== "append" ? "mods" :
      list.format === " -mods={{ids}}" ? "appendMods" : "protected");
  }
  const providers = mods?.registry?.providers ?? [];
  if (!Array.isArray(providers)) return;
  for (const provider of providers) {
    const pack = provider?.modpacks;
    if (!pack) continue;
    const extras = pack.env ?? [];
    if (!Array.isArray(extras) || extras.some(e => !e?.name)) return;
    for (const name of [pack.refEnv, pack.versionEnv, pack.apiKeyEnv, ...extras.map(e => e.name)]) {
      if (name == null || name === "") continue;
      if (typeof name !== "string") return;
      const previous = env.get(name);
      env.set(name, name === pack.apiKeyEnv || previous && previous !== "modpack" ? "protected" : "modpack");
    }
  }
  return env;
}

function controlHint(hint: ContentControl | undefined): ContentControl | undefined {
  switch (hint) {
    case undefined:
    case "mods":
    case "modpack":
    case "appendMods":
      return hint;
    default:
      return "protected";
  }
}

// Only the limited placement response has authoritative hints. Full templates
// expose the real environment names. Do not modify cached catalog objects or
// carry author-supplied hints into the editor.
export function controlledTemplate(template: GameTemplate, limited: boolean | undefined): GameTemplate {
  const schema = template.spec.configSchema;
  if (!schema?.length) return template;
  const env = limited === false ? contentEnvironment(template) : undefined;
  const secrets = limited === false ? credentialEnvironment(template) : undefined;
  const unknown = limited === undefined || limited === false && !env ||
    schema.some(f => !f.name) || new Set(schema.map(f => f.name)).size !== schema.length;
  const configSchema = schema.map(field => {
    const { contentControl: hint, ...source } = field;
    const secret = field.type === "password" || field.target !== "file" && secrets?.has(field.envName || field.name);
    const original = secret ? {
      ...source, type: "password" as const, enum: undefined,
      default: source.default ? CONFIG_REDACTED_MARKER : undefined,
    } : source;
    const control = unknown ? "protected" : limited ? controlHint(hint) :
      field.target === "file" ? undefined : env?.get(field.envName || field.name);
    if (!control) return original;
    // Defaults for content-managed fields can contain registry credentials.
    // Let the server apply them implicitly without displaying or submitting them.
    const safeDefault = control === "appendMods" && original.type !== "password" &&
      typeof original.default === "string" && plainLaunchArguments(original.default);
    return { ...original, contentControl: control, default: safeDefault ? original.default : undefined };
  });
  return { ...template, spec: { ...template.spec, configSchema } };
}
