import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { expect, it, vi } from "vitest";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { ScopeAccess } from "./ScopeAccess";

const scope = {cluster: "west", namespace: "games", registrationUid: "reg-west", namespaceUid: "ns-games"};
const role = {assignable:true, editable:true, deletable:true, name: "match-lead", scope, permissions: ["templates:use"], selections: {"templates:use": ["template-uid"]},
  serverRoles: [{id: "referee", templateIdentity: "cs2"}]};
const prior = {...scope, namespaceUid:"old-games"};
const scopeKeys = ["scopeRoles:read", "scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete", "bindings:read", "bindings:assign", "bindings:revoke"];
const coverage = {partial: true, future: true, targets: [{...scope, server: "arena", uid: "arena-uid", userId: 39, decisions: []}],
  coverage: [{...scope, server: "arena", uid: "arena-uid", beforeRoleIds: [], afterRoleIds: ["referee"]}]};

it.each([false, undefined])("requires explicit role and assignment decisions, including for administrators (%s)", async decision => {
  fixtures(scopeKeys, true);
  server.use(
    http.get("/scope-roles", () => HttpResponse.json([
      {...role, assignable:decision, editable:decision, deletable:decision},
      {...role, name:"retired-inheritance", editable:false, deletable:false, serverRoles:[{id:"old", retired:true}]},
    ])),
    http.get("/scope-bindings", () => HttpResponse.json([
      {...scope, username:"alex", userId:39, roleName:role.name, active:true, revocable:decision},
      {...prior, username:"kim", userId:40, roleName:role.name, active:false, rebindable:decision},
    ])),
  );
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await screen.findByRole("listitem",{name:"alex"});
  await screen.findByRole("listitem",{name:role.name});
  expect(screen.getByRole("button",{name:"Create role"})).toBeVisible();
  expect(screen.queryByRole("button",{name:/^(Assign role|Rebind|Remove|Edit|Delete|Change role)$/})).toBeNull();
});

it("disallows self-appointment or removal for delegates even with the relevant duties", async () => {
  fixtures();
  server.use(http.get("/scope-bindings", () => HttpResponse.json([
    {...scope, username:"myself", userId:22, roleName:role.name, active:true, revocable:true},
  ])));
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" initialUser={22} />);
  await screen.findByRole("listitem",{name:"myself"});
  await screen.findByRole("listitem",{name:role.name});
  expect(screen.queryByRole("button",{name:/^(Assign role|Remove|Change role)$/})).toBeNull();
});

it.each([true,false])("reviews both binding identities and explicitly chooses an eligible replacement (stale %s)", async stale => {
  fixtures(scopeKeys,true);
  const old = stale ? prior : scope;
  const original = {...role, name:"previous", scope:old};
  const preview = vi.fn(), save = vi.fn();
  server.use(
    http.get("/scope-roles", ({request}) => {
      const ns = new URL(request.url).searchParams.get("namespace");
      return HttpResponse.json(ns === "*" ? [] : [role,{...role,name:"excluded",assignable:false},...(stale ? [] : [original])]);
    }),
    http.get("/scope-bindings", () => HttpResponse.json([
      {...old, userId:39, username:"alex", roleName:original.name, active:!stale, revocable:!stale, rebindable:stale},
    ])),
    http.post("/users/39/bindings/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({scope, priorScope:old, subjectId:39, remove:original, add:role, preview:"replacement"});
    }),
    http.post("/users/39/bindings", async ({request}) => {
      save(await request.json());
      return new HttpResponse(null,{status:204});
    }),
  );
  const user = userEvent.setup();
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="*" />);
  const action = await screen.findByRole("button",{name:stale ? "Rebind" : "Change role"});
  if (stale) expect(screen.queryByRole("button",{name:"Remove"})).toBeNull();
  await user.click(action);
  const review = await screen.findByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  expect(screen.getByText(/Current role.*previous/)).toBeVisible();
  await user.click(screen.getByRole("button",{name:/Role name/}));
  expect(screen.queryByRole("option",{name:"excluded"})).toBeNull();
  expect(screen.queryByRole("option",{name:"previous"})).toBeNull();
  await user.click(await screen.findByRole("option",{name:role.name}));
  await user.click(review);
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  const expected = {kind:"workload",cluster:"west",namespace:"games",operation:"assign",roleName:role.name,
    replaceRole:"previous", ...(stale ? {rebind:true} : {})};
  expect(preview).toHaveBeenCalledExactlyOnceWith(expected);
  if (stale) expect(screen.getByText(/reg-west.*old-games/)).toBeVisible();
  expect(save).not.toHaveBeenCalled();
  await user.click(confirm);
  await waitFor(() => expect(save).toHaveBeenCalledExactlyOnceWith({...expected,preview:"replacement"}));
});

