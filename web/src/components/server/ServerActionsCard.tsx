import { useResourceClient, useResourceTarget, resourceKey, hasServerAction, useResourceAccess } from "@/lib/resourceTarget";
import { useModerationCapabilities } from "@/lib/useModerationCapabilities";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Backpack,
  Ban,
  Bot,
  Clock,
  Cloud,
  CloudLightning,
  CloudRain,
  Flag,
  Gamepad2,
  Gauge,
  Gift,
  Leaf,
  Lock,
  LockOpen,
  Megaphone,
  MessageSquare,
  MicOff,
  Pause,
  Play,
  RefreshCw,
  Repeat,
  RotateCcw,
  RotateCw,
  Save,
  Square,
  Sun,
  Sunrise,
  Terminal,
  UserMinus,
  UserPlus,
  Zap,
  type LucideIcon,
} from "lucide-react";
import {
  Card,
  CardHeader,
  CardContent,
} from "@heroui/react";

import { ActionDialog } from "./ServerActionDialog";
import type { GameServer, GameTemplate, ServerActionDecl } from "@/types";
import { type LifecycleVerb } from "@/lib/endpoints";
import { rconAvailable, resolveConsoleMode } from "@/lib/capabilities";
import { APIError } from "@/lib/api";
import { errorTextIntl } from "@/lib/errors";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { IntlShape } from "react-intl";

// Curated icon map for the lucide names modules declare. Unknown names
// fall back to a generic bolt so a typo never breaks the row.
const iconMap: Record<string, LucideIcon> = {
  megaphone: Megaphone,
  clock: Clock,
  cloud: Cloud,
  "user-plus": UserPlus,
  "user-minus": UserMinus,
  save: Save,
  ban: Ban,
  "message-square": MessageSquare,
  gauge: Gauge,
  pause: Pause,
  play: Play,
  flag: Flag,
  repeat: Repeat,
  bot: Bot,
  leaf: Leaf,
  "refresh-cw": RefreshCw,
  "mic-off": MicOff,
  gift: Gift,
  "gamepad-2": Gamepad2,
  sun: Sun,
  backpack: Backpack,
  "cloud-rain": CloudRain,
  "cloud-lightning": CloudLightning,
  "rotate-ccw": RotateCcw,
  lock: Lock,
  "lock-open": LockOpen,
};

// resolveTransport mirrors the API's transport resolution so the UI can tell
// a fire-and-forget stdin action (shows "sent") from an rcon one (shows
// output): the action's explicit transport wins, else rcon when the game has
// a live console, else stdin.
function resolveTransport(action: ServerActionDecl, hasRcon: boolean): "rcon" | "stdin" {
  if (action.transport) return action.transport;
  return hasRcon ? "rcon" : "stdin";
}

function actionIcon(name?: string): LucideIcon {
  return (name && iconMap[name]) || Zap;
}

type RunStatus = { action: ServerActionDecl; kind: "ok" | "err"; text: string; type?: "output" | "sent" };

