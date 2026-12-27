import { describe, expect, it } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { resourceKey, ResourceTargetProvider } from "@/lib/resourceTarget";
import { makeCapture, makeServer, makeTemplate } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import type { GameServer } from "@/types";
import { SettingsTab } from "./Settings";

const target = {cluster:"remote", namespace:"gameplane-games", name:"alpha", uid:"alpha-uid"};
const toggle = () => screen.getByRole("switch", {name:"Enable Capture"});
const save = () => screen.getByRole("button", {name:"Save changes"});
const retention = () => screen.getByLabelText("Retention window value");

function setup(enabled = false, site = true, stored?: number) {
  const gs = makeServer({ metadata:{uid:target.uid}, spec:{capture:enabled || stored ?
    {enabled, retentionSeconds:stored} : undefined} });
  let live = gs;
  const writes: GameServer[] = [];
  const requests: string[] = [];
  let denied = false;
  let rejectToggle = false;
  const list = makeCapture({captureId:"prior", controls:{download:true, delete:true, stop:false}});
  const pin = (request: Request) => {
    expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
    const params = new URL(request.url).searchParams;
    expect(params.get("cluster")).toBe(target.cluster);
    expect(params.get("namespace")).toBe(target.namespace);
  };
  server.use(
    http.get("/servers/alpha/template", () => HttpResponse.json(makeTemplate())),
    http.get("/servers/alpha/capabilities", () => HttpResponse.json({target, capture:{
      enabled:site, files:true, state:"ready", defaultRetentionSeconds:300,
      maxRetentionSeconds:3600, defaultMaxDurationSeconds:300, defaultMaxSizeBytes:1024,
    }})),
    http.get("/servers/alpha", () => HttpResponse.json(live)),
    http.get(/\/servers\/alpha:captures$/, ({request}) => {
      pin(request);
      return denied ? new HttpResponse(null,{status:403}) :
        HttpResponse.json({captures:[list], total:1, limit:100, offset:0});
    }),
    http.put("/servers/alpha", async ({request}) => {
      pin(request);
      live = await request.json() as GameServer;
      writes.push(live);
      requests.push("put");
      return HttpResponse.json(live);
    }),
    http.post(/\/servers\/alpha:capture-(enable|disable)$/, ({request}) => {
      pin(request);
      requests.push(new URL(request.url).pathname);
      if (rejectToggle) return HttpResponse.json({error:"temporarily unavailable"},{status:503});
      return HttpResponse.json({name:target.name, status:{capture:{
        ready:false, activeCapture:null, lastCaptureTime:null, sidecarRestarts:0,
      }}});
    }),
  );
  const view = (allowed:boolean) => (
    <ResourceTargetProvider target={target} access={{
      permissions:["*"], availableActions:[], fullSettings:true, canWrite:true,
      isOwner:false, isCollaborator:false, canDelete:false, canControl:false, canConsole:false,
      capture:{read:true, enabled, enable:allowed && !enabled, disable:allowed && enabled,
        editRetention:allowed, start:allowed && enabled},
    }}>
      <SettingsTab name={target.name} ns={target.namespace} gs={gs} initialSection="capture" />
    </ResourceTargetProvider>
  );
  const {client,rerender} = renderWithQuery(view(true));
  return {
    requests, writes,
    fail: (fail:boolean) => {rejectToggle = fail;},
    revoke: () => rerender(<QueryClientProvider client={client}>{view(false)}</QueryClientProvider>),
    denyHistory: async () => {
      denied = true;
      await act(() => client.invalidateQueries({queryKey:resourceKey(target,"captures")}));
    },
  };
}

describe("capture settings", () => {
  it.each([false,true])("uses only the dedicated action from enabled=%s, even when the site disabled new captures", async enabled => {
    const {requests} = setup(enabled,!enabled);
    await waitFor(() => expect(toggle()).toBeEnabled());
    fireEvent.click(toggle());
    await waitFor(() => expect(save()).toBeEnabled());
    fireEvent.click(save());
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(requests).toEqual([enabled ? "/servers/alpha:capture-disable" : "/servers/alpha:capture-enable"]);
  });

  it("saves retention first, keeps opt-ins out of PUT, and retries only the failed activation", async () => {
    const {requests,writes,fail} = setup();
    fail(true);
    await waitFor(() => expect(toggle()).toBeEnabled());
    fireEvent.click(toggle());
    fireEvent.change(retention(), {target:{value:"15"}}); // minutes
    await waitFor(() => expect(save()).toBeEnabled());
    fireEvent.click(save());
    expect(await screen.findByText(/other settings were saved/i)).toBeInTheDocument();
    expect(writes[0].spec.capture).toEqual({retentionSeconds:900});
    expect(toggle()).toBeChecked();
    fail(false);
    await waitFor(() => expect(save()).toBeEnabled());
    fireEvent.click(save());
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(requests).toEqual(["put","/servers/alpha:capture-enable","/servers/alpha:capture-enable"]);
  });

  it("clears retention explicitly and retains the existing capture state", async () => {
    const {writes} = setup(true,true,600);
    await waitFor(() => expect(retention()).toBeEnabled());
    fireEvent.change(retention(), {target:{value:""}});
    await waitFor(() => expect(save()).toBeEnabled());
    fireEvent.click(save());
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(writes[0].spec.capture).toEqual({enabled:true});
  });

  it("uses the site ceiling and closes a dirty draft when the projected controls disappear", async () => {
    const {revoke, requests} = setup();
    await waitFor(() => expect(toggle()).toBeEnabled());
    fireEvent.click(toggle());
    fireEvent.change(retention(), {target:{value:"61"}});
    expect(screen.getByText(/Exceeds the cluster maximum of 3,600 seconds/)).toBeInTheDocument();
    expect(save()).toBeDisabled();
    fireEvent.change(retention(), {target:{value:"60"}});
    await waitFor(() => expect(save()).toBeEnabled());
    revoke();
    expect(save()).toBeDisabled();
    expect(retention()).toBeDisabled();
    expect(requests).toEqual([]);
  });

  it("offers historical rows when captures cannot start, hiding them on a denied refresh", async () => {
    const {denyHistory} = setup(false,false);
    expect(await screen.findByText("prior")).toBeInTheDocument();
    expect(screen.getByText(/New captures are disabled at this location/)).toBeInTheDocument();
    expect(toggle()).toBeDisabled();
    expect(screen.queryByRole("button", {name:"Start Capture"})).toBeNull();
    await denyHistory();
    await waitFor(() => expect(screen.queryByText("prior")).toBeNull());
  });
});
