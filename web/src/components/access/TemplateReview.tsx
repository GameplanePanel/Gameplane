import { useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Input } from "@heroui/react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { api } from "@/lib/api";
import { Clusters, Templates } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { Grant, Selector } from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { actionLabel, grantLabel } from "./actionLabels";
import { DecisionChanges, type Change } from "./ServerMembers";
import { EditorFooter } from "./ScopeAccess";

const operations = defineMessages({
  approve: { id: "web.access.proposal_approve", defaultMessage: "Approve proposal", description: "Preview approving the template's declared permissions and roles" },
  reject: { id: "web.access.proposal_reject", defaultMessage: "Reject proposal", description: "Record a decision to reject this template proposal" },
  withdraw: { id: "web.access.proposal_withdraw", defaultMessage: "Withdraw published access", description: "Preview withdrawing publication of this template's access policy" },
  reapprove: { id: "web.access.proposal_reapprove", defaultMessage: "Reapprove permission", description: "Review the current definition of a previously published permission" },
  "publish-permission": { id: "web.access.proposal_publish_permission", defaultMessage: "Publish permission", description: "Preview publication of a single template permission" },
  "publish-role": { id: "web.access.proposal_publish_role", defaultMessage: "Publish role", description: "Preview publication of a template-defined server role" },
  "activate-recommendation": { id: "web.access.review_recommendation", defaultMessage: "Review proposed recommendation", description: "Preview activation of the template's proposed permissions for this base role" },
  "withdraw-recommendation": { id: "web.access.withdraw_recommendation", defaultMessage: "Withdraw active recommendation", description: "Preview withdrawing the currently activated recommendation for this base role" },
  "withdraw-declared": { id: "web.access.withdraw_declared", defaultMessage: "Withdraw approved addition", description: "Preview withdrawing only this base role's declared template permissions" },
});

const effects = defineMessages({
  approve: {id:"web.access.template_approve_effect", defaultMessage:"Publish the template’s permissions and roles, and apply its declared additions to built-in roles. Optional recommendations are reviewed separately.", description:"Effect of approving all template declarations"},
  reject: {id:"web.access.template_reject_effect", defaultMessage:"Record that you declined this proposal. Previously published access stays in effect.", description:"Effect of recording a rejection"},
  withdraw: {id:"web.access.template_withdraw_effect", defaultMessage:"Remove permissions, roles and additions published by this template. The preview shows who loses access.", description:"Effect of withdrawing the published template policy"},
});

const policyMessages = defineMessages({
  permissions: { id: "web.access.published_permissions", defaultMessage: "Published permissions", description: "Template permission definitions currently available for assignments" },
  roles: { id: "web.access.published_roles", defaultMessage: "Published roles", description: "Assignable roles published by this template" },
  additions: { id: "web.access.role_additions", defaultMessage: "Base role additions", description: "Template permissions added to a base server role" },
  recommendations: { id: "web.access.active_recommendations", defaultMessage: "Active recommendations", description: "Recommended permissions explicitly activated for a base role" },
  details: { id: "web.access.definition_details", defaultMessage: "Technical details", description: "Expand to inspect the exact reviewed policy or permission definition" },
  revision: { id: "web.access.approval_revision", defaultMessage: "{permission} (approval {revision})", description: "Show the approval generation for a published permission, including when it is reapproved" },
  decision: { id: "web.access.last_proposal_decision", defaultMessage: "Last decision", description: "Most recent administrator decision about this publication" },
  transport: { id: "web.access.command_transport", defaultMessage: "Command transport", description: "How a proposed template game action reaches the running game" },
  check: { id: "web.access.runtime_check", defaultMessage: "Runtime check", description: "Evaluator check applied when this permission is used" },
  viewField: { id: "web.access.required_field", defaultMessage: "Required visible field", description: "Field the account needs permission to view for this operation" },
  destructive: { id: "web.access.destructive_game_action", defaultMessage: "The template marks this game action as destructive.", description: "Warning on a proposed game command explicitly marked as destructive" },
});
const policyLabels: Record<keyof typeof policyMessages, MessageDescriptor> = policyMessages;

interface Proposal {
  operation: keyof typeof operations;
  id?: string;
  base?: string;
}
interface Definition {
  id: string;
  action: string;
  definition: string;
  meaning: Record<string, unknown>;
  selector?: Selector;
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
  permissions: Record<string, { definition: string; grant: Grant; epoch: number }>;
  declared: Record<string, string[]>;
  activatedRecommendations: Record<string, string[]>;
  roles: Record<string, { displayName: string; permissions: string[] }>;
  lastDecision?: string;
}

