// Default MSW handlers — the baseline API surface a route test can rely
// on to render its happy-path UI without each test having to declare
// every endpoint. Tests override individual routes via `server.use(...)`.

import { http, HttpResponse, ws, type PathParams } from "msw";
import { sampleAddons } from "./addonFactories";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import { fleetHandlers } from "./fleetHandlers";
import { screenshotShares } from "./screenshotShares";
import {
  makeAudit,
  makeBackup,
  makeBannedPlayer,
  makeCatalog,
  makeClusterInfo,
  makeClusterStats,
  makeClusterView,
  makeConfig,
  makeDestination,
  makeFileEntry,
  makeModule,
  makeModuleSource,
  makePlayers,
  makeRestore,
  makeSchedule,
  makeServer,
  makeTemplate,
  makeUser,
} from "./factories";
import {
  getScreenshotData,
  screenshotConsoleOutput,
  screenshotJvmTemplate,
  screenshotSystemLogLines,
  screenshotConfigWithOidc,
  screenshotConfigOidcDesign,
  screenshotDesignCatalog,
  screenshotDesignSources,
  screenshotConfigOidcEmptyMappings,
  screenshotConfigEmptyStorageClass,
  screenshotConfigCurseforgeOnly,
  screenshotEmptyMods,
  screenshotModrinthProjects,
} from "./screenshotData";

async function mockProvision({ request }: { request: Request }) {
  const query = new URL(request.url).searchParams;
  const cluster = query.get("cluster") || "local";
  const namespace = query.get("namespace") || "gameplane-games";
  const body = await request.json() as { metadata?: { name?: string }; newName?: string };
  const clone = new URL(request.url).pathname.endsWith(":clone");
  const name = clone ? body.newName : body.metadata?.name;
  if (!name) return new HttpResponse(null, { status: 400 });
  const uid = [cluster, namespace, name].join("/");
  return HttpResponse.json(makeServer({ metadata: { name, namespace, uid } }), { status: clone ? 200 : 201 });
}

function mockCaptureToggle({request}: {request:Request}) {
  const name = new URL(request.url).pathname.split("/").at(-1)!.split(":")[0];
  return HttpResponse.json({name, status:{capture:{ready:false, activeCapture:null, lastCaptureTime:null, sidecarRestarts:0}}});
}

async function mockCreateAccount({request}: {request: Request}) {
  const body = await request.json() as {username: string; password?: string; email?: string; role: string};
  const user = makeUser({id: 99, username: body.username, role: body.role, provider: body.password ? "local" : "pending"});
  const account = body.email ? {userId: 99, status: "emailed"} : {
    userId: 99, status: "manual", setupUrl: "https://panel.example.test/login#invite=mock-token",
  };
  return HttpResponse.json(body.password ? user : {...user, account});
}

export const INVALID_BPF_FILTER_FIXTURE = "tcp prot 8080 foo";

// msw 3 matches paths without path-to-regexp, so `:name([^:/]+)` is no longer
// supported. A `/servers/:name` resolver that returns nothing falls through to
// the next handler, which keeps `name:verb` URLs for the regex handlers.
const isColonAction = (params: PathParams) => String(params.name).includes(":");

const assignedServersOnly = {
  name: "@assigned-servers-only", description: "Assigned servers only", builtin: true,
  permissions: [], transferable: true, editable: false, deletable: false,
};

function securitySettingsHandlers() {
  const states = new Map<string,{allowRootOverrides:boolean; revision:number}>();
  const path = "/security-settings";
  const header = "X-Gameplane-Policy-Version";
  const read = (request:Request) => {
    const cluster = new URL(request.url).searchParams.get("cluster") ?? "local";
    const {allowRootOverrides,revision} = states.get(cluster) ?? {allowRootOverrides:false,revision:1};
    return {cluster, policyVersion:cluster+"-"+revision, allowRootOverrides, present:true,
      canEnable:true,canDisable:true};
  };
  return [
    http.get(path,({request}) => {
      const view = read(request);
      if (request.headers.has(header) && request.headers.get(header)!==view.policyVersion) {
        return new HttpResponse(null,{status:412});
      }
      return HttpResponse.json({...view,
        restartImpact:view.allowRootOverrides ? {visibleServers:0,partial:false} : undefined});
    }),
    http.put(path,async ({request}) => {
      const {allowRootOverrides} = await request.json() as {allowRootOverrides?:boolean};
      const {cluster,policyVersion} = read(request);
      if (request.headers.get(header)!==policyVersion) return new HttpResponse(null,{status:412});
      if (typeof allowRootOverrides !== "boolean") return new HttpResponse(null,{status:400});
      states.set(cluster,{allowRootOverrides,revision:(states.get(cluster)?.revision ?? 1)+1});
      return HttpResponse.json(read(request));
    }),
  ];
}

// The default site has neither telemetry stream enabled.
const readTelemetry = http.get("/admin/telemetry", () => HttpResponse.json({
  destination: { kind: "default", host: "telemetry.example.org" },
  operatorDisabled: false,
  consent: { basic: false, extended: false, source: "default" },
  installId: null,
  preview: null,
  status: { lastAttemptAt: null, lastSuccessAt: null, lastOutcome: "never", lastIdRotationAt: null },
}));

