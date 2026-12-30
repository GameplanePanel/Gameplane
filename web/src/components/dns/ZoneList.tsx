// DNS zones card of Admin settings (spec 046, T059; designs 440032010-1877
// list, -2380 empty, -2879 DNS not enabled, -3352 row menu, -7159 mobile).
// It lists the zones of every cluster the admin can reach, with Test and a
// row menu (details, edit, pause or resume, disconnect), and owns the add,
// edit and disconnect dialogs.
import { useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import { Button, Card, Chip, Table } from "@heroui/react";
import { buttonVariants } from "@heroui/styles";
import { Info, MoreHorizontal, Pencil, Plus, Power, Server, Trash2 } from "lucide-react";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/DropdownMenu";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { createDNSZone } from "@/lib/api";
import { can, identityDenied, useMe } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useMediaQuery } from "@/lib/media";
import { formatRelative } from "@/lib/utils";
import type { DNSZoneView } from "@/types";
import { AddZoneDialog, type AddZoneRequest } from "./AddZoneDialog";
import { DisconnectZoneDialog } from "./DisconnectZoneDialog";
import { EditZoneDialog } from "./EditZoneDialog";
import { dnsCommonMessages as C, zoneListMessages as M } from "./messages";
import {
  PROVIDER_LABEL,
  dnsErrorText,
  useDnsClusters,
  useDnsZones,
  zoneBadge,
  zoneHasProblem,
  zoneMessageClass,
} from "./model";
import { useZoneActions } from "./useZoneActions";

const COLUMN_CLASS = "px-3 py-2 text-xs font-normal text-muted";

export function ZoneList({ onOpenAddons }: {
  /** Opens the Add-ons section, offered when the DNS add-on is not installed. */
  onOpenAddons?: () => void;
}) {
  const meQuery = useMe();
  const isAdmin = !identityDenied(meQuery.error) && can(meQuery.data, "*");
  const clusterQuery = useDnsClusters();
  const zoneQuery = useDnsZones(isAdmin ? clusterQuery.clusters : [], isAdmin);
  // Withdraw drafts, credentials and notices together if the actor or any
  // available destination changes. Normal status refreshes preserve the form.
  const key = JSON.stringify([meQuery.data?.id, isAdmin, zoneQuery.enabledClusters.map(c => c.name).sort()]);
  return <ZoneListContent key={key} isAdmin={isAdmin} identityPending={meQuery.isPending}
    clusterQuery={clusterQuery} zoneQuery={zoneQuery} onOpenAddons={onOpenAddons} />;
}

