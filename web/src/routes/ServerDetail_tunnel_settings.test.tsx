import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeServer, makeTemplate } from "@/test/factories";

// Mock the tabs that won't be tested
vi.mock("./tabs/Console", () => ({ ConsoleTab: () => <div>console-tab</div> }));
vi.mock("./tabs/Files", () => ({ FilesTab: () => <div>files-tab</div> }));
vi.mock("./tabs/Logs", () => ({ LogsTab: () => <div>logs-tab</div> }));
vi.mock("./tabs/Mods", () => ({ ModsTab: () => <div>mods-tab</div> }));
vi.mock("./tabs/Players", () => ({ PlayersTab: () => <div>players-tab</div> }));
vi.mock("./tabs/Backups", () => ({ BackupsTab: () => <div>backups-tab</div> }));
vi.mock("./tabs/Overview", () => ({ OverviewTab: () => <div>overview-tab</div> }));

const navigate = vi.fn();
const searchParams = {ns: "gameplane-games"};
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  useParams: () => ({ name: "tunnel-server" }),
  useSearch: () => searchParams,
  useNavigate: () => navigate,
}));

import type { GameServer, GameServerTunnel } from "@/types";
import { resourceKey } from "@/lib/resourceTarget";
import { ServerDetailPage } from "./ServerDetail";

const target = {name: "tunnel-server", namespace: "gameplane-games", cluster: "local", uid: "tunnel-uid"};

async function openNetworking(tunnel?: GameServerTunnel, stored = false) {
  const user = userEvent.setup();
  let live = makeServer({
    metadata: { name: target.name, uid: target.uid, resourceVersion: "42" },
    spec: { networking: { tunnel } },
  });
  const settings: GameServer[] = [];
  const credentials: { method: string; query: URLSearchParams; body?: unknown }[] = [];
  const requests: {action: string; selector?: {field?: string}; value?: unknown; operation:{name:string}}[] = [];
  const denied = new Set<string>();
  let configured = stored;
  server.use(
    http.get("/servers/tunnel-server", () => HttpResponse.json(live)),
    http.put("/servers/tunnel-server", async ({request}) => {
      const body = await request.json() as GameServer;
      settings.push(body);
      live = {...body, metadata:{...body.metadata,resourceVersion:"43"}};
      return HttpResponse.json(live);
    }),
    http.get("/templates", () => HttpResponse.json({ items: [makeTemplate()] })),
    http.post("/servers/tunnel-server/access/preview", async ({request}) => {
      const body = await request.json() as {expectedUid:string; requests:typeof requests};
      if (body.expectedUid !== target.uid) return new HttpResponse(null, {status:409});
      requests.push(...body.requests);
      return HttpResponse.json(body.requests.map(item => ({
        status: denied.has(item.selector?.field ?? item.action) ? "denied" : "permitted",
      })));
    }),
    http.all(/\/servers\/tunnel-server:tunnel-credentials$/, async ({request}) => {
      const query = new URL(request.url).searchParams;
      if (query.get("expectedUid") !== target.uid || query.get("namespace") !== target.namespace)
        return new HttpResponse(null, {status:404});
      if (request.method === "GET") {
        if (denied.has("presence")) return new HttpResponse(null,{status:403});
        return HttpResponse.json({configured, canReplace: !!live.spec.networking?.tunnel?.provider,
          canRemove: configured && !live.spec.networking?.tunnel?.enabled});
      }
      const body = request.method === "PUT" ? await request.json() : undefined;
      credentials.push({method:request.method, query, body});
      if (query.get("resourceVersion") !== live.metadata.resourceVersion) return new HttpResponse(null,{status:409});
      configured = request.method === "PUT";
      live = {...live,metadata:{...live.metadata,resourceVersion:"44"}};
      return new HttpResponse(null, {status:204});
    }),
  );
  const {client} = renderWithQuery(<ServerDetailPage />);
  await user.click(await screen.findByRole("tab", {name: /Settings/i}));
  await user.click(await screen.findByRole("tab", {name: /Networking/i}));
  const toggle = await screen.findByRole("switch", {name: "Enable tunnel"});
  const save = await screen.findByRole("button", {name: "Save changes"});
  const provider = await screen.findByRole("button", {name: /Provider/i});
  const choose = async (name:string) => {
    await waitFor(() => expect(provider).toBeEnabled());
    await user.click(provider);
    await user.click(await screen.findByRole("option", {name}));
  };
  return {user,client,toggle,save,provider,choose,settings,credentials,requests,denied};
}

