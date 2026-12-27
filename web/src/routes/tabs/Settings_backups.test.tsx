import { describe, expect, it } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import { makeServer, makeTemplate, makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import type { GameServer, InlineBackupPolicy } from "@/types";
import { SettingsTab } from "./Settings";

const target = {cluster:"east",namespace:"games",name:"alpha",uid:"alpha-uid"};
const actions = ["schedules.view","schedules.create","schedules.edit","schedules.retarget","schedules.retention",
  "schedules.pause","schedules.resume","backups.create"];
const policy:InlineBackupPolicy = {
  repoRef:{name:"archive",key:"custom"}, schedule:"0 3 * * *", powerPolicy:"stop-copy-restart", volumePolicy:"all-data",
};
const save = () => screen.getByRole("button",{name:"Save changes"});
const toggle = () => screen.getByRole("switch",{name:"Enable scheduled backups"});

function setup(existing?:InlineBackupPolicy, availableActions = actions) {
  const gs = makeServer({metadata:{namespace:target.namespace,uid:target.uid},spec:{backupPolicy:existing}});
  let live = gs;
  let options:unknown[] = [{name:"archive",uid:"archive-1"},{name:"other",uid:"other-1"}];
  let denied = "";
  let denyDeletes = false;
  let reads = 0;
  const writes:{body:GameServer; uid:string | null}[] = [];
  const previews:ActionRequest[] = [];
  const checkTarget = (request:Request) => {
    const params = new URL(request.url).searchParams;
    expect(params.get("cluster")).toBe(target.cluster);
    expect(params.get("namespace")).toBe(target.namespace);
    return params;
  };
  server.use(
    http.get("/users/me", () => HttpResponse.json(makeUser({permissions:{}}))),
    http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate())),
    http.get("/servers/alpha", () => HttpResponse.json(live)),
    http.get("/servers/alpha/access/recovery-options", ({request}) => {
      reads++;
      const params = checkTarget(request);
      expect(params.get("projection")).toBe("references");
      expect(params.get("expectedUid")).toBe(target.uid);
      return HttpResponse.json(options);
    }),
    http.post("/servers/alpha/access/preview", async ({request}) => {
      checkTarget(request);
      const {expectedUid,requests} = await request.json() as {expectedUid:string; requests:ActionRequest[]};
      expect(expectedUid).toBe(target.uid);
      previews.push(...requests);
      return HttpResponse.json(requests.map(({action,value})=>{
        const job = (value as {backupPolicy?:InlineBackupPolicy}).backupPolicy;
        const retaining = denyDeletes && job?.retention && action !== "schedules.pause";
        return {status:action === denied || retaining ? "denied" : "permitted"};
      }));
    }),
    http.put("/servers/alpha", async ({request}) => {
      checkTarget(request);
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
      live = await request.json() as GameServer;
      writes.push({body:live,uid:request.headers.get("X-Gameplane-Destination-UID")});
      return HttpResponse.json(live);
    }),
  );
  const {client} = renderWithQuery(
    <ResourceTargetProvider target={target} access={{
      permissions:[],availableActions,fullSettings:true,canWrite:true,
      isOwner:false,isCollaborator:false,canDelete:false,canControl:false,canConsole:false,
    }}>
      <SettingsTab name={target.name} ns={target.namespace} gs={gs} initialSection="backups" />
    </ResourceTargetProvider>,
  );
  return {
    writes, previews, reads:()=>reads,
    deny:async(action:string) => {
      denied = action;
      await act(() => client.invalidateQueries({queryKey:resourceKey(target,"decisions")}));
    },
    blockDelete:async() => {
      denyDeletes = true;
      await act(() => client.invalidateQueries({queryKey:resourceKey(target,"decisions")}));
    },
    changeDestination:async(oldAPI:boolean) => {
      options = oldAPI ? ["archive"] : [{name:"archive",uid:"archive-2"}];
      await act(() => client.invalidateQueries({queryKey:resourceKey(target,"backup-destinations")}));
    },
    changePolicy:()=>{live = {...live,spec:{...live.spec,backupPolicy:{...policy,powerPolicy:"preserve"}}};},
  };
}

async function changeSchedule() {
  const schedule = await screen.findByDisplayValue(policy.schedule);
  await waitFor(()=>expect(schedule).toBeEnabled());
  fireEvent.change(schedule,{target:{value:"0 4 * * *"}});
  await waitFor(()=>expect(save()).toBeEnabled());
}

