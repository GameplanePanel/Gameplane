import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import type { ReactElement } from "react";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { OverviewTab } from "./Overview";
import type { GameServer, PlayersResp } from "@/types";

function renderWithQuery(ui: ReactElement, availableActions: string[] = ["players.count","players.roster","events.view","metrics.view"]) {
  return baseRenderWithQuery(<ResourceTargetProvider target={{name:"s1",cluster:"local",uid:"uid-1"}}
    access={{availableActions,canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false}}>
    {ui}
  </ResourceTargetProvider>);
}

const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});


function gs(overrides: Partial<GameServer["status"]> = {}): GameServer {
  return {
    metadata: { name: "s1" },
    spec: { templateRef: { name: "minecraft-java" } },
    status: { phase: "Running", ...overrides },
  };
}

function jsonRes(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

describe("OverviewTab recent events", () => {
  it("does not reuse an agent count or query blocked events when only basic identity is allowed", async () => {
    fetchMock.mockResolvedValue(jsonRes([]));
    renderWithQuery(<OverviewTab name="s1" gs={gs({agent:{playersOnline:931}})}/>,["server.view"]);
    expect(screen.getByText("Game status")).toBeVisible();
    expect(screen.queryByText("931")).toBeNull();
    expect(screen.queryByText("Recent events")).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("renders mapped Kubernetes events including a Warning", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(jsonRes([
          {
            id: "e1", time: "2026-01-01T00:00:00Z", type: "Warning",
            reason: "Failed", message: "Back-off pulling image",
            source: "kubelet", object: "Pod/s1-0", count: 3,
          },
          {
            id: "e2", time: "2026-01-01T00:00:00Z", type: "Normal",
            reason: "Pulling", message: "pulling image itzg/minecraft",
            source: "kubelet", object: "Pod/s1-0", count: 1,
          },
        ]));
      }
      return Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" }));
    });
    renderWithQuery(<OverviewTab gs={gs({ phase: "Starting" })} name="s1" />);
    expect(await screen.findByText("Failed: Back-off pulling image")).toBeInTheDocument();
    expect(screen.getByText("Pulling: pulling image itzg/minecraft")).toBeInTheDocument();
  });
});

describe("OverviewTab metric tiles", () => {
  it("shows measured bytes and the requested claim size when capacity is unknown", async () => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes([])));
    const server = gs({ phase: "Starting", agent: { lastHeartbeat: "now", diskUsedBytes: 0, diskTotalBytes: null } });
    server.spec.storage = { size: "10Gi" };
    renderWithQuery(<OverviewTab name="s1" gs={server} />);
    expect(await screen.findByText("10Gi requested")).toBeInTheDocument();
    expect(screen.getByText("0 B")).toBeInTheDocument();
  });

  it("renders real CPU, memory and disk usage from the heartbeat", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" })));
    renderWithQuery(<OverviewTab name="s1" gs={gs({
      agent: {
        lastHeartbeat: "now",
        cpuMillicores: 500, cpuLimitMillicores: 2000, // 25%
        memoryBytes: 536870912, memoryLimitBytes: 1073741824, // 512 MB / 1.0 GB = 50%
        diskUsedBytes: 2147483648, diskTotalBytes: 10737418240, // 2.0 GB / 10 GB = 20%
      },
    })} />);
    expect(await screen.findByText("Disk")).toBeInTheDocument();
    expect(screen.getByText("25%")).toBeInTheDocument(); // CPU 500/2000
    expect(screen.getByText("0.5 / 2.0 cores")).toBeInTheDocument();
    expect(screen.getByText("50%")).toBeInTheDocument();
    // formatBytes gives one decimal below 10 units: 1 GiB → "1.0 GB".
    expect(screen.getByText("512 MB / 1.0 GB")).toBeInTheDocument();
    expect(screen.getByText("20%")).toBeInTheDocument();
    expect(screen.getByText("2.0 GB / 10 GB")).toBeInTheDocument();
    // No Network tile (no stock-K8s per-pod source), and Players lives in
    // the sidebar card, not the metric row.
    expect(screen.queryByText("Network")).toBeNull();
  });

  it("renders '—' for usage when the agent heartbeat is stale/absent", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" })));
    // A stale heartbeat: the API drops the usage readings and flags stale,
    // so the tiles must render "—" rather than a frozen value or NaN.
    renderWithQuery(<OverviewTab name="s1" gs={gs({
      agent: { lastHeartbeat: "old", stale: true },
    })} />);
    expect(await screen.findByText("Disk")).toBeInTheDocument();
    // CPU, Memory and Disk all unknown → at least three em-dashes.
    expect(screen.getAllByText("—").length).toBeGreaterThanOrEqual(3);
  });

  it("shows cores/bytes and '—' limits when usage is known but limits are absent", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" })));
    // phase Starting disables the roster query, so the Players card falls
    // back to status.agent.playersOnline. Usage values are set but the
    // limits/total are absent/0, exercising the no-limit tile branches.
    renderWithQuery(<OverviewTab name="s1" gs={gs({
      phase: "Starting",
      agent: {
        lastHeartbeat: "now",
        cpuMillicores: 1500,                          // no limit → "1.50 cores", no bar
        memoryBytes: 536870912,                       // no limit → "512 MB" primary + "512 MB / —"
        diskUsedBytes: 1073741824, diskTotalBytes: null, // A directory scan observes usage only.
        playersOnline: 3,                             // exercises the players fallback branch
      },
    })} />);
    expect(await screen.findByText("1.50 cores")).toBeInTheDocument();
    expect(screen.getByText("512 MB")).toBeInTheDocument();
    expect(screen.getByText("512 MB / —")).toBeInTheDocument();
    expect(screen.getByText("1.0 GB")).toBeInTheDocument();
    expect(screen.queryByText("1.0 GB / —")).not.toBeInTheDocument();
    // Players fallback (phase != Running) feeds the sidebar card.
    expect(screen.getByText(/names not yet available/)).toBeInTheDocument();
  });
});

