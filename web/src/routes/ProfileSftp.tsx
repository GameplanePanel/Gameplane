// Personal SFTP access page at /settings/sftp (spec 040 US3; design
// Screen/Settings — SFTP 1006926387-249, (Light) -789, (Not enabled) -1274,
// (No password) -1734, (Non-admin) 1111719913-1384). Every signed-in user
// manages their own SSH keys and SFTP password here. The password is shown
// once in PasswordShownOnceDialog and never cached.

import { useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import type { User } from "@/types";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { Copy, KeyRound, Plus, Trash2 } from "lucide-react";
import { PageHeader } from "@/components/ui/PageHeader";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { SettingsNav } from "@/components/ui/SettingsNav";
import { AddKeyDialog, ChangeLoginNameDialog, GeneratePasswordDialog, PasswordShownOnceDialog } from "@/components/sftp/SftpDialogs";
import { adminSettingsNav, can, identityDenied, useMe } from "@/lib/auth";
import { THEMES_MANAGE_PERM } from "@/lib/themePermissions";
import { errorTextIntl } from "@/lib/errors";
import { formatRelative } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useConfirmedDisclosure } from "@/lib/useConfirmedDisclosure";
import { APIError, getSftpSelf, deleteSftpKey, revokeSftpPassword, type IssuedSftpPassword, type SftpKey, type SftpPasswordInfo, type SftpSelf } from "@/lib/api";

const SFTP_QUERY_KEY = ["users", "me", "sftp"] as const;

function copyText(text: string) {
  try {
    void navigator.clipboard.writeText(text).catch(() => undefined);
  } catch {
    // Clipboard unavailable (insecure context): the text stays selectable on screen.
  }
}

export function ProfileSftpPage() {
  const identity = useMe();
  const me = identityDenied(identity.error) ? undefined : identity.data;
  const {data, error} = useQuery({
    queryKey: [...SFTP_QUERY_KEY, me?.id, me?.username],
    queryFn: getSftpSelf,
    enabled: !!me, retry: false, gcTime: 0, refetchInterval: 30_000,
  });
  if (!me) return null;
  const mismatch = !!data && data.username !== me.username;
  const denied = mismatch || (error instanceof APIError && [401,403,404].includes(error.status));
  return <SelfSftp key={JSON.stringify([me.id, me.username, denied])} me={me} mismatch={mismatch}
    data={mismatch || error ? undefined : data} error={error}/>;
}

