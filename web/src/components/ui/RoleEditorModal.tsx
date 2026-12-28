import { useState } from "react";
import { useMutation,useQuery } from "@tanstack/react-query";
import { api, APIError } from "@/lib/api";
import { CredentialImpact } from "@/components/access/CredentialImpact";
import { issuanceChanged, matchesIssuance, type IssuanceReview } from "@/components/access/panelIssuance";
import { useScopePreview } from "@/components/access/useScopePreview";
import { AccessCheckbox } from "@/components/access/AccessCheckbox";
import { accessMessages } from "@/components/access/accessMessages";
import { DutyPicker } from "@/components/access/DutyPicker";
import {
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  Button,
  Input,
  Label,
  Description,
} from "@heroui/react";
import type { Role, PermissionGroup } from "@/types";
import { Roles } from "@/lib/endpoints";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { useOptionalIntl } from "@/lib/i18n/format";

const selectedTargetKeys = new Set(["servers:security","templates:use","destinations:use","dns:publish","cluster:registrations:read","cluster:remove","cluster:configureGateway","cluster:joinNode","cluster:issueKubeconfig","cluster:replaceKubeconfig"]);
type TargetOptions = Record<string,{id:string;name:string;namespace?:string}[]>;

export interface RoleEditorModalProps {
  actor?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  role: Role | null;
  groups: PermissionGroup[];
  unavailable?: Error | null;
  onSaved?: () => void;
}