function PolicySummary({ policy, title }: { policy: Policy; title: string }) {
  const intl = useOptionalIntl();
  const roleGrants = (roles: Record<string, string[]>) => Object.entries(roles ?? {}).map(([role, permissions]) =>
    intl.formatMessage(m.labelDetail, { label: role, detail: intl.formatList(permissions) }));
  const groups = [
    { label: policyLabels.permissions, values: Object.entries(policy.permissions ?? {}).map(([id, permission]) => {
      const name = intl.formatMessage(policyLabels.revision, { permission: id, revision: permission.epoch });
      const { action, selectors } = permission.grant;
      const detail = grantLabel(intl, { action, selectors: selectors?.map(({ field, actionId, path, mode }) => ({ field, actionId, path, mode })) });
      return intl.formatMessage(m.labelDetail, { label: name, detail });
    }) },
    { label: policyLabels.roles, values: Object.values(policy.roles ?? {}).map(role =>
      intl.formatMessage(m.labelDetail, { label: role.displayName, detail: intl.formatList(role.permissions ?? []) })) },
    { label: policyLabels.additions, values: roleGrants(policy.declared) },
    { label: policyLabels.recommendations, values: roleGrants(policy.activatedRecommendations) },
  ].filter(group => group.values.length);
  return (
    <section className="min-w-0 space-y-3 rounded-lg border border-border p-3">
      <h5 className="font-medium">{title}</h5>
      {groups.length === 0 && <p className="text-sm text-muted">{intl.formatMessage(m.none)}</p>}
      <dl className="space-y-2 text-sm">
        {policy.lastDecision && <div>
          <dt className="text-xs text-muted">{intl.formatMessage(policyLabels.decision)}</dt>
          <dd>{Object.hasOwn(operations, policy.lastDecision)
            ? intl.formatMessage(operations[policy.lastDecision as Proposal["operation"]])
            : policy.lastDecision}</dd>
        </div>}
        {groups.map(({ label, values }) => (
          <div key={label.id}>
            <dt className="text-xs text-muted">{intl.formatMessage(label)}</dt>
            {values.map(value => <dd key={value} className="break-words">{value}</dd>)}
          </div>
        ))}
      </dl>
      <details className="text-xs text-muted">
        <summary className="cursor-pointer">{intl.formatMessage(policyLabels.details)}</summary>
        <pre className="mt-2 max-h-56 overflow-auto">{JSON.stringify(policy, null, 2)}</pre>
      </details>
    </section>
  );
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
  const clusterList = useId(), templateList = useId();
  const registry = useQuery({queryKey: ["clusters"], queryFn: Clusters.list});
  const templates = useQuery({
    queryKey: ["templates", cluster],
    queryFn: ({signal}) => Templates.list(cluster, signal),
    enabled: !!registry.data?.items.some(item => item.name === cluster),
  });
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">
        {intl.formatMessage({
          id: "web.access.template_review",
          defaultMessage: "Review template access",
          description:
            "Review permissions and role proposals from installed templates",
        })}
      </h3>
      <p className="max-w-prose text-sm text-muted">{intl.formatMessage({
        id: "web.access.template_review_help", defaultMessage: "A proposal lists the permissions and roles a game template asks to publish. Choose an installed template to see its request and preview who would be affected before you approve it.", description: "Purpose of template permission proposals and how to review one",
      })}</p>
      <form
        className="grid gap-2 sm:grid-cols-2"
        onChange={() => setLocation(undefined)}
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
            label: [cluster, server && ns, server, name].filter(Boolean).join(" / "),
          });
        }}
      >
        <ClusterField label={intl.formatMessage({
            id: "web.access.cluster",
            defaultMessage: "Cluster",
            description: "Verified workload registration",
          })} hint={intl.formatMessage({id:"web.access.template_cluster_hint", defaultMessage:"Choose the cluster where the template is installed.", description:"Help choosing the cluster for template review"})}>
          <Input
            list={clusterList}
            value={cluster}
            required
            onChange={(e) => { setCluster(e.target.value); setName(""); setServer(""); setNS(""); }}
          />
          <datalist id={clusterList}>{registry.data?.items.map(item => <option key={item.name} value={item.name}>{item.displayName}</option>)}</datalist>
        </ClusterField>
        <ClusterField label={intl.formatMessage({id:"web.access.installed_template", defaultMessage:"Installed template", description:"Installed GameTemplate resource name used for the proposal lookup"})}
          hint={intl.formatMessage({id:"web.access.template_name_hint", defaultMessage:"Choose or enter the template’s installed name.", description:"Help identifying a template on the selected cluster"})}>
          <Input
            list={templateList}
            value={name}
            required
            onChange={(e) => setName(e.target.value)}
          />
          <datalist id={templateList}>{templates.data?.items.map(item => <option key={item.metadata.name} value={item.metadata.name}>{item.spec.displayName}</option>)}</datalist>
        </ClusterField>
        <details className="space-y-2 sm:col-span-2" onToggle={event => {
          if (!event.currentTarget.open && (server || ns)) {
            setServer(""); setNS(""); setLocation(undefined);
          }
        }}>
          <summary className="cursor-pointer text-sm font-medium">{intl.formatMessage({
            id:"web.access.template_server_revision", defaultMessage:"Use a running server’s template revision", description:"Expand optional namespace and server fields to review a server's effective template",
          })}</summary>
          <div className="grid gap-2 sm:grid-cols-2">
            <ClusterField label={intl.formatMessage(m.namespace)}>
              <Input value={ns} required={!!server} onChange={e => setNS(e.target.value)} />
            </ClusterField>
            <ClusterField label={intl.formatMessage({
              id: "web.access.running_server", defaultMessage: "Running server (optional)", description: "Select the server’s effective template revision",
            })}>
              <Input value={server} onChange={e => setServer(e.target.value)} />
            </ClusterField>
          </div>
        </details>
        <Button className="justify-self-start"
          size="sm"
          type="submit"
          isDisabled={!cluster || !name || (!!server && !ns)}
        >
          {intl.formatMessage({
            id: "web.access.open_proposal",
            defaultMessage: "View requested access",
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
  if (data.error) return <ErrorCard message={data.error.message} onRetry={() => void data.refetch()} />;
  if (!data.data) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  const { candidate: c, policy: p } = data.data;
  const hasPublished = [p.permissions, p.roles, p.declared, p.activatedRecommendations].some(group => Object.keys(group ?? {}).length > 0);
  return (
    <section className="space-y-3">
      <h4 className="font-medium">{label}</h4>
      <p className="break-all font-mono text-xs">{c.identity}</p>
      {selected ? (
        <>
          <p className="font-medium">
            {[intl.formatMessage(operations[selected.operation]), selected.id, selected.base]
              .filter(Boolean)
              .join(" / ")}
          </p>
          {preview.data && (
            <>
              <div className="grid gap-3 sm:grid-cols-2">
                {(["before", "after"] as const).map((k) => (
                  <PolicySummary key={k} title={intl.formatMessage(m[k])} policy={preview.data[k]} />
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
          <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
            {(["approve", "reject", "withdraw"] as const).filter(op => op !== "withdraw" || hasPublished).map((op) => (
              <div key={op} className="flex flex-col items-start justify-between gap-3 rounded-lg border border-border p-3">
                <p className="text-sm text-muted">{intl.formatMessage(effects[op])}</p>
                <Button size="sm" variant="outline" onPress={() => choose({ operation: op })}>
                  {intl.formatMessage(operations[op])}
                </Button>
              </div>
            ))}
          </div>
          {c.permissions?.map((a) => (
            <details key={a.id} className="border-t border-border py-2">
              <summary>
                {intl.formatMessage(m.labelDetail, { label: a.id, detail: actionLabel(intl, a.action) })}
              </summary>
              <dl className="my-2 grid gap-2 text-sm sm:grid-cols-2">
                {[
                  { label: m.command, value: a.selector?.actionId }, { label: m.field, value: a.selector?.field },
                  { label: m.path, value: a.selector?.path }, { label: m.pathMode, value: a.selector?.mode },
                  { label: policyLabels.transport, value: a.meaning?.transport },
                  { label: policyLabels.check, value: a.meaning?.check },
                  { label: policyLabels.viewField, value: a.meaning?.viewField },
                  { label: m.prerequisites, value: Array.isArray(a.meaning?.requires)
                    ? intl.formatList(a.meaning.requires.filter((id): id is string => typeof id === "string").map(id => actionLabel(intl, id))) : undefined },
                ].map(({ label, value }) => typeof value === "string" && value.length > 0 && (
                  <div key={label.id}><dt className="text-xs text-muted">{intl.formatMessage(label)}</dt><dd className="break-words">{value}</dd></div>
                ))}
              </dl>
              {a.meaning?.danger === true && <p className="mb-2 text-sm text-warning">{intl.formatMessage(policyLabels.destructive)}</p>}
              <details className="mb-2 text-xs text-muted">
                <summary className="cursor-pointer">{intl.formatMessage(policyLabels.details)}</summary>
                <pre className="mt-2 max-h-56 overflow-auto">{JSON.stringify(a.meaning, null, 2)}</pre>
                <p className="break-all font-mono">{a.definition}</p>
              </details>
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
                {intl.formatMessage(operations[p.permissions?.[a.id] ? "reapprove" : "publish-permission"])}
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
                {intl.formatMessage(operations["publish-role"])}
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
                {intl.formatMessage(operations["withdraw-declared"])}
              </Button>
            </div>
          ))}
          {Object.entries(p.activatedRecommendations ?? {}).map(([base, permissions]) => (
            <div key={base}>
              {intl.formatMessage(m.labelDetail, {label:<strong>{base}</strong>,detail:permissions.join(", ")})}
              <Button size="sm" variant="outline" onPress={() => choose({ operation: "withdraw-recommendation", base })}>
                {intl.formatMessage(operations["withdraw-recommendation"])}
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
                {intl.formatMessage(operations["activate-recommendation"])}
              </Button>
            </div>
          ))}
        </>
      )}
    </section>
  );
}
