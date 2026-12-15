import { useEffect, useMemo, useState } from "react";
import { Blocks } from "@/components/access/Blocks";
import {useInstallation} from "@/lib/useInstallation";
import { TemplateReview, gameTemplateRolesLabel, type TemplateBrowseLocation } from "@/components/access/TemplateReview";
import { ScopeAccess } from "@/components/access/ScopeAccess";
import { AccountInvitation } from "@/components/access/AccountInvitation";
import { AccountSetupDialog, accountSetupLabel, renewalTarget, type SetupTarget } from "@/components/access/AccountSetup";
import {
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  Button,
  Card,
  Input,
  Tabs,
  Tab as TabComponent,
  Table,
  Dropdown,
  DropdownTrigger,
  DropdownMenu,
  DropdownPopover,
  DropdownSection,
  DropdownItem,
  Modal,
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  AlertDialog,
  AlertDialogBackdrop,
  AlertDialogContainer,
  Alert,

} from "@heroui/react";
import {
  Link as LinkIcon,
  Clock,
  Hand,
  KeyRound,
  MoreHorizontal,
  Pencil,
  Plus,
  RotateCcw,
  ScrollText,
  Search,
  SquareTerminal,
  Trash2,
} from "lucide-react";
import { PageHeader } from "@/components/ui/PageHeader";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { RoleEditorModal } from "@/components/ui/RoleEditorModal";
import { ASSIGNED_SERVERS_ONLY, isPanelRoleDefinition, panelRoleLabel } from "@/lib/panelRole";
import {ServerRoleLibrary} from "@/components/access/ServerRoleLibrary";
import {PersonAccess} from "@/components/access/PersonAccess";
import { KnownResourceField } from "@/components/access/KnownResourceField";
import {AccountSupport, useAccountProfile, type AccountIdentity} from "@/components/access/AccountSupport";
import {AccessReview} from "@/components/access/AccessReview";
import {accessMessages} from "@/components/access/accessMessages";
import { EditUserDialog } from "@/components/ui/admin/EditUserDialog";
import { ResetPasswordDialog } from "@/components/ui/admin/ResetPasswordDialog";
import { SftpAccessDrawer } from "@/components/ui/admin/SftpAccessDrawer";
import { APIError, listUserMcpTokens, revokeUserMcpToken, type McpToken } from "@/lib/api";
import { useMe, can, canManageAccounts, canOpenUsers, canTransferPanelRole } from "@/lib/auth";
import {
  Users as UsersAPI,
  Roles as RolesAPI,
  Clusters,
  type UserUpdate,
} from "@/lib/endpoints";
import { formatRelative } from "@/lib/utils";
import type { ExtendedUser, Role } from "@/types";
import { englishIntl, useFormat, useOptionalIntl } from "@/lib/i18n/format";
import type { IntlShape } from "react-intl";

type TabKey = "users" | "roles" | "service" | "idp" | "library";
export type UsersLocation = TemplateBrowseLocation & {tab?: TabKey | "template-roles" | "blocks"};

const roleColor: Record<string, string> = {
  admin: "bg-warning/15 text-warning",
  operator: "bg-violet/15 text-violet",
  viewer: "",
};

function apiErrorText(error: unknown, intl: IntlShape = englishIntl): string | undefined {
  if (!error) return undefined;
  return error instanceof APIError
    ? error.body || intl.formatMessage({ id: "web.routes.users.request_failed_status", defaultMessage: "Request failed ({status})", description: "Users: fallback error text when the API sends no message; {status} is the HTTP status code" }, { status: error.status })
    : (error as Error).message;
}

function roleGrantsUserManagement(roles: Role[], name: string): boolean {
  const r = roles.find((x) => x.name === name);
  return !!r && (r.permissions.includes("*") || r.permissions.includes("users:manage"));
}

function useRolesQuery(enabled = true) {
  return useQuery({ queryKey: ["roles"], queryFn: () => RolesAPI.list(), enabled, refetchInterval: 10_000, retry: false });
}

// Spec 034: where a user's role comes from is shown only for users who do not
// sign in with a local account (contracts/users-api.md).
function showsRoleSource(u: ExtendedUser): boolean {
  return u.roleSource !== undefined && u.provider === "oidc";
}

// "Return to SSO control" applies only to an SSO-linked user whose role was
// set by hand; the API refuses it for users with no SSO link.
function canReturnToSso(u: ExtendedUser): boolean {
  return u.provider === "oidc" && u.roleSource === "manual";
}

function RoleSourceBadge({ user }: { user: ExtendedUser }) {
  const intl = useOptionalIntl();
  if (!showsRoleSource(user)) return null;
  const base = "inline-flex w-fit items-center gap-1 rounded-full px-1.5 py-0.5 font-mono text-[10px]";
  if (user.roleSource === "sso") {
    return (
      <span className={`${base} bg-primary/10 text-primary`}>
        <KeyRound className="h-3 w-3" />{intl.formatMessage({ id: "web.routes.users.role_source_sso", defaultMessage: "From SSO", description: "Users: badge next to a role that sign-in sets from the SSO group rules; keep it short" })}</span>
    );
  }
  if (user.roleSource === "sso_pending") {
    return (
      <span className={`${base} bg-warning/15 text-warning`}>
        <Clock className="h-3 w-3" />{intl.formatMessage({ id: "web.routes.users.role_source_sso_pending", defaultMessage: "From SSO (applies at next sign-in)", description: "Users: badge next to a role that was returned to SSO control; the SSO rules set it at the user's next sign-in" })}</span>
    );
  }
  return (
    <span className={`${base} text-foreground/70 ring-1 ring-border`}>
      <Hand className="h-3 w-3" />{intl.formatMessage({ id: "web.routes.users.role_source_manual", defaultMessage: "Set by hand", description: "Users: badge next to a role an admin set by hand, which sign-in no longer changes; keep it short" })}</span>
  );
}

