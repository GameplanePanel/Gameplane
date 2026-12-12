import {describe,it,expect} from "vitest";
import {http,HttpResponse} from "msw";
import {screen,within} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {server} from "@/test/server";
import {renderWithQuery} from "@/test/render";
import {ServerMembers} from "./ServerMembers";

const target={name:"survival",cluster:"lab",namespace:"games",uid:"uid-survival"};
const option={uid:target.uid,roles:[{id:"power-user",name:"Power User"}],grants:[],decisions:[],management:{view:true,invite:true,lookupAccounts:true,edit:false,remove:false}};
const base="/servers/survival/access/members";
describe("server memberships",()=>{
  it("shows direct assignments and leaves edit and removal unavailable to a reader",async()=>{
    server.use(http.get("*"+base+"/options",()=>HttpResponse.json({...option,management:{...option.management,invite:false}})),
      http.get("*"+base,()=>HttpResponse.json([{userId:2,username:"alex",assignment:{roleIds:["power-user"],grants:[]}}])));
    renderWithQuery(<ServerMembers target={target}/>);
    expect(await screen.findByText("alex")).toBeInTheDocument();
    expect(screen.getByText("Power User")).toBeInTheDocument();
    expect(screen.queryByRole("button",{name:"Invite member"})).not.toBeInTheDocument();
    expect(screen.queryByRole("button",{name:"Edit"})).not.toBeInTheDocument();
  });
  it("keeps choices blank and confirms only the preview for this server",async()=>{
    const user=userEvent.setup();const writes:unknown[]=[];
    server.use(http.get("*"+base+"/options",()=>HttpResponse.json(option)),http.get("*"+base,()=>HttpResponse.json([])),
      http.post("*"+base+"/preview",async({request})=>{expect(new URL(request.url).searchParams.get("cluster")).toBe("lab");return HttpResponse.json({uid:target.uid,decisions:[],preview:"fresh"});}),
      http.post("*"+base,async({request})=>{writes.push(await request.json());return new HttpResponse(null,{status:204});}));
    renderWithQuery(<ServerMembers target={target}/>);
    await user.click(await screen.findByRole("button",{name:"Invite member"}));
    const form=screen.getByText("Exact username").closest("fieldset")!;
    await user.type(within(form).getByRole("textbox"),"alex");
    expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled();
    await user.click(screen.getByLabelText("Named roles"));
    await user.click(screen.getByLabelText("Power User"));
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    expect(writes).toEqual([]);
    await user.click(await screen.findByRole("button",{name:"Confirm change"}));
    await screen.findByRole("button",{name:"Invite member"});
    expect(writes).toEqual([{operation:"invite",subject:"alex",roleIds:["power-user"],grants:[],preview:"fresh"}]);
  });
});
