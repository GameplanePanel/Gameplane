// The zone mutations shared by the zone list and the zone detail page (spec
// 046): test, pause or resume, edit and disconnect.
import { useEffect, useRef } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { deleteDNSZone, testDNSZone, updateDNSZone } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSZonePatch, DNSZoneView } from "@/types";
import { zoneDetailMessages as M } from "./messages";
import { DNS_RECORDS_KEY, DNS_ZONE_KEY, DNS_ZONES_KEY, dnsErrorText } from "./model";

// POST /test answers at once and the hub runs the check afterwards (OD-9
// #10), so the zone is read again a little later to pick up the new state.
const RECHECK_DELAYS_MS = [3000, 10000];

export interface ZoneActionHandlers {
  /** A page-level message: an error, or null once an action succeeds. */
  onError: (message: string | null) => void;
  /** A page-level notice, such as "check requested". */
  onNotice?: (message: string | null) => void;
  /** Error text for the open edit or disconnect dialog. */
  onDialogError: (message: string | null) => void;
  onSaved?: () => void;
  onRemoved?: (zone: DNSZoneView) => void;
}

export function useZoneActions(handlers: ZoneActionHandlers) {
  const intl = useOptionalIntl();
  const queryClient = useQueryClient();
  const timers = useRef<number[]>([]);
  useEffect(() => {
    const pending = timers.current;
    return () => pending.forEach((t) => window.clearTimeout(t));
  }, []);

  const invalidate = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: [DNS_ZONES_KEY] }),
      queryClient.invalidateQueries({ queryKey: [DNS_ZONE_KEY] }),
      queryClient.invalidateQueries({ queryKey: [DNS_RECORDS_KEY] }),
    ]);

  const test = useMutation({
    mutationFn: (zone: DNSZoneView) => testDNSZone(zone.name, zone.cluster),
    onSuccess: async (_result, zone) => {
      handlers.onError(null);
      handlers.onNotice?.(intl.formatMessage(M.testQueued, { zone: zone.zone }));
      for (const delay of RECHECK_DELAYS_MS) {
        timers.current.push(window.setTimeout(() => void invalidate(), delay));
      }
      await invalidate();
    },
    onError: (err) => handlers.onError(dnsErrorText(intl, err)),
  });

  const setPaused = useMutation({
    mutationFn: ({ zone, paused }: { zone: DNSZoneView; paused: boolean }) =>
      updateDNSZone(zone.name, { paused }, zone.cluster),
    onSuccess: async () => {
      handlers.onError(null);
      handlers.onNotice?.(null);
      await invalidate();
    },
    onError: (err) => handlers.onError(dnsErrorText(intl, err)),
  });

  const save = useMutation({
    mutationFn: ({ zone, patch }: { zone: DNSZoneView; patch: DNSZonePatch }) =>
      updateDNSZone(zone.name, patch, zone.cluster),
    onSuccess: async () => {
      handlers.onDialogError(null);
      handlers.onError(null);
      handlers.onSaved?.();
      await invalidate();
    },
    onError: (err) => handlers.onDialogError(dnsErrorText(intl, err)),
  });

  const remove = useMutation({
    mutationFn: ({ zone, keepRecords }: { zone: DNSZoneView; keepRecords: boolean }) =>
      deleteDNSZone(zone.name, keepRecords, zone.cluster),
    onSuccess: async (_result, { zone }) => {
      handlers.onDialogError(null);
      handlers.onError(null);
      handlers.onRemoved?.(zone);
      // The zone is gone: drop its detail and its records from the cache
      // instead of refetching them (that would answer 404), and refresh only
      // the list.
      queryClient.removeQueries({ queryKey: [DNS_ZONE_KEY, zone.cluster, zone.name] });
      queryClient.removeQueries({ queryKey: [DNS_RECORDS_KEY, zone.cluster, zone.name] });
      await queryClient.invalidateQueries({ queryKey: [DNS_ZONES_KEY] });
    },
    onError: (err) => handlers.onDialogError(dnsErrorText(intl, err)),
  });

  return { test, setPaused, save, remove, invalidate };
}
