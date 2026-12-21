import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeTemplate, makeUser } from "@/test/factories";
import type { GameTemplate, GameServer } from "@/types";
import { CreateServerWizard } from "./CreateServer";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useSearch: () => ({}),
  useNavigate: () => navigate,
}));

function serve(template: GameTemplate, limited: boolean, permissions = ["servers:create","templates:use"]) {
  const calls:{ post?:GameServer; credentials:number; nodes:number } = {credentials:0,nodes:0};
  const state = { permissions, template, securityFields:[] as string[], failure:0 };
  server.use(
    http.get("/users/me", () => HttpResponse.json(makeUser({role:"delegate",permissionsByCluster:{
      remote:{"gameplane-games":["*"]},local:{"gameplane-games":state.permissions},
    }}))),
    http.get("/fleet/placements", () => state.failure ? new HttpResponse(null,{status:state.failure}) : HttpResponse.json({
      items:[{cluster:"local",namespace:"gameplane-games",templatesLimited:limited,templates:[state.template],securityFields:state.securityFields}],
      partial:false,issues:[],totalReturned:1,
    })),
    http.get("/cluster", () => { calls.nodes++; return HttpResponse.json({nodes:[]}); }),
    http.post("/servers", async ({request}) => {
      calls.post = await request.json() as GameServer;
      return HttpResponse.json(calls.post,{status:201});
    }),
    http.put(/\/servers\/[^/]+:tunnel-credentials$/, () => {
      calls.credentials++;
      return new HttpResponse(null,{status:204});
    }),
  );
  return {state,calls};
}

async function configure() {
  const {client} = renderWithQuery(<CreateServerWizard/>);
  fireEvent.click(await screen.findByRole("button",{name:/Minecraft/i}));
  fireEvent.click(screen.getByRole("button",{name:/Continue to Configure/i}));
  fireEvent.change(screen.getByPlaceholderText("mc-hardcore"),{target:{value:"panel-test"}});
  await waitFor(() => expect(client.getQueryState(["me"])?.status).toBe("success"));
  return client;
}

function next() {
  return screen.getByRole("button",{name:/Continue to Network/i});
}

async function submit() {
  fireEvent.click(next());
  expect(screen.getByText(/Configure tunnel credentials in Networking settings after creation/i)).toBeVisible();
  expect(screen.queryByRole("checkbox",{name:/Enable tunnel/i})).toBeNull();
  expect(screen.queryByTestId("tunnel-credentials-input")).toBeNull();
  expect(screen.queryByTestId("tunnel-existing-secret")).toBeNull();
  fireEvent.click(screen.getByRole("button",{name:/Continue to Review/i}));
  expect(screen.queryByText(/Tunnel provider|Tunnel credentials/i)).toBeNull();
  fireEvent.click(screen.getByRole("button",{name:/Create server/i}));
  await waitFor(() => expect(navigate).toHaveBeenCalledTimes(1));
}

