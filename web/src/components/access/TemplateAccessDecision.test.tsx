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

function commandRequest(meaning: Record<string, unknown>): Candidate {
  return {
    identity:candidate.identity,roles:[],baseRoleAdditions:[],baseRoleRecommendations:[],
    permissions:[{id:"start-round",action:"actions.run",selector:{actionId:"round-start"},definition:"new",meaning}],
  };
}

it("leads with one review action and flags destructive commands before advanced settings", async () => {
  const preview = vi.fn(), user = userEvent.setup();
  renderWithQuery(<TemplateAccessDecision candidate={candidate} policy={empty} onPreview={preview} />);
  expect(screen.getByRole("heading",{name:"Awaiting a decision"})).toBeVisible();
  expect(screen.getByRole("heading",{name:"Destructive game actions"})).toBeVisible();
  expect(within(screen.getByRole("article")).getByText("Run named commands · round-start")).toBeVisible();
  expect(within(screen.getByRole("article")).getByText("Could not verify how this command runs.")).toBeVisible();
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

it.each([
  {transport:"rcon",note:"Uses RCON."},
  {transport:"stdin",note:"Uses the game server’s standard input."},
])("shows the classified $transport transport in the request and advanced review", async ({transport,note}) => {
  const user = userEvent.setup();
  const request = commandRequest({classified:true,transport,requires:["server.view","players.count"],check:"reviewed-command-and-effects"});
  renderWithQuery(<TemplateAccessDecision candidate={request} policy={empty} onPreview={vi.fn()} />);
  expect(screen.getByText(note)).toBeVisible();
  await user.click(screen.getByText("Advanced permissions"));
  expect(await screen.findByRole("button",{name:"Publish permission"})).toBeEnabled();
  expect(screen.getAllByText(note)).toHaveLength(2);
  expect(screen.getByText(/View server.*View player count/)).toBeVisible();
  await user.click(screen.getByText("Technical details"));
  expect(screen.getByText(/reviewed-command-and-effects/)).toBeVisible();
});

it("explains that approval cannot enable an unclassified command and keeps diagnostics private", async () => {
  const user = userEvent.setup(), preview = vi.fn();
  const request = commandRequest({
    classified:false,transport:"rcon",check:"private diagnostic",implementation:{command:"private diagnostic"},
    requires:["server.view","private diagnostic",42],error:"private diagnostic",
  });
  const {container} = renderWithQuery(<TemplateAccessDecision candidate={request} policy={empty} onPreview={preview} />);
  const note = "This command is unavailable. Approving this permission won’t enable it.";
  expect(screen.getByText(note)).toBeVisible();
  expect(screen.queryByText("Uses RCON.")).toBeNull();
  await user.click(screen.getByText("Advanced permissions"));
  await user.click(await screen.findByText("Technical details"));
  expect(screen.getAllByText(note)).toHaveLength(2);
  expect(screen.getByText(/View server/)).toBeVisible();
  expect(container).not.toHaveTextContent("private diagnostic");
  await user.click(screen.getByRole("button",{name:"Publish permission"}));
  expect(preview).toHaveBeenCalledWith({operation:"publish-permission",id:"start-round"});
});

it.each([
  {classified:undefined,transport:"rcon"},
  {classified:"true",transport:"stdin"},
  {classified:true,transport:undefined},
  {classified:true,transport:"private diagnostic"},
  {classified:true,transport:{message:"private diagnostic"}},
])("uses a neutral command note for incomplete or unrecognized metadata %#", async meaning => {
  const user = userEvent.setup();
  const {container} = renderWithQuery(<TemplateAccessDecision candidate={commandRequest(meaning)} policy={empty} onPreview={vi.fn()} />);
  expect(screen.getByText("Could not verify how this command runs.")).toBeVisible();
  await user.click(screen.getByText("Advanced permissions"));
  await user.click(await screen.findByText("Technical details"));
  expect(container).not.toHaveTextContent("private diagnostic");
});

it("does not apply command notes to other permissions or withdrawn commands", async () => {
  const request = {...commandRequest({}), permissions:[{id:"view",action:"server.view",definition:"view",meaning:{classified:true,transport:"rcon"}}]};
  renderWithQuery(<TemplateAccessDecision candidate={request} policy={approved} onPreview={vi.fn()} />);
  await userEvent.click(screen.getByText("Advanced permissions"));
  expect(await screen.findByRole("button",{name:"Publish permission"})).toBeVisible();
  expect(screen.queryByText(/Uses RCON|Could not verify how this command runs|This command is unavailable/)).toBeNull();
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

const optionalCommand = {
  id:"quick:online-count", action:"actions.run", selector:{actionId:"online-count"}, definition:"current-count",
  meaning:{classified:true, transport:"stdin", requires:["server.view","players.count","private diagnostic"],
    command:"private diagnostic", params:[{name:"private diagnostic"}]},
};
const onlyQuick: Candidate = {
  identity:candidate.identity, permissions:[], roles:[], baseRoleAdditions:[], baseRoleRecommendations:[],
  quickActions:[optionalCommand],
};

it("offers an exact optional command outside Advanced without a bulk approval or role change", async () => {
  const preview = vi.fn(), user = userEvent.setup();
  const {container} = renderWithQuery(<TemplateAccessDecision candidate={onlyQuick} policy={empty} onPreview={preview}/>);
  const choices = within(screen.getByRole("region",{name:"Optional quick actions"}));
  expect(choices.getByText("0 of 1 quick action approved")).toBeVisible();
  expect(choices.getByText("Run named commands · online-count")).toBeVisible();
  expect(choices.getByText("Uses the game server’s standard input.")).toBeVisible();
  expect(choices.getByText(/View server.*View player count/)).toBeVisible();
  expect(screen.queryByText("No access requested")).toBeNull();
  await user.click(choices.getByText("Technical details"));
  expect(container).not.toHaveTextContent("private diagnostic");
  await user.click(screen.getByText("Advanced permissions"));
  await screen.findByText(candidate.identity);
  expect(screen.queryByRole("button",{name:/Review changes|Decline request|Publish role|Preview recommendation/})).toBeNull();
  expect(preview).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Publish permission"}));
  expect(preview.mock.calls).toEqual([[{operation:"publish-permission",id:optionalCommand.id}]]);
});

it("keeps declared roles ready and authored commands separate from unpublished quick actions", async () => {
  const preview = vi.fn(), user = userEvent.setup();
  const mixed = {...candidate,quickActions:[
    optionalCommand,
    {...optionalCommand,id:"quick:round-start",selector:{actionId:"round-start"}},
    {...optionalCommand,id:"quick:other",selector:{actionId:"mismatch"}},
  ]};
  renderWithQuery(<TemplateAccessDecision candidate={mixed} policy={approved} onPreview={preview}/>);
  expect(screen.getByRole("heading",{name:"Ready to assign"})).toBeVisible();
  const choices = within(screen.getByRole("region",{name:"Optional quick actions"}));
  expect(choices.getByText("0 of 1 quick action approved")).toBeVisible();
  expect(choices.queryByText(/round-start|mismatch/)).toBeNull();
  await user.click(screen.getByText("Advanced permissions"));
  expect(await screen.findByRole("button",{name:"Publish role"})).toBeEnabled();
  await user.click(screen.getByRole("button",{name:"Review changes"}));
  expect(preview.mock.calls).toEqual([[{operation:"approve"}]]);
  await user.click(choices.getByRole("button",{name:"Publish permission"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"publish-permission",id:optionalCommand.id});
});

it("distinguishes current, changed and removed optional approvals without offering a bulk decision", async () => {
  const preview = vi.fn(), user = userEvent.setup();
  const changed = {...optionalCommand,id:"quick:restart",selector:{actionId:"restart"},meaning:{classified:true,transport:"rcon",danger:true}};
  const prior = (actionId:string, definition:string) => ({
    definition,epoch:4,grant:{action:"actions.run",selectors:[{actionId,template:candidate.identity,definition}]},
  });
  const policy = {...empty,permissions:{
    [optionalCommand.id]:prior("online-count",optionalCommand.definition),
    [changed.id]:prior("restart","previous"),
    "quick:save":prior("save","gone"),
  }};
  renderWithQuery(<TemplateAccessDecision candidate={{...onlyQuick,quickActions:[optionalCommand,changed]}}
    policy={policy} onPreview={preview} installation={{cluster:"eu",template:"game",templateUid:"uid"}}/>);
  const choices = within(screen.getByRole("region",{name:"Optional quick actions"}));
  expect(choices.getByText("1 of 2 quick actions approved")).toBeVisible();
  expect(choices.getByText("Choose a server")).toBeVisible();
  const current = within(choices.getByRole("group",{name:"Run named commands · online-count"}));
  expect(current.getByText("Approved")).toBeVisible();
  // A rollback can restore the fingerprint without clearing the server's suspension.
  await user.click(current.getByRole("button",{name:"Reapprove permission"}));
  expect(preview).toHaveBeenLastCalledWith({operation:"reapprove",id:optionalCommand.id});
  const removed = within(choices.getByRole("group",{name:"Run named commands · save"}));
  expect(removed.getByText(/no longer offers this quick action/)).toBeVisible();
  expect(removed.queryByRole("button")).toBeNull();
  const updated = within(choices.getByRole("group",{name:"Run named commands · restart"}));
  expect(updated.getByText("Changes requested")).toBeVisible();
  expect(updated.getByText("Destructive action")).toBeVisible();
  await user.click(updated.getByRole("button",{name:"Reapprove permission"}));
  expect(preview).toHaveBeenCalledWith({operation:"reapprove",id:"quick:restart"});
  await user.click(screen.getByText("Advanced permissions"));
  expect(await screen.findByRole("button",{name:"Withdraw published access"})).toBeEnabled();
  expect(screen.queryByRole("button",{name:/Review changes|Decline request/})).toBeNull();
  expect(screen.getAllByRole("button",{name:"Reapprove permission"})).toHaveLength(2);
});

it("requires reapproval when a saved quick action has a matching hash but lacks its exact selector", async () => {
  const preview = vi.fn();
  const policy = {...empty, permissions:{
    [optionalCommand.id]:{definition:optionalCommand.definition,epoch:2,grant:{action:"actions.run"}},
  }};
  renderWithQuery(<TemplateAccessDecision candidate={onlyQuick} policy={policy} onPreview={preview}/>);
  expect(screen.getByText("0 of 1 quick action approved")).toBeVisible();
  await userEvent.click(screen.getByRole("button",{name:"Reapprove permission"}));
  expect(preview).toHaveBeenCalledWith({operation:"reapprove",id:optionalCommand.id});
});