function SelfSftp({me, mismatch, data, error}: {me:User; mismatch:boolean; data?:SftpSelf; error:unknown}) {
  const intl = useOptionalIntl();
  const navigate = useNavigate();
  const qc = useQueryClient();

  const [addingKey, setAddingKey] = useState(false);
  const [removingKey, setRemovingKey] = useState<SftpKey | null>(null);
  const [generating, setGenerating] = useState(false);
  const [revoking, setRevoking] = useState<SftpPasswordInfo | null>(null);
  const [changingName, setChangingName] = useState(false);
  const queryKey = [...SFTP_QUERY_KEY, me.id, me.username];
  const disclosure = useConfirmedDisclosure(queryKey, data, (profile, issued: IssuedSftpPassword) =>
    !!issued.password && !!issued.createdAt && profile.username === me.username &&
    profile.password?.createdAt === issued.createdAt && profile.password.length === issued.length,
  );
  const shown = disclosure.visible;
  const refresh = () => void qc.invalidateQueries({ queryKey, exact: true });
  if (removingKey && !data?.keys.some(key => key.id === removingKey.id && key.fingerprint === removingKey.fingerprint)) {
    setRemovingKey(null);
  }
  if (revoking && (revoking.createdAt !== data?.password?.createdAt || revoking.length !== data?.password?.length)) {
    setRevoking(null);
  }

  const removeKey = useMutation({
    mutationFn: (id: number) => deleteSftpKey(id),
    onSuccess: () => {
      setRemovingKey(null);
      refresh();
    },
  });
  const revoke = useMutation({
    mutationFn: () => revokeSftpPassword(),
    onSuccess: () => {
      setRevoking(null);
      refresh();
    },
  });

  const title = intl.formatMessage({ id: "web.routes.profile_sftp.sftp_access", defaultMessage: "SFTP access", description: "SFTP page: page title, at the top of the screen" });

  return (
    <div className="space-y-6 p-6">
      <PageHeader
        title={title}
        description={intl.formatMessage({ id: "web.routes.profile_sftp.description", defaultMessage: "Your personal SFTP credentials for game server files. Admins can see and revoke them.", description: "SFTP page: description under the page title" })}
      />

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-[220px_minmax(0,1fr)]">
        <SettingsNav
          active="sftp"
          {...adminSettingsNav(me)}
          showThemeSources={can(me, THEMES_MANAGE_PERM)}
          onSelect={(key) => void navigate({to:"/admin", search:{section:key}})}
        />

        <div className="min-w-0 space-y-6 [overflow-wrap:anywhere]">
          {error || mismatch ? (
            <Card role="alert" className="p-6 text-sm text-danger">
              {errorTextIntl(intl, error, intl.formatMessage({ id: "web.routes.profile_sftp.load_failed", defaultMessage: "Could not load your SFTP access.", description: "SFTP page: error shown when the credentials cannot be loaded" }))}
            </Card>
          ) : !data ? (
            <Card className="p-6 text-sm text-muted">
              {intl.formatMessage({ id: "web.routes.profile_sftp.loading", defaultMessage: "Loading SFTP access…", description: "SFTP page: loading text shown while the credentials are fetched" })}
            </Card>
          ) : (
            <>
              <AddressCard data={data} onChangeName={() => setChangingName(true)} />
              <KeysCard
                keys={data.keys}
                onAdd={() => setAddingKey(true)}
                onRemove={(key) => { removeKey.reset(); setRemovingKey(key); }}
              />
              {disclosure.unconfirmed && (
                <p role="alert" className="text-sm text-danger">
                  {intl.formatMessage({ id: "web.routes.profile_sftp.confirm_failed", defaultMessage: "Could not confirm the new SFTP password. Refresh and generate a new one.", description: "SFTP page: the newly issued password did not match the refreshed profile" })}
                </p>
              )}
              <PasswordCard
                password={data.password}
                onGenerate={() => setGenerating(true)}
                onRevoke={() => { revoke.reset(); setRevoking(data.password); }}
              />
            </>
          )}
        </div>
      </div>

      <AddKeyDialog
        open={addingKey}
        onClose={() => setAddingKey(false)}
        onAdded={() => {
          setAddingKey(false);
          refresh();
        }}
      />

      <ChangeLoginNameDialog
        open={changingName}
        loginName={data?.loginName ?? ""}
        onClose={() => setChangingName(false)}
        onSaved={() => {
          setChangingName(false);
          refresh();
        }}
      />

      <ConfirmDialog
        open={removingKey !== null}
        onOpenChange={(o) => !o && setRemovingKey(null)}
        title={intl.formatMessage({ id: "web.routes.profile_sftp.remove_key_question", defaultMessage: "Remove SSH key?", description: "SFTP page: title of the confirm dialog that removes a key" })}
        description={<>
          {intl.formatMessage({ id: "web.routes.profile_sftp.remove_key_description", defaultMessage: "Open SFTP sessions that use this key end within one minute. You can add it again later.", description: "SFTP page: explains what removing an SSH key does" })}
          {removeKey.error && <span role="alert" className="mt-2 block text-danger">{errorTextIntl(intl, removeKey.error)}</span>}
        </>}
        confirmLabel={intl.formatMessage({ id: "web.routes.profile_sftp.remove", defaultMessage: "Remove", description: "SFTP page: button that removes an SSH key or revokes the password; keep it short" })}
        destructive
        busy={removeKey.isPending}
        onConfirm={() => removingKey && removeKey.mutate(removingKey.id)}
      />

      <GeneratePasswordDialog
        open={generating}
        replacing={data?.password != null}
        onClose={() => setGenerating(false)}
        onGenerated={async issued => {
          await disclosure.confirm(issued);
          setGenerating(false);
        }}
      />

      {shown && <PasswordShownOnceDialog
        password={shown.password}
        length={shown.length}
        canCopy={disclosure.canCopy}
        onDone={disclosure.dismiss}
      />}

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={intl.formatMessage({ id: "web.routes.profile_sftp.revoke_password_question", defaultMessage: "Revoke SFTP password?", description: "SFTP page: title of the confirm dialog that revokes the password" })}
        description={<>
          {intl.formatMessage({ id: "web.routes.profile_sftp.revoke_password_description", defaultMessage: "The password stops working at once and cannot be used again. Open SFTP sessions that use it end within one minute.", description: "SFTP page: explains what revoking the password does" })}
          {revoke.error && <span role="alert" className="mt-2 block text-danger">{errorTextIntl(intl, revoke.error)}</span>}
        </>}
        confirmLabel={intl.formatMessage({ id: "web.routes.profile_sftp.revoke", defaultMessage: "Revoke", description: "SFTP page: button that revokes the SFTP password; keep it short" })}
        destructive
        busy={revoke.isPending}
        onConfirm={() => revoke.mutate()}
      />
    </div>
  );
}

