import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, Input } from "@heroui/react";
import { api } from "@/lib/api";
import { can, useMe, canTransferPanelRole } from "@/lib/auth";
import type { Role, User } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";
import { PanelRoleSelect } from "@/components/ui/admin/PanelRoleSelect";
import { accessMessages as m } from "./accessMessages";
import { AccountUsernameField } from "./MemberInviteAccount";
import { AccountSetupButton, renewalTarget } from "./AccountSetup";

export type AccountIdentity = { id: number; username: string; editable?: boolean };
interface Profile extends AccountIdentity {
  enrollment?: User["enrollment"];
  email: string;
  displayName: string;
  suspended: boolean;
  localCredential?: boolean;
  primaryRole?: string;
}

export function useAccountProfile(id: number | undefined) {
  const query = useQuery({
    queryKey: ["users", "profile", id],
    queryFn: ({signal}) => api<Profile>("/users/" + id + "/profile", { cluster: "local", signal }),
    enabled: !!id,
    retry: false,
    gcTime: 0,
    refetchInterval: 5_000,
  });
  return {
    data: id && !query.error && query.data?.id === id ? query.data : undefined,
    error: id ? query.error : null,
  };
}

export function AccountSupport({
  directory,
  onDelete,
  onPassword,
  onTokens,
  onSftp,
}: {
  directory: AccountIdentity[];
  onDelete: (u: AccountIdentity) => void;
  onPassword: (u: AccountIdentity) => void;
  onTokens: (u: AccountIdentity) => void;
  onSftp: (u: AccountIdentity) => void;
}) {
  const intl = useOptionalIntl(),
    { data: me } = useMe(),
    [value, setValue] = useState(""),
    [account, setAccount] = useState<AccountIdentity>();
  const lookup = can(me, "users:lookup") || can(me, "users:read");
  const profile = can(me, "users:profile:read") || can(me, "users:read");
  const find = useMutation({
    mutationFn: async () => {
      if (lookup)
        return api<AccountIdentity>(
          "/users/lookup?username=" + encodeURIComponent(value.trim()),
          { cluster: "local" },
        );
      return { id: Number(value), username: "#" + value };
    },
    onSuccess: setAccount,
  });
  const details = useAccountProfile(profile ? account?.id : undefined);
  const currentProfile = details.data;
  const setup = renewalTarget(me, currentProfile);
  const visible = currentProfile ?? account;
  return (
    <Card className="space-y-3 p-4">
      {directory.length > 0 && (
        <ul className="divide-y divide-border">
          {directory.map((person) => (
            <li
              key={person.id}
              className="flex items-center justify-between py-2"
            >
              <button
                type="button"
                className="text-accent hover:underline"
                onClick={() => setAccount(person)}
              >
                {person.username}
              </button>
              <span className="font-mono text-xs">{intl.formatMessage(m.accountNumber, {id:person.id})}</span>
            </li>
          ))}
        </ul>
      )}
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          setAccount(undefined);
          find.mutate();
        }}
      >
        {lookup ? <AccountUsernameField value={value} onChange={setValue}
          list={can(me,"users:list") || can(me,"users:read")} /> : <label>
          {intl.formatMessage({
                id: "web.access.account_id",
                defaultMessage: "Account ID",
                description: "Exact account number for the selected person",
              })}
          <Input
            value={value}
            type="number"
            onChange={(e) => setValue(e.target.value)}
          />
        </label>}
        <Button
          type="submit"
          size="sm"
          isDisabled={
            find.isPending ||
            !value.trim() ||
            (!lookup &&
              (!Number.isSafeInteger(Number(value)) || Number(value) <= 0))
          }
        >
          {intl.formatMessage({
            id: "web.access.find_account",
            defaultMessage: "Find account",
            description:
              "Look up one exact account for authorized help-desk operations",
          })}
        </Button>
      </form>
      {(find.error || details.error) && (
        <p role="alert">{(find.error ?? details.error)?.message}</p>
      )}
      {visible && (
        <section className="space-y-2">
          <strong>{visible.username}</strong>
          {currentProfile && (
            <p>
              {[currentProfile.displayName, currentProfile.email]
                .filter(Boolean)
                .join(" · ")}
            </p>
          )}
          {currentProfile?.editable && (
            <ProfileControls
              key={currentProfile.id}
              profile={currentProfile}
              onDelete={onDelete}
            />
          )}
          <div className="flex flex-wrap gap-2">
            {setup && <AccountSetupButton key={JSON.stringify(setup)} target={setup} />}
            {currentProfile?.localCredential && currentProfile.editable &&
              (can(me, "users:manage") || can(me, "users:resetPassword")) && (
                <Button size="sm" onPress={() => onPassword(visible)}>
                  {intl.formatMessage({
                    id: "web.routes.users.reset_password",
                    defaultMessage: "Reset password",
                    description:
                      "Users: menu item that opens password reset for a user; disabled for OIDC-managed accounts; keep it short",
                  })}
                </Button>
              )}
            {(can(me, "users:read") || can(me, "userTokens:read")) && (
              <Button
                size="sm"
                variant="outline"
                onPress={() => onTokens(visible)}
              >
                {intl.formatMessage({
                  id: "web.access.account_tokens",
                  defaultMessage: "MCP tokens",
                  description: "Read the selected account’s token metadata",
                })}
              </Button>
            )}
            {(can(me, "users:manage") || can(me, "userSftp:read")) && (
              <Button
                size="sm"
                variant="outline"
                onPress={() => onSftp(visible)}
              >
                {intl.formatMessage({
                  id: "web.access.account_sftp",
                  defaultMessage: "SFTP access",
                  description:
                    "Read the selected account’s SFTP key and password status",
                })}
              </Button>
            )}
          </div>
        </section>
      )}
    </Card>
  );
}

