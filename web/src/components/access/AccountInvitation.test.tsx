import { expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { AccountInvitation } from "./AccountInvitation";

const target = {cluster:"west",namespace:"games",name:"survival",uid:"abc"};
const next = {...target,name:"staging",uid:"def"};
const stale = {...target,name:"removed",uid:"old"};
const options = (uid:string) => ({uid, roles:[{id:"reader",name:"Match reader"}], grants:[{action:"server.view"}], management:{invite:true}});
const role = "@assigned-servers-only";
const label = (t:typeof target) => [t.cluster,t.namespace,t.name].join(" / ");

it("requires explicit grants on each immutable server and confirms only the freshly reviewed invitation", async () => {
  const user = userEvent.setup(), ordinary = vi.fn(), closed = vi.fn();
  const preview = vi.fn(), save = vi.fn();
  server.use(
    http.get("/fleet/servers", () => HttpResponse.json({items:[target,next,stale].map(t => ({target:t})),issues:[]})),
    http.get("/servers/:server/access/members/options", ({params,request}) => {
      const selected = [target,next,stale].find(t => t.name === params.server)!;
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe(selected.uid);
      const q = new URL(request.url).searchParams;
      expect([q.get("cluster"),q.get("namespace")]).toEqual([selected.cluster,selected.namespace]);
      return HttpResponse.json(options(selected === stale ? "replacement" : selected.uid));
    }),
    http.post("/users/invitations/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({preview:"review-"+preview.mock.calls.length,targets:[target,next].map(t=>({uid:t.uid,decisions:[]}))});
    }),
    http.post("/users/invitations", async ({request}) => {
      save(await request.json());
      return save.mock.calls.length===1 ? HttpResponse.json({detail:"Policy changed"}, {status:409}) : HttpResponse.json({id:28});
    }),
  );
  renderWithQuery(<AccountInvitation open onOpenChange={closed} onInvite={ordinary} roles={[role]} contactFieldsOptional disableSubmitUntilValid submitLabel="Create user" />);
  await user.type(screen.getByLabelText("Username"),"alex");
  expect(screen.getByRole("button",{name:"Create user"})).toBeDisabled();
  await user.click(document.querySelector("#invite-role")!);
  await user.click(await screen.findByRole("option",{name:"Assigned servers only"}));
  await user.click(screen.getByRole("button",{name:"Add server access"}));
  const picker = within(screen.getByRole("group",{name:"Server access"}));
  const add = async (t:typeof target) => {
    await user.click(picker.getByRole("button", {name:/Server access/i}));
    await user.type(await screen.findByPlaceholderText("Server access"), t.name);
    await user.click(await screen.findByRole("option",{name:label(t)}));
    await user.click(picker.getByRole("button",{name:"Add"}));
    return within(picker.getByRole("group",{name:label(t)}));
  };
  const removed = await add(stale);
  await removed.findByRole("alert");
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled();
  await user.click(removed.getByRole("button",{name:"Remove"}));
  const first = await add(target);
  await user.click(await first.findByRole("radio",{name:"Named roles"}));
  await user.click(first.getByRole("checkbox",{name:"Match reader"}));
  const second = await add(next);
  await user.click(await second.findByRole("radio",{name:"Custom permissions"}));
  await user.click(second.getByRole("checkbox",{name:"View server"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const review = within(await screen.findByRole("dialog", { name: "Preview impact" }));
  for (const selected of [target, next]) {
    const group = within(review.getByRole("group", { name: label(selected) }));
    expect(group.getByRole("heading", { name: selected.name })).toBeInTheDocument();
    expect(group.getByText(selected.uid).closest("details")).not.toHaveAttribute("open");
  }
  expect(screen.getByText(/alex.*Assigned servers only/)).toBeInTheDocument();
  expect(screen.queryByText(/@assigned-servers-only/)).not.toBeInTheDocument();
  const body = {account:{username:"alex",role},targets:[{...target,roleIds:["reader"],grants:[]},{...next,roleIds:[],grants:[{action:"server.view"}]}]};
  expect(preview).toHaveBeenCalledWith(body);
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await screen.findByRole("alert");
  expect(closed).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(closed).toHaveBeenCalledWith(false));
  expect(save.mock.calls.map(([v])=>v)).toEqual([{...body,preview:"review-1"},{...body,preview:"review-2"}]);
  expect(ordinary).not.toHaveBeenCalled();
});
