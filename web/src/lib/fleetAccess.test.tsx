import { expect, it } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { makeServer, makeTemplate, makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { useFleetGameCodes, useFleetPlacements, useFleetServerSelection, useFleetServers } from "./fleet";

const selection = new Set(["games","other"]);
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
