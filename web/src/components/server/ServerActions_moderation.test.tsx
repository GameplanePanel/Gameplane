import { expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import type { GameTemplate, ServerActionDecl } from "@/types";
import { ServerActionsCard } from "./ServerActionsCard";

const target = { name: "arena", uid: "arena-id", namespace: "games", cluster: "west" };
const actions: ServerActionDecl[] = [
  { id:"pause", displayName:"Pause" },
  { id:"first", displayName:"Disconnect", moderation:"kick", params:[{name:"player",type:"string",required:true}] },
  { id:"second", displayName:"Exclude", moderation:"ban", params:[{name:"player",type:"string",required:true}] },
  { id:"third", displayName:"Admit", moderation:"unban", params:[{name:"player",type:"string",required:true}] },
];
const template: GameTemplate = {
  metadata:{name:"arena-template"},
  spec:{ displayName:"Arena", game:"arena", version:"1", image:"img", rcon:{protocol:"source"}, capabilities:{actions} },
};

function mount(availableActions:string[]) {
  return renderWithQuery(<ResourceTargetProvider target={target}
    access={{availableActions,canControl:true,canWrite:true,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false}}>
    <ServerActionsCard name={target.name} tmpl={template} />
  </ResourceTargetProvider>);
}

function preview() {
  return http.post("/servers/arena/access/preview",async({request})=>{
    const {requests} = await request.json() as {requests:unknown[]};
    return HttpResponse.json(requests.map(()=>({status:"permitted"})));
  });
}

it("uses the canonical effect and fresh capabilities for each named command", async () => {
  const reads: Request[] = [], writes: unknown[] = [];
  let kick = true, fail = false;
  server.use(
    preview(),
    http.get("/servers/arena/players",({request})=>{
      reads.push(request);
      return fail ? new HttpResponse(null,{status:503}) : HttpResponse.json({capabilities:{kick,ban:false,unban:true}});
    }),
    http.post("/servers/arena/actions/run", async ({request})=>{
      writes.push(await request.json());
      return HttpResponse.json({ok:true});
    }),
  );
  const {client} = mount(["actions.run","players.roster","players.kick","players.bans","players.ban","players.unban"]);
  const refresh = () => act(async()=>{ await client.invalidateQueries({queryKey:resourceKey(target,"moderation")}); });
  await userEvent.click(await screen.findByRole("button",{name:"Disconnect"}));
  expect(reads).toHaveLength(1);
  const url = new URL(reads[0].url);
  expect(reads[0].headers.get("X-Gameplane-Server-UID")).toBe("arena-id");
  expect(Object.fromEntries(url.searchParams)).toMatchObject({
    projection:"capabilities",cluster:"west",namespace:"games",
  });
  expect(screen.queryByRole("button",{name:"Exclude",hidden:true})).toBeNull();
  await userEvent.type(screen.getByRole("textbox"),"Alex");
  await refresh();
  expect(screen.getByRole("textbox")).toHaveValue("Alex");
  kick = false;
  await refresh();
  await waitFor(()=>expect(screen.queryByRole("textbox")).toBeNull());
  expect(screen.queryByRole("button",{name:"Disconnect"})).toBeNull();
  expect(screen.getByRole("button",{name:"Admit"})).toBeEnabled();
  kick = true;
  await refresh();
  const allowed = await screen.findByRole("button",{name:"Disconnect"});
  expect(screen.queryByRole("textbox")).toBeNull();
  await userEvent.click(allowed);
  expect(screen.getByRole("textbox")).toHaveValue("");
  await userEvent.type(screen.getByRole("textbox"),"Alex");
  await userEvent.click(screen.getByRole("button",{name:"Run"}));
  await waitFor(()=>expect(writes).toEqual([{id:"first",params:{player:"Alex"}}]));
  fail = true;
  await refresh();
  await waitFor(()=>expect(screen.queryByRole("button",{name:"Disconnect"})).toBeNull());
  expect(screen.queryByRole("button",{name:"Admit"})).toBeNull();
  expect(screen.getByRole("button",{name:"Pause"})).toBeEnabled();
});

it("checks only capabilities for an authorized offline Ban and skips other reads", async () => {
  const requests: string[] = [];
  server.use(
    preview(),
    http.get("/servers/arena/players",({request})=>{
      requests.push(new URL(request.url).searchParams.get("projection") ?? "");
      return HttpResponse.json({capabilities:{ban:true,kick:true}});
    }),
  );
  mount(["actions.run","players.bans","players.ban"]);
  expect(await screen.findByRole("button",{name:"Exclude"})).toBeEnabled();
  expect(screen.queryByRole("button",{name:"Disconnect"})).toBeNull();
  expect(requests).toEqual(["capabilities"]);
});

it("does not query or expose privileged actions when the server withdraws them", async () => {
  const reads = vi.fn();
  server.use(http.all("/servers/arena/*",()=>{ reads(); return new HttpResponse(null,{status:403}); }));
  const {client} = mount([]);
  expect(screen.queryByText("Quick actions")).toBeNull();
  expect(client.isFetching()).toBe(0);
  expect(reads).not.toHaveBeenCalled();
});

it("never treats an old /players response as proof of fresh moderation", async () => {
  server.use(
    preview(),
    http.get("/servers/arena/players", () => HttpResponse.json({
      capabilities:{kick:true}, players:["Alex"], online:1,
    })),
  );
  const {client} = mount(["actions.run","players.roster","players.kick"]);
  await screen.findByRole("button",{name:"Pause"});
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(screen.queryByRole("button",{name:"Disconnect"})).toBeNull();
});

it("does not offer unauthorized lifecycle shortcuts even when canControl is true", () => {
  renderWithQuery(<ResourceTargetProvider target={target}
    access={{availableActions:["power.stop"],canControl:true,canWrite:true,canConsole:true,canDelete:false,isOwner:false,isCollaborator:false}}>
    <ServerActionsCard name="arena" gs={{metadata:{name:"arena"},spec:{templateRef:{name:"template"}},status:{phase:"Running"}}} />
  </ResourceTargetProvider>);
  expect(screen.queryByRole("button",{name:"Restart"})).toBeNull();
  expect(screen.getByRole("button",{name:"Stop"})).toBeEnabled();
});
