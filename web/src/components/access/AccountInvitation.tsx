import { useState } from "react";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button, Card, Input, Label, ModalBackdrop, ModalBody, ModalContainer, ModalDialog,
  ModalHeading, ModalHeader, Radio, RadioGroup,
} from "@heroui/react";
import { FleetCoverage } from "@/components/FleetScope";
import { InviteUserDialog } from "@/components/ui/admin/InviteUserDialog";
import { useOptionalIntl } from "@/lib/i18n/format";
import { panelRoleLabel } from "@/lib/panelRole";
import { targetKey, targetLabel, useFleetServers, type FleetTarget } from "@/lib/fleet";
import { api, createRequestClient } from "@/lib/api";
import { Users, type UserCreate } from "@/lib/endpoints";
import { errorTextIntl } from "@/lib/errors";
import { assignmentVersion, groupGrants, type Grant } from "@/lib/serverAccess";
import type { Enrollment, InvitationOptions, Role } from "@/types";
import { AccountSetupDialog, type SetupTarget } from "./AccountSetup";
import { GrantEffects } from "./GrantEffects";
import { ProjectedGrantPicker } from "./ProjectedGrantPicker";
import { ServerIdentityDetails } from "./ServerIdentityDetails";
import { KnownResourceField } from "./KnownResourceField";
import { DecisionChanges, type Change } from "./DecisionChanges";
import { ServerRoleChoices } from "./ServerRoleChoices";
import type { MemberOptions } from "./ServerMembers";
import { EditorFooter } from "./EditorFooter";
import { ImpactPanel } from "./ImpactPanel";
import { accessMessages as m } from "./accessMessages";

interface Selection extends FleetTarget {
  roleIds: string[];
  grants: Grant[];
}
interface Impact {
  preview: string;
  targets: {uid: string; decisions: Change[] | null}[];
}
interface Proposal {
  account: UserCreate;
  targets: Selection[];
  access: string;
}
interface Review extends Proposal {
  impact: Impact;
}
interface InvitationProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  roles: string[];
  roleDefinitions?: Role[];
  canInvitePending: boolean;
  canSetInitialPassword: boolean;
}
const path = "/users/invitations";
const serverLabel = (t: FleetTarget) => [t.cluster, t.namespace, t.name].join(" / ");

function useInvitationTargets(targets: Selection[]) {
  const results = useQueries({queries: targets.map(t => ({
    queryKey: ["invitation-options", t.cluster, t.namespace, t.name, t.uid],
    queryFn: ({signal}: {signal: AbortSignal}) => createRequestClient(t, signal).api<MemberOptions>(
      "/servers/" + encodeURIComponent(t.name) + "/access/members/options",
    ),
    enabled: !!t.uid && !!t.namespace && !!t.cluster && !!t.name,
    retry: false,
    refetchInterval: 5_000,
    gcTime: 0,
  }))});
  return results.map((result, index) => {
    const t = targets[index];
    const data = result.data;
    const options = !result.isError && data?.uid === t.uid && data.management?.view && data.management.invite
      ? data : undefined;
    return {pending: result.isPending, options, version: options && assignmentVersion(t, options)};
  });
}