function AddressCard({ data, onChangeName }: { data: SftpSelf; onChangeName: () => void }) {
  const intl = useOptionalIntl();
  const ep = data.endpoint;
  const label = "text-sm text-muted";
  const value = "font-mono text-sm break-all";
  return (
    <Card className="space-y-4 p-6">
      <Card.Header className="space-y-1">
        <h2 className="text-base font-semibold">{intl.formatMessage({ id: "web.routes.profile_sftp.sftp_address", defaultMessage: "SFTP address", description: "SFTP page: heading of the address card" })}</h2>
        <p className="text-sm text-muted">{ep
          ? intl.formatMessage({ id: "web.routes.profile_sftp.use_these_settings", defaultMessage: "Use these settings in any SFTP client. Check the host key matches the fingerprint your client shows on first connect.", description: "SFTP page: instruction under the address heading" })
          : intl.formatMessage({ id: "web.routes.profile_sftp.not_enabled", defaultMessage: "SFTP is not enabled on this cluster. An administrator can install the SFTP add-on, listed under Add-ons in the settings. Your SSH keys and password are still managed here.", description: "SFTP page: shown when the cluster has no SFTP endpoint; Add-ons is the admin settings section of that name" })}</p>
      </Card.Header>
      {ep && (
        <dl className="grid gap-3 text-sm">
          <div className="flex flex-col items-start gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
            <dt className={label}>{intl.formatMessage({ id: "web.routes.profile_sftp.host", defaultMessage: "Host", description: "SFTP page: label of the host name row" })}</dt>
            <dd className="flex min-w-0 flex-wrap items-center gap-3"><span className={value}>{ep.address}</span>
              <Button variant="ghost" size="sm" aria-label={intl.formatMessage({ id: "web.routes.profile_sftp.copy_host", defaultMessage: "Copy host", description: "SFTP page: button that copies the host name" })} onPress={() => copyText(ep.address)}><Copy className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.copy", defaultMessage: "Copy", description: "SFTP page: button that copies a value; keep it short" })}</Button>
            </dd>
          </div>
          <div className="flex items-center justify-between gap-4">
            <dt className={label}>{intl.formatMessage({ id: "web.routes.profile_sftp.port", defaultMessage: "Port", description: "SFTP page: label of the port row" })}</dt>
            <dd className={value}>{ep.port}</dd>
          </div>
          <div className="flex flex-col items-start gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
            <dt className={label}>{intl.formatMessage({ id: "web.routes.profile_sftp.host_key_sha256", defaultMessage: "Host key (SHA256)", description: "SFTP page: label of the host key fingerprint row; SHA256 is a technical term" })}</dt>
            <dd className="flex min-w-0 flex-wrap items-center gap-3"><span className={value}>{ep.hostKeyFingerprint}</span>
              <Button variant="ghost" size="sm" aria-label={intl.formatMessage({ id: "web.routes.profile_sftp.copy_host_key", defaultMessage: "Copy host key", description: "SFTP page: button that copies the host key fingerprint" })} onPress={() => copyText(ep.hostKeyFingerprint)}><Copy className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.copy", defaultMessage: "Copy", description: "SFTP page: button that copies a value; keep it short" })}</Button>
            </dd>
          </div>
        </dl>
      )}
      <div className="space-y-2 border-t border-default-200 pt-4">
        <h3 className="text-sm font-semibold">{intl.formatMessage({ id: "web.routes.profile_sftp.username", defaultMessage: "Username", description: "SFTP page: heading of the username forms" })}</h3>
        <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.log_in_with_one_of", defaultMessage: "Log in with one of these usernames and your SSH key or SFTP password.", description: "SFTP page: instruction above the username forms" })}</p>
        <div className="flex flex-col items-start gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4 text-sm">
          <span className={label}>{intl.formatMessage({ id: "web.routes.profile_sftp.sftp_username", defaultMessage: "SFTP username", description: "SFTP page: label of the row that shows the username to type in an SFTP client" })}</span>
          <div className="flex min-w-0 flex-wrap items-center gap-3">
            <span className={value}>{data.loginName}</span>
            <span className="rounded-full border border-default-200 px-2 py-0.5 text-xs text-muted">{data.customLoginName
              ? intl.formatMessage({ id: "web.routes.profile_sftp.username_custom", defaultMessage: "Custom", description: "SFTP page: small tag beside the SFTP username when the user chose it" })
              : intl.formatMessage({ id: "web.routes.profile_sftp.username_default", defaultMessage: "Default", description: "SFTP page: small tag beside the SFTP username when it is the default" })}</span>
            <Button variant="outline" size="sm" onPress={onChangeName}>{intl.formatMessage({ id: "web.routes.profile_sftp.change", defaultMessage: "Change", description: "SFTP page: button that opens the change SFTP username dialog; keep it short" })}</Button>
          </div>
        </div>
        <p className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.username_help", defaultMessage: "Defaults to your display name. Your panel username ({username}) always works too.", description: "SFTP page: explains the default SFTP username; {username} is the panel username" }, { username: data.username })}</p>
        <ul className="space-y-2 text-sm">
          <li><code className="font-mono">{data.loginName}</code> <span className="text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.username_all_servers", defaultMessage: "One folder per server you can access over SFTP", description: "SFTP page: explains the plain username form" })}</span></li>
          <li><code className="font-mono">{intl.formatMessage({ id: "web.routes.profile_sftp.username_server_form", defaultMessage: "{username}+'<'server'>'", description: "SFTP page: the user+server username form; <server> is a placeholder the user replaces with a server name" }, { username: data.loginName })}</code> <span className="text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.username_one_server", defaultMessage: "Opens straight in the files of that server", description: "SFTP page: explains the user+server username form" })}</span></li>
          <li><code className="font-mono">{intl.formatMessage({ id: "web.routes.profile_sftp.username_namespace_form", defaultMessage: "{username}+mods/'<'server'>'", description: "SFTP page: the user+namespace/server username form; mods is an example namespace, <server> a placeholder" }, { username: data.loginName })}</code> <span className="text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.username_namespace", defaultMessage: "Opens a server in another namespace (mods)", description: "SFTP page: explains the user+namespace/server username form; mods is an example namespace name" })}</span></li>
        </ul>
      </div>
    </Card>
  );
}

