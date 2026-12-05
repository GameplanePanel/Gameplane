import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { panelRoleLabel } from "@/lib/panelRole";
import { accessMessages as m } from "./accessMessages";
import { ImpactPanel } from "./ImpactPanel";

export interface ReviewItem {
  id: string;
  source: string;
  subjectId?: number;
  invalidSubject?: string;
  cluster: string;
  registrationUid?: string;
  namespace: string;
  namespaceUid?: string;
  server?: string;
  serverUid?: string;
  retainedPrimary?: string;
  priorRole?: string;
  disposition?: string;
  currentServers: number;
  futureServers: boolean;
  unknown: boolean;
  retainsOwner?: boolean;
  missingViews?: string[];
  unverified?: string;
}
interface Report {
  items: ReviewItem[];
  people: number;
  servers: number;
  scopes: number;
  unknown: number;
  observations: number;
}

interface ReturningPreview {
  preview: string;
  review: {
    scopes: {
      namespace: string;
      registrationUid: string;
      namespaceUid: string;
      status: string;
      partial: boolean;
      observedServers: number;
    }[];
    items: ReviewItem[];
  };
}

function IdentityStatus({ value }: { value: string }) {
  const intl = useOptionalIntl();
  return intl.formatMessage(
    {
      id: "web.access.returning_status",
      defaultMessage: "{status, select, unavailable {Inventory unavailable} registration_changed {Registration UID changed} former_registration_unknown {Former registration UID unknown} namespace_changed {Namespace UID changed} namespace_matched {Namespace UID verified} former_namespace_unknown {Former namespace UID unknown} former_server_unknown {Former server UID unknown} server_changed {Server UID changed} relationship_unverified {Former assignment unverified} other {Unverified}}",
      description: "Identity comparisons between returning workload inventory and cutover evidence",
    },
    { status: value.replaceAll("-","_") },
  );
}

