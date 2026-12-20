import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { CircleCheckBig, CircleX } from "lucide-react";
import {
  Button,
  Input,
  Label,
  Select,
  ListBox,
  Modal,
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  Description,
} from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";
import type { CaptureCapabilities } from "@/lib/useServerCapabilities";
import { APIError, type CaptureStartBody } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { formatBytes } from "@/lib/utils";
import type { NetworkCapture } from "@/types";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { formatDuration } from "./captureFormat";

// Isolated so the (frequent, per-keystroke) form state doesn't re-render
// the whole widget, and so the invalid-filter error state — this file's
// other design-mandated constraint alongside the dual progress bars — is
// scoped to just the field that produced it.
export function StartCaptureModal({
  open,
  available,
  limits,
  retentionSeconds,
  onClose,
  onStart,
  onStarted,
}: {
  open: boolean;
  available: boolean;
  limits: CaptureCapabilities;
  retentionSeconds: number;
  onClose: () => void;
  onStart: (body: CaptureStartBody) => Promise<NetworkCapture>;
  onStarted: () => void;
}) {
  const intl = useOptionalIntl();
  const [filter, setFilter] = useState("");
  const [durationValue, setDurationValue] = useState(limits.defaultMaxDurationSeconds);
  const [durationUnit, setDurationUnit] = useState<"seconds" | "minutes">("seconds");
  const [sizeValue, setSizeValue] = useState(limits.defaultMaxSizeBytes / (1024 * 1024));
  const [sizeUnit, setSizeUnit] = useState<"MB" | "GB">("MB");
  const [retentionValue, setRetentionValue] = useState(retentionSeconds / 3600);
  const [retentionUnit, setRetentionUnit] = useState<"hours" | "days">("hours");
  const durationSeconds = durationUnit === "minutes" ? durationValue * 60 : durationValue;
  const sizeMultiplier = sizeUnit === "GB" ? 1024 * 1024 * 1024 : 1024 * 1024;
  const sizeBytes = Math.round(sizeValue * sizeMultiplier);
  const retentionMultiplier = retentionUnit === "days" ? 86400 : 3600;
  const retentionTTL = Math.round(retentionValue * retentionMultiplier);
  const validLimits = Number.isSafeInteger(durationSeconds) && durationSeconds >= 1 && durationSeconds <= 3600 &&
    Number.isSafeInteger(sizeBytes) && sizeBytes >= 1 && sizeBytes <= limits.defaultMaxSizeBytes &&
    Number.isSafeInteger(retentionTTL) && retentionTTL >= 60 && retentionTTL <= limits.maxRetentionSeconds;

  const start = useMutation({
    mutationFn: () =>
      onStart({
        filter: filter.trim() || undefined,
        maxDurationSeconds: durationSeconds,
        maxSizeBytes: sizeBytes,
        ttlSecondsAfterFinished: retentionTTL,
      }),
    onSuccess: onStarted,
  });

  // The design's invalid-filter state (red border, red X, inline error,
  // greyed Start button) is driven by the API's filter-validation error
  // (FR-003) rather than client-side BPF parsing — pcap-filter syntax isn't
  // re-implemented in the browser. Any edit to the filter clears the stale
  // error so the field doesn't keep flagging text the user has since fixed.
  const filterError =
    start.error instanceof APIError && /filter/i.test(start.error.body) ? start.error.body : null;

  function handleFilterChange(v: string) {
    setFilter(v);
    if (start.isError) start.reset();
  }

  return (
    <Modal isOpen={open} onOpenChange={onClose}>
      <ModalBackdrop>
        <ModalContainer>
          <ModalDialog>
            <ModalHeader className="flex flex-col gap-1">
              <ModalHeading>{intl.formatMessage({ id: "web.components.capture_widget.start_capture", defaultMessage: "Start Capture", description: "Capture widget: label of the button that starts a capture" })}</ModalHeading>
            </ModalHeader>
            <ModalBody>
              <p className="text-sm text-default-500">{intl.formatMessage({ id: "web.components.capture_widget.records_raw_network_traffic_on_this", defaultMessage: "Records raw network traffic on this server’s advertised ports (or a custom filter) for later download.", description: "Capture widget: sentence under the Start Capture dialog heading saying the capture records raw network traffic on the server's ports or a custom filter for later download" })}</p>
              <form
                className="space-y-4"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (available && validLimits && !start.isPending && !filterError) start.mutate();
                }}
              >
                <div className="space-y-2">
                  <Label htmlFor="packet-filter">{intl.formatMessage({ id: "web.components.capture_widget.packet_filter", defaultMessage: "Packet Filter", description: "Capture widget: label for the optional packet filter text field in the Start Capture dialog" })}</Label>
                  <div className="relative">
                    <Input
                      id="packet-filter"
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.packet_filter", defaultMessage: "Packet Filter", description: "Capture widget: label for the optional packet filter text field in the Start Capture dialog" })}
                      value={filter}
                      onChange={(e) => handleFilterChange(e.target.value)}
                      placeholder={intl.formatMessage({ id: "web.components.capture_widget.tcp_port_25565", defaultMessage: "tcp port 25565", description: "Capture widget: example text shown inside the empty packet filter field in the Start Capture dialog; it is a sample filter, not a default value" })}
                      spellCheck={false}
                      aria-invalid={!!filterError}
                    />
                    {filter && (
                      <div className="absolute right-3 top-1/2 -translate-y-1/2">
                        {filterError ? (
                          <CircleX className="h-[18px] w-[18px] shrink-0 text-danger" aria-hidden="true" />
                        ) : (
                          <CircleCheckBig className="h-[18px] w-[18px] shrink-0 text-success" aria-hidden="true" />
                        )}
                      </div>
                    )}
                  </div>
                  <Description>{intl.formatMessage({ id: "web.components.capture_widget.optional_use_pcap_filter_syntax_e_g_tcp", defaultMessage: "Optional. Use pcap-filter syntax (e.g. \"tcp port 8080\", \"host 192.168.1.5\"). Leave blank to capture only on this server’s game ports.", description: "Capture widget: hint under the packet filter field saying the filter is optional, uses pcap-filter syntax with example expressions, and that blank captures only the server's game ports" })}</Description>
                  {filterError && (
                    <p role="alert" className="text-xs text-danger">
                      {filterError}
                    </p>
                  )}
                </div>
                <div className="space-y-2">
                  <Label htmlFor="duration-value">{intl.formatMessage({ id: "web.components.capture_widget.max_duration_2", defaultMessage: "Max Duration *", description: "Capture widget: label of the run-time field in the Start Capture dialog; the asterisk marks the field as required" })}</Label>
                  <div className="flex items-center gap-2">
                    <Input
                      id="duration-value"
                      type="number"
                      min={1}
                      max={durationUnit === "minutes" ? 60 : 3600}
                      value={String(durationValue)}
                      onChange={(e) => setDurationValue(Number(e.target.value))}
                      className="w-[140px]"
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.max_duration_value", defaultMessage: "Max duration value", description: "Capture widget: screen-reader label for the number box that sets how long the capture runs; not visible on screen" })}
                      required
                    />
                    <Select
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.max_duration_unit", defaultMessage: "Max duration unit", description: "Capture widget: screen-reader label for the unit dropdown (seconds or minutes) next to the run-time number; not visible on screen" })}
                      value={durationUnit}
                      onChange={(v) => setDurationUnit(String(v) as "seconds" | "minutes")}
                      className="w-[140px]"
                    >
                      <Select.Trigger className="rounded border border-default-200 bg-default-50 px-3 py-2 text-sm">
                        <Select.Value />
                        <Select.Indicator className="ml-auto h-4 w-4" />
                      </Select.Trigger>
                      <Select.Popover className="rounded border border-default-200">
                        <ListBox>
                          <TextOption key="seconds" id="seconds">{intl.formatMessage({ id: "web.components.capture_widget.seconds", defaultMessage: "seconds", description: "Capture widget: option in the run-time unit dropdown meaning seconds; keep it short" })}</TextOption>
                          <TextOption key="minutes" id="minutes">{intl.formatMessage({ id: "web.components.capture_widget.minutes", defaultMessage: "minutes", description: "Capture widget: option in the run-time unit dropdown meaning minutes; keep it short" })}</TextOption>
                        </ListBox>
                      </Select.Popover>
                    </Select>
                  </div>
                  <Description>{intl.formatMessage({ id: "web.components.capture_widget.how_long_the_capture_runs_before_auto", defaultMessage: "How long the capture runs before auto-stopping. Range 1–3600 seconds.", description: "Capture widget: hint under the run-time field saying how long the capture runs before it stops automatically; the allowed range is 1 to 3600 seconds" })}</Description>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="size-value">{intl.formatMessage({ id: "web.components.capture_widget.max_size_2", defaultMessage: "Max Size *", description: "Capture widget: label of the maximum file size field in the Start Capture dialog; the asterisk marks the field as required" })}</Label>
                  <div className="flex items-center gap-2">
                    <Input
                      id="size-value"
                      type="number"
                      min={1 / sizeMultiplier}
                      max={limits.defaultMaxSizeBytes / sizeMultiplier}
                      step="any"
                      value={String(sizeValue)}
                      onChange={(e) => setSizeValue(Number(e.target.value))}
                      className="w-[140px]"
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.max_size_value", defaultMessage: "Max size value", description: "Capture widget: screen-reader label for the number box that sets the maximum capture file size; not visible on screen" })}
                      required
                    />
                    <Select
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.max_size_unit", defaultMessage: "Max size unit", description: "Capture widget: screen-reader label for the size unit dropdown (MB or GB) next to the maximum size number; not visible on screen" })}
                      value={sizeUnit}
                      onChange={(v) => setSizeUnit(String(v) as "MB" | "GB")}
                      className="w-[140px]"
                    >
                      <Select.Trigger className="rounded border border-default-200 bg-default-50 px-3 py-2 text-sm">
                        <Select.Value />
                        <Select.Indicator className="ml-auto h-4 w-4" />
                      </Select.Trigger>
                      <Select.Popover className="rounded border border-default-200">
                        <ListBox>
                          <TextOption key="MB" id="MB">{intl.formatMessage({ id: "web.components.capture_widget.mb", defaultMessage: "MB", description: "Capture widget: option in the size unit dropdown meaning megabytes; keep it short" })}</TextOption>
                          <TextOption key="GB" id="GB">{intl.formatMessage({ id: "web.components.capture_widget.gb", defaultMessage: "GB", description: "Capture widget: option in the size unit dropdown meaning gigabytes; keep it short" })}</TextOption>
                        </ListBox>
                      </Select.Popover>
                    </Select>
                  </div>
                  <Description>{intl.formatMessage({ id: "web.components.capture_widget.maximum_file_size", defaultMessage: "Maximum file size:", description: "Capture widget: first part of the hint under the maximum size field, followed by the server's size limit formatted with a unit" })} {formatBytes(limits.defaultMaxSizeBytes)}{intl.formatMessage({ id: "web.components.capture_widget.capture_stops_when_reached", defaultMessage: ". Capture stops when reached.", description: "Capture widget: second part of the maximum size hint, after the size limit; says the capture stops once that size is reached" })}</Description>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="retention-value">{intl.formatMessage({ id: "web.components.capture_widget.retention", defaultMessage: "Retention", description: "Capture widget: label of the retention field in the Start Capture dialog, which sets how long the capture is kept before auto-delete" })}</Label>
                  <div className="flex items-center gap-2">
                    <Input
                      id="retention-value"
                      type="number"
                      min={60 / retentionMultiplier}
                      max={limits.maxRetentionSeconds / retentionMultiplier}
                      step="any"
                      value={String(retentionValue)}
                      onChange={(e) => setRetentionValue(Number(e.target.value))}
                      className="w-[140px]"
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.retention_value", defaultMessage: "Retention value", description: "Capture widget: screen-reader label for the number box that sets how long the capture is kept; not visible on screen" })}
                    />
                    <Select
                      aria-label={intl.formatMessage({ id: "web.components.capture_widget.retention_unit", defaultMessage: "Retention unit", description: "Capture widget: screen-reader label for the retention unit dropdown (hours or days) next to the retention number; not visible on screen" })}
                      value={retentionUnit}
                      onChange={(v) => setRetentionUnit(String(v) as "hours" | "days")}
                      className="w-[140px]"
                    >
                      <Select.Trigger className="rounded border border-default-200 bg-default-50 px-3 py-2 text-sm">
                        <Select.Value />
                        <Select.Indicator className="ml-auto h-4 w-4" />
                      </Select.Trigger>
                      <Select.Popover className="rounded border border-default-200">
                        <ListBox>
                          <TextOption key="hours" id="hours">{intl.formatMessage({ id: "web.components.capture_widget.hours", defaultMessage: "hours", description: "Capture widget: retention unit dropdown option meaning hours; keep it short" })}</TextOption>
                          <TextOption key="days" id="days">{intl.formatMessage({ id: "web.components.capture_widget.days", defaultMessage: "days", description: "Capture widget: retention unit dropdown option meaning days; keep it short" })}</TextOption>
                        </ListBox>
                      </Select.Popover>
                    </Select>
                  </div>
                  <Description>{intl.formatMessage({ id: "web.components.capture_widget.how_long_the_capture_is_retained_before", defaultMessage: "How long the capture is retained before auto-delete. Maximum: {duration}.", description: "Capture widget: retention help text; {duration} is the maximum retention" }, { duration: formatDuration(limits.maxRetentionSeconds) })}
                  </Description>
                </div>
                {start.error && !filterError && <ErrorBanner err={start.error} />}
              </form>
            </ModalBody>
            <ModalFooter>
              <Button variant="ghost" onPress={onClose} isDisabled={start.isPending}>{intl.formatMessage({ id: "web.components.capture_widget.cancel", defaultMessage: "Cancel", description: "Capture widget: button that closes the delete confirmation or the Start Capture dialog without making changes; keep it short" })}</Button>
              <Button
                variant="primary"
                isPending={start.isPending}
                isDisabled={!available || start.isPending || !!filterError || !validLimits}
                onPress={() => start.mutate()}
              >
                {start.isPending ? intl.formatMessage({ id: "web.components.capture_widget.starting", defaultMessage: "Starting…", description: "Capture widget: start button label while the request is pending" }) : intl.formatMessage({ id: "web.components.capture_widget.start_capture", defaultMessage: "Start Capture", description: "Capture widget: label of the button that starts a capture" })}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
