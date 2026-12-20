// Custom game versions (spec 050): the dashboard mirror of the shared Go
// module gameversion (gameversion/gameversion.go). The API and the operator
// decide; this copy lets the wizard and Settings → Version show the result
// (image, loader, mods volume) and refuse a version before saving.
import type { CustomVersionRule, CustomVersionSelection, GameServer, GameVersion } from "@/types";

// A parsed game version: a release (dotted numbers, compared on the numbers
// only, so 1.21-pre1 sorts as 1.21) or a weekly snapshot (YYwNN plus an
// optional letter, compared on year, week and letter).
export interface ParsedVersion {
  weekly: boolean;
  numbers: number[];
}

const weeklyRe = /^([0-9]{2})w([0-9]{2})([a-z])?$/;
const releaseRe = /^([0-9]+(?:\.[0-9]+)*)(?:-[0-9a-z.-]*[0-9a-z])?$/;

export function parseVersion(s: string): ParsedVersion | undefined {
  const w = weeklyRe.exec(s);
  if (w) {
    const letter = w[3] ? w[3].charCodeAt(0) - 96 : 0;
    return { weekly: true, numbers: [Number(w[1]), Number(w[2]), letter] };
  }
  const r = releaseRe.exec(s);
  if (!r) return undefined;
  return { weekly: false, numbers: r[1].split(".").map(Number) };
}

function parseBound(s: string, weekly: boolean): ParsedVersion | undefined {
  const v = parseVersion(s);
  if (!v || v.weekly !== weekly) return undefined;
  if (weekly && v.numbers[2] !== 0) return undefined;
  if (!weekly && s.includes("-")) return undefined;
  return v;
}

// compareVersions orders two parsed versions: -1, 0 or 1. Missing release
// numbers count as 0 (1.17 equals 1.17.0); releases sort before snapshots.
export function compareVersions(a: ParsedVersion, b: ParsedVersion): number {
  if (a.weekly !== b.weekly) return a.weekly ? 1 : -1;
  const n = Math.max(a.numbers.length, b.numbers.length);
  for (let i = 0; i < n; i++) {
    const x = a.numbers[i] ?? 0;
    const y = b.numbers[i] ?? 0;
    if (x !== y) return x < y ? -1 : 1;
  }
  return 0;
}

// Why a typed version is refused; mirrors the API's server.custom_version.*
// message keys.
export type CustomVersionProblem = "empty" | "invalid" | "unknown_loader" | "no_image" | "not_supported";

export type CustomVersionResult =
  | { ok: true; entry: GameVersion; image: string; runtimeTag?: string }
  | { ok: false; problem: CustomVersionProblem };

function compilePattern(pattern: string): RegExp | undefined {
  try {
    return new RegExp(pattern);
  } catch {
    // A pattern this browser cannot read is left to the API (contracts/ui.md).
    return undefined;
  }
}

// Resolve the range itself so a projected rule can display a runtime tag
// without the private image path or digest.
function rangeFor(rule: CustomVersionRule, v: ParsedVersion) {
  const ranges = v.weekly ? (rule.snapshotImages ?? []) : rule.images;
  for (const r of ranges) {
    if (!r.below) return r;
    const bound = parseBound(r.below, v.weekly);
    if (bound && compareVersions(v, bound) < 0) return r;
  }
  return undefined;
}

export function imageFor(rule: CustomVersionRule, v: ParsedVersion): string | undefined {
  return rangeFor(rule, v)?.image;
}

type VersionChoice = Pick<GameServer["spec"], "version" | "customVersion">;

export function selectedVersion(spec?: VersionChoice): string {
  return spec?.customVersion ? customVersionId(spec.customVersion) : spec?.version ?? "";
}

export function versionChoice(id: string): VersionChoice {
  const separator = id.lastIndexOf("+");
  if (separator < 0) return { version: id || undefined, customVersion: undefined };
  return { version: undefined, customVersion: { version: id.slice(0, separator), loader: id.slice(separator + 1) } };
}

