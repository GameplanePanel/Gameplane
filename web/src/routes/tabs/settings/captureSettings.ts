import type { GameServer } from "@/types";
import type { ResourceClient } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useResourceAccess, type ResourceTarget } from "@/lib/resourceTarget";
import { captureAvailability, useServerCapabilities } from "@/lib/useServerCapabilities";
import { SettingsConflictError } from "@/lib/settingsMerge";

export const MAX_RETENTION = 604800;
export const MIN_RETENTION = 60;

export interface CaptureControls {
  canToggle: boolean;
  canRetention: boolean;
  defaultRetention: number;
  maxRetention: number;
  message: string | null;
}

export function useCaptureSettings(
  target: ResourceTarget, selected: boolean, baseline: GameServer | null, draft: GameServer | null,
) {
  const intl = useOptionalIntl();
  const capture = useResourceAccess()?.capture;
  const before = baseline?.spec.capture;
  const next = draft?.spec.capture;
  const toggle = !!before?.enabled !== !!next?.enabled;
  const retention = before?.retentionSeconds !== next?.retentionSeconds;
  const read = capture?.read === true && !!target.uid && !!target.namespace &&
    baseline?.metadata.uid === target.uid;
  const query = useServerCapabilities(target, read && (selected || toggle || retention));
  const site = query.isSuccess && query.data.state === "ready" ? query.data : undefined;
  const known = read && capture.enabled === !!before?.enabled;
  // A site can disable new collection while an active capture still needs to stop.
  const allowed = known && (before?.enabled ? capture.disable === true : capture.enable === true && site?.enabled === true);
  const canRetention = known && !!site && capture.editRetention === true;
  const maxRetention = Math.min(MAX_RETENTION, site?.maxRetentionSeconds ?? MAX_RETENTION);
  const seconds = next?.retentionSeconds;
  const valid = (!toggle || allowed) && (!retention || canRetention && (seconds === undefined ||
    Number.isSafeInteger(seconds) && seconds >= MIN_RETENTION && seconds <= maxRetention));
  return {
    valid, checking: query.isLoading,
    controls: {
      canToggle: allowed || toggle, canRetention, maxRetention,
      defaultRetention: site?.defaultRetentionSeconds ?? 86400,
      message: read ? captureAvailability(intl, query) : null,
    },
    history: read && (capture.enabled !== true || !query.isPending && !site?.enabled),
  };
}

// Preserve the exact last opt-in (including its absence) for the generic
// update. Sending an empty capture object explicitly clears retention.
export function splitCaptureChange(baseline: GameServer, next: GameServer) {
  const before = baseline.spec.capture;
  const desired = !!next.spec.capture?.enabled;
  const general = structuredClone(next);
  if (general.spec.capture) {
    if (before?.enabled === undefined) delete general.spec.capture.enabled;
    else general.spec.capture.enabled = before.enabled;
    if (!before && general.spec.capture.retentionSeconds === undefined) delete general.spec.capture;
  }
  return { general, toggle: !!before?.enabled === desired ? undefined : desired };
}

export function withCapture(server: GameServer, enabled: boolean): GameServer {
  return { ...server, spec:{...server.spec, capture:{...server.spec.capture, enabled}} };
}

export class PartialCaptureSave extends Error {
  constructor(readonly saved: GameServer, readonly desired: boolean, readonly reason: unknown) {
    super("Capture action failed after settings were saved");
  }
}

export async function applyCapture(
  client: ResourceClient, target: ResourceTarget, saved: GameServer, desired: boolean,
) {
  if (!target.uid || !target.namespace || saved.metadata.uid !== target.uid ||
    saved.metadata.name !== target.name || saved.metadata.namespace !== target.namespace) throw new SettingsConflictError();
  if (!!saved.spec.capture?.enabled === desired) return saved;
  const action = desired ? client.Captures.enable : client.Captures.disable;
  const result = await action(target.name, target.namespace);
  // Readiness describes the observed sidecar and can lag the opt-in.
  if (result?.name !== target.name || typeof result.status?.capture?.ready !== "boolean") throw new SettingsConflictError();
  return withCapture(saved, desired);
}
