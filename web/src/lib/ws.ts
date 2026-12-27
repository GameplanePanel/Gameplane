// Thin reconnecting WebSocket helper. Used by the console and logs tabs.
//
// Kubernetes Pod logs and PTY attach dispatch to the selected cluster.
// Agent-backed routes also carry the selector so unsupported remote calls
// fail closed instead of connecting to a same-named local game server.

import { watchSession } from "./browserSession";

// WebSocket.OPEN state constant. Defined locally to avoid relying on static
// properties in test stubs that may not implement them.
const WS_OPEN = 1; // WebSocket.OPEN

// Connection lifecycle, surfaced to callers via onStatus so the UI can
// reflect "reconnecting…" in its chrome instead of writing a status line
// on every socket cycle. This is a dumb per-cycle emitter; consumers that
// only want to react to transitions (e.g. the console) de-dup themselves.
export type WSStatus = "connecting" | "open" | "reconnecting" | "closed";
export interface WSStatusInfo {
  // Consecutive failed or short-lived connections. 0 while open.
  attempt: number;
  // Backoff delay before the next attempt, set only on "reconnecting".
  nextRetryMs?: number;
}

export interface WSOptions {
  onMessage: (data: string | ArrayBuffer) => void;
  onOpen?: () => void;
  onClose?: () => void;
  onStatus?: (status: WSStatus, info: WSStatusInfo) => void;
  reconnect?: boolean;
}

export function openWS(path: string, opts: WSOptions) {
  const changed = watchSession();
  let closedByUser = false;
  let sock: WebSocket | null = null;
  const reconnect = opts.reconnect ?? true;
  let attempt = 0;
  // The timer scheduled by onclose's backoff retry. Tracked so close()
  // can cancel a reconnect that hasn't fired yet (F-121): without this,
  // a tab switch during a backoff window leaves the timer armed, and it
  // later opens a socket into a component that already unmounted.
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  const url = new URL(path, location.origin);
  if (!path.startsWith("/") || path.startsWith("//") || url.origin !== location.origin) throw new Error("WebSocket path must be same-origin");
  if (url.searchParams.getAll("cluster").length > 1 || url.searchParams.getAll("namespace").length > 1) throw new Error("Ambiguous WebSocket target");
  const boundPath = url.pathname + url.search;

  // Queue for messages sent while the first connection is opening.
  // After the first successful open, messages sent while disconnected
  // are dropped (not queued), since replaying them after reconnect
  // (e.g., a "stop" command) is worse than losing them.
  const MAX_QUEUED = 500;
  let messageQueue: (string | Blob | BufferSource)[] = [];
  let hasEverOpened = false;

  function connect() {
    // A reconnect scheduled before close() was called must not open a
    // new socket once the caller has torn down (F-121).
    if (closedByUser) return;
    if (changed()) {
      close();
      opts.onStatus?.("closed", { attempt });
      return;
    }
    let openedAt: number | undefined;
    opts.onStatus?.("connecting", { attempt });
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    sock = new WebSocket(`${proto}//${location.host}${boundPath}`);
    sock.onopen = () => {
      if (closedByUser || changed()) {
        close();
        return;
      }
      // The API upgrades the browser before dialing the game agent. A
      // successful handshake alone can be followed by an immediate close.
      openedAt = Date.now();

      // Flush queued messages only on the first successful open.
      // On reconnects, pending commands are dropped to avoid silent
      // replays that could have unintended side effects.
      if (!hasEverOpened && messageQueue.length > 0) {
        hasEverOpened = true;
        while (messageQueue.length > 0) {
          const msg = messageQueue.shift();
          if (sock && sock.readyState === WS_OPEN) {
            sock.send(msg!);
          }
        }
      } else if (!hasEverOpened) {
        hasEverOpened = true;
      }

      opts.onOpen?.();
      opts.onStatus?.("open", { attempt: 0 });
    };
    sock.onmessage = (ev) => {
      if (closedByUser) return;
      if (changed()) return close();
      opts.onMessage(ev.data);
    };
    sock.onclose = () => {
      opts.onClose?.();
      if (closedByUser || !reconnect || changed()) {
        opts.onStatus?.("closed", { attempt });
        return;
      }
      if (openedAt !== undefined && Date.now() - openedAt >= 5_000) attempt = 0;
      attempt++;
      const delayMs = Math.min(30_000, 500 * 2 ** Math.min(attempt, 6));
      opts.onStatus?.("reconnecting", { attempt, nextRetryMs: delayMs });
      reconnectTimer = setTimeout(connect, delayMs);
    };
  }
  function close() {
    closedByUser = true;
    messageQueue = [];
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    sock?.close();
  }
  connect();

  return {
    send(data: string | Blob | BufferSource) {
      if (changed()) return close();
      if (closedByUser) return;

      // Before the first open: queue the message (bounded by MAX_QUEUED).
      // Dropping oldest if the queue is full prevents unbounded memory growth.
      if (!hasEverOpened && sock && sock.readyState !== WS_OPEN) {
        if (messageQueue.length >= MAX_QUEUED) {
          messageQueue.shift(); // Drop oldest
        }
        messageQueue.push(data);
        return;
      }

      // After the first open: only send if actually open. Messages sent
      // while reconnecting are dropped (not queued or replayed).
      if (sock && sock.readyState === WS_OPEN) {
        sock.send(data);
      }
    },
    close,
  };
}
