import { expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { TemplateReview } from "./TemplateReview";
import { makeUser } from "@/test/factories";

const policy={identity:"module-origin",permissions:{},declared:{},activatedRecommendations:{},roles:{}};
const path="/access/templates/cs2-league";
const candidate={
  identity:"module-origin",permissions:[{id:"competitive",action:"actions.run",selector:{actionId:"round-start"},definition:"fingerprint",meaning:{requires:["server.view"],check:"reviewed-command-and-effects",transport:"rcon",danger:true}}],
  roles:[{id:"referee",displayName:"Match referee",permissions:["competitive"]}],
  baseRoleAdditions:[{baseRole:"administrator",permissions:["competitive"]}],
  baseRoleRecommendations:[{baseRole:"power-user",permissions:["competitive"]}],
};

function inventory() {
  server.use(
    http.get("/clusters", () => HttpResponse.json({items:[{name:"eu",displayName:"Europe"},{name:"us",displayName:"North America"}]})),
    http.get("/templates", () => HttpResponse.json({items:[{metadata:{name:"cs2-league",uid:"eu-uid"},spec:{displayName:"CS2 League"}}]})),
    http.get("/namespaces", () => HttpResponse.json({namespaces:["games"]})),
    http.get("/servers", ({request}) => {
      expect(new URL(request.url).searchParams.get("namespace")).toBe("games");
      expect(new URL(request.url).searchParams.get("cluster")).toBe("eu");
      return HttpResponse.json({items:[
        {metadata:{name:"match",uid:"match-uid"},spec:{templateRef:{name:"cs2-league"}}},
        {metadata:{name:"unrelated",uid:"other-uid"},spec:{templateRef:{name:"other"}}},
      ]});
    }),
  );
}
async function choose(user: ReturnType<typeof userEvent.setup>, label: string, choice: string) {
  const trigger = await screen.findByRole("button", {name:new RegExp(label)});
  await waitFor(() => expect(trigger).toBeEnabled());
  await user.click(trigger);
  await user.click(await screen.findByRole("option",{name:choice}));
}

it("previews changes for verified aliases and distinguishes matching servers from affected accounts", async()=>{
  inventory();
  const user=userEvent.setup(), save=vi.fn();
  let preview=0;
  server.use(
    http.get(path,({request})=>{
      const q=new URL(request.url).searchParams;
      expect(q.get("cluster")).toBe("eu");
      if (q.has("server")) {
        expect([q.get("namespace"), q.get("server"), q.get("expectedServerUid")]).toEqual(["games", "match", "match-uid"]);
        expect(q.has("expectedTemplateUid")).toBe(false);
        return HttpResponse.json({candidate, policy, templateUid:"pinned-uid", serverUid:"match-uid"});
      }
      expect(q.get("expectedTemplateUid")).toBe("eu-uid");
      return HttpResponse.json({candidate,policy,templateUid:"eu-uid"});
    }),
    http.post(path+"/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"approve"});
      expect(Object.fromEntries(new URL(request.url).searchParams)).toMatchObject({server:"match",expectedTemplateUid:"pinned-uid",expectedServerUid:"match-uid"});
      return HttpResponse.json({
        candidate, selection:{operation:"approve"}, templateUid:"pinned-uid", serverUid:"match-uid",
        preview:"review-"+(++preview),before:policy,after:{...policy,lastDecision:"approve",roles:{referee:candidate.roles[0]},declared:{administrator:["competitive"]},permissions:{competitive:{epoch:1,definition:"fingerprint",grant:{action:"actions.run",selectors:[{actionId:"round-start",template:"module-origin",definition:"fingerprint"}]}}}},
        installations:[{cluster:"eu",template:"cs2-league",uid:"eu-uid"},{cluster:"us",template:"counterstrike",uid:"us-uid"}],
        matchingServers:[{cluster:"eu",namespace:"games",server:"match",uid:"match-uid"},{cluster:"us",namespace:"games",server:"empty",uid:"empty-uid"}],
        affectedServerCount:1,partial:true,future:true,usernames:{"21":"alex","22":"morgan","23":"casey"},
        targets:[{cluster:"eu",namespace:"games",server:"match",uid:"match-uid",userId:21,suspended:true,pendingSetup:true,decisions:[{before:{request:{action:"actions.run"},status:"denied",blocks:[{id:"league-hold"}]},after:{request:{action:"actions.run"},status:"permitted",grants:[{kind:"direct",id:"referee"}]}}]},
          {cluster:"us",namespace:"games",server:"empty",uid:"empty-uid",userId:23,decisions:[{before:{request:{action:"server.view"},status:"denied"},after:{request:{action:"server.view"},status:"permitted"}}]},
          {cluster:"us",namespace:"games",server:"empty",uid:"empty-uid",userId:22,decisions:[{before:{request:{action:"server.view"},status:"permitted"},after:{request:{action:"server.view"},status:"permitted",grants:[{kind:"direct",id:"referee"}]}}]}],
      });
    }),
    http.put(path,async({request})=>{
      expect(Object.fromEntries(new URL(request.url).searchParams)).toMatchObject({expectedTemplateUid:"pinned-uid",expectedServerUid:"match-uid"});
      save(await request.json());
      return preview===1 ? HttpResponse.text("Review has changed",{status:409}) : HttpResponse.json({});
    }),
  );
  renderWithQuery(<TemplateReview/>);
  await choose(user,"Cluster","Europe");
  await user.click(await screen.findByRole("button",{name:/CS2 League.*View roles/}));
  await user.click(screen.getByText("Use a running server’s template revision"));
  await choose(user,"Namespace","games");
  expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull();
  await waitFor(() => expect(screen.getByRole("button",{name:/Running server/})).toBeEnabled());
  await user.click(screen.getByRole("button",{name:/Running server/}));
  expect(screen.queryByRole("option",{name:"unrelated"})).toBeNull();
  await user.click(await screen.findByRole("option",{name:"match"}));
  expect(await screen.findByRole("heading",{name:"Match referee"})).toBeVisible();
  expect(screen.getByRole("heading",{name:"Destructive game actions"})).toBeVisible();
  await user.click(screen.getByText("Advanced permissions"));
  await user.click(screen.getByText("Technical details"));
  expect(screen.getByText(/reviewed-command-and-effects/)).toBeVisible();
  await user.click(screen.getByRole("button",{name:"Review changes"}));
  const impact = within(await screen.findByRole("region",{name:"Review changes"}));
  expect(impact.getByText("2 matching servers checked")).toBeVisible();
  for (const label of ["People gaining or losing access","Servers with access changes"]) {
    expect(impact.getByText(label).nextElementSibling).toHaveTextContent("1");
  }
  expect(impact.getByText(/future servers that use this game template/)).toBeVisible();
  expect(impact.getByText(/Some locations could not be checked/)).toBeVisible();
  await user.click(impact.getByText("Locations checked"));
  expect(impact.getByText(/counterstrike \(us\)/)).toBeVisible();
  await user.click(impact.getByText("Compare all permissions before and after"));
  const grantSummary = impact.getByText(/Administrator · Run named commands · round-start/);
  expect(grantSummary).toBeVisible();
  expect(grantSummary).not.toHaveTextContent("fingerprint");
  await user.click(impact.getByText("Technical details"));
  const exactPolicy = impact.getByText(/"epoch": 1/);
  expect(exactPolicy).toBeVisible();
  expect(exactPolicy).toHaveTextContent("fingerprint");
  expect(exactPolicy).toHaveTextContent("us-uid");
  await user.click(impact.getByText("Account-by-account details"));
  expect(impact.getByRole("heading",{name:/alex.*match/})).toBeVisible();
  expect(impact.getByText("Suspended")).toBeVisible();
  expect(impact.getByText(/after reactivation and account setup/i)).toBeVisible();
  expect(impact.getByText(/source or conditions of access change/)).toBeVisible();
  expect(screen.getByText(/Blocks.*league-hold/)).toBeInTheDocument();
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Enable template access"}));
  await screen.findByText(/Access changed while you were reviewing/);
  expect(save).toHaveBeenCalledWith({operation:"approve",preview:"review-1"});
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Enable template access"}));
  await waitFor(()=>expect(save).toHaveBeenLastCalledWith({operation:"approve",preview:"review-2"}));
  expect(await screen.findByRole("heading",{name:"Match referee"})).toBeInTheDocument();
  await choose(user,"Cluster","North America");
  expect(screen.queryByText("Match referee")).not.toBeInTheDocument();
});

