// DNS zone detail (spec 046, T059; designs 440032010-7391 provider, -8098
// credentials rejected, -8805 paused, -9551 hosted, -10123 hosted without
// records, -10599 disconnect). Header with the zone actions, a summary card
// and the records card.
import { useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Chip } from "@heroui/react";
import { ChevronLeft, Info, Pencil, RefreshCcw } from "lucide-react";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { useOptionalIntl } from "@/lib/i18n/format";
import { formatRelative } from "@/lib/utils";
import type { DNSZoneView } from "@/types";
import { DisconnectZoneDialog } from "./DisconnectZoneDialog";
import { EditZoneDialog } from "./EditZoneDialog";
import { HostedRecordsTable } from "./HostedRecordsTable";
import { dnsCommonMessages as C, zoneDetailMessages as M, zoneDialogMessages as D } from "./messages";
import {
  PROVIDER_LABEL,
  dnsErrorText,
  dnsZoneQuery,
  isDnsDisabled,
  useDnsClusters,
  zoneBadge,
  zoneHasProblem,
  zoneMessageClass,
} from "./model";
import { useZoneActions } from "./useZoneActions";

function SummaryRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-1 gap-1 sm:grid-cols-[minmax(0,11rem)_1fr] sm:gap-4">
      <dt className="text-sm text-muted">{label}</dt>
      <dd className="min-w-0 text-sm">{children}</dd>
    </div>
  );
}

