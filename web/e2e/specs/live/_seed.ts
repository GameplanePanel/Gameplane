import { test, type APIRequestContext, type APIResponse } from "@playwright/test";
import { setTimeout as delay } from "node:timers/promises";

// Shared helpers for the live-mode data-screen specs. These talk to the
// REAL Gameplane API (through vite's proxy onto the kubectl port-forward
// globalSetup spawns) using the admin session cookies in storageState.
//
// Why seed through the API instead of reusing the Go e2e suite's fixtures:
// the Go suite registers a t.Cleanup for everything it creates, so by the
// time the Playwright job runs those CRs are already gone. Each live spec
// therefore creates the real objects it asserts on and deletes them again,
// which keeps it deterministic and independent of Go-suite test ordering.

// Re-export loginIfNeeded for live specs. The live specs own the navigation step:
// each must navigate and settle the page before calling loginIfNeeded.
export { loginIfNeeded } from "../../pages/LoginPage";

// seedHeaders builds the headers a seed mutation needs:
//
//   - X-Gameplane-CSRF — the API enforces double-submit CSRF on every mutating
//     request (the header must equal the gameplane_csrf cookie; api/internal/
//     auth/sessions.go). The browser app echoes it automatically (lib/api.ts);
//     an APIRequestContext does not, so we read the token out of storageState
//     and set it ourselves. Without this every seed POST/DELETE would 403.
//   - Accept: application/json — vite's dev proxy serves the SPA shell for
//     text/html navigations on collision paths like /servers, and forwards
//     everything else to the API. Pinning Accept keeps the seed request on
//     the API side of that bypass regardless of Playwright's default.
export async function seedHeaders(request: APIRequestContext): Promise<Record<string, string>> {
  const state = await request.storageState();
  const token = state.cookies.find((c) => c.name === "gameplane_csrf")?.value ?? "";
  return { "X-Gameplane-CSRF": token, Accept: "application/json" };
}

// The live specs share the API's authenticated write budget. Retry once
// only after an explicit refusal, never after an ambiguous write failure.
export async function writeWithBudget<T extends Pick<APIResponse, "status" | "headers">>(
  send: () => Promise<T>,
): Promise<T> {
  const result = await send();
  if (result.status() !== 429) return result;
  const seconds = Number(result.headers()["retry-after"]);
  if (!Number.isInteger(seconds) || seconds < 1 || seconds > 30) return result;
  const info = test.info();
  info.setTimeout(info.timeout + seconds * 1_000);
  await delay(seconds * 1_000);
  return send();
}

// A name conflict is never proof that this test owns the fixture. Only
// register cleanup for resources returned by a successful creation.
async function expectSeedOk(res: Pick<APIResponse, "ok" | "text" | "status">, what: string): Promise<void> {
  if (!res.ok()) {
    throw new Error(`${what} failed: ${res.status()} ${await res.text().catch(() => "")}`);
  }
}

export interface Seeded {
  name: string;
  // Best-effort teardown — safe to call even if the object is already gone.
  // Takes a live request context: Playwright disposes the beforeAll request
  // before afterAll runs, so the cleanup must use afterAll's own `request`
  // rather than closing over the (now-closed) one used to seed.
  cleanup: (request: APIRequestContext) => Promise<void>;
}

// Idle pods keep the agent running. The console test needs an interactive
// shell, matching applyBusyboxPTYTemplate in the deployed Go suite.
export async function seedTemplate(
  request: APIRequestContext,
  name: string,
  serverAccess?: Record<string, unknown>,
  mode: "idle" | "shell" | {
    command: string[];
    actions: { id: string; displayName: string; command: string; transport: "stdin" }[];
  } = "idle",
): Promise<Seeded> {
  const res = await apiSend(request, "POST", "/templates", {
    apiVersion: "gameplane.local/v1alpha1",
    kind: "GameTemplate",
    metadata: { name },
    spec: {
      displayName: `E2E live ${name}`,
      ...(serverAccess?{serverAccess}:{}),
      game: "busybox",
      version: "1",
      image: "busybox:1.36",
      command: typeof mode === "object"
        ? mode.command
        : mode === "shell" ? ["sh"] : ["sh", "-c", "echo gameplane-ready && sleep 100000"],
      ...(typeof mode === "object" ? { capabilities: { actions: mode.actions } } : {}),
      ports: [{ name: "noop", containerPort: 12345, advertise: true, protocol: "TCP" }],
      // The live console test opens the same PTY route as deployed clients.
      consoleMode: "pty",
    },
  });
  await expectSeedOk(res, `seed template ${name}`);
  return {
    name,
    cleanup: async (req: APIRequestContext) => {
      await apiSend(req,"DELETE",`/templates/${name}`).catch(() => undefined);
    },
  };
}

