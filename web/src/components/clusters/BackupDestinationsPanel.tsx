import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Input as HeroInput, TextArea } from "@heroui/react";
import { Archive, Plus, Trash2 } from "lucide-react";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { ErrorBanner } from "@/components/backups/ErrorBanner";
import { createResourceClient } from "@/lib/endpoints";
import { APIError } from "@/lib/api";
import { backupReadOptions, isAuthorizationError } from "@/lib/backupReadOptions";
import { identityDenied, useMe } from "@/lib/auth";
import { destinationPermissions, invalidateBackupDestinations, DESTINATION_NAMESPACE } from "@/lib/destinations";
import type { BackupDestination } from "@/types";
import { formatRelative } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import { ClusterSection, ClusterField } from "./ClusterSection";

// title replaces the card heading, e.g. with the cluster name on the Backups page's
// Destinations tab, where one card is shown per cluster.
export function BackupDestinationsPanel({ clusterId, namespace = DESTINATION_NAMESPACE, title }: { clusterId: string; namespace?: string; title?: string }) {
  const intl = useOptionalIntl();
  const identity = useMe(10_000);
  if (identity.isPending) return <LoadingCard message={intl.formatMessage({ id: "web.cluster_configuration.loading_permissions", defaultMessage: "Loading permissions…", description: "Cluster configuration: identity loading state" })} />;
  if (!identity.data || identityDenied(identity.error)) return <ErrorCard message={intl.formatMessage({ id: "web.cluster_configuration.permissions_error", defaultMessage: "Couldn't load your permissions.", description: "Cluster configuration: identity loading failure" })} onRetry={() => void identity.refetch()} />;
  const access = destinationPermissions(identity.data, clusterId, namespace);
  if (!access.read) return <ClusterSection title={title ?? intl.formatMessage({ id: "web.routes.admin_settings.backup_destinations", defaultMessage: "Backup destinations", description: "Admin settings: title of the backup destinations section card for one cluster; keep it short" })}><p className="text-sm text-muted">{intl.formatMessage({ id: "web.cluster_configuration.destinations_denied", defaultMessage: "You don't have permission to view backup destinations on this cluster.", description: "Cluster configuration: backup destination access denied" })}</p></ClusterSection>;
  return <ClusterBackupDestSection key={JSON.stringify([clusterId, namespace, identity.data?.id, access])} cluster={clusterId} namespace={namespace} title={title} userId={identity.data?.id} access={access} />;
}

type VerifiedDestination = BackupDestination & {version:string};
type ActiveForm = {operation:"add"} | {operation:"edit" | "delete"; item:VerifiedDestination};

function verified(item: BackupDestination): item is VerifiedDestination {
  return typeof item.version === "string" && /^"[!#-~]+"$/.test(item.version);
}

function masked(value: string) {
  return value.includes(":***@") || value.endsWith(":***");
}

function hasStoredCredential(item: BackupDestination) {
  return item.hasPassword || item.hasSSHKey || item.hasCredentials || item.urlRedacted || masked(item.url);
}