type UsersPageProps = {location?: UsersLocation; onNavigate?: (next: UsersLocation) => void};
export function UsersPage(props: UsersPageProps = {}) {
  const {data: me, error} = useMe();
  if (!me || error) return null;
  // Drop open drafts and private receipts if the operator or their grants change.
  const authority = JSON.stringify([me.id, me.role, me.permissionsByCluster ?? me.permissions]);
  return <UsersContent {...props} key={authority} me={me} />;
}

function UsersContent({location, onNavigate, me}: UsersPageProps & {me: ExtendedUser}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const canAudit = can(me, "audit:read");
  const canLookup = can(me, "users:lookup") || can(me, "users:read");
  const manages = can(me, "users:manage");
  const fullDirectory=can(me,"users:read");
  const canEditProfile=manages||can(me,"users:edit");
  const canDeleteAccount=manages||can(me,"users:delete");
  const canInvite = canLookup && (manages || can(me, "users:invite"));
  const canCreate = canLookup && (manages || can(me, "users:create"));
  const readRoles = can(me, "roles:read");
  const canAssignRole = readRoles && (manages || can(me, "users:assignRole"));
  const canResetPassword = manages || can(me, "users:resetPassword");
  const canReadSftp = manages || can(me, "userSftp:read");
  const [localLocation,setLocalLocation] = useState<UsersLocation>({});
  const current = location ?? localLocation;
  const choose = onNavigate ?? setLocalLocation;
  const isLibrary = current.tab === "template-roles" || current.tab === "blocks" || current.tab === "library";
  const roleEditorOnly = !canManageAccounts(me) && canOpenUsers(me);
  const defaultTab = roleEditorOnly ? "roles" : "users";
  const tab = isLibrary ? (can(me,"*") ? "library" : defaultTab)
    : current.tab === "roles" && !readRoles ? defaultTab
    : current.tab && current.tab !== "users" ? current.tab : defaultTab;
  const [q, setQ] = useState("");
  const [inviting, setInviting] = useState(false);
  const [renewing, setRenewing] = useState<SetupTarget>();
  const [person, setPerson] = useState<{id:number;name?:string}>();
  const [editing, setEditing] = useState<ExtendedUser | null>(null);
  const [resetting, setResetting] = useState<AccountIdentity | null>(null);
  const [deleting, setDeleting] = useState<AccountIdentity | null>(null);
  const [returning, setReturning] = useState<ExtendedUser | null>(null);
  const [sftpUser, setSftpUser] = useState<AccountIdentity | null>(null);
  const [tokensOf, setTokensOf] = useState<AccountIdentity | null>(null);

  const readDirectory = fullDirectory || can(me,"users:list");
  const { data: directory, error } = useQuery({
    queryKey: ["users",fullDirectory ? "full":"directory"],
    queryFn: () => UsersAPI.list(),
    enabled: readDirectory,
    refetchInterval: 10_000,
    retry: false,
  });
  const users = readDirectory && !error ? directory ?? [] : [];
  const roleQuery = useRolesQuery(readRoles);
  const roles = readRoles && !roleQuery.isError ? roleQuery.data ?? [] : [];
  const selected = resetting ?? deleting;
  const {data: profile} = useAccountProfile(!fullDirectory ? selected?.id : undefined);
  const currentUser = (person: AccountIdentity) => users.find(u => u.id === person.id && u.username === person.username);
  const liveSetup = renewing && renewalTarget(me, currentUser(renewing));
  if (renewing && liveSetup?.mode !== renewing.mode) setRenewing(undefined);
  if (editing && (!currentUser(editing)?.editable || currentUser(editing)?.role !== editing.role)) setEditing(null);
  if (returning && (!currentUser(returning)?.editable || currentUser(returning)?.roleSource !== "manual")) setReturning(null);
  if (resetting && (fullDirectory
    ? !currentUser(resetting)?.editable || currentUser(resetting)?.provider !== "local"
    : !profile?.editable || !profile.localCredential)) setResetting(null);
  if (deleting && !(fullDirectory ? currentUser(deleting) : profile)?.editable) setDeleting(null);

  const counts = useMemo(
    () => ({
      users: users.length,
      roles: roles.filter(isPanelRoleDefinition).length,
    }),
    [users, roles],
  );

  const visible = users.filter((u) => {
    if (q) {
      const s = q.toLowerCase();
      return (
        u.username.toLowerCase().includes(s) ||
        (u.email ?? "").toLowerCase().includes(s) ||
        (u.displayName ?? "").toLowerCase().includes(s)
      );
    }
    return true;
  });

  const invalidate = () => {
    void qc.invalidateQueries({ queryKey: ["users"] });
  };

  const save = useMutation({
    mutationFn: ({ id, body }: { id: number; body: UserUpdate }) => UsersAPI.update(id, body),
    onSuccess: () => {
      invalidate();
      setEditing(null);
    },
  });
  const reset = useMutation({
    gcTime: 0,
    mutationFn: ({ id, password }: { id: number; password: string }) =>
      UsersAPI.resetPassword(id, password),
    onSuccess: () => { setResetting(null); reset.reset(); },
  });
  // OD-6: the role stays as it is until the user's next sign-in; the source
  // becomes sso_pending, so an open edit dialog shows the pending badge.
  const returnToSso = useMutation({
    mutationFn: (id: number) => UsersAPI.update(id, { roleSource: "sso" }),
    onSuccess: (_data, id) => {
      invalidate();
      setReturning(null);
      setEditing((cur) => (cur && cur.id === id ? { ...cur, roleSource: "sso_pending" } : cur));
    },
  });

  return (
    <div className="space-y-6 p-6">
      {person ? <PersonAccess id={person.id} name={person.name} onClose={()=>setPerson(undefined)}/> : <>
      <PageHeader
        title={intl.formatMessage({ id: "web.routes.users.users_rbac", defaultMessage: "Users & RBAC", description: "Users: page title, Users & RBAC, at the top of the users screen; keep it short" })}
        description={intl.formatMessage({ id: "web.routes.users.manage_access_to_the_gameplane_control", defaultMessage: "Manage access to the Gameplane control plane.", description: "Users: description under the title saying the page manages access to the Gameplane control plane" })}
        actions={
          <div className="flex items-center gap-2">
            {canAudit && (
              <Link
                to="/admin/audit"
                className="inline-flex h-9 items-center gap-1.5 rounded-[6px] border border-border px-3 text-sm font-medium text-foreground transition-colors hover:bg-surface"
              >
                <ScrollText className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.users.audit_log", defaultMessage: "Audit log", description: "Users: link button to the audit log screen, shown only to users allowed to audit; keep it short" })}</Link>
            )}
            {(canInvite || canCreate) && <Button onPress={() => setInviting(true)} variant="primary">
              <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.users.invite_user", defaultMessage: "Invite user", description: "Users: button that opens the invite-user dialog; keep it short" })}</Button>}
          </div>
        }
      />

      {me?.role === "admin" && can(me, "*") && <AccessReview />}

      <Tabs
        selectedKey={tab}
        onSelectionChange={(key) => {if (key !== tab) choose({tab:key as TabKey});}}
        variant="secondary"
      >
        <div className="flex flex-wrap items-center gap-3">
          <Tabs.List className="users-rbac-tabs min-w-0">
            {!roleEditorOnly && <TabComponent id="users">
              <div className="flex items-center gap-2">
                <span>{intl.formatMessage({ id: "web.routes.users.users", defaultMessage: "Users", description: "Users: name of the Users tab, followed by a count in brackets; keep it short" })}</span>
                <span className="text-xs text-foreground/60">{intl.formatMessage({ id: "web.routes.users.tab_count", defaultMessage: "({count})", description: "Users: item count shown after a tab name; {count} is the number of items" }, { count: counts.users })}</span>
              </div>
            </TabComponent>}
            {readRoles && <TabComponent id="roles">
              <div className="flex items-center gap-2">
                <span>{intl.formatMessage({ id: "web.routes.users.roles", defaultMessage: "Panel Roles", description: "Users: name of the Roles tab, followed by a count in brackets; keep it short" })}</span>
                <span className="text-xs text-foreground/60">{intl.formatMessage({ id: "web.routes.users.tab_count", defaultMessage: "({count})", description: "Users: item count shown after a tab name; {count} is the number of items" }, { count: counts.roles })}</span>
              </div>
            </TabComponent>}
            <TabComponent id="service">{intl.formatMessage({ id: "web.routes.users.service_accounts", defaultMessage: "Service Accounts", description: "Users: name of the Service accounts tab; keep it short" })}</TabComponent>
            <TabComponent id="idp">{intl.formatMessage({ id: "web.routes.users.identity_providers", defaultMessage: "Identity Providers", description: "Users: name of the Identity providers tab; keep it short" })}</TabComponent>
            {can(me, "*") && <TabComponent id="library">{intl.formatMessage(accessMessages.library)}</TabComponent>}
          </Tabs.List>
          {tab === "users" && readDirectory && <div className="relative w-full sm:ml-auto sm:w-64">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-foreground/60" />
            <Input
              className="pl-9"
              placeholder={intl.formatMessage({ id: "web.routes.users.search_users_placeholder", defaultMessage: "Search users…", description: "Users: placeholder of the search box on the users tab" })}
              value={q}
              onChange={(e) => setQ(e.target.value)}
              aria-label={intl.formatMessage({ id: "web.routes.users.search_users", defaultMessage: "Search users", description: "Users: accessible name of the search field that filters the list in the open tab" })}
            />
          </div>}
        </div>

        {!roleEditorOnly && <Tabs.Panel id="users">
            {(!fullDirectory||can(me,"users:disable")||can(me,"users:enable")) && <AccountSupport directory={fullDirectory?[]:visible} onDelete={setDeleting} onPassword={setResetting} onTokens={setTokensOf} onSftp={setSftpUser}/>}
            {error instanceof APIError && (
              <Alert status="danger">
                <Alert.Indicator />
                <Alert.Title>{intl.formatMessage({ id: "web.routes.users.failed_to_load_users", defaultMessage: "Failed to load users.", description: "Users: error title shown when the user list cannot be loaded" })}</Alert.Title>
                {error.body && <Alert.Description>{error.body}</Alert.Description>}
              </Alert>
            )}

            {fullDirectory && <Table.Root>
              <Table.ScrollContainer>
                <Table.Content aria-label={intl.formatMessage({ id: "web.routes.users.users_list", defaultMessage: "Users list", description: "Users: accessible name of the users table" })} keyboardNavigationBehavior="arrow">
                  <Table.Header>
                    <Table.Column id="user" isRowHeader>{intl.formatMessage({ id: "web.routes.users.user", defaultMessage: "User", description: "Users: column heading for the user name; keep it short" })}</Table.Column>
                    <Table.Column id="role">{intl.formatMessage({ id: "web.routes.users.role", defaultMessage: "Role", description: "Users: column heading for the role of each user; keep it short" })}</Table.Column>
                    <Table.Column id="provider">{intl.formatMessage({ id: "web.routes.users.provider", defaultMessage: "Provider", description: "Users: column heading for the sign-in provider of each user; keep it short" })}</Table.Column>
                    <Table.Column id="created">{intl.formatMessage({ id: "web.routes.users.created", defaultMessage: "Created", description: "Users: column heading for when each user account was created; keep it short" })}</Table.Column>
                    <Table.Column id="actions" className="text-right" aria-label={intl.formatMessage({ id: "web.routes.users.actions", defaultMessage: "Actions", description: "Users: accessible name of the actions column, which holds the menu for each row; keep it short" })} />
                  </Table.Header>
                  <Table.Body
                    renderEmptyState={() => <span>{intl.formatMessage({ id: "web.routes.users.no_entries", defaultMessage: "No entries.", description: "Users: empty-state text shown when the table has no rows" })}</span>}
                  >
                    {visible.map((u) => {
                      const setup = u.provider === "pending" && renewalTarget(me, u);
                      return (
                  <Table.Row key={u.id}>
                    <Table.Cell>
                      <div className="flex items-center gap-3">
                        <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-primary/20 font-mono text-xs text-primary">
                          {(u.displayName || u.username).slice(0, 2).toUpperCase()}
                        </div>
                        <div className="min-w-0">
                          <div className="truncate font-mono text-sm text-foreground">
                            {can(me,"*")?<button type="button" className="text-accent hover:underline" onClick={()=>setPerson({id:u.id,name:u.username})}>{u.username}</button>:u.username}
                            {me && me.id === u.id && (
                              <span className="ml-2 rounded bg-foreground/10 px-1.5 py-0.5 text-[10px] text-foreground/70">{intl.formatMessage({ id: "web.routes.users.you", defaultMessage: "you", description: "Users: small badge next to your own user name; keep it short" })}</span>
                            )}
                          </div>
                          <div className="truncate text-[11px] text-foreground/60">
                            {u.displayName || u.email || intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}
                          </div>
                          {u.email && u.displayName && u.displayName !== u.email && (
                            <div className="truncate text-[11px] text-foreground/60">{u.email}</div>
                          )}
                        </div>
                      </div>
                    </Table.Cell>
                    <Table.Cell>
                      <div className="flex flex-col items-start gap-1">
                        <span className={`rounded px-2 py-0.5 text-[10px] font-mono uppercase ${roleColor[u.role] ?? "bg-muted/20 text-muted"}`}>
                          {panelRoleLabel(intl, u.role)}
                        </span>
                        <RoleSourceBadge user={u} />
                      </div>
                    </Table.Cell>
                    <Table.Cell>
                      <span className="rounded px-2 py-0.5 text-[10px] uppercase text-foreground/60 ring-1 ring-border">
                        {u.provider === "oidc"
                          ? intl.formatMessage({ id: "web.routes.users.provider_oidc", defaultMessage: "OIDC", description: "Users: badge for an account that signs in through OIDC" })
                          : u.provider === "pending"
                            ? intl.formatMessage({ id: "web.routes.users.provider_pending", defaultMessage: "Pending", description: "Users: badge for an invited account that has not signed in yet" })
                            : intl.formatMessage({ id: "web.routes.users.provider_local", defaultMessage: "Local", description: "Users: badge for an account that signs in with a local password" })}
                      </span>
                    </Table.Cell>
                    <Table.Cell className="text-foreground/60">{formatRelative(u.createdAt, intl)}</Table.Cell>
                    <Table.Cell>
                      <Dropdown>
                        <DropdownTrigger
                          className="inline-flex h-9 w-9 items-center justify-center rounded-md hover:bg-default-100 text-foreground/60 hover:text-foreground"
                          aria-label={intl.formatMessage({ id: "web.routes.users.actions_for_user", defaultMessage: "Actions for {name}", description: "Users: aria-label of the row actions menu; {name} is the username" }, { name: u.username })}
                        >
                          <>
                            <MoreHorizontal className="h-4 w-4" />
                          </>
                        </DropdownTrigger>
                        <DropdownPopover>
                          <DropdownMenu aria-label={intl.formatMessage({ id: "web.routes.users.actions_for_user", defaultMessage: "Actions for {name}", description: "Users: aria-label of the row actions menu; {name} is the username" }, { name: u.username })}>
                            {u.editable && (canEditProfile || canAssignRole) && <DropdownItem
                              key="edit"
                              onPress={() => setEditing(u)}
                            >
                              <div className="flex items-center gap-2">
                                <Pencil className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.users.edit_user", defaultMessage: "Edit user", description: "Users: menu item that opens the edit dialog for a user; keep it short" })}</div>
                            </DropdownItem>}
                            <DropdownItem
                              key="mcp-tokens"
                              onPress={() => setTokensOf(u)}
                            >
                              <div className="flex items-center gap-2">
                                <LinkIcon className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.users.mcp_tokens", defaultMessage: "MCP tokens", description: "Users: row menu item that opens the dialog listing a user's MCP tokens; keep it short" })}</div>
                            </DropdownItem>
                            {u.editable && canAssignRole && canReturnToSso(u) && (
                              <DropdownItem
                                key="return-sso"
                                onPress={() => setReturning(u)}
                              >
                                <div className="flex items-center gap-2">
                                  <RotateCcw className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.users.return_to_sso_control", defaultMessage: "Return to SSO control", description: "Users: menu item, edit-dialog button and confirm button that let the SSO rules set a hand-set user's role again; keep it short" })}</div>
                              </DropdownItem>
                            )}
                            {canReadSftp && <DropdownItem
                              key="sftp"
                              onPress={() => setSftpUser(u)}
                            >
                              <div className="flex items-center gap-2">
                                <SquareTerminal className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.users.sftp_access", defaultMessage: "SFTP access", description: "Users: menu item that opens the admin SFTP drawer for a user's keys and password; keep it short" })}</div>
                            </DropdownItem>}
                            {setup && <DropdownItem key="account-setup" onPress={() => setRenewing(setup)}>
                              <div className="flex items-center gap-2">
                                <KeyRound className="h-4 w-4" />{intl.formatMessage(accountSetupLabel)}
                              </div>
                            </DropdownItem>}
                            {u.editable && canResetPassword && (u.provider === "local" || u.provider === "oidc") && <DropdownItem
                              key="reset"
                              isDisabled={u.provider !== "local"}
                              onPress={() => setResetting(u)}
                              aria-label={u.provider === "oidc"
                                ? intl.formatMessage({ id: "web.routes.users.reset_password_oidc_label", defaultMessage: "Reset password: Account is OIDC-managed", description: "Users: aria-label of the disabled reset-password item on an OIDC account" })
                                : intl.formatMessage({ id: "web.routes.users.reset_password", defaultMessage: "Reset password", description: "Users: menu item that opens password reset for a user; disabled for OIDC-managed accounts; keep it short" })}
                            >
                              <div className="flex items-center gap-2" title={u.provider === "oidc" ? intl.formatMessage({ id: "web.routes.users.account_is_oidc_managed", defaultMessage: "Account is OIDC-managed", description: "Users: tooltip explaining that an OIDC account's password is managed elsewhere" }) : undefined}>
                                <KeyRound className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.users.reset_password", defaultMessage: "Reset password", description: "Users: menu item that opens password reset for a user; disabled for OIDC-managed accounts; keep it short" })}</div>
                            </DropdownItem>}
                            {canDeleteAccount && u.editable && <DropdownSection>
                              <DropdownItem
                                key="delete"
                                variant="danger"
                                isDisabled={me.id === u.id}
                                onPress={() => setDeleting(u)}
                              >
                                <div className="flex items-center gap-2">
                                  <Trash2 className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.users.delete_user", defaultMessage: "Delete user", description: "Users: menu item that opens the delete dialog for a user, and the dialog button that deletes the user; keep it short" })}</div>
                              </DropdownItem>
                            </DropdownSection>}
                          </DropdownMenu>
                        </DropdownPopover>
                      </Dropdown>
                    </Table.Cell>
                  </Table.Row>
                    );})}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table.Root>}
        </Tabs.Panel>}

          {can(me, "*") && <Tabs.Panel id="library"><LibraryTools current={current} choose={choose}/></Tabs.Panel>}
          {readRoles && <Tabs.Panel id="roles">
            <RolesTab />
          </Tabs.Panel>}

          <Tabs.Panel id="service">
            <ServiceAccountsTab />
          </Tabs.Panel>

          <Tabs.Panel id="idp">
            <IdpTab />
          </Tabs.Panel>
      </Tabs>

      </>}
      {renewing && liveSetup && <AccountSetupDialog target={liveSetup} onClose={() => setRenewing(undefined)} />}
      {inviting && (canInvite || canCreate) && <AccountInvitation
        open
        onOpenChange={setInviting}
        roles={[ASSIGNED_SERVERS_ONLY, ...roles.filter(r => r.name !== ASSIGNED_SERVERS_ONLY && canAssignRole && canTransferPanelRole(me,r)).map(r=>r.name)]}
        roleDefinitions={roles}
        canInvitePending={canInvite}
        canSetInitialPassword={canCreate}
      />}
      {editing && (
        <EditUserDialog
          key={editing.id}
          canEditProfile={canEditProfile}
          canEditRole={canAssignRole}
          open
          onOpenChange={(open) => {
            if (!open) {
              setEditing(null);
              save.reset();
            }
          }}
          username={editing.username}
          displayName={editing.displayName ?? ""}
          email={editing.email ?? ""}
          role={editing.role}
          roles={roles.filter(r => r.name === editing.role || canTransferPanelRole(me,r)).map(r => r.name)}
          isMe={!!me && me.id === editing.id}
          roleGrantsUserManagement={(r) => roleGrantsUserManagement(roles, r)}
          isLoading={save.isPending}
          apiError={apiErrorText(save.error, intl)}
          contactFieldsOptional
          roleFooter={showsRoleSource(editing) ? (
            <div className="space-y-1.5 pt-1">
              <div className="flex items-center gap-2 text-xs text-muted">
                {intl.formatMessage({ id: "web.routes.users.role_source", defaultMessage: "Role source", description: "Users: label in the edit-user dialog before the badge saying where the user's role comes from; keep it short" })}
                <RoleSourceBadge user={editing} />
              </div>
              <p className="text-[11px] text-muted">{intl.formatMessage({ id: "web.routes.users.role_source_helper", defaultMessage: "Changing the role here marks it as set by hand. Sign-in will no longer change it.", description: "Users: helper under the role dropdown of an SSO user in the edit-user dialog" })}</p>
              {canAssignRole && canReturnToSso(editing) && (
                <Button
                  variant="outline"
                  size="sm"
                  className="h-8 gap-1.5 text-[13px] font-medium"
                  onPress={() => setReturning(editing)}
                >
                  <RotateCcw className="h-3.5 w-3.5" />{intl.formatMessage({ id: "web.routes.users.return_to_sso_control", defaultMessage: "Return to SSO control", description: "Users: menu item, edit-dialog button and confirm button that let the SSO rules set a hand-set user's role again; keep it short" })}</Button>
              )}
            </div>
          ) : undefined}
          extraContent={can(me,"bindings:read","*","local") && <PersonScopes userId={editing.id} />}
          onSave={(displayName, email, role) => {
            const dirty: UserUpdate = {};
            if (displayName !== (editing.displayName ?? "")) dirty.displayName = displayName;
            if (email !== (editing.email ?? "")) dirty.email = email;
            if (role !== editing.role) dirty.role = role;
            if (Object.keys(dirty).length === 0) return;
            save.mutate({ id: editing.id, body: dirty });
          }}
        />
      )}
      {sftpUser && (
        <SftpAccessDrawer
          userId={sftpUser.id}
          canRemoveKey={manages || can(me, "userSftp:revokeKey")}
          canRevokePassword={manages || can(me, "userSftp:revokePassword")}
          username={sftpUser.username}
          onClose={() => setSftpUser(null)}
        />
      )}
      {resetting && (
        <ResetPasswordDialog
          open
          onOpenChange={(open) => {
            if (!open) {
              setResetting(null);
              reset.reset();
            }
          }}
          username={resetting.username}
          disableSubmitUntilValid
          isLoading={reset.isPending}
          apiError={apiErrorText(reset.error, intl)}
          submitLabel={intl.formatMessage({ id: "web.routes.users.set_new_password", defaultMessage: "Set new password", description: "Users: submit button label in the reset-password dialog" })}
          onReset={(password) => reset.mutate({ id: resetting.id, password })}
        />
      )}
      {tokensOf && (
        <UserMcpTokensDialog
          user={tokensOf}
          canRevoke={manages || can(me, "userTokens:revoke")}
          onClose={() => setTokensOf(null)}
        />
      )}
      {returning && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) {
              setReturning(null);
              returnToSso.reset();
            }
          }}
          title={intl.formatMessage({ id: "web.routes.users.return_to_sso_title", defaultMessage: "Return {username} to SSO control?", description: "Users: title of the dialog confirming that a user's role goes back to the SSO rules; {username} is the user name" }, { username: returning.username })}
          description={
            <>
              {intl.formatMessage({ id: "web.routes.users.return_to_sso_body", defaultMessage: "Their role will follow your SSO rules again from their next sign-in. Until then they keep {role}.", description: "Users: text of the Return to SSO control dialog; {role} is the user's current role name" }, { role: panelRoleLabel(intl, returning.role) })}
              <ErrorLine error={returnToSso.error} />
            </>
          }
          confirmLabel={intl.formatMessage({ id: "web.routes.users.return_to_sso_control", defaultMessage: "Return to SSO control", description: "Users: menu item, edit-dialog button and confirm button that let the SSO rules set a hand-set user's role again; keep it short" })}
          busy={returnToSso.isPending}
          onConfirm={() => returnToSso.mutate(returning.id)}
        />
      )}
      {deleting && (
        <DeleteUserDialog
          user={deleting}
          isMe={!!me && me.id === deleting.id}
          onClose={() => setDeleting(null)}
          onDeleted={() => {
            invalidate();
            setDeleting(null);
          }}
        />
      )}
    </div>
  );
}

