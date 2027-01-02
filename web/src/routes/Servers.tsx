import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  Cpu,
  Filter,
  HardDrive,
  Plus,
  Search,
  Server as ServerIcon,
  SlidersHorizontal,
  Users as UsersIcon,
} from "lucide-react";
import { Button, Card, Input, Chip, Tabs, Tab, Table, buttonVariants } from "@heroui/react";
import { StatCard } from "@/components/ui/StatCard";
import { PhaseChip } from "@/components/ui/PhaseChip";
import { FilterPopover } from "@/components/ui/FilterPopover";
import { GameIcon } from "@/components/ui/GameIcon";
import { PageHeader } from "@/components/PageHeader";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { describeStorageProvisioned, cn } from "@/lib/utils";
import { useMediaQuery } from "@/lib/media";
import type { GameServer } from "@/types";
import { createResourceClient, type LifecycleVerb } from "@/lib/endpoints";
import { countByState } from "@/lib/servers";
import {
  useFleetLocation,
  Fleet,
  inventoryTotals,
  playerCoverage,
  templateKey,
  useFleetGameCodes,
  located,
  resourceTarget,
  targetKey,
  targetLabel,
  targetSearch,
  useFleetPlacements,
  useFleetServerSelection,
  useFleetServers,
  type FleetTarget,
} from "@/lib/fleet";
import { FleetCoverage, FleetScopeFilter } from "@/components/FleetScope";
import { useOptionalIntl } from "@/lib/i18n/format";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { ServerCard, serverRowData, ServerLifecycleActions } from "@/pages/Servers/ServerCard";

type FilterKey = "all" | "running" | "stopped";

const RUNNING_SUB_LABELS = defineMessages({
  ofReturned: { id: "web.routes.servers.of_returned", defaultMessage: "of {count} returned", description: "Servers: sub-label on the Running card when the server list is partial; {count} is the number of returned servers" },
  ofTotal: { id: "web.routes.servers.of_total", defaultMessage: "of {count} total", description: "Servers: sub-label on the Running card; {count} is the total number of servers" },
});

