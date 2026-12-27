import { beforeEach, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { APIError } from "@/lib/api";
import { makeClient } from "@/test/render";
import { server } from "@/test/server";
import type { Role, User } from "@/types";
import { PanelRoles } from "./PanelRoles";

const custom = {name:"helper",description:"",builtin:false,permissions:["servers:read"],transferable:true};
const CATALOG = {
  grantableKeys:["servers:read","servers:write"],
  groups:[{resource:"servers",label:"Game servers",permissions:[
    {key:"servers:read",label:"View",namespaced:true},
    {key:"servers:write",label:"Manage",namespaced:true},
  ]}],
};
const admin: User = {id:1, username:"root", displayName:"Root", email:"", role:"admin", permissions:{"*":["*"]}};
const catalog=vi.fn(), changed=vi.fn();
beforeEach(()=>{
  changed.mockClear();
  catalog.mockReset().mockReturnValue(CATALOG);
  server.use(
    http.get("/roles/permissions",()=>{
      const data=catalog();
      return data instanceof Response ? data : HttpResponse.json(data);
    }),
    http.post("/roles",()=>{changed();return HttpResponse.json({});}),
    http.patch("/roles/:name",()=>{changed();return HttpResponse.json({});}),
    http.delete("/roles/:name",()=>{changed();return HttpResponse.json({});}),
  );
});

function show(roles:Role[], me=admin){
  const client=makeClient();
  const panel=(items:Role[],error:Error|null=null)=><QueryClientProvider client={client}>
    <PanelRoles roles={items} me={me} readError={error}/>
  </QueryClientProvider>;
  const {rerender}=render(panel(roles));
  return {client, update:(items:Role[],error?:Error)=>rerender(panel(items,error))};
}

it("requires the primary assignment projection despite merged workload permissions",async()=>{
  const author={...admin,role:"author",permissions:{"*":["roles:read","roles:create","servers:read","servers:write"]}};
  catalog.mockReturnValue({...CATALOG,grantableKeys:["servers:read"]});
  const {client}=show([],author);
  const user=userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"New role"}));
  await user.type(screen.getByLabelText("Name"),"helper");
  await user.click(screen.getByRole("checkbox",{name:/servers:read/}));
  expect(screen.queryByText("servers:write")).toBeNull();
  catalog.mockReturnValue({...CATALOG,grantableKeys:["servers:write"]});
  await act(async()=>{await client.invalidateQueries({queryKey:["permission-catalog"]});});
  expect(await screen.findByText("servers:write")).toBeVisible();
  expect(screen.getByRole("button",{name:"Create role"})).toBeDisabled();
  await user.click(screen.getByRole("checkbox",{name:/servers:read/}));
  expect(screen.getByRole("button",{name:"Create role"})).toBeEnabled();
  catalog.mockReturnValue(HttpResponse.text("Catalog withdrawn",{status:403}));
  await act(async()=>{await client.invalidateQueries({queryKey:["permission-catalog"]});});
  await waitFor(()=>expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.queryByRole("button",{name:"New role"})).toBeNull();
  expect(changed).not.toHaveBeenCalled();
  // A denial stops polling. An explicit refresh can observe a later grant
  // without restoring the previous proposal.
  catalog.mockReturnValue(CATALOG);
  await act(async () => { await client.invalidateQueries({ queryKey: ["permission-catalog"] }); });
  expect(await screen.findByRole("button", { name: "New role" })).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("stops advertising writes when grantable keys or role operation flags are absent",async()=>{
  catalog.mockReturnValue({groups:CATALOG.groups});
  show([custom]);
  expect(await screen.findByText("helper")).toBeVisible();
  expect(screen.queryByRole("button",{name:/^(Edit|Delete|New role)$/})).toBeNull();
});