export const handlers = [
  http.get("/servers/:name/logs/pod/history", () => HttpResponse.json({ text: "", source: "game" })),
  http.get("/servers/:name/logs/history", () => HttpResponse.json({ text: "" })),
  ...fleetHandlers,
  http.get("/admin/installation", () => HttpResponse.json({ standalone: false, localCluster: true })),
  // Auth
  http.get("/users/me", ({ cookies }) => {
    // e2e affordance: a 401 on /users/me must bounce the SPA to /login,
    // but the browser-mode service worker answers before Playwright's
    // page.route can inject a status. A cookie the test sets (and which
    // survives the navigation) lets it force the unauthorized path
    // deterministically. No-op for the unit suite (no cookie set).
    if (cookies.e2e_force_401 === "1") {
      return new HttpResponse("unauthorized\n", { status: 401 });
    }
    // e2e affordance: rbacEnforcement.spec.ts needs /users/me to report a
    // specific role from the moment the SPA loads. MSW's Service Worker
    // answers this route itself, so a page.route() override can't inject
    // the role — a cookie the test sets (and which survives navigation)
    // selects one deterministically. No-op for the unit suite.
    if (
      cookies.e2e_me_role === "admin" ||
      cookies.e2e_me_role === "operator" ||
      cookies.e2e_me_role === "viewer"
    ) {
      return HttpResponse.json(makeUser({ role: cookies.e2e_me_role }));
    }
    return HttpResponse.json(makeUser());
  }),
  // Mock-mode Playwright login: accept any non-empty credentials and set
  // the CSRF cookie the SPA's mutation path reads on every later POST.
  // Real backend rate-limiting and argon2id verification are out of
  // scope for browser-side mock — those are exercised in api_auth_e2e.
  http.post("/auth/login", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      username?: string;
      password?: string;
    } | null;
    if (!body?.username || !body?.password || body.password.startsWith("wrong") || body.password === "invalid") {
      return new HttpResponse("invalid credentials\n", { status: 401 });
    }
    return HttpResponse.json(
      { user: makeUser({ username: body.username }), csrf: "mock-csrf-token" },
      {
        headers: {
          // Mirror the real cookie shape: csrf cookie is JS-readable so
          // the SPA can echo it back in X-Gameplane-CSRF.
          "Set-Cookie":
            "gameplane_csrf=mock-csrf-token; Path=/; SameSite=Lax",
        },
      },
    );
  }),
  http.post("/auth/logout", () => new HttpResponse(null, { status: 204 })),
  // Pre-auth login providers. Mock mode advertises both local + OIDC so
  // the full login UI is exercised; real installs gate OIDC on config.
  http.get("/auth/providers", () =>
    HttpResponse.json({
      providers: [
        { kind: "local", label: "Local account" },
        { kind: "oidc", label: "Keycloak" },
      ],
      autoRedirect: true,
    }),
  ),
  // Pre-auth instance default language (spec 019). The dashboard asks for it
  // on every page load; mock mode reports English.
  http.get("/auth/locale", () => HttpResponse.json({ defaultLanguage: "en" })),

  // Cluster
  // Server-sent events stream the layout opens. Browser mock mode has a
  // real EventSource, so without this it falls through to the dev proxy
  // and logs a 500; keep an open, idle stream instead. (jsdom has no
  // EventSource, so the vitest suite never reaches this handler.)
  http.get("/events", () => {
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode(": connected\n\n"));
        // Intentionally left open — an SSE connection stays alive.
      },
    });
    return new HttpResponse(stream, {
      headers: {
        "Content-Type": "text/event-stream",
        "Cache-Control": "no-cache",
        Connection: "keep-alive",
      },
    });
  }),

  http.get("/cluster", ({ cookies, request }) => {
    // e2e affordance: errorHandling.spec.ts needs /cluster to return 500
    // to verify the error UI. MSW's Service Worker answers this route
    // itself, so a page.route() override can't inject the status — a
    // cookie the test sets forces the failure deterministically.
    if (cookies.e2e_cluster_500 === "1") {
      return new HttpResponse("boom\n", { status: 500 });
    }
    if (cookies.e2e_multicluster === "1") {
      const remote = new URL(request.url).searchParams.get("cluster") === "remote-demo";
      return HttpResponse.json(makeClusterView({
        name: remote ? "remote-demo" : "local",
        ready: 1, total: 1,
        nodes: [{ name: remote ? "gp-demo-remote-control-plane" : "gp-demo-central-control-plane", status: "Ready" }],
      }));
    }
    return HttpResponse.json(makeClusterView());
  }),
  http.get("/cluster/info", () => HttpResponse.json(makeClusterInfo())),
  http.get("/cluster/stats", ({ cookies }) => {
    if (cookies.e2e_cluster_500 === "1") {
      return new HttpResponse("boom\n", { status: 500 });
    }
    return HttpResponse.json(makeClusterStats());
  }),
  http.get("/clusters", ({ cookies }) => HttpResponse.json({
    canRegister: !cookies.e2e_me_role || cookies.e2e_me_role === "admin",
    items: [
      { name: "local", displayName: "local", phase: "Healthy", canViewInventory: true, canViewHealth:true,
        ...(!cookies.e2e_me_role || cookies.e2e_me_role === "admin" ? {
          registrationUID:"local-uid", registrationActions:["cluster:joinNode","cluster:issueKubeconfig"], clusterOps:true,
        } : {registrationActions:[]}) },
      ...(cookies.e2e_multicluster === "1" ? [{ name: "remote-demo", displayName: "Remote demo", phase: "Healthy", canViewInventory: true }] : []),
    ],
  })),

  // Namespaces (F-263): default single-namespace install so existing
  // /servers-only mocks keep behaving exactly as before the fan-out.
  http.get("/storage-classes", () => HttpResponse.json({
    available: true, defaultName: "ssd", defaultSource: "cluster",
    items: [
      { name: "hdd", provisioner: "local.csi.openebs.io", clusterDefault: false },
      { name: "ssd", provisioner: "local.csi.openebs.io", clusterDefault: true },
    ],
  })),
  // Unreadable by default, so a form shows its text boxes; clusterChoiceHandlers.ts has samples.
  http.get("/address-pools", () => HttpResponse.json({ manager: "unknown", available: false, partial: false, items: [] })),
  http.get("/servers/:name/address-pools", () => HttpResponse.json({ manager: "unknown", available: false, partial: false, items: [] })),
  http.get("/servers/:name/secrets", () => HttpResponse.json({ available: false, partial: false, items: [] })),
  http.get("/admin/config/general/namespaces", () => HttpResponse.json({ available: false, partial: false, items: [] })),
  http.get("/namespaces", () => HttpResponse.json({ namespaces: ["gameplane-games"] })),

  // Servers
  http.get("/servers", () =>
    HttpResponse.json({
      items: [
        makeServer(),
        makeServer({ metadata: { name: "beta", namespace: "gameplane-games" } }),
      ],
    }),
  ),
  // isColonAction falls through on ':' so this never swallows a `name:verb`
  // colon-action URL (e.g. `alpha:capture`) meant for one of the regex handlers
  // below — a dead/misordered colon-action handler should 404 as unhandled, not
  // silently return a plausible-looking server here.
  http.get("/servers/:name", ({ params, request, cookies }) => {
    if (isColonAction(params)) return;
    const cluster = new URL(request.url).searchParams.get("cluster") || "local";
    const namespace = new URL(request.url).searchParams.get("namespace") || "gameplane-games";
    return HttpResponse.json(makeServer({ metadata: { name: String(params.name), namespace, uid: [cluster, namespace, params.name].join("/"),
      ...(cookies.e2e_multicluster === "1" ? { uid: `${cluster}-servers-uid` } : {}),
    } }));
  }),
  // Tests that exercise ownership and explicit assignments supply their own rows.
  http.get("/users/me/servers", ({ cookies }) => HttpResponse.json({ items: cookies.e2e_shared_server === "1"
    ? [makeServer({ metadata: { name: "team-a-shared", namespace: "team-a" } })]
    : [] })),
  http.get(/\/servers\/[^/]+:shares$/, () => HttpResponse.json([])),
  http.post("/servers", mockProvision),
  // See the GET /servers/:name comment above — same colon-exclusion reasoning.
  http.put("/servers/:name", ({ params }) => isColonAction(params) ? undefined :
    HttpResponse.json(makeServer({ metadata: { name: String(params.name) } })),
  ),
  http.delete("/servers/:name", ({ params }) => isColonAction(params) ? undefined : new HttpResponse(null, { status: 204 })),

  // Lifecycle: chi uses `:verb` literal-colon URL syntax, which standard
  // URL pattern matchers don't parse — fall back to regex per verb.
  http.post(/\/servers\/[^/]+:start(\?.*)?$/, () => new HttpResponse(null, { status: 202 })),
  http.post(/\/servers\/[^/]+:stop(\?.*)?$/, () => new HttpResponse(null, { status: 202 })),
  http.post(/\/servers\/[^/]+:restart(\?.*)?$/, () => new HttpResponse(null, { status: 202 })),
  http.post(/\/servers\/[^/]+:wake(\?.*)?$/, () => new HttpResponse(null, { status: 202 })),
  http.post(/\/servers\/[^/]+:clone(\?.*)?$/, mockProvision),
  http.post(/\/servers\/[^/]+:wipe-data$/, () => new HttpResponse(null, { status: 202 })),
  http.post(/\/servers\/[^/]+:transfer$/, () => new HttpResponse(null, { status: 204 })),
  http.put(/\/servers\/[^/]+:collaborators$/, () => new HttpResponse(null, { status: 410 })),

  // Tunnel credentials: GET returns configured status, PUT sets credentials, DELETE removes.
  http.get(/\/servers\/[^/]+:tunnel-credentials$/, () =>
    HttpResponse.json({ configured: false, canReplace: false, canRemove: false }),
  ),
  http.put(/\/servers\/[^/]+:tunnel-credentials$/, () => new HttpResponse(null, { status: 204 })),
  http.delete(/\/servers\/[^/]+:tunnel-credentials$/, () => new HttpResponse(null, { status: 204 })),

  // Capture: enable/disable, start/stop, list, get, delete, and file download
  http.post(/\/servers\/[^/]+:capture-enable(\?.*)?$/, mockCaptureToggle),
  http.post(/\/servers\/[^/]+:capture-disable(\?.*)?$/, mockCaptureToggle),
  http.get(/\/servers\/[^/]+:captures(\?.*)?$/, () =>
    HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
  ),
  http.get(/\/servers\/[^/]+:capture$/, () =>
    HttpResponse.json({
      captureId: "cap-12345",
      serverName: "server-name",
      phase: "Completed",
      startedAt: "2026-08-23T00:00:00Z",
      completedAt: "2026-08-23T01:00:00Z",
      createdAt: "2026-08-23T00:00:00Z",
      expiresAt: "2026-08-30T00:00:00Z",
      bytesWritten: 1024,
      packetsWritten: 100,
      filter: "tcp port 25565",
    }),
  ),
  http.post(/\/servers\/[^/]+:capture-start(\?.*)?$/, async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      filter?: string;
      maxDurationSeconds?: number;
      maxSizeBytes?: number;
      ttlSecondsAfterFinished?: number;
    } | null;

    // Validate BPF filter if provided
    if (body?.filter) {
      // Check for invalid syntax patterns
      if (body.filter === INVALID_BPF_FILTER_FIXTURE || body.filter.includes("{{{{")) {
        return new HttpResponse("Invalid BPF filter syntax: syntax error at position 12 (invalid token 'foo')\n", { status: 400 });
      }
    }

    return HttpResponse.json(
      {
        captureId: "cap-12345",
        serverName: "server-name",
        phase: "Pending",
        startedAt: null,
        completedAt: null,
        createdAt: "2026-08-23T00:00:00Z",
        expiresAt: "2026-08-30T00:00:00Z",
        bytesWritten: 0,
        packetsWritten: 0,
        filter: body?.filter || "tcp port 25565",
      },
      { status: 202 },
    );
  }),
  http.post(/\/servers\/[^/]+:capture-stop(\?.*)?$/, () =>
    HttpResponse.json({
      captureId: "cap-12345",
      serverName: "server-name",
      phase: "Completed",
      startedAt: "2026-08-23T00:00:00Z",
      completedAt: "2026-08-23T01:00:00Z",
      createdAt: "2026-08-23T00:00:00Z",
      expiresAt: "2026-08-30T00:00:00Z",
      bytesWritten: 1024,
      packetsWritten: 100,
      filter: "tcp port 25565",
    }),
  ),
  http.delete(/\/servers\/[^/]+:capture$/, () =>
    HttpResponse.json({ deleted: true, captureId: "cap-12345" }),
  ),
  http.get(/\/servers\/[^/]+:capture-file$/, () =>
    new HttpResponse(new Blob(["mock pcapng data"]), {
      headers: { "Content-Type": "application/octet-stream" },
    }),
  ),

  // Templates
  http.get("/templates", () =>
    HttpResponse.json({
      items: [
        makeTemplate(),
        makeTemplate({
          metadata: { name: "valheim-default" },
          spec: {
            displayName: "Valheim",
            game: "valheim",
            version: "0.218",
            image: "ghcr.io/gameplanepanel/gameplane/valheim:0.218",
          },
        }),
      ],
    }),
  ),
  http.get("/templates/:name", ({ params, cookies }) => {
    const name = String(params.name);
    // e2e affordance: serverDetail.spec.ts's mods-install-carries-namespace
    // case needs a template whose capabilities.mods.install is set, so the
    // Mods tab's URL-install form renders. `path` must also be set —
    // serverHasMods()/resolveModVolume() (src/lib/capabilities.ts) only
    // show the Mods tab when the template declares a mod directory (or
    // idList); `install` alone isn't enough. No-op for every other test.
    if (cookies.e2e_mods_install === "1") {
      return HttpResponse.json(
        makeTemplate({
          metadata: { name },
          spec: { capabilities: { mods: { path: "/data/mods", install: { allowedHosts: ["example.com"] } } } },
        }),
      );
    }
    return HttpResponse.json(makeTemplate({ metadata: { name } }));
  }),

  // Backups
  http.get("/backups", ({request}) => {
    const params = new URL(request.url).searchParams;
    const namespace = params.get("namespace") || "gameplane-games";
    const accessTarget = {name:"alpha",uid:[params.get("cluster") || "local",namespace,"alpha"].join("/")};
    return HttpResponse.json({
      items: [
        makeBackup({accessTarget,metadata:{name:"alpha-2026-05-07",namespace}}),
        makeBackup({
          accessTarget,
          canRestore:false,
          metadata: { name: "alpha-2026-05-06", namespace },
          status: {
            phase: "Failed",
            startTime: "2026-05-06T03:00:00Z",
            completionTime: "2026-05-06T03:00:30Z",
          },
        }),
      ],
    });
  }),
  http.get("/backups/:name", ({ params, request }) => {
    const query = new URL(request.url).searchParams;
    const namespace = query.get("namespace") || "gameplane-games";
    const accessTarget = {name:"alpha",uid:[query.get("cluster") || "local",namespace,"alpha"].join("/")};
    return HttpResponse.json(makeBackup({ accessTarget, metadata: { name: String(params.name),namespace } }));
  }),
  http.post("/backups", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      metadata?: { name?: string; generateName?: string };
      spec?: { serverRef?: { name?: string } };
    } | null;
    const name =
      body?.metadata?.name ??
      `${body?.spec?.serverRef?.name ?? "alpha"}-manual-${Date.now()}`;
    return HttpResponse.json(makeBackup({ metadata: { name, namespace: "gameplane-games" } }));
  }),
  http.delete("/backups/:name", () => new HttpResponse(null, { status: 204 })),

  http.get("/schedules", () => HttpResponse.json({ items: [makeSchedule()] })),
  http.get("/schedules/:name", ({ params }) =>
    HttpResponse.json(makeSchedule({ metadata: { name: String(params.name) } })),
  ),
  http.post("/schedules", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      metadata?: { name?: string; generateName?: string };
      spec?: { serverRef?: { name?: string }; schedule?: string };
    } | null;
    return HttpResponse.json(
      makeSchedule({
        metadata: {
          name: body?.metadata?.name ?? `${body?.spec?.serverRef?.name ?? "alpha"}-sched-1`,
          namespace: "gameplane-games",
        },
      }),
    );
  }),
  http.put("/schedules/:name", ({ params }) =>
    HttpResponse.json(makeSchedule({ metadata: { name: String(params.name) } })),
  ),
  http.delete("/schedules/:name", () => new HttpResponse(null, { status: 204 })),

  // Restores
  http.get("/restores", () => HttpResponse.json({ items: [] })),
  http.post("/restores", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      metadata?: { name?: string; generateName?: string };
      spec?: { backupRef?: { name?: string }; serverRef?: { name?: string } };
    } | null;
    return HttpResponse.json(
      makeRestore({
        metadata: {
          name: body?.metadata?.name ?? `restore-${Date.now()}`,
          namespace: "gameplane-games",
        },
        spec: {
          backupRef: { name: body?.spec?.backupRef?.name ?? "alpha-2026-05-07" },
          serverRef: { name: body?.spec?.serverRef?.name ?? "alpha" },
        },
      }),
    );
  }),


  // Backup destinations
  http.get("/backup-destinations", () =>
    HttpResponse.json({ items: [makeDestination()] }),
  ),
  http.post("/backup-destinations", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      name?: string;
      url?: string;
    } | null;
    return HttpResponse.json(
      makeDestination({ name: body?.name ?? "default", url: body?.url ?? "s3://x" }),
    );
  }),
  http.delete("/backup-destinations/:name", () => new HttpResponse(null, { status: 204 })),

  // Security settings (per-cluster root-override toggle)
  ...securitySettingsHandlers(),

  // Modules: legacy /modules handler is preserved (some existing tests
  // hit it); the dashboard's actual paths are /modules/catalog and
  // /modules/sources, served below.
  http.get("/modules", () => HttpResponse.json({ items: [makeModule()] })),
  http.get("/modules/catalog", () =>
    HttpResponse.json({
      items: [
        makeCatalog(),
        makeCatalog({
          name: "valheim-default",
          displayName: "Valheim",
          game: "valheim",
          installed: true,
          installedVersion: "0.218",
          moduleName: "valheim-default",
          phase: "Ready",
          versions: ["0.218", "0.217"],
          latestVersion: "0.218",
        }),
      ],
    }),
  ),
  http.get("/modules/sources", ({cookies}) =>
    HttpResponse.json({ items: [makeModuleSource()], canLinkCredential: !cookies.e2e_me_role || cookies.e2e_me_role === "admin" }),
  ),
  // Module builder archetypes catalog
  http.get("/modules/builder/archetypes", () =>
    HttpResponse.json({
      archetypes: [
        {
          id: "steamcmd",
          title: "SteamCMD Dedicated Server",
          description: "Dedicated game server installed and managed via SteamCMD (Valve UDP ports, save volume, non-root user)",
          defaultImage: "cm2network/steamcmd:root@sha256:4d830b0475b8719f96b9978ba57404434bb3da3f260388d75cfb373cf5889ea8",
          defaultPorts: [
            { name: "game", containerPort: 27015, protocol: "UDP", advertise: true },
            { name: "query", containerPort: 27016, protocol: "UDP", advertise: true },
          ],
          defaultStorage: {
            size: "20Gi",
            mountPath: "/serverdata",
          },
          defaultEnv: [
            { name: "STEAMAPPID", value: "0" },
            { name: "SERVER_NAME", value: "Game Server" },
          ],
          configSchema: [
            {
              name: "SERVER_PASSWORD",
              displayName: "Server Password",
              description: "Password required for players to join the server",
              type: "password",
              required: false,
            },
            {
              name: "MAX_PLAYERS",
              displayName: "Maximum Players",
              description: "Maximum allowed concurrent players",
              type: "int",
              default: "16",
              min: 1,
              max: 128,
            },
          ],
          capabilities: {
            lifecycle: {
              stop: ["quit"],
            },
          },
          defaultCategories: ["Survival", "Co-op"],
        },
        {
          id: "java",
          title: "Java Application Server",
          description: "JVM-based game server (Minecraft, etc.) with automatic memory heap calculation and RCON support",
          defaultImage: "eclipse-temurin:21-jre-jammy@sha256:0d5bba8111956f2f01fbf9c054238e55e09f58ea9fc3a3b5c6e838ebdcbb636d",
          defaultPorts: [
            { name: "game", containerPort: 25565, protocol: "TCP", advertise: true },
            { name: "rcon", containerPort: 25575, protocol: "TCP", advertise: false },
          ],
          defaultStorage: {
            size: "10Gi",
            mountPath: "/data",
          },
          defaultEnv: [
            { name: "EULA", value: "TRUE" },
            { name: "ENABLE_RCON", value: "true" },
            { name: "RCON_PORT", value: "25575" },
          ],
          configSchema: [
            {
              name: "MAX_MEMORY",
              displayName: "Maximum JVM Heap Memory",
              description: "Maximum memory allocated to JVM, dynamically calculated from container limit",
              type: "string",
              autoFromMemoryLimit: {
                percent: 75,
              },
            },
            {
              name: "RCON_PASSWORD",
              displayName: "RCON Password",
              description: "Remote console management password",
              type: "password",
              required: false,
            },
          ],
          capabilities: {
            lifecycle: {
              stop: ["stop"],
            },
          },
          defaultCategories: ["Sandbox", "Survival"],
        },
        {
          id: "generic",
          title: "Generic Container Server",
          description: "General-purpose containerized game server with configurable TCP/UDP ports and persistent storage",
          defaultImage: "alpine:3.20@sha256:b89d9c10e96b8da1b4874828d0a479b157d60b49364fae0db5122e1b5056f918",
          defaultPorts: [
            { name: "game", containerPort: 8080, protocol: "TCP", advertise: true },
          ],
          defaultStorage: {
            size: "5Gi",
            mountPath: "/data",
          },
          defaultEnv: [],
          configSchema: [],
          capabilities: {},
          defaultCategories: ["Co-op"],
        },
      ],
    }),
  ),
  http.get("/modules/:name", ({ params }) =>
    HttpResponse.json(makeModule({ metadata: { name: String(params.name) } })),
  ),
  http.post("/modules", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      module?: string;
      name?: string;
    } | null;
    return HttpResponse.json(
      makeModule({ metadata: { name: body?.name ?? body?.module ?? "minecraft-vanilla" } }),
    );
  }),
  http.patch("/modules/:name", ({ params }) =>
    HttpResponse.json(makeModule({ metadata: { name: String(params.name) } })),
  ),
  http.delete("/modules/:name", () => new HttpResponse(null, { status: 204 })),

  // Pod/StatefulSet/GameServer Kubernetes events (Overview events feed).
  http.get("/servers/:name/events", () => HttpResponse.json([])),
  http.get("/servers/:name/mods/registry/providers", () => HttpResponse.json([])),
  http.get("/servers/:name/mods", () => HttpResponse.json([])),
  http.get("/servers/:name/mods/updates", () => HttpResponse.json({ updates: [], checkedAt: new Date().toISOString() })),
  http.post("/servers/:name/mods/install", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as { url?: string; name?: string } | null;
    return HttpResponse.json({ name: body?.name ?? "mock-mod.jar", size: 1024 });
  }),

  // Players
  http.get("/servers/:name/players", () => HttpResponse.json(makePlayers())),
  http.get("/servers/:name/players/banned", () =>
    HttpResponse.json([makeBannedPlayer()]),
  ),
  http.post(/\/servers\/[^/]+\/players\/(kick|ban|unban)$/, () =>
    HttpResponse.json({ ok: true }),
  ),
  http.get("/servers/:name/players/whitelist", () =>
    HttpResponse.json(["alice", "carol"]),
  ),
  http.post(/\/servers\/[^/]+\/players\/whitelist\/(add|remove)$/, () =>
    HttpResponse.json({ ok: true }),
  ),

  // Files (agent proxy)
  http.get("/servers/:name/files/list", () =>
    HttpResponse.json([
      makeFileEntry({ name: "server.properties", path: "/data/server.properties", size: 412 }),
      makeFileEntry({ name: "world", path: "/data/world", size: 0, dir: true }),
    ]),
  ),
  http.get("/servers/:name/files/read", () => new HttpResponse("# mock file body\n", { status: 200 })),
  http.post("/servers/:name/files/write", () => new HttpResponse(null, { status: 204 })),
  http.post("/servers/:name/files/mkdir", () => new HttpResponse(null, { status: 204 })),
  http.delete("/servers/:name/files/delete", () => new HttpResponse(null, { status: 204 })),

  // Users (canonical path per endpoints.ts; /admin/users below is legacy).
  http.get("/users/invitations/options", () => HttpResponse.json({setupLinks: true, emailInvites: true})),
  http.get("/users", () =>
    HttpResponse.json([
      makeUser({editable: true}),
      makeUser({ id: 2, editable: true, username: "operator-bob", role: "operator" }),
      makeUser({ id: 3, editable: true, username: "viewer-carol", role: "viewer" }),
    ]),
  ),
  http.post("/users", mockCreateAccount),
  http.patch("/users/:id", ({ params }) =>
    HttpResponse.json(makeUser({ id: Number(params.id) })),
  ),
  http.delete("/users/:id", () => new HttpResponse(null, { status: 204 })),
  http.post("/users/:id/reset-password", () => new HttpResponse(null, { status: 204 })),

  // Roles + permission catalog (custom RBAC).
  http.get("/roles", () =>
    HttpResponse.json([
      assignedServersOnly,
      {
        name: "admin", transferable: true, editable: false, deletable: false,
        description: "Full access to all resources, including users, roles, and global config.",
        builtin: true,
        permissions: ["*"],
      },
      {
        name: "operator", transferable: true, editable: true, deletable: false,
        description: "Manage game servers, backups, templates, and schedules.",
        builtin: true,
        permissions: ["servers:read", "servers:write"],
      },
      {
        name: "viewer", transferable: true, editable: true, deletable: false,
        description: "Read-only access across the control panel.",
        builtin: true,
        permissions: ["servers:read"],
      },
    ]),
  ),
  http.get("/roles/permissions", () =>
    HttpResponse.json({
      grantableKeys: ["servers:read","servers:write","captures:manage","users:manage"],
      groups: [
        {
          resource: "servers",
          label: "Game servers",
          permissions: [
            { key: "servers:read", label: "View servers", namespaced: true },
            { key: "servers:write", label: "Manage servers", namespaced: true },
          ],
        },
        {
          resource: "captures",
          label: "Network captures",
          permissions: [
            { key: "captures:manage", label: "Enable, start, stop, download, and delete packet captures", namespaced: true },
          ],
        },
        {
          resource: "users",
          label: "Users",
          permissions: [{ key: "users:manage", label: "Manage users", namespaced: false }],
        },
      ],
    }),
  ),
  http.post("/roles", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      name?: string;
      description?: string;
      permissions?: string[];
    } | null;
    return HttpResponse.json(
      {
        name: body?.name ?? "new-role",
        description: body?.description ?? "",
        builtin: false,
        permissions: body?.permissions ?? [],
      },
      { status: 201 },
    );
  }),
  http.patch("/roles/:name", async ({ params, request }) => {
    const body = (await request.json().catch(() => null)) as {
      description?: string;
      permissions?: string[];
    } | null;
    return HttpResponse.json({
      name: String(params.name),
      description: body?.description ?? "",
      builtin: false,
      permissions: body?.permissions ?? [],
    });
  }),
  http.delete("/roles/:name", () => new HttpResponse(null, { status: 204 })),
  http.get("/users/:id/bindings", () => HttpResponse.json([])),
  http.post("/users/:id/bindings", async ({ request }) => {
    const body = (await request.json().catch(() => null)) as {
      roleName?: string;
      namespace?: string;
    } | null;
    return HttpResponse.json(
      { roleName: body?.roleName ?? "viewer", namespace: body?.namespace ?? "team-a" },
      { status: 201 },
    );
  }),
  http.delete("/users/:id/bindings/:role/:namespace", () => new HttpResponse(null, { status: 204 })),

  // Admin
  http.get("/admin/audit", ({ request }) => {
    const url = new URL(request.url);
    const limit = Number(url.searchParams.get("limit") ?? "50");
    const out: ReturnType<typeof makeAudit>[] = [];
    for (let i = 0; i < Math.min(limit, 5); i++) {
      out.push(
        makeAudit({
          id: i + 1,
          method: i % 2 === 0 ? "POST" : "GET",
          path: `/api/v1/servers/alpha`,
          status: i === 4 ? 403 : 200,
        }),
      );
    }
    return HttpResponse.json(out);
  }),
  // Audit chain integrity check — AuditLogPage renders the success/failure
  // banner from this. No dedicated test exercises the failure path against
  // this default handler (see AuditLog.test.tsx's own fetch mocks); this
  // exists so the endpoint isn't unhandled when a test lands on /admin/audit.
  http.get("/admin/audit/verify", () =>
    HttpResponse.json({ ok: true, checked: 5, message: "audit chain intact" }),
  ),
  http.get("/admin/config", () => HttpResponse.json(makeConfig())),
  http.put("/admin/config/:section", () => new HttpResponse(null, { status: 204 })),
  // First-login telemetry notice (spec 022): not pending by default, so
  // tests that render the app shell as an admin see no banner.
  http.get("/admin/telemetry/notice", () => HttpResponse.json({ pending: false })),
  http.get("/users/me/themes", () => HttpResponse.json([])),
  http.get("/admin/registries/curseforge/share", () => HttpResponse.json({share:false, managedKey:false, keySource:""})),
  http.post("/admin/telemetry/notice", () => new HttpResponse(null, { status: 204 })),
  readTelemetry,
  http.post("/admin/notifications/sinks/:name/test", () =>
    HttpResponse.json({ delivered: true }),
  ),

  // Legacy admin/users path retained in case any existing test still
  // points at it; canonical /users handler above takes precedence for
  // paths the dashboard actually fetches.
  http.get("/admin/users", () => HttpResponse.json({ items: [makeUser()] })),
];

