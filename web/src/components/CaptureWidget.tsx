import { useResourceClient, useResourceTarget, resourceKey, useResourceAccess } from "@/lib/resourceTarget";
import { captureAvailability, useServerCapabilities, type CaptureCapabilities } from "@/lib/useServerCapabilities";
// Network-capture surface for a GameServer's "Capture" tab. Mirrors the
// Backups tab's structure (own TanStack Query calls, own mutations, plain
// <table> for the list) per CLAUDE.md's "Add a new dashboard page" recipe.
// Design source: assets/design-export/json/{f0s9zG,Bbnga,dBILX,xvlB6,m5kOm4,
// O08uaD,b4eaUf}.json — read directly (never design.pen; see CLAUDE.md
// rule 2). Endpoints and error-body shape follow
// specs/done_003-network-capture-sidecar/contracts/rest-api.md (plain-text
// httperr bodies, `:verb` route suffixes, capture id as a query param).
import { useState } from "react";
import { useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CirclePlay,
  Inbox,
  Loader2,
  Lock,
  PowerOff,
} from "lucide-react";
import {
  Button,
  Card,
  CardContent,
} from "@heroui/react";
import { CaptureHistory } from "./CaptureHistory";
import { StartCaptureModal } from "./StartCaptureModal";
import { captureFilter, formatDuration } from "./captureFormat";
import { captureListRefetchMs, isCaptureActive } from "@/lib/capturePolling";
import { useMe } from "@/lib/auth";
import { IdentityUnavailable } from "@/components/RequireRole";
import { CaptureWarningBanner } from "@/components/ui/CaptureWarningBanner";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { Chip } from "@/components/ui/PhaseChip";
import { formatBytes } from "@/lib/utils";
import { useFormat } from "@/lib/i18n/format";
import type { GameServer, NetworkCapture } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";

const DEFAULT_RETENTION_SECONDS = 86400; // 24h — FR-007's engineering default, not a legal mandate.
// Display-only defaults while access is disabled or capabilities are unresolved.
// A ready response must contain validated site limits before actions are enabled.
const CAPTURE_DISPLAY_DEFAULTS: CaptureCapabilities = {
  enabled: false, files: false, state: "unavailable",
  defaultRetentionSeconds: DEFAULT_RETENTION_SECONDS, maxRetentionSeconds: 604800,
  defaultMaxDurationSeconds: 300, defaultMaxSizeBytes: 5 * 1024 * 1024 * 1024,
};

function elapsedSeconds(startedAt: string): number {
  const t = new Date(startedAt).getTime();
  if (Number.isNaN(t)) return 0;
  return Math.max(0, Math.floor((Date.now() - t) / 1000));
}

interface Props {
  name: string;
  ns?: string;
  gs?: GameServer;
  historyOnly?: boolean;
}

