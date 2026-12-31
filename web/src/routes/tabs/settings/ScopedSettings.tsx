import { useEffect, useState, type ReactNode } from "react";
import { useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, Tabs } from "@heroui/react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { api, APIError, settingsRevisionHeaders } from "@/lib/api";
import { MAX_SAVE_ATTEMPTS, isWriteConflict } from "@/lib/backupBeforeChange";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useMediaQuery } from "@/lib/media";
import { useServerAddressPools } from "@/lib/clusterChoices";
import { resourceKey, useResourceClient, type ResourceTarget } from "@/lib/resourceTarget";
import { useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import { booleanChoice, CONFIG_REDACTED_MARKER } from "@/lib/validation";
import { AddressPoolField } from "@/components/server/AddressPoolField";
import { ManagedContentField } from "@/components/server/ManagedContentField";
import { plainLaunchArguments } from "@/lib/contentConfig";
import { resolveCustomVersion, selectedVersion, versionChoice } from "@/lib/customVersion";
import { publicCertificatePem, settingFieldLabel, settingLabels, validShutdownGrace } from "@/lib/settingFields";
import { versionChangeRisks, type VersionOptions, type VersionRisk, type VersionSelection } from "@/lib/versionChange";
import { validRolloutEdit, validTemplateRollout } from "@/lib/templateRollout";
import { VersionPicker } from "./Version";
import { TemplateRolloutEditor } from "./TemplateRolloutEditor";
import { VersionChangeDialog } from "./VersionChangeDialog";
import { ScopedTunnelCredentials } from "./ScopedTunnelCredentials";
import { tunnelRecipient, useTunnelPresence } from "./useTunnelPresence";
import { editableControl, fieldPreview, useSettingsDrafts, useTypedSettings, type Draft, type Section } from "./useTypedSettings";

const messages = defineMessages({
  save: {
    id: "web.routes.tabs.settings.save_changes",
    defaultMessage: "Save changes",
    description: "Settings: label of the button that saves the server settings",
  },
  discard: {
    id: "web.routes.tabs.settings.discard",
    defaultMessage: "Discard",
    description:
      "Settings tab: footer button that throws away unsaved settings edits; disabled when nothing changed; keep it short",
  },
  addressPool: {
    id: "web.routes.tabs.settings.networking.address_pool",
    defaultMessage: "Address pool",
    description: "Networking: field label for the load balancer address pool name",
  },
  hostname: {
    id: "web.routes.tabs.settings.networking.hostname",
    defaultMessage: "Hostname",
    description:
      "Networking: field label for an optional hostname, used for Tailscale or for ingress and external-dns annotations",
  },
  loading: {
    id: "web.routes.tabs.settings.loading",
    defaultMessage: "Loading…",
    description:
      "Settings tab: loading text shown while the settings are fetched or a settings section is still loading",
  },
  inherit: {
    id: "web.routes.tabs.settings.scoped.inherit",
    defaultMessage: "Use default",
    description: "Server setting: remove the field override and use the configured default.",
  },
  passwordSet: {
    id: "web.routes.tabs.settings.scoped.password_set",
    defaultMessage: "Password set",
    description: "A password setting already has a saved value. Only a replacement can be entered.",
  },
  image: {
    id: "web.routes.tabs.settings.scoped.image",
    defaultMessage: "Use image default",
    description: "Security setting: select the container image's default user or group.",
  },
  conflict: {
    id: "web.routes.tabs.settings.scoped.conflict",
    defaultMessage: "This server changed. Discard your edits to load its current settings.",
    description: "Server settings: the displayed server UID or resource version no longer matches.",
  },
  denied: {
    id: "web.routes.tabs.settings.scoped.denied",
    defaultMessage: "This change is unavailable for the selected server.",
    description: "A server field or the operation required by the proposed value is unavailable.",
  },
});

function displayInput(value: unknown, kind: string, choices?: string[]): string {
  if (value == null || value === CONFIG_REDACTED_MARKER) return "";
  if (kind === "string" && choices?.length === 2 && choices[0] === "true" && choices[1] === "false") {
    return booleanChoice(String(value)) ?? String(value);
  }
  if (kind === "security-id" && typeof value === "object") {
    const id = value as { value?: number; useImageDefault?: boolean };
    return id.useImageDefault ? "image" : String(id.value ?? "");
  }
  if (typeof value === "object") return JSON.stringify(value, null, 2);
  return String(value);
}

function parseInput(text: string, kind: string): { valid: boolean; value: unknown } {
  if (text === "") return { valid: true, value: null };
  if (kind === "security-id" && text === "image") return { valid: true, value: { useImageDefault: true } };
  if (kind === "integer" || kind === "security-id") {
    const n = Number(text);
    return {
      valid: /^\d+$/.test(text) && Number.isSafeInteger(n),
      value: kind === "security-id" ? { value: n } : n,
    };
  }
  if (kind === "boolean") return { valid: text === "true" || text === "false", value: text === "true" };
  if (kind === "json") {
    try {
      return { valid: true, value: JSON.parse(text) };
    } catch {
      return { valid: false, value: null };
    }
  }
  return { valid: text !== CONFIG_REDACTED_MARKER, value: text };
}

export function ScopedSettings({
  target,
  sections,
  initialSection,
  extraPanel,
  onDirtyChange,
}: {
  target: ResourceTarget;
  sections: { key: string; label: MessageDescriptor }[];
  initialSection?: string;
  extraPanel: (key: string) => ReactNode;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const intl = useOptionalIntl();
  const [selected, setSelected] = useState(initialSection);
  const mobile = useMediaQuery("(max-width: 767px)");
  const { drafts, changeDraft } = useSettingsDrafts();
  const section = sections.find((s) => s.key === selected)?.key ?? sections[0]?.key;
  const dirty = Object.keys(drafts).length > 0;
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  if (!section) return null;
  return (
    <div className="flex min-h-0 flex-col gap-4 p-4 md:flex-row">
      <nav className="overflow-x-auto md:w-52 md:shrink-0">
        <Tabs
          selectedKey={section}
          onSelectionChange={(key) => setSelected(String(key))}
          orientation={mobile ? "horizontal" : "vertical"}
        >
          <Tabs.List>
            {sections.map((s) => (
              <Tabs.Tab key={s.key} id={s.key}>
                {intl.formatMessage(s.label)}
              </Tabs.Tab>
            ))}
          </Tabs.List>
        </Tabs>
      </nav>
      <div className="min-w-0 flex-1">
        {extraPanel(section) ?? (
          <FieldEditor
            key={section}
            target={target}
            section={section}
            draft={drafts[section]}
            changeDraft={(draft) => changeDraft(section, draft)}
          />
        )}
      </div>
    </div>
  );
}

// A risky version change waiting for the user's confirmation.
interface PendingVersion {
  options?: VersionOptions;
  from: VersionSelection;
  to: VersionSelection;
  risks: VersionRisk[];
}

export function FieldEditor({
  target,
  section,
  draft,
  changeDraft,
}: {
  target: ResourceTarget;
  section: string;
  draft?: Draft;
  changeDraft: (next?: Draft) => void;
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const { queryKey, data, path, loading, refetch } = useTypedSettings(target, section);
  const networking = section === "networking";
  const tunnel = useTunnelPresence(target, networking && data?.controls?.["tunnel.credentials"]?.kind === "credentials" &&
    Object.hasOwn(data.fields, "tunnel.credentials"));
  const recipientLocked = networking && (data?.fields["tunnel.enabled"] === true ||
    tunnel.read && (!tunnel.status || tunnel.bound));
  const canEnable = !tunnel.read || tunnel.status?.configured === true;
  // Reopening this section while its PUT is in flight must not offer a second
  // edit that would then be cleared by the first request's success handler.
  const [pendingVersion, setPendingVersion] = useState<PendingVersion | null>(null);
  const saving = useIsMutating({mutationKey: queryKey}) > 0 || (networking && tunnel.saving);
  const baseline = draft?.base ?? data;
  const pools = useServerAddressPools(useResourceClient(target), target,
    networking && editableControl(data?.controls?.addressPool, baseline?.controls?.addressPool));
  const values: Record<string, unknown> = {};
  const requests: Record<string, ActionRequest> = {};
  let valid = !!draft && !!data && !!baseline?.resourceVersion;
  let stale = false;
  for (const [key, text] of Object.entries(draft?.edits ?? {})) {
    const ctrl = data?.controls?.[key];
    // Do not reinterpret an earlier password as ordinary text if the live
    // template changes. That would put the secret in a preview and cache key.
    if (!editableControl(ctrl, baseline?.controls?.[key]) || !data || !Object.hasOwn(data.fields, key) ||
        (ctrl.removalOnly && text !== "")) {
      valid = false;
      stale = true;
      continue;
    }
    if (section === "version" && key === "version") {
      const { customVersion } = versionChoice(text);
      const choices = ctrl.versionChoices;
      if (!choices || (customVersion && !resolveCustomVersion(choices.customVersion, customVersion).ok)) {
        valid = false;
        continue;
      }
    }
    const parsed = parseInput(text, ctrl.kind);
    if (section === "version" && key === "templateRollout" &&
      (ctrl.kind !== "json" || !validRolloutEdit(parsed.value, ctrl.desiredTemplateRevision))) {
      valid = false;
      continue;
    }
    if (section === "lifecycle" && key === "terminationGracePeriodSeconds" && !validShutdownGrace(parsed.value)) {
      valid = false;
      continue;
    }
    if (networking && (tunnelRecipient(key) && recipientLocked ||
      key === "tunnel.frp.caCertificate" && (ctrl.kind !== "string" || !publicCertificatePem(parsed.value)) ||
      key === "tunnel.enabled" && parsed.value === true && !canEnable ||
      key === "tunnel.provider" && !["frp","tailscale","playit"].includes(text))) {
      valid = false;
      continue;
    }
    if (!parsed.valid || (ctrl.contentControl === "appendMods" && !plainLaunchArguments(text))) {
      valid = false;
      continue;
    }
    values[key] = parsed.value;
    requests[key] = fieldPreview(section, key, parsed.value, ctrl.kind === "password");
  }
  const permitted = useServerActionDecisions(target, requests);
  const writable =
    valid && Object.keys(values).length > 0 && Object.keys(requests).every((key) => permitted(key));
  const canSave = writable && !saving;
  const save = useMutation({
    mutationKey: queryKey,
    mutationFn: async ({ backedUp = false }: { backedUp?: boolean }) => {
      // Not canSave: a render between mutate() and this call already sees this
      // save as the one in progress.
      if (!writable || !baseline || baseline.uid !== target.uid)
        throw new Error(intl.formatMessage(messages.denied));
      const write = (reviewed: Section) => api<Section>(path, {
        method: "PUT",
        cluster: target.cluster,
        headers: settingsRevisionHeaders(reviewed.settingsRevision),
        body: { uid: reviewed.uid, resourceVersion: reviewed.resourceVersion, fields: values },
      });
      if (!backedUp) return write(baseline);
      // The backup itself changed the server's revision, and the operator may
      // still be updating the server. Only the edited fields must be unchanged.
      for (let attempt = 1; ; attempt++) {
        const latest = await api<Section>(path, { cluster: target.cluster, captureSettingsRevision: true });
        const changed = latest.uid !== baseline.uid || Object.keys(values).some((key) =>
          JSON.stringify(latest.fields[key]) !== JSON.stringify(baseline.fields[key]) ||
          !editableControl(latest.controls?.[key], baseline.controls?.[key]));
        if (changed) throw new APIError(409, intl.formatMessage(messages.conflict));
        try {
          return await write(latest);
        } catch (error) {
          if (attempt >= MAX_SAVE_ATTEMPTS || !isWriteConflict(error)) throw error;
        }
      }
    },
    onSuccess: async () => {
      changeDraft();
      await Promise.all([
        qc.invalidateQueries({ queryKey: resourceKey(target, "typed-settings") }),
        qc.invalidateQueries({ queryKey: resourceKey(target, "server") }),
          networking && qc.invalidateQueries({ queryKey: tunnel.queryKey }),
      ]);
    },
  });
  // Kept mounted when a refresh fails, so that does not end a running backup.
  const versionDialog = pendingVersion && (
    <VersionChangeDialog
      key="version-change"
      target={target}
      {...pendingVersion}
      onCancel={() => setPendingVersion(null)}
      onProceed={({ backedUp }) => {
        setPendingVersion(null);
        save.mutate({ backedUp });
      }}
    />
  );
  if (loading) return <p role="status">{intl.formatMessage(messages.loading)}</p>;
  if (!data || !baseline) return <>{versionDialog}<p role="alert">{intl.formatMessage(messages.denied)}</p></>;
  const locked = saving || pendingVersion !== null;
  const requestSave = () => {
    if (!canSave || locked) return;
    const edited = section === "version" ? draft?.edits.version : undefined;
    if (edited !== undefined) {
      const options = data.controls?.version?.versionChoices;
      const from = versionChoice(displayInput(baseline.fields.version, "string"));
      const to = versionChoice(edited);
      const risks = versionChangeRisks(options, from, to);
      if (risks.length > 0) {
        setPendingVersion({ options, from, to, risks });
        return;
      }
    }
    save.mutate({});
  };
  const change = (key: string, text: string, useDefault = false) => {
    const control = data.controls?.[key];
    if (locked || !editableControl(control, baseline.controls?.[key])) return;
    save.reset();
    const edits = { ...draft?.edits };
    const original = baseline.fields[key];
    if (control.removalOnly && useDefault) edits[key] = "";
    else if (control.removalOnly || text === displayInput(original, control.kind, control.choices) &&
      !(useDefault && original === CONFIG_REDACTED_MARKER))
      delete edits[key];
    else edits[key] = text;
    changeDraft({ base: baseline, edits });
  };
  const inputStyle =
    "min-h-9 w-full max-w-xl rounded-md border border-border bg-surface px-3 py-1.5 text-sm disabled:opacity-65";
  return (
    <>{versionDialog}<div className="space-y-5">
      {Object.entries(data.fields).map(([key, val]) => {
        const control = data.controls?.[key];
        const kind = control?.kind ?? "string";
        if (kind === "credentials")
          return (
            <ScopedTunnelCredentials
              key={key}
              target={target}
              resourceVersion={data.resourceVersion}
              settingsRevision={data.settingsRevision}
              controls={tunnel}
              savedProvider={data.fields["tunnel.provider"]}
              enabled={data.fields["tunnel.enabled"] === true}
              locked={locked || !!draft}
            />
          );
        const label =
          settingFieldLabel(intl, section, key) ||
          control?.label ||
          (networking && key === "addressPool"
            ? intl.formatMessage(messages.addressPool)
            : key === "hostname"
            ? intl.formatMessage(messages.hostname)
            : key
                .replaceAll(".", " · ")
                .replace(/([a-z])([A-Z])/g, "$1 $2")
                .replace(/^./, (c) => c.toUpperCase()));
        const editable = editableControl(control,baseline.controls?.[key]);
        if (control?.removalOnly || (control?.contentControl && control.contentControl !== "appendMods")) {
          return <ManagedContentField key={key} label={label}
            canRemove={editable && control.removalOnly}
            removing={editable && draft?.edits[key] === ""}
            onRemove={() => change(key,"",true)} onUndo={() => change(key,"")} disabled={locked}/>;
        }
        const text = (editable ? draft?.edits[key] : undefined) ?? displayInput(val, kind, control?.choices);
        const disabled = !editable || locked || (recipientLocked && tunnelRecipient(key));
        if (section === "version" && key === "templateRollout") {
          const parsed = parseInput(text, kind);
          if (kind !== "json" || !parsed.valid || !validTemplateRollout(parsed.value)) {
            return <p key={key} role="alert">{intl.formatMessage(messages.denied)}</p>;
          }
          return <TemplateRolloutEditor key={key} value={parsed.value} desired={control?.desiredTemplateRevision}
            disabled={disabled} onChange={value => change(key, displayInput(value, kind))} />;
        }
        if (section === "version" && key === "version") {
          const readOnly = disabled || !control?.versionChoices;
          return <div key={key} className="space-y-3">
            <VersionPicker value={versionChoice(text)} options={control?.versionChoices} disabled={readOnly}
              stored={versionChoice(displayInput(baseline.fields[key], kind))}
              onChange={(choice) => change(key, selectedVersion(choice))} />
            {!readOnly && text && <Button size="sm" variant="outline" onPress={() => change(key, "", true)}>
              {intl.formatMessage(messages.inherit)}
            </Button>}
          </div>;
        }
        if (networking && key === "addressPool" && editable && kind === "string") {
          return <AddressPoolField key={key} label={label} labelClassName="block text-sm font-medium" className="max-w-xl space-y-1"
            value={text} onChange={(name) => change(key, name)} choices={pools} disabled={disabled}
            hint={pools.data?.manager === "none" ? intl.formatMessage({ id: "web.routes.tabs.settings.networking.this_cluster_has_no_metallb_or_cilium", defaultMessage: "This cluster has no MetalLB or Cilium address manager. Your pool and address preference will be saved but never applied.", description: "Networking: note under the no-address-manager warning; without MetalLB or Cilium the pool and address preference are saved but never applied" }) : undefined} />;
        }
        const provider = networking && key === "tunnel.provider";
        const options = provider ? ["frp","tailscale","playit"] :
          kind === "boolean" ? ["true", "false"] : kind === "password" ? undefined : control?.choices;
        const status = data.securityStatus?.[key];
        const shutdown = section === "lifecycle" && key === "terminationGracePeriodSeconds";
        const invalidShutdown = shutdown && text !== "" && (!/^\d+$/.test(text) || !validShutdownGrace(Number(text)));
        const ca = networking && key === "tunnel.frp.caCertificate" && kind === "string";
        const invalidCA = ca && !publicCertificatePem(text || null);
        return (
          <div key={key} className="space-y-1">
            <label className="block text-sm font-medium">
              <span className="mb-1 block">{label}</span>
              {options?.length ? (
                <select
                  className={inputStyle}
                  disabled={disabled}
                  value={text}
                  onChange={(e) => change(key, e.target.value)}
                >
                  <option value="" disabled={provider}>{intl.formatMessage(messages.inherit)}</option>
                  {options.map((value) => (
                    <option key={value} value={value}
                      disabled={networking && key === "tunnel.enabled" && value === "true" && !canEnable}>
                      {value}
                    </option>
                  ))}
                </select>
              ) : kind === "json" || ca ? (
                <textarea
                  className={inputStyle + " font-mono"}
                  aria-invalid={invalidCA || undefined}
                  rows={4}
                  spellCheck={false}
                  disabled={disabled}
                  value={text}
                  onChange={(e) => change(key, e.target.value)}
                />
              ) : (
                <input
                  className={inputStyle}
                  disabled={disabled}
                  type={kind === "password" ? "password" : "text"}
                  inputMode={
                    ["integer", "numeric-string", "security-id"].includes(kind) ? "numeric" : undefined
                  }
                  autoComplete={kind === "password" ? "new-password" : "off"}
                  aria-invalid={invalidShutdown || undefined}
                  value={text === "image" && kind === "security-id" ? "" : text}
                  placeholder={
                    kind === "security-id" && text === "image"
                      ? intl.formatMessage(messages.image)
                      : val === CONFIG_REDACTED_MARKER
                      ? intl.formatMessage(messages.passwordSet)
                      : undefined
                  }
                  onChange={(e) => change(key, e.target.value)}
                />
              )}
            </label>
            {invalidShutdown && <p role="alert" className="text-xs text-danger">{intl.formatMessage(settingLabels.shutdownRange)}</p>}
            {ca && <p className="text-xs text-muted">{intl.formatMessage(settingLabels.caHint)}</p>}
            {invalidCA && <p role="alert" className="text-xs text-danger">{intl.formatMessage(settingLabels.caInvalid)}</p>}
            {editable && control.contentControl === "appendMods" && draft?.edits[key] !== undefined && !plainLaunchArguments(text) && (
              <p className="text-xs text-danger" role="alert">
                {intl.formatMessage({ id: "web.lib.validation.launch_arguments", defaultMessage: "Use plain launch arguments without mod flags.", description: "Configuration field shared with the template's appended mod list" })}
              </p>
            )}
            {!disabled && (kind === "security-id" || val === CONFIG_REDACTED_MARKER) && (
              <div className="flex gap-2">
                {kind === "security-id" && (
                  <Button size="sm" variant="ghost" onPress={() => change(key, "image")}>
                    {intl.formatMessage(messages.image)}
                  </Button>
                )}
                <Button size="sm" variant="ghost" onPress={() => change(key, "", true)}>
                  {intl.formatMessage(messages.inherit)}
                </Button>
              </div>
            )}
            {status && (
              <p className="text-xs text-muted">
                {intl.formatMessage(
                  {
                    id: "web.routes.tabs.settings.scoped.status",
                    defaultMessage: "Desired: {desired} · Applied: {applied}",
                    description: "Security setting: desired and current applied values for this field only.",
                  },
                  {
                    desired: String(status.desired?.value ?? "—"),
                    applied: String(status.applied?.value ?? "—"),
                  },
                )}
              </p>
            )}
          </div>
        );
      })}
      {(save.isError || stale) && (
        <p role="alert" className="text-sm text-danger">
          {stale || (save.error instanceof APIError && save.error.status === 409)
            ? intl.formatMessage(messages.conflict)
            : intl.formatMessage(messages.denied)}
        </p>
      )}
      {draft || Object.entries(data.controls ?? {}).some(([key, control]) => editableControl(control, baseline.controls?.[key])) ? (
        <div className="flex gap-2">
          <Button
            size="sm"
            variant="ghost"
            isDisabled={!draft || locked}
            onPress={() => {
              changeDraft();
              save.reset();
              void refetch();
            }}
          >
            {intl.formatMessage(messages.discard)}
          </Button>
          <Button size="sm" isDisabled={!canSave || locked} onPress={requestSave}>
            {intl.formatMessage(messages.save)}
          </Button>
        </div>
      ) : section === "game" && (
        <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.you_need_permission_to_change_this", defaultMessage: "You need permission to change this server's settings.", description: "Settings tab: footer text shown to users who can view but not change this server's settings" })}</p>
      )}
    </div></>
  );
}
