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

it("coalesces mounted consumers on the same target on render and refresh", async () => {
  const sizes: number[] = [];
  server.use(http.post("/servers/alpha/access/preview", async ({request}) => {
    const {requests} = await request.json() as {requests: unknown[]};
    sizes.push(requests.length);
    return HttpResponse.json(requests.map(() => ({status: "permitted"})));
  }));
  function MoreActions() {
    const allowed = useServerActionDecisions(target, {view: httpAction("server.view", "GET /servers/{name}")});
    return <button disabled={!allowed("view")}>View</button>;
  }
  const start = vi.spyOn(window, "setInterval");
  const stop = vi.spyOn(window, "clearInterval");
  try {
    const {unmount} = renderWithQuery(<ResourceTargetProvider target={target} access={access}>
      <Buttons serverTarget={target}/><MoreActions/>
    </ResourceTargetProvider>);
    await waitFor(() => expect(screen.getByRole("button", {name:"View"})).toBeEnabled());
    expect(screen.getByRole("button", {name:"History"})).toBeEnabled();
    const timers = start.mock.calls.flatMap(([, ms], i) =>
      ms === 10_000 && !stop.mock.calls.some(([id]) => id === start.mock.results[i].value) ? [i] : []);
    expect(timers).toHaveLength(1);
    const [tick] = start.mock.calls[timers[0]];
    if (typeof tick !== "function") throw new Error("Missing refresh callback");
    act(() => { tick(); });
    await waitFor(() => expect(sizes).toEqual([2, 2]));
    unmount();
    expect(stop).toHaveBeenCalledWith(start.mock.results[timers[0]].value);
  } finally {
    start.mockRestore();
    stop.mockRestore();
  }
});

it("refreshes same-named servers independently without borrowing a decision or timer", async () => {
  const other = {...target, cluster: "east"};
  const seen: string[] = [];
  let blocked = false;
  server.use(http.post("/servers/alpha/access/preview", ({request}) => {
    const cluster = new URL(request.url).searchParams.get("cluster")!;
    seen.push(cluster);
    return HttpResponse.json([{status: !blocked || cluster === "east" ? "permitted" : "denied"}]);
  }));
  const intervals = vi.spyOn(window, "setInterval");
  const cleanup = vi.spyOn(window, "clearInterval");
  try {
    const {unmount} = renderWithQuery(<>
      {[target, other].map(t => <ResourceTargetProvider key={t.cluster} target={t} access={access}>
        <Buttons serverTarget={t}/>
      </ResourceTargetProvider>)}
    </>);
    const [west, east] = screen.getAllByRole("button");
    await waitFor(() => {
      expect(west).toBeEnabled();
      expect(east).toBeEnabled();
    });
    const timers = intervals.mock.calls.flatMap(([, ms], index) =>
      ms === 10_000 && !cleanup.mock.calls.some(([id]) => id === intervals.mock.results[index].value) ? [index] : []);
    expect(timers).toHaveLength(2);
    blocked = true;
    for (const i of timers) {
      const tick = intervals.mock.calls[i][0];
      if (typeof tick !== "function") throw new Error("Missing refresh callback");
      act(() => { tick(); });
    }
    await waitFor(() => {
      expect([...seen].sort()).toEqual(["east", "east", "west", "west"]);
      expect(west).toBeDisabled();
    });
    expect(east).toBeEnabled();
    unmount();
    for (const i of timers) expect(cleanup).toHaveBeenCalledWith(intervals.mock.results[i].value);
  } finally {
    intervals.mockRestore();
    cleanup.mockRestore();
  }
});

it("splits deep file previews at the encoded JSON byte limit", async () => {
  const sizes: number[] = [];
  server.use(http.post("/servers/alpha/access/preview", async ({request}) => {
    const body = await request.text();
    sizes.push(new TextEncoder().encode(body).length);
    const {requests} = JSON.parse(body) as {requests: unknown[]};
    return HttpResponse.json(requests.map(() => ({status: "permitted"})));
  }));
  const parent = ("界".repeat(60) + "/").repeat(5);
  const items = Object.fromEntries(Array.from({length: 256}, (_, i) =>
    [i, {...httpAction("files.read", "GET /servers/{name}/files/read"), selector: {path: parent + i, mode: "exact"}, value: "file"}]));
  const result = await readServerActionDecisions(target, items);
  expect(sizes.length).toBeGreaterThan(1);
  expect(Math.max(...sizes)).toBeLessThanOrEqual(256 * 1024);
  expect(Object.values(result).filter(Boolean)).toHaveLength(256);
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
