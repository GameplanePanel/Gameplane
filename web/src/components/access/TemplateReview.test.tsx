import { expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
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

it("previews changes for verified aliases and distinguishes matching servers from affected accounts", async()=>{
  const user=userEvent.setup(), save=vi.fn();
  let preview=0;
  server.use(
    http.get(path,({request})=>{
      const q=new URL(request.url).searchParams;
      expect([q.get("cluster"),q.get("namespace"),q.get("server")]).toEqual(["eu","games","match"]);
      return HttpResponse.json({candidate,policy});
    }),
    http.post(path+"/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"approve"});
      return HttpResponse.json({
        preview:"review-"+(++preview),before:policy,after:{...policy,declared:{administrator:["competitive"]},permissions:{competitive:{epoch:1,definition:"fingerprint",grant:{action:"actions.run",selectors:[{actionId:"round-start",template:"module-origin",definition:"fingerprint"}]}}}},
        installations:[{cluster:"eu",template:"cs2-league",uid:"eu-uid"},{cluster:"us",template:"counterstrike",uid:"us-uid"}],
        matchingServers:[{cluster:"eu",namespace:"games",server:"match",uid:"match-uid"},{cluster:"us",namespace:"games",server:"empty",uid:"empty-uid"}],
        affectedServerCount:1,partial:true,future:true,
        targets:[{cluster:"eu",namespace:"games",server:"match",uid:"match-uid",userId:21,decisions:[{before:{request:{action:"actions.run"},status:"denied",blocks:[{id:"league-hold"}]},after:{request:{action:"actions.run"},status:"permitted",grants:[{kind:"direct",id:"referee"}]}}]}],
      });
    }),
    http.put(path,async({request})=>{
      save(await request.json());
      return preview===1 ? HttpResponse.text("Review has changed",{status:409}) : HttpResponse.json({});
    }),
  );
  renderWithQuery(<TemplateReview/>);
  expect(screen.getByText(/A proposal lists the permissions and roles/)).toBeVisible();
  const open=screen.getByRole("button",{name:"View requested access"});
  expect(open).toBeDisabled();
  await user.type(screen.getByRole("combobox",{name:"Cluster"}),"eu");
  await user.type(screen.getByRole("combobox",{name:"Installed template"}),"cs2-league");
  await user.click(screen.getByText("Use a running server’s template revision"));
  await user.type(screen.getByRole("textbox",{name:"Running server (optional)"}),"match");
  expect(open).toBeDisabled();
  await user.type(screen.getByRole("textbox",{name:"Namespace"}),"games");
  await user.click(open);
  await screen.findByText("Match referee");
  await user.click(screen.getByText(/^competitive · /));
  expect(screen.getByText("reviewed-command-and-effects")).toBeVisible();
  expect(screen.getByText("The template marks this game action as destructive.")).toBeVisible();
  await user.click(screen.getByRole("button",{name:"Approve proposal"}));
  expect(await screen.findByText("us / counterstrike / us-uid")).toBeInTheDocument();
  expect(screen.getByText("2 visible servers match")).toBeInTheDocument();
  expect(screen.getByText("1 visible server affected")).toBeInTheDocument();
  expect(screen.getByText("Base role additions")).toBeInTheDocument();
  expect(screen.getByText("administrator · competitive")).toBeInTheDocument();
  const permission = screen.getByText(/competitive \(approval 1\) · /);
  expect(permission).toHaveTextContent("round-start");
  expect(permission).not.toHaveTextContent("fingerprint");
  expect(screen.getByText(/matching future servers/)).toBeInTheDocument();
  expect(screen.getByText("Some workload scopes are unavailable.")).toBeInTheDocument();
  expect(screen.getByText(/Blocks.*league-hold/)).toBeInTheDocument();
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await screen.findByRole("alert");
  expect(save).toHaveBeenCalledWith({operation:"approve",preview:"review-1"});
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenLastCalledWith({operation:"approve",preview:"review-2"}));
  expect(await screen.findByText("Match referee")).toBeInTheDocument();
  await user.type(screen.getByRole("combobox", {name:"Cluster"}), "-other");
  expect(screen.queryByText("Match referee")).not.toBeInTheDocument();
});

it.each([
  ["Withdraw approved addition", "withdraw-declared", "administrator"],
  ["Withdraw active recommendation", "withdraw-recommendation", "operator"],
  ["Review proposed recommendation", "activate-recommendation", "power-user"],
])("previews and confirms only the selected source for %s", async (label, operation, base) => {
  const user = userEvent.setup(), preview = vi.fn(), save = vi.fn();
  const active = { ...policy, declared: {administrator: ["competitive"]}, activatedRecommendations: {operator: ["old-selection"]} };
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
  await user.type(screen.getByRole("combobox", {name: "Cluster"}), "eu");
  await user.type(screen.getByRole("combobox", {name: "Installed template"}), "cs2-league");
  await user.click(screen.getByRole("button", {name: "View requested access"}));
  await user.click(await screen.findByRole("button", {name: label}));
  await screen.findByRole("button", {name: "Confirm change"});
  expect(preview).toHaveBeenCalledWith({operation, base});
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await user.click(await screen.findByRole("button", {name: label}));
  await user.click(await screen.findByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(save).toHaveBeenCalledWith({operation, base, preview: "checked-source"}));
});
