import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import type { ReactElement } from "react";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { ServerStatusCard } from "./ServerStatusCard";
import type { GameServer, GameTemplate, StatusReading } from "@/types";

function renderWithQuery(ui: ReactElement, availableActions: string[] = ["metrics.view","players.count"]) {
  return baseRenderWithQuery(<ResourceTargetProvider target={{name:"s1",cluster:"local",uid:"uid-1"}}
    access={{availableActions,canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false}}>
    {ui}
  </ResourceTargetProvider>);
}

const fetchMock = vi.fn();

beforeEach(() => vi.stubGlobal("fetch", fetchMock));
afterEach(() => {
  fetchMock.mockReset();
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
    unmount();
    fetchMock.mockClear();
    renderWithQuery(component,[]);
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