it.each(["actor", "subject", "scope", "prior", "role", "proof"])("refuses a mismatched %s in a binding preview", async mismatch => {
  fixtures(scopeKeys,true);
  server.use(http.post("/users/39/bindings/preview", () => HttpResponse.json({
    actorId:mismatch === "actor" ? 23 : 22,
    subjectId:mismatch === "subject" ? 40 : 39,
    scope:mismatch === "scope" ? {...scope, namespaceUid:""} : scope,
    priorScope:mismatch === "prior" ? {...prior,registrationUid:"other"} : prior,
    remove:role, add:mismatch === "role" ? {...role,name:"other"} : role, preview:mismatch === "proof" ? "" : "stale",
  })));
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await userEvent.click(await screen.findByRole("button",{name:"Rebind"}));
  await userEvent.click(await screen.findByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
});

it.each(["actor","target","role","previous","revision"])("rejects a mismatched %s in a scope role preview", async mismatch => {
  fixtures();
  const inherited = {...role.serverRoles[0],revision:1};
  server.use(
    http.get("/scope-roles/options", () => HttpResponse.json({
      permissions:["templates:use"],selections:{"templates:use":[{id:"template-uid",name:"CS2"}]},serverRoles:[inherited],
    })),
    http.post("/scope-roles/preview", () => HttpResponse.json({
      actorId:mismatch === "actor" ? 23 : 22, scope,
      before:mismatch === "previous" ? {...role,description:"changed"} : role,
      after:{...role,
        selections:mismatch === "target" ? {"templates:use":["other"]} : role.selections,
        serverRoles:mismatch === "role" ? [] : [{...inherited,revision:mismatch === "revision" ? 2 : 1}],
      },
      assignments:0,preview:"invalid",
    })),
  );
  const user = userEvent.setup();
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games"/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.click(await screen.findByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
});

it("retains a draft through relevant option refreshes while removing unavailable selections explicitly", async () => {
  fixtures();
  let withdrawn = false, failed = false;
  const options = () => ({
    permissions:["servers:security", "templates:use"],
    selections:{
      "servers:security":[{id:"runAsGroup",name:"Run as group"}],
      "templates:use":withdrawn ? [] : [{id:"template-uid",name:"CS2"}],
    },
    serverRoles:withdrawn ? [] : [{id:"referee",name:"Match referee",revision:5}],
  });
  const preview = vi.fn();
  server.use(http.get("/scope-roles/options", () => failed
    ? HttpResponse.text("Unavailable",{status:503}) : HttpResponse.json(options())),
    http.post("/scope-roles/preview", async ({request}) => {
      const proposal = await request.json() as {description:string; permissions:string[]; selections:Record<string,string[]>};
      preview(proposal);
      return HttpResponse.json({scope,before:role,after:{...role,...proposal,serverRoles:options().serverRoles},assignments:0,preview:"initial"});
    }));
  const {client} = renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.type(await screen.findByLabelText("Description"),"work in progress");
  await user.click(screen.getByRole("checkbox",{name:"servers:security"}));
  const review = screen.getByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  await user.click(screen.getByRole("checkbox",{name:/Run as group/}));
  failed=true;
  await act(async()=>{await client.invalidateQueries({queryKey:["access","scope"]});});
  await screen.findByText(/couldn’t load the permissions/);
  expect(screen.getByRole("checkbox",{name:/Run as group/})).toBeChecked();
  expect(screen.getByRole("checkbox",{name:/Run as group/})).toBeDisabled();
  expect(review).toBeDisabled();
  failed=false;
  await user.click(screen.getByRole("button",{name:"Retry"}));
  await waitFor(()=>expect(review).toBeEnabled());
  await user.click(review);
  await screen.findByRole("button",{name:"Confirm change"});
  withdrawn = true;
  await act(async () => { await client.invalidateQueries({queryKey:["access","scope"]}); });
  expect(await screen.findByLabelText("Description")).toHaveValue("work in progress");
  const refreshed = screen.getByRole("button",{name:"Preview impact"});
  expect(refreshed).toBeDisabled();
  await user.click(screen.getByRole("checkbox",{name:/referee/}));
  await user.click(screen.getByRole("checkbox",{name:/template-uid/}));
  expect(refreshed).toBeDisabled();
  await user.click(screen.getByRole("checkbox",{name:"templates:use"}));
  expect(refreshed).toBeEnabled();
  await user.click(refreshed);
  await waitFor(() => expect(preview).toHaveBeenLastCalledWith(expect.objectContaining({
    description:"work in progress",serverRoleIds:[],permissions:["servers:security"],selections:{"servers:security":["runAsGroup"]},
  })));
});

it("locks a retained draft during transient reads and requires the current saved role before preview", async () => {
  fixtures();
  let mode = "ok";
  server.use(http.get("/scope-roles", () => mode === "offline"
    ? new HttpResponse("Offline", {status:503})
    : HttpResponse.json([mode === "changed" ? {...role,description:"Changed elsewhere"} : role])));
  const user = userEvent.setup();
  const {client} = renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games"/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.type(await screen.findByLabelText("Description"), "draft");
  const refresh = () => act(async () => { await client.invalidateQueries({queryKey:["access","scope"]}); });
  mode = "offline";
  await refresh();
  await screen.findByText(/Offline/);
  expect(screen.getByLabelText("Description")).toHaveValue("draft");
  expect(screen.getByLabelText("Description")).toBeDisabled();
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled();
  mode = "ok";
  await user.click(screen.getByRole("button",{name:"Retry"}));
  await waitFor(() => expect(screen.getByLabelText("Description")).toBeEnabled());
  expect(screen.getByLabelText("Description")).toHaveValue("draft");
  mode = "changed";
  await refresh();
  await screen.findByText(/This role changed while you were editing/);
  expect(screen.getByLabelText("Description")).toHaveValue("draft");
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled();
});

it("preserves an inherited retired role for its current holders and permits clearing that final role", async () => {
  fixtures();
  const inherited = {...role,assignable:false,serverRoles:[{id:"old-role",name:"Retired referee",retired:true}]};
  server.use(http.get("/scope-roles", () => HttpResponse.json([inherited])));
  const user = userEvent.setup();
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  const retained = await screen.findByRole("checkbox",{name:/Retired referee/});
  expect(retained).toBeChecked();
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled();
  await user.click(retained);
  expect(screen.getByText("0 roles selected")).toBeVisible();
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled();
});

it("separates duplicate role names and prospective decisions from current visible effects",async()=>{
  fixtures(scopeKeys,true);
  const roleNames = [{id:"first",name:"Observer"},{id:"second",name:"Observer"}];
  const result = {...role,serverRoles:roleNames};
  const current = coverage.targets[0];
  server.use(http.post("/users/39/bindings/preview",()=>HttpResponse.json({
    subjectId:39,scope,priorScope:prior,remove:role,add:result,preview:"review",
    targets:[current,{...current,namespace:"matches",namespaceUid:"other"},{...current,uid:"inactive",suspended:true,pendingSetup:true}],
  })));
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games"/>);
  const user=userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"Rebind"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByText("2 visible servers affected")).toBeVisible();
  expect(screen.getByText(/after reactivation and account setup/i)).toBeVisible();
  await user.click(screen.getByText(/2 server roles/));
  expect(screen.getByText(/Observer · first.*Observer · second/)).toBeVisible();
});

