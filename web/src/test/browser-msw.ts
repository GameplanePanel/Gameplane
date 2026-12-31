// Browser-side MSW setup, only loaded when VITE_E2E_MOCK is true.
// main.tsx dynamically imports this module so it never appears in a
// production build (Vite tree-shakes the dead branch).
//
// Reuses the same `handlers` array as the vitest suite — the contract
// the dashboard expects from the API is declared once and exercised
// from both unit tests and Playwright mock-mode runs.
//
// When localStorage.getItem("gameplane-e2e-dataset") === "screenshots",
// uses an enriched handler set with diverse test data for demo/screenshot runs.
// When it is "sso-only", overrides /auth/providers to report no local-login
// provider, so Login.tsx renders its SSO-only branch.

import { http, HttpResponse, passthrough } from "msw";
import { setupWorker } from "msw/browser";
import { handlers, buildScreenshotHandlers, buildSsoOnlyHandlers } from "./handlers";
import { sampleClusterChoices } from "./clusterChoiceHandlers";
import { makeBackup, makeConfig, makeFileEntry, makeServer, makeTemplate, makeUser } from "./factories";
import type { TelemetryInfo, TelemetryPreview } from "@/lib/api";

let noticePending = true;
let telemetryInstallId = "3f2b8c1e-5d4a-4e7b-9c21-8a6f0d3e9b12";

