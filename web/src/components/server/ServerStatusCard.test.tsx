import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import type { ReactElement } from "react";
import { resourceKey, ResourceTargetProvider } from "@/lib/resourceTarget";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import { ServerStatusCard } from "./ServerStatusCard";
import type { GameServer, GameTemplate, StatusReading } from "@/types";

const target = { name: "s1", cluster: "remote", namespace: "games", uid: "uid-1" };

function renderWithQuery(ui: ReactElement, availableActions: string[] = ["metrics.view","players.count"]) {
  return baseRenderWithQuery(<ResourceTargetProvider target={target}
    access={{availableActions,canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false}}>
    {ui}
  </ResourceTargetProvider>);
}

const fetchMock = vi.fn();
const previews: { path: string; method?: string; body: { expectedUid: string; requests: ActionRequest[] } }[] = [];
const blocked = new Set<string>();

beforeEach(() => {
  vi.stubGlobal("fetch", (path: string, init?: RequestInit) => {
    if (!path.includes("/access/preview")) return fetchMock(path, init);
    const body = JSON.parse(String(init?.body)) as { expectedUid: string; requests: ActionRequest[] };
    previews.push({ path, method: init?.method, body });
    return Promise.resolve(jsonRes(body.requests.map(({ action, selector }) => ({
      status: action === "metrics.view" && selector?.field && !blocked.has(selector.field) ? "permitted" : "denied",
    }))));
  });
});
afterEach(() => {
  fetchMock.mockReset();
  previews.length = 0;
  blocked.clear();
  vi.unstubAllGlobals();
});

