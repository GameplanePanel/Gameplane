import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertDialog, AlertDialogBackdrop, AlertDialogContainer, Button, Card, Modal, ModalDialog,
  ModalHeader, ModalHeading, ModalBody, ModalFooter,
} from "@heroui/react";
import { Plus, Pencil, Trash2 } from "lucide-react";
import { APIError } from "@/lib/api";
import { can } from "@/lib/auth";
import { Roles as RolesAPI } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { isPanelRoleDefinition, panelRoleLabel } from "@/lib/panelRole";
import type { Role, User } from "@/types";
import { RoleEditorModal } from "@/components/ui/RoleEditorModal";
import { ErrorBanner } from "@/components/ui/ErrorBanner";

function denied(error: unknown) {
  return error instanceof APIError && [401,403].includes(error.status);
}

function unchanged(selected: Role, current: Role) {
  return selected.name === current.name && selected.description === current.description &&
    JSON.stringify(selected.permissions) === JSON.stringify(current.permissions) &&
    JSON.stringify(selected.selections) === JSON.stringify(current.selections);
}

export function PanelRoles({me, roles, readError}: {me: User; roles?: Role[]; readError: Error | null}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const canManage = can(me, "roles:manage");
  const canAuthor = (duty: string) => can(me, "roles:read") && (canManage || can(me, duty));
  const writing = canAuthor("roles:create") || canAuthor("roles:edit");
  const { data:catalog, error:catalogError } = useQuery({
    queryKey: ["permission-catalog",me.id],
    queryFn: () => RolesAPI.catalog(),
    enabled: query => writing && !denied(readError) && !denied(query.state.error),
    retry:false, refetchInterval:10_000,
  });
  const [editing, setEditing] = useState<Role | null>(null);
  const [creating, setCreating] = useState(false);
  const [deleting, setDeleting] = useState<Role | null>(null);
  const refresh = () => void qc.invalidateQueries({ queryKey: ["roles"] });
  const available = !readError && !!roles && !catalogError && !!catalog?.grantableKeys;
  const groups = (catalog?.groups ?? []).map(group => ({
    ...group, permissions: group.permissions.filter(({key}) => key !== "*" && catalog?.grantableKeys?.includes(key)),
  })).filter(group => group.permissions.length > 0);
  const visible = readError ? [] : (roles ?? []).filter(isPanelRoleDefinition);
  const canEdit = (role: Role) => available && role.editable && role.transferable && canAuthor("roles:edit") &&
    (!role.builtin || canManage) && role.name !== "admin" && role.permissions.every(key => catalog?.grantableKeys?.includes(key));
  const canDelete = (role: Role) => !role.builtin && role.deletable && role.transferable && canAuthor("roles:delete");
  const revoked = denied(catalogError) || denied(readError) || (!!catalog && !Array.isArray(catalog.grantableKeys));
  if (editing && (revoked || (available && !visible.some(row => canEdit(row) && unchanged(editing,row))))) setEditing(null);
  if (creating && (revoked || !canAuthor("roles:create") || (available && !groups.length))) setCreating(false);
  if (deleting && !visible.some(row => canDelete(row) && unchanged(deleting,row))) setDeleting(null);

  return (
    <div className="space-y-4">
      {readError && <ErrorBanner err={readError}/>}
      {catalogError && <ErrorBanner err={catalogError}/>}
      <div className="flex justify-end">
        {available && groups.length > 0 && canAuthor("roles:create") && (
          <Button onPress={() => setCreating(true)} variant="primary">
            <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.users.new_role", defaultMessage: "New role", description: "Users: button that opens the dialog to create a new role; keep it short" })}</Button>
        )}
      </div>
      <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
        {visible.map((r) => (
          <Card key={r.name} className="flex flex-col gap-2 p-4">
            <div className="flex items-center justify-between gap-2">
              <span className="font-mono text-sm">{panelRoleLabel(intl, r.name)}</span>
              {r.builtin && (
                <span className="rounded bg-foreground/10 px-1.5 py-0.5 text-[10px] uppercase text-foreground/70">{intl.formatMessage({ id: "web.routes.users.built_in", defaultMessage: "built-in", description: "Users: small badge marking a built-in role; keep it short" })}</span>
              )}
            </div>
            <p className="min-h-8 text-xs text-foreground/60">{r.description || intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}</p>
            <div className="text-[11px] text-foreground/60">
              {r.permissions.includes("*")
                ? intl.formatMessage({ id: "web.routes.users.all_permissions", defaultMessage: "all permissions", description: "Users: role card summary when the role grants every permission" })
                : intl.formatMessage({ id: "web.routes.users.permission_count", defaultMessage: "{count, plural, one {{count} permission} other {{count} permissions}}", description: "Users: role card summary of the number of permissions; {count} is the number of permissions" }, { count: r.permissions.length })}
            </div>
            {(canEdit(r) || canDelete(r)) && (
              <div className="flex gap-2 pt-1">
                {canEdit(r) && (
                  <Button variant="ghost" className="h-7 px-2 text-xs" onPress={() => setEditing(r)}>
                    <Pencil className="h-3.5 w-3.5" /> {intl.formatMessage({ id: "web.routes.users.edit", defaultMessage: "Edit", description: "Users: button that opens the edit dialog for a role other than admin; keep it short" })}</Button>
                )}
                {canDelete(r) && (
                  <Button
                    variant="ghost"
                    className="h-7 px-2 text-xs text-danger"
                    onPress={() => setDeleting(r)}
                  >
                    <Trash2 className="h-3.5 w-3.5" /> {intl.formatMessage({ id: "web.routes.users.delete", defaultMessage: "Delete", description: "Users: button that opens the delete dialog for a role; keep it short" })}</Button>
                )}
              </div>
            )}
          </Card>
        ))}
      </div>

      {(creating || editing) && (
        <RoleEditorModal
          open
          onOpenChange={(open) => {
            if (!open) {
              setCreating(false);
              setEditing(null);
            }
          }}
          role={editing}
          groups={groups}
          unavailable={readError ?? catalogError}
          onSaved={() => {
            refresh();
            setCreating(false);
            setEditing(null);
          }}
        />
      )}
      {deleting && (
        <DeleteRoleDialog
          role={deleting}
          onClose={() => setDeleting(null)}
          onDeleted={() => {
            refresh();
            setDeleting(null);
          }}
        />
      )}
    </div>
  );
}

