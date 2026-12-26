import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import { QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { ModpacksTab } from "./Modpacks";
import type {
  GameTemplate,
  ModpackActive,
  ModpackView,
  RegistryProject,
  RegistryProviderInfo,
  RegistryVersion,
} from "@/types";

// Flow tests for the env-mode (CurseForge) install, change, downgrade and
// remove paths of the Modpacks tab. Requests are answered by fetchMock.

const fetchMock = vi.fn();
let scopedControl = true;
beforeEach(() => {
  scopedControl = true;
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

function jsonRes(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const operator = {
  id: 1, username: "u", displayName: "U", email: "", role: "operator",
  permissions: { "*": ["servers:read", "servers:write"] },
};
const viewer = { ...operator, role: "viewer", permissions: { "*": ["servers:read"] } };

const curseforge: RegistryProviderInfo = { provider: "curseforge", available: true, modpacks: true };

const pack: RegistryProject = {
  id: "1234", slug: "atm9", title: "All The Mods 9", author: "ATM Team", downloads: 1000, provider: "curseforge",
};

function version(id: string, name: string): RegistryVersion {
  return { id, name, versionNumber: name, gameVersions: ["1.21.1"], loaders: ["neoforge"], files: [] };
}

function baseView(over: Partial<ModpackView> = {}): ModpackView {
  return {
    active: null,
    phase: "",
    message: "",
    backupName: "",
    keyShared: true,
    missingFiles: [],
    missingFilesUnknown: false,
    downloadsPath: "/data/mods-downloads",
    backupAvailable: true, backupDestination: "daily", backupDestinationUid: "daily-uid",
    ...over,
  };
}

const installed: ModpackActive = {
  provider: "curseforge", project: "atm9", version: "2", title: "All The Mods 9", versionName: "2.0.0", pinned: true,
};

interface Opts {
  asViewer?: boolean;
  view?: ModpackView;
  versions?: RegistryVersion[];
  providers?: RegistryProviderInfo[];
  installStatus?: number;
  installError?: string;
  posts?: unknown[];
  deletes?: string[];
}

function route(o: Opts) {
  scopedControl = !o.asViewer;
  fetchMock.mockImplementation((url: string, init?: { method?: string; body?: string }) => {
    const method = init?.method ?? "GET";
    if (url.includes("/access/preview")) {
      const { requests } = JSON.parse(init!.body!) as { requests: { value: { backupFirst: boolean } }[] };
      return Promise.resolve(jsonRes(requests.map(({ value }) => ({
        status: value.backupFirst && o.view?.backupAvailable === false ? "denied" : "permitted",
      }))));
    }
    if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(o.asViewer ? viewer : operator));
    if (url.includes("/mods/registry/providers")) return Promise.resolve(jsonRes(o.providers ?? [curseforge]));
    if (url.includes("/mods/registry/search")) return Promise.resolve(jsonRes([pack]));
    if (url.includes("/versions?")) return Promise.resolve(jsonRes(o.versions ?? []));
    if (url.endsWith("/servers/s1")) return Promise.resolve(jsonRes({ metadata: { name: "s1" }, spec: {} }));
    if (url.includes("/servers/s1/modpack") && method === "POST") {
      o.posts?.push(JSON.parse(init?.body ?? "{}"));
      if (o.installError) return Promise.resolve(jsonRes({ error: o.installError }, o.installStatus ?? 409));
      return Promise.resolve(jsonRes(baseView({ phase: "BackingUp" }), 202));
    }
    if (url.includes("/servers/s1/modpack") && method === "DELETE") {
      o.deletes?.push(url);
      return Promise.resolve(jsonRes(baseView({ phase: "Applying" }), 202));
    }
    if (url.includes("/servers/s1/modpack")) return Promise.resolve(jsonRes(o.view ?? baseView()));
    return Promise.resolve(jsonRes({}));
  });
}

function curseforgeTmpl(): GameTemplate {
  return {
    metadata: { name: "t" },
    spec: {
      displayName: "T", game: "g", version: "1", image: "img",
      capabilities: {
        mods: {
          loaders: { l: { path: "mods" } },
            registry: { providers: [{ provider: "curseforge", modpacks: { mode: "env" } }] },
        },
      },
    },
  };
}

function renderTab() {
  return renderWithQuery(<ModpacksTab name="s1" tmpl={curseforgeTmpl()} />);
}

function renderWithQuery(ui: ReactElement) {
  return baseRenderWithQuery(
    <ResourceTargetProvider
      target={{ cluster: "local", name: "s1", namespace: "games", uid: "server-uid" }}
      access={{
        availableActions: ["content.view", "content.browse", ...(scopedControl ? ["content.packInstall", "content.packReplace", "content.packRemove"] : [])],
        canWrite: scopedControl, canControl: scopedControl, canConsole: scopedControl, canDelete: false,
        isOwner: false, isCollaborator: false,
        permissions: scopedControl ? ["servers:read", "servers:write"] : ["servers:read"],
      }}
    >
      {ui}
    </ResourceTargetProvider>,
  );
}

describe("Modpacks install flow (env-mode)", () => {
  it("allows removing a stale active pack after its original provider was dropped", async () => {
    route({ view: baseView({ active: installed }) });
    const tmpl = curseforgeTmpl();
    tmpl.spec.capabilities!.mods!.registry!.providers = [{ provider: "thunderstore", modpacks: { mode: "deps" } }];
    baseRenderWithQuery(<ResourceTargetProvider target={{ cluster: "west", namespace: "games", name: "s1", uid: "uid" }}
      access={{ availableActions: ["content.view", "content.packRemove"], canWrite: false, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false }}>
      <ModpacksTab name="s1" tmpl={tmpl} />
    </ResourceTargetProvider>);
    expect(await screen.findByRole("button", { name: "Remove" })).toBeEnabled();
    expect(screen.getByText(pack.title)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Change version" })).toBeNull();
  });

  it("requires an action projection even if legacy control and write are true", () => {
    route({ view: baseView({ active: installed }) });
    baseRenderWithQuery(<ResourceTargetProvider target={{ cluster: "local", namespace: "games", name: "s1", uid: "uid" }}
      access={{ canWrite: true, canControl: true, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false }}>
      <ModpacksTab name="s1" tmpl={curseforgeTmpl()} />
    </ResourceTargetProvider>);
    expect(screen.queryByText(pack.title)).toBeNull();
    expect(fetchMock.mock.calls.some(([url]) => url.includes("/servers/s1/mod"))).toBe(false);
    expect(screen.queryByRole("button", { name: /Install|Change version|Remove/ })).toBeNull();
  });

  it("drops an approved removal when a refresh replaces the active pack", async () => {
    const deletes: string[] = [];
    route({ deletes, view: baseView({ active: installed }) });
    const { client } = renderTab();
    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Remove modpack" })).toBeEnabled());
    const key = resourceKey({ cluster: "local", name: "s1", namespace: "games", uid: "server-uid" }, "modpack", "s1", undefined);
    await act(async () => { client.setQueryData(key, baseView({ active: { ...installed, project: "other", title: "Another pack" } })); });
    await screen.findByText("Another pack");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(deletes).toEqual([]);
  });

  it("preserves browsing without fetching the installed pack or treating legacy control as install permission", async () => {
    route({ view: baseView({ active: installed }) });
    baseRenderWithQuery(<ResourceTargetProvider target={{ cluster: "west", namespace: "games", name: "s1", uid: "uid" }}
      access={{ availableActions: ["content.browse", "content.packInstall"], canWrite: true, canControl: true, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false }}>
      <ModpacksTab name="s1" tmpl={curseforgeTmpl()} />
    </ResourceTargetProvider>);
    expect(await screen.findByText(pack.title)).toBeVisible();
    expect(fetchMock.mock.calls.some(([url]) => url.includes("/servers/s1/modpack"))).toBe(false);
    expect(screen.queryByRole("button", { name: /Install|Remove/ })).toBeNull();
  });

  it("allows removal without replacement and omits the backup effect when it is not approved", async () => {
    const deletes:string[]=[];
    route({deletes,view:baseView({active:installed,phase:"Applied",backupAvailable:true})});
    const original=fetchMock.getMockImplementation()!;
    const values:unknown[]=[];
    fetchMock.mockImplementation((url:string,opts?:{method?:string;body?:string})=>{
      if(!url.includes("/access/preview")) return original(url,opts);
      const body=JSON.parse(opts!.body!) as {expectedUid:string;requests:{action:string;operation:{name:string};value:{backupFirst:boolean}}[]};
      expect(body.expectedUid).toBe("server-uid");
      return Promise.resolve(jsonRes(body.requests.map(req=>{
        values.push(req.value);
        const permitted=req.action==="content.packRemove" && req.operation.name==="DELETE /servers/{name}/modpack" && !req.value.backupFirst;
        return {status:permitted?"permitted":"denied"};
      })));
    });
    baseRenderWithQuery(<ResourceTargetProvider target={{cluster:"west",namespace:"games",name:"s1",uid:"server-uid"}} access={{
      availableActions:["content.view","content.packRemove"],canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false,
    }}><ModpacksTab name="s1" ns="games" tmpl={curseforgeTmpl()}/></ResourceTargetProvider>);
    const remove = await screen.findByRole("button",{name:"Remove"});
    expect(screen.queryByRole("button",{name:"Change version"})).not.toBeInTheDocument();
    expect(screen.queryByText("Browse modpacks")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([url]) => url.includes("/mods/registry/"))).toBe(false);
    fireEvent.click(remove);
    const confirm=await screen.findByRole("button",{name:"Remove modpack"});
    await waitFor(()=>expect(confirm).toBeEnabled());
    expect(values).toEqual(expect.arrayContaining([{backupFirst:false},{backupFirst:true}]));
    fireEvent.click(confirm);
    await waitFor(()=>expect(deletes).toHaveLength(1));
    expect(deletes[0]).toContain("backupFirst=false");
    const request = fetchMock.mock.calls.find(([,init])=>init?.method==="DELETE");
    expect(new Headers(request?.[1].headers).get("X-Gameplane-Destination-UID")).toBeNull();
  });

  it("installs a CurseForge pack: Install, picker, confirm, then POST with backup", async () => {
    const posts: unknown[] = [];
    route({ posts, versions: [version("3", "3.0.0"), version("2", "2.0.0")] });
    renderTab();

    fireEvent.click(await screen.findByRole("button", { name: "Install…" }));
    expect(await screen.findByText("Choose a version")).toBeInTheDocument();
    await screen.findByText("3.0.0");
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    await waitFor(() => expect(screen.getByRole("button", { name: "Install and restart" })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Install and restart" }));
    await waitFor(() =>
      expect(posts).toEqual([
        {
          provider: "curseforge",
          project: "atm9",
          version: "3",
          title: "All The Mods 9",
          versionName: "3.0.0",
          backupFirst: true,
        },
      ]),
    );
    const request = fetchMock.mock.calls.find(([url,init])=>url.includes("/servers/s1/modpack") && init?.method==="POST");
    expect(new Headers(request?.[1].headers).get("X-Gameplane-Destination-UID")).toBe("daily-uid");
    expect(await screen.findByText("Set modpack All The Mods 9. The server is restarting to install it.")).toBeInTheDocument();
  });

  it("keeps Continue disabled without disclosing the server version when no pack version matches", async () => {
    const posts: unknown[] = [];
    route({ versions: [], posts });
    renderTab();

    fireEvent.click(await screen.findByRole("button", { name: "Install…" }));
    // This role can browse packs but has no settings.version.view grant.
    expect(await screen.findByText("No compatible versions of this pack are available.")).toBeVisible();
    expect(screen.queryByText(/No versions of this pack match/)).toBeNull();
    expect(fetchMock.mock.calls.some(([url]) => url.includes("/servers/s1/settings"))).toBe(false);
    const next = screen.getByRole("button", { name: "Continue" });
    expect(next).toBeDisabled();
    fireEvent.click(next);
    expect(screen.queryByRole("button", { name: "Install and restart" })).toBeNull();
    expect(posts).toEqual([]);
  });

  it("shows a 409 change_in_progress error inside the confirm dialog and keeps it open", async () => {
    route({
      versions: [version("3", "3.0.0")],
      installError: "a modpack change is already in progress; wait for it to finish",
    });
    renderTab();

    fireEvent.click(await screen.findByRole("button", { name: "Install…" }));
    await screen.findByText("3.0.0");
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Install and restart" })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Install and restart" }));

    expect(
      await screen.findByText("a modpack change is already in progress; wait for it to finish"),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Install and restart" })).toBeInTheDocument();
  });

  it("uses the change flow for a newer version of the pack already on the server", async () => {
    route({
      view: baseView({ active: installed, phase: "Applied" }),
      versions: [version("3", "3.0.0"), version("2", "2.0.0"), version("1", "1.0.0")],
    });
    renderTab();

    fireEvent.click(await screen.findByRole("button", { name: "Change version" }));
    expect(await screen.findByRole("heading", { name: "Change version" })).toBeInTheDocument();
    await screen.findByText("3.0.0");
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("button", { name: "Change version and restart" })).toBeInTheDocument();
  });

  it("uses the downgrade flow when an older version is picked", async () => {
    route({
      view: baseView({ active: installed, phase: "Applied" }),
      versions: [version("3", "3.0.0"), version("2", "2.0.0"), version("1", "1.0.0")],
    });
    renderTab();

    fireEvent.click(await screen.findByRole("button", { name: "Change version" }));
    fireEvent.click(await screen.findByText("1.0.0"));
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("button", { name: "Downgrade and restart" })).toBeInTheDocument();
  });

  it("requires a fresh confirmation if a backup destination is replaced under the same name", async()=>{
    const deletes:string[]=[];
    const options = {deletes,view:baseView({active:installed,phase:"Applied"})};
    route(options);
    const {client}=renderTab();
    fireEvent.click(await screen.findByRole("button",{name:"Remove"}));
    await waitFor(()=>expect(screen.getByRole("button",{name:"Remove modpack"})).toBeEnabled());
    expect(screen.getByRole("checkbox")).toBeChecked();
    options.view = {...options.view,backupDestinationUid:"other-uid"};
    await act(()=>client.invalidateQueries({queryKey:resourceKey({
      cluster:"local",namespace:"games",name:"s1",uid:"server-uid",
    },"modpack")}));
    await waitFor(()=>expect(screen.queryByRole("button",{name:"Remove modpack"})).toBeNull());
    expect(deletes).toHaveLength(0);
    fireEvent.click(screen.getByRole("button",{name:"Remove"}));
    await waitFor(()=>expect(screen.getByRole("button",{name:"Remove modpack"})).toBeEnabled());
    fireEvent.click(screen.getByRole("button",{name:"Remove modpack"}));
    await waitFor(()=>expect(deletes).toHaveLength(1));
    const request = fetchMock.mock.calls.find(([,init])=>init?.method==="DELETE");
    expect(deletes[0]).toContain("backupFirst=true");
    expect(new Headers(request?.[1].headers).get("X-Gameplane-Destination-UID")).toBe("other-uid");
  });

  it("offers no backup without a verifiable destination even with an allowed preview",async()=>{
    const deletes:string[]=[];
    route({deletes,view:baseView({active:installed,phase:"Applied",backupDestinationUid:undefined})});
    renderTab();
    fireEvent.click(await screen.findByRole("button",{name:"Remove"}));
    await waitFor(()=>expect(screen.getByRole("button",{name:"Remove modpack"})).toBeEnabled());
    expect(screen.getByRole("checkbox")).not.toBeChecked();
    expect(screen.getByRole("checkbox")).toBeDisabled();
    expect(screen.getByText("A backup is unavailable for this change.")).toBeVisible();
    fireEvent.click(screen.getByRole("button",{name:"Remove modpack"}));
    await waitFor(()=>expect(deletes).toHaveLength(1));
    expect(deletes[0]).toContain("backupFirst=false");
  });

  it("removes the pack with backupFirst=false when no backup destination is set", async () => {
    const deletes: string[] = [];
    route({ deletes, view: baseView({ active: installed, phase: "Applied", backupAvailable: false }) });
    renderTab();

    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Remove modpack" })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Remove modpack" }));

    await waitFor(() => expect(deletes).toHaveLength(1));
    expect(deletes[0]).toContain("/servers/s1/modpack");
    expect(deletes[0]).toContain("backupFirst=false");
  });

  it("hides a CurseForge pack whose key is not shared and says why", async () => {
    route({
      providers: [{ ...curseforge, modpacksBlockedReason: "curseforge_key_not_shared" }],
    });
    renderTab();

    expect(await screen.findByText(/need the shared CurseForge key/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Install…" })).not.toBeInTheDocument();
  });

  it("shows the installed pack and browser without actions for a read-only viewer", async () => {
    route({ asViewer: true, view: baseView({ active: installed, phase: "Applied" }) });
    renderTab();

    await waitFor(() => expect(screen.getAllByText(pack.title)).toHaveLength(2));
    expect(screen.queryByRole("button", { name: /Install|Change version|Remove/ })).not.toBeInTheDocument();
  });

  it.each(["picker", "confirmation"])("closes the %s only when its own provider becomes unavailable", async (step) => {
    const posts: unknown[] = [];
    const spare = { ...curseforge, provider: "modrinth" };
    const options = {
      posts, view: baseView({ active: installed }), versions: [version("3", "3.0.0")],
      providers: [curseforge, spare],
    };
    route(options);
    const template = curseforgeTmpl();
    template.spec.capabilities!.mods!.registry!.providers.push({ provider: "modrinth", modpacks: { mode: "env" } });
    const { client } = renderWithQuery(<ModpacksTab name="s1" tmpl={template} />);
    const queryKey = resourceKey({ cluster: "local", name: "s1", namespace: "games", uid: "server-uid" }, "registry-providers");
    const refresh = () => act(async () => { await client.invalidateQueries({ queryKey }); });
    fireEvent.click(await screen.findByRole("button", { name: "Change version" }));
    await screen.findByText("3.0.0");
    expect(fetchMock.mock.calls.filter(([url]) => url.includes("/registry/providers"))).toHaveLength(1);
    if (step === "confirmation") {
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Change version and restart" })).toBeEnabled());
    }
    const dialog = screen.getByRole("dialog");
    options.providers = [curseforge];
    await refresh();
    expect(dialog).toBeVisible();
    options.providers = [{ ...curseforge, modpacksBlockedReason: "curseforge_key_not_shared" }, spare];
    await refresh();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByRole("button", { name: "Change version" })).toBeNull();
    expect(screen.getByRole("button", { name: "Remove" })).toBeEnabled();
    options.providers = [curseforge, spare];
    await refresh();
    expect(await screen.findByRole("button", { name: "Change version" })).toBeEnabled();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(posts).toEqual([]);
  });

  it.each(["picker", "confirmation"])("drops the %s if browse is withdrawn and never reuses it after restoration", async (step) => {
    const posts: unknown[] = [];
    route({ posts, view: baseView({ active: installed }), versions: [version("3", "3.0.0")] });
    const tab = (actions: string[]) => (
      <ResourceTargetProvider target={{ cluster: "west", namespace: "games", name: "s1", uid: "uid" }}
        access={{ availableActions: actions, canWrite: true, canControl: true, canConsole: true, canDelete: false, isOwner: false, isCollaborator: false }}>
        <ModpacksTab name="s1" tmpl={curseforgeTmpl()} />
      </ResourceTargetProvider>
    );
    const grants = ["content.view", "content.packReplace", "content.packRemove"];
    const full = [...grants, "content.browse"];
    const { client, rerender } = baseRenderWithQuery(tab(full));
    fireEvent.click(await screen.findByRole("button", { name: "Change version" }));
    await screen.findByText("3.0.0");
    if (step === "confirmation") {
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Change version and restart" })).toBeEnabled());
    }
    rerender(<QueryClientProvider client={client}>{tab(grants)}</QueryClientProvider>);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Change version" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove" })).toBeEnabled();
    rerender(<QueryClientProvider client={client}>{tab(full)}</QueryClientProvider>);
    expect(screen.getByRole("button", { name: "Change version" })).toBeEnabled();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(posts).toEqual([]);
  });
});
