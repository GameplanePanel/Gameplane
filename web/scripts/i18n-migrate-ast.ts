// Babel AST helpers of the i18n-migrate codemod.
import { parse as parseScript, type ParserPlugin } from "@babel/parser";
import * as t from "@babel/types";

export type Edit = { start: number; end: number; text: string };
export type Skip = { line: number; kind: string; text: string };

export const ID_RE = /^[a-z][a-z0-9_]*(\.[a-z0-9_-]+)+$/;
// Calls whose result is side-effect free when the receiver and arguments are.
const PURE_CALL_MEMBERS = new Set(["length", "toString", "toLocaleString", "toFixed"]);
const PURE_ARITH = new Set(["+", "-", "*", "/"]);
const NAMED_ENTITIES: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: " ",
  copy: "©",
  hellip: "…",
  mdash: "—",
  ndash: "–",
  lsquo: "‘",
  rsquo: "’",
  ldquo: "“",
  rdquo: "”",
  middot: "·",
  times: "×",
  bull: "•",
  larr: "←",
  rarr: "→",
};

export type JsxChild = t.JSXElement["children"][number];
export type ComponentFunction = t.ArrowFunctionExpression | t.FunctionDeclaration | t.FunctionExpression | t.ObjectMethod | t.ClassMethod;

export interface Source {
  text: string;
  program: t.Program;
  parents: WeakMap<t.Node, t.Node>;
}

export function parseSource(file: string, text: string): Source {
  const plugins: ParserPlugin[] = ["typescript", "decorators", "decoratorAutoAccessors", "deferredImportEvaluation"];
  if (file.endsWith(".tsx")) plugins.push("jsx");
  const { program } = parseScript(text, {
    sourceType: "unambiguous",
    plugins,
    createParenthesizedExpressions: true,
    errorRecovery: true,
  });
  const parents = new WeakMap<t.Node, t.Node>();
  t.traverse(program, (node, ancestors) => {
    const parent = ancestors.at(-1)?.node;
    if (parent) parents.set(node, parent);
  });
  return { text, program, parents };
}

export function forEachChild(node: t.Node, visit: (child: t.Node) => void): void {
  for (const key of t.VISITOR_KEYS[node.type]) {
    const value: unknown = Reflect.get(node, key);
    if (Array.isArray(value)) {
      for (const child of value) if (t.isNode(child)) visit(child);
    } else if (t.isNode(value)) {
      visit(value);
    }
  }
}

export function sourceText(sf: Source, node: t.Node): string {
  return sf.text.slice(node.start!, node.end!);
}

export function literalText(node: t.Node | null | undefined): string | undefined {
  if (t.isStringLiteral(node)) return node.value;
  if (t.isTemplateLiteral(node) && node.expressions.length === 0) return node.quasis[0].value.cooked ?? undefined;
  return undefined;
}

export function decodeEntities(s: string): string {
  return s.replace(/&(#x[0-9a-fA-F]+|#[0-9]+|[A-Za-z][A-Za-z0-9]*);/g, (match, body: string) => {
    if (body.startsWith("#")) {
      const cp = body[1] === "x" || body[1] === "X" ? parseInt(body.slice(2), 16) : parseInt(body.slice(1), 10);
      return Number.isFinite(cp) && cp <= 0x10ffff ? String.fromCodePoint(cp) : match;
    }
    return NAMED_ENTITIES[body] ?? match;
  });
}

// Root identifier of a property chain (`format.bytes` -> `format`).
function isMember(node: t.Node): node is t.MemberExpression | t.OptionalMemberExpression {
  return t.isMemberExpression(node) || t.isOptionalMemberExpression(node);
}

export function isCall(node: t.Node): node is t.CallExpression | t.OptionalCallExpression {
  return t.isCallExpression(node) || t.isOptionalCallExpression(node);
}

export function memberName(node: t.Node): string | undefined {
  if (isMember(node) && !node.computed && t.isIdentifier(node.property)) return node.property.name;
  return undefined;
}

function rootIdentifier(node: t.Node): string | undefined {
  while (isMember(node) && !node.computed) node = node.object;
  return t.isIdentifier(node) ? node.name : undefined;
}

// String literals: "any" allows them (call arguments such as format options); "nonprose"
// allows only letter-free ones, so prose concatenated into an expression stays visible
// to translators instead of being hidden inside a placeholder value.
type StringMode = "any" | "nonprose";

