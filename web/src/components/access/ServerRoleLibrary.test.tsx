import { expect,it,vi } from "vitest";
import {act,screen,within,waitFor} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {http,HttpResponse} from "msw";
import {server} from "@/test/server";
import {renderWithQuery} from "@/test/render";
import {ServerRoleLibrary} from "./ServerRoleLibrary";
import type { Grant } from "@/lib/serverAccess";

const observer={id:"observer",name:"Observer",grants:[{action:"server.view"}],retired:false,revision:1};
const base={...observer,id:"viewer",name:"Viewer"};
const referee={...observer,id:"referee",name:"Match referee",grants:[],templateIdentity:"trusted-cs2"};

it("combines source and permission search and keeps template roles read-only", async () => {
  const user = userEvent.setup();
  server.use(http.get("/access/roles", () => HttpResponse.json({roles:[base,observer,referee],actions:[],
    roleTemplateGrants:{referee:[{action:"power.restart"}]}})));
  renderWithQuery(<ServerRoleLibrary />);
  const search = await screen.findByRole("searchbox",{name:"Search roles"});
  await user.type(search,"restart");
  expect(screen.getByRole("heading",{name:"Match referee"})).toBeVisible();
  expect(screen.queryByRole("heading",{name:"Observer"})).toBeNull();
  await user.click(screen.getByRole("button",{name:/Role source/}));
  await user.click(await screen.findByRole("option",{name:"Custom roles"}));
  expect(screen.getByText("No roles match your search and source.")).toBeVisible();
  await user.clear(search);
  expect(screen.getByRole("heading",{name:"Observer"})).toBeVisible();
  expect(screen.queryByRole("heading",{name:"Match referee"})).toBeNull();
});

it("keeps two published permissions independent of each other and their canonical action", async () => {
  const user = userEvent.setup();
  const grant = (id: string) => ({
    action: "actions.run",
    selectors: [{actionId: id, template: "trusted-cs2", definition: id + "-v1"}],
    templatePermission: {template: "trusted-cs2", id, definition: id + "-v1"},
  });
  const pause = grant("pause"), resume = grant("resume"), withdrawn = grant("old");
  const role = {...observer, grants: [pause, withdrawn]};
  let proposed: unknown;
  server.use(
    http.get("/access/roles", () => HttpResponse.json({roles: [role], actions: [{id: "actions.run"}], templateGrants: [pause, resume]})),
    http.post("/access/roles/observer/preview", async ({request}) => {
      proposed = await request.json();
      return HttpResponse.json({preview: "reviewed", impact: {before: role,
        after: {...role,revision:2,grants:(proposed as {grants:Grant[]}).grants}, references: [], targets: []}});
    }),
  );
  renderWithQuery(<ServerRoleLibrary />);
  await user.click(await screen.findByRole("button", {name: "Edit"}));
  const common = screen.getByRole("checkbox", {name: "Run named commands"});
  expect(common).not.toBeChecked();
  await user.click(common);
  await user.click(screen.getByRole("checkbox", {name: /trusted-cs2 \/ resume/}));
  await user.click(screen.getByRole("checkbox", {name: /trusted-cs2 \/ pause/}));
  await user.click(screen.getByRole("checkbox", {name: /This definition is no longer published/}));
  expect(common).toBeChecked();
  expect(screen.getByRole("checkbox", {name: /trusted-cs2 \/ resume/})).toBeChecked();
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await screen.findByRole("button", {name: "Confirm change"});
  expect(proposed).toEqual({operation: "edit", name: role.name, grants: [{action: "actions.run"}, resume]});
});