function DeleteRoleDialog({
  role,
  onClose,
  onDeleted,
}: {
  role: Role;
  onClose: () => void;
  onDeleted: () => void;
}) {
  const intl = useOptionalIntl();
  const remove = useMutation({
    mutationFn: () => RolesAPI.remove(role.name),
    onSuccess: onDeleted,
  });

  return (
    <AlertDialog isOpen onOpenChange={(open) => !open && onClose()}>
      <AlertDialogBackdrop isDismissable={!remove.isPending} isKeyboardDismissDisabled={remove.isPending}>
        <AlertDialogContainer>
          <Modal>
            <ModalDialog role="alertdialog" className="max-w-md">
              <ModalHeader>
                <ModalHeading>{intl.formatMessage({ id: "web.routes.users.delete_role_name", defaultMessage: "Delete role {name}?", description: "Users: sentence with name in ModalHeading" }, { name: role.name })}</ModalHeading>
              </ModalHeader>
              <ModalBody>
                <div className="space-y-2">
                  <p className="text-sm">{intl.formatMessage({ id: "web.routes.users.this_can_t_be_undone_roles_assigned_to", defaultMessage: "This can't be undone. Roles assigned to a user can't be deleted.", description: "Users: text in the delete role dialog: this cannot be undone, and roles still assigned to a user cannot be deleted" })}</p>
                  {remove.error && <ErrorBanner err={remove.error} />}
                </div>
              </ModalBody>
              <ModalFooter className="flex items-center justify-end gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  onPress={onClose}
                  isDisabled={remove.isPending}
                >{intl.formatMessage({ id: "web.routes.users.cancel", defaultMessage: "Cancel", description: "Users: button that closes a dialog without making changes; keep it short" })}</Button>
                <Button
                  size="sm"
                  variant="danger"
                  isDisabled={remove.isPending}
                  onPress={() => remove.mutate()}
                >{intl.formatMessage({ id: "web.routes.users.delete_role", defaultMessage: "Delete role", description: "Users: confirm button of the delete role dialog; keep it short" })}</Button>
              </ModalFooter>
            </ModalDialog>
          </Modal>
        </AlertDialogContainer>
      </AlertDialogBackdrop>
    </AlertDialog>
  );
}
