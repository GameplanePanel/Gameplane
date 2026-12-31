import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";

import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { CONFIG_REDACTED_MARKER } from "@/lib/validation";
import { SettingsTab } from "./Settings";
import type { GameServer } from "@/types";

type FetchInit = Parameters<typeof fetch>[1];

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
}));

const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

function jsonRes(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const SCHEMA = [
  { name: "MAX_PLAYERS", displayName: "Max players", type: "int", default: "16", min: 1, max: 255 },
  { name: "SERVER_PASSWORD", displayName: "Server password", type: "password" },
];

function gs(config?: Record<string, string>): GameServer {
  return {
    metadata: { name: "mc-survival", resourceVersion: "100" },
    spec: { templateRef: { name: "minecraft-java" }, config },
    status: { phase: "Running" },
  };
}

function stubTemplate(opts: { schema?: unknown[]; versions?: boolean; editable?: boolean } = {}, putBody?: { current: unknown }, latest?: GameServer) {
  fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
    if (url.startsWith("/servers/mc-survival/settings/game?")) return jsonRes({
      uid: "original", resourceVersion: "100", fields: { MAX_PLAYERS: "24" },
      controls: { MAX_PLAYERS: { kind: "numeric-string", label: "Max players", editable: opts.editable ?? false } },
    });
    if (url.startsWith("/servers/mc-survival/template")) {
      return jsonRes({
        metadata: { name: "minecraft-java" },
        spec: {
          displayName: "Minecraft",
          game: "minecraft-java",
          version: "1.0",
          image: "x",
          configSchema: opts.schema,
          versions: opts.versions ? [{ id: "1.21", displayName: "1.21", default: true }] : undefined,
        },
      });
    }
    if (url === "/servers/mc-survival?namespace=games" && (!init || init.method === "GET")) return jsonRes(latest ?? gs());
    if (url === "/servers/mc-survival?namespace=games" && init?.method === "PUT") {
      if (putBody) putBody.current = JSON.parse(init.body as string);
      return jsonRes(JSON.parse(init.body as string));
    }
    throw new Error(`unexpected fetch: ${url} ${init?.method ?? "GET"}`);
  });
}

function renderTab(ui: ReactElement, canWrite = true, ...extraActions: string[]) {
  const availableActions = ["settings.game.view", "settings.environment.view", ...extraActions];
  return baseRenderWithQuery(
    <ResourceTargetProvider
      target={{ cluster: "local", name: "mc-survival", uid: "original", namespace: "games" }}
      access={{ canWrite, fullSettings: canWrite, availableActions, canControl: canWrite, canConsole: canWrite, canDelete: canWrite, isOwner: canWrite, isCollaborator: false, permissions: canWrite ? ["*"] : ["servers:read"] }}
    >
      {ui}
    </ResourceTargetProvider>,
  );
}