export function ZoneDetail({ name, cluster }: { name: string; cluster: string }) {
  const intl = useOptionalIntl();
  const navigate = useNavigate();
  const [pageError, setPageError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [dialogError, setDialogError] = useState<string | null>(null);
  const [editing, setEditing] = useState<DNSZoneView | null>(null);
  const [disconnecting, setDisconnecting] = useState<DNSZoneView | null>(null);

  const clusters = useDnsClusters();
  const clusterLabel = clusters.clusters.find((c) => c.name === cluster)?.label ?? cluster;

  // Set once the zone is disconnected: the page then stops reading the zone
  // (a refetch would answer 404) while it navigates back to the list.
  const [removed, setRemoved] = useState(false);

  const zoneQuery = useQuery({ ...dnsZoneQuery(name, cluster), enabled: !removed });

  if (zoneQuery.isError) {
    if (editing) setEditing(null);
    if (disconnecting) setDisconnecting(null);
    if (pageError) setPageError(null);
    if (notice) setNotice(null);
  }
  const backToList = () => void navigate({ to: "/admin", search: { section: "dnsZones" } });

  const actions = useZoneActions({
    onError: setPageError,
    onNotice: setNotice,
    onDialogError: setDialogError,
    onSaved: () => setEditing(null),
    onRemoved: () => {
      setRemoved(true);
      setDisconnecting(null);
      backToList();
    },
  });

  const back = (
    <Link to="/admin" search={{ section: "dnsZones" }} className="inline-flex items-center gap-1 text-sm text-muted hover:text-fg">
      <ChevronLeft className="h-4 w-4" />
      {intl.formatMessage(M.back)}
    </Link>
  );

  if (removed || zoneQuery.isLoading) {
    return <div className="space-y-4">{back}<LoadingCard /></div>;
  }
  if (zoneQuery.isError || !zoneQuery.data) {
    const message = isDnsDisabled(zoneQuery.error) ? intl.formatMessage(M.notFound) : dnsErrorText(intl, zoneQuery.error);
    return <div className="space-y-4">{back}<ErrorCard message={message} onRetry={() => void zoneQuery.refetch()} /></div>;
  }

  // The cluster of the zone is the one that was asked, whatever the body says.
  const zone: DNSZoneView = { ...zoneQuery.data, cluster };
  const hosted = zone.kind === "Hosted";
  const badge = zoneBadge(zone);
  const seconds = (count: number) => intl.formatMessage(M.seconds, { count });
  const lastSync = zone.lastSyncTime ? formatRelative(zone.lastSyncTime, intl) : intl.formatMessage(M.never);
  const mono = "break-all font-mono text-xs leading-5";
  // Zone file notation: both SOA names are written with their trailing dot.
  const soaNames = zone.hosted ? `${zone.hosted.soa.mname}. ${zone.hosted.soa.rname}.` : "";

  const credentialsKinds =
    zone.provider === "ovh" ? intl.formatMessage(M.credentialsOvh)
      : zone.provider === "rfc2136" ? intl.formatMessage(M.credentialsRfc)
        : intl.formatMessage(D.apiToken);
  const lastCheck =
    zone.state === "Connected" ? intl.formatMessage(M.checkPassed)
      : zone.state === "Pending" ? intl.formatMessage(M.checkPending)
        : intl.formatMessage(M.checkFailed);

  return (
    <div className="space-y-4" data-testid="dns-zone-detail">
      {back}

      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 flex-wrap items-center gap-3">
          <h2 className="break-all text-xl font-semibold">{zone.zone}</h2>
          <Chip color={badge.color} size="sm" variant="soft">{intl.formatMessage(badge.label)}</Chip>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" isDisabled={actions.test.isPending} onPress={() => actions.test.mutate(zone)}>
            <RefreshCcw className="h-4 w-4" />
            {intl.formatMessage(M.test)}
          </Button>
          <Button
            variant="outline"
            size="sm"
            onPress={() => {
              setDialogError(null);
              actions.save.reset();
              setEditing(zone);
            }}
          >
            <Pencil className="h-4 w-4" />
            {intl.formatMessage(M.edit)}
          </Button>
          <Button variant="outline" size="sm" isDisabled={actions.setPaused.isPending} onPress={() => actions.setPaused.mutate({ zone, paused: !zone.paused })}>
            {intl.formatMessage(zone.paused ? M.resume : M.pause)}
          </Button>
          <Button
            variant="danger-soft"
            size="sm"
            onPress={() => {
              setDialogError(null);
              actions.remove.reset();
              setDisconnecting(zone);
            }}
          >
            {intl.formatMessage(M.disconnect)}
          </Button>
        </div>
      </div>

      {zone.paused && <p className="text-sm text-muted">{intl.formatMessage(M.pausedNote, { count: zone.ownedRecords })}</p>}
      {zoneHasProblem(zone) && <p role="alert" className={`text-sm ${zoneMessageClass(zone.state)}`}>{zone.message}</p>}
      {pageError && (
        <div role="alert" className="rounded border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">{pageError}</div>
      )}
      {notice && !pageError && (
        <div role="status" className="rounded border border-border bg-surface/40 px-3 py-2 text-xs text-muted">{notice}</div>
      )}

      <Card data-testid="dns-zone-summary">
        <Card.Content className="space-y-4">
          <div className="grid grid-cols-1 gap-x-8 gap-y-3 lg:grid-cols-2">
            <dl className="space-y-3">
              <SummaryRow label={intl.formatMessage(M.kind)}>
                {intl.formatMessage(hosted ? C.kindHostedByGameplane : C.kindProviderApi)}
              </SummaryRow>
              {!hosted && zone.provider && (
                <SummaryRow label={intl.formatMessage(M.provider)}>{intl.formatMessage(PROVIDER_LABEL[zone.provider])}</SummaryRow>
              )}
              <SummaryRow label={intl.formatMessage(M.cluster)}>{clusterLabel}</SummaryRow>
              <SummaryRow label={intl.formatMessage(M.defaultTtl)}>{seconds(zone.defaultTTL)}</SummaryRow>
              {hosted && zone.serial !== undefined && (
                <SummaryRow label={intl.formatMessage(M.serial)}><span className="font-mono text-xs">{zone.serial}</span></SummaryRow>
              )}
              {hosted && (
                <>
                  <SummaryRow label={intl.formatMessage(M.lastSync)}>{lastSync}</SummaryRow>
                  <SummaryRow label={intl.formatMessage(M.recordsOwned)}>{zone.ownedRecords}</SummaryRow>
                </>
              )}
            </dl>
            {hosted ? (
              <dl className="space-y-3">
                {zone.hosted && (
                  <>
                    <SummaryRow label={intl.formatMessage(M.soa)}>
                      <div className={mono}>{soaNames}</div>
                      <div className={mono}>
                        {intl.formatMessage(M.soaTimers, {
                          refresh: String(zone.hosted.soa.refresh),
                          retry: String(zone.hosted.soa.retry),
                          expire: String(zone.hosted.soa.expire),
                          minimum: String(zone.hosted.soa.minimum),
                        })}
                      </div>
                    </SummaryRow>
                    <SummaryRow label={intl.formatMessage(M.nameServers)}>
                      {zone.hosted.nameservers.map((ns) => <div key={ns} className={mono}>{ns}</div>)}
                    </SummaryRow>
                    <SummaryRow label={intl.formatMessage(M.secondaries)}>
                      {(zone.hosted.secondaries ?? []).length === 0
                        ? intl.formatMessage(C.none)
                        : (zone.hosted.secondaries ?? []).map((s, i) => (
                          <div key={i} className={mono}>{intl.formatMessage(M.secondaryLine, { address: s.address, secret: s.tsigSecretRef })}</div>
                        ))}
                    </SummaryRow>
                  </>
                )}
              </dl>
            ) : (
              <dl className="space-y-3">
                <SummaryRow label={intl.formatMessage(M.credentials)}>
                  <span className="flex flex-wrap items-center gap-2">
                    <span>{credentialsKinds}</span>
                    <Chip color={zone.credentialsSet ? "success" : "danger"} size="sm" variant="soft">
                      {intl.formatMessage(zone.credentialsSet ? D.credentialsSet : D.credentialsNotSet)}
                    </Chip>
                  </span>
                </SummaryRow>
                <SummaryRow label={intl.formatMessage(M.lastSync)}>{lastSync}</SummaryRow>
                <SummaryRow label={intl.formatMessage(M.ownedByGameplane)}>{zone.ownedRecords}</SummaryRow>
                <SummaryRow label={intl.formatMessage(M.lastCheck)}>
                  <span className={zone.state === "Connected" ? undefined : zone.state === "Pending" ? "text-muted" : zoneMessageClass(zone.state)}>{lastCheck}</span>
                </SummaryRow>
              </dl>
            )}
          </div>
          {hosted && (
            <p className="flex items-start gap-2 text-xs text-muted">
              <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>{intl.formatMessage(M.hostedNote)}</span>
            </p>
          )}
        </Card.Content>
      </Card>

      {/* Keyed by zone, so an open record editor never carries over to another zone. */}
      <HostedRecordsTable key={`${cluster}/${name}`} zone={zone} />

      <EditZoneDialog
        zone={editing}
        onOpenChange={(open) => {
          if (!open) setEditing(null);
        }}
        busy={actions.save.isPending}
        error={dialogError}
        onSubmit={(target, patch) => actions.save.mutate({ zone: target, patch })}
      />
      <DisconnectZoneDialog
        zone={disconnecting}
        onOpenChange={(open) => {
          if (!open) setDisconnecting(null);
        }}
        busy={actions.remove.isPending}
        error={dialogError}
        onConfirm={(target, keepRecords) => actions.remove.mutate({ zone: target, keepRecords })}
      />
    </div>
  );
}