export function AccountInvitation({open, onOpenChange, roles, roleDefinitions, canInvitePending, canSetInitialPassword}: InvitationProps) {
  const intl = useOptionalIntl();
  const client = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [targets, setTargets] = useState<Selection[]>([]);
  const [review, setReview] = useState<Review>();
  const [created, setCreated] = useState<{target: SetupTarget; receipt: Enrollment | null}>();
  const [stale, setStale] = useState(false);
  const options = useQuery({
    queryKey: ["users", "invitation-options"],
    queryFn: ({signal}) => api<InvitationOptions>(path + "/options", {signal}),
    enabled: open && canInvitePending,
    retry: false,
    gcTime: 0,
    refetchInterval: 5_000,
  });
  const delivery = canInvitePending && !options.error && options.data
    ? {emailInvites: options.data.emailInvites, setupLinks: canSetInitialPassword && options.data.setupLinks}
    : null;
  const selections = useInvitationTargets(targets);
  const incomplete = selections.some(s => !s.version);
  const authority = (account: UserCreate) => {
    if (!roles.includes(account.role) || incomplete) return;
    if (account.password ? !canSetInitialPassword : !delivery || (account.email && !delivery.emailInvites)) return;
    const role = roleDefinitions?.find(r => r.name === account.role);
    return JSON.stringify([
      account.password ? "password" : account.email ? "email" : delivery?.setupLinks ? "manual" : "pending",
      role?.permissions, role?.selections, selections.map(s => s.version),
    ]);
  };
  const preview = useMutation({
    gcTime: 0,
    mutationFn: async (proposal: Proposal) => {
      const impact = await api<Impact>(path + "/preview", {
        method: "POST",
        body: {account: proposal.account, targets: proposal.targets},
      });
      if (!impact?.preview || !Array.isArray(impact.targets) || impact.targets.length !== proposal.targets.length ||
          proposal.targets.some((target, index) => impact.targets[index]?.uid !== target.uid)) {
        throw new Error(intl.formatMessage(m.denied));
      }
      return {...proposal, impact};
    },
    onSuccess: receipt => {
      setReview(receipt);
      preview.reset();
    },
  });
  const save = useMutation({
    gcTime: 0,
    mutationFn: (proposal: Proposal | Review) => "impact" in proposal
      ? api<{id: number; account?: Enrollment}>(path, {
          method: "POST", body: {account: proposal.account, targets: proposal.targets, preview: proposal.impact.preview},
        })
      : Users.create(proposal.account),
    onSuccess: (result, proposal) => {
      const {account} = proposal;
      setReview(undefined);
      setTargets([]);
      preview.reset();
      save.reset();
      void client.invalidateQueries({queryKey: ["users"]});
      if (proposal.targets.length) {
        void client.invalidateQueries({queryKey: ["access"]});
        for (const target of proposal.targets) {
          void client.invalidateQueries({queryKey: ["resource", target.cluster, target.namespace, target.name, target.uid, "members"]});
        }
      }
      if (account.password) onOpenChange(false);
      else setCreated({
        target: {id: result?.id, username: account.username, mode: account.email ? "email" : "manual"},
        receipt: result?.account ?? null,
      });
    },
  });
  const busy = save.isPending || preview.isPending;
  if (!open) return null;
  if (created) {
    const {target, receipt} = created;
    const authorized = delivery && (receipt?.status === "pending" ||
      (target.mode === "manual" ? delivery.setupLinks : delivery.emailInvites));
    if (!authorized && receipt) setCreated({target, receipt: null});
    return <AccountSetupDialog target={target} initial={authorized ? receipt : null} onClose={() => onOpenChange(false)} />;
  }
  if (review && !busy && review.access !== authority(review.account)) {
    setReview(undefined);
    setStale(true);
  }
  const error = preview.error ?? save.error;
  return (
    <>
      <InviteUserDialog
        open={!review}
        onOpenChange={onOpenChange}
        roles={roles}
        canInvitePending={canInvitePending}
        canSetInitialPassword={canSetInitialPassword}
        contactFieldsOptional
        disableSubmitUntilValid
        invitationOptions={delivery}
        isLoading={busy}
        selectionIncomplete={incomplete}
        apiError={stale ? intl.formatMessage(m.denied) : error ? errorTextIntl(intl, error)
          : options.error && !delivery ? errorTextIntl(intl, options.error) : undefined}
        setupLabel={!targets.length ? intl.formatMessage({
          id:"web.access.account_setup.send", defaultMessage:"Send invitation", description:"Create a passwordless panel account and issue the invitation.",
        }) : undefined}
        submitLabel={targets.length ? intl.formatMessage(m.preview) : intl.formatMessage({
          id:"web.routes.users.create_user", defaultMessage:"Create user", description:"Users: submit button label in the invite-user dialog",
        })}
        extraContent={adding ? (
          <TargetPicker targets={targets} selections={selections} disabled={busy}
            onChange={next => { setTargets(next); setStale(false); }} />
        ) : (
          <Button size="sm" variant="outline" isDisabled={busy} onPress={() => setAdding(true)}>
            {intl.formatMessage({
              id:"web.access.add_server", defaultMessage:"Add server access",
              description:"Add optional direct server grants to the invitation",
            })}
          </Button>
        )}
        onInvite={(username, displayName, email, password, role) => {
          if (busy || !role) return;
          const account = {username, displayName: displayName || undefined, email: email || undefined, password: password || undefined, role};
          const access = authority(account);
          if (!access) return;
          setStale(false);
          const proposal: Proposal = {account, access, targets: targets.map(t => ({...t, grants: groupGrants(t.grants)}))};
          if (targets.length) preview.mutate(proposal);
          else save.mutate(proposal);
        }}
      />
      {review && (
        <ModalBackdrop
          isOpen onOpenChange={next => {
            if (!next && !busy) { setReview(undefined); save.reset(); preview.reset(); }
          }}
          isDismissable={!busy} isKeyboardDismissDisabled={busy}
        >
          <ModalContainer>
            <ModalDialog className="max-w-2xl">
              <ModalHeader>
                <ModalHeading>{intl.formatMessage(m.preview)}</ModalHeading>
              </ModalHeader>
              <ModalBody className="space-y-3">
                <ImpactPanel title={intl.formatMessage(m.labelDetail, {
                  label: review.account.username,
                  detail: panelRoleLabel(intl, review.account.role),
                })}>
                  {!review.account.password && (review.account.email
                    ? <p className="break-all text-sm">{review.account.email}</p>
                    : !delivery?.setupLinks && <p className="text-sm text-muted">{intl.formatMessage(m.pendingInvitation)}</p>)}
                  {review.targets.map((t, i) => (
                    <div key={targetKey(t)} role="group" aria-label={serverLabel(t)} className="min-w-0 space-y-2">
                      <h4 className="text-sm font-semibold">{t.name}</h4>
                      <p className="text-xs text-muted">{targetLabel(t)}</p>
                      <ServerIdentityDetails uid={t.uid} />
                      <DecisionChanges changes={review.impact.targets[i].decisions ?? []} />
                    </div>
                  ))}
                </ImpactPanel>
                <EditorFooter
                  ready={!error && review.access === authority(review.account)}
                  busy={busy}
                  error={error}
                  onPreview={() => {
                    save.reset();
                    if (review.access === authority(review.account)) preview.mutate(review);
                  }}
                  onSave={() => {
                    if (review.access === authority(review.account)) save.mutate(review);
                  }}
                  onCancel={() => {
                    save.reset();
                    preview.reset();
                    setReview(undefined);
                  }}
                />
              </ModalBody>
            </ModalDialog>
          </ModalContainer>
        </ModalBackdrop>
      )}
    </>
  );
}