// Side-effect-free expression that may stand inside a sentence as one placeholder:
// identifiers, property/element access, numbers, + - * / arithmetic and concatenation,
// parentheses, length/toString/toLocaleString/toFixed calls, and format.* / formatNumber calls.
export function isPureExpr(e: t.Node, strings: StringMode): boolean {
  if (t.isIdentifier(e) || t.isNumericLiteral(e)) return true;
  const literal = literalText(e);
  if (literal !== undefined) return strings === "any" || !/\p{L}/u.test(literal);
  if (t.isParenthesizedExpression(e) || t.isTSNonNullExpression(e)) return isPureExpr(e.expression, strings);
  if (isMember(e)) return isPureExpr(e.object, strings) && (!e.computed || isPureExpr(e.property, "any"));
  if (t.isBinaryExpression(e)) {
    return PURE_ARITH.has(e.operator) && isPureExpr(e.left, "nonprose") && isPureExpr(e.right, "nonprose");
  }
  if (isCall(e) && e.arguments.every((a) => isPureExpr(a, "any"))) {
    const callee = e.callee;
    if (isMember(callee) && !callee.computed) {
      return PURE_CALL_MEMBERS.has(memberName(callee) ?? "") ? isPureExpr(callee.object, strings) : rootIdentifier(callee) === "format";
    }
    return t.isIdentifier(callee, { name: "formatNumber" });
  }
  return false;
}

export function hasJsxExpression(node: t.Node): node is t.JSXExpressionContainer | t.JSXSpreadChild {
  return t.isJSXSpreadChild(node) || (t.isJSXExpressionContainer(node) && !t.isJSXEmptyExpression(node.expression));
}

function isComponentFunction(node: t.Node): node is ComponentFunction {
  return t.isArrowFunctionExpression(node) || t.isFunctionDeclaration(node) || t.isFunctionExpression(node)
    || t.isObjectMethod(node, { kind: "method" }) || t.isClassMethod(node, { kind: "method" });
}

// Name of a function: its own name, or the const it is assigned to (through forwardRef/memo).
function ownerName(fn: ComponentFunction, sf: Source): string | undefined {
  if ((t.isFunctionDeclaration(fn) || t.isFunctionExpression(fn)) && fn.id) return fn.id.name;
  if ((t.isObjectMethod(fn) || t.isClassMethod(fn)) && !fn.computed && t.isIdentifier(fn.key)) return fn.key.name;
  let parent = sf.parents.get(fn);
  while (parent && isCall(parent) && ["forwardRef", "memo"].includes(calleeName(parent.callee))) {
    parent = sf.parents.get(parent);
  }
  return t.isVariableDeclarator(parent) && t.isIdentifier(parent.id) ? parent.id.name : undefined;
}

// Anonymous callbacks inherit their enclosing component; named non-components and classes stop the search.
export function findComponent(node: t.Node, sf: Source): ComponentFunction | null {
  for (let cur = sf.parents.get(node); cur; cur = sf.parents.get(cur)) {
    if (t.isClass(cur)) return null;
    if (isComponentFunction(cur)) {
      const name = ownerName(cur, sf);
      if (name !== undefined) return /^[A-Z]|^use(?=[A-Z0-9_]|$)/.test(name) ? cur : null;
    }
  }
  return null;
}

function bindsIntl(node: t.Node): boolean {
  return Object.hasOwn(t.getBindingIdentifiers(node), "intl");
}

// Reuse a top-level useOptionalIntl() binding. Other local bindings named intl prevent insertion.
export function intlStatus(fn: ComponentFunction, sf: Source): "insert" | "reuse" | "taken" {
  if (fn.params.some(bindsIntl)) return "taken";
  let reusable = false;
  let taken = false;
  const visit = (node: t.Node): void => {
    if (t.isVariableDeclarator(node) && bindsIntl(node.id)) {
      const declaration = sf.parents.get(node);
      if (declaration && sf.parents.get(declaration) === fn.body && t.isIdentifier(node.id) &&
          node.init && sourceText(sf, node.init) === "useOptionalIntl()") reusable = true;
      else taken = true;
    }
    if (t.isFunctionDeclaration(node) && node.id?.name === "intl") taken = true;
    forEachChild(node, visit);
  };
  visit(fn.body);
  if (taken) return "taken";
  return reusable ? "reuse" : "insert";
}

export function calleeName(e: t.Node): string {
  return t.isIdentifier(e) ? e.name : memberName(e) ?? "";
}

export function snippet(s: string): string {
  return s.replace(/\s+/g, " ").trim().slice(0, 160);
}

export function isNewline(s: string): boolean {
  return /[\r\n]/.test(s);
}

// Edge whitespace of a migrated run goes back into the JSX text as plain spaces (JSX keeps
// same-line spaces); anything else falls back to a string expression.
export function rawEdge(s: string): string {
  if (s === "") return "";
  return /^[ \t]+$/.test(s) ? s : `{${JSON.stringify(s)}}`;
}
