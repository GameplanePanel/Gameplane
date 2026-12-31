import { lazy, Suspense, useState, useEffect, useRef } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, Tab, Tabs } from "@heroui/react";
import {
  AlertTriangle,
  Loader2,
  Play,
  RotateCw,
  Square,
  Sunrise,
  Terminal,
} from "lucide-react";
import { createResourceClient, type LifecycleVerb } from "@/lib/endpoints";
import { useGameCodes } from "@/lib/useGameCodes";
import { useServerActionDecisions } from "@/lib/useServerActionDecisions";
import { accessReadRetry } from "@/lib/queryClient";
import { useServerCapabilities } from "@/lib/useServerCapabilities";
import { fileRequest } from "./tabs/fileActionPreview";
import { serverHasMods, serverHasModpacks } from "@/lib/capabilities";
import { can as hasPanelPermission, identityDenied, useMe } from "@/lib/auth";
import { PhaseChip } from "@/components/ui/PhaseChip";
import { GameIcon } from "@/components/ui/GameIcon";
import { capitalize, formatUptime, ignoreRejection } from "@/lib/utils";
import { ModuleNotesNotice } from "@/components/server/ModuleNotesNotice";
import { ServerActionsMenu } from "@/components/server/ServerActionsMenu";
import { CaptureWidget } from "@/components/CaptureWidget";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { ResourceTargetProvider, useResourceClient, useResourceTarget, useResourceAccess, hasServerAction, resourceKey, serverLink, type ResourceTarget, type ServerAccessResponse } from "@/lib/resourceTarget";
import { createRequestClient } from "@/lib/api";
import { ErrorCard } from "@/components/ui/ErrorCard";
import {ServerMembers} from "@/components/access/ServerMembers";
import { LoadingCard } from "@/components/ui/LoadingCard";

import { OverviewTab } from "./tabs/Overview";
import { LogsTab } from "./tabs/Logs";
import { ModsTab } from "./tabs/Mods";
import { ModpacksTab } from "./tabs/Modpacks";
import { PlayersTab } from "./tabs/Players";
import { BackupsTab } from "./tabs/Backups";
import { SettingsTab } from "./tabs/Settings";
import { useOptionalIntl } from "@/lib/i18n/format";
import { conditionMessageText } from "@/lib/i18n/conditionMessage";
import { defineMessages, type MessageDescriptor } from "react-intl";

// Console (xterm) and Files (Monaco) bring in heavy vendor deps; load on demand.
const ConsoleTab = lazy(() =>
  import("./tabs/Console").then((m) => ({ default: m.ConsoleTab })),
);
const FilesTab = lazy(() =>
  import("./tabs/Files").then((m) => ({ default: m.FilesTab })),
);

type TabKey =
  | "overview" | "console" | "logs" | "files" | "mods" | "modpacks" | "players" | "backups" | "capture" | "access" | "settings";

const TAB_LABELS = defineMessages({
  overview: { id: "web.routes.server_detail.tab_overview", defaultMessage: "Overview", description: "Server detail: label of the Overview tab" },
  console: { id: "web.routes.server_detail.tab_console", defaultMessage: "Console", description: "Server detail: label of the Console tab" },
  logs: { id: "web.routes.server_detail.tab_logs", defaultMessage: "Logs", description: "Server detail: label of the Logs tab" },
  files: { id: "web.routes.server_detail.tab_files", defaultMessage: "Files", description: "Server detail: label of the Files tab" },
  mods: { id: "web.routes.server_detail.tab_mods", defaultMessage: "Mods", description: "Server detail: label of the Mods tab" },
  modpacks: { id: "web.routes.server_detail.tab_modpacks", defaultMessage: "Modpacks", description: "Server detail: label of the Modpacks tab" },
  players: { id: "web.routes.server_detail.tab_players", defaultMessage: "Players", description: "Server detail: label of the Players tab" },
  backups: { id: "web.routes.server_detail.tab_backups", defaultMessage: "Backups", description: "Server detail: label of the Backups tab" },
  capture: { id: "web.routes.server_detail.tab_capture", defaultMessage: "Capture", description: "Server detail: label of the Capture tab" },
  access: { id: "web.routes.server_detail.tab_access", defaultMessage: "Access", description: "Server detail: label of the Access tab" },
  settings: { id: "web.routes.server_detail.tab_settings", defaultMessage: "Settings", description: "Server detail: label of the Settings tab" },
});