export interface SeedServerOpts {
  name: string;
  template: string;
  description?: string;
}

export interface SeededServer extends Seeded {
  uid: string;
}

// A later test may have recreated the server under the same name.
export async function deleteSeededServer(request: APIRequestContext, server: Pick<SeededServer, "name" | "uid">) {
  return writeWithBudget(async () => request.delete(`/servers/${server.name}?namespace=gameplane-games`, {
    headers: { ...await seedHeaders(request), "X-Gameplane-Server-UID": server.uid },
  }));
}

export async function seededServer(name: string, res: Pick<APIResponse, "ok" | "text" | "status" | "json">): Promise<SeededServer> {
  await expectSeedOk(res, `seed server ${name}`);
  const { metadata } = await res.json() as { metadata: { name: string; namespace: string; uid: string } };
  if (metadata.name !== name || metadata.namespace !== "gameplane-games" || !metadata.uid) {
    throw new Error(`unexpected server identity for ${name}`);
  }
  const { uid } = metadata;
  return {
    name, uid,
    cleanup: async (request) => {
      await deleteSeededServer(request, { name, uid }).catch(() => undefined);
    },
  };
}

// seedServer creates a namespaced GameServer referencing `template`. The
// API defaults the namespace to scope.DefaultNamespace ("gameplane-games") —
// the same default the dashboard reads — so seeded and rendered data line up
// without passing ?namespace=. The description annotation mirrors what the
// create-server wizard writes (gameplane.local/description).
export async function seedServer(request: APIRequestContext, opts: SeedServerOpts): Promise<SeededServer> {
  return seededServer(opts.name, await createGameServer(request, opts));
}

// A deleting GameServer is already hidden by the API, but its finalizers
// can still reserve the name. Retry only an explicit create conflict. The
// successful POST must supply the identity used by the new cleanup.
export async function recreateSeededServer(
  request: APIRequestContext, previous: SeededServer, template: string,
): Promise<SeededServer> {
  const opts = { name: previous.name, template };
  let response = await createGameServer(request, opts);
  for (const wait of [250, 500, 1_000, 2_000, 4_000, 5_000, 5_000, 5_000]) {
    if (response.status() !== 409) break;
    await delay(wait);
    response = await createGameServer(request, opts);
  }
  return seededServer(opts.name, response);
}

function createGameServer(request: APIRequestContext, opts: SeedServerOpts) {
  return apiSend(request, "POST", "/servers", {
    apiVersion: "gameplane.local/v1alpha1",
    kind: "GameServer",
    metadata: {
      name: opts.name,
      ...(opts.description
        ? { annotations: { "gameplane.local/description": opts.description } }
        : {}),
    },
    spec: { templateRef: { name: opts.template } },
  });
}

// Generic mutating call with the CSRF header. Path is relative to the request's baseURL.
export async function apiSend(
  request: APIRequestContext,
  method: "POST" | "PUT" | "PATCH" | "DELETE",
  path: string,
  data?: unknown,
): Promise<APIResponse> {
  return writeWithBudget(async () => request.fetch(path, {
    method,
    headers: await seedHeaders(request),
    ...(data === undefined ? {} : { data }),
  }));
}

export interface SeededUser extends Seeded {
  id: number;
  username: string;
  password: string;
}

