import { expect, it } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { ServerMembers, type MemberOptions } from "./ServerMembers";

it.each(["create", "delete", "grant"])("removes a stale %s decision without waiting for a rejected mutation", async kind => {
  const user = userEvent.setup();
  const target = {cluster:"east", namespace:"games", name:"survival", uid:"a"};
  const base = "/servers/survival/access";
  let allowed = true;
  const role = {id:"srv-scorer", name:"Scorer", serverOnly:true, grants:[{action:"server.view"}]};
  server.use(
    http.get(base + "/members/options", () => HttpResponse.json({
      uid:target.uid, roles:[role], grants: allowed || kind !== "grant" ? role.grants : [],
      decisions:[], management:{view:true, createRole:allowed || kind === "grant", remove:allowed},
    })),
    http.get(base + "/members", () => HttpResponse.json([])),
  );
  const {client} = renderWithQuery(<ServerMembers target={target}/>);
  if (kind === "delete") {
    await user.click(await screen.findByRole("button", {name:"Server roles"}));
    await user.click(screen.getByRole("button", {name:"Delete"}));
    expect(screen.getByRole("dialog", {name:"Delete Scorer?"})).toBeVisible();
  } else {
    await user.click(await screen.findByRole("button", {name:"Create Role"}));
    const dialog = within(screen.getByRole("dialog"));
    await user.type(dialog.getByRole("textbox", {name:"Role name"}), "Custom role");
    await user.click(dialog.getByRole("checkbox", {name:"View server"}));
    expect(dialog.getByRole("button", {name:"Create Role"})).toBeEnabled();
  }
  allowed = false;
  await act(async () => { await client.invalidateQueries(); });
  if (kind === "grant") {
    const dialog = within(screen.getByRole("dialog"));
    await waitFor(() => expect(dialog.getByRole("button", {name:"Create Role"})).toBeDisabled());
    expect(dialog.getByRole("checkbox", {name:"View server"})).toBeChecked();
    await user.click(dialog.getByRole("checkbox", {name:"View server"}));
    expect(dialog.queryByRole("checkbox", {name:"View server"})).toBeNull();
  } else await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("creates a role on the active UID, offers it for invites, and deletes an unused local role", async () => {
  const user = userEvent.setup();
  const target = {cluster:"chicago",namespace:"games",name:"survival",uid:"uid-survival"};
  const roles: MemberOptions["roles"] = [{id:"viewer",name:"Viewer",grants:[{action:"server.view"}]}];
  const retained: MemberOptions["grants"] = [];
  const base = "/servers/survival/access";
  function verify(request: Request) {
    const query = new URL(request.url).searchParams;
    expect([query.get("cluster"),query.get("namespace"),request.headers.get("X-Gameplane-Server-UID")]).toEqual(["chicago","games","uid-survival"]);
  }
  server.use(
    http.get(base+"/members/options",()=>HttpResponse.json({uid:target.uid, roles, grants:[{action:"server.view"}], decisions:[],
      unassignableLocalRoles:[{id:"srv-withdrawn",name:"Former referee",serverOnly:true,grants:[]}],
      management:{view:true,invite:true,lookupAccounts:true,createRole:true,remove:true}})),
    http.get(base+"/members",()=>HttpResponse.json([])),
    http.post(base+"/roles",async ({request})=>{
      verify(request);
      const data = await request.json() as {name:string; grants:MemberOptions["grants"]};
      expect(data).toEqual({name:"Event host",grants:[{action:"server.view"}]});
      retained.push(...data.grants);
      const role = {id:"srv-example",name:data.name,grants:data.grants,serverOnly:true};
      roles.push(role);
      return HttpResponse.json(role,{status:201});
    }),
    http.delete(base+"/roles/srv-example",({request})=>{
      verify(request);
      roles.splice(1);
      return new HttpResponse(null,{status:204});
    }),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Create Role"}));
  let dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("button",{name:"Create Role"})).toBeDisabled();
  await user.type(dialog.getByRole("textbox",{name:"Role name"}),"Event host");
  await user.type(dialog.getByRole("searchbox",{name:"Find an action"}),"View server");
  await user.click(dialog.getByText("View server",{exact:true}));
  await user.click(dialog.getByRole("button",{name:"Create Role"}));
  await user.click(await screen.findByRole("button",{name:"Invite member"}));
  await user.click(screen.getByRole("radio",{name:"Named roles"}));
  expect(await screen.findByRole("checkbox",{name:"Event host"})).not.toBeChecked();
  expect(screen.queryByRole("checkbox",{name:"Former referee"})).toBeNull();
  expect(retained).toEqual([{action:"server.view"}]);
  await user.click(screen.getByRole("button",{name:"Cancel"}));
  await user.click(await screen.findByRole("button",{name:"Server roles"}));
  dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText("Event host")).toBeInTheDocument();
  expect(dialog.getByText("Former referee")).toBeVisible();
  expect(dialog.getByText("This role is unavailable for new assignments on this server.")).toBeVisible();
  expect(dialog.queryByText("Viewer")).toBeNull();
  const eventHost = within(dialog.getByText("Event host").closest("li")!);
  await user.click(eventHost.getByRole("button",{name:"Delete"}));
  await user.click(within(screen.getByRole("dialog",{name:"Delete Event host?"})).getByRole("button",{name:"Delete"}));
  await waitFor(() => expect(roles.map(role=>role.id)).toEqual(["viewer"]));
});
