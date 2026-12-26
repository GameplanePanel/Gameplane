import { expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { AccountSupport } from "./AccountSupport";

const alex = {id:7,username:"alex"};
function identity(keys:string[]) {
  server.use(http.get("/users/me",()=>HttpResponse.json({id:2,username:"service-desk",role:"support",permissions:{"*":keys}})));
}
function support(directory:typeof alex[] = []) {
  const callbacks = {onPassword:vi.fn(),onSftp:vi.fn(),onTokens:vi.fn(),onDelete:vi.fn()};
  const {client} = renderWithQuery(<AccountSupport directory={directory} {...callbacks}/>);
  return {...callbacks,client};
}

it("can inspect a single credential by account number without reading a profile or the directory", async () => {
  identity(["userTokens:read"]);
  const lookup = vi.fn(), profile = vi.fn();
  server.use(http.get("/users/lookup",()=>{lookup();return HttpResponse.json(alex);}),
    http.get("/users/7/profile",()=>{profile();return HttpResponse.json(alex);}));
  const controls = support();
  const input = await screen.findByRole("spinbutton",{name:"Account ID"});
  await userEvent.type(input,"0");
  expect(screen.getByRole("button",{name:"Find account"})).toBeDisabled();
  await userEvent.clear(input);
  await userEvent.type(input,"7");
  await userEvent.click(screen.getByRole("button",{name:"Find account"}));
  await userEvent.click(await screen.findByRole("button",{name:"MCP tokens"}));
  expect(controls.onTokens).toHaveBeenCalledWith({id:7,username:"#7"});
  for(const name of ["Reset password","SFTP access","Delete account"]) expect(screen.queryByRole("button",{name})).toBeNull();
  expect(lookup).not.toHaveBeenCalled();
  expect(profile).not.toHaveBeenCalled();
});

it("shows directory-only results without an inactive account picker or a lookup", async () => {
  identity(["users:list"]);
  const lookup = vi.fn();
  server.use(http.get("/users/lookup", () => {lookup(); return HttpResponse.json(alex);}));
  const {client} = support([alex]);
  await waitFor(() => expect(client.getQueryState(["me"])?.status).toBe("success"));
  expect(await screen.findByText("alex")).toBeVisible();
  expect(screen.queryByRole("button", {name:"alex"})).toBeNull();
  expect(screen.queryByRole("button", {name:"Find account"})).toBeNull();
  expect(lookup).not.toHaveBeenCalled();
});

it("edits contact fields, assigns only transferable roles, and rechecks both sign-in directions", async () => {
  const user=userEvent.setup();
  identity(["users:lookup","users:profile:read","users:edit","users:assignRole","roles:read","users:enable","users:disable","users:delete","users:resetPassword","userTokens:read","userSftp:read"]);
  let current = {...alex,email:"alex@example.test",displayName:"Alex",primaryRole:"@assigned-servers-only",suspended:false,localCredential:true,editable:true};
  const patch = vi.fn(), lookup = vi.fn();
  server.use(
    http.get("/users/lookup",({request})=>{lookup(new URL(request.url).searchParams.get("username"));return HttpResponse.json(alex);}),
    http.get("/users/7/profile",()=>HttpResponse.json(current)),
    http.get("/roles",()=>HttpResponse.json([{name:"@assigned-servers-only",transferable:true},{name:"ops",transferable:true},{name:"admin",transferable:false},{name:"legacy",permissions:[]}])),
    http.patch("/users/7",async({request})=>{
      const fields=await request.json() as {role?:string;displayName?:string;email?:string};
      patch(fields);
      current={...current,...fields,primaryRole:fields.role??current.primaryRole};
      return HttpResponse.json(current);
    }),
    http.post("/users/7/disable",()=>{current={...current,suspended:true};return HttpResponse.json({});}),
    http.post("/users/7/enable",()=>{current={...current,suspended:false};return HttpResponse.json({});}),
  );
  const controls=support([alex]);
  await user.click(await screen.findByRole("button",{name:"alex"}));
  const name=await screen.findByRole("textbox",{name:"Display name"});
  await user.clear(name); await user.type(name,"Alex M");
  await user.click(screen.getByRole("button",{name:"Save profile"}));
  await waitFor(()=>expect(patch).toHaveBeenCalledWith({displayName:"Alex M"}));
  const rolePicker = document.getElementById("account-support-role-7")!;
  await waitFor(() => expect(rolePicker).toHaveTextContent("Assigned servers only"));
  await waitFor(() => expect(rolePicker).toBeEnabled());
  await user.click(rolePicker);
  expect(screen.queryByRole("option",{name:"admin"})).toBeNull();
  expect(screen.queryByRole("option",{name:"legacy"})).toBeNull();
  await user.click(await screen.findByRole("option",{name:"ops"}));
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(patch).toHaveBeenCalledWith({role:"ops"}));
  await waitFor(() => expect(screen.getByRole("button",{name:"Suspend account"})).toBeEnabled());
  await user.click(screen.getByRole("button",{name:"Suspend account"}));
  await waitFor(() => expect(screen.getByRole("button",{name:"Reactivate account"})).toBeEnabled());
  await user.click(await screen.findByRole("button",{name:"Reactivate account"}));
  await screen.findByRole("button",{name:"Suspend account"});
  for(const [label,handler] of [["Reset password",controls.onPassword],["MCP tokens",controls.onTokens],["SFTP access",controls.onSftp],["Delete account",controls.onDelete]] as const) {
    await user.click(screen.getByRole("button",{name:label}));
    expect(handler).toHaveBeenCalledWith(expect.objectContaining(alex));
  }
  await user.type(screen.getByRole("textbox",{name:"Exact username"}),"alex");
  await user.click(screen.getByRole("button",{name:"Find account"}));
  await waitFor(()=>expect(lookup).toHaveBeenCalledWith("alex"));
});

