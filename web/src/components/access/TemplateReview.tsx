import { useState } from "react";
import { hashKey, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { ArrowLeft, ChevronRight, Gamepad2 } from "lucide-react";
import { defineMessage, defineMessages, type MessageDescriptor } from "react-intl";
import { KnownResourceField } from "./KnownResourceField";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { api, APIError } from "@/lib/api";
import { useCurrentCluster } from "@/lib/cluster";
import { Clusters, Namespaces, Servers, Templates } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

import { TemplateAccessDecision, isQuickPermission, quickApprovalMatches, reviewCandidate, type Policy, type Proposal } from "./TemplateAccessDecision";
import { TemplateImpact, confirmation } from "./TemplateImpact";
import { policyRead, refusedPolicyRead, usePolicyAdmin } from "./policyQueries";
import { distinctNames, matchesInstallation, matchesPublication, templatePath, type Installation, type TemplateImpactData, type TemplateSelection } from "./templatePublication";
export type TemplateBrowseLocation = {cluster?: string; template?: string};

const browserCopy = defineMessages({
  title: {id:"web.access.template_access_tab",defaultMessage:"Game Template Roles",description:"Library tab for browsing the roles an installed game template offers"},
  hint: {id:"web.access.template_browse_hint",defaultMessage:"Choose a game to see the roles and permissions its template offers. Some templates do not offer any.",description:"Introduction to browsing game template roles"},
  installed: {id:"web.access.template_browse_installed",defaultMessage:"Installed game templates",description:"List of templates installed in the selected cluster"},
  offersRoles: {id:"web.access.template_browse_offers_roles",defaultMessage:"{count, plural, one {Offers the {names} role} other {Offers # roles, including {names}}}",description:"Named roles declared by this installed game template, regardless of their publication status"},
  offersPermissions: {id:"web.access.template_browse_offers_permissions",defaultMessage:"{count, plural, one {Offers one game permission} other {Offers # game permissions}}",description:"Number of permissions declared by a template that offers no named roles"},
  actions: {id:"web.access.template_browse_actions",defaultMessage:"{count, plural, one {# quick action declared} other {# quick actions declared}}. Open to check which you can publish individually.",description:"Count of declared actions before the protected review identifies eligible choices"},
  reviewActions: {id:"web.access.template_browse_review_actions",defaultMessage:"Review actions",description:"Open an installed game with quick actions and no declared roles or permissions"},
  open: {id:"web.access.template_browse_open",defaultMessage:"View roles",description:"Open one installed game's roles"},
  back: {id:"web.access.template_browse_back",defaultMessage:"Back to games",description:"Return to installed game templates in this cluster"},
  noClusters: {id:"web.access.template_browse_no_clusters",defaultMessage:"No clusters are available to browse.",description:"There are no readable cluster registrations"},
  missingCluster: {id:"web.access.template_browse_missing_cluster",defaultMessage:"This cluster is no longer available. Choose another cluster to browse its games.",description:"A linked or previously selected cluster is missing"},
  empty: {id:"web.access.template_browse_empty",defaultMessage:"No game templates are installed in {cluster}.",description:"The selected cluster returned an empty installed template list"},
  missing: {id:"web.access.template_browse_missing",defaultMessage:"This game template is no longer installed in {cluster}.",description:"A linked or previously selected game template is missing from inventory"},
  advanced: {id:"web.access.template_browse_advanced",defaultMessage:"Use a running server’s template revision",description:"Open the optional lookup of a running server’s effective game template"},
  noNamespaces: {id:"web.access.template_browse_no_namespaces",defaultMessage:"No namespaces are available in this cluster.",description:"Empty namespace list for server template revision lookup"},
  noServers: {id:"web.access.template_browse_no_servers",defaultMessage:"No readable servers in this namespace use this game template.",description:"No compatible servers for an exact template revision"},
  cluster: {id:"web.access.cluster",defaultMessage:"Cluster",description:"Verified workload registration"},
  server: {id:"web.access.running_server",defaultMessage:"Running server",description:"Select the server’s effective template revision"},
});
const browseLabels: Record<keyof typeof browserCopy, MessageDescriptor> = browserCopy;
export const gameTemplateRolesLabel = browserCopy.title;

interface BrowserProps {
  location?: TemplateBrowseLocation;
  onNavigate?: (next: TemplateBrowseLocation) => void;
}

export function TemplateReview(props: BrowserProps) {
  const admin = usePolicyAdmin();
  if (!admin) return null;
  return <TemplateBrowser key={admin.id} {...props} reviewerId={admin.id}/>;
}

function TemplateBrowser({location, onNavigate, reviewerId}: BrowserProps & {reviewerId:number}) {
  const intl = useOptionalIntl();
  const activeCluster = useCurrentCluster();
  const [local, setLocal] = useState<TemplateBrowseLocation>({});
  const selected = location ?? local;
  const choose = onNavigate ?? setLocal;
  const registry = useQuery({queryKey:["clusters"],queryFn:Clusters.list,...policyRead()});
  const choices = (registry.isError ? [] : registry.data?.items ?? []).map(item => ({id:item.name,name:item.displayName || item.name}));
  const clusterName = distinctNames(choices);
  const clusters = choices.map(({id,name}) => ({id,name:clusterName(id,name)}));
  const cluster = selected.cluster ? clusters.find(item => item.id === selected.cluster)
    : clusters.find(item => item.id === activeCluster) ?? clusters[0];
  const templates = useQuery({
    queryKey:["templates",cluster?.id],queryFn:({signal}) => Templates.list(cluster!.id,signal),
    ...policyRead(!!cluster),
  });
  const games = [...(templates.isError ? [] : templates.data?.items ?? [])].sort((a,b) =>
    (a.spec.displayName || a.metadata.name).localeCompare(b.spec.displayName || b.metadata.name,intl.locale) || a.metadata.name.localeCompare(b.metadata.name));
  const gameName = distinctNames(games.map(t => ({id:t.metadata.name,name:t.spec.displayName || t.metadata.name})));
  const game = games.find(item => item.metadata.name === selected.template);
  const returnToGames = () => choose({cluster:cluster?.id});
  const pending = registry.isPending || (cluster && templates.isPending);
  const error = registry.isError ? registry : templates.isError ? templates : undefined;
  return <section className="min-w-0 space-y-4">
    {selected.template && <Button size="sm" variant="ghost" onPress={returnToGames}><ArrowLeft aria-hidden size={15}/>{intl.formatMessage(browseLabels.back)}</Button>}
    <div className="flex flex-wrap items-start justify-between gap-x-8 gap-y-3">
      <div className="min-w-0 flex-1">
        <h2 className="wrap-anywhere text-xl font-semibold">{game ? gameName(game.metadata.name,game.spec.displayName || game.metadata.name) : intl.formatMessage(browseLabels.title)}</h2>
        {game && cluster ? <p className="mt-1 wrap-anywhere text-sm text-muted">{cluster.name}</p>
          : <p className="mt-1 max-w-prose text-sm text-muted">{intl.formatMessage(browseLabels.hint)}</p>}
      </div>
      <div className="w-full sm:w-64">
        <KnownResourceField label={intl.formatMessage(browseLabels.cluster)} value={cluster?.id ?? ""} options={clusters}
          disabled={registry.isError || !clusters.length} onChange={id => choose({cluster:id})} />
      </div>
    </div>
    {error ? <ErrorCard message={error.error!.message} onRetry={() => void error.refetch()}/>
      : pending ? <LoadingCard message={intl.formatMessage(m.loading)}/>
      : !clusters.length ? <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.noClusters)}</p>
      : !cluster ? <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.missingCluster)}</p>
      : selected.template && !game ? <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.missing,{cluster:cluster.name})}</p>
      : game && !game.metadata.uid ? <ErrorCard message={intl.formatMessage(missingInstallation)} onRetry={() => void templates.refetch()}/>
      : game ? <GameRoleDetails key={JSON.stringify([cluster.id,game.metadata.name,game.metadata.uid,game.metadata.generation])}
          cluster={cluster.id} game={game.metadata.name} name={gameName(game.metadata.name,game.spec.displayName || game.metadata.name)} templateUid={game.metadata.uid!} reviewerId={reviewerId} />
      : <Card className="min-w-0 gap-0 p-4 sm:p-5">
        <h3 className="mb-2 text-base font-semibold">{intl.formatMessage(browseLabels.installed)}</h3>
        {games.length ? <ul className="divide-y divide-border">{games.map(template => {
          const id = template.metadata.name;
          const label = gameName(id,template.spec.displayName || id);
          const roles = template.spec.serverAccess?.roles ?? [];
          const permissions = template.spec.serverAccess?.permissions ?? [];
          const actions = template.spec.capabilities?.actions?.length ?? 0;
          const summary = roles.length ? intl.formatMessage(browseLabels.offersRoles,{
            count:roles.length, names:intl.formatList(roles.slice(0,2).map(role => role.displayName)),
          }) : permissions.length ? intl.formatMessage(browseLabels.offersPermissions,{count:permissions.length}) : template.spec.description;
          return <li key={id} aria-label={label}>
            <button type="button" className="flex w-full min-w-0 items-center gap-3 rounded-lg px-1 py-3 text-start hover:bg-surface-secondary focus-visible:outline-2 focus-visible:outline-focus"
              onClick={() => choose({cluster:cluster.id,template:id})}>
              <Gamepad2 aria-hidden size={18} className="shrink-0 text-muted"/>
              <span className="min-w-0 flex-1">
                <strong className="block wrap-anywhere text-sm font-semibold">{label}</strong>
                {summary && <span className="line-clamp-2 wrap-anywhere text-xs text-muted">{summary}</span>}
                {actions > 0 && <span className="block wrap-anywhere text-xs text-muted">{intl.formatMessage(browseLabels.actions,{count:actions})}</span>}
              </span>
              <span className="text-sm font-medium text-accent">{intl.formatMessage(actions && !roles.length && !permissions.length ? browseLabels.reviewActions : browseLabels.open)}</span><ChevronRight aria-hidden size={16} className="shrink-0 text-accent"/>
            </button>
          </li>;
        })}</ul> : <p role="status" className="py-2 text-sm text-muted">{intl.formatMessage(browseLabels.empty,{cluster:cluster.name})}</p>}
      </Card>}
  </section>;
}

