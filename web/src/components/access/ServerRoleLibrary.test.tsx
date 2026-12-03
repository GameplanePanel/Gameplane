import { expect,it,vi } from "vitest";
import {screen,within,waitFor} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {http,HttpResponse} from "msw";
import {server} from "@/test/server";
import {renderWithQuery} from "@/test/render";
import {ServerRoleLibrary} from "./ServerRoleLibrary";

const observer={id:"observer",name:"Observer",grants:[{action:"server.view"}],retired:false,revision:1};
const base={...observer,id:"viewer",name:"Viewer"};
const referee={...observer,id:"referee",name:"Match referee",templateIdentity:"trusted-cs2"};

it("distinguishes permanent and template-managed roles while previewing retirement of a live custom role", async()=>{
  const user=userEvent.setup(),save=vi.fn();
  let retired=false;
  server.use(
    http.get("/access/roles",()=>HttpResponse.json({roles:[base,{...observer,retired},referee],actions:[{id:"server.view"}]})),
    http.post("/access/roles/observer/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"retire"});
      return HttpResponse.json({preview:"rev-2",impact:{before:observer,after:{...observer,retired:true},references:[{scopeRole:"game-lead",cluster:"west",namespace:"games",userId:21}],future:true,partial:true,targets:[{cluster:"west",namespace:"games",server:"match",uid:"match-uid",userId:21,decisions:[{before:{request:{action:"server.view"},status:"permitted"},after:{request:{action:"server.view"},status:"permitted",grants:[{kind:"direct",id:"independent"}]}}]}]}});
    }),
    http.put("/access/roles/observer",async({request})=>{save(await request.json());retired=true;return HttpResponse.json({});}),
  );
  renderWithQuery(<ServerRoleLibrary/>);
  const shipped=(await screen.findByRole("heading",{name:"Viewer"})).closest("article")!;
  expect(within(shipped).getByRole("button",{name:"Edit"})).toBeInTheDocument();
  expect(within(shipped).queryByRole("button",{name:"Retire"})).toBeNull();
  expect(within(shipped).queryByRole("button",{name:"Delete"})).toBeNull();
  const qualified=screen.getByRole("heading",{name:"Match referee"}).closest("article")!;
  expect(within(qualified).queryByRole("button")).toBeNull();
  await user.click(screen.getByRole("button",{name:"Retire"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  expect(await screen.findByText(/game-lead.*west.*games/)).toBeInTheDocument();
  expect(screen.getByText(/direct.*independent/)).toBeInTheDocument();
  expect(screen.getByText(/matching future servers/)).toBeInTheDocument();
  expect(screen.getByText("Some workload scopes are unavailable.")).toBeInTheDocument();
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Confirm change"}));
  await waitFor(()=>expect(save).toHaveBeenCalledWith({operation:"retire",preview:"rev-2"}));
  await screen.findByRole("heading",{name:"Server role library"});
  const saved=screen.getByRole("heading",{name:"Observer"}).closest("article")!;
  expect(within(saved).getByText(/Retired/)).toBeInTheDocument();
  expect(within(saved).queryByRole("button",{name:"Edit"})).toBeNull();
});