it("saves an exact field and a named game command after previewing a new reusable role", async () => {
  const user = userEvent.setup();
  const saved = vi.fn();
  const actions = [{id: "settings.general.view", selectorKind: "field"}, {id: "actions.run", selectorKind: "action"}, {id: "power.restart"}];
  let previewed: unknown;
  server.use(
    http.get("/access/roles", () => HttpResponse.json({roles: [base], actions})),
    http.post("/access/roles/game-lead/preview", async ({request}) => {
      previewed = await request.json();
      return HttpResponse.json({preview: "exact-role", impact: {before: null,
        after: {...observer, id:"game-lead", name:"Game lead",grants:(previewed as {grants:Grant[]}).grants},
        references: [], targets: [], partial: false, future: false}});
    }),
    http.put("/access/roles/game-lead", async ({request}) => { saved(await request.json()); return HttpResponse.json({}); }),
  );
  renderWithQuery(<ServerRoleLibrary />);
  await user.click(await screen.findByRole("button", {name: "Create role"}));
  await user.type(screen.getByLabelText("Role ID"), "game-lead");
  await user.type(screen.getByLabelText("Role name"), "Game lead");
  await user.click(screen.getByLabelText("Restart server"));
  await user.click(screen.getByLabelText("Restart server"));
  await user.click(screen.getByLabelText("View general settings"));
  await user.click(screen.getByRole("button", {name: "Add selector"}));
  await user.type(screen.getByLabelText("Field", {exact: true}), "description");
  await user.type(screen.getByLabelText("Find an action"), "actions.run");
  await user.click(screen.getByLabelText("Run named commands"));
  await user.click(screen.getByRole("button", {name: "Add selector"}));
  await user.type(screen.getByLabelText("Game action ID"), "pause");
  await user.type(screen.getByLabelText("Template identity"), "cs2");
  await user.type(screen.getByLabelText("Definition"), "definition-7");
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await screen.findByRole("button", {name: "Confirm change"});
  const body = {operation: "create", name: "Game lead", grants: [
    {action: "settings.general.view", selectors: [{field: "description"}]},
    {action: "actions.run", selectors: [{actionId: "pause", template: "cs2", definition: "definition-7"}]},
  ]};
  expect(previewed).toEqual(body);
  expect(saved).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(saved).toHaveBeenCalledWith({...body, preview: "exact-role"}));
});

it("distinguishes permanent and template-managed roles while previewing retirement of a live custom role", async()=>{
  const user=userEvent.setup(),save=vi.fn();
  let retired=false;
  const pause = {action:"actions.run", selectors:[{actionId:"pause",template:"trusted-cs2",definition:"pause-v1"}],
    templatePermission:{template:"trusted-cs2",id:"pause",definition:"pause-v1"}};
  server.use(
    http.get("/access/roles",()=>HttpResponse.json({roles:[base,{...observer,retired},referee],actions:[{id:"server.view"}],
      roleTemplateGrants:{viewer:[pause],referee:[pause]}})),
    http.post("/access/roles/observer/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"retire"});
      return HttpResponse.json({preview:"rev-2",impact:{directAssignments:5,coveredServers:{state:"partial",count:3},coveredAssignees:{state:"unknown"},before:observer,after:{...observer,revision:2,retired:true},references:[
        {scopeRole:"game-lead",cluster:"west",namespace:"games",userId:21},
        {cluster:"east",namespace:"games",server:"match",serverUid:"east-match",registrationUid:"east-reg",namespaceUid:"east-ns",userId:21},
        {cluster:"west",namespace:"games",server:"match",serverUid:"west-match",userId:21},
      ],future:true,partial:true,targets:[{cluster:"west",namespace:"games",server:"match",uid:"west-match",userId:21,pendingSetup:true,decisions:[{before:{request:{action:"server.view"},status:"permitted"},after:{request:{action:"server.view"},status:"permitted",grants:[{kind:"direct",id:"independent"}]}}]}]}});
    }),
    http.put("/access/roles/observer",async({request})=>{save(await request.json());retired=true;return HttpResponse.json({});}),
  );
  renderWithQuery(<ServerRoleLibrary/>);
  const permanent = await screen.findByRole("region", {name: "Built-in server roles"});
  const custom = screen.getByRole("region", {name: "Custom roles"});
  const template = screen.getByRole("region", {name: "Template roles"});
  const shipped=within(permanent).getByRole("heading",{name:"Viewer"}).closest("article")!;
  expect(within(shipped).getByText("Grants include View server.")).toBeVisible();
  await user.click(within(shipped).getByText("2 actions"));
  expect(within(shipped).getByRole("heading", {name:"From approved templates"})).toBeVisible();
  expect(within(shipped).getByRole("button",{name:"Edit"})).toBeInTheDocument();
  expect(within(shipped).queryByRole("button",{name:"Retire"})).toBeNull();
  expect(within(shipped).queryByRole("button",{name:"Delete"})).toBeNull();
  const qualified=within(template).getByRole("heading",{name:"Match referee"}).closest("article")!;
  expect(within(custom).getByText("Panel-created")).toBeVisible();
  expect(within(qualified).getByText("Template role")).toBeVisible();
  expect(within(qualified).getByText(/on matching servers.*pause/i)).toBeVisible();
  expect(within(qualified).getByText("trusted-cs2")).not.toBeVisible();
  await user.click(within(qualified).getByText("1 action"));
  expect(within(qualified).getByText("trusted-cs2",{selector:"dd"})).toBeVisible();
  expect(within(qualified).getByText("referee")).toBeVisible();
  expect(within(qualified).queryByRole("button",{name:/^(edit|retire|delete)$/i})).toBeNull();
  expect(within(qualified).getByRole("searchbox",{name:"Find an action"})).toBeVisible();
  await user.click(screen.getByRole("button",{name:"Retire"}));
  expect(screen.getByText(/People who already have it keep their access/)).toBeVisible();
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const assignments = await screen.findByRole("list", {name:"Affected assignments"});
  const [inherited, east, west] = within(assignments).getAllByRole("listitem");
  expect(within(inherited).getByText("game-lead")).toBeVisible();
  expect(within(inherited).getByText("west · games")).toBeVisible();
  expect(within(inherited).getByText("#21")).toBeVisible();
  expect(within(east).getByText("match")).toBeVisible();
  expect(within(west).getByText("match")).toBeVisible();
  expect(within(east).getByText("east · games")).toBeVisible();
  await user.click(within(east).getByText("Server identity"));
  for (const identifier of ["east-match", "east-reg", "east-ns"]) {
    expect(within(east).getByText(identifier)).toBeVisible();
  }
  expect(within(west).getByText("west-match")).not.toBeVisible();
  expect(screen.getByText("Direct assignments").nextElementSibling).toHaveTextContent("5");
  expect(screen.getByText("Servers covered by this role").nextElementSibling).toHaveTextContent("At least 3");
  expect(screen.getByText("People covered by this role").nextElementSibling).toHaveTextContent("Unknown");
  expect(screen.getByText(/direct.*independent/)).toBeInTheDocument();
  expect(screen.getByText(/after account setup/i)).toBeVisible();
  expect(screen.getByText(/matching future servers/)).toBeInTheDocument();
  expect(screen.getByText("Some workload scopes are unavailable.")).toBeInTheDocument();
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenCalledWith({operation:"retire",preview:"rev-2"}));
  await screen.findByRole("heading",{name:"Server Role Library"});
  const saved=screen.getByRole("heading",{name:"Observer"}).closest("article")!;
  expect(within(saved).getByText(/Retired/)).toBeInTheDocument();
  expect(within(saved).queryByRole("button",{name:"Retire"})).toBeNull();
  expect(within(saved).getByRole("button",{name:"Edit"})).toBeEnabled();
});

