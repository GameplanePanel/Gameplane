import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, Input, Modal, ModalBackdrop, ModalBody, ModalContainer, ModalDialog, ModalFooter, ModalHeader, ModalHeading } from "@heroui/react";
import { ShieldPlus } from "lucide-react";
import { APIError, createRequestClient } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { assignmentVersion, groupGrants, type Grant } from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { ProjectedGrantPicker, RolePermissionDetails } from "./ProjectedGrantPicker";
import type { MemberOptions } from "./ServerMembers";

type LocalRole = MemberOptions["roles"][number];
type Dialog = {kind: "create"} | {kind: "list"} | {kind: "delete"; role: LocalRole};

export function LocalServerRoles({target, options}: {target: ResourceTarget; options: MemberOptions}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const [dialog, setDialog] = useState<Dialog>();
  const [name, setName] = useState("");
  const [grants, setGrants] = useState<Grant[]>([]);
  const local = [...options.roles.filter(role => role.serverOnly), ...(options.unassignableLocalRoles ?? [])];
  const canCreate = options.management?.createRole && options.uid === target.uid;
  const valid = canCreate && name.trim() && [...name.trim()].length <= 128 &&
    assignmentVersion({roleIds: [], grants}, options);
  if ((dialog?.kind === "create" && !canCreate) ||
      (dialog?.kind === "delete" && (!options.management?.remove ||
        !local.some(role => role.id === dialog.role.id && JSON.stringify(role) === JSON.stringify(dialog.role)))) ||
      (dialog?.kind === "list" && !local.length)) setDialog(undefined);
  const request = createRequestClient(target).api;
  const path = "/servers/" + encodeURIComponent(target.name) + "/access/roles";
  const mutation = useMutation({
    mutationFn: async (change: {name: string; grants: Grant[]} | {remove: string}) => {
      if ("remove" in change) return request(path + "/" + encodeURIComponent(change.remove), {method: "DELETE"});
      return request(path, {method: "POST", body: change});
    },
    onSuccess: async () => {
      await qc.invalidateQueries({queryKey: resourceKey(target, "members")});
      setDialog(undefined);
    },
  });
  function open(view: Dialog) {
    mutation.reset();
    setName("");
    setGrants([]);
    setDialog(view);
  }
  const listTitle = intl.formatMessage({
    id: "web.access.local_roles.list", defaultMessage: "Server roles", description: "Roles created on the currently selected game server",
  });
  const createTitle = intl.formatMessage({
    id: "web.access.local_roles.create", defaultMessage: "Create Role", description: "Create a named role on the current server",
  });
  const removeTitle = dialog?.kind === "delete" && intl.formatMessage({
    id: "web.access.local_roles.delete_role", defaultMessage: "Delete {role}?", description: "Confirm deletion of an unused role from the selected game server",
  }, {role: dialog.role.name});
  const conflict = mutation.error instanceof APIError && mutation.error.status === 409;
  return <>
    {local.length > 0 && <Button size="sm" variant="outline" onPress={() => open({kind: "list"})}>{listTitle}</Button>}
    {canCreate && <Button size="sm" variant="outline" onPress={() => open({kind: "create"})}>
      <ShieldPlus aria-hidden className="size-4" />{createTitle}
    </Button>}
    {dialog && <Modal isOpen onOpenChange={value => { if (!value && !mutation.isPending) setDialog(undefined); }}>
      <ModalBackdrop isDismissable={!mutation.isPending} isKeyboardDismissDisabled={mutation.isPending}>
        <ModalContainer><ModalDialog className="max-h-[90dvh] w-[640px] max-w-[calc(100vw-2rem)]">
          <ModalHeader><ModalHeading>{dialog.kind === "create" ? createTitle : removeTitle || listTitle}</ModalHeading></ModalHeader>
          <ModalBody className="min-h-0 space-y-3 overflow-y-auto">
            {dialog.kind === "create" && <>
              <p className="text-sm text-muted">{intl.formatMessage({
                id: "web.access.local_roles.scope", defaultMessage: "Use this role when assigning members to {server}.", description: "Explains which server can use a new named role",
              }, {server: target.name})}</p>
              <label className="block text-sm font-medium">
                {intl.formatMessage(m.roleName)}
                <Input fullWidth value={name} disabled={mutation.isPending}
                  onChange={event => setName([...event.target.value].slice(0, 128).join(""))} />
              </label>
              <ProjectedGrantPicker options={options.grants} selected={grants} disabled={mutation.isPending} onChange={setGrants} />
            </>}
            {dialog.kind === "list" && <ul className="divide-y divide-border">
              {local.map(role => <li className="flex items-start justify-between gap-2 py-2" key={role.id}>
                <div className="min-w-0"><strong className="wrap-anywhere text-sm">{role.name}</strong>
                  {options.unassignableLocalRoles?.some(r => r.id === role.id) && <p className="text-xs text-muted">{intl.formatMessage({
                    id:"web.access.local_roles.unassignable", defaultMessage:"This role is unavailable for new assignments on this server.", description:"An existing local role contains a permission the server can no longer apply",
                  })}</p>}
                  {role.grants && <RolePermissionDetails summary={intl.formatMessage(m.actions)} grants={role.grants} />}
                </div>
                {options.management?.remove && <Button size="sm" variant="ghost" onPress={() => open({kind: "delete", role})}>{intl.formatMessage(m.delete)}</Button>}
              </li>)}
            </ul>}
            {dialog.kind === "delete" && <p className="text-sm">{intl.formatMessage({
              id: "web.access.local_roles.delete_hint", defaultMessage: "This role can be deleted once its assignments and policy references have been removed.", description: "Deletion is allowed only for unused local server roles",
            })}</p>}
            {mutation.error && <p role="alert" className="text-sm text-danger">{conflict && dialog.kind === "create" ? intl.formatMessage({
              id: "web.access.local_roles.create_conflict", defaultMessage: "This role name is already in use, or the server has changed. Refresh the page and try again.", description: "Recover from a conflict creating a role on a specific server",
            }) : conflict && dialog.kind === "delete" ? intl.formatMessage({
              id: "web.access.local_roles.delete_conflict", defaultMessage: "The server or role has changed, or the role is still in use. Refresh its assignments before deleting it.", description: "Deletion failed due to a stale server or a referenced role",
            }) : mutation.error.message}</p>}
          </ModalBody>
          <ModalFooter>
            <Button size="sm" variant="ghost" isDisabled={mutation.isPending} onPress={() => setDialog(undefined)}>{dialog.kind === "list" ? intl.formatMessage({
              id: "web.access.local_roles.close", defaultMessage: "Close", description: "Close the list of roles created on this server",
            }) : intl.formatMessage(m.cancel)}</Button>
            {dialog.kind === "create" && <Button size="sm" variant="primary" isDisabled={!valid || mutation.isPending}
              onPress={() => mutation.mutate({name: name.trim(), grants: groupGrants(grants)})}>{createTitle}</Button>}
            {dialog.kind === "delete" && <Button size="sm" variant="danger" isDisabled={mutation.isPending}
              onPress={() => mutation.mutate({remove: dialog.role.id})}>{intl.formatMessage(m.delete)}</Button>}
          </ModalFooter>
        </ModalDialog></ModalContainer>
      </ModalBackdrop>
    </Modal>}
  </>;
}
