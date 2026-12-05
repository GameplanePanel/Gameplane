import { expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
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
  management:{view:true,invite:true,edit:false,remove:false},
  owner:{username:"sara",scope:"owner"},inherited:[{username:"jules",role:"Observer",scope:"west/games"}],
};

function checkTarget(request: Request, uid = target.uid) {
  expect(request.headers.get("X-Gameplane-Server-UID")).toBe(uid);
  const q = new URL(request.url).searchParams;
  expect([q.get("cluster"),q.get("namespace")]).toEqual(["west","games"]);
}

it("does not load a membership list for a replacement server with the same name", async () => {
  const list=vi.fn();
  server.use(http.get(base+"/options",()=>HttpResponse.json({...options,uid:"replacement"})),
    http.get(base,()=>{list();return HttpResponse.json([]);}));
  renderWithQuery(<ServerMembers target={target}/>);
  expect(await screen.findByRole("alert")).toHaveTextContent("Access details are unavailable");
  expect(list).not.toHaveBeenCalled();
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
    http.get(base,()=>HttpResponse.json([{userId:3,username:"devon",assignment:{roleIds:["observer"],grants:[]}}])),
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
  permission.focus();
  await user.keyboard("[Space]");
  expect(permission).not.toBeChecked();
  await user.click(screen.getByText(mode === "named" ? "Match observer" : "View server", {exact: true}));
  await user.click(review);
  await screen.findByText(/After.*Allowed/);
  expect(preview).toHaveBeenCalledWith(expected);
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenCalledWith({...expected,preview:"bound-token"}));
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
    http.get(base,()=>HttpResponse.json(active ? [{userId:3,username:"devon",assignment:{roleIds:[],grants:[field(selected)]}}] : [])),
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
    http.get(base, () => HttpResponse.json([{userId: 3, username: "devon", assignment}])),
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
  settings.focus();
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
    http.get(base,()=>HttpResponse.json([{userId:8,username:"alex",assignment:{roleIds:["observer"],grants:[]}}])),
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