export function ServersPage() {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const { data: placements } = useFleetPlacements();
  const canCreate = (placements?.items.length ?? 0) > 0;
  const [location, setLocation] = useFleetLocation();
  const [filter, setFilter] = useState<FilterKey>("all");
  const [query, setQuery] = useState("");
  const [isFilterOpen, setIsFilterOpen] = useState(false);
  const [appliedGames, setAppliedGames] = useState<Set<string>>(new Set());
  const [appliedNamespaces, setAppliedNamespaces] = useState<Set<string>>(new Set());
  const [draftLocation, setDraftLocation] = useState(location);
  const [draftGames, setDraftGames] = useState<Set<string>>(new Set());
  const [draftNamespaces, setDraftNamespaces] = useState<Set<string>>(new Set());

  const { data: scopes } = useFleetServers();
  const { data: fleet, isLoading, error } = useFleetServerSelection(location, appliedNamespaces);
  const runningSubLabel: MessageDescriptor = fleet?.partial ? RUNNING_SUB_LABELS.ofReturned : RUNNING_SUB_LABELS.ofTotal;
  const { data: lastInventory, error: inventoryError } = useQuery({
    queryKey: ["fleet", "inventory", location],
    queryFn: ({ signal }) => Fleet.inventory({ cluster: location || undefined }, signal),
    staleTime: 30_000,
    refetchInterval: 30_000,
  });
  const inventory = inventoryError ? undefined : lastInventory;
  const allServers = useMemo(() => (fleet?.items ?? []).map(located), [fleet]);
  const servers = useMemo(() => allServers.filter((server) => !location || server.fleetTarget.cluster === location), [allServers, location]);
  const clusterView = inventoryTotals((inventory?.items ?? []).filter((item) => !location || item.cluster === location));
  const cluster = { ...clusterView, nodes: clusterView.total };
  const { gameCodes, byName, templatesByCluster } = useFleetGameCodes(fleet?.items);
  const act = useMutation({
    mutationFn: (args: { target: FleetTarget; verb: LifecycleVerb }) =>
      createResourceClient(args.target).Servers.lifecycle(args.target.name, args.verb),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["fleet", "servers"] }),
  });

  // Below `md`, a wide table doesn't fit — render stacked cards instead.
  // Driven by matchMedia (not a responsive CSS class toggle) so only one
  // representation of each server ever mounts; two would duplicate every
  // row's accessible text in the DOM.
  const isMobile = useMediaQuery("(max-width: 767px)");


  const counts = useMemo(() => countByState(servers), [servers]);
  const players = playerCoverage(servers);
  const vcpus = clusterView.usage.cpu.capacity;
  const emptyValue = intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" });
  const inventoryUnavailable = intl.formatMessage({ id: "web.routes.servers.inventory_unavailable", defaultMessage: "inventory unavailable", description: "Servers: sub-label on the storage and inventory-nodes cards when inventory cannot be read" });
  const storage = cluster.usedStorageBytes === undefined ? { valueText: emptyValue, subText: inventoryUnavailable, overcommitted: false } : describeStorageProvisioned(cluster.usedStorageBytes, cluster.totalStorageBytes, intl, cluster.storageCapacitySource);
  const unavailableBadge = intl.formatMessage({ id: "web.routes.servers.unavailable", defaultMessage: "Unavailable", description: "Servers: amber badge on a summary card whose data cannot be read; keep it short" });
  const storageWarning = storage.overcommitted
    ? intl.formatMessage({ id: "web.routes.servers.overcommitted", defaultMessage: "Overcommitted", description: "Servers: amber badge on the Storage provisioned card when provisioned storage exceeds capacity; keep it short" })
    : cluster.usedStorageBytes === undefined
      ? unavailableBadge
      : undefined;

  // Derive distinct games and namespaces from servers
  const distinctGames = useMemo(() => {
    const games = new Set<string>();
    servers.forEach((s) => {
      games.add(s.spec.templateRef.name);
    });
    return Array.from(games).sort();
  }, [servers]);

  const distinctNamespaces = useMemo(() => {
    const namespaces = new Set([...appliedNamespaces, ...draftNamespaces]);
    for (const scope of scopes?.scopes ?? []) if (scope.namespace) namespaces.add(scope.namespace);
    for (const item of scopes?.items ?? []) namespaces.add(item.target.namespace);
    for (const server of servers) namespaces.add(server.metadata.namespace ?? "gameplane-games");
    return [...namespaces].sort();
  }, [scopes, servers, appliedNamespaces, draftNamespaces]);

  const appliedFacetCount = appliedGames.size + appliedNamespaces.size + (location ? 1 : 0);
  const locationChoices = [...(scopes?.scopes ?? []).map((scope) => scope.cluster), ...(scopes?.items ?? []).map((item) => item.target.cluster), ...(scopes?.issues ?? []).map((issue) => issue.cluster)];
  const locationField = <div className="space-y-1">
    <div className="text-xs font-semibold text-muted">{intl.formatMessage({ id: "web.routes.servers.location", defaultMessage: "Cluster", description: "Servers: label of the cluster filter in the filter panel; the choices are the clusters the user can access" })}</div>
    <FleetScopeFilter value={draftLocation} onChange={setDraftLocation} clusters={locationChoices} />
  </div>;

  const filterServer = (gs: GameServer) => {
    if (query && !gs.metadata.name.toLowerCase().includes(query.toLowerCase())) return false;
    // Facet filters compose with the status tab: evaluate them before the
    // status short-circuit so an active Running/Stopped tab doesn't bypass
    // the applied game/namespace facets.
    if (appliedGames.size > 0 && !appliedGames.has(gs.spec.templateRef.name)) return false;
    const ns = gs.metadata.namespace ?? "gameplane-games";
    if (appliedNamespaces.size > 0 && !appliedNamespaces.has(ns)) return false;
    const phase = gs.status?.phase;
    if (filter === "running") return phase === "Running";
    if (filter === "stopped") return phase === "Stopped" || phase === "Suspended" || phase === "Failed";
    return true;
  };

  const handleOpenFilterChange = (open: boolean) => {
    setIsFilterOpen(open);
    if (open) {
      setDraftLocation(location);
      setDraftGames(new Set(appliedGames));
      setDraftNamespaces(new Set(appliedNamespaces));
    }
  };

  const handleToggleDraftGame = (game: string) => {
    const newSet = new Set(draftGames);
    if (newSet.has(game)) {
      newSet.delete(game);
    } else {
      newSet.add(game);
    }
    setDraftGames(newSet);
  };

  const handleToggleDraftNamespace = (ns: string) => {
    const newSet = new Set(draftNamespaces);
    if (newSet.has(ns)) {
      newSet.delete(ns);
    } else {
      newSet.add(ns);
    }
    setDraftNamespaces(newSet);
  };

  const handleApplyFilter = () => {
    setLocation(draftLocation);
    setAppliedGames(new Set(draftGames));
    setAppliedNamespaces(new Set(draftNamespaces));
    setIsFilterOpen(false);
  };

  const handleClearFilter = () => {
    setDraftLocation("");
    setDraftGames(new Set());
    setDraftNamespaces(new Set());
  };

  const visible = servers.filter(filterServer);

  return (
    <div className="space-y-6 p-6">
      {!isMobile && (
        <PageHeader
          title={intl.formatMessage({ id: "web.routes.servers.servers", defaultMessage: "Servers", description: "Servers: page title of the server list page; keep it short" })}
          subtitle={intl.formatMessage({ id: "web.routes.servers.manage_your_game_servers_across_all", defaultMessage: "Manage your game servers across all authorized clusters.", description: "Servers: subtitle under the page title saying the list covers game servers in all clusters the user may access" })}
          actions={canCreate ?
            <Link to="/servers/new" className={cn(buttonVariants({ variant: "primary" }), "rounded-full")}>
              <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.servers.create_server", defaultMessage: "Create server", description: "Servers: button at the top right that opens the form to create a new game server; shown only to users who can create servers; keep it short" })}</Link> : undefined
          }
        />
      )}

      {act.error && <ErrorBanner err={act.error} onDismiss={() => act.reset()} />}
      <FleetCoverage partial={fleet?.partial} issues={fleet?.issues} error={error} label={intl.formatMessage({ id: "web.routes.servers.server_results", defaultMessage: "Server results", description: "Servers: label of the coverage status for the server data behind the list; it warns when the data is partial or failed" })} />
      <FleetCoverage partial={inventory?.partial} issues={inventory?.issues} error={inventoryError} label={intl.formatMessage({ id: "web.routes.servers.inventory", defaultMessage: "Inventory", description: "Servers: label of the coverage status for the cluster inventory data; it warns when the inventory is partial or failed" })} />

      {!isMobile && (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-5">
          <StatCard
            label={intl.formatMessage({ id: "web.routes.servers.running", defaultMessage: "Running", description: "Servers: 'Running' is both a summary card label counting running servers and a status filter tab that lists them with their count; keep it short" })}
            icon={<Activity className="h-4 w-4" />}
            value={error || (fleet?.partial && servers.length === 0) ? emptyValue : counts.running}
            sub={error || (fleet?.partial && servers.length === 0)
              ? intl.formatMessage({ id: "web.routes.servers.server_status_unavailable", defaultMessage: "server status unavailable", description: "Servers: sub-label on the Running card when server data cannot be read" })
              : intl.formatMessage(runningSubLabel, { count: servers.length })}
            accent="success"
            warning={error || (fleet?.partial && servers.length === 0) ? unavailableBadge : undefined}
          />
          <StatCard
            label={intl.formatMessage({ id: "web.routes.servers.players_online", defaultMessage: "Players online", description: "Servers: label of the summary card for players online; the line under the number shows the peak or a note when counts are unavailable" })}
            icon={<UsersIcon className="h-4 w-4" />}
            value={error || !players.known || (fleet?.partial && servers.length === 0) ? emptyValue : counts.players}
            sub={error || !players.known || (fleet?.partial && servers.length === 0)
              ? intl.formatMessage({ id: "web.routes.servers.player_status_unavailable", defaultMessage: "player status unavailable", description: "Servers: sub-label on the Players online card when player counts cannot be read" })
              : players.unknown
                ? intl.formatMessage({ id: "web.routes.servers.player_counts_unavailable", defaultMessage: "{count} server player counts unavailable", description: "Servers: sub-label on the Players online card when some servers report no player count; {count} is how many" }, { count: players.unknown })
                : intl.formatMessage({ id: "web.routes.servers.peak_players", defaultMessage: "peak {count}", description: "Servers: sub-label on the Players online card with the peak player count; {count} is the peak" }, { count: counts.playersMax })}
            accent="info"
            warning={error || !players.known || (fleet?.partial && servers.length === 0) ? unavailableBadge : undefined}
          />
          <StatCard
            label={intl.formatMessage({ id: "web.routes.servers.vcpus", defaultMessage: "vCPUs", description: "Servers: label of the summary card with the total vCPU count; vCPU is a technical term, usually left untranslated" })}
            icon={<Cpu className="h-4 w-4" />}
            value={vcpus > 0 ? vcpus : emptyValue}
            sub={inventory?.partial
              ? intl.formatMessage({ id: "web.routes.servers.returned_inventory_cores", defaultMessage: "returned inventory cores", description: "Servers: sub-label on the vCPUs card when the inventory is partial" })
              : intl.formatMessage({ id: "web.routes.servers.authorized_inventory_cores", defaultMessage: "authorized inventory cores", description: "Servers: sub-label on the vCPUs card" })}
            accent="violet"
          />
          <StatCard
            label={intl.formatMessage({ id: "web.routes.servers.storage_provisioned", defaultMessage: "Storage provisioned", description: "Servers: label of the summary card with the total provisioned storage; the line under it says whether it covers returned or all authorized inventory" })}
            icon={<HardDrive className="h-4 w-4" />}
            value={storage.valueText}
            sub={storage.subText ?? emptyValue}
            accent="teal"
            warning={storageWarning}
          />
          <StatCard
            label={intl.formatMessage({ id: "web.routes.servers.inventory_nodes", defaultMessage: "Inventory nodes", description: "Servers: label of the summary card counting the nodes in the cluster inventory" })}
            icon={<ServerIcon className="h-4 w-4" />}
            value={!inventoryError && cluster.nodes > 0 ? cluster.nodes : emptyValue}
            sub={inventoryError || !clusterView.hasNodes
              ? inventoryUnavailable
              : cluster.nodes === 0
                ? intl.formatMessage({ id: "web.routes.servers.no_node_data", defaultMessage: "no node data", description: "Servers: sub-label on the inventory-nodes card when no nodes are reported" })
                : inventory?.partial
                  ? intl.formatMessage({ id: "web.routes.servers.returned_nodes_only", defaultMessage: "returned nodes only", description: "Servers: sub-label on the inventory-nodes card when the inventory is partial" })
                  : intl.formatMessage({ id: "web.routes.servers.authorized_inventory_nodes", defaultMessage: "authorized inventory nodes", description: "Servers: sub-label on the inventory-nodes card" })}
            accent="slate"
            warning={inventoryError ? unavailableBadge : undefined}
          />
        </div>
      )}

      {!isMobile && (
        <div className="flex flex-wrap items-center gap-3">
          <Tabs
            selectedKey={filter}
            onSelectionChange={(key) => setFilter(key as FilterKey)}
            variant="secondary"
          >
            <Tabs.List aria-label={intl.formatMessage({ id: "web.routes.servers.server_status_filter", defaultMessage: "Server status filter", description: "Servers: hidden name of the row of status filter tabs, read only by screen readers" })} className="servers-status-filter">
              <Tab id="all">
                <span className="inline-flex items-center gap-1.5">{intl.formatMessage({ id: "web.routes.servers.all", defaultMessage: "All", description: "Servers: status filter tab that shows all servers, followed by their count; keep it short" })}<span className="servers-status-filter__count rounded-[4px] bg-foreground/10 px-1.5 py-0.5 text-xs leading-none">
                    {servers.length}
                  </span>
                </span>
              </Tab>
              <Tab id="running">
                <span className="inline-flex items-center gap-1.5">{intl.formatMessage({ id: "web.routes.servers.running", defaultMessage: "Running", description: "Servers: 'Running' is both a summary card label counting running servers and a status filter tab that lists them with their count; keep it short" })}<span className="servers-status-filter__count rounded-[4px] bg-foreground/10 px-1.5 py-0.5 text-xs leading-none">
                    {counts.running}
                  </span>
                </span>
              </Tab>
              <Tab id="stopped">
                <span className="inline-flex items-center gap-1.5">{intl.formatMessage({ id: "web.routes.servers.stopped", defaultMessage: "Stopped", description: "Servers: status filter tab that shows only stopped servers, followed by their count; keep it short" })}<span className="servers-status-filter__count rounded-[4px] bg-foreground/10 px-1.5 py-0.5 text-xs leading-none">
                    {counts.stopped}
                  </span>
                </span>
              </Tab>
            </Tabs.List>
          </Tabs>
          <div className="ml-auto flex items-center gap-2">
            <div className="relative w-64">
              <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-foreground/60" />
              <Input
                placeholder={intl.formatMessage({ id: "web.routes.servers.search_servers", defaultMessage: "Search servers…", description: "Servers: placeholder text inside the search box above the server list on wide screens, shown while the box is empty" })}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                className="h-10 w-full pl-9"
                aria-label={intl.formatMessage({ id: "web.routes.servers.search_servers_2", defaultMessage: "Search servers", description: "Servers: screen-reader name of the server search box on wide and narrow screens; not shown on screen" })}
              />
            </div>
            <FilterPopover
              fields={locationField}
              games={distinctGames}
              selectedGames={draftGames}
              onToggleGame={handleToggleDraftGame}
              namespaces={distinctNamespaces}
              selectedNamespaces={draftNamespaces}
              onToggleNamespace={handleToggleDraftNamespace}
              onApply={handleApplyFilter}
              onClear={handleClearFilter}
              isOpen={isFilterOpen}
              onOpenChange={handleOpenFilterChange}
              triggerIsButton
            >
              <Button variant="outline" className="filter-trigger h-10 gap-2 px-3 md:h-10">
                <Filter className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.servers.filter", defaultMessage: "Filter", description: "Servers: button that opens the filter panel, with a count of applied filters; keep it short" })}{appliedFacetCount > 0 && (
                  <Chip size="sm" variant="soft" className="ml-1.5">
                    {appliedFacetCount}
                  </Chip>
                )}
              </Button>
            </FilterPopover>
          </div>
        </div>
      )}

      {isMobile && (
        <div className="flex items-center gap-2">
          <div className="relative flex-1">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-foreground/60" />
            <Input
              placeholder={intl.formatMessage({ id: "web.routes.servers.search", defaultMessage: "Search…", description: "Servers: placeholder inside the search box shown on narrow screens; the short form of the search prompt" })}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className="h-10 w-full pl-9 rounded-xl"
              aria-label={intl.formatMessage({ id: "web.routes.servers.search_servers_2", defaultMessage: "Search servers", description: "Servers: screen-reader name of the server search box on wide and narrow screens; not shown on screen" })}
            />
          </div>
          <FilterPopover
            fields={locationField}
            games={distinctGames}
            selectedGames={draftGames}
            onToggleGame={handleToggleDraftGame}
            namespaces={distinctNamespaces}
            selectedNamespaces={draftNamespaces}
            onToggleNamespace={handleToggleDraftNamespace}
            onApply={handleApplyFilter}
            onClear={handleClearFilter}
            isOpen={isFilterOpen}
            onOpenChange={handleOpenFilterChange}
            triggerIsButton
          >
            <Button isIconOnly variant="outline" className="filter-trigger relative h-10 w-10">
              <span className="sr-only">{intl.formatMessage({ id: "web.routes.servers.filter", defaultMessage: "Filter", description: "Servers: button that opens the filter panel, with a count of applied filters; keep it short" })}</span>
              <SlidersHorizontal className="h-[18px] w-[18px]" />
              {appliedFacetCount > 0 && <span className="absolute -right-1 -top-1 rounded-full bg-accent px-1 text-[10px] text-accent-foreground">{appliedFacetCount}</span>}
            </Button>
          </FilterPopover>
        </div>
      )}

      {isMobile ? (
        <div className="space-y-3">
          {isLoading && (
            <Card className="p-10 text-center text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.servers.loading", defaultMessage: "Loading…", description: "Servers: text shown in a card while the server list is loading, in place of the list" })}</Card>
          )}
          {!isLoading && visible.length === 0 && (
            <Card className="p-12 text-center text-sm text-foreground/60">{error || fleet?.partial ? intl.formatMessage({ id: "web.routes.servers.no_data_for_filter", defaultMessage: "No server data available for this filter.", description: "Servers: empty-list message when server data is unavailable or partial" }) : intl.formatMessage({ id: "web.routes.servers.no_servers_match", defaultMessage: "No servers match.", description: "Servers: empty-list message when no servers match the filter" })}</Card>
          )}
          {visible.map((gs) => (
            <ServerCard
              key={targetKey(resourceTarget(gs))}
              gs={gs}
              templates={templatesByCluster.get(resourceTarget(gs).cluster)}
              gameCodes={gameCodes}
            />
          ))}


        </div>
      ) : (
          <Table.Root>
            <Table.ScrollContainer>
              <Table.Content aria-label={intl.formatMessage({ id: "web.routes.servers.server_list", defaultMessage: "Server list", description: "Servers: hidden name of the server list table, read only by screen readers" })} keyboardNavigationBehavior="arrow">
                <Table.Header>
                  <Table.Column id="name" isRowHeader>{intl.formatMessage({ id: "web.routes.servers.name", defaultMessage: "Name", description: "Servers: column heading for the server name; keep it short" })}</Table.Column>
                  <Table.Column id="game">{intl.formatMessage({ id: "web.routes.servers.game", defaultMessage: "Game", description: "Servers: column heading for the game each server runs; keep it short" })}</Table.Column>
                  <Table.Column id="status">{intl.formatMessage({ id: "web.routes.servers.status", defaultMessage: "Status", description: "Servers: column heading for the server state, such as running or stopped; keep it short" })}</Table.Column>
                  <Table.Column id="cpu">{intl.formatMessage({ id: "web.routes.servers.cpu", defaultMessage: "CPU", description: "Servers: column heading for CPU use per server; CPU is a technical term, usually left untranslated; keep it short" })}</Table.Column>
                  <Table.Column id="memory">{intl.formatMessage({ id: "web.routes.servers.memory", defaultMessage: "Memory", description: "Servers: column heading for memory use per server; keep it short" })}</Table.Column>
                  <Table.Column id="players">{intl.formatMessage({ id: "web.routes.servers.players", defaultMessage: "Players", description: "Servers: column heading for the number of players online on each server; keep it short" })}</Table.Column>
                  <Table.Column id="node">{intl.formatMessage({ id: "web.routes.servers.node", defaultMessage: "Node", description: "Servers: column heading for the cluster node each server runs on; keep it short" })}</Table.Column>
                  <Table.Column id="actions" className="text-right">{intl.formatMessage({ id: "web.routes.servers.actions", defaultMessage: "Actions", description: "Servers: column heading for the row buttons such as start, stop and restart; keep it short" })}</Table.Column>
                </Table.Header>
                <Table.Body
                  renderEmptyState={() => (
                    <div className="text-center py-10 text-foreground/60">
                      {isLoading
                        ? intl.formatMessage({ id: "web.routes.servers.loading_servers", defaultMessage: "Loading…", description: "Servers: table empty state while servers load" })
                        : error || fleet?.partial
                          ? intl.formatMessage({ id: "web.routes.servers.no_data_for_filter", defaultMessage: "No server data available for this filter.", description: "Servers: empty-list message when server data is unavailable or partial" })
                          : intl.formatMessage({ id: "web.routes.servers.no_servers_match", defaultMessage: "No servers match.", description: "Servers: empty-list message when no servers match the filter" })}
                    </div>
                  )}
                >
              {visible.map((gs) => (
                <Table.Row key={targetKey(resourceTarget(gs))}>
                  <Table.Cell>
                    <div className="flex items-center gap-3">
                      <GameIcon
                        game={gs.spec.templateRef.name}
                        icon={byName.get(templateKey(resourceTarget(gs).cluster, gs.spec.templateRef.name))?.spec.icon}
                        code={gameCodes.get(templateKey(resourceTarget(gs).cluster, gs.spec.templateRef.name))}
                        size="sm"
                      />
                      <div className="min-w-0">
                        <Link
                          to="/servers/$name"
                          params={{ name: gs.metadata.name }}
                          search={targetSearch(resourceTarget(gs))}
                          className="truncate font-mono text-sm text-foreground hover:text-primary"
                        >
                          {gs.metadata.name}
                        </Link>
                        <div className="truncate text-xs text-muted">{targetLabel(resourceTarget(gs))}</div>
                      </div>
                    </div>
                  </Table.Cell>
                  <Table.Cell>{gs.spec.templateRef.name}</Table.Cell>
                  <Table.Cell>
                    {(() => {
                      const { phase, asleep } = serverRowData(intl, gs);
                      return <PhaseChip phase={phase} asleep={asleep} />;
                    })()}
                  </Table.Cell>
                  <Table.Cell>
                    {(() => {
                      const { cpuLabel } = serverRowData(intl, gs);
                      return <span className="font-mono">{cpuLabel}</span>;
                    })()}
                  </Table.Cell>
                  <Table.Cell>
                    {(() => {
                      const { memLabel } = serverRowData(intl, gs);
                      return <span className="font-mono">{memLabel}</span>;
                    })()}
                  </Table.Cell>
                  <Table.Cell>
                    {(() => {
                      const { playersLabel } = serverRowData(intl, gs);
                      return <span className="font-mono">{playersLabel}</span>;
                    })()}
                  </Table.Cell>
                  <Table.Cell>
                    {(() => {
                      const { node } = serverRowData(intl, gs);
                      return <span className="font-mono text-foreground/60">{node ?? emptyValue}</span>;
                    })()}
                  </Table.Cell>
                  <Table.Cell className="text-right">
                    {(() => {
                      const { phase, asleep } = serverRowData(intl, gs);
                      return <ServerLifecycleActions gs={gs} phase={phase} asleep={asleep} pending={act.isPending} onAct={act.mutate} />;
                    })()}
                  </Table.Cell>
                </Table.Row>
              ))}

                </Table.Body>
              </Table.Content>
            </Table.ScrollContainer>
          </Table.Root>
      )}
    </div>
  );
}