export function RoleEditorModal({
  actor,
  open,
  onOpenChange,
  role,
  groups,
  unavailable,
  onSaved,
}: RoleEditorModalProps) {
  const intl = useOptionalIntl();
  const creating = role === null;
  const [name, setName] = useState(() => role?.name ?? "");
  const [description, setDescription] = useState(() => role?.description ?? "");
  const [selectedPerms, setSelectedPerms] = useState<Set<string>>(
    () => new Set(role?.permissions ?? []),
  );

  const [choices,setChoices]=useState<Record<string,string[]>>(role?.selections??{});
  const [resetDone, setResetDone] = useState(false);
  const duties = groups.flatMap(group=>group.permissions);
  const permissions = Array.from(selectedPerms);
  const withdrawn = permissions.filter(key => !duties.some(duty=>duty.key===key));
  const targeted=permissions.filter(k=>selectedTargetKeys.has(k) && !withdrawn.includes(k)).sort();
  const options=useQuery({
    queryKey:["roles","target-options",actor,...targeted],
    gcTime: 0,
    queryFn:({signal})=>api<TargetOptions>("/roles/permissions/options?"+new URLSearchParams(
      targeted.map(k=>["key",k])).toString(),{cluster:"local",signal}),
    enabled: query => open && targeted.length > 0 && !unavailable &&
      !(query.state.error instanceof APIError && [401,403].includes(query.state.error.status)),
    refetchInterval:10_000, retry:false,
  });
  const selected = Object.fromEntries(Object.entries(choices).filter(([key]) => selectedPerms.has(key)));
  const proposal = { name, operation: creating ? "create" : "edit", permissions, selections: selected };
  const needsPreview = issuanceChanged(role, proposal);
  const live = options.isError ? undefined : options.data;
  const option = (key:string, id:string) => live?.[key]?.find(item=>item.id===id);
  const legacySecurity = role?.permissions.includes("servers:security") && !role.selections?.["servers:security"]?.length;
  const nameValid = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(name);
  const ready = open && !unavailable && nameValid && !withdrawn.length && targeted.every(key =>
    !!live && (choices[key]?.length ? choices[key].every(id=>option(key,id) || role?.selections?.[key]?.includes(id))
      : key === "servers:security" && legacySecurity));
  const authority = JSON.stringify([
    ready, role, proposal,
    permissions.map(key=>duties.find(duty=>duty.key===key)),
    targeted.map(key=>choices[key]?.map(id=>option(key,id))),
  ]);
  const preview = useScopePreview(authority, async () => {
    if (!ready || !needsPreview) throw new Error(intl.formatMessage(accessMessages.denied));
    const impact = await api<IssuanceReview>("/roles/permissions/issuance-preview", {
      method:"POST", cluster:"local", body:proposal,
    });
    if (!matchesIssuance(impact, role, proposal)) throw new Error(intl.formatMessage({
      id:"web.access.scope_review_changed", defaultMessage:"The role or assignments changed. Check the latest details and preview again.",
      description:"The returned scoped role proposal or affected account count no longer matches the editor.",
    }));
    return impact;
  });
  const reviewed = ready && needsPreview ? preview.data : undefined;
  const save = useMutation({
    mutationFn: () => {
      if (!ready || (needsPreview && !reviewed)) throw new Error(intl.formatMessage(accessMessages.denied));
      const body = {description,permissions,...(Object.keys(selected).length?{selections:selected}:{}),...(reviewed ? {issuancePreview:reviewed.preview} : {})};
      return role ? Roles.update(role.name,body) : Roles.create({name,...body});
    },
    onError: () => preview.reset(),
    onSuccess: () => {
      onOpenChange(false);
      onSaved?.();
    },
  });

  const locked = !!unavailable || save.isPending || preview.isPending;
  const defaults = role?.defaults;
  const atDefaults = !!defaults && description === defaults.description && !Object.keys(selected).length &&
    selectedPerms.size === defaults.permissions.length && defaults.permissions.every(key => selectedPerms.has(key));
  function loadDefaults() {
    if (!defaults) return;
    setDescription(defaults.description);
    setSelectedPerms(new Set(defaults.permissions));
    setChoices({});
    setResetDone(true);
  }

  return (
    <ModalBackdrop
      isOpen={open} onOpenChange={onOpenChange} key={role?.name ?? "new"}
      isDismissable={!save.isPending} isKeyboardDismissDisabled={save.isPending}
    >
      <ModalContainer>
        <ModalDialog className="w-full max-w-2xl">
          <ModalHeader>
            <ModalHeading>{role ? intl.formatMessage({ id: "web.components.ui.role_editor_modal.edit_role", defaultMessage: "Edit role: {name}", description: "Role editor modal: heading when editing an existing role; {name} is the role name" }, { name: role.name }) : intl.formatMessage({ id: "web.components.ui.role_editor_modal.new_role", defaultMessage: "New role", description: "Role editor modal: heading when creating a role" })}</ModalHeading>
            <Description className="text-sm leading-[18px] text-muted">{intl.formatMessage({ id: "web.access.picker.role_help", defaultMessage: "Select a group to grant all its permissions, or expand it to choose individual permissions.", description: "How to choose permissions in the panel role editor" })}</Description>
          </ModalHeader>

          <ModalBody className="gap-3">

          {unavailable && <ErrorBanner err={unavailable}/>}
          {save.error && <ErrorBanner err={save.error} onDismiss={() => save.reset()} />}

          {preview.error && <ErrorBanner err={preview.error} onDismiss={() => preview.reset()} />}
          {reviewed ? <CredentialImpact effects={reviewed.credentials}/> : <>
          {creating && (
            <div className="space-y-2">
              <Label htmlFor="role-name" className="text-xs">{intl.formatMessage({ id: "web.components.ui.role_editor_modal.name", defaultMessage: "Name", description: "Role editor dialog: label above the role name field; shown only when creating a new role, not when editing" })}</Label>
              <Input
                id="role-name"
                disabled={locked}
                autoFocus
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={intl.formatMessage({ id: "web.components.ui.role_editor_modal.support", defaultMessage: "support", description: "Role editor dialog: example value shown inside the empty role name field; a sample role name, not a default value" })}
              />
            </div>
          )}

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="role-description" className="text-xs">{intl.formatMessage({ id: "web.components.ui.role_editor_modal.description", defaultMessage: "Description", description: "Role editor dialog: label above the optional description field for the role" })}</Label>
            <Input
              id="role-description"
              disabled={locked}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={intl.formatMessage({ id: "web.components.ui.role_editor_modal.manage_game_servers_backups_templates", defaultMessage: "Manage game servers, backups, templates, and schedules.", description: "Role editor dialog: example value shown inside the empty role description field, hinting what a role can cover" })}
            />
          </div>

          <DutyPicker groups={groups} permissions={permissions} disabled={locked}
            onChange={keys => setSelectedPerms(new Set(keys))} />
          {withdrawn.map(key=><AccessCheckbox key={key} selected disabled={locked}
            description={intl.formatMessage(accessMessages.selectionUnavailable)}
            onChange={()=>setSelectedPerms(new Set(permissions.filter(k=>k!==key)))}>{key}</AccessCheckbox>)}
          {options.error && <>
            <ErrorBanner err={options.error}/>
            <Button size="sm" variant="ghost" onPress={()=>void options.refetch()}>
              {intl.formatMessage({ id: "web.components.ui.error_card.retry", defaultMessage: "Retry", description: "Error card: button that retries the failed request; keep it short" })}
            </Button>
          </>}
          {targeted.map(k=><fieldset key={k} disabled={locked} className="space-y-1"><legend className="font-mono text-xs">{k}</legend>
            {legacySecurity&&k==="servers:security"&&!choices[k]?.length&&<p className="text-xs text-muted">{intl.formatMessage({id:"web.access.legacy_security_fields",defaultMessage:"Existing grant covers all security fields.",description:"A historical broad security permission retained by this role"})}</p>}
            {live && !live[k]?.length && !choices[k]?.length &&
              <p className="text-sm text-muted">{intl.formatMessage(accessMessages.selectionUnavailable)}</p>}
            {Array.from(new Set([...(choices[k]??[]),...(live?.[k]??[]).map(v=>v.id)])).map(uid=>{
              const item=option(k,uid);
              return <AccessCheckbox key={uid} selected={(choices[k]??[]).includes(uid)} disabled={locked || !live}
                description={item || !live ? undefined : intl.formatMessage(accessMessages.selectionUnavailable)}
                onChange={checked=>setChoices({...choices,[k]:checked?[...(choices[k]??[]),uid]:(choices[k]??[]).filter(v=>v!==uid)})}>
                {[item?.namespace,item?.name,uid].filter(Boolean).join(" / ")}
              </AccessCheckbox>;
            })}</fieldset>)}
          </>}
        </ModalBody>

        <ModalFooter className="flex flex-wrap items-center justify-end gap-2">
          {defaults && !reviewed && <div className="me-auto flex flex-wrap items-center gap-2">
            <Button variant="ghost" size="sm" className="h-9 px-4" isDisabled={locked || atDefaults} onPress={loadDefaults}>
              {intl.formatMessage(accessMessages.resetToDefault)}
            </Button>
            <span role="status" className="text-xs text-muted">{resetDone && atDefaults && intl.formatMessage({
              id: "web.components.ui.role_editor_modal.defaults_loaded", defaultMessage: "Defaults loaded. Save to apply.",
              description: "Role editor modal: note after Reset to default filled the form; nothing is saved yet",
            })}</span>
          </div>}
          <div className="flex items-center gap-2">
          <Button
            variant="ghost"
            size="sm"
            className="h-9 px-4"
            onPress={() => onOpenChange(false)}
            isDisabled={save.isPending}
          >{intl.formatMessage({ id: "web.components.ui.role_editor_modal.cancel", defaultMessage: "Cancel", description: "Role editor dialog: button that closes the role editor without saving; keep it short" })}</Button>
          <Button
            size="sm"
            variant="primary"
            className="h-9 px-4"
            isDisabled={!ready || locked}
            onPress={() => { if (needsPreview && !reviewed) { save.reset(); preview.mutate(); } else { save.mutate(); } }}
          >
            {save.isPending
              ? intl.formatMessage({ id: "web.components.ui.role_editor_modal.saving", defaultMessage: "Saving…", description: "Role editor modal: save button label while the role is being saved" })
              : needsPreview && !reviewed ? intl.formatMessage(accessMessages.preview)
              : creating
                ? intl.formatMessage({ id: "web.components.ui.role_editor_modal.create_role", defaultMessage: "Create role", description: "Role editor modal: save button label when creating a role" })
                : intl.formatMessage({ id: "web.components.ui.role_editor_modal.save_role", defaultMessage: "Save role", description: "Role editor modal: save button label when editing a role" })}
          </Button>
          </div>
        </ModalFooter>
        </ModalDialog>
      </ModalContainer>
    </ModalBackdrop>
  );
}
