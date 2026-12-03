import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Input } from "@heroui/react";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import {
  serverRoles,
  roleLibraryKey,
  describeGrant,
  type Selector,
  type Grant,
} from "@/lib/serverAccess";
import { GrantEditor } from "./GrantEditor";
import { EditorFooter } from "./ScopeAccess";
import { DecisionChanges, type Change } from "./ServerMembers";
import { accessMessages as m } from "./accessMessages";

interface Rule {
  id: string;
  cluster: string;
  namespace: string;
  server?: string;
  serverUid?: string;
  registrationUid?: string;
  namespaceUid?: string;
  subjectUser?: number;
  subjectRole?: string;
  action: string;
  selectors?: Selector[];
}
type Op = "create" | "edit" | "remove" | "rebind";
interface Impact {
  before?: Rule;
  after?: Rule;
  partial: boolean;
  future: boolean;
  targets: { uid: string; userId: number; decisions: Change[] }[];
}
interface Selected {
  operation: Op;
  rule?: Rule;
}
export function Blocks({
  target,
}: {
  target?: { cluster: string; namespace?: string; name?: string };
}) {
  const intl = useOptionalIntl(),
    qc = useQueryClient();
  const rules = useQuery({
    queryKey: ["access", "blocks"],
    queryFn: () => api<Rule[]>("/access/blocks", { cluster: "local" }),
  });
  const [edit, setEdit] = useState<Selected>();
  if (edit)
    return (
      <BlockForm
        key={edit.rule?.id ?? "new"}
        {...edit}
        target={target}
        onCancel={() => setEdit(undefined)}
        onSave={async () => {
          await qc.invalidateQueries({ queryKey: ["access"] });
          setEdit(undefined);
        }}
      />
    );
  const items = rules.data?.filter(
    (r) =>
      !target ||
      (r.cluster === target.cluster &&
        r.namespace === target.namespace &&
        (!r.server || r.server === target.name)),
  );
  return (
    <Card className="space-y-3 p-4">
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-semibold">
          {intl.formatMessage({
            id: "web.access.blocks",
            defaultMessage: "Blocks",
            description:
              "Protected exceptions that deny specific server effects",
          })}
        </h3>
        <Button
          size="sm"
          variant="outline"
          onPress={() => setEdit({ operation: "create" })}
        >
          {intl.formatMessage({
            id: "web.access.create_block",
            defaultMessage: "Create Block",
            description: "Open the protected Block editor",
          })}
        </Button>
      </div>
      {items?.map((rule) => (
        <article
          key={rule.id}
          className="flex flex-wrap items-center justify-between gap-2 border-t border-border py-2"
        >
          <div>
            {intl.formatMessage(m.labelDetail, {label:<strong>{rule.subjectRole ?? intl.formatMessage(m.accountNumber,{id:rule.subjectUser})}</strong>,detail:describeGrant({action:rule.action,selectors:rule.selectors})})}
            <p className="font-mono text-xs text-muted">
              {[
                rule.cluster,
                rule.namespace,
                rule.server,
                rule.serverUid ?? rule.namespaceUid,
              ]
                .filter(Boolean)
                .join(" / ")}
            </p>
          </div>
          <div className="flex gap-2">
            {(["edit", "rebind", "remove"] as const).map((operation) => (
              <Button
                size="sm"
                variant="ghost"
                key={operation}
                onPress={() => setEdit({ rule, operation })}
              >
                {operation === "rebind"
                  ? intl.formatMessage({
                      id: "web.access.rebind",
                      defaultMessage: "Rebind",
                      description:
                        "Review and bind a stale assignment to a new workload identity",
                    })
                  : intl.formatMessage(m[operation])}
              </Button>
            ))}
          </div>
        </article>
      ))}
      {items?.length === 0 && <p>{intl.formatMessage(m.none)}</p>}
      {rules.isError && <p role="alert">{rules.error.message}</p>}
    </Card>
  );
}
function BlockForm({
  rule,
  operation,
  target,
  onCancel,
  onSave,
}: Selected & {
  target?: { cluster: string; namespace?: string; name?: string };
  onCancel: () => void;
  onSave: () => Promise<void>;
}) {
  const intl = useOptionalIntl();
  const library = useQuery({
    queryKey: roleLibraryKey,
    queryFn: serverRoles.list,
  });
  const [id] = useState(() => rule?.id ?? crypto.randomUUID());
  const [cluster, setCluster] = useState(
      rule?.cluster ?? target?.cluster ?? "",
    ),
    [namespace, setNamespace] = useState(
      rule?.namespace ?? target?.namespace ?? "",
    );
  const [server, setServer] = useState(rule?.server ?? target?.name ?? ""),
    [person, setPerson] = useState(
      rule?.subjectUser ? String(rule.subjectUser) : "",
    ),
    [role, setRole] = useState(rule?.subjectRole ?? "");
  const [grants, setGrants] = useState<Grant[]>(
    rule ? [{ action: rule.action, selectors: rule.selectors }] : [],
  );
  const update = operation === "create" || operation === "edit";
  const candidate = {
    id,
    cluster,
    namespace,
    server: server || undefined,
    subjectUser: person ? Number(person) : undefined,
    subjectRole: role || undefined,
    action: grants[0]?.action,
    selectors: grants[0]?.selectors,
  };
  const body = {
    operation,
    rule: operation === "remove" ? undefined : candidate,
  };
  const base = "/access/blocks/" + encodeURIComponent(id);
  const preview = useMutation({
    mutationFn: () =>
      api<{ preview: string; impact: Impact }>(base + "/preview", {
        cluster: "local",
        method: "POST",
        body,
      }),
  });
  const save = useMutation({
    mutationFn: () =>
      api(base, {
        cluster: "local",
        method: "PUT",
        body: { ...body, preview: preview.data!.preview },
      }),
    onSuccess: onSave,
  });
  const impact = preview.data?.impact;
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">
        {intl.formatMessage({
          id: "web.access.block_policy",
          defaultMessage: "Block policy",
          description:
            "Editor for a protected Block on one server or namespace",
        })}
      </h3>
      {!impact && (
        <fieldset
          disabled={!update || preview.isPending}
          className="grid gap-3 sm:grid-cols-2"
        >
          <label>
            {intl.formatMessage({
              id: "web.access.cluster",
              defaultMessage: "Cluster",
              description: "Verified workload registration",
            })}
            <Input
              value={cluster}
              disabled={!!rule}
              onChange={(e) => setCluster(e.target.value)}
            />
          </label>
          <label>
            {intl.formatMessage(m.namespace)}
            <Input
              value={namespace}
              disabled={!!rule}
              onChange={(e) => setNamespace(e.target.value)}
            />
          </label>
          <label>
            {intl.formatMessage({
              id: "web.access.server_optional",
              defaultMessage: "Server (leave blank for the whole namespace)",
              description:
                "Target for a protected namespace or exact-server Block",
            })}
            <Input
              value={server}
              disabled={!!rule}
              onChange={(e) => setServer(e.target.value)}
            />
          </label>
          <label>
            {intl.formatMessage({
              id: "web.access.account_id",
              defaultMessage: "Account ID",
              description: "Exact account number for the selected person",
            })}
            <Input
              type="number"
              min={1}
              value={person}
              onChange={(e) => {
                setPerson(e.target.value);
                setRole("");
              }}
            />
          </label>
          <label>
            {intl.formatMessage(m.roleName)}
            <select
              className="block w-full rounded border border-border bg-surface p-2"
              value={role}
              onChange={(e) => {
                setRole(e.target.value);
                setPerson("");
              }}
            >
              <option value="">{intl.formatMessage(m.none)}</option>
              {library.data?.roles.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name}
                </option>
              ))}
            </select>
          </label>
          {library.data && (
            <div className="sm:col-span-2">
              <GrantEditor
                actions={library.data.actions}
                grants={grants}
                onChange={(next) => setGrants(next.slice(-1))}
              />
            </div>
          )}
        </fieldset>
      )}
      {impact && (
        <>
          <div className="grid gap-2 sm:grid-cols-2">
            {(["before", "after"] as const).map((k) => (
              <div key={k}>
                <h4>{intl.formatMessage(m[k])}</h4>
                {impact[k] ? (
                  <p>
                    {[
                      impact[k].cluster,
                      impact[k].namespace,
                      impact[k].server,
                      impact[k].serverUid ?? impact[k].namespaceUid,
                      describeGrant({
                        action: impact[k].action,
                        selectors: impact[k].selectors,
                      }),
                    ]
                      .filter(Boolean)
                      .join(" / ")}
                  </p>
                ) : (
                  intl.formatMessage(m.none)
                )}
              </div>
            ))}
          </div>
          {impact.future && <p>{intl.formatMessage(m.future)}</p>}
          {impact.partial && (
            <p>
              {intl.formatMessage({
                id: "web.access.unknown_inventory",
                defaultMessage: "Inventory unavailable. Coverage is unknown.",
                description:
                  "Unavailable cluster inventory in an access review",
              })}
            </p>
          )}
          {impact.targets.map((t) => (
            <details key={t.uid + ":" + t.userId}>
              <summary>
                {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.accountNumber,{id:t.userId}),detail:t.uid})}
              </summary>
              <DecisionChanges changes={t.decisions} />
            </details>
          ))}
        </>
      )}
      <EditorFooter
        ready={!!impact && !save.error}
        busy={preview.isPending || save.isPending}
        disabled={
          operation !== "remove" &&
          (!namespace ||
            !cluster ||
            (!role && !Number(person)) ||
            !grants.length)
        }
        error={preview.error ?? save.error ?? library.error}
        onCancel={onCancel}
        onPreview={() => {
          save.reset();
          preview.mutate();
        }}
        onSave={() => save.mutate()}
      />
    </Card>
  );
}