function getHandlerSet(): Parameters<typeof setupWorker>[0][] {
  // Wrap in try/catch in case localStorage is unavailable (e.g., sandboxed iframe)
  try {
    if (typeof window !== "undefined") {
      const dataset = window.localStorage.getItem("gameplane-e2e-dataset");
      if (dataset === "screenshots") {
        return [...sampleClusterChoices, ...buildScreenshotHandlers()];
      }
      if (dataset === "scoped-actions") {
        return buildScreenshotHandlers(undefined, { scopedActions: true });
      }
      if (dataset === "scoped-console") {
        return buildScreenshotHandlers(undefined, { scopedConsole: true });
      }
      if (dataset === "sso-only") {
        return buildSsoOnlyHandlers();
      }
      if (dataset === "credential-review") {
        const createdAt = "2026-02-12T00:00:00Z";
        let passwordSet = true;
        let revokedAt: string | null = null;
        return [
          http.get("/users/2/sftp", () => HttpResponse.json({
            userId: 2, username: "operator-bob", editable: true, keys: [],
            password: passwordSet ? { length: 24, createdAt, lastUsedAt: null } : null,
          })),
          http.delete("/users/2/sftp/password", () => {
            passwordSet = false;
            return new HttpResponse(null, { status: 204 });
          }),
          http.get("/users/2/mcp-tokens", () => HttpResponse.json({
            editable: true,
            items: [{
              id: 11, name: "desk", prefix: "gpmcp_test", createdAt,
              expiresAt: "2099-01-15T00:00:00Z", lastUsedAt: null, revokedAt,
            }],
          })),
          http.delete("/users/2/mcp-tokens/11", () => {
            revokedAt = new Date().toISOString();
            return new HttpResponse(null, { status: 204 });
          }),
          ...handlers,
        ];
      }
    if (dataset === "personal-sftp") {
      const {username} = makeUser();
      let password: {length:number; createdAt:string; lastUsedAt:null} | null = null;
      return [
        http.get("/users/me/sftp", () => HttpResponse.json({
          username, loginName:username, customLoginName:false, keys:[], password,
          endpoint:{address:"sftp.example.invalid", port:2222, hostKeyFingerprint:"SHA256:"+"A".repeat(43)},
        })),
        http.post("/users/me/sftp/password", async ({request}) => {
          const {length} = await request.json() as {length:number};
          if (!Number.isInteger(length) || length < 20 || length > 40) return new HttpResponse(null, {status:400});
          password = {length, createdAt:new Date().toISOString(), lastUsedAt:null};
          return HttpResponse.json({...password, password:"example-only".padEnd(length, "x")});
        }),
        ...handlers,
      ];
    }
      if (dataset === "moderation") {
        const target = {cluster:"local", namespace:"gameplane-games", name:"alpha", uid:"alpha-id"};
        return [
          http.get("/servers/alpha", () => HttpResponse.json(makeServer({metadata:{uid:target.uid}}))),
          http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate())),
          http.get("/servers/alpha/access", () => HttpResponse.json({
            target, availableActions:["players.roster","players.kick"],
            canWrite:false, canControl:false, canConsole:false, canDelete:false, isOwner:false, isCollaborator:false,
          })),
          http.get("/servers/alpha/players", ({request}) => {
            const capabilities = {kick:true};
            return HttpResponse.json(new URL(request.url).searchParams.get("projection") === "capabilities"
              ? {capabilities}
              : {capabilities, players:["Alice"], entries:[{ displayName:"Alice", targets:{"players.kick":"kick-alice"} }]});
          }),
          ...handlers,
        ];
      }
      if (dataset === "restore") {
        const accessTarget = { name:"alpha", uid:"server-uid" };
        const backup = makeBackup({accessTarget,metadata: {name: "alpha-2026-05-07", namespace: "gameplane-games", uid: "backup-uid"}});
        const failed = makeBackup({canRestore:false,accessTarget,metadata: {name: "alpha-2026-05-06", namespace: "gameplane-games", uid: "failed-uid"}, status: {phase: "Failed"}});
        return [
          http.get("/servers", () => HttpResponse.json({items: [makeServer({metadata: {name: "alpha", uid: "server-uid"}})]})),
          http.get("/backups", () => HttpResponse.json({items: [backup, failed]})),
          http.post("/servers/alpha/access/preview", async ({request}) => {
            const query = await request.json() as {expectedUid: string; requests: {action: string; resource?: {uid: string}}[]};
            return HttpResponse.json(query.requests.map(r => ({status: query.expectedUid === "server-uid" && r.action === "restores.applyExisting" && r.resource?.uid === "backup-uid" ? "permitted" : "denied"})));
          }),
          ...handlers,
        ];
      }
      if (dataset === "typescript-file") {
        const content = 'const port: number = "25565";';
        const file = makeFileEntry({ name: "server.ts", path: "/data/server.ts", size: content.length });
        return [
          http.get("/servers/:name/files/list", () => HttpResponse.json([file])),
          http.get("/servers/:name/files/read", () => new HttpResponse(content)),
          ...handlers,
        ];
      }
      if (dataset === "telemetry-notice") {
        return [
          http.get("/admin/telemetry/notice", () =>
            HttpResponse.json(
              noticePending
                ? { pending: true, destination: { kind: "default", host: "telemetry.example.org" } }
                : { pending: false },
            ),
          ),
          http.post("/admin/telemetry/notice", () => {
            noticePending = false;
            return new HttpResponse(null, { status: 204 });
          }),
          ...handlers,
        ];
      }
      if (dataset === "telemetry-notice-bundled") {
        return [
          http.get("/admin/telemetry/notice", () =>
            HttpResponse.json(
              noticePending
                ? { pending: true, destination: { kind: "bundled", host: "gameplane-telemetry-receiver.gameplane.svc" } }
                : { pending: false },
            ),
          ),
          http.post("/admin/telemetry/notice", () => {
            noticePending = false;
            return new HttpResponse(null, { status: 204 });
          }),
          ...handlers,
        ];
      }
      if (dataset === "telemetry-on") {
        const preview: TelemetryPreview = {
          version: "v0.3.0",
          servers: 3,
          templates: 8,
          ext: {
            schema: 2,
            installId: telemetryInstallId,
            env: {
              k8s: ["v1.28.0"],
              distro: ["ubuntu"],
              arch: ["amd64"],
              nodes: "1",
              deployment: "cluster",
            },
            games: {
              official: { minecraft: 2, terraria: 1 },
              custom: 0,
            },
            features: {
              wakeOnConnect: true,
              tunnels: ["frp"],
              capture: true,
              backups: true,
              sso: false,
              auditForwarding: true,
              clusters: "1",
              db: "sqlite",
              language: "en",
            },
            key: "telemetry-key-preview",
            sentAt: "2026-10-07T09:14:00Z",
          },
        };

        const telemetryInfo: TelemetryInfo = {
          destination: { kind: "default", host: "telemetry.gameplane.net" },
          operatorDisabled: false,
          consent: { basic: true, extended: true, source: "admin" },
          installId: telemetryInstallId,
          preview,
          status: {
            lastAttemptAt: "2026-10-07T09:14:00Z",
            lastSuccessAt: "2026-10-07T09:14:00Z",
            lastOutcome: "ok",
            lastIdRotationAt: null,
          },
        };

        return [
          http.get("/admin/config", () =>
            HttpResponse.json(makeConfig({ telemetry: { sendMetrics: true, extended: true } }))
          ),
          http.get("/admin/telemetry", () => HttpResponse.json(telemetryInfo)),
          http.post("/admin/telemetry/install-id", () => {
            telemetryInstallId = "9c1d7a42-2e6b-4f3a-b8d5-1e0f7c6a4b39";
            telemetryInfo.installId = telemetryInstallId;
            if (telemetryInfo.preview?.ext) {
              telemetryInfo.preview.ext.installId = telemetryInstallId;
            }
            return HttpResponse.json({ installId: telemetryInstallId });
          }),
          ...handlers,
        ];
      }
    }
  } catch {
    // localStorage unavailable; fall through to default
  }
  return handlers;
}

// msw 3 also intercepts page navigations, so a reload or page.goto("/cluster")
// would get the GET /cluster API mock instead of the SPA. Let every document
// navigation reach Vite; only fetches from the app are mocked.
const navigationPassthrough = http.all("*", ({ request }) =>
  request.mode === "navigate" ? passthrough() : undefined,
);

const worker = setupWorker(navigationPassthrough, ...getHandlerSet());

export async function startMSW(): Promise<void> {
  await worker.start({
    // Don't error on requests we haven't mocked — pass them through to
    // the real network. Lets us mix mocked auth/list endpoints with a
    // real fetch for things we don't care to mock.
    onUnhandledFrame: "bypass",
    serviceWorker: { url: "/mockServiceWorker.js" },
  });
}
