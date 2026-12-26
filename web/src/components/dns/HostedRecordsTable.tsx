// Records card of the zone detail page (spec 046, T059; designs
// 440032010-7391 provider, -9551 hosted, -10123 hosted without records).
// A provider zone lists the records Gameplane owns, read-only. A hosted zone
// lists every record: admin records can be added, edited and deleted, records
// Gameplane created for servers are read-only. While a hosted zone has no
// admin record, a zone file can be imported once.
import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Chip, Table } from "@heroui/react";
import { FileText, Lock, Pencil, Plus, Trash2, Upload } from "lucide-react";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { createDNSRecord, deleteDNSRecord, importDNSZone, listDNSRecords, updateDNSRecord } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSImportResult, DNSRecordInput, DNSRecordRow, DNSZoneView } from "@/types";
import { ImportZoneDialog } from "./ImportZoneDialog";
import { recordMessages as M, zoneDetailMessages as Z } from "./messages";
import { DNS_RECORDS_KEY, DNS_ZONE_KEY, DNS_ZONES_KEY, dnsErrorText, recordBadge, relativeRecordName } from "./model";
import { RecordDialog } from "./RecordDialog";

const COLUMN_CLASS = "px-3 py-2 text-xs font-normal text-muted";

function useRecords(zone: DNSZoneView) {
  return useQuery({
    queryKey: [DNS_RECORDS_KEY, zone.cluster, zone.name],
    queryFn: () => listDNSRecords(zone.name, zone.cluster),
    gcTime: 0,
    refetchInterval: 30_000,
    retry: false,
  });
}

export function HostedRecordsTable({ zone }: { zone: DNSZoneView }) {
  const recordsQuery = useRecords(zone);
  const key = JSON.stringify([zone.cluster, zone.name, zone.kind, recordsQuery.isError]);
  return <RecordsContent key={key} zone={zone} recordsQuery={recordsQuery} />;
}

