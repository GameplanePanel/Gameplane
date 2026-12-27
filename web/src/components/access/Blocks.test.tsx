import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { expect, it, vi } from "vitest";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { Blocks } from "./Blocks";

const scope = { cluster: "west", namespace: "games", name: "survival" };
const rule = { id: "no-stop", cluster: "west", namespace: "games", registrationUid:"west-uid", namespaceUid: "ns-west",
  server: "survival", serverUid: "survival-old", subjectUser: 39, action: "power.stop" };
const actions = [{ id: "power.stop" }, { id: "files.read", selectorKind: "path", required: ["server.view", "files.list"] }];

it("creates an account Block for the reviewed path and immutable target", async () => {
  const user = userEvent.setup();
  const saved = vi.fn();
  const resolved = vi.fn();
  let rows: unknown[] = [];
  server.use(
    http.get("/clusters", () => HttpResponse.json({items:[{name:"west",displayName:"West"}]})),
    http.get("/namespaces", () => HttpResponse.json({namespaces:["games"]})),
    http.get("/servers", () => HttpResponse.json({items:[{metadata:{name:"survival",uid:"uid-reviewed"}}]})),
    http.get("/servers/survival/access/members/options",()=>HttpResponse.json({uid:"uid-reviewed",management:{view:true},roles:[]})),
    http.get("/users/me", () => HttpResponse.json({id:22, role:"admin", permissions:{"*":["*"]}})),
    http.get("/users/lookup", ({request}) => {
      resolved(new URL(request.url).searchParams.get("username"));
      return HttpResponse.json({id: 39, username: "alex"});
    }),
    http.get("/access/blocks", () => HttpResponse.json(rows)),
    http.get("/access/roles", () => HttpResponse.json({ actions, roles: [{id: "viewer", name: "Viewer"}] })),
    http.post("/access/blocks/:id/preview", async ({ request }) => {
      const { rule: draft } = await request.json() as { rule: typeof rule };
      return HttpResponse.json({ preview: "reviewed-path", impact: { after: { ...draft, registrationUid:"west-uid", namespaceUid:"ns-west", serverUid: "uid-reviewed" },
        partial: true, future: false, targets: [{uid: "uid-reviewed", userId: 39, suspended:true, decisions: []}] } });
    }),
    http.put("/access/blocks/:id", async ({ request }) => {
      const body = await request.json() as { rule: typeof rule };
      saved(body);
      rows = [body.rule];
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<Blocks />);
  const create = await screen.findByRole("button", {name: "Create Block"});
  await waitFor(() => expect(create).toBeEnabled());
  await user.click(create);
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
  for (const [label, option] of [["Cluster","West"],["Namespace","games"],["Server","survival"]]) {
    await user.click(screen.getByRole("button",{name:new RegExp(label)}));
    await user.click(await screen.findByRole("option",{name:option}));
  }
  await user.click(screen.getByRole("button", {name: /Role name/}));
  await user.click(await screen.findByRole("option", {name: "Viewer"}));
  await user.type(screen.getByLabelText("Exact username"), "alex");
  expect(screen.getByRole("button", {name: /Role name/})).toHaveTextContent("None");
  await user.type(screen.getByLabelText("Find an action"), "files");
  await user.click(screen.getByLabelText("Read files"));
  expect(screen.getByText(/With no selectors, this Block denies/)).toBeVisible();
  expect(screen.getByText(/View server.*List directory contents/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", {name: "Add selector"}));
  expect(screen.getByRole("button", {name:"Preview impact"})).toBeDisabled();
  await user.type(screen.getByLabelText("Path", {exact: true}), "private");
  await user.click(screen.getByRole("button", {name: /Path scope/}));
  await user.click(await screen.findByRole("option", {name: "Subtree"}));
  await user.type(screen.getByLabelText("Template identity"), "trusted");
  await user.type(screen.getByLabelText("Definition"), "v3");
  await user.click(screen.getByRole("button", {name: "Add selector"}));
  await user.click(screen.getAllByRole("button", {name: "Remove"})[1]);
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(/Inventory unavailable/)).toBeInTheDocument();
  expect(screen.getByText(/#39.*uid-reviewed/)).toBeInTheDocument();
  await user.click(screen.getByText(/#39.*uid-reviewed/));
  expect(screen.getByText(/after reactivation/i)).toBeVisible();
  expect(saved).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(saved).toHaveBeenCalledWith({
    operation: "create", preview: "reviewed-path", rule: { id: expect.any(String), cluster: "west", namespace: "games", server: "survival",
      serverUid:"uid-reviewed",subjectUser: 39, action: "files.read", selectors: [{ path: "private", mode: "subtree", template: "trusted", definition: "v3" }] },
  }));
  expect(resolved).toHaveBeenCalledWith("alex");
  expect(resolved).toHaveBeenCalledTimes(1);
  expect(await screen.findByRole("heading", {name: "Blocks"})).toBeInTheDocument();
});

const selector = {actionId:"save-world",template:"installed",definition:"current"};
const command = { action:"actions.run", selectors:[selector],
  templatePermission:{id:"quick:save-world",template:"installed",definition:"current"} };
const commandActions = [...actions,{id:"actions.run",selectorKind:"action"}];

it("reopens a saved quick action Block by its exact selector and sends no permission reference", async () => {
  const user = userEvent.setup(), saved = vi.fn();
  let current = rule;
  const after = {...rule, action:command.action, selectors:command.selectors};
  const incomplete = { ...command, selectors:[], templatePermission:{...command.templatePermission,id:"quick:bad"} };
  server.use(
    http.get("/access/blocks", () => HttpResponse.json([{...current,editable:true}])),
    http.get("/access/roles", () => HttpResponse.json({roles:[],actions:commandActions,
      templateGrants:[command,incomplete]})),
    http.get("/servers/survival/access/members/options",()=>HttpResponse.json({uid:rule.serverUid,roles:[]})),
    http.post("/access/blocks/no-stop/preview", () => HttpResponse.json({preview:"one-command",
      impact:{before:current,after,partial:false,future:false,targets:[]}})),
    http.put("/access/blocks/no-stop", async ({request}) => {
      saved(await request.json());
      current = after;
      return new HttpResponse(null,{status:204});
    }),
  );
  renderWithQuery(<Blocks target={scope}/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.type(await screen.findByLabelText("Find an action"), "quick:");
  expect(screen.queryByRole("checkbox",{name:/quick:bad/})).toBeNull();
  await user.click(screen.getByRole("checkbox",{name:/save-world · installed \/ quick:save-world/}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  const expected = {operation:"edit",preview:"one-command",rule:{
    id:rule.id,cluster:rule.cluster,namespace:rule.namespace,server:rule.server,subjectUser:rule.subjectUser,
    action:command.action,selectors:[selector],
  }};
  await waitFor(()=>expect(saved).toHaveBeenNthCalledWith(1,expected));

  await user.click(await screen.findByRole("button",{name:"Edit"}));
  expect(await screen.findByRole("checkbox",{name:/quick:save-world/})).toBeChecked();
  expect(screen.getByRole("checkbox",{name:"Run named commands"})).not.toBeChecked();
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(saved).toHaveBeenNthCalledWith(2,expected));
});

it.each([
  {kind:"different command", selectors:[{...selector,actionId:"restart"}]},
  {kind:"different installation", selectors:[{...selector,template:"another"}]},
  {kind:"old definition", selectors:[{...selector,definition:"previous"}]},
  {kind:"incomplete selector", selectors:[{actionId:selector.actionId}]},
  {kind:"unrecognized selector field", selectors:[{...selector,other:"unknown"}]},
  {kind:"all commands", selectors:[]},
  {kind:"multiple commands", selectors:[selector,{...selector,actionId:"restart"}]},
  {kind:"ambiguous publication", selectors:[selector]},
])("keeps the generic Block editor for $kind", async ({kind,selectors}) => {
  const user = userEvent.setup();
  const alias = {...command,templatePermission:{...command.templatePermission,id:"also-save"}};
  const templateGrants = kind === "ambiguous publication" ? [command,alias] : [command];
  server.use(
    http.get("/access/blocks",()=>HttpResponse.json([{...rule,action:command.action,selectors,editable:true}])),
    http.get("/access/roles",()=>HttpResponse.json({roles:[],actions:commandActions,templateGrants})),
    http.get("/servers/survival/access/members/options",()=>HttpResponse.json({uid:rule.serverUid,roles:[]})),
  );
  renderWithQuery(<Blocks target={scope}/>);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  expect(await screen.findByRole("checkbox",{name:"Run named commands"})).toBeChecked();
  expect(screen.getByRole("checkbox",{name:/quick:save-world/})).not.toBeChecked();
  if (templateGrants.length > 1) expect(screen.getByRole("checkbox",{name:/also-save/})).not.toBeChecked();
  expect(screen.queryAllByLabelText("Definition")).toHaveLength(selectors.length);
});

it.each(["Rebind", "Remove", "Edit"] as const)("requires a fresh preview to %s a Block and hides siblings", async (label) => {
  const user = userEvent.setup();
  const saved = vi.fn();
  let revision = 0;
  server.use(
    http.get("/access/blocks", () => HttpResponse.json([{...rule, editable:label==="Edit", rebindable:label==="Rebind"}, {...rule, id: "other", server: "production"}])),
    http.get("/servers",()=>HttpResponse.json({items:[{metadata:{name:"survival",uid:"replacement"}}]})),
    http.get("/servers/survival/access/members/options",()=>HttpResponse.json({uid:"survival-old",roles:[]})),
    http.get("/access/roles", () => HttpResponse.json({actions, roles: []})),
    http.post("/access/blocks/no-stop/preview", () => HttpResponse.json({preview: String(++revision),
      impact: {before: rule, after: label === "Remove" ? undefined : label==="Rebind" ? {...rule,serverUid:"replacement"} : rule,
        future: false, partial: false, targets: []}})),
    http.put("/access/blocks/no-stop", async ({request}) => {
      const body = await request.json() as {preview: string};
      saved(body);
      return body.preview === "1" ? new HttpResponse("Review changed", {status: 409}) : new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<Blocks target={scope} />);
  const firstRow = (await screen.findByText(/survival-old/)).closest("article")!;
  expect(screen.queryByText(/production/)).toBeNull();
  for (const action of ["Edit","Rebind"]) {
    expect(within(firstRow).queryAllByRole("button",{name:action})).toHaveLength(action===label ? 1 : 0);
  }
  await user.click(within(firstRow).getByRole("button", {name: label}));
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await user.click(await screen.findByRole("button", {name: label}));
  await waitFor(()=>expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled());
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await user.click(await screen.findByRole("button", {name: "Confirm change"}));
  expect(await screen.findByRole("alert")).toBeInTheDocument();
  expect(screen.queryByRole("button", {name: "Confirm change"})).toBeNull();
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await user.click(await screen.findByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(saved).toHaveBeenLastCalledWith(expect.objectContaining({ operation: label.toLowerCase(), preview: "2" })));
});

it("does not request or show Blocks to a scoped admin and forgets a primary admin's open editor on demotion",async()=>{
  let primary=false;
  const listed=vi.fn();
  server.use(
    http.get("/users/me",()=>HttpResponse.json({id:22,role:primary?"admin":"lead",
      permissionsByCluster:primary ? {"*":{"*":["*"]}} : {west:{"*":["*"]},local:{"*":["users:manage","roles:manage"]}}})),
    http.get("/access/blocks",()=>{listed();return HttpResponse.json([rule]);}),
  );
  const user=userEvent.setup();
  const {client}=renderWithQuery(<Blocks/>);
  const refresh=()=>act(async()=>{await client.invalidateQueries({queryKey:["me"]});});
  await waitFor(()=>expect(client.getQueryData(["me"])).toBeTruthy());
  expect(screen.queryByText("Create Block")).toBeNull();
  expect(listed).not.toHaveBeenCalled();
  primary=true;
  await refresh();
  await user.click(await screen.findByRole("button",{name:"Remove"}));
  expect(screen.getByText("Block policy")).toBeVisible();
  primary=false;
  await refresh();
  await waitFor(()=>expect(screen.queryByText("Block policy")).toBeNull());
  expect(screen.queryByText(/survival-old/)).toBeNull();
  primary=true;
  await refresh();
  expect(await screen.findByRole("button",{name:"Remove"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"Preview impact"})).toBeNull();
});

it.each(["proof","before","registration","namespace","selector","subject","uid"])(
  "rejects a changed %s before confirming a server Block", async mismatch=>{
    const user=userEvent.setup(), saved=vi.fn();
    const before={...rule}, after={...rule,selectors:[] as object[]};
    if(mismatch==="before") before.subjectUser++;
    if(mismatch==="registration") after.registrationUid="other";
    if(mismatch==="namespace") after.namespaceUid="other";
    if(mismatch==="uid") after.serverUid="other";
    if(mismatch==="selector") after.selectors.push({field:"other"});
    if(mismatch==="subject") after.subjectUser=123;
    server.use(
      http.get("/access/blocks",()=>HttpResponse.json([{...rule,editable:true}])),
      http.get("/access/roles",()=>HttpResponse.json({actions,roles:[]})),
      http.get("/servers/survival/access/members/options",()=>HttpResponse.json({uid:rule.serverUid,roles:[]})),
      http.post("/access/blocks/no-stop/preview",()=>HttpResponse.json({preview:mismatch==="proof" ? "":"token",
        impact:{before,after,targets:[],partial:false,future:false}})),
      http.put("/access/blocks/no-stop",()=>{saved();return HttpResponse.json({});}),
    );
    renderWithQuery(<Blocks/>);
    await user.click(await screen.findByRole("button",{name:"Edit"}));
    const button=screen.getByRole("button",{name:"Preview impact"});
    await waitFor(()=>expect(button).toBeEnabled());
    await user.click(button);
    expect(await screen.findByRole("alert")).toBeVisible();
    expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
    expect(saved).not.toHaveBeenCalled();
  },
);

it("locks a removal on temporary error, then discards the review if the persisted rule changes",async()=>{
  const user=userEvent.setup();
  let failure=false, current=rule;
  server.use(
    http.get("/access/blocks",()=>failure ? HttpResponse.text("Offline",{status:503}) : HttpResponse.json([current])),
    http.post("/access/blocks/no-stop/preview",()=>HttpResponse.json({preview:"token",
      impact:{before:rule,after:null,targets:[],partial:true,future:false}})),
  );
  const {client}=renderWithQuery(<Blocks/>);
  const refresh=()=>act(async()=>{await client.invalidateQueries({queryKey:["access","blocks"]});});
  await user.click(await screen.findByRole("button",{name:"Remove"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("button",{name:"Confirm change"})).toBeEnabled();
  failure=true;
  await refresh();
  expect(await screen.findByRole("button",{name:"Preview impact"})).toBeDisabled();
  failure=false;
  current={...rule,subjectUser:42};
  await refresh();
  expect(await screen.findByRole("button",{name:"Remove"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
  expect(screen.getByText("#42")).toBeVisible();
});

it("requires an explicit new subject when a server-only role cannot follow a rebind",async()=>{
  const user=userEvent.setup(),saved=vi.fn();
  const old={...rule,subjectUser:undefined,subjectRole:"old-local"};
  let generation="new-uid";
  server.use(
    http.get("/access/blocks",()=>HttpResponse.json([{...old,rebindable:true}])),
    http.get("/access/roles",()=>HttpResponse.json({actions,roles:[{id:"library",name:"Observer"}]})),
    http.get("/servers",()=>HttpResponse.json({items:[{metadata:{name:"survival",uid:generation}}]})),
    http.get("/servers/survival/access/members/options",({request})=>{
      expect(new URL(request.url).searchParams.get("cluster")).toBe("west");
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe(generation);
      return HttpResponse.json({uid:generation,management:{view:true},roles:[{id:"new-local",name:"Observer",serverOnly:true}]});
    }),
    http.post("/access/blocks/no-stop/preview",async({request})=>{
      const body=await request.json() as {rule:typeof old};
      saved(body);
      return HttpResponse.json({preview:"new",impact:{before:old,after:{...old,subjectRole:"new-local",serverUid:generation},
        targets:[],partial:false,future:false}});
    }),
  );
  const {client}=renderWithQuery(<Blocks/>);
  await user.click(await screen.findByRole("button",{name:"Rebind"}));
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled();
  await user.click(await screen.findByRole("button",{name:/Role name/}));
  await user.click(await screen.findByRole("option",{name:/Observer.*new-local/}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByRole("button",{name:"Confirm change"})).toBeVisible();
  expect(saved).toHaveBeenCalledWith(expect.objectContaining({rule:expect.objectContaining({subjectRole:"new-local"})}));
  generation="replacement";
  await act(async()=>{await client.invalidateQueries({queryKey:["block-target-servers"]});});
  await waitFor(()=>expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull());
});
