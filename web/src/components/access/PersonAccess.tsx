import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Chip } from "@heroui/react";
import { Network, Server, Shield } from "lucide-react";
import { ClusterSection } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { AccessRow, SourceBadge } from "./AccessRow";
import { AccessReview, type ReviewItem } from "./AccessReview";
import { Link } from "@tanstack/react-router";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { Grant } from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { RolePermissionDetails } from "./ProjectedGrantPicker";
import { serverRoleLabels } from "./ServerRoleChoices";
import { PersonProfile, type PersonProfileData } from "./PersonProfile";
import { BindingForm } from "./ScopeAccess";
import { panelRoleLabel } from "@/lib/panelRole";

interface Binding {
  roleName: string;
  cluster: string;
  namespace: string;
  registrationUid: string;
  namespaceUid?: string;
  kind: string;
}
interface Member {
  cluster: string;
  namespace: string;
  server: string;
  serverUid: string;
  assignment: { roleIds: string[]; grants: Grant[] };
}
interface Person {
  profile?: PersonProfileData;
  primary: { role: string; source: string };
  bindings: Binding[];
  memberships: Member[];
  roleNames?: Record<string,string>;
  review?: ReviewItem[];
}
export function PersonAccess({
  id,
  name,
  onClose,
}: {
  id: number;
  name?: string;
  onClose: () => void;
}) {
  const intl = useOptionalIntl();
  const queryClient = useQueryClient();
  const [revoking, setRevoking] = useState<Binding>();
  const query = useQuery({
    queryKey: ["access", "people", id],
    queryFn: () => api<Person>(`/access/people/${id}`, { cluster: "local" }),
    refetchInterval: 10_000,
    retry: false,
  });
  const person = query.isError ? undefined : query.data;
  const bindingCurrent =
    !!revoking &&
    person?.bindings.some(
      (b) =>
        b.kind === "workload" &&
        b.roleName === revoking.roleName &&
        b.cluster === revoking.cluster &&
        b.namespace === revoking.namespace &&
        b.registrationUid === revoking.registrationUid &&
        b.namespaceUid === revoking.namespaceUid,
    );
  if (revoking && !bindingCurrent) setRevoking(undefined);
  if (revoking && bindingCurrent) {
    return (
      <BindingForm
        operation="revoke"
        cluster={revoking.cluster}
        namespace={revoking.namespace}
        userId={id}
        username={name}
        role={revoking.roleName}
        roles={[]}
        onCancel={() => setRevoking(undefined)}
        onSave={async () => {
          await queryClient.invalidateQueries({ queryKey: ["access"] });
          setRevoking(undefined);
        }}
      />
    );
  }
  const bindings = person?.bindings.filter(binding => binding.kind === "workload") ?? [];
  const labels = serverRoleLabels(intl, Object.entries(person?.roleNames ?? {}).map(([id, name]) => ({id, name})));
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-xl font-semibold">{intl.formatMessage(m.labelDetail, {label:person?.profile?.username ?? name ?? intl.formatMessage(m.accountNumber,{id}),detail:intl.formatMessage(m.personAccess)})}</h2>
        <Button size="sm" variant="ghost" onPress={onClose}>{intl.formatMessage({
          id:"web.access.back_people", defaultMessage:"Back to users", description:"Return to the account directory",
        })}</Button>
      </header>
      {query.isError ? <div role="alert"><ErrorCard message={query.error.message} onRetry={() => void query.refetch()} /></div>
        : !person ? <LoadingCard message={intl.formatMessage(m.loading)} /> : <>
          {!!person.review?.length && <AccessReview key={id} person={{id,items:person.review}} />}
          {person.profile && <PersonProfile profile={person.profile} />}
          <ClusterSection className="gap-1 space-y-0" headingAs="h3" title={intl.formatMessage(m.panel)} subtitle={intl.formatMessage({
            id:"web.access.person_panel_help",defaultMessage:"This account’s primary role determines what it can do on the panel.",description:"Help for primary role on the person access screen",
          })}>
            <ul className="divide-y divide-border">
              <AccessRow icon={Shield} label={panelRoleLabel(intl,person.primary.role)} badge={<SourceBadge kind="panel" />}>
                <p className="text-xs text-muted">{intl.formatMessage({id:"web.access.person_assignment_method", defaultMessage:"{source, select, sso {Assigned by single sign-on} manual {Assigned on the panel} other {Assigned by {source}}}", description:"How the account received its primary role"}, {source:person.primary.source})}</p>
              </AccessRow>
            </ul>
          </ClusterSection>
          <ClusterSection className="gap-1 space-y-0" headingAs="h3" title={intl.formatMessage(m.scopes)} subtitle={intl.formatMessage({
            id:"web.access.person_scope_help",defaultMessage:"Open a cluster to inspect the role and the access it grants across its servers.",description:"Help for the person's cluster and namespace assignments",
          })}>
            {bindings.length ? <ul className="divide-y divide-border">{bindings.map(b => <AccessRow key={JSON.stringify([b.cluster,b.namespace,b.roleName])}
              icon={Network} label={b.roleName} badge={<SourceBadge kind={b.namespace === "*" ? "cluster" : "namespace"} />}
              actions={<Button size="sm" variant="outline" onPress={() => setRevoking(b)}>{intl.formatMessage(m.remove)}</Button>}>
              <Link className="wrap-anywhere text-sm text-accent hover:underline" to="/clusters/$clusterId" params={{clusterId:b.cluster}}
                search={{tab:"access",ns:b.namespace === "*" ? undefined : b.namespace}}>
                {intl.formatMessage(m.scopeLocation, {
                  cluster: b.cluster,
                  namespace: b.namespace === "*" ? intl.formatMessage(m.clusterWide) : b.namespace,
                })}
              </Link>
              <details className="text-xs text-muted"><summary className="cursor-pointer">{intl.formatMessage({
                id:"web.access.person_scope_identity",defaultMessage:"Scope identity",description:"Expand to inspect the immutable registration and namespace IDs",
              })}</summary><code className="wrap-anywhere">{[b.registrationUid,b.namespaceUid].filter(Boolean).join(" / ")}</code></details>
            </AccessRow>)}</ul> : <p className="text-sm text-muted">{intl.formatMessage({id:"web.access.person_no_scopes",defaultMessage:"No cluster or namespace roles assigned.",description:"Person access empty workload assignments"})}</p>}
          </ClusterSection>
          <ClusterSection className="gap-1 space-y-0" headingAs="h3" title={intl.formatMessage(m.serverAccess)} subtitle={intl.formatMessage({
            id:"web.access.person_server_help",defaultMessage:"These memberships were assigned directly on individual servers.",description:"Explains direct memberships on the person access screen",
          })}>
            {person.memberships.length ? <ul className="divide-y divide-border">{person.memberships.map(member =>
              <AccessRow key={JSON.stringify([member.cluster,member.namespace,member.serverUid])} icon={Server} label={member.server}
                heading={<Link className="text-accent hover:underline" to="/servers/$name" params={{name:member.server}}
                  search={{cluster:member.cluster,ns:member.namespace,access:"members",uid:member.serverUid}}
                  aria-label={[member.cluster,member.namespace,member.server].join(" / ")}>{member.server}</Link>}>
                <p className="wrap-anywhere text-xs text-muted">{intl.formatMessage(m.scopeLocation, {cluster: member.cluster, namespace: member.namespace})}</p>
                {!!member.assignment.roleIds?.length && <div className="flex flex-wrap gap-1">
                  {member.assignment.roleIds.map(role => <Chip key={role} size="sm" variant="soft">{labels.get(role) ?? role}</Chip>)}
                </div>}
                {!!member.assignment.grants?.length && <RolePermissionDetails summary={intl.formatMessage(m.custom)} grants={member.assignment.grants} />}
              </AccessRow>)}</ul> : <p className="text-sm text-muted">{intl.formatMessage({id:"web.access.person_no_servers",defaultMessage:"No direct server memberships.",description:"Person access empty direct memberships"})}</p>}
          </ClusterSection>
        </>}
    </div>
  );
}