function GameRoleDetails({cluster, game, name, templateUid, reviewerId}: {
  cluster:string; game:string; name:string; templateUid:string; reviewerId:number;
}) {
  const intl = useOptionalIntl();
  const [advanced,setAdvanced] = useState(false);
  const [namespace,setNamespace] = useState("");
  const [selected,setSelected] = useState<{name:string; uid:string}>();
  const namespaces = useQuery({
    queryKey:["namespaces",cluster],queryFn:({signal}) => Namespaces.list(cluster,signal),...policyRead(advanced),
  });
  const namespaceOptions = (namespaces.isError ? [] : namespaces.data?.namespaces ?? []).map(id => ({id,name:id}));
  const knownNamespace = !namespaces.isError && namespaceOptions.some(item => item.id === namespace);
  const servers = useQuery({
    queryKey:["template-access-servers",cluster,namespace],queryFn:({signal}) => Servers.list(namespace,cluster,signal),
    ...policyRead(advanced && knownNamespace),
  });
  const matching = (servers.isError ? [] : servers.data?.items ?? []).filter(item => item.spec.templateRef?.name === game && item.metadata.uid);
  const knownServer = matching.find(item => item.metadata.name === selected?.name && item.metadata.uid === selected.uid);
  const showRevision = advanced && knownNamespace && !!knownServer;
  const installation = {cluster,template:game,templateUid};
  const serverOptions = matching.map(item => ({id:item.metadata.name,name:item.metadata.name}));
  return <div className="min-w-0 space-y-3">
    {!advanced && <ReviewProposal label={name} installation={installation} reviewerId={reviewerId}/>}
    <details className="rounded-lg border border-border bg-surface px-3 py-2" onToggle={event => {
      const open = event.currentTarget.open;setAdvanced(open);
      if (!open) {setNamespace("");setSelected(undefined);}
    }}>
      <summary className="cursor-pointer text-sm font-medium">{intl.formatMessage(browseLabels.advanced)}</summary>
      {advanced && <div className="mt-3 space-y-2">
        <div className="grid gap-3 sm:grid-cols-2">
          <KnownResourceField label={intl.formatMessage(m.namespace)} value={knownNamespace ? namespace : ""} options={namespaceOptions}
            disabled={namespaces.isError || !namespaceOptions.length} onChange={id => {setNamespace(id);setSelected(undefined);}}/>
          <KnownResourceField label={intl.formatMessage(browseLabels.server)} value={showRevision ? knownServer.metadata.name : ""} options={serverOptions}
            disabled={!knownNamespace || servers.isError || !serverOptions.length} onChange={id => {
              const uid = matching.find(item => item.metadata.name === id)?.metadata.uid;
              if (uid) setSelected({name:id,uid});
            }}/>
        </div>
        {namespaces.isError ? <ErrorCard message={namespaces.error.message} onRetry={() => void namespaces.refetch()}/>
          : namespaces.isPending ? <p role="status" className="text-sm text-muted">{intl.formatMessage(m.loading)}</p>
          : !namespaceOptions.length ? <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.noNamespaces)}</p>
          : knownNamespace && (servers.isError ? <ErrorCard message={servers.error.message} onRetry={() => void servers.refetch()}/>
            : servers.isPending ? <p role="status" className="text-sm text-muted">{intl.formatMessage(m.loading)}</p>
            : !serverOptions.length && <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.noServers)}</p>)}
      </div>}
    </details>
    {showRevision && <ReviewProposal key={JSON.stringify([namespace,knownServer.metadata.uid])} reviewerId={reviewerId}
      installation={{...installation,server:knownServer.metadata.name,serverUid:knownServer.metadata.uid,namespace}}
      label={[name,namespace,knownServer.metadata.name].join(" / ")}/>}
  </div>;
}