it("reviews exact totals, deduplicated role and template matches, future roles and unknown visibility",async()=>{
  fixtures(scopeKeys,true);
  const exact=(count:number)=>({state:"exact",count});
  const matched={templateIdentity:"verified-cs2",installations:["cs2-east","cs2-west"],matches:exact(2)};
  const summary={servers:{state:"partial",count:3},newlyVisible:{state:"unknown"},losingVisibility:exact(0),
    before:{matches:exact(0),roles:[],templates:[]},after:{matches:{state:"partial",count:3},templates:[matched],roles:[
      {id:"observer",name:"Match observer",matches:{state:"partial",count:3},templates:[matched]},
      {id:"referee",name:"Match referee",templateIdentity:"verified-cs2",matches:exact(2),templates:[matched]}]}};
  server.use(http.post("/users/39/bindings/preview",()=>HttpResponse.json({subjectId:39,scope,priorScope:prior,remove:role,add:role,...coverage,counts:summary,preview:"review"})));
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games"/>);
  const user=userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"Rebind"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByText(/Servers in the reviewed scope.*At least 3/)).toBeVisible();
  expect(screen.getByText(/Servers newly visible to an assignee.*Unknown/)).toBeVisible();
  expect(screen.getByText(/Distinct matching servers.*At least 3/)).toBeVisible();
  expect(screen.getByText(/Match referee.*2$/)).toBeVisible();
  expect(screen.getAllByText(/cs2-east, cs2-west.*verified-cs2.*2$/).length).toBeGreaterThan(0);
  expect(screen.getByText("No inherited server roles")).toBeVisible();
  expect(screen.getByText(/All future servers in this scope/)).toBeVisible();
  expect(screen.getByText(/Future servers inherit this role only when their effective template matches verified-cs2/)).toBeVisible();
  expect(screen.getByText(/Other games receive no access from this role/)).toBeVisible();
});