function jsonRes(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function tmpl(metrics: Array<{ id: string; displayName: string; unit?: string }>, rcon = "source"): GameTemplate {
  return {
    metadata: { name: "minecraft-java" },
    spec: {
      displayName: "Minecraft",
      game: "minecraft-java",
      version: "1",
      image: "img",
      rcon: { protocol: rcon },
      capabilities: { status: { metrics } },
    },
  };
}

describe("ServerStatusCard", () => {
  it("withdraws a previous metric on denied refresh and never loads blocked metrics",async()=>{
    let denied=false;
    fetchMock.mockImplementation(async()=>denied?new Response(null,{status:403}):jsonRes([
      {id:"seed",displayName:"World seed",value:"private-seed"},
    ]));
    const component=<ServerStatusCard name="s1" tmpl={tmpl([{id:"seed",displayName:"World seed"}])} running/>;
    const {client,unmount}=renderWithQuery(component);
    await screen.findByText("private-seed");
    denied=true;
    await act(async()=>{await client.refetchQueries();});
    await waitFor(()=>expect(screen.queryByText("private-seed")).toBeNull());
    expect(screen.queryByText("World seed")).toBeNull();
    unmount();
    fetchMock.mockClear();
    previews.length = 0;
    renderWithQuery(component,[]);
    expect(screen.queryByText("World seed")).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
    expect(previews).toHaveLength(0);
  });

  it("withdraws a blocked metric and its label while another metric remains authorized", async () => {
    const metrics = [{ id: "seed", displayName: "World seed" }, { id: "tps", displayName: "TPS" }];
    // Even a lagging status response can contain the previously visible value.
    fetchMock.mockImplementation(async () => jsonRes([
      { id: "seed", value: "private-seed" }, { id: "tps", value: "19.8" },
    ]));
    const { client } = renderWithQuery(<ServerStatusCard name="s1" tmpl={tmpl(metrics)} running />);
    expect(await screen.findByText("private-seed")).toBeVisible();
    expect(screen.getByText("19.8")).toBeVisible();
    expect(previews).toHaveLength(1);
    const request = new URL(previews[0].path, "http://panel");
    expect(request.pathname).toBe("/servers/s1/access/preview");
    expect(request.searchParams.get("cluster")).toBe("remote");
    expect(request.searchParams.get("namespace")).toBe("games");
    expect(previews[0].method).toBe("POST");
    expect(previews[0].body).toEqual({
      expectedUid: target.uid,
      requests: metrics.map(({ id }) => ({
        action: "metrics.view",
        operation: { transport: "HTTP", name: "GET /servers/{name}/status" },
        selector: { field: id },
      })),
    });

    blocked.add("seed");
    await act(async () => { await client.invalidateQueries({ queryKey: resourceKey(target, "decisions") }); });
    await waitFor(() => expect(screen.queryByText("World seed")).toBeNull());
    expect(await screen.findByText("19.8")).toBeVisible();
    expect(screen.getByText("TPS")).toBeVisible();
    expect(screen.queryByText("private-seed")).toBeNull();
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("does not request status when every declared metric is blocked", async () => {
    blocked.add("seed");
    const { client } = renderWithQuery(<ServerStatusCard name="s1" tmpl={tmpl([{ id: "seed", displayName: "World seed" }])} running />);
    await waitFor(() => expect(previews).toHaveLength(1));
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(screen.queryByText("World seed")).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("shows only authorized labels offline without reading the server", async () => {
    blocked.add("seed");
    renderWithQuery(<ServerStatusCard name="s1" tmpl={tmpl([
      { id: "seed", displayName: "World seed" }, { id: "tps", displayName: "TPS" },
    ])} running={false} />);
    expect(await screen.findByText("offline")).toBeVisible();
    expect(screen.getByText("TPS")).toBeVisible();
    expect(screen.queryByText("World seed")).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("renders nothing when no metrics are declared", () => {
    const { container } = renderWithQuery(
      <ServerStatusCard name="s1" tmpl={tmpl([])} running />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("renders nothing when the game has no rcon", () => {
    const { container } = renderWithQuery(
      <ServerStatusCard name="s1" tmpl={tmpl([{ id: "seed", displayName: "Seed" }], "none")} running />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("shows declared metrics with their resolved values", async () => {
    fetchMock.mockResolvedValue(
      jsonRes([
        { id: "seed", displayName: "World seed", value: "-4096" },
        { id: "tps", displayName: "TPS", value: "19.8", unit: "tps" },
      ] satisfies StatusReading[]),
    );
    renderWithQuery(
      <ServerStatusCard
        name="s1"
        tmpl={tmpl([
          { id: "seed", displayName: "World seed" },
          { id: "tps", displayName: "TPS", unit: "tps" },
        ])}
        running
      />,
    );
    expect(await screen.findByText("Game status")).toBeInTheDocument();
    expect(await screen.findByText("-4096")).toBeInTheDocument();
    expect(await screen.findByText("19.8")).toBeInTheDocument();
    expect(screen.getByText("World seed")).toBeInTheDocument();
  });

  it("shows a placeholder for a metric with no current reading", async () => {
    fetchMock.mockResolvedValue(jsonRes([] satisfies StatusReading[]));
    renderWithQuery(
      <ServerStatusCard name="s1" tmpl={tmpl([{ id: "seed", displayName: "World seed" }])} running />,
    );
    // The declared metric still renders its label; value falls back to —.
    expect(await screen.findByText("World seed")).toBeInTheDocument();
    expect(screen.getByText("—")).toBeInTheDocument();
  });

  it("falls back to a generic phase/uptime/version/players summary when a GameServer is given and no metrics are declared", () => {
    const gs: GameServer = {
      metadata: { name: "s1" },
      spec: { templateRef: { name: "minecraft-java" } },
      status: {
        phase: "Running",
        startedAt: new Date(Date.now() - 60_000).toISOString(),
        agent: { gameVersion: "1.21.4", playersOnline: 3 },
      },
    };
    renderWithQuery(<ServerStatusCard name="s1" tmpl={tmpl([])} running gs={gs} />);
    expect(screen.getByText("Game status")).toBeInTheDocument();
    expect(screen.getByText("Running")).toBeInTheDocument();
    expect(screen.getByText("1.21.4")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
  });
});