export function CaptureWidget({ name, ns, gs, historyOnly = false }: Props) {
  const intl = useOptionalIntl();
  const fmt = useFormat();
  const { data: me, isLoading: meLoading, error: meError, refetch: refetchMe } = useMe();
  const access = useResourceAccess();
  const controls = access?.capture;
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const canRead = !!me && !meError && controls?.read === true && !!resourceTarget.uid && !!resourceTarget.namespace;
  const capabilities = useServerCapabilities(resourceTarget, canRead);
  const capabilityReady = capabilities.isSuccess && capabilities.data.state === "ready";
  const enabled = controls?.enabled === true;
  const featureReady = capabilityReady && capabilities.data.enabled;
  const canDownload = canRead && capabilityReady && capabilities.data.files;
  const capabilityMessage = canRead ? captureAvailability(intl, capabilities) : null;
  const { Captures } = resourceClient;
  const qc = useQueryClient();

  const captureLimits = capabilities.data?.state === "ready" ? capabilities.data : CAPTURE_DISPLAY_DEFAULTS;
  const retentionSeconds = gs?.spec.capture?.retentionSeconds ?? captureLimits.defaultRetentionSeconds;
  const retentionHours = retentionSeconds / 3600;

  const [bannerDismissed, setBannerDismissed] = useState(false);
  const [cleanupWarning, setCleanupWarning] = useState(false);
  const [showStartModal, setShowStartModal] = useState(false);
  // The capture the user last asked to stop. A stop only requests it: the
  // operator completes the capture once its sidecar has stopped (F-259), so
  // the list is polled faster until that capture leaves Pending/Running —
  // see captureListRefetchMs.
  const [stopping, setStopping] = useState<Pick<NetworkCapture, "captureId" | "uid"> | null>(null);

  // All hooks above this point must run unconditionally on every render —
  // useMe() resolves from `undefined` to a real user after mount, which
  // would otherwise flip this early return between renders and violate the
  // Rules of Hooks (mount-time "fewer hooks than previous render" crash) for
  // every legitimately-authorized user. Only the JSX below this point may
  // branch on the access result. Mirrors NetworkCaptureSection's shape (calls every
  // hook first, gates only the returned JSX).
  const list = useQuery({
    queryKey: resourceKey(resourceTarget, "captures", name, ns),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Captures.list(name, ns),
    enabled: canRead,
    retry: false,
    refetchInterval: (query) => captureListRefetchMs(query.state.data, stopping?.captureId ?? null, stopping?.uid),
  });

  const captures = canRead && list.isSuccess ? list.data : undefined;
  const activeCapture = (captures?.captures ?? []).find(isCaptureActive);
  const details = useQuery({
    queryKey: resourceKey(resourceTarget, "capture", name, activeCapture?.captureId, ns, activeCapture?.uid),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Captures.get(name, activeCapture!.captureId, ns, activeCapture!.uid),
    enabled: !!activeCapture?.uid && canRead && enabled && !historyOnly,
  });

  const activeCaptureDetails = details.isSuccess && activeCapture?.uid &&
    details.data?.uid === activeCapture.uid && details.data.captureId === activeCapture.captureId
    ? details.data : undefined;
  const enableMut = useMutation({
    mutationFn: () => Captures.enable(name, ns),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "access") });
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server", name, ns) });
    },
  });
  const disableMut = useMutation({
    mutationFn: () => Captures.disable(name, ns),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "access") });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server", name, ns) });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "captures", name, ns) });
    },
  });
  const stopMut = useMutation({
    mutationFn: ({ captureId, uid }: NetworkCapture) => Captures.stop(name, captureId, ns, uid),
    onSuccess: (_stopped, { captureId, uid }) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setStopping({ captureId, uid });
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "captures", name, ns) });
    },
  });
  const startKey = resourceKey(resourceTarget, "capture-start");
  const starting = useIsMutating({ mutationKey: startKey, exact: true }) > 0;
  const canStartCapture = canRead && enabled && controls?.start === true && featureReady &&
    !disableMut.isPending && !starting && !activeCapture && list.isSuccess;
  if (showStartModal && (!canRead || !enabled || !controls?.start || activeCapture || list.isError)) setShowStartModal(false);

  const items = captures?.captures ?? [];
  const completed = items.filter(c => !isCaptureActive(c));
  const warning = cleanupWarning && <p role="alert" className="text-sm text-warning">{intl.formatMessage({
    id: "web.components.capture_widget.cleanup_unconfirmed",
    defaultMessage: "Capture metadata deleted. The server could not confirm deletion of the capture file.",
    description: "Warning when the server deleted capture metadata without a successful sidecar cleanup acknowledgement",
  })}</p>;
  const history = completed.length > 0 && (
    <CaptureHistory target={resourceTarget} completed={completed} total={captures?.total ?? items.length}
      canDownload={canDownload} onCleanupWarning={() => setCleanupWarning(true)} />
  );
  // Reading old files does not imply access to the current capture backend.
  if (canRead && controls.enabled === undefined) {
    if (list.isError) return <ErrorBanner err={list.error} />;
    if (!captures) return null;
    return <>{warning}{history || (
      <p className="text-sm text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.no_captures_yet", defaultMessage: "No captures yet.", description: "Capture widget: empty-state text in the captures list shown when this server has no captures yet" })}</p>
    )}</>;
  }
  if (historyOnly) return captures && (!enabled || !featureReady) ? <>{warning}{history}</> : null;

  if (meLoading) {
    return (
      <div className="p-6">
        <Card>
          <CardContent className="flex flex-col items-center gap-3 p-10 text-center">
            <Loader2 className="h-7 w-7 animate-spin text-default-500" />
            <p className="text-sm text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.checking_access", defaultMessage: "Checking access…", description: "Capture widget: loading text shown in the capture panel while the user's packet capture access is being checked" })}</p>
          </CardContent>
        </Card>
      </div>
    );
  }

  // /users/me failed after its retries: the caller's permissions are
  // unknown, not absent, so show the retryable identity-unavailable state
  // (controls stay closed) rather than claiming access is denied.
  if (!me || meError) {
    return <IdentityUnavailable error={meError} onRetry={() => void refetchMe()} />;
  }

  if (!canRead) {
    return (
      <div className="p-6">
        <Card>
          <CardContent className="flex flex-col items-center gap-3 p-10 text-center">
            <div className="flex h-12 w-12 items-center justify-center rounded-full bg-default-100">
              <Lock className="h-7 w-7 text-default-500" />
            </div>
            <p className="text-sm font-medium">{intl.formatMessage({ id: "web.components.capture_widget.you_don_t_have_access_to_packet_capture", defaultMessage: "You don't have access to packet capture on this server.", description: "Capture widget: heading in the empty-state card shown when the user has no packet capture access on this server" })}</p>
            <p className="max-w-md text-xs text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.viewing_starting_and_downloading", defaultMessage: "Viewing, starting and downloading captures requires capture access for this server. Ask an administrator if you need it.", description: "Capture widget: hint under the no-access heading saying capture access is needed to view, start or download captures; users should ask an administrator" })}</p>
          </CardContent>
        </Card>
      </div>
    );
  }

  if (list.isError) return <ErrorBanner err={list.error} />;
  const enableButton = (
    <Button variant="primary" onPress={() => enableMut.mutate()}
      isDisabled={controls?.enable !== true || !featureReady || enableMut.isPending}>
      {enableMut.isPending ? intl.formatMessage({ id: "web.components.capture_widget.enabling", defaultMessage: "Enabling…", description: "Capture widget: enable button label while the request is pending" }) : intl.formatMessage({ id: "web.components.capture_widget.enable_capture", defaultMessage: "Enable Capture", description: "Capture widget: enable capture button label" })}
    </Button>
  );
  if (!enabled && !captures?.captures.length && controls.enabled === false) {
    return (
      <div className="p-6">
        {warning}
        <Card>
          <CardContent className="flex flex-col items-center gap-3 p-10 text-center">
            <div className="flex h-12 w-12 items-center justify-center rounded-full bg-default-100">
              <Inbox className="h-7 w-7 text-default-500" />
            </div>
            <p className="text-sm font-medium">{intl.formatMessage({ id: "web.components.capture_widget.capture_is_not_enabled_on_this_server", defaultMessage: "Capture is not enabled on this server.", description: "Capture widget: heading in the empty-state card shown when packet capture is turned off for this server" })}</p>
            <p className="max-w-md text-xs text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.network_packet_capture_is_an_optional", defaultMessage: "Network packet capture is an optional feature that records raw game protocol traffic. Enable it to capture packets from joining players for protocol analysis.", description: "Capture widget: explanation under the not-enabled heading of what packet capture does, recording raw game protocol traffic for protocol analysis once enabled" })}</p>
            {enableMut.error && <ErrorBanner err={enableMut.error} />}
            {capabilityMessage && <p role="status" className="text-sm text-muted">{capabilityMessage}</p>}
            {enableButton}
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="space-y-4 p-6">
      {warning}
      {capabilityMessage && <p role="status" className="text-sm text-muted">{capabilityMessage}</p>}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <Chip
            color={activeCapture ? "warning" : "success"}
            dot
          >
            {activeCapture ? intl.formatMessage({ id: "web.components.capture_widget.capturing", defaultMessage: "Capturing…", description: "Capture widget: status while a capture is running" }) : intl.formatMessage({ id: "web.components.capture_widget.ready", defaultMessage: "Ready", description: "Capture widget: status when no capture is running" })}
          </Chip>
          <span className="text-xs text-default-500">
            {activeCapture
              ? intl.formatMessage({ id: "web.components.capture_widget.capture_started_ago", defaultMessage: "Capture started {duration} ago", description: "Capture widget: how long ago the active capture started; {duration} is a formatted duration" }, { duration: formatDuration(elapsedSeconds(activeCapture.startedAt || activeCapture.createdAt)) })
              : intl.formatMessage({ id: "web.components.capture_widget.auto_delete_after", defaultMessage: "Captures will auto-delete after {hours, plural, one {# hour} other {# hours}}", description: "Capture widget: retention window before captures auto-delete; {hours} is the retention in hours" }, { hours: retentionHours })}
          </span>
        </div>
        {!enabled && controls?.enabled === false && enableButton}
        {enabled && !activeCapture && (
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onPress={() => disableMut.mutate()}
              isDisabled={controls?.disable !== true || starting || disableMut.isPending}
            ><PowerOff className="h-4 w-4" aria-hidden="true" />{intl.formatMessage({ id: "web.components.capture_widget.disable_capture", defaultMessage: "Disable Capture", description: "Capture widget: button that turns capture off for this server; keep it short" })}</Button>
            <Button
              variant="primary"
              size="sm"
              isDisabled={!canStartCapture} onPress={() => setShowStartModal(true)}
            ><CirclePlay className="h-4 w-4" aria-hidden="true" />{intl.formatMessage({ id: "web.components.capture_widget.start_capture", defaultMessage: "Start Capture", description: "Capture widget: label of the button that starts a capture" })}</Button>
          </div>
        )}
      </div>

      {enableMut.error && <ErrorBanner err={enableMut.error} />}
      {disableMut.error && <ErrorBanner err={disableMut.error} />}

      {!bannerDismissed && (
        <CaptureWarningBanner
          retentionHours={retentionHours}
          onDismiss={() => setBannerDismissed(true)}
        />
      )}

      {activeCapture ? (
        <Card>
          <CardContent className="space-y-4 p-4">
            <div className="flex items-start justify-between gap-3">
              <div className="space-y-1">
                <div className="font-mono text-sm">{activeCapture.captureId}</div>
                <div className="text-xs text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.filter", defaultMessage: "Filter:", description: "Capture widget: label before the packet filter text of the active capture card, or the word 'default' when no filter is set" })} {captureFilter(activeCapture.filter, intl) || intl.formatMessage({ id: "web.components.capture_widget.default_filter", defaultMessage: "default", description: "Capture widget and table: shown when a capture has no packet filter, lowercase" })}</div>
              </div>
              <Button
                size="sm"
                variant="outline"
                onPress={() => stopMut.mutate(activeCapture)}
                isDisabled={!activeCapture.uid || activeCapture.controls?.stop !== true || stopMut.isPending}
              >{intl.formatMessage({ id: "web.components.capture_widget.stop_capture", defaultMessage: "Stop Capture", description: "Capture widget: button that stops the running capture; keep it short" })}</Button>
            </div>
            {stopMut.error && <ErrorBanner err={stopMut.error} />}
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-2">
                <label className="text-xs font-medium">{intl.formatMessage({ id: "web.components.capture_widget.max_duration", defaultMessage: "Max duration", description: "Capture widget: label above the time-remaining value on the active capture card, showing the run-time limit" })}</label>
                <div className="space-y-1">
                  <div className="h-2 overflow-hidden rounded-full bg-default-200">
                    <div
                      className="h-full bg-warning transition-all"
                      style={{
                        width: `${
                          activeCaptureDetails?.maxDurationSeconds
                            ? (elapsedSeconds(activeCaptureDetails.startedAt || activeCaptureDetails.createdAt) / activeCaptureDetails.maxDurationSeconds) * 100
                            : 0
                        }%`,
                      }}
                    />
                  </div>
                  <p className="text-xs text-default-500">
                    {activeCaptureDetails?.maxDurationSeconds
                      ? intl.formatMessage({ id: "web.components.capture_widget.time_remaining", defaultMessage: "Time remaining: ~{duration}", description: "Capture widget: time left before the capture reaches its max duration; {duration} is a formatted duration" }, { duration: formatDuration(Math.max(0, activeCaptureDetails.maxDurationSeconds - elapsedSeconds(activeCaptureDetails.startedAt || activeCaptureDetails.createdAt))) })
                      : intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}
                  </p>
                </div>
              </div>
              <div className="space-y-2">
                <label className="text-xs font-medium">{intl.formatMessage({ id: "web.components.capture_widget.max_size", defaultMessage: "Max size", description: "Capture widget: label above the space-remaining value on the active capture card, showing the file size limit" })}</label>
                <div className="space-y-1">
                  <div className="h-2 overflow-hidden rounded-full bg-default-200">
                    <div
                      className="h-full bg-violet-500 transition-all"
                      style={{
                        width: `${activeCaptureDetails?.maxSizeBytes ? (activeCaptureDetails.bytesWritten / activeCaptureDetails.maxSizeBytes) * 100 : 0}%`,
                      }}
                    />
                  </div>
                  <p className="text-xs text-default-500">
                    {activeCaptureDetails?.maxSizeBytes
                      ? intl.formatMessage({ id: "web.components.capture_widget.space_remaining", defaultMessage: "Space remaining: ~{size}", description: "Capture widget: space left before a capture reaches its size cap; {size} is a formatted size" }, { size: formatBytes(Math.max(0, activeCaptureDetails.maxSizeBytes - activeCaptureDetails.bytesWritten)) })
                      : intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}
                  </p>
                </div>
              </div>
            </div>
            <div className="text-xs text-default-500">
              {fmt.number(activeCaptureDetails?.packetsWritten ?? activeCapture.packetsWritten)} {intl.formatMessage({ id: "web.components.capture_widget.packets_captured", defaultMessage: "packets captured", description: "Capture widget: unit word shown right after the packet count of the active capture; the number before it is the packets written so far" })}</div>
          </CardContent>
        </Card>
      ) : items.length === 0 && list.isSuccess ? (
        <Card>
          <CardContent className="flex flex-col items-center gap-2 p-10 text-center">
            <Inbox className="h-8 w-8 text-default-500" />
            <p className="text-sm text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.no_captures_yet", defaultMessage: "No captures yet.", description: "Capture widget: empty-state text in the captures list shown when this server has no captures yet" })}</p>
          </CardContent>
        </Card>
      ) : history}

      {showStartModal && <StartCaptureModal
        open={showStartModal}
        mutationKey={startKey}
        available={canStartCapture}
        limits={captureLimits}
        retentionSeconds={retentionSeconds}
        onClose={() => setShowStartModal(false)}
        onStart={(body) => Captures.start(name, body, ns)}
        onStarted={() => {
          setShowStartModal(false);
          void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "captures", name, ns) });
        }}
      />}

    </div>
  );
}