function fixtures(keys = scopeKeys, primaryAdmin=false) {
  server.use(
    http.get("/users/me", () => HttpResponse.json({id: 22, role: primaryAdmin ? "admin":"lead", permissionsByCluster: primaryAdmin ? {"*":{"*":["*"]}} : {west: {games: keys}}})),
    http.get("/scope-roles", () => HttpResponse.json([role])),
    http.get("/scope-roles/options", () => HttpResponse.json({permissions: ["templates:use"], selections: {
      "templates:use": [{id: "template-uid", name: "CS2", namespace: "games"}]}, serverRoles: [{id: "referee", name: "Match referee", templateIdentity: "cs2"}]})),
    http.get("/scope-bindings", () => HttpResponse.json([{...prior, username: "alex", userId: 39, roleName: "match-lead", active: false, rebindable:primaryAdmin}])),
  );
}

it("filters definitions by declaration scope or inherited role source and searches their contents", async () => {
  fixtures(["scopeRoles:read"]);
  const inherited = {id:"template-811", name:"Survival moderator", templateIdentity:"installation:registration/template-uid"};
  const options = vi.fn();
  server.use(http.get("/scope-roles/options", () => { options(); return HttpResponse.json({permissions:[],serverRoles:[]}); }),
    http.get("/scope-roles", () => HttpResponse.json([
      {...role, name:"match-staff", serverRoles:[inherited]},
      {...role, name:"night-shift", scope:{...scope, namespace:"*"}, serverRoles:[{id:"shift-lead",name:"Shift lead"}]},
      {name:"support", permissions:["servers:inventory"], serverRoles:[{id:"viewer",name:"Viewer"}]},
    ])));
  const user = userEvent.setup();
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  const search = await screen.findByRole("searchbox", {name:"Search roles"});
  await user.type(search, "survival");
  expect(screen.getByRole("listitem", {name:"match-staff"})).toBeVisible();
  expect(screen.queryByRole("listitem", {name:"night-shift"})).toBeNull();
  await user.clear(search);
  await user.click(screen.getByRole("button", {name:/Role source/}));
  await user.click(await screen.findByRole("option", {name:"Cluster roles"}));
  expect(screen.getByRole("listitem", {name:"night-shift"})).toBeVisible();
  expect(screen.queryByRole("listitem", {name:"match-staff"})).toBeNull();
  await user.click(screen.getByRole("button", {name:/Role source/}));
  await user.click(await screen.findByRole("option", {name:"Inherits template roles"}));
  expect(screen.getByRole("listitem", {name:"match-staff"})).toBeVisible();
  expect(screen.queryByRole("listitem", {name:"support"})).toBeNull();
  await user.type(search,"no match");
  expect(screen.getByText("No roles match your search and source.")).toBeVisible();
  expect(options).not.toHaveBeenCalled();
});

it("keeps filtered inherited role selections in the preview and searches readable template names", async () => {
  fixtures();
  const viewer = {id:"viewer", name:"Viewer"};
  const moderator = {id:"template-811", name:"Survival moderator", templateIdentity:"installation:registration/template-uid"};
  const lead = {id:"shift-lead", name:"Shift lead"};
  const proposed = vi.fn();
  server.use(http.get("/scope-roles", () => HttpResponse.json([{...role, serverRoles:[viewer, moderator]}])),
    http.get("/scope-roles/options", () => HttpResponse.json({
      permissions:["templates:use"], selections:{"templates:use":[{id:"template-uid",name:"CS2"}]}, serverRoles:[viewer, lead, {...moderator, templateName:"Lakefront Survival"}],
    })),
    http.post("/scope-roles/preview", async ({request}) => {
      proposed(await request.json());
      return HttpResponse.json({scope, before:{...role, serverRoles:[viewer,moderator]},
        after:{...role, serverRoles:[viewer,moderator,lead]}, assignments:0, preview:"review"});
    }));
  const user = userEvent.setup();
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await user.click(await screen.findByRole("button", {name:"Edit"}));
  await screen.findByRole("checkbox", {name:"Viewer"});
  expect(screen.getByText("2 roles selected")).toBeVisible();
  const filter = () => screen.getByRole("button", {name:/Role source/});
  await user.click(filter());
  await user.click(await screen.findByRole("option", {name:"Custom roles"}));
  expect(screen.queryByRole("checkbox", {name:"Viewer"})).toBeNull();
  await user.click(screen.getByRole("checkbox", {name:"Shift lead"}));
  await user.click(filter());
  await user.click(await screen.findByRole("option", {name:"Template roles"}));
  await user.type(screen.getByRole("searchbox", {name:"Search roles"}), "lakefront");
  expect(screen.getByRole("checkbox", {name:/Survival moderator/})).toBeChecked();
  expect(screen.getByText("Lakefront Survival")).toBeVisible();
  expect(screen.queryByText(moderator.templateIdentity)).toBeNull();
  expect(screen.getByText("3 roles selected")).toBeVisible();
  await user.click(screen.getByRole("button", {name:"Preview impact"}));
  await waitFor(() => expect(proposed).toHaveBeenCalledWith(expect.objectContaining({serverRoleIds:["viewer","template-811","shift-lead"]})));
});

