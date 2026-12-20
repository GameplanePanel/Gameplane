import { useState, type ReactNode } from "react";
import { Button, Card } from "@heroui/react";
import { useQuery } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { KnownResourceField } from "@/components/access/KnownResourceField";
import { accessMessages } from "@/components/access/accessMessages";
import { actionLabel } from "@/components/access/actionLabels";
import { auditDutyLabel } from "@/components/access/dutyLabels";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { PageHeader } from "@/components/ui/PageHeader";
import { accountAuthority, auditScopes, can, useMe } from "@/lib/auth";
import { Audit, type ScopedAuditPage } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessReadRetry } from "@/lib/queryClient";
import { formatRelative } from "@/lib/utils";
import type { User } from "@/types";
import { accessOutcome, AuditLogPage, MethodPill } from "./AuditLog";
import { auditMessages as m } from "./auditLogMessages";

type Scope = { cluster: string; namespace: string };
type Choice = { id: string; name: string; scope?: Scope };
const pageSize = 50;

export function AuditLogRoute() {
  const intl = useOptionalIntl();
  const me = useMe(10_000);
  if (me.isPending) return <LoadingCard />;
  if (!me.isSuccess || !me.data) {
    return <ErrorCard message={intl.formatMessage(m.unavailable)} onRetry={() => void me.refetch()} />;
  }
  return <AuditReader key={me.data.id} user={me.data} />;
}

function AuditReader({ user }: { user: User }) {
  const intl = useOptionalIntl();
  const choices: Choice[] = auditScopes(user).map(scope => ({
    id: JSON.stringify([scope.cluster, scope.namespace]),
    name: scope.cluster + " / " + (scope.namespace === "*" ? intl.formatMessage(accessMessages.clusterWide) : scope.namespace),
    scope,
  }));
  if (can(user, "audit:read")) choices.unshift({ id: "panel", name: intl.formatMessage(m.panel) });
  // Removing the selected duty must never switch the reader to a different
  // cluster or to the unredacted trail without a new selection.
  const [selected, choose] = useState(() => choices[0]?.id);
  const choice = choices.find(row => row.id === selected);
  const picker = <div className="w-full max-w-sm">
    <KnownResourceField label={intl.formatMessage(m.scope)} value={choice?.id ?? ""} options={choices} onChange={choose} />
  </div>;
  if (!choice) return <div className="space-y-5 p-6">
    <PageHeader title={intl.formatMessage(m.audit_log)} />
    {choices.length > 0 && picker}
    <ErrorCard message={intl.formatMessage(m.unavailable)} />
  </div>;
  const authority = accountAuthority(user);
  if (!choice.scope) {
    return <AuditLogPage key={authority} authority={authority} scopePicker={choices.length > 1 && picker} />;
  }
  return <ScopedAudit key={JSON.stringify([authority, choice.id])} authority={authority} scope={choice.scope} picker={picker} />;
}

function ScopedAudit({ authority, scope, picker }: { authority: string; scope: Scope; picker: ReactNode }) {
  const intl = useOptionalIntl();
  const [cursors, setCursors] = useState<number[]>([]);
  const before = cursors.at(-1) ?? 0;
  // Show one verified page at a time. Ask for one extra row so changes in
  // retention or new arrivals cannot manufacture a phantom next page.
  const query = useQuery({
    queryKey: ["scope-audit", authority, scope.cluster, scope.namespace, before],
    queryFn: ({ signal }) => Audit.scoped(scope, pageSize + 1, before, signal),
    ...accessReadRetry,
    gcTime: 0,
    staleTime: 0,
    refetchInterval: 30_000,
  });
  const page = query.isSuccess && query.isFetchedAfterMount ? query.data : undefined;
  const rows = page?.items.slice(0, pageSize);
  const next = page && page.items.length > pageSize ? rows?.at(-1)?.id : undefined;
  const refresh = () => before ? setCursors([]) : void query.refetch();
  return <div className="space-y-5 p-6">
    <PageHeader title={intl.formatMessage(m.audit_log)} description={intl.formatMessage(m.description)} actions={
      <Button onPress={refresh} isDisabled={query.isFetching}>
        <RefreshCw className="h-4 w-4" />{intl.formatMessage(m.refresh)}
      </Button>
    } />
    <div className="flex flex-wrap items-end justify-between gap-3">
      {picker}
      {page && <p className="pb-2 text-sm text-muted" role="status">
        {intl.formatMessage(m.total, { count: page.total })}
      </p>}
    </div>
    {query.isError ? <ErrorCard message={intl.formatMessage(m.unavailable)} onRetry={refresh} /> :
      !rows ? <LoadingCard /> : <Card className="overflow-hidden p-0">
        <AuditEvents rows={rows} />
        <div className="flex justify-end gap-3 border-t border-border p-4">
          <Button variant="outline" isDisabled={!before || query.isFetching}
            onPress={() => setCursors(cursors.slice(0, -1))}>{intl.formatMessage(m.newer)}</Button>
          <Button variant="outline" isDisabled={!next || query.isFetching}
            onPress={() => { if (next) setCursors([...cursors, next]); }}>{intl.formatMessage(m.older)}</Button>
        </div>
      </Card>}
  </div>;
}

const columns = "md:grid md:grid-cols-[1fr_2.2fr_1.6fr_0.9fr_1.3fr] md:items-center md:gap-3";

function AuditEvents({ rows }: { rows: ScopedAuditPage["items"] }) {
  const intl = useOptionalIntl();
  if (!rows.length) return <p className="p-5 text-sm text-muted">{intl.formatMessage(m.no_audit_events_yet)}</p>;
  return <>
    <div className={`hidden bg-surface-secondary px-5 py-3 text-xs text-muted ${columns}`} aria-hidden>
      {[m.time, m.action, m.subject, m.method, m.access].map(label => <span key={label.id}>{intl.formatMessage(label)}</span>)}
    </div>
    <ol className="divide-y divide-border">
      {rows.map(event => {
        const { operation, status } = event;
        const label = operation.includes(":") ? auditDutyLabel(intl, operation) : actionLabel(intl, operation);
        const access = accessOutcome(status, intl);
        return <li key={event.id} className={`grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 gap-y-4 p-4 text-sm md:px-5 ${columns}`}>
          <time dateTime={event.ts} title={event.ts} className="order-2 justify-self-end text-xs text-muted md:order-none md:justify-self-start">
            {formatRelative(event.ts, intl)}
          </time>
          <div className="order-1 col-span-2 min-w-0 wrap-anywhere md:order-none md:col-span-1">
            <span className="font-medium">{label}</span>
            {operation !== label && <div className="text-xs text-muted">{operation}</div>}
          </div>
          <div className="order-3 min-w-0 wrap-anywhere md:order-none">
            <span className="mr-2 text-xs text-muted md:sr-only">{intl.formatMessage(m.subject)}</span>
            <span>{event.subject}</span>
          </div>
          <span className="order-4 md:order-none"><MethodPill method={event.method} /></span>
          <span className={`order-5 justify-self-end text-xs font-medium md:order-none md:justify-self-start ${status < 400 ? "text-success-soft-foreground" : access.tone}`}>
            {intl.formatMessage(m.outcome, { outcome: access.label, status: String(status) })}
          </span>
        </li>;
      })}
    </ol>
  </>;
}
