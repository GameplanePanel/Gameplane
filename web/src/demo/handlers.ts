// Handlers for the website demo (`vite build --mode demo`, see web/specs.md).
//
// The demo serves the screenshot dataset (src/test/handlers.ts) and puts a
// small in-memory layer in front of it, so that the common writes (create,
// edit, delete, start/stop a server; schedules, restores and users) show up
// in the lists afterwards. Everything lives in this tab's memory: a reload
// starts again from the sample data. Nothing leaves the browser: requests
// that no mock answers get a 501 instead of reaching the network.

import { http, HttpResponse, passthrough, type RequestHandler, type WebSocketHandler } from "msw";
import { buildScreenshotHandlers, handlers as defaultHandlers } from "@/test/handlers";
import { getScreenshotData } from "@/test/screenshotData";
import { makeCatalog, makeRestore, makeSchedule, makeServer, makeUser } from "@/test/factories";
import { makeModuleUpdate, makeServerModuleNotes } from "@/test/moduleNotes";
import type { BackupSchedule, CatalogEntry, GameServer, GameServerPhase, ModuleUpdateRequest, Restore, User } from "@/types";

type Handler = RequestHandler | WebSocketHandler;

const DEFAULT_NAMESPACE = "gameplane-games";

/** Reads a JSON body; a missing or malformed body reads as an empty object. */
async function body<T>(request: Request): Promise<Partial<T>> {
  const parsed: unknown = await request.json().catch(() => null);
  return parsed !== null && typeof parsed === "object" ? (parsed as Partial<T>) : {};
}

function namespaceOf(request: Request): string {
  return new URL(request.url).searchParams.get("namespace") || DEFAULT_NAMESPACE;
}

function uid(): string {
  return `demo-${Math.random().toString(36).slice(2, 10)}`;
}

/** Removes the first item matching pred; reports whether one was removed. */
function removeWhere<T>(items: T[], pred: (item: T) => boolean): boolean {
  const index = items.findIndex(pred);
  if (index < 0) return false;
  items.splice(index, 1);
  return true;
}

// Matches /servers/<name>:<action>, the API's lifecycle action routes.
const SERVER_ACTION = /\/servers\/([^/:?]+):(start|stop|restart|wake|clone)(\?.*)?$/;

const PHASE_AFTER: Record<string, GameServerPhase> = {
  start: "Running",
  restart: "Running",
  wake: "Running",
  stop: "Stopped",
};

/**
 * buildDemoHandlers returns the demo's handler list. base is the path the
 * dashboard is served from (import.meta.env.BASE_URL, "/demo/" on the
 * website): requests under it are the app's own files and reach the network.
 */
