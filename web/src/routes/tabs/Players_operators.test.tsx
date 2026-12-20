import { describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import { renderWithQuery } from "@/test/render";
import { makePlayers } from "@/test/factories";
import { server } from "@/test/server";
import { PlayersTab } from "./Players";

const supported = makePlayers({ capabilities: { kick: false, ban: false, unban: false, operators: true } });

function renderPlayers(permissions = ["servers:read"], access = { isOwner: false, isCollaborator: false }) {
  return renderWithQuery(
    <ResourceTargetProvider target={{ cluster: "remote", namespace: "team", name: "alpha" }} access={{ canWrite: false, canControl: false, canConsole: false, canDelete: false, ...access, permissions }}>
      <PlayersTab name="alpha" ns="team" />
    </ResourceTargetProvider>,
  );
}

const target = { name: "alpha", uid: "uid-a", cluster: "remote", namespace: "team" };

function renderProjected(actions: string[], verified: unknown = {capabilities:{kick:true,ban:true,unban:true}}) {
  if (actions.some(action => ["players.kick", "players.ban", "players.unban"].includes(action))) {
    server.use(http.get("/servers/alpha/players", ({request}) => {
      if (new URL(request.url).searchParams.get("projection") === "capabilities") {
        return HttpResponse.json(verified as Record<string,unknown>);
      }
    }));
  }
  return renderWithQuery(
    <ResourceTargetProvider target={target}
      access={{ availableActions: actions, canControl: false, canWrite: false, canConsole: false,
        canDelete: false, isOwner: false, isCollaborator: false }}>
      <PlayersTab name="alpha" />
    </ResourceTargetProvider>,
  );
}

describe("projected player controls", () => {
  it.each([
    { capabilities:{kick:false} },
    { players:["Alex"], capabilities:{kick:true} },
  ])("rejects absent live support or a legacy roster in place of the capability-only projection (%j)", async result => {
    server.use(http.get("/servers/alpha/players", () => HttpResponse.json({
      players: ["Alex"], entries: [{displayName:"Alex", targets:{"players.kick":"ref"}}], capabilities:{kick:true},
    })));
    const {client} = renderProjected(["players.roster","players.kick"],result);
    await screen.findByText("Alex");
    await waitFor(()=>expect(client.isFetching()).toBe(0));
    expect(screen.queryByRole("button",{name:"Kick"})).toBeNull();
  });

  it("keeps legacy lists read-only without a scoped action projection", async () => {
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(makePlayers())),
      http.get("/servers/alpha/players/whitelist", () => HttpResponse.json(["Chris"])),
      http.get("/servers/alpha/players/banned", () => HttpResponse.json([{ name:"Sam" }])),
    );
    renderWithQuery(<ResourceTargetProvider target={target}
      access={{ canControl:true,canWrite:true,canDelete:true,canConsole:true,isOwner:true,isCollaborator:false }}>
      <PlayersTab name="alpha" />
    </ResourceTargetProvider>);
    await screen.findByText("alice");
    await userEvent.click(await screen.findByRole("button", {name:"Banned (1)"}));
    await userEvent.click(await screen.findByRole("button", {name:"Whitelist (1)"}));
    expect(screen.getByText("Chris")).toBeVisible();
    expect(screen.getByText("Sam")).toBeVisible();
    expect(screen.queryByRole("button",{name:/^(Kick|Ban alice|Unban Sam|Add|Remove Chris from whitelist)$/})).toBeNull();
  });

  it.each([false, undefined])("requires a live capability and hides extra identity fields (%s)", async (capability) => {
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json({
        entries: [{ displayName: "Alex", steamId: "private-id", faction: "private-faction",
          targets: { "players.kick": "kick-ref", "players.ban": "ban-ref" } }],
        capabilities: { kick: capability, ban: capability }, players: ["Alex"],
      })),
      http.get("/servers/alpha/players/banned", () => HttpResponse.json([
        { name: "Sam", source: "private-source", reason: "private-reason", targets: { "players.unban": "unban-ref" } },
      ])),
    );
    renderProjected(["players.roster", "players.kick", "players.bans", "players.ban"]);
    await screen.findByText("Alex");
    expect(screen.queryByRole("button", { name: /Kick|Ban Alex/ })).toBeNull();
    await userEvent.click(await screen.findByRole("button", { name: "Banned (1)" }));
    expect(screen.getByText("Sam")).toBeVisible();
    expect(screen.queryByText(/private-/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Unban Sam" })).toBeNull();
  });

  it("drops pending moderation on lost capability and hides stale names after a refused refresh", async () => {
    let kick = true, denied = false;
    const writes = vi.fn();
    server.use(
      http.get("/servers/alpha/players", () => denied ? new HttpResponse(null,{ status: 403 }) : HttpResponse.json({
        players: ["Alex"], entries: [{ displayName: "Alex", targets: { "players.kick": "old" } }], capabilities: { kick },
      })),
      http.post("/servers/alpha/players/kick", () => { writes(); return HttpResponse.json({ ok:true }); }),
    );
    renderProjected(["players.roster", "players.kick"]);
    await userEvent.click(await screen.findByRole("button", { name: "Kick" }));
    await userEvent.type(screen.getByPlaceholderText(/Reason/), "reason");
    const refresh = screen.getByRole("button", { name: "Refresh players" });
    kick = false;
    await userEvent.click(refresh);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Kick" })).toBeNull());
    expect(screen.getByText("Alex")).toBeVisible();
    kick = true;
    await userEvent.click(refresh);
    await screen.findByRole("button", { name: "Kick" });
    expect(screen.queryByPlaceholderText(/Reason/)).toBeNull();
    denied = true;
    await userEvent.click(refresh);
    await waitFor(() => expect(screen.queryByText("Alex")).toBeNull());
    expect(screen.queryByRole("button", { name: "Kick" })).toBeNull();
    expect(writes).not.toHaveBeenCalled();
  });

  it("requires both live Ban prerequisites, and only submits the current operation's target", async () => {
    const writes: unknown[] = [];
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json({
        online: 37, players: ["Alex"], entries: [{displayName: "Alex", steamId:"private-id",
          targets: { "players.kick": "not-granted", "players.ban": "ban-ref" } }],
        capabilities: { kick: true, ban: true },
      })),
      http.get("/servers/alpha/players/banned", () => HttpResponse.json([])),
      http.post("/servers/alpha/players/ban", async ({request}) => {
        writes.push(await request.json());
        return HttpResponse.json({ok:true,raw:"private-game-output"});
      }),
    );
    const first = renderProjected(["players.roster", "players.ban"]);
    await screen.findByText("Alex");
    expect(screen.queryByRole("button", {name:"Ban Alex"})).toBeNull();
    first.unmount();
    renderProjected(["players.roster","players.ban","players.bans"]);
    await userEvent.click(await screen.findByRole("button", {name:"Ban Alex"}));
    expect(screen.queryByText(/private-|37/)).toBeNull();
    expect(screen.queryByRole("button", {name:"Kick"})).toBeNull();
    await userEvent.click(screen.getByRole("button",{name:"Ban"}));
    await waitFor(() => expect(writes).toEqual([{target:"ban-ref"}]));
    await screen.findByText(/ban Alex ok/);
    expect(screen.queryByText(/private-/)).toBeNull();
  });

  it("refreshes expired list references before unbanning or removing an entry", async () => {
    const writes: unknown[] = [];
    let version = "old";
    server.use(
      http.get("/servers/alpha/players/banned", () => HttpResponse.json([
        { name: "Sam", targets: { "players.unban": version+"-unban" } },
      ])),
      http.get("/servers/alpha/players/whitelist", () => HttpResponse.json([
        { name: "Alex", displayName: "Alex", targets: { "allowlist.remove": version+"-remove" } },
      ])),
      http.post("/servers/alpha/players/*", async ({request}) => {
        writes.push(await request.json());
        return HttpResponse.json({ok:true});
      }),
    );
    const {client} = renderProjected(["players.bans","players.unban","allowlist.view","allowlist.remove"]);
    await userEvent.click(await screen.findByRole("button", {name:"Banned (1)"}));
    await userEvent.click(await screen.findByRole("button", {name:"Whitelist (1)"}));
    const unban = () => screen.getByRole("button",{name:"Unban Sam"});
    const remove = () => screen.getByRole("button",{name:"Remove Alex from whitelist"});
    const before = Date.now();
    await act(async () => {
      for (const kind of ["banned","whitelist"]) {
        client.setQueriesData<{issued:number;result:Array<{name:string;displayName?:string}>}>(
          {queryKey:resourceKey(target,kind)}, old => old && {...old, issued:before-61_000,
            result:old.result.map(row => ({...row,name:"Old "+row.name,displayName:"Old "+row.name}))});
      }
    });
    version = "new";
    fireEvent.click(await screen.findByRole("button",{name:"Unban Old Sam"}));
    fireEvent.click(await screen.findByRole("button",{name:"Remove Old Alex from whitelist"}));
    await waitFor(() => {
      for (const kind of ["banned","whitelist"]) {
        const row = client.getQueriesData<{issued:number}>({queryKey:resourceKey(target,kind)})[0]?.[1];
        expect(row?.issued).toBeGreaterThanOrEqual(before);
      }
      expect(unban()).toBeEnabled();
      expect(remove()).toBeEnabled();
    });
    expect(writes).toEqual([]);
    await userEvent.click(unban());
    await userEvent.click(remove());
    await waitFor(() => expect(writes).toEqual([{target:"new-unban"},{target:"new-remove"}]));
  });

  it("hides cached list entries and write actions on a failed refresh", async () => {
    let denied = false;
    server.use(
      http.get("/servers/alpha/players/whitelist", () => denied ? new HttpResponse(null,{ status:403 }) :
        HttpResponse.json([{ name:"Alex", displayName:"Alex", targets:{"allowlist.remove":"ref"} }])),
      http.get("/servers/alpha/players/banned", () => denied ? new HttpResponse(null,{ status:403 }) :
        HttpResponse.json([{name:"Sam", targets:{"players.unban":"ref"}}])),
    );
    renderProjected(["players.bans","players.unban","allowlist.view","allowlist.add","allowlist.remove"]);
    await userEvent.click(await screen.findByRole("button", {name:"Banned (1)"}));
    await userEvent.click(await screen.findByRole("button", {name:"Whitelist (1)"}));
    expect(screen.getByText("Alex")).toBeVisible();
    expect(screen.getByText("Sam")).toBeVisible();
    denied = true;
    await userEvent.click(screen.getByRole("button", { name: "Refresh players" }));
    await waitFor(() => expect(screen.queryAllByText(/Alex|Sam/)).toHaveLength(0));
    expect(screen.queryByRole("button", {name:"Add"})).toBeNull();
  });

  it("uses a permitted allowlist entry reference without reading the roster or allowing additions", async () => {
    const reads: string[] = [];
    const writes: unknown[] = [];
    server.use(
      http.get("/servers/alpha/players*", ({ request }) => {
        const url = new URL(request.url);
        reads.push(url.pathname);
        expect(url.searchParams.get("projection")).toBe("entries");
        return HttpResponse.json([{ name: "Alex", displayName: "Alex", targets: { "allowlist.remove": "ref-remove" } }]);
      }),
      http.post("/servers/alpha/players/whitelist/remove", async ({ request }) => {
        writes.push(await request.json());
        return HttpResponse.json({ ok: true });
      }),
    );
    renderProjected(["allowlist.view", "allowlist.remove"]);
    await userEvent.click(await screen.findByRole("button", { name: /Whitelist \(1\)/ }));
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Remove Alex from whitelist" }));
    await waitFor(() => expect(writes).toEqual([{ target: "ref-remove" }]));
    expect(reads.every((path) => path === "/servers/alpha/players/whitelist")).toBe(true);
  });

  it("keeps the selected kick reference through refresh without exposing an adjacent ban", async () => {
    let ref = "reviewed-reference";
    const writes: unknown[] = [];
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json({
        players: ["Player"], entries: [{ displayName: "Player", targets: { "players.kick": ref } }], capabilities: { kick: true },
      })),
      http.post("/servers/alpha/players/kick", async ({ request }) => {
        writes.push(await request.json());
        return HttpResponse.json({ ok: true });
      }),
    );
    renderProjected(["players.roster", "players.kick"]);
    await userEvent.click(await screen.findByRole("button", { name: "Kick" }));
    expect(screen.queryByRole("button", { name: /Ban/ })).not.toBeInTheDocument();
    expect(screen.queryByText("Online")).not.toBeInTheDocument();
    ref = "new-reference";
    await userEvent.click(screen.getByRole("button", { name: "Refresh players" }));
    await userEvent.type(screen.getByPlaceholderText(/Reason/), "request");
    await userEvent.click(screen.getAllByRole("button", { name: "Kick" }).at(-1)!);
    await waitFor(() => expect(writes).toEqual([{ target: "reviewed-reference", reason: "request" }]));
  });
});