// customVersionId is the entry ID used by the operator.
export function customVersionId(sel: CustomVersionSelection): string {
  return `${sel.version}+${sel.loader}`;
}

// rangesValid mirrors gameversion's checkRanges: every entry has an image,
// only the last entry is open, and the bounds parse and strictly increase.
function rangesValid(ranges: CustomVersionRule["images"], weekly: boolean, selectionOnly = false): boolean {
  let prev: ParsedVersion | undefined;
  for (let i = 0; i < ranges.length; i++) {
    const r = ranges[i];
    if (selectionOnly ? typeof r.runtimeTag !== "string" : !r.image) return false;
    const last = i === ranges.length - 1;
    if (!r.below) {
      if (!last) return false;
      continue;
    }
    if (last) return false;
    const bound = parseBound(r.below, weekly);
    if (!bound || (prev && compareVersions(prev, bound) >= 0)) return false;
    prev = bound;
  }
  return true;
}

// ruleValid mirrors gameversion.CheckRule except the pattern syntax check,
// which is left to the API (contracts/ui.md). A broken rule offers nothing.
function ruleValid(rule: CustomVersionRule): boolean {
  if (!rule.pattern || (!rule.selectionOnly && (!rule.versionEnv || !/^[A-Za-z_][A-Za-z0-9_]{0,127}$/.test(rule.versionEnv))) || rule.loaders.length === 0 || rule.images.length === 0) return false;
  const names = rule.loaders.map((l) => l.loader);
  if (names.some((n) => !n || n.length > 40 || !/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(n)) || new Set(names).size !== names.length) return false;
  return rangesValid(rule.images, false, rule.selectionOnly) && rangesValid(rule.snapshotImages ?? [], true, rule.selectionOnly);
}

// resolveCustomVersion mirrors gameversion.Resolve and the operator's
// resolveCustomVersion: the entry a custom selection runs, with the image of
// its range and the loader's env followed by <versionEnv>=<version>.
export function resolveCustomVersion(
  rule: CustomVersionRule | undefined,
  sel: CustomVersionSelection,
): CustomVersionResult {
  if (!rule || !ruleValid(rule)) return { ok: false, problem: "not_supported" };
  const version = sel.version.trim();
  if (version === "") return { ok: false, problem: "empty" };
  const re = compilePattern(rule.pattern);
  if (version.length > 32 || (re && !re.test(version))) return { ok: false, problem: "invalid" };
  const loader = rule.loaders.find((l) => l.loader === sel.loader);
  if (!loader) return { ok: false, problem: "unknown_loader" };
  const parsed = parseVersion(version);
  const range = parsed ? rangeFor(rule, parsed) : undefined;
  if (!range) return { ok: false, problem: "no_image" };
  return {
    ok: true,
    image: rule.selectionOnly ? "" : range.image ?? "",
    ...(rule.selectionOnly && { runtimeTag: range.runtimeTag }),
    entry: {
      id: customVersionId({ version, loader: loader.loader }),
      displayName: `${version} · ${loader.displayName || loader.loader}`,
      ...(!rule.selectionOnly && { image: range.image }),
      loader: loader.loader,
      gameVersion: version,
      ...(!rule.selectionOnly && rule.versionEnv && { env: [...(loader.env ?? []), { name: rule.versionEnv, value: version }] }),
      custom: true,
    },
  };
}

// imageTag returns the tag of an image reference without its digest, e.g.
// "java8-multiarch" for "itzg/minecraft-server:java8-multiarch@sha256:…".
export function imageTag(image: string): string {
  const noDigest = image.split("@")[0];
  const slash = noDigest.lastIndexOf("/");
  const colon = noDigest.lastIndexOf(":");
  return colon > slash ? noDigest.slice(colon + 1) : "";
}
