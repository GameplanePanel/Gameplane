import { useMemo, useState, type ReactNode } from "react";
import { Button } from "@heroui/react";
import { defineMessages } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { parseNotes, type NoteBlock, type NoteInline } from "@/lib/releaseNotes";

const M = defineMessages({
  copy: { id: "web.components.ui.release_notes.copy", defaultMessage: "Copy", description: "Release notes: button beside a command block that copies the command; keep it short" },
  copied: { id: "web.components.ui.release_notes.copied", defaultMessage: "Copied", description: "Release notes: the copy button for a moment after the command was copied; keep it short" },
  copyFailed: { id: "web.components.ui.release_notes.copy_failed", defaultMessage: "Could not copy. Select the text instead.", description: "Release notes: shown under a command block when the browser refuses to copy it" },
  newTab: { id: "web.components.ui.release_notes.new_tab", defaultMessage: "(opens another website in a new tab)", description: "Release notes: read by screen readers after a link that leaves the dashboard; not visible on screen" },
  external: { id: "web.components.ui.release_notes.external_mark", defaultMessage: "↗", description: "Release notes: arrow after a link that leaves the dashboard" },
});

/**
 * Shows the release note of a module author. The text is untrusted: it only
 * becomes React elements, never HTML, and nothing in it is loaded.
 */
export function ReleaseNotes({ notes, firstBlockOnly = false }: { notes: string; firstBlockOnly?: boolean }) {
  const blocks = useMemo(() => parseNotes(notes), [notes]);
  return <Blocks blocks={firstBlockOnly ? blocks.slice(0, 1) : blocks} />;
}

function Blocks({ blocks }: { blocks: NoteBlock[] }) {
  return (
    <div className="min-w-0 space-y-2 text-sm text-foreground wrap-anywhere">
      {blocks.map((block, i) => <Block key={i} block={block} />)}
    </div>
  );
}

function Block({ block }: { block: NoteBlock }) {
  switch (block.kind) {
    case "code":
      return <CommandBlock command={block.text} />;
    case "list": {
      const items = block.items.map((item, i) => <li key={i}><Blocks blocks={item} /></li>);
      return block.ordered
        ? <ol start={block.start} className="list-decimal space-y-1 ps-5">{items}</ol>
        : <ul className="list-disc space-y-1 ps-5">{items}</ul>;
    }
    default:
      return <p className="whitespace-pre-line">{inline(block.content)}</p>;
  }
}

function inline(content: NoteInline[]): ReactNode[] {
  return content.map((part, i) => {
    switch (part.kind) {
      case "code":
        return <code key={i} className="rounded bg-surface-secondary px-1 font-mono text-xs">{part.text}</code>;
      case "bold":
        return <strong key={i} className="font-semibold">{inline(part.content)}</strong>;
      case "link":
        return <ExternalNoteLink key={i} href={part.href} text={part.text} />;
      default:
        return part.text;
    }
  });
}

/**
 * A link that leaves the dashboard. The address is always visible, and kept
 * apart from the author's text so that this text cannot reorder it.
 */
export function ExternalNoteLink({ href, text }: { href: string; text?: string }) {
  const intl = useOptionalIntl();
  const address = <bdi key="address">{href.replace(/^https:\/\//, "").replace(/\/$/, "")}</bdi>;
  return (
    <a href={href} target="_blank" rel="noopener noreferrer nofollow" className="text-link wrap-anywhere hover:underline">
      {text === undefined || text === href ? address : intl.formatMessage({ id: "web.components.ui.release_notes.link", defaultMessage: "{text}: {address}", description: "Release notes: a link in a note; {text} is the author's link text, {address} is where it leads, without https" }, { text: <bdi key="text">{text}</bdi>, address })}
      <span aria-hidden="true"> {intl.formatMessage(M.external)}</span>
      <span className="sr-only"> {intl.formatMessage(M.newTab)}</span>
    </a>
  );
}

function CommandBlock({ command }: { command: string }) {
  const intl = useOptionalIntl();
  const [result, setResult] = useState<"copied" | "failed">();
  // The clipboard is missing outside a secure context and can refuse a write.
  async function copy() {
    try {
      await navigator.clipboard.writeText(command);
      setResult("copied");
    } catch {
      setResult("failed");
    }
  }
  return (
    <div>
      <div className="flex flex-col items-start gap-1 rounded-lg bg-background px-3 py-2 sm:flex-row sm:items-center sm:gap-3">
        <pre className="min-w-0 flex-1 font-mono text-xs whitespace-pre-wrap wrap-anywhere"><code>{command}</code></pre>
        <Button variant="ghost" size="sm" className="shrink-0" onPress={() => void copy()}>
          {intl.formatMessage(result === "copied" ? M.copied : M.copy)}
        </Button>
      </div>
      <p role="status" className={result === "failed" ? "pt-1 text-xs text-danger" : "sr-only"}>
        {result && intl.formatMessage(result === "failed" ? M.copyFailed : M.copied)}
      </p>
    </div>
  );
}