const missingInstallation = defineMessage({
      id:"web.access.template_impact.unverified",defaultMessage:"The panel could not verify this game template. Check its installation before enabling roles.",description:"The selected installation could not supply a verified role declaration",
    });

function ReviewProposal({label, installation, reviewerId}: {label:string; installation:Installation; reviewerId:number}) {
  const intl = useOptionalIntl();
  const [saved, setSaved] = useState(false);
  const path = templatePath(installation);
  const data = useQuery({
    queryKey:["access","template",reviewerId,path], ...policyRead(),
    queryFn:({signal}) => api<TemplateSelection>(path, {cluster:"local", signal}),
  });
  if (data.error || (data.data && !matchesInstallation(installation,data.data))) {
    const message = !data.error || data.error instanceof APIError && data.error.status === 409 ? intl.formatMessage(missingInstallation) : data.error.message;
    return <ErrorCard message={message} onRetry={() => void data.refetch()}/>;
  }
  if (!data.data) return <LoadingCard message={intl.formatMessage(m.loading)}/>;
  return <>
    {saved && <p role="status" className="rounded-lg bg-success/10 px-3 py-2 text-sm">{intl.formatMessage({
      id:"web.access.template_impact.saved",defaultMessage:"Decision saved.",description:"Confirmation that a reviewed template change was applied",
    })}</p>}
    <PublicationDecision key={hashKey([path,data.data])} data={data.data} installation={installation} label={label} setSaved={setSaved}/>
  </>;
}