describe("OverviewTab players card", () => {
  it.each([true,false])("applies each independent read and drops stale player information (roster %s)",async names=>{
    let refused = false;
    fetchMock.mockImplementation(()=> Promise.resolve(refused ? new Response(null,{status:403}) : jsonRes({
      online:87, players:["Alex"], entries:[{displayName:"Alex",steamId:"private-id",faction:"private-faction"}],
      capabilities:{},
    })));
    const {client} = baseRenderWithQuery(<ResourceTargetProvider target={{name:"s1",uid:"uid-1",cluster:"west",namespace:"games"}}
      access={{availableActions:[names?"players.roster":"players.count"],canControl:false,canWrite:false,
        canDelete:false,canConsole:false,isOwner:false,isCollaborator:false}}>
      <OverviewTab name="s1" gs={gs({agent:{playersOnline:998}})} />
    </ResourceTargetProvider>);
    expect(await screen.findAllByText(names ? "Alex" : "87")).toHaveLength(names ? 1 : 2);
    expect(screen.queryByText(names ? "87" : "Alex")).toBeNull();
    expect(screen.queryByText(/private-/)).toBeNull();
    if (names) expect(screen.queryByText("998")).toBeNull();
    refused = true;
    await act(async()=>{ await client.invalidateQueries(); });
    await waitFor(()=>expect(screen.queryAllByText(names ? "Alex" : "87")).toHaveLength(0));
    expect(screen.queryByText("998")).toBeNull();
  });

  it("renders the readable roster without a count and does not fetch events", async () => {
    const paths: string[] = [];
    fetchMock.mockImplementation(async (url: string) => {
      const path = new URL(url, "http://localhost").pathname;
      paths.push(path);
      return jsonRes({ players: ["Rowan"], capabilities: {} });
    });
    baseRenderWithQuery(
      <ResourceTargetProvider target={{ name: "s1", uid: "u1", namespace: "games", cluster: "remote" }}
        access={{ availableActions: ["players.roster"], canWrite: false, canControl: false, canDelete: false,
          canConsole: false, isOwner: false, isCollaborator: false }}>
        <OverviewTab gs={gs()} name="s1" />
      </ResourceTargetProvider>,
    );
    expect(await screen.findByText("Rowan")).toBeInTheDocument();
    expect(screen.queryByText("Recent events")).not.toBeInTheDocument();
    expect(screen.queryByText("No players connected.")).not.toBeInTheDocument();
    expect(paths).toEqual(["/servers/s1/players"]);
  });

  it("shows 'No players connected.' when online is 0", async () => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes({
      online: 0, max: 20, players: [], asOf: "now",
      capabilities: { kick: true, ban: true, unban: true },
    } satisfies PlayersResp)));
    renderWithQuery(<OverviewTab gs={gs()} name="s1" />);
    expect(await screen.findByText("No players connected.")).toBeInTheDocument();
  });

  it("shows '—' and 'Player count unknown.' when online is -1", async () => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes({
      online: -1, max: -1, players: [], asOf: "now",
      capabilities: { kick: true, ban: true, unban: true },
    } satisfies PlayersResp)));
    renderWithQuery(<OverviewTab gs={gs()} name="s1" />);
    expect(await screen.findByText("Player count unknown.")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: /Players online · —/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText("-1")).not.toBeInTheDocument();
  });

  it("renders real player names from the snapshot", async () => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes({
      online: 2, max: 20, players: ["alice", "bob"], asOf: "now",
      capabilities: { kick: true, ban: true, unban: true },
    } satisfies PlayersResp)));
    renderWithQuery(<OverviewTab gs={gs()} name="s1" />);
    expect(await screen.findByText("alice")).toBeInTheDocument();
    expect(await screen.findByText("bob")).toBeInTheDocument();
    expect(screen.queryByText("player1")).toBeNull();
  });

  it("shows '+ N more' when there are more than 5 players", async () => {
    const players = ["a", "b", "c", "d", "e", "f", "g"];
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes({
      online: players.length, max: 20, players, asOf: "now",
      capabilities: { kick: true, ban: true, unban: true },
    } satisfies PlayersResp)));
    renderWithQuery(<OverviewTab gs={gs()} name="s1" />);
    expect(await screen.findByText("+ 2 more")).toBeInTheDocument();
  });

  it("filters the event list inline on Overview", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(jsonRes([
          {
            id: "e1", time: "2026-01-01T00:00:00Z", type: "Normal",
            reason: "Created", message: "Pod created",
            source: "kubelet", object: "Pod/s1-0", count: 1,
          },
        ]));
      }
      return Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" }));
    });
    renderWithQuery(<OverviewTab gs={gs()} name="s1" />);
    expect(await screen.findByText("Created: Pod created")).toBeVisible();
    await userEvent.click(screen.getByRole("button", {name: "Warnings"}));
    expect(screen.queryByText("Created: Pod created")).not.toBeInTheDocument();
    expect(screen.getByText("No warnings or errors.")).toBeVisible();
    expect(screen.queryByText(/View all/i)).not.toBeInTheDocument();
  });
});

