import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { resourceKey, ResourceTargetProvider } from "@/lib/resourceTarget";
import { renderWithQuery } from "@/test/render";
import { SettingsTab } from "../Settings";

const target = { name: "arena", cluster: "remote", namespace: "games", uid: "arena-uid" };
type Control = {
  kind: string; label?: string; choices?: string[]; editable: boolean;
  contentControl?: string; removalOnly?: boolean;
};
type View = {
  fields: Record<string, unknown>;
  controls: Record<string, Control>;
  securityStatus?: Record<string, unknown>;
};
const revisionHeader = "X-Gameplane-Settings-Revision";
function mount(views: Record<string, View>, duties: string[] = [], absent = false, heartbeatOnly = false) {
  const writes: { path: string; method: string; body?: Record<string, unknown>; version: string | null; revision: string | null }[] =
    [];
  const previews: { action: string; value?: unknown }[] = [];
  let configured = !absent;
  let version = "41";
  const responses: { delayWrite?: Promise<void>; credentialError?: boolean; canRemove?: boolean; canReplace?: boolean } = {
    canRemove: !absent, canReplace: true,
  };
  const denied = new Set<string>();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init: RequestInit = {}) => {
      const url = new URL(input, "http://panel");
      if (
        url.searchParams.get("cluster") !== target.cluster ||
        url.searchParams.get("namespace") !== target.namespace
      )
        throw new Error("wrong scope");
      const path = url.pathname;
      const body = init.body ? JSON.parse(String(init.body)) : undefined;
      const revision = new Headers(init.headers).get(revisionHeader);
      if (url.search.includes("proof-")) throw new Error("revision in query parameters");
      if (path.endsWith("/access/preview")) {
        expect(body.expectedUid).toBe(target.uid);
        previews.push(...body.requests);
        return Response.json(
          body.requests.map((r: { action: string; value?: unknown }) => ({
            status:
              !denied.has(r.action) &&
              (!r.action.startsWith("tunnelCredentials.") || duties.includes(r.action))
                ? "permitted"
                : "denied",
          })),
        );
      }
      if (url.searchParams.get("expectedUid") !== target.uid) throw new Error("missing selected UID");
      if (path.endsWith(":tunnel-credentials")) {
        if (responses.credentialError) return new Response(null, {status: 403});
        if (init.method === "GET") return Response.json({
          configured, canRemove: responses.canRemove, canReplace: responses.canReplace,
        });
        const reviewed = url.searchParams.get("resourceVersion");
        writes.push({ path, method: init.method!, body, version: reviewed, revision });
        if (reviewed !== version && !(heartbeatOnly && revision === "proof-" + reviewed)) {
          return new Response(null, { status: 409 });
        }
        configured = init.method === "PUT";
        return new Response(null, { status: 204 });
      }
      const section = path.split("/").at(-1)!;
      if (!views[section]) throw new Error("unexpected unfiltered request " + path);
      if (init.method === "PUT") {
        writes.push({ path, method: "PUT", body, version: null, revision });
        await responses.delayWrite;
      }
      return Response.json({ uid: target.uid, resourceVersion: version, ...views[section] }, {
        headers: { [revisionHeader]: "proof-" + version },
      });
    }),
  );
  const render = renderWithQuery(
    <ResourceTargetProvider
      target={target}
      access={{
        availableActions: [
          ...Object.keys(views).map((section) => "settings." + section + ".view"),
          ...duties,
        ],
        fullSettings: false,
        canWrite: false,
        canControl: false,
        canConsole: false,
        canDelete: false,
        isOwner: false,
        isCollaborator: false,
      }}
    >
      <SettingsTab name={target.name} ns={target.namespace} />
    </ResourceTargetProvider>,
  );
  const refetch = async (section: string, nextVersion: string) => {
    version = nextVersion;
    await act(async () => {
      await render.client.invalidateQueries({ queryKey: resourceKey(target, "typed-settings", section) });
    });
  };
  return { writes, previews, client: render.client, refetch, responses };
}
afterEach(() => vi.unstubAllGlobals());
const control = (kind: string, label: string, choices?: string[]): Control => ({
  kind,
  label,
  choices,
  editable: true,
});