/**
 * SSO-only dataset handlers — overrides just `/auth/providers` to report
 * no local-login provider, so Login.tsx renders its SSO-only branch (no
 * username/password form, just the provider button). MSW matches array
 * order, so this override must precede the default `/auth/providers`
 * handler. Served when localStorage.getItem("gameplane-e2e-dataset") ===
 * "sso-only". Two providers, so the page stays instead of redirecting.
 */
export function buildSsoOnlyHandlers() {
  return [
    http.get("/auth/providers", () =>
      HttpResponse.json({
        providers: [
          { kind: "oidc", label: "Keycloak" },
          { kind: "oidc", label: "Google" },
        ],
        autoRedirect: true,
      }),
    ),
    ...handlers,
  ];
}

/**
 * Screenshot dataset handlers — a richer, more diverse set of test data
 * for demo/screenshot purposes. Reuses the existing handler functions and
 * factories so shapes stay in sync. Served when
 * localStorage.getItem("gameplane-e2e-dataset") === "screenshots".
 */
const wsOrigin = typeof window !== "undefined" ? window.location.origin.replace(/^http/, "ws") : "ws://localhost:5173";

function createScreenshotLinks() {
  return {
    pty: ws.link(`${wsOrigin}/ws/servers/*/console-pty*`),
    console: ws.link(`${wsOrigin}/ws/servers/*/console*`),
    pod: ws.link(`${wsOrigin}/ws/servers/*/logs/pod*`),
    file: ws.link(`${wsOrigin}/ws/servers/*/logs*`),
  };
}