it("stops polling a refused read, keeps the other section and retries on request", async () => {
  fixtures();
  const bindings = vi.fn(() => new HttpResponse(null, { status: 403 }));
  const options = vi.fn(() => HttpResponse.json({ permissions: [], serverRoles: [] }));
  server.use(http.get("/scope-bindings", bindings), http.get("/scope-roles/options", options));
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
    expect(await screen.findByRole("alert")).toHaveTextContent(/role assignments/);
    expect(await screen.findByText("match-lead")).toBeVisible();
    await act(async () => { await vi.advanceTimersByTimeAsync(30_001); });
    expect(bindings).toHaveBeenCalledTimes(1);
    expect(options).not.toHaveBeenCalled();
    bindings.mockImplementation(() => HttpResponse.json([]));
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No role assignments in this scope.")).toBeVisible();
    expect(bindings).toHaveBeenCalledTimes(2);
  } finally {
    vi.useRealTimers();
  }
});

it("reports an unavailable workload identity without a count or a usable confirmation",async()=>{
  fixtures(scopeKeys,true);
  server.use(http.post("/users/39/bindings/preview",()=>HttpResponse.json({status:503,detail:"Unavailable",args:{scopeInventory:"unknown"},counts:{servers:{state:"unknown"}}},{status:503,headers:{"Content-Type":"application/problem+json"}})));
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games"/>);
  const user=userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"Rebind"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("alert")).toHaveTextContent(/Current server counts are unknown/);
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  expect(screen.queryByText(/0 visible servers affected/)).toBeNull();
});

it("keeps unrelated duties editable when the remote registration cannot read destination choices", async () => {
  fixtures();
  server.use(http.get("/scope-roles/options", () => HttpResponse.json({
    permissions: ["servers:inventory", "destinations:use"], unavailableSelections: ["destinations:use"], serverRoles: [],
  })));
  const user = userEvent.setup();
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await user.click(await screen.findByRole("button", { name: "Create role" }));
  await user.type(await screen.findByLabelText("Role name"), "inventory-reader");
  expect(screen.getByText(/cluster connection can’t read the choices/i)).toHaveTextContent(/destinations:use/);
  await user.click(screen.getByRole("checkbox", { name: "servers:inventory" }));
  expect(screen.getByRole("button", { name: "Preview impact" })).toBeEnabled();
  await user.click(screen.getByRole("checkbox", { name: "destinations:use" }));
  expect(screen.getByRole("button", { name: "Preview impact" })).toBeDisabled();
});

