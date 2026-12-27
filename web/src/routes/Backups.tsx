import { useMemo, useState } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { can, useMe } from "@/lib/auth";
import { DESTINATION_NAMESPACE } from "@/lib/destinations";
import { useFleetLocation, Fleet, located, targetKey, targetLabel, type Located } from "@/lib/fleet";
import { FleetCoverage } from "@/components/FleetScope";
import { Button,Tabs,Tab,Table } from "@heroui/react";
import { PageHeader } from "@/components/PageHeader";
import {formatRelative} from "@/lib/utils";
import { PhaseChip } from "@/components/ui/PhaseChip";
import { BackupDestinationsPanel } from "@/components/clusters/BackupDestinationsPanel";
import { RestoreDialog } from "@/components/backups/RestoreDialog";
import { BackupDownloadDialog } from "@/components/backups/BackupDownloadDialog";
import { DownloadStartedNote } from "@/components/backups/DownloadStartedNote";
import { BackupDetailDrawer } from "@/components/backups/BackupDetailDrawer";
import { BackupRow } from "@/components/backups/BackupRow";
import {backupReady, isDownloadableBackup, sameBackup, restoreSourceName} from "@/lib/backupArchives";
import { BackupFilters } from "@/components/backups/BackupFilters";
import { BackupNowDialog } from "@/components/backups/BackupNowDialog";
import { SchedulesTabPanel } from "@/components/backups/FleetSchedules";
import { restoreEligibility, fleetBackupMatches, matchesServer, eligibleServer, TRAILING_COUNT, type LocationFilterProps } from "@/components/backups/fleetRecovery";
import type {Backup} from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";
import { defineMessages, type MessageDescriptor } from "react-intl";

type TabKey = "backups" | "schedules" | "restores" | "destinations";
const TAB_LABELS = defineMessages({
  backups: { id: "web.routes.backups.tab_backups", defaultMessage: "Backups", description: "Backups: label of the backups tab" },
  schedules: { id: "web.routes.backups.tab_schedules", defaultMessage: "Schedules", description: "Backups: label of the schedules tab" },
  restores: { id: "web.routes.backups.tab_restores", defaultMessage: "Restores", description: "Backups: label of the restores tab" },
  destinations: { id: "web.routes.backups.tab_destinations", defaultMessage: "Destinations", description: "Backups: label of the tab listing each cluster's backup destinations (restic repositories); keep it short" },
});
const TABS: { id: TabKey; label: MessageDescriptor }[] = [
  { id: "backups", label: TAB_LABELS.backups },
  { id: "schedules", label: TAB_LABELS.schedules },
  { id: "restores", label: TAB_LABELS.restores },
  { id: "destinations", label: TAB_LABELS.destinations },
];

const BACKUP_PHASES = ["Pending", "Running", "Succeeded", "Failed"];
const RESTORE_PHASES = ["Pending", "Receiving", "AwaitingConfirmation", "Suspending", "Running", "Resuming", "Succeeded", "Failed"];

