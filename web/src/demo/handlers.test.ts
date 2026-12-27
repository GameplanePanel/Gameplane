// Website demo handlers (web/specs.md, "Website demo"): writes change the
// in-memory sample data that later reads return, and nothing outside the
// demo's own files reaches the network.
import { describe, expect, it, vi } from "vitest";
import { RequestHandler, getResponse, isPassthroughResponse, ws } from "msw";
import type { BackupSchedule, GameServer, Restore, User } from "@/types";

const BASE = "/demo/";

// Each build models a new tab in the same runtime, with its own mutable data.
const build = async () => (await import("./handlers")).buildDemoHandlers(BASE);

// getResponse takes HTTP handlers only; the WebSocket links are left out.
const httpHandlers = async () => (await build()).filter((h): h is RequestHandler => h instanceof RequestHandler);

async function setup() {
  const handlers = await httpHandlers();
  const call = async (method: string, path: string, json?: unknown) => {
    const response = await getResponse(handlers, new Request(new URL(path, location.origin), {
      method,
      ...(json === undefined ? {} : { body: JSON.stringify(json), headers: { "Content-Type": "application/json" } }),
    }));
    if (!response) throw new Error(`no response for ${method} ${path}`);
    return response;
  };
  const navigate = async (path: string) => {
    const request = new Request(new URL(path, location.origin));
    Object.defineProperty(request, "mode", { value: "navigate" });
    return getResponse(handlers, request);
  };
  return { call, navigate };
}

type Call = Awaited<ReturnType<typeof setup>>["call"];

const serverNames = async (call: Call) =>
  ((await (await call("GET", "/servers")).json()) as { items: GameServer[] }).items.map((s) => s.metadata.name);

const serverPhase = async (call: Call, name: string) =>
  ((await (await call("GET", "/servers")).json()) as { items: GameServer[] }).items.find((s) => s.metadata.name === name)?.status?.phase;

