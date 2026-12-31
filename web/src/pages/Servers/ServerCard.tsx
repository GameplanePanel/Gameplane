import { type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { ServerActionsMenu } from "@/components/server/ServerActionsMenu";
import { Database, Play, RotateCw, Square, Sunrise, Users as UsersIcon } from "lucide-react";
import { Button, Card } from "@heroui/react";
import { PhaseChip } from "@/components/ui/PhaseChip";
import { GameIcon } from "@/components/ui/GameIcon";
import { formatBytes, cn } from "@/lib/utils";
import type { GameServer, GameServerPhase, GameTemplate } from "@/types";
import { type LifecycleVerb } from "@/lib/endpoints";
import { connectionAddress } from "@/lib/connectionAddress";
import {
  templateKey,
  resourceTarget,
  targetLabel,
  targetSearch,
  type FleetTarget,
  type Located,
} from "@/lib/fleet";
import { useOptionalIntl } from "@/lib/i18n/format";

// serverRowData derives the small set of display values ServerRow and
// ServerCard both need (CPU/memory %, player count, shared-read-only flag)
// so the mobile card list can't silently drift from the desktop table's
// formatting.
export function serverRowData(intl: ReturnType<typeof useOptionalIntl>, gs: GameServer) {
  const emptyValue = intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" });
  const phase = gs.status?.phase;
  // The operator reports Stopping (not Suspended) for the whole graceful-
  // drain window even after status.idle.asleep flips true — players may
  // still be connected. Excluding Stopping keeps a draining server's badge
  // honest and keeps Wake from appearing while it's still shutting down.
  const asleep = gs.status?.idle?.asleep === true && phase !== "Stopping";
  const agent = gs.status?.agent;
  const players = agent?.playersOnline;
  const maxPlayers = agent?.playersMax;
  const node = gs.metadata.annotations?.["gameplane.local/node"];
  // Non-default-namespace rows need `?ns=` on the mobile ServerCard's
  // detail link (the desktop table computes the same thing inline at each
  // Link's `search` prop). Lifecycle actions no longer skip these rows —
  // `act`'s mutationFn now carries the row's own namespace (F-130).
  const isSharedNonDefault =
    !!gs.metadata.namespace && gs.metadata.namespace !== "gameplane-games";

  // Resource usage comes from the agent's heartbeat (cgroup + statfs).
  // null/undefined means "unknown" (unreadable source, or a stale heartbeat
  // the API blanked) — render "—", not a misleading 0. Mirrors Overview.tsx.
  const cpuKnown = typeof agent?.cpuMillicores === "number";
  const cpuMilli = cpuKnown ? (agent?.cpuMillicores as number) : 0;
  const cpuLimitMilli =
    typeof agent?.cpuLimitMillicores === "number" ? (agent?.cpuLimitMillicores as number) : 0;
  const cpuLabel = cpuKnown
    ? cpuLimitMilli
      ? intl.formatMessage({ id: "web.routes.servers.cpu_percent", defaultMessage: "{percent}%", description: "Servers: CPU usage as a percent of the limit; {percent} is the rounded number" }, { percent: ((cpuMilli / cpuLimitMilli) * 100).toFixed(0) })
      : intl.formatMessage({ id: "web.routes.servers.cpu_cores", defaultMessage: "{cores} cores", description: "Servers: CPU usage in cores when no limit is set; {cores} is the core count with two decimals" }, { cores: (cpuMilli / 1000).toFixed(2) })
    : emptyValue;

  const memKnown = typeof agent?.memoryBytes === "number";
  const memUsed = memKnown ? (agent?.memoryBytes as number) : 0;
  const memLimit =
    typeof agent?.memoryLimitBytes === "number" ? (agent?.memoryLimitBytes as number) : 0;
  const memLabel = memKnown
    ? memLimit
      ? intl.formatMessage({ id: "web.routes.servers.memory_percent", defaultMessage: "{percent}%", description: "Servers: memory usage as a percent of the limit; {percent} is the rounded number" }, { percent: ((memUsed / memLimit) * 100).toFixed(0) })
      : formatBytes(memUsed)
    : emptyValue;

  const playersLabel =
    typeof players === "number" && players >= 0
      ? typeof maxPlayers === "number" && maxPlayers >= 0
        ? intl.formatMessage({ id: "web.routes.servers.players_of_max", defaultMessage: "{players}/{max}", description: "Servers: player count as online/max; both are numbers" }, { players, max: maxPlayers })
        : `${players}`
      : emptyValue;

  return { phase, asleep, node, isSharedNonDefault, cpuLabel, memLabel, playersLabel };
}

// ServerLifecycleActions is the Start/Stop/Restart/menu cluster shared by
// the desktop table row and the mobile card.
export function ServerLifecycleActions({
  gs,
  phase,
  asleep,
  onAct,
  pending,
}: {
  gs: Located<GameServer>;
  phase?: GameServerPhase;
  asleep?: boolean;
  pending: boolean;
  onAct: (args: { target: FleetTarget; verb: LifecycleVerb }) => void;
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const { fleetTarget: target, metadata, fleetAccess } = gs;
  const bound = !!target.uid && !!target.cluster && !!target.namespace && target.uid === metadata.uid &&
    target.name === metadata.name && target.namespace === metadata.namespace;
  const allowed = (verb: LifecycleVerb) => bound && Array.isArray(fleetAccess?.power) && fleetAccess.power.includes(verb);
  const invalidate = () => {
    void qc.invalidateQueries({ queryKey: ["fleet", "servers"] });
  };
  return (
    <div className="inline-flex items-center">
      {asleep ? (
        <ActionButton
          title={intl.formatMessage({ id: "web.routes.servers.wake", defaultMessage: "Wake", description: "Servers: tooltip of the icon button that wakes a sleeping server; keep it short" })}
          disabled={pending || !allowed("wake")}
          tone="start"
          onClick={() => onAct({ target: gs.fleetTarget, verb: "wake" })}
        >
          <Sunrise className="h-4 w-4" />
        </ActionButton>
      ) : (
        <ActionButton
          title={intl.formatMessage({ id: "web.routes.servers.start", defaultMessage: "Start", description: "Servers: tooltip of the icon button that starts a stopped server; keep it short" })}
          tone="start"
          disabled={pending || !allowed("start") || phase === "Running" || phase === "Starting"}
          onClick={() => onAct({ target: gs.fleetTarget, verb: "start" })}
        >
          <Play className="h-4 w-4" />
        </ActionButton>
      )}
      <ActionButton
        title={intl.formatMessage({ id: "web.routes.servers.stop", defaultMessage: "Stop", description: "Servers: tooltip of the icon button that stops a running server; keep it short" })}
        // An asleep server is phase Suspended, but :stop is still a real
        // action there — it patches spec.suspend=true, which the operator
        // honors immediately, distinct from an idle sleep a wake window
        // would otherwise resurrect.
        disabled={pending || !allowed("stop") || (!asleep && (phase === "Stopped" || phase === "Suspended"))}
        tone="stop"
        onClick={() => onAct({ target: gs.fleetTarget, verb: "stop" })}
      >
        <Square className="h-4 w-4" />
      </ActionButton>
      <ActionButton
        title={intl.formatMessage({ id: "web.routes.servers.restart", defaultMessage: "Restart", description: "Servers: tooltip of the icon button that restarts a server; keep it short" })}
        disabled={pending || !allowed("restart")}
        onClick={() => onAct({ target: gs.fleetTarget, verb: "restart" })}
      >
        <RotateCw className="h-4 w-4" />
      </ActionButton>
      <ServerActionsMenu gs={gs} target={gs.fleetTarget} access={gs.fleetAccess ? { ...gs.fleetAccess, permissions: gs.fleetPermissions } : undefined} onDeleted={invalidate} onTransferred={invalidate} />
    </div>
  );
}


// ServerCard is the mobile (< md) stand-in for a table row: compact card
// with name, address, game, status pill, and players/memory chips.
export function ServerCard({
  gs,
  templates,
  gameCodes,
}: {
  gs: GameServer;
  templates?: GameTemplate[];
  gameCodes: Map<string, string>;
}) {
  const intl = useOptionalIntl();
  const { phase, asleep, memLabel, playersLabel } = serverRowData(intl, gs);

  const endpoint = gs.status?.endpoints?.[0];
  const address = connectionAddress(endpoint, gs.spec.networking?.expose) ?? intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" });

  return (
    <Card className="border border-border bg-card p-3.5 shadow-none">
      {/* Row 1: Icon + Name + Address on left, Status pill on right */}
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <GameIcon
            game={gs.spec.templateRef.name}
            icon={templates?.find((t) => t.metadata.name === gs.spec.templateRef.name)?.spec.icon}
            code={gameCodes.get(templateKey(resourceTarget(gs).cluster, gs.spec.templateRef.name))}
            size="sm"
          />
          <div className="min-w-0">
            <Link
              to="/servers/$name"
              params={{ name: gs.metadata.name }}
              search={targetSearch(resourceTarget(gs))}
              className="block truncate font-medium text-sm text-foreground hover:text-primary"
              title={gs.metadata.name}
            >
              {gs.metadata.name}
            </Link>
            <div className="truncate text-xs text-muted" title={targetLabel(resourceTarget(gs))}>{targetLabel(resourceTarget(gs))}</div>
            <div className="truncate text-xs text-muted font-mono" title={address}>
              {address}
            </div>
          </div>
        </div>
        {/* The pill takes its text size from this wrapper: .phase-chip inherits, and out-ranks a size utility on the chip itself. */}
        <span className="shrink-0 text-sm"><PhaseChip phase={phase} asleep={asleep} /></span>
      </div>

      {/* Row 2: Game label */}
      <div className="mt-2 text-sm text-foreground/60">
        {gs.spec.templateRef.name}
      </div>

      {/* Row 3: Two chips - Players and Memory */}
      <div className="mt-3 flex flex-wrap gap-2">
        <StatChip icon={<UsersIcon className="h-3.5 w-3.5" />} value={playersLabel} />
        <StatChip icon={<Database className="h-3.5 w-3.5" />} value={memLabel} />
      </div>
    </Card>
  );
}

function StatChip({ icon, value }: { icon: ReactNode; value: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-2 rounded-full border border-border px-3.5 py-[5px] text-[12px] leading-4 text-muted">
      {icon}
      <span className="font-mono">{value}</span>
    </span>
  );
}

const actionHoverClass = {
  start: "hover:text-success",
  stop: "hover:text-danger",
  neutral: "hover:text-foreground",
} as const;

function ActionButton({
  children, title, onClick, disabled, tone = "neutral",
}: {
  children: ReactNode;
  title: string;
  onClick?: () => void;
  disabled?: boolean;
  tone?: keyof typeof actionHoverClass;
}) {
  return (
    <Button
      isIconOnly
      variant="ghost"
      aria-label={title}
      onPress={onClick}
      isDisabled={disabled}
      size="sm"
      className={cn("text-foreground", actionHoverClass[tone])}
    >
      <span title={title}>{children}</span>
    </Button>
  );
}
