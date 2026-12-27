import { useState } from "react";
import { useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { Download, Eye, Trash2 } from "lucide-react";
import {
  Button,
  Table,
  TableHeader,
  TableColumn,
  TableBody,
  TableRow,
  TableCell,
  AlertDialogBackdrop,
  AlertDialogContainer,
  AlertDialogDialog,
  AlertDialogHeader,
  AlertDialogHeading,
  AlertDialogBody,
  AlertDialogFooter,
} from "@heroui/react";
import { defineMessages, type IntlShape } from "react-intl";
import { useOptionalIntl, useFormat } from "@/lib/i18n/format";
import { resourceKey, useResourceClient, type ResourceTarget } from "@/lib/resourceTarget";
import { formatBytes, formatRelative } from "@/lib/utils";
import type { NetworkCapture } from "@/types";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { Chip } from "@/components/ui/PhaseChip";
import { captureFilter, formatDuration } from "./captureFormat";

function durationBetween(startedAt: string, completedAt: string, empty: string): string {
  if (!startedAt || !completedAt) return empty;
  const start = new Date(startedAt).getTime();
  const end = new Date(completedAt).getTime();
  if (Number.isNaN(start) || Number.isNaN(end)) return empty;
  return formatDuration((end - start) / 1000);
}

// Expiry badges recolor as the retention window closes in, so an admin
// scanning the table can tell "plenty of time" from "about to be
// GC'd" at a glance (see assets/design-export/json/m5kOm4.json's per-row colors).
function expiryLabel(expiresAt: string, empty: string): { text: string; color: "default" | "warning" | "danger" } {
  const t = new Date(expiresAt).getTime();
  if (Number.isNaN(t)) return { text: empty, color: "default" };
  const secondsLeft = Math.max(0, Math.floor((t - Date.now()) / 1000));
  const h = Math.floor(secondsLeft / 3600);
  const m = Math.floor((secondsLeft % 3600) / 60);
  const text = h ? `${h}h${m ? ` ${m}m` : ""}` : `${m}m`;

  let color: "default" | "warning" | "danger" = "default";
  if (secondsLeft <= 3600) color = "danger";
  else if (secondsLeft <= 21600) color = "warning";

  return { text, color };
}

const phaseColorMap: Record<string, "default" | "success" | "warning" | "danger"> = {
  Pending: "default",
  Running: "warning",
  Completed: "success",
  Failed: "danger",
  Expired: "default",
};

// Display labels for capture phase values. The phase value keeps driving the
// color lookup above; only the text shown in the table is translated.
const phaseMessages = defineMessages({
  Pending: { id: "web.components.capture_widget.phase_pending", defaultMessage: "Pending", description: "Capture table: status chip for a capture that is waiting to start" },
  Running: { id: "web.components.capture_widget.phase_running", defaultMessage: "Running", description: "Capture table: status chip for a capture that is recording" },
  Completed: { id: "web.components.capture_widget.phase_completed", defaultMessage: "Completed", description: "Capture table: status chip for a capture that finished" },
  Failed: { id: "web.components.capture_widget.phase_failed", defaultMessage: "Failed", description: "Capture table: status chip for a capture that failed" },
  Expired: { id: "web.components.capture_widget.phase_expired", defaultMessage: "Expired", description: "Capture table: status chip for a capture whose retention window ended" },
});

function phaseLabel(intl: IntlShape, value: string): string {
  return Object.prototype.hasOwnProperty.call(phaseMessages, value)
    ? intl.formatMessage(phaseMessages[value as keyof typeof phaseMessages])
    : value;
}

export function CaptureHistory({ target, completed, total, canDownload, onCleanupWarning }: {
  target: ResourceTarget;
  completed: NetworkCapture[];
  total: number;
  canDownload: boolean;
  onCleanupWarning: () => void;
}) {
  const intl = useOptionalIntl();
  const fmt = useFormat();
  const {name, namespace: ns} = target;
  const qc = useQueryClient();
  const { Captures } = useResourceClient(target);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<NetworkCapture | null>(null);
  const reviewed = deleteTarget?.uid && completed.find(row =>
    row.uid === deleteTarget.uid && row.captureId === deleteTarget.captureId &&
    row.createdAt === deleteTarget.createdAt && row.controls?.delete === true);
  if (deleteTarget && !reviewed) setDeleteTarget(null);
  if (expandedId && !completed.some(row => (row.uid || row.captureId) === expandedId)) setExpandedId(null);
  // History can disappear during a denied refresh and return before the DELETE finishes.
  const deleteKey = resourceKey(target, "capture-delete");
  const deleting = useIsMutating({ mutationKey: deleteKey, exact: true }) > 0;
  const deleteMut = useMutation({
    mutationKey: deleteKey,
    mutationFn: ({ captureId, uid }: NetworkCapture) => Captures.remove(name, captureId, ns, uid),
    onSuccess: (response) => {
      if (response?.fileCleanupUnconfirmed) onCleanupWarning();
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      void qc.invalidateQueries({ queryKey: resourceKey(target, "captures", name, ns) });
      setDeleteTarget(null);
    },
  });
  const fileMut = useMutation({
    mutationFn: ({ captureId, uid }: NetworkCapture) => Captures.download(name, captureId, ns, uid),
  });
  const download = (capture: NetworkCapture) => {
    fileMut.mutate(capture, { onSuccess: (blob) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `capture-${capture.captureId}.pcapng`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
    } });
  };

  return <>
    <section className="space-y-3">
      <h2 className="text-sm text-default-500 font-medium">{intl.formatMessage({ id: "web.components.capture_widget.captures", defaultMessage: "Captures", description: "Capture widget: section heading above the table of completed and failed captures for this server" })}</h2>
      {fileMut.error && <ErrorBanner err={fileMut.error} />}
        <Table.Root className="w-full">
          <Table.ScrollContainer>
            <Table.Content
              aria-label={intl.formatMessage({ id: "web.components.capture_widget.completed_and_failed_packet_captures", defaultMessage: "Completed and failed packet captures for this server", description: "Capture widget: accessible table name read by screen readers for the list of this server's completed and failed packet captures; not visible on screen" })}
              keyboardNavigationBehavior="arrow"
            >
              <TableHeader>
                <TableColumn isRowHeader>{intl.formatMessage({ id: "web.components.capture_widget.id", defaultMessage: "ID", description: "Capture widget: column heading for the capture ID in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.status", defaultMessage: "Status", description: "Capture widget: column heading for the state of each capture in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.size", defaultMessage: "Size", description: "Capture widget: column heading for the file size of each capture in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.packets", defaultMessage: "Packets", description: "Capture widget: column heading for the number of packets recorded by each capture in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.duration", defaultMessage: "Duration", description: "Capture widget: column heading for how long each capture ran in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.completed_at", defaultMessage: "Completed at", description: "Capture widget: column heading for when each capture finished in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.expires_in", defaultMessage: "Expires in", description: "Capture widget: column heading for the time left before each capture is auto-deleted; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.filter_2", defaultMessage: "Filter", description: "Capture widget: column heading for the packet filter used by each capture in the captures table; keep it short" })}</TableColumn>
                <TableColumn>{intl.formatMessage({ id: "web.components.capture_widget.actions", defaultMessage: "Actions", description: "Capture widget: column heading for the per-capture row actions in the captures table; keep it short" })}</TableColumn>
              </TableHeader>
              <TableBody>
                {completed.flatMap((c) => {
                  const expiry = c.expiresAt ? expiryLabel(c.expiresAt, intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })) : null;
                  const key = c.uid || c.captureId;
                  const downloadable = c.phase === "Completed";
                  return [
                    <TableRow key={key}>
                      <TableCell className="font-mono text-sm">{c.captureId}</TableCell>
                      <TableCell>
                        <Chip
                          color={phaseColorMap[c.phase] ?? "default"}
                          dot
                        >
                          {phaseLabel(intl, c.phase)}
                        </Chip>
                      </TableCell>
                      <TableCell className="font-mono text-sm">{formatBytes(c.bytesWritten)}</TableCell>
                      <TableCell className="font-mono text-sm">{fmt.number(c.packetsWritten)}</TableCell>
                      <TableCell className="font-mono text-sm text-default-500">
                        {durationBetween(c.startedAt, c.completedAt, intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" }))}
                      </TableCell>
                      <TableCell className="font-mono text-sm text-default-500">
                        {formatRelative(c.completedAt || undefined, intl)}
                      </TableCell>
                      <TableCell>
                        {expiry && (
                          <Chip color={expiry.color} size="sm">
                            {expiry.text}
                          </Chip>
                        )}
                      </TableCell>
                      <TableCell className="font-mono text-sm text-default-500">{captureFilter(c.filter, intl) || intl.formatMessage({ id: "web.components.capture_widget.default_filter", defaultMessage: "default", description: "Capture widget and table: shown when a capture has no packet filter, lowercase" })}</TableCell>
                      <TableCell>
                        <div className="flex justify-end gap-1">
                          <Button
                            isIconOnly
                            size="sm"
                            variant="ghost"
                            aria-label={intl.formatMessage({ id: "web.components.capture_widget.download_capture_aria", defaultMessage: "Download capture {id}", description: "Capture table: aria-label of the download button; {id} is the capture id" }, { id: c.captureId })}
                            isDisabled={!c.uid || c.controls?.download !== true || !canDownload || !downloadable || fileMut.isPending}
                            onPress={() => download(c)}
                          >
                            <Download className="h-4 w-4" />
                          </Button>
                          <Button
                            isIconOnly
                            size="sm"
                            variant="ghost"
                            aria-label={intl.formatMessage({ id: "web.components.capture_widget.view_capture_aria", defaultMessage: "View capture {id}", description: "Capture table: aria-label of the view button; {id} is the capture id" }, { id: c.captureId })}
                            onPress={() => setExpandedId(expandedId === key ? null : key)}
                            aria-expanded={expandedId === key}
                          >
                            <Eye className="h-4 w-4" />
                          </Button>
                          <Button
                            isIconOnly
                            size="sm"
                            variant="ghost"
                            aria-label={intl.formatMessage({ id: "web.components.capture_widget.delete_capture_aria", defaultMessage: "Delete capture {id}", description: "Capture table: aria-label of the delete button; {id} is the capture id" }, { id: c.captureId })}
                            className="text-danger"
                            isDisabled={!c.uid || c.controls?.delete !== true || deleting}
                            onPress={() => { deleteMut.reset(); setDeleteTarget(c); }}
                          >
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>,
                    expandedId === key && (
                      <TableRow key={`${key}-detail`}>
                        <TableCell colSpan={9} className="bg-default-50 px-4 py-3 text-xs text-default-500">
                          <dl className="grid grid-cols-2 gap-x-6 gap-y-1 sm:grid-cols-4">
                            <dt className="font-medium">{intl.formatMessage({ id: "web.components.capture_widget.created", defaultMessage: "Created", description: "Capture widget: label in the expanded details of a capture row, followed by when the capture was created" })}</dt>
                            <dd>{formatRelative(c.createdAt, intl)}</dd>
                            <dt className="font-medium">{intl.formatMessage({ id: "web.components.capture_widget.started", defaultMessage: "Started", description: "Capture widget: label in the expanded details of a capture row, followed by when recording started or a dash if it has not started" })}</dt>
                            <dd>{c.startedAt ? formatRelative(c.startedAt, intl) : intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}</dd>
                            <dt className="font-medium">{intl.formatMessage({ id: "web.components.capture_widget.server", defaultMessage: "Server", description: "Capture widget: label in the expanded details of a capture row, followed by the name of the server the capture belongs to" })}</dt>
                            <dd className="font-mono">{c.serverName}</dd>
                          </dl>
                        </TableCell>
                      </TableRow>
                    ),
                  ];
                })}
              </TableBody>
            </Table.Content>
          </Table.ScrollContainer>
        </Table.Root>
      <p className="pt-2 text-xs text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.showing_length_of", defaultMessage: "Showing {length} of {total} {total, plural, one {capture} other {captures}}", description: "Capture widget: count line under the capture table; {length} is the rows shown, {total} is the total capture count" }, { length: completed.length, total })}
      </p>
    </section>
    <AlertDialogBackdrop
      isOpen={deleteTarget !== null}
      onOpenChange={open => { if (!open && !deleteMut.isPending) setDeleteTarget(null); }}
    >
      <AlertDialogContainer>
        <AlertDialogDialog className="max-w-md">
          <AlertDialogHeader className="flex flex-col gap-1">
            <AlertDialogHeading>{intl.formatMessage({ id: "web.components.capture_widget.delete_capture", defaultMessage: "Delete capture?", description: "Capture widget: title of the confirmation dialog that asks whether the selected capture should be deleted" })}</AlertDialogHeading>
          </AlertDialogHeader>
          <AlertDialogBody className="flex flex-col gap-3">
            <p className="text-sm">{intl.formatMessage({ id: "web.components.capture_widget.delete_warning", defaultMessage: "This permanently deletes capture <b>{captureId}</b> and requests deletion of its recorded packets. This cannot be undone.", description: "Capture widget: warning in the delete confirmation dialog that the metadata is removed and deletion of its recorded packets is requested; {captureId} is the capture ID, shown in monospace inside the <b> tag, which must be kept around it" }, { captureId: deleteTarget?.captureId, b: (chunks) => <span className="font-mono">{chunks}</span> })}</p>
            {deleteMut.error && <ErrorBanner err={deleteMut.error} />}
          </AlertDialogBody>
          <AlertDialogFooter>
            <Button
              variant="ghost"
              isDisabled={deleteMut.isPending}
              onPress={() => setDeleteTarget(null)}
            >{intl.formatMessage({ id: "web.components.capture_widget.cancel", defaultMessage: "Cancel", description: "Capture widget: button that closes the delete confirmation or the Start Capture dialog without making changes; keep it short" })}</Button>
            <Button
              variant="danger"
              isDisabled={!reviewed || deleting}
              onPress={() => reviewed && !deleting && deleteMut.mutate(reviewed)}
            >
              {deleteMut.isPending ? intl.formatMessage({ id: "web.components.capture_widget.working", defaultMessage: "Working…", description: "Capture widget: delete confirmation button label while the request is pending" }) : intl.formatMessage({ id: "web.components.capture_widget.delete_capture_button", defaultMessage: "Delete capture", description: "Capture widget: delete button label in the delete confirmation" })}
            </Button>
          </AlertDialogFooter>
        </AlertDialogDialog>
      </AlertDialogContainer>
    </AlertDialogBackdrop>
  </>;
}
