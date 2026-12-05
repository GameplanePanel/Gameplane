import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { api } from "@/lib/api";
import { useMe } from "@/lib/auth";
import { Clusters, Namespaces, Servers } from "@/lib/endpoints";
import { KnownResourceField } from "./KnownResourceField";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { useOptionalIntl } from "@/lib/i18n/format";
import {
  serverRoles,
  roleLibraryKey,
  type Selector,
  type Grant,
} from "@/lib/serverAccess";
import { GrantEditor } from "./GrantEditor";
import { EditorFooter } from "./ScopeAccess";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import { DecisionChanges, type Change } from "./ServerMembers";
import { accessMessages as m } from "./accessMessages";
import { grantLabel } from "./actionLabels";
import { AccessSelect } from "./AccessSelect";
import { AccessAccountField, canLookupAccounts, isValidAccount, lookupAccount } from "./AccessAccountField";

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

function BlockDetails({rule, roles, account}: {
  rule: Rule;
  roles?: {id: string; name: string}[];
  account?: {id: number; username: string};
}) {
  const intl = useOptionalIntl();
  const subject = rule.subjectRole
    ? roles?.find((r) => r.id === rule.subjectRole)?.name ?? rule.subjectRole
    : account && account.id === rule.subjectUser ? account.username : intl.formatMessage(m.accountNumber, {id: rule.subjectUser});
  return (
    <div className="space-y-1">
      <p>{intl.formatMessage(m.labelDetail, {label: <strong>{subject}</strong>, detail: grantLabel(intl, rule)})}</p>
      <p className="text-xs text-muted">{[rule.cluster, rule.namespace, rule.server].filter(Boolean).join(" / ")}</p>
      <code className="break-all text-xs text-muted">{rule.serverUid ?? rule.namespaceUid}</code>
    </div>
  );
}

