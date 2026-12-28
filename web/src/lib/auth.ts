import { useQuery, type QueryClient } from "@tanstack/react-query";
import { appURL } from "./appURL";
import { sessionChanged } from "./browserSession";
import { api, APIError } from "@/lib/api";
import { signInWithJWT } from "@/lib/jwtSignIn";
import type { User, Role } from "@/types";

// Only the server can evaluate the delegator's primary grants, selector
// ceilings and protected duties. A missing projection cannot authorize a grant.
export function canTransferPanelRole(me: User | undefined, role: Role) {
  return !!me && role.transferable === true;
}

// Directory and role responses contain per-operator mutation hints. Avoid
// reusing cached hints when the signed-in account or its grants change.
export function accountAuthority(me: User | undefined) {
  return JSON.stringify([me?.id, me?.role, me?.permissionsByCluster ?? me?.permissions]);
}

// Total attempts for /users/me before the route guards give up and show a
// retry card. Three covers a rolling API restart without stalling the UI.
const ME_ATTEMPTS = 3;

export function identityDenied(error: unknown) {
  return error instanceof APIError && (error.status === 401 || error.status === 403);
}

function forgetAccount(client: QueryClient) {
  // Leave the active identity observer and the public instance language alone.
  client.removeQueries({
    predicate: ({ queryKey: key }) => key.length !== 1 || (key[0] !== "me" && key[0] !== "auth-locale"),
  });
  client.getMutationCache().clear();
  client.setQueryData(["me"], null);
}

export function useMe(refetchInterval?: number) {
  return useQuery({
    queryKey: ["me"],
    queryFn: async ({ client, signal }) => {
      const prior = client.getQueryData<User | null>(["me"]);
      const restart = () => {
        // A new document also isolates notices, component state and any late
        // mutation callbacks. Never publish the new identity in the old tab.
        forgetAccount(client);
        // With no identity loaded yet there is nothing to leave behind, so a
        // tab that opened while another one signed in keeps its page.
        if (prior) location.replace(appURL("/"));
        else location.reload();
        return null;
      };
      if (!signal.aborted && sessionChanged()) return restart();
      try {
        const user = await api<User>("/users/me", { signal });
        if (!signal.aborted && (sessionChanged() || (prior && prior.id !== user.id))) return restart();
        return user;
      } catch (error) {
        if (!signal.aborted && sessionChanged()) return restart();
        if (!signal.aborted && prior && identityDenied(error)) forgetAccount(client);
        if (signal.aborted || !(error instanceof APIError) || !error.jwtSignIn) throw error;
        // A failure here replaces the 401: a 403 shows the no-access card, a
        // 401 goes to the login page.
        await signInWithJWT(signal);
        if (prior) {
          // The session ended under an open page, and the proxy may vouch for
          // someone else now. Start over instead of reusing this document.
          location.reload();
          return null;
        }
        // Everything else the page asked for was refused along with us.
        const others = { predicate: ({ queryKey }: { queryKey: readonly unknown[] }) => queryKey[0] !== "me" };
        await client.cancelQueries(others);
        void client.resetQueries(others);
        return await api<User>("/users/me", { signal });
      }
    },
    select: (user: User | null) => user ?? undefined,
    refetchInterval,
    refetchOnWindowFocus: refetchInterval ? "always" : false,
    // A 401 or 403 is a definitive denial. Do not retain a stale identity.
    // Anything else (API rollout, proxy hiccup, a stalled DB connection) is
    // transient, and must not be mistaken for "you are not allowed here".
    retry: (failureCount, err) =>
      !identityDenied(err) && failureCount + 1 < ME_ATTEMPTS,
  });
}

/**
 * can reports whether the current user holds a permission. It mirrors the
 * server's rbac.Can: for a namespaced check, a cluster-wide ("*" namespace)
 * or exact namespace grant must belong to the explicit target cluster or
 * the "*" wildcard cluster when permissionsByCluster is present. The API
 * enforces authorization independently of these UI checks.
 *
 * When permissionsByCluster is absent (older API), falls back to the flat
 * permissions structure (cluster-agnostic).
 *
 * Pass the explicit target cluster for namespaced checks; omit both ns and
 * cluster for control-plane permissions. Server resource controls consume
 * verified target access through resourceCan/canControl; their useMe calls
 * track identity readiness rather than replacing that permission source.
 */
