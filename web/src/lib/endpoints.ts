import { APIError, api, csrfHeaders, settingsRevisionHeaders, withClusterParam, createRequestClient, Captures, Shares, type ResourceScope } from "@/lib/api";
import { sessionFetch, sessionBody } from "@/lib/browserSession";
import type { KeyedRegistryProvider } from "@/lib/config";
import type { paths } from "@/api/types";
import type {
  Enrollment,
  AuditEvent,
  AuditVerifyResult,
  AppearanceMode,
  Backup,
  CurseForgeShare,
  ModpackInstallBody,
  ModpackView,
  BackupDestination,
  BackupSchedule,
  BannedPlayer,
  ServerOperator,
  CatalogEntry,
  ClusterInfo,
  ClusterRegistry,
  ClusterStats,
  ClusterView,
  CustomColorConfig,
  ExtendedUser,
  GameServer,
  GameServerSecuritySpec,
  CustomVersionSelection,
  GameTemplate,
  InstalledMod,
  ModID,
  ModMeta,
  ModUpdatesResponse,
  List,
  LoginProvidersResp,
  LoginResponse,
  Module,
  ModuleHistory,
  ModuleUpdate,
  ModuleUpdateRequest,
  NodeJoinInfo,
  ModuleSource,
  ModuleSourceSpec,
  PermissionGroup,
  PlayersResp,
  PortOverride,
  RegistryFile,
  RegistryProject,
  RegistryProviderInfo,
  RegistryVersion,
  Restore,
  Role,
  RoleBinding,
  SecuritySettingsResponse,
  ServerEvent,
  ServerModuleNotes,
  StatusReading,
  ThemeCatalogDetail,
  ThemeCatalogResponse,
  ThemeInstallBody,
  ThemePresetId,
  ThemeSource,
  ThemeSourceInput,
  ThemeType,
  InstalledTheme,
  InstalledThemeDetail,
  User,
  UserThemePreferences,
} from "@/types";

// Typed wrappers around the generic api<T>() fetcher. Every URL and request
// shape is declared here once; callers reference these instead of restating
// path strings. The generic api<T>() remains available as an escape hatch.

export type LifecycleVerb = "start" | "stop" | "restart" | "wake";
export type ModerateAction = "kick" | "ban" | "unban";

// Helper to append namespace query param when provided.
function withNS(path: string, ns?: string): string {
  if (!ns) return path;
  const sep = path.includes("?") ? "&" : "?";
  return `${path}${sep}namespace=${encodeURIComponent(ns)}`;
}

// Helper to append cluster query param for multi-cluster support.
// Only appends when the current cluster is non-local (preserves back-compat).
export interface LogHistoryPage {
  text: string;
  before?: string;
  source?: string;
  limited?: boolean;
}

export function withCluster(path: string, clusterId = "local"): string {
  return withClusterParam(path, clusterId);
}

export interface ServerCreate {
  name: string;
  description?: string;
  templateRef: { name: string };
  // Selects a GameTemplate.spec.versions[].id; flows into spec.version.
  version?: string;
  // Spec 050: a typed version; never set together with `version`.
  customVersion?: CustomVersionSelection;
  config?: Record<string, string>;
  storage?: { size?: string };
  networking?: {
    expose?: string;
    hostname?: string;
    sourceRanges?: string[];
    portOverrides?: PortOverride[];
    // Load-balancer address pool preference; only meaningful for
    // expose: LoadBalancer.
    addressPool?: string;
    address?: string;
  };
  resources?: unknown;
  nodeSelector?: Record<string, string>;
  security?: GameServerSecuritySpec;
}

function gameServerEnvelope(input: ServerCreate) {
  const { name, description, ...spec } = input;
  return {
    apiVersion: "gameplane.local/v1alpha1",
    kind: "GameServer",
    metadata: {
      name,
      ...(description ? { annotations: { "gameplane.local/description": description } } : {}),
    },
    spec,
  };
}





export interface NamespacesResponse {
  namespaces: string[];
}

// Namespaces the caller may read servers in (F-263): the /servers page
// fans out per namespace instead of relying on scope.Resolve's single
// default, so GAMEPLANE_EXTRA_NAMESPACES installs show every namespace the
// viewer actually has servers:read on.




// Multi-cluster registry operations.
export const Clusters = {
  // The local cluster is present only on combined installations.
  list: () => api<List<ClusterRegistry> & { canRegister?: boolean }>("/clusters"),
  register: (body: { name: string; displayName: string; kubeconfig: string; controlPlaneNamespace?: string }) =>
    api<ClusterRegistry>("/clusters", { method: "POST", body }),
  remove: (name: string, uid: string) => api<void>(`/clusters/${encodeURIComponent(name)}`, {
    method: "DELETE", headers: { "X-Gameplane-Registration-UID": uid },
  }),
};

// envelope wraps a typed `spec` in the unstructured Kubernetes envelope the
// API expects for create/update. Either `name` or `generateName` is required.
function envelope<K extends string, S>(
  kind: K,
  ident: { name: string } | { generateName: string },
  spec: S,
) {
  return {
    apiVersion: "gameplane.local/v1alpha1",
    kind,
    metadata: ident,
    spec,
  };
}

function recoveryHeaders(serverUid?: string, backupUid?: string, destinationUid?: string) {
  const headers: Record<string,string> = {};
  if (serverUid) headers["X-Gameplane-Server-UID"] = serverUid;
  if (backupUid) headers["X-Gameplane-Backup-UID"] = backupUid;
  if (destinationUid) headers["X-Gameplane-Destination-UID"] = destinationUid;
  return headers;
}

export interface BackupCreate {
  serverRef: { name: string };
  repoRef?: { name: string; key: string };
  strategy?: "restic-snapshot" | "volume-snapshot";
  powerPolicy?: "preserve" | "stop-copy-restart";
  quiesce?: boolean;
  tags?: string[];
  /** Either name (explicit) or generateName (server-assigned) must be set. */
  name?: string;
  generateName?: string;
}



export interface ScheduleCreate {
  serverRef: { name: string };
  schedule: string;
  // Required for restic-snapshot; omitted for volume-snapshot.
  repoRef?: { name: string; key: string };
  strategy?: "restic-snapshot" | "volume-snapshot";
  retention?: BackupSchedule["spec"]["retention"];
  suspend?: boolean;
  name?: string;
  generateName?: string;
}



export interface RestoreCreate {
  backupRef: { name: string };
  serverRef: { name: string };
  name?: string;
  generateName?: string;
}



type BackupDestinationUpsert = paths["/backup-destinations"]["post"]["requestBody"]["content"]["application/json"];
export type BackupDestinationCreate = BackupDestinationUpsert & { url: string; password: string };





export interface UserCreate {
  username: string;
  displayName?: string;
  email?: string;
  role: string;
  password?: string;
}

// All fields optional; omit to leave the column unchanged. The API
// distinguishes "absent" from "empty string" so a caller can clear an
// email by sending "".
export interface UserUpdate {
  displayName?: string;
  email?: string;
  role?: string;
  // "sso" returns an SSO user to SSO control: the role source becomes
  // sso_pending and the rules apply at their next sign-in. The API refuses
  // it together with role.
  roleSource?: "sso";
}

