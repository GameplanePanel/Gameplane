import { expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeBackup, makeSchedule, makeRestore } from "@/test/factories";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import type {ActionRequest} from "@/lib/useServerActionDecisions";
import { BackupsTab } from "./Backups";

const target = {cluster:"west",namespace:"games",name:"alpha",uid:"alpha-uid"};
const rights = ["backups.view","backups.create","schedules.view","schedules.pause","restores.view","restores.applyExisting"];
const snapshot = makeBackup({accessTarget:{name:target.name,uid:target.uid},metadata:{name:"weekly",namespace:"games",uid:"backup-uid",generation:1},status:{phase:"Succeeded",snapshotReady:true}});
const sched = makeSchedule({accessTarget:{name:target.name,uid:target.uid},metadata:{name:"nightly",namespace:"games",uid:"schedule-uid",resourceVersion:"2",generation:1},spec:{serverRef:{name:"alpha"},schedule:"0 2 * * *",suspend:false}});
const staged = makeRestore({accessTarget:{name:target.name,uid:target.uid},metadata:{name:"stage",namespace:"games",uid:"restore-uid",generation:2},spec:{serverRef:{name:"alpha"},upload:{format:"zip",fileName:"world.zip",declaredBytes:12}},status:{phase:"AwaitingConfirmation",upload:{kind:"plain",topFolder:"world"}}});
function renderTab() {
  return renderWithQuery(<ResourceTargetProvider target={target} access={{availableActions:rights,canControl:false,canWrite:false,canConsole:false,canDelete:false,isCollaborator:false,isOwner:false,permissions:[]}}>
    <BackupsTab name="alpha" ns="games"/>
  </ResourceTargetProvider>);
}

function mountRecovery() {
  const previews:ActionRequest[] = [], write=vi.fn(),restore=vi.fn();
  let schedule=sched;
  server.use(
    http.get("/backups",()=>HttpResponse.json({items:[snapshot]})),
    http.get("/schedules",()=>HttpResponse.json({items:[schedule]})),
    http.get("/schedules/nightly",()=>HttpResponse.json(schedule)),
    http.put("/schedules/nightly",async({request})=>{const proposed=await request.json() as typeof sched;expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);expect(request.headers.has("X-Gameplane-Destination-UID")).toBe(false);write(proposed);schedule={...proposed,accessTarget:sched.accessTarget};return HttpResponse.json(proposed);}),
    http.get("/restores",()=>HttpResponse.json({items:[]})),
    http.get("/servers/alpha/access/recovery-options",({request})=>{
      expect(new URL(request.url).searchParams.get("expectedUid")).toBe(target.uid);
      expect(new URL(request.url).searchParams.get("projection")).toBe("references");
      return HttpResponse.json([{name:"approved",uid:"approved-uid",approved:true}]);
    }),
    http.post("/servers/alpha/access/preview",async({request})=>{
      const body=await request.json() as {expectedUid:string;requests:ActionRequest[]};
      expect(body.expectedUid).toBe(target.uid);previews.push(...body.requests);
      return HttpResponse.json(body.requests.map(r=>({status:rights.includes(r.action)?"permitted":"denied"})));
    }),
    http.get("/fleet/servers",()=>HttpResponse.json({items:[{target,resource:{metadata:target},permissions:[],access:{recovery:["restores.applyExisting"]}}]})),
    http.post("/restores",async({request})=>{
      restore(request.headers.get("X-Gameplane-Server-UID"),request.headers.get("X-Gameplane-Backup-UID"),request.headers.get("X-Gameplane-Destination-UID"),await request.json());
      return HttpResponse.json({});
    }),
  );
  renderTab();
  return {write,restore,previews};
}

it("pauses only the selected schedule after its operation preview permits the change",async()=>{
  const user=userEvent.setup();
  const {write}=mountRecovery();
  const pause=await screen.findByRole("button",{name:"Pause schedule"});
  await waitFor(()=>expect(pause).toBeEnabled());
  await user.click(pause);
  await waitFor(()=>expect(write).toHaveBeenCalledWith(expect.objectContaining({metadata:expect.objectContaining({uid:"schedule-uid",resourceVersion:"2"}),spec:{...sched.spec,suspend:true}})));
  expect(screen.queryByRole("button",{name:"Delete"})).toBeNull();
});

