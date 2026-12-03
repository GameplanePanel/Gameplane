import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Card, Button, Input } from "@heroui/react";
import { createRequestClient } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { type ResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { type Grant, describeGrant, grantKey } from "@/lib/serverAccess";
import { DecisionChanges, type Change, type Decision } from "./DecisionChanges";
export { DecisionChanges, type Change, type Decision } from "./DecisionChanges";
import { GrantList } from "./GrantEditor";
import { EditorFooter } from "./ScopeAccess";
import { accessMessages as m } from "./accessMessages";
import { GrantEffects } from "./GrantEffects";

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
  roles: { id: string; name: string }[];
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
  if (opts.isError || members.isError)
    return <p role="alert">{(opts.error ?? members.error)?.message}</p>;
  if (!uid || !namespace || (opts.data && opts.data.uid !== uid)) return <p role="alert">{intl.formatMessage(m.denied)}</p>;
  if (!opts.data) return <p>{intl.formatMessage(m.loading)}</p>;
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
      <Card className="space-y-2 p-4">
        <div className="flex items-center justify-between gap-3">
          <h3 className="font-semibold">{intl.formatMessage(m.list)}</h3>
          {options.management?.invite && (
            <Button
              size="sm"
              onPress={() => setEditing({ operation: "invite" })}
            >
              {intl.formatMessage(m.invite)}
            </Button>
          )}
        </div>
        {members.data?.map((member) => (
          <article
            className="flex flex-wrap items-start justify-between gap-2 border-t border-border py-2"
            key={member.userId}
          >
            <div>
              <strong>{member.username}</strong>
              {!!member.assignment?.roleIds?.length && (
                <p className="text-sm">
                  {member.assignment.roleIds
                    .map(
                      (id) =>
                        options.roles.find((r) => r.id === id)?.name ?? id,
                    )
                    .join(", ")}
                </p>
              )}
              {!!member.assignment?.grants?.length && (
                <GrantList grants={member.assignment.grants} />
              )}
            </div>
            {member.assignment && (
              <div className="flex gap-2">
                {options.management?.edit && (
                  <Button
                    size="sm"
                    variant="outline"
                    onPress={() => setEditing({ operation: "edit", member })}
                  >
                    {intl.formatMessage(m.edit)}
                  </Button>
                )}
                {options.management?.remove && (
                  <Button
                    size="sm"
                    variant="ghost"
                    onPress={() => setEditing({ operation: "remove", member })}
                  >
                    {intl.formatMessage(m.remove)}
                  </Button>
                )}
              </div>
            )}
          </article>
        ))}
        {members.data?.length === 0 && (
          <p className="text-sm text-muted">{intl.formatMessage(m.none)}</p>
        )}
      </Card>
      {options.owner && (
        <Card className="space-y-2 p-4">
          <h3 className="font-semibold">
            {intl.formatMessage({
              id: "web.access.owner",
              defaultMessage: "Owner",
              description: "Owner of this verified server",
            })}
          </h3>
          <p>
            {[options.owner.username, options.owner.scope].join(" · ")}
          </p>
        </Card>
      )}
      {options.inherited && (
        <Card className="space-y-2 p-4">
          <h3 className="font-semibold">{intl.formatMessage(m.inherited)}</h3>
          {options.inherited.map((row, i) => (
            <p key={i}>
              {[row.username,row.role,row.scope].join(" · ")}
            </p>
          ))}
          {!options.inherited.length && <p>{intl.formatMessage(m.none)}</p>}
        </Card>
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
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">
        {intl.formatMessage(
          operation === "invite"
            ? m.invite
            : operation === "edit"
              ? m.edit
              : m.remove,
        )}
      </h3>
      <p className="font-mono text-xs">
        {[target.cluster, target.namespace, target.name, target.uid].join(
          " / ",
        )}
      </p>
      <fieldset disabled={preview.isPending || !!p} className="space-y-3">
        {id ? (
          <p>{member?.username ?? intl.formatMessage(m.accountNumber, {id})}</p>
        ) : (
          <label className="block text-sm">
            {intl.formatMessage(m.username)}
            <Input
              value={username}
              onChange={(e) => setUsername(e.target.value)}
            />
          </label>
        )}
        {operation !== "remove" && (
          <>
            <div className="flex gap-4">
              {(["named", "custom"] as const).map((k) => (
                <label key={k} className="flex items-center gap-2 text-sm">
                  <input
                    type="radio"
                    checked={mode === k}
                    onChange={() => setMode(k)}
                  />
                  {intl.formatMessage(m[k])}
                </label>
              ))}
            </div>
            {mode === "named" &&
              options.roles.map((r) => (
                <label key={r.id} className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={roles.includes(r.id)}
                    onChange={(e) =>
                      setRoles(
                        e.target.checked
                          ? [...roles, r.id]
                          : roles.filter((id) => id !== r.id),
                      )
                    }
                  />
                  {r.name}
                </label>
              ))}
            {mode === "custom" && (
              <div className="max-h-72 space-y-1 overflow-y-auto">
                {options.grants.map((g, i) => {
                  const key = describeGrant(g),
                    selected = grants.some((v) => describeGrant(v) === key);
                  return (
                    <label
                      key={key}
                      className="flex items-center gap-2 text-xs"
                    >
                      <input
                        type="checkbox"
                        checked={selected}
                        onChange={(e) =>
                          setGrants(
                            e.target.checked
                              ? [...grants, g]
                              : grants.filter((v) => describeGrant(v) !== key),
                          )
                        }
                      />
                      <span>
                        {intl.formatMessage(m.labelDetail, {label:key,detail:options.decisions[i]?.status})}
                      </span>
                    </label>
                  );
                })}
              </div>
            )}
          </>
        )}
      </fieldset>
      {mode === "custom" && !p && <GrantEffects actions={grants.map(g => g.action)} />}
      {p && (
        <>
          <h4 className="font-semibold">{intl.formatMessage(m.preview)}</h4>
          <DecisionChanges changes={p.decisions ?? []} />
        </>
      )}
      <EditorFooter
        ready={ready}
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
