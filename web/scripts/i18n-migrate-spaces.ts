// The i18n-migrate --join-spaces mode: joins lone {" "} children into the text.
import * as t from "@babel/types";
import {
  type JsxChild,
  literalText,
  type Source,
  sourceText,
  isNewline,
  forEachChild,
  type Skip,
  parseSource,
  snippet,
} from "./i18n-migrate-ast.ts";

function isSpaceChild(c: JsxChild): boolean {
  return t.isJSXExpressionContainer(c) && literalText(c.expression) === " ";
}

// Whitespace-only JSX text containing a newline is dropped by JSX, so it renders nothing.
function rendersChild(sf: Source, c: JsxChild): boolean {
  if (!t.isJSXText(c)) return true;
  const raw = sourceText(sf, c);
  return !(isNewline(raw) && /^\s*$/.test(raw));
}

type SpaceSite = { parent: t.JSXElement | t.JSXFragment; index: number };

function spaceSites(sf: Source): SpaceSite[] {
  const out: SpaceSite[] = [];
  const visit = (node: t.Node): void => {
    if (t.isJSXElement(node) || t.isJSXFragment(node)) {
      const parent = node;
      parent.children.forEach((c, index) => {
        if (isSpaceChild(c)) out.push({ parent, index });
      });
    }
    forEachChild(node, visit);
  };
  visit(sf.program);
  return out;
}

// A `{" "}` with no rendering sibling on either side (lone space child). Left alone and reported.
function isLoneSite(sf: Source, site: SpaceSite): boolean {
  return site.parent.children.every((c, j) => j === site.index || !rendersChild(sf, c));
}

// End of the content before a child: trailing whitespace that holds a newline is dropped.
function edgeStart(sf: Source, c: JsxChild): number {
  if (!t.isJSXText(c)) return c.end!;
  const trailing = /\s*$/.exec(sf.text.slice(c.start!, c.end!))?.[0] ?? "";
  return isNewline(trailing) ? c.end! - trailing.length : c.end!;
}

// Start of the content after a child: leading whitespace that holds a newline is dropped.
function edgeEnd(sf: Source, c: JsxChild): number {
  if (!t.isJSXText(c)) return c.start!;
  const leading = /^\s*/.exec(sf.text.slice(c.start!, c.end!))?.[0] ?? "";
  return isNewline(leading) ? c.start! + leading.length : c.start!;
}

// Range replaced by a single space: from the previous content (or the opening tag) to the
// next content (or the closing tag). It always contains the `{" "}` itself.
function joinRange(sf: Source, site: SpaceSite): { start: number; end: number } {
  const { parent, index } = site;
  const kids = parent.children;
  const start =
    index > 0
      ? edgeStart(sf, kids[index - 1])
      : t.isJSXElement(parent)
        ? parent.openingElement.end!
        : parent.openingFragment.end!;
  const end =
    index < kids.length - 1
      ? edgeEnd(sf, kids[index + 1])
      : t.isJSXElement(parent)
        ? parent.closingElement!.start!
        : parent.closingFragment.start!;
  return { start, end };
}

// Replaces every non-lone `{" "}` child with a plain same-line space. One edit per pass, then
// re-parse, because neighbouring sites share whitespace. Lone sites are reported with their line.
export function joinSpaces(source: string, displayPath: string): { text: string; lone: Skip[] } {
  let text = source;
  for (;;) {
    const sf = parseSource(displayPath, text);
    const site = spaceSites(sf).find((s) => !isLoneSite(sf, s));
    if (site === undefined) break;
    const { start, end } = joinRange(sf, site);
    text = `${text.slice(0, start)} ${text.slice(end)}`;
  }
  const sf = parseSource(displayPath, text);
  const lone = spaceSites(sf)
    .filter((s) => isLoneSite(sf, s))
    .map((s) => {
      const node = s.parent.children[s.index];
      const line = node.loc!.start.line;
      return { line, kind: "lone-space", text: snippet(sourceText(sf, node)) };
    });
  return { text, lone };
}