const tabs: Array<{ key: TabKey; label: MessageDescriptor }> = [
  { key: "overview", label: TAB_LABELS.overview },
  { key: "console",  label: TAB_LABELS.console },
  { key: "logs",     label: TAB_LABELS.logs },
  { key: "files",    label: TAB_LABELS.files },
  { key: "mods",     label: TAB_LABELS.mods },
  { key: "modpacks", label: TAB_LABELS.modpacks },
  { key: "players",  label: TAB_LABELS.players },
  { key: "backups",  label: TAB_LABELS.backups },
  { key: "capture",  label: TAB_LABELS.capture },
  {key:"access",label:TAB_LABELS.access},
  { key: "settings", label: TAB_LABELS.settings },
];

export function ServerDetailPage() {
  const { name } = useParams({ from: "/app-layout/servers/$name" });
  const { ns, cluster = "local", file, access, uid, tab } = useSearch({ from: "/app-layout/servers/$name" });
  return <ResolveServerDetail key={JSON.stringify([cluster, ns, name, access, uid, tab])} target={{ cluster, namespace: ns, name }} file={file} openMembers={access==="members"} openEvents={tab === "events"} openPolicy={tab === "scheduled-backups" && !!uid} expectedUid={uid} />;
}

function ResolveServerDetail({ target, file, openMembers, openEvents, openPolicy, expectedUid }: { target: ResourceTarget; file?: string; openMembers?:boolean; openEvents?:boolean; openPolicy?:boolean; expectedUid?:string }) {
  const intl = useOptionalIntl();
  const navigate = useNavigate();
  const server = useQuery({
    queryKey: resourceKey(target, "server"),
    ...accessReadRetry,
    queryFn: ({ signal }) => createResourceClient({ ...target, uid: expectedUid }, signal).Servers.get(target.name, target.namespace),
    refetchOnMount: "always",
  });
  // The live detail key follows a name across replacements. A cached row and
  // its old controls cannot authorize a new visit, even within staleTime.
  const current = server.isSuccess && server.isFetchedAfterMount;
  const meta = current ? server.data?.metadata : undefined;
  const resolved = { ...target, namespace: meta?.namespace, uid: meta?.uid };
  const identified = !!meta?.uid && !!meta.namespace && meta.name === target.name &&
    (!target.namespace || meta.namespace === target.namespace);
  const selected = identified && (!expectedUid || expectedUid === meta.uid);
  const access = useQuery({
    queryKey: resourceKey(resolved, "access"),
    ...accessReadRetry,
    queryFn: ({ signal }) => createRequestClient(resolved, signal).api<ServerAccessResponse>(
      `/servers/${encodeURIComponent(target.name)}/access`,
    ),
    enabled: selected,
    refetchOnMount: "always",
    staleTime: 0,
    refetchInterval: 5_000,
  });
  useEffect(() => {
    if (!target.namespace && selected) {
      const link = serverLink({ cluster: target.cluster, name: target.name, namespace: resolved.namespace, uid: resolved.uid });
      void navigate({ ...link, search: { ...link.search, file, access: openMembers ? "members" : undefined, tab: openEvents ? "events" : openPolicy ? "scheduled-backups" : undefined }, replace: true });
    }
  }, [target.cluster, target.namespace, target.name, selected, resolved.namespace, resolved.uid, navigate, file, openMembers, openEvents, openPolicy]);
  const retry = () => {
    void server.refetch();
    if (selected) void access.refetch();
  };
  if ((server.isFetchedAfterMount && server.error) || (selected && access.isFetchedAfterMount && access.error)) return <div className="p-6"><ErrorCard message={intl.formatMessage({ id: "web.routes.server_detail.this_server_could_not_be_loaded_at_its", defaultMessage: "This server could not be loaded at its recorded cluster. Check your access and the site's connection.", description: "Server detail: error card shown when the server or the user's access to it cannot be loaded at its recorded cluster; a retry button is on the card" })} onRetry={retry} /></div>;
  if (identified && !selected) return <ErrorCard message={intl.formatMessage({id:"web.access.uid_changed",defaultMessage:"This server identity has changed. Refresh the assignment before continuing.",description:"A saved server access link references a different UID"})}/>;
  const authorized = access.data?.target;
  if ((current && !identified) || (selected && access.isFetchedAfterMount && (
      authorized?.cluster !== resolved.cluster || authorized.namespace !== resolved.namespace ||
      authorized.name !== resolved.name || authorized.uid !== resolved.uid))) {
    return <div className="p-6"><ErrorCard message={intl.formatMessage({ id: "web.routes.server_detail.this_server_changed_while_it_was_being", defaultMessage: "This server changed while it was being loaded. Reload its current identity before continuing.", description: "Server detail: error card shown when the server's identity no longer matches the one the link was for; asks the user to reload its current identity" })} onRetry={retry} /></div>;
  }
  if (!selected || !access.isFetchedAfterMount || !access.data) return <div className="p-6"><LoadingCard message={intl.formatMessage({ id: "web.routes.server_detail.loading_server", defaultMessage: "Loading server…", description: "Server detail: loading text shown while the server and the user's access to it are being fetched" })} /></div>;
  // Missing actions must not select a child component’s legacy permission
  // fallback. Preserve only separately verified membership and owner flags.
  const verified = Array.isArray(access.data.availableActions) ? access.data : {
    ...access.data, availableActions: access.data.canViewMembers ? ["members.view"] : [],
  };
  return (
    <ResourceTargetProvider target={resolved} access={verified}>
      <ServerDetailView key={JSON.stringify(resourceKey(resolved))} lookupTarget={target} file={file} openMembers={openMembers} openEvents={openEvents}
        openPolicy={!!openPolicy && verified.fullSettings && verified.canWrite && hasServerAction(verified,"schedules.view")} />
    </ResourceTargetProvider>
  );
}