it.each(["create", "edit", "delete"] as const)("reviews the affected assignments and exact scope for a role %s", async (operation) => {
  fixtures();
  const user = userEvent.setup();
  const saved = vi.fn();
  const proposed = vi.fn();
  server.use(
    http.post("/scope-roles/preview", async ({request}) => {
      expect(new URL(request.url).searchParams.get("namespace")).toBe("games");
      expect(new URL(request.url).searchParams.get("cluster")).toBe("west");
      proposed(await request.json());
      return HttpResponse.json({scope, before: operation === "create" ? undefined : role,
        after: operation === "delete" ? undefined : operation === "create"
          ? {...role, name:"match-coverage",description:"League officials"} : {...role,serverRoles:[]},
        assignments: 0, ...coverage, preview: "scope-review"});
    }),
    http.post("/scope-roles", async ({request}) => { saved(await request.json()); return new HttpResponse(null, {status: 201}); }),
    http.put("/scope-roles/match-lead", async ({request}) => { saved(await request.json()); return new HttpResponse(null, {status: 204}); }),
    http.delete("/scope-roles/match-lead", ({request}) => { saved(new URL(request.url).searchParams.get("preview")); return new HttpResponse(null, {status: 204}); }),
  );
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  const buttonName = {create: "Create role", edit: "Edit", delete: "Delete"}[operation];
  await user.click(await screen.findByRole("button", {name: buttonName}));
  await screen.findByRole("button", {name: "Preview impact"});
  if (operation === "create") {
    expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
    await user.type(screen.getByLabelText("Role name"), "match-coverage");
    await user.type(screen.getByLabelText("Description"), "League officials");
    await user.click(screen.getByRole("checkbox", {name: "templates:use"}));
    await user.click(screen.getByRole("checkbox", {name: /CS2.*template-uid/}));
    await user.click(screen.getByRole("checkbox", {name: /Match referee/}));
  } else if (operation === "edit") {
    await user.click(screen.getByRole("checkbox", {name: /Match referee/}));
  }
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(/1 visible server affected/)).toBeInTheDocument();
  expect(screen.getByText(/matching future servers/)).toBeInTheDocument();
  expect(screen.getByText(/Some workload scopes are unavailable/)).toBeInTheDocument();
  expect(proposed).toHaveBeenCalledWith(operation === "delete" ? {operation,name:"match-lead"} :
    expect.objectContaining({operation, name: operation === "create" ? "match-coverage" : "match-lead",
    serverRoleIds: operation === "edit" ? [] : ["referee"], selections: {"templates:use": ["template-uid"]}}));
  expect(saved).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(saved).toHaveBeenCalledWith(operation === "delete" ? "scope-review" : expect.objectContaining({operation, preview: "scope-review"})));
});

it("offers only the permitted binding actions and asks for a preview before rebinding a replaced namespace", async () => {
  fixtures(scopeKeys,true);
  const user = userEvent.setup();
  const save = vi.fn();
  server.use(
    http.post("/users/39/bindings/preview", async ({request}) => {
      expect(await request.json()).toMatchObject({kind: "workload", roleName: "match-lead", rebind: true, namespace: "games", cluster: "west"});
      return HttpResponse.json({subjectId:39, scope, priorScope:prior, ...coverage, remove: role, add: role, preview: "rebind-proof"});
    }),
    http.post("/users/39/bindings", async ({request}) => { save(await request.json()); return new HttpResponse(null, {status: 204}); }),
  );
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await user.click(await screen.findByRole("button", {name: "Assign role"}));
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
  await user.type(screen.getByRole("combobox", {name: "Exact username"}), "alex");
  await user.click(screen.getByRole("button", {name: /Role name/}));
  await user.click(await screen.findByRole("option", {name: "match-lead"}));
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
  await user.clear(screen.getByRole("combobox", {name: "Exact username"}));
  await user.type(screen.getByRole("combobox", {name: "Exact username"}), "guest");
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeEnabled();
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await user.click(await screen.findByRole("button", {name: "Rebind"}));
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(/reg-west.*ns-games/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(save).toHaveBeenCalledWith(expect.objectContaining({rebind: true, preview: "rebind-proof"})));
  await user.click(await screen.findByRole("button", {name: /Access scope/}));
  await user.click(await screen.findByRole("option", {name:"Whole cluster"}));
  await user.click(await screen.findByRole("button", {name: /Access scope/}));
  await user.click(await screen.findByRole("option", {name:"games"}));
  expect(await screen.findByRole("button", {name: "Rebind"})).toBeInTheDocument();
});

it("lets a scoped reader inspect roles without opening assignment or authoring controls", async () => {
  fixtures(["bindings:read", "scopeRoles:read"]);
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  expect(await screen.findByText("alex")).toBeInTheDocument();
  expect(screen.getByRole("heading", {name: "Role definitions"})).toBeInTheDocument();
  for (const name of ["Edit", "Create role", "Rebind", "Assign role", "Remove", "Delete"]) {
    expect(within(document.body).queryByRole("button", {name})).toBeNull();
  }
});