describe("buildDemoHandlers", () => {
  it("lists a created server, updates it, and drops it after delete", async () => {
    const { call } = await setup();
    const created = await call("POST", "/servers?namespace=gameplane-games", {
      metadata: { name: "demo-valheim" },
      spec: { templateRef: { name: "valheim" } },
    });
    expect(created.status).toBe(201);
    const server = await created.json() as GameServer;
    expect(server.metadata.uid).toBeTruthy();
    const detail = async () => call("GET", "/servers/demo-valheim");
    expect((await (await detail()).json() as GameServer).metadata.uid).toBe(server.metadata.uid);
    expect(await serverNames(call)).toContain("demo-valheim");
    expect((await call("POST", "/servers", { metadata: { name: "demo-valheim" } })).status).toBe(409);

    const updated = await call("PUT", "/servers/demo-valheim", { spec: { templateRef: { name: "valheim" }, version: "2" } });
    expect(((await updated.json()) as GameServer).spec.version).toBe("2");
    expect((await (await detail()).json() as GameServer).spec.version).toBe("2");

    expect((await call("DELETE", "/servers/demo-valheim")).status).toBe(204);
    expect(await serverNames(call)).not.toContain("demo-valheim");
    expect((await detail()).status).toBe(404);
    const replacement = await (await call("POST", "/servers", { metadata: { name: "demo-valheim" } })).json() as GameServer;
    expect(replacement.metadata.uid).toBeTruthy();
    expect(replacement.metadata.uid).not.toBe(server.metadata.uid);
    expect((await (await detail()).json() as GameServer).metadata.uid).toBe(replacement.metadata.uid);
    expect(await serverNames((await setup()).call)).not.toContain("demo-valheim");
  });

  it("names a server created without a name", async () => {
    const { call } = await setup();
    const created = (await (await call("POST", "/servers", {})).json()) as GameServer;
    expect(created.metadata.name).toMatch(/^server-\d+$/);
    expect(created.metadata.namespace).toBe("gameplane-games");
  });

  it("applies lifecycle actions to the server's phase and clones servers", async () => {
    const { call } = await setup();
    const [name] = await serverNames(call);
    expect((await call("POST", `/servers/${name}:stop`)).status).toBe(202);
    expect(await serverPhase(call, name ?? "")).toBe("Stopped");
    await call("POST", `/servers/${name}:start`);
    expect(await serverPhase(call, name ?? "")).toBe("Running");
    await call("POST", `/servers/${name}:stop`);
    await call("POST", `/servers/${name}:restart`);
    expect(await serverPhase(call, name ?? "")).toBe("Running");
    await call("POST", `/servers/${name}:stop`);
    await call("POST", `/servers/${name}:wake`);
    expect(await serverPhase(call, name ?? "")).toBe("Running");

    const copy = (await (await call("POST", `/servers/${name}:clone`, { newName: "demo-copy" })).json()) as GameServer;
    expect(copy.metadata.name).toBe("demo-copy");
    expect(await serverNames(call)).toContain("demo-copy");
    const source = (await (await call("GET", `/servers/${name}`)).json()) as GameServer;
    expect(copy.metadata.uid).toBeTruthy();
    expect(copy.metadata.uid).not.toBe(source.metadata.uid);
    expect(copy.metadata.annotations?.["gameplane.local/owner-id"]).toBe("1");
    const unnamed = (await (await call("POST", `/servers/${name}:clone`, {})).json()) as GameServer;
    expect(unnamed.metadata.name).toBe(`${name}-copy`);
  });

  it("isolates capture opt-ins and annotations from new server identities", async () => {
    const { call } = await setup();
    const spec = { templateRef: { name: "valheim" }, capture: { enabled: true, nodeDiagnostic: true } };
    expect((await call("POST", "/servers", { metadata: {name: "capture-on"}, spec })).status).toBe(400);
    const source = "mc-survival";
    const copy = await (await call("POST", `/servers/${source}:clone`, { newName: "clean-copy" })).json() as GameServer;
    expect(copy.metadata.annotations).toEqual({"gameplane.local/owner-id":"1", "gameplane.local/owner":"admin"});
    expect(copy.spec.capture).toBeUndefined();
    expect(copy.status?.capture).toBeUndefined();
    expect((await (await call("GET", `/servers/${source}`)).json() as GameServer).spec.capture?.enabled).toBe(true);
  });

  it("signs out and back in", async () => {
    const { call } = await setup();
    const other = await setup();
    expect((await call("GET", "/users/me")).status).toBe(200);
    expect((await call("POST", "/auth/logout")).status).toBe(204);
    expect((await call("GET", "/users/me")).status).toBe(401);
    expect((await other.call("GET", "/users/me")).status).toBe(200);
    expect((await call("POST", "/auth/login", { username: "", password: "" })).status).toBe(401);
    expect((await call("POST", "/auth/login", { username: "anyone", password: "" })).status).toBe(401);
    expect((await call("POST", "/auth/login", { username: "", password: "anything" })).status).toBe(401);
    expect((await call("GET", "/users/me")).status).toBe(401);
    const login = await call("POST", "/auth/login", { username: "anyone", password: "anything" });
    expect(login.status).toBe(200);
    expect((await call("GET", "/users/me")).status).toBe(200);
  });

  it("keeps created, edited and deleted schedules", async () => {
    const { call } = await setup();
    const created = (await (await call("POST", "/schedules", {
      metadata: { generateName: "mc-survival-sched-" },
      spec: { serverRef: { name: "mc-survival" }, schedule: "0 4 * * *" },
    })).json()) as BackupSchedule;
    expect(created.metadata.name).toMatch(/^mc-survival-sched-/);
    const edited = await call("PUT", `/schedules/${created.metadata.name}`, { spec: { serverRef: { name: "mc-survival" }, schedule: "0 5 * * *" } });
    expect(((await edited.json()) as BackupSchedule).spec.schedule).toBe("0 5 * * *");
    expect((await call("DELETE", `/schedules/${created.metadata.name}`)).status).toBe(204);
    const list = (await (await call("GET", "/schedules")).json()) as { items: BackupSchedule[] };
    expect(list.items.map((s) => s.metadata.name)).not.toContain(created.metadata.name);
  });

  it("keeps created and deleted restores", async () => {
    const { call } = await setup();
    const created = (await (await call("POST", "/restores", {
      metadata: { generateName: "restore-" },
      spec: { backupRef: { name: "mc-survival-nightly-0713" }, serverRef: { name: "mc-survival" } },
    })).json()) as Restore;
    const names = async () => ((await (await call("GET", "/restores")).json()) as { items: Restore[] }).items.map((r) => r.metadata.name);
    expect(await names()).toContain(created.metadata.name);
    expect((await call("DELETE", `/restores/${created.metadata.name}`)).status).toBe(204);
    expect(await names()).not.toContain(created.metadata.name);
  });

  it("keeps created, edited and deleted users", async () => {
    const { call } = await setup();
    expect((await call("POST", "/users", { username: "undecided" })).status).toBe(400);
    const created = (await (await call("POST", "/users", { username: "demo-user", role: "viewer" })).json()) as User;
    const edited = (await (await call("PATCH", `/users/${created.id}`, { displayName: "Demo", email: "demo@example.com", role: "operator" })).json()) as User;
    expect(edited).toMatchObject({ displayName: "Demo", email: "demo@example.com", role: "operator" });
    const usernames = async () => ((await (await call("GET", "/users")).json()) as User[]).map((u) => u.username);
    expect(await usernames()).toContain("demo-user");
    expect((await call("DELETE", `/users/${created.id}`)).status).toBe(204);
    expect(await usernames()).not.toContain("demo-user");
  });

  it("leaves writes to unknown items to the sample handlers without changing the lists", async () => {
    const { call } = await setup();
    const schedules = await (await call("GET", "/schedules")).text();
    const users = await (await call("GET", "/users")).text();
    expect((await call("PUT", "/schedules/missing", { spec: {} })).ok).toBe(true);
    expect((await call("DELETE", "/users/9999")).status).toBe(204);
    expect(await (await call("GET", "/schedules")).text()).toBe(schedules);
    expect(await (await call("GET", "/users")).text()).toBe(users);
  });

  it("refuses requests outside the demo instead of sending them", async () => {
    const { call } = await setup();
    expect((await call("GET", "/not-an-api-route")).status).toBe(501);
    expect(isPassthroughResponse(await call("GET", "/demo/assets/app.js"))).toBe(true);
    const external = async (url: string) => (await getResponse(await httpHandlers(), new Request(url)))?.status;
    expect(await external("https://example.com/tracker.js")).toBe(501);
    // Same path as the demo's files, other origin: still refused.
    expect(await external("https://example.com/demo/assets/app.js")).toBe(501);
  });

  it("loads pages under the base and keeps navigations elsewhere inside the demo", async () => {
    const { call, navigate } = await setup();
    const page = await navigate("/demo/servers");
    expect(page && isPassthroughResponse(page)).toBe(true);
    const away = await navigate("/auth/oidc/start");
    expect(away?.status).toBe(501);
    expect(await away?.text()).toContain('href="/demo/"');
    // A navigation to an API path gets the page, not the API's JSON.
    expect((await navigate("/servers"))?.status).toBe(501);
    expect((await call("GET", "/servers")).status).toBe(200);
    expect((await navigate("https://example.com/demo/"))?.status).toBe(501);
  });

  it("keeps the WebSocket mocks for the console and logs", async () => {
    expect((await build()).some((h) => !(h instanceof RequestHandler))).toBe(true);
  });

  it("reuses the four WebSocket links with fresh handlers for each dataset", async () => {
    const sockets = async () => (await build()).filter((h) => !(h instanceof RequestHandler));
    const first = await sockets();
    expect(first).toHaveLength(4);
    const link = vi.spyOn(ws, "link");
    try {
      const second = await sockets();
      expect(second).toHaveLength(4);
      expect(new Set([...first, ...second]).size).toBe(8);
      expect(link).not.toHaveBeenCalled();
    } finally {
      link.mockRestore();
    }
  });
});
