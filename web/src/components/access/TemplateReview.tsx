import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { ArrowLeft, ChevronRight, Gamepad2 } from "lucide-react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { KnownResourceField } from "./KnownResourceField";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { api, APIError } from "@/lib/api";
import { useCurrentCluster } from "@/lib/cluster";
import { Clusters, Namespaces, Servers, Templates } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

import { TemplateAccessDecision, type Candidate, type Policy, type Proposal } from "./TemplateAccessDecision";
import { TemplateImpact, confirmation, type TemplateImpactData } from "./TemplateImpact";
export type TemplateBrowseLocation = {cluster?: string; template?: string};

const browserCopy = defineMessages({
  title: {id:"web.access.template_access_tab",defaultMessage:"Game Template Roles",description:"Library tab for browsing the roles an installed game template offers"},
  hint: {id:"web.access.template_browse_hint",defaultMessage:"Choose a game to see the roles and permissions its template offers. Some templates do not offer any.",description:"Introduction to browsing game template roles"},
  installed: {id:"web.access.template_browse_installed",defaultMessage:"Installed game templates",description:"List of templates installed in the selected cluster"},
  offersRoles: {id:"web.access.template_browse_offers_roles",defaultMessage:"{count, plural, one {Offers the {names} role} other {Offers # roles, including {names}}}",description:"Named roles declared by this installed game template, regardless of their publication status"},
  offersPermissions: {id:"web.access.template_browse_offers_permissions",defaultMessage:"{count, plural, one {Offers one game permission} other {Offers # game permissions}}",description:"Number of permissions declared by a template that offers no named roles"},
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

export function TemplateReview({location, onNavigate}: {
  location?: TemplateBrowseLocation;
  onNavigate?: (next: TemplateBrowseLocation) => void;
}) {
  const intl = useOptionalIntl();
  const activeCluster = useCurrentCluster();
  const [local, setLocal] = useState<TemplateBrowseLocation>({});
  const selected = location ?? local;
  const choose = onNavigate ?? setLocal;
  const registry = useQuery({queryKey:["clusters"],queryFn:Clusters.list});
  const clusters = (registry.data?.items ?? []).map(item => ({id:item.name,name:item.displayName || item.name}));
  const cluster = selected.cluster ? clusters.find(item => item.id === selected.cluster)
    : clusters.find(item => item.id === activeCluster) ?? clusters[0];
  const templates = useQuery({
    queryKey:["templates",cluster?.id],queryFn:({signal}) => Templates.list(cluster!.id,signal),
    enabled:!!cluster && !registry.isError,retry:false,
  });
  const games = [...(templates.data?.items ?? [])].sort((a,b) =>
    (a.spec.displayName || a.metadata.name).localeCompare(b.spec.displayName || b.metadata.name,intl.locale) || a.metadata.name.localeCompare(b.metadata.name));
  const game = games.find(item => item.metadata.name === selected.template);
  const returnToGames = () => choose({cluster:cluster?.id});
  const pending = registry.isPending || (cluster && templates.isPending);
  const error = registry.isError ? registry : templates.isError ? templates : undefined;
  return <section className="min-w-0 space-y-4">
    {selected.template && <Button size="sm" variant="ghost" onPress={returnToGames}><ArrowLeft aria-hidden size={15}/>{intl.formatMessage(browseLabels.back)}</Button>}
    <div className="flex flex-wrap items-start justify-between gap-x-8 gap-y-3">
      <div className="min-w-0 flex-1">
        <h2 className="wrap-anywhere text-xl font-semibold">{game?.spec.displayName || game?.metadata.name || intl.formatMessage(browseLabels.title)}</h2>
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
      : game ? <GameRoleDetails key={JSON.stringify([cluster.id,game.metadata.name,game.metadata.uid,game.metadata.generation])}
          cluster={cluster.id} game={game.metadata.name} name={game.spec.displayName || game.metadata.name} />
      : <Card className="min-w-0 gap-0 p-4 sm:p-5">
        <h3 className="mb-2 text-base font-semibold">{intl.formatMessage(browseLabels.installed)}</h3>
        {games.length ? <ul className="divide-y divide-border">{games.map(template => {
          const id = template.metadata.name;
          const label = template.spec.displayName || id;
          const roles = template.spec.serverAccess?.roles ?? [];
          const permissions = template.spec.serverAccess?.permissions ?? [];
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
              </span>
              <span className="text-sm font-medium text-accent">{intl.formatMessage(browseLabels.open)}</span><ChevronRight aria-hidden size={16} className="shrink-0 text-accent"/>
            </button>
          </li>;
        })}</ul> : <p role="status" className="py-2 text-sm text-muted">{intl.formatMessage(browseLabels.empty,{cluster:cluster.name})}</p>}
      </Card>}
  </section>;
}

function GameRoleDetails({cluster, game, name}: {cluster: string; game: string; name: string}) {
  const intl = useOptionalIntl();
  const [advanced,setAdvanced] = useState(false);
  const [namespace,setNamespace] = useState("");
  const [server,setServer] = useState("");
  const namespaces = useQuery({
    queryKey:["namespaces",cluster],queryFn:({signal}) => Namespaces.list(cluster,signal),enabled:advanced,retry:false,
  });
  const namespaceOptions = (namespaces.data?.namespaces ?? []).map(id => ({id,name:id}));
  const knownNamespace = !namespaces.isError && namespaceOptions.some(item => item.id === namespace);
  const servers = useQuery({
    queryKey:["template-access-servers",cluster,namespace],queryFn:({signal}) => Servers.list(namespace,cluster,signal),
    enabled:advanced && knownNamespace,retry:false,
  });
  const matching = (servers.data?.items ?? []).filter(item => item.spec.templateRef?.name === game);
  const knownServer = !servers.isError && matching.find(item => item.metadata.name === server);
  const showRevision = advanced && knownNamespace && !!knownServer;
  const query = new URLSearchParams({cluster});
  if (showRevision) {query.set("namespace",namespace);query.set("server",server);}
  const path = "/access/templates/" + encodeURIComponent(game) + "?" + query;
  const serverOptions = matching.map(item => ({id:item.metadata.name,name:item.metadata.name}));
  return <div className="min-w-0 space-y-3">
    {!advanced && <ReviewProposal key={path} path={path} label={name} installation={{cluster,template:game}}/>}
    <details className="rounded-lg border border-border bg-surface px-3 py-2" onToggle={event => {
      const open = event.currentTarget.open;setAdvanced(open);
      if (!open) {setNamespace("");setServer("");}
    }}>
      <summary className="cursor-pointer text-sm font-medium">{intl.formatMessage(browseLabels.advanced)}</summary>
      {advanced && <div className="mt-3 space-y-2">
        <div className="grid gap-3 sm:grid-cols-2">
          <KnownResourceField label={intl.formatMessage(m.namespace)} value={knownNamespace ? namespace : ""} options={namespaceOptions}
            disabled={namespaces.isError || !namespaceOptions.length} onChange={id => {setNamespace(id);setServer("");}}/>
          <KnownResourceField label={intl.formatMessage(browseLabels.server)} value={showRevision ? server : ""} options={serverOptions}
            disabled={!knownNamespace || servers.isError || !serverOptions.length} onChange={setServer}/>
        </div>
        {namespaces.isError ? <ErrorCard message={namespaces.error.message} onRetry={() => void namespaces.refetch()}/>
          : namespaces.isPending ? <p role="status" className="text-sm text-muted">{intl.formatMessage(m.loading)}</p>
          : !namespaceOptions.length ? <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.noNamespaces)}</p>
          : knownNamespace && (servers.isError ? <ErrorCard message={servers.error.message} onRetry={() => void servers.refetch()}/>
            : servers.isPending ? <p role="status" className="text-sm text-muted">{intl.formatMessage(m.loading)}</p>
            : !serverOptions.length && <p role="status" className="text-sm text-muted">{intl.formatMessage(browseLabels.noServers)}</p>)}
      </div>}
    </details>
    {showRevision && <ReviewProposal key={JSON.stringify([path,knownServer && knownServer.metadata.uid])} path={path} installation={{cluster,template:game,server,namespace}}
      label={[name,namespace,server].join(" / ")}/>}
  </div>;
}
function ReviewProposal({path, label, installation}: {
  path:string; label:string; installation?:{cluster:string; template:string; namespace?:string; server?:string};
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const [selected, setSelected] = useState<Proposal>();
  const data = useQuery({
    queryKey:["access","template",path], retry:false,
    queryFn:({signal}) => api<{candidate:Candidate; policy:Policy}>(path, {cluster:"local", signal}),
  });
  const preview = useMutation({
    mutationFn:(body:Proposal) => api<TemplateImpactData>(path.replace("?", "/preview?"), {method:"POST",cluster:"local",body}),
  });
  const save = useMutation({
    mutationFn:(body:Proposal & {preview:string}) => api(path, {method:"PUT",cluster:"local",body}),
    onSuccess:async () => {
      await qc.invalidateQueries({queryKey:["access"]});
      preview.reset();
      setSelected(undefined);
    },
  });
  const choose = (proposal:Proposal) => {
    save.reset();
    setSelected(proposal);
    preview.mutate(proposal);
  };
  if (data.error) {
    const message = data.error instanceof APIError && data.error.status === 409 ? intl.formatMessage({
      id:"web.access.template_impact.unverified",defaultMessage:"The panel could not verify this game template. Check its installation before enabling roles.",description:"The selected installation could not supply a verified role declaration",
    }) : data.error.message;
    return <ErrorCard message={message} onRetry={() => void data.refetch()}/>;
  }
  if (!data.data) return <LoadingCard message={intl.formatMessage(m.loading)}/>;
  if (!selected) return <>
    {save.isSuccess && <p role="status" className="rounded-lg bg-success/10 px-3 py-2 text-sm">{intl.formatMessage({
      id:"web.access.template_impact.saved",defaultMessage:"Decision saved.",description:"Confirmation that a reviewed template change was applied",
    })}</p>}
    <TemplateAccessDecision candidate={data.data.candidate} policy={data.data.policy} onPreview={choose} installation={installation}/>
  </>;
  const busy = preview.isPending || save.isPending;
  const current = !save.error && !preview.isError && preview.data?.preview ? preview.data : undefined;
  const error = save.error ?? preview.error;
  const retryMessage = save.error instanceof APIError && save.error.status === 409 ? intl.formatMessage({
    id:"web.access.template_impact.stale",defaultMessage:"Access changed while you were reviewing it. Refresh the preview to see the latest changes.",description:"A fresh impact review is required after a conflicting change",
  }) : error?.message;
  const removing = selected.operation.startsWith("withdraw");
  return <section className="min-w-0 space-y-3" aria-label={label}>
    {preview.isPending && <LoadingCard message={intl.formatMessage(m.loading)}/>}
    {current && <TemplateImpact selection={selected} candidate={data.data.candidate} impact={current}/>}
    {retryMessage && <div role="alert"><ErrorCard message={retryMessage}/></div>}
    <div className="flex flex-wrap justify-end gap-2">
      <Button size="sm" variant="ghost" isDisabled={save.isPending} onPress={() => {preview.reset();setSelected(undefined);}}>
        {intl.formatMessage(m.cancel)}
      </Button>
      <Button size="sm" variant={current && removing ? "danger" : "primary"} isDisabled={busy} onPress={() => {
        if (current) save.mutate({...selected,preview:current.preview}); else choose(selected);
      }}>{intl.formatMessage(current ? confirmation[selected.operation] : m.preview)}</Button>
    </div>
  </section>;
}