function ServerDetailView({ lookupTarget, file, openMembers, openEvents, openPolicy }: { lookupTarget: ResourceTarget; file?: string; openMembers?:boolean; openEvents?:boolean; openPolicy?:boolean }) {
  const intl = useOptionalIntl();
  const target = useResourceTarget(lookupTarget);
  const clusterId = target.cluster;
  const name = target.name;
  const ns = target.namespace;
  const client = useResourceClient();
  const { Servers } = client;
  const access = useResourceAccess();
  const [localTab, setTab] = useState<TabKey>(openMembers ? "access" : openPolicy ? "settings" : "overview");
  const [openScheduledBackups, setOpenScheduledBackups] = useState(openPolicy === true);
  const requestedTab = file !== undefined ? "files" : localTab;
  const [settingsDirty, setSettingsDirty] = useState(false);
  const qc = useQueryClient();
  const nav = useNavigate();
  function navigateFile(path?: string) {
    const link = serverLink(target);
    void nav({ ...link, search: { ...link.search, file: path } });
  }
  function selectTab(next: TabKey) {
    setOpenScheduledBackups(false);
    setTab(next);
    if (next === "files" && file === undefined) navigateFile("/");
    else if (next !== "files" && file !== undefined) navigateFile();
  }
  const identity = useMe();
  const me = identityDenied(identity.error) ? undefined : identity.data;

  const { data: gs } = useQuery({
    queryKey: resourceKey(lookupTarget, "server"),
    ...accessReadRetry,
    queryFn: ({ signal }) => client.withSignal(signal).Servers.get(name, ns),
    refetchInterval: settingsDirty ? false : 5_000,
  });

  const templateName = gs?.spec.templateRef.name;
  const template = useQuery({
    queryKey: resourceKey(target, "template", templateName, access?.availableActions, gs?.status?.templateRevision?.effective),
    queryFn: ({ signal }) => client.withSignal(signal).Servers.effectiveTemplate(name, ns),
    enabled: !!templateName,
    refetchInterval: ["overview","logs"].includes(requestedTab) ? 10_000 : false,
    retry: false,
  });
  const tmpl = template.isError ? undefined : template.data;

  const catalogVisible = hasPanelPermission(me, "templates:read", "*", clusterId);
  const { gameCodes } = useGameCodes(clusterId, catalogVisible);
  const directFile = file && !file.endsWith("/") && hasServerAction(access, "files.read", false) ? file : undefined;
  const directFileAccess = useServerActionDecisions(target, directFile ? { read: fileRequest("read", directFile, "file") } : {});

  const act = useMutation({
    mutationFn: (verb: LifecycleVerb) => Servers.lifecycle(name, verb, ns, clusterId),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: resourceKey(lookupTarget, "server") });
      await qc.invalidateQueries({ queryKey: ["fleet"] });
    },
  });

  const phase = gs?.status?.phase;
  // The operator's derivePhase reports Stopping (not Suspended) for the
  // whole graceful-drain window even after status.idle.asleep flips true —
  // players may still be connected. Excluding Stopping keeps the badge
  // honest and keeps the Wake button from appearing on a server that is
  // still shutting down, not actually asleep yet.
  const asleep = gs?.status?.idle?.asleep === true && phase !== "Stopping";
  const running = phase === "Running";
  // While provisioning, the operator refines the Progressing condition
  // with what the pod is doing (pulling image, installing server files,
  // waiting for the agent) — surface it under the phase badge.
  const provisioning = phase === "Starting" || phase === "Pending";
  const progressMessage = conditionMessageText(
    intl,
    gs?.status?.conditions?.find((c) => c.type === "Progressing"),
    gs?.status?.conditionArgs,
  );
  // When startup terminally fails the operator sets phase=Failed and puts
  // the reason on the Ready condition (image pull, crash-loop, exit). Both
  // the operator's escalation and a build-error setPhase write Ready, so
  // read the failure message from there.
  const failed = phase === "Failed";
  const failureMessage = conditionMessageText(
    intl,
    gs?.status?.conditions?.find((c) => c.type === "Ready"),
    gs?.status?.conditionArgs,
  );
  // A removed Backup can leave the game with autosave off. The operator keeps
  // retrying save-on and holds RecoveryIntervention=True until it is
  // confirmed, so tell the owner on every tab while it lasts.
  const autosaveRecovery = gs?.status?.conditions?.find(
    (c) => c.type === "RecoveryIntervention" && c.status === "True" && c.reason === "OrphanBackupRecoveryPending",
  );
  // An idle server must wake through :wake to clear its sleep marker.
  const canStart = (phase === "Stopped" || phase === "Suspended" || phase === "Failed") && !asleep;
  const version = gs?.status?.agent?.gameVersion;
  const uptime = formatUptime(gs?.status?.startedAt, intl);

  const can = (action: string) => hasServerAction(access, action);
  const hasGameLog = tmpl?.spec.hasGameLog === true ||
    (typeof tmpl?.spec.logPath === "string" && !!tmpl.spec.logPath.trim());
  // Command input also requires logs.live. Output alone supports read-only use.
  const consoleAvailable = can("logs.live") || can("logs.history");
  // Mods only appears when this server actually has a mod directory — the
  // template declares the capability AND (for the per-loader model) the
  // active version's loader maps to one. Hidden for e.g. vanilla servers.
  const modsAvailable = serverHasMods(tmpl, gs);
  // Modpacks appears when the template offers modpacks AND the active
  // version's loader can run one — hidden for vanilla and plugin loaders
  // (e.g. Paper), which can't load a Modrinth/Forge modpack.
  const modpacksAvailable = serverHasModpacks(tmpl, gs);
  const canReadCapture = access?.capture?.read === true;
  const serverCaptureEnabled = access?.capture?.enabled === true;
  const captureCapabilities = useServerCapabilities(target, canReadCapture && serverCaptureEnabled);
  const captureTabVisible = canReadCapture && serverCaptureEnabled && captureCapabilities.isSuccess &&
    captureCapabilities.data.state === "ready" && captureCapabilities.data.enabled;
  const visibleTabs = tabs.filter((t) => {
    if (t.key === "console") return consoleAvailable;
    if (t.key === "logs") return can("logs.live") || can("logs.history") || (hasGameLog && can("logs.download"));
    if (t.key === "files") return can("files.list") || (!!directFile && directFileAccess("read"));
    if (t.key === "players") return can("players.count") || can("players.roster") || can("players.bans") || can("players.operators") || can("allowlist.view");
    if (t.key === "backups") return can("backups.view") || can("restores.view") || can("schedules.view");
    if (t.key === "mods") {
      const registry = tmpl?.spec.capabilities?.mods?.registry?.providers?.some(p => !p.modpacksOnly);
      return modsAvailable && (can("content.view") || (can("content.browse") && registry));
    }
    if (t.key === "modpacks") {
      if (can("content.view") && can("content.packRemove")) return true;
      const activeSupported = tmpl?.spec.capabilities?.mods?.registry?.providers?.some(
        p => p.modpacks?.mode === "env" || p.modpacks?.refEnv,
      );
      return modpacksAvailable && (can("content.browse") || (can("content.view") && activeSupported));
    }
    if (t.key === "capture") return captureTabVisible;
    if (t.key === "access") return can("members.view");
    if (t.key === "settings" && access?.availableActions) {
      return (access.fullSettings && access.canWrite) || access.canDelete || access.isOwner || canReadCapture || access.availableActions.some((id) => id.startsWith("settings.") && id.endsWith(".view"));
    }
    return true;
  });

  // A stale deep link or a role change can hide the selected tab.
  const tab = visibleTabs.some((t) => t.key === requestedTab) ? requestedTab : "overview";
  const tabListRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const list = tabListRef.current;
    if (!list) return;
    // A deep link can select a tab beyond the horizontal viewport on mobile.
    const revealSelected = () => {
      if (list.scrollWidth > list.clientWidth) {
        list.querySelector('[role="tab"][aria-selected="true"]')?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
      }
    };
    revealSelected();
    const observer = new ResizeObserver(revealSelected);
    observer.observe(list);
    return () => observer.disconnect();
  }, [tab, visibleTabs.length]);

  // A freshly-created server is provisioning — land the user on Logs so
  // they can watch the install stream, rather than an empty Overview.
  // "Never been Running" = Pending/Starting with no startedAt (the
  // operator sets startedAt only on first reaching Running). Fires once,
  // after gs first loads, and never fights a manual tab click. Adjusted
  // directly during render (not in an effect), gated on autoTabApplied.
  const [autoTabApplied, setAutoTabApplied] = useState(false);
  if (!autoTabApplied && gs) {
    setAutoTabApplied(true);
    const st = gs.status;
    if (!openMembers && !openEvents && file === undefined && requestedTab === "overview" && can("logs.live") &&
      (st?.phase === "Pending" || st?.phase === "Starting") && !st.startedAt) {
      setTab("logs");
    }
  }

  return (
    <div className="flex h-full flex-col">
      <header className="border-b border-border bg-background px-6 pb-4 pt-8">
        <div className="flex flex-wrap items-start justify-between gap-4 pb-8">
          <div className="flex items-start gap-4">
            <GameIcon
              game={gs?.spec.templateRef.name}
              icon={tmpl?.spec.icon}
              code={catalogVisible ? gameCodes.get(gs?.spec.templateRef.name ?? "") : undefined}
              accentColor={tmpl?.spec.accentColor}
              size="lg"
            />
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-3">
                <h1 className="truncate font-mono text-2xl font-semibold text-foreground">{name}</h1>
                <PhaseChip phase={phase} asleep={asleep} />
              </div>
              {provisioning && progressMessage && (
                <div className="pt-1 flex items-center gap-1.5 text-xs text-warning">
                  <Loader2 className="h-3 w-3 animate-spin" />
                  <span>{capitalize(progressMessage)}</span>
                </div>
              )}
              {failed && (
                <div className="pt-1 flex items-center gap-1.5 text-xs text-danger">
                  <AlertTriangle className="h-3 w-3" />
                  <span>
                    {failureMessage ? capitalize(failureMessage) : intl.formatMessage({ id: "web.routes.server_detail.server_failed_to_start", defaultMessage: "The server failed to start.", description: "Server detail: shown when the server failed to start and gives no reason" })}
                  </span>
                </div>
              )}
              <div className="pt-1 flex flex-wrap items-center gap-2 text-xs text-muted">
                <span>{intl.formatMessage({ id: "web.routes.server_detail.site_cluster", defaultMessage: "site: {cluster}", description: "Server detail: header line naming the cluster; {cluster} is the cluster name" }, { cluster: target.cluster })}</span><Dot />
                {gs?.spec.templateRef.name && <span>{gs.spec.templateRef.name}</span>}
                {version && <Dot />}{version && <span>{version}</span>}
                {gs?.metadata.namespace && <><Dot /><span>{intl.formatMessage({ id: "web.routes.server_detail.ns_namespace", defaultMessage: "ns: {namespace}", description: "Server detail: header line naming the namespace; {namespace} is the namespace name" }, { namespace: gs.metadata.namespace })}</span></>}
                {uptime !== "—" && <><Dot /><span>{intl.formatMessage({ id: "web.routes.server_detail.up_uptime", defaultMessage: "up {uptime}", description: "Server detail: header line with uptime; {uptime} is the formatted uptime" }, { uptime: uptime })}</span></>}
              </div>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {can("power.restart") && <Button
              variant="outline"
              className="rounded-full"
              onPress={() => act.mutate("restart")}
              isDisabled={!running || act.isPending}
            >
              <RotateCw className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.server_detail.restart", defaultMessage: "Restart", description: "Server detail: header button that restarts the running server; disabled without control access; keep it short" })}</Button>}
            {can("power.stop") && <Button
              variant="outline"
              className="rounded-full"
              onPress={() => act.mutate("stop")}
              isDisabled={(!running && !asleep && !provisioning) || act.isPending}
            >
              <Square className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.server_detail.stop", defaultMessage: "Stop", description: "Server detail: header button that stops the running server, or puts a sleeping server to sleep fully; keep it short" })}</Button>}
            {asleep && can("power.wake") && (
              <Button
                variant="primary"
                className="rounded-full"
                onPress={() => act.mutate("wake")}
                isDisabled={act.isPending}
              >
                <Sunrise className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.server_detail.wake", defaultMessage: "Wake", description: "Server detail: header button that wakes a sleeping server; disabled without control access; keep it short" })}</Button>
            )}
            {canStart && can("power.start") && (
              <Button
                variant="outline"
                className="rounded-full"
                onPress={() => act.mutate("start")}
                isDisabled={act.isPending}
              >
                <Play className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.server_detail.start", defaultMessage: "Start", description: "Server detail: header button that starts a stopped server; keep it short" })}</Button>
            )}
            {consoleAvailable && (
              <Button className="rounded-full" onPress={() => selectTab("console")}>
                <Terminal className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.server_detail.open_console", defaultMessage: "Open console", description: "Server detail: header button that switches to the console tab; shown only when a console is available; keep it short" })}</Button>
            )}
            {gs && (
              <ServerActionsMenu
                gs={gs}
                onDeleted={() => ignoreRejection(nav({ to: "/servers" }))}
              />
            )}
          </div>
        </div>

        {autosaveRecovery && (
          <div role="status" className="-mx-6 mb-4 flex items-start gap-3 border-y border-warning/40 bg-warning/10 px-6 py-3">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
            <div className="min-w-0">
              <p className="text-sm font-semibold text-warning">{intl.formatMessage({ id: "web.routes.server_detail.autosave_recovery_title", defaultMessage: "Autosave may be paused", description: "Server detail: title of the warning banner shown while a removed backup may have left the game with autosave turned off" })}</p>
              <p className="text-xs text-foreground">{intl.formatMessage({ id: "web.routes.server_detail.autosave_recovery_body", defaultMessage: "A backup was removed before saving was turned back on. Gameplane keeps retrying. Restart the server to restore saving right away.", description: "Server detail: body of the autosave warning banner; explains that a backup was removed while game saving was paused, that Gameplane keeps retrying, and that a restart restores saving" })}</p>
            </div>
          </div>
        )}

        {act.error && (
          <div className="pb-4">
            <ErrorBanner err={act.error} onDismiss={() => act.reset()} />
          </div>
        )}

        <ModuleNotesNotice
          name={name}
          ns={ns}
          revision={gs?.status?.templateRevision?.effective}
          onRequest={gs?.spec.templateRollout?.policy === "OnRequest"}
        />

        <nav className="overflow-x-auto scrollbar-thin">
          <Tabs
            selectedKey={tab}
            onSelectionChange={(key) => selectTab(key as TabKey)}
            className="w-full"
          >
            <Tabs.List ref={tabListRef} aria-label={intl.formatMessage({ id: "web.routes.server_detail.server_detail_tabs", defaultMessage: "Server detail tabs", description: "Server detail: accessible label of the row of server tabs, read by screen readers; not shown as text" })} className="server-detail-tabs flex w-full gap-1 overflow-x-auto">
              {visibleTabs.map((t) => (
                <Tab key={t.key} id={t.key}>
                  {intl.formatMessage(t.label)}
                </Tab>
              ))}
            </Tabs.List>
          </Tabs>
        </nav>
      </header>

      <div className="flex-1 overflow-auto scrollbar-thin">
        <Suspense fallback={<TabFallback />}>
          {tab === "overview" && (
            <OverviewTab
              gs={gs}
              name={name}
              tmpl={tmpl}
              ns={ns}
              revealEvents={openEvents}
              onOpenConsole={consoleAvailable ? () => setTab("console") : undefined}
            />
          )}
          {tab === "console"  && <ConsoleTab name={name} ns={ns} revision={gs?.status?.templateRevision?.effective} />}
          {tab === "logs"     && (
            <LogsTab
              name={name}
              ns={ns}
              hasGameLog={hasGameLog}
              phase={phase}
              progressMessage={progressMessage}
            />
          )}
          {tab === "files"    && <FilesTab name={name} ns={ns} path={file} onNavigate={navigateFile} />}
          {tab === "mods"     && <ModsTab    name={name} ns={ns} tmpl={tmpl} gs={gs} />}
          {tab === "modpacks" && <ModpacksTab name={name} ns={ns} tmpl={tmpl} onOpenFiles={can("files.list") ? () => selectTab("files") : undefined} />}
          {tab === "players"  && <PlayersTab name={name} ns={ns} />}
          {tab === "backups"  && <BackupsTab name={name} ns={ns} onOpenBackupSettings={() => {
            setOpenScheduledBackups(true);
            setTab("settings");
          }} />}
          {tab === "capture"  && <CaptureWidget name={name} ns={ns} gs={gs} />}
          {tab === "access" && (
            <div className="mx-auto w-full max-w-5xl p-4 sm:p-6">
              <ServerMembers target={target} templateForReview={me?.role === "admin" && hasPanelPermission(me,"*") && target.uid && gs?.metadata.uid === target.uid ? templateName : undefined}/>
            </div>
          )}
          {tab === "settings" && (
            <SettingsTab gs={gs} name={name} ns={ns} initialSection={openScheduledBackups ? "backups" : "general"} onDirtyChange={setSettingsDirty} />
          )}
        </Suspense>
      </div>
    </div>
  );
}

function Dot() {
  const intl = useOptionalIntl();
  return <span className="text-muted/50">{intl.formatMessage({ id: "web.common.separator", defaultMessage: "·", description: "Separator character between items in a list, such as wizard steps" })}</span>;
}

function TabFallback() {
  const intl = useOptionalIntl();
  return (
    <div className="flex h-full items-center justify-center text-sm text-muted">{intl.formatMessage({ id: "web.routes.server_detail.loading", defaultMessage: "Loading…", description: "Server detail: loading text shown in the body of a tab while that tab's content is still loading" })}</div>
  );
}