it.each(["Edit","Delete"])("closes a %s dialog after its live role becomes unavailable", async action=>{
  const user=userEvent.setup();
  const {update}=show([{...custom,editable:true,deletable:true}]);
  await user.click(await screen.findByRole("button",{name:action}));
  const role = action === "Delete" ? "alertdialog" : "dialog";
  const name = action === "Delete" ? "Delete role helper?" : "Edit role: helper";
  expect(await screen.findByRole(role, { name })).toBeVisible();
  update([{...custom,editable:false,deletable:false}]);
  await waitFor(()=>expect(screen.queryByRole("button",{name:action})).toBeNull());
  await waitFor(()=>expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(()=>expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(changed).not.toHaveBeenCalled();
});

it("preserves the draft during temporary read failures and closes on a changed definition",async()=>{
  const current=[{...custom,editable:true}];
  const user=userEvent.setup();
  const {update}=show(current);
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.type(await screen.findByLabelText("Description"),"draft");
  update(current,new APIError(503,"Unavailable"));
  await waitFor(()=>expect(screen.getByRole("button",{name:"Save role"})).toBeDisabled());
  expect(screen.getByDisplayValue("draft")).toBeVisible();
  update(current);
  await waitFor(()=>expect(screen.getByRole("button",{name:"Save role"})).toBeEnabled());
  expect(screen.getByDisplayValue("draft")).toBeVisible();
  update([{...custom,editable:true,permissions:["servers:write"]}]);
  await waitFor(()=>expect(screen.queryByRole("dialog")).toBeNull());
  expect(changed).not.toHaveBeenCalled();
});

it("retains a narrowed selection during catalog failure and allows removing a withdrawn duty",async()=>{
  const current=[{...custom,editable:true,permissions:["servers:read","servers:write"]}];
  const user=userEvent.setup();
  const {client}=show(current);
  const refresh=()=>act(async()=>{await client.invalidateQueries({queryKey:["permission-catalog"]});});
  await user.click(await screen.findByRole("button",{name:"Edit"}));
  await user.click(screen.getByRole("checkbox",{name:/servers:write/}));
  catalog.mockReturnValueOnce(HttpResponse.text("Cannot read catalog",{status:503}));
  await refresh();
  await waitFor(()=>expect(screen.getByRole("button",{name:"Save role"})).toBeDisabled());
  expect(screen.getByRole("checkbox",{name:/servers:write/})).not.toBeChecked();
  expect(screen.getByRole("checkbox",{name:/servers:read/})).toBeDisabled();
  catalog.mockReturnValue({...CATALOG,grantableKeys:["servers:write"]});
  await refresh();
  const retired=await screen.findByRole("checkbox",{name:"servers:read"});
  expect(retired).toBeChecked();
  expect(screen.getByRole("button",{name:"Save role"})).toBeDisabled();
  await user.click(retired);
  expect(screen.getByRole("checkbox",{name:/servers:write/})).not.toBeChecked();
  expect(screen.getByRole("button",{name:"Save role"})).toBeEnabled();
});

it("loads the current catalog and target options when the same operator changes roles", async () => {
  // Keep inactive entries fresh through the transition to expose scope mistakes.
  const client = makeClient();
  client.setDefaultOptions({ queries: { retry: false, gcTime: 60_000, staleTime: 60_000 } });
  const user = userEvent.setup();
  const key = "templates:use";
  const roles = [{ ...custom, permissions: [key], editable: true }];
  const duty = { key, label: key, namespaced: false };
  const groups = [...CATALOG.groups, { resource: "templates", label: "Templates", permissions: [duty] }];
  const panel = (actor: User) => (
    <QueryClientProvider client={client}>
      <PanelRoles key={actor.role} roles={roles} me={actor} readError={null} />
    </QueryClientProvider>
  );
  let region = "East";
  server.use(http.get("/roles/permissions/options", () =>
    HttpResponse.json({ [key]: [{ id: region.toLowerCase() + "-uid", name: region }] })));
  catalog.mockReturnValue({ groups, grantableKeys: [key, "servers:write"] });
  const { rerender } = render(panel(admin));
  await user.click(await screen.findByRole("button", { name: "Edit" }));
  expect(await screen.findByRole("checkbox", { name: /East.*east-uid/ })).toBeInTheDocument();
  expect(screen.getByText("servers:write")).toBeVisible();

  region = "West";
  catalog.mockReturnValue({ groups, grantableKeys: [key] });
  rerender(panel({ ...admin, role: "west", permissions: { "*": ["roles:read", "roles:edit", key] } }));
  await user.click(await screen.findByRole("button", { name: "Edit" }));
  expect(await screen.findByRole("checkbox", { name: /West.*west-uid/ })).toBeInTheDocument();
  expect(screen.queryByText("servers:write")).toBeNull();
  expect(screen.queryByRole("checkbox", { name: /East/ })).toBeNull();
  expect(changed).not.toHaveBeenCalled();
});