export function buildDemoHandlers(base: string): Handler[] {
  const data = getScreenshotData();
  const servers: GameServer[] = data.servers;
  const schedules: BackupSchedule[] = data.schedules;
  const restores: Restore[] = data.restores;
  const users: User[] = data.users;
  let signedIn = true;
  let updated = false;
  let dismissed = false;
  // One installed module has an update with an important note.
  const update = makeModuleUpdate({
    servers: { items: servers.slice(0, 1).map((s) => ({ namespace: s.metadata.namespace ?? DEFAULT_NAMESPACE, name: s.metadata.name, effect: "restarts" })), hidden: 0 },
  });
  const valheim = (): CatalogEntry => makeCatalog({
    name: "valheim", displayName: "Valheim", game: "valheim", moduleName: "valheim", summary: "Valheim dedicated server",
    sources: [{ name: update.source, type: "oci" }], installed: true, installedFrom: update.source, phase: "Ready",
    versions: [update.targetVersion, update.installedVersion], latestVersion: update.targetVersion,
    installedVersion: updated ? update.targetVersion : update.installedVersion, changelogState: "Available",
    ...(updated ? {} : { updateVersion: update.targetVersion, updateImportant: true }),
  });

  const findServer = (name: string) => servers.find((s) => s.metadata.name === name);
  const creator = users[0];
  const owner = () => ({ "gameplane.local/owner-id": String(creator.id), "gameplane.local/owner": creator.username });

  const stateful: Handler[] = [
    // Auth: the demo starts signed in; signing out shows the login page,
    // where any username and password sign back in.
    http.get("/users/me", () => (signedIn ? undefined : new HttpResponse("unauthorized\n", { status: 401 }))),
    http.post("/auth/login", async ({ request }) => {
      const input = await body<{ username: string; password: string }>(request);
      if (!input.username || !input.password) return new HttpResponse("invalid credentials\n", { status: 401 });
      signedIn = true;
      const user = users.find((u) => u.username === input.username) ?? users[0];
      return HttpResponse.json(
        { user, csrf: "demo-csrf-token" },
        { headers: { "Set-Cookie": "gameplane_csrf=demo-csrf-token; Path=/; SameSite=Lax" } },
      );
    }),
    http.post("/auth/logout", () => {
      signedIn = false;
      return new HttpResponse(null, { status: 204 });
    }),

    // Module release notes
    http.get("/modules/catalog", () => HttpResponse.json({ items: [makeCatalog(), valheim()] })),
    http.get("/modules/:name/update", () => updated
      ? HttpResponse.json({ code: "module_up_to_date", message: "no newer version is offered" }, { status: 409 })
      : HttpResponse.json(update)),
    http.post("/modules/:name/update", async ({ request }) => {
      const input = await body<ModuleUpdateRequest>(request);
      if (input.confirm?.notesFingerprint !== update.notesFingerprint) {
        return HttpResponse.json({ code: "module_update_confirmation_required", message: "confirm the release notes first", update }, { status: 409 });
      }
      updated = true;
      return HttpResponse.json({});
    }),
    http.get("/modules/:name/changelog", () => {
      const version = updated ? update.targetVersion : update.installedVersion;
      const first = { version: update.installedVersion, important: false, notes: "First version of this module." };
      return HttpResponse.json({ module: update.module, version, changelogState: "Available", releases: [...(updated ? update.releases : []), first] });
    }),
    http.get("/servers/:name/module-notes", ({ params }) => {
      if (String(params.name) !== update.servers.items[0]?.name || dismissed) return HttpResponse.json(makeServerModuleNotes());
      const notes = update.releases.filter((r) => r.important);
      return HttpResponse.json(makeServerModuleNotes(updated
        ? { runsVersion: update.targetVersion, installedVersion: update.targetVersion, offeredVersion: update.targetVersion, done: notes }
        : { offeredVersion: update.targetVersion, ahead: notes }));
    }),
    http.post("/servers/:name/module-notes/dismiss", () => {
      dismissed = true;
      return new HttpResponse(null, { status: 204 });
    }),

    // Servers
    // Screenshot mode fabricates a fallback for arbitrary names. A deleted
    // demo server must stay gone, including on a subsequent access refresh.
    http.get("/servers/:name", ({ params }) => {
      const name = String(params.name);
      if (!name.includes(":") && !findServer(name)) return new HttpResponse(null, { status: 404 });
    }),
    http.post("/servers", async ({ request }) => {
      const input = await body<GameServer & { spec: { capture?: { nodeDiagnostic?: boolean } } }>(request);
      if (input.spec?.capture?.enabled || input.spec?.capture?.nodeDiagnostic) return new HttpResponse(null, { status: 400 });
      const name = input.metadata?.name || `server-${servers.length + 1}`;
      if (findServer(name)) return new HttpResponse(`gameserver "${name}" already exists\n`, { status: 409 });
      const created = makeServer({
        metadata: {
          name,
          namespace: namespaceOf(request),
          uid: uid(),
          creationTimestamp: new Date().toISOString(),
          annotations: { ...input.metadata?.annotations, ...owner() },
        },
        spec: { templateRef: { name: "minecraft-java" }, ...input.spec },
        status: { phase: "Running", startedAt: new Date().toISOString(), agent: { playersOnline: 0, playersMax: 20 } },
      });
      servers.push(created);
      return HttpResponse.json(created, { status: 201 });
    }),
    http.put("/servers/:name", async ({ params, request }) => {
      const server = findServer(String(params.name));
      if (!server) return undefined;
      const input = await body<GameServer>(request);
      if (input.spec) server.spec = { ...server.spec, ...input.spec };
      if (input.metadata?.annotations) server.metadata.annotations = { ...input.metadata.annotations };
      return HttpResponse.json(server);
    }),
    http.delete("/servers/:name", ({ params }) =>
      removeWhere(servers, (s) => s.metadata.name === String(params.name)) ? new HttpResponse(null, { status: 204 }) : undefined,
    ),
    http.post(SERVER_ACTION, async ({ request }) => {
      const match = SERVER_ACTION.exec(new URL(request.url).pathname);
      const server = match ? findServer(decodeURIComponent(match[1] ?? "")) : undefined;
      if (!match || !server) return undefined;
      const action = match[2] ?? "";
      if (action === "clone") {
        const input = await body<{ newName: string }>(request);
        const name = input.newName || `${server.metadata.name}-copy`;
        if (findServer(name)) return new HttpResponse(`gameserver "${name}" already exists\n`, { status: 409 });
        const spec = structuredClone(server.spec);
        delete spec.capture;
        const copy = makeServer({
          metadata: { namespace: server.metadata.namespace, name, uid: uid(), creationTimestamp: new Date().toISOString(), annotations: owner() },
          spec,
          status: { phase: "Running", startedAt: new Date().toISOString(), agent: { playersOnline: 0 } },
        });
        servers.push(copy);
        return HttpResponse.json(copy);
      }
      server.status = {
        ...server.status,
        phase: PHASE_AFTER[action] ?? server.status?.phase,
        startedAt: PHASE_AFTER[action] === "Running" ? new Date().toISOString() : server.status?.startedAt,
      };
      return new HttpResponse(null, { status: 202 });
    }),

    // Backup schedules
    http.post("/schedules", async ({ request }) => {
      const input = await body<BackupSchedule & { metadata: { generateName?: string } }>(request);
      const name = input.metadata?.name || `${input.metadata?.generateName ?? "schedule-"}${Math.random().toString(36).slice(2, 7)}`;
      const created = makeSchedule({
        metadata: { name, namespace: namespaceOf(request), uid: uid(), resourceVersion: "1" },
        ...(input.spec ? { spec: input.spec } : {}),
      });
      schedules.push(created);
      return HttpResponse.json(created, { status: 201 });
    }),
    http.put("/schedules/:name", async ({ params, request }) => {
      const schedule = schedules.find((s) => s.metadata.name === String(params.name));
      if (!schedule) return undefined;
      const input = await body<BackupSchedule>(request);
      if (input.spec) schedule.spec = input.spec;
      return HttpResponse.json(schedule);
    }),
    http.delete("/schedules/:name", ({ params }) =>
      removeWhere(schedules, (s) => s.metadata.name === String(params.name)) ? new HttpResponse(null, { status: 204 }) : undefined,
    ),

    // Restores
    http.post("/restores", async ({ request }) => {
      const input = await body<Restore & { metadata: { generateName?: string } }>(request);
      const name = input.metadata?.name || `${input.metadata?.generateName ?? "restore-"}${Math.random().toString(36).slice(2, 7)}`;
      const created = makeRestore({
        metadata: { name, namespace: namespaceOf(request), creationTimestamp: new Date().toISOString() },
        ...(input.spec ? { spec: input.spec } : {}),
        status: { phase: "Succeeded" },
      });
      restores.push(created);
      return HttpResponse.json(created, { status: 201 });
    }),
    http.delete("/restores/:name", ({ params }) =>
      removeWhere(restores, (r) => r.metadata.name === String(params.name)) ? new HttpResponse(null, { status: 204 }) : undefined,
    ),

    // Users
    http.post("/users", async ({ request }) => {
      const input = await body<User>(request);
      const role = typeof input.role === "string" && input.role.trim();
      if (!role) return new HttpResponse(null, { status: 400 });
      const created = makeUser({
        id: Math.max(0, ...users.map((u) => u.id)) + 1,
        username: input.username || "new-user",
        displayName: input.displayName ?? input.username ?? "",
        email: input.email ?? "",
        role,
        createdAt: new Date().toISOString(),
      });
      users.push(created);
      return HttpResponse.json(created, { status: 201 });
    }),
    http.patch("/users/:id", async ({ params, request }) => {
      const user = users.find((u) => u.id === Number(params.id));
      if (!user) return undefined;
      const input = await body<User>(request);
      if (input.displayName !== undefined) user.displayName = input.displayName;
      if (input.email !== undefined) user.email = input.email;
      if (input.role !== undefined) user.role = input.role;
      return HttpResponse.json(user);
    }),
    http.delete("/users/:id", ({ params }) =>
      removeWhere(users, (u) => u.id === Number(params.id)) ? new HttpResponse(null, { status: 204 }) : undefined,
    ),
  ];

  // Document navigations under the base load the SPA from the static host.
  // Anything else (an OIDC sign-in, a file download) would leave the demo,
  // so it gets a short page saying so instead.
  const navigation = http.all("*", ({ request }) => {
    if (request.mode !== "navigate") return undefined;
    const url = new URL(request.url);
    if (url.origin === location.origin && url.pathname.startsWith(base)) return passthrough();
    return new HttpResponse(
      '<!doctype html><meta charset="utf-8"><title>Gameplane demo</title>' +
        '<p style="font-family:sans-serif">This action needs a real Gameplane installation. ' +
        `<a href="${base}">Back to the demo</a></p>`,
      { status: 501, headers: { "Content-Type": "text/html; charset=utf-8" } },
    );
  });

  // Last in line: a request no mock answered. The app's own files (under the
  // base) load normally; nothing else may reach the network.
  const fallback = http.all("*", ({ request }) => {
    const url = new URL(request.url);
    if (url.origin === location.origin && url.pathname.startsWith(base)) return passthrough();
    return new HttpResponse("not available in the demo\n", { status: 501 });
  });

  // The default set answers the few endpoints the screenshot set leaves out.
  return [navigation, ...stateful, ...buildScreenshotHandlers(data), ...defaultHandlers, fallback];
}
