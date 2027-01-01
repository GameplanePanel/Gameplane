import { hasServerAction, useResourceAccess, useResourceClient, useResourceTarget } from "@/lib/resourceTarget";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { AlertTriangle, Download, Loader2, Search } from "lucide-react";
import { Button, Input, Tabs, Tab as TabComponent } from "@heroui/react";



import { createSessionDownload } from "@/lib/browserSession";
import { openWS } from "@/lib/ws";
import { LogHistory } from "./LogHistory";
import { capitalize, cn } from "@/lib/utils";
import type { GameServerPhase } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";
import { defineMessages, type MessageDescriptor } from "react-intl";

const MAX_LINES = 20_000;

// Best-effort client-side log-level extraction. Game logs vary, but most
// emit a recognizable level token (e.g. Minecraft "[Server thread/INFO]");
// this drives filtering + row coloring only, never parsing semantics, and
// returns null when no level is found.
export type LogLevel = "ERROR" | "WARN" | "INFO" | "DEBUG";
const LEVEL_RE = /\b(ERROR|ERR|SEVERE|FATAL|WARNING|WARN|INFO|DEBUG|TRACE|FINE)\b/i;
export function parseLogLevel(line: string): LogLevel | null {
  const m = LEVEL_RE.exec(line);
  if (!m) return null;
  const t = m[1].toUpperCase();
  if (t === "ERROR" || t === "ERR" || t === "SEVERE" || t === "FATAL") return "ERROR";
  if (t === "WARN" || t === "WARNING") return "WARN";
  if (t === "DEBUG" || t === "TRACE" || t === "FINE") return "DEBUG";
  return "INFO";
}
const LEVELS: LogLevel[] = ["INFO", "WARN", "ERROR", "DEBUG"];
// Level colours are theme tokens (Info blue, Debug slate, Warn amber, Error red);
// the log lines and the level filter share them (spec 042 FR-022).
const LEVEL_CLASS: Record<LogLevel, string> = {
  ERROR: "text-danger",
  WARN: "text-warning",
  INFO: "text-level-info",
  DEBUG: "text-level-debug",
};
const LEVEL_BADGE_CLASS: Record<"all" | LogLevel, string> = {
  all: "bg-default-soft text-default-soft-foreground",
  ERROR: "bg-danger/15 text-danger",
  WARN: "bg-warning/15 text-warning",
  INFO: "bg-level-info/15 text-level-info",
  DEBUG: "bg-level-debug/15 text-level-debug",
};
// Tab labels of the level filter; "all" is the filter that shows every level.
const LEVEL_TABS: Record<"all" | LogLevel, MessageDescriptor> = defineMessages({
  all: { id: "web.routes.tabs.logs.level_all", defaultMessage: "All", description: "Logs: tab label of the log level filter that shows every level" },
  INFO: { id: "web.routes.tabs.logs.level_info", defaultMessage: "Info", description: "Logs: tab label of the INFO log level filter" },
  WARN: { id: "web.routes.tabs.logs.level_warn", defaultMessage: "Warn", description: "Logs: tab label of the WARN log level filter" },
  ERROR: { id: "web.routes.tabs.logs.level_error", defaultMessage: "Error", description: "Logs: tab label of the ERROR log level filter" },
  DEBUG: { id: "web.routes.tabs.logs.level_debug", defaultMessage: "Debug", description: "Logs: tab label of the DEBUG log level filter" },
});

// The pod stream follows game output. Only callers with setup history
// can also receive the init containers' output during installation.
// The file source tails the configured game log via the agent.
type LogSource = "pod" | "file";

type LogStream = LogSource | "pod-with-setup" | "pod-unconfirmed";

function emptyLogBuffer(subscription: { stream: LogStream }) {
  return { subscription, lines: [] as string[], connected: false, streamFailed: false };
}

interface LogsProps {
  name: string;
  ns?: string;
  hasGameLog?: boolean;
  phase?: GameServerPhase;
  progressMessage?: string;
}

export function LogsTab(props: LogsProps) {
  const target = useResourceTarget({name: props.name, namespace: props.ns});
  const access = useResourceAccess();
  const live = hasServerAction(access, "logs.live");
  const history = hasServerAction(access, "logs.history");
  const setup = history ? access?.canViewSetupLogs : false;
  const download = props.hasGameLog === true && hasServerAction(access, "logs.download");
  if (!target.uid || !target.namespace || !(live || history || download)) return null;
  // A socket opened with history authority can include replayed lines. Drop
  // its buffer and attach afresh when that grant changes, even if live stays.
  return <LogOutput key={JSON.stringify([target, live, history])}
    {...props} live={live} history={history} download={download} setup={setup} />;
}

