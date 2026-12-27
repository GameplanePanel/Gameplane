import { Checkbox, Description, Input, Label } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { ModuleSourceType } from "@/types";

interface Transport {
  type: ModuleSourceType;
  url: string;
  insecure: boolean;
  secretName: string;
}

function validRemote(f: Transport, canLink: boolean) {
  const raw = f.url.trim();
  if (f.type === "local" || f.type === "upload") return true;
  if (f.type === "git" && /^[\w.~-]+@[\w.-]+:/.test(raw)) {
    return canLink || (raw.startsWith("git@") && !/[?#]/.test(raw));
  }
  if (f.type === "git" && !/^(https|ssh):\/\//.test(raw)) return false;
  if (f.type === "http" && !(raw.startsWith("https://") || (f.insecure && raw.startsWith("http://")))) return false;
  try {
    const parsed = new URL(f.type === "oci" && !raw.includes("://") ? "https://" + raw : raw);
    const publicUser = !parsed.username || (f.type === "git" && parsed.protocol === "ssh:" && parsed.username === "git");
    return !!parsed.hostname && (canLink || (publicUser && !parsed.password && !parsed.search && !parsed.hash));
  } catch {
    return false;
  }
}

/** A delegated editor may retain a saved reference on its existing recipient,
 * or explicitly drop it. Even an administrator needs a different reference
 * for a different recipient. Projected URLs can also hide credentials. */
export function sourceTransport(current: Transport, saved: Transport | undefined, redacted: boolean, canLink: boolean) {
  const sameURL = saved?.type === current.type && saved.url === current.url.trim();
  const sameRecipient = sameURL && current.insecure === saved.insecure;
  const secret = current.secretName.trim();
  const retained = !!secret && secret === saved?.secretName;
  const sameSecret = sameRecipient && retained;
  const hidden = redacted && sameURL;
  return {
    sameRecipient, sameSecret,
    lockTLS: hidden || sameSecret,
    allowed: (sameRecipient || validRemote(current, canLink)) &&
      (!hidden || sameRecipient) && (!secret || (retained ? sameRecipient : canLink)),
  };
}

interface CredentialProps {
  current: Transport;
  saved?: Transport;
  canLink: boolean;
  sameRecipient: boolean;
  onChange: (name: string) => void;
}

export function ModuleSourceCredential({ current, saved, canLink, sameRecipient, onChange }: CredentialProps) {
  const intl = useOptionalIntl();
  const { type, secretName } = current;
  if (type === "local" || type === "upload") return null;
  const id = type + "-secret";
  const retained = sameRecipient && !!saved?.secretName && secretName === saved.secretName;
  return <div className="flex flex-col gap-1.5">
    {!canLink && !!saved?.secretName && <Checkbox
      isSelected={retained}
      isDisabled={!sameRecipient}
      onChange={(keep) => onChange(keep && sameRecipient ? saved.secretName : "")}
      className="flex-row items-center gap-2"
    >
      <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
      <Checkbox.Content className="text-xs font-normal text-fg">{intl.formatMessage({ id: "web.components.modules.source_dialog.keep_credential", defaultMessage: "Keep existing credential", description: "Module source editor checkbox retaining a credential on the original recipient." })}</Checkbox.Content>
    </Checkbox>}
    {(canLink || retained) && <>
      <Label htmlFor={id} className="text-xs leading-4 font-normal text-muted">
        {type === "oci" ? intl.formatMessage({ id: "web.components.modules.source_dialog.pull_secret", defaultMessage: "Pull secret", description: "Source dialog: label above the pull secret name field for registry sources; the secret holds registry credentials" }) : intl.formatMessage({ id: "web.components.modules.source_dialog.credentials_secret", defaultMessage: "Credentials secret", description: "Source dialog: label above the credentials secret name field, shown for git and archive sources; the secret holds access credentials" })}
      </Label>
      <Input
        id={id}
        value={secretName}
        readOnly={!canLink}
        onChange={(e) => { if (canLink) onChange(e.target.value); }}
        placeholder={type === "oci" ? intl.formatMessage({ id: "web.components.modules.source_dialog.registry_creds", defaultMessage: "registry-creds", description: "Source dialog: example value shown inside the empty pull secret field; a sample secret name, not a default value" }) : type === "git"
          ? intl.formatMessage({ id: "web.components.modules.source_dialog.gh_creds", defaultMessage: "gh-creds", description: "Source dialog: example value shown inside the empty credentials secret field; a sample secret name, not a default value" })
          : intl.formatMessage({ id: "web.components.modules.source_dialog.archive_creds", defaultMessage: "archive-creds", description: "Source dialog: example value shown inside the empty credentials secret field for archive sources; a sample secret name, not a default value" })}
      />
    </>}
    {canLink && <Description className="text-[11px] leading-[14px] text-muted">
      {type === "oci" ? intl.formatMessage({ id: "web.components.modules.source_dialog.dockerconfigjson_secret_in_the_operator", defaultMessage: "dockerconfigjson Secret in the operator namespace (optional).", description: "Source dialog: hint under the pull secret field saying it is an optional dockerconfigjson Secret in the operator namespace; dockerconfigjson is a technical term, usually left untranslated" }) : type === "git"
        ? intl.formatMessage({ id: "web.components.modules.source_dialog.secret_with_token_username_password", defaultMessage: "Secret with token / username+password (https) or ssh-privatekey + known_hosts (ssh). Optional.", description: "Source dialog: hint under the credentials secret field saying the secret holds a token or username and password for https, or an SSH key and known hosts for ssh; the field is optional" })
        : intl.formatMessage({ id: "web.components.modules.source_dialog.secret_with_token_bearer_or_username", defaultMessage: "Secret with token (Bearer) or username+password. Optional.", description: "Source dialog: hint under the archive credentials secret field saying the secret holds a Bearer token or a username and password; the field is optional" })}
    </Description>}
    {canLink && !!saved?.secretName && <Description className="text-[11px] leading-[14px] text-muted">
      {intl.formatMessage({ id: "web.components.modules.source_dialog.change_credential", defaultMessage: "To change the recipient, choose a different Secret or clear this field.", description: "Module source editor hint for administrators changing a recipient. Secret refers to a Kubernetes Secret." })}
    </Description>}
    {!canLink && <Description className="text-[11px] leading-[14px] text-muted">
      {retained && <>{intl.formatMessage({ id: "web.components.modules.source_dialog.drop_credential", defaultMessage: "Clear this option to change the source address or TLS settings.", description: "Module source editor hint while retaining a saved credential." })}{" "}</>}
      {intl.formatMessage({ id: "web.components.modules.source_dialog.link_credential", defaultMessage: "Only a primary administrator can link a new credential.", description: "Module source editor hint for delegated editors." })}
    </Description>}
  </div>;
}