// Keep the metadata-only editor within the same boundary as redactRepoURL.
// A query, fragment or embedded password is itself a credential change.
function includesCredential(value: string) {
  if (/[?#]/.test(value)) return true;
  const scheme = value.indexOf("://");
  const rest = value.slice(scheme === -1 ? value.indexOf(":") + 1 : scheme + 3);
  const colon = rest.indexOf(":");
  return colon >= 0 && !rest.slice(0,colon).includes("/") && rest.lastIndexOf("@") > colon;
}

function ClusterBackupDestSection({ cluster, namespace, title, userId, access }: { cluster: string; namespace: string; title?: string; userId?: number; access: ReturnType<typeof destinationPermissions> }) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const { BackupDestinations } = createResourceClient({ cluster, namespace });
  const [active, setActive] = useState<ActiveForm>();
  const [warning, setWarning] = useState<"stale" | "denied">();
  const list = useQuery({
    queryKey: ["backup-destinations", cluster, namespace, "admin", userId, access],
    queryFn: ({ signal }) => createResourceClient({ cluster, namespace }, signal).BackupDestinations.list(),
    ...backupReadOptions(true,10_000),
  });
  const onError = (error:Error) => {
    if (!(error instanceof APIError)) return;
    if ([404,409,412].includes(error.status)) {
      setActive(undefined);
      setWarning("stale");
      invalidateBackupDestinations(qc, cluster, namespace);
    } else if (isAuthorizationError(error)) {
      setActive(undefined);
      setWarning("denied");
      void qc.invalidateQueries({queryKey:["me"]});
      invalidateBackupDestinations(qc, cluster, namespace);
    }
  };
  const remove = useMutation({
    mutationFn: (item:VerifiedDestination) => BackupDestinations.remove(item.name,item.version),
    onError,
    onSuccess: () => {
      invalidateBackupDestinations(qc, cluster, namespace);
      setActive(undefined);
    },
  });

  const items = list.isSuccess ? list.data.items : [];
  const destination = active?.operation === "edit" ? active.item : undefined;
  const deleting = active?.operation === "delete" ? active.item : undefined;
  const adding = active?.operation === "add";
  const selected = destination ?? deleting;
  if (active && (isAuthorizationError(list.error) || deleting && list.isError)) setActive(undefined);
  if (selected && list.isSuccess && !items.some(d => d.name === selected.name && d.version === selected.version)) {
    setActive(undefined);
    setWarning("stale");
  }
  const busy = !!active || remove.isPending || (!!warning && list.isFetching);
  const open = (next:ActiveForm) => {
    if (busy || !list.isSuccess) return;
    remove.reset();
    setWarning(undefined);
    setActive(next);
  };

  return (
    <ClusterSection
      title={title ?? intl.formatMessage({ id: "web.routes.admin_settings.backup_destinations", defaultMessage: "Backup destinations", description: "Admin settings: title of the backup destinations section card for one cluster; keep it short" })}
      subtitle={namespace === DESTINATION_NAMESPACE
        ? intl.formatMessage({ id: "web.routes.admin_settings.restic_repositories_for_snapshots", defaultMessage: "Restic repositories for snapshots. Stored as labelled Kubernetes Secrets in the configured namespace.", description: "Admin settings: subtitle under Backup destinations: Restic repositories for snapshots, stored as labelled Kubernetes Secrets (Restic: technical term, usually left untranslated)" })
        : intl.formatMessage({ id: "web.cluster_configuration.scoped_backup_destinations", defaultMessage: "Restic repositories for snapshots. Credentials are stored in the {namespace} namespace.", description: "Backup destinations: identifies the Kubernetes namespace selected by a server link" }, { namespace })}
      footer={access.create && list.isSuccess &&
        <Button onPress={() => open({operation:"add"})} isDisabled={busy}>
          <Plus className="h-4 w-4" />{intl.formatMessage({ id: "web.routes.admin_settings.add_destination", defaultMessage: "Add destination", description: "Admin settings: button that opens the form to add a backup destination, and the heading of that form; keep it short" })}</Button>
      }
    >
      {list.isLoading && <div className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.admin_settings.loading_destinations", defaultMessage: "Loading destinations…", description: "Admin settings: loading text in the backup destinations card while the list is fetched" })}</div>}
      {list.isError && <ErrorCard message={list.error.message} onRetry={() => void list.refetch()}/>}
      {warning === "denied" && <ErrorBanner err={intl.formatMessage({
        id:"web.backups.destination_denied", defaultMessage:"You don’t have permission to make this change.",
        description:"A destination edit or deletion was refused by the current workload",
      })}/>}
      {warning === "stale" && <ErrorBanner err={intl.formatMessage({
        id:"web.backups.destination_stale", defaultMessage:"This destination changed. Review the latest details before trying again.",
        description:"A stale destination cannot receive a password, endpoint change or deletion",
      })}/>}
      {!list.isLoading && !list.isError && items.length === 0 && !adding && (
        <div className="text-sm text-muted">{!access.create ? intl.formatMessage({id:"web.routes.backups.no_backup_destinations_configured_add",defaultMessage:"No backup destinations configured.",description:"Back up now dialog: the selected server has no backup destinations"}) : intl.formatMessage({ id: "web.routes.admin_settings.no_backup_destinations_configured_add", defaultMessage: "No backup destinations configured. Add one to enable snapshots.", description: "Admin settings: empty-state text in the backup destinations card when none exist, asking the user to add one to enable snapshots" })}</div>
      )}
      {(adding || destination) && <DestinationForm cluster={cluster} namespace={namespace} destination={destination}
        items={items} available={list.isSuccess} onError={onError}
        editURL={adding || access.edit} replaceCredential={adding || access.replaceCredential}
        onClose={() => setActive(current => current === active ? undefined : current)} />}
      <ul className="divide-y divide-border">
        {items.map((d) => (
          <li key={d.name} className="flex flex-wrap items-center gap-3 py-3">
            <div className="flex h-8 w-8 items-center justify-center rounded-md bg-surface">
              <Archive className="h-4 w-4 text-muted" />
            </div>
            <div className="min-w-0 flex-1 basis-32">
              <div className="break-all text-sm">{d.name}</div>
              <div className="truncate font-mono text-xs text-muted">{d.url}</div>
            </div>
            <span className="rounded bg-success/15 px-2 py-0.5 text-[10px] font-mono uppercase text-success">
              {d.hasPassword ? intl.formatMessage({ id: "web.routes.admin_settings.configured_lower", defaultMessage: "configured", description: "Admin settings: badge on a backup destination whose password is stored" }) : intl.formatMessage({ id: "web.routes.admin_settings.no_password", defaultMessage: "no-password", description: "Admin settings: badge on a backup destination with no stored password" })}
            </span>
            {d.createdAt && (
              <span className="hidden text-[11px] text-muted sm:inline">{formatRelative(d.createdAt, intl)}</span>
            )}
            {verified(d) && (access.replaceCredential || access.edit && !hasStoredCredential(d)) &&
              <Button size="sm" variant="outline" isDisabled={busy} onPress={() => open({operation:"edit",item:d})}>
              {intl.formatMessage({ id: "web.backups.edit_destination", defaultMessage: "Edit {name}", description: "Open the permitted settings and credential fields for a backup destination" }, { name: d.name })}
            </Button>}
            {access.remove && verified(d) && <button disabled={busy}
              type="button"
              aria-label={intl.formatMessage({ id: "web.routes.admin_settings.delete_destination", defaultMessage: "Delete {name}", description: "Admin settings: aria-label of the button that deletes a backup destination; {name} is the destination name" }, { name: d.name })}
              onClick={() => open({operation:"delete",item:d})}
              className="rounded p-1 text-muted hover:bg-surface/60 hover:text-danger"
            >
              <Trash2 className="h-4 w-4" />
            </button>}
          </li>
        ))}
      </ul>
      <ConfirmDialog
        open={!!deleting && list.isSuccess}
        onOpenChange={(open) => { if (!open && !remove.isPending) { setActive(current => current?.operation === "delete" ? undefined : current); remove.reset(); } }}
        title={intl.formatMessage({ id: "web.routes.admin_settings.delete_backup_destination", defaultMessage: "Delete backup destination?", description: "Admin settings: title of the confirmation dialog that asks whether to delete a backup destination" })}
        description={
          <>
            {remove.error && <ErrorBanner err={remove.error} />}
            <p>{intl.formatMessage({ id: "web.routes.admin_settings.the_repository_at_this_destination_will", defaultMessage: "The repository at this destination will", description: "Admin settings: opening words of the delete dialog text, followed by the emphasised word not and the rest of the sentence" })} <strong>{intl.formatMessage({ id: "web.routes.admin_settings.not", defaultMessage: "not", description: "Admin settings: the word not, shown in bold in the delete dialog text to stress the repository is not erased" })}</strong> {intl.formatMessage({ id: "web.routes.admin_settings.be_erased_only_the_credentials", defaultMessage: "be erased — only the credentials Gameplane uses to reach it. Existing backups remain intact; new backups against this destination will fail until it's re-added.", description: "Admin settings: end of the delete dialog text: only Gameplane's credentials for the destination are removed, existing backups stay and new backups fail" })}</p>
            {deleting && (
              <p className="pt-2">{intl.formatMessage({ id: "web.routes.admin_settings.type", defaultMessage: "Type", description: "Admin settings: first word of the line in the delete dialog asking the user to type the destination name to confirm" })} <span className="font-mono">{deleting.name}</span> {intl.formatMessage({ id: "web.routes.admin_settings.to_confirm", defaultMessage: "to confirm.", description: "Admin settings: last words of the line asking the user to type the destination name to confirm; the name is shown in monospace before them" })}</p>
            )}
          </>
        }
        confirmPhrase={deleting?.name}
        confirmLabel={intl.formatMessage({ id: "web.routes.admin_settings.delete", defaultMessage: "Delete", description: "Admin settings: confirm button of the delete backup destination dialog; keep it short" })}
        destructive
        busy={remove.isPending}
        onConfirm={() => access.remove && list.isSuccess && deleting && !remove.isPending && remove.mutate(deleting)}
      />
    </ClusterSection>
  );
}

function DestinationForm({ cluster, namespace, destination, editURL, replaceCredential, onClose, onError, items, available }: {
  items:BackupDestination[]; available:boolean; onError:(error:Error) => void;
  cluster: string; namespace: string; destination?: VerifiedDestination; editURL: boolean; replaceCredential: boolean; onClose: () => void;
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const { BackupDestinations } = createResourceClient({ cluster, namespace });
  const [form, setForm] = useState({ name: destination?.name ?? "", url: "", password: "", sshPrivateKey: "", knownHosts: "" });
  const [credentials, setCredentials] = useState<Record<string, string>>({});
  // A displayed URL may have lost its query string or embedded password. Only
  // serialize a URL the user entered; the projection is used to pick fields.
  const entered = editURL ? form.url.trim() : "";
  const projected = masked(entered) || !!(entered && destination?.urlRedacted && entered === destination.url);
  const newURL = entered === destination?.url ? "" : entered;
  const duplicate = !destination && items.some(item => item.name === form.name);
  const repo = newURL || destination?.url || "";
  const sftp = repo.startsWith("sftp:");
  // s3:, b2: and azure: credentials reach restic only through its
  // environment; the fields shown and sent follow the URL's scheme.
  const scheme = repo.split(":", 1)[0] ?? "";
  const credentialFields = credentialFieldsFor(scheme, intl);
  const filled = (key: string) => (credentials[key] ?? "").trim().length > 0;
  const sentCredentials = Object.fromEntries(credentialFields.filter((f) => filled(f.key)).map((f) => [f.key, (credentials[f.key] ?? "").trim()]));
  const password = replaceCredential ? form.password : "";
  const sendCloud = replaceCredential && Object.keys(sentCredentials).length > 0;
  const sendSSH = replaceCredential && sftp && !!(form.sshPrivateKey || form.knownHosts);
  const requireProvider = !destination || !!newURL || sendCloud || sendSSH;
  const credentialsValid = credentialFields.filter((f) => f.pair).every((f, _, pair) => pair.every((p) => filled(p.key) === filled(f.key)))
    && credentialFields.filter((f) => f.pair === "required").every((f) => filled(f.key));
  const save = useMutation({
    mutationFn: () => BackupDestinations.upsert({
      name: form.name,
      ...(newURL ? { url: newURL } : {}),
      ...(password ? { password } : {}),
      ...(sendSSH ? { sshPrivateKey: form.sshPrivateKey, knownHosts: form.knownHosts } : {}),
      ...(sendCloud ? { credentials: sentCredentials } : {}),
    }, destination?.version),
    onError,
    onSuccess: () => {
      invalidateBackupDestinations(qc, cluster, namespace);
      onClose();
    },
  });
  const requiresReplacement = !replaceCredential && (includesCredential(newURL) || sftp || credentialFields.some(field => field.pair === "required"));
  const valid = available && !duplicate && !projected && !requiresReplacement &&
    /^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/.test(form.name) &&
    (destination ? !!(newURL || password || sendSSH || sendCloud) : !!(newURL && password)) &&
    (!newURL || !destination || !hasStoredCredential(destination) || !!password) &&
    (!requireProvider || (credentialsValid && (!sftp || !!(form.sshPrivateKey.trim() && form.knownHosts.trim()))));
  return (
    <fieldset disabled={save.isPending} className="min-w-0 space-y-3 rounded-md border border-border bg-surface/30 p-4">
      <div className="text-sm font-medium">{destination
        ? intl.formatMessage({ id: "web.backups.edit_destination", defaultMessage: "Edit {name}", description: "Open the permitted settings and credential fields for a backup destination" }, { name: destination.name })
        : intl.formatMessage({ id: "web.routes.admin_settings.add_destination", defaultMessage: "Add destination", description: "Admin settings: button that opens the form to add a backup destination, and the heading of that form; keep it short" })}</div>
      {destination && replaceCredential && <p className="text-xs text-muted">{intl.formatMessage({ id: "web.backups.destination_edit_hint", defaultMessage: "To rotate only the password, leave the connection fields blank. To replace provider credentials, enter the complete set. Changing a credentialed URL requires a new repository password and credentials for the new endpoint.", description: "Backup destination update form: distinguish a password rotation from changing the repository or its provider credentials" })}</p>}
      {!destination && <p className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.admin_settings.restic_url_hint_sftp", defaultMessage: "Stored as a Secret labelled {secret}. Restic URL formats: {s3}, {b2}, {azure}, {sftp}, etc.", description: "Admin settings: hint under the backup destination form; {secret} is the Secret label, {s3}, {b2}, {azure} and {sftp} are example Restic URL formats" }, { secret: <span className="font-mono">{intl.formatMessage({ id: "web.routes.admin_settings.gameplane_local_backup_destination_true", defaultMessage: "gameplane.local/backup-destination=true", description: "Admin settings: the Secret label example in the backup destination hint" })}</span>, s3: <span className="font-mono">{intl.formatMessage({ id: "web.routes.admin_settings.s3_host_bucket", defaultMessage: "s3:host/bucket", description: "Admin settings: example Restic URL format for S3" })}</span>, b2: <span className="font-mono">{intl.formatMessage({ id: "web.routes.admin_settings.b2_bucket", defaultMessage: "b2:bucket:/path", description: "Admin settings: example Restic URL format for Backblaze B2" })}</span>, azure: <span className="font-mono">{intl.formatMessage({ id: "web.routes.admin_settings.azure_account_container", defaultMessage: "azure:container:/path", description: "Admin settings: example Restic URL format for Azure" })}</span>, sftp: <span className="font-mono">{intl.formatMessage({ id: "web.routes.admin_settings.sftp_user_host_path", defaultMessage: "sftp:user@host:/path", description: "Admin settings: example Restic URL format for an SFTP server reached over SSH" })}</span> })}</p>}
      <div className="grid gap-3 md:grid-cols-2">
        {!destination && <ClusterField label={intl.formatMessage({ id: "web.routes.admin_settings.name_dns_label", defaultMessage: "Name (DNS label)", description: "Admin settings: label of the destination name field, which must be a DNS label of lowercase letters, digits and dashes (DNS label: technical term, usually left untranslated)" })}>
          <HeroInput
            placeholder={intl.formatMessage({ id: "web.routes.admin_settings.gameplane_backup_repo", defaultMessage: "gameplane-backup-repo", description: "Admin settings: grey example name inside the destination name field, shown only while it is empty" })}
            value={form.name}
            onChange={(e) => setForm({ ...form, name: e.target.value })}
          />
        </ClusterField>}
        {editURL && <ClusterField label={intl.formatMessage({ id: "web.routes.admin_settings.restic_url", defaultMessage: "Restic URL", description: "Admin settings: label of the field for the Restic repository URL (Restic: technical term, usually left untranslated)" })}>
          <HeroInput
            placeholder={intl.formatMessage({ id: "web.routes.admin_settings.s3_s3_example_com_gameplane_bucket", defaultMessage: "s3:s3.example.com/gameplane-bucket", description: "Admin settings: grey example Restic URL inside the URL field, pointing at an S3 bucket (S3: technical term, usually left untranslated)" })}
            value={form.url}
            onChange={e => {
              const url = e.target.value;
              if (url.trim() === form.url.trim()) return setForm({...form,url});
              // Do not carry a typed credential from one recipient to another.
              setForm({...form,url,password:"",sshPrivateKey:"",knownHosts:""});
              setCredentials({});
            }}
          />
        </ClusterField>}
        {replaceCredential && <ClusterField label={intl.formatMessage({ id: "web.routes.admin_settings.repository_password", defaultMessage: "Repository password", description: "Admin settings: label of the password field for the Restic backup repository" })}>
          <HeroInput
            type="password"
            placeholder={intl.formatMessage({ id: "web.routes.admin_settings.strong_unique_passphrase", defaultMessage: "Strong, unique passphrase", description: "Admin settings: grey hint inside the repository password field, suggesting a strong unique passphrase; shown only while it is empty" })}
            value={form.password}
            onChange={(e) => setForm({ ...form, password: e.target.value })}
          />
        </ClusterField>}
      </div>
      {replaceCredential && sftp && (
        <div className="space-y-3">
          <div className="text-sm font-medium">{intl.formatMessage({ id: "web.routes.admin_settings.ssh_connection", defaultMessage: "SSH connection", description: "Admin settings: heading of the SSH fields shown in the backup destination form when the Restic URL is an sftp: address" })}</div>
          <p className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.admin_settings.ssh_connection_hint", defaultMessage: "sftp: repositories log in with an SSH key. Gameplane only connects to a server whose host key is listed under Known hosts.", description: "Admin settings: text under the SSH connection heading of the backup destination form; sftp: is part of a URL and not translated" })}</p>
          <ClusterField
            label={intl.formatMessage({ id: "web.routes.admin_settings.ssh_private_key", defaultMessage: "Private key", description: "Admin settings: label of the field for the SSH private key of an sftp: backup destination" })}
            hint={intl.formatMessage({ id: "web.routes.admin_settings.ssh_private_key_hint", defaultMessage: "An OpenSSH or PEM private key without a passphrase. Add its public key to the user's authorized_keys on the server.", description: "Admin settings: help under the SSH private key field; authorized_keys is a file name and not translated" })}
          >
            <TextArea
              rows={5}
              className="font-mono text-xs"
              placeholder={intl.formatMessage({ id: "web.routes.admin_settings.ssh_private_key_placeholder", defaultMessage: "-----BEGIN OPENSSH PRIVATE KEY-----", description: "Admin settings: grey example inside the SSH private key field, the first line of a key file; not translated" })}
              value={form.sshPrivateKey}
              onChange={(e) => setForm({ ...form, sshPrivateKey: e.target.value })}
            />
          </ClusterField>
          <ClusterField
            label={intl.formatMessage({ id: "web.routes.admin_settings.ssh_known_hosts", defaultMessage: "Known hosts", description: "Admin settings: label of the field for the known_hosts lines that pin the SSH host key of an sftp: backup destination" })}
            hint={intl.formatMessage({ id: "web.routes.admin_settings.ssh_known_hosts_hint", defaultMessage: "One or more known_hosts lines for this server, for example the output of ssh-keyscan. Check the fingerprint against the server before you save.", description: "Admin settings: help under the Known hosts field; known_hosts and ssh-keyscan are technical names and not translated" })}
          >
            <TextArea
              rows={3}
              className="font-mono text-xs"
              placeholder={intl.formatMessage({ id: "web.routes.admin_settings.ssh_known_hosts_placeholder", defaultMessage: "nas.lan ssh-ed25519 AAAAC3NzaC1lZDI1NTE5…", description: "Admin settings: grey example known_hosts line inside the Known hosts field; not translated" })}
              value={form.knownHosts}
              onChange={(e) => setForm({ ...form, knownHosts: e.target.value })}
            />
          </ClusterField>
        </div>
      )}
      {replaceCredential && credentialFields.length > 0 && (
        <div className="space-y-3">
          <div className="text-sm font-medium">{credentialHeading(scheme, intl)}</div>
          {!destination && <p className="text-xs text-muted">{credentialHint(scheme, intl)}</p>}
          <div className="grid gap-3 md:grid-cols-2">
            {credentialFields.map((f) => (
              <ClusterField key={f.key} label={f.label}>
                <HeroInput
                  type={f.secret ? "password" : "text"}
                  autoComplete="off"
                  value={credentials[f.key] ?? ""}
                  onChange={(e) => setCredentials({ ...credentials, [f.key]: e.target.value })}
                />
              </ClusterField>
            ))}
          </div>
        </div>
      )}
      {projected && <ErrorBanner err={intl.formatMessage({
        id:"web.backups.destination_masked", defaultMessage:"Enter a complete repository URL. The displayed address hides sensitive information.",
        description:"A masked URL cannot be used to change a backup destination",
      })}/>}
      {duplicate && <ErrorBanner err={intl.formatMessage({
        id:"web.backups.destination_duplicate", defaultMessage:"A backup destination already uses this name.",
        description:"Do not overwrite an existing destination from Add destination",
      })}/>}
      {requiresReplacement && <ErrorBanner err={intl.formatMessage({
        id:"web.backups.destination_credentials_required", defaultMessage:"This address requires permission to replace credentials.",
        description:"A metadata-only destination editor cannot supply a credential-bearing address",
      })}/>}
      {save.error && <ErrorBanner err={save.error} />}
      <div className="flex justify-end gap-2 pt-1">
        <Button variant="ghost" isDisabled={save.isPending} onPress={onClose}>{intl.formatMessage({ id: "web.routes.admin_settings.cancel", defaultMessage: "Cancel", description: "Admin settings: button that closes an add or set form without saving; keep it short" })}</Button>
        <Button
          onPress={() => valid && !save.isPending && save.mutate()}
          isDisabled={!valid || save.isPending}
        >
          {save.isPending ? intl.formatMessage({ id: "web.routes.admin_settings.saving_destination", defaultMessage: "Saving…", description: "Admin settings: button label while a backup destination is being saved" }) : intl.formatMessage({ id: "web.routes.admin_settings.save_destination", defaultMessage: "Save destination", description: "Admin settings: button label that saves a new backup destination" })}
        </Button>
      </div>
    </fieldset>
  );
}


type FormIntl = ReturnType<typeof useOptionalIntl>;

// One credential input: key is the restic environment variable the API stores
// it under. pair "optional" fields are given together or not at all (an s3:
// bucket the cluster already reaches through a node role); "required" ones
// must be given.
interface CredentialField { key: string; label: string; secret: boolean; pair?: "optional" | "required" }

function credentialFieldsFor(scheme: string, intl: FormIntl): CredentialField[] {
  switch (scheme) {
    case "s3":
      return [
        { key: "AWS_ACCESS_KEY_ID", pair: "optional", secret: false, label: intl.formatMessage({ id: "web.routes.admin_settings.s3_access_key_id", defaultMessage: "Access key ID", description: "Admin settings: label of the S3 access key ID field of a backup destination" }) },
        { key: "AWS_SECRET_ACCESS_KEY", pair: "optional", secret: true, label: intl.formatMessage({ id: "web.routes.admin_settings.s3_secret_access_key", defaultMessage: "Secret access key", description: "Admin settings: label of the S3 secret access key field of a backup destination" }) },
        { key: "AWS_DEFAULT_REGION", secret: false, label: intl.formatMessage({ id: "web.routes.admin_settings.s3_region_optional", defaultMessage: "Region (optional)", description: "Admin settings: label of the optional S3 region field of a backup destination" }) },
      ];
    case "b2":
      return [
        { key: "B2_ACCOUNT_ID", pair: "required", secret: false, label: intl.formatMessage({ id: "web.routes.admin_settings.b2_key_id", defaultMessage: "Key ID", description: "Admin settings: label of the Backblaze B2 application key ID field of a backup destination" }) },
        { key: "B2_ACCOUNT_KEY", pair: "required", secret: true, label: intl.formatMessage({ id: "web.routes.admin_settings.b2_application_key", defaultMessage: "Application key", description: "Admin settings: label of the Backblaze B2 application key field of a backup destination" }) },
      ];
    case "azure":
      return [
        { key: "AZURE_ACCOUNT_NAME", pair: "required", secret: false, label: intl.formatMessage({ id: "web.routes.admin_settings.azure_storage_account_name", defaultMessage: "Storage account name", description: "Admin settings: label of the Azure storage account name field of a backup destination" }) },
        { key: "AZURE_ACCOUNT_KEY", pair: "required", secret: true, label: intl.formatMessage({ id: "web.routes.admin_settings.azure_account_key", defaultMessage: "Account key", description: "Admin settings: label of the Azure storage account key field of a backup destination" }) },
      ];
    default:
      return [];
  }
}

function credentialHeading(scheme: string, intl: FormIntl): string {
  switch (scheme) {
    case "s3": return intl.formatMessage({ id: "web.routes.admin_settings.s3_credentials", defaultMessage: "S3 credentials", description: "Admin settings: heading of the S3 credential fields in the backup destination form" });
    case "b2": return intl.formatMessage({ id: "web.routes.admin_settings.b2_credentials", defaultMessage: "B2 credentials", description: "Admin settings: heading of the Backblaze B2 credential fields in the backup destination form" });
    default: return intl.formatMessage({ id: "web.routes.admin_settings.azure_credentials", defaultMessage: "Azure credentials", description: "Admin settings: heading of the Azure credential fields in the backup destination form" });
  }
}

function credentialHint(scheme: string, intl: FormIntl): string {
  switch (scheme) {
    case "s3": return intl.formatMessage({ id: "web.routes.admin_settings.s3_credentials_hint", defaultMessage: "The access key restic signs in with. Leave both empty only when the cluster already gives pods access to the bucket, for example an AWS node role.", description: "Admin settings: help under the S3 credentials heading of the backup destination form" });
    case "b2": return intl.formatMessage({ id: "web.routes.admin_settings.b2_credentials_hint", defaultMessage: "An application key from Backblaze with access to this bucket.", description: "Admin settings: help under the B2 credentials heading of the backup destination form" });
    default: return intl.formatMessage({ id: "web.routes.admin_settings.azure_credentials_hint", defaultMessage: "The storage account that holds the container, and one of its access keys.", description: "Admin settings: help under the Azure credentials heading of the backup destination form" });
  }
}
