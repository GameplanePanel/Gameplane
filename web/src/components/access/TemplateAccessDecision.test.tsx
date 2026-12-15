import type { ReactNode } from "react";
import { expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { TemplateAccessDecision, type Candidate, type Policy } from "./TemplateAccessDecision";

vi.mock("@tanstack/react-router", async original => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  Link: ({children, params, search}: {children: ReactNode; params: {name: string}; search: Record<string, string>}) =>
    <a href={"/servers/" + params.name + "?" + new URLSearchParams(search)}>{children}</a>,
}));

const role = {id:"referee",displayName:"Match referee",permissions:["start-round"]};
const candidate: Candidate = {
  identity:"trusted-game",
  permissions:[{id:"start-round",action:"actions.run",selector:{actionId:"round-start"},definition:"new",meaning:{danger:true,requires:["server.view"]}}],
  roles:[role],baseRoleAdditions:[{baseRole:"operator",permissions:["start-round"]}],baseRoleRecommendations:[{baseRole:"viewer",permissions:["start-round"]}],
};
const empty: Policy = {identity:"trusted-game",permissions:{},roles:{},declared:{},activatedRecommendations:{}};
const approved: Policy = {
  ...empty,permissions:{"start-round":{definition:"new",epoch:4,grant:{action:"actions.run",selectors:[{actionId:"round-start",template:"trusted-game",definition:"new"}]}}},
  roles:{"template-hashed-role-id":role},declared:{operator:["start-round"]},lastDecision:"approve",
};

it("leads with one review action and flags destructive commands before advanced settings", async () => {
  const preview = vi.fn(), user = userEvent.setup();
  renderWithQuery(<TemplateAccessDecision candidate={candidate} policy={empty} onPreview={preview} />);
  expect(screen.getByRole("heading",{name:"Awaiting a decision"})).toBeVisible();
  expect(screen.getByRole("heading",{name:"Destructive game actions"})).toBeVisible();
  expect(within(screen.getByRole("article")).getByText("Run named commands · round-start")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Publish role"})).toBeNull();
  expect(screen.getByRole("button",{name:"Preview recommendation"})).toBeDisabled();
  await user.click(screen.getByRole("button",{name:"Review changes"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"approve"});
  await user.click(screen.getByText("Advanced permissions"));
  expect(await screen.findByRole("button",{name:"Publish role"})).toBeDisabled();
  await user.click(screen.getByRole("button",{name:"Publish permission"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"publish-permission",id:"start-round"});
  await user.click(screen.getByRole("button",{name:"Decline request"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"reject"});
});

it("opens only verified matching server links on demand for an approved game", async () => {
  const user = userEvent.setup(), requests = vi.fn();
  const item = (cluster: string, namespace: string, template: string, uid: string, canViewMembers=true) => ({
    access:{canViewMembers}, target:{cluster,namespace,name:"match",uid},resource:{spec:{templateRef:{name:template}}},
  });
  server.use(http.get("/fleet/servers", ({request}) => {
    requests(new URL(request.url).searchParams.get("cluster"));
    return HttpResponse.json({items:[item("east","league","cs2","match-uid"),item("west","other-cluster","cs2","other"),
      item("east","blocked","cs2","hidden",false),item("east","other-game","other","different-game"),item("east","no-uid","cs2","")],issues:[]});
  }));
  renderWithQuery(<TemplateAccessDecision candidate={candidate} policy={approved} onPreview={vi.fn()}
    installation={{cluster:"east",template:"cs2",templateUid:"template-uid"}} />);
  expect(screen.getByRole("heading",{name:"Ready to assign"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull();
  expect(requests).not.toHaveBeenCalled();
  await user.click(screen.getByText("Choose a server"));
  const link = await screen.findByRole("link",{name:"match · league"});
  const href = new URL(link.getAttribute("href")!, "https://panel.test");
  expect(href.pathname).toBe("/servers/match");
  expect(Object.fromEntries(href.searchParams)).toEqual({cluster:"east",ns:"league",uid:"match-uid",access:"members"});
  expect(screen.getAllByRole("link")).toHaveLength(1);
  expect(requests).toHaveBeenCalledWith("east");
});

it("keeps changed and removed definitions distinct and withdraws the exact prior source", async () => {
  const preview = vi.fn(), user = userEvent.setup();
  const previous: Policy = {...approved,lastDecision:"reject", activatedRecommendations:{administrator:["old"]},
    permissions:{...approved.permissions,"start-round":{definition:"old-implementation",grant:{action:"logs.live"},epoch:3},
      old:{definition:"old-grant",grant:{action:"files.read",selectors:[{path:"logs",mode:"subtree"}]},epoch:1}},
    roles:{...approved.roles,"old-id":{id:"previous",displayName:"Former role",permissions:["old"]}},
  };
  renderWithQuery(<TemplateAccessDecision candidate={candidate} policy={previous} onPreview={preview} />);
  expect(screen.getByRole("heading",{name:"Request declined"})).toBeVisible();
  expect(screen.getByRole("heading",{name:"Former role"})).toBeVisible();
  expect(screen.getByText("This recommendation remains active until you withdraw it.")).toBeVisible();
  await user.click(screen.getByRole("button",{name:"Withdraw active recommendation"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"withdraw-recommendation",base:"administrator"});
  await user.click(screen.getByText("Advanced permissions"));
  await user.click(await screen.findByRole("button",{name:"Reapprove permission"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"reapprove",id:"start-round"});
  await user.click(screen.getByRole("button",{name:"Withdraw approved addition"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"withdraw-declared",base:"operator"});
  await user.click(screen.getByRole("button",{name:"Withdraw published access"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"withdraw"});
});

it("distinguishes same-named role choices and publishes only the selected local id", async () => {
  const preview = vi.fn();
  const variants = {...candidate,roles:[role,{...role,id:"alternate"}]};
  renderWithQuery(<TemplateAccessDecision candidate={variants} policy={approved} onPreview={preview} />);
  expect(screen.getByRole("heading",{name:/Match referee.*alternate/})).toBeVisible();
  await userEvent.click(screen.getByText("Advanced permissions"));
  await userEvent.click((await screen.findAllByRole("button",{name:"Publish role"}))[1]);
  expect(preview).toHaveBeenCalledWith({operation:"publish-role",id:"alternate"});
});