export function BackupsPage() {
  const intl = useOptionalIntl();
  const search = useLocation().search;
  const navigate = useNavigate();
  const identity = useMe();
  const me = identity.isSuccess ? identity.data : undefined;
  const grants = me?.permissionsByCluster ?? {local:me?.permissions ?? {}};
  const canReadDestinations = Object.values(grants).some(scopes=>Object.values(scopes)
    .some(keys=>keys.includes("destinations:read") || keys.includes("*")));
  const tab: TabKey = search.tab === "schedules" || search.tab === "restores" || (search.tab === "destinations" && canReadDestinations) ? search.tab : "backups";
  const setTab = (next: TabKey) => {
    void navigate({ to: "/backups", replace: true, search: (previous) => ({ ...previous, tab: next === "backups" ? undefined : next }) });
  };
  const [backupNow, setBackupNow] = useState(false);
  const [location, setLocation] = useFleetLocation();
  const serverList = useQuery({ queryKey: ["fleet", "servers", "", ""], queryFn: ({ signal }) => Fleet.servers({}, signal), refetchInterval:5_000 });
  const serverScopes = serverList.isSuccess ? serverList.data : undefined;
  const servers = useMemo(()=>(serverScopes?.items ?? []).map(located),[serverScopes]);
  const backupServers = servers.filter(item=>eligibleServer(item,"backups.create"));
  if (backupNow && !backupServers.length) setBackupNow(false);
  const backupScopes = useQueries({ queries: (["backups", "schedules", "restores"] as const).map((kind) => ({
    queryKey: ["fleet", kind, ""], queryFn: ({ signal }: { signal: AbortSignal }) => Fleet[kind]({}, signal),
  })) });
  const locations = [...(serverScopes?.scopes ?? []).map((scope) => scope.cluster), ...(serverScopes?.items ?? []).map((item) => item.target.cluster), ...backupScopes.filter(query=>query.isSuccess).flatMap((query) => [...(query.data?.scopes ?? []).map((scope) => scope.cluster), ...(query.data?.items ?? []).map((item) => item.target.cluster)])];

  return (
    <div className="space-y-5 p-6">
      <PageHeader
        title={intl.formatMessage({ id: "web.routes.backups.backups", defaultMessage: "Backups", description: "Backups: page title at the top of the backups screen, also the name of the backups tab and its table; keep it short" })}
        subtitle={intl.formatMessage({ id: "web.routes.backups.snapshots_schedules_and_restores_across", defaultMessage: "Snapshots, schedules, and restores across your authorized clusters.", description: "Backups: subtitle under the page title saying the screen covers snapshots, schedules and restores across your authorised clusters" })}
        actions={backupServers.length > 0 &&
          <Button onPress={() => setBackupNow(true)}>
            <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.backups.back_up_now", defaultMessage: "Back up now", description: "Backups: button that opens the dialog for a one-off snapshot, and the heading of that dialog; keep it short" })}</Button>
        }
      />
      {backupNow && <BackupNowDialog servers={backupServers} onClose={() => setBackupNow(false)} />}
      <Tabs selectedKey={tab} onSelectionChange={(key) => setTab(key as TabKey)}>
        <Tabs.List className="max-w-full overflow-x-auto">
          {TABS.filter(t=>t.id !== "destinations" || canReadDestinations).map((t) => (
            <Tab key={t.id} id={t.id}>
              {intl.formatMessage(t.label)}
            </Tab>
          ))}
        </Tabs.List>
      </Tabs>
      {tab === "backups" && <BackupsTabPanel location={location} onLocationChange={setLocation} locations={locations} servers={servers} />}
      {tab === "schedules" && <SchedulesTabPanel location={location} onLocationChange={setLocation} locations={locations} servers={servers} />}
      {tab === "restores" && <RestoresTabPanel location={location} onLocationChange={setLocation} locations={locations} servers={servers} />}
      {tab === "destinations" && <DestinationsTabPanel location={location} locations={locations} loading={serverScopes === undefined && backupScopes.every((query) => query.isPending)} />}
    </div>
  );
}


// A destination-only namespace grant may have no servers or recovery objects.
function DestinationsTabPanel({ location, locations, loading }: { location: string; locations: string[]; loading: boolean }) {
  const intl = useOptionalIntl();
  const identity = useMe();
  const me = identity.isSuccess ? identity.data : undefined;
  const grants = me?.permissionsByCluster ?? {local:me?.permissions ?? {}};
  const reads = (permissions: string[]) => permissions.includes("destinations:read") || permissions.includes("*");
  const grantedClusters = Object.keys(me?.permissionsByCluster ?? {}).filter((cluster) => cluster !== "*" && Object.values(grants[cluster]).some(reads));
  const clusters = location ? [location] : [...new Set([...locations, ...grantedClusters])].sort();
  const scopes = clusters.flatMap((cluster) => {
    const namespaces = new Set([DESTINATION_NAMESPACE]);
    for (const grant of [grants[cluster], grants["*"]]) {
      for (const [ns, permissions] of Object.entries(grant ?? {})) {
        if (ns !== "*" && reads(permissions)) namespaces.add(ns);
      }
    }
    return [...namespaces].sort().filter(ns => can(me, "destinations:read", ns, cluster)).map(namespace => ({ cluster, namespace }));
  });
  if (scopes.length === 0 && (loading || identity.isPending)) {
    return <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.backups.loading_clusters_for_destinations", defaultMessage: "Loading clusters…", description: "Backups: destinations tab text shown while the list of clusters is fetched" })}</p>;
  }
  if (scopes.length === 0) {
    return <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.backups.no_clusters_for_destinations", defaultMessage: "No clusters available.", description: "Backups: destinations tab text shown when no cluster could be listed" })}</p>;
  }
  return (
    <div className="space-y-4">
      {scopes.map(({ cluster, namespace }) => <BackupDestinationsPanel key={JSON.stringify([cluster, namespace])} clusterId={cluster} namespace={namespace}
        title={namespace === DESTINATION_NAMESPACE ? cluster : targetLabel({ cluster, namespace })} />)}
    </div>
  );
}