// POST /users checks a 12-byte minimum in UTF-8 (auth.MinPasswordLen).
// username must match ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$ (validate.go:17); role must exist
// (default "viewer"). Response JSON includes numeric `id`.
export async function seedUser(
  request: APIRequestContext,
  opts: { username: string; password?: string; role?: string; displayName?: string },
): Promise<SeededUser> {
  const password = opts.password ?? `E2e-${Math.random().toString(36).slice(2, 12)}-Pw1`;
  const res = await apiSend(request, "POST", "/users", {
    username: opts.username,
    password,
    role: opts.role ?? "viewer",
    ...(opts.displayName ? { displayName: opts.displayName } : {}),
  });
  if (!res.ok()) {
    throw new Error(`seed user ${opts.username} failed: ${res.status()} ${await res.text().catch(() => "")}`);
  }
  const { id } = (await res.json()) as { id: number };
  return {
    name: opts.username,
    username: opts.username,
    password,
    id,
    cleanup: (req) => deleteUser(req, id),
  };
}

// DELETE /users/{id}; best-effort, safe if already gone. Also removes the user's bindings.
export async function deleteUser(request: APIRequestContext, id: number): Promise<void> {
  await apiSend(request, "DELETE", `/users/${id}`).catch(() => undefined);
}

// POST /roles {name, description, permissions} (roles.go:116). Permission keys must exist in
// api/internal/rbac/catalog.go (e.g. "servers:read"); "*" is rejected.
export async function seedRole(
  request: APIRequestContext,
  opts: { name: string; description?: string; permissions: string[] },
): Promise<Seeded> {
  const res = await apiSend(request, "POST", "/roles", {
    name: opts.name,
    description: opts.description ?? "",
    permissions: opts.permissions,
  });
  await expectSeedOk(res, `seed role ${opts.name}`);
  return {
    name: opts.name,
    cleanup: async (req) => {
      await apiSend(req, "DELETE", `/roles/${encodeURIComponent(opts.name)}`).catch(() => undefined);
    },
  };
}

export const RESTIC_REPO_URL = "rest:http://gameplane-test-restic.gameplane-system.svc:8000/";
export const RESTIC_REPO_PASSWORD = "e2e-test-password-not-secret";
// Same values as test/e2e/fixtures/backup-restic-secret.yaml (stringData repo/password), so the
// repository initialised by TestE2E_ResticRepoReady is reused.

// POST /backup-destinations {name,url,password} (destinations.go:97-). Creates a Secret in
// gameplane-games labelled gameplane.local/backup-destination=true with keys repo+password.
// 400 unless name is a DNS label.
export async function seedBackupDestination(
  request: APIRequestContext,
  name: string,
): Promise<Seeded> {
  const res = await apiSend(request, "POST", "/backup-destinations", {
    name,
    url: RESTIC_REPO_URL,
    password: RESTIC_REPO_PASSWORD,
  });
  await expectSeedOk(res, `seed backup destination ${name}`);
  return {
    name,
    cleanup: async (req) => {
      await apiSend(req, "DELETE", `/backup-destinations/${name}`).catch(() => undefined);
    },
  };
}

export interface SeedBackupReceipt {
  name:string;
  uid:string;
  server:string;
  serverUid:string;
}

// Live suites use a disposable kind cluster. Restore history expires with
// that cluster. The API has no Restore DELETE operation. Only clean up the
// single Backup returned by this fixture's POST and its current revision.
export async function cleanupServerBackup(request: APIRequestContext, receipt: SeedBackupReceipt): Promise<void> {
  if (!receipt.name || !receipt.uid || !receipt.serverUid || !receipt.server) return;
  const path = "/backups/"+encodeURIComponent(receipt.name);
  const res = await request.get(path,{headers:{Accept:"application/json"}}).catch(()=>null);
  if (!res?.ok()) return;
  const row = await res.json() as {
    metadata?:{name:string;namespace:string;uid:string;resourceVersion:string};
    accessTarget?:{name:string;uid:string};
  };
  const {metadata,accessTarget} = row;
  if (!metadata?.resourceVersion || metadata.name !== receipt.name || metadata.namespace !== "gameplane-games" ||
      metadata.uid !== receipt.uid || accessTarget?.name !== receipt.server || accessTarget.uid !== receipt.serverUid) return;
  const params = new URLSearchParams({expectedUID:receipt.uid,expectedResourceVersion:metadata.resourceVersion});
  await apiSend(request,"DELETE",path+"?"+params).catch(()=>undefined);
}
