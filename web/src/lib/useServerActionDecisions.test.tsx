import { expect, it, vi } from "vitest";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import {renderWithQuery} from "@/test/render";
import {ResourceTargetProvider, type ResourceTarget} from "./resourceTarget";
import {httpAction, readServerActionDecisions, useServerActionDecisions} from "./useServerActionDecisions";

const target={cluster:"west",namespace:"games",name:"alpha",uid:"first"};
const access={availableActions:["console.send"],canControl:true,canConsole:true,canDelete:false,canWrite:false,isOwner:false,isCollaborator:false};
const action=httpAction("logs.history","GET /servers/{name}/logs/pod/history");
function Buttons({serverTarget}: {serverTarget:ResourceTarget}) {
  const allowed=useServerActionDecisions(serverTarget,{history:action});
  return <button disabled={!allowed("history",true)}>History</button>;
}
const view=(uid:string,modern=true)=><ResourceTargetProvider target={{...target,uid}} access={{...access,availableActions:modern?access.availableActions:undefined}}>
  <Buttons serverTarget={{...target,uid}}/></ResourceTargetProvider>;

it("fails closed while loading and after same-name replacement or failed refresh",async()=>{
  const identities:string[]=[];
  let revoked = false;
  server.use(http.post("/servers/alpha/access/preview",async({request})=>{
    const {expectedUid,requests}=await request.json() as {expectedUid:string;requests:unknown[]};
    identities.push(expectedUid);
    expect(requests).toEqual([action]);
    expect(new URL(request.url).searchParams.get("cluster")).toBe("west");
    return expectedUid==="first" && !revoked?HttpResponse.json([{status:"permitted"}]):HttpResponse.json({detail:"replaced"},{status:404});
  }));
  const component=renderWithQuery(view("first"));
  expect(screen.getByRole("button")).toBeDisabled();
  await waitFor(()=>expect(screen.getByRole("button")).toBeEnabled());
  revoked = true;
  await act(async () => { await component.client.invalidateQueries(); });
  await waitFor(() => expect(screen.getByRole("button")).toBeDisabled());
  component.rerender(<QueryClientProvider client={component.client}>{view("replacement")}</QueryClientProvider>);
  expect(screen.getByRole("button")).toBeDisabled();
  await waitFor(()=>expect(identities).toEqual(["first","first","replacement"]));
  expect(screen.getByRole("button")).toBeDisabled();
  component.rerender(<QueryClientProvider client={component.client}>{view("legacy",false)}</QueryClientProvider>);
  expect(screen.getByRole("button")).toBeEnabled();
});

it("batches selected paths without granting missing decisions or querying an unidentified target",async()=>{
  const counts=vi.fn();
  server.use(http.post("/servers/alpha/access/preview",async({request})=>{
    const {requests}=await request.json() as {requests:unknown[]};
    counts(requests.length);
    return HttpResponse.json(requests.slice(0,-1).map(()=>({status:"permitted"})));
  }));
  const requests=Object.fromEntries(Array.from({length:257},(_,i)=>[String(i),{...httpAction("files.stat","GET /servers/{name}/files/stat"),selector:{path:"/world/"+i}}]));
  expect(await readServerActionDecisions({...target,uid:""},requests)).toEqual({});
  expect(await readServerActionDecisions({...target,namespace:undefined},requests)).toEqual({});
  expect(await readServerActionDecisions(target,{})).toEqual({});
  const result=await readServerActionDecisions(target,requests);
  expect(counts.mock.calls).toEqual([[256],[1]]);
  expect(result["0"]).toBe(true);
  expect(result["255"]).toBe(false);
  expect(result["256"]).toBe(false);
});

it("keeps the same decision through one transient refresh and clears it on denial", async () => {
  const responses = [200, 503, 200, 403];
  const calls = vi.fn();
  server.use(http.post("/servers/alpha/access/preview", () => {
    calls();
    const status = responses.shift() ?? 403;
    return HttpResponse.json([{status: "permitted"}], {status});
  }));
  const {client} = renderWithQuery(view("first"));
  const history = screen.getByRole("button", {name: "History"});
  await waitFor(() => expect(history).toBeEnabled());
  const refresh = client.invalidateQueries({queryKey: ["resource"]});
  await waitFor(() => expect(calls).toHaveBeenCalledTimes(2));
  expect(history).toBeEnabled();
  await act(async () => { await refresh; });
  expect(calls).toHaveBeenCalledTimes(3);
  expect(history).toBeEnabled();
  await act(async () => { await client.invalidateQueries({queryKey: ["resource"]}); });
  await waitFor(() => expect(history).toBeDisabled());
  expect(calls).toHaveBeenCalledTimes(4);
});
