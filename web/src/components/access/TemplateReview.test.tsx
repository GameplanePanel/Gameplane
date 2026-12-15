import { expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { TemplateReview } from "./TemplateReview";

const policy={permissions:{},declared:{},activatedRecommendations:{},roles:{}};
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
    http.get("/templates", () => HttpResponse.json({items:[{metadata:{name:"cs2-league"},spec:{displayName:"CS2 League"}}]})),
    http.get("/namespaces", () => HttpResponse.json({namespaces:["games"]})),
    http.get("/servers", ({request}) => {
      expect(new URL(request.url).searchParams.get("namespace")).toBe("games");
      expect(new URL(request.url).searchParams.get("cluster")).toBe("eu");
      return HttpResponse.json({items:[
        {metadata:{name:"match"},spec:{templateRef:{name:"cs2-league"}}},
        {metadata:{name:"unrelated"},spec:{templateRef:{name:"other"}}},
      ]});
    }),
  );
}
async function choose(user: ReturnType<typeof userEvent.setup>, label: string, choice: string) {
  const trigger = screen.getByRole("button", {name:new RegExp(label)});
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
      if (q.has("server")) expect([q.get("namespace"),q.get("server")]).toEqual(["games","match"]);
      return HttpResponse.json({candidate,policy});
    }),
    http.post(path+"/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"approve"});
      expect(new URL(request.url).searchParams.get("server")).toBe("match");
      return HttpResponse.json({
        preview:"review-"+(++preview),before:policy,after:{...policy,declared:{administrator:["competitive"]},permissions:{competitive:{epoch:1,definition:"fingerprint",grant:{action:"actions.run",selectors:[{actionId:"round-start",template:"module-origin",definition:"fingerprint"}]}}}},
        installations:[{cluster:"eu",template:"cs2-league",uid:"eu-uid"},{cluster:"us",template:"counterstrike",uid:"us-uid"}],
        matchingServers:[{cluster:"eu",namespace:"games",server:"match",uid:"match-uid"},{cluster:"us",namespace:"games",server:"empty",uid:"empty-uid"}],
        affectedServerCount:1,partial:true,future:true,usernames:{"21":"alex","22":"morgan","23":"casey"},
        targets:[{cluster:"eu",namespace:"games",server:"match",uid:"match-uid",userId:21,suspended:true,pendingSetup:true,decisions:[{before:{request:{action:"actions.run"},status:"denied",blocks:[{id:"league-hold"}]},after:{request:{action:"actions.run"},status:"permitted",grants:[{kind:"direct",id:"referee"}]}}]},
          {cluster:"us",namespace:"games",server:"empty",uid:"empty-uid",userId:23,decisions:[{before:{request:{action:"server.view"},status:"denied"},after:{request:{action:"server.view"},status:"permitted"}}]},
          {cluster:"us",namespace:"games",server:"empty",uid:"empty-uid",userId:22,decisions:[{before:{request:{action:"server.view"},status:"permitted"},after:{request:{action:"server.view"},status:"permitted",grants:[{kind:"direct",id:"referee"}]}}]}],
      });
    }),
    http.put(path,async({request})=>{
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
    http.get(path, () => HttpResponse.json({candidate, policy: active})),
    http.post(path + "/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({preview: "checked-source", before: active, after: policy, targets: [], partial: false, future: true});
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
