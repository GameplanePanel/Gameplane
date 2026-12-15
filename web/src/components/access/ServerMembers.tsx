import { useEffect, useId, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { Shield, UserRound, UserRoundPlus } from "lucide-react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Card, Button, Chip, Radio, RadioGroup } from "@heroui/react";
import { ClusterSection } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { createRequestClient } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { ASSIGNED_SERVERS_ONLY, panelRoleLabel } from "@/lib/panelRole";
import { type ResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { assignmentVersion, expandGrantSelectors, type Grant, groupGrants } from "@/lib/serverAccess";
import { DecisionChanges, type Change, type Decision } from "./DecisionChanges";
export { DecisionChanges, type Change, type Decision } from "./DecisionChanges";
import { GrantList } from "./GrantEditor";
import { EditorFooter } from "./EditorFooter";
import { accessMessages as m } from "./accessMessages";
import { GrantEffects } from "./GrantEffects";
import { ProjectedGrantPicker, RolePermissionDetails } from "./ProjectedGrantPicker";
import { ServerIdentityDetails } from "./ServerIdentityDetails";
import { serverRoleLabels, ServerRoleChoices } from "./ServerRoleChoices";
import { AccessRow, assignmentOrigin, SourceBadge, type InheritedKind } from "./AccessRow";
import { EnrollmentNotice, matchesEnrollment, MemberInviteAccount, type AccountDraft, type Enrollment } from "./MemberInviteAccount";
import { AccountSetupButton } from "./AccountSetup";
import { LocalServerRoles } from "./LocalServerRoles";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";

const memberMessages = defineMessages({
  title: { id: "web.access.members.title", defaultMessage: "Server Access", description: "Heading for access to one server" },
  directHint: { id: "web.access.members.direct_hint", defaultMessage: "These assignments apply only to this server.", description: "Explains which memberships can be changed here" },
  inheritedHint: { id: "web.access.members.inherited_hint", defaultMessage: "These people receive access through roles assigned at the panel, cluster, or namespace level.", description: "Explains the origin of inherited server access" },
  inheritedSeparator: { id: "web.access.members.inherited_separator", defaultMessage: "·", description: "Visual separator between the source, scope and role on an inherited membership row" },
  emptyDirect: { id: "web.access.members.empty_direct", defaultMessage: "No members have been assigned directly to this server.", description: "Empty direct server membership list" },
  emptyInherited: { id: "web.access.members.empty_inherited", defaultMessage: "No inherited assignments are visible for this server.", description: "Empty inherited server access list under the viewer's permissions" },
  hiddenDetails: { id: "web.access.members.hidden_details", defaultMessage: "Your role can view this member’s name only.", description: "A member's permissions exceed the viewer's delegation ceiling" },
  inviteHint: { id: "web.access.members.invite_hint", defaultMessage: "Choose a username and the permissions this member needs on this server.", description: "Explains the server member invitation form" },
  editTitle: { id: "web.access.members.edit_title", defaultMessage: "Edit member access", description: "Heading for editing a member's direct server assignment" },
  removeTitle: { id: "web.access.members.remove_title", defaultMessage: "Remove member access", description: "Heading for removing a member's direct server assignment" },
  removeHint: { id: "web.access.members.remove_hint", defaultMessage: "Removing the direct assignment preserves any access this account receives through other roles.", description: "Explains what removing a direct server assignment does" },
  method: { id: "web.access.members.method", defaultMessage: "How should this member get access?", description: "Label for choosing roles or individual permissions" },
  roleHint: { id: "web.access.members.role_hint", defaultMessage: "Apply one or more reusable sets of permissions.", description: "Explains the named roles choice" },
  customHint: { id: "web.access.members.custom_hint", defaultMessage: "Choose individual actions for this member.", description: "Explains the custom permissions choice" },
  permissions: { id: "web.access.members.permissions", defaultMessage: "View permissions", description: "Expands the actual permissions in a role or assignment" },
  editSelections: { id: "web.access.members.edit_selections", defaultMessage: "Change selection", description: "Return to the server assignment form and discard the previous preview" },
  noChanges: { id: "web.access.members.no_changes", defaultMessage: "No visible permissions change status.", description: "The decisions visible to this reviewer have the same before and after status" },
  previewContext: { id:"web.access.members.preview_context", defaultMessage:"{operation, select, invite {Invite {account} to {server}.} remove {Remove {account}’s direct access on {server}.} other {Change {account}’s direct access on {server}.}}", description:"Account, server and operation that the membership preview covers" },
  noDirectAssignment: { id:"web.access.members.no_direct_assignment", defaultMessage:"No direct assignment", description:"Empty direct assignment on one side of a membership comparison" },
  permissionChanges: { id:"web.access.members.permission_changes", defaultMessage:"Permission changes", description:"Effective permissions whose status changes with the member assignment" },
  effectCount: { id:"web.access.members.effect_count", defaultMessage:"{kind, select, gained {Newly allowed} other {No longer allowed}} ({count, number})", description:"Number of visible permission decisions that gain or lose allowed status" },
  otherDecisions: { id: "web.access.members.other_decisions", defaultMessage: "Permissions with unchanged status ({count})", description: "Expands permission evidence for decisions with the same before and after outcome" },
});
const copy: Record<keyof typeof memberMessages, MessageDescriptor> = memberMessages;

interface Assignment {
  roleIds: string[];
  grants: Grant[];
}
interface Member {
  userId: number;
  username: string;
  editable?: boolean;
  enrollment?: "manual" | "email";
  assignment?: Assignment;
}

export interface MemberOptions {
  uid: string;
  roles: { id: string; name: string; grants?: Grant[] | null; serverOnly?: boolean }[];
  unassignableLocalRoles?: MemberOptions["roles"];
  grants: Grant[];
  decisions: Decision[];
  management?: {
    createRole?: boolean;
    view: boolean;
    invite: boolean;
    edit: boolean;
    remove: boolean;
    listAccounts?: boolean;
    lookupAccounts?: boolean;
    inviteAccounts?: boolean;
    setupLinks?: boolean;
    emailInvites?: boolean;
  };
  owner?: { username: string; scope: string };
  inherited?: { username: string; role: string; roleId?: string; scope: string; kind?: InheritedKind; bindingRole?: string }[];
}
interface MemberImpact {
  account?: {status: "new"} | {status: "existing"; userId: number};
  uid: string;
  before: Assignment;
  after: Assignment;
  decisions: Change[];
  preview: string;
}
type Op = "invite" | "edit" | "remove";

type Inherited = NonNullable<MemberOptions["inherited"]>[number];
const sourceKey = (row: Inherited) => JSON.stringify([row.username, row.kind, row.scope, row.bindingRole, row.role]);

interface ServerMembersProps {
  target: ResourceTarget;
  templateForReview?: string;
  initialUser?: number;
  reviewId?: string;
  onReviewClose?: () => void;
}

export function ServerMembers(props: ServerMembersProps) {
  const key = [...resourceKey(props.target, "members"), props.initialUser, props.reviewId];
  return <ServerMemberPanel key={JSON.stringify(key)} {...props} />;
}

function ServerMemberPanel({target, templateForReview, initialUser, reviewId, onReviewClose}: ServerMembersProps) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const { namespace, name, uid } = target;
  const base = "/servers/" + encodeURIComponent(name) + "/access/members";
  const request = createRequestClient(target).api;
  const keys = resourceKey(target, "members");
  const [selection, setEditing] = useState<
    { operation: Op; member?: Member } | undefined
  >();
  const focusId = useId();
  const listHeading = useRef<HTMLHeadingElement>(null);
  const returnFocusTo = useRef<string | null>(null);
  const actionId = (operation: Op, userId?: number) => `${focusId}-${operation}-${userId ?? ""}`;
  useEffect(() => {
    const id = returnFocusTo.current;
    if (!id || !listHeading.current) return;
    (document.getElementById(id) ?? listHeading.current).focus();
    returnFocusTo.current = null;
  });
  const opts = useQuery({
    queryKey: [...keys, "options"],
    queryFn: ({signal}) => request<MemberOptions>(base + "/options", {signal}),
    enabled: !!uid && !!namespace,
    refetchInterval: 5000,
    retry: false,
  });
  const members = useQuery({
    queryKey: keys,
    queryFn: ({signal}) => request<Member[]>(base, {signal}),
    enabled: !!uid && !!namespace && !opts.isError && opts.data?.uid === uid && !!opts.data?.management?.view,
    retry: false,
    refetchInterval: 5000,
  });
  if (!uid || !namespace || (opts.data && (opts.data.uid !== uid || !opts.data.management?.view))) return <div role="alert"><ErrorCard message={intl.formatMessage(m.denied)} /></div>;
  if (opts.isError) return <div role="alert"><ErrorCard message={opts.error.message} onRetry={() => void opts.refetch()} /></div>;
  if (members.isError) return <div role="alert"><ErrorCard message={members.error.message} onRetry={() => void members.refetch()} /></div>;
  if (!opts.data || members.isPending) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  const options = opts.data;
  const canInvite = options.management?.invite && options.management.lookupAccounts;
  const liveMember = members.data?.find(m => m.userId === (reviewId ? initialUser : selection?.member?.userId));
  const editing = reviewId
    ? {operation:liveMember ? "edit" as const : "invite" as const, member:liveMember}
    : selection;
  const canChange = liveMember?.editable && liveMember.assignment && liveMember.username === editing?.member?.username &&
    JSON.stringify(liveMember.assignment) === JSON.stringify(editing?.member?.assignment);
  const allowed = editing && (editing.operation === "invite" ? canInvite : canChange && options.management?.[editing.operation]);
  if (reviewId && (!initialUser || !allowed)) return <div role="alert"><ErrorCard message={intl.formatMessage(m.denied)} /></div>;
  if (selection && !allowed) setEditing(undefined);
  if (editing && allowed) {
    const closeEditor = () => {
      if (reviewId) { onReviewClose?.(); return; }
      returnFocusTo.current = actionId(editing.operation, editing.member?.userId);
      setEditing(undefined);
    };
    return (
      <MemberEditor
        key={JSON.stringify([uid, editing.operation, editing.member?.userId, editing.member?.username, editing.member?.assignment])}
        {...editing}
        base={base}
        request={request}
        target={target}
        options={options}
        initialUser={initialUser}
        reviewId={reviewId}
        onClose={closeEditor}
        onSaved={async () => {
          await qc.invalidateQueries({ queryKey: resourceKey(target) });
          await qc.invalidateQueries({ queryKey: ["access"] });
          closeEditor();
        }}
      />
    );
  }
  const rolesById = new Map([...options.roles, ...(options.unassignableLocalRoles ?? [])].map(role => [role.id, role]));
  const labels = serverRoleLabels(intl, [...rolesById.values()]);
  const inheritedCounts = new Map<string, number>();
  for (const row of options.inherited ?? []) {
    const key = sourceKey(row);
    inheritedCounts.set(key, (inheritedCounts.get(key) ?? 0) + 1);
  }
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h2 ref={listHeading} tabIndex={-1} className="text-xl font-semibold">{intl.formatMessage(copy.title)}</h2>
        <div className="flex flex-wrap gap-2">
          {templateForReview && <Link className="self-center px-2 py-1 text-sm text-accent hover:underline" to="/users"
            search={{tab:"template-roles",cluster:target.cluster,template:templateForReview}}>
            {intl.formatMessage({id:"web.access.server_review_game_roles",defaultMessage:"Review game template roles",description:"Open this server's installed game template in the role library"})}
          </Link>}
          <LocalServerRoles target={target} options={options} />
          {canInvite && (
            <Button id={actionId("invite")} variant="primary" size="sm" onPress={() => setEditing({ operation: "invite" })}>
              <UserRoundPlus aria-hidden className="size-4" />
              {intl.formatMessage(m.invite)}
            </Button>
          )}
        </div>
      </header>
      <ClusterSection className="gap-1 space-y-0" headingAs="h3" title={intl.formatMessage(m.list)} subtitle={intl.formatMessage(copy.directHint)}>
        <ul className="divide-y divide-border">
          {options.owner && <AccessRow label={options.owner.username} icon={Shield}
            badge={<Chip size="sm" variant="soft" color="accent">{intl.formatMessage({
              id:"web.access.owner", defaultMessage:"Owner", description:"Owner of this verified server",
            })}</Chip>} />}
          {members.data?.map(member => {
            const assignedRoles = (member.assignment?.roleIds ?? []).map(id => rolesById.get(id) ?? {id, name:id, grants:undefined});
            const namedDetails = assignedRoles.flatMap(role => {
              if (!role.grants) return [];
              const label = intl.formatMessage(copy.permissions);
              const summary = assignedRoles.length === 1 ? label : intl.formatMessage(m.labelDetail, {label:labels.get(role.id) ?? role.name, detail:label});
              return [<RolePermissionDetails key={role.id} summary={summary} grants={role.grants} />];
            });
            const custom = member.assignment?.grants;
            return <AccessRow key={member.userId} label={member.username} icon={UserRound}
              actions={member.editable && member.assignment && <>
                {options.management?.edit && <Button id={actionId("edit", member.userId)} size="sm" variant="outline" onPress={() => setEditing({operation:"edit", member})}>{intl.formatMessage(m.edit)}</Button>}
                {options.management?.remove && <Button id={actionId("remove", member.userId)} size="sm" variant="ghost" onPress={() => setEditing({operation:"remove", member})}>{intl.formatMessage(m.remove)}</Button>}
              </>}
              details={custom?.length ? <RolePermissionDetails summary={intl.formatMessage(m.custom)} grants={custom} /> : namedDetails.length ? namedDetails : undefined}>
              {!!assignedRoles.length && <div className="flex flex-wrap gap-1">
                {assignedRoles.map(role => <Chip key={role.id} size="sm" variant="soft">{labels.get(role.id) ?? role.name}</Chip>)}
              </div>}
              {member.assignment && canInvite && options.management?.inviteAccounts && ((member.enrollment === "manual" && options.management.setupLinks) || (member.enrollment === "email" && options.management.emailInvites)) &&
                <AccountSetupButton key={JSON.stringify([member.username,member.enrollment,member.assignment])}
                  target={{id:member.userId, username:member.username, mode:member.enrollment}}
                  renewMember={() => request<Enrollment>(base+"/"+member.userId+"/invitation", {method:"POST"})} />}
              {!member.assignment && <p className="text-xs text-muted">{intl.formatMessage(copy.hiddenDetails)}</p>}
            </AccessRow>;
          })}
        </ul>
        {!options.owner && !members.data?.length && <p className="text-sm text-muted">{intl.formatMessage(copy.emptyDirect)}</p>}
      </ClusterSection>
      {options.inherited && <ClusterSection className="gap-1 space-y-0" headingAs="h3" title={intl.formatMessage(m.inherited)} subtitle={intl.formatMessage(copy.inheritedHint)}>
        {options.inherited.length ? <ul className="divide-y divide-border">
          {options.inherited.map(row => {
            const kind = row.kind ?? (row.scope.endsWith("/*") ? "cluster" : "namespace");
            const separator = intl.formatMessage(copy.inheritedSeparator);
            const source = sourceKey(row);
            const roleName = row.roleId && (inheritedCounts.get(source) ?? 0) > 1
              ? intl.formatMessage(m.labelDetail, {label:row.role, detail:row.roleId}) : row.role;
            return <AccessRow key={JSON.stringify([source,row.roleId])} label={row.username} icon={UserRound}
              badge={<SourceBadge kind={kind} roleName={roleName} />}>
              <p className="wrap-anywhere text-xs text-muted">
                <span>{assignmentOrigin(intl,kind)}</span>
                {kind !== "panel" && <> <span aria-hidden>{separator}</span> <span>{row.scope}</span></>}
                {row.bindingRole && (row.roleId || row.bindingRole !== row.role) && <> <span aria-hidden>{separator}</span> <span>{intl.formatMessage({
                  id:"web.access.members.via_role", defaultMessage:"via {role}", description:"Workload role supplying an inherited server role",
                }, {role:row.bindingRole})}</span></>}
              </p>
            </AccessRow>;
          })}
        </ul> : <p className="text-sm text-muted">{intl.formatMessage(copy.emptyInherited)}</p>}
      </ClusterSection>}
    </div>
  );
}
function MemberEditor({
  operation,
  member,
  initialUser,
  reviewId,
  target,
  options,
  base,
  request,
  onClose,
  onSaved,
}: {
  operation: Op;
  member?: Member;
  initialUser?: number;
  reviewId?: string;
  target: ResourceTarget;
  options: MemberOptions;
  base: string;
  request: ReturnType<typeof createRequestClient>["api"];
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const intl = useOptionalIntl();
  const [draft, setDraft] = useState<AccountDraft>({username: "", email: ""}),
    [roles, setRoles] = useState<string[]>(reviewId ? [] : member?.assignment?.roleIds ?? []);
  const [grants, setGrants] = useState<Grant[]>(
    reviewId ? [] : expandGrantSelectors(member?.assignment?.grants ?? []),
  );
  const [mode, setMode] = useState<"named" | "custom" | "">(
    roles.length ? "named" : grants.length ? "custom" : "",
  );
  const current =
    operation === "remove"
      ? { roleIds: [], grants: [] }
      : {
          roleIds: mode === "named" ? roles : [],
          grants: mode === "custom" ? groupGrants(grants) : [],
        };
  const id = member?.userId ?? initialUser;
  const version = operation === "remove" ? "remove"
    : assignmentVersion(current, options, reviewId ? undefined : member?.assignment);
  const username = draft.username.trim();
  const chosenId = id ?? draft.id;
  const canCreate = operation === "invite" && !chosenId && !reviewId && !!options.management?.inviteAccounts;
  const email = draft.email.trim();
  const lostCreation = draft.create && (!canCreate || (!!email && !options.management?.emailInvites));
  const authority = JSON.stringify([version, draft.create && !email && !!options.management?.setupLinks]);
  const body = {
    ...current,
    operation,
    ...(chosenId ? { userId: chosenId } : { subject: username }),
    ...(draft.create && canCreate && !lostCreation
      ? {newAccount: {role: ASSIGNED_SERVERS_ONLY, ...(email ? {email} : {})}} : {}),
    ...(reviewId ? { reviewId } : {}),
  };
  type Receipt = MemberImpact & {
    body: typeof body; draft: AccountDraft; roles: string[]; grants: Grant[]; mode: string; authority: string;
  };
  const [receipt, setReceipt] = useState<Receipt>();
  const preview = useMutation({
    gcTime: 0,
    mutationFn: async () => {
      const result = await request<MemberImpact>(base + "/preview", {method: "POST", body});
      if (!target.uid || result.uid !== target.uid || !result.preview ||
          (result.account?.status === "new") !== !!body.newAccount) throw new Error(intl.formatMessage(m.denied));
      return {...result, body, draft, roles, grants, mode, authority};
    },
    onSuccess: setReceipt,
  });
  const save = useMutation({
    gcTime: 0,
    mutationFn: () =>
      request<{account: Enrollment} | undefined>(base + (operation === "invite" ? "" : "/" + member!.userId), {
        method:
          operation === "invite"
            ? "POST"
            : operation === "edit"
              ? "PUT"
              : "DELETE",
        body: { ...receipt!.body, preview: receipt!.preview },
      }),
    onSuccess: async () => {
      if (!body.newAccount) await onSaved();
    },
  });
  const retryDelivery = useMutation({
    gcTime: 0,
    mutationFn: (userId: number) => request<Enrollment>(base+"/"+userId+"/invitation", {method:"POST"}),
  });
  // Withdrawing enrollment clears only that choice. A late response for the
  // old draft must never become a confirmation for the new account choice.
  if (lostCreation) setDraft({...draft, create:false, email:""});
  const p = receipt?.draft === draft && receipt.roles === roles && receipt.grants === grants &&
    receipt.mode === mode && receipt.authority === authority && version && !lostCreation ? receipt : undefined;
  if (receipt && !p) setReceipt(undefined);
  const heading = useRef<HTMLHeadingElement>(null);
  const reviewing = !!p;
  useEffect(() => {
    if (!reviewing) heading.current?.focus();
  }, [reviewing]);
  const ready = !!p && p.uid === target.uid && !save.error;
  const account = member?.username ?? (id ? intl.formatMessage(m.accountNumber, {id}) : username.trim());
  const [withdrawn, setWithdrawn] = useState(false);
  const created = save.data?.account;
  const enrolled = retryDelivery.data ?? created;
  if (save.isSuccess && (created || draft.create)) {
    const show = !withdrawn && canCreate && draft.create && created && enrolled &&
      matchesEnrollment(enrolled, created.userId, email ? "email" : "manual") &&
      (enrolled.status === "pending" ||
        (enrolled.status === "manual" ? options.management?.setupLinks : options.management?.emailInvites));
    if (!show && !withdrawn) setWithdrawn(true);
    return <Card className="space-y-4 p-4 sm:p-6">
      <h2 className="break-all text-xl font-semibold">{account}</h2>
      {show ? <EnrollmentNotice account={enrolled} onRetry={() => retryDelivery.mutate(enrolled.userId)} busy={retryDelivery.isPending} />
        : <p role="alert" className="text-sm text-danger">{intl.formatMessage(m.denied)}</p>}
      {show && retryDelivery.error && <p role="alert" className="text-sm text-danger">{retryDelivery.error.message}</p>}
      <Button variant="primary" isDisabled={retryDelivery.isPending} onPress={() => void onSaved()}>
        {intl.formatMessage({id:"web.access.member_invite.done",defaultMessage:"Done",description:"Close the confirmed invitation and return to server access"})}
      </Button>
    </Card>;
  }
  const Container = p ? "div" : Card;
  return (
    <Container className={p ? "min-w-0 space-y-4" : "space-y-4 p-4 sm:p-6"}>
      {!p && <>
        <header className="space-y-1">
          <h2 ref={heading} tabIndex={-1} className="text-xl font-semibold">
            {intl.formatMessage(operation === "invite" ? m.invite : operation === "edit" ? copy.editTitle : copy.removeTitle)}
          </h2>
          {operation === "invite" && <p className="text-sm text-muted">{intl.formatMessage(copy.inviteHint)}</p>}
          {operation === "remove" && <p className="text-sm text-muted">{intl.formatMessage(copy.removeHint)}</p>}
        </header>
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 rounded-lg bg-surface-secondary px-3 py-2 text-sm">
          <strong className="break-all">{target.name}</strong>
          <span className="break-all text-muted">{[target.cluster, target.namespace].join(" / ")}</span>
          <ServerIdentityDetails uid={target.uid} />
        </div>
      </>}
      {!p && <fieldset disabled={preview.isPending || save.isPending} className="min-w-0 space-y-4">
        {id ? (
          <p className="break-all font-medium">{account}</p>
        ) : (
          <MemberInviteAccount value={draft} onChange={setDraft} list={options.management?.listAccounts}
            invite={canCreate} email={options.management?.emailInvites} setup={options.management?.setupLinks} />
        )}
        {operation !== "remove" && (
          <>
            <h3 className="text-sm font-semibold">{intl.formatMessage(copy.method)}</h3>
            <RadioGroup value={mode} onChange={(value) => { if (value === "named" || value === "custom") setMode(value); }}
              aria-label={intl.formatMessage(copy.method)} isDisabled={preview.isPending} className="grid gap-2 sm:grid-cols-2">
              {(["named", "custom"] as const).map((k) => (
                <Radio key={k} value={k} aria-label={intl.formatMessage(m[k])}
                  className="rounded-lg border border-border p-3 data-[selected]:border-accent data-[selected]:bg-accent/5">
                  <Radio.Content className="flex w-full items-start gap-2">
                    <Radio.Control><Radio.Indicator /></Radio.Control>
                    <span>
                      <span className="block text-sm font-semibold">{intl.formatMessage(m[k])}</span>
                      <span className="block text-xs text-muted">{intl.formatMessage(k === "named" ? copy.roleHint : copy.customHint)}</span>
                    </span>
                  </Radio.Content>
                </Radio>
              ))}
            </RadioGroup>
            {mode === "named" && <ServerRoleChoices options={options} selected={roles} disabled={preview.isPending} onChange={setRoles} />}
            {mode === "custom" && (
              <ProjectedGrantPicker options={options.grants} selected={grants} decisions={options.decisions}
                disabled={preview.isPending} onChange={setGrants} />
            )}
          </>
        )}
      </fieldset>}
      {mode === "custom" && !p && operation !== "remove" && <GrantEffects actions={grants.map(g => g.action)} />}
      {p && <ImpactPanel title={intl.formatMessage(m.preview)} subtitle={intl.formatMessage(copy.previewContext, {operation,account,server:target.name})}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 space-y-1">
            <p className="wrap-anywhere text-sm text-muted">{[target.cluster,target.namespace].join(" / ")}</p>
            <ServerIdentityDetails uid={p.uid} />
          </div>
          {operation !== "remove" && <Button size="sm" variant="outline" isDisabled={save.isPending}
            onPress={() => { setReceipt(undefined); preview.reset(); save.reset(); }}>{intl.formatMessage(copy.editSelections)}</Button>}
        </div>
        {p.account?.status === "new" && p.body.newAccount && <>
          <p className="text-sm">{panelRoleLabel(intl,p.body.newAccount.role)}</p>
          {p.body.newAccount.email && <p className="break-all text-sm">{p.body.newAccount.email}</p>}
          {!p.body.newAccount.email && !options.management?.setupLinks && <p className="text-sm text-muted">{intl.formatMessage(m.pendingInvitation)}</p>}
        </>}
        <ImpactComparison before={<AssignmentSummary assignment={p.before ?? member?.assignment} options={options} />}
          after={<AssignmentSummary assignment={p.after ?? current} options={options} />} />
        <MemberDecisionSummary changes={p.decisions ?? []} />
      </ImpactPanel>}
      <EditorFooter
        ready={ready}
        destructive={operation === "remove"}
        busy={preview.isPending || save.isPending}
        disabled={
          lostCreation || (!id && !username.trim()) ||
          !version ||
          (!!p && p.uid !== target.uid)
        }
        error={save.error ?? preview.error}
        onCancel={onClose}
        onPreview={() => {
          save.reset();
          preview.mutate();
        }}
        onSave={() => save.mutate()}
      />
    </Container>
  );
}

function AssignmentSummary({assignment, options}: {assignment?: Assignment; options: MemberOptions}) {
  const intl = useOptionalIntl();
  const roles = assignment?.roleIds ?? [];
  const grants = assignment?.grants ?? [];
  if (!roles.length && !grants.length) return <p className="text-sm text-muted">{intl.formatMessage(copy.noDirectAssignment)}</p>;
  const labels = serverRoleLabels(intl, [...options.roles,...(options.unassignableLocalRoles ?? [])]);
  return <div className="min-w-0 space-y-2">
    {roles.length > 0 && <div className="flex flex-wrap gap-1">
      {roles.map(id => <Chip key={id} size="sm" variant="soft" className="h-auto max-w-full whitespace-normal wrap-anywhere">
        {labels.get(id) ?? id}
      </Chip>)}
    </div>}
    {grants.length > 0 && <GrantList grants={grants} />}
  </div>;
}

function MemberDecisionSummary({changes}: {changes: Change[]}) {
  const intl = useOptionalIntl();
  const [showUnchanged, setShowUnchanged] = useState(false);
  const changed = changes.filter(({before,after}) => before.status !== after.status);
  const unchanged = changes.filter(({before,after}) => before.status === after.status);
  const gained = changed.filter(({after}) => after.status === "permitted").length;
  const lost = changed.filter(({before}) => before.status === "permitted").length;
  return <section className="min-w-0 space-y-3">
    <div className="flex flex-wrap items-center gap-2">
      <h3 className="font-semibold">{intl.formatMessage(copy.permissionChanges)}</h3>
      {gained > 0 && <Chip size="sm" variant="soft" color="success">{intl.formatMessage(copy.effectCount,{kind:"gained",count:gained})}</Chip>}
      {lost > 0 && <Chip size="sm" variant="soft" color="danger">{intl.formatMessage(copy.effectCount,{kind:"lost",count:lost})}</Chip>}
    </div>
    {changed.length ? <DecisionChanges changes={changed} /> : <p className="text-sm text-muted">{intl.formatMessage(copy.noChanges)}</p>}
    {unchanged.length > 0 && <details className="min-w-0 rounded-lg border border-border px-3 py-2 text-sm"
      onToggle={event => setShowUnchanged(event.currentTarget.open)}>
      <summary className="cursor-pointer font-medium">{intl.formatMessage(copy.otherDecisions,{count:unchanged.length})}</summary>
      {showUnchanged && <div className="mt-2"><DecisionChanges changes={unchanged} /></div>}
    </details>}
  </section>;
}