function ReturningInventory({ row }: { row: ReviewItem }) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const path = `/access/review/${encodeURIComponent(row.id)}/returning`;
  const preview = useMutation({
    mutationFn: () => api<ReturningPreview>(`${path}/preview`, { method: "POST", cluster: "local", body: {} }),
  });
  const save = useMutation({
    mutationFn: (token: string) => api(path, { method: "PUT", cluster: "local", body: { preview: token } }),
    onSuccess: async () => {
      preview.reset();
      await qc.invalidateQueries({ queryKey: ["access", "review"] });
    },
  });
  const result = preview.data;
  return (
    <div className="space-y-2">
      <Button size="sm" variant="outline" isDisabled={preview.isPending || save.isPending}
        onPress={() => { save.reset(); preview.mutate(); }}>
        {intl.formatMessage({
          id: "web.access.inspect_returning",
          defaultMessage: "Inspect returning inventory",
          description: "Check a previously unavailable cluster against the cutover record",
        })}
      </Button>
      {result && <ImpactPanel title={intl.formatMessage(m.preview)}>
        <ul>{result.review.scopes.map(s => <li key={s.namespace}>
          <span>{s.namespace}</span><span className="mx-2"><IdentityStatus value={s.status} /></span><span>{[s.registrationUid, s.namespaceUid].filter(Boolean).join(" / ")}</span>
          <span className="ml-2">{intl.formatMessage({
            id: "web.access.returning_count",
            defaultMessage: "{partial, select, yes {Partial inventory} other {Inventory}} · {count, plural, one {# server observed} other {# servers observed}}",
            description: "Observed workload count including unavailable or partial returning inventories",
          }, { partial: s.partial ? "yes" : "no", count: s.observedServers })}</span>
        </li>)}</ul>
        <p>{intl.formatMessage({
          id: "web.access.returning_summary",
          defaultMessage: "{count, plural, =0 {No new observations to record.} one {# new observation for review.} other {# new observations for review.}} Recording observations leaves access unchanged.",
          description: "Result of comparing a returning cluster with historical beta permissions",
        }, { count: result.review.items.length })}</p>
        <ul>{result.review.items.map(it => <li key={it.id}>
          {[it.subjectId ? "#" + it.subjectId : it.invalidSubject, it.namespace, it.server, it.serverUid].filter(Boolean).join(" / ")}
          <span className="ml-2"><IdentityStatus value={it.unverified ?? ""} /></span>
        </li>)}</ul>
      </ImpactPanel>}
      {result && !!result.review.items.length && <Button size="sm" isDisabled={save.isPending || preview.isPending} onPress={() => save.mutate(result.preview)}>
          {intl.formatMessage({
            id: "web.access.record_observations",
            defaultMessage: "Record observations for review",
            description: "Confirm adding inert observations to the reset review queue",
          })}
        </Button>}
      {(preview.error || save.error) && <p role="alert">{(save.error ?? preview.error)?.message}</p>}
    </div>
  );
}
export function AccessReview({
  onReplace,
}: {
  onReplace: (item: ReviewItem) => void;
}) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const [expanded, setExpanded] = useState(false),
    [item, setItem] = useState<ReviewItem>();
  const report = useQuery({
    queryKey: ["access", "review"],
    queryFn: () => api<Report>("/access/review", { cluster: "local" }),
  });
  const operation = "keep-removed";
  const preview = useMutation({
    mutationFn: (id: string) =>
      api<{ preview: string; grantsAdded: number }>(
        `/access/review/${encodeURIComponent(id)}/preview`,
        { method: "POST", body: { operation }, cluster: "local" },
      ),
  });
  const save = useMutation({
    mutationFn: (id: string) =>
      api(`/access/review/${encodeURIComponent(id)}`, {
        method: "PUT",
        body: { operation, preview: preview.data!.preview },
        cluster: "local",
      }),
    onError: () => preview.reset(),
    onSuccess: async () => {
      setItem(undefined);
      preview.reset();
      await qc.invalidateQueries({ queryKey: ["access", "review"] });
    },
  });
  if (report.isError) return <p role="alert">{report.error.message}</p>;
  const data = report.data;
  if (!data || !data.items.length) return null;
  return (
    <Card className="space-y-3 border border-warning/40 p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="font-semibold">
            {intl.formatMessage({
              id: "web.access.reset_review",
              defaultMessage: "Review access removed during the upgrade",
              description:
                "Breaking access reset review banner for primary administrators",
            })}
          </h2>
          <p className="text-sm text-muted">
            {intl.formatMessage(
              {
                id: "web.access.reset_counts",
                defaultMessage:
                  "{people} people · {servers} server assignments · {scopes} scope assignments · {unknown} unknown",
                description: "Outstanding reset inventory counts",
              },
              {
                people: data.people,
                servers: data.servers,
                scopes: data.scopes,
                unknown: data.unknown,
              },
            )}
          </p>
          {!!data.observations && <p className="text-sm text-muted">{intl.formatMessage({
            id: "web.access.returning_observations",
            defaultMessage: "{count, plural, one {# unverified observation from returning inventory} other {# unverified observations from returning inventory}}",
            description: "Outstanding reports from returning inventory, distinct from historical assignments",
          }, { count: data.observations })}</p>}
        </div>
        <Button
          size="sm"
          variant="outline"
          aria-expanded={expanded}
          onPress={() => setExpanded(!expanded)}
        >
          {intl.formatMessage({
            id: "web.access.review_assignments",
            defaultMessage: "Review assignments",
            description: "Expand or collapse the outstanding access decisions",
          })}
        </Button>
      </div>
      {expanded &&
        data.items.map((row) => (
          <article
            key={row.id}
            className="space-y-1 border-t border-border py-3"
          >
            <div className="font-medium">
              {[
                row.subjectId !== undefined
                  ? "#" + row.subjectId
                  : row.invalidSubject,
                row.cluster,
                row.namespace,
                row.server,
              ]
                .filter(Boolean)
                .join(" / ")}
            </div>
            <p className="text-sm text-muted">{intl.formatMessage({
              id: "web.access.review_assignment_source",
              defaultMessage: "{source, select, collaborator {Former server collaborator} supplemental {Former scope assignment} inventory {Workload inventory} returning_observation {Returning inventory observation} other {{original}}}",
              description: "Origin of a removed assignment in the upgrade review queue",
            }, { source: row.source.replaceAll("-", "_"), original: row.source })}</p>
            {row.priorRole && <p className="text-sm">{intl.formatMessage({
              id: "web.access.review_former_role", defaultMessage: "Former role: {role}", description: "Role previously granted by the removed assignment",
            }, { role: panelRoleLabel(intl, row.priorRole) })}</p>}
            {row.retainedPrimary && <p className="text-sm">{intl.formatMessage({
              id: "web.access.review_retained_role", defaultMessage: "Retained primary role: {role}", description: "Account-level role that survived the access upgrade",
            }, { role: panelRoleLabel(intl, row.retainedPrimary) })}</p>}
            {(row.registrationUid || row.namespaceUid || row.serverUid || row.disposition) && (
              <details className="text-xs text-muted">
                <summary className="cursor-pointer">{intl.formatMessage({
                  id: "web.access.review_identity_details", defaultMessage: "Identity details", description: "Expand immutable cluster, namespace and server IDs recorded during the upgrade",
                })}</summary>
                <dl className="mt-2 grid gap-2 sm:grid-cols-2">
                  {[
                    { label: intl.formatMessage({ id: "web.access.review_registration_uid", defaultMessage: "Cluster registration UID", description: "Immutable cluster registration in an upgrade review item" }), value: row.registrationUid },
                    { label: intl.formatMessage({ id: "web.access.review_namespace_uid", defaultMessage: "Namespace UID", description: "Immutable namespace in an upgrade review item" }), value: row.namespaceUid },
                    { label: intl.formatMessage({ id: "web.access.review_server_uid", defaultMessage: "Server UID", description: "Immutable server in an upgrade review item" }), value: row.serverUid },
                    { label: intl.formatMessage({id:"web.access.review_disposition", defaultMessage:"Recorded outcome", description:"Historical disposition of the removed assignment"}), value: row.disposition },
                  ].filter(field => field.value).map(field => <div key={field.label}>
                    <dt>{field.label}</dt><dd className="break-all font-mono">{field.value}</dd>
                  </div>)}
                </dl>
              </details>
            )}
            {row.unverified && <p><IdentityStatus value={row.unverified} /></p>}
            {row.source === "inventory" && <ReturningInventory row={row} />}
            {row.unknown && (
              <p>
                {intl.formatMessage({
                  id: "web.access.unknown_inventory",
                  defaultMessage: "Inventory unavailable. Coverage is unknown.",
                  description:
                    "Unavailable cluster inventory in an access review",
                })}
              </p>
            )}
            {row.futureServers && <p>{intl.formatMessage(m.future)}</p>}
            {!!row.missingViews?.length && (
              <p>
                {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.prerequisites),detail:intl.formatList(row.missingViews)})}
              </p>
            )}
            {row.retainsOwner && (
              <p>
                {intl.formatMessage({
                  id: "web.access.retains_owner",
                  defaultMessage: "Ownership is retained.",
                  description:
                    "Independent ownership survives a reset of a supplemental assignment",
                })}
              </p>
            )}
            {item?.id === row.id && preview.data && (
              <ImpactPanel title={intl.formatMessage(m.preview)}>
                <p>{intl.formatMessage({
                  id: "web.access.no_grants_added",
                  defaultMessage: "No grants will be added.",
                  description: "Explicit consequence of resolving a review by keeping access removed",
                })}</p>
              </ImpactPanel>
            )}
            <div className="flex flex-wrap gap-2">
              {row.subjectId && !row.unverified && !!row.registrationUid &&
                (row.namespace === "*" || !!row.namespaceUid) &&
                (row.source === "supplemental" || (row.source === "collaborator" && !!row.serverUid)) && (
                <Button
                  size="sm"
                  variant="outline"
                  onPress={() => onReplace(row)}
                >
                  {intl.formatMessage({
                    id: "web.access.review_target",
                    defaultMessage: "Review target",
                    description:
                      "Open the exact subject and workload of a removed assignment",
                  })}
                </Button>
              )}
              {item?.id === row.id && preview.data ? (
                <Button
                  size="sm"
                  isDisabled={save.isPending}
                  onPress={() => save.mutate(row.id)}
                >
                  {intl.formatMessage(m.confirm)}
                </Button>
              ) : (
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={save.isPending || preview.isPending}
                  onPress={() => {
                    setItem(row);
                    preview.reset();
                    save.reset();
                    preview.mutate(row.id);
                  }}
                >
                  {intl.formatMessage({
                    id: "web.access.keep_removed",
                    defaultMessage: "Keep access removed",
                    description:
                      "Preview acknowledging this legacy access without adding a grant",
                  })}
                </Button>
              )}
            </div>
          </article>
        ))}
      {(preview.error || save.error) && (
        <p role="alert">{(save.error ?? preview.error)?.message}</p>
      )}
    </Card>
  );
}
