import { Chip as HeroChip } from "@heroui/react";
import { defineMessages, type IntlShape } from "react-intl";
import type { ReactNode } from "react";
import { useOptionalIntl } from "@/lib/i18n/format";

// PhaseChip renders a phase/state badge using HeroUI Chip.
// Maps GameServer, Backup, and Restore phases to HeroUI semantic colors.
// Asleep is a derived display state overlaid on Suspended.

type PhaseColor = "default" | "success" | "warning" | "danger";

// Phase → HeroUI Chip color mapping
// Covers GameServer phases (Pending/Starting/Running/Stopping/Stopped/Suspended/Failed)
// and Backup/Restore phases (Pending/Running/Succeeded/Failed/Suspending/Resuming)
const phaseColorMap: Record<string, PhaseColor> = {
  // Running states
  Running: "success",
  Succeeded: "success",
  // In-transition states
  Starting: "warning",
  Stopping: "warning",
  Suspending: "warning",
  Resuming: "warning",
  // Restore upload: the archive is being received (in progress) or the user
  // has to confirm it (needs attention)
  Receiving: "success",
  AwaitingConfirmation: "warning",
  // Stopped/idle states
  Pending: "default",
  Stopped: "default",
  Suspended: "default",
  // Error state
  Failed: "danger",
};

// Generic Chip wrapper for badge use cases. dot renders the status-pill look
// (soft tint, leading dot, row text size) used by PhaseChip.
export function Chip({ color = "default", size = "sm", dot = false, children, className }: {
  color?: PhaseColor;
  size?: "sm" | "md" | "lg";
  dot?: boolean;
  children: ReactNode;
  className?: string;
}) {
  return (
    <HeroChip
      color={color}
      variant={dot ? "soft" : undefined}
      size={size}
      data-color={color}
      data-size={size}
      className={dot ? ["phase-chip", className].filter(Boolean).join(" ") : className}
    >
      {dot ? (
        <>
          <span aria-hidden="true" className="phase-chip__dot" />
          <span>{children}</span>
        </>
      ) : children}
    </HeroChip>
  );
}

// Display labels for phase values. The phase value itself (used for color and
// data-phase) is never translated; only the text shown to the user is.
// Unknown phase values fall back to the raw value.
const phaseMessages = defineMessages({
  Pending: { id: "web.components.ui.phase_chip.pending", defaultMessage: "Pending", description: "Phase badge: label for a resource that is waiting to start" },
  Starting: { id: "web.components.ui.phase_chip.starting", defaultMessage: "Starting", description: "Phase badge: label for a server that is starting" },
  Running: { id: "web.components.ui.phase_chip.running", defaultMessage: "Running", description: "Phase badge: label for a server that is running" },
  Stopping: { id: "web.components.ui.phase_chip.stopping", defaultMessage: "Stopping", description: "Phase badge: label for a server that is stopping" },
  Stopped: { id: "web.components.ui.phase_chip.stopped", defaultMessage: "Stopped", description: "Phase badge: label for a server that is stopped" },
  Suspending: { id: "web.components.ui.phase_chip.suspending", defaultMessage: "Suspending", description: "Phase badge: label for a server that is being suspended" },
  Suspended: { id: "web.components.ui.phase_chip.suspended", defaultMessage: "Suspended", description: "Phase badge: label for a server that is suspended" },
  Resuming: { id: "web.components.ui.phase_chip.resuming", defaultMessage: "Resuming", description: "Phase badge: label for a suspended server that is resuming" },
  Receiving: { id: "web.components.ui.phase_chip.receiving", defaultMessage: "Receiving", description: "Phase badge: label for a restore that is receiving an uploaded archive" },
  AwaitingConfirmation: { id: "web.components.ui.phase_chip.awaiting_confirmation", defaultMessage: "Awaiting confirmation", description: "Phase badge: label for an uploaded restore that was checked and waits for the user to confirm it" },
  Failed: { id: "web.components.ui.phase_chip.failed", defaultMessage: "Failed", description: "Phase badge: label for a resource whose last operation failed" },
  Succeeded: { id: "web.components.ui.phase_chip.succeeded", defaultMessage: "Succeeded", description: "Phase badge: label for a backup or restore that finished successfully" },
  Asleep: { id: "web.components.ui.phase_chip.asleep", defaultMessage: "Asleep", description: "Phase badge: label for a suspended server that is asleep (derived display state)" },
  AwaitingSnapshot: { id: "web.components.ui.phase_chip.awaiting_snapshot", defaultMessage: "Awaiting snapshot ID", description: "Phase badge: label for a backup whose copy finished but whose snapshot ID is not recorded yet, so it cannot be restored yet (derived display state)" },
});

function phaseLabel(intl: IntlShape, value: string): string {
  return Object.prototype.hasOwnProperty.call(phaseMessages, value)
    ? intl.formatMessage(phaseMessages[value as keyof typeof phaseMessages])
    : value;
}

// PhaseChip renders a server/backup/restore phase badge.
// awaitingSnapshot overlays a Succeeded backup that has no snapshot ID yet
// (see backupAwaitingSnapshot): it is not a restore point, so it shows the
// in-transition warning color instead of success.
export function PhaseChip({ phase, asleep, awaitingSnapshot, className }: {
  phase?: string;
  asleep?: boolean;
  awaitingSnapshot?: boolean;
  className?: string;
}) {
  const intl = useOptionalIntl();
  const p = phase ?? "Pending";
  const label = phaseLabel(intl, asleep ? "Asleep" : awaitingSnapshot ? "AwaitingSnapshot" : p);
  const color = awaitingSnapshot ? "warning" : phaseColorMap[p] ?? "default";

  return (
    <HeroChip
      color={color}
      variant="soft"
      data-phase={p}
      data-color={color}
      data-asleep={asleep}
      data-awaiting-snapshot={awaitingSnapshot}
      className={["phase-chip", className].filter(Boolean).join(" ")}
    >
      <span aria-hidden="true" className="phase-chip__dot" />
      <span>{label}</span>
    </HeroChip>
  );
}

// backupAwaitingSnapshot reports whether a backup finished (Succeeded) but has
// no snapshot ID recorded yet. Restore refuses such a backup, and the operator
// does not count it toward retention until the ID arrives.
export function backupAwaitingSnapshot(status?: { phase?: string; snapshotID?: string; snapshotReady?: boolean }): boolean {
  return status?.phase === "Succeeded" && !(status.snapshotReady ?? Boolean(status.snapshotID));
}
