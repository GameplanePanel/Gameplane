import { useResourceClient, useResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { useEffect, useRef, useState, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import type { GameServer } from "@/types";

import { EventList } from "@/components/server/EventList";
import { mapServerEvent, type NormalizedServerEvent } from "@/lib/events";
import { useOptionalIntl } from "@/lib/i18n/format";
import { APIError } from "@/lib/api";

type FilterType = "all" | "info" | "warnings";

export function ServerEvents({
  name,
  ns,
  gs,
  reveal,
}: {
  name: string;
  ns?: string;
  gs?: GameServer;
  reveal?: boolean;
}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const [filter, setFilter] = useState<FilterType>("all");
  const panel = useRef<HTMLElement>(null);
  useEffect(() => {
    if (reveal) panel.current?.scrollIntoView?.({ block: "nearest" });
  }, [reveal]);

  const { data: rawEvents, error } = useQuery({
    queryKey: resourceKey(resourceTarget, "events", name, ns),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.events(name, ns),
    enabled: !!name,
    refetchInterval: gs?.status?.phase === "Running" ? 30_000 : 5_000,
    retry: false,
  });

  // ⚡ Bolt: Memoize raw events mapping to prevent unnecessary array recreation
  // Expected impact: Eliminates O(N) mapping on every render cycle when polling
  const events: NormalizedServerEvent[] = useMemo(() => {
    return (Array.isArray(rawEvents) ? rawEvents : []).map(mapServerEvent);
  }, [rawEvents]);

  // ⚡ Bolt: Memoize filtered events to prevent unnecessary array recreation
  // Expected impact: Eliminates O(N) filtering when only filter changes or on general renders
  const filteredEvents = useMemo(() => {
    return events.filter((e) => {
      if (filter === "all") return true;
      if (filter === "info") return e.kind === "info";
      if (filter === "warnings") return e.kind === "warn" || e.kind === "error";
      return true;
    });
  }, [events, filter]);

  if (error instanceof APIError && [401, 403, 404, 409].includes(error.status)) return null;

  return (
    <section ref={panel} id="server-events" aria-labelledby="server-events-title">
      <Card className="border border-border bg-card p-0">
        <Card.Header className="flex flex-col gap-4 px-6 pt-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 id="server-events-title" className="text-[11px] font-semibold uppercase tracking-[1px] text-muted">{intl.formatMessage({ id: "web.routes.tabs.overview.recent_events", defaultMessage: "Recent events", description: "Overview tab: small uppercase heading of the recent events card" })}</h3>
            <div className="flex flex-wrap gap-1">
              {["all", "info", "warnings"].map((f) => {
                const filterValue = f as FilterType;
                const label =
                  filterValue === "all"
                    ? intl.formatMessage({ id: "web.routes.tabs.events.filter_all", defaultMessage: "All", description: "Events: filter button showing every event" })
                    : filterValue === "info"
                      ? intl.formatMessage({ id: "web.routes.tabs.events.filter_info", defaultMessage: "Info", description: "Events: filter button showing info events only" })
                      : intl.formatMessage({ id: "web.routes.tabs.events.filter_warnings", defaultMessage: "Warnings", description: "Events: filter button showing warning and error events only" });
                return (
                  <Button
                    key={filterValue}
                    size="sm"
                    variant={filter === filterValue ? "primary" : "ghost"}
                    aria-pressed={filter === filterValue}
                    onPress={() => setFilter(filterValue)}
                    className="h-7 rounded-full px-3 text-xs font-medium"
                  >
                    {label}
                  </Button>
                );
              })}
            </div>
          </div>
        </Card.Header>
        <Card.Content className="px-0 py-0">
          <EventList
            events={filteredEvents}
            emptyMessage={
              filter === "all"
                ? intl.formatMessage({ id: "web.routes.tabs.events.empty_all", defaultMessage: "No events yet.", description: "Events: shown when the server has no events" })
                : filter === "info"
                  ? intl.formatMessage({ id: "web.routes.tabs.events.empty_info", defaultMessage: "No info events.", description: "Events: shown when there are no info events" })
                  : intl.formatMessage({ id: "web.routes.tabs.events.empty_warnings", defaultMessage: "No warnings or errors.", description: "Events: shown when there are no warning or error events" })
            }
          />
        </Card.Content>
      </Card>
    </section>
  );
}
