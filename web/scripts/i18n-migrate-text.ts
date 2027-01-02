// Text helpers of the i18n-migrate codemod: whitespace, ids and ICU messages.
import * as t from "@babel/types";
import { parse } from "@formatjs/icu-messageformat-parser";
import { forEachChild } from "./i18n-migrate-ast.ts";

export type Seg = { kind: "lit"; text: string } | { kind: "ph"; expr: string; name: string };

// JSX whitespace rules (same algorithm as the TypeScript/Babel JSX transform).
export function jsxWhitespace(raw: string): string {
  const lines = raw.split(/\r\n|\n|\r/);
  // Babel's cleanJSXElementLiteralChild: the default is line 0, so whitespace-only text
  // gets no extra space appended.
  let lastNonEmpty = 0;
  lines.forEach((line, i) => {
    if (/[^ \t]/.test(line)) lastNonEmpty = i;
  });
  let out = "";
  lines.forEach((line, i) => {
    let t = line;
    if (i !== 0) t = t.replace(/^[ \t]+/, "");
    if (i !== lines.length - 1) t = t.replace(/[ \t]+$/, "");
    if (t.length > 0) {
      if (i !== lastNonEmpty) t += " ";
      out += t;
    }
  });
  return out;
}

export function icuEscape(s: string, nextChar: string): string {
  let out = "";
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    const n = i + 1 < s.length ? s[i + 1] : nextChar;
    if (c === "{") out += "'{'";
    else if (c === "}") out += "'}'";
    else if (c === "'" && n !== "" && "{}#|".includes(n)) out += "''";
    else out += c;
  }
  return out;
}

export function slugify(text: string): string {
  const s = text
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^_+|_+$/g, "");
  if (s === "") return "text";
  if (s.length <= 40) return s;
  let cut = s.slice(0, 40);
  const idx = cut.lastIndexOf("_");
  if (idx > 0) cut = cut.slice(0, idx);
  cut = cut.replace(/_+$/, "");
  return cut === "" ? "text" : cut;
}

export function snake(seg: string): string {
  return seg
    .replace(/[-.\s]+/g, "_")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1_$2")
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .toLowerCase()
    .replace(/[^a-z0-9_]/g, "_")
    .replace(/_+/g, "_")
    .replace(/^_+|_+$/g, "");
}

function camelName(raw: string): string {
  const parts = raw.split(/[^A-Za-z0-9]+/).filter((p) => p.length > 0);
  const out = parts
    .map((p, i) => {
      const lower = p === p.toUpperCase() ? p.toLowerCase() : p;
      const head = i === 0 ? lower.charAt(0).toLowerCase() : lower.charAt(0).toUpperCase();
      return head + lower.slice(1);
    })
    .join("");
  if (out === "") return "value";
  if (!/^[a-z]/.test(out)) return `v${out}`;
  return out;
}

// Name for a placeholder: the last identifier in the expression, camelCased
// ("stepIndex + 1" -> stepIndex, "steps.length" -> length, "STEP_TITLES[currentKey]" -> currentKey).
export function placeholderName(e: t.Node): string {
  const names: string[] = [];
  const visit = (n: t.Node): void => {
    if (t.isIdentifier(n)) names.push(n.name);
    forEachChild(n, visit);
  };
  visit(e);
  const last = names[names.length - 1];
  return last === undefined ? "value" : camelName(last);
}

// Joins consecutive literal segments so escaping sees the full literal text.
export function mergeLiterals(segs: Seg[]): Seg[] {
  const out: Seg[] = [];
  for (const s of segs) {
    const prev = out[out.length - 1];
    if (s.kind === "lit" && prev !== undefined && prev.kind === "lit") {
      out[out.length - 1] = { kind: "lit", text: prev.text + s.text };
    } else if (s.kind === "lit") {
      out.push({ kind: "lit", text: s.text });
    } else {
      out.push(s);
    }
  }
  return out;
}

// Asserts the produced ICU message parses, holds exactly the expected literal
// text and the expected argument names.
export function assertIcu(icu: string, plain: string, names: string[], where: string): void {
  let els: Array<{ type: number; value?: string }>;
  try {
    els = parse(icu) as unknown as Array<{ type: number; value?: string }>;
  } catch (err) {
    throw new Error(`ICU parse failed at ${where}: ${icu}: ${String(err)}`);
  }
  const litText = els
    .map((e) => {
      if (e.type === 0) return e.value ?? "";
      if (e.type === 1) return "";
      throw new Error(`unexpected ICU element type ${e.type} at ${where}: ${icu}`);
    })
    .join("");
  if (litText !== plain) throw new Error(`ICU literal mismatch at ${where}: ${JSON.stringify(litText)} != ${JSON.stringify(plain)}`);
  const args = new Set(els.filter((e) => e.type === 1).map((e) => e.value ?? ""));
  if (args.size !== names.length || names.some((n) => !args.has(n))) {
    throw new Error(`ICU argument mismatch at ${where}: ${icu}`);
  }
}

export function uniqueName(base: string, used: Set<string>): string {
  let n = base;
  let i = 2;
  while (used.has(n)) {
    n = `${base}${i}`;
    i += 1;
  }
  used.add(n);
  return n;
}

export function screenWords(basename: string, parentDir: string): string {
  const raw = basename === "index" ? parentDir : basename;
  const spaced = raw
    .replace(/[-_]+/g, " ")
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1 $2")
    .toLowerCase()
    .trim();
  return spaced.charAt(0).toUpperCase() + spaced.slice(1);
}
