import { useMemo } from "react";
import type { GameServer, GameTemplate } from "@/types";
import { hasServerAction, useResourceAccess, resourceCan, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import { publicCertificatePem, validShutdownGrace } from "@/lib/settingFields";
import { validRolloutEdit, validTemplateRollout } from "@/lib/templateRollout";
import { contentEnvironment, plainLaunchArguments } from "@/lib/contentConfig";
import { selectedVersion } from "@/lib/customVersion";
import { credentialEnvironment, reservedEnvironmentSecrets } from "@/lib/configCredentials";
import { CONFIG_REDACTED_MARKER } from "@/lib/validation";
import { editableControl, fieldPreview, gameVersionControl, useTypedSettings } from "./useTypedSettings";
import { networkingChanges, sameTunnel, tunnelRecipient, useTunnelPresence } from "./useTunnelPresence";
import type { SectionKey } from "./sections";

const securityKeys = ["runAsUser", "runAsGroup", "fsGroup", "volumeOwnershipCheck"] as const;

export function useFullSettingsControls(
  target: ResourceTarget,
  selected: SectionKey,
  baseline: GameServer | null,
  draft: GameServer | null,
  template?: GameTemplate,
) {
  const access = useResourceAccess();
  const canSecurity = resourceCan(access?.permissions ?? [], "servers:security");
  const securityChanges = securityKeys.filter(key =>
    JSON.stringify(baseline?.spec.security?.[key]) !== JSON.stringify(draft?.spec.security?.[key]));
  const security = useTypedSettings(target, "security", canSecurity && (selected === "security" || securityChanges.length > 0));
  const securityFields = securityKeys.filter(key => security.data?.controls?.[key]?.editable === true &&
    Object.hasOwn(security.data.fields, key));
  const requests: Record<string, ActionRequest> = networkingChanges(baseline?.spec.networking, draft?.spec.networking);
  let valid = true;
  const selection = selectedVersion(draft?.spec);
  const versionChanged = selection !== selectedVersion(baseline?.spec);
  const rollout = draft?.spec.templateRollout;
  const rolloutChanged = JSON.stringify(rollout) !== JSON.stringify(baseline?.spec.templateRollout);
  // The installed template may support rollout even without a game version catalog.
  const catalog = !!template?.spec.versions?.length || !!template?.spec.customVersion;
  const version = useTypedSettings(target, "version", !!draft && hasServerAction(access, "settings.version.view") &&
    (!catalog || selected === "version" || versionChanged || rolloutChanged));
  const catalogControl = gameVersionControl(version.data);
  const canEditVersion = catalogControl?.editable === true;
  const rolloutControl = version.data && Object.hasOwn(version.data.fields, "templateRollout") &&
    version.data.controls?.templateRollout?.kind === "json" && validTemplateRollout(rollout)
    ? version.data.controls.templateRollout : undefined;
  if (versionChanged) {
    if (!canEditVersion) valid = false;
    else requests.version = fieldPreview("version", "version", selection || null, false);
  }
  if (rolloutChanged) {
    if (!rolloutControl?.editable || !validRolloutEdit(rollout, rolloutControl.desiredTemplateRevision)) valid = false;
    else requests.templateRollout = {
      ...httpAction("settings.version.edit", "PUT /servers/{name}"),
      selector: {field: "templateRollout"}, value: rollout ?? null,
    };
  }
  const shutdown = draft?.spec.terminationGracePeriodSeconds;
  if (shutdown !== baseline?.spec.terminationGracePeriodSeconds) {
    if (!validShutdownGrace(shutdown)) valid = false;
    else requests.terminationGracePeriodSeconds = {
      ...httpAction("settings.lifecycle.edit", "PUT /servers/{name}"),
      selector: {field: "terminationGracePeriodSeconds"}, value: shutdown ?? null,
    };
  }
  if (draft?.spec.image !== baseline?.spec.image && !access?.canOverrideImage) valid = false;
  for (const key of securityChanges) {
    if (!securityFields.includes(key)) valid = false;
    else requests["security." + key] = fieldPreview("security", key, draft?.spec.security?.[key] ?? null, false);
  }

  const aliases = useMemo(() => template && contentEnvironment(template), [template]);
  const managed = template?.spec.configSchema?.filter(field => field.contentControl) ?? [];
  const changed = (key: string) => baseline?.spec.config?.[key] !== draft?.spec.config?.[key];
  const game = useTypedSettings(target, "game", managed.length > 0 &&
    (selected === "config" || managed.some(field => changed(field.name))));
  const locked = new Set<string>();
  const removalOnly = new Set<string>();
  for (const field of managed) {
    const key = field.name;
    const control = game.data?.controls?.[key];
    const value = draft?.spec.config?.[key];
    if (!editableControl(control, control) || control.contentControl !== field.contentControl ||
        !game.data || !Object.hasOwn(game.data.fields, key)) {
      locked.add(key);
      if (changed(key)) valid = false;
      continue;
    }
    if (control.removalOnly) removalOnly.add(key);
    if (!changed(key)) continue;
    if (value !== undefined && (control.removalOnly || !plainLaunchArguments(value))) {
      valid = false;
      continue;
    }
    requests["game." + key] = fieldPreview("game", key, value ?? null,
      control.kind === "password" || field.type === "password");
  }

  // A raw alias may contain a private credential. Its redaction marker is
  // positional, so even editing another row can invalidate the round trip.
  const credentials = template && credentialEnvironment(template);
  const reserved = reservedEnvironmentSecrets(baseline,draft,template);
  const restrictedEnv = baseline?.spec.env?.some(row => credentials?.has(row.name) ||
    row.valueFrom && (!row.valueFrom.secretKeyRef || Object.keys(row.valueFrom).length !== 1));
  const envLocked = !aliases || baseline?.spec.env?.some(row =>
    aliases.has(row.name) || row.value === CONFIG_REDACTED_MARKER) === true;
  const env = draft?.spec.env ?? [];
  const envChanged = JSON.stringify(env) !== JSON.stringify(baseline?.spec.env ?? []);
  const before = baseline?.spec.networking?.tunnel;
  const after = draft?.spec.networking?.tunnel;
  const tunnelChanged = !sameTunnel(before, after);
  const tunnel = useTunnelPresence(target, hasServerAction(access,"settings.networking.view") &&
    (selected === "networking" || tunnelChanged));
  if (tunnelChanged) {
    const ca = requests["networking.tunnel.frp.caCertificate"];
    if (ca && !publicCertificatePem(ca.value)) {
      delete requests["networking.tunnel.frp.caCertificate"];
      valid = false;
    }
    if (after?.enabled && !before?.enabled && tunnel.status?.configured !== true) valid = false;
    if (Object.values(requests).some(item => tunnelRecipient(item.selector?.field ?? "")) &&
      (!tunnel.status || tunnel.bound || before?.enabled)) valid = false;
  }
  if (tunnel.saving) valid = false;
  if (envChanged || tunnelChanged) {
    if (env.some(row => reserved.has(row.valueFrom?.secretKeyRef?.name ?? ""))) valid = false;
  }
  if (envChanged) {
    const names = new Set(env.map(row => row.name));
    if (envLocked || restrictedEnv || names.size !== env.length || env.some(row => {
      const secret = row.valueFrom?.secretKeyRef;
      return !/^[A-Z_][A-Z0-9_]*$/.test(row.name) || aliases?.has(row.name) || credentials?.has(row.name) ||
        row.value === CONFIG_REDACTED_MARKER || (row.valueFrom && (!secret ||
          secret.name.length > 253 || !secret.name.split(".").every(part => /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(part)) ||
          !/^[a-zA-Z0-9_.-]+$/.test(secret.key)));
    })) valid = false;
  }
  // When a template becomes private, a previous raw edit must be explicitly
  // discarded. An unchanged opaque map is still safe to retain on a full PUT.
  if (!template && (JSON.stringify(draft?.spec.config) !== JSON.stringify(baseline?.spec.config) ||
    versionChanged || rolloutChanged)) valid = false;
  const permitted = useServerActionDecisions(target, requests, true);
  return {
    locked, removalOnly, securityFields, envLocked, aliases, restrictedEnv, reserved, credentials, tunnel, canEditVersion,
    catalogControl, rolloutControl, loadingVersion: version.query.isLoading,
    valid: valid && Object.keys(requests).every(key => permitted(key)),
    checking: permitted.checking || security.query.isLoading || game.query.isLoading || version.query.isLoading ||
      tunnel.loading || tunnel.saving,
  };
}
