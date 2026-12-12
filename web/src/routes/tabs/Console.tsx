import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import { useQuery } from "@tanstack/react-query";
import "@xterm/xterm/css/xterm.css";

import { LoadingCard } from "@/components/ui/LoadingCard";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { useResourceTarget, useResourceClient, resourceKey, useResourceAccess, resourceCan } from "@/lib/resourceTarget";
import { createRequestClient } from "@/lib/api";
import { resolveConsoleMode } from "@/lib/capabilities";
import { getServerTemplate } from "@/lib/serverTemplate";

import { ConsoleShell } from "./ConsoleShell";
import { useConsoleTerminal, type ConsoleProtocol } from "./useConsoleTerminal";
import { useOptionalIntl } from "@/lib/i18n/format";

export function ConsoleTab({ name, ns }: { name: string; ns?: string }) {
  const intl = useOptionalIntl();
  const target = useResourceTarget({ name, namespace: ns });
  const client = useResourceClient(target);
  const access = useResourceAccess();
  const { data: gs } = useQuery({
    queryKey: resourceKey(target, "server"),
    queryFn: ({ signal }) => client.withSignal(signal).Servers.get(name, ns),
  });
  const templateName = gs?.spec.templateRef.name;
  const { data: tmpl } = useQuery({
    queryKey: resourceKey(target, "template", templateName, access?.availableActions),
    queryFn: ({ signal }) => access?.availableActions !== undefined
      ? client.withSignal(signal).Servers.effectiveTemplate(name, ns)
      : getServerTemplate(client.withSignal(signal), name, ns, templateName!),
    enabled: !!templateName,
  });
  const mode = resolveConsoleMode(tmpl);
  const channel = mode === "pty" ? "/ws/servers/{name}/console-pty" : "/ws/servers/{name}/console";
  const allows = useServerActionDecisions(target, {
    ...(tmpl && mode !== "none" ? {terminal: {action: "console.send", operation: {transport: "WebSocket" as const, name: channel}}} : {}),
    live: {action: "logs.live", operation: {transport: "WebSocket", name: "/ws/servers/{name}/logs/pod"}},
    history: httpAction("logs.history", "GET /servers/{name}/logs/pod/history"),
    download: httpAction("logs.download", "GET /servers/{name}/logs/download"),
  });
  const terminal = !!tmpl && mode !== "none" && allows("terminal", access?.canConsole ?? true);
  const live = allows("live", resourceCan(access?.permissions ?? [], "servers:read"));
  const history = allows("history", !access || resourceCan(access.permissions ?? [], "servers:read"));
  const download = allows("download", !access || resourceCan(access.permissions ?? [], "servers:read"));

  if (!gs || (!tmpl && !live && (!history || access?.availableActions === undefined))) {
    return (
      <div className="p-4">
        <LoadingCard message={intl.formatMessage({ id: "web.routes.tabs.console.loading_console", defaultMessage: "Loading console…", description: "Console tab: loading text shown while the console is being prepared" })} />
      </div>
    );
  }
  if (!terminal && !live && (!history || (!access && mode === "none"))) {
    return (
      <div className="p-4">
        <ErrorCard
          title={intl.formatMessage({ id: "web.routes.tabs.console.no_console_available", defaultMessage: "No console available", description: "Console tab: title of the error card shown when the game template provides no console" })}
          message={intl.formatMessage({ id: "web.routes.tabs.console.this_game_template_doesn_t_expose_a", defaultMessage: "This game template doesn't expose a console.", description: "Console tab: message under the no-console title explaining that the game template does not expose a console" })}
        />
      </div>
    );
  }
  const request = createRequestClient(target);
  // PTY supplies its own live output; RCON only replies to commands and uses
  // the separate read-only pod log stream for continuous game output.
  const outputPath = live && !(terminal && mode === "pty")
    ? request.url(`/ws/servers/${encodeURIComponent(name)}/logs/pod?from=end`) : undefined;
  const wsPath = terminal ? request.url(channel.replace("{name}", encodeURIComponent(name))) : undefined;
  const loadHistory = history && !outputPath
    ? (signal: AbortSignal) => client.withSignal(signal).Logs.history(name, "pod", "", ns).then((page) => page.text)
    : undefined;
  return <ConsoleSurface key={JSON.stringify([target, wsPath, outputPath, !!loadHistory])} canDownload={download}
    protocol={{name, wsPath, outputPath, loadHistory, attach: mode === "pty" ? attachPty : attachRcon}} />;
}