describe("OverviewTab endpoint rendering", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each([
    ["play.example.net", "play.example.net:31742"],
    ["203.0.113.42", "203.0.113.42:31742"],
    ["2001:db8::42", "[2001:db8::42]:31742"],
  ])("shows and copies the assigned NodePort on %s", async (host, expected) => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText");
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes([])));
    const server = gs({
      phase: "Starting",
      endpoints: [{ name: "game", host, serviceAddress: "10.96.0.12", port: 31742 }],
    });
    server.spec.networking = { expose: "NodePort" };
    renderWithQuery(<OverviewTab gs={server} name="s1" />);

    expect(screen.getByText(expected)).toHaveAttribute("title", expected);
    await user.click(screen.getByTitle("Copy"));
    expect(writeText).toHaveBeenCalledExactlyOnceWith(expected);
    expect(screen.queryByText(/10\.96\.0\.12/)).not.toBeInTheDocument();
  });

  it.each([
    { host: "10.96.0.12", serviceAddress: "10.96.0.12", port: 31742 },
    { host: "10.96.0.12", port: 31742 },
    { host: "", serviceAddress: "10.96.0.12", port: 31742 },
    { host: "play.example.net", serviceAddress: "10.96.0.12", port: 0 },
    { host: "play.example.net", serviceAddress: "10.96.0.12", port: 65536 },
    { host: "play.example.net:25565", serviceAddress: "10.96.0.12", port: 31742 },
  ])("withholds a legacy or incomplete NodePort address ($host, $port)", (endpoint) => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes([])));
    const server = gs({ phase: "Starting", endpoints: [{ name: "game", ...endpoint }] });
    server.spec.networking = { expose: "NodePort", hostname: "play.example.net" };
    renderWithQuery(<OverviewTab gs={server} name="s1" />);

    expect(screen.queryByText(/10\.96\.0\.12|play\.example\.net/)).not.toBeInTheDocument();
    expect(screen.queryByTitle("Copy")).not.toBeInTheDocument();
  });

  it("shows the NodePort and a hostname hint while the host is unknown", () => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes([])));
    const server = gs({
      phase: "Starting",
      endpoints: [{ name: "game", host: "", serviceAddress: "10.96.0.12", port: 32051 }],
    });
    server.spec.networking = { expose: "NodePort" };
    renderWithQuery(<OverviewTab gs={server} name="s1" />);

    const externalRow = screen.getByText("External Address").parentElement!;
    expect(within(externalRow).getByText("Port 32051")).toBeInTheDocument();
    expect(screen.getByText(/Set a hostname in Settings → Networking/)).toBeInTheDocument();
    expect(screen.queryByText(/10\.96\.0\.12/)).not.toBeInTheDocument();
  });

  it.each([
    { host: "10.96.0.12", serviceAddress: "10.96.0.12", port: 31742 },
    { host: "", serviceAddress: "10.96.0.12", port: 0 },
    { host: "play.example.net", serviceAddress: "10.96.0.12", port: 31742 },
  ])("shows no bare port for $host:$port", (endpoint) => {
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes([])));
    const server = gs({ phase: "Starting", endpoints: [{ name: "game", ...endpoint }] });
    server.spec.networking = { expose: "NodePort" };
    renderWithQuery(<OverviewTab gs={server} name="s1" />);

    expect(screen.queryByText(/^Port \d/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Set a hostname/)).not.toBeInTheDocument();
  });

  it("copies the tunnel host and forwarded port for a tunneled NodePort server", async () => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText");
    fetchMock.mockImplementation(() => Promise.resolve(jsonRes([])));
    const server = gs({
      phase: "Starting",
      endpoints: [
        { name: "game", host: "relay.example.net", port: 25565, tunnelProvider: "frp" },
        { name: "game", host: "10.96.0.12", serviceAddress: "10.96.0.12", port: 31742 },
      ],
    });
    server.spec.networking = { expose: "NodePort" };
    renderWithQuery(<OverviewTab gs={server} name="s1" />);

    const externalRow = screen.getByText("External Address").parentElement!;
    expect(within(externalRow).getByText("relay.example.net:25565")).toBeInTheDocument();
    await user.click(within(externalRow).getByTitle("Copy"));
    expect(writeText).toHaveBeenCalledExactlyOnceWith("relay.example.net:25565");
    expect(screen.queryByText(/10\.96\.0\.12/)).not.toBeInTheDocument();
  });

  it("annotates the single address row with the pool it came from", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" })));
    renderWithQuery(<OverviewTab gs={gs({
      endpoints: [
        { name: "game", host: "172.18.255.203", port: 25565, pool: "pool-us-west" },
      ],
    })} name="s1" />);
    // The address appears exactly once — no duplicate external/cluster rows,
    // and no port suffix (design EZFW0: bare host + "pool: <name>" annotation).
    expect(await screen.findAllByText("172.18.255.203")).toHaveLength(1);
    expect(screen.getByText("pool: pool-us-west")).toBeInTheDocument();
    // No tunnel endpoint → no Tunnel row at all.
    expect(screen.queryByText("Tunnel")).not.toBeInTheDocument();
    // clusterEndpoint resolves to the same object as primary (no tunnel) →
    // Cluster Address is omitted rather than repeating the same value.
    expect(screen.queryByText("Cluster Address")).not.toBeInTheDocument();
  });

  it("renders the address cleanly when no pool is assigned", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" })));
    renderWithQuery(<OverviewTab gs={gs({
      endpoints: [
        { name: "game", host: "10.107.129.42", port: 30812 },
      ],
    })} name="s1" />);
    // SC-008: the address stays visible even without a pool…
    expect(await screen.findByText("10.107.129.42")).toBeInTheDocument();
    // …with no dangling pool label and no "undefined" leaking into the markup.
    expect(screen.queryByText(/pool:/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/undefined/i)).not.toBeInTheDocument();
    // Still no tunnel and no separate Cluster Address (same endpoint as primary).
    expect(screen.queryByText("Tunnel")).not.toBeInTheDocument();
    expect(screen.queryByText("Cluster Address")).not.toBeInTheDocument();
  });

  it("renders tunnel, external address, and cluster address rows for the bound endpoint", async () => {
    fetchMock.mockImplementation(() =>
      Promise.resolve(jsonRes({ online: 0, max: 20, players: [], asOf: "now" })));
    // A tunnel endpoint plus a distinct cluster-native endpoint: primary is
    // the tunnel (operator prepends it), clusterEndpoint is the first
    // non-tunnel entry after it — a different object from primary, so all
    // three rows render (design EZFW0: separate Host/Port fields under
    // Cluster Address, not a combined "host:port" string).
    renderWithQuery(<OverviewTab gs={gs({
      endpoints: [
        { name: "tunnel", host: "mc.frp.gameplane.dev", port: 25565, tunnelProvider: "frp" },
        { name: "game", host: "10.107.129.42", port: 30812 },
      ],
    })} name="s1" />);
    expect(await screen.findByText("Tunnel")).toBeInTheDocument();
    expect(screen.getByText("mc.frp.gameplane.dev:25565")).toBeInTheDocument();
    expect(screen.getByText("External Address")).toBeInTheDocument();
    expect(screen.getByText("Cluster Address")).toBeInTheDocument();
    expect(screen.getByText("Host")).toBeInTheDocument();
    expect(screen.getByText("Port")).toBeInTheDocument();
    expect(screen.getByText("10.107.129.42")).toBeInTheDocument();
    expect(screen.getByText("30812")).toBeInTheDocument();
  });
});