function KeysCard({ keys, onAdd, onRemove }: { keys: SftpKey[]; onAdd: () => void; onRemove: (key: SftpKey) => void }) {
  const intl = useOptionalIntl();
  return (
    <Card className="space-y-4 p-6">
      <Card.Header className="flex flex-col items-start gap-2 sm:flex-row sm:justify-between sm:gap-4">
        <div className="space-y-1">
          <h2 className="text-base font-semibold">{intl.formatMessage({ id: "web.routes.profile_sftp.ssh_keys", defaultMessage: "SSH keys", description: "SFTP page: heading of the SSH keys card" })}</h2>
          <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.public_keys_that_can_log_in", defaultMessage: "Public keys that can log in over SFTP. Gameplane stores only the public part.", description: "SFTP page: explains that only public keys are stored" })}</p>
        </div>
        <Button size="sm" onPress={onAdd}><Plus className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.add_key", defaultMessage: "Add key", description: "SFTP page: button that opens the add SSH key dialog; keep it short" })}</Button>
      </Card.Header>
      {keys.length === 0 ? (
        <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.no_keys", defaultMessage: "No SSH keys yet.", description: "SFTP page: shown when the user has no SSH keys" })}</p>
      ) : (
        <ul className="divide-y divide-default-200">
          {keys.map((k) => (
            <li key={k.id} className="flex flex-col items-start gap-2 sm:flex-row sm:justify-between sm:gap-4 py-3">
              <div className="min-w-0 space-y-1">
                <p className="font-medium">{k.name}</p>
                <p className="break-all font-mono text-xs">{intl.formatMessage({ id: "web.routes.profile_sftp.key_type_fingerprint", defaultMessage: "{type} · {fingerprint}", description: "SFTP page: an SSH key row, its key type then its fingerprint" }, { type: keyType(k.publicKey), fingerprint: k.fingerprint })}</p>
                <p className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.key_added_last_used", defaultMessage: "Added {added} · {lastUsed}", description: "SFTP page: when a key was added and when it was last used; {added} and {lastUsed} are relative times" }, { added: formatRelative(k.createdAt, intl), lastUsed: k.lastUsedAt ? formatRelative(k.lastUsedAt, intl) : intl.formatMessage({ id: "web.routes.profile_sftp.never_used", defaultMessage: "Never used", description: "SFTP page: a key or password that has never logged in" }) })}</p>
              </div>
              <Button size="sm" variant="danger" className="shrink-0" onPress={() => onRemove(k)}>
                <Trash2 className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.remove", defaultMessage: "Remove", description: "SFTP page: button that removes an SSH key or revokes the password; keep it short" })}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}

function PasswordCard({ password, onGenerate, onRevoke }: { password: SftpPasswordInfo | null; onGenerate: () => void; onRevoke: () => void }) {
  const intl = useOptionalIntl();
  return (
    <Card className="space-y-4 p-6">
      <Card.Header className="space-y-1">
        <h2 className="text-base font-semibold">{intl.formatMessage({ id: "web.routes.profile_sftp.sftp_password", defaultMessage: "SFTP password", description: "SFTP page: heading of the password card" })}</h2>
        {password ? (
          <>
            <p className="text-sm">{intl.formatMessage({ id: "web.routes.profile_sftp.password_set", defaultMessage: "Set · Created {created} · {lastUsed}", description: "SFTP page: password status line; {created} and {lastUsed} are relative times" }, { created: formatRelative(password.createdAt, intl), lastUsed: password.lastUsedAt ? formatRelative(password.lastUsedAt, intl) : intl.formatMessage({ id: "web.routes.profile_sftp.never_used", defaultMessage: "Never used", description: "SFTP page: a key or password that has never logged in" }) })}</p>
            <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.password_help", defaultMessage: "Shown once when generated and stored only as a hash. It never expires. Regenerating or revoking it stops the old password at once.", description: "SFTP page: explains the password is shown once, stored as a hash, never expires, and that regenerating or revoking stops the old one" })}</p>
            <div className="flex flex-wrap gap-3">
              <Button variant="ghost" size="sm" onPress={onGenerate}><KeyRound className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.regenerate", defaultMessage: "Regenerate", description: "SFTP page: button that replaces the password with a new one; keep it short" })}</Button>
              <Button variant="danger" size="sm" onPress={onRevoke}><Trash2 className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.revoke", defaultMessage: "Revoke", description: "SFTP page: button that revokes the SFTP password; keep it short" })}</Button>
            </div>
          </>
        ) : (
          <>
            <p className="text-sm">{intl.formatMessage({ id: "web.routes.profile_sftp.password_not_set", defaultMessage: "Not set · You have no SFTP password yet", description: "SFTP page: password status when none is set" })}</p>
            <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.profile_sftp.password_not_set_help", defaultMessage: "Generate one to log in with a password, or add an SSH key above. A password is shown once and never expires.", description: "SFTP page: explains how to get a password when none is set" })}</p>
            <div>
              <Button size="sm" onPress={onGenerate}><Plus className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.profile_sftp.generate_password", defaultMessage: "Generate password", description: "SFTP page: button that opens the generate password dialog; keep it short" })}</Button>
            </div>
          </>
        )}
      </Card.Header>
    </Card>
  );
}

// keyType is the algorithm word of an OpenSSH public key line (the first token).
function keyType(publicKey: string): string {
  return publicKey.trim().split(/\s+/)[0] ?? "";
}