function ProfileControls({
  profile,
  onDelete,
}: {
  profile: Profile;
  onDelete: (u: AccountIdentity) => void;
}) {
  const { data: me } = useMe(),
    intl = useOptionalIntl(),
    qc = useQueryClient();
  const [displayName, setDisplayName] = useState(profile.displayName),
    [email, setEmail] = useState(profile.email),
    [role, setRole] = useState(profile.primaryRole ?? "");
  const edits = can(me, "users:edit") || can(me, "users:manage");
  const assigns =
    profile.primaryRole !== undefined &&
    (can(me, "users:assignRole") || can(me, "users:manage")) &&
    can(me, "roles:read");
  const roles = useQuery({
    queryKey: ["roles"],
    queryFn: () => api<Role[]>("/roles", { cluster: "local" }),
    enabled: assigns,
    refetchInterval: 10_000,
    retry: false,
  });
  const mutation = useMutation({
    mutationFn: (change: {
      suffix?: string;
      fields?: Record<string, string>;
    }) =>
      api("/users/" + profile.id + (change.suffix ?? ""), {
        cluster: "local",
        method: change.suffix ? "POST" : "PATCH",
        body: change.fields,
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["users"] }),
  });
  const roleChoices = (roles.isError ? [] : roles.data ?? [])
    .filter(r => r.name === profile.primaryRole || canTransferPanelRole(me, r))
    .map(r => r.name);
  return (
    <div className="space-y-2">
      {edits && (
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            mutation.mutate({ fields: { displayName, email } });
          }}
        >
          <label>
            {intl.formatMessage({
              id: "web.access.profile_name",
              defaultMessage: "Display name",
              description: "Contact name in an ordinary account profile",
            })}
            <Input
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
            />
          </label>
          <label>
            {intl.formatMessage({
              id: "web.access.profile_email",
              defaultMessage: "Contact email",
              description: "Ordinary contact address in an account profile",
            })}
            <Input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
            />
          </label>
          <Button
            size="sm"
            type="submit"
            isDisabled={
              mutation.isPending ||
              (email === profile.email && displayName === profile.displayName)
            }
          >
            {intl.formatMessage({
              id: "web.access.save_profile",
              defaultMessage: "Save profile",
              description: "Save the selected person's ordinary contact fields",
            })}
          </Button>
        </form>
      )}
      {assigns && (
        <div className="flex flex-wrap items-end gap-2">
          <PanelRoleSelect
            id={`account-support-role-${profile.id}`}
            label={intl.formatMessage(m.panel)}
            roles={roleChoices}
            value={role}
            onChange={setRole}
            disabled={roles.isPending || roles.isError || mutation.isPending}
          />
          <Button
            size="sm"
            isDisabled={mutation.isPending || roles.isError || role === profile.primaryRole || !roleChoices.includes(role)}
            onPress={() => mutation.mutate({ fields: { role } })}
          >
            {intl.formatMessage(m.confirm)}
          </Button>
        </div>
      )}
      {me?.id !== profile.id && (
        <div className="flex flex-wrap gap-2 empty:hidden">
          {can(me, profile.suspended ? "users:enable" : "users:disable") && (
            <Button
              size="sm"
              isDisabled={mutation.isPending}
              onPress={() =>
                mutation.mutate({
                  suffix: profile.suspended ? "/enable" : "/disable",
                })
              }
            >
              {profile.suspended
                ? intl.formatMessage({
                    id: "web.access.enable_account",
                    defaultMessage: "Reactivate account",
                    description:
                      "Allow the selected suspended person to sign in again",
                  })
                : intl.formatMessage({
                    id: "web.access.disable_account",
                    defaultMessage: "Suspend account",
                    description: "Suspend sign-in for the selected account",
                  })}
            </Button>
          )}
          {(can(me, "users:delete") || can(me, "users:manage")) && (
            <Button size="sm" variant="danger" onPress={() => onDelete(profile)}>
              {intl.formatMessage({
                id: "web.access.delete_account",
                defaultMessage: "Delete account",
                description: "Open deletion confirmation for the selected person",
              })}
            </Button>
          )}
        </div>
      )}
      {mutation.error && <p role="alert">{mutation.error.message}</p>}
    </div>
  );
}
