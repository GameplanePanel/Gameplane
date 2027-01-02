// The i18n-migrate transform: wraps literal JSX text in one file.
import fs from "node:fs";
import path from "node:path";
import * as t from "@babel/types";
import {
  type Skip,
  type Source,
  type Edit,
  type ComponentFunction,
  type JsxChild,
  hasJsxExpression,
  isPureExpr,
  sourceText,
  ID_RE,
  snippet,
  intlStatus,
  rawEdge,
  decodeEntities,
  literalText,
  findComponent,
  isCall,
  calleeName,
  forEachChild,
  parseSource,
} from "./i18n-migrate-ast.ts";
import {
  assertIcu,
  slugify,
  type Seg,
  jsxWhitespace,
  uniqueName,
  placeholderName,
  mergeLiterals,
  icuEscape,
  snake,
  screenWords,
} from "./i18n-migrate-text.ts";
import { joinSpaces } from "./i18n-migrate-spaces.ts";

export type FileReport = { path: string; migrated: number; skipped: Skip[] };
const HOOK_IMPORT = `import { useOptionalIntl } from "@/lib/i18n/format";`;
const MIGRATE_ANY_PROPS = new Set(["aria-label", "title", "placeholder", "alt"]);
const MIGRATE_COMPONENT_PROPS = new Set([
  "label",
  "hint",
  "subtitle",
  "description",
  "emptyText",
  "confirmLabel",
  "cancelLabel",
  "message",
  "emptyMessage",
  "tooltip",
  "helperText",
  "errorMessage",
  "heading",
  "caption",
]);
// JSX attributes whose string values are never user-visible copy.
const IGNORED_ATTRS = new Set([
  "className",
  "class",
  "style",
  "id",
  "key",
  "role",
  "type",
  "href",
  "to",
  "variant",
  "size",
  "color",
  "placement",
  "name",
  "value",
]);
const CLASS_HELPERS = new Set(["cn", "clsx", "twMerge"]);
const CLASS_TOKEN_RE = /^[a-z0-9:\/\[\]().%#_!-]+$/;

interface FileCtx {
  sf: Source;
  text: string;
  displayPath: string;
  pathPart: string;
  screen: string;
  edits: Edit[];
  skipped: Skip[];
  migrated: number;
  hooks: Map<ComponentFunction, boolean>;
  takenIds: Set<string>;
  idByMessage: Map<string, string>;
  descByMessage: Map<string, string>;
  replaced: Array<[number, number]>;
}

function isRunPiece(child: JsxChild): boolean {
  return t.isJSXText(child) || (hasJsxExpression(child) && isPureExpr(child.expression, "any"));
}

function isSplitter(child: JsxChild): boolean {
  return t.isJSXElement(child) || t.isJSXFragment(child) || hasJsxExpression(child);
}

function isIgnoredAttr(name: string): boolean {
  return IGNORED_ATTRS.has(name) || name.startsWith("data-");
}

// Every whitespace-separated token is a lowercase utility-class-like token.
function isClassLikeText(text: string): boolean {
  const toks = text.split(/\s+/).filter((t) => t.length > 0);
  return toks.length > 0 && toks.every((t) => CLASS_TOKEN_RE.test(t) && !/\p{Lu}/u.test(t));
}

function tagOf(ctx: FileCtx, container: t.JSXElement | t.JSXFragment): string {
  return t.isJSXElement(container) ? sourceText(ctx.sf, container.openingElement.name) : "Fragment";
}

function allocateId(ctx: FileCtx, icu: string, slug: string): string {
  const known = ctx.idByMessage.get(icu);
  if (known !== undefined) return known;
  const base = `web.${ctx.pathPart}.${slug}`;
  let id = base;
  let n = 2;
  while (ctx.takenIds.has(id)) {
    id = `${base}_${n}`;
    n += 1;
  }
  if (!ID_RE.test(id)) throw new Error(`generated id fails ${ID_RE}: ${id}`);
  ctx.takenIds.add(id);
  ctx.idByMessage.set(icu, id);
  return id;
}

// Emits one `intl.formatMessage` replacement for a site inside `target`.
// Returns false when the site had to be skipped (already reported).
function emitSite(
  ctx: FileCtx,
  site: { start: number; end: number; line: number; text: string },
  target: ComponentFunction | null,
  icu: string,
  plain: string,
  names: string[],
  description: string,
  slugSource: string,
  values: Map<string, string>,
  lead: string,
  trail: string,
  wrap: boolean,
): void {
  if (target === null) {
    ctx.skipped.push({ line: site.line, kind: "no-component", text: snippet(site.text) });
    return;
  }
  const status = intlStatus(target, ctx.sf);
  if (status === "taken") {
    ctx.skipped.push({ line: site.line, kind: "intl-name-taken", text: snippet(site.text) });
    return;
  }
  assertIcu(icu, plain, names, `${ctx.displayPath}:${site.line}`);
  const id = allocateId(ctx, icu, slugify(slugSource));
  if (!ctx.descByMessage.has(icu)) ctx.descByMessage.set(icu, description);
  const desc = ctx.descByMessage.get(icu) ?? description;
  if (status === "insert") ctx.hooks.set(target, true);
  else if (!ctx.hooks.has(target)) ctx.hooks.set(target, false);

  const valuesPart =
    values.size > 0 ? `, { ${[...values].map(([n, e]) => `${n}: ${e}`).join(", ")} }` : "";
  const call = `{intl.formatMessage({ id: ${JSON.stringify(id)}, defaultMessage: ${JSON.stringify(icu)}, description: ${JSON.stringify(desc)} }${valuesPart})}`;
  // Edge whitespace stays outside the message as plain JSX text (never `{" "}`).
  const text = wrap ? `${rawEdge(lead)}${call}${rawEdge(trail)}` : call;
  ctx.edits.push({ start: site.start, end: site.end, text });
  ctx.replaced.push([site.start, site.end]);
  ctx.migrated += 1;
}

function handleRun(ctx: FileCtx, run: JsxChild[], container: t.JSXElement | t.JSXFragment, adjacentElement: boolean): void {
  const segs: Seg[] = [];
  const byExpr = new Map<string, string>();
  const usedNames = new Set<string>();
  for (const c of run) {
    if (t.isJSXText(c)) {
      segs.push({ kind: "lit", text: decodeEntities(jsxWhitespace(sourceText(ctx.sf, c))) });
    } else if (hasJsxExpression(c)) {
      const e = c.expression;
      const literal = literalText(e);
      if (literal !== undefined) {
        segs.push({ kind: "lit", text: literal });
      } else {
        const expr = sourceText(ctx.sf, e);
        let name = byExpr.get(expr);
        if (name === undefined) {
          name = uniqueName(placeholderName(e), usedNames);
          byExpr.set(expr, name);
        }
        segs.push({ kind: "ph", expr, name });
      }
    }
  }
  if (!segs.some((s) => s.kind === "lit" && /\p{L}/u.test(s.text))) return;

  const first = run[0];
  const last = run[run.length - 1];
  const siteStart = first.start!;
  const siteEnd = last.end!;
  const line = first.loc!.start.line;
  const rawText = ctx.text.slice(siteStart, siteEnd);

  if (segs.some((s) => s.kind === "lit" && s.text.includes("<"))) {
    ctx.skipped.push({ line, kind: "angle-bracket", text: snippet(rawText) });
    return;
  }

  const merged = mergeLiterals(segs);
  let lead = "";
  let trail = "";
  const head = merged[0];
  if (head.kind === "lit") {
    const m = /^\s+/.exec(head.text);
    lead = m ? m[0] : "";
    head.text = head.text.slice(lead.length);
  }
  const tail = merged[merged.length - 1];
  if (tail.kind === "lit") {
    const m = /\s+$/.exec(tail.text);
    trail = m ? m[0] : "";
    tail.text = tail.text.slice(0, tail.text.length - trail.length);
  }
  const core = merged.filter((s) => s.kind === "ph" || s.text.length > 0);
  // Slug source: literal text with each placeholder replaced by its name ("Delete {username}?" -> delete_username).
  const slugSource = core.map((s) => (s.kind === "lit" ? s.text : s.name)).join("");

  let icu = "";
  let plain = "";
  core.forEach((s, i) => {
    if (s.kind === "lit") {
      const nxt = core[i + 1];
      icu += icuEscape(s.text, nxt && nxt.kind === "ph" ? "{" : "");
      plain += s.text;
    } else {
      icu += `{${s.name}}`;
    }
  });

  const names: string[] = [];
  const values = new Map<string, string>();
  for (const s of core) {
    if (s.kind === "ph" && !values.has(s.name)) {
      values.set(s.name, s.expr);
      names.push(s.name);
    }
  }
  const kind = names.length > 0 ? `sentence with ${names.join(", ")} in ${tagOf(ctx, container)}` : `text in ${tagOf(ctx, container)}`;
  const description = `${ctx.screen}: ${kind}`;

  const target = findComponent(container, ctx.sf);
  const before = ctx.migrated;
  emitSite(
    ctx,
    { start: siteStart, end: siteEnd, line, text: rawText },
    target,
    icu,
    plain,
    names,
    description,
    slugSource,
    values,
    lead,
    trail,
    true,
  );
  if (adjacentElement && ctx.migrated > before) {
    ctx.skipped.push({ line, kind: "rich-text", text: snippet(rawText) });
  }
}

function processChildren(ctx: FileCtx, container: t.JSXElement | t.JSXFragment, children: readonly JsxChild[]): void {
  let i = 0;
  while (i < children.length) {
    if (!isRunPiece(children[i])) {
      i += 1;
      continue;
    }
    let j = i;
    while (j < children.length && isRunPiece(children[j])) j += 1;
    const run = children.slice(i, j);
    const adjacent = (i > 0 && isSplitter(children[i - 1])) || (j < children.length && isSplitter(children[j]));
    handleRun(ctx, run, container, adjacent);
    i = j;
  }
}

function handleAttr(ctx: FileCtx, attr: t.JSXAttribute): void {
  const init = attr.value;
  if (!init || !t.isStringLiteral(init)) return;
  const name = sourceText(ctx.sf, attr.name);
  const opening = ctx.sf.parents.get(attr);
  if (!t.isJSXOpeningElement(opening)) return;
  const tag = sourceText(ctx.sf, opening.name);
  const rawValue = sourceText(ctx.sf, init);
  const value = decodeEntities(rawValue.slice(1, -1));
  const migrate = MIGRATE_ANY_PROPS.has(name) || (MIGRATE_COMPONENT_PROPS.has(name) && /^[A-Z]/.test(tag));
  if (!migrate) {
    if (isIgnoredAttr(name)) return;
    if ((value.includes(" ") || /^\p{Lu}/u.test(value)) && !isClassLikeText(value)) {
      ctx.skipped.push({ line: init.loc!.start.line, kind: "prop-review", text: snippet(`${name}="${rawValue.slice(1, -1)}"`) });
    }
    return;
  }
  if (!/\p{L}/u.test(value)) return;
  const line = init.loc!.start.line;
  const raw = `${name}=${rawValue}`;
  if (value.includes("<")) {
    ctx.skipped.push({ line, kind: "angle-bracket", text: snippet(raw) });
    return;
  }
  const icu = icuEscape(value, "");
  const description = `${ctx.screen}: ${name} of ${tag}`;
  emitSite(
    ctx,
    { start: init.start!, end: init.end!, line, text: raw },
    findComponent(attr, ctx.sf),
    icu,
    value,
    [],
    description,
    value,
    new Map<string, string>(),
    "",
    "",
    false,
  );
}

// Reports strings inside JSX expression containers that the codemod does not change.
function scanExpressionStrings(ctx: FileCtx, node: t.Node): void {
  if (t.isStringLiteral(node) || t.isTemplateLiteral(node)) {
    const parent = ctx.sf.parents.get(node);
    if (t.isJSXAttribute(parent)) return;
    const text = t.isTemplateLiteral(node)
      ? node.quasis.map((q) => q.value.cooked ?? q.value.raw).join("")
      : node.value;
    if (!/\p{L}/u.test(text) || !text.includes(" ")) return;
    if (isClassLikeText(text)) return;
    const start = node.start!;
    if (ctx.replaced.some(([s, e]) => start >= s && start < e)) return;
    let inExpr = false;
    let cur: t.Node | undefined = ctx.sf.parents.get(node);
    while (cur) {
      if (t.isJSXAttribute(cur) && isIgnoredAttr(sourceText(ctx.sf, cur.name))) return;
      if (hasJsxExpression(cur)) inExpr = true;
      if (isCall(cur)) {
        if (/formatMessage$/.test(sourceText(ctx.sf, cur.callee))) return;
        if (CLASS_HELPERS.has(calleeName(cur.callee))) return;
      }
      cur = ctx.sf.parents.get(cur);
    }
    if (inExpr) ctx.skipped.push({ line: node.loc!.start.line, kind: "string-in-expression", text: snippet(text) });
    return;
  }
  forEachChild(node, (child) => scanExpressionStrings(ctx, child));
}

function collectExistingIds(ctx: FileCtx, node: t.Node): void {
  if (t.isObjectProperty(node) && !node.computed && t.isIdentifier(node.key, { name: "id" }) && t.isStringLiteral(node.value)) {
    ctx.takenIds.add(node.value.value);
  }
  forEachChild(node, (child) => collectExistingIds(ctx, child));
}

function visitJsx(ctx: FileCtx, node: t.Node): void {
  if (t.isJSXElement(node) || t.isJSXFragment(node)) {
    processChildren(ctx, node, node.children);
  } else if (t.isJSXAttribute(node)) {
    handleAttr(ctx, node);
  }
  forEachChild(node, (child) => visitJsx(ctx, child));
}

function indentOf(ctx: FileCtx, node: t.Node): string {
  const line = node.loc!.start.line - 1;
  const lineText = ctx.text.split("\n")[line] ?? "";
  const m = /^[ \t]*/.exec(lineText);
  return m ? m[0] : "";
}

function applyEdits(text: string, edits: Edit[]): string {
  const sorted = [...edits].sort((a, b) => b.start - a.start || b.end - a.end);
  let out = text;
  let floor = Number.POSITIVE_INFINITY;
  for (const e of sorted) {
    if (e.end > floor) throw new Error(`overlapping edits at offset ${e.start}`);
    out = out.slice(0, e.start) + e.text + out.slice(e.end);
    floor = e.start;
  }
  return out;
}

export function migrateFile(file: string, root: string, migrate: boolean): MigrateResult {
  const source = fs.readFileSync(file, "utf8");
  const displayPath = path.relative(root, file).split(path.sep).join("/");
  const joined = joinSpaces(source, displayPath);
  const text = joined.text;
  if (!migrate) {
    return { source, input: text, output: text, edits: [], report: { path: displayPath, migrated: 0, skipped: joined.lone } };
  }
  const srcDir = path.join(root, "src");
  const relFromSrc = path.relative(srcDir, file).split(path.sep).join("/");
  const base = path.basename(file).replace(/\.(tsx?)$/, "");
  const parentDir = path.basename(path.dirname(file));
  const sf = parseSource(file, text);
  const pathPart = relFromSrc
    .replace(/\.(tsx?)$/, "")
    .split("/")
    .map((seg) => snake(seg))
    .join(".");
  const ctx: FileCtx = {
    sf,
    text,
    displayPath: path.relative(root, file).split(path.sep).join("/"),
    pathPart,
    screen: screenWords(base, parentDir),
    edits: [],
    skipped: [],
    migrated: 0,
    hooks: new Map<ComponentFunction, boolean>(),
    takenIds: new Set<string>(),
    idByMessage: new Map<string, string>(),
    descByMessage: new Map<string, string>(),
    replaced: [],
  };

  ctx.skipped.push(...joined.lone);
  collectExistingIds(ctx, sf.program);
  visitJsx(ctx, sf.program);
  scanExpressionStrings(ctx, sf.program);

  let inserted = 0;
  for (const [fn, needsInsert] of ctx.hooks) {
    if (!needsInsert) continue;
    inserted += 1;
    const { body } = fn;
    if (t.isBlockStatement(body)) {
      const at = body.start! + 1;
      ctx.edits.push({ start: at, end: at, text: `\n${indentOf(ctx, fn)}  const intl = useOptionalIntl();` });
    } else {
      const at = body.start!;
      const ind = indentOf(ctx, fn);
      ctx.edits.push({ start: at, end: at, text: `{\n${ind}  const intl = useOptionalIntl();\n${ind}  return ` });
      ctx.edits.push({ start: body.end!, end: body.end!, text: `;\n${ind}}` });
    }
  }
  if (inserted > 0 && !sf.program.body.some((st) => sourceText(sf, st).includes("useOptionalIntl"))) {
    const imports = sf.program.body.filter((st) => t.isImportDeclaration(st));
    const lastImport = imports[imports.length - 1];
    if (lastImport) {
      ctx.edits.push({ start: lastImport.end!, end: lastImport.end!, text: `\n${HOOK_IMPORT}` });
    } else {
      ctx.edits.push({ start: 0, end: 0, text: `${HOOK_IMPORT}\n` });
    }
  }

  const output = applyEdits(text, ctx.edits);
  ctx.skipped.sort((a, b) => a.line - b.line);
  return {
    source,
    input: text,
    output,
    edits: ctx.edits,
    report: { path: ctx.displayPath, migrated: ctx.migrated, skipped: ctx.skipped },
  };
}

export type MigrateResult = { source: string; input: string; output: string; report: FileReport; edits: Edit[] };
