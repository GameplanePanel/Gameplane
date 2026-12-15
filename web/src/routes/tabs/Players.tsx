import { useResourceClient, useResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { useId, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronRight,
  RotateCw,
  UserMinus,
  UserPlus,
  Ban,
  Undo2,
  ListChecks,
  ShieldCheck,
} from "lucide-react";

import { Button, Input } from "@heroui/react";
import { StatCard } from "@/components/ui/StatCard";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { errorTextIntl } from "@/lib/errors";
import { usePlayerData, targetLifetime } from "./usePlayerData";

import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";

interface ModResp {
  ok: boolean;
  raw?: string;
}

type Action = "kick" | "ban";

// Lowercase verbs shown in the status line after a moderation or whitelist action.
const ACTION_WORDS: Record<Action | "unban" | "add" | "remove", MessageDescriptor> = defineMessages({
  kick: { id: "web.routes.tabs.players.action_kick", defaultMessage: "kick", description: "Players: lowercase verb for the kick action, shown in the status line" },
  ban: { id: "web.routes.tabs.players.action_ban", defaultMessage: "ban", description: "Players: lowercase verb for the ban action, shown in the status line" },
  unban: { id: "web.routes.tabs.players.action_unban", defaultMessage: "unban", description: "Players: lowercase verb for the unban action, shown in the status line" },
  add: { id: "web.routes.tabs.players.action_add", defaultMessage: "add", description: "Players: lowercase verb for adding a player to the whitelist, shown in the status line" },
  remove: { id: "web.routes.tabs.players.action_remove", defaultMessage: "remove", description: "Players: lowercase verb for removing a player from the whitelist, shown in the status line" },
});

const PLAYERS_TEXT = defineMessages({
  unavailable: { id: "web.routes.tabs.players.unavailable", defaultMessage: "Player information is unavailable.", description: "Players: shown when live player information could not be loaded" },
  empty_value: { id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" },
  operators: { id: "web.routes.tabs.players.operators", defaultMessage: "Operators", description: "Players: stat label and heading for the read-only configured operator list" },
});

export function PlayersTab({ name, ns }: { name: string; ns?: string }) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const { Players: PlayersAPI } = resourceClient;
  const qc = useQueryClient();
  const [pending, setPending] = useState<{ player: string; label: string; target?: string; action: Action; issued?: number } | null>(null);
  const [reason, setReason] = useState("");
  const [showBanned, setShowBanned] = useState(false);
  const [showWhitelist, setShowWhitelist] = useState(false);
  const [showOperators, setShowOperators] = useState(true);
  const operatorsRegionId = useId();
  const [wlName, setWlName] = useState("");
  const [status, setStatus] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  const {
    projected, data, caps, identities, mayCount, mayRoster, rows, snapshotError, snapshotIssued,
    currentRoster, currentBanList, currentWhitelist, banned, bannedFetching, bannedFailed,
    mayUnban, maySeeBanDetails, whitelist, whitelistFetching, whitelistFailed, mayAdd, mayRemove,
    hasOperators, operators, operatorsError, refreshing, refreshPlayers,
  } = usePlayerData(resourceTarget);
  const online = data?.online ?? -1, max = data?.max ?? -1;
  const canSelect = (reference?: string) => projected && !!reference;
  // A refresh can mint a new reference for the same label. Never silently
  // transfer a confirmation to another connection with that display name.
  const pendingVisible = pending && caps[pending.action] && (!projected || (
    snapshotIssued !== undefined && pending.issued !== undefined && snapshotIssued - pending.issued < targetLifetime &&
    rows.some(row => row.id === pending.player && row.label === pending.label && !!row.targets?.["players." + pending.action])
  ));
  if (pending && !pendingVisible) {
    setPending(null);
    setReason("");
  }

  const moderate = useMutation<ModResp, unknown, { action: Action | "unban"; player: string; target:string; reason?: string }>({
    mutationFn: (vars) =>
      PlayersAPI.moderate(name, vars.action, {
        target: vars.target,
        ...(vars.reason ? { reason: vars.reason } : {}),
      }, ns),
    onSuccess: (resp, vars) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setPending(null);
      setReason("");
      setStatus({
        kind: "ok",
        text: !projected && resp.raw ? truncate(resp.raw, 200) : intl.formatMessage({ id: "web.routes.tabs.players.action_player_ok", defaultMessage: "{action} {player} ok", description: "Players: status line after a moderation action succeeds; {action} is the action verb, {player} the player name" }, { action: intl.formatMessage(ACTION_WORDS[vars.action]), player: vars.player }),
      });
      return Promise.all([
        qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "players", name) }),
        qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "banned", name) }),
      ]);
    },
    onError: (err) => setStatus({ kind: "err", text: errMsg(err, intl) }),
  });

  const whitelistMut = useMutation<ModResp, unknown, { op: "add" | "remove"; player: string; target?:string }>({
    mutationFn: (vars) =>
      vars.op === "add"
        ? PlayersAPI.whitelistAdd(name, vars.player, ns)
        : PlayersAPI.whitelistRemove(name, vars.player, ns, vars.target),
    onSuccess: (resp, vars) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setWlName("");
      setStatus({
        kind: "ok",
        text: !projected && resp.raw ? truncate(resp.raw, 200) : intl.formatMessage({ id: "web.routes.tabs.players.whitelist_player_ok", defaultMessage: "whitelist {op} {player} ok", description: "Players: status line after a whitelist change succeeds; {op} is add or remove, {player} the player name" }, { op: intl.formatMessage(ACTION_WORDS[vars.op]), player: vars.player }),
      });
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "whitelist", name) });
    },
    onError: (err) => setStatus({ kind: "err", text: errMsg(err, intl) }),
  });

  const noModeration = data && !data.capabilities?.kick && !data.capabilities?.ban && !caps.bans && !caps.whitelist;

  return (
    <div className="space-y-6 p-6">
      <div className={cn("grid grid-cols-2 gap-3", hasOperators
        ? caps.whitelist && caps.bans ? "sm:grid-cols-4" : caps.whitelist || caps.bans ? "sm:grid-cols-3" : "sm:grid-cols-2"
        : "sm:grid-cols-3")}>
        {mayCount && <StatCard
          label={intl.formatMessage({ id: "web.routes.tabs.players.online", defaultMessage: "Online", description: "Players tab: stat card label for the number of online players; keep it short" })}
          value={data && online >= 0 ? (max >= 0 ? intl.formatMessage({ id: "web.routes.tabs.players.online_of_max", defaultMessage: "{online} / {max}", description: "Players: online player count against the server maximum; {online} is the current count, {max} the maximum" }, { online: String(online), max: String(max) }) : String(online)) : intl.formatMessage(PLAYERS_TEXT.empty_value)}
          accent="success"
        />}
        {caps.whitelist && (
          <StatCard label={intl.formatMessage({ id: "web.routes.tabs.players.whitelisted", defaultMessage: "Whitelisted", description: "Players tab: stat card label for the number of whitelisted players; shown only when the game supports a whitelist" })} value={whitelist?.length ?? intl.formatMessage(PLAYERS_TEXT.empty_value)} accent="primary" />
        )}
        {caps.bans && (
          <StatCard label={intl.formatMessage({ id: "web.routes.tabs.players.banned", defaultMessage: "Banned", description: "Players tab: stat card label for banned players and heading of the collapsible banned list, followed by a count; keep it short" })} value={banned?.length ?? intl.formatMessage(PLAYERS_TEXT.empty_value)} accent="danger" />
        )}
        {hasOperators && (
          <StatCard label={intl.formatMessage(PLAYERS_TEXT.operators)} value={operators?.length ?? intl.formatMessage(PLAYERS_TEXT.empty_value)} accent="warning" />
        )}
      </div>

      <header className="flex items-center justify-between">
        {mayCount && <h2 className="text-sm text-muted">
          {data
            ? online < 0
              ? intl.formatMessage({ id: "web.routes.tabs.players.count_unknown", defaultMessage: "Player count unknown", description: "Players: heading when the online player count is unknown" })
              : max >= 0
                ? intl.formatMessage({ id: "web.routes.tabs.players.online_of_max_heading", defaultMessage: "{online} / {max} online", description: "Players: heading with the online count and the player slot limit; {online} is the number of players online and {max} the slot limit" }, { online: online, max: max })
                : intl.formatMessage({ id: "web.routes.tabs.players.online_count", defaultMessage: "{online} online", description: "Players: heading with the online player count; {online} is the number of players online" }, { online: online })
            : snapshotError
              ? intl.formatMessage(PLAYERS_TEXT.unavailable)
              : intl.formatMessage({ id: "web.routes.tabs.players.loading", defaultMessage: "Loading…", description: "Players: shown while the player list is loading" })}
        </h2>}
        <Button
          isIconOnly
          variant="ghost"
          size="sm"
          onClick={refreshPlayers}
          isDisabled={refreshing}
          aria-label={intl.formatMessage({ id: "web.routes.tabs.players.refresh_players", defaultMessage: "Refresh players", description: "Players tab: icon-only button that reloads the player list; read by screen readers; keep it short" })}
        >
          <span title={intl.formatMessage({ id: "web.routes.tabs.players.refresh", defaultMessage: "Refresh", description: "Players tab: tooltip on the refresh icon, same action as the Refresh players button" })}>
            <RotateCw className={cn("h-4 w-4", refreshing && "animate-spin")} />
          </span>
        </Button>
      </header>

      {((!mayCount && snapshotError) || whitelistFailed || bannedFailed) && <ErrorBanner err={intl.formatMessage(PLAYERS_TEXT.unavailable)} />}
      {status && status.kind === "err" && (
        <ErrorBanner
          err={status.text}
          onDismiss={() => setStatus(null)}
        />
      )}
      {status && status.kind === "ok" && (
        <div className="flex items-start justify-between gap-3 rounded border border-border bg-surface/30 px-3 py-2 text-sm">
          <span className="font-mono">{status.text}</span>
          <button onClick={() => setStatus(null)} className="text-xs text-muted hover:text-fg">{intl.formatMessage({ id: "web.routes.tabs.players.dismiss", defaultMessage: "dismiss", description: "Players tab: small text button that closes the result message; keep it short" })}</button>
        </div>
      )}

      {!projected && noModeration && (
        <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.player_moderation_isn_t_supported_for", defaultMessage: "Player moderation isn't supported for this game.", description: "Players tab: text shown when this game does not support player moderation such as bans" })}</p>
      )}

      <ul className="grid gap-1 md:grid-cols-2 lg:grid-cols-3">
        {rows.map((r, index) => (
          <li
            key={`${r.id}-${index}`}
            className="flex items-center justify-between gap-2 rounded border border-border bg-surface/30 px-3 py-2 font-mono text-sm"
          >
            <div className="flex min-w-0 items-center gap-3">
              <span className={cn("truncate", !r.named && "text-muted")}>{r.label}</span>
              {r.faction && (
                <span className="rounded-full bg-accent/10 px-2 py-0.5 font-sans text-xs text-accent">{r.faction}</span>
              )}
            </div>
            {(caps.kick || caps.ban) && (
              <div className="flex items-center gap-1">
                {caps.kick && canSelect(r.targets?.["players.kick"]) && (
                  <Button
                    isIconOnly
                    variant="ghost"
                    size="sm"
                    isDisabled={moderate.isPending} aria-label={intl.formatMessage({ id: "web.routes.tabs.players.kick", defaultMessage: "Kick", description: "Players: verb for kicking a player (button label and confirm dialog)" })}
                    onClick={() => {
                      if (!currentRoster()) return;
                      setPending({ player: r.id, label: r.label, target: r.targets?.["players.kick"], action: "kick", issued: snapshotIssued });
                      setReason("");
                    }}
                  >
                    <span title={intl.formatMessage({ id: "web.routes.tabs.players.kick", defaultMessage: "Kick", description: "Players: verb for kicking a player (button label and confirm dialog)" })}>
                      <UserMinus className="h-4 w-4" />
                    </span>
                  </Button>
                )}
                {caps.ban && canSelect(r.targets?.["players.ban"]) && (
                  <Button
                    isIconOnly
                    variant="ghost"
                    size="sm"
                    isDisabled={moderate.isPending} aria-label={intl.formatMessage({ id: "web.routes.tabs.players.ban_player_aria", defaultMessage: "Ban {player}", description: "Players: aria-label of the ban button on a player row; {player} is the player name" }, { player: r.label })}
                    onClick={() => {
                      if (!currentRoster()) return;
                      setPending({ player: r.id, label: r.label, target: r.targets?.["players.ban"], action: "ban", issued: snapshotIssued });
                      setReason("");
                    }}
                  >
                    <span title={intl.formatMessage({ id: "web.routes.tabs.players.ban", defaultMessage: "Ban", description: "Players: verb for banning a player (label and confirm dialog)" })}>
                      <Ban className="h-4 w-4" />
                    </span>
                  </Button>
                )}
              </div>
            )}
          </li>
        ))}
        {mayRoster && data && rows.length === 0 && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.nobody_online", defaultMessage: "Nobody online.", description: "Players tab: empty-state text in the player list when nobody is online" })}</p>}
      </ul>

      {pending && pendingVisible && (
        <ConfirmAction
          player={pending.label}
          playerId={pending.player}
          action={pending.action}
          reason={reason}
          onReasonChange={setReason}
          submitting={moderate.isPending}
          onCancel={() => {
            setPending(null);
            setReason("");
          }}
          onConfirm={() => {
            if (!pending.target || !currentRoster(pending.issued)) {
              setPending(null);
              setReason("");
              return;
            }
            moderate.mutate({
              action: pending.action,
              player:pending.player,target:pending.target,
              reason: reason.trim() || undefined,
            });
          }}
        />
      )}

      {hasOperators && (
        <section>
          <button
            onClick={() => setShowOperators((value) => !value)}
            aria-expanded={showOperators}
            aria-controls={operatorsRegionId}
            className="flex items-center gap-1 text-sm text-muted hover:text-fg"
          >
            {showOperators ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
            <ShieldCheck className="h-4 w-4" /> {intl.formatMessage(PLAYERS_TEXT.operators)} {operators ? intl.formatMessage({ id: "web.routes.tabs.players.count_in_parens", defaultMessage: "({count})", description: "Players: entry count shown in parentheses after a list heading; {count} is the number of entries" }, { count: operators.length }) : ""}
          </button>
          {showOperators && (
            <div id={operatorsRegionId} role="region" aria-label={intl.formatMessage(PLAYERS_TEXT.operators)} className="mt-2 space-y-2">
              {operatorsError ? (
                <ErrorBanner err={intl.formatMessage({ id: "web.routes.tabs.players.operators_unavailable", defaultMessage: "Could not load operators. Refresh to try again.", description: "Players: error when the configured operator list cannot be read" })} />
              ) : operators ? (
                operators.length === 0 ? (
                  <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.no_operators", defaultMessage: "No operators configured.", description: "Players: empty state for the configured operator list" })}</p>
                ) : (
                  <ul className="grid gap-2 md:grid-cols-2 lg:grid-cols-3">
                    {operators.map((operator, index) => (
                      <li key={`${operator.uuid ?? operator.name}-${index}`} className="min-w-0 rounded border border-border bg-surface/30 px-3 py-2 font-mono text-sm">
                        <div className="break-all">{operator.name.trim() || (identities && operator.uuid)}</div>
                        {identities && operator.name.trim() && operator.uuid && <div className="mt-1 break-all text-xs text-muted">{operator.uuid}</div>}
                      </li>
                    ))}
                  </ul>
                )
              ) : (
                <p role="status" className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.loading_operators", defaultMessage: "Loading operators…", description: "Players: loading state for the configured operator list" })}</p>
              )}
            </div>
          )}
        </section>
      )}

      {caps.whitelist && (
        <section>
          <button
            onClick={() => setShowWhitelist((v) => !v)}
            className="flex items-center gap-1 text-sm text-muted hover:text-fg"
          >
            {showWhitelist ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
            <ListChecks className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.players.whitelist", defaultMessage: "Whitelist", description: "Players tab: collapsible heading of the whitelist section; the count in brackets follows when the list is loaded" })} {whitelist ? intl.formatMessage({ id: "web.routes.tabs.players.count_in_parens", defaultMessage: "({count})", description: "Players: entry count shown in parentheses after a list heading; {count} is the number of entries" }, { count: whitelist.length }) : ""}
          </button>
          {showWhitelist && (
            <div className="mt-2 space-y-2">
              {mayAdd && <form
                className="flex items-center gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  const n = wlName.trim();
                  if (mayAdd && n && !whitelistMut.isPending && currentWhitelist()) whitelistMut.mutate({ op: "add", player: n });
                }}
              >
                <Input
                  className="flex-1"
                  placeholder={intl.formatMessage({ id: "web.routes.tabs.players.add_player_to_whitelist", defaultMessage: "Add player to whitelist…", description: "Players tab: placeholder in the box used to add a player name to the whitelist" })}
                  value={wlName}
                  onChange={(e) => setWlName(e.target.value)}
                  maxLength={32}
                />
                <Button
                  size="sm"
                  type="submit"
                  isDisabled={!mayAdd || !wlName.trim() || whitelistMut.isPending}
                  variant="primary"
                >
                  <UserPlus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.players.add", defaultMessage: "Add", description: "Players tab: button that adds the typed player name to the whitelist; keep it short" })}</Button>
              </form>}
              {whitelistFetching && !whitelist && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.loading", defaultMessage: "Loading…", description: "Players: shown while the player list is loading" })}</p>}
              {whitelist?.map((w, index) => (
                <div
                  key={JSON.stringify([index,w.name])}
                  className="flex items-center justify-between gap-2 rounded border border-border bg-surface/30 px-3 py-2 font-mono text-sm"
                >
                  <span className="truncate">{w.displayName}</span>
                  {mayRemove && canSelect(w.targets?.["allowlist.remove"]) && <Button
                    isIconOnly
                    variant="ghost"
                    size="sm"
                    aria-label={intl.formatMessage({ id: "web.routes.tabs.players.remove_from_whitelist_aria", defaultMessage: "Remove {player} from whitelist", description: "Players: aria-label of the button removing a player from the whitelist; {player} is the player name" }, { player: w.displayName })}
                    isDisabled={whitelistFetching || whitelistMut.isPending}
                    onClick={() => {
                      const target = w.targets?.["allowlist.remove"];
                      if (target && currentWhitelist()) whitelistMut.mutate({op:"remove", player:w.displayName, target});
                    }}
                  >
                    <span title={intl.formatMessage({ id: "web.routes.tabs.players.remove_from_whitelist", defaultMessage: "Remove from whitelist", description: "Players tab: tooltip on the icon button that removes a player from the whitelist; the same action is named in the button's accessible label" })}>
                      <UserMinus className="h-4 w-4" />
                    </span>
                  </Button>}
                </div>
              ))}
              {whitelist?.length === 0 && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.whitelist_is_empty", defaultMessage: "Whitelist is empty.", description: "Players tab: empty-state text in the whitelist section when no player is whitelisted" })}</p>}
            </div>
          )}
        </section>
      )}

      {caps.bans && (
        <section>
          <button
            onClick={() => setShowBanned((v) => !v)}
            className="flex items-center gap-1 text-sm text-muted hover:text-fg"
          >
            {showBanned ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}{intl.formatMessage({ id: "web.routes.tabs.players.banned", defaultMessage: "Banned", description: "Players tab: stat card label for banned players and heading of the collapsible banned list, followed by a count; keep it short" })} {banned ? intl.formatMessage({ id: "web.routes.tabs.players.count_in_parens", defaultMessage: "({count})", description: "Players: entry count shown in parentheses after a list heading; {count} is the number of entries" }, { count: banned.length }) : ""}
          </button>
          {showBanned && (
            <div className="mt-2 space-y-1">
              {bannedFetching && !banned && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.loading", defaultMessage: "Loading…", description: "Players: shown while the player list is loading" })}</p>}
              {banned?.map((b,index) => (
                <div
                  key={JSON.stringify([index,b.name])}
                  className="flex items-center justify-between gap-2 rounded border border-border bg-surface/30 px-3 py-2 text-sm"
                >
                  <div className="min-w-0 flex-1">
                    <div className="font-mono">{b.name}</div>
                    {maySeeBanDetails && (b.reason || b.source) && (
                      <div className="truncate text-xs text-muted">
                        {b.source && <span>{intl.formatMessage({ id: "web.routes.tabs.players.by_source", defaultMessage: "by {source}", description: "Players: source of a ban shown under the player; {source} is who issued the ban" }, { source: b.source })}</span>}
                        {b.source && b.reason && <span> {intl.formatMessage({ id: "web.routes.tabs.players.source_reason_separator", defaultMessage: "·", description: "Players: separator between the ban source and the ban reason" })} </span>}
                        {b.reason && <span>{b.reason}</span>}
                      </div>
                    )}
                  </div>
                  {mayUnban && canSelect(b.targets?.["players.unban"]) && <Button
                    size="sm"
                    variant="ghost"
                    aria-label={intl.formatMessage({ id: "web.routes.tabs.players.unban_player_aria", defaultMessage: "Unban {player}", description: "Players: aria-label of the unban button on a banned player row; {player} is the player name" }, { player: b.name })}
                    isDisabled={bannedFetching || moderate.isPending}
                    onClick={() => {
                      const target = b.targets?.["players.unban"];
                      if (target && currentBanList()) moderate.mutate({action:"unban", player:b.name, target});
                    }}
                  >
                    <span title={intl.formatMessage({ id: "web.routes.tabs.players.unban", defaultMessage: "Unban", description: "Players tab: row button that lifts a ban on one player; the text is also its accessible label with the player name; keep it short" })}>
                      <Undo2 className="h-4 w-4" />
                    </span> {intl.formatMessage({ id: "web.routes.tabs.players.unban", defaultMessage: "Unban", description: "Players tab: row button that lifts a ban on one player; the text is also its accessible label with the player name; keep it short" })}</Button>}
                </div>
              ))}
              {banned?.length === 0 && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.players.nobody_is_banned", defaultMessage: "Nobody is banned.", description: "Players tab: empty-state text in the banned section when no player is banned" })}</p>}
            </div>
          )}
        </section>
      )}
    </div>
  );
}

function ConfirmAction({
  player,
  playerId,
  action,
  reason,
  onReasonChange,
  onConfirm,
  onCancel,
  submitting,
}: {
  player: string;
  playerId: string;
  action: Action;
  reason: string;
  onReasonChange: (v: string) => void;
  onConfirm: () => void;
  onCancel: () => void;
  submitting: boolean;
}) {
  const intl = useOptionalIntl();
  const verb = action === "kick"
    ? intl.formatMessage({ id: "web.routes.tabs.players.kick", defaultMessage: "Kick", description: "Players: verb for kicking a player (button label and confirm dialog)" })
    : intl.formatMessage({ id: "web.routes.tabs.players.ban", defaultMessage: "Ban", description: "Players: verb for banning a player (label and confirm dialog)" });
  const verbing = action === "kick"
    ? intl.formatMessage({ id: "web.routes.tabs.players.kicking", defaultMessage: "Kicking", description: "Players: progress verb shown while kicking a player" })
    : intl.formatMessage({ id: "web.routes.tabs.players.banning", defaultMessage: "Banning", description: "Players: progress verb shown while banning a player" });
  return (
    <div className="rounded border border-border bg-surface/50 p-4">
      <p className="text-sm text-foreground">
        {verb} <span className="font-mono">{player}</span>
        {playerId !== player && <> {intl.formatMessage({ id: "web.routes.tabs.players.player_id_in_parens", defaultMessage: "({playerId})", description: "Players: player ID shown in parentheses after the player name; {playerId} is the ID element" }, { playerId: <span className="font-mono">{playerId}</span> })}</>}
        {intl.formatMessage({ id: "web.routes.tabs.players.question_mark", defaultMessage: "?", description: "Players: question mark that ends the confirm sentence" })}
      </p>
      <Input
        className="mt-3"
        placeholder={intl.formatMessage({ id: "web.routes.tabs.players.reason_optional_max_256_chars", defaultMessage: "Reason (optional, max 256 chars)", description: "Players tab: placeholder in the reason box of the kick or ban confirmation, saying the reason is optional and limited to 256 characters" })}
        value={reason}
        onChange={(e) => onReasonChange(e.target.value)}
        maxLength={256}
        autoFocus
      />
      <div className="mt-3 flex items-center justify-end gap-2">
        <Button
          variant="ghost"
          size="sm"
          onClick={onCancel}
          isDisabled={submitting}
        >{intl.formatMessage({ id: "web.routes.tabs.players.cancel", defaultMessage: "Cancel", description: "Players tab: button that closes the kick or ban confirmation without acting; keep it short" })}</Button>
        <Button
          size="sm"
          variant="primary"
          onClick={onConfirm}
          isDisabled={submitting}
        >
          {submitting ? intl.formatMessage({ id: "web.routes.tabs.players.verbing_ellipsis", defaultMessage: "{verbing}…", description: "Players: confirm button label while the action runs; {verbing} is the progress verb Kicking or Banning" }, { verbing }) : verb}
        </Button>
      </div>
    </div>
  );
}

function truncate(s: string, n: number): string {
  return s.length <= n ? s : s.slice(0, n) + "…";
}

function errMsg(err: unknown, intl: IntlShape): string {
  return errorTextIntl(intl, err, intl.formatMessage({ id: "web.routes.tabs.players.action_failed", defaultMessage: "action failed", description: "Players: error shown when a player action fails and the error has no message" }));
}