export function can(
  me: User | undefined,
  perm: string,
  ns?: string,
  cluster?: string,
): boolean {
  // Backward compatibility: when permissionsByCluster is absent, use flat structure.
  if (!me?.permissionsByCluster) {
    const perms = me?.permissions;
    if (!perms) return false;
    const has = (set: string[] | undefined) =>
      !!set && (set.includes("*") || set.includes(perm));
    if (has(perms["*"])) return true;
    if (!clusterWidePermissions.has(perm) && ns && ns !== "*" && has(perms[ns])) return true;
    return false;
  }

  const perms = me.permissionsByCluster;

  // Helper: does user hold perm cluster-wide ("*" namespace) on cluster ck?
  const cwHolds = (ck: string): boolean => {
    const clusterPerms = perms[ck];
    if (!clusterPerms) return false;
    const nsPerms = clusterPerms["*"];
    if (!nsPerms) return false;
    return nsPerms.includes("*") || nsPerms.includes(perm);
  };

  // These routes always use cluster-wide grants, even with no target in the URL.
  if (clusterWidePermissions.has(perm)) return cwHolds(cluster || "local") || cwHolds("*");

  // A namespace or a cluster argument marks the check as namespaced (the
  // backend's namespaced flag); control-plane checks pass neither.
  const namespaced = ns !== undefined || cluster !== undefined;
  if (!namespaced) {
    // Installation-wide decisions use the current primary assignment. Only
    // the primary administrator receives the virtual all-cluster wildcard.
    return !!perms["*"]?.["*"]?.includes("*") ||
      (perm !== "*" && !!perms.local?.["*"]?.includes(perm));
  }

  // Namespaced perm: gated by target cluster (or "*" wildcard cluster).
  // Iterate through target cluster first, then wildcard, to match backend order.
  const targetClusters = cluster !== undefined ? [cluster, "*"] : ["*"];
  for (const ck of targetClusters) {
    if (cwHolds(ck)) {
      return true;
    }
    const clusterPerms = perms[ck];
    if (!clusterPerms) continue;
    const nsPerms = ns && ns !== "*" ? clusterPerms[ns] : undefined;
    if (!nsPerms) continue;
    if (nsPerms.includes("*") || nsPerms.includes(perm)) {
      return true;
    }
  }
  return false;
}

const clusterWidePermissions = new Set([
  "cluster:read", "cluster:health:read", "cluster:nodes:read", "cluster:storage:read", "cluster:usage:read",
  "modules:read", "modules:manage", "templates:read", "templates:write", "templates:admin",
]);

export function canManageAccounts(me: User | undefined) {
  return ["users:manage", "users:invite", "users:create", "users:list", "users:read", "users:profile:read",
    "users:lookup", "userTokens:read", "userSftp:read"].some((key) => can(me, key));
}

// A scope-only reader cannot enumerate registrations. The account already
// identifies the exact cluster and namespace of each approved audit duty.
// A virtual all-cluster administrator uses the panel trail.
export function auditScopes(me: User | undefined) {
  return Object.entries(me?.permissionsByCluster ?? {}).flatMap(([cluster, byNamespace]) => {
    if (!cluster || cluster === "*") return [];
    return Object.entries(byNamespace).flatMap(([namespace, keys]) =>
      namespace && keys.includes("audit:scope:read") ? [{ cluster, namespace }] : []);
  });
}

export function canOpenAudit(me: User | undefined) {
  return can(me, "audit:read") || auditScopes(me).length > 0;
}

export function canOpenUsers(me: User | undefined) {
  return canManageAccounts(me) || (can(me, "roles:read") &&
    ["roles:manage", "roles:create", "roles:edit", "roles:delete"].some((key) => can(me, key)));
}

const configSections = ["general", "auth", "notifications", "telemetry", "i18n", "modRegistries"] as const;
type ConfigSection = typeof configSections[number];

/** Keep direct links and section actions aligned with rbac.SectionAllowed. */
export function canUseConfigSection(
  me: User | undefined,
  section: ConfigSection,
  effect: "read" | "manage" | "test" | "replaceCredential" | "removeCredential" = "read",
) {
  if (!can(me, "config:read") && !can(me, `config:${section}:read`)) return false;
  if (effect === "read") return true;
  if (section === "auth") return can(me, "*");
  return can(me, "config:manage") || can(me, `config:${section}:${effect}`);
}

export function canOpenAdminSettings(me: User | undefined) {
  return configSections.some((section) => canUseConfigSection(me, section));
}

/** Navigation may lead to any granted workload cluster. The target page
 * checks the particular registration before issuing a workload request. */
export function hasWorkloadView(me: User | undefined, keys: string[], namespace = "*", cluster?: string) {
  const clusters = cluster ? [cluster] : Object.keys(me?.permissionsByCluster ?? {local: {}});
  return clusters.some(id => keys.some(key => can(me, key, namespace, id)));
}

export function canOpenModules(me: User | undefined, cluster?: string) {
  return hasWorkloadView(me, ["modules:read", "modules:catalog:read", "modules:installed:read", "moduleSources:read"], "*", cluster);
}

export function adminSettingsNav(me: User | undefined) {
  return {
    showAdminSections: can(me, "config:read") && can(me, "config:manage"),
    showDnsZones: can(me, "*"),
    showModuleSources: hasWorkloadView(me, ["modules:read", "moduleSources:read"]),
  };
}

/** Older registries omit accessScopes. Use the caller's declared scopes in
 * that case, including grants attached to the wildcard cluster. */
export function readableAccessScopes(me: User | undefined, cluster: string, registryScopes?: string[]) {
  const candidates = registryScopes ?? [...new Set(["*",
    ...Object.keys(me?.permissionsByCluster?.[cluster] ?? {}),
    ...Object.keys(me?.permissionsByCluster?.["*"] ?? {}),
    ...Object.keys(me?.permissionsByCluster ? {} : me?.permissions ?? {}),
  ])];
  return candidates.filter(ns => can(me, "scopeRoles:read", ns, cluster) || can(me, "bindings:read", ns, cluster));
}