it("requires a fresh review after a new reference prevents deleting a retired role",async()=>{
  const user=userEvent.setup(), saved=vi.fn();
  let conflict=true, deleted=false, reviewed=0;
  server.use(
    http.get("/access/roles",()=>HttpResponse.json({roles:deleted?[]:[{...observer,retired:true,deletable:true}],actions:[]})),
    http.post("/access/roles/observer/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"delete"});
      return HttpResponse.json({preview:"receipt-"+(++reviewed),impact:{before:{...observer,retired:true},after:null,references:[],targets:[],partial:false,future:false}});
    }),
    http.put("/access/roles/observer",async({request})=>{
      saved(await request.json());
      if(conflict) return HttpResponse.json({detail:"Role is referenced"},{status:409});
      deleted=true; return HttpResponse.json({});
    }),
  );
  renderWithQuery(<ServerRoleLibrary/>);
  await user.click(await screen.findByRole("button",{name:"Delete"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await screen.findByRole("alert");
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  conflict=false;
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(saved.mock.calls.map(([body])=>body)).toEqual([
    {operation:"delete",preview:"receipt-1"},{operation:"delete",preview:"receipt-2"},
  ]));
  await screen.findByRole("heading",{name:"Server Role Library"});
  expect(screen.queryByRole("heading",{name:"Observer"})).toBeNull();
});

it("checks primary authority before listing and withdraws open deletion when a reference appears",async()=>{
  const listed=vi.fn(),user=userEvent.setup();
  let admin=false,deletable=true;
  server.use(
    http.get("/users/me",()=>HttpResponse.json({id:22,permissions:{"*":admin ? ["*"] : ["roles:manage"]}})),
    http.get("/access/roles",()=>{listed();return HttpResponse.json({roles:[{...observer,deletable}],actions:[]});}),
  );
  const {client}=renderWithQuery(<ServerRoleLibrary/>);
  await waitFor(()=>expect(client.getQueryData(["me"])).toBeTruthy());
  expect(listed).not.toHaveBeenCalled();
  admin=true;
  await act(async()=>{await client.invalidateQueries({queryKey:["me"]});});
  await user.click(await screen.findByRole("button",{name:"Delete"}));
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeVisible();
  deletable=false;
  await act(async()=>{await client.invalidateQueries({queryKey:["access"]});});
  expect(await screen.findByRole("heading",{name:"Server Role Library"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"Delete"})).toBeNull();
  await user.click(screen.getByRole("button",{name:"Edit"}));
  admin=false;
  await act(async()=>{await client.invalidateQueries({queryKey:["me"]});});
  await waitFor(()=>expect(screen.queryByText("Observer")).toBeNull());
});

it.each(["proof","revision","prior","subject","grant","name"])("does not confirm a mismatched %s in a shared role review",async mismatch=>{
  const user=userEvent.setup();
  const before=mismatch==="prior" ? {...observer,name:"Renamed"} : observer;
  const after={...observer,revision:mismatch==="revision" ? 5 : 2};
  if (mismatch==="subject") after.id="other";
  if (mismatch==="grant") after.grants=[];
  if (mismatch==="name") after.name="Other";
  server.use(
    http.get("/access/roles",()=>HttpResponse.json({roles:[observer],actions:[{id:"server.view"}]})),
    http.post("/access/roles/observer/preview",()=>HttpResponse.json({preview:mismatch==="proof" ? "" : "token",
      impact:{before,after,references:[],targets:[]}})),
  );
  renderWithQuery(<ServerRoleLibrary/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
});

it("keeps a narrower draft on transient failure and invalidates confirmation if a selected definition disappears",async()=>{
  const user=userEvent.setup();
  const templateGrant={action:"power.start",templatePermission:{template:"trusted",id:"start",definition:"v1"}};
  let published=true,fail=false;
  server.use(
    http.get("/access/roles",()=>fail ? HttpResponse.text("Temporary failure",{status:503}) :
      HttpResponse.json({roles:[observer],actions:[{id:"server.view"},{id:"power.start"}],templateGrants:published?[templateGrant]:[]})),
    http.post("/access/roles/observer/preview",()=>HttpResponse.json({preview:"review",impact:{before:observer,
      after:{...observer,revision:2,name:"Narrow",grants:[templateGrant]},references:[],targets:[]}})),
  );
  const {client}=renderWithQuery(<ServerRoleLibrary/>);
  const refresh=()=>act(async()=>{await client.invalidateQueries({queryKey:["access"]});});
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.clear(screen.getByLabelText("Role name"));
  await user.type(screen.getByLabelText("Role name"),"Narrow");
  await user.click(screen.getByRole("checkbox",{name:/View server/}));
  await user.click(screen.getByRole("checkbox",{name:/trusted.*start/}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("button",{name:"Confirm change"})).toBeEnabled();
  await refresh();
  expect(screen.getByRole("button",{name:"Confirm change"})).toBeEnabled();
  fail=true;
  await refresh();
  expect(await screen.findByRole("button",{name:"Preview impact"})).toBeDisabled();
  expect(screen.getByDisplayValue("Narrow")).toBeVisible();
  expect(screen.getByRole("checkbox",{name:/View server/})).not.toBeChecked();
  fail=false;
  await refresh();
  await waitFor(()=>expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled());
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("button",{name:"Confirm change"})).toBeEnabled();
  published=false;
  await refresh();
  expect(await screen.findByRole("button",{name:"Preview impact"})).toBeDisabled();
  await user.click(screen.getByRole("checkbox",{name:/This definition is no longer published/}));
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled();
});

it("lets the administrator remove a selected action that disappeared during an edit",async()=>{
  const user=userEvent.setup();
  let available=true;
  server.use(http.get("/access/roles",()=>HttpResponse.json({roles:[observer],actions:available ? [{id:"server.view"}] : []})));
  const {client}=renderWithQuery(<ServerRoleLibrary/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  available=false;
  await act(async()=>{await client.invalidateQueries({queryKey:["access"]});});
  await waitFor(()=>expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled());
  await user.click(screen.getByRole("checkbox",{name:/View server/}));
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled();
});