// Each MSW link installs a permanent broadcast listener. Reuse the four links,
// but create fresh connection handlers so each dataset keeps its own log lines.
let screenshotLinks: ReturnType<typeof createScreenshotLinks> | undefined;

export function buildScreenshotHandlers(data = getScreenshotData(), { scopedActions = false, scopedConsole = false } = {}) {
  screenshotLinks ??= createScreenshotLinks();
  const activeCapture = {
    controls: {stop:true, download:false, delete:false},
    uid: "uid-cap-running",
    captureId: "cap-running",
    serverName: "mc-survival",
    phase: "Running",
    startedAt: "2026-09-13T12:30:00Z",
    completedAt: null,
    createdAt: "2026-09-13T12:30:00Z",
    expiresAt: "2026-09-20T12:30:00Z",
    bytesWritten: 512,
    packetsWritten: 45,
    filter: "tcp port 25565",
  };
  const survival = data.servers.find(server => server.metadata.name === "mc-survival");
  const survivalUID = survival?.metadata.uid;
  const matchesSurvival = (request: Request, uid: string | null) => {
    const query = new URL(request.url).searchParams;
    return !!survivalUID && uid === survivalUID && query.get("namespace") === survival?.metadata.namespace &&
      (query.get("cluster") ?? "local") === "local";
  };
  const survivalRoles = [
    {id:"power-user", name:"Power User", grants:[{action:"server.view"}, {action:"power.restart"}]},
    {id:"shift-lead", name:"Shift lead", grants:[{action:"server.view"}, {action:"logs.download"}]},
  ];
  const survivalTarget = survivalUID ? {name:"mc-survival",uid:survivalUID} : undefined;
  const nightlyBackup = makeBackup({
    accessTarget:survivalTarget,
    metadata: { name: "mc-survival-nightly-0713", namespace: "gameplane-games" },
    spec: { serverRef: { name: "mc-survival" } },
    status: {
      phase: "Succeeded",
      startTime: "2026-07-13T00:12:04Z",
      completionTime: "2026-07-13T00:14:41Z",
      size: "1.4 GiB",
      bytesAdded: "14Ki",
      snapshotID: "a1b2c3d4e5f6",
    },
  });
  return [
    http.get("/servers/mc-survival/template", ({ cookies, request }) => {
      if (scopedConsole) {
        if (!matchesSurvival(request, request.headers.get("X-Gameplane-Server-UID"))) return new HttpResponse(null, { status: 409 });
        const template = data.templates.find(t => t.metadata.name === survival?.spec.templateRef?.name);
        if (!template) return new HttpResponse(null, { status: 404 });
        // Both shortcuts are declared. Only the live list passes its preview.
        return HttpResponse.json({
          ...template,
          spec: {
            ...template.spec,
            consoleMode: "rcon", rcon: { protocol: "source" },
            capabilities: { actions: [
              { id: "list-players", displayName: "List players", transport: "rcon", consoleShortcut: true },
              { id: "save-world", displayName: "Save world", transport: "rcon", consoleShortcut: true },
            ] },
          },
        });
      }
      if (cookies.e2e_server_variant === "jvm-adopting" || cookies.e2e_server_variant === "jvm-adopted") {
        return HttpResponse.json(screenshotJvmTemplate);
      }
    }),

    // Keep both declared metrics and readings in the fixture. Only the
    // selector decisions distinguish the permitted field from the Block.
    ...(scopedActions || scopedConsole ? [
      http.get("/servers/mc-survival/access", ({ request }) => {
        if (!matchesSurvival(request, request.headers.get("X-Gameplane-Server-UID"))) return new HttpResponse(null, { status: 409 });
        return HttpResponse.json({
          target: { cluster: "local", namespace: survival?.metadata.namespace, name: "mc-survival", uid: survivalUID },
          availableActions: scopedConsole
            ? ["server.view", "actions.run", "console.send", "logs.live"]
            : ["server.view", "metrics.view", "actions.run"],
          canWrite: false, canControl: false, canConsole: scopedConsole, canDelete: false, isOwner: false, isCollaborator: false,
        });
      }),
      http.post("/servers/mc-survival/access/preview", async ({ request }) => {
        const body = await request.json() as { expectedUid: string; requests: ActionRequest[] };
        if (!matchesSurvival(request, body.expectedUid)) return new HttpResponse(null, { status: 409 });
        return HttpResponse.json(body.requests.map(({ action, operation, selector }) => {
          if (scopedConsole) {
            const allowed = action === "actions.run" && operation?.transport === "HTTP" &&
              operation.name === "POST /servers/{name}/actions/run" && selector?.actionId === "list-players" &&
              Object.keys(selector).length === 1;
            return { status: allowed ? "permitted" : "denied" };
          }
          const allowed = operation?.transport === "HTTP" && (
            (action === "metrics.view" && operation.name === "GET /servers/{name}/status" && selector?.field === "difficulty") ||
            (action === "actions.run" && operation.name === "POST /servers/{name}/actions/run" && selector?.actionId === "broadcast")
          );
          return { status: allowed ? "permitted" : "denied" };
        }));
      }),
    ] : []),

    ...fleetHandlers,
    ...securitySettingsHandlers(),
    readTelemetry,
    http.get("/admin/addons", () => HttpResponse.json(sampleAddons())),
    http.get("/admin/telemetry/notice", () => HttpResponse.json({pending:false})),
    http.get("/users/me/themes", () => HttpResponse.json([])),
    http.get("/admin/registries/curseforge/share", () => HttpResponse.json({share:false, managedKey:false, keySource:""})),
    http.get("/admin/installation", () => HttpResponse.json({ standalone: false, localCluster: true })),
    http.get("/servers/mc-survival/access/members/options", () => HttpResponse.json({
      uid: survivalUID,
      management:{view:true,invite:true,lookupAccounts:true,edit:true,remove:true,createRole:true}, grants:[{action:"server.view"}], roles:survivalRoles,
      inherited:[
        {username:"admin", role:"admin", kind:"panel", scope:"local/*", bindingRole:"admin"},
        {username:"morgan", role:"Viewer", kind:"cluster", scope:"local/*", bindingRole:"local-observers"},
        {username:"casey", role:"Maintenance editor", kind:"namespace", scope:"local/gameplane-games", bindingRole:"local-maintenance"},
      ],
      owner:{username:"Baylem",scope:"local / gameplane-games"},
    })),
    http.get("/servers/mc-survival/access/members",()=>HttpResponse.json([{userId:2,username:"Alex",editable:true,assignment:{roleIds:["power-user"],grants:[]}}])),
    http.post("/servers/mc-survival/access/members/preview", async ({request}) => {
      const assignment = await request.json() as {operation:string; userId:number; roleIds:string[]; grants:{action:string}[]};
      if (assignment.operation !== "edit" || assignment.userId !== 2) return new HttpResponse(null, {status:400});
      const before = {roleIds:["power-user"], grants:[]};
      const after = {roleIds:assignment.roleIds, grants:assignment.grants};
      const decision = (action:string, selected:typeof after) => {
        const sources = survivalRoles.filter(role => selected.roleIds.includes(role.id) && role.grants.some(grant => grant.action === action));
        const allowed = sources.length > 0 || selected.grants.some(grant => grant.action === action);
        return {request:{action}, status:allowed ? "permitted" : "denied", grants:sources.map(role => ({kind:"serverRole", id:role.id, role:role.name}))};
      };
      return HttpResponse.json({uid:survivalUID, before, after, preview:"screenshot-review",
        decisions:["logs.download","power.restart","server.view","power.stop","files.write","backups.download"].map(action => ({
          before:decision(action,before), after:decision(action,after),
        })),
      });
    }),
    // The Servers page asks which namespaces to list before listing servers.
    http.get("/namespaces", () => HttpResponse.json({ namespaces: ["gameplane-games"] })),
    // Pre-auth instance default language (spec 019).
    http.get("/auth/locale", () => HttpResponse.json({ defaultLanguage: "en" })),
    // Auth: reuse default login/logout (screenshot demos don't test auth edge cases)
    http.get("/users/me", ({ cookies }) => {
      if (cookies.e2e_force_401 === "1") {
        return new HttpResponse("unauthorized\n", { status: 401 });
      }
      // Screenshot mode: return admin-demo by default
      return HttpResponse.json(data.users[0]);
    }),
    http.post("/auth/login", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        username?: string;
        password?: string;
      } | null;
      if (!body?.username || !body?.password || body.password.startsWith("wrong") || body.password === "invalid") {
        return new HttpResponse("invalid credentials\n", { status: 401 });
      }
      // Return matching user from screenshot set, or admin-demo fallback
      const user = data.users.find((u) => u.username === body.username) ?? data.users[0];
      return HttpResponse.json(
        { user, csrf: "mock-csrf-token" },
        {
          headers: {
            "Set-Cookie": "gameplane_csrf=mock-csrf-token; Path=/; SameSite=Lax",
          },
        },
      );
    }),
    http.post("/auth/logout", () => new HttpResponse(null, { status: 204 })),
    http.get("/auth/providers", () =>
      HttpResponse.json({
        providers: [
          { kind: "local", label: "Local account" },
          { kind: "oidc", label: "Keycloak" },
          { kind: "oidc", label: "Google" },
        ],
        autoRedirect: true,
      }),
    ),

    // Cluster
    http.get("/events", () => {
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(new TextEncoder().encode(": connected\n\n"));
        },
      });
      return new HttpResponse(stream, {
        headers: {
          "Content-Type": "text/event-stream",
          "Cache-Control": "no-cache",
          Connection: "keep-alive",
        },
      });
    }),
    http.get("/cluster", () => HttpResponse.json(data.clusterView())),
    http.get("/cluster/info", () => HttpResponse.json(makeClusterInfo())),
    http.get("/cluster/stats", () => HttpResponse.json(data.clusterStats())),
    http.get("/clusters", () =>
      HttpResponse.json({
        canRegister: true,
        items: [{ name: "local", displayName: "local", phase: "Healthy" as const, canViewInventory: true, canViewHealth:true,
          registrationUID:"local-uid", registrationActions:["cluster:joinNode","cluster:issueKubeconfig"], clusterOps:true }],
      }),
    ),

    // Templates: all 8 screenshot templates
    http.get("/templates", () =>
      HttpResponse.json({
        items: data.templates,
      }),
    ),
    http.get("/templates/:name", ({ params, cookies }) => {
      const name = String(params.name);
      const template = data.templates.find((t) => t.metadata.name === name);
      // Only the single-get carries a configSchema: Settings > Game
      // configuration reads it, the wizard's list view must stay unchanged.
      const configSchema = data.templateConfigSchemas[name];
      // This Pending server uses the lifecycle actions shown for templates
      // without in-game commands. Other Minecraft examples keep their commands.
      if (template && name === "minecraft-java" && cookies.e2e_server_variant === "pvc-failed") {
        return HttpResponse.json({
          ...template,
          spec: { ...template.spec, configSchema, capabilities: { ...template.spec.capabilities, actions: [] } },
        });
      }
      if (template && configSchema) {
        return HttpResponse.json({ ...template, spec: { ...template.spec, configSchema } });
      }
      return HttpResponse.json(template ?? makeTemplate({ metadata: { name } }));
    }),

    // The demo supplies its mutable server list to this same set of readers.
    http.get("/servers", () =>
      HttpResponse.json({
        items: data.servers,
      }),
    ),
    http.get("/servers/:name", ({ params, cookies }) => {
      if (isColonAction(params)) return;
      const name = String(params.name);
      const server = data.servers.find((s) => s.metadata.name === name);
      if (!server) {
        return HttpResponse.json(makeServer({ metadata: { name, uid: "local/gameplane-games/" + name, ...(name === "test-server-no-shares" ? { annotations: { "gameplane.local/owner-id": "1", "gameplane.local/owner": "admin" } } : {}) } }));
      }
      if (name === "mc-survival" && cookies.e2e_server_variant) {
        const variant = cookies.e2e_server_variant;
        if (variant === "jvm-adopted" || variant === "jvm-adopting") {
          return HttpResponse.json({
            ...server,
            metadata: {
              ...server.metadata,
              annotations: { ...server.metadata.annotations, "gameplane.local/effective-template-revision": "startup" },
            },
            spec: {
              ...server.spec,
              resources: { limits: { memory: "4Gi" } },
              config: { JVM_OPTS: "-Dexample=true", MAX_MEMORY: "2G" },
            },
            status: { ...server.status, templateRevision: { running: variant === "jvm-adopted" ? "startup" : "previous" } },
          });
        }
        if (variant === "shared-storage") {
          return HttpResponse.json({
            ...server,
            spec: { ...server.spec, storage: { ...server.spec.storage, size: "30Gi" } },
            status: {
              ...server.status,
              agent: { ...server.status?.agent, diskUsedBytes: 3_972_844_749, diskTotalBytes: null },
            },
          });
        }
        if (variant === "idle") {
          return HttpResponse.json({
            ...server,
            spec: {
              ...server.spec,
              idle: { enabled: true, afterMinutes: 15 },
            },
            status: {
              ...server.status,
              idle: {
                reason: "counting down",
                emptySince: new Date(Date.now() - 150 * 1000).toISOString(),
              },
            },
          });
        }
        if (variant === "asleep") {
          return HttpResponse.json({
            ...server,
            spec: {
              ...server.spec,
              suspend: true,
              storage: { ...server.spec.storage, size: "30Gi" },
            },
            status: {
              ...server.status,
              phase: "Suspended",
              idle: {
                asleep: true,
                asleepSince: new Date(Date.now() - 21600 * 1000).toISOString(),
              },
              agent: {
                ...server.status?.agent,
                playersOnline: null,
                playersMax: 0,
                diskUsedBytes: null,
                diskTotalBytes: null,
              },
              startedAt: undefined,
            },
          });
        }
        if (variant === "never-sleeps") {
          return HttpResponse.json({
            ...server,
            spec: {
              ...server.spec,
              idle: { ...server.spec.idle, enabled: true, afterMinutes: 30 },
            },
            status: {
              ...server.status,
              idle: { reason: "this game reports no player count" },
              agent: {
                ...server.status?.agent,
                memoryBytes: 1610612736, // 1.5 GiB -> "1.5 GB", 38% of limit
                memoryLimitBytes: 4294967296, // 4.0 GiB -> "4.0 GB"
                diskUsedBytes: 3972844749, // 3.7 GiB -> "3.7 GB", 13% of total
                diskTotalBytes: 31138512896, // 29 GiB -> "29 GB"
              },
            },
          });
        }
        if (variant === "pvc-failed") {
          return HttpResponse.json({
            ...server,
            status: {
              ...server.status,
              phase: "Pending",
              conditions: [
                {
                  type: "Ready",
                  status: "False",
                  reason: "PVCProvisioningFailed",
                  message: 'PVC "mc-survival-data": StorageClass \'fast-nvme\' not found on cluster.',
                  lastTransitionTime: new Date(Date.now() - 1800 * 1000).toISOString(),
                },
              ],
              agent: {
                playersOnline: null,
                playersMax: 0,
                cpuMillicores: 0,
                cpuLimitMillicores: 2000,
                memoryBytes: 0,
                memoryLimitBytes: 4_000_000_000,
              },
              startedAt: undefined,
            },
          });
        }
        if (variant === "failed") {
          return HttpResponse.json({
            ...server,
            status: {
              ...server.status,
              phase: "Failed",
              conditions: [
                {
                  type: "Ready",
                  status: "False",
                  reason: "ImagePullBackOff",
                  message: 'Back-off pulling image "itzg/minecraft-server:bad-tag"',
                  lastTransitionTime: new Date(Date.now() - 300 * 1000).toISOString(),
                },
              ],
              agent: {
                playersOnline: null,
                playersMax: 0,
                cpuMillicores: 0,
                cpuLimitMillicores: 2000,
                memoryBytes: 0,
                memoryLimitBytes: 4_000_000_000,
              },
              startedAt: undefined,
            },
          });
        }
      }
      return HttpResponse.json(server);
    }),
    http.post("/servers", mockProvision),
    http.put("/servers/:name", ({ params }) => isColonAction(params) ? undefined :
      HttpResponse.json(makeServer({ metadata: { name: String(params.name) } })),
    ),
    http.delete("/servers/:name", ({ params }) => isColonAction(params) ? undefined : new HttpResponse(null, { status: 204 })),

    // Lifecycle actions
    http.post(/\/servers\/[^/]+:start$/, () => new HttpResponse(null, { status: 202 })),
    http.post(/\/servers\/[^/]+:stop$/, () => new HttpResponse(null, { status: 202 })),
    http.post(/\/servers\/[^/]+:restart$/, () => new HttpResponse(null, { status: 202 })),
    http.post(/\/servers\/[^/]+:wake$/, () => new HttpResponse(null, { status: 202 })),
    http.post(/\/servers\/[^/]+:clone(\?.*)?$/, mockProvision),
    http.post(/\/servers\/[^/]+:wipe-data$/, () => new HttpResponse(null, { status: 202 })),
    http.post(/\/servers\/[^/]+:transfer$/, () => new HttpResponse(null, { status: 204 })),
    http.put(/\/servers\/[^/]+:collaborators$/, () => new HttpResponse(null, { status: 410 })),

    // Tunnel credentials
    http.get(/\/servers\/[^/]+:tunnel-credentials$/, () =>
      HttpResponse.json({ configured: false, canReplace: false, canRemove: false }),
    ),
    http.put(/\/servers\/[^/]+:tunnel-credentials$/, () => new HttpResponse(null, { status: 204 })),
    http.delete(/\/servers\/[^/]+:tunnel-credentials$/, () => new HttpResponse(null, { status: 204 })),

    // Capture
    http.post(/\/servers\/[^/]+:capture-enable(\?.*)?$/, mockCaptureToggle),
    http.post(/\/servers\/[^/]+:capture-disable(\?.*)?$/, mockCaptureToggle),
    http.get(/\/servers\/[^/]+:captures(\?.*)?$/, ({ cookies }) => {
      if (cookies.e2e_capture_variant === "running") {
        return HttpResponse.json({captures:[activeCapture], total:1, limit:100, offset:0});
      }
      if (cookies.e2e_capture_variant === "list") {
        return HttpResponse.json({
          captures: [
            {
              uid: "uid-cap-001",
              captureId: "cap-001",
              controls: {download:true, delete:true, stop:false},
              serverName: "mc-survival",
              phase: "Completed",
              startedAt: "2026-09-12T14:00:00Z",
              completedAt: "2026-09-12T14:15:00Z",
              createdAt: "2026-09-12T14:00:00Z",
              expiresAt: "2026-09-19T14:00:00Z",
              bytesWritten: 2048,
              packetsWritten: 250,
              filter: "tcp port 25565",
            },
            {
              uid: "uid-cap-002",
              captureId: "cap-002",
              controls: {download:true, delete:true, stop:false},
              serverName: "mc-survival",
              phase: "Completed",
              startedAt: "2026-09-11T10:30:00Z",
              completedAt: "2026-09-11T10:45:00Z",
              createdAt: "2026-09-11T10:30:00Z",
              expiresAt: "2026-09-18T10:30:00Z",
              bytesWritten: 1536,
              packetsWritten: 180,
              filter: "tcp port 25565",
            },
          ],
          total: 2,
          limit: 100,
          offset: 0,
        });
      }
      return HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 });
    }),
    http.get(/\/servers\/[^/]+:capture$/, ({ cookies, request }) => {
      if (cookies.e2e_capture_variant === "running") {
        const url = new URL(request.url);
        if (url.pathname !== "/servers/mc-survival:capture" ||
          !matchesSurvival(request, request.headers.get("X-Gameplane-Server-UID")) ||
          request.headers.get("X-Gameplane-Capture-UID") !== activeCapture.uid ||
          url.searchParams.get("id") !== activeCapture.captureId) {
          return new HttpResponse(null, { status: 409 });
        }
        return HttpResponse.json({ ...activeCapture, maxDurationSeconds: 300, maxSizeBytes: 1024 * 1024 });
      }
      return HttpResponse.json({
        captureId: "cap-12345",
        serverName: "server-name",
        phase: "Completed",
        startedAt: "2026-08-23T00:00:00Z",
        completedAt: "2026-08-23T01:00:00Z",
        createdAt: "2026-08-23T00:00:00Z",
        expiresAt: "2026-08-30T00:00:00Z",
        bytesWritten: 1024,
        packetsWritten: 100,
        filter: "tcp port 25565",
      });
    }),
    http.post(/\/servers\/[^/]+:capture-start(\?.*)?$/, async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        filter?: string;
        maxDurationSeconds?: number;
        maxSizeBytes?: number;
        ttlSecondsAfterFinished?: number;
      } | null;

      // Validate BPF filter if provided
      if (body?.filter) {
        // Check for invalid syntax patterns
        if (body.filter === INVALID_BPF_FILTER_FIXTURE || body.filter.includes("{{{{")) {
          return new HttpResponse("Invalid BPF filter syntax: syntax error at position 12 (invalid token 'foo')\n", { status: 400 });
        }
      }

      return HttpResponse.json(
        {
          captureId: "cap-12345",
          serverName: "server-name",
          phase: "Pending",
          startedAt: null,
          completedAt: null,
          createdAt: "2026-08-23T00:00:00Z",
          expiresAt: "2026-08-30T00:00:00Z",
          bytesWritten: 0,
          packetsWritten: 0,
          filter: body?.filter || "tcp port 25565",
        },
        { status: 202 },
      );
    }),
    http.post(/\/servers\/[^/]+:capture-stop(\?.*)?$/, () =>
      HttpResponse.json({
        captureId: "cap-12345",
        serverName: "server-name",
        phase: "Completed",
        startedAt: "2026-08-23T00:00:00Z",
        completedAt: "2026-08-23T01:00:00Z",
        createdAt: "2026-08-23T00:00:00Z",
        expiresAt: "2026-08-30T00:00:00Z",
        bytesWritten: 1024,
        packetsWritten: 100,
        filter: "tcp port 25565",
      }),
    ),
    http.delete(/\/servers\/[^/]+:capture$/, () =>
      HttpResponse.json({ deleted: true, captureId: "cap-12345" }),
    ),
    http.get(/\/servers\/[^/]+:capture-file$/, () =>
      new HttpResponse(new Blob(["mock pcapng data"]), {
        headers: { "Content-Type": "application/octet-stream" },
      }),
    ),

    // Backups
    // T118 (specs/done_014-heroui-web-rebuild/tasks.md): both entries' spec.serverRef
    // is pinned to "mc-survival" (previously left at makeBackup()'s "alpha"
    // default despite the metadata.name already reading "test-server-01-…") so
    // ServerDetail's per-server Backups tab (which filters by
    // spec.serverRef.name) actually has rows to render for the screenshot.
    http.get("/backups", () =>
      HttpResponse.json({
        items: [
          nightlyBackup,
          makeBackup({
            accessTarget:survivalTarget,canRestore:false,
            metadata: { name: "mc-survival-nightly-0712", namespace: "gameplane-games" },
            spec: { serverRef: { name: "mc-survival" } },
            status: {
              phase: "Failed",
              startTime: "2026-05-06T03:00:00Z",
              completionTime: "2026-05-06T03:00:30Z",
            },
          }),
        ],
      }),
    ),
    http.get("/backups/:name", ({ params, cookies }) => {
      const name = String(params.name);
      if (name === "mc-survival-nightly-0713") {
        return HttpResponse.json(
          makeBackup({
            ...nightlyBackup,
            status: {
              ...nightlyBackup.status,
              conditions: cookies.e2e_backup_coverage === "recorded"
                ? [{ type: "Consistency", status: "False", reason: "UnsupportedRawCopy", message: "The game does not support quiesce." }]
                : undefined,
              captureManifest: cookies.e2e_backup_coverage === "recorded" ? {
                state: "Recorded",
                recordedAt: "2026-07-13T00:12:04Z",
                volumes: [
                  { claimName: "game-data", mountPaths: ["/world"], included: true, classification: "data", reason: "PrimaryDataClaim" },
                  { claimName: "game-extra-install", mountPaths: ["/serverfiles"], included: false, classification: "rebuildable", reason: "NotCovered" },
                  { claimName: "game-mods", mountPaths: ["/world/mods"], included: false, classification: "unclassified", reason: "NotCovered" },
                ],
              } : undefined,
            },
          }),
        );
      }
      if (name === "mc-survival-nightly-0712") {
        return HttpResponse.json(
          makeBackup({
            accessTarget:survivalTarget,canRestore:false,
            metadata: { name, namespace: "gameplane-games" },
            spec: { serverRef: { name: "mc-survival" } },
            status: {
              phase: "Failed",
              startTime: "2026-05-06T03:00:00Z",
              completionTime: "2026-05-06T03:00:30Z",
            },
          }),
        );
      }
      return HttpResponse.json(makeBackup({ metadata: { name } }));
    }),
    http.post("/backups", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        metadata?: { name?: string; generateName?: string };
        spec?: { serverRef?: { name?: string } };
      } | null;
      const name =
        body?.metadata?.name ??
        `${body?.spec?.serverRef?.name ?? "alpha"}-manual-${Date.now()}`;
      return HttpResponse.json(makeBackup({ metadata: { name, namespace: "default" } }));
    }),
    http.delete("/backups/:name", () => new HttpResponse(null, { status: 204 })),

    // Schedules: use screenshot schedules
    http.get("/schedules", ({ cookies }) => {
      const schedules = data.schedules.map(s=>{
        const name = s.spec.serverRef.name;
        const uid = data.servers.find(server=>server.metadata.name === name && server.metadata.namespace === s.metadata.namespace)?.metadata.uid;
        return {...s,accessTarget:uid ? {name,uid} : undefined};
      });
      if (cookies.e2e_server_schedule_actions !== "1") return HttpResponse.json({ items: schedules });
      const nextRun = (hours: number) => new Date(Date.now() + (hours * 60 + 1) * 60_000).toISOString();
      const daily = schedules[0];
      return HttpResponse.json({ items: [
        { ...daily, metadata: { ...daily.metadata, uid: "daily-schedule", resourceVersion: "1" }, status: { ...daily.status, nextScheduleTime: nextRun(8) } },
        makeSchedule({
          accessTarget:daily.accessTarget,serverManaged:true,
          metadata: { name: "mc-survival-auto", namespace: daily.metadata.namespace, ownerReferences: [
            { kind: "GameServer", name: "mc-survival", uid: data.servers.find(s => s.metadata.name === "mc-survival")?.metadata.uid ?? "mc-survival", controller: true },
          ] },
          spec: { serverRef: { name: "mc-survival" }, schedule: "0 */6 * * *" },
          status: { nextScheduleTime: nextRun(2) },
        }),
      ] });
    }),
    http.get("/schedules/:name", ({ params }) =>
      HttpResponse.json(makeSchedule({ metadata: { name: String(params.name) } })),
    ),
    http.post("/schedules", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        metadata?: { name?: string; generateName?: string };
        spec?: { serverRef?: { name?: string }; schedule?: string };
      } | null;
      return HttpResponse.json(
        makeSchedule({
          metadata: {
            name: body?.metadata?.name ?? `${body?.spec?.serverRef?.name ?? "alpha"}-sched-1`,
            namespace: "default",
          },
        }),
      );
    }),
    http.put("/schedules/:name", ({ params }) =>
      HttpResponse.json(makeSchedule({ metadata: { name: String(params.name) } })),
    ),
    http.delete("/schedules/:name", () => new HttpResponse(null, { status: 204 })),

    // Restores
    http.get("/restores", () => HttpResponse.json({ items: data.restores })),
    http.post("/restores", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        metadata?: { name?: string; generateName?: string };
        spec?: { backupRef?: { name?: string }; serverRef?: { name?: string } };
      } | null;
      return HttpResponse.json(
        makeRestore({
          metadata: {
            name: body?.metadata?.name ?? `restore-${Date.now()}`,
            namespace: "default",
          },
          spec: {
            backupRef: { name: body?.spec?.backupRef?.name ?? "alpha-2026-05-07" },
            serverRef: { name: body?.spec?.serverRef?.name ?? "alpha" },
          },
        }),
      );
    }),


    // Backup destinations
    http.get("/backup-destinations", () =>
      HttpResponse.json({ items: [makeDestination()] }),
    ),
    http.post("/backup-destinations", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        name?: string;
        url?: string;
      } | null;
      return HttpResponse.json(
        makeDestination({ name: body?.name ?? "default", url: body?.url ?? "s3://x" }),
      );
    }),
    http.delete("/backup-destinations/:name", () => new HttpResponse(null, { status: 204 })),

    // Modules
    http.get("/modules", () => HttpResponse.json({ items: [makeModule()] })),
    http.get("/modules/catalog", ({ cookies }) => {
      // kK8Ji design variant: selected by the e2e_modules_variant=design cookie.
      if (cookies.e2e_modules_variant === "design") {
        return HttpResponse.json({ items: screenshotDesignCatalog });
      }
      return HttpResponse.json({
        items: [
          makeCatalog(),
          makeCatalog({
            name: "valheim-default",
            displayName: "Valheim",
            game: "valheim",
            installed: true,
            installedVersion: "0.218",
            moduleName: "valheim-default",
            phase: "Ready",
            versions: ["0.218", "0.217"],
            latestVersion: "0.218",
          }),
        ],
      });
    }),
    http.get("/modules/sources", ({ cookies }) => {
      if (cookies.e2e_modules_variant === "design") {
        return HttpResponse.json({ items: screenshotDesignSources, canLinkCredential: true });
      }
      return HttpResponse.json({ items: [makeModuleSource()], canLinkCredential: true });
    }),
    http.get("/modules/:name", ({ params }) =>
      HttpResponse.json(makeModule({ metadata: { name: String(params.name) } })),
    ),
    http.post("/modules", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        module?: string;
        name?: string;
      } | null;
      return HttpResponse.json(
        makeModule({ metadata: { name: body?.name ?? body?.module ?? "minecraft-vanilla" } }),
      );
    }),
    http.patch("/modules/:name", ({ params }) =>
      HttpResponse.json(makeModule({ metadata: { name: String(params.name) } })),
    ),
    http.delete("/modules/:name", () => new HttpResponse(null, { status: 204 })),

    // Server events: return events for the requested server
    http.get("/servers/:name/events", ({ params, cookies }) => {
      const name = String(params.name);
      if (name === "mc-survival" && cookies.e2e_server_variant === "never-sleeps") {
        return HttpResponse.json([]);
      }
      const serverEvents = data.events.filter((e) => e.object === name);
      return HttpResponse.json(serverEvents);
    }),

    // Servers (additional endpoints)
    http.get("/users/me/servers", () => HttpResponse.json({ items: data.servers })),
    http.post("/servers/:name/actions/run", async ({ params, request }) => {
      if (params.name !== "mc-survival") return new HttpResponse(null, { status: 404 });
      if (!matchesSurvival(request, request.headers.get("X-Gameplane-Server-UID")) || survival?.status?.phase !== "Running")
        return new HttpResponse(null, { status: 409 });
      const body = await request.json().catch(() => null) as { id?: string; params?: Record<string, unknown> } | null;
      if (scopedConsole) {
        if (body?.id !== "list-players") return new HttpResponse(null, { status: 403 });
        if (Object.keys(body).length !== 1) return new HttpResponse(null, { status: 400 });
        const raw = ["Online players (41)", "<b>Guest</b>", ...Array.from({ length: 40 }, (_, i) => "Player_" + (i + 1))].join("\n");
        return HttpResponse.json({ ok: true, raw });
      }
      if (body?.id !== "broadcast") return new HttpResponse(null, { status: 403 });
      const message = body.params?.message;
      if (Object.keys(body).length !== 2 || typeof message !== "string" || !message.trim() ||
        Object.keys(body.params ?? {}).length !== 1 || [...message].length > 512 ||
        [...message].some(ch => ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127 || ";&|$`\\\"'".includes(ch))) {
        return new HttpResponse(null, { status: 400 });
      }
      return HttpResponse.json({ ok: true });
    }),
    http.get("/servers/:name/status", () =>
      HttpResponse.json([
        { id: "world-seed", value: "3825002917346286791" },
        { id: "difficulty", value: "Easy" },
      ]),
    ),

    // Mods
    // T118 (specs/done_014-heroui-web-rebuild/tasks.md): modpacks flipped true so
    // the Modpacks tab (screenshot slice2b) has a provider to browse —
    // matches valheim-default's registry.providers[].modpacks declaration
    // added to screenshotData.ts for the same task.
    http.get("/servers/:name/mods/registry/providers", ({ params }) =>
      // test-server-09 (template minecraft-modded) declares two registries
      // — modrinth + hangar — so the Mods browse screen (design GayoL) can
      // capture the provider tabs and category pills (specs/014h).
      // test-server-02 (template minecraft-modded) uses modrinth for the
      // mods-tab screenshot test (design tY6RD).
      // Every other server keeps the pre-existing single-provider default.
      HttpResponse.json(
        String(params.name) === "test-server-09"
          ? [
              { provider: "modrinth", available: true, modpacks: true },
              { provider: "hangar", available: true, modpacks: false },
            ]
          : String(params.name) === "test-server-02"
            ? [{ provider: "modrinth", available: true, modpacks: true }]
            : [{ provider: "thunderstore", available: true, modpacks: true }],
      ),
    ),
    http.get("/servers/:name/mods/registry/search", ({ params }) =>
      HttpResponse.json(
        String(params.name) === "test-server-02"
          ? screenshotModrinthProjects
          : data.registryProjects,
      ),
    ),
    http.get("/servers/:name/mods/registry/projects/:project/versions", () =>
      HttpResponse.json([]),
    ),
    http.get("/servers/:name/mods/updates", () =>
      HttpResponse.json({ checkedAt: "2026-09-02T15:40:00Z", updates: [] }),
    ),
    http.get("/servers/:name/mods/ids", () => HttpResponse.json([])),
    http.get("/servers/:name/mods", ({ params }) =>
      // test-server-02 (template minecraft-modded) is used by the sZtDi
      // screenshot test to capture the empty mods state (matching design
      // frame sZtDi which shows "0 installed" / "No mods installed.").
      // Every other server keeps the pre-existing fixture with 3 Fabric mods.
      HttpResponse.json(String(params.name) === "test-server-02" ? screenshotEmptyMods : data.installedMods)
    ),

    // Players
    http.get("/servers/:name/players", () =>
      HttpResponse.json(makePlayers({ online: 0, players: [] })),
    ),
    http.get("/servers/:name/players/banned", () => HttpResponse.json([])),
    http.post(/\/servers\/[^/]+\/players\/(kick|ban|unban)$/, () =>
      HttpResponse.json({ ok: true }),
    ),
    http.get("/servers/:name/players/whitelist", () => HttpResponse.json(["alice"])),
    http.post(/\/servers\/[^/]+\/players\/whitelist\/(add|remove)$/, () =>
      HttpResponse.json({ ok: true }),
    ),

    // Root-relative paths mirror the agent. An expanded folder returns only its children.
    http.get("/servers/:name/files/list", ({ request }) => {
      const path = new URL(request.url).searchParams.get("path");
      if (path === "/logs") return HttpResponse.json([makeFileEntry({ name: "latest.log", path: "/logs/latest.log", size: 412 })]);
      if (path !== "/" && path != null) return HttpResponse.json([]);
      return HttpResponse.json([
        ...["libraries", "logs", "mods", "versions", "world"].map((name) =>
          makeFileEntry({ name, path: "/" + name, size: 0, dir: true })),
        ...Object.entries({
          "banned-ips.json": 2, "eula.txt": 68, "fabric-server-mc.1.21.4-loader.jar": 179200,
          "ops.json": 2, "server.properties": 1434, "usercache.json": 2, "whitelist.json": 2,
        }).map(([name, size]) => makeFileEntry({ name, path: "/" + name, size })),
      ]);
    }),
    http.get("/servers/:name/files/read", ({ request }) => {
      const path = new URL(request.url).searchParams.get("path");
      if (path === "/server.properties") return HttpResponse.text("#Minecraft server properties\nmotd=Survival server\ndifficulty=normal\ngamemode=survival\nmax-players=20\nwhite-list=true");
      if (path === "/eula.txt") return HttpResponse.text("eula=true");
      return HttpResponse.text("# mock file body\n");
    }),
    http.post("/servers/:name/files/write", () => new HttpResponse(null, { status: 204 })),
    http.post("/servers/:name/files/mkdir", () => new HttpResponse(null, { status: 204 })),
    http.delete("/servers/:name/files/delete", () => new HttpResponse(null, { status: 204 })),

    // Users: use screenshot users
    http.get("/users/invitations/options", () => HttpResponse.json({setupLinks: true, emailInvites: true})),
    http.get("/users", () =>
      HttpResponse.json(data.users.map(u => ({editable: true, ...u}))),
    ),
    http.post("/users", mockCreateAccount),
    http.patch("/users/:id", ({ params }) =>
      HttpResponse.json(makeUser({ id: Number(params.id) })),
    ),
    http.delete("/users/:id", () => new HttpResponse(null, { status: 204 })),
    http.post("/users/:id/reset-password", () => new HttpResponse(null, { status: 204 })),

    // The visual fixture includes a granular operator role and the broader
    // compatibility grants available to the panel administrator.
    http.get("/roles", () =>
      HttpResponse.json([
        assignedServersOnly,
        {
          name: "admin", transferable: true, editable: false, deletable: false,
          description: "Full access to all resources, including users, roles, and global config.",
          builtin: true,
          permissions: ["*"],
        },
        {
          name: "operator", transferable: true, editable: true, deletable: false,
          description: "Manage game servers, backups, templates, and schedules.",
          builtin: true,
          permissions: ["servers:inventory", "servers:create"],
          defaults: {
            description: "Manage game servers, backups, templates, and schedules.",
            permissions: ["servers:read", "servers:write"],
          },
        },
        {
          name: "viewer", transferable: true, editable: true, deletable: false,
          description: "Read-only access across the control panel.",
          builtin: true,
          permissions: ["servers:read"],
        },
      ]),
    ),
    http.get("/roles/permissions", () =>
      HttpResponse.json({
        grantableKeys: ["servers:inventory","servers:create","servers:read","servers:write","captures:manage","users:lookup","users:manage"],
        groups: [
          {
            resource: "servers",
            label: "Game servers",
            permissions: [
              { key: "servers:inventory", label: "View server inventory", namespaced: true, broad: false },
              { key: "servers:create", label: "Create a server from a permitted template", namespaced: true, broad: false },
              { key: "servers:read", label: "View servers", namespaced: true, broad: true, overlaps: ["servers:inventory"] },
              { key: "servers:write", label: "Manage servers", namespaced: true, broad: true, overlaps: ["servers:create"] },
            ],
          },
          {
            resource: "captures",
            label: "Network captures",
            permissions: [
              { key: "captures:manage", label: "Enable, start, stop, download, and delete packet captures", namespaced: true, broad: true },
            ],
          },
          {
            resource: "users",
            label: "Users",
            permissions: [
              { key: "users:lookup", label: "Select an account by exact username", namespaced: false, broad: false },
              { key: "users:manage", label: "Manage users", namespaced: false, broad: true },
            ],
          },
        ],
      }),
    ),
    http.post("/roles", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        name?: string;
        description?: string;
        permissions?: string[];
      } | null;
      return HttpResponse.json(
        {
          name: body?.name ?? "new-role",
          description: body?.description ?? "",
          builtin: false,
          permissions: body?.permissions ?? [],
        },
        { status: 201 },
      );
    }),
    http.patch("/roles/:name", async ({ params, request }) => {
      const body = (await request.json().catch(() => null)) as {
        description?: string;
        permissions?: string[];
      } | null;
      return HttpResponse.json({
        name: String(params.name),
        description: body?.description ?? "",
        builtin: false,
        permissions: body?.permissions ?? [],
      });
    }),
    http.delete("/roles/:name", () => new HttpResponse(null, { status: 204 })),
    http.get("/users/:id/bindings", () => HttpResponse.json([])),
    http.post("/users/:id/bindings", async ({ request }) => {
      const body = (await request.json().catch(() => null)) as {
        roleName?: string;
        namespace?: string;
      } | null;
      return HttpResponse.json(
        { roleName: body?.roleName ?? "viewer", namespace: body?.namespace ?? "team-a" },
        { status: 201 },
      );
    }),
    http.delete("/users/:id/bindings/:role/:namespace", () => new HttpResponse(null, { status: 204 })),

    // Admin: audit events and config
    http.get("/admin/audit", ({ request }) => {
      const url = new URL(request.url);
      const limit = Number(url.searchParams.get("limit") ?? "50");
      // Return screenshot audit events up to limit
      return HttpResponse.json(data.auditEvents.slice(0, limit));
    }),
    // Audit chain integrity — default "verified" state (DxKOh). The
    // failure banner state (kIxaJ) is a one-off variant selected via the
    // "e2e_audit_verify_variant=failed" cookie (see slice4.spec.ts) rather
    // than a page.route override: MSW's Service Worker (msw/browser)
    // answers this route itself, and Playwright can't intercept a request
    // already resolved inside a Service Worker's fetch handler.
    http.get("/admin/audit/verify", ({ cookies }) => {
      if (cookies.e2e_audit_verify_variant === "failed") {
        return HttpResponse.json({
          ok: false,
          checked: 42,
          firstBadId: 286,
          message: "Integrity check failed — chain breaks at event #286",
        });
      }
      return HttpResponse.json({ ok: true, checked: data.auditEvents.length, message: "audit chain intact" });
    }),
    // GET /admin/config variants, selected via the "e2e_admin_config_variant"
    // cookie (see slice4.spec.ts) rather than a page.route override — same
    // Service Worker interception reason as /admin/audit/verify above.
    http.get("/admin/config", ({ cookies }) => {
      switch (cookies.e2e_admin_config_variant) {
        case "oidc":
          return HttpResponse.json(screenshotConfigWithOidc());
        case "oidc-design":
          return HttpResponse.json(screenshotConfigOidcDesign());
        case "oidc-empty-mappings":
          return HttpResponse.json(screenshotConfigOidcEmptyMappings());
        case "empty-storage-class":
          return HttpResponse.json(screenshotConfigEmptyStorageClass());
        case "registries-curseforge":
          return HttpResponse.json(screenshotConfigCurseforgeOnly());
        default:
          return HttpResponse.json(data.config());
      }
    }),
    // PUT /admin/config/:section — the "save rejected" variant (QgW58) is
    // selected via the "e2e_admin_config_put_variant=reject" cookie, same
    // reason as above.
    http.put("/admin/config/:section", ({ cookies }) => {
      if (cookies.e2e_admin_config_put_variant === "reject") {
        return HttpResponse.json(
          {
            error:
              "helmOverride.roleMappings.admin must not contain blank group names. No changes were saved.",
          },
          { status: 400 },
        );
      }
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("/admin/notifications/sinks/:name/test", () =>
      HttpResponse.json({ delivered: true }),
    ),
    http.get("/admin/users", () => HttpResponse.json({ items: data.users })),

    // Admin — System Logs (Bq2Yg, slice 4). AdminLogsPage fetches this
    // plaintext stream directly (not through lib/api.ts), so it's mocked
    // as a plain HttpResponse rather than HttpResponse.json.
    http.get("/admin/system-logs/:component", () =>
      new HttpResponse(screenshotSystemLogLines.join("\n") + "\n", {
        status: 200,
        headers: {
          "Content-Type": "text/plain",
          "X-Gameplane-Pod": "gameplane-api-6f9c8d5b7-x2k9p",
        },
      }),
    ),
    ...screenshotShares(),
    // Public share endpoints (no auth required)
    http.get("/shares/:token", () => {
      // Return public share info
      return HttpResponse.json({
        serverName: "mc-survival",
        instanceName: "Northstar Games",
        description: "A survival world for our community.",
        status: "Running",
        address: {
          host: "game.example.com",
          port: 25565,
        },
        playersOnline: 3,
      });
    }),
    http.post("/shares/:token/start", () =>
      new HttpResponse(null, { status: 202 }),
    ),

    // WebSocket: PTY Console (registered before RCON console to match narrower pattern first)
    screenshotLinks.pty.addEventListener("connection", ({ client }) => {
      // Send initial attachment message
      setTimeout(() => {
        const attachMsg = "[PTY] Attached to terminal\r\n";
        client.send(JSON.stringify({ kind: "stdout", body: btoa(attachMsg) }));
      }, 100);

      // Send sample output lines as base64-encoded stdout
      screenshotConsoleOutput.forEach((line, index) => {
        setTimeout(() => {
          const lineWithNewline = line + "\r\n";
          client.send(JSON.stringify({ kind: "stdout", body: btoa(lineWithNewline) }));
        }, 150 + index * 40);
      });

      // Echo stdin back
      client.addEventListener("message", (event: MessageEvent) => {
        try {
          const msg = JSON.parse(String(event.data)) as { kind: string; body?: string };
          if (msg.kind === "stdin" && msg.body) {
            // Echo the input
            const decoded = atob(msg.body);
            client.send(JSON.stringify({ kind: "stdout", body: btoa(decoded) }));
            // Send a simulated response
            const response = "Command executed\r\n";
            client.send(JSON.stringify({ kind: "stdout", body: btoa(response) }));
          } else if (msg.kind === "resize") {
            // Silently accept resize requests
          }
        } catch {
          // Ignore malformed messages
        }
      });
    }),

    // WebSocket: RCON Console
    screenshotLinks.console.addEventListener("connection", ({ client }) => {
      // Wildcard /* matches across path segments, so /console-pty also matches /console*; skip if more specific handler should handle this
      const url = new URL(client.url);
      if (url.pathname.endsWith("/console-pty")) return;

      // Send initial connection message via RCON envelope
      setTimeout(() => {
        client.send(JSON.stringify({ kind: "out", body: "[Console] Connected to RCON" }));
      }, 100);

      // Send sample output lines at intervals
      screenshotConsoleOutput.forEach((line, index) => {
        setTimeout(() => {
          client.send(JSON.stringify({ kind: "out", body: line }));
        }, 150 + index * 40);
      });

      // Echo commands back to the client
      client.addEventListener("message", (event: MessageEvent) => {
        try {
          const msg = JSON.parse(String(event.data)) as { kind: string; body?: string };
          if (msg.kind === "cmd" && msg.body) {
            // Echo the command
            client.send(JSON.stringify({ kind: "out", body: `> ${msg.body}` }));
            // Send a simulated response
            client.send(JSON.stringify({ kind: "out", body: "Command executed" }));
          }
        } catch {
          // Ignore malformed messages
        }
      });
    }),

    http.get("/servers/:name/logs/pod/history", ({ request }) => {
      const before = new URL(request.url).searchParams.get("before");
      if (!before) {
        return HttpResponse.json({
          source: "game", text: "[Server thread/INFO] Preparing level world", before: "previous-page",
        });
      }
      if (before === "previous-page") {
        return HttpResponse.json({ source: "game", text: "[Server thread/INFO] Loading properties" });
      }
      return new HttpResponse(null, { status: 409 });
    }),

    // WebSocket: Pod Logs
    screenshotLinks.pod.addEventListener("connection", ({ client }) => {
      if (typeof document !== "undefined" && document.cookie.includes("e2e_server_variant=failed")) return;
      // Send log lines at intervals
      data.logLines.forEach((line, index) => {
        setTimeout(() => {
          client.send(line);
        }, 50 + index * 40);
      });
    }),

    // WebSocket: File Logs
    screenshotLinks.file.addEventListener("connection", ({ client }) => {
      // Wildcard /* matches across path segments, so /logs/pod also matches /logs*; skip if more specific handler should handle this
      const url = new URL(client.url);
      if (url.pathname.endsWith("/logs/pod")) return;
      if (typeof document !== "undefined" && document.cookie.includes("e2e_server_variant=failed")) return;

      // Send log lines at intervals (same as pod logs for demo)
      data.logLines.forEach((line, index) => {
        setTimeout(() => {
          client.send(line);
        }, 50 + index * 40);
      });
    }),
  ];
}

// Spec 034 (T025): /roles with a custom role next to the built-ins, for the
// role rule editor tests. Opt in with server.use(rolesWithCustomRoleHandler).
export const ROLES_WITH_CUSTOM_ROLE_FIXTURE = [
  { name: "admin", description: "Full access to all resources, including users, roles, and global config.", builtin: true, permissions: ["*"] },
  { name: "operator", description: "Manage game servers, backups, templates, and schedules.", builtin: true, permissions: ["servers:read", "servers:write"] },
  { name: "viewer", description: "Read-only access across the control panel.", builtin: true, permissions: ["servers:read"] },
  { name: "login-only", description: "Can sign in and see nothing else.", builtin: false, permissions: [] },
];

export const rolesWithCustomRoleHandler = http.get("/roles", () =>
  HttpResponse.json(ROLES_WITH_CUSTOM_ROLE_FIXTURE),
);
