// The i18n-migrate --check mode: reports text the lint rules would flag.
import fs from "node:fs";
import path from "node:path";
import * as t from "@babel/types";
import { parse } from "@formatjs/icu-messageformat-parser";
import {
  parseSource,
  literalText,
  ID_RE,
  snippet,
  memberName,
  decodeEntities,
  sourceText,
  hasJsxExpression,
  isCall,
  forEachChild,
} from "./i18n-migrate-ast.ts";

export type Finding = { file: string; line: number; col: number; rule: string; message: string };
type IcuEl = { type: number; value?: string; options?: Record<string, { value: IcuEl[] }>; children?: IcuEl[] };

// Props checked by formatjs/no-literal-string-in-jsx (config include plus the plugin defaults).
const CHECK_PROPS = new Set(["aria-label", "aria-description", "aria-details", "aria-errormessage", "title", "placeholder", "alt"]);
const LITERAL_OPERATORS = new Set(["+", "&&", "||", "??"]);

// Argument names of an ICU message: simple/number/date/time args, select and plural args
// (with their option bodies) and rich-text tags. `#` is not an argument.
function icuArgNames(els: IcuEl[], out: Set<string> = new Set<string>()): Set<string> {
  for (const el of els) {
    if (el.type >= 1 && el.type <= 6) out.add(el.value ?? "");
    if (el.type === 5 || el.type === 6) {
      for (const opt of Object.values(el.options ?? {})) icuArgNames(opt.value, out);
    }
    if (el.type === 8) {
      out.add(el.value ?? "");
      icuArgNames(el.children ?? [], out);
    }
  }
  return out;
}

// Read-only reproduction of the formatjs lint rules that web/eslint.config.js enables.
export function checkFile(file: string, root: string): Finding[] {
  const sf = parseSource(file, fs.readFileSync(file, "utf8"));
  const displayPath = path.relative(root, file).split(path.sep).join("/");
  const findings: Finding[] = [];
  const report = (node: t.Node, rule: string, message: string): void => {
    const at = node.loc!.start;
    findings.push({ file: displayPath, line: at.line, col: at.column + 1, rule: `formatjs/${rule}`, message });
  };
  const literalRule = "no-literal-string-in-jsx";
  const literalMsg = "string literal in JSX; format it with intl.formatMessage";

  const checkJsxExpr = (e: t.Node): void => {
    if (t.isParenthesizedExpression(e)) {
      checkJsxExpr(e.expression);
    } else if (t.isStringLiteral(e) || t.isTemplateLiteral(e)) {
      if (literalText(e) !== "") report(e, literalRule, literalMsg);
    } else if (t.isConditionalExpression(e)) {
      checkJsxExpr(e.consequent);
      checkJsxExpr(e.alternate);
    } else if ((t.isBinaryExpression(e) || t.isLogicalExpression(e)) && LITERAL_OPERATORS.has(e.operator)) {
      checkJsxExpr(e.left);
      checkJsxExpr(e.right);
    }
  };

  const checkDescriptor = (obj: t.ObjectExpression, values: t.Node | undefined, isFormat: boolean): void => {
    const props = new Map<string, t.Node>();
    for (const p of obj.properties) {
      if (!t.isObjectProperty(p) || p.computed) continue;
      if (t.isIdentifier(p.key)) props.set(p.key.name, p.value);
      else if (t.isStringLiteral(p.key)) props.set(p.key.value, p.value);
    }
    const id = props.get("id");
    // A computed id (a variable, e.g. a server catalog key) cannot be checked statically.
    if (id === undefined) {
      report(obj, "enforce-id", "descriptor has no id");
    } else if (t.isStringLiteral(id) && !ID_RE.test(id.value)) {
      report(id, "enforce-id", `id must match ${ID_RE.source}`);
    }
    const desc = props.get("description");
    if (desc === undefined || !t.isStringLiteral(desc) || desc.value === "") {
      report(desc ?? obj, "enforce-description", "description must be a non-empty string literal");
    }
    const msg = props.get("defaultMessage");
    const message = literalText(msg);
    if (!msg || message === undefined) return;
    let els: IcuEl[];
    try {
      els = parse(message) as unknown as IcuEl[];
    } catch (err) {
      report(msg, "enforce-placeholders", `ICU parse error: ${snippet(String(err))}`);
      return;
    }
    // defineMessages descriptors get their values at a later formatMessage call, so only the
    // formatMessage call site can be checked against its values object.
    if (!isFormat) return;
    const names = icuArgNames(els);
    if (values === undefined) {
      if (names.size > 0) report(obj, "enforce-placeholders", `no values for placeholder(s) ${[...names].join(", ")}`);
      return;
    }
    if (!t.isObjectExpression(values)) return;
    const keys = new Set<string>();
    for (const p of values.properties) {
      if (t.isSpreadElement(p)) return;
      if (!p.computed && t.isIdentifier(p.key)) keys.add(p.key.name);
      if (!p.computed && t.isStringLiteral(p.key)) keys.add(p.key.value);
    }
    const missing = [...names].filter((n) => !keys.has(n));
    const extra = [...keys].filter((k) => !names.has(k));
    if (missing.length > 0) report(values, "enforce-placeholders", `missing value for placeholder(s) ${missing.join(", ")}`);
    if (extra.length > 0) report(values, "enforce-placeholders", `value(s) not used in defaultMessage: ${extra.join(", ")}`);
  };

  const checkCall = (call: t.CallExpression | t.OptionalCallExpression): void => {
    const callee = call.callee;
    const first = call.arguments[0];
    if (memberName(callee) === "formatMessage") {
      if (first && t.isObjectExpression(first)) checkDescriptor(first, call.arguments[1], true);
    } else if (t.isIdentifier(callee) && callee.name === "defineMessages") {
      if (first && t.isObjectExpression(first)) {
        for (const p of first.properties) {
          if (t.isObjectProperty(p) && t.isObjectExpression(p.value)) {
            checkDescriptor(p.value, undefined, false);
          }
        }
      }
    } else if (t.isIdentifier(callee) && callee.name === "defineMessage") {
      if (first && t.isObjectExpression(first)) checkDescriptor(first, undefined, false);
    }
  };

  const visit = (node: t.Node): void => {
    if (t.isJSXElement(node) || t.isJSXFragment(node)) {
      for (const c of node.children) {
        if (t.isJSXText(c)) {
          if (/\S/.test(decodeEntities(sourceText(sf, c)))) report(c, literalRule, literalMsg);
        } else if (hasJsxExpression(c)) {
          checkJsxExpr(c.expression);
        }
      }
    } else if (t.isJSXAttribute(node)) {
      const init = node.value;
      if (init !== undefined && CHECK_PROPS.has(sourceText(sf, node.name))) {
        if (t.isStringLiteral(init)) {
          if (init.value !== "") report(init, literalRule, literalMsg);
        } else if (t.isJSXExpressionContainer(init) && init.expression) {
          checkJsxExpr(init.expression);
        }
      }
    } else if (isCall(node)) {
      checkCall(node);
    }
    forEachChild(node, visit);
  };
  visit(sf.program);
  return findings;
}