// Theme preferences request bodies (contracts/user-preferences-api.md
// §1.2–1.3). PUT retention (FR-012): optional custom fields are omitted
// (never sent as null), so the server keeps stored values; only the reset
// endpoint clears customs.
export interface UserPreferencesUpdate {
  themeType: ThemeType;
  presetId: ThemePresetId;
  appearanceMode: AppearanceMode;
  customColors?: CustomColorConfig | null;
  customCssEnabled: boolean;
  customCss?: string | null;
  // Spec 043: required when themeType is "installed".
  installedThemeId?: number;
}

export interface UserPreferencesReset {
  presetId?: ThemePresetId;
  appearanceMode?: AppearanceMode;
}

export const Users = {
  me: () => api<User>("/users/me"),
  list: () => api<ExtendedUser[]>("/users"),
  create: (body: UserCreate) =>
    api<ExtendedUser & {account?: Enrollment}>("/users", { method: "POST", body }),
  update: (id: number, body: UserUpdate) =>
    api<ExtendedUser>(`/users/${id}`, { method: "PATCH", body }),
  remove: (id: number) =>
    api<void>(`/users/${id}`, { method: "DELETE" }),
  resetPassword: (id: number, password: string) =>
    api<void>(`/users/${id}/reset-password`, {
      method: "POST",
      body: { password },
    }),
  bindings: (id: number) => api<RoleBinding[]>(`/users/${id}/bindings`),
  addBinding: (id: number, body: RoleBinding) =>
    api<RoleBinding>(`/users/${id}/bindings`, { method: "POST", body }),
  removeBinding: (id: number, roleName: string, namespace: string, cluster = "local") =>
    api<void>(`/users/${id}/bindings/${encodeURIComponent(roleName)}/${encodeURIComponent(namespace)}?cluster=${encodeURIComponent(cluster)}`, {
      method: "DELETE",
    }),
  // Theme preferences (contracts/user-preferences-api.md §1.1–1.3): the
  // effective preferences (pink/system defaults when the user has no stored
  // row) arrive on the user profile itself; PUT applies an update without
  // clearing stored customs; POST reset is the only operation that deletes
  // them (FR-012).
  updatePreferences: (body: UserPreferencesUpdate) =>
    api<UserThemePreferences>("/users/me/preferences", { method: "PUT", body }),
  resetPreferences: (body?: UserPreferencesReset) =>
    api<UserThemePreferences>("/users/me/preferences/reset", { method: "POST", body }),
  // Saved dashboard language (spec 019): a listed BCP 47 tag, or null to clear
  // the choice and fall back to the browser and instance default.
  setLanguage: (language: string | null) =>
    api<void>("/users/me/language", { method: "PUT", body: { language } }),
};

export interface RoleWrite {
  issuancePreview?: string;
  selections?: Record<string,string[]>;
  name?: string;
  description?: string;
  permissions: string[];
}

export const Roles = {
  list: () => api<Role[]>("/roles"),
  catalog: (signal?: AbortSignal) => api<{ groups: PermissionGroup[]; grantableKeys: string[] }>("/roles/permissions", { signal }),
  create: (body: RoleWrite & { name: string }) =>
    api<Role>("/roles", { method: "POST", body }),
  update: (name: string, body: Omit<RoleWrite, "name">) =>
    api<Role>(`/roles/${name}`, { method: "PATCH", body }),
  remove: (name: string) =>
    api<void>(`/roles/${name}`, { method: "DELETE" }),
};

export const Auth = {
  login: (body: { username: string; password: string }) =>
    api<LoginResponse>("/auth/login", { method: "POST", body }),
  logout: () => api<void>("/auth/logout", { method: "POST" }),
  // Per-provider start route. The Helm-flag provider ("helm", or an old
  // response without names) uses the legacy path — its state cookies and
  // IdP-registered callback live there.
  oidcStartURL: (name?: string) =>
    name && name !== "helm"
      ? `/auth/oidc/${encodeURIComponent(name)}/start`
      : "/auth/oidc/start",
  // Public, pre-auth: which login methods are enabled + their labels, and
  // whether a lone SSO provider skips the login page.
  providers: () => api<LoginProvidersResp>("/auth/providers"),
  // Public, pre-auth: the instance default language tag only (spec 019).
  locale: () => api<{ defaultLanguage: string }>("/auth/locale"),
};

// Deleting a saved credential explicitly and cleaning up a detached one
// are different operations. Only the latter carries the config PUT's tag.
function deleteCredential(path: string, cleanupVersion?: string) {
  if (cleanupVersion === undefined) return api<void>(path, { method: "DELETE" });
  return api<void>(path + "?unreferenced=true", {
    method: "DELETE", headers: { "If-Match": cleanupVersion },
  });
}

// Managed clientSecret Secrets behind dashboard-added identity providers
// (Admin Settings → Authentication). Mirrors the notification-sink
// secret flow: PUT the value, reference the returned name as configRef.
export const AuthProviders = {
  putSecret: (name: string, body: { clientSecret: string; kind?: string; issuer?: string; clientID?: string }, createOnly = false) =>
    api<{ name: string; keys: string[] }>(
      `/admin/auth/providers/${encodeURIComponent(name)}/secret`,
      { method: "PUT", body, headers: createOnly ? { "If-None-Match": "*" } : undefined },
    ),
  deleteSecret: (name: string, cleanupVersion: string) =>
    deleteCredential(`/admin/auth/providers/${encodeURIComponent(name)}/secret`, cleanupVersion),
};

export interface AuditExportFilter {
  actor?: string;
  method?: string;
  status?: string;
}

export type ScopedAuditPage = paths["/scope-audit"]["get"]["responses"][200]["content"]["application/json"];

export const Audit = {
  scoped: (scope: { cluster: string; namespace: string }, limit: number, before: number, signal: AbortSignal) => {
    const params = new URLSearchParams({ cluster: scope.cluster, namespace: scope.namespace, limit: String(limit) });
    if (before > 0) params.set("before", String(before));
    return api<ScopedAuditPage>(`/scope-audit?${params}`, { signal });
  },
  page: (limit: number, before: number, signal?: AbortSignal) => {
    const qs = new URLSearchParams({ limit: String(limit) });
    if (before > 0) qs.set("before", String(before));
    return api<AuditEvent[]>(`/admin/audit?${qs.toString()}`, { signal });
  },
  verify: (signal?: AbortSignal) => api<AuditVerifyResult>("/admin/audit/verify", { signal }),
  exportCsv: async (filter: AuditExportFilter = {}, signal?: AbortSignal): Promise<Blob> => {
    const params = new URLSearchParams({ format: "csv" });
    if (filter.actor) params.set("actor", filter.actor);
    if (filter.method) params.set("method", filter.method);
    if (filter.status) params.set("status", filter.status);
    const res = await sessionFetch(withCluster(`/admin/audit/export?${params.toString()}`), {
      method: "GET",
      credentials: "include",
      cache: "no-store",
      signal,
    });
    if (!res.ok) {
      const text = await sessionBody(res, res.text().catch(() => ""));
      throw new APIError(res.status, text);
    }
    return sessionBody(res, res.blob());
  },
};

// SinkSecretBody carries a sink's credential material, keyed by kind:
// discord/slack/webhook take {url, authorization?}, ntfy {url, token?},
// smtp {host, port?, username?, password?, from, to, tls?}. The API
// stores it as the labelled Secret the sink's configRef points at.
export interface SinkSecretBody {
  kind: string;
  url?: string;
  authorization?: string;
  token?: string;
  host?: string;
  port?: string;
  username?: string;
  password?: string;
  from?: string;
  to?: string;
  tls?: string;
}

