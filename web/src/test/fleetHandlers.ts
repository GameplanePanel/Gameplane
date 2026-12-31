import { http, HttpResponse } from "msw";
import type { FleetIssue, FleetItem, FleetResult } from "@/lib/fleet";
import type { GameServer, GameTemplate, User } from "@/types";
import { can } from "@/lib/auth";
import { controlledTemplate } from "@/lib/contentConfig";
import { imageTag, selectedVersion } from "@/lib/customVersion";
import { makeBackup, makeClusterStats, makeClusterView, makeDestination, makeRestore, makeSchedule, makeServer, makeTemplate } from "./factories";
import { fixtureActions } from "./serverActions";

type Resource = { metadata: { name: string; namespace?: string; uid?: string; annotations?: Record<string, string> } };

// The built-in fixtures grant all selectors for a permitted key. Tests for
// narrower selectors return the explicit placement response under review.
function placement(user:User, cluster:string, namespace:string, templates:GameTemplate[]) {
  const granted = (key:string) => can(user,key,namespace,cluster);
  const templatesLimited = !granted("templates:read");
  if (!templates.length || !(granted("servers:write") || granted("servers:create")) ||
    (templatesLimited && !granted("templates:use"))) return [];
  const securityFields = granted("servers:security") ? ["runAsUser","runAsGroup","fsGroup","volumeOwnershipCheck"] : [];
  const visible = templatesLimited ? templates.map(template=>{
    const {metadata,spec} = controlledTemplate(template,false);
    const {game,displayName,description,version,icon,ports,resources} = spec;
    const configSchema = spec.configSchema?.map(f => ({
      name:f.name,displayName:f.displayName,description:f.description,type:f.type,required:f.required,
      enum:f.enum,min:f.min,max:f.max,contentControl:f.contentControl,
      default:f.type === "password" ? undefined : f.default,
    }));
    return {metadata:{name:metadata.name,uid:metadata.uid},spec:{
      game,displayName,description,version,icon,ports,resources,configSchema,
      versions:spec.versions?.map(({id,displayName,loader})=>({id,displayName,loader})),
    }};
  }) : templates;
  return [{cluster, namespace, templatesLimited, securityFields, templates:visible}];
}

// Adapt the existing single-site fixtures (including screenshot datasets and
// per-test overrides) to the new response envelope. Cross-site regressions
// provide explicit /fleet fixtures instead of deriving authorization here.
async function fixture(request: Request, path: string) {
  return fetch(new URL(path, request.url), { headers: { cookie: request.headers.get("cookie") ?? "" } }).catch(() => new Response(null, { status: 503 }));
}

function pickerOptions({versions, customVersion}: GameTemplate["spec"]) {
  const ranges = (values: NonNullable<typeof customVersion>["images"]) =>
    values.map(({below, image, runtimeTag}) => ({below, runtimeTag: runtimeTag ?? imageTag(image ?? "")}));
  return {
    versions: versions?.map(({id,displayName,loader,gameVersion,default: primary})=>({id,displayName,loader,gameVersion,default:primary})),
    customVersion: customVersion && {
      displayName:customVersion.displayName, placeholder:customVersion.placeholder, pattern:customVersion.pattern,
      selectionOnly:true,
      loaders:customVersion.loaders.map(({loader,displayName})=>({loader,displayName})),
      images:ranges(customVersion.images),
      snapshotImages:customVersion.snapshotImages && ranges(customVersion.snapshotImages),
    },
  };
}