// Only the selected permission and last decision can change. Treat omitted
// empty maps like the empty objects returned by the publication endpoint.
function otherPolicy(policy: Policy, id: string) {
  return {
    ...policy,
    lastDecision: undefined,
    permissions: Object.fromEntries(Object.entries(policy.permissions ?? {}).filter(([key]) => key !== id)),
    roles: policy.roles ?? {},
    declared: policy.declared ?? {},
    activatedRecommendations: policy.activatedRecommendations ?? {},
  };
}

function matchesDecision(data: TemplateSelection, proposal: Proposal, review: TemplateImpactData) {
  if (!matchesPublication(data,proposal,review)) return false;
  const id = proposal.id;
  if (id && isQuickPermission(id)) {
    const previous = review.before.permissions?.[id];
    const next = review.after.permissions?.[id];
    if (proposal.operation !== (previous ? "reapprove" : "publish-permission")) return false;
    if (previous && (!Number.isSafeInteger(previous.epoch) || previous.epoch <= 0)) return false;
    if (!next || next.grant?.templatePermission || !Number.isSafeInteger(next.epoch) || next.epoch <= (previous?.epoch ?? 0)) return false;
    const choice = reviewCandidate(data.candidate).quickActions?.find(d => d.id === id);
    return !!choice && quickApprovalMatches(data.candidate.identity,choice,next) &&
      hashKey([otherPolicy(review.before,id)]) === hashKey([otherPolicy(review.after,id)]);
  }
  if (!["approve","publish-permission","reapprove"].includes(proposal.operation)) return true;
  const quickChoices = (policy: Policy) => Object.fromEntries(Object.entries(policy.permissions ?? {})
    .filter(([key]) => isQuickPermission(key)));
  return hashKey([quickChoices(review.before)]) === hashKey([quickChoices(review.after)]);
}