export const Notifications = {
  // Test-fires the *persisted* sink synchronously; the response carries the
  // real delivery outcome (502 body = the delivery error, URL-sanitized).
  test: (name: string) =>
    api<{ delivered: boolean }>(
      `/admin/notifications/sinks/${encodeURIComponent(name)}/test`,
      { method: "POST" },
    ),
  // Writes the sink's credential Secret (API-managed, labelled); returns
  // the Secret name to use as the sink's configRef. Values are never
  // echoed back.
  putSecret: (name: string, body: SinkSecretBody, createOnly = false) =>
    api<{ name: string; keys: string[] }>(
      `/admin/notifications/sinks/${encodeURIComponent(name)}/secret`,
      { method: "PUT", body, headers: createOnly ? { "If-None-Match": "*" } : undefined },
    ),
  // Best-effort removal of the API-managed Secret; user-created Secrets
  // are refused server-side.
  deleteSecret: (name: string, cleanupVersion?: string) =>
    deleteCredential(`/admin/notifications/sinks/${encodeURIComponent(name)}/secret`, cleanupVersion),
};

// Managed apiKey Secrets behind keyed mod-registry providers (curseforge,
// steam, nexus — Admin Settings → Mod registries). Mirrors the
// notification-sink / auth-provider secret flow: PUT the value, reference
// the returned name as the modRegistries row's configRef. The key is
// write-only — the server never echoes it back, so there is no `get`.
export const ModRegistries = {
  putSecret: (provider: KeyedRegistryProvider, apiKey: string) =>
    api<{ name: string; keys: string[] }>(
      `/admin/registries/${encodeURIComponent(provider)}/secret`,
      { method: "PUT", body: { apiKey } },
    ),
  deleteSecret: (provider: KeyedRegistryProvider, cleanupVersion?: string) =>
    deleteCredential(`/admin/registries/${encodeURIComponent(provider)}/secret`, cleanupVersion),
  // Whether game servers may use the managed CurseForge key (409
  // server.registry.share_needs_managed_key when no managed key is stored).
  getShare: () => api<CurseForgeShare>("/admin/registries/curseforge/share"),
  putShare: (share: boolean) =>
    api<CurseForgeShare>("/admin/registries/curseforge/share", { method: "PUT", body: { share } }),
};

// FileEntry mirrors the agent's response shape (agent/openapi.yaml). The
// dashboard ignores `mode`, but it's typed here for completeness.
export interface DirectoryReview {
  policyTag: string;
  actions?: Record<string, boolean>;
}

export interface FileEntry {
  name: string;
  path: string;
  size: number;
  dir: boolean;
  mode?: string;
  modTime?: string;
}

function filesBase(server: string): string {
  return `/servers/${encodeURIComponent(server)}/files`;
}

const ROOT_PATH = "/";

/** The connection dropped before the server answered (no HTTP status). */
export class UploadConnectionLostError extends Error {
  constructor() {
    super("connection lost");
    this.name = "UploadConnectionLostError";
  }
}

export interface StreamUploadOptions {
  /** Aborting cancels the request; the server removes the part written so far. */
  signal?: AbortSignal;
  /** Byte offset to resume from (copies the first N bytes of the existing file). */
  offset?: number;
  /** Bytes sent so far for this request. */
  onProgress?: (loaded: number, total: number) => void;
}

// streamUpload sends one raw PUT body with XMLHttpRequest, because fetch cannot
// report upload progress. Rejects with APIError for an HTTP error,
// UploadConnectionLostError when no response arrives, and an AbortError
// DOMException when the signal fires.
function streamUpload(url: string, headers: Record<string, string>, body: Blob, opts: StreamUploadOptions): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    if (opts.signal?.aborted) {
      reject(new DOMException("upload cancelled", "AbortError"));
      return;
    }
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url, true);
    xhr.withCredentials = true;
    for (const [key, value] of Object.entries(headers)) xhr.setRequestHeader(key, value);
    xhr.upload.onprogress = (e: ProgressEvent) => {
      if (e.lengthComputable) opts.onProgress?.(e.loaded, e.total);
    };
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve();
        return;
      }
      reject(new APIError(
        xhr.status,
        xhr.responseText,
        xhr.statusText,
        xhr.getResponseHeader("Content-Type") ?? undefined,
        xhr.getResponseHeader("Retry-After"),
      ));
    };
    xhr.onerror = () => reject(new UploadConnectionLostError());
    xhr.ontimeout = () => reject(new UploadConnectionLostError());
    xhr.onabort = () => reject(new DOMException("upload cancelled", "AbortError"));
    opts.signal?.addEventListener("abort", () => xhr.abort(), { once: true });
    xhr.send(body);
  });
}

// Shared helper for the non-JSON file endpoints (read/write/mkdir/upload/
// delete). The agent speaks raw bytes and multipart for these, which the
// generic api<T>() helper can't express. Errors are still surfaced as
// APIError so callers and TanStack Query treat them uniformly.




// Historical + live log access. download fetches the whole current log
// file from the agent as an attachment; the two stream paths are the
// live WebSocket sources the Logs tab toggles between.


// Module catalog and install/uninstall surface. The dashboard reads
// the merged catalog from /modules/catalog and drives installs by
// creating Module CRs through /modules.

export interface InstallRequest {
  source: string;
  module: string;
  name?: string;
  version?: string;
}

export type ModuleUpdateRefusalCode =
  | "module_update_confirmation_required"
  | "module_notes_changed"
  | "module_up_to_date";

export interface ModuleUpdateRefusal {
  code: ModuleUpdateRefusalCode;
  /** The current content of the update window, when there is something to show. */
  update?: ModuleUpdate;
}

const refusalCodes: readonly string[] = [
  "module_update_confirmation_required", "module_notes_changed", "module_up_to_date",
] satisfies ModuleUpdateRefusalCode[];

/** Reads the refusal of a module update, or undefined for any other error. */
export function moduleUpdateRefusal(err: unknown): ModuleUpdateRefusal | undefined {
  if (!(err instanceof APIError) || err.status !== 409) return undefined;
  try {
    const body = JSON.parse(err.body) as Partial<ModuleUpdateRefusal> | null;
    return body?.code && refusalCodes.includes(body.code) ? { code: body.code, update: body.update } : undefined;
  } catch {
    return undefined;
  }
}

export const Modules = {
  catalog: (cluster = "local") => api<List<CatalogEntry>>("/modules/catalog", { cluster }),
  list: (cluster = "local") => api<List<Module>>("/modules", { cluster }),
  install: (body: InstallRequest, cluster = "local") =>
    api<Module>("/modules", { cluster, method: "POST", body }),
  upgrade: (name: string, version: string, cluster = "local") =>
    api<Module>(`/modules/${name}`, { cluster, method: "PATCH", body: { version } }),
  // The dashboard updates a module only through these two: the plain upgrade
  // above never refuses because of a release note (API v1).
  updateWindow: (name: string, cluster = "local", signal?: AbortSignal) =>
    api<ModuleUpdate>(`/modules/${name}/update`, { cluster, signal }),
  update: (name: string, body: ModuleUpdateRequest, cluster = "local") =>
    api<Module>(`/modules/${name}/update`, { cluster, method: "POST", body }),
  changelog: (name: string, cluster = "local", signal?: AbortSignal) =>
    api<ModuleHistory>(`/modules/${name}/changelog`, { cluster, signal }),
  catalogChangelog: (module: string, source: string, cluster = "local", signal?: AbortSignal) =>
    api<ModuleHistory>(`/modules/catalog/${module}/changelog?source=${encodeURIComponent(source)}`, { cluster, signal }),
  uninstall: (name: string, cluster = "local") =>
    api<void>(`/modules/${name}`, { cluster, method: "DELETE" }),
  // locales returns the module's translated messages for a language as a
  // flat id -> message map ({} when there are none).
  locales: (name: string, tag: string, cluster = "local") =>
    api<Record<string, string>>(
      `/modules/${name}/locales/${encodeURIComponent(tag)}`,
      { cluster },
    ),
};