function LogOutput({ name, ns, hasGameLog, phase, progressMessage, live, history, download, setup }:
  LogsProps & {live: boolean; history: boolean; download: boolean; setup: boolean | undefined}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const [startSessionDownload] = useState(createSessionDownload);
  const { Logs } = resourceClient;

  const [filter, setFilter] = useState("");
  const [level, setLevel] = useState<"all" | LogLevel>("all");
  // Prefer container output even before the game log file exists.
  const [source, setSource] = useState<LogSource>("pod");
  const scrollerRef = useRef<HTMLDivElement | null>(null);

  // A scoped template conveys file availability without disclosing its path.
  if (!hasGameLog && source === "file") setSource("pod");
  const effectiveSource: LogSource = hasGameLog ? source : "pod";

  // A missing hint may come from an older server that included setup output.
  // Keep it distinct from an explicit game-only projection during upgrades.
  const stream: LogStream = effectiveSource === "file" ? "file" :
    setup === undefined ? "pod-unconfirmed" : setup ? "pod-with-setup" : "pod";
  const subscription = useMemo(() => ({ stream }), [stream]);
  const [buffer, setBuffer] = useState(() => emptyLogBuffer(subscription));
  if (buffer.subscription !== subscription) setBuffer(emptyLogBuffer(subscription));
  const { lines, connected, streamFailed } = buffer;

  useLayoutEffect(() => {
    if (!live) return;
    let disposed = false;
    // Associate each update with the original subscription. React can process
    // a queued frame after a higher-priority access change has cleared it.
    const update = (apply: (state: typeof buffer) => typeof buffer) => {
      if (!disposed) setBuffer(state => state.subscription === subscription ? apply(state) : state);
    };
    const mode = history ? "replay" : "live";
    const file = subscription.stream === "file";
    const path = file ? Logs.fileStreamPath(name, ns, mode) : Logs.podStreamPath(name, ns, mode);
    // A replay socket that reconnects starts again from the beginning of the log.
    let replaying = false;
    const sock = openWS(path, {
      onOpen: () => update(state => ({ ...state, connected: true })),
      onClose: () => {
        replaying = history;
        update(state => ({ ...state, connected: false }));
      },
      onStatus: (status, info) => {
        if (status === "open") {
          update(state => ({ ...state, streamFailed: false }));
        } else if (file && status === "reconnecting" && info.attempt >= 2) {
          // During provisioning the pod stream is expected to retry.
          update(state => ({ ...state, streamFailed: true }));
        }
      },
      onMessage: (data) => {
        if (typeof data !== "string") return;
        const replace = replaying;
        replaying = false;
        // Each frame ends with one newline. Drop only that terminator so it does not add an empty row.
        const body = data.indexOf("\n") === data.length - 1 ? data.replace(/\r?\n$/, "") : data;
        update(state => {
          const next = (replace ? [] : state.lines).concat(body.split(/\r?\n/));
          return { ...state, lines: next.length > MAX_LINES ? next.slice(-MAX_LINES) : next };
        });
      },
    });
    return () => { disposed = true; sock.close(); };
  }, [name, ns, subscription, Logs, live, history]);

  // Parse each line's level once; derive counts + the filtered view from it.
  const parsed = useMemo(
    () => lines.map((text) => ({ text, level: parseLogLevel(text) })),
    [lines],
  );
  const counts = useMemo(() => {
    const c: Record<LogLevel, number> = { ERROR: 0, WARN: 0, INFO: 0, DEBUG: 0 };
    for (const p of parsed) if (p.level) c[p.level]++;
    return c;
  }, [parsed]);
  const needle = filter.toLowerCase();
  const filtered = useMemo(
    () =>
      parsed.filter((p) => {
        if (needle && !p.text.toLowerCase().includes(needle)) return false;
        if (level !== "all" && p.level !== level) return false;
        return true;
      }),
    [parsed, needle, level],
  );

  const rowVirtualizer = useVirtualizer({
    count: filtered.length,
    getScrollElement: () => scrollerRef.current,
    estimateSize: () => 18,
    overscan: 20,
  });

  useEffect(() => {
    // Autoscroll to bottom on new lines.
    const el = scrollerRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [lines.length]);

  // No output yet. While the server is still coming up (image pull /
  // first-boot install), the pod-log stream stays closed (the API replies
  // StatusTryAgainLater and openWS retries), so an empty black panel reads
  // as "broken". Show what's actually happening instead.
  const noOutput = lines.length === 0;
  const failed = phase === "Failed";
  const provisioning = phase !== undefined && phase !== "Running" && !failed;
  // The game-log file stream couldn't reach the agent and produced nothing —
  // offer container output (always available) instead of spinning forever.
  const fileUnavailable = effectiveSource === "file" && streamFailed && noOutput;

  return (
    <div className="flex h-full flex-col">
      <div className="flex flex-col gap-2 border-b border-border px-4 py-2">
        <div data-testid="logs-toolbar-source-row" className="flex items-center gap-2">
          {!live && !history ? (
            <span className="text-xs font-medium text-muted">{intl.formatMessage({ id: "web.routes.tabs.logs.game_log", defaultMessage: "Game log", description: "Logs tab: tab name for the game log file written by the game itself" })}</span>
          ) : hasGameLog ? (
            <Tabs selectedKey={source} onSelectionChange={(key) => setSource(key as LogSource)} variant="secondary" className="w-fit" aria-label={intl.formatMessage({ id: "web.routes.tabs.logs.log_source", defaultMessage: "Log source", description: "Logs tab: accessible label of the tabs that choose between container output and game log; not shown as text" })}>
              <Tabs.List>
                <TabComponent id="pod" className="whitespace-nowrap">{intl.formatMessage({ id: "web.routes.tabs.logs.container_output", defaultMessage: "Container output", description: "Logs tab: tab name for the container output of the pod, the setup and startup output; when no log file exists it is shown as plain text" })}</TabComponent>
                <TabComponent id="file" className="whitespace-nowrap">{intl.formatMessage({ id: "web.routes.tabs.logs.game_log", defaultMessage: "Game log", description: "Logs tab: tab name for the game log file written by the game itself" })}</TabComponent>
              </Tabs.List>
            </Tabs>
          ) : (
            <span
              className="text-xs font-medium text-muted"
              title={setup ? intl.formatMessage({ id: "web.routes.tabs.logs.follow_the_pod_s_setup_game_container", defaultMessage: "Follow the pod's setup + game container output (install/startup)", description: "Logs tab: tooltip on the plain container output label explaining it holds the pod setup and game container output for install and startup" }) : undefined}
            >{intl.formatMessage({ id: "web.routes.tabs.logs.container_output", defaultMessage: "Container output", description: "Logs tab: tab name for the container output of the pod, the setup and startup output; when no log file exists it is shown as plain text" })}</span>
          )}
          {download && <div className="ml-auto">
            <Button
              size="sm"
              variant="outline"
              onPress={() => {
                startSessionDownload(Logs.downloadURL(name, ns));
              }}
            >
              <Download className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.tabs.logs.download", defaultMessage: "Download", description: "Logs tab: button that downloads the log as a file; keep it short" })}</Button>
          </div>}
        </div>
        {live && <div data-testid="logs-toolbar-filter-row" className="flex flex-wrap items-center gap-2">
          <div className="relative w-72 shrink-0">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-foreground/60" />
            <Input
              placeholder={intl.formatMessage({ id: "web.routes.tabs.logs.filter", defaultMessage: "Filter lines…", description: "Logs tab: placeholder in the search box that filters the log lines by the text typed; sentence case, like the server search" })}
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              className="w-full pl-9 font-mono text-xs"
              aria-label={intl.formatMessage({ id: "web.routes.tabs.logs.filter_aria", defaultMessage: "Filter log lines", description: "Logs tab: screen-reader name of the search box that filters the log lines; not shown on screen" })}
            />
          </div>
          <div className="max-w-full overflow-x-auto scrollbar-thin">
          <Tabs selectedKey={level} onSelectionChange={(key) => setLevel(key as "all" | LogLevel)} variant="secondary" className="w-fit" aria-label={intl.formatMessage({ id: "web.routes.tabs.logs.log_level", defaultMessage: "Log level", description: "Logs tab: accessible label of the tabs that filter log lines by level, with an All option; not shown as text" })}>
            <Tabs.List>
              {(["all", ...LEVELS] as const).map((lv) => (
                <TabComponent key={lv} id={lv} className="whitespace-nowrap">
                  <span className={lv === "all" ? undefined : LEVEL_CLASS[lv]}>{intl.formatMessage(LEVEL_TABS[lv])}</span> <span data-testid={`logs-level-count-${lv}`} className={cn("rounded-full px-1.5 py-0.5 text-[11px] font-medium leading-none", LEVEL_BADGE_CLASS[lv])}>
                    {intl.formatMessage({ id: "web.routes.tabs.logs.level_count", defaultMessage: "{count}", description: "Logs: number of lines shown in the badge after a log level tab label; {count} is that count" }, { count: lv === "all" ? lines.length : counts[lv] })}
                  </span>
                </TabComponent>
              ))}
            </Tabs.List>
          </Tabs>
          </div>
          <span className="ml-auto text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.logs.lines", defaultMessage: "{count, plural, one {# line} other {# lines}}", description: "Logs tab: number of log lines remaining after filtering" }, { count: filtered.length })}</span>
        </div>}
      </div>
      {history && <LogHistory key={stream} name={name} ns={ns} source={effectiveSource} />}
      {live && <div ref={scrollerRef} className="flex-1 overflow-auto bg-[#0b0b0d] font-mono text-xs">
        {noOutput ? (
          <div className="flex h-full flex-col items-center justify-center gap-4 px-6 py-8 text-center">
            {failed ? (
              <>
                <div className="flex h-12 w-12 items-center justify-center rounded-full bg-danger/10">
                  <AlertTriangle className="h-6 w-6 text-danger" />
                </div>
                <div>
                  <div className="text-sm font-medium text-foreground">
                    {progressMessage ? capitalize(progressMessage) : intl.formatMessage({ id: "web.routes.tabs.logs.server_failed_to_start", defaultMessage: "The server failed to start.", description: "Logs: shown when the server failed to start and gives no reason" })}
                  </div>
                  <div className="mt-1 max-w-md text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.logs.no_container_output_was_captured_check", defaultMessage: "No container output was captured. Check the Overview events for image-pull or scheduling errors.", description: "Logs tab: explanation under the empty log state saying no container output was captured and pointing to the Overview events for pull or scheduling errors" })}</div>
                </div>
              </>
            ) : fileUnavailable ? (
              <>
                <div className="flex h-12 w-12 items-center justify-center rounded-full bg-warning/10">
                  <AlertTriangle className="h-6 w-6 text-warning" />
                </div>
                <div>
                  <div className="text-sm font-medium text-foreground">{intl.formatMessage({ id: "web.routes.tabs.logs.game_log_unavailable", defaultMessage: "Game log unavailable", description: "Logs tab: title of the notice shown when the game log file cannot be read" })}</div>
                  <div className="mt-1 max-w-md text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.logs.couldn_t_reach_the_agent_to_tail_the", defaultMessage: "Couldn't reach the agent to tail the game log file. Container output is still available.", description: "Logs tab: message under the game log unavailable title saying the agent could not be reached and container output is still available" })}</div>
                </div>
                <Button
                  size="sm"
                  variant="primary"
                  onPress={() => setSource("pod")}
                  className="mt-2"
                >{intl.formatMessage({ id: "web.routes.tabs.logs.use_container_output", defaultMessage: "Use container output", description: "Logs tab: button that switches the log view to container output; keep it short" })}</Button>
              </>
            ) : (
              <>
                <Loader2 className="h-8 w-8 animate-spin text-primary" />
                {provisioning ? (
                  <>
                    <div>
                      <div className="text-sm font-medium text-foreground">
                        {progressMessage ? capitalize(progressMessage) : intl.formatMessage({ id: "web.routes.tabs.logs.starting_the_server", defaultMessage: "Starting the server…", description: "Logs: shown while the server is starting and no progress message is available yet" })}
                      </div>
                      {stream === "pod-with-setup" && <div className="mt-1 max-w-md text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.logs.downloading_game_files_and_starting_up", defaultMessage: "Downloading game files and starting up. The first start can take a few minutes — install output appears here as it streams from the container.", description: "Logs tab: message shown while the server starts for the first time, saying install output streams here from the container" })}</div>}
                    </div>
                  </>
                ) : (
                  <div className="text-sm text-muted">
                    {connected
                      ? intl.formatMessage({ id: "web.routes.tabs.logs.connected_waiting_for_output", defaultMessage: "Connected — waiting for output…", description: "Logs: shown once the log stream is connected and no output has arrived yet" })
                      : intl.formatMessage({ id: "web.routes.tabs.logs.connecting_to_log_stream", defaultMessage: "Connecting to the log stream…", description: "Logs: shown while the log stream connection is being opened" })}
                  </div>
                )}
              </>
            )}
          </div>
        ) : (
          <div style={{ height: rowVirtualizer.getTotalSize(), position: "relative", width: "100%" }}>
            {rowVirtualizer.getVirtualItems().map((v) => {
              const row = filtered[v.index];
              return (
                <div
                  key={v.key}
                  style={{
                    position: "absolute", top: 0, left: 0, right: 0,
                    transform: `translateY(${v.start}px)`, height: v.size,
                  }}
                  className={cn("whitespace-pre px-4 leading-[18px]", row.level && LEVEL_CLASS[row.level])}
                >
                  {row.text}
                </div>
              );
            })}
          </div>
        )}
      </div>}
    </div>
  );
}