it.each([true, false])("assigns to the reviewed account with account lookup permission %s", async (lookup) => {
  fixtures(scopeKeys, lookup);
  const user = userEvent.setup();
  const resolve = vi.fn();
  const save = vi.fn();
  server.use(
    http.get("/scope-bindings", () => HttpResponse.json([])),
    http.get("/users/lookup", ({request}) => {
      const query = new URL(request.url).searchParams;
      resolve(query.get("username"), query.get("cluster"));
      return HttpResponse.json({id: 39, username: "alex"});
    }),
    http.post("/users/39/bindings/preview", async ({request}) => {
      expect(await request.json()).toMatchObject({operation: "assign", roleName: role.name, cluster: "west", namespace: "games"});
      return HttpResponse.json({subjectId:39, scope, add: role, preview: "assigned-to-alex"});
    }),
    http.post("/users/39/bindings", async ({request}) => {
      save(await request.json());
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await user.click(await screen.findByRole("button", {name: "Assign role"}));
  await user.type(screen.getByLabelText(lookup ? "Exact username" : "Account ID"), lookup ? "alex" : "39");
  await user.click(screen.getByRole("button", {name: /Role name/}));
  await user.click(await screen.findByRole("option", {name: role.name}));
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(lookup ? /alex.*match-lead/ : /#39.*match-lead/)).toBeVisible();
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(save).toHaveBeenCalledWith(expect.objectContaining({preview: "assigned-to-alex"})));
  if (lookup) expect(resolve).toHaveBeenCalledWith("alex", null);
  expect(resolve).toHaveBeenCalledTimes(lookup ? 1 : 0);
});

it("polls the open scope, keeps an unchanged review and closes it when the author loses edit", async () => {
  fixtures();
  let duties = [...scopeKeys];
  let reads = 0;
  const save = vi.fn();
  server.use(
    http.get("/scope-bindings", () => HttpResponse.json([
      {...scope, username:"reviewed-person", userId:39, roleName:role.name,active:true},
    ])),
    http.get("/users/me", () => {
      reads++;
      return HttpResponse.json({ id: 22, role: "lead", permissionsByCluster: { west: { games: duties } } });
    }),
    http.post("/scope-roles/preview", () =>
      HttpResponse.json({
        scope,
        before: role,
        after: role,
        assignments: 1,
        assignees: [{ userId: 39, scope }],
        ...coverage,
        preview: "same-proof",
      }),
    ),
    http.put("/scope-roles/match-lead", () => {
      save();
      return new HttpResponse(null, { status: 204 });
    }),
  );
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    const user = userEvent.setup();
    renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.click(await screen.findByRole("button", { name: "Preview impact" }));
    expect(await screen.findByRole("button", { name: "Confirm change" })).toBeEnabled();
    expect(screen.getByText(/reviewed-person.*west.*games/)).toBeVisible();
    duties = duties.filter((d) => d !== "bindings:assign");
    const before = reads;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_001);
    });
    await waitFor(() => expect(reads).toBeGreaterThan(before));
    expect(screen.getByRole("button", { name: "Confirm change" })).toBeEnabled();
    duties = duties.filter((d) => d !== "scopeRoles:edit");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_001);
    });
    expect(await screen.findByRole("button", { name: "Create role" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(save).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
  }
});