// UploadedModule is the parsed-metadata echo from a bundle upload
// (used as the dry-run preview before committing).
export interface UploadedModule {
  module: {
    name: string;
    displayName: string;
    version: string;
    game: string;
    summary?: string;
  };
  configMap?: string;
  dryRun?: boolean;
}

async function uploadBundle(
  source: string,
  file: Blob,
  opts: { dryRun?: boolean } = {},
  cluster = "local",
): Promise<UploadedModule> {
  const path = `/modules/sources/${source}/upload${opts.dryRun ? "?dryRun=true" : ""}`;
  const res = await sessionFetch(withCluster(path, cluster), {
    method: "POST",
    headers: csrfHeaders(),
    credentials: "include",
    body: file,
  });
  if (!res.ok) {
    const text = await sessionBody(res, res.text().catch(() => ""));
    throw new APIError(res.status, text);
  }
  return sessionBody(res, res.json()) as Promise<UploadedModule>;
}

export const ModuleSources = {
  list: (cluster = "local") => api<List<ModuleSource> & { canLinkCredential?: boolean }>("/modules/sources", { cluster }),
  create: (name: string, spec: ModuleSourceSpec, cluster = "local") =>
    api<ModuleSource>("/modules/sources", { cluster, method: "POST", body: { name, ...spec } }),
  update: (name: string, spec: ModuleSourceSpec, cluster = "local") =>
    api<ModuleSource>(`/modules/sources/${name}`, { cluster, method: "PUT", body: spec }),
  remove: (name: string, cluster = "local") =>
    api<void>(`/modules/sources/${name}`, { cluster, method: "DELETE" }),
  upload: (source: string, file: Blob, opts?: { dryRun?: boolean }, cluster = "local") =>
    uploadBundle(source, file, opts, cluster),
  removeUpload: (source: string, module: string, cluster = "local") =>
    api<void>(`/modules/sources/${source}/upload/${module}`, { cluster, method: "DELETE" }),
};

// Theme marketplace (spec 043, contracts/themes-api.md). Catalog and
// installed-theme calls go to the API root without a cluster (they are not
// cluster-scoped), so they take no cluster argument.
export interface ThemeCatalogParams {
  q?: string;
  tag?: string;
  source?: string;
}

export const Themes = {
  // GET /themes/catalog. Empty filter values are omitted from the query.
  catalog: (params: ThemeCatalogParams = {}) => {
    const qs = new URLSearchParams();
    if (params.q) qs.set("q", params.q);
    if (params.tag) qs.set("tag", params.tag);
    if (params.source) qs.set("source", params.source);
    const query = qs.toString();
    return api<ThemeCatalogResponse>(`/themes/catalog${query ? `?${query}` : ""}`);
  },
  // GET /themes/catalog/{id}. tokens and css are present only for valid themes.
  catalogEntry: (id: number) => api<ThemeCatalogDetail>(`/themes/catalog/${id}`),
  // Pure URL builder: used as <img src>, so the browser sends the session cookie.
  previewUrl: (id: number, mode: "light" | "dark") => `/themes/catalog/${id}/preview/${mode}`,
  // GET /users/me/themes (bare array).
  installed: () => api<InstalledTheme[]>("/users/me/themes"),
  // POST /users/me/themes (201). Errors: 409 already_installed | source_disabled, 422 entry_not_valid.
  install: (body: ThemeInstallBody) =>
    api<InstalledThemeDetail>("/users/me/themes", { method: "POST", body }),
  installedDetail: (id: number) => api<InstalledThemeDetail>(`/users/me/themes/${id}`),
  // POST /users/me/themes/{id}/update (200). Errors: 409 no_update | source_disabled | source_removed.
  updateInstalled: (id: number) =>
    api<InstalledThemeDetail>(`/users/me/themes/${id}/update`, { method: "POST" }),
  // DELETE /users/me/themes/{id} (204). Resets preferences if it was selected.
  removeInstalled: (id: number) => api<void>(`/users/me/themes/${id}`, { method: "DELETE" }),
};

// Theme sources, admin only (permission themes:manage; see lib/themePermissions.ts).
export const ThemeSources = {
  list: () => api<ThemeSource[]>("/themes/sources"),
  // POST /themes/sources (201). 409 source_exists; 422 carries a plain-English message in the body.
  create: (input: ThemeSourceInput) =>
    api<ThemeSource>("/themes/sources", { method: "POST", body: input }),
  // PUT /themes/sources/{name} (200). The name comes from the path.
  update: (name: string, input: ThemeSourceInput) =>
    api<ThemeSource>(`/themes/sources/${encodeURIComponent(name)}`, { method: "PUT", body: input }),
  // DELETE refused with 409 source_builtin for the official source.
  remove: (name: string) =>
    api<void>(`/themes/sources/${encodeURIComponent(name)}`, { method: "DELETE" }),
  // POST .../refresh (202, empty body).
  refresh: (name: string) =>
    api<void>(`/themes/sources/${encodeURIComponent(name)}/refresh`, { method: "POST" }),
};

// Share link operations live in api.ts as `Shares` (it needs the api
// functions' clustering and auth-header handling), not here.

// Module Builder visual authoring, validation, preview, and export surface.

export interface BuilderPortDef {
  name: string;
  containerPort: number;
  protocol: string;
  advertise: boolean;
}

export interface BuilderScaffoldRequest {
  name: string;
  displayName?: string;
  archetype?: string;
  image?: string;
  ports?: BuilderPortDef[];
  categories?: string[];
  summary?: string;
  storageSize?: string;
  storageMountPath?: string;
}

export interface BuilderScaffoldResponse {
  moduleYaml: string;
  templateYaml: string;
  readmeMd: string;
  iconBase64?: string;
  changelogYaml?: string;
}

export interface BuilderValidationFinding {
  level: "ERROR" | "WARN";
  ruleId: string;
  file: string;
  line: number;
  field?: string;
  message: string;
  remediation?: string;
}

export interface BuilderValidateResponse {
  clean: boolean;
  errorCount: number;
  warningCount: number;
  findings: BuilderValidationFinding[];
}

export interface BuilderPreviewRequest {
  templateYaml: string;
  versionId?: string;
  memory?: string;
  config?: Record<string, string>;
}

export interface BuilderPreviewResponse {
  versionId?: string;
  resolvedImage: string;
  effectiveEnv: Array<{ name: string; value: string; source: string }>;
  computedConfig: Record<string, string>;
  ports: Array<{ name: string; containerPort: number; protocol: string; advertise?: boolean }>;
  storage: { size: string; mountPath: string };
}

export interface BuilderArchiveRequest {
  name: string;
  moduleYaml: string;
  templateYaml: string;
  readmeMd: string;
  iconBase64?: string;
  changelogYaml?: string;
}

export interface BuilderInstallRequest extends BuilderArchiveRequest {
  targetSource: string;
}

export type BuilderExportRequest = BuilderArchiveRequest | BuilderInstallRequest;

