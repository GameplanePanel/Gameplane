import { expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { TemplateReview } from "./TemplateReview";

const clusters = [{name:"eu",displayName:"Europe"},{name:"us",displayName:"North America"}];
const games = [
  {metadata:{name:"league",uid:"uid-league"},spec:{displayName:"CS2 League",serverAccess:{roles:[{id:"referee",displayName:"Match referee",permissions:["logs"]}]}}},
  {metadata:{name:"arena",uid:"uid-arena"},spec:{displayName:"Arena",serverAccess:{permissions:[{id:"logs",action:"logs.history"}]}}},
];
const noPolicy = {
  candidate:{identity:"verified",permissions:[],roles:[],baseRoleAdditions:[],baseRoleRecommendations:[]},
  templateUid:"uid-arena", policy:{identity:"verified",permissions:{},declared:{},activatedRecommendations:{},roles:{}},
};

it("lists installed games without reviewing their policies and opens only the selected game", async () => {
  const user = userEvent.setup(), reviews = vi.fn(), advanced = vi.fn(), list = vi.fn();
  server.use(
    http.get("/clusters",()=>HttpResponse.json({items:clusters})),
    http.get("/templates",({request}) => {
      const cluster = new URL(request.url).searchParams.get("cluster");list(cluster);
      return HttpResponse.json({items:cluster === "us" ? [] : games});
    }),
    http.get("/access/templates/:game",({params,request}) => {
      reviews(params.game,new URL(request.url).searchParams.get("cluster"));return HttpResponse.json(noPolicy);
    }),
    http.get("/namespaces",()=>{advanced();return HttpResponse.json({namespaces:[]});}),
  );
  renderWithQuery(<TemplateReview/>);
  const arena = within(await screen.findByRole("listitem",{name:"Arena"}));
  const league = within(screen.getByRole("listitem",{name:"CS2 League"}));
  expect(league.getByText("Offers the Match referee role")).toBeVisible();
  expect(arena.getByText("Offers one game permission")).toBeVisible();
  expect(list.mock.calls).toEqual([["eu"]]);
  expect(reviews).not.toHaveBeenCalled();
  await user.click(arena.getByRole("button",{name:/View roles/}));
  await waitFor(()=>expect(reviews.mock.calls).toEqual([["arena","eu"]]));
  expect(advanced).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Back to games"}));
  await user.click(screen.getByRole("button",{name:/Cluster/}));
  await user.click(await screen.findByRole("option",{name:"North America"}));
  expect(await screen.findByText("No game templates are installed in North America.")).toBeVisible();
  expect(reviews).toHaveBeenCalledTimes(1);
});

it("distinguishes declared actions from the individual choices returned by a protected review", async () => {
  const reviews = vi.fn(), user = userEvent.setup();
  const capabilities = {actions:[
    {id:"save",command:"private command",params:["private parameter"]},
    {id:"unsupported",command:"private command"},
  ]};
  server.use(
    http.get("/clusters",()=>HttpResponse.json({items:clusters})),
    http.get("/templates",()=>HttpResponse.json({items:[
      {metadata:games[1].metadata,spec:{displayName:"Arena",capabilities}},
      {...games[0],spec:{...games[0].spec,capabilities}},
    ]})),
    http.get("/access/templates/:game",({params})=>{
      reviews(params.game);
      return HttpResponse.json({...noPolicy,candidate:{...noPolicy.candidate,quickActions:[
        {id:"quick:save",action:"actions.run",selector:{actionId:"save"},definition:"fingerprint",meaning:{classified:true,transport:"stdin"}},
      ]}});
    }),
  );
  const {container} = renderWithQuery(<TemplateReview/>);
  const arena = within(await screen.findByRole("listitem",{name:"Arena"}));
  const league = within(screen.getByRole("listitem",{name:"CS2 League"}));
  expect(arena.getByText(/2 quick actions declared/)).toBeVisible();
  expect(league.getByText(/2 quick actions declared/)).toBeVisible();
  expect(league.getByText("Offers the Match referee role")).toBeVisible();
  expect(reviews).not.toHaveBeenCalled();
  expect(container).not.toHaveTextContent(/private command|private parameter/);
  await user.click(arena.getByRole("button",{name:/Review actions/}));
  expect(await screen.findByText("0 of 1 quick action approved")).toBeVisible();
  expect(screen.getByRole("button",{name:"Publish permission"})).toBeEnabled();
  expect(screen.queryByRole("button",{name:"Review changes"})).toBeNull();
  expect(container).not.toHaveTextContent(/unsupported|private command|private parameter/);
  expect(reviews.mock.calls).toEqual([["arena"]]);
});

it("does not open a template that has disappeared from its linked cluster", async () => {
  const reviews = vi.fn();
  server.use(
    http.get("/clusters",()=>HttpResponse.json({items:clusters})),
    http.get("/templates",({request}) => {
      expect(new URL(request.url).searchParams.get("cluster")).toBe("us");return HttpResponse.json({items:games});
    }),
    http.get("/access/templates/:game",()=>{reviews();return HttpResponse.json(noPolicy);}),
  );
  renderWithQuery(<TemplateReview location={{cluster:"us",template:"retired-game"}}/>);
  expect(await screen.findByText("This game template is no longer installed in North America.")).toBeVisible();
  expect(reviews).not.toHaveBeenCalled();
});

it("disambiguates identical labels and pins an installed revision by id", async () => {
  const reads: string[] = [];
  server.use(
    http.get("/clusters",() => HttpResponse.json({items:clusters.map(site => ({...site,displayName:"Region"}))})),
    http.get("/templates",() => HttpResponse.json({items:games.map(t => ({...t,spec:{...t.spec,displayName:"Same game"}}))})),
    http.get("/access/templates/:game",({request}) => {
      reads.push(new URL(request.url).searchParams.get("expectedTemplateUid") ?? "");
      return HttpResponse.json(noPolicy);
    }),
  );
  renderWithQuery(<TemplateReview />);
  await userEvent.click(await screen.findByRole("button",{name:/Same game \(arena\).*View roles/}));
  expect(await screen.findByText("No access requested")).toBeVisible();
  expect(screen.getByRole("button",{name:/Region \(eu\)/})).toBeVisible();
  expect(reads).toEqual(["uid-arena"]);
});
