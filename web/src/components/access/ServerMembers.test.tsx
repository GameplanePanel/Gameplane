import { expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { ServerMembers } from "./ServerMembers";

const target = {cluster:"west",namespace:"games",name:"match",uid:"server-X"};
const base = "/servers/match/access/members";
const options = {
  uid: target.uid, roles:[{id:"observer",name:"Match observer"}],
  grants:[{action:"server.view"}],decisions:[{request:{action:"server.view"},status:"permitted"}],
  management:{view:true,invite:true,edit:false,remove:false},
  owner:{username:"sara",scope:"owner"},inherited:[{username:"jules",role:"Observer",scope:"west/games"}],
};

it("does not load a membership list for a replacement server with the same name", async () => {
  const list=vi.fn();
  server.use(http.get(base+"/options",()=>HttpResponse.json({...options,uid:"replacement"})),
    http.get(base,()=>{list();return HttpResponse.json([]);}));
  renderWithQuery(<ServerMembers target={target}/>);
  expect(await screen.findByRole("alert")).toHaveTextContent("Access details are unavailable");
  expect(list).not.toHaveBeenCalled();
});

it.each(["named","custom"] as const)("previews an explicit %s assignment for the current server before saving", async (mode) => {
  const user=userEvent.setup(),save=vi.fn(),preview=vi.fn();
  const proposed=mode==="named"?{roleIds:["observer"],grants:[]}:{roleIds:[],grants:[{action:"server.view"}]};
  const expected={...proposed,operation:"invite",subject:"alex"};
  server.use(
    http.get(base+"/options",()=>HttpResponse.json(options)),
    http.get(base,()=>HttpResponse.json([{userId:3,username:"devon",assignment:{roleIds:["observer"],grants:[]}}])),
    http.post(base+"/preview",async({request})=>{
      preview(await request.json());
      const search=new URL(request.url).searchParams;
      expect([search.get("cluster"),search.get("namespace")]).toEqual(["west","games"]);
      return HttpResponse.json({uid:target.uid,preview:"bound-token",decisions:[{before:{request:{action:"server.view"},status:"missing",missing:["server.view"]},after:{request:{action:"server.view"},status:"permitted",grants:[{kind:"direct",id:"observer"}]}}]});
    }),
    http.post(base,async({request})=>{save(await request.json());return HttpResponse.json({});}),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await screen.findByText("devon");
  expect(screen.getByText(/jules.*Observer.*west\/games/)).toBeInTheDocument();
  expect(screen.getByText(/sara.*owner/)).toBeInTheDocument();
  expect(screen.queryByRole("button",{name:"Edit"})).toBeNull();
  expect(screen.queryByRole("button",{name:"Remove"})).toBeNull();
  await user.click(screen.getByRole("button",{name:"Invite member"}));
  const review=screen.getByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  await user.type(screen.getByRole("textbox",{name:"Exact username"}),"alex");
  expect(review).toBeDisabled();
  await user.click(screen.getByRole("radio",{name:mode==="named"?"Named roles":"Custom permissions"}));
  await user.click(screen.getByRole("checkbox",{name:mode==="named"?"Match observer":/server.view/}));
  await user.click(review);
  await screen.findByText(/After.*permitted/);
  expect(preview).toHaveBeenCalledWith(expected);
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenCalledWith({...expected,preview:"bound-token"}));
});