// ServerActionsCard renders the module-declared operator actions
// (spec.capabilities.actions) as buttons. Actions with parameters or a
// confirm flag open a dialog; the rest run immediately. Every run POSTs
// to /servers/{name}/actions/run after checking that exact command.
//
// When the template declares no actions, and a GameServer is available,
// this falls back to a generic "Quick actions" body of lifecycle shortcuts
// (start/stop/restart/wake, open console) built from data already on the
// GameServer — so the design's four-card right column
// (assets/design-export/screenshots/EZFW0.png) is populated for every template,
// not just ones with declared actions. `gs`/`ns`/`onOpenConsole` are
// optional: callers that don't pass `gs` keep the old "render nothing"
// behavior.
export function ServerActionsCard({
  name,
  tmpl,
  gs,
  ns,
  onOpenConsole,
}: {
  name: string;
  tmpl?: GameTemplate;
  gs?: GameServer;
  ns?: string;
  onOpenConsole?: () => void;
}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const { Servers } = resourceClient;
  const qc = useQueryClient();
  const access = useResourceAccess();
  const [active, setActive] = useState<ServerActionDecl | null>(null);
  const [status, setStatus] = useState<RunStatus | null>(null);

  const declared = tmpl?.spec.capabilities?.actions ?? [];
  const available = hasServerAction(access, "actions.run") ? declared : [];
  const candidates = available.filter(({moderation}) => {
    if (!moderation) return true;
    return hasServerAction(access, "players." + moderation) &&
      hasServerAction(access, moderation === "kick" ? "players.roster" : "players.bans");
  });
  // The named command can use any ID. The effect is resolved and
  // projected by the API, independently of its label or command text.
  const needsModeration = candidates.some(a => a.moderation) && !!resourceTarget.uid &&
    (!gs || gs.status?.phase === "Running");
  const { verified, current } = useModerationCapabilities(resourceTarget, needsModeration);
  const actionDecisions = useServerActionDecisions(resourceTarget, candidates.map(action => ({
    [action.id]: {...httpAction("actions.run", "POST /servers/{name}/actions/run"), selector:{actionId:action.id}},
  })));
  const mayRun = (id: string) => actionDecisions(id);
  const actions = candidates.filter(action => mayRun(action.id) &&
    (!action.moderation || verified?.[action.moderation] === true));
  const hasRcon = rconAvailable(tmpl);
  // stdin-transport actions are written to the game container over pod
  // attach (the API's runStdinAction), so they only need an attachable
  // console (rcon or pty), not RCON. rcon-transport actions need RCON.
  const consoleAttachable = resolveConsoleMode(tmpl) !== "none";
  const transportReady = (a: ServerActionDecl) =>
    resolveTransport(a, hasRcon) === "rcon" ? hasRcon : consoleAttachable;

  // Live readings for params that pre-fill from a status metric. Same key as
  // ServerStatusCard, so both share one cache entry and one poll.
  const wantsStatus = actions.some((a) => a.params?.some((p) => p.currentFrom));
  const metrics = useQuery({
    queryKey: resourceKey(resourceTarget, "server-status", name, ns, access?.availableActions),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.status(name, ns),
    enabled: wantsStatus && hasRcon && hasServerAction(access, "metrics.view"),
    staleTime: 10_000,
    gcTime: 0,
    retry: false,
  });

  const lifecycle = useMutation({
    mutationFn: (verb: LifecycleVerb) => Servers.lifecycle(name, verb, ns),
    onSuccess: () => qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server", name, ns) }),
  });

  const run = useMutation<
    { ok: boolean; raw?: string },
    unknown,
    { action: ServerActionDecl; params?: Record<string, string> }
  >({
    gcTime: 0,
    mutationFn: (vars) => Servers.runAction(name, { id: vars.action.id, params: vars.params }, ns),
    onSuccess: (resp, vars) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setActive(null);
      // Base sent-vs-output on the action's TRANSPORT, not on whether the
      // response body is empty: an rcon command legitimately returns no
      // output (cs2's `say`, project-zomboid's `servermsg`), and that must
      // still read as "ran", not the fire-and-forget "sent" chip. Only a
      // stdin action truly returns nothing because the output goes to the
      // Console stream.
      if (resolveTransport(vars.action, hasRcon) === "stdin") {
        setStatus({ action:vars.action, kind: "ok", type: "sent", text: intl.formatMessage({ id: "web.components.server.server_actions_card.action_sent", defaultMessage: "{name} sent", description: "Server actions card: status line after a fire-and-forget action is sent; {name} is the action name" }, { name: vars.action.displayName }) });
      } else {
        setStatus({
          action:vars.action,
          kind: "ok",
          type: "output",
          text: !vars.action.moderation && resp.raw ? truncate(resp.raw, 200) : intl.formatMessage({ id: "web.components.server.server_actions_card.action_ran", defaultMessage: "{name} ran", description: "Server actions card: status line after an action returns no output; {name} is the action name" }, { name: vars.action.displayName }),
        });
      }
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server-status", name) });
    },
    onError: (err,vars) => {
      setActive(null);
      setStatus({ action:vars.action, kind: "err", text: errMsg(err, intl) });
    },
  });

  const currentAction = (action:ServerActionDecl) => actions.find(a => a.id === action.id && JSON.stringify(a) === JSON.stringify(action));
  if (status && !currentAction(status.action)) setStatus(null);
  const selected = active && currentAction(active);
  if (active && (!selected || !mayRun(active.id) || !transportReady(active))) setActive(null);

  if (declared.length > 0 && actions.length === 0) return null;
  if (actions.length === 0) {
    if (!gs) return null;
    const phase = gs.status?.phase;
    // Mirrors ServerDetail.tsx's header gating: Stopping still counts as
    // "not asleep yet" (players may be connected during the drain window).
    const asleep = gs.status?.idle?.asleep === true && phase !== "Stopping";
    const running = phase === "Running";
    const canStop = running || asleep || phase === "Starting" || phase === "Pending";
    const canStart = (phase === "Stopped" || phase === "Suspended" || phase === "Failed") && !asleep;
    const show = (verb: string) => hasServerAction(access, "power." + verb);
    const openConsole = onOpenConsole && hasServerAction(access, "console.send");
    if (!show("restart") && !show("stop") && !(asleep && show("wake")) && !(canStart && show("start")) && !openConsole) return null;
    return (
      <Card className="border border-border bg-card p-0">
        <CardHeader className="flex flex-col gap-0 px-6 pt-5 pb-2">
          <h2 className="text-[11px] font-semibold uppercase tracking-[1px] text-muted">{intl.formatMessage({ id: "web.components.server.server_actions_card.quick_actions", defaultMessage: "Quick actions", description: "Server actions card: heading of the card that holds the server's quick action buttons" })}</h2>
        </CardHeader>
        <CardContent className="space-y-1 px-0 py-2">
          {lifecycle.error && (
            <div className="px-6 pb-2">
              <ErrorBanner err={lifecycle.error} onDismiss={() => lifecycle.reset()} />
            </div>
          )}
          {show("restart") && <LifecycleButton
            icon={RotateCw}
            label={intl.formatMessage({ id: "web.components.server.server_actions_card.restart", defaultMessage: "Restart", description: "Server actions card: button that restarts the server; keep it short" })}
            onClick={() => lifecycle.mutate("restart")}
            disabled={!hasServerAction(access, "power.restart") || !running || lifecycle.isPending}
          />}
          {show("stop") && <LifecycleButton
            icon={Square}
            label={intl.formatMessage({ id: "web.components.server.server_actions_card.stop", defaultMessage: "Stop", description: "Server actions card: button that stops the running server; keep it short" })}
            onClick={() => lifecycle.mutate("stop")}
            disabled={!hasServerAction(access, "power.stop") || !canStop || lifecycle.isPending}
          />}
          {asleep && show("wake") && (
            <LifecycleButton
              icon={Sunrise}
              label={intl.formatMessage({ id: "web.components.server.server_actions_card.wake", defaultMessage: "Wake", description: "Server actions card: button that wakes a sleeping server; keep it short" })}
              onClick={() => lifecycle.mutate("wake")}
              disabled={!hasServerAction(access, "power.wake") || lifecycle.isPending}
            />
          )}
          {canStart && show("start") && (
            <LifecycleButton
              icon={Play}
              label={intl.formatMessage({ id: "web.components.server.server_actions_card.start", defaultMessage: "Start", description: "Server actions card: button that starts a stopped server; keep it short" })}
              onClick={() => lifecycle.mutate("start")}
              disabled={!hasServerAction(access, "power.start") || lifecycle.isPending}
            />
          )}
          {openConsole && (
            <LifecycleButton icon={Terminal} label={intl.formatMessage({ id: "web.components.server.server_actions_card.open_console", defaultMessage: "Open console", description: "Server actions card: button that opens the server's console; keep it short" })} onClick={onOpenConsole} />
          )}
        </CardContent>
      </Card>
    );
  }

  // Group actions: separate grouped and ungrouped, preserving group order
  const grouped = new Map<string, ServerActionDecl[]>();
  const ungrouped: ServerActionDecl[] = [];
  const groupOrder: string[] = [];

  for (const action of actions) {
    if (action.group) {
      if (!grouped.has(action.group)) {
        grouped.set(action.group, []);
        groupOrder.push(action.group);
      }
      grouped.get(action.group)!.push(action);
    } else {
      ungrouped.push(action);
    }
  }

  // Render action button
  const renderActionButton = (a: ServerActionDecl) => {
    const Icon = actionIcon(a.icon);
    const needsDialog = (a.params?.length ?? 0) > 0 || a.confirm;
    const disabled = !transportReady(a) || run.isPending;
    return (
      <button
        key={a.id}
        disabled={disabled}
        title={a.description}
        onClick={() => {
          if (a.moderation && !current()) return;
          if (needsDialog) setActive(a);
          else run.mutate({ action: a });
        }}
        className="flex w-full items-start gap-3 rounded-md px-2 py-2 text-left hover:bg-surface disabled:cursor-not-allowed disabled:opacity-50"
      >
        <span className={a.danger ? "text-danger" : "text-muted"}>
          <Icon className="h-4.5 w-4.5" />
        </span>
        <div className="flex-1">
          <div className={a.danger ? "text-sm font-medium text-danger" : "text-sm font-medium text-foreground"}>
            {a.displayName}
          </div>
          {a.description && (
            <div className="pt-0.5 text-[11px] text-muted">{a.description}</div>
          )}
        </div>
      </button>
    );
  };

  return (
    <Card className="border border-border bg-card p-0">
      <CardHeader className="flex flex-col gap-0 px-6 pt-5 pb-2">
        <h2 className="text-[11px] font-semibold uppercase tracking-[1px] text-muted">{intl.formatMessage({ id: "web.components.server.server_actions_card.quick_actions", defaultMessage: "Quick actions", description: "Server actions card: heading of the card that holds the server's quick action buttons" })}</h2>
      </CardHeader>
      <CardContent className="space-y-3.5 px-3 pt-1 pb-3">
        {actions.some((a) => !transportReady(a)) && (
          <p className="px-6 pb-2 text-xs text-muted">
            {consoleAttachable
              ? intl.formatMessage({ id: "web.components.server.server_actions_card.no_rcon", defaultMessage: "Some actions need RCON; this game has none.", description: "Server actions card: note when this game has no RCON console" })
              : intl.formatMessage({ id: "web.components.server.server_actions_card.no_console", defaultMessage: "Actions need a live console; this game has none.", description: "Server actions card: note when this game has no live console" })}
          </p>
        )}
        {status && (
          <div
            className={
              status.kind === "ok" && status.type === "sent"
                ? "mb-2 mx-6 flex items-center justify-between gap-3 rounded border border-success/40 bg-success/10 px-3 py-2 text-xs text-success"
                : status.kind === "ok"
                  ? "mb-2 mx-6 flex items-center justify-between gap-3 rounded border border-border bg-surface/40 px-3 py-2 text-sm text-foreground"
                  : "mb-2 mx-6 flex items-center justify-between gap-3 rounded border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger"
            }
          >
            <span
              className={
                ((status.kind === "ok" && status.type === "output") || status.kind === "err")
                  ? "break-all font-mono"
                  : "break-all"
              }
            >
              {status.text}
            </span>
            <button
              onClick={() => setStatus(null)}
              className={
                status.kind === "ok" && status.type === "sent"
                  ? "shrink-0 text-xs text-success hover:text-success/80"
                  : "shrink-0 text-xs text-muted hover:text-foreground"
              }
            >{intl.formatMessage({ id: "web.components.server.server_actions_card.dismiss", defaultMessage: "dismiss", description: "Server actions card: small button that clears the status message shown after an action; keep it short" })}</button>
          </div>
        )}
        {groupOrder.length > 0 ? (
          <>
            {groupOrder.map((groupName) => (
              <div key={groupName} className="space-y-0.5">
                <div className="px-2 pt-2 pb-1 text-[11px] font-semibold uppercase tracking-[1px] text-muted">
                  {groupName}
                </div>
                {grouped.get(groupName)!.map(renderActionButton)}
              </div>
            ))}
            {ungrouped.length > 0 && (
              <div className="space-y-0.5">
                <div className="px-2 pt-2 pb-1 text-[11px] font-semibold uppercase tracking-[1px] text-muted">{intl.formatMessage({ id: "web.components.server.server_actions_card.actions", defaultMessage: "Actions", description: "Server actions card: small heading above the actions that do not belong to a group" })}</div>
                {ungrouped.map(renderActionButton)}
              </div>
            )}
          </>
        ) : (
          ungrouped.map(renderActionButton)
        )}
      </CardContent>

      {selected && transportReady(selected) && mayRun(selected.id) && (
        <ActionDialog
          action={selected}
          readings={metrics.isError ? undefined : metrics.data}
          pending={run.isPending}
          onCancel={() => setActive(null)}
          onRun={params => {
            if (selected.moderation && !current()) return;
            run.mutate({ action:selected, params });
          }}
        />
      )}
    </Card>
  );
}

