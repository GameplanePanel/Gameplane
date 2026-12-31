// Parser for the release notes of modules (spec 059, contracts/changelog-file.md).
// It knows paragraphs, "-" and "1." lists, **bold**, `code`, fenced command
// blocks and [text](https://…) links. Everything else, HTML included, stays
// plain text exactly as typed.

export type NoteInline =
  | { kind: "text"; text: string }
  | { kind: "code"; text: string }
  | { kind: "bold"; content: NoteInline[] }
  | { kind: "link"; text: string; href: string };

export type NoteBlock =
  | { kind: "paragraph"; content: NoteInline[] }
  | { kind: "code"; text: string }
  | { kind: "list"; ordered: boolean; start: number; items: NoteBlock[][] };

const MAX_LIST_DEPTH = 4;
const FENCE = /^( {0,3})(`{3,})[^`]*$/;
const ITEM = /^( {0,3})(?:-|(\d{1,9})\.)( +)(?=\S)/;
// None of the alternatives can run past its own opening mark, so an unclosed
// one never makes the search slow.
const INLINE = /`([^`\n]+)`|\*\*([^*\n]+)\*\*|\[([^[\]\n]+)\]\((https:\/\/[^\s()<>"]+)\)/g;

export function parseNotes(notes: string): NoteBlock[] {
  return parseLines(notes.replace(/\r\n?/g, "\n").split("\n"), 0);
}

function parseLines(lines: string[], depth: number): NoteBlock[] {
  const blocks: NoteBlock[] = [];
  let paragraph: string[] = [];
  const flush = () => {
    if (paragraph.length) blocks.push({ kind: "paragraph", content: parseInline(paragraph.join("\n")) });
    paragraph = [];
  };
  // Once one fence is not closed, no later one of that length is either.
  let unclosed = Infinity;
  for (let i = 0; i < lines.length;) {
    const line = lines[i];
    if (!line.trim()) {
      flush();
      i++;
      continue;
    }
    const fence = FENCE.exec(line);
    if (fence && fence[2].length < unclosed) {
      const end = closingFence(lines, i + 1, fence[2].length);
      if (end >= 0) {
        flush();
        blocks.push({ kind: "code", text: lines.slice(i + 1, end).map((l) => dedent(l, fence[1].length)).join("\n") });
        i = end + 1;
        continue;
      }
      unclosed = fence[2].length;
    }
    if (depth < MAX_LIST_DEPTH && ITEM.test(line)) {
      flush();
      const list = parseList(lines, i, depth);
      blocks.push(list.block);
      i = list.next;
      continue;
    }
    paragraph.push(line.trim());
    i++;
  }
  flush();
  return blocks;
}

function closingFence(lines: string[], from: number, length: number): number {
  for (let i = from; i < lines.length; i++) {
    const text = lines[i].trim();
    if (text.length >= length && /^`+$/.test(text)) return i;
  }
  return -1;
}

function dedent(line: string, width: number): string {
  let cut = 0;
  while (cut < width && line[cut] === " ") cut++;
  return line.slice(cut);
}

function parseList(lines: string[], from: number, depth: number): { block: NoteBlock; next: number } {
  const first = ITEM.exec(lines[from]);
  const ordered = first?.[2] !== undefined;
  const items: NoteBlock[][] = [];
  let i = from;
  while (i < lines.length) {
    const mark = ITEM.exec(lines[i]);
    if (!mark || (mark[2] !== undefined) !== ordered) break;
    const width = mark[0].length;
    const own = [lines[i].slice(width)];
    i++;
    // Lines indented to the text of the item belong to it, blank ones between too.
    while (i < lines.length) {
      if (lines[i].trim()) {
        if (lines[i].slice(0, width).trim()) break;
        own.push(lines[i].slice(width));
        i++;
        continue;
      }
      let next = i;
      while (next < lines.length && !lines[next].trim()) next++;
      if (next === lines.length || lines[next].slice(0, width).trim()) {
        // Blank lines may also stand between two items of the same list.
        if (next < lines.length && ITEM.test(lines[next])) i = next;
        break;
      }
      while (i < next) {
        own.push("");
        i++;
      }
    }
    items.push(parseLines(own, depth + 1));
  }
  return { block: { kind: "list", ordered, start: Number(first?.[2] ?? 1), items }, next: i };
}

function parseInline(text: string): NoteInline[] {
  const out: NoteInline[] = [];
  let last = 0;
  for (const match of text.matchAll(INLINE)) {
    const [whole, code, bold, label, address] = match;
    const href = address === undefined ? undefined : safeAddress(address);
    // A picture is not a link, so it stays as typed too.
    if (address !== undefined && (!href || text[match.index - 1] === "!")) continue;
    if (match.index > last) out.push({ kind: "text", text: text.slice(last, match.index) });
    if (code !== undefined) out.push({ kind: "code", text: code });
    else if (bold !== undefined) out.push({ kind: "bold", content: parseInline(bold) });
    else if (href) out.push({ kind: "link", text: label, href });
    last = match.index + whole.length;
  }
  if (last < text.length) out.push({ kind: "text", text: text.slice(last) });
  return out;
}

/** Normalises an https address, or refuses it. Names in it could pose as the host. */
export function safeAddress(raw: string): string | undefined {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return undefined;
  }
  return url.protocol === "https:" && !url.username && !url.password ? url.href : undefined;
}
