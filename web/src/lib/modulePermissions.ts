import type { CatalogEntry, Module, SourceRef, User } from "@/types";
import { can } from "./auth";

/** Each operation must have its own workload views on the selected cluster. */
export function modulePermissions(actor: User, cluster: string) {
  const has = (key: string) => can(actor, key, "*", cluster);
  const legacy = has("modules:read");
  const manage = has("modules:manage");
  const catalog = legacy || has("modules:catalog:read");
  const installed = legacy || has("modules:installed:read");
  const sources = legacy || has("moduleSources:read");
  const source = (action: string) => sources && (manage || has("moduleSources:" + action));
  const namespaces = new Set([
    "*",
    ...Object.keys(actor.permissionsByCluster?.[cluster] ?? {}),
    ...Object.keys(actor.permissionsByCluster?.["*"] ?? {}),
    ...Object.keys(actor.permissionsByCluster ? {} : actor.permissions ?? {}),
  ]);
  const provision = installed && [...namespaces].some(ns =>
    (can(actor, "servers:create", ns, cluster) || can(actor, "servers:write", ns, cluster)) &&
    (has("templates:read") || can(actor, "templates:use", ns, cluster)));
  return {
    actor: actor.id,
    catalog, installed, sources, legacy,
    templates: has("templates:read"),
    provision,
    install: catalog && installed && (manage || has("modules:install")),
    upgrade: catalog && installed && (manage || has("modules:upgrade")),
    uninstall: installed && (manage || has("modules:uninstall")),
    // The builder also needs GET /archetypes, covered by modules:read or author.
    author: catalog && ((manage && legacy) || has("modules:author")),
    create: source("create"),
    edit: source("edit"),
    remove: source("delete"),
    upload: source("upload"),
    removeUpload: source("removeUpload"),
  };
}

export type ModulePermissions = ReturnType<typeof modulePermissions>;

/** Names of Module and ModuleSource resources use the complete DNS label limit. */
export function validModuleName(name: string) {
  return /^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/.test(name);
}

/** Use the installation projection as-is, without inferring package availability. */
export function installedEntry(mod: Module): CatalogEntry {
  return {
    name: mod.metadata.name, moduleName: mod.metadata.name,
    installed: true, sources: [], installedFrom: mod.spec.source?.name,
    pinnedVersion: mod.spec.version, phase: mod.status?.phase,
    installedVersion: mod.status?.appliedVersion, previousVersion: mod.status?.previousVersion,
    appliedDigest: mod.status?.appliedDigest, verifiedDigest: mod.status?.verifiedDigest,
    verifyPolicy: mod.status?.verifyPolicy,
    reason: mod.status?.conditions?.find((c) => c.type === "Ready")?.reason,
  };
}

/** Old single-source catalogs have an unambiguous merged version list.
 * An empty per-source list is authoritative, even in mixed catalogs. */
export function packageVersions(entry: CatalogEntry, source?: SourceRef) {
  if (!source) return [];
  const unambiguous = entry.sources.length === 1 && source.versions === undefined && !source.latestVersion;
  const selected = unambiguous ? entry : source;
  const versions = selected.versions ?? [];
  const latest = selected.latestVersion;
  const latestFirst = latest && (!selected.versions || versions.includes(latest)) ? [latest] : [];
  return [...new Set([...latestFirst, ...versions].filter(Boolean))];
}

/** An upgrade cannot switch the installation to a different source. */
export function installationVersions(entry: CatalogEntry): CatalogEntry {
  if (!entry.installed) return entry;
  const source = entry.sources.find(source => source.name === entry.installedFrom);
  const versions = packageVersions(entry, source);
  const latest = source?.latestVersion ?? (source?.versions === undefined ? entry.latestVersion : undefined);
  return { ...entry, versions, latestVersion: latest && versions.includes(latest) ? latest : undefined };
}