const MCP_DATE_OPTIONS: Intl.DateTimeFormatOptions = { year: "numeric", month: "short", day: "numeric" };

// UserMcpTokensDialog lists another user's personal MCP tokens (no secrets).
// The exact user token projection supplies the per-subject revocation decision.
function UserMcpTokensDialog({ user, canRevoke, onClose }: { user: AccountIdentity; canRevoke: boolean; onClose: () => void }) {
  const intl = useOptionalIntl();
  const fmt = useFormat();
  const qc = useQueryClient();
  const queryKey = ["user-mcp-tokens", user.id];
  const { data, error, isPending } = useQuery({
    queryKey,
    queryFn: () => listUserMcpTokens(user.id),
    refetchInterval: 10_000,
    retry: false,
  });
  const revoke = useMutation({
    mutationFn: (tokenId: number) => revokeUserMcpToken(user.id, tokenId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey });
    },
  });
  const tokens = error ? [] : data?.items ?? [];
  // Advances once a minute so a token that expires while the dialog is open turns Expired.
  // Lazy init and the interval callback keep render pure (react-hooks/purity).
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 60_000);
    return () => window.clearInterval(id);
  }, []);

  return (
    <Modal isOpen onOpenChange={(open) => { if (!open) onClose(); }}>
      <ModalBackdrop>
        <ModalContainer>
          <ModalDialog className="w-[560px] max-w-[560px] rounded-xl">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage({ id: "web.routes.users.mcp_tokens_for_username", defaultMessage: "MCP tokens for {username}", description: "Users: title of the dialog listing a user's MCP tokens; {username} is the user name" }, { username: user.username })}</ModalHeading>
            </ModalHeader>
            <ModalBody className="space-y-1">
              <ErrorLine error={error} />
              {!error && !isPending && tokens.length === 0 && (
                <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.users.mcp_tokens_none", defaultMessage: "No MCP tokens.", description: "Users: text in the MCP tokens dialog when the user has no tokens" })}</p>
              )}
              {tokens.map((t: McpToken) => {
                const revoked = t.revokedAt !== null;
                const expired = !revoked && Date.parse(t.expiresAt) < now;
                const active = !revoked && !expired;
                const shownPrefix = `${t.prefix}…`;
                return (
                  <div key={t.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-border py-2 last:border-0">
                    <div className={active ? "min-w-0" : "min-w-0 text-foreground/50"}>
                      <div className="text-sm font-medium">{t.name}</div>
                      <div className="font-mono text-xs text-muted">{shownPrefix}</div>
                    </div>
                    <div className="text-right text-xs text-muted">
                      <div>{intl.formatMessage({ id: "web.routes.users.mcp_tokens_expires_on", defaultMessage: "Expires {date}", description: "Users: MCP tokens dialog, expiry line of a token; {date} is a formatted date" }, { date: fmt.date(new Date(t.expiresAt), MCP_DATE_OPTIONS) })}</div>
                      <div>{intl.formatMessage({ id: "web.routes.users.mcp_tokens_last_used", defaultMessage: "Last used {when}", description: "Users: MCP tokens dialog, last-used line of a token; {when} is a relative time or Never" }, { when: t.lastUsedAt ? formatRelative(t.lastUsedAt, intl) : intl.formatMessage({ id: "web.routes.users.mcp_tokens_never", defaultMessage: "never", description: "Users: MCP tokens dialog, shown after Last used when the token was never used; lower case" }) })}</div>
                    </div>
                    <div>
                      {active && canRevoke && data?.editable === true && (
                        <Button size="sm" variant="ghost" isDisabled={revoke.isPending} onPress={() => revoke.mutate(t.id)}>
                          {intl.formatMessage({ id: "web.routes.users.mcp_tokens_revoke", defaultMessage: "Revoke", description: "Users: MCP tokens dialog, button that revokes one token; keep it short" })}
                        </Button>
                      )}
                      {!active && (
                        <span className="inline-flex rounded-full border border-border px-2.5 py-0.5 text-xs text-muted">
                          {revoked
                            ? intl.formatMessage({ id: "web.routes.users.mcp_tokens_revoked", defaultMessage: "Revoked", description: "Users: MCP tokens dialog, badge on a revoked token; keep it short" })
                            : intl.formatMessage({ id: "web.routes.users.mcp_tokens_expired", defaultMessage: "Expired", description: "Users: MCP tokens dialog, badge on an expired token; keep it short" })}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })}
              <ErrorLine error={revoke.error} />
            </ModalBody>
            <ModalFooter className="flex items-center justify-end">
              <Button size="sm" variant="ghost" onPress={onClose}>
                {intl.formatMessage({ id: "web.routes.users.mcp_tokens_close", defaultMessage: "Close", description: "Users: MCP tokens dialog, button that closes the dialog; keep it short" })}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}

function ErrorLine({ error }: { error: unknown }) {
  const intl = useOptionalIntl();
  if (!error) return null;
  const text =
    error instanceof APIError
      ? error.body || intl.formatMessage({ id: "web.routes.users.request_failed_status", defaultMessage: "Request failed ({status})", description: "Users: fallback error text when the API sends no message; {status} is the HTTP status code" }, { status: error.status })
      : (error as Error).message;
  return (
    <p role="alert" className="pt-2 text-xs text-danger">
      {text}
    </p>
  );
}

function DeleteUserDialog({
  user,
  isMe,
  onClose,
  onDeleted,
}: {
  user: AccountIdentity;
  isMe: boolean;
  onClose: () => void;
  onDeleted: () => void;
}) {
  const intl = useOptionalIntl();
  const remove = useMutation({
    mutationFn: () => UsersAPI.remove(user.id),
    onSuccess: onDeleted,
  });

  return (
    <AlertDialog isOpen onOpenChange={(open) => !open && onClose()}>
      <AlertDialogBackdrop isDismissable={!remove.isPending} isKeyboardDismissDisabled={remove.isPending}>
        <AlertDialogContainer>
          <Modal>
            <ModalDialog role="alertdialog" className="max-w-md">
              <ModalHeader>
                <ModalHeading>{intl.formatMessage({ id: "web.routes.users.delete_username", defaultMessage: "Delete {username}?", description: "Users: sentence with username in ModalHeading" }, { username: user.username })}</ModalHeading>
              </ModalHeader>
              <ModalBody>
                {isMe ? (
                  <p className="text-sm text-danger">{intl.formatMessage({ id: "web.routes.users.you_can_t_delete_your_own_account", defaultMessage: "You can't delete your own account.", description: "Users: message in the delete dialog shown when you try to delete your own account" })}</p>
                ) : (
                  <div className="space-y-2">
                    <p className="text-sm">{intl.formatMessage({ id: "web.routes.users.their_sessions_will_be_revoked_and_they", defaultMessage: "Their sessions will be revoked and they'll lose access immediately. This cannot be undone.", description: "Users: text in the delete dialog: their sessions are revoked, they lose access immediately, and this cannot be undone" })}</p>
                    <ErrorLine error={remove.error} />
                  </div>
                )}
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
                  isDisabled={isMe || remove.isPending}
                  onPress={() => remove.mutate()}
                >
                  {isMe
                    ? intl.formatMessage({ id: "web.routes.users.cannot_delete", defaultMessage: "Cannot delete", description: "Users: label of the delete button when the signed-in user is the account" })
                    : intl.formatMessage({ id: "web.routes.users.delete_user", defaultMessage: "Delete user", description: "Users: menu item that opens the delete dialog for a user, and the dialog button that deletes the user; keep it short" })}
                </Button>
              </ModalFooter>
            </ModalDialog>
          </Modal>
        </AlertDialogContainer>
      </AlertDialogBackdrop>
    </AlertDialog>
  );
}

function LibraryTools({current, choose}: {current: UsersLocation; choose: (next: UsersLocation) => void}) {
  const intl = useOptionalIntl();
  const selected = current.tab === "template-roles" ? "templates" : current.tab === "blocks" ? "blocks" : "definitions";
  return (
    <Tabs selectedKey={selected} onSelectionChange={key => {
      if (key !== selected) choose({tab:key === "templates" ? "template-roles" : key === "blocks" ? "blocks" : "library"});
    }} variant="secondary" className="space-y-4">
      <Tabs.List aria-label={intl.formatMessage(accessMessages.library)} className="users-rbac-tabs min-w-0">
        <TabComponent id="definitions">{intl.formatMessage({id:"web.access.role_definitions_tab", defaultMessage:"Server Roles", description:"Library tab for reusable server roles"})}</TabComponent>
        <TabComponent id="templates">{intl.formatMessage(gameTemplateRolesLabel)}</TabComponent>
        <TabComponent id="blocks">{intl.formatMessage({id:"web.access.blocks", defaultMessage:"Blocks", description:"Protected exceptions that deny specific server effects"})}</TabComponent>
      </Tabs.List>
      <Tabs.Panel id="definitions"><ServerRoleLibrary onBrowseGames={() => choose({tab:"template-roles"})}/></Tabs.Panel>
      <Tabs.Panel id="templates"><TemplateReview location={current} onNavigate={next => choose({...next,tab:"template-roles"})}/></Tabs.Panel>
      <Tabs.Panel id="blocks"><Blocks /></Tabs.Panel>
    </Tabs>
  );
}

function RolesTab() {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const { data: me } = useMe();
  const { data: roles = [] } = useRolesQuery();
  const { data: catalog } = useQuery({
    queryKey: ["permission-catalog"],
    queryFn: () => RolesAPI.catalog(),
  });
  const canManage = can(me, "roles:manage");
  const canAuthor = (duty: string) => can(me, "roles:read") && (canManage || can(me, duty));
  const [editing, setEditing] = useState<Role | null>(null);
  const [creating, setCreating] = useState(false);
  const [deleting, setDeleting] = useState<Role | null>(null);

  const refresh = () => void qc.invalidateQueries({ queryKey: ["roles"] });
  const canConvey = (key: string) => can(me, "*") || (can(me, key) && !["*", "users:manage", "roles:manage", "config:manage", "cluster:manage"].includes(key));
  const groups = (catalog?.groups ?? []).map(group => ({...group, permissions: group.permissions.filter(permission => canConvey(permission.key))})).filter(group => group.permissions.length>0);

  return (
    <div className="space-y-4">
      <div className="flex justify-end">
        {canAuthor("roles:create") && (
          <Button onPress={() => setCreating(true)} variant="primary">
            <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.users.new_role", defaultMessage: "New role", description: "Users: button that opens the dialog to create a new role; keep it short" })}</Button>
        )}
      </div>
      <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
        {roles.filter(isPanelRoleDefinition).map((r) => (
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
            {canTransferPanelRole(me,r) && (canAuthor("roles:edit") || canAuthor("roles:delete")) && (
              <div className="flex gap-2 pt-1">
                {canAuthor("roles:edit") && (!r.builtin || canManage) && r.name !== "admin" && (
                  <Button variant="ghost" className="h-7 px-2 text-xs" onPress={() => setEditing(r)}>
                    <Pencil className="h-3.5 w-3.5" /> {intl.formatMessage({ id: "web.routes.users.edit", defaultMessage: "Edit", description: "Users: button that opens the edit dialog for a role other than admin; keep it short" })}</Button>
                )}
                {!r.builtin && canAuthor("roles:delete") && (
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
                  <ErrorLine error={remove.error} />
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

function PersonScopes({userId}:{userId:number}) {
  const intl=useOptionalIntl();
  const installation=useInstallation();
  const [cluster,setCluster]=useState("");
  const clusters=useQuery({queryKey:["clusters"],queryFn:()=>Clusters.list()});
  return <section className="space-y-2">
    <KnownResourceField label={intl.formatMessage({id:"web.routes.users.grant_cluster",defaultMessage:"Grant cluster",description:"Users: accessible name of the cluster dropdown for adding a grant"})}
      value={cluster} onChange={setCluster} placeholder={intl.formatMessage({id:"web.routes.users.select_a_workload_cluster",defaultMessage:"Select a workload cluster",description:"Users: grey placeholder of the cluster dropdown in the grants form, asking the user to pick a workload cluster"})}
      options={(clusters.data?.items ?? []).filter(c => c.name !== "local" || installation.data?.localCluster === true).map(c => ({
        id:c.name, name:c.displayName && c.displayName !== c.name ? [c.displayName,c.name].join(" / ") : c.name,
      }))} />
    {cluster&&<ScopeAccess key={cluster} cluster={cluster} initialUser={userId} accessScopes={clusters.data?.items.find(c=>c.name===cluster)?.accessScopes}/>}
  </section>;
}

function IdpTab() {
  const intl = useOptionalIntl();
  return (
    <Card className="p-6 text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.users.oidc_identity_providers_configured_in", defaultMessage: "OIDC identity providers configured in Helm values appear here. UI configuration is tracked for v1.1.", description: "Users: note on the identity providers tab: OIDC providers from Helm values appear here and UI setup is planned for v1.1 (OIDC: technical term, usually left untranslated)" })}</Card>
  );
}

function ServiceAccountsTab() {
  const intl = useOptionalIntl();
  return (
    <Card className="p-6 text-sm text-foreground/60">{intl.formatMessage({ id: "web.routes.users.service_accounts_machine_to_machine_api", defaultMessage: "Service accounts (machine-to-machine API tokens) are tracked for v1.1.", description: "Users: note on the service accounts tab: machine-to-machine API tokens are planned for v1.1" })}</Card>
  );
}
