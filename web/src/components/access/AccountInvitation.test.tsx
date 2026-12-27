import { expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { AccountInvitation } from "./AccountInvitation";

const target = {cluster:"west",namespace:"games",name:"survival",uid:"abc"};
const next = {...target,name:"staging",uid:"def"};
const stale = {...target,name:"removed",uid:"old"};
const options = (uid:string) => ({uid, roles:[{id:"reader",name:"Match reader"}], grants:[{action:"server.view"}], management:{view:true, invite:true}});
const role = "@assigned-servers-only";
const label = (t:typeof target) => [t.cluster,t.namespace,t.name].join(" / ");

it("warns about partial invitation inventory and requests an exact scope without losing the draft", async () => {
  const user = userEvent.setup();
  const filters = vi.fn();
  const remote = {...next, cluster: "east", namespace: "extra-games"};
  server.use(
    http.get("/fleet/servers", ({request}) => {
      const q = new URL(request.url).searchParams;
      filters(q.get("cluster"), q.get("namespace"));
      if (q.get("cluster") === remote.cluster && q.get("namespace") === remote.namespace) {
        return HttpResponse.json({items: [{target: remote}], partial: false, issues: []});
      }
      return HttpResponse.json({
        items: [{target}], partial: true,
        issues: [{cluster: "east", namespace: "games", code: "unavailable", message: "Inventory is unavailable for this scope"}],
      });
    }),
    http.get("/servers/:server/access/members/options", () => HttpResponse.json(options(target.uid))),
  );
  renderWithQuery(<AccountInvitation open onOpenChange={vi.fn()} roles={[role]} canInvitePending canSetInitialPassword />);
  await user.type(screen.getByLabelText("Username"), "alex");
  await user.click(screen.getByRole("button", {name: "Add server access"}));
  const picker = within(screen.getByRole("group", {name: "Server access"}));
  expect(await picker.findByText("Results are partial.")).toBeVisible();
  expect(picker.getByText(/east \/ games.*Inventory is unavailable/)).toBeVisible();
  await user.click(picker.getByRole("button", {name: /Server access/i}));
  await user.click(await screen.findByRole("option", {name: label(target)}));
  await user.click(picker.getByRole("button", {name: "Add"}));
  const assignment = within(picker.getByRole("group", {name: label(target)}));
  await user.click(await assignment.findByRole("radio", {name: "Named roles"}));
  await user.type(picker.getByRole("textbox", {name: "Cluster name"}), " east ");
  await user.type(picker.getByRole("textbox", {name: "Namespace"}), remote.namespace);
  expect(filters).not.toHaveBeenCalledWith(remote.cluster, remote.namespace);
  await user.click(picker.getByRole("button", {name: "Filter servers"}));
  await waitFor(() => expect(filters).toHaveBeenCalledWith(remote.cluster, remote.namespace));
  await user.click(picker.getByRole("button", {name: /Server access/i}));
  await user.click(await screen.findByRole("option", {name: label(remote)}));
  expect(picker.queryByText("Results are partial.")).toBeNull();
  expect(picker.getByRole("button", {name: "Add"})).toBeEnabled();
  await user.click(picker.getByRole("button", {name: "Clear filters"}));
  expect(await picker.findByText("Results are partial.")).toBeVisible();
  expect(picker.getByRole("button", {name: "Add"})).toBeDisabled();
  expect(screen.getByLabelText("Username")).toHaveValue("alex");
  expect(assignment.getByRole("radio", {name: "Named roles"})).toBeChecked();
});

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
    http.post("/users", () => { ordinary(); return HttpResponse.json({id: 1}); }),
    http.post("/users/invitations/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({preview:"review-"+preview.mock.calls.length,targets:[target,next].map(t=>({uid:t.uid,decisions:[]}))});
    }),
    http.post("/users/invitations", async ({request}) => {
      save(await request.json());
      return save.mock.calls.length===1 ? HttpResponse.json({detail:"Policy changed"}, {status:409})
        : HttpResponse.json({id:28, account: {userId:28, status:"manual", setupUrl:"https://panel.test/login#invite=one-use"}});
    }),
  );
  renderWithQuery(<AccountInvitation open onOpenChange={closed} roles={[role]} canInvitePending canSetInitialPassword />);
  await user.type(screen.getByLabelText("Username"),"alex");
  expect(screen.getByRole("button",{name:"Send invitation"})).toBeDisabled();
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
  expect(await screen.findByLabelText("Private setup link")).toHaveValue("https://panel.test/login#invite=one-use");
  await user.click(screen.getByRole("button", {name: "Done"}));
  await waitFor(()=>expect(closed).toHaveBeenCalledWith(false));
  expect(save.mock.calls.map(([v])=>v)).toEqual([{...body,preview:"review-1"},{...body,preview:"review-2"}]);
  expect(ordinary).not.toHaveBeenCalled();
});

it.each(["identity", "changed roles", "withdrawn invitation"])("rejects stale combined invitations after %s changes", async scenario => {
  const user = userEvent.setup();
  let current = options(target.uid);
  const save = vi.fn();
  server.use(
    http.get("/fleet/servers", () => HttpResponse.json({items:[{target}], issues:[]})),
    http.get("/servers/survival/access/members/options", () => HttpResponse.json(current)),
    http.post("/users/invitations/preview", () => HttpResponse.json({
      preview:"token", targets:[{uid: scenario === "identity" ? next.uid : target.uid, decisions:[]}],
    })),
    http.post("/users/invitations", () => { save(); return HttpResponse.json({id: 28}); }),
  );
  const {client} = renderWithQuery(<AccountInvitation open onOpenChange={vi.fn()} roles={[role]} canInvitePending canSetInitialPassword />);
  await user.type(screen.getByLabelText("Username"), "alex");
  await user.click(document.getElementById("invite-role")!);
  await user.click(await screen.findByRole("option", {name: "Assigned servers only"}));
  await user.click(screen.getByRole("button", {name: "Add server access"}));
  const picker = within(screen.getByRole("group", {name: "Server access"}));
  await user.click(picker.getByRole("button", {name:/Server access/i}));
  await user.click(await screen.findByRole("option", {name: label(target)}));
  await user.click(picker.getByRole("button", {name:"Add"}));
  await user.click(await screen.findByRole("radio", {name:"Named roles"}));
  await user.click(screen.getByRole("checkbox", {name: "Match reader"}));
  await user.click(screen.getByRole("button", {name:"Preview impact"}));
  if (scenario === "identity") await screen.findByRole("alert");
  else {
    await screen.findByRole("button", {name: "Confirm change"});
    current = scenario === "changed roles" ? {...current, roles: []} : {...current, management: {view:true, invite:false}};
    await act(async () => { await client.invalidateQueries({queryKey:["invitation-options"]}); });
  }
  await waitFor(() => expect(screen.queryByRole("button", {name:"Confirm change"})).toBeNull());
  expect(await screen.findByLabelText("Username")).toHaveValue("alex");
  expect(save).not.toHaveBeenCalled();
});