function RecordsContent({zone, recordsQuery}: { zone: DNSZoneView; recordsQuery: ReturnType<typeof useRecords> }) {
  const intl = useOptionalIntl();
  const queryClient = useQueryClient();
  const hosted = zone.kind === "Hosted";

  const [pageError, setPageError] = useState<string | null>(null);
  const [dialogError, setDialogError] = useState<string | null>(null);
  const [recordOpen, setRecordOpen] = useState(false);
  const [editing, setEditing] = useState<DNSRecordRow | null>(null);
  const [pendingDelete, setPendingDelete] = useState<DNSRecordRow | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [importResult, setImportResult] = useState<DNSImportResult | null>(null);

  const rows = recordsQuery.isSuccess ? recordsQuery.data.items : [];
  const hasAdminRecords = rows.some((r) => r.owner === "admin");

  // A record change also moves the zone's serial and record count.
  const invalidate = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: [DNS_RECORDS_KEY, zone.cluster, zone.name] }),
      queryClient.invalidateQueries({ queryKey: [DNS_ZONE_KEY, zone.cluster, zone.name] }),
      queryClient.invalidateQueries({ queryKey: [DNS_ZONES_KEY] }),
    ]);

  const save = useMutation({
    mutationFn: ({ input, row }: { input: DNSRecordInput; row: DNSRecordRow | null }) =>
      row ? updateDNSRecord(zone.name, row.id, input, zone.cluster) : createDNSRecord(zone.name, input, zone.cluster),
    onSuccess: async () => {
      setRecordOpen(false);
      setDialogError(null);
      setPageError(null);
      await invalidate();
    },
    onError: (err) => setDialogError(dnsErrorText(intl, err)),
  });

  const remove = useMutation({
    mutationFn: (row: DNSRecordRow) => deleteDNSRecord(zone.name, row.id, zone.cluster),
    onSuccess: async () => {
      setPendingDelete(null);
      setPageError(null);
      await invalidate();
    },
    onError: (err) => {
      setPendingDelete(null);
      setPageError(dnsErrorText(intl, err));
    },
  });

  const runImport = useMutation({
    mutationFn: (zoneFile: string) => importDNSZone(zone.name, zoneFile, zone.cluster),
    onSuccess: async (result) => {
      setImportResult(result);
      setDialogError(null);
      setPageError(null);
      await invalidate();
    },
    onError: (err) => setDialogError(dnsErrorText(intl, err)),
  });

  const openAdd = () => {
    setEditing(null);
    setDialogError(null);
    save.reset();
    setRecordOpen(true);
  };
  const openEdit = (row: DNSRecordRow) => {
    setEditing(row);
    setDialogError(null);
    save.reset();
    setRecordOpen(true);
  };
  const openImport = () => {
    setImportResult(null);
    setDialogError(null);
    runImport.reset();
    setImportOpen(true);
  };

  const relName = (row: DNSRecordRow) => relativeRecordName(row.name, zone.zone);

  const addButton = (
    <Button variant="primary" size="sm" className="text-xs" onPress={openAdd}>
      <Plus className="h-3.5 w-3.5" />
      {intl.formatMessage(M.addRecord)}
    </Button>
  );
  const importButton = (
    <Button variant="outline" size="sm" className="text-xs" onPress={openImport}>
      <Upload className="h-3.5 w-3.5" />
      {intl.formatMessage(M.importZoneFile)}
    </Button>
  );

  const title = intl.formatMessage(hosted ? M.hostedTitle : Z.ownedByGameplane);

  let body: ReactNode;
  if (recordsQuery.isLoading) {
    body = <LoadingCard />;
  } else if (recordsQuery.isError) {
    body = <ErrorCard message={dnsErrorText(intl, recordsQuery.error)} onRetry={() => void recordsQuery.refetch()} />;
  } else if (rows.length === 0 && hosted) {
    body = (
      <div className="flex flex-col items-center gap-3 px-4 py-12 text-center">
        <div className="flex h-12 w-12 items-center justify-center rounded-full bg-surface text-muted">
          <FileText className="h-6 w-6" />
        </div>
        <div className="text-base font-medium">{intl.formatMessage(M.emptyTitle)}</div>
        <p className="max-w-md text-sm text-muted">{intl.formatMessage(M.emptyText)}</p>
        <div className="flex flex-wrap items-center justify-center gap-2">
          {addButton}
          {importButton}
        </div>
      </div>
    );
  } else if (rows.length === 0) {
    body = <p className="py-6 text-center text-sm text-muted">{intl.formatMessage(M.emptyProvider)}</p>;
  } else {
    body = (
      <Table.Root>
        <Table.ScrollContainer>
          <Table.Content aria-label={title} keyboardNavigationBehavior="arrow" className="w-full min-w-[760px] text-left text-sm">
            <Table.Header>
              <Table.Column id="name" isRowHeader className={COLUMN_CLASS}>{intl.formatMessage(M.colName)}</Table.Column>
              <Table.Column id="type" className={COLUMN_CLASS}>{intl.formatMessage(M.colType)}</Table.Column>
              <Table.Column id="ttl" className={COLUMN_CLASS}>{intl.formatMessage(M.colTtl)}</Table.Column>
              <Table.Column id="values" className={COLUMN_CLASS}>{intl.formatMessage(M.colValues)}</Table.Column>
              <Table.Column id="owner" className={COLUMN_CLASS}>{intl.formatMessage(M.colOwner)}</Table.Column>
              <Table.Column id="state" className={COLUMN_CLASS}>{intl.formatMessage(M.colState)}</Table.Column>
              <Table.Column id="actions" className={COLUMN_CLASS}>{intl.formatMessage(M.colActions)}</Table.Column>
            </Table.Header>
            <Table.Body>
              {rows.map((row) => {
                const badge = recordBadge(row.state);
                const editable = hosted && row.owner === "admin";
                return (
                  // A hosted zone can hold an admin record and a server record
                  // with the same name and type, so the same id: the row key
                  // carries the owner. PUT and DELETE keep using row.id.
                  <Table.Row key={`${row.owner}/${row.id}`} id={`${row.owner}/${row.id}`} className="border-b border-border last:border-0" data-testid="dns-record-row">
                    <Table.Cell className="break-all px-3 py-3 font-mono text-xs">{relName(row)}</Table.Cell>
                    <Table.Cell className="px-3 py-3 font-mono text-[11px]">{row.type}</Table.Cell>
                    <Table.Cell className="px-3 py-3 text-xs text-muted">{row.ttl}</Table.Cell>
                    <Table.Cell className="px-3 py-3 font-mono text-xs">
                      {row.values.map((value, i) => (
                        <div key={i} className="break-all">{value}</div>
                      ))}
                    </Table.Cell>
                    <Table.Cell className="px-3 py-3">
                      <Chip color={row.owner === "admin" ? "default" : "accent"} size="sm" variant="soft">
                        {intl.formatMessage(row.owner === "admin" ? M.ownerAdmin : M.ownerGameplane)}
                      </Chip>
                      {row.server && <div className="mt-0.5 text-xs text-muted">{row.server}</div>}
                    </Table.Cell>
                    <Table.Cell className="px-3 py-3">
                      <Chip color={badge.color} size="sm" variant="soft">{intl.formatMessage(badge.label)}</Chip>
                    </Table.Cell>
                    <Table.Cell className="px-3 py-3">
                      {editable ? (
                        <div className="flex items-center gap-1">
                          <Button
                            isIconOnly
                            variant="ghost"
                            size="sm"
                            aria-label={intl.formatMessage(M.editFor, { type: row.type, name: relName(row) })}
                            onPress={() => openEdit(row)}
                            className="text-muted hover:text-fg"
                          >
                            <Pencil className="h-4 w-4" />
                          </Button>
                          <Button
                            isIconOnly
                            variant="ghost"
                            size="sm"
                            aria-label={intl.formatMessage(M.deleteFor, { type: row.type, name: relName(row) })}
                            onPress={() => setPendingDelete(row)}
                            className="text-danger hover:bg-danger/10"
                          >
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        </div>
                      ) : (
                        <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-xs text-muted">
                          <Lock className="h-3.5 w-3.5" />
                          {intl.formatMessage(M.readOnly)}
                        </span>
                      )}
                    </Table.Cell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
      </Table.Root>
    );
  }

  return (
    <>
      <Card role="region" aria-label={title} className="space-y-4" data-testid="dns-records-panel">
        <Card.Header className="flex flex-wrap items-start justify-between gap-3 pb-2">
          <div className="min-w-0 flex-1 space-y-2">
            <div className="text-base font-medium">{title}</div>
            <div className="text-xs text-muted">{intl.formatMessage(hosted ? M.hostedDescription : M.providerDescription)}</div>
          </div>
          {hosted && recordsQuery.isSuccess && (
            <div className="flex flex-wrap items-center gap-2">
              {rows.length > 0 && !hasAdminRecords && importButton}
              {addButton}
            </div>
          )}
        </Card.Header>
        <Card.Content className="space-y-4">
          {pageError && (
            <div role="alert" className="rounded border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">{pageError}</div>
          )}
          {body}
        </Card.Content>
      </Card>

      {hosted && recordsQuery.isSuccess && (
        <>
          <RecordDialog
            open={recordOpen}
            onOpenChange={setRecordOpen}
            zone={zone}
            record={editing}
            busy={save.isPending}
            error={dialogError}
            onSubmit={(input, row) => save.mutate({ input, row })}
          />
          <ImportZoneDialog
            open={importOpen}
            onOpenChange={setImportOpen}
            zone={zone}
            busy={runImport.isPending}
            error={dialogError}
            result={importResult}
            onSubmit={(zoneFile) => runImport.mutate(zoneFile)}
          />
          <ConfirmDialog
            open={pendingDelete !== null}
            onOpenChange={(open) => {
              if (!open) setPendingDelete(null);
            }}
            title={pendingDelete ? intl.formatMessage(M.deleteTitle, { type: pendingDelete.type, name: relName(pendingDelete) }) : ""}
            description={intl.formatMessage(M.deleteText)}
            confirmLabel={intl.formatMessage(M.deleteConfirm)}
            destructive
            busy={remove.isPending}
            onConfirm={() => {
              if (pendingDelete) remove.mutate(pendingDelete);
            }}
          />
        </>
      )}
    </>
  );
}