export interface BuilderExportInstallResponse {
  installed: boolean;
  moduleName: string;
}

export interface BuilderStorageDef {
  size: string;
  mountPath: string;
}

export interface BuilderEnvDef {
  name: string;
  value: string;
}

export interface BuilderConfigFieldDef {
  name: string;
  displayName?: string;
  description?: string;
  type: string;
  default?: string;
  required?: boolean;
  min?: number;
  max?: number;
}

export interface BuilderCapabilitiesDef {
  lifecycle?: {
    stop?: string[];
  };
}

export interface BuilderArchetypeDefinition {
  id: string;
  title: string;
  description: string;
  defaultImage: string;
  defaultPorts: BuilderPortDef[];
  defaultStorage: BuilderStorageDef;
  defaultEnv: BuilderEnvDef[];
  configSchema: BuilderConfigFieldDef[];
  capabilities: BuilderCapabilitiesDef;
  defaultCategories: string[];
}

export interface BuilderArchetypesResponse {
  archetypes: BuilderArchetypeDefinition[];
}

export const ModuleBuilder = {
  archetypes: (cluster = "local") =>
    api<BuilderArchetypesResponse>("/modules/builder/archetypes", { method: "GET", cluster }),
  scaffold: (body: BuilderScaffoldRequest, cluster = "local") =>
    api<BuilderScaffoldResponse>("/modules/builder/scaffold", { method: "POST", body, cluster }),
  validate: (body: { moduleYaml: string; templateYaml: string; changelogYaml?: string }, cluster = "local") =>
    api<BuilderValidateResponse>("/modules/builder/validate", { method: "POST", body, cluster }),
  preview: (body: BuilderPreviewRequest, cluster = "local") =>
    api<BuilderPreviewResponse>("/modules/builder/preview", { method: "POST", body, cluster }),
  installToCluster: (body: BuilderInstallRequest, cluster = "local") =>
    api<BuilderExportInstallResponse>("/modules/builder/export", { method: "POST", body, cluster }),
  downloadArchive: async (body: BuilderArchiveRequest, cluster = "local"): Promise<Blob> => {
    const res = await sessionFetch(withCluster("/modules/builder/export", cluster), {
      method: "POST",
      headers: { ...csrfHeaders(), "Content-Type": "application/json" },
      credentials: "include",
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const text = await sessionBody(res, res.text().catch(() => ""));
      throw new APIError(res.status, text);
    }
    return sessionBody(res, res.blob());
  },
};


type RequestClient = Pick<ReturnType<typeof createRequestClient>, "api" | "url" | "raw" | "Captures" | "Shares">;

function makeResourceEndpoints(request: RequestClient, target?: { name?: string; uid?: string }) {
  const serverUID = (name: string) => target?.name === name ? target.uid : undefined;
  const api = request.api;
  const withCluster = (path: string, cluster?: string) => request.url(cluster ? withClusterParam(path, cluster) : path);
  const Servers = {
    effectiveTemplate: (name: string, ns?: string) => api<GameTemplate>(withNS(`/servers/${name}/template`, ns)),
    // A bare list() call defaults to the server's default namespace scope
    // (scope.DefaultNamespace) exactly as before (F-263); pass ns to target
    // one of the namespaces from Namespaces.list() explicitly.
    list: (ns?: string, cluster?: string, signal?: AbortSignal) => api<List<GameServer>>(withNS("/servers", ns), { cluster, signal }),
    get: (name: string, ns?: string, cluster?: string, signal?: AbortSignal) => api<GameServer>(withNS(`/servers/${name}`, ns), { cluster, signal, captureSettingsRevision: true }),
    create: (body: ServerCreate, cluster?: string) =>
      api<GameServer | undefined>("/servers", { method: "POST", body: gameServerEnvelope(body), cluster }),
    update: (name: string, { settingsRevision, ...body }: GameServer, ns?: string, destinationUid?: string) =>
      api<GameServer>(withNS(`/servers/${name}`, ns), {
        method: "PUT",
        body,
        captureSettingsRevision: true,
        headers: { ...recoveryHeaders(serverUID(name), undefined, destinationUid), ...settingsRevisionHeaders(settingsRevision) },
      }),
    remove: (name: string, ns?: string) =>
      api<void>(withNS(`/servers/${name}`, ns), { method: "DELETE" }),
    lifecycle: (name: string, verb: LifecycleVerb, ns?: string, cluster?: string) =>
      api<void>(withNS(`/servers/${name}:${verb}`, ns), { method: "POST", cluster }),
    clonePreview: (name: string, newName: string, ns?: string) =>
      api<{permitted: boolean; sourceGeneration: number; destinationUid?:string}>(withNS(`/servers/${encodeURIComponent(name)}/access/clone?newName=${encodeURIComponent(newName)}`, ns)),
    clone: (name: string, newName: string, ns?: string, sourceGeneration?: number, destinationUid?:string) =>
      api<GameServer | undefined>(withNS(`/servers/${name}:clone`, ns), { method: "POST", body: {newName, sourceGeneration},
        headers: recoveryHeaders(serverUID(name), undefined, destinationUid) }),
    moduleNotes: (name: string, ns?: string) =>
      api<ServerModuleNotes>(withNS(`/servers/${encodeURIComponent(name)}/module-notes`, ns)),
    // version is the runsVersion that was shown; later versions stay open.
    dismissModuleNotes: (name: string, version: string, ns?: string) =>
      api<void>(withNS(`/servers/${encodeURIComponent(name)}/module-notes/dismiss`, ns), { method: "POST", body: { version } }),
    // Suspends the server and asks the operator to wipe its data volume.
    // `confirm` must equal the server name.
    wipeData: (name: string, confirm: string, ns?: string) =>
      api<void>(withNS(`/servers/${name}:wipe-data`, ns), { method: "POST", body: { confirm } }),
    transferOptions: (name: string, ns?: string, username?: string) => {
      const search = username === undefined ? "" : "?username=" + encodeURIComponent(username);
      return api<Pick<User, "id" | "username">[]>(withNS(`/servers/${encodeURIComponent(name)}/access/transfer-options` + search, ns));
    },
    // Transfers ownership to an active account. Other access sources are independent.
    transfer: (name: string, userId: number, ns?: string) =>
      api<void>(withNS(`/servers/${name}:transfer`, ns), { method: "POST", body: { userId } }),
    // Lists servers visible to this account on the selected cluster.
    getMyServers: (cluster?: string, signal?: AbortSignal) => api<List<GameServer>>("/users/me/servers", { cluster, signal }),
    // Live module-declared metrics for the Overview tab. The agent returns
    // [] when the game has no RCON, so the UI hides the panel.
    status: (name: string, ns?: string) => api<StatusReading[]>(withNS(`/servers/${name}/status`, ns)),
    // Recent Kubernetes events for the server's pod/StatefulSet/GameServer
    // (image pull, scheduling, crash-loop) — feeds the Overview events feed,
    // most useful while a new server is still provisioning.
    events: (name: string, ns?: string) => api<ServerEvent[]>(withNS(`/servers/${name}/events`, ns)),
    // Run a module-declared action (spec.capabilities.actions[]). params
    // are the user-supplied values for the action's declared inputs.
    runAction: (name: string, body: { id: string; params?: Record<string, string> }, ns?: string) =>
      api<{ ok: boolean; raw?: string }>(withNS(`/servers/${name}/actions/run`, ns), {
        method: "POST",
        body,
      }),
    // Mod/plugin management (spec.capabilities.mods). The agent enforces
    // the install policy (host allowlist, size cap); the dashboard just
    // lists, installs by URL, and removes by name.
    mods: (name: string, ns?: string) => api<InstalledMod[]>(withNS(`/servers/${name}/mods`, ns)),
    // meta records the registry identity in the agent's install manifest;
    // replaces performs an in-place upgrade (install new → remove old).
    installMod: (
      name: string,
      body: { url: string; name?: string; replaces?: string; meta?: ModMeta },
      ns?: string,
    ) => api<InstalledMod>(withNS(`/servers/${name}/mods/install`, ns), { method: "POST", body }),
    removeMod: (name: string, mod: string, ns?: string) =>
      api<void>(withNS(`/servers/${name}/mods?name=${encodeURIComponent(mod)}`, ns), {
        method: "DELETE",
      }),
    // Batch update check over the install manifest: every managed mod is
    // checked against its registry provider server-side in one call.
    modUpdates: (name: string, ns?: string) =>
      api<ModUpdatesResponse>(withNS(`/servers/${name}/mods/updates`, ns)),
    // Direct mod upload (multipart) — same name/extension/size checks as a
    // URL install; the manifest records provider "upload".
    uploadMod: async (name: string, file: File, ns?: string): Promise<InstalledMod> => {
      const fd = new FormData();
      fd.append("file", file, file.name);
      const res = await filesFetch(withNS(`/servers/${encodeURIComponent(name)}/mods/upload`, ns), {
        method: "POST",
        headers: csrfHeaders(),
        body: fd,
      });
      return (await sessionBody(res, res.json())) as InstalledMod;
    },
    // Registries the server's game declares, with availability (e.g.
    // CurseForge needs an API key) — drives the provider switch.
    registryProviders: (name: string, ns?: string) =>
      api<RegistryProviderInfo[]>(withNS(`/servers/${name}/mods/registry/providers`, ns)),
    // In-app registry browse (spec.capabilities.mods.registry). The API
    // resolves the active version's loader + game version, so the dashboard
    // sends only the browse params + which provider. type="modpack" drives
    // the Modpacks tab; an empty q is a valid browse. Returns 501 when the
    // game has no browsable registry / unknown provider.
    searchRegistry: (
      name: string,
      opts: {
        q?: string;
        provider?: string;
        type?: "mod" | "modpack";
        sort?: string;
        category?: string;
        limit?: number;
        offset?: number;
        // Modpacks only: drop the server's loader and game version filter.
        allLoaders?: boolean;
      } = {},
      ns?: string,
    ) => {
      const p = new URLSearchParams();
      if (opts.q) p.set("q", opts.q);
      if (opts.provider) p.set("provider", opts.provider);
      if (opts.type) p.set("type", opts.type);
      if (opts.sort) p.set("sort", opts.sort);
      if (opts.category) p.set("category", opts.category);
      if (opts.allLoaders) p.set("allLoaders", "true");
      p.set("limit", String(opts.limit ?? 24));
      if (opts.offset) p.set("offset", String(opts.offset));
      // A provider with no projects of this type can return a nil Go slice.
      return api<RegistryProject[] | null>(withNS(`/servers/${name}/mods/registry/search?${p.toString()}`, ns))
        .then((projects) => projects ?? []);
    },
    modVersions: (name: string, project: string, provider?: string, ns?: string) =>
      api<RegistryVersion[]>(
        withNS(
          `/servers/${name}/mods/registry/projects/${encodeURIComponent(project)}/versions` +
            (provider ? `?provider=${encodeURIComponent(provider)}` : ""),
          ns,
        ),
      ),
    // Modpacks: resolve a pack's dependency files (deps-mode, e.g. Valheim) —
    // the dashboard installs each via installMod.
    modpackDeps: (name: string, project: string, provider?: string, ns?: string) =>
      api<RegistryFile[]>(
        withNS(
          `/servers/${name}/mods/registry/projects/${encodeURIComponent(project)}/modpack` +
            (provider ? `?provider=${encodeURIComponent(provider)}` : ""),
          ns,
        ),
      ),
    // Modpack state for the server (active pack, phase, missing CurseForge files).
    modpack: (name: string, ns?: string) => api<ModpackView>(withNS(`/servers/${name}/modpack`, ns)),
    // Install or change the server's modpack (202 + the new view).
    installModpack: (name: string, body: ModpackInstallBody, ns?: string, destinationUid?: string) =>
      api<ModpackView>(withNS(`/servers/${name}/modpack`, ns), { method: "POST", body,
        headers: recoveryHeaders(serverUID(name), undefined, body.backupFirst ? destinationUid : undefined) }),
    // Remove the active modpack; backupFirst takes a backup before deleting mods (202).
    removeModpack: (name: string, backupFirst: boolean, ns?: string, destinationUid?: string) =>
      api<ModpackView>(withNS(`/servers/${name}/modpack?backupFirst=${backupFirst}`, ns), { method: "DELETE",
        headers: recoveryHeaders(serverUID(name), undefined, backupFirst ? destinationUid : undefined) }),
    // Versions of a modpack, pre-filtered server-side to the MC version and loader (newest first).
    // allLoaders lists every version the server could run, each with the
    // server version entry it needs (serverVersion, serverVersionName).
    modpackVersions: (name: string, project: string, provider: string, ns?: string, allLoaders?: boolean) =>
      api<RegistryVersion[]>(
        withNS(
          `/servers/${name}/mods/registry/projects/${encodeURIComponent(project)}/versions` +
            `?provider=${encodeURIComponent(provider)}&type=modpack` +
            (allLoaders ? "&allLoaders=true" : ""),
          ns,
        ),
      ),
    // Mods-by-id (spec.capabilities.mods.idList): games whose server
    // downloads its own mods given a list of ids (ARK CurseForge ids,
    // Project Zomboid MOD_IDS, generic Steam Workshop lists) rather than the
    // agent dropping files into a mods directory. PUT replaces the whole
    // list in one write — every write restarts the server (it changes the
    // game container's env), so the dashboard batches edits locally and
    // saves once (see api/internal/handlers/mod_ids.go).
    modIDs: (name: string, ns?: string) => api<ModID[]>(withNS(`/servers/${name}/mods/ids`, ns)),
    // The ID-list editor replaces the entire list. Never treat a weak,
    // wildcard or combined entity tag as a specific reviewed revision.
    reviewModIDs: async (name: string, ns?: string) => {
      const response = await filesFetch(withNS(`/servers/${name}/mods/ids`, ns));
      const tag = response.headers.get("ETag");
      const version = tag && /^"[^"\s]+"$/.test(tag) ? tag : undefined;
      return { ids: await sessionBody(response, response.json()) as ModID[], version };
    },
    setModIDs: (name: string, ids: ModID[], ns?: string, version?: string) =>
      api<ModID[]>(withNS(`/servers/${name}/mods/ids`, ns), {
        method: "PUT", body: ids, headers: version ? { "If-Match": version } : undefined,
      }),
  };

  const Templates = {
    list: (cluster?: string, signal?: AbortSignal) => api<List<GameTemplate>>("/templates", { cluster, signal }),
    get: (name: string, cluster?: string, signal?: AbortSignal) => api<GameTemplate>(`/templates/${name}`, { cluster, signal }),
  };

  const Namespaces = {
    list: (cluster?: string, signal?: AbortSignal) => api<NamespacesResponse>("/namespaces", { cluster, signal }),
  };

  const Cluster = {
    info: (cluster?: string, signal?: AbortSignal) => api<ClusterInfo>("/cluster/info", { cluster, signal }),
    stats: (cluster?: string, signal?: AbortSignal) => api<ClusterStats>("/cluster/stats", { cluster, signal }),
    view: (cluster?: string, signal?: AbortSignal) => api<ClusterView>("/cluster", { cluster, signal }),
    // Each issuance is bound to the selected local registration.
    addNode: (cluster: string, uid: string) => api<NodeJoinInfo>("/cluster/nodes:join", {
      method: "POST", cluster, headers: { "X-Gameplane-Registration-UID": uid },
    }),
    // kubeconfig is a file download, so it bypasses api()'s JSON handling.
    kubeconfig: async (cluster: string, uid: string): Promise<Blob> => {
      const res = await request.raw(withCluster("/cluster/kubeconfig", cluster), {
        method: "POST",
        credentials: "include",
        headers: { ...csrfHeaders(), "X-Gameplane-Registration-UID": uid },
      });
      if (!res.ok) throw new APIError(res.status, await sessionBody(res, res.text().catch(() => "")));
      return sessionBody(res, res.blob());
    },
  };

  const Backups = {
    list: (ns?: string, cluster?: string, signal?: AbortSignal) => api<List<Backup>>(withNS("/backups", ns), { cluster, signal }),
    get: (name: string, ns?: string) => api<Backup>(withNS(`/backups/${encodeURIComponent(name)}`, ns)),
    create: (opts: BackupCreate, ns?: string, serverUid?: string, destinationUid?: string) => {
      const { name, generateName, ...spec } = opts;
      const ident = name ? { name } : { generateName: generateName ?? `${spec.serverRef.name}-manual-` };
      return api<Backup>(withNS("/backups", ns), { method: "POST", headers: recoveryHeaders(serverUid,undefined,destinationUid), body: envelope("Backup", ident, spec) });
    },
    remove: (name:string, ns:string, confirmed:Backup["metadata"]) => {
      const params = new URLSearchParams({
        expectedUID:confirmed.uid ?? "",
        expectedResourceVersion:confirmed.resourceVersion ?? "",
      });
      return api<void>(withNS("/backups/"+encodeURIComponent(name)+"?"+params,ns),{method:"DELETE"});
    },
  };

  const Schedules = {
    list: (ns?: string) => api<List<BackupSchedule>>(withNS("/schedules", ns)),
    create: (opts: ScheduleCreate, ns?: string, serverUid?: string, destinationUid?: string) => {
      const { name, generateName, ...spec } = opts;
      const ident = name ? { name } : { generateName: generateName ?? `${spec.serverRef.name}-sched-` };
      return api<BackupSchedule>(withNS("/schedules", ns), {
        method: "POST",
        headers: recoveryHeaders(serverUid,undefined,destinationUid),
        body: envelope("BackupSchedule", ident, spec),
      });
    },
    // The GET supplies the current resourceVersion for the conditional PUT.
    patchSpec: async (name: string, patch: Partial<BackupSchedule["spec"]> | ((current: BackupSchedule) => BackupSchedule["spec"]), ns?: string, serverUid?:string, destinationUid?:string) => {
      const current = await api<BackupSchedule>(withNS(`/schedules/${name}`, ns));
      const {apiVersion,kind,metadata,status} = current;
      const spec = typeof patch === "function" ? patch(current) : { ...current.spec, ...patch };
      return api<BackupSchedule>(withNS(`/schedules/${name}`, ns), {
        method:"PUT",headers:recoveryHeaders(serverUid,undefined,destinationUid),body:{apiVersion,kind,metadata,spec,status},
      });
    },
    remove: (name: string, ns?: string, confirmed?: Pick<BackupSchedule["metadata"], "uid" | "resourceVersion">) => {
      const query = confirmed && new URLSearchParams({
        expectedUID: confirmed.uid ?? "",
        expectedResourceVersion: confirmed.resourceVersion ?? "",
      });
      return api<void>(withNS(`/schedules/${name}${query ? "?" + query : ""}`, ns), { method: "DELETE" });
    },
  };

  const Restores = {
    list: (ns?: string) => api<List<Restore>>(withNS("/restores", ns)),
    get: (name: string, ns?: string, signal?: AbortSignal) => api<Restore>(withNS(`/restores/${encodeURIComponent(name)}`, ns), { signal }),
    create: (opts: RestoreCreate, ns?: string, serverUid?: string, backupUid?: string, destinationUid?:string) => {
      const { name, generateName, ...spec } = opts;
      const ident = name ? { name } : { generateName: generateName ?? "restore-" };
      return api<Restore>(withNS("/restores", ns), { method: "POST", headers: recoveryHeaders(serverUid, backupUid,destinationUid), body: envelope("Restore", ident, spec) });
    },
  };

  const BackupDestinations = {
    list: () => api<List<BackupDestination>>("/backup-destinations"),
    // The same path serves creation and rotation. Never let Add turn into
    // an update when another actor has already claimed this name.
    upsert: (body: BackupDestinationUpsert, version?: string) =>
      api<BackupDestination>("/backup-destinations", {
        method: "POST", body, headers: version ? { "If-Match": version } : { "If-None-Match": "*" },
      }),
    remove: (name: string, version: string) =>
      api<void>(`/backup-destinations/${encodeURIComponent(name)}`, { method: "DELETE", headers: { "If-Match": version } }),
  };

  // Spec 030: cluster-wide root-override switch (no resourceVersion; PUT replaces the flag).
  const SecuritySettings = {
    get: (cluster: string, signal: AbortSignal, version?: string) =>
      api<SecuritySettingsResponse>("/security-settings?preview=disable", {
        cluster, signal, headers: version ? { "X-Gameplane-Policy-Version": version } : undefined,
      }),
    put: (allowRootOverrides: boolean, cluster: string, version: string) =>
      api<SecuritySettingsResponse>("/security-settings", {
        method: "PUT", body: { allowRootOverrides }, cluster, headers: { "X-Gameplane-Policy-Version": version },
      }),
  };

  const Players = {
    snapshot: (server: string, ns?: string) => api<PlayersResp>(withNS(`/servers/${server}/players`, ns)),
    moderation: (server: string, ns?: string) =>
      api<{capabilities: Partial<Pick<PlayersResp["capabilities"],"kick"|"ban"|"unban">>}>(
        withNS(`/servers/${server}/players?projection=capabilities`, ns)),
    banned: (server: string, ns?: string) =>
      api<BannedPlayer[]>(withNS(`/servers/${server}/players/banned`, ns)),
    operators: (server: string, ns?: string) =>
      api<ServerOperator[]>(withNS(`/servers/${server}/players/operators`, ns)),
    moderate: (
      server: string,
      action: ModerateAction,
      body: ({name:string} | {target:string}) & {reason?:string},
      ns?: string,
    ) =>
      api<{ ok: boolean; raw?: string }>(
        withNS(`/servers/${server}/players/${action}`, ns),
        { method: "POST", body },
      ),
    whitelist: (server: string, ns?: string) =>
      api<string[]>(withNS(`/servers/${server}/players/whitelist`, ns)),
    whitelistEntries: (server:string, ns?:string) =>
      api<{name:string;displayName:string;targets?:Record<string,string>}[]>(withNS(`/servers/${server}/players/whitelist?projection=entries`,ns)),
    whitelistAdd: (server: string, name: string, ns?: string) =>
      api<{ ok: boolean; raw?: string }>(
        withNS(`/servers/${server}/players/whitelist/add`, ns),
        { method: "POST", body: { name } },
      ),
    whitelistRemove: (server: string, name: string, ns?: string,target?:string) =>
      api<{ ok: boolean; raw?: string }>(
        withNS(`/servers/${server}/players/whitelist/remove`, ns),
        { method: "POST", body: target?{target}:{name} },
      ),
  };

  async function filesFetch(input: string, init: RequestInit = {}): Promise<Response> {
    const res = await request.raw(withCluster(input), { credentials: "include", ...init });
    if (!res.ok) {
      const text = await sessionBody(res, res.text().catch(() => ""));
      throw new APIError(res.status, text);
    }
    return res;
  }

  const Files = {
    reviewDirectory: (server: string, path: string, policyTag?: string, ns?: string) => {
      const query = new URLSearchParams({path});
      if (policyTag) query.set("policyTag", policyTag);
      return api<DirectoryReview>(withNS(`${filesBase(server)}/review?${query}`, ns), {
        headers: {"X-Gameplane-Server-UID": serverUID(server) ?? ""},
      });
    },
    list: (server: string, path: string, ns?: string) =>
      api<FileEntry[]>(withNS(`${filesBase(server)}/list?path=${encodeURIComponent(path)}`, ns)),
    read: async (server: string, path: string, ns?: string): Promise<string> => {
      const res = await filesFetch(
        withNS(`${filesBase(server)}/read?path=${encodeURIComponent(path)}`, ns),
      );
      return sessionBody(res, res.text());
    },
    write: async (
      server: string,
      path: string,
      content: string | Blob,
      ns?: string,
    ): Promise<void> => {
      await filesFetch(withNS(`${filesBase(server)}/write?path=${encodeURIComponent(path)}`, ns), {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream", ...csrfHeaders() },
        body: content,
      });
    },
    create: async (
      server: string,
      path: string,
      content: string | Blob,
      ns?: string,
    ): Promise<void> => {
      await filesFetch(withNS(`${filesBase(server)}/create?path=${encodeURIComponent(path)}`, ns), {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream", ...csrfHeaders() },
        body: content,
      });
    },
    mkdir: async (server: string, path: string, ns?: string): Promise<void> => {
      await filesFetch(withNS(`${filesBase(server)}/mkdir?path=${encodeURIComponent(path)}`, ns), {
        method: "POST",
        headers: csrfHeaders(),
      });
    },
    remove: async (
      server: string,
      path: string,
      recursive = false,
      ns?: string,
    ): Promise<void> => {
      const qs = `path=${encodeURIComponent(path)}${recursive ? "&recursive=true" : ""}`;
      await filesFetch(withNS(`${filesBase(server)}/delete?${qs}`, ns), {
        method: "DELETE",
        headers: csrfHeaders(),
      });
    },
    upload: async (
      server: string,
      dir: string,
      files: FileList | File[],
      ns?: string,
    ): Promise<void> => {
      const fd = new FormData();
      for (const f of Array.from(files)) fd.append("files", f, f.name);
      await filesFetch(withNS(`${filesBase(server)}/upload?path=${encodeURIComponent(dir)}`, ns), {
        method: "POST",
        headers: csrfHeaders(),
        body: fd,
      });
    },
    // Streaming upload (OD-6): one raw PUT per file to files/stream, which the
    // server writes to a temp file and commits by rename. dir is the folder the
    // file goes into; the file keeps its own name.
    uploadStream: async (
      server: string,
      dir: string,
      file: File,
      opts: StreamUploadOptions = {},
      ns?: string,
    ): Promise<void> => {
      const target = dir === ROOT_PATH ? `/${file.name}` : `${dir}/${file.name}`;
      const offset = opts.offset && opts.offset > 0 ? `&offset=${opts.offset}` : "";
      const expectedUID = serverUID(server);
      const url = withCluster(withNS(`${filesBase(server)}/stream?path=${encodeURIComponent(target)}${offset}`, ns));
      const headers: Record<string, string> = {
        ...csrfHeaders(),
        "Content-Type": "application/octet-stream",
        ...(expectedUID ? { "X-Gameplane-Server-UID": expectedUID } : {}),
      };
      return streamUpload(url, headers, file, opts);
    },
    archive: async (server: string, paths: string[], dest?: string, ns?: string): Promise<Blob | undefined> => {
      const query = new URLSearchParams(paths.map((path) => ["path", path]));
      if (dest) query.set("dest", dest);
      const res = await filesFetch(withNS(`${filesBase(server)}/archive?${query}`, ns),
        dest ? { method: "POST", headers: csrfHeaders() } : {});
      if (!dest) return sessionBody(res, res.blob());
    },
    downloadURL: (server: string, path: string, ns?: string) => {
      const query = new URLSearchParams({ path });
      const uid = serverUID(server);
      if (uid) query.set("expectedUID", uid);
      return withCluster(withNS(`${filesBase(server)}/download?${query}`, ns));
    },
  };

  const Logs = {
    history: (server: string, source: "pod" | "file", before = "", ns?: string) => {
      const route = source === "pod" ? "logs/pod/history" : "logs/history";
      return api<LogHistoryPage>(withNS(`/servers/${encodeURIComponent(server)}/${route}?before=${encodeURIComponent(before)}`, ns));
    },
    downloadURL: (server: string, ns?: string) =>
      withCluster(withNS(`/servers/${encodeURIComponent(server)}/logs/download`, ns)),
    // Live tail of the configured game log file, via the agent (mTLS).
    // Request a tail only with log history authority.
    fileStreamPath: (server: string, ns?: string, mode: "live" | "replay" = "replay") =>
      withCluster(withNS(`/ws/servers/${encodeURIComponent(server)}/logs?${mode === "live" ? "from=end" : "tail=500"}`, ns)),
    // Live stream of the game container's stdout via the pod-log API.
    // Shows download/config output during startup — before the game's own
    // log file exists — and works even when agent mTLS isn't configured.
    podStreamPath: (server: string, ns?: string, mode: "live" | "replay" = "replay") =>
      withCluster(withNS(`/ws/servers/${encodeURIComponent(server)}/logs/pod?from=${mode === "live" ? "end" : "start"}`, ns)),
  };
  return { Servers, Templates, Namespaces, Cluster, Backups, Schedules, Restores, BackupDestinations, SecuritySettings, Players, Files, Logs, Captures: request.Captures, Shares: request.Shares };
}

/** Capture cluster/namespace once before starting any asynchronous operation. */
export function createResourceClient(scope: ResourceScope & {name?: string; uid?: string}, signal?: AbortSignal): ResourceClient {
  const captured = Object.freeze({ ...scope });
  return {
    ...makeResourceEndpoints(createRequestClient(captured, signal), captured),
    withSignal: (nextSignal: AbortSignal) => createResourceClient(captured, nextSignal),
  };
}

export type ResourceClient = ReturnType<typeof makeResourceEndpoints> & {
  withSignal: (signal: AbortSignal) => ResourceClient;
};

// Legacy standalone endpoints are explicitly local unless a method accepts an explicit cluster.
export const { Servers, Templates, Namespaces, Cluster, Backups, Schedules, Restores, BackupDestinations, SecuritySettings, Players, Files, Logs } = makeResourceEndpoints({
  api, url: (path) => withClusterParam(path), raw: sessionFetch, Captures, Shares,
});
