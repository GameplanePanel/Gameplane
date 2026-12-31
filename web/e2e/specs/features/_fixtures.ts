import { expect, type APIRequestContext, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  apiSend, loginIfNeeded, seededServer, seedHeaders, writeWithBudget, type Seeded, type SeededServer,
} from "../live/_seed";
import { tarGz } from "./_bundle";

export const notLive = process.env.GAMEPLANE_E2E_TARGET !== "live";
export const NS = "gameplane-games";

export function stamp(): string {
  return Date.now().toString(36);
}

export async function signIn(page: Page): Promise<void> {
  await page.goto("/");
  await page.waitForLoadState("domcontentloaded");
  await loginIfNeeded(page);
}

export async function mustSend(
  request: APIRequestContext,
  method: "POST" | "PUT",
  path: string,
  data: unknown,
) {
  const res = await apiSend(request, method, path, data);
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text().catch(() => "")}`).toBeTruthy();
  return res;
}

function templateObject(name: string, spec: Record<string, unknown>) {
  return {
    apiVersion: "gameplane.local/v1alpha1",
    kind: "GameTemplate",
    metadata: { name },
    spec: {
      displayName: `E2E features ${name}`,
      game: "busybox",
      version: "1",
      image: "busybox:1.36",
      command: ["sh", "-c", "echo gameplane-ready && sleep 100000"],
      ports: [{ name: "noop", containerPort: 12345, advertise: true, protocol: "TCP" }],
      consoleMode: "pty",
      ...spec,
    },
  };
}

export async function uploadModule(request: APIRequestContext, source: string, body: Buffer): Promise<void> {
  const res = await writeWithBudget(async () => request.post(`/modules/sources/${source}/upload`, {
    headers: { ...(await seedHeaders(request)), "Content-Type": "application/gzip" },
    data: body,
  }));
  expect(res.status(), await res.text().catch(() => "")).toBe(201);
}

// Quick actions run only from a template that a module installed, so this
// uploads one, installs it and waits for its GameTemplate.
export async function makeModuleTemplate(
  request: APIRequestContext,
  name: string,
  spec: Record<string, unknown>,
): Promise<Seeded> {
  const source = `${name}-src`;
  await mustSend(request, "POST", "/modules/sources", { name: source, type: "upload" });
  // JSON is YAML.
  await uploadModule(request, source, tarGz({
    [`${name}/module.yaml`]: JSON.stringify({
      apiVersion: "gameplane.local/module/v1", name, displayName: name, version: "1.0.0", game: "busybox",
    }),
    [`${name}/template.yaml`]: JSON.stringify(templateObject(name, { version: "1.0.0", ...spec })),
  }));
  await expect
    .poll(async () => (await apiSend(request, "POST", "/modules", { source, module: name, name })).status(),
      { timeout: 90_000, intervals: [3_000] })
    .toBe(201);
  await expect
    .poll(async () => {
      const res = await request.get("/modules", { headers: { Accept: "application/json" } });
      const { items } = (await res.json()) as { items: { metadata: { name: string }; status?: { phase?: string } }[] };
      return items.find((m) => m.metadata.name === name)?.status?.phase;
    }, { timeout: 120_000, intervals: [2_000] })
    .toBe("Ready");
  return {
    name,
    cleanup: async (req) => {
      await apiSend(req, "DELETE", `/modules/${name}`).catch(() => undefined);
      await apiSend(req, "DELETE", `/modules/sources/${source}/upload/${name}`).catch(() => undefined);
      await apiSend(req, "DELETE", `/modules/sources/${source}`).catch(() => undefined);
    },
  };
}

// seedTemplate in live/_seed.ts has no configSchema or action params.
export async function makeTemplate(
  request: APIRequestContext,
  name: string,
  spec: Record<string, unknown> = {},
): Promise<Seeded> {
  await mustSend(request, "POST", "/templates", templateObject(name, spec));
  return {
    name,
    cleanup: async (req) => {
      await apiSend(req, "DELETE", `/templates/${name}`).catch(() => undefined);
    },
  };
}

export async function makeServer(
  request: APIRequestContext,
  name: string,
  template: string,
  spec: Record<string, unknown> = {},
): Promise<SeededServer> {
  const res = await apiSend(request, "POST", "/servers", {
    apiVersion: "gameplane.local/v1alpha1",
    kind: "GameServer",
    metadata: { name },
    spec: { templateRef: { name: template }, ...spec },
  });
  return seededServer(name, res);
}

export interface ServerDoc {
  spec: { config?: Record<string, string>; suspend?: boolean };
  status?: { phase?: string; idle?: { asleep?: boolean } };
}

export async function getServer(request: APIRequestContext, name: string): Promise<ServerDoc> {
  const res = await request.get(`/servers/${name}`, { headers: { Accept: "application/json" } });
  expect(res.ok(), `get server ${name}: ${res.status()}`).toBeTruthy();
  return (await res.json()) as ServerDoc;
}

export async function waitForPhase(request: APIRequestContext, name: string, phase: string): Promise<void> {
  await expect
    .poll(async () => (await getServer(request, name)).status?.phase, { timeout: 180_000, intervals: [2_000] })
    .toBe(phase);
}

// The idle timer's shortest useful wait is far longer than a test, so this
// writes the marker the operator writes itself, as the Go suite does.
export function putToSleep(name: string): void {
  const context =
    process.env.GAMEPLANE_E2E_CONTEXT ?? `kind-${process.env.GAMEPLANE_E2E_CLUSTER ?? "gameplane-e2e"}`;
  execFileSync("kubectl", [
    "--context", context, "-n", NS, "annotate", "gameserver", name, "--overwrite",
    `gameplane.local/idle-asleep-since=${new Date().toISOString()}`,
  ]);
}

export async function openServer(page: Page, name: string, tab?: string): Promise<void> {
  await page.goto(`/servers/${name}?ns=${NS}`);
  await expect(page.getByRole("heading", { level: 1, name })).toBeVisible({ timeout: 30_000 });
  if (tab) await page.getByRole("tablist", { name: "Server detail tabs" }).getByRole("tab", { name: tab }).click();
}
