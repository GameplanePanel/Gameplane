// "DNS records" card of Server Detail > Settings > Networking (spec 046, T060;
// designs 440032010-13649 published, -14059 pending and not published, -14469
// ExternalDNS hand-over, -14886 no connected zone, -15296 publish off, -15706
// mobile). It reads the server's status.dns: no extra request and no admin
// permission is needed.
import { Chip } from "@heroui/react";
import { Globe, Info } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSRecordStatus, GameServerDNSStatus } from "@/types";
import { serverDnsMessages as M } from "./messages";
import { recordBadge } from "./model";

const ADDRESS_TYPES = new Set(["A", "AAAA", "CNAME"]);

// showsDnsRecords reports whether the card has anything to say: publishing is
// off, or the operator reported records or a reason. A cluster without the
// DNS layer reports nothing, and the card stays hidden.
export function showsDnsRecords(publish: boolean, status: GameServerDNSStatus | undefined): boolean {
  if (!publish) return true;
  return (status?.records?.length ?? 0) > 0 || (status?.reason ?? "") !== "";
}

// handoverRecord is the address record another tool (ExternalDNS) already
// publishes with the wanted values: Gameplane reports it as Present.
export function handoverRecord(records: readonly DNSRecordStatus[]): DNSRecordStatus | undefined {
  return records.find((r) => r.state === "Present" && ADDRESS_TYPES.has(r.type));
}

export interface DnsRecordsCardProps {
  /** spec.networking.dns.publish; absent means true. */
  publish: boolean;
  status: GameServerDNSStatus | undefined;
}

export function DnsRecordsCard({ publish, status }: DnsRecordsCardProps) {
  const intl = useOptionalIntl();
  const records = status?.records ?? [];

  if (!publish) {
    return (
      <div className="rounded-lg border border-border bg-surface/40 px-4 py-3" data-testid="dns-records-card">
        <div className="text-sm font-medium">{intl.formatMessage(M.offTitle)}</div>
        <p className="pt-1 text-xs text-muted">{intl.formatMessage(M.offText)}</p>
      </div>
    );
  }

  if (records.length === 0) {
    if (!status?.reason) return null;
    return (
      <div className="rounded-lg border border-border bg-surface/40 px-4 py-3" data-testid="dns-records-card">
        <div className="break-words text-sm font-medium">{status.reason}</div>
        <p className="pt-1 text-xs text-muted">{intl.formatMessage(M.hintStays)}</p>
      </div>
    );
  }

  const zones = [...new Set(records.map((r) => r.zone).filter((z): z is string => !!z))];
  const handover = handoverRecord(records);

  // The reason line takes the badge's colour: amber while pending, red when
  // not published (design 440032010-14059).
  const reasonClass = (color: string): string =>
    color === "warning" ? "text-warning" : color === "danger" ? "text-danger" : "text-muted";

  // The line under a record: the operator's reason, or a fixed text for a
  // record that is present but not owned.
  const reasonOf = (r: DNSRecordStatus): string | null => {
    if (r.state === "Published") return null;
    if (r.reason) return r.reason;
    return r.state === "Present" ? intl.formatMessage(M.presentReason) : null;
  };

  return (
    <div className="space-y-3">
      <div className="overflow-hidden rounded-lg border border-border bg-surface/40" data-testid="dns-records-card">
        <ul aria-label={intl.formatMessage(M.recordsList)} className="divide-y divide-border">
          {records.map((r, index) => {
            const badge = recordBadge(r.state);
            const reason = reasonOf(r);
            return (
              // Two records can share type and name (one per zone), so the
              // position is part of the key.
              <li key={`${r.type}/${r.name}/${index}`} className="grid grid-cols-[1fr_auto] items-start gap-x-4 gap-y-1 px-4 py-3 sm:grid-cols-[3rem_1fr_auto]" data-testid="dns-record-status">
                <span className="order-1 pt-0.5 font-mono text-[11px] text-muted">{r.type}</span>
                <span className="order-2 justify-self-end sm:order-3">
                  <Chip color={badge.color} size="sm" variant="soft">{intl.formatMessage(badge.label)}</Chip>
                </span>
                <div className="order-3 col-span-2 min-w-0 space-y-0.5 sm:order-2 sm:col-span-1">
                  <div className="break-all font-mono text-sm">{r.name}</div>
                  {(r.appliedValues ?? []).map((value, i) => (
                    <div key={i} className="break-all font-mono text-xs text-muted">{value}</div>
                  ))}
                  {reason && <div className={`text-xs ${reasonClass(badge.color)}`}>{reason}</div>}
                </div>
              </li>
            );
          })}
        </ul>
        {(zones.length > 0 || status?.reason) && (
          <div className="space-y-1 border-t border-border px-4 py-2.5 text-xs text-muted">
            {zones.map((zone) => (
              <div key={zone} className="flex items-center gap-2">
                <Globe className="h-3.5 w-3.5 shrink-0" />
                <span className="break-all">{intl.formatMessage(M.throughZone, { zone })}</span>
              </div>
            ))}
            {status?.reason && <div className="break-words">{status.reason}</div>}
          </div>
        )}
      </div>

      {handover && (
        <div role="note" className="flex items-start gap-3 rounded-lg border border-accent-soft-foreground/30 bg-accent-soft px-4 py-3 text-xs" data-testid="dns-handover-note">
          <Info className="mt-0.5 h-4 w-4 shrink-0 text-accent-soft-foreground" />
          <div className="min-w-0 space-y-1">
            <div className="break-all text-sm font-semibold text-accent-soft-foreground">{intl.formatMessage(M.handoverTitle, { hostname: handover.name })}</div>
            <p>{intl.formatMessage(M.handoverIntro)}</p>
            <ol className="list-decimal space-y-0.5 pl-4">
              <li>{handover.zone ? intl.formatMessage(M.handoverStep1, { zone: handover.zone }) : intl.formatMessage(M.handoverStep1NoZone)}</li>
              <li>{intl.formatMessage(M.handoverStep2, { hostname: handover.name })}</li>
              <li>{intl.formatMessage(M.handoverStep3)}</li>
            </ol>
          </div>
        </div>
      )}
    </div>
  );
}