export function Blocks({
  target,
}: {
  target?: { cluster: string; namespace?: string; name?: string };
}) {
  const intl = useOptionalIntl(),
    qc = useQueryClient(),
    principal = useMe();
  const canLookup = !principal.isError && canLookupAccounts(principal.data);
  const rules = useQuery({
    queryKey: ["access", "blocks"],
    queryFn: () => api<Rule[]>("/access/blocks", { cluster: "local" }),
  });
  const [edit, setEdit] = useState<Selected>();
  if (edit)
    return (
      <BlockForm
        key={JSON.stringify([edit.rule?.id, canLookup])}
        {...edit}
        target={target}
        canLookup={canLookup}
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
          isDisabled={principal.isPending}
          onPress={() => setEdit({ operation: "create" })}
        >
          {intl.formatMessage({
            id: "web.access.create_block",
            defaultMessage: "Create Block",
            description: "Open the protected Block editor",
          })}
        </Button>
      </div>
      <p className="text-sm text-muted">{intl.formatMessage({
        id:"web.access.blocks_help", defaultMessage:"A block denies a specific server action for a person or role, even when another role grants that action.", description:"Purpose and effect of a Block rule",
      })}</p>
      {items?.map((rule) => (
        <article
          key={rule.id}
          className="flex flex-wrap items-center justify-between gap-2 border-t border-border py-2"
        >
          <BlockDetails rule={rule} />
          <div className="flex gap-2">
            {(["edit", "rebind", "remove"] as const).map((operation) => (
              <Button
                size="sm"
                variant="ghost"
                isDisabled={principal.isPending}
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
      {rules.isError && <div role="alert"><ErrorCard message={rules.error.message} onRetry={() => void rules.refetch()} /></div>}
    </Card>
  );
}
function BlockForm({
  rule,
  operation,
  target,
  canLookup,
  onCancel,
  onSave,
}: Selected & {
  target?: { cluster: string; namespace?: string; name?: string };
  canLookup: boolean;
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
    [person, setPerson] = useState(!canLookup && rule?.subjectUser ? String(rule.subjectUser) : ""),
    [selectedId, setSelectedId] = useState(rule?.subjectUser),
    [role, setRole] = useState(rule?.subjectRole ?? "");
  const [grants, setGrants] = useState<Grant[]>(
    rule ? [{ action: rule.action, selectors: rule.selectors }] : [],
  );
  const update = operation === "create" || operation === "edit";
  const chooseTarget = update && !rule;
  const clusters = useQuery({queryKey:["clusters"], queryFn:Clusters.list, enabled:chooseTarget});
  const registered = clusters.data?.items.some(item => item.name === cluster) === true;
  const namespaces = useQuery({queryKey:["namespaces",cluster], queryFn:({signal}) => Namespaces.list(cluster,signal), enabled:chooseTarget && registered});
  const knownNamespace = namespaces.data?.namespaces.includes(namespace) === true;
  const servers = useQuery({queryKey:["block-target-servers",cluster,namespace], queryFn:({signal}) => Servers.list(namespace,cluster,signal), enabled:chooseTarget && registered && knownNamespace});
  const knownTarget = !!rule || (registered && knownNamespace && (!server || servers.data?.items.some(item => item.metadata.name === server)));
  const base = "/access/blocks/" + encodeURIComponent(id);
  const preview = useMutation({
    mutationFn: async () => {
      const account = operation !== "remove" && canLookup && !role && !selectedId && person.trim()
        ? await lookupAccount(person)
        : undefined;
      const subjectUser = selectedId ?? account?.id ?? (!canLookup && person ? Number(person) : undefined);
      if (operation !== "remove" && !role && (!subjectUser || !Number.isSafeInteger(subjectUser) || subjectUser < 1)) {
        throw new Error(intl.formatMessage(m.denied));
      }
      const body = {operation, rule: operation === "remove" ? undefined : {
        id, cluster, namespace, server: server || undefined,
        subjectUser: role ? undefined : subjectUser, subjectRole: role || undefined,
        action: grants[0]?.action, selectors: grants[0]?.selectors,
      }};
      const result = await api<{ preview: string; impact: Impact }>(base + "/preview", {
        cluster: "local",
        method: "POST",
        body,
      });
      return {...result, body, account};
    },
  });
  const save = useMutation({
    mutationFn: () =>
      api(base, {
        cluster: "local",
        method: "PUT",
        body: { ...preview.data!.body, preview: preview.data!.preview },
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
      {!impact && !update && rule && <BlockDetails rule={rule} roles={library.data?.roles} />}
      {!impact && update && (
        <fieldset
          disabled={preview.isPending}
          className="grid gap-3 sm:grid-cols-2"
        >
          {rule ? <div className="sm:col-span-2"><BlockDetails rule={rule} roles={library.data?.roles} /></div> : <>
            <KnownResourceField label={intl.formatMessage({id:"web.access.cluster",defaultMessage:"Cluster",description:"Verified workload registration"})}
              value={cluster} options={(clusters.data?.items ?? []).map(item => ({id:item.name, name:item.displayName || item.name}))}
              onChange={value => {setCluster(value);setNamespace("");setServer("");}} />
            <KnownResourceField label={intl.formatMessage(m.namespace)} disabled={!registered}
              value={namespace} options={(namespaces.data?.namespaces ?? []).map(ns => ({id:ns,name:ns}))}
              onChange={value => {setNamespace(value);setServer("");}} />
            <KnownResourceField label={intl.formatMessage({id:"web.access.block_server",defaultMessage:"Server",description:"Select a known server or the entire namespace for an access block"})} disabled={!knownNamespace}
              value={server || "*"} options={[{id:"*",name:intl.formatMessage({id:"web.access.entire_namespace", defaultMessage:"Entire namespace", description:"Block applies to all servers in the selected namespace"})},
                ...(servers.data?.items ?? []).map(item => ({id:item.metadata.name,name:item.metadata.name}))]}
              onChange={value => setServer(value === "*" ? "" : value)} />
            {(clusters.isError || namespaces.isError || servers.isError) && <div className="sm:col-span-2" role="alert"><ErrorCard message={(clusters.error ?? namespaces.error ?? servers.error)!.message} /></div>}
          </>}
          <AccessAccountField byName={canLookup} value={person} selectedId={selectedId}
              onChange={(value) => {
                setPerson(value);
                setSelectedId(undefined);
                setRole("");
              }}
          />
          <AccessSelect label={intl.formatMessage(m.roleName)} value={role}
              placeholder={intl.formatMessage(m.none)}
              disabled={preview.isPending}
              options={library.data?.roles ?? []}
              onChange={(value) => {
                setRole(value);
                setPerson("");
                setSelectedId(undefined);
              }}
          />
          {library.data && (
            <div className="sm:col-span-2">
              <GrantEditor
                single
                disabled={preview.isPending}
                actions={library.data.actions}
                grants={grants}
                onChange={(next) => setGrants(next.slice(-1))}
              />
            </div>
          )}
        </fieldset>
      )}
      {impact && (
        <ImpactPanel title={intl.formatMessage(m.preview)}>
          <ImpactComparison
            before={impact.before ? <BlockDetails rule={impact.before} roles={library.data?.roles} account={preview.data?.account} /> : intl.formatMessage(m.none)}
            after={impact.after ? <BlockDetails rule={impact.after} roles={library.data?.roles} account={preview.data?.account} /> : intl.formatMessage(m.none)}
          />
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
        </ImpactPanel>
      )}
      <EditorFooter
        ready={!!impact && !save.error}
        destructive={operation === "remove"}
        busy={preview.isPending || save.isPending}
        disabled={
          operation !== "remove" &&
          (!knownTarget || !namespace ||
            !cluster ||
            (!role && !selectedId && !isValidAccount(person, canLookup)) ||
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