it("restores a ready redacted backup only after both target and archive previews permit it",async()=>{
  const user=userEvent.setup();
  const {restore,previews}=mountRecovery();
  await screen.findByText("Succeeded");
  expect(screen.queryByText(/Awaiting snapshot ID/)).toBeNull();
  expect(screen.queryByRole("button",{name:"Download"})).toBeNull();
  expect(screen.queryByRole("button",{name:"Upload backup"})).toBeNull();
  const open=await screen.findByRole("button",{name:"Restore"});
  await waitFor(()=>expect(open).toBeEnabled());
  await user.click(open);
  const confirm=within(await screen.findByRole("dialog")).getByRole("button",{name:"Restore"});
  await waitFor(()=>expect(confirm).toBeEnabled());
  await user.click(confirm);
  await waitFor(()=>expect(restore).toHaveBeenCalledWith(target.uid,"backup-uid","approved-uid",expect.objectContaining({spec:{backupRef:{name:"weekly"},serverRef:{name:"alpha"}}})));
  expect(previews).toContainEqual(expect.objectContaining({action:"restores.applyExisting",resource:{name:"weekly",uid:"backup-uid",generation:1}}));
});

it("allows a different UID-bound confirmer to review an existing staged archive",async()=>{
  const user=userEvent.setup(), apply=vi.fn();
  server.use(
    http.get("/backups",()=>HttpResponse.json({items:[]})),http.get("/schedules",()=>HttpResponse.json({items:[]})),
    http.get("/restores",()=>HttpResponse.json({items:[staged]})),http.get("/restores/stage",()=>HttpResponse.json(staged)),
    http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([])),
    http.post("/servers/alpha/access/preview",async({request})=>{
      const {requests}=await request.json() as {requests:ActionRequest[]};
      return HttpResponse.json(requests.map(r=>({status:r.action==="restores.applyExisting" && r.resource?.uid==="restore-uid" && r.resource.generation===2 && r.resource.dropTopFolder!==undefined ? "permitted":"denied"})));
    }),
    http.post("/restores/stage\\:confirm",async({request})=>{apply(await request.json());return HttpResponse.json({});}),
  );
  renderTab();
  await user.click(await screen.findByRole("button",{name:"Confirm restore"}));
  const dialog=within(await screen.findByRole("dialog"));
  const button=await dialog.findByRole("button",{name:"Confirm restore"});
  expect(button).toBeDisabled();
  await user.click(dialog.getAllByRole("radio")[0]);
  await waitFor(()=>expect(button).toBeEnabled());
  await user.click(button);
  await waitFor(()=>expect(apply).toHaveBeenCalledWith(expect.objectContaining({uid:"restore-uid",generation:2,dropTopFolder:expect.any(Boolean)})));
});

it("creates a backup in the selected authorized destination from the server tab",async()=>{
  const user=userEvent.setup(), posted=vi.fn();
  server.use(
    ...["backups","schedules","restores"].map(path=>http.get("/"+path,()=>HttpResponse.json({items:[]}))),
    http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([{name:"daily",uid:"daily-uid"},{name:"archive",uid:"archive-uid"}])),
    http.post("/servers/alpha/access/preview",async({request})=>{
      const {requests}=await request.json() as {requests:ActionRequest[]};
      return HttpResponse.json(requests.map(r=>({status:r.action==="backups.create" && (r.value as {spec:{repoRef:{name:string}}})?.spec.repoRef.name==="archive" ? "permitted":"denied"})));
    }),
    http.post("/backups",async({request})=>{posted(request.headers.get("X-Gameplane-Server-UID"),request.headers.get("X-Gameplane-Destination-UID"),await request.json());return HttpResponse.json({});}),
  );
  renderTab();
  const select=await screen.findByRole("combobox",{name:"Destination"});
  const create=screen.getByRole("button",{name:"Back up now"});
  expect(create).toBeDisabled();
  await user.selectOptions(select,"daily");expect(create).toBeDisabled();
  await user.selectOptions(select,"archive");
  await waitFor(()=>expect(create).toBeEnabled());
  await user.click(create);
  await waitFor(()=>expect(posted).toHaveBeenCalledWith("alpha-uid","archive-uid",expect.objectContaining({spec:{serverRef:{name:"alpha"},repoRef:{name:"archive",key:"repo"}}})));
});