it("shows an existing boolean spelling without changing it during an unrelated edit", async () => {
  const {writes} = mount({game:{
    fields:{FLAG:"1", TITLE:"before"}, controls:{FLAG:control("string","PvP",["true","false"]), TITLE:control("string","Title")},
  }});
  const flag = await screen.findByLabelText("PvP");
  expect(flag).toHaveValue("true");
  fireEvent.change(flag,{target:{value:"false"}});
  fireEvent.change(flag,{target:{value:"true"}});
  fireEvent.change(screen.getByLabelText("Title"),{target:{value:"after"}});
  const save = screen.getByRole("button",{name:"Save changes"});
  await waitFor(()=>expect(save).toBeEnabled());
  fireEvent.click(save);
  await waitFor(()=>expect(writes[0]?.body?.fields).toEqual({TITLE:"after"}));
});

it("only clears an authorized stored override, and does not reveal its value to the form or preview", async () => {
  const views: Record<string, View> = {
    game: {
      fields: { MODS:"old-mods", PACK:"private-reference", FUTURE:"other-token" },
      controls: {
        MODS:{...control("string","Workshop"),contentControl:"mods",removalOnly:true},
        PACK:{...control("string","Pack"),contentControl:"modpack",editable:false},
        FUTURE:{...control("string","Unknown rule"),contentControl:"future"},
      },
    },
  };
  const {writes,previews,refetch} = mount(views);
  const workshop = await screen.findByLabelText("Workshop");
  expect(workshop).toBeDisabled();
  expect(workshop).toHaveValue("Stored value");
  expect(screen.getByLabelText("Unknown rule")).toBeDisabled();
  expect(screen.getByLabelText("Pack")).toHaveValue("Managed through Mods or Modpacks.");
  expect(document.body.innerHTML).not.toMatch(/private-reference|old-mods|other-token/);
  const save = screen.getByRole("button",{name:"Save changes"});
  await userEvent.click(screen.getByRole("button",{name:"Remove"}));
  await waitFor(()=>expect(save).toBeEnabled());
  expect(workshop).toHaveValue("Pending removal");
  expect(previews.at(-1)).toMatchObject({action:"settings.game.edit",value:null});
  expect(JSON.stringify(previews)).not.toContain("old-mods");
  await userEvent.click(screen.getByRole("button",{name:"Undo"}));
  expect(save).toBeDisabled();
  await userEvent.click(screen.getByRole("button",{name:"Remove"}));
  await waitFor(()=>expect(save).toBeEnabled());
  await userEvent.click(save);
  await waitFor(()=>expect(writes[0]?.body?.fields).toEqual({MODS:null}));
  await waitFor(()=>expect(save).toBeDisabled());
  await userEvent.click(screen.getByRole("button",{name:"Remove"}));
  views.game.controls.MODS = {...views.game.controls.MODS,editable:false,removalOnly:false};
  await refetch("game","42");
  await waitFor(()=>expect(screen.queryByRole("button",{name:"Undo"})).toBeNull());
  expect(save).toBeDisabled();
});

it("validates launch arguments before preview and never reinterprets them as a managed ID list", async () => {
  const views: Record<string, View> = {
    environment:{fields:{START:"-server"},controls:{START:{...control("string","Launch"),contentControl:"appendMods"}}},
  };
  const {previews,refetch} = mount(views);
  const input = await screen.findByLabelText("Launch");
  const save = screen.getByRole("button",{name:"Save changes"});
  fireEvent.change(input,{target:{value:"-mO_d.S=42"}});
  expect(save).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent(/plain launch arguments/i);
  fireEvent.change(input,{target:{value:"-server -debug"}});
  await waitFor(()=>expect(save).toBeEnabled());
  expect(previews).toContainEqual(expect.objectContaining({value:"-server -debug"}));
  expect(JSON.stringify(previews)).not.toContain("-mO_d.S");
  views.environment.controls.START = {...views.environment.controls.START,contentControl:"mods",removalOnly:true};
  await refetch("environment","42");
  await waitFor(()=>expect(save).toBeDisabled());
  expect(screen.queryByDisplayValue("-server -debug")).toBeNull();
  expect(screen.queryByRole("button",{name:"Remove"})).toBeNull();
});