describe("SettingsTab game configuration section", () => {
  it("masks a misdeclared RCON password and never reinterprets a pending edit when the alias moves", async () => {
    let passwordEnv = "RCON";
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/template")) return jsonRes({metadata:{name:"minecraft-java",uid:"same-installation"},
        spec:{image:"image",rcon:{passwordEnv},configSchema:[
          {name:"entry",envName:"RCON",type:"string",displayName:"Console value"},
        ]}});
      return jsonRes(gs());
    });
    const view = renderTab(<SettingsTab gs={gs({entry:CONFIG_REDACTED_MARKER})} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab",{name:"Game Configuration"}));
    const input = screen.getByLabelText("Console value");
    expect(input).toHaveAttribute("type","password");
    fireEvent.change(input,{target:{value:"sensitive-value"}});
    expect(screen.getByRole("button",{name:"Save changes"})).toBeEnabled();
    passwordEnv = "OTHER";
    await act(() => view.client.refetchQueries({queryKey:["resource","local","games","mc-survival","original","template"]}));
    await waitFor(()=>expect(screen.getByRole("button",{name:"Save changes"})).toBeDisabled());
    expect(document.body.innerHTML).not.toContain("sensitive-value");
  });

  it("blocks new references to service credentials including a named provider and prevents a raw RCON override", async () => {
    fetchMock.mockImplementation(async () => jsonRes({metadata:{name:"minecraft-java"},spec:{
      image:"image",rcon:{passwordEnv:"RCON"},
      capabilities:{mods:{registry:{providers:[{provider:"curseforge",credentialsSecretRef:{name:"catalog"}}]}}},
    }}));
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab",{name:"Environment"}));
    fireEvent.click(screen.getByRole("button",{name:"Add from secret"}));
    await screen.findByPlaceholderText("secret-name");
    const change = (label:string, value:string) => fireEvent.change(screen.getByLabelText(label),{target:{value}});
    change("Variable name","NORMAL");
    change("Secret key","auth");
    const save = screen.getByRole("button",{name:"Save changes"});
    for (const name of ["catalog","mc-survival-tunnel-auth","gameplane-agent-ca","mc-survival-rcon"]) {
      change("Secret name",name);
      expect(save).toBeDisabled();
      expect(screen.getByLabelText("Secret name")).toHaveAttribute("aria-invalid","true");
    }
    change("Secret name","app-input");
    expect(save).toBeEnabled();
    change("Variable name","RCON");
    expect(save).toBeDisabled();
    change("Variable name","NORMAL");
    expect(save).toBeEnabled();
  });

  it("allows removal of a legacy service Secret without allowing its name, key or consumer to change", async () => {
    stubTemplate();
    const original = gs();
    original.spec.env = [{name:"LEGACY",valueFrom:{secretKeyRef:{name:"mc-survival-files",key:"data"}}}];
    renderTab(<SettingsTab gs={original} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab",{name:"Environment"}));
    for (const name of ["Variable name","Secret name","Secret key"]) expect(screen.getByLabelText(name)).toBeDisabled();
    fireEvent.click(screen.getByRole("button",{name:"Remove"}));
    expect(screen.getByRole("button",{name:"Save changes"})).toBeEnabled();
  });

  it("never displays frozen raw credential inputs as editable literals", async () => {
    fetchMock.mockImplementation(async () => jsonRes({metadata:{name:"minecraft-java"},spec:{image:"image",rcon:{passwordEnv:"RCON"}}}));
    const original = gs();
    original.spec.env = [{name:"RCON",value:"secret-raw-value"}];
    renderTab(<SettingsTab gs={original} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab",{name:"Environment"}));
    expect(document.body.innerHTML).not.toContain("secret-raw-value");
    expect(screen.queryByRole("button",{name:"Add variable"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Remove"})).toBeNull();
  });

  it("never reinterprets an unsaved password when the same template name changes schema", async () => {
    let replacement = false;
    const writes = vi.fn();
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/template")) return jsonRes({metadata:{name:"minecraft-java", uid:"same-installation"},
        spec:{image:"image",configSchema: replacement ? [
          {name:"SERVER_PASSWORD", type:"string", displayName:"Ordinary text"},
        ] : SCHEMA}});
      if (init?.method === "PUT") writes();
      return jsonRes(gs());
    });
    const view = renderTab(<SettingsTab gs={gs()} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab", {name:"Game Configuration"}));
    fireEvent.change(screen.getByLabelText(/Server password/i), {target:{value:"do-not-reveal"}});
    expect(screen.getByRole("button", {name:"Save changes"})).toBeEnabled();
    replacement = true;
    await act(() => view.client.refetchQueries({queryKey:["resource","local","games","mc-survival","original","template"]}));
    await waitFor(() => expect(screen.getByRole("button", {name:"Save changes"})).toBeDisabled());
    expect(document.body.innerHTML).not.toContain("do-not-reveal");
    expect(screen.queryByLabelText("Ordinary text")).toBeNull();
    fireEvent.click(screen.getByRole("button", {name:"Discard"}));
    fireEvent.click(await screen.findByRole("tab", {name:"Game Configuration"}));
    expect(await screen.findByLabelText("Ordinary text")).toHaveValue("");
    expect(writes).not.toHaveBeenCalled();
  });

  it("uses scoped controls when the schema is private and keeps unrelated config and env on a full save", async () => {
    const original = gs({SECRET: CONFIG_REDACTED_MARKER, HIDDEN: "private", COUNT: "22"});
    original.spec.env = [{ name: "PASSWORD", value: CONFIG_REDACTED_MARKER }];
    const saved: GameServer[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/template")) {
        expect(new Headers(init?.headers).get("X-Gameplane-Server-UID")).toBe("original");
        return jsonRes({metadata:{ name:"minecraft-java" }, spec:{displayName:"Minecraft"}});
      }
      if (url.includes("/settings/game?") || url.includes("/settings/environment?")) {
        return jsonRes({uid:"original", resourceVersion:"100", fields:{ COUNT:"22" },
          controls:{COUNT:{label:"Visible count", kind:"numeric-string", editable:false}}});
      }
      if (url === "/servers/mc-survival?namespace=games") {
        if (init?.method === "PUT") saved.push(JSON.parse(init.body as string) as GameServer);
        return jsonRes(saved[0] ?? original);
      }
      throw new Error("Unexpected request");
    });
    renderTab(<SettingsTab gs={original} name="mc-survival" />);
    for (const name of ["Game Configuration", "Environment"]) {
      fireEvent.click(await screen.findByRole("tab", {name}));
      expect(await screen.findByLabelText("Visible count")).toBeDisabled();
      expect(document.body.innerHTML).not.toMatch(/SECRET|HIDDEN|PASSWORD|private|__gameplane_redacted__/);
      expect(screen.queryByRole("button", {name:/^(Remove|Add variable|Add from Secret)$/i})).toBeNull();
    }
    fireEvent.click(screen.getByRole("tab", { name:"General" }));
    fireEvent.change(screen.getByPlaceholderText(/Long-standing/), {target:{value:"new description"}});
    fireEvent.click(screen.getByRole("button", {name:"Save changes"}));
    await waitFor(() => expect(saved).toHaveLength(1));
    expect(saved[0]?.spec.config).toEqual(original.spec.config);
    expect(saved[0]?.spec.env).toEqual(original.spec.env);
  });

  it("requires explicit removal and a preview for a legacy content override", async () => {
    const original = gs({WORKSHOP: "secret-collection", COUNT: "12"});
    const saved: GameServer[] = [];
    const previews: unknown[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/template")) return jsonRes({
        metadata:{name:"minecraft-java"}, spec:{image:"x", capabilities:{mods:{idList:{env:"ID_LIST"}}},
          configSchema:[{name:"WORKSHOP", type:"string", envName:"ID_LIST", contentControl:"appendMods"},
            {name:"COUNT", type:"int"}]},
      });
      if (url.includes("/settings/game?")) return jsonRes({uid:"original", resourceVersion:"100",
        fields:{WORKSHOP:"secret-collection"}, controls:{WORKSHOP:{
          editable:true, kind:"string", contentControl:"mods", removalOnly:true,
        }}});
      if (url.includes("/access/preview?")) {
        previews.push(JSON.parse(init?.body as string));
        return jsonRes([{status:"permitted"}]);
      }
      if (url === "/servers/mc-survival?namespace=games") {
        if (init?.method === "PUT") saved.push(JSON.parse(init.body as string) as GameServer);
        return jsonRes(saved[0] ?? original);
      }
      throw new Error("Unexpected request");
    });
    renderTab(<SettingsTab gs={original} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab", {name:"Game Configuration"}));
    fireEvent.click(await screen.findByRole("button", {name:"Remove"}));
    expect(screen.getByLabelText("WORKSHOP")).toHaveValue("Pending removal");
    expect(document.body.innerHTML).not.toContain("secret-collection");
    const save = screen.getByRole("button", {name:"Save changes"});
    await waitFor(() => expect(save).toBeEnabled());
    expect(previews).toContainEqual({expectedUid:"original",requests:[{
      action:"settings.game.edit", operation:{transport:"HTTP",name:"PUT /servers/{name}/settings/game"},
      selector:{field:"WORKSHOP"}, value:null,
    }]});
    fireEvent.click(screen.getByRole("button", {name:"Undo"}));
    expect(save).toBeDisabled();
    fireEvent.click(screen.getByRole("button", {name:"Remove"}));
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);
    await waitFor(() => expect(saved[0]?.spec.config).toEqual({COUNT:"12"}));
  });

  it("appears after Version and before Resources when the template has a configSchema", async () => {
    stubTemplate({ schema: SCHEMA, versions: true });
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />, true, "settings.version.view");
    await screen.findByRole("tab", { name: /Game configuration/i });
    const names = screen.getAllByRole("tab").map((t) => t.textContent ?? "");
    const v = names.findIndex((n) => n.includes("Version"));
    const c = names.findIndex((n) => n.includes("Game Configuration"));
    const r = names.findIndex((n) => n.includes("Resources"));
    expect(v).toBeGreaterThanOrEqual(0);
    expect(c).toBe(v + 1);
    expect(r).toBe(c + 1);
  });

  it("keeps Version hidden without its view even when the template contains a version catalog", async () => {
    stubTemplate({ schema: SCHEMA, versions: true });
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />);
    await screen.findByRole("tab", { name: /Game configuration/i });
    expect(screen.queryByRole("tab", { name: "Version" })).toBeNull();
    expect(screen.getByRole("tab", { name: "Resources" })).toBeVisible();
  });

  it("is hidden when the template has no schema and the server has no config keys", async () => {
    stubTemplate({ schema: [] });
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    await screen.findByRole("tab", { name: /Resources/i });
    expect(screen.queryByRole("tab", { name: /Game configuration/i })).toBeNull();
  });

  it("is shown for a schemaless template when the server still has stray config keys", async () => {
    stubTemplate({ schema: [] });
    renderTab(<SettingsTab gs={gs({ OLD_SETTING: "legacy" })} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab", { name: /Game configuration/i }));
    expect(await screen.findByText("OLD_SETTING")).toBeInTheDocument();
  });

  it("saves edited config and echoes the stored-password marker so the API keeps it", async () => {
    const put: { current: unknown } = { current: null };
    stubTemplate({ schema: SCHEMA }, put, gs({ SERVER_PASSWORD: CONFIG_REDACTED_MARKER }));
    renderTab(<SettingsTab gs={gs({ SERVER_PASSWORD: CONFIG_REDACTED_MARKER })} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab", { name: /Game configuration/i }));
    fireEvent.change(await screen.findByLabelText(/Max players/), { target: { value: "8" } });
    fireEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(put.current).not.toBeNull());
    expect((put.current as GameServer).spec.config).toEqual({ MAX_PLAYERS: "8", SERVER_PASSWORD: CONFIG_REDACTED_MARKER });
  });

  it("disables Save while a value is invalid", async () => {
    stubTemplate({ schema: SCHEMA });
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />);
    fireEvent.click(await screen.findByRole("tab", { name: /Game configuration/i }));
    fireEvent.change(await screen.findByLabelText(/Max players/), { target: { value: "900" } });
    expect(await screen.findByText("Must be between 1 and 255.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Save changes/i })).toBeDisabled();
  });

  it("uses the exact read-only projection without write access", async () => {
    stubTemplate({ schema: SCHEMA });
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />, false);
    fireEvent.click(await screen.findByRole("tab", { name: /Game configuration/i }));
    expect(await screen.findByLabelText(/Max players/)).toHaveValue("24");
    expect(screen.getByText("You need permission to change this server's settings.")).toBeVisible();
    expect(screen.queryByRole("button", { name: /Save changes/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /Discard/i })).toBeNull();
    expect(screen.getByLabelText(/Max players/)).toBeDisabled();
  });

  it("omits the read-only note when the server grants a game field edit without full settings access", async () => {
    stubTemplate({ editable: true });
    renderTab(<SettingsTab gs={gs()} name="mc-survival" />, false, "settings.game.edit");
    fireEvent.click(await screen.findByRole("tab", { name: /Game configuration/i }));
    expect(await screen.findByLabelText(/Max players/)).toBeEnabled();
    expect(screen.queryByText("You need permission to change this server's settings.")).toBeNull();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Discard" })).toBeDisabled();
  });
});