function TargetPicker({
  targets,
  selections,
  disabled,
  onChange,
}: {
  targets: Selection[];
  selections: ReturnType<typeof useInvitationTargets>;
  disabled: boolean;
  onChange: (targets: Selection[]) => void;
}) {
  const intl = useOptionalIntl();
  const [filter, setFilter] = useState({cluster: "", namespace: ""});
  const [draft, setDraft] = useState(filter);
  const inventory = useFleetServers(filter);
  const [selected, setSelected] = useState("");
  const changed = draft.cluster.trim() !== filter.cluster || draft.namespace.trim() !== filter.namespace;
  const filtered = !!(filter.cluster || filter.namespace);
  const apply = (cluster: string, namespace: string) => {
    setSelected("");
    const next = {cluster: cluster.trim(), namespace: namespace.trim()};
    setFilter(next);
    setDraft(next);
  };
  const choices = (inventory.isError ? [] : inventory.data?.items ?? []).filter(({target}) =>
    target.cluster && target.namespace && target.name && target.uid && !targets.some(t => targetKey(t) === targetKey(target)));
  const chosen = choices.find(row => targetKey(row.target) === selected)?.target;
  const full = targets.length >= 64;
  return (
    <fieldset className="space-y-2">
      <legend className="text-sm font-semibold">
        {intl.formatMessage(m.serverAccess)}
      </legend>
      <FleetCoverage
        error={inventory.error}
        partial={inventory.data?.partial}
        issues={inventory.data?.issues}
        guidance={intl.formatMessage({
          id: "web.access.invite_filter_help",
          defaultMessage: "Some servers may be missing. Enter an exact cluster or namespace to narrow the list.",
          description: "Invitation inventory is incomplete and can be requested again for a smaller scope",
        })}
      />
      {(inventory.data?.partial || filtered || changed) && (
        <div className="grid min-w-0 gap-2 sm:grid-cols-2">
          {(["cluster", "namespace"] as const).map(key => (
            <label key={key} className="min-w-0 space-y-1 text-xs">
              <span>{key === "cluster" ? intl.formatMessage({
                id: "web.access.invite_cluster", defaultMessage: "Cluster name", description: "Exact cluster name for the invitation server filter",
              }) : intl.formatMessage(m.namespace)}</span>
              <Input
                className="w-full"
                disabled={disabled}
                value={draft[key]}
                onChange={e => setDraft({...draft, [key]: e.target.value})}
                onKeyDown={e => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    if (changed && !disabled) apply(draft.cluster, draft.namespace);
                  }
                }}
              />
            </label>
          ))}
          <div className="flex flex-wrap gap-2 sm:col-span-2">
            <Button type="button" size="sm" variant="outline" isDisabled={disabled || !changed}
              onPress={() => apply(draft.cluster, draft.namespace)}>
              {intl.formatMessage({
                id: "web.access.invite_filter", defaultMessage: "Filter servers", description: "Refresh the invitation server list for the chosen scope",
              })}
            </Button>
            <Button type="button" size="sm" variant="ghost" isDisabled={disabled || (!changed && !filtered)}
              onPress={() => apply("", "")}>
              {intl.formatMessage({
                id: "web.access.invite_clear", defaultMessage: "Clear filters", description: "Return to all authorized servers in the invitation form",
              })}
            </Button>
          </div>
        </div>
      )}
      <KnownResourceField
        label={intl.formatMessage(m.serverAccess)}
        value={chosen ? selected : ""}
        disabled={disabled || full || changed}
        onChange={setSelected}
        options={choices.map(({target}) => ({id:targetKey(target),name:serverLabel(target)}))}
        placeholder={intl.formatMessage({
          id: "web.access.choose_server",
          defaultMessage: "Choose a server",
          description: "Blank option before selecting the exact server for a direct grant",
        })}
      />
      <Button
        size="sm"
        variant="outline"
        isDisabled={!chosen || full || disabled || changed}
        onPress={() => {
          if (chosen && !disabled && !full && !changed) {
            const {cluster, namespace, name, uid} = chosen;
            onChange([...targets, {cluster, namespace, name, uid, roleIds: [], grants: []}]);
            setSelected("");
          }
        }}
      >
        {intl.formatMessage(m.add)}
      </Button>
      {targets.map((t, index) => (
        <TargetAssignment
          key={targetKey(t)}
          target={t}
          selection={selections[index]}
          disabled={disabled}
          onChange={(v) =>
            onChange(
              targets.map((existing) =>
                targetKey(existing) === targetKey(t) ? v : existing,
              ),
            )
          }
          onRemove={() =>
            onChange(
              targets.filter((existing) => targetKey(existing) !== targetKey(t)),
            )
          }
        />
      ))}
    </fieldset>
  );
}
function TargetAssignment({
  target: t,
  selection,
  disabled,
  onChange,
  onRemove,
}: {
  target: Selection;
  selection: ReturnType<typeof useInvitationTargets>[number];
  disabled: boolean;
  onChange: (t: Selection) => void;
  onRemove: () => void;
}) {
  const intl = useOptionalIntl();
  const [mode, setMode] = useState(t.roleIds.length ? "named" : t.grants.length ? "custom" : "");
  const {pending, options, version} = selection;
  return (
    <Card
      role="group"
      aria-label={serverLabel(t)}
      className="space-y-2 p-3"
    >
      <div className="flex justify-between">
        <div>
          <strong>{t.name}</strong>
          <p className="text-xs text-muted">{targetLabel(t)}</p>
        </div>
        <Button size="sm" variant="ghost" isDisabled={disabled} onPress={onRemove}>
          {intl.formatMessage(m.remove)}
        </Button>
      </div>
      <ServerIdentityDetails uid={t.uid} />
      {pending ? (
        <p>{intl.formatMessage(m.loading)}</p>
      ) : !options ? (
        <p role="alert">{intl.formatMessage(m.denied)}</p>
      ) : (
        <>
          <RadioGroup
            isDisabled={disabled}
            aria-label={intl.formatMessage(m.actions)}
            value={mode}
            orientation="horizontal"
            onChange={value => {
              setMode(value);
              onChange({ ...t, roleIds: [], grants: [] });
            }}
          >
            {(["named", "custom"] as const).map((k) => (
              <Radio key={k} value={k}>
                <Radio.Content>
                  <Radio.Control><Radio.Indicator /></Radio.Control>
                  <Label>{intl.formatMessage(m[k])}</Label>
                </Radio.Content>
              </Radio>
            ))}
          </RadioGroup>
          {mode === "named" && <ServerRoleChoices options={options} selected={t.roleIds} disabled={disabled}
            onChange={roleIds => onChange({...t, roleIds})} />}
          {mode === "custom" &&
            <ProjectedGrantPicker options={options.grants} decisions={options.decisions} selected={t.grants}
              disabled={disabled} onChange={grants => onChange({...t, grants})} />}
          {mode === "custom" && <GrantEffects actions={t.grants.map(g => g.action)} />}
          {!version && !!(t.roleIds.length || t.grants.length) && <p role="alert">{intl.formatMessage(m.denied)}</p>}
        </>
      )}
    </Card>
  );
}