describe("CreateServerWizard protected configuration", () => {
  beforeEach(() => { navigate.mockReset(); });

  it.each([["servers:create","templates:use"],["servers:write","templates:read"],["*"]].map(permissions=>({permissions})))(
    "never pre-binds a tunnel Secret or enables capture when granted $permissions", async ({permissions}) => {
      const {calls} = serve(makeTemplate(), permissions.includes("templates:use"), permissions);
      await configure();
      await submit();
      expect(calls.post?.spec).toBeDefined();
      expect(calls.post?.spec.networking).not.toHaveProperty("tunnel");
      expect(calls.post?.spec).not.toHaveProperty("capture");
      expect(calls.credentials).toBe(0);
    },
  );

  it("hides node and content overrides from a scoped creator and keeps ordinary inputs", async () => {
    const {calls} = serve(makeTemplate({spec:{configSchema:[
      {name:"list",displayName:"Workshop list",type:"string",required:true,contentControl:"mods"},
      {name:"pack",displayName:"Server pack",type:"string",contentControl:"modpack"},
      {name:"args",displayName:"Launch arguments",type:"string",contentControl:"appendMods"},
      {name:"other",displayName:"Server message",type:"string"},
    ]}}),true);
    await configure();
    expect(screen.queryByText("Node placement")).toBeNull();
    expect(screen.getByLabelText(/Workshop list/)).toBeDisabled();
    expect(screen.getByLabelText(/Server pack/)).toBeDisabled();
    const args = screen.getByLabelText(/Launch arguments/);
    fireEvent.change(args,{target:{value:"-MODS=123"}});
    expect(next()).toBeDisabled();
    expect(screen.getByTestId("step-reason")).toHaveTextContent(/plain launch arguments/i);
    fireEvent.change(args,{target:{value:"-foo -bar"}});
    fireEvent.change(screen.getByLabelText(/Server message/),{target:{value:"hello"}});
    await submit();
    expect(calls.post?.spec.config).toEqual({args:"-foo -bar",other:"hello"});
    expect(calls.post?.spec).not.toHaveProperty("nodeSelector");
    expect(calls.nodes).toBe(0);
  });

  it("derives full-template restrictions and drops protected selections when permissions change", async () => {
    const {state,calls} = serve(makeTemplate({spec:{
      capabilities:{mods:{idList:{env:"MOD_LIST"}}},
      configSchema:[
        {name:"workshop",envName:"MOD_LIST",displayName:"Workshop list",type:"string",contentControl:"appendMods"},
        {name:"file",envName:"MOD_LIST",displayName:"File value",type:"string",target:"file"},
      ],
    }}),false,["servers:write","templates:read"]);
    const client = await configure();
    expect(screen.getByLabelText(/Workshop list/)).toBeDisabled();
    fireEvent.change(screen.getByLabelText(/File value/),{target:{value:"kept"}});
    fireEvent.click(await screen.findByRole("button",{name:/Pin to node/i}));
    state.permissions = ["servers:create","templates:read"];
    await client.invalidateQueries({queryKey:["me"]});
    await waitFor(() => expect(screen.queryByText("Node placement")).toBeNull());
    await submit();
    expect(calls.post?.spec.config).toEqual({file:"kept"});
    expect(calls.post?.spec).not.toHaveProperty("nodeSelector");
  });

  it("accepts only the selected security fields and clears a withdrawn override before review", async () => {
    const {state,calls} = serve(makeTemplate(),true,["servers:create","templates:use","servers:security"]);
    state.securityFields = ["runAsUser"];
    const client = await configure();
    fireEvent.click(screen.getByRole("button",{name:/^Advanced security/}));
    const allowed = await screen.findByRole("button",{name:/Run-as user/});
    expect(screen.queryByRole("button",{name:/Run-as group/})).toBeNull();
    expect(screen.queryByRole("button",{name:/Volume ownership check/})).toBeNull();
    const user = userEvent.setup();
    await user.click(allowed);
    await user.click(await screen.findByRole("option",{name:"Custom value"}));
    const input = screen.getByRole("spinbutton",{name:"Run-as user value"});
    fireEvent.change(input,{target:{value:"2000"}});
    fireEvent.blur(input);
    expect(screen.getByText("1 override")).toBeVisible();
    state.securityFields = [];
    await client.invalidateQueries({queryKey:["fleet","placements"]});
    expect(await screen.findByText("Read-only")).toBeVisible();
    expect(screen.queryByText("1 override")).toBeNull();
    await submit();
    expect(calls.post?.spec).not.toHaveProperty("security");
  });

  it("preserves active edits through a temporary error, locks submission and withdraws a denied placement", async () => {
    const {state,calls} = serve(makeTemplate(),true);
    const client = await configure();
    fireEvent.click(next());
    fireEvent.click(screen.getByRole("button",{name:/Continue to Review/i}));
    const create = screen.getByRole("button",{name:/Create server/i});
    state.failure = 503;
    await act(async () => { await client.invalidateQueries({queryKey:["fleet","placements"]}); });
    expect(await screen.findByText("Clusters unavailable")).toBeVisible();
    expect(create).toBeDisabled();
    state.failure = 0;
    fireEvent.click(screen.getByRole("button",{name:"Retry"}));
    await waitFor(()=>expect(create).toBeEnabled());
    state.failure = 403;
    await act(async () => { await client.invalidateQueries({queryKey:["fleet","placements"]}); });
    await waitFor(()=>expect(create).not.toBeInTheDocument());
    expect(calls.post).toBeUndefined();
  });

  it("preserves active edits across refreshes and requires a fresh choice for a replacement template", async () => {
    const {state} = serve(makeTemplate({metadata:{uid:"old"},spec:{
      configSchema:[{name:"key",displayName:"Join key",type:"password"}],
    }}),true);
    const client = await configure();
    const input = screen.getByLabelText(/Join key/);
    fireEvent.change(input,{target:{value:"do-not-copy"}});
    state.template = {...state.template,status:{inUseCount:123}};
    await act(async () => { await client.invalidateQueries({queryKey:["fleet","placements"]}); });
    expect(screen.getByLabelText(/Join key/)).toHaveValue("do-not-copy");
    state.template = {...state.template,metadata:{...state.template.metadata,uid:"new"}};
    await act(async () => { await client.invalidateQueries({queryKey:["fleet","placements"]}); });
    expect(await screen.findByRole("button",{name:/Continue to Configure/i})).toBeDisabled();
    fireEvent.click(screen.getByRole("button",{name:/Minecraft/i}));
    fireEvent.click(screen.getByRole("button",{name:/Continue to Configure/i}));
    expect(screen.getByLabelText(/Join key/)).toHaveValue("");
  });
});