// The key above binds the entire interaction to the reviewed revision. A
// delayed result can never become the confirmation for a newer declaration.
function PublicationDecision({data, installation, label, setSaved}: {
  data:TemplateSelection; installation:Installation; label:string; setSaved:(value:boolean) => void;
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const refresh = () => qc.invalidateQueries({queryKey:["access","template"]});
  const preview = useMutation({
    mutationFn:(body:Proposal) => api<TemplateImpactData>(templatePath(installation,data.templateUid,true), {method:"POST",cluster:"local",body}),
    onSuccess:(review, proposal) => {
      if (!matchesDecision(data,proposal,review)) return refresh();
    },
    onError:() => refresh(),
  });
  const save = useMutation({
    mutationFn:(body:Proposal & {preview:string}) => api(templatePath(installation,data.templateUid), {method:"PUT",cluster:"local",body}),
    onError:() => refresh(),
    onSuccess:async () => {
      setSaved(true);
      preview.reset();
      await qc.invalidateQueries({queryKey:["access"]});
    },
  });
  const choose = (proposal:Proposal) => {
    if (save.isPending || preview.isPending) return;
    setSaved(false);
    save.reset();
    preview.mutate(proposal);
  };
  const selected = preview.variables;
  if (!selected && save.isPending) return <LoadingCard message={intl.formatMessage(m.loading)}/>;
  if (!selected) return <TemplateAccessDecision candidate={data.candidate} policy={data.policy} onPreview={choose} installation={installation}/>;
  const busy = preview.isPending || save.isPending;
  const error = save.error ?? preview.error;
  if (refusedPolicyRead(error)) return <ErrorCard message={error!.message} onRetry={() => {preview.reset(); save.reset(); void refresh();}}/>;
  const current = !error && preview.data && matchesDecision(data,selected,preview.data) ? preview.data : undefined;
  const retryMessage = (error instanceof APIError && error.status === 409) || (preview.isSuccess && !error && !current) ? intl.formatMessage({
    id:"web.access.template_impact.stale",defaultMessage:"Access changed while you were reviewing it. Refresh the preview to see the latest changes.",description:"A fresh impact review is required after a conflicting change",
  }) : error?.message;
  const removing = selected.operation.startsWith("withdraw");
  return <section className="min-w-0 space-y-3" aria-label={label}>
    {preview.isPending && <LoadingCard message={intl.formatMessage(m.loading)}/>}
    {current && <TemplateImpact selection={selected} candidate={data.candidate} impact={current}/>}
    {retryMessage && <div role="alert"><ErrorCard message={retryMessage}/></div>}
    <div className="flex flex-wrap justify-end gap-2">
      <Button size="sm" variant="ghost" isDisabled={save.isPending} onPress={() => preview.reset()}>
        {intl.formatMessage(m.cancel)}
      </Button>
      <Button size="sm" variant={current && removing ? "danger" : "primary"} isDisabled={busy} onPress={() => {
        if (current) save.mutate({...selected,preview:current.preview}); else choose(selected);
      }}>{intl.formatMessage(current ? confirmation[selected.operation] : m.preview)}</Button>
    </div>
  </section>;
}
