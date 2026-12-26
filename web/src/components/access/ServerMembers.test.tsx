import { expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { ServerMembers } from "./ServerMembers";

const target = {cluster:"west",namespace:"games",name:"match",uid:"server-X"};
const base = "/servers/match/access/members";
const options = {
  uid: target.uid, roles:[{id:"observer",name:"Match observer"}],
  grants:[{action:"server.view"}],decisions:[{request:{action:"server.view"},status:"permitted"}],
  management:{view:true,invite:true,lookupAccounts:true,edit:false,remove:false},
  owner:{username:"sara",scope:"owner"},inherited:[{username:"jules",role:"Observer",scope:"west/games"}],
};

function checkTarget(request: Request, uid = target.uid) {
  expect(request.headers.get("X-Gameplane-Server-UID")).toBe(uid);
  const q = new URL(request.url).searchParams;
  expect([q.get("cluster"),q.get("namespace")]).toEqual(["west","games"]);
}

it("shows the source, role and scope on each inherited member, keeping editing on the direct assignment", async () => {
  server.use(
    http.get(base + "/options", () => HttpResponse.json({
      ...options,
      inherited: [
        {username:"admin",role:"admin",scope:"local/*",kind:"panel",bindingRole:"admin"},
        {username:"casey",role:"Match observer",scope:"west/*",kind:"cluster",bindingRole:"weekend-staff"},
        {username:"casey",role:"Maintenance editor",scope:"west/games",kind:"namespace",bindingRole:"game-ops"},
      ],
      management:{view:true,edit:true,remove:true},
    })),
    http.get(base, () => HttpResponse.json([{userId:3,username:"casey",editable:true,assignment:{roleIds:["observer"]}}])),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  const direct = within(await screen.findByRole("region",{name:"Direct memberships"}));
  const owner = within(direct.getByRole("listitem",{name:"sara"}));
  expect(owner.getByText("Owner")).toBeVisible();
  expect(owner.queryByRole("button")).toBeNull();
  const member = within(direct.getByRole("listitem",{name:"casey"}));
  expect(member.getByText("Match observer")).toBeVisible();
  expect(member.getByRole("button",{name:"Edit"})).toBeVisible();
  const inherited = within(screen.getByRole("region",{name:"Inherited access"}));
  const panel = within(inherited.getByRole("listitem",{name:"admin"}));
  expect(panel.getByText("Panel role")).toBeVisible();
  expect(panel.queryByText("local/*")).toBeNull();
  expect(panel.queryByText("via admin")).toBeNull();
  const [cluster, namespace] = inherited.getAllByRole("listitem",{name:"casey"}).map(row => within(row));
  expect(cluster.getByText("Cluster role")).toBeVisible();
  expect(cluster.getByText("Match observer")).toBeVisible();
  expect(cluster.getByText("via weekend-staff")).toBeVisible();
  expect(cluster.getByText("west/*")).toBeVisible();
  expect(namespace.getByText("Namespace role")).toBeVisible();
  expect(namespace.getByText("Maintenance editor")).toBeVisible();
  expect(namespace.getByText("via game-ops")).toBeVisible();
  expect(namespace.getByText("west/games")).toBeVisible();
  const palettes = new Set<string>();
  for (const [row,role,source] of [
    [panel,"admin","Panel role"],
    [cluster,"Match observer","Cluster role"],
    [namespace,"Maintenance editor","Namespace role"],
  ] as const) {
    const origin = row.getByText(source);
    const chips = origin.closest("li")!.querySelectorAll('[data-slot="chip"]');
    expect(chips).toHaveLength(1);
    expect(chips[0]).toHaveTextContent(role);
    expect(chips[0]).not.toContainElement(origin);
    palettes.add(chips[0].className);
  }
  expect(palettes.size).toBe(3);
  expect(inherited.queryByRole("button")).toBeNull();
});

it("distinguishes homonymous named roles within the same scope in assignments and selections", async () => {
  const user = userEvent.setup();
  const roles = ["catalog", "match"].map(id => ({id, name:"Observer"}));
  const inherited = roles.map(r => ({
    username:"sam", kind:"namespace", scope:"west/games", bindingRole:"ops", role:r.name, roleId:r.id,
  }));
  server.use(
    http.get(base+"/options", () => HttpResponse.json({...options, roles, inherited})),
    http.get(base, () => HttpResponse.json([{userId:4, username:"alex", assignment:{roleIds:["match"]}}])),
  );
  renderWithQuery(<ServerMembers target={target} />);
  expect(await screen.findAllByText("Observer · match")).toHaveLength(2);
  expect(screen.getByText("Observer · catalog")).toBeVisible();
  await user.click(screen.getByRole("button", {name:"Invite member"}));
  await user.click(screen.getByRole("radio", {name:"Named roles"}));
  for (const {id} of roles) {
    expect(screen.getByRole("checkbox", {name:"Observer · " + id})).not.toBeChecked();
  }
});

it("invalidates an open preview when a role changes, then allows a withdrawn selection to be removed", async () => {
  const user = userEvent.setup();
  let roles = [{id:"ref", name:"Referee", grants:[{action:"server.view"}]}];
  server.use(
    http.get(base+"/options", () => HttpResponse.json({...options, roles})),
    http.get(base, () => HttpResponse.json([])),
    http.post(base+"/preview", () => HttpResponse.json({uid:target.uid, preview:"reviewed", decisions:[]})),
  );
  const {client} = renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button", {name:"Invite member"}));
  await user.type(screen.getByRole("textbox", {name:"Exact username"}), "pat");
  await user.click(screen.getByRole("radio", {name:"Named roles"}));
  await user.click(screen.getByRole("checkbox", {name:"Referee"}));
  await user.click(screen.getByRole("button", {name:"Preview impact"}));
  expect(await screen.findByRole("button", {name:"Confirm change"})).toBeEnabled();
  roles = [{...roles[0], grants:[{action:"power.stop"}]}];
  await act(async () => { await client.invalidateQueries(); });
  await waitFor(() => expect(screen.queryByRole("button", {name:"Confirm change"})).toBeNull());
  expect(screen.getByRole("textbox", {name:"Exact username"})).toHaveValue("pat");
  roles = [];
  await act(async () => { await client.invalidateQueries(); });
  await waitFor(() => expect(screen.getByRole("button", {name:"Preview impact"})).toBeDisabled());
  await user.click(screen.getByRole("checkbox", {name:"ref"}));
  expect(screen.queryByRole("checkbox", {name:"ref"})).toBeNull();
});

it("lets an editor keep or drop an existing role that cannot be granted again", async () => {
  const user = userEvent.setup();
  const assignment = {roleIds:["retired","observer"], grants:[]};
  const preview = vi.fn();
  server.use(
    http.get(base+"/options", () => HttpResponse.json({...options, management:{...options.management, edit:true}})),
    http.get(base, () => HttpResponse.json([{userId:4, username:"alex", editable:true, assignment}])),
    http.post(base+"/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({uid:target.uid, preview:"retained", decisions:[]});
    }),
  );
  renderWithQuery(<ServerMembers target={target} />);
  await user.click(await screen.findByRole("button", {name:"Edit"}));
  const retained = screen.getByRole("checkbox", {name:"retired"});
  expect(retained).toBeChecked();
  expect(retained).toHaveAccessibleDescription("This selection is unavailable for new assignments.");
  await user.click(screen.getByRole("button", {name:"Preview impact"}));
  await user.click(await screen.findByRole("button", {name:"Change selection"}));
  expect(preview).toHaveBeenCalledWith(expect.objectContaining(assignment));
  await user.click(screen.getByRole("checkbox", {name:"retired"}));
  expect(screen.queryByRole("checkbox", {name:"retired"})).toBeNull();
  await user.click(screen.getByRole("button", {name:"Preview impact"}));
  await waitFor(() => expect(preview).toHaveBeenLastCalledWith(expect.objectContaining({roleIds:["observer"]})));
});

it("does not load a membership list for a replacement server with the same name", async () => {
  const list=vi.fn();
  server.use(http.get(base+"/options",()=>HttpResponse.json({...options,uid:"replacement"})),
    http.get(base,()=>{list();return HttpResponse.json([]);}));
  renderWithQuery(<ServerMembers target={target}/>);
  expect(await screen.findByRole("alert")).toHaveTextContent("Access details are unavailable");
  expect(list).not.toHaveBeenCalled();
});

it("does not fetch or render memberships after the view decision is withdrawn", async () => {
  const list = vi.fn();
  server.use(
    http.get(base+"/options", () => HttpResponse.json({...options, management:{...options.management, view:false}})),
    http.get(base, () => {list(); return HttpResponse.json([]);}),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  expect(await screen.findByRole("alert")).toHaveTextContent("Access details are unavailable");
  expect(screen.queryByRole("button",{name:"Invite member"})).toBeNull();
  expect(list).not.toHaveBeenCalled();
});

it.each([false, undefined])("keeps read-only member details visible without a positive edit decision (%s)",async editable=>{
  server.use(
    http.get(base+"/options", () => HttpResponse.json({...options, management:{...options.management,edit:true,remove:true}})),
    http.get(base, () => HttpResponse.json([{userId:3,username:"devon",editable,assignment:{roleIds:["observer"]}}])),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  const row = within(await screen.findByRole("listitem",{name:"devon"}));
  expect(row.getByText("Match observer")).toBeVisible();
  expect(row.queryByRole("button",{name:"Edit"})).toBeNull();
  expect(row.queryByRole("button",{name:"Remove"})).toBeNull();
});

it.each(["edit","remove"] as const)("withdraws a member %s confirmation when delegation is redacted",async operation=>{
  const user = userEvent.setup();
  let authorized = true;
  const member = {userId:3,username:"devon"};
  server.use(
    http.get(base+"/options", () => HttpResponse.json({...options, management:{...options.management,edit:true,remove:true}})),
    http.get(base, () => HttpResponse.json([authorized ? {...member,editable:true,assignment:{roleIds:["observer"],grants:[]}} : member])),
    http.post(base+"/preview", () => HttpResponse.json({uid:target.uid,preview:"reviewed",decisions:[]})),
  );
  const {client} = renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:operation === "edit" ? "Edit" : "Remove"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await screen.findByRole("button",{name:"Confirm change"});
  authorized = false;
  await client.invalidateQueries();
  await screen.findByText("Your role can view this member’s name only.");
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  expect(screen.queryByText("Match observer")).toBeNull();
});

it("moves keyboard focus through the editor and back to the membership list", async () => {
  const user = userEvent.setup();
  let members = [{userId: 3, username: "devon", editable:true, assignment: {roleIds: ["observer"]}}];
  server.use(
    http.get(base + "/options", () => HttpResponse.json({
      ...options, management: {...options.management, edit: true, remove: true},
    })),
    http.get(base, () => HttpResponse.json(members)),
    http.post(base + "/preview", () => HttpResponse.json({uid: target.uid, preview: "reviewed", decisions: []})),
    http.delete(base + "/3", () => {
      members = [];
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<ServerMembers target={target} />);

    const edit = await screen.findByRole("button", {name: "Edit"});
    act(() => edit.focus());
  await user.keyboard("{Enter}");
  expect(screen.getByRole("heading", {name: "Edit member access"})).toHaveFocus();

  act(() => screen.getByRole("button", {name: "Preview impact"}).focus());
  await user.keyboard("{Enter}");
  await waitFor(() => expect(screen.getByRole("heading", {name: "Preview impact"})).toHaveFocus());
  act(() => screen.getByRole("button", {name: "Change selection"}).focus());
  await user.keyboard("{Enter}");
  expect(screen.getByRole("heading", {name: "Edit member access"})).toHaveFocus();

  act(() => screen.getByRole("button", {name: "Cancel"}).focus());
  await user.keyboard("{Enter}");
  expect(screen.getByRole("button", {name: "Edit"})).toHaveFocus();

  act(() => screen.getByRole("button", {name: "Remove"}).focus());
  await user.keyboard("{Enter}");
  expect(screen.getByRole("heading", {name: "Remove member access"})).toHaveFocus();
  act(() => screen.getByRole("button", {name: "Preview impact"}).focus());
  await user.keyboard("{Enter}");
    const confirm = await screen.findByRole("button", {name: "Confirm change"});
    act(() => confirm.focus());
  await user.keyboard("{Enter}");
  await waitFor(() => expect(screen.getByRole("heading", {name: "Server Access"})).toHaveFocus());
});

it("discards the previous target's editor when opening an adjacent server name", async () => {
  const user = userEvent.setup();
  const sibling = {...target, name:"match-two", uid:"server-Y"};
  const siblingBase = "/servers/match-two/access/members";
  server.use(
    http.get(base+"/options",({request})=>{checkTarget(request);return HttpResponse.json(options);}),
    http.get(base,()=>HttpResponse.json([])),
    http.get(siblingBase+"/options",({request})=>{checkTarget(request,sibling.uid);return HttpResponse.json({...options,uid:sibling.uid});}),
    http.get(siblingBase,({request})=>{checkTarget(request,sibling.uid);return HttpResponse.json([{userId:5,username:"sibling-only"}]);}),
  );
  const view = renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Invite member"}));
  await user.type(screen.getByRole("textbox",{name:"Exact username"}),"old-draft");
  view.rerender(<QueryClientProvider client={view.client}><ServerMembers target={sibling}/></QueryClientProvider>);
  await screen.findByText("sibling-only");
  expect(screen.queryByDisplayValue("old-draft")).not.toBeInTheDocument();
});

it.each(["edit","remove"] as const)("keeps the reviewed UID during a %s if the target is replaced before confirmation",async operation=>{
  const user = userEvent.setup();
  let currentUID = target.uid;
  const attempts = vi.fn();
  const accepted = vi.fn();
  const method = operation === "edit" ? http.put : http.delete;
  server.use(
    http.get(base+"/options",()=>HttpResponse.json({...options,management:{...options.management,edit:true,remove:true}})),
    http.get(base,()=>HttpResponse.json([{userId:3,username:"devon",editable:true,assignment:{roleIds:["observer"],grants:[]}}])),
    http.post(base+"/preview",({request})=>{checkTarget(request);return HttpResponse.json({uid:target.uid,preview:"old-preview",decisions:[]});}),
    method(base+"/3",({request})=>{
      attempts();checkTarget(request);
      if(request.headers.get("X-Gameplane-Server-UID") !== currentUID) return new HttpResponse("server identity changed",{status:409});
      accepted();return new HttpResponse(null,{status:204});
    }),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:operation==="edit"?"Edit":"Remove"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  currentUID = "replacement";
  await user.click(confirm);
  await waitFor(()=>expect(attempts).toHaveBeenCalledTimes(1));
  expect(accepted).not.toHaveBeenCalled();
});

it.each(["named","custom"] as const)("previews an explicit %s assignment for the current server before saving", async (mode) => {
  const user=userEvent.setup(),save=vi.fn(),preview=vi.fn();
  const proposed=mode==="named"?{roleIds:["observer"],grants:[]}:{roleIds:[],grants:[{action:"server.view"}]};
  const expected={...proposed,operation:"invite",subject:"alex"};
  server.use(
    http.get(base+"/options",({request})=>{checkTarget(request);return HttpResponse.json(options);}),
    http.get(base,({request})=>{checkTarget(request);return HttpResponse.json([{userId:3,username:"devon",assignment:{roleIds:["observer"],grants:[]}}]);}),
    http.post(base+"/preview",async({request})=>{
      checkTarget(request);
      preview(await request.json());
      const search=new URL(request.url).searchParams;
      expect([search.get("cluster"),search.get("namespace")]).toEqual(["west","games"]);
      return HttpResponse.json({uid:target.uid,preview:"bound-token",decisions:[{before:{request:{action:"server.view"},status:"missing",missing:["server.view"]},after:{request:{action:"server.view"},status:"permitted",grants:[{kind:"direct",id:"observer"}]}}]});
    }),
    http.post(base,async({request})=>{checkTarget(request);save(await request.json());return HttpResponse.json({});}),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await screen.findByText("devon");
  const inherited = within(screen.getByRole("region", {name: "Inherited access"}));
  const inheritedMember = inherited.getByRole("listitem");
  expect(within(inheritedMember).getByText("jules")).toBeVisible();
  expect(within(inheritedMember).getByText("Observer")).toBeVisible();
  expect(within(inheritedMember).getByText("west/games")).toBeVisible();
  const direct = within(screen.getByRole("region", {name:"Direct memberships"}));
  expect(direct.getByRole("heading", {name:"Direct memberships"})).toBeVisible();
  expect(direct.getByText("sara")).toBeVisible();
  expect(direct.getByText("Owner")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Edit"})).toBeNull();
  expect(screen.queryByRole("button",{name:"Remove"})).toBeNull();
  await user.click(screen.getByRole("button",{name:"Invite member"}));
  const review=screen.getByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  await user.type(screen.getByRole("textbox",{name:"Exact username"}),"alex");
  expect(review).toBeDisabled();
  const radio = screen.getByRole("radio", {name: mode === "named" ? "Named roles" : "Custom permissions"});
  await user.click(radio.closest("label")!.querySelector('[data-slot="radio-control"]')!);
  expect(radio).toBeChecked();
  const permission = screen.getByRole("checkbox", {name: mode === "named" ? "Match observer" : "View server"});
  if (mode === "custom") expect(permission).toHaveAccessibleDescription("Allowed");
  await user.click(permission.closest("label")!.querySelector('[data-slot="checkbox-control"]')!);
  expect(permission).toBeChecked();
  act(() => permission.focus());
  await user.keyboard("[Space]");
  expect(permission).not.toBeChecked();
  await user.click(screen.getByText(mode === "named" ? "Match observer" : "View server", {exact: true}));
  await user.click(review);
  expect(await screen.findByRole("heading",{name:"Preview impact"})).toBeVisible();
  expect(screen.getByRole("heading",{name:"Permission changes"})).toBeVisible();
  expect(screen.getByText("Newly allowed (1)")).toBeVisible();
  expect(screen.getByText("No direct assignment")).toBeVisible();
  expect(preview).toHaveBeenCalledWith(expected);
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenCalledWith({...expected,preview:"bound-token"}));
});

it("compares the reviewed direct assignment and keeps unchanged effective permissions collapsed", async () => {
  const user = userEvent.setup();
  const viewer = {id:"current-viewer",name:"Current viewer"};
  const operator = {id:"new-operator",name:"Match operator"};
  const view = {request:{action:"server.view"},status:"permitted"};
  server.use(
    http.get(base+"/options",()=>HttpResponse.json({...options,roles:[viewer,operator],management:{...options.management,edit:true}})),
    http.get(base,()=>HttpResponse.json([{userId:3,username:"devon",editable:true,assignment:{roleIds:[operator.id],grants:[]}}])),
    http.post(base+"/preview",()=>HttpResponse.json({
      uid:target.uid,preview:"verified",before:{roleIds:[viewer.id],grants:[]},after:{roleIds:[operator.id],grants:[]},
      decisions:[{before:view,after:view}],
    })),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("heading",{name:"Preview impact"})).toBeVisible();
  expect(screen.getByText("Change devon’s direct access on match.")).toBeVisible();
  expect(screen.getByText("west / games")).toBeVisible();
  expect(screen.getByText(viewer.name)).toBeVisible();
  expect(screen.getByText(operator.name)).toBeVisible();
  expect(screen.getByText("No visible permissions change status.")).toBeVisible();
  const unchanged = screen.getByText("Permissions with unchanged status (1)").closest("details")!;
  expect(unchanged.open).toBe(false);
  await user.click(within(unchanged).getByText("Permissions with unchanged status (1)"));
  expect(await within(unchanged).findByText("View server")).toBeVisible();
  await user.click(screen.getByRole("button",{name:"Change selection"}));
  expect(screen.getByRole("checkbox",{name:operator.name})).toBeChecked();
});

it("edits only the selected custom fields and sends a fresh removal receipt for the same member", async () => {
  const user = userEvent.setup();
  const first = {field:"hostname"}, second = {field:"expose"};
  const field = (selectors: {field:string}[]) => ({action:"settings.networking.view",selectors});
  const save = vi.fn(), remove = vi.fn();
  let active = true;
  let selected = [first,second];
  const management = {view:true,invite:false,edit:true,remove:true};
  server.use(
    http.get(base+"/options",()=>HttpResponse.json({...options,management,grants:[field([first]),field([second])],
      decisions:[first,second].map(selector=>({request:{action:"settings.networking.view",selector},status:"permitted"}))})),
    http.get(base,()=>HttpResponse.json(active ? [{userId:3,username:"devon",editable:true,assignment:{roleIds:[],grants:[field(selected)]}}] : [])),
    http.post(base+"/preview",async({request})=>{
      const body=await request.json() as {operation:string;userId:number};
      expect(body.userId).toBe(3);
      return HttpResponse.json({uid:target.uid,preview:body.operation+"-token",decisions:[]});
    }),
    http.put(base+"/3",async({request})=>{save(await request.json());selected=[first];return HttpResponse.json({});}),
    http.delete(base+"/3",async({request})=>{remove(await request.json());active=false;return new HttpResponse(null,{status:204});}),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  expect(screen.getByRole("radio",{name:"Custom permissions"})).toBeChecked();
  expect(screen.getByRole("checkbox",{name:/hostname/})).toBeChecked();
  await user.click(screen.getByRole("checkbox",{name:/expose/}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenCalledWith({operation:"edit",userId:3,roleIds:[],grants:[field([first])],preview:"edit-token"}));
  await user.click(await screen.findByRole("button",{name:"Remove"}));
  expect(screen.queryByRole("radio")).toBeNull();
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(remove).toHaveBeenCalledWith({operation:"remove",userId:3,roleIds:[],grants:[],preview:"remove-token"}));
  await waitFor(()=>expect(screen.queryByText("devon")).toBeNull());
  const inherited = within(screen.getByRole("region", {name: "Inherited access"}));
  expect(inherited.getByRole("listitem")).toHaveTextContent(/jules.*Observer/);
});

it("lets a reviewer inspect role permissions and revise an assignment before confirming", async () => {
  const user = userEvent.setup();
  const save = vi.fn();
  const preview = vi.fn(() => HttpResponse.json({uid: target.uid, preview: "reviewed", decisions: []}));
  server.use(
    http.get(base + "/options", () => HttpResponse.json({...options, roles: [
      {id: "observer", name: "Match observer", grants: [{action: "events.view"}]},
    ]})),
    http.get(base, () => HttpResponse.json([])),
    http.post(base + "/preview", preview),
    http.post(base, () => { save(); return new HttpResponse(null, {status: 204}); }),
  );
  renderWithQuery(<ServerMembers target={target} />);
  await user.click(await screen.findByRole("button", {name: "Invite member"}));
  await user.type(screen.getByRole("textbox", {name: "Exact username"}), "alex");
  await user.click(screen.getByRole("radio", {name: "Named roles"}));
  await user.click(screen.getByText("View permissions"));
  expect(await screen.findByText("View server events")).toBeVisible();
  await user.click(screen.getByRole("checkbox", {name: "Match observer"}));
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await user.click(await screen.findByRole("button", {name: "Change selection"}));
  expect(screen.getByRole("textbox", {name: "Exact username"})).toHaveValue("alex");
  expect(screen.getByRole("checkbox", {name: "Match observer"})).toBeChecked();
  expect(screen.queryByRole("button", {name: "Confirm change"})).toBeNull();
  expect(preview).toHaveBeenCalledTimes(1);
  expect(save).not.toHaveBeenCalled();
});

it("lets a reviewer search a named role's nested permissions without changing the assignment", async () => {
  const user = userEvent.setup();
  const preview = vi.fn();
  const save = vi.fn();
  const assignment = {roleIds: ["operator"], grants: []};
  const role = {id: "operator", name: "Match operator", grants: [
    {action: "power.restart"},
    {action: "settings.resources.edit", selectors: [{field: "requests.cpu"}, {field: "requests.memory"}]},
  ]};
  server.use(
    http.get(base + "/options", () => HttpResponse.json({...options, roles: [role], management: {...options.management, edit: true}})),
    http.get(base, () => HttpResponse.json([{userId: 3, username: "devon", editable:true, assignment}])),
    http.post(base + "/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({uid: target.uid, preview: "named-review", decisions: []});
    }),
    http.put(base + "/3", async ({request}) => {
      save(await request.json());
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<ServerMembers target={target} />);
  const memberRow = within(await screen.findByRole("listitem", {name:"devon"}));
  await user.click(memberRow.getByText("View permissions"));
  const memberFilter = await memberRow.findByRole("searchbox", {name:"Find an action"});
  await user.type(memberFilter, "restart");
  expect(memberRow.getByText("Restart server")).toBeVisible();
  expect(memberRow.queryByRole("checkbox")).toBeNull();
  await user.click(await screen.findByRole("button", {name: "Edit"}));
  const selectedRole = screen.getByRole("checkbox", {name: "Match operator"});
  expect(selectedRole).toBeChecked();
  const summary = screen.getByText("View permissions");
  await user.click(summary);
  const permissions = within(summary.closest("details")!);
  expect(await permissions.findByText("Restart server")).toBeVisible();
  expect(permissions.queryByRole("checkbox")).not.toBeInTheDocument();
  expect(permissions.getByText(/Edit resource settings.*requests\.memory/)).toBeVisible();
  const settings = permissions.getByRole("button", {name: "Settings 2"});
  expect(permissions.getByRole("button", {name: "Edit settings 2"})).toBeVisible();
  act(() => settings.focus());
  await user.keyboard("{Enter}");
  expect(settings).toHaveAttribute("aria-expanded", "false");
  expect(permissions.queryByRole("button", {name: "Edit settings 2"})).not.toBeInTheDocument();
  await user.keyboard("{Enter}");
  expect(permissions.getByRole("button", {name: "Edit settings 2"})).toBeVisible();
  const search = permissions.getByRole("searchbox", {name: "Find an action"});
  await user.type(search, "requests.cpu");
  expect(permissions.getByText(/Edit resource settings.*requests\.cpu/)).toBeVisible();
  expect(permissions.queryByText(/requests\.memory/)).not.toBeInTheDocument();
  expect(permissions.queryByText("Restart server")).not.toBeInTheDocument();
  expect(permissions.queryByRole("checkbox")).not.toBeInTheDocument();
  expect(selectedRole).toBeChecked();
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await user.click(await screen.findByRole("button", {name: "Confirm change"}));
  const expected = {operation: "edit", userId: 3, ...assignment};
  expect(preview).toHaveBeenCalledWith(expected);
  await waitFor(() => expect(save).toHaveBeenCalledWith({...expected, preview: "named-review"}));
});

it("cannot confirm a member preview returned for a replacement server",async()=>{
  const user=userEvent.setup(), remove=vi.fn();
  server.use(
    http.get(base+"/options",()=>HttpResponse.json({...options,management:{view:true,remove:true}})),
    http.get(base,()=>HttpResponse.json([{userId:8,username:"alex",editable:true,assignment:{roleIds:["observer"],grants:[]}}])),
    http.post(base+"/preview",()=>HttpResponse.json({uid:"other-uid",preview:"other-receipt",decisions:[]})),
    http.delete(base+"/8",()=>{remove();return new HttpResponse(null,{status:204});}),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Remove"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("alert")).toHaveTextContent("Access details are unavailable");
  expect(screen.queryByRole("heading",{name:"Preview impact"})).toBeNull();
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  await user.click(screen.getByRole("button",{name:"Cancel"}));
  await screen.findByText("alex");
  expect(remove).not.toHaveBeenCalled();
});
