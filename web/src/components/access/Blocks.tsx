import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { api, createRequestClient } from "@/lib/api";
import { resourceKey } from "@/lib/resourceTarget";
import { useInstallation } from "@/lib/useInstallation";
import { policyRead, refusedPolicyRead, usePolicyAdmin, useRoleLibrary } from "./policyQueries";
import { matchesBlock, sameBlock, type BlockOperation, type BlockReview, type BlockRow, type Rule } from "./blockReview";
import { useScopePreview } from "./useScopePreview";
import { publishedCommand, validSelectors } from "./policySelectors";
import { serverRoleLabels } from "./ServerRoleChoices";
import { ServerIdentityDetails } from "./ServerIdentityDetails";
import type { MemberOptions } from "./ServerMembers";
import type { User } from "@/types";
import { Clusters, Namespaces, Servers } from "@/lib/endpoints";
import { KnownResourceField } from "./KnownResourceField";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { useOptionalIntl } from "@/lib/i18n/format";
import {
  type Grant,
  grantOptionKey,
  policyServerKey,
} from "@/lib/serverAccess";
import { GrantEditor } from "./GrantEditor";
import { EditorFooter } from "./EditorFooter";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import { DecisionChanges } from "./DecisionChanges";
import { PolicySubject } from "./PolicySubject";
import { accessMessages as m } from "./accessMessages";
import { grantLabel } from "./actionLabels";
import { AccessSelect } from "./AccessSelect";
import { AccessAccountField, canLookupAccounts, isValidAccount, lookupAccount } from "./AccessAccountField";

type Target = {cluster:string; namespace?:string; name?:string; uid?:string};
interface Selected {
  operation: BlockOperation;
  rule?: BlockRow;
}
function allowed(row:BlockRow, operation:BlockOperation) {
  if (operation === "edit") return row.editable === true;
  if (operation === "rebind") return row.rebindable === true;
  return operation === "remove";
}

function BlockDetails({rule, roles, account, review}: {
  rule: Rule;
  review?: boolean;
  roles?: {id: string; name: string}[];
  account?: {id: number; username: string};
}) {
  const intl = useOptionalIntl();
  const subject = rule.subjectRole
    ? serverRoleLabels(intl, roles ?? []).get(rule.subjectRole) ?? rule.subjectRole
    : account && account.id === rule.subjectUser ? account.username : intl.formatMessage(m.accountNumber, {id: rule.subjectUser});
  return (
    <div className="space-y-1">
      <p>{intl.formatMessage(m.labelDetail, {label: <strong>{subject}</strong>, detail: grantLabel(intl, rule)})}</p>
      <p className="text-xs text-muted">{[rule.cluster, rule.namespace, rule.server].filter(Boolean).join(" / ")}</p>
      {review ? <ServerIdentityDetails uid={rule.serverUid} registrationUid={rule.registrationUid} namespaceUid={rule.namespaceUid}/>
        : <code className="break-all text-xs text-muted">{rule.serverUid ?? rule.namespaceUid}</code>}
    </div>
  );
}

export function Blocks({target}: {target?: Target}) {
  const admin = usePolicyAdmin();
  return admin ? <BlockList key={JSON.stringify([admin.id,target])} target={target} admin={admin}/> : null;
}

