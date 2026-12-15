import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { defineMessage } from "react-intl";
import { api, Config, type ConfigUpdateResponse } from "@/lib/api";

// Section schemas mirror api/internal/handlers/config.go validators.
// Keep these in sync if you add or rename a field server-side.
export interface GeneralCfg {
  instanceName: string;
  externalURL: string;
  defaultNamespace: string;
}

export type AuthKind = "local" | "oidc" | "google" | "github";

// Per-role IdP group lists (mirrors auth.RoleMappings server-side). A user
// matching several gets the most privileged (admin > operator > viewer).
export interface AuthRoleMappings {
  admin?: string[];
  operator?: string[];
  viewer?: string[];
}

// One group→role rule (mirrors auth.RoleRule server-side). A provider's rules
// are an ordered list: the first rule whose group the user is in decides.
export interface AuthRoleRule {
  group: string;
  role: string;
}

// Fallback when mapping is on but no rule matches: "" (viewer), "deny" (refuse
// the login) or the name of any role. Absent means viewer.
export type AuthDefaultRole = string;

export interface AuthProvider {
  name: string;
  kind: AuthKind;
  displayName?: string; // login button label; defaults to the name
  enabled: boolean;
  // Non-local kinds: issuer + client id are public identifiers and live
  // in the config row; only the clientSecret hides in the configRef
  // Secret (default gameplane-auth-<name>, written via AuthProviders.putSecret).
  issuer?: string;
  clientID?: string;
  configRef?: string;
  // Group→role mapping (non-local kinds only). scopes are extra OAuth
  // scopes beyond openid/profile/email; groupsClaim defaults to "groups"
  // server-side; roleRules/roleMappings absent = roles never touched after creation.
  scopes?: string[];
  groupsClaim?: string;
  roleMappings?: AuthRoleMappings;
  roleRules?: AuthRoleRule[]; // replaces roleMappings; setting both is refused
  defaultRole?: AuthDefaultRole;
}

// Admin-managed overrides for Helm-seeded OIDC role mappings. Each role key
// (admin, operator, viewer) is independently optional — presence means
// DB-overridden; absence means Helm-seeded value stands. No "source" field:
// provenance is derived from key presence.
export interface HelmRoleOverride {
  roleMappings?: AuthRoleMappings;
  // Present = replaces the whole Helm rule list / the Helm fallback.
  roleRules?: AuthRoleRule[];
  defaultRole?: AuthDefaultRole;
}

export interface AuthCfg {
  providers: AuthProvider[];
  helmOverride?: HelmRoleOverride;
}

export type SinkKind = "discord" | "slack" | "smtp" | "webhook" | "ntfy";

// The closed event set mirrors api/internal/notify/events.go. A sink with
// no explicit filter receives the failure events plus server.recovered.
export type NotifEventType =
  | "server.unhealthy"
  | "server.recovered"
  | "backup.failed"
  | "backup.succeeded"
  | "restore.failed"
  | "restore.succeeded";

export interface NotifSink {
  credentialReferenceConfigured?: boolean;
  credentialReferenceManaged?: boolean;
  name: string;
  kind: SinkKind;
  enabled: boolean;
  // K8s Secret (labelled gameplane.local/notification-sink=true, in the
  // control-plane namespace) holding the sink credentials. Sinks persisted
  // before delivery existed lack it; they deliver nothing until set.
  configRef?: string;
  events?: NotifEventType[];
  // BCP 47 tag of a listed language the sink's messages are written in.
  // Omitted = the instance default (I18nCfg.defaultLanguage).
  language?: string;
}

export const sinkSecretPrefix = "gameplane-notify-";

/** The API requires HTTPS for every URL that receives credentials. */
export function isCredentialURL(value: string) {
  if (!/^https:\/\/[^/\s]/i.test(value) || /\s/.test(value)) return false;
  try {
    return !!new URL(value).hostname;
  } catch {
    return false;
  }
}

// A new row must not overwrite a stored row's Secret, even through a custom
// reference or after the old row has been marked for deletion in this draft.
export function reservedSecretNames(prefix: string, ...groups: { name: string; configRef?: string }[][]) {
  const names = new Set<string>();
  for (const row of groups.flat()) {
    names.add(row.name);
    if (row.configRef?.startsWith(prefix)) names.add(row.configRef.slice(prefix.length));
  }
  return names;
}

// Section readers receive flags in place of the Secret name.
export function hasManagedSinkReference(sink: NotifSink, sinks: NotifSink[] = []): boolean {
  if (sinks.filter(other => other.name === sink.name).length > 1 ||
    sink.credentialReferenceManaged === false || sink.credentialReferenceConfigured === false) return false;
  return sink.configRef !== undefined
    ? sink.configRef === sinkSecretPrefix + sink.name &&
      !sinks.some(other => other.name !== sink.name && other.configRef === sink.configRef)
    : sink.credentialReferenceConfigured === true && sink.credentialReferenceManaged === true;
}

export interface NotificationsCfg {
  sinks: NotifSink[];
}

// Instance-wide default language (config section "i18n"). Absent = "en".
// Used when a user has no saved language and no browser language is listed,
// and by notification sinks set to the instance default.
export interface I18nCfg {
  defaultLanguage: string;
}