describe("inline backup policy", () => {
  it("previews creation and retention for the resulting policy and pins the selected destination", async () => {
    const {writes,previews} = setup();
    await waitFor(()=>expect(toggle()).toBeEnabled());
    fireEvent.click(toggle());
    const keep = screen.getByLabelText("Keep last");
    await waitFor(()=>expect(keep).toBeEnabled());
    fireEvent.change(keep,{target:{value:"7"}});
    await waitFor(()=>expect(save()).toBeEnabled());
    const backupPolicy = {repoRef:{name:"archive",key:"repo"},schedule:"0 */6 * * *",retention:{keepLast:7}};
    expect(previews).toContainEqual({action:"schedules.create",operation:{transport:"HTTP",name:"POST /schedules"},value:{backupPolicy}});
    expect(previews).toContainEqual({action:"schedules.retention",operation:{transport:"HTTP",name:"PUT /schedules/{name}"},value:{backupPolicy}});
    fireEvent.click(save());
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(writes).toHaveLength(1);
    expect(writes[0].body.spec.backupPolicy).toEqual(backupPolicy);
    expect(writes[0].uid).toBe("archive-1");
  });

  it("keeps edits while the resulting job is denied, including after switching sections", async () => {
    const {writes,previews,deny} = setup(policy);
    await changeSchedule();
    expect(previews).toContainEqual({action:"schedules.edit",operation:{transport:"HTTP",name:"PUT /schedules/{name}"},
      value:{backupPolicy:{...policy,schedule:"0 4 * * *"}}});
    await userEvent.click(screen.getByRole("tab",{name:"General"}));
    expect(screen.queryByDisplayValue("0 4 * * *")).toBeNull();
    await deny("schedules.edit");
    await waitFor(()=>expect(save()).toBeDisabled());
    await userEvent.click(screen.getByRole("tab",{name:"Scheduled Backups"}));
    expect(await screen.findByDisplayValue("0 4 * * *")).toBeInTheDocument();
    expect(writes).toEqual([]);
  });

  it("withdraws controls whose resulting job effects are blocked even with the schedule entry points", async () => {
    const {deny,writes} = setup(policy);
    const cron = await screen.findByDisplayValue(policy.schedule);
    const retention = screen.getByLabelText("Keep last");
    await waitFor(()=>expect(cron).toBeEnabled());
    await deny("schedules.edit");
    await waitFor(()=>expect(cron).toBeDisabled());
    expect(retention).toBeEnabled();
    await deny("schedules.retention");
    await waitFor(()=>expect(retention).toBeDisabled());
    expect(cron).toBeEnabled();
    expect(writes).toEqual([]);
  });

  it("allows a retention clear without authorizing a retarget of the destructive job", async () => {
    const {writes,blockDelete} = setup({...policy,retention:{keepLast:7}});
    const repo = await screen.findByRole("button",{name:"archive"});
    await waitFor(()=>expect(repo).toBeEnabled());
    await blockDelete();
    await waitFor(()=>expect(repo).toBeDisabled());
    expect(screen.getByDisplayValue(policy.schedule)).toBeDisabled();
    expect(screen.getByLabelText("Daily")).toBeDisabled();
    const keep = screen.getByLabelText("Keep last");
    expect(keep).toBeEnabled();
    fireEvent.change(keep,{target:{value:"8"}});
    expect(keep).toHaveValue(7);
    fireEvent.change(keep,{target:{value:""}});
    await waitFor(()=>expect(repo).toBeEnabled());
    await userEvent.click(repo);
    await userEvent.click(await screen.findByRole("option",{name:"other"}));
    await waitFor(()=>expect(save()).toBeEnabled());
    fireEvent.click(save());
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(writes[0].uid).toBe("other-1");
    expect(writes[0].body.spec.backupPolicy).toEqual({...policy,repoRef:{name:"other",key:"repo"}});
  });

  it.each([true,false])("rejects a replaced destination or a legacy projection (legacy %s)", async legacy => {
    const {writes,changeDestination} = setup();
    await waitFor(()=>expect(toggle()).toBeEnabled());
    fireEvent.click(toggle());
    await waitFor(()=>expect(save()).toBeEnabled());
    await changeDestination(legacy);
    await waitFor(()=>expect(save()).toBeDisabled());
    fireEvent.click(save());
    expect(writes).toEqual([]);
  });

  it.each(["pause","delete"])("allows an authorized %s without destination use or a destination header", async operation => {
    const {writes,previews,reads} = setup(policy,["schedules.view","schedules.pause"]);
    const pause = operation==="pause";
    const control = () => pause ? screen.getByRole("switch",{name:"Suspend schedule"}) : toggle();
    await waitFor(()=>expect(control()).toBeEnabled());
    expect(screen.getByDisplayValue(policy.schedule)).toBeDisabled();
    expect(screen.getByLabelText("Keep last")).toBeDisabled();
    fireEvent.click(control());
    await waitFor(()=>expect(save()).toBeEnabled());
    const backupPolicy = pause ? {...policy,suspend:true} : null;
    expect(previews).toContainEqual({action:"schedules."+operation,
      operation:{transport:"HTTP",name:(pause ? "PUT" : "DELETE")+" /schedules/{name}"},value:{backupPolicy}});
    fireEvent.click(save());
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(reads()).toBe(0);
    expect(writes[0].uid).toBeNull();
    expect(writes[0].body.spec.backupPolicy).toEqual(backupPolicy ?? undefined);
  });

  it("will not merge a simultaneous change into an already-previewed job", async () => {
    const {writes,changePolicy} = setup(policy);
    await changeSchedule();
    changePolicy();
    fireEvent.click(save());
    expect(await screen.findByRole("button",{name:"Reload"})).toBeInTheDocument();
    expect(writes).toEqual([]);
  });

  it.each(["-1","0.5","2147483648"])("does not reinterpret invalid retention %s as a removal", async value => {
    const {writes} = setup({...policy,retention:{keepLast:7}});
    const keep = await screen.findByLabelText("Keep last");
    await waitFor(()=>expect(keep).toBeEnabled());
    fireEvent.change(keep,{target:{value}});
    expect(await screen.findByText("This change is unavailable for the selected server.")).toBeInTheDocument();
    expect(save()).toBeDisabled();
    expect(writes).toEqual([]);
  });
});
