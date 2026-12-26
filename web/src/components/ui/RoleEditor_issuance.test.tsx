import { expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { RoleEditorModal } from "./RoleEditorModal";

const registrations = "cluster:registrations:read";
const serviceView = "sftp:tokens:read";
const serviceIssue = "sftp:tokens:issue";
const uid = "registration-a";
const scope = {cluster:"local", registrationUid:uid, namespace:"*"};
const none = {selected:false,view:false};

function groups(...keys: string[]) {
  return [{resource:"cluster", label:"Cluster", permissions:keys.map(key => ({key, label:key, namespaced:false}))}];
}

function issuanceReceipt(key: string) {
  const broad = key === "cluster:manage";
  const registration = key === registrations;
  return {
    preview:"reviewed",
    credentials:[
      ...["cluster:joinNode","cluster:issueKubeconfig"].map((duty,index) => ({
        duty, viewDuty:registrations, scope, before:none, lifetimeHours:index === 0 ? 24 : 1,
        after:{
          selected:broad || key === duty, view:broad || registration, broad,
          ...(key === duty ? {selections:[uid]} : {}),
          ...(registration ? {viewSelections:[uid]} : {}),
        },
      })),
      {duty:serviceIssue, viewDuty:serviceView, scope, before:none,
        after:{selected:broad || key === serviceIssue,view:broad || key === serviceView,broad}},
    ],
  };
}

it.each([registrations,serviceView,serviceIssue,"cluster:issueKubeconfig","cluster:joinNode","cluster:manage"])(
  "requires and submits the exact fresh credential review on creation for %s", async key => {
    const user=userEvent.setup(), written=vi.fn(), previewed=vi.fn();
    const targeted=key.startsWith("cluster:") && key!=="cluster:manage";
    server.use(
      http.get("/roles/permissions/options",()=>HttpResponse.json({[key]:[{id:uid,name:"Local"}]})),
      http.post("/roles/permissions/issuance-preview",async({request})=>{
        previewed(await request.json());
        return HttpResponse.json(issuanceReceipt(key));
      }),
      http.post("/roles",async({request})=>{
        written(await request.json());
        return HttpResponse.json({});
      }),
    );
    renderWithQuery(<RoleEditorModal open onOpenChange={()=>{}} role={null} groups={groups(key)}/>);
    await user.type(screen.getByLabelText("Name"),"helper");
    await user.click(screen.getByRole("checkbox",{name:key}));
    if(targeted) await user.click(await screen.findByRole("checkbox",{name:/registration-a/}));
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    const submit=await screen.findByRole("button",{name:"Create role"});
    const expected={name:"helper",permissions:[key],...(targeted ? {selections:{[key]:[uid]}} : {})};
    expect(previewed).toHaveBeenCalledWith(expect.objectContaining({operation:"create",...expected}));
    expect(written).not.toHaveBeenCalled();
    if(key === serviceView || key === registrations) {
      expect(screen.getAllByText(/After.*Required view/).length).toBe(key === registrations ? 2 : 1);
    }
    await user.click(submit);
    await waitFor(()=>expect(written).toHaveBeenCalledWith(expect.objectContaining({...expected,issuancePreview:"reviewed"})));
  },
);

it.each(["empty","missing","duplicated","wrong registration","mismatched choice","mismatched view"])(
  "rejects a %s issuance review", async mismatch => {
    const user=userEvent.setup(), written=vi.fn();
    const receipt=issuanceReceipt(registrations);
    const [join,certificate]=receipt.credentials;
    if(mismatch==="empty") receipt.preview="";
    if(mismatch==="missing") receipt.credentials.pop();
    if(mismatch==="duplicated") receipt.credentials.push(join);
    if(mismatch==="wrong registration") certificate.scope={...scope,registrationUid:"other"};
    if(mismatch==="mismatched choice") Object.assign(join.after,{viewSelections:["withdrawn"]});
    if(mismatch==="mismatched view") join.viewDuty=serviceView;
    server.use(
      http.get("/roles/permissions/options",()=>HttpResponse.json({[registrations]:[{id:uid,name:"Local"}]})),
      http.post("/roles/permissions/issuance-preview",()=>HttpResponse.json(receipt)),
      http.post("/roles",()=>{written();return HttpResponse.json({});}),
    );
    renderWithQuery(<RoleEditorModal open onOpenChange={()=>{}} role={null} groups={groups(registrations)}/>);
    await user.type(screen.getByLabelText("Name"),"helper");
    await user.click(screen.getByRole("checkbox",{name:registrations}));
    await user.click(await screen.findByRole("checkbox",{name:/registration-a/}));
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    expect(await screen.findByText(/Check the latest details and preview again/)).toBeVisible();
    expect(screen.queryByRole("button",{name:"Create role"})).toBeNull();
    expect(written).not.toHaveBeenCalled();
  },
);

it("invalidates the receipt when a selected generation changes, a read fails or a write conflicts", async()=>{
  const user=userEvent.setup(), written=vi.fn();
  const key=registrations, old="retired-uid";
  const role={name:"helper",builtin:false,description:"",permissions:[key],selections:{[key]:[old]}};
  const receipt=issuanceReceipt(key);
  receipt.credentials.filter(row=>row.viewDuty===key).forEach(row=>{
    row.before={...none};
    Object.assign(row.before,{viewSelections:[old]});
  });
  let available=true, failure=false;
  server.use(
    http.get("/roles/permissions/options",()=>failure ? HttpResponse.text("Target read failed",{status:503}) :
      HttpResponse.json({[key]:available ? [{id:uid,name:"Local"}] : []})),
    http.post("/roles/permissions/issuance-preview",()=>HttpResponse.json(receipt)),
    http.patch("/roles/helper",async ({request})=>{
      written(await request.json());
      return HttpResponse.text("Review expired",{status:409});
    }),
  );
  const {client}=renderWithQuery(<RoleEditorModal open onOpenChange={()=>{}} role={role} groups={groups(key)}/>);
  const refresh=()=>act(async()=>{await client.invalidateQueries({queryKey:["roles","target-options"]});});
  const review=async()=>{
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    return screen.findByRole("button",{name:"Save role"});
  };
  const option=await screen.findByRole("checkbox",{name:/Local/});
  expect(screen.getByRole("button",{name:"Save role"})).toBeEnabled();
  await user.click(screen.getByRole("checkbox",{name:/retired-uid/}));
  await user.click(option);
  const submit=await review();
  await refresh();
  expect(submit).toBeVisible();
  available=false;
  await refresh();
  expect(await screen.findByRole("button",{name:"Preview impact"})).toBeDisabled();
  expect(screen.getByRole("checkbox",{name:/registration-a/})).toBeChecked();
  available=true;
  await refresh();
  await waitFor(()=>expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled());
  await review();
  failure=true;
  await refresh();
  expect(await screen.findByRole("button",{name:"Preview impact"})).toBeDisabled();
  expect(screen.queryByRole("button",{name:"Save role"})).toBeNull();
  expect(written).not.toHaveBeenCalled();
  failure=false;
  await refresh();
  await waitFor(()=>expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled());
  await user.click(await review());
  expect(await screen.findByText(/Review expired/)).toBeVisible();
  expect(screen.getByRole("button",{name:"Preview impact"})).toBeEnabled();
  expect(written).toHaveBeenCalledTimes(1);
  expect(written).toHaveBeenCalledWith(expect.objectContaining({
    permissions:[key],selections:{[key]:[uid]},issuancePreview:"reviewed",
  }));
});

it("saves unrelated edits without issuing a new receipt or expanding retained targets",async()=>{
  const user=userEvent.setup(), written=vi.fn();
  const permissions=[serviceIssue,registrations], selections={[registrations]:["retired-uid"]};
  const role={name:"helper",builtin:false,description:"",permissions,selections};
  server.use(
    http.get("/roles/permissions/options",()=>HttpResponse.json({[registrations]:[]})),
    http.patch("/roles/helper",async ({request})=>{written(await request.json());return HttpResponse.json({});}),
  );
  renderWithQuery(<RoleEditorModal open onOpenChange={()=>{}} role={role} groups={groups(...permissions,"servers:read")}/>);
  await user.click(screen.getByRole("checkbox",{name:"servers:read"}));
  const submit=screen.getByRole("button",{name:"Save role"});
  await waitFor(()=>expect(submit).toBeEnabled());
  await user.click(submit);
  await waitFor(()=>expect(written).toHaveBeenCalledWith({description:"",permissions:[...permissions,"servers:read"],selections}));
});