it("withdraws a pending field edit when the field disappears on refresh", async () => {
  const views: Record<string, View> = {
    networking: {
      fields: { hostname: "initial.example", address: "before" },
      controls: { hostname: control("string", "Hostname"), address: control("string", "Address") },
    },
  };
  const { writes, refetch } = mount(views);
  const name = await screen.findByRole("textbox", { name: "Hostname" });
  fireEvent.change(name, { target: { value: "changed.example" } });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  views.networking = {
    fields: { address: "refreshed" },
    controls: { address: control("string", "Address") },
  };
  await refetch("networking", "42");
  await waitFor(() => expect(screen.queryByRole("textbox", { name: "Hostname" })).toBeNull());
  expect(save).toBeDisabled();
  fireEvent.click(save);
  expect(writes).toHaveLength(0);
});

it("never exposes a pending password as text or in preview keys after a schema change", async () => {
  const views: Record<string, View> = { game: {
    fields: { TOKEN: "__gameplane_redacted__" },
    controls: { TOKEN: control("password", "Token") },
  } };
  const {client, writes, previews, refetch} = mount(views);
  const secret = "pending-private-replacement";
  fireEvent.change(await screen.findByLabelText("Token"), {target: {value: secret}});
  const save = screen.getByRole("button", {name: "Save changes"});
  await waitFor(() => expect(save).toBeEnabled());
  views.game = {fields: {TOKEN: "public"}, controls: {TOKEN: control("string", "Token")}};
  await refetch("game", "42");
  await waitFor(() => expect(screen.getByRole("textbox", {name: "Token"})).toHaveValue("public"));
  expect(screen.queryByDisplayValue(secret)).toBeNull();
  expect(save).toBeDisabled();
  expect(JSON.stringify(previews)).not.toContain(secret);
  expect(JSON.stringify(client.getQueryCache().getAll().map(q => q.queryKey))).not.toContain(secret);
  expect(writes).toHaveLength(0);
  fireEvent.click(screen.getByRole("button", {name: "Discard"}));
  await waitFor(() => expect(screen.getByRole("textbox", {name: "Token"})).toBeEnabled());
});

it("allows discarding a draft even if the last editable field becomes read-only", async () => {
  const views: Record<string, View> = { networking: {
    fields: {hostname: "original.example"}, controls: {hostname: control("string", "Hostname")},
  } };
  const {writes, refetch} = mount(views);
  const name = await screen.findByRole("textbox", {name:"Hostname"});
  fireEvent.change(name, {target: {value: "unsaved.example"}});
  await waitFor(() => expect(screen.getByRole("button", {name: "Save changes"})).toBeEnabled());
  views.networking = {fields:{hostname:"saved.example"}, controls: {hostname:{kind:"string", editable:false}}};
  await refetch("networking", "43");
  await waitFor(() => expect(name).toBeDisabled());
  expect(name).toHaveValue("saved.example");
  fireEvent.click(screen.getByRole("button", {name:"Discard"}));
  expect(screen.queryByRole("button", {name:"Save changes"})).toBeNull();
  expect(writes).toEqual([]);
});

it("locks a section reopened while its save is still in flight", async () => {
  const {writes, responses} = mount({
    networking: {fields: {hostname: "old.example"}, controls: {hostname: control("string", "Hostname")}},
    general: {fields: {description: "first"}, controls: {description: control("string", "Description")}},
  });
  let finish!: () => void;
  responses.delayWrite = new Promise<void>(resolve => { finish = resolve; });
  // The navigation order always opens General before Networking,
  // regardless of the order in the API's availableActions list.
  await userEvent.click(await screen.findByRole("tab", {name:"Networking"}));
  fireEvent.change(await screen.findByLabelText("Hostname"), {target: {value:"submitted.example"}});
  const save = screen.getByRole("button", {name:"Save changes"});
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  try {
    await waitFor(() => expect(writes).toHaveLength(1));
    await userEvent.click(screen.getByRole("tab", {name: "General"}));
    expect(await screen.findByLabelText("Description")).toBeEnabled();
    await userEvent.click(screen.getByRole("tab", {name: "Networking"}));
    expect(await screen.findByLabelText("Hostname")).toBeDisabled();
    expect(screen.getByRole("button", {name: "Save changes"})).toBeDisabled();
  } finally {
    await act(async () => { finish(); });
  }
  await waitFor(() => expect(screen.getByLabelText("Hostname")).toBeEnabled());
  expect(writes).toHaveLength(1);
});