it("drops an obsolete assignment review and redacts cached rows after an unsuccessful scope refresh", async () => {
  fixtures();
  let changed = false,
    denied = false;
  server.use(
    http.get("/scope-roles", () =>
      denied
        ? new HttpResponse(null, { status: 403 })
        : HttpResponse.json([{ ...role, description: changed ? "Revised duties" : "Initial duties" }]),
    ),
    http.get("/scope-bindings", () =>
      denied
        ? new HttpResponse(null, { status: 403 })
        : HttpResponse.json([{ ...scope, username: "alex", userId: 39, roleName: role.name, active: true, revocable:true }]),
    ),
    http.post("/users/39/bindings/preview", () =>
      HttpResponse.json({ subjectId:39, scope, priorScope:scope, remove: role, ...coverage, preview: "previous" }),
    ),
  );
  const { client } = renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Remove" }));
  await user.click(screen.getByRole("button", { name: "Preview impact" }));
  expect(await screen.findByRole("button", { name: "Confirm change" })).toBeEnabled();
  changed = true;
  await act(async () => {
    await client.invalidateQueries({ queryKey: ["access", "scope"] });
  });
  expect(await screen.findByRole("button", { name: "Preview impact" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Preview impact" }));
  expect(await screen.findByRole("button", { name: "Confirm change" })).toBeEnabled();
  denied = true;
  await act(async () => {
    await client.invalidateQueries({ queryKey: ["access", "scope"] });
  });
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByText("alex")).toBeNull();
  expect(screen.queryByText(role.name)).toBeNull();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Assign role" })).toBeNull();
});

it("rejects a changed assignment count and drops a reviewed role when a different person holds it", async () => {
  fixtures();
  let account = 39, assignments = 2, reviewed = 40;
  let placement = scope;
  server.use(
    http.get("/scope-bindings", () => HttpResponse.json([
      {...scope, username:"account-" + account, userId:account, roleName:role.name, active:true},
    ])),
    http.post("/scope-roles/preview", () => HttpResponse.json({
      scope, before:role, after:role, assignments, assignees:[{userId:reviewed,scope:placement}], preview:"proof",
    })),
  );
  const {client} = renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games"/>);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.click(await screen.findByRole("button",{name:"Preview impact"}));
  await screen.findByRole("alert");
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  assignments = 1;
  // The count still matches when an account is replaced or a scope
  // is recreated between the list and preview requests.
  async function expectChangedAssignment() {
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    await screen.findByRole("alert");
    expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  }
  await expectChangedAssignment();
  reviewed = 39;
  placement = {...scope, namespaceUid:"replacement"};
  await expectChangedAssignment();
  placement = scope;
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await screen.findByRole("button",{name:"Confirm change"});
  expect(screen.getByText(/account-39.*west.*games/)).toBeVisible();
  account = 40;
  await act(async () => {await client.invalidateQueries({queryKey:["access","scope"]});});
  await screen.findByRole("button",{name:"Preview impact"});
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  expect(screen.queryByText(/account-39/)).toBeNull();
});

it.each(["scope-roles", "scope-bindings"])("keeps input but requires a new preview after a temporary %s failure", async source => {
  fixtures();
  let status = 200;
  const preview = vi.fn();
  server.use(
    http.get("/scope-bindings", () => HttpResponse.json([])),
    http.post("/users/39/bindings/preview", () => {
      preview();
      return HttpResponse.json({subjectId: 39, scope, add: role, preview: "reviewed"});
    }),
  );
  server.use(http.get("/" + source, () => status === 200
    ? HttpResponse.json(source === "scope-roles" ? [role] : [])
    : new HttpResponse("internal-role-response", {status})));
  const user = userEvent.setup();
  const {client} = renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  const refresh = () => act(async () => { await client.invalidateQueries({queryKey: ["access", "scope"]}); });
  await user.click(await screen.findByRole("button", {name: "Assign role"}));
  await user.type(screen.getByLabelText("Account ID"), "39");
  await user.click(screen.getByRole("button", {name: /Role name/}));
  await user.click(await screen.findByRole("option", {name: role.name}));
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await screen.findByRole("button", {name: "Confirm change"});

  status = 503;
  await refresh();
  expect(await screen.findByRole("alert")).toHaveTextContent("Access details are unavailable.");
  expect(screen.queryByText(/internal-role-response/)).toBeNull();
  expect(screen.queryByText(/match-lead/)).toBeNull();
  expect(screen.queryByRole("button", {name: /Preview impact|Confirm change|Assign role/})).toBeNull();
  status = 200;
  await user.click(screen.getByRole("button", {name: "Retry"}));
  expect(await screen.findByLabelText("Account ID")).toHaveValue(39);
  expect(screen.queryByRole("button", {name: "Confirm change"})).toBeNull();
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeEnabled();
  expect(preview).toHaveBeenCalledTimes(1);

  status = 403;
  await refresh();
  await screen.findByRole("alert");
  expect(screen.queryByLabelText("Account ID")).toBeNull();
  status = 200;
  await user.click(screen.getByRole("button", {name: "Retry"}));
  await user.click(await screen.findByRole("button", {name: "Assign role"}));
  expect(screen.getByLabelText("Account ID")).toHaveValue(null);
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
});

it("does not treat a failed assignment count as zero while editing a role", async () => {
  fixtures();
  let offline = false;
  server.use(http.get("/scope-bindings", () => offline
    ? new HttpResponse("Offline", {status: 503}) : HttpResponse.json([])));
  const user = userEvent.setup();
  const {client} = renderWithQuery(<ScopeAccess cluster="west" initialNamespace="games" />);
  await user.click(await screen.findByRole("button", {name: "Edit"}));
  await user.type(await screen.findByLabelText("Description"), "night shift");
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeEnabled();
  offline = true;
  await act(async () => {await client.invalidateQueries({queryKey: ["access", "scope"]});});
  await screen.findByRole("alert");
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
  expect(screen.getByLabelText("Description")).toBeDisabled();
  offline = false;
  await user.click(screen.getByRole("button", {name: "Retry"}));
  await waitFor(() => expect(screen.getByRole("button", {name: "Preview impact"})).toBeEnabled());
  expect(screen.getByLabelText("Description")).toHaveValue("night shift");
});
