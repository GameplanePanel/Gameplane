import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Card, Button, Input } from "@heroui/react";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { type ResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { type Grant, describeGrant, type Selector } from "@/lib/serverAccess";
import { GrantList } from "./GrantEditor";
import { EditorFooter } from "./ScopeAccess";
import { accessMessages as m } from "./accessMessages";

interface Assignment {
  roleIds: string[];
  grants: Grant[];
}
interface Member {
  userId: number;
  username: string;
  assignment?: Assignment;
}
export interface Decision {
  request: { action: string; selector?: Selector };
  status: string;
  missing?: string[];
  grants?: { kind: string; id: string; role?: string; scope?: string }[];
  blocks?: { id: string }[];
}
export interface Change {
  before: Decision;
  after: Decision;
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
const groupKey = (g: Grant) =>
  JSON.stringify([g.action, g.templatePermission ?? null]);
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
    const key = groupKey(g),
      prior = merged.get(key);
    if (!prior)
      merged.set(key, { ...g, selectors: g.selectors && [...g.selectors] });
    else if (g.selectors)
      prior.selectors = [...(prior.selectors ?? []), ...g.selectors];
  }
  return [...merged.values()];
}
export function DecisionChanges({ changes }: { changes: Change[] }) {
  const intl = useOptionalIntl();
  return (
    <div className="max-h-96 space-y-2 overflow-y-auto">
      {changes.map(({ before, after }, i) => (
        <div key={i} className="border-t border-border py-2">
          <strong className="break-words font-mono text-xs">
            {describeGrant({
              action: after.request.action,
              selectors: after.request.selector
                ? [after.request.selector]
                : undefined,
            })}
          </strong>
          <div className="grid grid-cols-2 gap-2">
            {(
              [
                ["before", before],
                ["after", after],
              ] as const
            ).map(([key, d]) => (
              <div key={key} className="text-sm">
                <p>
                  {intl.formatMessage(m[key])} · {d.status}
                </p>
                {d.grants?.map((s, j) => (
                  <p key={j} className="text-xs text-muted">
                    {[s.kind, s.id, s.role, s.scope]
                      .filter(Boolean)
                      .join(" / ")}
                  </p>
                ))}
                {!!d.missing?.length && (
                  <p className="text-xs">
                    {intl.formatMessage(m.prerequisites)} ·{" "}
                    {d.missing.join(", ")}
                  </p>
                )}
                {!!d.blocks?.length && (
                  <p className="text-xs">
                    Block · {d.blocks.map((b) => b.id).join(", ")}
                  </p>
                )}
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}

export function ServerMembers({
  target,
  initialUser,
  reviewId,
  onSaved,
}: {
  target: ResourceTarget;
  initialUser?: number;
  reviewId?: string;
  onSaved?: () => void;
}) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const { cluster, namespace, name, uid } = target;
  const base = "/servers/" + encodeURIComponent(name) + "/access/members",
    query = "?namespace=" + encodeURIComponent(namespace ?? "gameplane-games");
  const keys = resourceKey(target, "members");
  const [editing, setEditing] = useState<
    { operation: Op; member?: Member } | undefined
  >(reviewId ? { operation: "invite" } : undefined);
  const opts = useQuery({
    queryKey: [...keys, "options"],
    queryFn: () => api<MemberOptions>(base + "/options" + query, { cluster }),
    retry: false,
  });
  const members = useQuery({
    queryKey: keys,
    queryFn: () => api<Member[]>(base + query, { cluster }),
    enabled: !!opts.data && opts.data.uid === uid,
  });
  if (opts.isError || members.isError)
    return <p role="alert">{(opts.error ?? members.error)?.message}</p>;
  if (!opts.data) return <p>{intl.formatMessage(m.loading)}</p>;
  if (!uid || opts.data.uid !== uid)
    return <p role="alert">{intl.formatMessage(m.denied)}</p>;
  const options = opts.data;
  if (editing)
    return (
      <MemberEditor
        key={[uid, editing.operation, editing.member?.userId].join("/")}
        {...editing}
        base={base}
        query={query}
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
            {options.owner.username} · {options.owner.scope}
          </p>
        </Card>
      )}
      {options.inherited && (
        <Card className="space-y-2 p-4">
          <h3 className="font-semibold">{intl.formatMessage(m.inherited)}</h3>
          {options.inherited.map((row, i) => (
            <p key={i}>
              {row.username} · {row.role} · {row.scope}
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
  query,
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
  query: string;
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
    mutationFn: () =>
      api<MemberImpact>(base + "/preview" + query, {
        method: "POST",
        body,
        cluster: target.cluster,
      }),
  });
  const save = useMutation({
    mutationFn: () =>
      api(base + (operation === "invite" ? "" : "/" + member!.userId) + query, {
        method:
          operation === "invite"
            ? "POST"
            : operation === "edit"
              ? "PUT"
              : "DELETE",
        cluster: target.cluster,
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
          <p>{member?.username ?? "#" + id}</p>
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
                        {key} · {options.decisions[i]?.status}
                      </span>
                    </label>
                  );
                })}
              </div>
            )}
          </>
        )}
      </fieldset>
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
