import { useResourceClient, useResourceTarget, resourceKey, hasServerAction, useResourceAccess } from "@/lib/resourceTarget";
import { useModerationCapabilities } from "@/lib/useModerationCapabilities";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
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
import { useStatusMetrics } from "./useStatusMetrics";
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

// Match the API's action transport. The agent's CLI adapter accepts
// named commands independently of the interactive PTY console.
function resolveTransport(action: ServerActionDecl, hasAgent: boolean): "rcon" | "stdin" {
  return action.transport ?? (hasAgent ? "rcon" : "stdin");
}

function actionIcon(name?: string): LucideIcon {
  return (name && iconMap[name]) || Zap;
}

type SelectedAction = { target: string; action: ServerActionDecl };
type RunStatus = { kind: "ok" | "err"; text: string; type?: "output" | "console" | "sent" };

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
  const target = JSON.stringify([resourceTarget.cluster, resourceTarget.namespace, name, resourceTarget.uid]);
  const [dialog, setDialog] = useState<SelectedAction | null>(null);
  const [lastRun, setLastRun] = useState<(SelectedAction & { status?: RunStatus }) | null>(null);
  const active = dialog?.target === target ? dialog.action : null;

  const declared = tmpl?.spec.capabilities?.actions ?? [];
  const available = hasServerAction(access, "actions.run") ? declared : [];
  const candidates = available.filter(({moderation, consoleShortcut}) => {
    if (consoleShortcut) {
      return consoleShortcut === true && !moderation && !!resourceTarget.uid &&
        hasServerAction(access, "console.send") && hasServerAction(access, "logs.live");
    }
    if (!moderation) return true;
    return hasServerAction(access, "players." + moderation) &&
      hasServerAction(access, moderation === "kick" ? "players.roster" : "players.bans");
  });
  // The named command can use any ID. The effect is resolved and
  // projected by the API, independently of its label or command text.
  const serverRunning = !gs || gs.status?.phase === "Running";
  const needsModeration = candidates.some(a => a.moderation) && !!resourceTarget.uid && serverRunning;
  const { verified, current } = useModerationCapabilities(resourceTarget, needsModeration);
  const actionDecisions = useServerActionDecisions(resourceTarget, candidates.map(action => ({
    [action.id]: {...httpAction("actions.run", "POST /servers/{name}/actions/run"), selector:{actionId:action.id}},
  })));
  const mayRun = (id: string) => actionDecisions(id);
  const actions = candidates.filter(action => mayRun(action.id) &&
    (!action.moderation || verified?.[action.moderation] === true));
  const hasRcon = rconAvailable(tmpl);
  const hasAgent = hasRcon || tmpl?.spec.rcon?.protocol === "cli";
  const mode = resolveConsoleMode(tmpl);
  const transportReady = (a: ServerActionDecl) => {
    const transport = resolveTransport(a, hasAgent);
    return transport === "rcon" ? hasAgent : transport === "stdin" && mode === "pty";
  };

  // Batch metric and action previews together, then load values only for
  // actions whose own checks succeeded.
  const wantsStatus = candidates.some(a => a.params?.some(p => p.currentFrom));
  const { readings } = useStatusMetrics(resourceTarget, wantsStatus ? tmpl : undefined, serverRunning, actions);

  const lifecycle = useMutation({
    mutationFn: (verb: LifecycleVerb) => Servers.lifecycle(name, verb, ns),
    onSuccess: () => qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server", name, ns) }),
  });

  // A withdrawn selection cannot accept a late reply, even if the same
  // shortcut returns before the request finishes. Keep raw text out of
  // the mutation cache so clearing the selection also drops its output.
  const finishRun = (request: SelectedAction, status: RunStatus) => {
    setLastRun(current => current === request ? { ...request, status } : current);
  };
  const run = useMutation({
    gcTime: 0,
    mutationFn: async ({ request, params }: { request: SelectedAction; params?: Record<string, string> }) => {
      const { action } = request;
      const { raw } = await Servers.runAction(name, { id: action.id, params }, ns);
      const output = !action.moderation && typeof raw === "string" ? raw : "";
      if (action.consoleShortcut && output) {
        finishRun(request, { kind: "ok", type: "console", text: output });
      } else if (!hasRcon || resolveTransport(action, hasAgent) === "stdin") {
        finishRun(request, { kind: "ok", type: "sent", text: intl.formatMessage({ id: "web.components.server.server_actions_card.action_sent", defaultMessage: "{name} sent", description: "Server actions card: status line after a fire-and-forget action is sent; {name} is the action name" }, { name: action.displayName }) });
      } else {
        finishRun(request, {
          kind: "ok",
          type: "output",
          text: output ? truncate(output, 200) : intl.formatMessage({ id: "web.components.server.server_actions_card.action_ran", defaultMessage: "{name} ran", description: "Server actions card: status line after an action returns no output; {name} is the action name" }, { name: action.displayName }),
        });
      }
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setDialog(null);
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server-status", name) });
    },
    onError: (err, { request }) => {
      setDialog(null);
      finishRun(request, { kind: "err", text: errMsg(err, intl) });
    },
  });
  const submit = (action: ServerActionDecl, params?: Record<string, string>) => {
    const request = { target, action };
    setLastRun(request);
    run.mutate({ request, params });
  };

  const currentAction = (action: ServerActionDecl) => actions.find(a => a.id === action.id && JSON.stringify(a) === JSON.stringify(action));
  const currentRun = lastRun?.target === target && currentAction(lastRun.action) ? lastRun : null;
  const status = currentRun?.status;
  if (lastRun && !currentRun) setLastRun(null);
  // A metric Block removes both its declaration and the corresponding
  // prefill hint on the next template refresh. Keep the user's other edits
  // only if the action and every remaining parameter detail still match.
  const selected = active && (currentAction(active) ?? currentAction({
    ...active,
    params: active.params?.map(param => param.currentFrom &&
      !tmpl?.spec.capabilities?.status?.metrics?.some(metric => metric.id === param.currentFrom)
      ? { ...param, currentFrom: undefined } : param),
  }));
  if (dialog && (!selected || !mayRun(selected.id) || !transportReady(selected))) setDialog(null);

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
    const disabled = !serverRunning || !transportReady(a) || run.isPending;
    return (
      <button
        key={a.id}
        disabled={disabled}
        title={a.description}
        onClick={() => {
          if (disabled || (a.moderation && !current())) return;
          if (needsDialog) setDialog({ target, action: a });
          else submit(a);
        }}
        className="flex w-full items-start gap-3 rounded-md px-2 py-2 text-left hover:bg-surface disabled:cursor-not-allowed disabled:opacity-50"
      >
        <span className={a.danger ? "text-danger" : "text-muted"}>
          <Icon className="h-4.5 w-4.5" />
        </span>
        <div className="min-w-0 flex-1 wrap-anywhere">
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
            {mode === "rcon"
              ? intl.formatMessage({ id: "web.components.server.server_actions_card.no_pty", defaultMessage: "Some actions require a PTY console.", description: "A command needs standard input through pod attach, which requires the server's PTY console" })
              : mode === "pty"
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
                status.type === "console"
                  ? "min-w-0 max-h-64 overflow-y-auto whitespace-pre-wrap wrap-anywhere font-mono"
                  : status.type === "sent" ? "min-w-0 wrap-anywhere" : "min-w-0 wrap-anywhere font-mono"
              }
            >
              {status.text}
            </span>
            <button
              onClick={() => setLastRun(null)}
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
          readings={readings}
          pending={run.isPending}
          runDisabled={!serverRunning}
          onCancel={() => setDialog(null)}
          onRun={params => {
            if (!serverRunning || (selected.moderation && !current())) return;
            submit(selected, params);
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
      <span className="min-w-0 wrap-anywhere text-sm text-foreground">{label}</span>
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