it("shows a protected account read-only and drops cached contact fields when profile access ends", async () => {
  const user = userEvent.setup();
  identity(["users:profile:read","users:edit","users:disable","users:delete","users:resetPassword","userTokens:read"]);
  server.use(http.get("/users/7/profile",()=>HttpResponse.json({...alex,editable:false,displayName:"Protected account",email:"protected@example.test",suspended:false,localCredential:true})));
  const {client,onTokens} = support([alex]);
  await user.click(await screen.findByRole("button",{name:"alex"}));
  await screen.findByText(/protected@example\.test/);
  for (const name of ["Save profile","Suspend account","Delete account","Reset password"])
    expect(screen.queryByRole("button",{name})).toBeNull();
  await user.click(screen.getByRole("button",{name:"MCP tokens"}));
  expect(onTokens).toHaveBeenCalledWith(expect.objectContaining({id:7,editable:false}));
  identity(["userTokens:read"]);
  await act(async()=>{await client.invalidateQueries({queryKey:["me"]});});
  await waitFor(()=>expect(screen.queryByText(/protected@example\.test/)).toBeNull());
  expect(screen.getByRole("button",{name:"MCP tokens"})).toBeEnabled();
});

it("uses the profile's renewal mode, closes if revoked, and never resets a missing credential", async () => {
  identity(["users:lookup", "users:profile:read", "users:invite", "users:resetPassword"]);
  let eligible = true;
  const issue = vi.fn();
  server.use(
    http.get("/users/7/profile", () => HttpResponse.json({...alex, suspended: false, editable: true,
      localCredential: false, enrollment: eligible ? "email" : undefined})),
    http.post("/users/7/invitation", () => { issue(); return HttpResponse.json({userId: 7, status: "emailed"}); }),
  );
  const {client} = support([alex]);
  await userEvent.click(await screen.findByRole("button", {name: "alex"}));
  await userEvent.click(await screen.findByRole("button", {name: "Account setup"}));
  expect(screen.queryByRole("button", {name: "Reset password"})).toBeNull();
  expect(await screen.findByRole("button", {name: "Resend invitation"})).toBeVisible();
  eligible = false;
  await act(async () => { await client.invalidateQueries({queryKey: ["users", "profile"]}); });
  await waitFor(() => expect(screen.queryByRole("dialog", {name: "Account setup"})).toBeNull());
  expect(screen.queryByRole("button", {name: "Account setup"})).toBeNull();
  expect(issue).not.toHaveBeenCalled();
});