it("withdraws cached tunnel status and controls when the credential read is refused", async () => {
  const {client, responses} = mount({
    networking: {fields: {"tunnel.credentials": null}, controls: {"tunnel.credentials": {kind:"credentials", editable:false}}},
  }, ["tunnelCredentials.remove"]);
  expect(await screen.findByRole("button", {name:"Remove tunnel credentials"})).toBeEnabled();
  expect(screen.getByText("Configured")).toBeVisible();
  responses.credentialError = true;
  await act(async () => {
    await client.invalidateQueries({queryKey: resourceKey(target, "tunnel-credential-presence")});
  });
  await waitFor(() => expect(screen.queryByText("Configured")).toBeNull());
  expect(screen.queryByRole("button", {name:"Remove tunnel credentials"})).toBeNull();
});

it("withdraws a credential draft on loss of replacement authority and cannot replay it on restoration", async () => {
  const {client, responses, writes} = mount({
    networking: {fields: {"tunnel.credentials": null}, controls: {"tunnel.credentials": {kind:"credentials", editable:false}}},
  }, ["tunnelCredentials.replace","tunnelCredentials.remove"]);
  const refresh = () => act(async () => {
    await client.invalidateQueries({queryKey: resourceKey(target, "tunnel-credential-presence")});
  });
  fireEvent.change(await screen.findByRole("combobox", {name:"Provider"}),{target:{value:"frp"}});
  fireEvent.change(screen.getByLabelText("Tunnel credentials",{selector:"input"}),{target:{value:"retired"}});
  expect(screen.getByRole("button",{name:"Save credential"})).toBeEnabled();
  delete responses.canReplace;
  delete responses.canRemove;
  await refresh();
  await waitFor(()=>expect(screen.queryByRole("button",{name:"Save credential"})).toBeNull());
  expect(screen.queryByRole("button",{name:"Remove tunnel credentials"})).toBeNull();
  responses.canReplace = true;
  await refresh();
  expect(await screen.findByRole("button",{name:"Save credential"})).toBeDisabled();
  expect(screen.getByLabelText("Tunnel credentials",{selector:"input"})).toHaveValue("");
  expect(writes).toEqual([]);
});

it("can remove a confirmed broken credential reference without treating it as configured", async () => {
  const {client, responses, writes} = mount({
    networking: {fields: {"tunnel.credentials": null}, controls: {"tunnel.credentials": {kind:"credentials", editable:false}}},
  }, ["tunnelCredentials.remove"],true);
  expect(await screen.findByText("Not configured")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Remove tunnel credentials"})).toBeNull();
  responses.canRemove = true;
  await act(async () => {
    await client.invalidateQueries({queryKey: resourceKey(target,"tunnel-credential-presence")});
  });
  fireEvent.click(await screen.findByRole("button",{name:"Remove tunnel credentials"}));
  await waitFor(()=>expect(writes[0]).toMatchObject({method:"DELETE",version:"41",revision:"proof-41"}));
});

it("removes the displayed credential with the latest reviewed pair after a refresh", async () => {
  const { writes, refetch } = mount({
    networking: {
      fields: { "tunnel.credentials": null },
      controls: { "tunnel.credentials": { kind: "credentials", editable: false } },
    },
  }, ["tunnelCredentials.remove"]);
  const remove = await screen.findByRole("button", { name: "Remove tunnel credentials" });
  await refetch("networking", "44");
  await userEvent.click(remove);
  await waitFor(() => expect(writes[0]).toMatchObject({ method: "DELETE", version: "44", revision: "proof-44" }));
  expect(writes[0].body).toBeUndefined();
});

it("locks an enabled provider recipient and removes the enable option until setup succeeds", async () => {
  const networking = {
    fields: {"tunnel.credentials": null, "tunnel.provider":"frp", "tunnel.enabled": true},
    controls: {"tunnel.credentials": {kind:"credentials", editable:false},
      "tunnel.provider":control("string","Service"),"tunnel.enabled":control("boolean","Tunnel enabled")},
  };
  const {refetch, client, responses} = mount({networking}, ["tunnelCredentials.remove","tunnelCredentials.replace"]);
  expect(await screen.findByText("Configured")).toBeVisible();
  expect(screen.queryByRole("button",{name:"Remove tunnel credentials"})).toBeNull();
  expect(screen.getByLabelText("Service")).toBeDisabled();
  const provider = within(await screen.findByRole("combobox",{name:"Provider"}));
  expect(provider.getByRole("option",{name:"frp"})).toBeVisible();
  expect(provider.queryByRole("option",{name:"playit"})).toBeNull();
  networking.fields["tunnel.enabled"] = false;
  await refetch("networking","42");
  expect(await screen.findByRole("button",{name:"Remove tunnel credentials"})).toBeEnabled();
  responses.credentialError = true;
  await act(async () => {
    await client.invalidateQueries({queryKey:resourceKey(target,"tunnel-credential-presence")});
  });
  await waitFor(()=>expect(screen.getByRole("option",{name:"true"})).toBeDisabled());
});

it("keeps the reviewed networking revision with an unsaved hostname across polls", async () => {
  const { writes, refetch } = mount({
    networking: { fields: { hostname: "old.example" }, controls: { hostname: control("string", "Hostname") } },
  });
  fireEvent.change(await screen.findByLabelText("Hostname"), { target: { value: "new.example" } });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  await refetch("networking", "42");
  await refetch("networking", "43");
  await userEvent.click(save);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].revision).toBe("proof-41");
  expect(writes[0].body).toEqual({ uid: target.uid, resourceVersion: "41", fields: { hostname: "new.example" } });
});