function truncate(s: string, n: number): string {
  return s.length <= n ? s : s.slice(0, n) + "…";
}

// LifecycleButton renders one row of the generic (no module actions)
// "Quick actions" fallback — same row shape as renderActionButton above.
function LifecycleButton({
  icon: Icon,
  label,
  onClick,
  disabled,
}: {
  icon: LucideIcon;
  label: string;
  onClick: () => void;
  disabled?: boolean;
}) {
  return (
    <button
      disabled={disabled}
      onClick={onClick}
      className="flex w-full items-center gap-3 px-6 py-2 text-left hover:bg-surface disabled:cursor-not-allowed disabled:opacity-50"
    >
      <span className="text-muted">
        <Icon className="h-4 w-4" />
      </span>
      <span className="text-sm text-foreground">{label}</span>
    </button>
  );
}

function errMsg(err: unknown, intl: IntlShape): string {
  if (err instanceof APIError) {
    try {
      const parsed = JSON.parse(err.body) as { error?: string };
      if (parsed.error) return parsed.error;
    } catch {
      // fall through
    }
    if (err.status === 403) return intl.formatMessage({ id: "web.components.server.server_actions_card.forbidden_run", defaultMessage: "Your role does not allow running actions.", description: "Server actions card: error when the user's role may not run actions" });
    return err.body || intl.formatMessage({ id: "web.components.server.server_actions_card.request_failed_status", defaultMessage: "request failed ({status})", description: "Server actions card: fallback error with the HTTP status; {status} is the status code" }, { status: String(err.status) });
  }
  return errorTextIntl(intl, err, intl.formatMessage({ id: "web.components.server.server_actions_card.action_failed", defaultMessage: "action failed", description: "Server actions card: fallback error when a server action fails without a message" }));
}