function BlockList({target, admin}: {target?:Target; admin:User}) {
  const intl = useOptionalIntl(), qc = useQueryClient();
  const rules = useQuery({
    queryKey: ["access", "blocks",admin.id],
    queryFn: () => api<BlockRow[]>("/access/blocks", { cluster: "local" }),
    ...policyRead(),
  });
  const [edit, setEdit] = useState<Selected>();
  const current = rules.data?.find(row=>row.id===edit?.rule?.id);
  if (edit && (refusedPolicyRead(rules.error) || (edit.rule && !rules.isError &&
      (!current || !allowed(current,edit.operation) || !sameBlock(current,edit.rule))))) setEdit(undefined);
  if (edit)
    return (
      <BlockForm
        key={JSON.stringify([edit.rule?.id, edit.operation])}
        {...edit}
        target={target}
        admin={admin}
        readError={rules.error}
        onCancel={() => setEdit(undefined)}
        onSave={async () => {
          await qc.invalidateQueries({ queryKey: ["access"] });
          setEdit(undefined);
        }}
      />
    );
  const items = rules.isError ? undefined : rules.data?.filter(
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
        {!rules.isError && rules.data && <Button
          size="sm"
          variant="outline"
          onPress={() => setEdit({ operation: "create" })}
        >
          {intl.formatMessage({
            id: "web.access.create_block",
            defaultMessage: "Create Block",
            description: "Open the protected Block editor",
          })}
        </Button>}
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
            {(["edit", "rebind", "remove"] as const).filter(op=>allowed(rule,op)).map((operation) => (
              <Button
                size="sm"
                variant="ghost"
                key={operation}
                onPress={() => setEdit({ rule, operation })}
              >
                {intl.formatMessage(m[operation])}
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

// A saved Block has no permission reference. Check a named option only for
// one unambiguous match, leaving the original selectors intact for preview.
function savedBlockChoice(grants: Grant[], commands: Grant[]) {
  const [saved] = grants;
  const selector = saved?.selectors?.[0];
  if (saved?.action !== "actions.run" || saved.selectors?.length !== 1 || !selector || Object.keys(selector).length !== 3) return grants;
  const key = grantOptionKey(saved);
  const matches = commands.filter(({action, selectors}) => grantOptionKey({action, selectors}) === key);
  return matches.length === 1 ? matches : grants;
}

function BlockForm({
  rule,
  operation,
  target,
  admin,
  readError,
  onCancel,
  onSave,
}: Selected & {
  target?: Target;
  admin: User;
  readError: Error | null;
  onCancel: () => void;
  onSave: () => Promise<void>;
}) {
  const intl = useOptionalIntl();
  const canLookup = canLookupAccounts(admin);
  const remove = operation === "remove";
  const library = useRoleLibrary(admin.id,!remove);
  const installation = useInstallation();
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
  const [editedGrants, setEditedGrants] = useState<Grant[]>();
  const grants = editedGrants ?? (rule ? [{ action: rule.action, selectors: rule.selectors }] : []);
  const commands = library.data?.templateGrants?.filter(publishedCommand) ?? [];
  const [selectedUid,setSelectedUid] = useState(target?.uid);
  const update = operation === "create" || operation === "edit";
  const chooseTarget = operation === "create";
  const clusters = useQuery({queryKey:["clusters"],queryFn:Clusters.list,...policyRead(chooseTarget)});
  const choices = clusters.isError ? [] : (clusters.data?.items ?? []).filter(item =>
    item.name !== "local" || (!installation.isError && installation.data?.localCluster));
  const registered = choices.some(item => item.name === cluster);
  const namespaces = useQuery({queryKey:["namespaces",cluster], queryFn:({signal}) => Namespaces.list(cluster,signal),
    ...policyRead(chooseTarget && registered)});
  const knownNamespace = !namespaces.isError && namespaces.data?.namespaces.includes(namespace) === true;
  const servers = useQuery({
    queryKey:["block-target-servers",cluster,namespace],
    queryFn:({signal}) => Servers.list(namespace,cluster,signal),
    ...policyRead((chooseTarget && registered && knownNamespace) || (operation === "rebind" && !!server)),
  });
  const inventory = servers.isError ? [] : servers.data?.items.filter(row=>row.metadata.uid) ?? [];
  const liveUid = inventory.find(item=>item.metadata.name===server)?.metadata.uid;
  const uid = operation==="edit" ? rule?.serverUid : liveUid;
  const knownTarget = !!cluster && !!namespace && (!chooseTarget || (registered && knownNamespace)) &&
    (!server || (!!uid && (!chooseTarget || !selectedUid || selectedUid===uid)));
  const resource = {name:server,cluster,namespace,uid};
  const local = useQuery({
    queryKey: [...resourceKey(resource,"members"),"options"],
    queryFn: ({signal}) => createRequestClient(resource).api<MemberOptions>(
      "/servers/"+encodeURIComponent(server)+"/access/members/options",{signal}),
    ...policyRead(!remove && !!uid && !!server && knownTarget && (update || !!rule?.subjectRole)),
  });
  const verified = !local.isError && local.data?.uid===uid && local.data?.management?.view === true ? local.data : undefined;
  const roles = library.isError ? [] : [
    ...(library.data?.roles ?? []),
    ...(verified?.roles.filter(item=>item.serverOnly) ?? []),
    ...(verified?.unassignableLocalRoles ?? []),
  ];
  const labels = serverRoleLabels(intl,roles);
  const currentRole = roles.find(item=>item.id===role);
  const replaceSubject = operation==="rebind" && !!rule?.subjectRole && !!library.data && !library.isError &&
    (!server || !!verified) && !labels.has(rule.subjectRole);
  const subjectReady = role ? !!currentRole : !!selectedId || isValidAccount(person,canLookup);
  const action = library.data?.actions.find(item=>item.id===grants[0]?.action);
  const ready = !readError && (remove || (knownTarget && subjectReady && !library.isError &&
    !!action && grants.length===1 && validSelectors(action,grants[0].selectors)));
  const authority = JSON.stringify([ready, operation, id, rule, cluster, namespace, server, uid, currentRole, person,
    selectedId, role, action, grants]);
  const base = "/access/blocks/" + encodeURIComponent(id);
  const preview = useScopePreview(authority,async () => {
      if (!ready) throw new Error(intl.formatMessage(m.denied));
      const account = operation !== "remove" && canLookup && !role && !selectedId && person.trim()
        ? await lookupAccount(person)
        : undefined;
      const subjectUser = selectedId ?? account?.id ?? (!canLookup && person ? Number(person) : undefined);
      if (operation !== "remove" && !role && (!subjectUser || !Number.isSafeInteger(subjectUser) || subjectUser < 1)) {
        throw new Error(intl.formatMessage(m.denied));
      }
      const body = {operation, rule: operation === "remove" ? undefined : {
        id, cluster, namespace, server: server || undefined, serverUid:chooseTarget ? uid : undefined,
        subjectUser: role ? undefined : subjectUser, subjectRole: role || undefined,
        action: grants[0]?.action, selectors: grants[0]?.selectors,
      }};
      const result = await api<BlockReview>(base + "/preview", {
        cluster: "local",
        method: "POST",
        body,
      });
      if (!matchesBlock(result,operation,rule,body.rule,uid)) throw new Error(intl.formatMessage({
        id:"web.access.block_review_changed", defaultMessage:"The Block or its target changed. Check the latest details and preview again.",
        description:"A Block preview no longer matches the selected subject, action or target",
      }));
      return {...result, body, account};
  });
  const save = useMutation({
    mutationFn: async () => {
      if (!ready || !preview.data?.preview) throw new Error(intl.formatMessage(m.denied));
      return api(base, {
        cluster:"local",method:"PUT",body:{...preview.data.body, preview:preview.data.preview},
      });
    },
    onSuccess:onSave, onError:()=>preview.reset(),
  });
  const locked = !!readError || preview.isPending || save.isPending;
  const duplicateClusterNames = new Set(choices.filter(item=>item.displayName &&
    choices.some(other=>other.name!==item.name && (other.displayName || other.name)===item.displayName))
    .map(item=>item.displayName));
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
      {!impact && !update && !replaceSubject && rule && <BlockDetails rule={rule} roles={roles} />}
      {!impact && (update || replaceSubject) && (
        <fieldset
          disabled={locked}
          className="grid gap-3 sm:grid-cols-2"
        >
          {rule ? <div className="sm:col-span-2"><BlockDetails rule={rule} roles={roles} /></div> : <>
            <KnownResourceField label={intl.formatMessage({id:"web.access.cluster",defaultMessage:"Cluster",description:"Verified workload registration"})}
              value={cluster} options={choices.map(item => ({id:item.name, name:duplicateClusterNames.has(item.displayName)
                ? [item.displayName,item.name].join(" / ") : item.displayName || item.name}))}
              onChange={value => {setCluster(value);setNamespace("");setServer("");setSelectedUid(undefined);}} />
            <KnownResourceField label={intl.formatMessage(m.namespace)} disabled={!registered}
              value={namespace} options={(namespaces.isError ? [] : namespaces.data?.namespaces ?? []).map(ns => ({id:ns,name:ns}))}
              onChange={value => {setNamespace(value);setServer("");setSelectedUid(undefined);}} />
            <KnownResourceField label={intl.formatMessage({id:"web.access.block_server",defaultMessage:"Server",description:"Select a known server or the entire namespace for an access block"})} disabled={!knownNamespace}
              value={server ? (selectedUid ?? uid ?? "") : "*"}
              options={[{id:"*",name:intl.formatMessage({id:"web.access.entire_namespace", defaultMessage:"Entire namespace", description:"Block applies to all servers in the selected namespace"})},
                ...inventory.map(item => ({id:item.metadata.uid!,name:item.metadata.name}))]}
              onChange={value => {
                const next = inventory.find(item=>item.metadata.uid===value);
                setServer(next?.metadata.name ?? "");
                setSelectedUid(next?.metadata.uid);
              }} />
            {server && selectedUid && liveUid !== selectedUid && !servers.isPending && !servers.isError &&
              <p role="alert" className="text-sm text-danger">{intl.formatMessage(m.selectionUnavailable)}</p>}
            {(clusters.isError || namespaces.isError || servers.isError) && <div className="sm:col-span-2" role="alert"><ErrorCard message={(clusters.error ?? namespaces.error ?? servers.error)!.message} /></div>}
          </>}
          <AccessAccountField byName={canLookup} value={person} selectedId={selectedId}
              onChange={(value) => {
                setPerson(value);
                setSelectedId(undefined);
                setRole("");
              }}
          />
          <AccessSelect label={intl.formatMessage(m.roleName)} value={currentRole ? role : ""}
              placeholder={intl.formatMessage(m.none)}
              disabled={locked}
              options={Array.from(labels,([key,name])=>({id:key,name}))}
              onChange={(value) => {
                setRole(value);
                setPerson("");
                setSelectedId(undefined);
              }}
          />
          {update && library.data && !library.isError && (
            <div className="sm:col-span-2">
              <GrantEditor
                single
                disabled={locked}
                actions={library.data.actions}
                templateGrants={commands}
                grants={editedGrants ?? savedBlockChoice(grants, commands)}
                onChange={(next) => setEditedGrants(next.slice(-1))}
              />
            </div>
          )}
        </fieldset>
      )}
      {impact && (
        <ImpactPanel title={intl.formatMessage(m.preview)}>
          <ImpactComparison
            before={impact.before ? <BlockDetails review rule={impact.before} roles={roles} account={preview.data?.account} /> : intl.formatMessage(m.none)}
            after={impact.after ? <BlockDetails review rule={impact.after} roles={roles} account={preview.data?.account} /> : intl.formatMessage(m.none)}
          />
          {impact.future && <p>{intl.formatMessage({
            id:"web.access.block_future",defaultMessage:"This namespace rule covers current and future servers.",
            description:"Scope of a Block that applies to a whole namespace",
          })}</p>}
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
            <details key={policyServerKey(t) + ":" + t.userId}>
              <summary>
                {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.accountNumber,{id:t.userId}),detail:t.uid})}
              </summary>
              <PolicySubject target={t}/>
              <DecisionChanges changes={t.decisions} />
            </details>
          ))}
        </ImpactPanel>
      )}
      <EditorFooter
        ready={!!impact && !save.error}
        destructive={operation === "remove"}
        busy={preview.isPending || save.isPending}
        disabled={!ready}
        error={readError ?? preview.error ?? save.error ?? (remove ? null : library.error ?? local.error ?? (operation==="rebind" ? servers.error : null))}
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