function BackupsTabPanel({ location, onLocationChange, locations, servers }: LocationFilterProps) {
  const intl = useOptionalIntl();
  const [search, setSearch] = useState("");
  const [server, setServer] = useState("");
  const [phase, setPhase] = useState("");
  const [restoringBackup, setRestoringBackup] = useState<Located<Backup> | null>(null);
  const [downloadingBackup, setDownloadingBackup] = useState<Located<Backup> | null>(null);
  // Counts started downloads; 0 hides the note. A new count remounts the note, so its timer starts over.
  const [downloadNote, setDownloadNote] = useState(0);
  const [selectedBackup, setSelectedBackup] = useState<Located<Backup> | null>(null);

  const { data: backupResponse, error: fleetError, isLoading: fleetLoading } = useQuery({
    queryKey: ["fleet", "backups", location],
    queryFn: ({ signal }) => Fleet.backups({ cluster: location || undefined }, signal),
    refetchInterval: 5000,
  });
  const backupsFleet = fleetError ? undefined : backupResponse;
  const backups = useMemo(() => ({ items: (backupsFleet?.items ?? []).map(located) }), [backupsFleet]);
  const canRestoreBackup = useMemo(() => restoreEligibility(servers), [servers]);
  const items = useMemo(() => backups?.items ?? [], [backups]);
  const current = (selected:Located<Backup>) => items.find(b=>targetKey(selected.fleetTarget)===targetKey(b.fleetTarget) && sameBackup(selected,b));
  const selected = selectedBackup && current(selectedBackup);
  if (selectedBackup && !selected) setSelectedBackup(null);
  const restoring = restoringBackup && current(restoringBackup);
  if (restoringBackup && (!restoring || !canRestoreBackup(restoring) || !backupReady(restoring))) setRestoringBackup(null);
  const downloading = downloadingBackup && current(downloadingBackup);
  if (downloadingBackup && (!downloading || !canDownloadFleetBackup(downloading))) setDownloadingBackup(null);
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return items.filter((b) => {
      if (server && !matchesServer(b, server, servers)) return false;
      if (phase && b.status?.phase !== phase) return false;
      if (q) {
        const hay = `${b.metadata.name} ${b.spec?.serverRef?.name ?? ""}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [items, search, server, phase, servers]);

  return (
    <div className="space-y-4">
      <FleetCoverage partial={backupsFleet?.partial} issues={backupsFleet?.issues} error={fleetError} label={intl.formatMessage({ id: "web.routes.backups.backups", defaultMessage: "Backups", description: "Backups: page title at the top of the backups screen, also the name of the backups tab and its table; keep it short" })} />
      {fleetLoading && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.backups.loading_backups", defaultMessage: "Loading backups…", description: "Backups: loading text on the backups tab while backup data is fetched" })}</p>}
      <BackupFilters
        location={location}
        onLocationChange={onLocationChange}
        locations={locations}
        search={search}
        onSearchChange={setSearch}
        server={server}
        onServerChange={setServer}
        phase={phase}
        onPhaseChange={setPhase}
        servers={servers}
        phases={BACKUP_PHASES}
        trailing={intl.formatMessage(TRAILING_COUNT.backups, { shown: filtered.length, total: items.length })}
      />
      {downloadNote > 0 && <DownloadStartedNote key={downloadNote} onDismiss={() => setDownloadNote(0)} />}

        <Table.Root>
          <Table.ScrollContainer className="@container">
            <Table.Content aria-label={intl.formatMessage({ id: "web.routes.backups.backups", defaultMessage: "Backups", description: "Backups: page title at the top of the backups screen, also the name of the backups tab and its table; keep it short" })} keyboardNavigationBehavior="arrow">
              <Table.Header>
                <Table.Column key="name" isRowHeader>{intl.formatMessage({ id: "web.routes.backups.name", defaultMessage: "Name", description: "Backups: column heading for the name of each backup, schedule or restore; keep it short" })}</Table.Column>
                <Table.Column key="server">{intl.formatMessage({ id: "web.routes.backups.server", defaultMessage: "Server", description: "Backups: column heading for the server a row belongs to, and the accessible name of the server dropdown in the backup dialog; keep it short" })}</Table.Column>
                <Table.Column key="phase">{intl.formatMessage({ id: "web.routes.backups.phase", defaultMessage: "Phase", description: "Backups: column heading for the phase or state of a backup or restore; keep it short" })}</Table.Column>
                <Table.Column key="size">{intl.formatMessage({ id: "web.routes.backups.size", defaultMessage: "Size", description: "Backups: column heading for the size of each backup; keep it short" })}</Table.Column>
                <Table.Column key="completed">{intl.formatMessage({ id: "web.routes.backups.completed", defaultMessage: "Completed", description: "Backups: column heading for when a backup or restore completed; keep it short" })}</Table.Column>
                <Table.Column key="actions" className="text-end" />
              </Table.Header>
              <Table.Body
                renderEmptyState={() => (
                  <p className="sticky start-0 w-[100cqw] max-w-full px-6 py-8 text-center text-sm text-muted whitespace-normal">
                    {items.length === 0
                      ? (backupsFleet?.partial || fleetError || !servers.some(s=>eligibleServer(s,"backups.create"))
                        ? intl.formatMessage({ id: "web.routes.backups.no_backup_data_available", defaultMessage: "No backup data available.", description: "Backups: empty state when the backup list could not be loaded" })
                        : intl.formatMessage({ id: "web.routes.backups.no_backups_yet", defaultMessage: "No backups yet. Use \"Back up now\" to create the first one.", description: "Backups: empty state when no backups exist; quoted text is the Back up now button label" }))
                      : intl.formatMessage({ id: "web.routes.backups.no_backups_match_the_current_filters", defaultMessage: "No backups match the current filters.", description: "Backups: empty state when filters hide every backup" })}
                  </p>
                )}
              >
                {filtered.map((b) => (
                  <BackupRow
                    key={targetKey(b.fleetTarget)}
                    target={b.fleetTarget}
                    restoreEligible={canRestoreBackup(b)}
                    backup={fleetBackupMatches(b) ? b : {...b,canDownload:false}}
                    showServer
                    onSelect={() => setSelectedBackup(b)}
                    onRestore={() => setRestoringBackup(b)}
                    onDownload={() => setDownloadingBackup(b)}
                  />
                ))}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table.Root>

      <BackupDownloadDialog
        backup={downloadingBackup}
        target={downloadingBackup?.fleetTarget}
        onClose={() => setDownloadingBackup(null)}
        onStarted={() => setDownloadNote((n) => n + 1)}
      />
      <RestoreDialog
        backup={restoringBackup}
        target={restoringBackup?.fleetTarget}
        permissions={restoringBackup?.fleetPermissions}
        onClose={() => setRestoringBackup(null)}
      />
      <BackupDetailDrawer
        key={selected && targetKey(selected.fleetTarget)}
        name={selected?.metadata.name ?? null}
        restoreEligible={!!selected && canRestoreBackup(selected)}
        source={selected?.accessTarget}
        target={selected?.fleetTarget}
        permissions={selected?.fleetPermissions}
        onClose={() => setSelectedBackup(null)}
        onRestore={(b) => {
          if (selectedBackup) setRestoringBackup({ ...b, fleetTarget: selectedBackup.fleetTarget, fleetPermissions: selectedBackup.fleetPermissions });
          setSelectedBackup(null);
        }}
        onDownload={selected && canDownloadFleetBackup(selected) ? (b) => {
          if (sameBackup(b,selected)) setDownloadingBackup(selected);
          setSelectedBackup(null);
        } : undefined}
      />
    </div>
  );
}

function canDownloadFleetBackup(backup:Located<Backup>) {
  return backup.canDownload === true && fleetBackupMatches(backup) && isDownloadableBackup(backup);
}

function RestoresTabPanel({ location, onLocationChange, locations, servers }: LocationFilterProps) {
  const intl = useOptionalIntl();
  const [server, setServer] = useState("");
  const [phase, setPhase] = useState("");
  const [search, setSearch] = useState("");

  const { data: restoreResponse, error: fleetError, isLoading: fleetLoading } = useQuery({
    queryKey: ["fleet", "restores", location],
    queryFn: ({ signal }) => Fleet.restores({ cluster: location || undefined }, signal),
    refetchInterval: 5000,
  });
  const restoresFleet = fleetError ? undefined : restoreResponse;
  const restores = useMemo(() => ({ items: (restoresFleet?.items ?? []).map(located) }), [restoresFleet]);

  const items = useMemo(() => restores?.items ?? [], [restores]);
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return items.filter((r) => {
      if (server && !matchesServer(r, server, servers)) return false;
      if (phase && r.status?.phase !== phase) return false;
      if (q) {
        const hay = `${r.metadata.name} ${r.spec?.serverRef?.name ?? ""} ${restoreSourceName(r)}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [items, search, server, phase, servers]);

  return (
    <div className="space-y-4">
      <FleetCoverage partial={restoresFleet?.partial} issues={restoresFleet?.issues} error={fleetError} label={intl.formatMessage({ id: "web.routes.backups.restores", defaultMessage: "Restores", description: "Backups: name of the restores tab, also its table label; keep it short" })} />
      {fleetLoading && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.backups.loading_restores", defaultMessage: "Loading restores…", description: "Backups: loading text on the restores tab while restore data is fetched" })}</p>}
      <BackupFilters
        location={location}
        onLocationChange={onLocationChange}
        locations={locations}
        search={search}
        onSearchChange={setSearch}
        server={server}
        onServerChange={setServer}
        phase={phase}
        onPhaseChange={setPhase}
        servers={servers}
        phases={RESTORE_PHASES}
        trailing={intl.formatMessage(TRAILING_COUNT.restores, { shown: filtered.length, total: items.length })}
      />
        <Table.Root>
          <Table.ScrollContainer className="@container">
            <Table.Content aria-label={intl.formatMessage({ id: "web.routes.backups.restores", defaultMessage: "Restores", description: "Backups: name of the restores tab, also its table label; keep it short" })} keyboardNavigationBehavior="arrow">
              <Table.Header>
                <Table.Column key="name" isRowHeader>{intl.formatMessage({ id: "web.routes.backups.name", defaultMessage: "Name", description: "Backups: column heading for the name of each backup, schedule or restore; keep it short" })}</Table.Column>
                <Table.Column key="backup">{intl.formatMessage({ id: "web.routes.backups.backup", defaultMessage: "Backup", description: "Backups: column heading for the backup a restore came from; keep it short" })}</Table.Column>
                <Table.Column key="target">{intl.formatMessage({ id: "web.routes.backups.target", defaultMessage: "Target", description: "Backups: column heading for the target a restore was applied to; keep it short" })}</Table.Column>
                <Table.Column key="phase">{intl.formatMessage({ id: "web.routes.backups.phase", defaultMessage: "Phase", description: "Backups: column heading for the phase or state of a backup or restore; keep it short" })}</Table.Column>
                <Table.Column key="completed">{intl.formatMessage({ id: "web.routes.backups.completed", defaultMessage: "Completed", description: "Backups: column heading for when a backup or restore completed; keep it short" })}</Table.Column>
                <Table.Column key="message">{intl.formatMessage({ id: "web.routes.backups.message", defaultMessage: "Message", description: "Backups: column heading for the status message of a restore; keep it short" })}</Table.Column>
              </Table.Header>
              <Table.Body
                renderEmptyState={() => (
                  <p className="sticky start-0 w-[100cqw] max-w-full px-6 py-8 text-center text-sm text-muted whitespace-normal">
                    {items.length === 0
                      ? (restoresFleet?.partial || fleetError
                        ? intl.formatMessage({ id: "web.routes.backups.no_restore_data_available", defaultMessage: "No restore data available.", description: "Backups: restores empty state when the list could not be loaded" })
                        : intl.formatMessage({ id: "web.routes.backups.no_restores_have_been_run", defaultMessage: "No restores have been run.", description: "Backups: restores empty state when no restore has run" }))
                      : intl.formatMessage({ id: "web.routes.backups.no_restores_match_the_current_filters", defaultMessage: "No restores match the current filters.", description: "Backups: restores empty state when filters hide every restore" })}
                  </p>
                )}
              >
                {filtered.map((r) => (
                  <Table.Row key={targetKey(r.fleetTarget)}>
                    <Table.Cell>
                      <span className="font-mono text-xs">{r.metadata.name}</span><div className="text-xs text-muted">{targetLabel(r.fleetTarget)}</div>
                    </Table.Cell>
                    <Table.Cell>
                      <span className="font-mono text-xs">{restoreSourceName(r)}</span>
                    </Table.Cell>
                    <Table.Cell>{r.spec?.serverRef?.name}</Table.Cell>
                    <Table.Cell>
                      <PhaseChip phase={r.status?.phase} />
                    </Table.Cell>
                    <Table.Cell className="text-foreground/60">
                      {formatRelative(r.status?.completionTime, intl)}
                    </Table.Cell>
                    <Table.Cell className="text-xs text-foreground/60">
                      {r.status?.message ?? intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}
                    </Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table.Root>
    </div>
  );
}