it.each([
  ["Withdraw approved addition", "withdraw-declared", "administrator", "Remove extra permissions"],
  ["Withdraw active recommendation", "withdraw-recommendation", "operator", "Remove optional permissions"],
  ["Preview recommendation", "activate-recommendation", "power-user", "Enable optional permissions"],
])("previews and confirms only the selected source for %s", async (label, operation, base, confirm) => {
  inventory();
  const user = userEvent.setup(), preview = vi.fn(), save = vi.fn();
  const active = { ...policy, permissions:{competitive:{definition:"fingerprint",grant:{action:"actions.run"},epoch:1}},
    declared: {administrator: ["competitive"]}, activatedRecommendations: {operator: ["old-selection"]} };
  server.use(
    http.get(path, () => HttpResponse.json({candidate, policy: active, templateUid:"eu-uid"})),
    http.post(path + "/preview", async ({request}) => {
      preview(await request.json());
      const declared = operation === "withdraw-declared" ? {} : active.declared;
      const activatedRecommendations = operation === "withdraw-recommendation" ? {} : operation === "activate-recommendation"
        ? { ...active.activatedRecommendations, "power-user":["competitive"] } : active.activatedRecommendations;
      return HttpResponse.json({preview: "checked-source", candidate, templateUid:"eu-uid", selection:{operation, base}, before:active,
        after:{...active, lastDecision:operation, declared, activatedRecommendations}, targets:[], partial:false, future:true,
        matchingServers:[], installations:[{cluster:"eu",template:"cs2-league",uid:"eu-uid"}], affectedServerCount:0});
    }),
    http.put(path, async ({request}) => {
      save(await request.json());
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<TemplateReview />);
  await choose(user,"Cluster","Europe");
  await user.click(await screen.findByRole("button",{name:/CS2 League.*View roles/}));
  const openChange = async () => {
    if (operation === "withdraw-declared") await user.click(await screen.findByText("Advanced permissions"));
    await user.click(await screen.findByRole("button", {name: label}));
  };
  await openChange();
  await screen.findByRole("button", {name: confirm});
  expect(preview).toHaveBeenCalledWith({operation, base});
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await openChange();
  await user.click(await screen.findByRole("button", {name: confirm}));
  await waitFor(() => expect(save).toHaveBeenCalledWith({operation, base, preview: "checked-source"}));
});

const initial = { candidate, policy, templateUid:"eu-uid" };
const previewRole = {
  ...initial, selection:{operation:"approve"}, before:policy, preview:"checked", targets:[],
  after:{...policy, lastDecision:"approve", roles:{referee:candidate.roles[0]}, declared:{administrator:["competitive"]},
    permissions:{competitive:{definition:"fingerprint",epoch:1,grant:{action:"actions.run",selectors:[{actionId:"round-start",template:candidate.identity,definition:"fingerprint"}]}}}},
  matchingServers:[], installations:[{cluster:"eu",template:"cs2-league",uid:"eu-uid"}], affectedServerCount:0, partial:false, future:true,
};

const quick = {
  id:"quick:announce",action:"actions.run",selector:{actionId:"announce"},definition:"reviewed-announcement",
  command:"private command",params:[{name:"private parameter"}],
  meaning:{classified:true,transport:"rcon",requires:["server.view"],implementation:{command:"private command"}},
};
const optional = {
  identity:candidate.identity,permissions:[],roles:[],baseRoleAdditions:[],baseRoleRecommendations:[],
  quickActions:[quick,{...quick,id:"quick:save",selector:{actionId:"save"},definition:"reviewed-save"}],
};
const exact = {actionId:"announce",template:candidate.identity,definition:quick.definition};
const publication = {
  ...policy,lastDecision:"publish-permission",
  permissions:{[quick.id]:{definition:quick.definition,epoch:2,grant:{action:"actions.run",selectors:[exact]}}},
};
const permissionsAt = (epoch?: number) => ({[quick.id]:{...publication.permissions[quick.id],epoch}});

it.each([
  {kind:"new permission",operation:"publish-permission",open:"Publish permission",confirm:"Enable permission",prior:policy},
  {kind:"changed definition",operation:"reapprove",open:"Reapprove permission",confirm:"Renew permission approval",
    prior:{...policy,permissions:{[quick.id]:{epoch:1,definition:"old",grant:{action:"actions.run",selectors:[{...exact,definition:"old"}]}}}}},
  {kind:"same definition with a newer approval",operation:"reapprove",open:"Reapprove permission",confirm:"Renew permission approval",
    prior:{identity:policy.identity,permissions:permissionsAt(1)}},
])("previews and confirms only the selected installed action for $kind", async ({operation, open, confirm, prior}) => {
  inventory();
  const user = userEvent.setup(), preview = vi.fn(), save = vi.fn();
  const selection = {operation,id:quick.id};
  const after = {...publication,lastDecision:operation};
  let saved = false;
  server.use(
    http.get(path, () => HttpResponse.json({candidate:optional,policy:saved ? after : prior,templateUid:"eu-uid"})),
    http.post(path+"/preview", async ({request}) => {
      expect(new URL(request.url).searchParams.get("expectedTemplateUid")).toBe("eu-uid");
      preview(await request.json());
      return HttpResponse.json({...previewRole,candidate:optional,selection,before:prior,after,preview:"checked-quick"});
    }),
    http.put(path, async ({request}) => {
      expect(new URL(request.url).searchParams.get("expectedTemplateUid")).toBe("eu-uid");
      save(await request.json());
      saved = true;
      return new HttpResponse(null,{status:204});
    }),
  );
  const {container} = renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  const command = {name:"Run named commands · announce"};
  const choice = within(await screen.findByRole("group",command));
  await user.click(choice.getByRole("button",{name:open}));
  const impact = within(await screen.findByRole("region",{name:"Review changes"}));
  expect(preview.mock.calls).toEqual([[selection]]);
  expect(save).not.toHaveBeenCalled();
  expect(impact.getByText("Uses RCON.")).toBeVisible();
  expect(impact.getByText(/View server/)).toBeVisible();
  await user.click(impact.getByText("Compare all permissions before and after"));
  expect(impact.getAllByText("Optional quick actions").length).toBeGreaterThan(0);
  await user.click(impact.getByText("Technical details"));
  expect(impact.getByText(/"epoch": 2/)).toHaveTextContent(quick.definition);
  expect(container).not.toHaveTextContent(/private command|private parameter/);
  await user.click(screen.getByRole("button",{name:confirm}));
  expect(await screen.findByText("1 of 2 quick actions approved")).toBeVisible();
  expect(save.mock.calls).toEqual([[{...selection,preview:"checked-quick"}]]);
  expect(within(screen.getByRole("group",command)).getByText("Approved")).toBeVisible();
  const remaining = within(screen.getByRole("group",{name:"Run named commands · save"}));
  expect(remaining.getByRole("button",{name:"Publish permission"})).toBeEnabled();
});

it("refuses a bulk preview that also enables an optional quick action", async () => {
  inventory();
  const mixed = {...candidate,quickActions:[quick]};
  const after = {...previewRole.after,permissions:{...previewRole.after.permissions,...publication.permissions}};
  const save = vi.fn();
  server.use(
    http.get(path, () => HttpResponse.json({...initial,candidate:mixed})),
    http.post(path+"/preview", () => HttpResponse.json({...previewRole,candidate:mixed,after})),
    http.put(path, () => { save(); return new HttpResponse(null,{status:204}); }),
  );
  renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  await userEvent.click(await screen.findByRole("button",{name:"Review changes"}));
  await screen.findByText(/Access changed while you were reviewing/);
  expect(screen.queryByRole("button",{name:"Enable template access"})).toBeNull();
  expect(save).not.toHaveBeenCalled();
});

async function expectRefusedQuickPreview(after: object, before = policy) {
  inventory();
  const save = vi.fn();
  const renewal = Object.hasOwn(before.permissions,quick.id);
  const operation = renewal ? "reapprove" : "publish-permission";
  server.use(
    http.get(path, () => HttpResponse.json({...initial,candidate:optional,policy:before})),
    http.post(path+"/preview", () => HttpResponse.json({
      ...previewRole,candidate:optional,selection:{operation,id:quick.id},before,after,
    })),
    http.put(path, () => { save(); return new HttpResponse(null,{status:204}); }),
  );
  renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  const choice = within(await screen.findByRole("group",{name:"Run named commands · announce"}));
  await userEvent.click(choice.getByRole("button",{name:renewal ? "Reapprove permission" : "Publish permission"}));
  await screen.findByText(/Access changed while you were reviewing/);
  expect(screen.queryByRole("button",{name:/Enable permission|Renew permission approval/})).toBeNull();
  expect(save).not.toHaveBeenCalled();
}

it.each([
  ["a broad grant",[]],
  ["another command",[{...exact,actionId:"save"}]],
  ["another installation",[{...exact,template:"other"}]],
  ["another revision",[{...exact,definition:"changed"}]],
  ["an additional selector",[exact,{...exact,actionId:"save"}]],
])("refuses a quick action preview granting %s", async (_label, selectors) => {
  await expectRefusedQuickPreview({...publication,permissions:{[quick.id]:{
    definition:quick.definition,epoch:2,grant:{action:"actions.run",selectors},
  }}});
});

it.each([
  {kind:"an authored grant",change:{permissions:{...publication.permissions,...previewRole.after.permissions}}},
  {kind:"another quick action",change:{permissions:{...publication.permissions,"quick:save":{
    definition:"reviewed-save",epoch:2,grant:{action:"actions.run",selectors:[{...exact,actionId:"save",definition:"reviewed-save"}]},
  }}}},
  {kind:"a template role",change:{roles:previewRole.after.roles}},
  {kind:"a built-in role",change:{declared:previewRole.after.declared}},
  {kind:"a recommendation",change:{activatedRecommendations:{"power-user":["competitive"]}}},
  {kind:"an indirect permission reference",change:{permissions:{[quick.id]:{
    ...publication.permissions[quick.id],grant:{action:"actions.run",selectors:[exact],
      templatePermission:{id:"competitive",template:candidate.identity,definition:"fingerprint"}},
  }}}},
  {kind:"a missing epoch",change:{permissions:permissionsAt()}},
  {kind:"a zero epoch",change:{permissions:permissionsAt(0)}},
  {kind:"a fractional epoch",change:{permissions:permissionsAt(1.5)}},
])("refuses a quick action preview with $kind", async ({change}) => {
  await expectRefusedQuickPreview({...publication,...change});
});

it.each([1,2])("refuses a renewal that moves approval epoch 2 to %i", async epoch => {
  await expectRefusedQuickPreview({...publication,lastDecision:"reapprove",permissions:permissionsAt(epoch)},publication);
});

it("refuses a renewal with an invalid previous approval epoch", async () => {
  await expectRefusedQuickPreview({...publication,lastDecision:"reapprove"},{...policy,permissions:permissionsAt(0)});
});

it.each([
  ["another installation", {templateUid:"replacement"}],
  ["an unexpected running server", {serverUid:"other"}],
  ["an updated package", {candidate:{...candidate,roles:[]}}],
  ["a changed prior policy", {before:{...policy,lastDecision:"reject"}}],
  ["an unrelated selection", {selection:{operation:"reject"}}],
  ["a different result", {after:{...previewRole.after,identity:"fork"}}],
  ["an inconsistent count", {affectedServerCount:1}],
  ["an incomplete response", {matchingServers:undefined}],
  ["a missing receipt", {preview:""}],
])("does not confirm %s from the preview", async (_label, change) => {
  inventory();
  const save = vi.fn();
  server.use(
    http.get(path, () => HttpResponse.json(initial)),
    http.post(path + "/preview", () => HttpResponse.json({...previewRole,...change})),
    http.put(path, () => { save(); return new HttpResponse(null,{status:204}); }),
  );
  renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  await userEvent.click(await screen.findByRole("button",{name:"Review changes"}));
  await screen.findByText(/Access changed while you were reviewing/);
  expect(screen.queryByRole("button",{name:"Enable template access"})).toBeNull();
  expect(save).not.toHaveBeenCalled();
});

it("preserves an identical review across polling but withdraws it on a package change and a denied read", async () => {
  inventory();
  let next = initial;
  let denied = false;
  server.use(
    http.get(path, () => denied ? new HttpResponse(null,{status:403}) : HttpResponse.json(next)),
    http.post(path + "/preview", () => HttpResponse.json(previewRole)),
  );
  const {client} = renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  await userEvent.click(await screen.findByRole("button",{name:"Review changes"}));
  const confirm = await screen.findByRole("button",{name:"Enable template access"});
  const refresh = () => client.refetchQueries({queryKey:["access","template"]});
  await act(refresh);
  expect(confirm).toBeEnabled();
  next = {...initial,candidate:{...candidate,roles:[{...candidate.roles[0],displayName:"New referee"}]}};
  await act(refresh);
  await screen.findByRole("heading",{name:"New referee"});
  expect(confirm).not.toBeInTheDocument();
  denied = true;
  await act(refresh);
  await waitFor(() => expect(screen.queryByText("New referee")).toBeNull());
  expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull();
});

it("does not offer a template author or server administrator the protected review", async () => {
  const inventoryRead = vi.fn(), policyRead = vi.fn();
  server.use(
    http.get("/users/me", () => HttpResponse.json(makeUser({role:"author", permissions:{"*":["templates:read","templates:write","servers:write"]}}))),
    http.get("/templates", () => { inventoryRead(); return HttpResponse.json({items:[]}); }),
    http.get(path, () => { policyRead(); return HttpResponse.json(initial); }),
  );
  const {client} = renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(inventoryRead).not.toHaveBeenCalled();
  expect(policyRead).not.toHaveBeenCalled();
  expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull();
});

it("requires selecting a replacement running server again and rejects an unverified response", async () => {
  inventory();
  const user = userEvent.setup();
  let uid = "first";
  const reads: string[] = [];
  server.use(
    http.get("/servers", () => HttpResponse.json({items:[{metadata:{name:"match",uid},spec:{templateRef:{name:"cs2-league"}}}]})),
    http.get(path, ({request}) => {
      const query = new URL(request.url).searchParams;
      if (!query.has("server")) return HttpResponse.json(initial);
      reads.push(query.get("expectedServerUid") ?? "");
      return HttpResponse.json({...initial,templateUid:"earlier-template",serverUid:"first"});
    }),
  );
  const {client} = renderWithQuery(<TemplateReview location={{cluster:"eu",template:"cs2-league"}}/>);
  await user.click(await screen.findByText("Use a running server’s template revision"));
  await choose(user,"Namespace","games");
  await choose(user,"Running server","match");
  await screen.findByRole("button",{name:"Review changes"});
  uid = "second";
  await act(async () => { await client.refetchQueries({queryKey:["template-access-servers"]}); });
  await waitFor(() => expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull());
  expect(reads).toEqual(["first"]);
  await choose(user,"Running server","match");
  expect(await screen.findByText(/could not verify this game template/)).toBeVisible();
  expect(reads).toEqual(["first","second"]);
  expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull();
});