describe("configured operators", () => {
  it("loads only the selected operator projection for an operator-list reader", async () => {
    const requests:string[]=[];
    server.use(http.get("/servers/alpha/players*", ({request})=>{
      const path=new URL(request.url).pathname;
      requests.push(path);
      return HttpResponse.json(path.endsWith("/operators") ? [{name:"GrantHolder"}] : supported);
    }));
    renderWithQuery(<ResourceTargetProvider target={{name:"alpha",uid:"uid-a",cluster:"remote",namespace:"team"}} access={{
      availableActions:["players.operators"],canControl:false,canWrite:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false,
    }}><PlayersTab name="alpha"/></ResourceTargetProvider>);
    expect(await screen.findByText("GrantHolder")).toBeInTheDocument();
    expect(screen.queryByText("Online")).not.toBeInTheDocument();
    expect(requests).toEqual(["/servers/alpha/players/operators"]);
  });

  it("shows offline identities to readers and refreshes the list in the selected scope", async () => {
    let refreshed = false;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(supported)),
      http.get("/servers/alpha/players/operators", ({ request }) => {
        const url = new URL(request.url);
        expect(url.searchParams.get("cluster")).toBe("remote");
        expect(url.searchParams.get("namespace")).toBe("team");
        return HttpResponse.json(refreshed ? [{ name: "NewOperator" }] : [{ name: "OfflineOperator", uuid: "operator-uuid" }, { name: "", uuid: "uuid-only" }]);
      }),
    );
    renderPlayers();
    const list = await screen.findByRole("region", { name: "Operators" });
    expect(await within(list).findByText("OfflineOperator")).toBeInTheDocument();
    expect(within(list).getByText("operator-uuid")).toBeInTheDocument();
    expect(within(list).getByText("uuid-only")).toBeInTheDocument();
    const card = screen.getAllByText("Operators").find((element) => element.closest('[data-slot="card"]'))!.closest('[data-slot="card"]') as HTMLElement;
    expect(within(card).getByText("2")).toBeInTheDocument();
    expect(within(list).queryByRole("button")).not.toBeInTheDocument();
    refreshed = true;
    await userEvent.click(screen.getByRole("button", { name: "Refresh players" }));
    expect(await within(list).findByText("NewOperator")).toBeInTheDocument();
    expect(within(list).queryByText("OfflineOperator")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Operators \(1\)/ }));
    expect(screen.queryByRole("region", { name: "Operators" })).not.toBeInTheDocument();
  });

  it("distinguishes loading operators from an empty list", async () => {
    let release!: () => void;
    const ready = new Promise<void>((resolve) => { release = resolve; });
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(supported)),
      http.get("/servers/alpha/players/operators", async () => { await ready; return HttpResponse.json([]); }),
    );
    renderPlayers();
    expect(await screen.findByText("Loading operators…")).toBeInTheDocument();
    expect(screen.queryByText("No operators configured.")).not.toBeInTheDocument();
    await act(async () => { release(); await ready; });
    expect(await screen.findByText("No operators configured.")).toBeInTheDocument();
  });

  it("replaces stale identities with an error and can retry through Refresh", async () => {
    let failed = false;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(supported)),
      http.get("/servers/alpha/players/operators", () => failed ? HttpResponse.text("operator list unavailable", { status: 502 }) : HttpResponse.json([{ name: "OfflineOperator" }])),
    );
    renderPlayers();
    await screen.findByText("OfflineOperator");
    failed = true;
    await userEvent.click(screen.getByRole("button", { name: "Refresh players" }));
    expect(await screen.findByText("Could not load operators. Refresh to try again.")).toBeInTheDocument();
    expect(screen.queryByText("OfflineOperator")).not.toBeInTheDocument();
    expect(screen.queryByText("No operators configured.")).not.toBeInTheDocument();
    failed = false;
    await userEvent.click(screen.getByRole("button", { name: "Refresh players" }));
    expect(await screen.findByText("OfflineOperator")).toBeInTheDocument();
  });

  it("loads operators independently when the initial live RCON snapshot fails", async () => {
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.text("upstream unavailable", { status: 502 })),
      http.get("/servers/alpha/players/operators", () => HttpResponse.json([{ name: "OfflineOperator" }])),
    );
    renderPlayers();
    expect(await screen.findByText("OfflineOperator")).toBeInTheDocument();
    expect(screen.getByText("Player information is unavailable.")).toBeInTheDocument();
  });

  it.each([false, undefined])("does not query a known unsupported capability (%s)", async (operators) => {
    let requests = 0;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(makePlayers({ capabilities: { kick: false, ban: false, unban: false, operators } }))),
      http.get("/servers/alpha/players/operators", () => { requests++; return HttpResponse.json([]); }),
    );
    renderPlayers();
    await screen.findByText("2 / 20 online");
    expect(requests).toBe(0);
    expect(screen.queryByText("Operators")).not.toBeInTheDocument();
  });

  it.each([401, 403])("does not probe after a denied snapshot (%s)", async (status) => {
    let requests = 0;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.text("denied", { status })),
      http.get("/servers/alpha/players/operators", () => { requests++; return HttpResponse.json([]); }),
    );
    renderPlayers();
    await screen.findByText("Player information is unavailable.");
    expect(requests).toBe(0);
    expect(screen.queryByText("Operators")).not.toBeInTheDocument();
  });

  it.each([404, 501])("hides an unsupported operator probe (%s)", async (status) => {
    let requests = 0;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.text("upstream unavailable", { status: 502 })),
      http.get("/servers/alpha/players/operators", () => { requests++; return HttpResponse.text("unsupported", { status }); }),
    );
    renderPlayers();
    await waitFor(() => expect(requests).toBe(1));
    await waitFor(() => expect(screen.queryByText("Loading operators…")).not.toBeInTheDocument());
    expect(screen.queryByText("Operators")).not.toBeInTheDocument();
    expect(screen.queryByText("Could not load operators. Refresh to try again.")).not.toBeInTheDocument();
  });

  it.each([false, true])("does not probe operators without read access, including a retired collaborator flag (%s)", async isCollaborator => {
    let requests = 0;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(supported)),
      http.get("/servers/alpha/players/operators", () => { requests++; return HttpResponse.json([]); }),
    );
    renderPlayers([], { isOwner: false, isCollaborator });
    await screen.findByText("2 / 20 online");
    expect(requests).toBe(0);
    expect(screen.queryByText("Operators")).not.toBeInTheDocument();
  });

  it("shows operators to an owner without a server read role on legacy responses", async () => {
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(supported)),
      http.get("/servers/alpha/players/operators", () => HttpResponse.json([{ name: "OfflineOperator" }])),
    );
    renderPlayers([], { isOwner: true, isCollaborator: false });
    expect(await screen.findByText("OfflineOperator")).toBeInTheDocument();
  });

  it.each([404, 501])("allows an explicit refresh to discover operators after an unsupported response (%s)", async (status) => {
    let available = false;
    let requests = 0;
    server.use(
      http.get("/servers/alpha/players", () => HttpResponse.json(supported)),
      http.get("/servers/alpha/players/operators", () => {
        requests++;
        return available ? HttpResponse.json([{ name: "OfflineOperator" }]) : HttpResponse.text("unsupported", { status });
      }),
    );
    renderPlayers();
    await waitFor(() => expect(requests).toBe(1));
    await waitFor(() => expect(screen.queryByText("Loading operators…")).not.toBeInTheDocument());
    expect(screen.queryByText("Operators")).not.toBeInTheDocument();
    available = true;
    await userEvent.click(screen.getByRole("button", { name: "Refresh players" }));
    expect(await screen.findByText("OfflineOperator")).toBeInTheDocument();
    expect(requests).toBe(2);
  });
});
