import { useState } from "react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { Shield, UserRound, UserRoundPlus } from "lucide-react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Card, Button, Chip, Input, Radio, RadioGroup } from "@heroui/react";
import { ClusterSection, ClusterField } from "@/components/clusters/ClusterSection";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { createRequestClient } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { type ResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { type Grant, grantKey } from "@/lib/serverAccess";
import { DecisionChanges, type Change, type Decision } from "./DecisionChanges";
export { DecisionChanges, type Change, type Decision } from "./DecisionChanges";
import { GrantList } from "./GrantEditor";
import { EditorFooter } from "./ScopeAccess";
import { accessMessages as m } from "./accessMessages";
import { GrantEffects } from "./GrantEffects";
import { ProjectedGrantPicker } from "./ProjectedGrantPicker";
import { ServerIdentityDetails } from "./ServerIdentityDetails";
import { AccessCheckbox } from "./AccessCheckbox";

const memberMessages = defineMessages({
  title: { id: "web.access.members.title", defaultMessage: "Server Access", description: "Heading for access to one server" },
  directHint: { id: "web.access.members.direct_hint", defaultMessage: "These assignments apply only to this server.", description: "Explains which memberships can be changed here" },
  inheritedHint: { id: "web.access.members.inherited_hint", defaultMessage: "These roles come from cluster or namespace assignments. Manage them in Roles & Permissions on the cluster.", description: "Explains the source and management location of inherited roles" },
  emptyDirect: { id: "web.access.members.empty_direct", defaultMessage: "No members have been assigned directly to this server.", description: "Empty direct server membership list" },
  emptyInherited: { id: "web.access.members.empty_inherited", defaultMessage: "No inherited assignments are visible for this server.", description: "Empty inherited server access list under the viewer's permissions" },
  hiddenDetails: { id: "web.access.members.hidden_details", defaultMessage: "Your role can view this member’s name only.", description: "A member's permissions exceed the viewer's delegation ceiling" },
  inviteHint: { id: "web.access.members.invite_hint", defaultMessage: "Give an existing account access to this server.", description: "Explains the server member invitation form" },
  editTitle: { id: "web.access.members.edit_title", defaultMessage: "Edit member access", description: "Heading for editing a member's direct server assignment" },
  removeTitle: { id: "web.access.members.remove_title", defaultMessage: "Remove member access", description: "Heading for removing a member's direct server assignment" },
  removeHint: { id: "web.access.members.remove_hint", defaultMessage: "Removing the direct assignment preserves any access this account receives through other roles.", description: "Explains what removing a direct server assignment does" },
  method: { id: "web.access.members.method", defaultMessage: "How should this member get access?", description: "Label for choosing roles or individual permissions" },
  roleHint: { id: "web.access.members.role_hint", defaultMessage: "Apply one or more reusable sets of permissions.", description: "Explains the named roles choice" },
  customHint: { id: "web.access.members.custom_hint", defaultMessage: "Choose individual actions for this member.", description: "Explains the custom permissions choice" },
  permissions: { id: "web.access.members.permissions", defaultMessage: "View permissions", description: "Expands the actual permissions in a role or assignment" },
  noRoles: { id: "web.access.members.no_roles", defaultMessage: "You have no assignable roles on this server.", description: "Empty list of server roles within the viewer's permissions" },
  editSelections: { id: "web.access.members.edit_selections", defaultMessage: "Change selection", description: "Return to the server assignment form and discard the previous preview" },
  noChanges: { id: "web.access.members.no_changes", defaultMessage: "No visible permissions change status.", description: "The decisions visible to this reviewer have the same before and after status" },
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
  assignment?: Assignment;
}

export interface MemberOptions {
  uid: string;
  roles: { id: string; name: string; grants?: Grant[] | null }[];
  grants: Grant[];
  decisions: Decision[];
  management?: {
    view: boolean;
    invite: boolean;
    edit: boolean;
    remove: boolean;
  };
  owner?: { username: string; scope: string };
  inherited?: { username: string; role: string; scope: string }[];
}
interface MemberImpact {
  uid: string;
  before: Assignment;
  after: Assignment;
  decisions: Change[];
  preview: string;
}
type Op = "invite" | "edit" | "remove";
function choices(grants: Grant[]) {
  return grants.flatMap((g) =>
    g.selectors?.length
      ? g.selectors.map((s) => ({ ...g, selectors: [s] }))
      : [g],
  );
}
export function groupGrants(items: Grant[]) {
  const merged = new Map<string, Grant>();
  for (const g of items) {
    const key = grantKey(g),
      prior = merged.get(key);
    if (!prior)
      merged.set(key, { ...g, selectors: g.selectors && [...g.selectors] });
    else if (g.selectors)
      prior.selectors = [...(prior.selectors ?? []), ...g.selectors];
  }
  return [...merged.values()];
}

interface ServerMembersProps {
  target: ResourceTarget;
  initialUser?: number;
  reviewId?: string;
  onSaved?: () => void;
}

export function ServerMembers(props: ServerMembersProps) {
  return <ServerMemberPanel key={JSON.stringify(resourceKey(props.target, "members"))} {...props} />;
}

function ServerMemberPanel({target, initialUser, reviewId, onSaved}: ServerMembersProps) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const { namespace, name, uid } = target;
  const base = "/servers/" + encodeURIComponent(name) + "/access/members";
  const request = createRequestClient(target).api;
  const keys = resourceKey(target, "members");
  const [editing, setEditing] = useState<
    { operation: Op; member?: Member } | undefined
  >(reviewId ? { operation: "invite" } : undefined);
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
    enabled: !!uid && !!namespace && !opts.isError && opts.data?.uid === uid,
    retry: false,
    refetchInterval: 5000,
  });
  if (!uid || !namespace || (opts.data && opts.data.uid !== uid)) return <div role="alert"><ErrorCard message={intl.formatMessage(m.denied)} /></div>;
  if (opts.isError) return <div role="alert"><ErrorCard message={opts.error.message} onRetry={() => void opts.refetch()} /></div>;
  if (members.isError) return <div role="alert"><ErrorCard message={members.error.message} onRetry={() => void members.refetch()} /></div>;
  if (!opts.data || members.isPending) return <LoadingCard message={intl.formatMessage(m.loading)} />;
  const options = opts.data;
  if (editing && options.management?.[editing.operation])
    return (
      <MemberEditor
        key={[uid, editing.operation, editing.member?.userId].join("/")}
        {...editing}
        base={base}
        request={request}
        target={target}
        options={options}
        initialUser={initialUser}
        reviewId={reviewId}
        onClose={() => setEditing(undefined)}
        onSaved={async () => {
          await qc.invalidateQueries({ queryKey: resourceKey(target) });
          await qc.invalidateQueries({ queryKey: ["access"] });
          setEditing(undefined);
          onSaved?.();
        }}
      />
    );
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-semibold">{intl.formatMessage(copy.title)}</h2>
        {options.management?.invite && (
          <Button variant="primary" size="sm" onPress={() => setEditing({ operation: "invite" })}>
            <UserRoundPlus aria-hidden className="size-4" />
            {intl.formatMessage(m.invite)}
          </Button>
        )}
      </header>
      <ClusterSection headingAs="h3" title={intl.formatMessage(m.list)} subtitle={intl.formatMessage(copy.directHint)}>
        {options.owner && (
          <div className="flex flex-wrap items-center gap-2 rounded-lg bg-surface-secondary px-3 py-2">
            <Shield aria-hidden className="size-4 shrink-0 text-accent" />
            <strong className="break-all text-sm">{options.owner.username}</strong>
            <Chip size="sm" variant="soft" color="accent">{intl.formatMessage({
              id: "web.access.owner", defaultMessage: "Owner", description: "Owner of this verified server",
            })}</Chip>
          </div>
        )}
        {members.data?.length ? (
          <ul className="divide-y divide-border">
            {members.data.map((member) => (
              <li key={member.userId} aria-label={member.username} className="flex flex-wrap items-start justify-between gap-3 py-3">
                <div className="flex min-w-0 items-start gap-3">
                  <UserRound aria-hidden className="mt-0.5 size-4 shrink-0 text-muted" />
                  <div className="min-w-0 space-y-1">
                    <strong className="break-all text-sm">{member.username}</strong>
                    {!!member.assignment?.roleIds?.length && (
                      <div className="flex flex-wrap gap-1">
                        {member.assignment.roleIds.map((id) => (
                          <Chip key={id} size="sm" variant="soft">
                            {options.roles.find((r) => r.id === id)?.name ?? id}
                          </Chip>
                        ))}
                      </div>
                    )}
                    {!!member.assignment?.grants?.length && (
                      <details className="text-sm">
                        <summary className="cursor-pointer text-muted">{intl.formatMessage(m.custom)}</summary>
                        <GrantList grants={member.assignment.grants} />
                      </details>
                    )}
                    {!member.assignment && <p className="text-xs text-muted">{intl.formatMessage(copy.hiddenDetails)}</p>}
                  </div>
                </div>
                {member.assignment && (
                  <div className="flex gap-2">
                    {options.management?.edit && (
                      <Button size="sm" variant="outline" onPress={() => setEditing({ operation: "edit", member })}>
                        {intl.formatMessage(m.edit)}
                      </Button>
                    )}
                    {options.management?.remove && (
                      <Button size="sm" variant="ghost" onPress={() => setEditing({ operation: "remove", member })}>
                        {intl.formatMessage(m.remove)}
                      </Button>
                    )}
                  </div>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-muted">{intl.formatMessage(copy.emptyDirect)}</p>
        )}
      </ClusterSection>
      {options.inherited && (
        <ClusterSection headingAs="h3" title={intl.formatMessage(m.inherited)} subtitle={intl.formatMessage(copy.inheritedHint)}>
          {options.inherited.length ? (
            <ul className="divide-y divide-border">
              {options.inherited.map((row, i) => (
                <li key={i} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm">
                  <strong className="break-all">{row.username}</strong>
                  <Chip size="sm" variant="soft">{row.role}</Chip>
                  <span className="break-all text-muted">{row.scope}</span>
                </li>
              ))}
            </ul>
          ) : <p className="text-sm text-muted">{intl.formatMessage(copy.emptyInherited)}</p>}
        </ClusterSection>
      )}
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
  const [username, setUsername] = useState(""),
    [roles, setRoles] = useState<string[]>(member?.assignment?.roleIds ?? []);
  const [grants, setGrants] = useState<Grant[]>(
    choices(member?.assignment?.grants ?? []),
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
  const body = {
    ...current,
    operation,
    ...(id ? { userId: id } : { subject: username.trim() }),
    ...(reviewId ? { reviewId } : {}),
  };
  const preview = useMutation({
    mutationFn: async () => {
      const result = await request<MemberImpact>(base + "/preview", {method: "POST", body});
      if (!target.uid || result.uid !== target.uid) throw new Error(intl.formatMessage(m.denied));
      return result;
    },
  });
  const save = useMutation({
    mutationFn: () =>
      request(base + (operation === "invite" ? "" : "/" + member!.userId), {
        method:
          operation === "invite"
            ? "POST"
            : operation === "edit"
              ? "PUT"
              : "DELETE",
        body: { ...body, preview: preview.data!.preview },
      }),
    onSuccess: onSaved,
  });
  const p = preview.data;
  const ready = !!p && p.uid === target.uid && !save.error;
  const account = member?.username ?? (id ? intl.formatMessage(m.accountNumber, {id}) : username.trim());
  const changed = p?.decisions?.filter(({before, after}) => before.status !== after.status) ?? [];
  const unchanged = p?.decisions?.filter(({before, after}) => before.status === after.status) ?? [];
  return (
    <Card className="space-y-4 p-4 sm:p-6">
      <header className="space-y-1">
        <h2 className="text-xl font-semibold">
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
      {!p && <fieldset disabled={preview.isPending} className="min-w-0 space-y-4">
        {id ? (
          <p className="break-all font-medium">{account}</p>
        ) : (
          <ClusterField label={intl.formatMessage(m.username)}>
            <Input
              value={username}
              onChange={(e) => setUsername(e.target.value)}
            />
          </ClusterField>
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
            {mode === "named" && <div className="divide-y divide-border rounded-lg border border-border px-3">
              {options.roles.map((r) => (
                <div key={r.id} className="py-2">
                  <AccessCheckbox selected={roles.includes(r.id)} disabled={preview.isPending}
                    onChange={(checked) => setRoles(checked ? [...roles, r.id] : roles.filter((id) => id !== r.id))}>
                    {r.name}
                  </AccessCheckbox>
                  {r.grants !== undefined && <details className="ml-6 text-xs">
                    <summary className="cursor-pointer text-muted">{intl.formatMessage(copy.permissions)}</summary>
                    <GrantList grants={r.grants} />
                  </details>}
                </div>
              ))}
              {!options.roles.length && <p className="py-3 text-sm text-muted">{intl.formatMessage(copy.noRoles)}</p>}
            </div>}
            {mode === "custom" && (
              <ProjectedGrantPicker options={options.grants} selected={grants} decisions={options.decisions}
                disabled={preview.isPending} onChange={setGrants} />
            )}
          </>
        )}
      </fieldset>}
      {mode === "custom" && !p && operation !== "remove" && <GrantEffects actions={grants.map(g => g.action)} />}
      {p && (
        <section className="space-y-3 border-t border-border pt-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="font-semibold">{intl.formatMessage(m.preview)}</h3>
            {operation !== "remove" && <Button size="sm" variant="ghost" isDisabled={save.isPending}
              onPress={() => { preview.reset(); save.reset(); }}>{intl.formatMessage(copy.editSelections)}</Button>}
          </div>
          <p className="break-all font-medium">{account}</p>
          {!!current.roleIds.length && <p className="text-sm">{intl.formatList(current.roleIds.map(id => options.roles.find(r => r.id === id)?.name ?? id))}</p>}
          {!!current.grants.length && <GrantList grants={current.grants} />}
          {changed.length ? <DecisionChanges changes={changed} />
            : <p className="text-sm text-muted">{intl.formatMessage(copy.noChanges)}</p>}
          {!!unchanged.length && <details className="text-sm">
            <summary className="cursor-pointer text-muted">{intl.formatMessage(copy.otherDecisions, {count: unchanged.length})}</summary>
            <DecisionChanges changes={unchanged} />
          </details>}
        </section>
      )}
      <EditorFooter
        ready={ready}
        destructive={operation === "remove"}
        busy={preview.isPending || save.isPending}
        disabled={
          (!id && !username.trim()) ||
          (operation !== "remove" &&
            !current.roleIds.length &&
            !current.grants.length) ||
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
    </Card>
  );
}