it("submits a credential once with the provider selection's version after a heartbeat", async () => {
  const { writes, refetch, previews, client } = mount({
    networking: {
      fields: { "tunnel.credentials": null },
      controls: { "tunnel.credentials": { kind: "credentials", editable: false } },
    },
  }, ["tunnelCredentials.replace"], false, true);
  const select = await screen.findByRole("combobox", { name: "Provider" });
  fireEvent.change(select, { target: { value: "frp" } });
  const input = screen.getByLabelText("Tunnel credentials", { selector: "input" });
  fireEvent.change(input, { target: { value: "new-relay-key" } });
  await refetch("networking", "42");
  expect(input).toHaveValue("new-relay-key");
  await userEvent.click(screen.getByRole("button", { name: "Save credential" }));
  await waitFor(() => expect(input).toHaveValue(""));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ method: "PUT", version: "41", revision: "proof-41" });
  expect(writes[0].body).toEqual({ provider: "frp", values: { token: "new-relay-key" } });
  expect(JSON.stringify([previews, client.getQueriesData({})])).not.toContain("new-relay-key");
});

it("discards a conflicting tunnel replacement without sending it against a refreshed resource version", async () => {
  const { writes, refetch } = mount(
    {
      networking: {
        fields: { "tunnel.credentials": null },
        controls: { "tunnel.credentials": { kind: "credentials", editable: false } },
      },
    },
    ["tunnelCredentials.replace"],
  );
  const select = await screen.findByRole("combobox", { name: "Provider" });
  fireEvent.change(select, { target: { value: "frp" } });
  const password = screen.getByLabelText("Tunnel credentials", { selector: "input" });
  fireEvent.change(password, { target: { value: "retired-version-key" } });
  await refetch("networking", "42");
  const save = screen.getByRole("button", { name: "Save credential" });
  await userEvent.click(save);
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(password).toHaveValue("");
  expect(save).toBeDisabled();
  expect(writes.map((w) => w.version)).toEqual(["41"]);
  expect(writes[0].revision).toBe("proof-41");
  fireEvent.change(select, { target: { value: "playit" } });
  fireEvent.change(password, { target: { value: "reviewed-again" } });
  await userEvent.click(save);
  await waitFor(() =>
    expect(writes[1]).toMatchObject({
      version: "42",
        revision: "proof-42",
      body: { provider: "playit", values: { secretKey: "reviewed-again" } },
    }),
  );
});