async function versionSection(request: Request, path: string, search: string, uid: string, editable: boolean) {
  const response = await fixture(request, path+search);
  if (!response.ok) return new HttpResponse(null,{status:response.status});
  const {metadata,spec,status} = await response.json() as GameServer;
  if (metadata.uid !== uid) return new HttpResponse(null,{status:409});
  const templateResponse = await fixture(request, path+"/template"+search);
  if (!templateResponse.ok) return new HttpResponse(null,{status:templateResponse.status});
  const template = await templateResponse.json() as GameTemplate;
  if (template.metadata.name !== spec.templateRef.name) return new HttpResponse(null,{status:409});
  const versionChoices = pickerOptions(template.spec);
  const selectable = !!versionChoices.versions?.length || !!versionChoices.customVersion;
  const desired = status?.templateRevision?.desired;
  return HttpResponse.json({
    uid,resourceVersion:metadata.resourceVersion ?? "1",
    fields:{version:selectedVersion(spec) || null,templateRollout:spec.templateRollout ?? null},
    controls:{
      version:{kind:"string",editable:editable && selectable,versionChoices:selectable ? versionChoices : undefined},
      templateRollout:{kind:"json",editable,desiredTemplateRevision:desired && /^[0-9a-f]{64}$/.test(desired) ? desired : undefined},
    },
  });
}

