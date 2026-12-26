import { expect, it } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { makeServer, makeTemplate, makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { Fleet, useFleetGameCodes, useFleetPlacements, useFleetServerSelection, useFleetServers } from "./fleet";
import { createDashboardQueryClient } from "./queryClient";

const selection = new Set(["games","other"]);

it("limits mock placements to creation and template grants on the same target",async ()=>{
  const template = makeTemplate({spec:{
    configSchema:[{name:"selection",envName:"MOD_LIST",type:"string",default:"hidden"}],
    capabilities:{mods:{idList:{env:"MOD_LIST"}}},
  }});
  server.use(
    http.get("/users/me",()=>HttpResponse.json(makeUser({role:"delegate",permissionsByCluster:{
      local:{games:["servers:create","templates:use"], other:["servers:create"]},
      west:{"*":["templates:read"],games:["servers:write","servers:security"]},
    }}))),
    http.get("/namespaces",()=>HttpResponse.json({namespaces:["games","other"]})),
    http.get("/templates",()=>HttpResponse.json({items:[template]})),
  );
  const scoped = await Fleet.placements();
  expect(scoped.items).toHaveLength(1);
  expect(scoped.items[0]).toMatchObject({cluster:"local",namespace:"games",templatesLimited:true,securityFields:[]});
  const spec = scoped.items[0].templates[0].spec;
  expect(spec.configSchema?.[0]).toMatchObject({name:"selection",contentControl:"mods"});
  expect(JSON.stringify(spec)).not.toMatch(/MOD_LIST|hidden/);
  const full = await Fleet.placements({cluster:"west"});
  expect(full.items).toHaveLength(1);
  expect(full.items[0]).toMatchObject({cluster:"west",templatesLimited:false});
  expect(full.items[0].securityFields).toContain("runAsUser");
});

function Probe() {
  const fleet = useFleetServers();
  const byNamespace = useFleetServerSelection("local",selection);
  const placements = useFleetPlacements();
  const templates = useFleetGameCodes(fleet.data?.items);
  return <>
    <div>{fleet.data?.items.map(row=>row.target.name).join(",")}</div>
    <div>{byNamespace.data.items.map(row=>row.target.name).sort().join(",")}</div>
    <div>{placements.data?.items.map(row=>row.namespace).join(",")}</div>
    <div>{Array.from(templates.byName.values()).map(row=>row.spec.displayName).join(",")}</div>
  </>;
}

it("withdraws denied inventory, placements and per-namespace rows without losing accessible servers", async () => {
  let denied = false;
  const requested:string[] = [];
  function row(cluster:string, name:string) {
    return { target:{cluster,name,uid:name,namespace:"games"},resource:makeServer({metadata:{name}}),permissions:[] };
  }
  server.use(
    http.get("/users/me",()=>HttpResponse.json(makeUser({permissionsByCluster:{
      local:{"*":["templates:read"]},remote:{games:["templates:read"]},
    }}))),
    http.get("/fleet/servers",({request})=>{
      const ns = new URL(request.url).searchParams.get("namespace");
      if (denied && ns !== "other") return new HttpResponse(null,{status:403});
      return HttpResponse.json({
        items:ns ? [row("local",ns)] : [row("local","alpha"),row("remote","beta")],
        issues:[],partial:false,
      });
    }),
    http.get("/fleet/placements",()=>denied ? new HttpResponse(null,{status:403}) :
      HttpResponse.json({items:[{cluster:"local",namespace:"eligible",templates:[makeTemplate()]}]})),
    http.get("/templates",({request})=>{
      requested.push(new URL(request.url).searchParams.get("cluster") ?? "local");
      return HttpResponse.json({items:[makeTemplate()]});
    }),
  );
  const { client } = renderWithQuery(<Probe/>);
  expect(await screen.findByText("alpha,beta")).toBeVisible();
  expect(await screen.findByText("games,other")).toBeVisible();
  expect(await screen.findByText("eligible")).toBeVisible();
  expect(await screen.findByText("Minecraft (Vanilla)")).toBeVisible();
  expect(requested).toEqual(["local"]);

  client.setQueryData(["me"],makeUser({role:"none"}));
  await waitFor(()=>expect(screen.queryByText("Minecraft (Vanilla)")).toBeNull());
  denied = true;
  await client.invalidateQueries({queryKey:["fleet"]});
  expect(await screen.findByText("other")).toBeVisible();
  expect(screen.queryByText("alpha,beta")).toBeNull();
  expect(screen.queryByText("eligible")).toBeNull();
});

it("withdraws a denied template label immediately while keeping the visible server", async () => {
  let reads = 0;
  server.use(
    http.get("/users/me", () => HttpResponse.json(makeUser({permissionsByCluster:{local:{"*":["templates:read"]}}}))),
    http.get("/templates", () => ++reads === 1
      ? HttpResponse.json({items: [makeTemplate()]}) : new HttpResponse(null, {status: 403})),
  );
  function Labels() {
    const resource = makeServer({metadata:{name:"survival"}});
    const codes = useFleetGameCodes([{
      target:{cluster:"local", namespace:"games", name:"survival", uid:"selected"}, resource, permissions:[],
    }]);
    return <p>{resource.metadata.name} {Array.from(codes.byName.values()).map(item => item.spec.displayName)}</p>;
  }
  const {client} = renderWithQuery(<Labels />, {client: createDashboardQueryClient()});
  expect(await screen.findByText(/Minecraft \(Vanilla\)/)).toBeVisible();
  await act(async () => { await client.refetchQueries({queryKey:["templates"]}); });
  expect(reads).toBe(2);
  await waitFor(() => expect(screen.getByText("survival")).toBeVisible());
});