describe("NetworkingSection tunnel configuration", () => {
  it("shows a disabled enable switch and asks for a saved provider before credential entry", async () => {
    const {toggle,choose,save,credentials} = await openNetworking();
    expect(toggle).toBeDisabled();
    expect(await screen.findByText(/Save the provider before storing credentials/)).toBeVisible();
    await choose("Tailscale");
    expect(screen.getByText("Tailnet only — not public")).toBeVisible();
    expect(screen.getByText(/becomes reachable only from your Tailscale network/)).toBeVisible();
    expect(screen.queryByLabelText("Tunnel credentials", {selector:"input"})).toBeNull();
    await waitFor(() => expect(save).toBeEnabled());
    expect(credentials).toEqual([]);
  });

  it("shows the playit.gg runtime address note before activation", async () => {
    const {choose} = await openNetworking();
    await choose("playit.gg");
    expect(screen.getByText("Public address assigned at runtime")).toBeVisible();
  });

  it("saves the provider disabled before accepting a UID- and revision-bound credential", async () => {
    const {user,choose,toggle,save,settings,credentials,requests} = await openNetworking();
    expect(toggle).not.toBeChecked();
    await choose("Tailscale");
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    await waitFor(() => expect(settings[0]?.spec.networking?.tunnel).toEqual({provider:"tailscale",enabled:false}));
    const provider = await screen.findByRole("combobox", {name:"Provider"});
    await waitFor(() => expect(provider).toBeEnabled());
    expect(within(provider).queryByRole("option",{name:"frp"})).toBeNull();
    fireEvent.change(provider, {target:{value:"tailscale"}});
    const input = screen.getByLabelText("Tunnel credentials", {selector:"input"});
    expect(input).toHaveAttribute("type","password");
    fireEvent.change(input,{target:{value:"tskey_private"}});
    expect(screen.getByRole("switch", {name:"Enable tunnel"})).toBeDisabled();
    expect(screen.getByRole("button", {name:"Save changes"})).toBeDisabled();
    await user.click(screen.getByRole("button",{name:"Save credential"}));
    await waitFor(() => expect(credentials).toHaveLength(1));
    expect(credentials[0].query.get("resourceVersion")).toBe("43");
    expect(credentials[0]).toMatchObject({method:"PUT",body:{provider:"tailscale",values:{authKey:"tskey_private"}}});
    expect(JSON.stringify({settings,requests})).not.toContain("tskey_private");
    expect(await screen.findByText("Configured")).toBeVisible();
    const enabled = screen.getByRole("switch", {name:"Enable tunnel"});
    await waitFor(() => expect(enabled).toBeEnabled());
    await user.click(enabled);
    await waitFor(() => expect(screen.getByRole("button", {name:"Save changes"})).toBeEnabled());
    await user.click(screen.getByRole("button",{name:"Save changes"}));
    await waitFor(() => expect(settings[1]?.spec.networking?.tunnel).toEqual({provider:"tailscale",enabled:true}));
    expect(JSON.stringify(settings)).not.toMatch(/tskey_private|credentialsSecretRef/);
    expect(screen.getByRole("switch",{name:"Enable tunnel"})).toBeChecked();
  });

  it("withdraws a cached positive status and stops activation after the read is denied", async () => {
    const {toggle,user,save,denied,client} = await openNetworking({provider:"tailscale",enabled:false}, true);
    expect(await screen.findByText("Configured")).toBeVisible();
    await user.click(toggle);
    await waitFor(() => expect(save).toBeEnabled());
    denied.add("presence");
    await act(async () => { await client.invalidateQueries({queryKey:resourceKey(target,"tunnel-credential-presence")}); });
    await waitFor(() => expect(save).toBeDisabled());
    expect(screen.queryByText("Configured")).toBeNull();
    expect(screen.queryByRole("button",{name:"Save credential"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Remove tunnel credentials"})).toBeNull();
  });

  it("disables before removing, preserving the provider and its settings", async () => {
    const active: GameServerTunnel = {provider:"playit",enabled:true,playit:{tunnelName:"survival"}};
    const {toggle,user,save,provider,settings,credentials} = await openNetworking(active,true);
    expect(await screen.findByText("Configured")).toBeVisible();
    expect(provider).toBeDisabled();
    expect(screen.queryByRole("button",{name:"Remove tunnel credentials"})).toBeNull();
    await user.click(toggle);
    expect(screen.queryByRole("button",{name:"Remove tunnel credentials"})).toBeNull();
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    const remove = await screen.findByRole("button",{name:"Remove tunnel credentials"});
    await waitFor(() => expect(remove).toBeEnabled());
    expect(settings[0]?.spec.networking?.tunnel).toEqual({...active,enabled:false});
    await user.click(remove);
    expect(await screen.findByText("Not configured")).toBeVisible();
    expect(credentials).toHaveLength(1);
    expect(credentials[0].method).toBe("DELETE");
    expect(credentials[0].query.get("resourceVersion")).toBe("43");
    await waitFor(() => expect(screen.getByRole("button",{name:/Provider/i})).toBeEnabled());
  });

  it("requires valid FRP mappings even on the disabled configuration and previews the exact edit", async () => {
    const {choose,user,save,requests,toggle} = await openNetworking();
    await choose("frp");
    expect(screen.getByDisplayValue("7000")).toBeVisible();
    fireEvent.change(screen.getByPlaceholderText("relay.example.com"), {target:{value:"relay.example.com"}});
    expect(screen.getByText("At least one port mapping is required for frp")).toBeVisible();
    expect(save).toBeDisabled();
    await user.click(screen.getByRole("button",{name:"Add port mapping"}));
    const name = screen.getAllByPlaceholderText("game")[0];
    const port = screen.getAllByPlaceholderText("8080")[0];
    fireEvent.change(name,{target:{value:"game"}});
    for (const value of ["0","65536","1.5",""]) {
      fireEvent.change(port,{target:{value}});
      expect(save).toBeDisabled();
    }
    fireEvent.change(port,{target:{value:"8080"}});
    await waitFor(() => expect(save).toBeEnabled());
    expect(toggle).toBeDisabled();
    expect(requests).toContainEqual({
      action:"settings.networking.edit", operation:{transport:"HTTP",name:"PUT /servers/{name}"},
      selector:{field:"tunnel.frp.remotePorts"},value:[{name:"game",remotePort:8080}],
    });
    await user.click(screen.getByRole("button",{name:"Add port mapping"}));
    expect(save).toBeDisabled();
    expect(screen.getAllByPlaceholderText("8080")[0]).toHaveValue(8080);
  });

  it("blocks an otherwise valid FRP save until the server address is supplied and sends the edited relay and ports", async () => {
    const { choose, user, save, settings, client, requests } = await openNetworking();
    await choose("frp");
    fireEvent.change(screen.getByDisplayValue("7000"), { target: { value: "7100" } });
    await user.click(screen.getByRole("button", { name: "Add port mapping" }));
    fireEvent.change(screen.getByPlaceholderText("game"), { target: { value: "game" } });
    fireEvent.change(screen.getByPlaceholderText("8080"), { target: { value: "25565" } });

    // A pending or denied preview must not explain the disabled Save button.
    const decisions = { queryKey: resourceKey(target, "decisions") };
    const edit = { action: "settings.networking.edit", operation: { transport: "HTTP", name: "PUT /servers/{name}" } };
    await waitFor(() => {
      expect(client.isFetching(decisions)).toBe(0);
      const current = client.getQueriesData<Record<string, boolean>>({ ...decisions, type: "active" });
      expect(current.some(([, grants]) => grants?.["networking.tunnel.frp.serverPort"] === true &&
        grants["networking.tunnel.frp.remotePorts"] === true)).toBe(true);
      const previews = requests.filter(item => item.selector?.field?.startsWith("tunnel.frp."));
      expect(previews).toContainEqual({ ...edit, selector: { field: "tunnel.frp.serverPort" }, value: 7100 });
      expect(previews).toContainEqual({
        ...edit, selector: { field: "tunnel.frp.remotePorts" }, value: [{ name: "game", remotePort: 25565 }],
      });
    });
    expect(screen.getByText("Server address is required for frp")).toBeVisible();
    expect(save).toBeDisabled();
    // HeroUI blocks pointer events on disabled buttons. jsdom lacks that CSS,
    // so a synthetic pointerdown can consume the next enabled press.
    fireEvent.click(save);
    expect(client.getMutationCache().getAll()).toHaveLength(0);
    expect(settings).toEqual([]);

    fireEvent.change(screen.getByPlaceholderText("relay.example.com"), { target: { value: "frp.example.org" } });
    await waitFor(() => expect(save).toBeEnabled());
    expect(requests).toContainEqual({ ...edit, selector: { field: "tunnel.frp.serverAddr" }, value: "frp.example.org" });
    expect(screen.queryByText("Server address is required for frp")).toBeNull();
    await user.click(save);
    await waitFor(() => {
      expect(settings).toHaveLength(1);
      expect(client.isMutating()).toBe(0);
      expect(screen.getByText("Saved.")).toBeVisible();
    });
    expect(settings[0].spec.networking?.tunnel).toEqual({
      provider: "frp",
      enabled: false,
      frp: {
        serverAddr: "frp.example.org",
        serverPort: 7100,
        remotePorts: [{ name: "game", remotePort: 25565 }],
      },
    });
  });

  it("requires a permitted removal of all FRP mappings before saving a different provider", async () => {
    const {choose,save,denied,requests} = await openNetworking({provider:"frp",enabled:false,
      frp:{serverAddr:"relay.example.com",remotePorts:[{name:"game",remotePort:8080}]}});
    denied.add("tunnel.frp.remotePorts");
    await choose("playit.gg");
    expect(await screen.findByRole("alert")).toHaveTextContent("unavailable");
    expect(save).toBeDisabled();
    expect(requests).toContainEqual({
      action:"settings.networking.edit", operation:{transport:"HTTP",name:"PUT /servers/{name}"},
      selector:{field:"tunnel.frp.remotePorts"},value:null,
    });
  });

  it("never merges activation onto another administrator’s replacement provider", async () => {
    const {user,toggle,save,settings} = await openNetworking({provider:"tailscale",enabled:false},true);
    await waitFor(() => expect(toggle).toBeEnabled());
    await user.click(toggle);
    await waitFor(() => expect(save).toBeEnabled());
    server.use(http.get("/servers/tunnel-server", () => HttpResponse.json(makeServer({
      metadata:{name:target.name,uid:target.uid,resourceVersion:"45"},
      spec:{networking:{tunnel:{provider:"playit",enabled:false}}},
    }))));
    await user.click(save);
    expect(await screen.findByText(/Server changed since you opened this page/i)).toBeVisible();
    expect(settings).toEqual([]);
    expect(toggle).toBeChecked();
  });

  it("does not drop an incomplete mapping, clear the final one, or apply a denied remote port", async () => {
    const {user,save,denied} = await openNetworking({provider:"frp",enabled:true,
      frp:{serverAddr:"relay.example.com",serverPort:7000,remotePorts:[{name:"game",remotePort:8080}]}},true);
    expect(await screen.findByText("Configured")).toBeVisible();
    expect(screen.getByPlaceholderText("relay.example.com")).toBeDisabled();
    expect(screen.getByDisplayValue("7000")).toBeDisabled();
    expect(screen.getAllByRole("button",{name:"Remove"})[0]).toBeDisabled();
    const port = screen.getAllByPlaceholderText("8080")[0];
    denied.add("tunnel.frp.remotePorts");
    fireEvent.change(port,{target:{value:"8081"}});
    await waitFor(() => expect(screen.getByRole("alert")).toBeVisible());
    expect(save).toBeDisabled();
    await user.click(screen.getByRole("button",{name:"Add port mapping"}));
    fireEvent.change(screen.getAllByPlaceholderText("game")[0],{target:{value:""}});
    expect(save).toBeDisabled();
  });

  it("keeps the frp CA certificate when another frp setting is edited", async () => {
    const caCertificate = "-----BEGIN CERTIFICATE-----\nZm9v\n-----END CERTIFICATE-----\n";
    const {user,save,settings} = await openNetworking({provider:"frp",enabled:false,
      frp:{serverAddr:"old.example.com",serverPort:7000,caCertificate,remotePorts:[{name:"game",remotePort:25565}]}});
    const address = await screen.findByDisplayValue("old.example.com");
    await waitFor(() => expect(address).toBeEnabled());
    fireEvent.change(address,{target:{value:"new.example.com"}});
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    await waitFor(() => expect(settings[0]?.spec.networking?.tunnel?.frp).toEqual({
      serverAddr:"new.example.com",
      serverPort:7000,
      caCertificate,
      remotePorts:[{name:"game",remotePort:25565}],
    }));
  });

  it("keeps a comma typed between two Tailscale tags until the next tag is typed", async () => {
    const {user,save,settings} = await openNetworking({provider:"tailscale",enabled:false},true);
    const tags = screen.getByPlaceholderText("tag:server, tag:minecraft");
    await user.type(tags, "tag:a, tag:b");
    expect(tags).toHaveValue("tag:a, tag:b");
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    await waitFor(() => expect(settings[0]?.spec.networking?.tunnel?.tailscale?.tags).toEqual(["tag:a","tag:b"]));
  });
});