export const fleetHandlers = [
  http.get("/access/review", () => HttpResponse.json({items:[],people:0,servers:0,scopes:0,unknown:0,observations:0})),
  http.get("/servers/:name/players/operators", () => HttpResponse.json([])),
  http.get("/servers/:name/modpack", () => HttpResponse.json({
    active:null,phase:"",message:"",backupName:"",keyShared:false,missingFiles:[],
    missingFilesUnknown:false,downloadsPath:"",backupAvailable:false,
  })),
  ...(["security","version"] as const).map(section => http.get("/servers/:name/settings/"+section, async ({params,request}) => {
    const url = new URL(request.url);
    const path = "/servers/"+encodeURIComponent(String(params.name));
    const response = await fixture(request, path+"/access"+url.search);
    if (!response.ok) return new HttpResponse(null,{status:response.status});
    const access = await response.json() as {target:{uid:string}; permissions:string[]; availableActions:string[]};
    const uid = access.target.uid;
    if (!uid || url.searchParams.get("expectedUid") !== uid) return new HttpResponse(null,{status:409});
    if (!access.availableActions?.includes("settings."+section+".view")) return new HttpResponse(null,{status:403});
    if (section === "version") return versionSection(request,path,url.search,uid,access.availableActions.includes("settings.version.edit"));
    const editable = access.availableActions.includes("settings.security.edit") &&
      access.permissions.some(key => key === "*" || key === "servers:security");
    const id = {kind:"security-id",editable};
    return HttpResponse.json({
      uid,resourceVersion:"1",
      fields:{runAsUser:null,runAsGroup:null,fsGroup:null,volumeOwnershipCheck:null},
      controls:{runAsUser:id,runAsGroup:id,fsGroup:id,
        volumeOwnershipCheck:{kind:"string",editable,choices:["EveryStart","OnlyWhenWrong"]}},
    });
  })),
  http.get("/servers/:name/template", async ({ params, request }) => {
    const response = await fixture(request, `/servers/${encodeURIComponent(String(params.name))}${new URL(request.url).search}`);
    if (!response.ok) return new HttpResponse(null, { status: response.status });
    const resource = await response.json() as GameServer;
    return fixture(request, "/templates/" + encodeURIComponent(resource.spec.templateRef.name));
  }),
  http.get("/servers/:name/access/transfer-options", async ({request}) => {
    const name = new URL(request.url).searchParams.get("username");
    const response = await fixture(request, "/users");
    if (!response.ok) return new HttpResponse(null, {status: response.status});
    const rows = await response.json() as User[];
    return HttpResponse.json(rows.filter(u => u.provider !== "pending" && !u.enrollment && (name === null || u.username === name))
      .map(({id,username}) => ({id,username})));
  }),
  http.get("/servers/:name/access/recovery-options", ({request}) => {
    const { name, uid } = makeDestination();
    return HttpResponse.json(new URL(request.url).searchParams.get("projection") === "references"
      ? [{name,uid,approved:true}] : [name]);
  }),
  http.post("/servers/:name/access/preview", async ({ params, request }) => {
    const { expectedUid, requests } = await request.json() as { expectedUid: string; requests: { action: string }[] };
    const response = await fixture(request, `/servers/${encodeURIComponent(String(params.name))}/access${new URL(request.url).search}`);
    if (!response.ok) return new HttpResponse(null, { status: response.status });
    const { target, availableActions } = await response.json() as { target: { uid: string }; availableActions?: string[] };
    if (!expectedUid || expectedUid !== target.uid) return new HttpResponse(null, { status: 409 });
    return HttpResponse.json(requests.map(({ action }) => ({ status: availableActions?.includes(action) ? "permitted" : "denied" })));
  }),
  http.get("/servers/:name/capabilities", async ({ params, request }) => {
    const url = new URL(request.url);
    const cluster = url.searchParams.get("cluster") || "local";
    const namespace = url.searchParams.get("namespace") || "gameplane-games";
    const response = await fixture(request, `/servers/${encodeURIComponent(String(params.name))}${url.search}`);
    if (!response.ok) return new HttpResponse(null, { status: response.status });
    const resource = await response.json() as Resource;
    return HttpResponse.json({
      target: { cluster, namespace, name: String(params.name), uid: resource.metadata.uid },
      capture: { enabled: true, files: true, state: "ready", defaultRetentionSeconds: 86400,
        maxRetentionSeconds: 604800, defaultMaxDurationSeconds: 300, defaultMaxSizeBytes: 5 * 1024 * 1024 * 1024 },
    });
  }),
  http.get("/servers/:name/access", async ({ params, request }) => {
    const url = new URL(request.url);
    const cluster = url.searchParams.get("cluster") || "local";
    const requestedNamespace = url.searchParams.get("namespace") || "gameplane-games";
    const serverURL = new URL(`/servers/${encodeURIComponent(String(params.name))}`, request.url);
    serverURL.searchParams.set("namespace", requestedNamespace);
    if (cluster !== "local") serverURL.searchParams.set("cluster", cluster);
    const resourceResponse = await fixture(request, serverURL.pathname + serverURL.search);
    if (!resourceResponse.ok) return new HttpResponse(null, { status: resourceResponse.status });
    const resource = await resourceResponse.json() as GameServer;
    const namespace = resource.metadata.namespace || requestedNamespace;
    const user = await (await fixture(request, "/users/me")).json() as User;
    const permissions = [...(user.permissions?.["*"] ?? []), ...(user.permissions?.[namespace] ?? [])];
    const has = (perm: string) => permissions.includes("*") || permissions.includes(perm);
    const isOwner = resource.metadata.annotations?.["gameplane.local/owner-id"] === String(user.id);
    const availableActions = fixtureActions(has, isOwner);
    const captureEnabled = !!resource.spec.capture?.enabled;
    const manage = has("captures:manage");
    const read = manage || has("captures:server:read");
    const action = (verb:string) => read && (manage || has("captures:server:"+verb));
    return HttpResponse.json({ target: { cluster, namespace, name: String(params.name), uid: resource.metadata.uid }, permissions,
      capture: { read, enabled:read ? captureEnabled : undefined, enable:action("enable") && !captureEnabled,
        disable:action("disable") && captureEnabled, start:action("start") && captureEnabled, editRetention:manage && has("servers:write") },
      availableActions, fullSettings: has("servers:read") && has("servers:write"), canViewMembers: availableActions.includes("members.view"),
      canViewSetupLogs: availableActions.includes("logs.history") && (isOwner || has("servers:read")),
      canWrite: has("servers:write"), canControl: availableActions.some(id => id.startsWith("power.")),
      canConsole: availableActions.includes("console.send"), canDelete: isOwner || has("*"), isOwner, isCollaborator: false });
  }),
  http.get("/fleet/:kind", async ({ params, request, cookies }) => {
    const kind = String(params.kind);
    const url = new URL(request.url);
    const cluster = url.searchParams.get("cluster") || "local";
    const selectedNamespace = url.searchParams.get("namespace");
    const clusterQuery = cluster === "local" ? "" : `cluster=${encodeURIComponent(cluster)}`;
    const scoped = (path: string, namespace?: string) => {
      const query = [clusterQuery, namespace ? `namespace=${encodeURIComponent(namespace)}` : ""].filter(Boolean).join("&");
      return `${path}${query ? `?${query}` : ""}`;
    };
    const userResponse = await fixture(request, "/users/me");
    if (!userResponse.ok) return new HttpResponse(null, { status: userResponse.status });
    const user = await userResponse.json() as User;
    const permissions = (namespace: string) => [...new Set([...(user.permissions?.["*"] ?? []), ...(user.permissions?.[namespace] ?? [])])];
    const has = (perms: string[], perm: string) => perms.includes("*") || perms.includes(perm);
    if (cookies.e2e_multicluster === "1") {
      const longNodes = cookies.e2e_long_node_names === "1";
      const remoteSite = longNodes ? "remote-location-with-a-long-registered-cluster-identifier" : "remote-demo";
      const sites = ["local", remoteSite].filter((site) => !url.searchParams.has("cluster") || site === cluster);
      const scopes = sites.map((site) => ({ cluster: site, namespace: "gameplane-games" }));
      const items = kind === "placements" ? sites.flatMap(site=>placement(user,site,"gameplane-games",[makeTemplate()])) : sites.map((site) => {
        if (kind === "inventory") return { cluster: site, name: site, stats: makeClusterStats(), view: makeClusterView({ name: site, ready: 1, total: 1,
          nodes: [{ name: longNodes ? `${site}-control-plane-with-a-long-unique-node-identifier` : site === "local" ? "gp-demo-central-control-plane" : "gp-demo-remote-control-plane", status: "Ready", cpu: { used: site === "local" ? 1 : 3, capacity: 4 }, memory: { used: 1024, capacity: 4096 } }] }) };
        const target = { cluster: site, namespace: "gameplane-games", name: kind === "servers" ? "smoke-same" : `smoke-${kind}`, uid: `${site}-${kind}-uid` };
        const resource = kind === "backups" ? makeBackup({ accessTarget:{name:"smoke-same",uid:site+"-servers-uid"},metadata: { name: target.name, namespace: target.namespace, uid:target.uid }, spec: { serverRef: { name: "smoke-same" } } })
          : kind === "schedules" ? makeSchedule({accessTarget:{name:"smoke-same",uid:site+"-servers-uid"},metadata: { name: target.name, namespace: target.namespace, uid:target.uid },spec:{serverRef:{name:"smoke-same"},schedule:"0 3 * * *"}})
          : kind === "restores" ? makeRestore({ metadata: { name: target.name, namespace: target.namespace } })
          : makeServer({ metadata: { name: target.name, namespace: target.namespace, uid: target.uid }, status: { phase: "Running" } });
        return { target, resource, permissions: ["*"], access: { canWrite: true, canControl: true, power:["wake","start","stop","restart"],
          recovery:["backups.create","schedules.create","restores.applyExisting"],canConsole: true, canDelete: true, isOwner: false, isCollaborator: false } };
      });
      return HttpResponse.json({ items, scopes, partial: false, issues: [], totalReturned: items.length });
    }
    // e2e affordance: createServer.spec.ts needs a cluster without any game
    // template, answered completely or with another cluster left out.
    if (kind === "placements" && cookies.e2e_no_templates) {
      return HttpResponse.json({ items: [], scopes: [{ cluster: "local", namespace: "gameplane-games" }], partial: cookies.e2e_no_templates === "partial", issues: [], totalReturned: 0 });
    }
    if (kind === "placements") {
      const namespacesResponse = await fixture(request, scoped("/namespaces"));
      const namespaces = namespacesResponse.ok ? (await namespacesResponse.json() as { namespaces: string[] }).namespaces : [];
      const templatesResponse = await fixture(request, scoped("/templates"));
      const templates = templatesResponse.ok ? (await templatesResponse.json() as { items: GameTemplate[] }).items : [];
      const items = namespaces.filter(ns => !selectedNamespace || ns === selectedNamespace)
        .flatMap(namespace => placement(user,cluster,namespace,templates));
      return HttpResponse.json({ items, scopes: items.map(({ cluster: site, namespace }) => ({ cluster: site, namespace })), partial: false, issues: [], totalReturned: items.length });
    }
    if (kind === "inventory") {
      const registry = await fixture(request, "/clusters");
      const registrations = registry.ok ? await registry.json() as { items: { name: string; canViewInventory?: boolean }[] } : { items: [] };
      if (!has(permissions("*"), "cluster:read") || !registrations.items.some((item) => item.name === cluster && item.canViewInventory)) return HttpResponse.json({ items: [], partial: false, issues: [], totalReturned: 0 });
      const [view, stats] = await Promise.all([fixture(request, scoped("/cluster")), fixture(request, scoped("/cluster/stats"))]);
      if (!view.ok || !stats.ok) return HttpResponse.json({ items: [], partial: true, issues: [{ cluster, code: "unavailable", message: "Inventory unavailable." }], totalReturned: 0 });
      return HttpResponse.json({ items: [{ cluster, name: cluster, view: await view.json(), stats: await stats.json() }], partial: false, issues: [], totalReturned: 1 });
    }
    if (!["servers", "backups", "schedules", "restores"].includes(kind)) return new HttpResponse(null, { status: 404 });
    const issues: FleetIssue[] = [];
    const items = new Map<string, FleetItem<Resource>>();
    let namespaces = [selectedNamespace || "gameplane-games"];
    if (kind === "servers" && !selectedNamespace) {
      const result = await fixture(request, scoped("/namespaces"));
      if (result.ok) namespaces = (await result.json() as { namespaces: string[] }).namespaces;
      else issues.push({ cluster, code: "unavailable", message: "Namespace discovery unavailable." });
    }
    const add = (resource: Resource, namespace: string, owner = false) => {
      const ns = resource.metadata.namespace || namespace;
      const perms = permissions(ns);
      const target = { cluster, namespace: ns, name: resource.metadata.name, uid: resource.metadata.uid || `${cluster}/${ns}/${resource.metadata.name}` };
      const key = `${cluster}/${ns}/${target.name}`;
      if (items.has(key)) return;
      const actions = fixtureActions(id=>has(perms,id),owner);
      const recovery = actions.filter(id=>id === "backups.create" || id === "restores.applyExisting" || id === "schedules.create" && actions.includes("backups.create"));
      const power = actions.filter(id=>id.startsWith("power.")).map(id=>id.slice(6));
      const controls = kind === "backups" ? {canDownload:actions.includes("backups.download")} : kind === "schedules" ? {
        canToggle:actions.includes("schedules.pause"),canDelete:actions.includes("schedules.delete"),
        canOpenSettings:has(perms,"servers:read") && has(perms,"servers:write") && actions.includes("schedules.view"),
      } : {};
      const restore = kind === "backups" && { canRestore: actions.includes("backups.download") && ("canRestore" in resource ? resource.canRestore === true : true) };
      items.set(key, { target, resource:{...controls,...resource,...restore,metadata:{...resource.metadata,uid:target.uid}}, permissions: perms,
        ...(kind === "servers" ? { access: { power,recovery,canWrite: has(perms, "servers:write"), canControl: !!power.length, canConsole: owner || has(perms, "servers:console"), canDelete: owner || has(perms, "*"), canViewMembers: owner || has(perms, "*"), isOwner: owner, isCollaborator: false } } : {}),
      });
    };
    for (const namespace of namespaces) {
      const response = await fixture(request, scoped(`/${kind}`, namespace));
      if (!response.ok) { issues.push({ cluster, namespace, code: "unavailable", message: `${kind} unavailable.` }); continue; }
      const list = await response.json() as { items: Resource[] };
      for (const resource of list.items) add(resource, namespace);
    }
    // The namespace-only/ownership cases explicitly override this mock list;
    // ordinary fixtures stay stable while dedicated fleet tests cover overlap.
    if (kind === "servers") {
      const response = await fixture(request, scoped("/users/me/servers"));
      if (response.ok) for (const resource of (await response.json() as { items: Resource[] }).items) add(resource, resource.metadata.namespace || "gameplane-games", true);
      else issues.push({ cluster, code: "unavailable", message: "Owned servers unavailable." });
    }
    const result: FleetResult<FleetItem<Resource>> = { items: [...items.values()], partial: issues.length > 0, issues, totalReturned: items.size };
    return HttpResponse.json(result);
  }),
];