it("edits JSON, native booleans and integers while retaining an unsaved field across section changes", async () => {
  const { writes } = mount({
    lifecycle: {
      fields: { suspend: false, stopGracePeriodSeconds: 12 },
      controls: {
        suspend: control("boolean", "Suspend"),
        stopGracePeriodSeconds: control("integer", "Stop timeout"),
      },
    },
    placement: {
      fields: { nodeSelector: { zone: "west" } },
      controls: { nodeSelector: control("json", "Node selector") },
    },
  });
  const save = () => screen.getByRole("button", { name: "Save changes" });
  const timeout = await screen.findByRole("textbox", { name: "Stop timeout" });
  fireEvent.change(timeout, { target: { value: "invalid" } });
  expect(save()).toBeDisabled();
  fireEvent.change(timeout, { target: { value: "30" } });
  fireEvent.change(screen.getByRole("combobox", { name: "Suspend" }), { target: { value: "true" } });
  await userEvent.click(screen.getByRole("tab", { name: "Placement" }));
  const selector = await screen.findByRole("textbox", { name: "Node selector" });
  fireEvent.change(selector, { target: { value: "{" } });
  expect(save()).toBeDisabled();
  fireEvent.change(selector, { target: { value: '{"zone":"east"}' } });
  await waitFor(() => expect(save()).toBeEnabled());
  await userEvent.click(save());
  await waitFor(() =>
    expect(writes[0]?.body).toEqual({
      uid: target.uid,
      resourceVersion: "41",
      fields: { nodeSelector: { zone: "east" } },
    }),
  );
  await userEvent.click(screen.getByRole("tab", { name: "Lifecycle" }));
  expect(await screen.findByRole("textbox", { name: "Stop timeout" })).toHaveValue("30");
  await waitFor(() => expect(save()).toBeEnabled());
  await userEvent.click(save());
  await waitFor(() => expect(writes[1]?.body?.fields).toEqual({ suspend: true, stopGracePeriodSeconds: 30 }));
});

it("cancels an erased password replacement while saving an unrelated field", async () => {
  const { writes } = mount({ game: {
    fields: { PLAYERS: "8", TOKEN: "__gameplane_redacted__" },
    controls: { PLAYERS: control("numeric-string", "Max players"), TOKEN: control("password", "Token") },
  } });
  const token = await screen.findByLabelText("Token");
  fireEvent.change(token, { target: { value: "temporary" } });
  fireEvent.change(token, { target: { value: "" } });
  fireEvent.change(screen.getByLabelText("Max players"), { target: { value: "12" } });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  await userEvent.click(save);
  await waitFor(() => expect(writes[0]?.body?.fields).toEqual({ PLAYERS: "12" }));
});

it("previews the UTF-8 length of a replacement without the actual password", async () => {
  const { previews, writes } = mount({
    game:{fields:{TOKEN:"__gameplane_redacted__"},controls:{TOKEN:control("password","Join password")}},
  });
  const value = "café☕";
  fireEvent.change(await screen.findByLabelText("Join password"),{target:{value}});
  const save = screen.getByRole("button",{name:"Save changes"});
  await waitFor(()=>expect(save).toBeEnabled());
  expect(previews.at(-1)?.value).toBe("xxxxxxxx");
  await userEvent.click(save);
  await waitFor(()=>expect(writes[0]?.body?.fields).toEqual({TOKEN:value}));
});

it("preserves module string and enum types and keeps password replacements out of preview cache keys", async () => {
  const { writes, previews, client } = mount({
    game: {
      fields: { PLAYERS: "8", MODE: "casual", TOKEN: "__gameplane_redacted__" },
      controls: {
        PLAYERS: control("numeric-string", "Max players"),
        MODE: control("string", "Mode", ["casual", "pro"]),
        TOKEN: control("password", "Token"),
      },
    },
  });
  const token = await screen.findByLabelText("Token");
  expect(token).toHaveAttribute("type", "password");
  expect(token).toHaveValue("");
  fireEvent.change(token, { target: { value: "new-private-value" } });
  fireEvent.change(screen.getByRole("textbox", { name: "Max players" }), { target: { value: "12" } });
  fireEvent.change(screen.getByRole("combobox", { name: "Mode" }), { target: { value: "pro" } });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  expect(JSON.stringify(previews)).not.toContain("new-private-value");
  expect(
    JSON.stringify(
      client
        .getQueryCache()
        .getAll()
        .map((q) => q.queryKey),
    ),
  ).not.toContain("new-private-value");
  await userEvent.click(save);
  await waitFor(() =>
    expect(writes[0]?.body?.fields).toEqual({ TOKEN: "new-private-value", PLAYERS: "12", MODE: "pro" }),
  );
  await waitFor(() => expect(save).toBeDisabled());
  await userEvent.click(screen.getByRole("button", { name: "Use default" }));
  await waitFor(() => expect(save).toBeEnabled());
  await userEvent.click(save);
  await waitFor(() => expect(writes[1]?.body?.fields).toEqual({ TOKEN: null }));
});

