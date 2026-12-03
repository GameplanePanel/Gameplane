import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

export interface ReviewItem {
  id: string;
  source: string;
  subjectId?: number;
  invalidSubject?: string;
  cluster: string;
  namespace: string;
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
}
interface Report {
  items: ReviewItem[];
  people: number;
  servers: number;
  scopes: number;
  unknown: number;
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
        </div>
        <Button
          size="sm"
          variant="outline"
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
            <div className="text-sm text-muted">
              {[
                row.source,
                row.priorRole,
                row.retainedPrimary,
                row.serverUid,
                row.disposition,
              ]
                .filter(Boolean)
                .join(" · ")}
            </div>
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
                {intl.formatMessage(m.prerequisites)} ·{" "}
                {row.missingViews.join(", ")}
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
            <div className="flex flex-wrap gap-2">
              {row.subjectId && (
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
            {item?.id === row.id && preview.data && (
              <p className="text-xs">
                {intl.formatMessage({
                  id: "web.access.no_grants_added",
                  defaultMessage: "No grants will be added.",
                  description:
                    "Explicit consequence of resolving a review by keeping access removed",
                })}
              </p>
            )}
          </article>
        ))}
      {(preview.error || save.error) && (
        <p role="alert">{(save.error ?? preview.error)?.message}</p>
      )}
    </Card>
  );
}