function ZoneListContent({isAdmin, identityPending, clusterQuery, zoneQuery, onOpenAddons}: {
  isAdmin: boolean;
  identityPending: boolean;
  clusterQuery: ReturnType<typeof useDnsClusters>;
  zoneQuery: ReturnType<typeof useDnsZones>;
  onOpenAddons?: () => void;
}) {
  const intl = useOptionalIntl();
  const navigate = useNavigate();
  const mobile = useMediaQuery("(max-width: 767px)");
  const [pageError, setPageError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [dialogError, setDialogError] = useState<string | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const [editing, setEditing] = useState<DNSZoneView | null>(null);
  const [disconnecting, setDisconnecting] = useState<DNSZoneView | null>(null);

  const clusterLabel = (name: string) => clusterQuery.clusters.find((c) => c.name === name)?.label ?? name;

  const actions = useZoneActions({
    onError: setPageError,
    onNotice: setNotice,
    onDialogError: setDialogError,
    onSaved: () => setEditing(null),
    onRemoved: () => setDisconnecting(null),
  });

  const create = useMutation({
    mutationFn: ({ body, cluster }: AddZoneRequest) => createDNSZone(body, cluster),
    onSuccess: async () => {
      setAddOpen(false);
      setDialogError(null);
      setPageError(null);
      await actions.invalidate();
    },
    onError: (err) => setDialogError(dnsErrorText(intl, err)),
  });

  const openAdd = () => {
    setDialogError(null);
    create.reset();
    setAddOpen(true);
  };
  const openEdit = (zone: DNSZoneView) => {
    setDialogError(null);
    actions.save.reset();
    setEditing(zone);
  };
  const openDisconnect = (zone: DNSZoneView) => {
    setDialogError(null);
    actions.remove.reset();
    setDisconnecting(zone);
  };
  const openDetails = (zone: DNSZoneView) =>
    void navigate({ to: "/admin/dns-zones/$name", params: { name: zone.name }, search: { cluster: zone.cluster } });

  const lastSync = (zone: DNSZoneView) =>
    zone.lastSyncTime ? formatRelative(zone.lastSyncTime, intl) : intl.formatMessage(M.never);

  const stateChip = (zone: DNSZoneView) => {
    const badge = zoneBadge(zone);
    return <Chip color={badge.color} size="sm" variant="soft">{intl.formatMessage(badge.label)}</Chip>;
  };

  const problemLine = (zone: DNSZoneView) => {
    if (zone.paused) {
      return <p className="text-xs text-muted">{intl.formatMessage(M.pausedNote, { count: zone.ownedRecords })}</p>;
    }
    if (zoneHasProblem(zone)) {
      return <p className={`text-xs ${zoneMessageClass(zone.state)}`}>{zone.message}</p>;
    }
    return null;
  };

  const testButton = (zone: DNSZoneView) => (
    <Button
      variant="outline"
      size="sm"
      className="text-xs"
      aria-label={intl.formatMessage(M.testFor, { zone: zone.zone })}
      isDisabled={actions.test.isPending}
      onPress={() => actions.test.mutate(zone)}
    >
      {intl.formatMessage(M.test)}
    </Button>
  );

  const rowMenu = (zone: DNSZoneView) => (
    <DropdownMenu>
      <DropdownMenuTrigger
        className={buttonVariants({ isIconOnly: true, variant: "ghost", size: "sm" })}
        aria-label={intl.formatMessage(M.actionsFor, { zone: zone.zone })}
      >
        <MoreHorizontal className="h-4 w-4" />
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem icon={<Info className="h-4 w-4" />} label={intl.formatMessage(M.viewDetails)} onSelect={() => openDetails(zone)} />
        <DropdownMenuItem icon={<Pencil className="h-4 w-4" />} label={intl.formatMessage(M.editZone)} onSelect={() => openEdit(zone)} />
        <DropdownMenuItem
          icon={<Power className="h-4 w-4" />}
          label={intl.formatMessage(zone.paused ? M.resumeChanges : M.pauseChanges)}
          disabled={actions.setPaused.isPending}
          onSelect={() => actions.setPaused.mutate({ zone, paused: !zone.paused })}
        />
        <DropdownMenuSeparator />
        <DropdownMenuItem icon={<Trash2 className="h-4 w-4" />} label={intl.formatMessage(M.disconnectZone)} destructive onSelect={() => openDisconnect(zone)} />
      </DropdownMenuContent>
    </DropdownMenu>
  );

  const zoneLink = (zone: DNSZoneView) => (
    <Link
      to="/admin/dns-zones/$name"
      params={{ name: zone.name }}
      search={{ cluster: zone.cluster }}
      className="break-all font-medium hover:underline"
    >
      {zone.zone}
    </Link>
  );

  const kindText = (zone: DNSZoneView) => intl.formatMessage(zone.kind === "Hosted" ? C.kindHosted : C.kindProvider);
  const providerText = (zone: DNSZoneView) =>
    zone.provider ? intl.formatMessage(PROVIDER_LABEL[zone.provider]) : intl.formatMessage(C.none);

  const zones = zoneQuery.zones;
  const currentZone = (item: DNSZoneView) => zones.some(zone => zone.cluster === item.cluster &&
    zone.name === item.name && zone.zone === item.zone && zone.kind === item.kind && zone.provider === item.provider);
  if (editing && !currentZone(editing)) setEditing(null);
  if (disconnecting && !currentZone(disconnecting)) setDisconnecting(null);
  const loading = identityPending || (isAdmin && (clusterQuery.isPending || zoneQuery.isPending));
  const disabled = zoneQuery.allDisabled;
  const canAdd = isAdmin && !loading && !disabled && zoneQuery.enabledClusters.length > 0;

  const centered = (icon: ReactNode, title: string, text: string, action?: ReactNode) => (
    <div className="flex flex-col items-center gap-3 px-4 py-12 text-center">
      <div className="flex h-12 w-12 items-center justify-center rounded-full bg-surface text-muted">{icon}</div>
      <div className="text-base font-medium">{title}</div>
      <p className="max-w-md text-sm text-muted">{text}</p>
      {action}
    </div>
  );

  let body: ReactNode;
  if (loading) {
    body = <LoadingCard />;
  } else if (!isAdmin) {
    body = <p className="text-sm text-muted">{intl.formatMessage(C.notAdmin)}</p>;
  } else if (clusterQuery.error && clusterQuery.clusters.length === 0) {
    body = <ErrorCard message={dnsErrorText(intl, clusterQuery.error)} onRetry={clusterQuery.refetch} />;
  } else if (disabled) {
    body = centered(
      <Server className="h-6 w-6" />,
      intl.formatMessage(M.disabledTitle),
      intl.formatMessage(M.disabledText),
      onOpenAddons && (
        <Button variant="primary" size="sm" className="text-xs" onPress={onOpenAddons}>
          {intl.formatMessage(M.openAddons)}
        </Button>
      ),
    );
  } else if (zones.length === 0 && zoneQuery.failures.length === 0) {
    body = centered(
      <Server className="h-6 w-6" />,
      intl.formatMessage(M.emptyTitle),
      intl.formatMessage(M.emptyText),
      canAdd ? (
        <Button variant="primary" size="sm" className="text-xs" onPress={openAdd}>
          <Plus className="h-3.5 w-3.5" />
          {intl.formatMessage(M.addZone)}
        </Button>
      ) : undefined,
    );
  } else if (mobile) {
    body = (
      <div role="list" aria-label={intl.formatMessage(M.title)} className="space-y-3">
        {zones.map((zone) => (
          <div key={`${zone.cluster}/${zone.name}`} role="listitem" data-testid="dns-zone-row" className="min-w-0 space-y-2 rounded-lg border border-border p-4">
            <div className="flex min-w-0 items-start justify-between gap-2">
              {zoneLink(zone)}
              {stateChip(zone)}
            </div>
            <p className="text-xs text-muted">
              {zone.kind === "Hosted"
                ? intl.formatMessage(M.mobileHosted, { kind: intl.formatMessage(C.kindHostedByGameplane), cluster: clusterLabel(zone.cluster) })
                : intl.formatMessage(M.mobileProvider, { kind: kindText(zone), provider: providerText(zone), cluster: clusterLabel(zone.cluster) })}
            </p>
            <p className="text-xs text-muted">
              {zone.lastSyncTime
                ? intl.formatMessage(M.mobileSynced, { count: zone.ownedRecords, when: formatRelative(zone.lastSyncTime, intl) })
                : intl.formatMessage(M.mobileNeverSynced, { count: zone.ownedRecords })}
            </p>
            {problemLine(zone)}
            <div className="flex items-center justify-between gap-2">
              {testButton(zone)}
              {rowMenu(zone)}
            </div>
          </div>
        ))}
      </div>
    );
  } else {
    body = (
      <Table.Root>
        <Table.ScrollContainer>
          <Table.Content aria-label={intl.formatMessage(M.title)} keyboardNavigationBehavior="arrow" className="w-full min-w-[820px] text-left text-sm">
            <Table.Header>
              <Table.Column id="zone" isRowHeader className={COLUMN_CLASS}>{intl.formatMessage(M.colZone)}</Table.Column>
              <Table.Column id="kind" className={COLUMN_CLASS}>{intl.formatMessage(M.colKind)}</Table.Column>
              <Table.Column id="provider" className={COLUMN_CLASS}>{intl.formatMessage(M.colProvider)}</Table.Column>
              <Table.Column id="cluster" className={COLUMN_CLASS}>{intl.formatMessage(M.colCluster)}</Table.Column>
              <Table.Column id="state" className={COLUMN_CLASS}>{intl.formatMessage(M.colState)}</Table.Column>
              <Table.Column id="records" className={COLUMN_CLASS}>{intl.formatMessage(M.colRecords)}</Table.Column>
              <Table.Column id="lastSync" className={COLUMN_CLASS}>{intl.formatMessage(M.colLastSync)}</Table.Column>
              <Table.Column id="actions" className={COLUMN_CLASS}>{intl.formatMessage(M.colActions)}</Table.Column>
            </Table.Header>
            <Table.Body>
              {zones.map((zone) => (
                <Table.Row key={`${zone.cluster}/${zone.name}`} id={`${zone.cluster}/${zone.name}`} className="border-b border-border align-top last:border-0" data-testid="dns-zone-row">
                  <Table.Cell className="px-3 py-3">
                    <div className="space-y-1.5">
                      {zoneLink(zone)}
                      {problemLine(zone)}
                    </div>
                  </Table.Cell>
                  <Table.Cell className="px-3 py-3">
                    <Chip color="default" size="sm" variant="soft">{kindText(zone)}</Chip>
                  </Table.Cell>
                  <Table.Cell className="px-3 py-3 text-xs">{providerText(zone)}</Table.Cell>
                  <Table.Cell className="px-3 py-3 text-xs text-muted">{clusterLabel(zone.cluster)}</Table.Cell>
                  <Table.Cell className="px-3 py-3">{stateChip(zone)}</Table.Cell>
                  <Table.Cell className="px-3 py-3">{zone.ownedRecords}</Table.Cell>
                  <Table.Cell className="px-3 py-3 text-xs text-muted">{lastSync(zone)}</Table.Cell>
                  <Table.Cell className="px-3 py-3">
                    <div className="flex items-center gap-1">
                      {testButton(zone)}
                      {rowMenu(zone)}
                    </div>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
      </Table.Root>
    );
  }

  const listShown = isAdmin && !loading && !disabled && (zones.length > 0 || zoneQuery.failures.length > 0);

  return (
    <>
      <Card role="region" aria-label={intl.formatMessage(M.title)} className="space-y-4" data-testid="dns-zones-card">
        <Card.Header className="flex flex-wrap items-start justify-between gap-3 pb-2">
          <div className="min-w-0 flex-1 space-y-2">
            <div className="text-base font-medium">{intl.formatMessage(M.title)}</div>
            <div className="text-xs text-muted">{intl.formatMessage(M.description)}</div>
          </div>
          {canAdd && (
            <Button variant="primary" size="sm" className="text-xs" onPress={openAdd}>
              <Plus className="h-3.5 w-3.5" />
              {intl.formatMessage(M.addZone)}
            </Button>
          )}
        </Card.Header>
        <Card.Content className="space-y-4">
          {pageError && (
            <div role="alert" className="rounded border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">{pageError}</div>
          )}
          {notice && !pageError && (
            <div role="status" className="rounded border border-border bg-surface/40 px-3 py-2 text-xs text-muted">{notice}</div>
          )}
          {isAdmin && !loading && zoneQuery.failures.map((failure) => (
            <div key={failure.cluster.name} role="alert" className="rounded border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-warning">
              {intl.formatMessage(M.clusterFailed, { cluster: failure.cluster.label, error: dnsErrorText(intl, failure.error) })}
            </div>
          ))}
          {body}
          {listShown && (
            <p className="flex items-start gap-2 text-xs text-muted">
              <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>{intl.formatMessage(M.footer)}</span>
            </p>
          )}
        </Card.Content>
      </Card>

      <AddZoneDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        clusters={zoneQuery.enabledClusters}
        busy={create.isPending}
        error={dialogError}
        onSubmit={(request) => create.mutate(request)}
      />
      <EditZoneDialog
        zone={editing}
        onOpenChange={(open) => {
          if (!open) setEditing(null);
        }}
        busy={actions.save.isPending}
        error={dialogError}
        onSubmit={(zone, patch) => actions.save.mutate({ zone, patch })}
      />
      <DisconnectZoneDialog
        zone={disconnecting}
        onOpenChange={(open) => {
          if (!open) setDisconnecting(null);
        }}
        busy={actions.remove.isPending}
        error={dialogError}
        onConfirm={(zone, keepRecords) => actions.remove.mutate({ zone, keepRecords })}
      />
    </>
  );
}