it("represents security ID overrides separately from image defaults and effective field status", async () => {
  const { writes } = mount({
    security: {
      fields: { runAsUser: { value: 1000 }, fsGroup: { useImageDefault: true } },
      controls: {
        runAsUser: control("security-id", "Run as user"),
        fsGroup: control("security-id", "Filesystem group"),
      },
      securityStatus: { runAsUser: { desired: { value: 1000 }, applied: { value: 999 } } },
    },
  });
  const user = await screen.findByRole("textbox", { name: "Run as user" });
  expect(user).toHaveValue("1000");
  expect(screen.getByText(/Desired: 1000 · Applied: 999/)).toBeVisible();
  expect(screen.getByLabelText("Filesystem group")).toHaveAttribute("placeholder", "Use image default");
  await userEvent.click(screen.getAllByRole("button", { name: "Use image default" })[0]);
  fireEvent.change(screen.getByLabelText("Filesystem group"), { target: { value: "2000" } });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  await userEvent.click(save);
  await waitFor(() =>
    expect(writes[0]?.body?.fields).toEqual({
      runAsUser: { useImageDefault: true },
      fsGroup: { value: 2000 },
    }),
  );
});

it("uses the refreshed settings revision when removing a tunnel credential", async () => {
  const { writes, refetch } = mount({
    networking: {
      fields: { "tunnel.credentials": null },
      controls: { "tunnel.credentials": { kind: "credentials", editable: false } },
    },
  }, ["tunnelCredentials.remove"]);
  expect(await screen.findByText("Configured")).toBeVisible();
  await refetch("networking", "42");
  await userEvent.click(await screen.findByRole("button", { name: "Remove tunnel credentials" }));
  expect(await screen.findByText("Not configured")).toBeVisible();
  expect(writes).toEqual([{
    method: "DELETE", path: "/servers/arena:tunnel-credentials", version: "42", revision: "proof-42", body: undefined,
  }]);
});

it.each(["replace", "remove"] as const)(
  "separates the tunnel %s duty from its sibling and pins the mutation",
  async (duty) => {
    const { writes, previews } = mount(
      {
        networking: {
          fields: { "tunnel.credentials": null },
          controls: { "tunnel.credentials": { kind: "credentials", editable: false } },
        },
      },
      ["tunnelCredentials." + duty],
    );
    expect(await screen.findByText("Configured")).toBeVisible();
    if (duty === "replace") {
      const save = await screen.findByRole("button", { name: "Save credential" });
      expect(save).toBeDisabled();
      expect(screen.queryByRole("button", { name: "Remove tunnel credentials" })).toBeNull();
      fireEvent.change(screen.getByRole("combobox", { name: "Provider" }), {
        target: { value: "tailscale" },
      });
      fireEvent.change(screen.getByLabelText("Tunnel credentials", { selector: "input" }), {
        target: { value: "new-key" },
      });
      await userEvent.click(save);
    } else {
      const remove = await screen.findByRole("button", { name: "Remove tunnel credentials" });
      expect(screen.queryByRole("button", { name: "Save credential" })).toBeNull();
      await userEvent.click(remove);
      expect(await screen.findByText("Not configured")).toBeVisible();
    }
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0]).toEqual({
      method: duty === "replace" ? "PUT" : "DELETE",
      path: "/servers/arena:tunnel-credentials",
      version: "41",
      revision: "proof-41",
      body: duty === "replace" ? { provider: "tailscale", values: { authKey: "new-key" } } : undefined,
    });
    expect(JSON.stringify(previews)).not.toContain("new-key");
  },
);