function ConsoleSurface({ protocol, canDownload }: { protocol: ConsoleProtocol; canDownload: boolean }) {
  const handle = useConsoleTerminal(protocol);
  return <ConsoleShell handle={handle} canDownload={canDownload} readOnly={!protocol.wsPath} canSend={handle.status === "open"} />;
}

// RconConsole speaks the existing line-based RCON protocol — text is
// buffered until Enter, then sent as {kind:"cmd"}. Server replies arrive
// as {kind:"out"|"err"} with a string body.
const attachRcon: ConsoleProtocol["attach"] = (term, send) => {
  let buf = "";
  return {
    onSocketClose: () => { buf = ""; },
    onMessage: (data) => {
      try {
        const env = JSON.parse(data) as { kind: string; body: string };
        // Embedded line feeds in a line-based reply must return the cursor
        // to column zero. Show error envelopes in red.
        const body = env.body.replace(/\r?\n/g, "\r\n");
        if (env.kind === "err") term.writeln(`\x1b[31m${body}\x1b[0m`);
        else if (env.kind === "out") term.writeln(body);
      } catch {
        // Ignore malformed frames. Game errors arrive in an err envelope.
      }
    },
    onData: (data) => {
      for (const char of data) {
        if (char === "\r") {
          term.writeln("");
          send(JSON.stringify({ kind: "cmd", body: buf }));
          buf = "";
        } else if (char === "\x7f") {
          if (buf.length > 0) {
            buf = buf.slice(0, -1);
            term.write("\b \b");
          }
        } else {
          buf += char;
          term.write(char);
        }
      }
    },
    sendCommand: (line) => {
      term.writeln(line);
      send(JSON.stringify({ kind: "cmd", body: line }));
    },
  };
};

// PtyConsole speaks the streaming envelope used by api/internal/ws/attach.go.
// Every keystroke ships immediately as {kind:"stdin", body:base64} and
// terminal resizes ship as {kind:"resize", cols, rows}. Server frames
// arrive as {kind:"stdout", body:base64} (stderr merged into stdout under
// TTY) or {kind:"err", body:string} on a teardown.
const attachPty: ConsoleProtocol["attach"] = (term, send) => {
  const sendResize = () => send(JSON.stringify({ kind: "resize", cols: term.cols, rows: term.rows }));
  return {
    onMessage: (data) => {
      try {
        const env = JSON.parse(data) as { kind: string; body?: string };
        if (env.kind === "stdout" && env.body) {
          term.write(b64decode(env.body));
        } else if (env.kind === "err" && env.body) {
          term.writeln(`\x1b[31m${env.body}\x1b[0m`);
        }
      } catch {
        // Ignore malformed frames.
      }
    },
    onData: (data) => send(JSON.stringify({ kind: "stdin", body: b64encode(data) })),
    onSocketOpen: sendResize,
    onTermResize: sendResize,
    sendCommand: (line) => send(JSON.stringify({ kind: "stdin", body: b64encode(line + "\n") })),
  };
};

// Browser-safe base64 helpers that round-trip arbitrary UTF-8 / binary
// payloads. xterm gives us strings (the runes the user pressed); the
// pty side wants raw bytes. Encoding via TextEncoder/TextDecoder
// guarantees the bytes on the wire are exactly the UTF-8 representation.
function b64encode(s: string): string {
  const bytes = new TextEncoder().encode(s);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin);
}

function b64decode(s: string): string {
  const bin = atob(s);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}