export interface TelemetryCfg {
  sendMetrics: boolean;
  // Extended tier (spec 022). The server saves it as false whenever
  // sendMetrics is false.
  extended: boolean;
}

// Mod-registry providers that take an admin-configured API key (mirrors
// registry.KeyedProviders server-side) and stay hidden from the Mods
// browser until one is set. The rest (modrinth, thunderstore, hangar,
// factorio, spigot, github, umod) are keyless and always available.
export type KeyedRegistryProvider = "curseforge" | "steam" | "nexus";

// One admin-managed mod-registry provider row. It carries no secret
// material — the apiKey lives in a labelled, write-only K8s Secret managed
// via ModRegistries.putSecret/deleteSecret; configRef only records a
// non-default Secret name override (registry.DefaultKeySecretName(provider)
// is used when absent).
export interface ModRegistryEntry {
  provider: KeyedRegistryProvider;
  configRef?: string;
  credentialReferenceConfigured?: boolean;
  credentialReferenceManaged?: boolean;
}

export function hasManagedRegistryReference(entry: ModRegistryEntry, entries: ModRegistryEntry[] = []) {
  const expected = `gameplane-modreg-${entry.provider}`;
  if ((entry.configRef && entry.configRef !== expected) ||
    entries.filter(other => other.provider === entry.provider).length > 1) return false;
  if (entries.some(other => other.provider !== entry.provider && other.configRef === expected)) return false;
  if (entry.credentialReferenceConfigured !== undefined || entry.credentialReferenceManaged !== undefined) {
    return entry.credentialReferenceManaged === true;
  }
  return !entry.configRef || entry.configRef === expected;
}

export interface ModRegistriesCfg {
  registries: ModRegistryEntry[];
}

// Helm-seeded OIDC settings: read-only snapshot of the install-time values
// passed via api.oidc.* Helm flags. The dashboard combines these with
// auth.helmOverride client-side to compute effective per-role mappings
// (FR-017, SC-006). groupsClaim and defaultRole have no DB override path in v1.
export interface OIDCHelmProvider {
  groupsClaim: string;
  defaultRole: AuthDefaultRole;
  roleMappings?: AuthRoleMappings;
  roleRules?: AuthRoleRule[];
}

// Install-time configuration snapshot: gameDataStorageClass (report-only,
// unrelated to role-mapping hybrid) and oidcHelmProvider (Helm-seeded OIDC
// values). The entire installTimeSettings object is omitted from the response
// if there is nothing to report (no gameDataStorageClass and no helmPolicy).
export interface InstallTimeSettings {
  gameDataStorageClass: string;
  oidcHelmProvider?: OIDCHelmProvider;
}

// AllConfig is the shape of GET /admin/config — every section is optional
// because the row only exists once it's been written. Defaults are
// supplied by the section components, not by the API.
//
// Backup destinations are NOT in this config — they live as labelled
// Kubernetes Secrets, served via /backup-destinations. The former
// "updates" section is gone too: the release channel is the chart's
// informational updates.channel value, read-only on /cluster/info.
export interface AllConfig {
  general?: GeneralCfg;
  auth?: AuthCfg;
  notifications?: NotificationsCfg;
  telemetry?: TelemetryCfg;
  i18n?: I18nCfg;
  modRegistries?: ModRegistriesCfg;
  installTimeSettings?: InstallTimeSettings;
}

const KEY = ["config"] as const;

export const credentialCleanupFailed = defineMessage({
  id: "web.routes.admin_settings.credential_cleanup_failed",
  defaultMessage: "Settings were saved, but a credential could not be removed. Ask an administrator to check the stored credentials.",
  description: "A configuration change succeeded, but it was unsafe or impossible to delete an unreferenced credential.",
});

/** A cleanup is never an unconditional delete, even with an older API. */
export function cleanupVersion(result: ConfigUpdateResponse | undefined, section: string, name: string) {
  const version = result?.cleanupVersions?.[name];
  return result?.section === section && typeof version === "string" && /^"[!#-~]+"$/.test(version) ? version : undefined;
}

export function useConfig() {
  return useQuery({
    queryKey: KEY,
    queryFn: ({ signal }) => api<AllConfig>("/admin/config", { signal }),
    refetchOnMount: "always",
    gcTime: 0,
  });
}

// useUpdateConfigSection PUTs a single section's blob and invalidates the
// cached AllConfig so the GET re-fires on success. The mutation type is
// section-specific so callers get type-checked payloads.
export function useUpdateConfigSection<K extends keyof AllConfig>(section: K) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: AllConfig[K]) =>
      api<ConfigUpdateResponse | undefined>(`/admin/config/${section}`, { method: "PUT", body }),
    onSuccess: async () => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: KEY }),
        ...(section === "general" ? [qc.invalidateQueries({ queryKey: ["installation"] })] : []),
      ]);
    },
  });
}

// useResetRoleMapping DELETEs a single role's override, restoring its
// Helm-seeded value, and invalidates the cached AllConfig so the GET re-fires
// on success. The role must be one of "admin", "operator", or "viewer".
export function useResetRoleMapping() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (role: string) => Config.deleteRoleMapping(role),
    onSuccess: () => qc.invalidateQueries({ queryKey: KEY }),
  });
}
