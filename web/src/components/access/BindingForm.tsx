import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { api, APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";
import { ImpactComparison, ImpactPanel } from "./ImpactPanel";
import { panelRoleLabel } from "@/lib/panelRole";
import { can } from "@/lib/auth";
import type { User } from "@/types";
import { AccessSelect } from "./AccessSelect";
import { AccessAccountField, isValidAccount, lookupAccount } from "./AccessAccountField";
import { Coverage, RoleDetails } from "./ScopeImpact";
import { EditorFooter, ScopeError } from "./EditorFooter";
import type { DraftPause } from "./scopeQueries";
import { useScopePreview } from "./useScopePreview";
import {
  sameIdentity, verifiedScope, type Binding, type BindingImpact, type BindingOperation,
  type EditorProps, type ReviewScope, type ScopeRole,
} from "./scopeTypes";

export function BindingForm({
  cluster,
  namespace,
  actor,
  pause,
  userId,
  username,
  canLookup = false,
  binding,
  previousRole,
  existing,
  operation,
  rebind,
  reviewId,
  reviewScope,
  roles,
  onCancel,
  onSave,
}: EditorProps & BindingOperation & {
  actor: User;
  pause?: DraftPause;
  userId?: number;
  username?: string;
  canLookup?: boolean;
  previousRole?: ScopeRole;
  existing: Binding[];
  reviewId?: string;
  reviewScope?: ReviewScope;
  roles: ScopeRole[];
}) {
  const intl = useOptionalIntl();
  const previous = binding?.roleName;
  const [subject, setSubject] = useState("");
  const [selected, setSelected] = useState(() =>
    operation === "revoke" || (rebind && roles.some(r => r.name === previous)) ? previous ?? "" : "",
  );
  const role = roles.find(r => r.name === selected);
  if (selected && !role && operation === "assign") setSelected("");
  const lookupByName = userId === undefined && canLookup;
  const repeated = (id: number) => !binding && existing.some(b =>
    b.userId === id && b.cluster === cluster && b.namespace === namespace && b.roleName === selected);
  const validAccount = (id: number) => Number.isSafeInteger(id) && id > 0 &&
    (id !== actor.id || can(actor, "*")) && !repeated(id);
  const known = existing.find(b => b.username === subject.trim() && b.cluster === cluster && b.namespace === namespace);
  const validSubject = userId !== undefined ? validAccount(userId) :
    isValidAccount(subject, lookupByName) && (lookupByName
      ? (!known || validAccount(known.userId)) && (subject.trim() !== actor.username || can(actor, "*"))
      : validAccount(Number(subject)));
  const canPreview = !pause && validSubject && !!selected && (operation === "revoke" ? previous === selected : !!role);
  const body = {
    roleName: selected,
    namespace,
    cluster,
    kind: "workload",
    operation,
    replaceRole: previous && selected !== previous ? previous : undefined,
    rebind,
    reviewId,
  };
  const authority = JSON.stringify([
    canPreview, actor.id, userId, username, lookupByName, subject, body, role, previousRole, binding, reviewScope,
    existing.filter(b => b.cluster === cluster && b.namespace === namespace && b.roleName === selected &&
      (lookupByName ? b.username === subject.trim() : b.userId === (userId ?? Number(subject)))),
  ]);
  const preview = useScopePreview(authority, async () => {
    if (!canPreview) throw new Error(intl.formatMessage(m.denied));
    const account = lookupByName
      ? await lookupAccount(subject)
      : {id: userId ?? Number(subject), username};
    if (!validAccount(account.id) || (lookupByName && account.username !== subject.trim())) {
      throw new Error(intl.formatMessage(m.denied));
    }
    const impact = await api<BindingImpact>(`/users/${account.id}/bindings/preview`, {method: "POST", cluster, body});
    if (!impact.preview || !verifiedScope(impact.scope, cluster, namespace) ||
        (impact.actorId !== undefined && impact.actorId !== actor.id) ||
        impact.subjectId !== account.id || impact.reviewId !== reviewId ||
        impact.add?.name !== (operation === "assign" ? selected : undefined) || impact.remove?.name !== previous ||
        (reviewId && (!reviewScope || !sameIdentity(impact.scope, reviewScope))) ||
        (role?.scope && (role.scope.cluster !== cluster || role.scope.registrationUid !== impact.scope.registrationUid ||
          (role.scope.namespace !== "*" && (role.scope.namespace !== namespace || !sameIdentity(impact.scope, role.scope))))) ||
        (binding ? !impact.priorScope || !verifiedScope(impact.priorScope, cluster, namespace) ||
          !sameIdentity(impact.priorScope, binding) || sameIdentity(impact.scope, binding) === !!rebind : !!impact.priorScope)) {
      throw new Error(intl.formatMessage(m.denied));
    }
    return {...impact, account};
  });
  const save = useMutation({
    mutationFn: () => {
      if (!canPreview || !preview.data?.preview || !validAccount(preview.data.account.id)) {
        throw new Error(intl.formatMessage(m.denied));
      }
      const path = `/users/${preview.data.account.id}/bindings`;
      return operation === "revoke"
        ? api(
            path +
              "/" +
              encodeURIComponent(selected) +
              "/" +
              encodeURIComponent(namespace) +
              "?kind=workload&cluster=" +
              encodeURIComponent(cluster) +
              "&preview=" +
              encodeURIComponent(preview.data.preview),
            { method: "DELETE", cluster },
          )
        : api(path, {
            method: "POST",
            cluster,
            body: { ...body, preview: preview.data.preview },
          });
    },
    onSuccess: onSave,
    onError: (err)=>{if(err instanceof APIError && [401,403,409].includes(err.status)) preview.reset()},
  });
  // Retain the input while hiding names and permissions until the
  // sources recover. The previous confirmation is no longer valid.
  if (pause) return <div className="space-y-3">
    <ScopeError {...pause} message={intl.formatMessage(m.denied)} />
    <Button size="sm" variant="ghost" isDisabled={save.isPending} onPress={onCancel}>
      {intl.formatMessage(m.cancel)}
    </Button>
  </div>;
  return (
    <Card className="space-y-3 p-4">
      <h3 className="font-semibold">{intl.formatMessage(rebind ? m.rebind : binding && operation === "assign" ? m.changeRole : m.assignments)}</h3>
      <p className="text-sm text-muted">
        {[cluster, namespace === "*" ? intl.formatMessage(m.clusterWide) : namespace].join(" / ")}
      </p>
      {!preview.data && (
        <fieldset disabled={preview.isPending} className="space-y-3">
          {userId !== undefined ? (
            <p className="font-medium">{username || intl.formatMessage(m.accountNumber, {id: userId})}</p>
          ) : (
            <AccessAccountField byName={lookupByName} value={subject} onChange={setSubject} />
          )}
          {previous && <p className="text-sm text-muted">{intl.formatMessage({
            id:"web.access.current_scope_role", defaultMessage:"Current role · {name}",
            description:"Assignment in place before a scoped role is changed, rebound or removed",
          }, {name:panelRoleLabel(intl, previous)})}</p>}
          {operation === "assign" && <AccessSelect label={intl.formatMessage(m.roleName)} value={selected} onChange={setSelected}
            disabled={preview.isPending}
            placeholder={intl.formatMessage({
                  id: "web.access.choose_access",
                  defaultMessage: "Choose access",
                  description: "Placeholder before selecting a person's access",
            })}
            options={roles.map(({name}) => ({id: name, name: panelRoleLabel(intl, name)}))} />}
        </fieldset>
      )}
      {preview.data && (
        <ImpactPanel title={intl.formatMessage(m.preview)}
          subtitle={intl.formatMessage(m.labelDetail, {
            label: preview.data.account.username || intl.formatMessage(m.accountNumber, {id: preview.data.account.id}),
            detail: panelRoleLabel(intl, selected),
          })}>
          {rebind && preview.data.priorScope && <p className="wrap-anywhere font-mono text-xs">{intl.formatMessage({
            id:"web.access.previous_scope_identity", defaultMessage:"Previous scope · {identity}",
            description:"The original cluster registration and namespace IDs on an inactive assignment",
          }, {identity:[preview.data.priorScope.registrationUid,preview.data.priorScope.namespaceUid].filter(Boolean).join(" / ")})}</p>}
          <p className="wrap-anywhere font-mono text-xs">
            {[
              preview.data.scope.registrationUid,
              preview.data.scope.namespaceUid,
            ]
              .filter(Boolean)
              .join(" / ")}
          </p>
          <ImpactComparison before={<RoleDetails role={preview.data.remove} />} after={<RoleDetails role={preview.data.add} />} />
          <Coverage impact={preview.data} />
        </ImpactPanel>
      )}
      <EditorFooter
        ready={!!preview.data && !save.error}
        busy={preview.isPending || save.isPending}
        destructive={operation === "revoke"}
        disabled={!canPreview}
        error={save.error ?? preview.error}
        onPreview={() => {
          save.reset();
          preview.mutate();
        }}
        onSave={() => save.mutate()}
        onCancel={onCancel}
      />
    </Card>
  );
}
