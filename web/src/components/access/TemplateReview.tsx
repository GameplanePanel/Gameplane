import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Input } from "@heroui/react";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { DecisionChanges, type Change } from "./ServerMembers";
import { EditorFooter } from "./ScopeAccess";

interface Proposal {
  operation: string;
  id?: string;
  base?: string;
}
interface Definition {
  id: string;
  action: string;
  definition: string;
  meaning: Record<string, unknown>;
}
interface Base {
  baseRole: string;
  permissions: string[];
}
interface Candidate {
  identity: string;
  permissions: Definition[];
  roles: { id: string; displayName: string; permissions: string[] }[];
  baseRoleAdditions: Base[];
  baseRoleRecommendations: Base[];
}
interface Policy {
  permissions: Record<string, { definition: string }>;
  declared: Record<string, string[]>;
  activatedRecommendations: Record<string, string[]>;
  roles: Record<string, unknown>;
  lastDecision?: string;
}
interface Impact {
  installations?: { cluster: string; template: string; uid: string }[];
  matchingServers?: {
    cluster: string;
    namespace: string;
    server: string;
    uid: string;
  }[];
  affectedServerCount?: number;
  preview: string;
  before: Policy;
  after: Policy;
  targets: {
    cluster: string;
    namespace: string;
    server: string;
    uid: string;
    userId: number;
    decisions: Change[];
  }[];
  partial: boolean;
  future: boolean;
}
export function TemplateReview() {
  const intl = useOptionalIntl(),
    [name, setName] = useState(""),
    [cluster, setCluster] = useState(""),
    [server, setServer] = useState(""),
    [ns, setNS] = useState("");
  const [location, setLocation] = useState<{ path: string; label: string }>();
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">
        {intl.formatMessage({
          id: "web.access.template_review",
          defaultMessage: "GameTemplate permission proposals",
          description:
            "Review permissions and role proposals from installed templates",
        })}
      </h3>
      <form
        className="grid gap-2 sm:grid-cols-2"
        onSubmit={(e) => {
          e.preventDefault();
          const q = new URLSearchParams({ cluster });
          if (server) {
            q.set("server", server);
            q.set("namespace", ns);
          }
          setLocation({
            path:
              "/access/templates/" +
              encodeURIComponent(name) +
              "?" +
              q.toString(),
            label: [cluster, ns, server, name].filter(Boolean).join(" / "),
          });
        }}
      >
        <label>
          {intl.formatMessage({
            id: "web.access.cluster",
            defaultMessage: "Cluster",
            description: "Verified workload registration",
          })}
          <Input
            value={cluster}
            required
            onChange={(e) => setCluster(e.target.value)}
          />
        </label>
        <label>
          {intl.formatMessage(m.template)}
          <Input
            value={name}
            required
            onChange={(e) => setName(e.target.value)}
          />
        </label>
        <label>
          {intl.formatMessage(m.namespace)}
          <Input
            value={ns}
            required={!!server}
            onChange={(e) => setNS(e.target.value)}
          />
        </label>
        <label>
          {intl.formatMessage({
            id: "web.access.running_server",
            defaultMessage: "Running server (optional)",
            description: "Select the server’s effective template revision",
          })}
          <Input value={server} onChange={(e) => setServer(e.target.value)} />
        </label>
        <Button
          size="sm"
          type="submit"
          isDisabled={!cluster || !name || (!!server && !ns)}
        >
          {intl.formatMessage({
            id: "web.access.open_proposal",
            defaultMessage: "Open proposal",
            description:
              "Read the candidate's current and published definitions",
          })}
        </Button>
      </form>
      {location && <ReviewProposal key={location.path} {...location} />}
    </Card>
  );
}
function ReviewProposal({ path, label }: { path: string; label: string }) {
  const intl = useOptionalIntl(),
    qc = useQueryClient(),
    [selected, setSelected] = useState<Proposal>();
  const data = useQuery({
    queryKey: ["access", "template", path],
    queryFn: () =>
      api<{ candidate: Candidate; policy: Policy }>(path, { cluster: "local" }),
  });
  const preview = useMutation({
    mutationFn: (body: Proposal) =>
      api<Impact>(path.replace("?", "/preview?"), {
        method: "POST",
        cluster: "local",
        body,
      }),
  });
  const save = useMutation({
    mutationFn: () =>
      api(path, {
        method: "PUT",
        cluster: "local",
        body: { ...selected, preview: preview.data!.preview },
      }),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["access"] });
      preview.reset();
      setSelected(undefined);
    },
  });
  const choose = (p: Proposal) => {
    preview.reset();
    save.reset();
    setSelected(p);
    preview.mutate(p);
  };
  if (data.error) return <p role="alert">{data.error.message}</p>;
  if (!data.data) return <p>{intl.formatMessage(m.loading)}</p>;
  const { candidate: c, policy: p } = data.data;
  return (
    <section className="space-y-3">
      <h4 className="font-medium">{label}</h4>
      <p className="break-all font-mono text-xs">{c.identity}</p>
      {selected ? (
        <>
          <p className="font-mono">
            {[selected.operation, selected.id, selected.base]
              .filter(Boolean)
              .join(" / ")}
          </p>
          {preview.data && (
            <>
              <div className="grid gap-2 sm:grid-cols-2">
                {(["before", "after"] as const).map((k) => (
                  <div key={k}>
                    <h5>{intl.formatMessage(m[k])}</h5>
                    <pre className="max-h-56 overflow-auto text-xs">
                      {JSON.stringify(preview.data[k], null, 2)}
                    </pre>
                  </div>
                ))}
              </div>
              {preview.data.installations && (
                <section>
                  <h5>
                    {intl.formatMessage({
                      id: "web.access.verified_installations",
                      defaultMessage: "Verified installations",
                      description:
                        "Installed template aliases whose origins match this proposal",
                    })}
                  </h5>
                  {preview.data.installations.map((t) => (
                    <p
                      key={[t.cluster, t.uid].join("/")}
                      className="font-mono text-xs"
                    >
                      {[t.cluster, t.template, t.uid].join(" / ")}
                    </p>
                  ))}
                </section>
              )}
              {preview.data.matchingServers && (
                <section>
                  <h5>
                    {intl.formatMessage(
                      {
                        id: "web.access.matching_visible",
                        defaultMessage:
                          "{count, plural, one {# visible server matches} other {# visible servers match}}",
                        description:
                          "Current verified servers with this effective template",
                      },
                      { count: preview.data.matchingServers.length },
                    )}
                  </h5>
                  {preview.data.matchingServers.map((t) => (
                    <p key={t.uid} className="font-mono text-xs">
                      {[t.cluster, t.namespace, t.server, t.uid].join(" / ")}
                    </p>
                  ))}
                </section>
              )}
              {preview.data.affectedServerCount !== undefined && (
                <p>
                  {intl.formatMessage(
                    {
                      id: "web.access.affected_visible",
                      defaultMessage:
                        "{count, plural, one {# visible server affected} other {# visible servers affected}}",
                      description:
                        "Current servers with visible effective access changes in the selected workload scope",
                    },
                    { count: preview.data.affectedServerCount },
                  )}
                </p>
              )}
              {preview.data.partial && (
                <p>
                  {intl.formatMessage({
                    id: "web.access.partial_inventory",
                    defaultMessage: "Some workload scopes are unavailable.",
                    description:
                      "The impact preview includes an unknown or offline scope",
                  })}
                </p>
              )}
              {preview.data.future && <p>{intl.formatMessage(m.future)}</p>}
              {preview.data.targets.map((t) => (
                <div key={[t.uid, t.userId].join("/")}>
                  <strong>
                    {[
                      t.cluster,
                      t.namespace,
                      t.server,
                      t.uid,
                      "#" + t.userId,
                    ].join(" / ")}
                  </strong>
                  <DecisionChanges changes={t.decisions} />
                </div>
              ))}
            </>
          )}
          <EditorFooter
            ready={!!preview.data && !save.error}
            busy={preview.isPending || save.isPending}
            error={save.error ?? preview.error}
            onPreview={() => choose(selected)}
            onSave={() => save.mutate()}
            onCancel={() => setSelected(undefined)}
          />
        </>
      ) : (
        <>
          <div className="flex flex-wrap gap-2">
            {(["approve", "reject", "withdraw"] as const).map((op) => (
              <Button
                key={op}
                size="sm"
                variant="outline"
                onPress={() => choose({ operation: op })}
              >
                {op}
              </Button>
            ))}
          </div>
          {c.permissions?.map((a) => (
            <details key={a.id} className="border-t border-border py-2">
              <summary>
                {[a.id,a.action].join(" · ")}
              </summary>
              <pre className="overflow-auto text-xs">
                {JSON.stringify(a.meaning, null, 2)}
              </pre>
              <p className="break-all font-mono text-xs">{a.definition}</p>
              <Button
                size="sm"
                variant="outline"
                onPress={() =>
                  choose({
                    operation: p.permissions?.[a.id]
                      ? "reapprove"
                      : "publish-permission",
                    id: a.id,
                  })
                }
              >
                {intl.formatMessage(m.preview)}
              </Button>
            </details>
          ))}
          {c.roles?.map((r) => (
            <div key={r.id}>
              {intl.formatMessage(m.labelDetail, {label:<strong>{r.displayName}</strong>,detail:r.permissions.join(", ")})}
              <Button
                size="sm"
                variant="outline"
                onPress={() => choose({ operation: "publish-role", id: r.id })}
              >
                {intl.formatMessage(m.preview)}
              </Button>
            </div>
          ))}
          {c.baseRoleAdditions?.map((b) => (
            <p key={b.baseRole}>
              {[b.baseRole,b.permissions.join(", ")].join(" · ")}
            </p>
          ))}
          {Object.entries(p.declared ?? {}).map(([base, permissions]) => (
            <div key={base}>
              {intl.formatMessage(m.labelDetail, {label:<strong>{base}</strong>,detail:permissions.join(", ")})}
              <Button size="sm" variant="outline" onPress={() => choose({ operation: "withdraw-declared", base })}>
                {intl.formatMessage({
                  id: "web.access.withdraw_declared",
                  defaultMessage: "Withdraw approved addition",
                  description: "Preview withdrawing only this base role's declared template permissions",
                })}
              </Button>
            </div>
          ))}
          {Object.entries(p.activatedRecommendations ?? {}).map(([base, permissions]) => (
            <div key={base}>
              {intl.formatMessage(m.labelDetail, {label:<strong>{base}</strong>,detail:permissions.join(", ")})}
              <Button size="sm" variant="outline" onPress={() => choose({ operation: "withdraw-recommendation", base })}>
                {intl.formatMessage({
                  id: "web.access.withdraw_recommendation",
                  defaultMessage: "Withdraw active recommendation",
                  description: "Preview withdrawing the currently activated recommendation for this base role",
                })}
              </Button>
            </div>
          ))}
          {c.baseRoleRecommendations?.filter((b) => {
            const active = p.activatedRecommendations?.[b.baseRole];
            return !active || active.length !== b.permissions.length || b.permissions.some((id) => !active.includes(id));
          }).map((b) => (
            <div key={b.baseRole}>
              {intl.formatMessage(m.labelDetail, {label:<strong>{b.baseRole}</strong>,detail:b.permissions.join(", ")})}
              <Button
                size="sm"
                variant="outline"
                onPress={() =>
                  choose({
                    operation: "activate-recommendation",
                    base: b.baseRole,
                  })
                }
              >
                {intl.formatMessage({
                  id: "web.access.review_recommendation",
                  defaultMessage: "Review proposed recommendation",
                  description: "Preview activation of the template's proposed permissions for this base role",
                })}
              </Button>
            </div>
          ))}
        </>
      )}
    </section>
  );
}
