import {useState} from "react";
import {useQuery} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {Card, Select, ListBox, ListBoxItem, Switch, Table} from "@heroui/react";
import {Fleet, located, targetKey, targetLabel, type Located} from "@/lib/fleet";
import {formatRelative, formatRelativeFuture} from "@/lib/utils";
import {useOptionalIntl} from "@/lib/i18n/format";
import {serverLink} from "@/lib/resourceTarget";
import {FleetCoverage} from "@/components/FleetScope";
import type {BackupSchedule} from "@/types";
import {BackupFilters} from "./BackupFilters";
import {ScheduleForm} from "./ScheduleForm";
import {ScheduleActions} from "./ScheduleActions";
import {useScheduleActions} from "./useScheduleActions";
import {eligibleServer,matchesServer,SERVER_OPTION_LABEL,TRAILING_COUNT,type LocationFilterProps} from "./fleetRecovery";

export function SchedulesTabPanel({ location, onLocationChange, locations, servers }: LocationFilterProps) {
  const intl = useOptionalIntl();
  const [search, setSearch] = useState("");
  const [server, setServer] = useState("");
  const [creatingFor, setCreatingFor] = useState<string>("");
  const { data: response, error: fleetError, isLoading: fleetLoading } = useQuery({
    queryKey: ["fleet", "schedules", location],
    queryFn: ({ signal }) => Fleet.schedules({ cluster: location || undefined }, signal),
    refetchInterval: 10000,
  });
  const schedulesFleet = fleetError ? undefined : response;
  const items = (schedulesFleet?.items ?? []).map(located);
  const filtered = items.filter((item) => {
    if (server && !matchesServer(item, server, servers)) return false;
    const q = search.trim().toLowerCase();
    return !q || `${item.metadata.name} ${item.spec.serverRef.name}`.toLowerCase().includes(q);
  });
  const choices = servers.filter(item=>eligibleServer(item,"schedules.create") && eligibleServer(item,"backups.create"));
  const selectedServer = choices.find(item=>targetKey(item.fleetTarget) === creatingFor);
  if (creatingFor && !selectedServer) setCreatingFor("");

  return (
    <div className="space-y-4">
      <FleetCoverage partial={schedulesFleet?.partial} issues={schedulesFleet?.issues} error={fleetError} label={intl.formatMessage({ id: "web.routes.backups.schedules", defaultMessage: "Schedules", description: "Backups: name of the schedules tab, also its table label and the title of its panel; keep it short" })} />
      {fleetLoading && <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.backups.loading_schedules", defaultMessage: "Loading schedules…", description: "Backups: loading text on the schedules tab while schedule data is fetched" })}</p>}
      <BackupFilters
        location={location}
        onLocationChange={onLocationChange}
        locations={locations}
        search={search}
        onSearchChange={setSearch}
        server={server}
        onServerChange={setServer}
        servers={servers}
        trailing={intl.formatMessage(TRAILING_COUNT.schedules, { shown: filtered.length, total: items.length })}
      />
      {choices.length > 0 && <Card className="p-4">
        <div className="flex items-end gap-2">
          <div className="flex-1">
            <label className="text-xs font-medium">{intl.formatMessage({ id: "web.routes.backups.new_schedule_for", defaultMessage: "New schedule for", description: "Backups: label above the server dropdown of the new schedule form" })}</label>
            <Select
              value={creatingFor}
              onChange={(v) => setCreatingFor(v as string)}
              placeholder={intl.formatMessage({ id: "web.routes.backups.select_a_server", defaultMessage: "Select a server…", description: "Backups: grey placeholder of the server dropdown, asking the user to pick a server in the backup dialog or the new schedule form" })}
              aria-label={intl.formatMessage({ id: "web.routes.backups.select_a_server_2", defaultMessage: "Select a server", description: "Backups: accessible name of the server dropdown in the new schedule form" })}
              className="mt-1"
            >
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator className="ml-auto h-4 w-4" />
              </Select.Trigger>
              <Select.Popover>
                <ListBox aria-label={intl.formatMessage({ id: "web.routes.backups.server_options", defaultMessage: "Server options", description: "Backups: accessible name of the list of servers shown when the server dropdown is open" })}>
                  {choices.map((s) => (
                    <ListBoxItem key={targetKey(s.fleetTarget)} id={targetKey(s.fleetTarget)} textValue={intl.formatMessage(SERVER_OPTION_LABEL.label, { name: s.metadata.name, target: targetLabel(s.fleetTarget) })}>
                      {intl.formatMessage(SERVER_OPTION_LABEL.label, { name: s.metadata.name, target: targetLabel(s.fleetTarget) })}
                    </ListBoxItem>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>
          </div>
        </div>
      </Card>}

      {selectedServer && (
        <ScheduleForm key={creatingFor} target={selectedServer.fleetTarget} permissions={selectedServer.fleetPermissions} serverName={selectedServer.metadata.name} onClose={() => setCreatingFor("")} />
      )}

        <Table.Root>
          <Table.ScrollContainer className="@container">
            <Table.Content aria-label={intl.formatMessage({ id: "web.routes.backups.schedules", defaultMessage: "Schedules", description: "Backups: name of the schedules tab, also its table label and the title of its panel; keep it short" })} keyboardNavigationBehavior="arrow">
              <Table.Header>
                <Table.Column key="name" isRowHeader>{intl.formatMessage({ id: "web.routes.backups.name", defaultMessage: "Name", description: "Backups: column heading for the name of each backup, schedule or restore; keep it short" })}</Table.Column>
                <Table.Column key="server">{intl.formatMessage({ id: "web.routes.backups.server", defaultMessage: "Server", description: "Backups: column heading for the server a row belongs to, and the accessible name of the server dropdown in the backup dialog; keep it short" })}</Table.Column>
                <Table.Column key="cron">{intl.formatMessage({ id: "web.routes.backups.cron", defaultMessage: "Cron", description: "Backups: column heading for the cron expression of each schedule; keep it short" })}</Table.Column>
                <Table.Column key="lastrun">{intl.formatMessage({ id: "web.routes.backups.last_run", defaultMessage: "Last run", description: "Backups: column heading for when a schedule last ran; keep it short" })}</Table.Column>
                <Table.Column key="nextrun">{intl.formatMessage({ id: "web.routes.backups.next_run", defaultMessage: "Next run", description: "Backups: column heading for when a schedule runs next; keep it short" })}</Table.Column>
                <Table.Column key="active">{intl.formatMessage({ id: "web.routes.backups.active", defaultMessage: "Active", description: "Backups: column heading for the switch that turns a schedule on or off; keep it short" })}</Table.Column>
                <Table.Column key="actions" className="text-end" />
              </Table.Header>
              <Table.Body renderEmptyState={() => <p className="sticky start-0 w-[100cqw] max-w-full px-6 py-8 text-center text-sm text-muted whitespace-normal">{items.length > 0
                ? intl.formatMessage({ id: "web.routes.backups.no_schedules_match_the_current_filters", defaultMessage: "No schedules match the current filters.", description: "Backups: schedules empty state when filters hide every schedule" })
                : schedulesFleet?.partial || fleetError
                  ? intl.formatMessage({ id: "web.routes.backups.no_schedule_data_available", defaultMessage: "No schedule data available.", description: "Backups: schedules empty state when the list could not be loaded" })
                  : intl.formatMessage({ id: "web.routes.backups.no_schedules_configured_yet", defaultMessage: "No schedules configured yet.", description: "Backups: schedules empty state when none exist" })}</p>}>
                {filtered.map(s=><FleetScheduleRow key={targetKey(s.fleetTarget)} item={s}/>)}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table.Root>
    </div>
  );
}

function FleetScheduleRow({item:s}:{item:Located<BackupSchedule>}) {
  const intl = useOptionalIntl();
  const navigate = useNavigate();
  const {cluster,namespace} = s.fleetTarget;
  const verified = s.fleetTarget.name === s.metadata.name && s.fleetTarget.uid === s.metadata.uid;
  const target = {cluster,namespace,name:s.accessTarget?.name ?? "",uid:verified ? s.accessTarget?.uid : undefined};
  const state = useScheduleActions(target,s,true);
  function openSettings() {
    if (!state.canOpenSettings || !target.uid) return;
    const link = serverLink(target);
    void navigate({...link,search:()=>({...link.search,uid:target.uid,tab:"scheduled-backups" as const})});
  }
  return (
    <Table.Row>
      <Table.Cell>
        <span className="font-mono text-xs">{s.metadata.name}</span><div className="text-xs text-muted">{targetLabel(s.fleetTarget)}</div>
      </Table.Cell>
      <Table.Cell>{s.spec.serverRef.name}</Table.Cell>
      <Table.Cell>
        <span className="font-mono text-xs">{s.spec.schedule}</span>
      </Table.Cell>
      <Table.Cell className="text-foreground/60">
        {formatRelative(s.status?.lastSuccessfulTime, intl)}
      </Table.Cell>
      <Table.Cell className="text-foreground/60">
        {s.spec.suspend ? intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" }) : formatRelativeFuture(s.status?.nextScheduleTime, intl)}
      </Table.Cell>
      <Table.Cell>
        {state.canToggle ? <Switch
          isSelected={!s.spec.suspend}
          isDisabled={state.busy}
          onChange={()=>state.toggle.mutate()}
          aria-label={intl.formatMessage({ id: "web.routes.backups.schedule_active", defaultMessage: "Schedule active", description: "Backups: accessible name of the switch that turns a schedule on or off" })}
        >
          <Switch.Content>
            <Switch.Control>
              <Switch.Thumb />
            </Switch.Control>
          </Switch.Content>
        </Switch> : s.spec.suspend
          ? intl.formatMessage({id:"web.routes.backups.suspended",defaultMessage:"Suspended",description:"Backups: a schedule with future runs paused."})
          : intl.formatMessage({ id: "web.routes.backups.active", defaultMessage: "Active", description: "Backups: column heading for the switch that turns a schedule on or off; keep it short" })}
      </Table.Cell>
      <Table.Cell>
        <ScheduleActions schedule={s} state={state} fleetTarget={s.fleetTarget} onSettings={openSettings} />
      </Table.Cell>
    </Table.Row>
  );
}
