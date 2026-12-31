import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { describe, expect, it } from "vitest";
import { fetchMock, jsonRes, renderWithQuery, setControl } from "@/test/mods";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { ModsTab } from "./Mods";
import type {
  GameServer,
  GameTemplate,
  InstalledMod,
  ModUpdatesResponse,
  ModsCapability,
  RegistryProject,
  RegistryVersion,
} from "@/types";

interface Routes {
  role?: "operator" | "viewer";
  mods?: InstalledMod[];
  updates?: ModUpdatesResponse;
  registry?: RegistryProject[];
  versions?: RegistryVersion[];
  providers?: { provider: string; available: boolean; modpacks: boolean }[];
  onInstall?: (body: { url: string; name?: string; replaces?: string; meta?: unknown }) => void;
  onUpload?: (body: unknown) => void;
  onRemove?: (url: string) => void;
}

function route(r: Routes) {
  setControl(r.role !== "viewer");
  const role = r.role ?? "operator";
  // The fixture projects the relevant server actions for this operator or viewer.
  const permissions =
    role === "operator"
      ? { "*": ["servers:read", "servers:write"] }
      : { "*": ["servers:read"] };
  const mods = r.mods ?? [];
  fetchMock.mockImplementation((url: string, opts?: { method?: string; body?: string }) => {
    const method = opts?.method ?? "GET";
    if (url.endsWith("/users/me")) {
      return Promise.resolve(jsonRes({ id: 1, username: "u", displayName: "U", email: "", role, permissions }));
    }
    if (url.endsWith("/users/me/servers")) {
      return Promise.resolve(jsonRes({ items: [] }));
    }
    // Registry browse routes contain "/mods" — match them before the
    // generic /mods list handler below.
    if (url.includes("/mods/registry/providers")) {
      return Promise.resolve(jsonRes(r.providers ?? [{ provider: "modrinth", available: true, modpacks: false }]));
    }
    if (url.includes("/mods/registry/search")) {
      return Promise.resolve(jsonRes(r.registry ?? []));
    }
    if (url.includes("/mods/registry/projects")) {
      return Promise.resolve(jsonRes(r.versions ?? []));
    }
    if (url.includes("/mods/updates")) {
      return Promise.resolve(jsonRes(r.updates ?? { checkedAt: new Date().toISOString(), updates: [] }));
    }
    if (url.includes("/mods/upload")) {
      r.onUpload?.(opts?.body);
      return Promise.resolve(jsonRes({ name: "uploaded.jar", size: 7, meta: { provider: "upload" } }));
    }
    if (url.includes("/mods/install")) {
      const body = JSON.parse(opts?.body ?? "{}") as { url: string; name?: string };
      r.onInstall?.(body);
      return Promise.resolve(jsonRes({ name: body.name ?? "fetched.jar", size: 10 }));
    }
    if (url.includes("/mods") && method === "DELETE") {
      r.onRemove?.(url);
      return Promise.resolve(new Response(null, { status: 204 }));
    }
    if (url.includes("/mods")) {
      return Promise.resolve(jsonRes(mods));
    }
    return Promise.resolve(jsonRes({}));
  });
}

function tmpl(mods: ModsCapability): GameTemplate {
  return {
    metadata: { name: "minecraft-java" },
    spec: {
      displayName: "Minecraft",
      game: "minecraft-java",
      version: "1",
      image: "img",
      capabilities: { mods },
    },
  };
}

const withInstall: ModsCapability = {
  path: "mods",
  extensions: [".jar"],
  install: { allowedHosts: ["cdn.modrinth.com"] },
};
const listOnly: ModsCapability = { path: "mods" };
const withBrowse: ModsCapability = {
  path: "mods",
  extensions: [".jar"],
  install: { allowedHosts: ["cdn.modrinth.com"] },
  registry: { providers: [{ provider: "modrinth" }] },
};

function versionedTmpl(): GameTemplate {
  return {
    metadata: { name: "minecraft-java" },
    spec: {
      displayName: "Minecraft",
      game: "minecraft-java",
      version: "2",
      image: "img",
      versions: [
        { id: "1.21.4-paper", displayName: "1.21.4 · Paper", loader: "paper", default: true },
        { id: "1.21.4-forge", displayName: "1.21.4 · Forge", loader: "forge" },
      ],
      capabilities: {
        mods: {
          loaders: { paper: { path: "plugins" }, forge: { path: "mods" } },
          install: { allowedHosts: ["cdn.modrinth.com"] },
        },
      },
    },
  };
}

function gsVer(version: string): GameServer {
  return { metadata: { name: "s1" }, spec: { templateRef: { name: "minecraft-java" }, version } };
}

describe("ModsTab", () => {
  it("permits a selected registry artifact while withholding adjacent URL, upload, and remove actions", async () => {
    const installs: unknown[] = [];
    route({
      mods:[{name:"installed.jar",size:1}], registry:[{id:"chosen",title:"Chosen mod",provider:"modrinth"}],
      versions:[{id:"v2",files:[{filename:"chosen.jar",downloadUrl:"https://cdn.modrinth.com/chosen.jar",primary:true}]}],
      onInstall:body=>installs.push(body),
    });
    const original=fetchMock.getMockImplementation()!, choices:unknown[]=[];
    fetchMock.mockImplementation((url:string,opts?:{method?:string;body?:string})=>{
      if (!url.includes("/access/preview")) return original(url,opts);
      const body=JSON.parse(opts!.body!) as {expectedUid:string;requests:{action:string;value?:{project:string;version:string}}[]};
      expect(body.expectedUid).toBe("s1-uid");
      return Promise.resolve(jsonRes(body.requests.map(r=>{
        if(r.value) choices.push(r.value);
        const allowed=r.action==="content.browse" || r.action==="content.install" && r.value?.project==="chosen" && r.value.version==="v2";
        return {status:allowed?"permitted":"denied"};
      })));
    });
    baseRenderWithQuery(<ResourceTargetProvider target={{name:"s1",cluster:"west",namespace:"games",uid:"s1-uid"}} access={{
      canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false,
      availableActions:["content.view","content.browse","content.install"],
    }}><ModsTab name="s1" tmpl={tmpl(withBrowse)} /></ResourceTargetProvider>);
    expect(await screen.findByText("installed.jar")).toBeVisible();
    expect(screen.queryByRole("button",{name:"Remove installed.jar"})).toBeNull();
    const open=await screen.findByRole("button",{name:/install mod/i});
    await waitFor(()=>expect(open).toBeEnabled());
    fireEvent.click(open);
    fireEvent.click(await screen.findByText("Chosen mod"));
    expect(screen.queryByRole("button",{name:"From URL"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Upload file"})).toBeNull();
    const install=await screen.findByRole("button",{name:"Install"});
    await waitFor(()=>expect(install).toBeEnabled());
    await waitFor(() => expect(install).toBeEnabled());
    fireEvent.click(install);
    await waitFor(()=>expect(installs).toHaveLength(1));
    expect(choices).toContainEqual({provider:"modrinth",project:"chosen",version:"v2",file:"https://cdn.modrinth.com/chosen.jar"});
  });

  it("queries and installs a retained project's actual provider while switching registries", async () => {
    let finishSearch!: (response: Response) => void;
    const pending = new Promise<Response>((resolve) => { finishSearch = resolve; });
    const installs: unknown[] = [];
    route({
      providers: [{ provider: "modrinth", available: true, modpacks: false }, { provider: "curseforge", available: true, modpacks: false }],
      registry: [{ id: "same-id", title: "Original Mod", provider: "modrinth" }],
      versions: [{ id: "version-1", files: [{ filename: "original.jar", downloadUrl: "https://cdn.modrinth.com/original.jar", primary: true }] }],
      onInstall: (body) => installs.push(body),
    });
    const original = fetchMock.getMockImplementation()!;
    const versionRequests: URL[] = [];
    let switched = false;
    fetchMock.mockImplementation((url: string, options?: { method?: string; body?: string }) => {
      const parsed = new URL(url, "http://localhost");
      if (parsed.pathname.endsWith("/mods/registry/search") && parsed.searchParams.get("provider") === "curseforge") {
        switched = true;
        return pending;
      }
      if (parsed.pathname.endsWith("/versions")) versionRequests.push(parsed);
      return original(url, options);
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);
    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).toBeEnabled());
    fireEvent.click(open);
    await screen.findByText("Original Mod");
    fireEvent.click(screen.getByRole("tab", { name: "CurseForge" }));
    await waitFor(() => expect(switched).toBe(true));
    fireEvent.click(screen.getByText("Original Mod"));
    const install = await screen.findByRole("button", { name: "Install" });
    expect(versionRequests).toHaveLength(1);
    expect(versionRequests[0].searchParams.get("provider")).toBe("modrinth");
    expect(versionRequests[0].pathname).toContain("/projects/same-id/versions");
    fireEvent.click(install);
    await waitFor(() => expect(installs).toEqual([{
      url: "https://cdn.modrinth.com/original.jar", name: "original.jar",
      meta: { provider: "modrinth", projectId: "same-id", projectName: "Original Mod", versionId: "version-1" },
    }]));
    await act(async () => finishSearch(jsonRes([{ id: "same-id", title: "New Mod", provider: "curseforge" }])));
  });

  it("lists installed mods", async () => {
    route({ mods: [{ name: "sodium.jar", size: 1024 }, { name: "lithium.jar", size: 2048 }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(await screen.findByText("sodium.jar")).toBeInTheDocument();
    expect(await screen.findByText("lithium.jar")).toBeInTheDocument();
    expect(await screen.findByText("2 installed")).toBeInTheDocument();
  });

  it("shows an empty state with no mods", async () => {
    route({ mods: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(await screen.findByText("No mods installed.")).toBeInTheDocument();
  });

  it("shows the active version+loader+path header for the per-loader model", async () => {
    route({ mods: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={versionedTmpl()} gs={gsVer("1.21.4-forge")} />);
    expect(await screen.findByTestId("mods-active")).toHaveTextContent("1.21.4 · Forge · mods");
  });

  it("offers upload-only install when the module declares no install policy", async () => {
    route({ mods: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(listOnly)} />);
    await screen.findByText("No mods installed.");
    // Uploads carry no SSRF risk, so the install page stays reachable —
    // but only the Upload mode is offered (no URL/browse).
    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    expect(await screen.findByText(/Drop a mod file here/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "From URL" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Browse registry" })).not.toBeInTheDocument();
  });

  it("installs a mod by URL", async () => {
    const installs: Array<{ url: string; name?: string }> = [];
    route({ mods: [], onInstall: (b) => installs.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const openBtn = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(openBtn).not.toBeDisabled());
    fireEvent.click(openBtn);

    const urlInput = await screen.findByLabelText(/download url/i);
    // Install stays disabled until the URL looks valid.
    const submit = screen.getByRole("button", { name: "Install" });
    expect(submit).toBeDisabled();
    fireEvent.change(urlInput, { target: { value: "https://cdn.modrinth.com/x/sodium.jar" } });
    expect(submit).not.toBeDisabled();
    fireEvent.click(submit);

    await waitFor(() =>
      expect(installs).toEqual([{ url: "https://cdn.modrinth.com/x/sodium.jar" }]),
    );
  });

  it("searches a registry and installs the selected file", async () => {
    const installs: Array<{ url: string; name?: string }> = [];
    route({
      mods: [],
      onInstall: (b) => installs.push(b),
      registry: [
        {
          id: "sodium",
          title: "Sodium",
          author: "jellysquid",
          downloads: 30_800_000,
          iconUrl: "https://cdn.modrinth.com/sodium/icon.png",
          provider: "modrinth",
        },
      ],
      versions: [
        {
          id: "v1",
          versionNumber: "0.6.0",
          files: [
            {
              filename: "sodium-fabric-0.6.0.jar",
              downloadUrl: "https://cdn.modrinth.com/sodium/0.6.0/sodium-fabric-0.6.0.jar",
              primary: true,
            },
          ],
        },
      ],
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    // A browse-capable template defaults to Search mode.
    expect(screen.getByRole("button", { name: "Browse registry" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    fireEvent.change(await screen.findByPlaceholderText("Search mods…"), {
      target: { value: "sodium" },
    });

    // Result appears after the debounce + fetch; expand it to load versions.
    fireEvent.click(await screen.findByText("Sodium"));
    const cardInstall = await screen.findByRole("button", { name: "Install" });
    await waitFor(() => expect(cardInstall).toBeEnabled());
    fireEvent.click(cardInstall);

    // Registry installs record provenance in the agent's manifest.
    await waitFor(() =>
      expect(installs).toEqual([
        {
          url: "https://cdn.modrinth.com/sodium/0.6.0/sodium-fabric-0.6.0.jar",
          name: "sodium-fabric-0.6.0.jar",
          meta: {
            provider: "modrinth",
            projectId: "sodium",
            projectName: "Sodium",
            versionId: "v1",
            versionNumber: "0.6.0",
          },
        },
      ]),
    );
  });

  it("can switch from Search to From URL in a browse-capable template", async () => {
    const installs: Array<{ url: string; name?: string }> = [];
    route({ mods: [], onInstall: (b) => installs.push(b), registry: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    fireEvent.click(await screen.findByRole("button", { name: "From URL" }));

    fireEvent.change(await screen.findByLabelText(/download url/i), {
      target: { value: "https://cdn.modrinth.com/x.jar" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Install" }));
    await waitFor(() => expect(installs).toEqual([{ url: "https://cdn.modrinth.com/x.jar" }]));
  });

  it("removes a mod after confirmation", async () => {
    const removed: string[] = [];
    route({ mods: [{ name: "old.jar", size: 1 }], onRemove: (u) => removed.push(u) });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const rowRemove = await screen.findByRole("button", { name: "Remove old.jar" });
    fireEvent.click(rowRemove);
    // Confirm dialog's own Remove button (exact name) commits the delete.
    const confirm = await screen.findByRole("button", { name: "Remove" });
    fireEvent.click(confirm);

    await waitFor(() => expect(removed).toHaveLength(1));
    expect(removed[0]).toContain("name=old.jar");
  });

  const operator = {
    id: 1, username: "u", displayName: "U", email: "", role: "operator",
    permissions: { "*": ["servers:read", "servers:write"] },
  };

  async function openInstall() {
    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    fireEvent.change(await screen.findByLabelText(/download url/i), {
      target: { value: "https://cdn.modrinth.com/x.jar" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Install" }));
  }

  it("surfaces the agent's install error message", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
      if (url.includes("/mods/install"))
        return Promise.resolve(jsonRes({ error: "download host is not allowed by this module" }, 403));
      if (url.includes("/mods")) return Promise.resolve(jsonRes([]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    await openInstall();
    expect(
      await screen.findByText("download host is not allowed by this module"),
    ).toBeInTheDocument();
  });

  it("falls back to a role message on a bare 403", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
      if (url.includes("/mods/install")) return Promise.resolve(new Response("forbidden", { status: 403 }));
      if (url.includes("/mods")) return Promise.resolve(jsonRes([]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    await openInstall();
    expect(await screen.findByText("Your role does not allow managing mods.")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Your role does not allow managing mods.");
    fireEvent.click(screen.getByRole("button", { name: "dismiss" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows an error when the mod list fails to load", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
      if (url.includes("/mods")) return Promise.resolve(new Response("boom", { status: 502 }));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(await screen.findByText("Couldn’t load mods")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "retry" })).toBeInTheDocument();
  });

  it("surfaces a remove failure and closes the confirm dialog", async () => {
    fetchMock.mockImplementation((url: string, opts?: { method?: string }) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
      if (url.includes("/mods") && (opts?.method ?? "GET") === "DELETE")
        return Promise.resolve(jsonRes({ error: "could not remove mod" }, 500));
      if (url.includes("/mods")) return Promise.resolve(jsonRes([{ name: "old.jar", size: 1 }]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    fireEvent.click(await screen.findByRole("button", { name: "Remove old.jar" }));
    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    expect(await screen.findByText("could not remove mod")).toBeInTheDocument();
    // The confirm dialog closes on failure.
    await waitFor(() => expect(screen.queryByText("Remove mod")).not.toBeInTheDocument());
    expect(screen.getByRole("alert")).toHaveTextContent("could not remove mod");
  });

  it("hides management for viewers", async () => {
    route({ role: "viewer", mods: [{ name: "x.jar", size: 1 }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    await screen.findByText("x.jar");
    expect(screen.queryByRole("button", { name: /install mod/i })).toBeNull();
    // No per-row remove button is rendered for a viewer.
    expect(screen.queryByRole("button", { name: /^Remove / })).not.toBeInTheDocument();
  });

  const managedSodium: InstalledMod = {
    name: "sodium-0.6.9.jar",
    size: 1024,
    meta: { provider: "modrinth", projectId: "sodium", versionId: "v-old", versionNumber: "0.6.9" },
  };
  const sodiumUpdate = {
    name: "sodium-0.6.9.jar",
    provider: "modrinth",
    projectId: "sodium",
    projectName: "Sodium",
    installedVersionId: "v-old",
    installedVersionNumber: "0.6.9",
    latestVersionId: "v-new",
    latestVersionNumber: "0.6.13",
    file: {
      filename: "sodium-0.6.13.jar",
      downloadUrl: "https://cdn.modrinth.com/sodium/0.6.13/sodium-0.6.13.jar",
      primary: true,
    },
  };

  it("badges managed mods with their provider and marks unmanaged files", async () => {
    route({ mods: [managedSodium, { name: "handmade.jar", size: 5, meta: null }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(await screen.findByText("modrinth · 0.6.9")).toBeInTheDocument();
    expect(await screen.findByText("unmanaged")).toBeInTheDocument();
  });

  it("checks for updates and applies one in place", async () => {
    const installs: unknown[] = [];
    route({
      mods: [managedSodium],
      updates: { checkedAt: new Date().toISOString(), updates: [sodiumUpdate] },
      onInstall: (b) => installs.push(b),
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);

    // The row gains an update pill + Update button.
    expect(await screen.findByText("0.6.13 available")).toBeInTheDocument();
    expect(await screen.findByText(/1 update available/)).toBeInTheDocument();

    fireEvent.click(await screen.findByRole("button", { name: "Update" }));
    await waitFor(() =>
      expect(installs).toEqual([
        {
          url: "https://cdn.modrinth.com/sodium/0.6.13/sodium-0.6.13.jar",
          name: "sodium-0.6.13.jar",
          replaces: "sodium-0.6.9.jar",
          meta: {
            provider: "modrinth",
            projectId: "sodium",
            projectName: "Sodium",
            versionId: "v-new",
            versionNumber: "0.6.13",
          },
        },
      ]),
    );
  });

  it("updates every outdated mod via Update all", async () => {
    const installs: Array<{ replaces?: string }> = [];
    const secondUpdate = {
      ...sodiumUpdate,
      name: "lithium-0.12.jar",
      projectId: "lithium",
      projectName: "Lithium",
      file: { filename: "lithium-0.13.jar", downloadUrl: "https://cdn.modrinth.com/lithium.jar" },
    };
    route({
      mods: [managedSodium, { ...managedSodium, name: "lithium-0.12.jar", meta: { ...managedSodium.meta!, projectId: "lithium" } }],
      updates: { checkedAt: new Date().toISOString(), updates: [sodiumUpdate, secondUpdate] },
      onInstall: (b) => installs.push(b as { replaces?: string }),
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    // The check button stays disabled until the mod list has loaded —
    // clicking early is a silent no-op and the test would hang.
    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);
    const all = await screen.findByRole("button", { name: /update all \(2\)/i });
    fireEvent.click(all);

    await waitFor(() => expect(installs).toHaveLength(2));
    expect(installs.map((i) => i.replaces)).toEqual(["sodium-0.6.9.jar", "lithium-0.12.jar"]);
  });

  it("keeps Update all running when a refreshed mod list drops a finished update", async () => {
    const installs: string[] = [];
    let sodiumUpdated = false;
    let finishFirst!: (res: Response) => void;
    const firstInstall = new Promise<Response>((done) => { finishFirst = done; });
    const operatorRole = {
      id: 1, username: "u", displayName: "U", email: "", role: "operator",
      permissions: { "*": ["servers:read", "servers:write"] },
    };
    const lithiumUpdate = {
      ...sodiumUpdate,
      name: "lithium-0.12.jar",
      projectId: "lithium",
      projectName: "Lithium",
      file: { filename: "lithium-0.13.jar", downloadUrl: "https://cdn.modrinth.com/lithium.jar" },
    };
    const lithiumMod: InstalledMod = { name: "lithium-0.12.jar", size: 1024, meta: { ...managedSodium.meta!, projectId: "lithium" } };
    const sodiumMod: InstalledMod = { ...managedSodium, meta: { ...managedSodium.meta!, versionId: "v-new", versionNumber: "0.6.13" } };
    fetchMock.mockImplementation((url: string, opts?: { method?: string; body?: string }) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operatorRole));
      if (url.includes("/mods/updates"))
        return Promise.resolve(jsonRes({ checkedAt: new Date().toISOString(), updates: [sodiumUpdate, lithiumUpdate] }));
      if (url.includes("/mods/install")) {
        const body = JSON.parse(opts?.body ?? "{}") as { replaces?: string };
        installs.push(body.replaces ?? "");
        if (body.replaces === "sodium-0.6.9.jar") return firstInstall;
        return Promise.resolve(jsonRes({ name: "lithium-0.13.jar", size: 10 }));
      }
      if (url.includes("/mods")) return Promise.resolve(jsonRes(sodiumUpdated ? [sodiumMod, lithiumMod] : [managedSodium, lithiumMod]));
      return Promise.resolve(jsonRes({}));
    });
    const { client } = renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);
    fireEvent.click(await screen.findByRole("button", { name: /update all \(2\)/i }));
    await waitFor(() => expect(installs).toEqual(["sodium-0.6.9.jar"]));

    // The refreshed list reports the first mod as updated while its install is still running.
    sodiumUpdated = true;
    await act(async () => { await client.refetchQueries({ predicate: (query) => query.queryKey.includes("mods") }); });
    // Finish only after the tab has rendered the new list, so the run is checked against it.
    expect(await screen.findByText(/1 update available/)).toBeInTheDocument();
    await act(async () => { finishFirst(jsonRes({ name: "sodium-0.6.13.jar", size: 10 })); });
    await waitFor(() => expect(installs).toEqual(["sodium-0.6.9.jar", "lithium-0.12.jar"]));
  });

  it("uploads a local file from the Upload mode", async () => {
    const uploads: unknown[] = [];
    route({ mods: [], onUpload: (b) => uploads.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    fireEvent.click(await screen.findByRole("button", { name: "Upload file" }));

    const file = new File(["JAR"], "custom.jar", { type: "application/java-archive" });
    const input = document.getElementById("mod-file") as HTMLInputElement;
    fireEvent.change(input, { target: { files: [file] } });

    const submit = screen.getByRole("button", { name: "Upload" });
    await waitFor(() => expect(submit).not.toBeDisabled());
    fireEvent.click(submit);

    await waitFor(() => expect(uploads).toHaveLength(1));
    expect(uploads[0]).toBeInstanceOf(FormData);
    expect((uploads[0] as FormData).get("file")).toBeInstanceOf(File);
    expect(await screen.findByText(/Uploaded uploaded.jar/)).toBeInTheDocument();
  });

  it("hands requiresAuth registry files off to the URL form", async () => {
    route({
      mods: [],
      registry: [
        { id: "flib", title: "Factorio Library", provider: "factorio" },
      ],
      versions: [
        {
          id: "0.16.2",
          versionNumber: "0.16.2",
          files: [
            {
              filename: "flib_0.16.2.zip",
              downloadUrl: "https://mods.factorio.com/download/flib/xyz",
              primary: true,
              requiresAuth: true,
            },
          ],
        },
      ],
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    fireEvent.change(await screen.findByPlaceholderText("Search mods…"), {
      target: { value: "flib" },
    });
    fireEvent.click(await screen.findByText("Factorio Library"));

    // No one-click Install for credential-gated downloads — a hand-off
    // button switches to the URL form with the portal URL prefilled.
    const handoff = await screen.findByRole("button", { name: "Use URL form" });
    expect(screen.queryByRole("button", { name: "Install" })).not.toBeInTheDocument();
    fireEvent.click(handoff);

    const urlInput = await screen.findByLabelText<HTMLInputElement>(/download url/i);
    expect(urlInput.value).toBe("https://mods.factorio.com/download/flib/xyz");
    expect(screen.getByRole("button", { name: "From URL" })).toHaveAttribute("aria-pressed", "true");
  });

  it("dismisses the banner when the dismiss button is clicked", async () => {
    const installs: unknown[] = [];
    route({ mods: [], onInstall: (b) => installs.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    fireEvent.change(await screen.findByLabelText(/download url/i), {
      target: { value: "https://cdn.modrinth.com/x.jar" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Install" }));

    // Wait for success banner. The install page's own "‹ Installed mods"
    // back-nav label also matches a bare /Installed/, so match the
    // filename-bearing banner text specifically (route()'s install mock
    // defaults to naming the installed file "fetched.jar").
    expect(await screen.findByText(/Installed fetched\.jar/)).toBeInTheDocument();
    expect(screen.getByText(/Installed fetched\.jar/)).toHaveAttribute("role", "status");
    fireEvent.click(screen.getByRole("button", { name: "dismiss" }));
    await waitFor(() =>
      expect(screen.queryByText(/Installed fetched\.jar/)).not.toBeInTheDocument(),
    );
  });

  it("shows loading state in header while fetching mods", async () => {
    let resolveMs: () => void;
    const modsPromise = new Promise<void>((resolve) => {
      resolveMs = resolve;
    });
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me"))
        return Promise.resolve(jsonRes(operator));
      if (url.includes("/mods"))
        return modsPromise.then(() => jsonRes([]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(screen.getByText("Loading…")).toBeInTheDocument();
    resolveMs!();
    expect(await screen.findByText("0 installed")).toBeInTheDocument();
  });

  it("installs a mod with optional filename", async () => {
    const installs: Array<{ url: string; name?: string }> = [];
    route({ mods: [], onInstall: (b) => installs.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    fireEvent.change(await screen.findByLabelText(/download url/i), {
      target: { value: "https://cdn.modrinth.com/x.jar" },
    });
    fireEvent.change(screen.getByLabelText(/filename/i), {
      target: { value: "custom-name.jar" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Install" }));

    await waitFor(() =>
      expect(installs).toEqual([{ url: "https://cdn.modrinth.com/x.jar", name: "custom-name.jar" }]),
    );
  });

  it("shows mod size and modification time", async () => {
    const now = new Date();
    route({
      mods: [
        { name: "mod1.jar", size: 1048576, modTime: now.toISOString() },
        { name: "mod2.jar", size: 512 },
      ],
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    // formatBytes labels with decimal-SI units (KB/MB/GB) even though it
    // computes on base-1024 — see lib/utils.test.ts, which locks in
    // formatBytes(5 * 1024 * 1024) === "5.0 MB" as the intended output.
    // mod1's row renders "{bytes}{ · relative-time}" as sibling text nodes
    // in the same element, so its own text is "1.0 MB · <time ago>", not
    // "1.0 MB" alone — match as a substring instead of exact text.
    expect(await screen.findByText(/1\.0 MB/)).toBeInTheDocument();
    expect(await screen.findByText("512 B")).toBeInTheDocument();
  });

  it("cancel button on URL form goes back without installing", async () => {
    const installs: unknown[] = [];
    route({ mods: [], onInstall: (b) => installs.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    fireEvent.change(await screen.findByLabelText(/download url/i), {
      target: { value: "https://cdn.modrinth.com/x.jar" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    // Should go back to the list view
    expect(await screen.findByText("Install mod")).toBeInTheDocument();
    expect(installs).toHaveLength(0);
  });

  it("shows allowed hosts hint when present", async () => {
    route({ mods: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    expect(await screen.findByText(/Allowed hosts:/)).toBeInTheDocument();
    expect(screen.getByText("cdn.modrinth.com")).toBeInTheDocument();
  });

  it("handles upload error", async () => {
    const operatorRole = {
      id: 1, username: "u", displayName: "U", email: "", role: "operator",
      permissions: { "*": ["servers:read", "servers:write"] },
    };
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operatorRole));
      if (url.includes("/mods/upload"))
        return Promise.resolve(jsonRes({ error: "file too large" }, 400));
      if (url.includes("/mods")) return Promise.resolve(jsonRes([]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    fireEvent.click(await screen.findByRole("button", { name: "Upload file" }));

    const file = new File(["JAR"], "big.jar", { type: "application/java-archive" });
    const input = document.getElementById("mod-file") as HTMLInputElement;
    fireEvent.change(input, { target: { files: [file] } });

    const submit = screen.getByRole("button", { name: "Upload" });
    await waitFor(() => expect(submit).not.toBeDisabled());
    fireEvent.click(submit);

    expect(await screen.findByText("file too large")).toBeInTheDocument();
  });

  it("disables update checks when all mods are unmanaged", async () => {
    route({ mods: [{ name: "handmade.jar", size: 5, meta: null }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const checkBtn = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(checkBtn).toBeDisabled());
  });

  it("shows version in the header when updates have been checked", async () => {
    route({
      mods: [managedSodium],
      updates: { checkedAt: new Date(2024, 0, 15).toISOString(), updates: [] },
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    // The update check is on-demand (useQuery enabled: false) — mocking
    // the /mods/updates route isn't enough, the button must be clicked
    // for updates.data to populate and the "checked …" text to appear.
    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);

    await waitFor(() => expect(screen.getByTestId("mods-active")).toHaveTextContent("checked"));
  });

  it("update all button error surfaces message but still allows retry", async () => {
    // installMod POSTs to a fixed /mods/install path with `replaces` in the
    // JSON body, not the URL — url.includes("replaces") can never match, so
    // this fell through to the /mods branch (200 OK) and the mutation never
    // errored. Inspect the body instead, mirroring how route()'s onInstall
    // does it elsewhere in this file.
    fetchMock.mockImplementation((url: string, opts?: { method?: string; body?: string }) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
      if (url.includes("/mods/updates"))
        return Promise.resolve(
          jsonRes({ checkedAt: new Date().toISOString(), updates: [sodiumUpdate] }),
        );
      if (url.includes("/mods/install")) {
        const body = JSON.parse(opts?.body ?? "{}") as { replaces?: string };
        if (body.replaces) return Promise.resolve(jsonRes({ error: "download failed" }, 502));
        return Promise.resolve(jsonRes({ name: "sodium-0.6.13.jar", size: 10 }));
      }
      if (url.includes("/mods")) return Promise.resolve(jsonRes([managedSodium]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);

    const all = await screen.findByRole("button", { name: /update all/i });
    fireEvent.click(all);

    expect(await screen.findByText("download failed")).toBeInTheDocument();
  });

  it("cancels upload without selecting a file", async () => {
    route({ mods: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);
    fireEvent.click(await screen.findByRole("button", { name: "Upload file" }));

    const submit = screen.getByRole("button", { name: "Upload" });
    expect(submit).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(await screen.findByText("Install mod")).toBeInTheDocument();
  });

  it("dropdown selects different file version in ModCard", async () => {
    const installs: unknown[] = [];
    route({
      mods: [],
      onInstall: (b) => installs.push(b),
      registry: [{ id: "sodium", title: "Sodium", provider: "modrinth" }],
      versions: [
        {
          id: "v1",
          versionNumber: "0.6.0",
          files: [{ filename: "sodium-0.6.0.jar", downloadUrl: "https://cdn.modrinth.com/sodium/0.6.0/sodium-0.6.0.jar", primary: true }],
        },
        {
          id: "v2",
          versionNumber: "0.5.9",
          files: [{ filename: "sodium-0.5.9.jar", downloadUrl: "https://cdn.modrinth.com/sodium/0.5.9/sodium-0.5.9.jar", primary: true }],
        },
      ],
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    fireEvent.change(await screen.findByPlaceholderText("Search mods…"), {
      target: { value: "sodium" },
    });
    fireEvent.click(await screen.findByText("Sodium"));

    const select = await screen.findByRole("combobox", { name: "Version" }) as HTMLSelectElement;
    fireEvent.change(select, { target: { value: "v2" } });
    await waitFor(() => expect(screen.getByRole("button", { name: "Install" })).toBeEnabled());

    fireEvent.click(screen.getByRole("button", { name: "Install" }));

    await waitFor(() =>
      expect(installs).toEqual([
        expect.objectContaining({
          url: "https://cdn.modrinth.com/sodium/0.5.9/sodium-0.5.9.jar",
          name: "sodium-0.5.9.jar",
          meta: expect.objectContaining({ versionNumber: "0.5.9" }),
        }),
      ]),
    );
  });

  it("shows error when ModCard version fetch fails", async () => {
    const operatorRole = {
      id: 1, username: "u", displayName: "U", email: "", role: "operator",
      permissions: { "*": ["servers:read", "servers:write"] },
    };
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operatorRole));
      if (url.includes("/mods/registry/providers"))
        return Promise.resolve(jsonRes([{ provider: "modrinth", available: true, modpacks: false }]));
      if (url.includes("/mods/registry/search"))
        return Promise.resolve(jsonRes([{ id: "sodium", title: "Sodium", provider: "modrinth" }]));
      if (url.includes("/mods/registry/projects"))
        return Promise.resolve(jsonRes({ error: "registry error" }, 502));
      if (url.includes("/mods")) return Promise.resolve(jsonRes([]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    fireEvent.change(await screen.findByPlaceholderText("Search mods…"), {
      target: { value: "sodium" },
    });
    fireEvent.click(await screen.findByText("Sodium"));

    expect(await screen.findByText("registry error")).toBeInTheDocument();
  });

  it("ModCard shows no compatible files message", async () => {
    route({
      mods: [],
      registry: [{ id: "sodium", title: "Sodium", provider: "modrinth" }],
      versions: [],
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} />);

    const open = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(open).not.toBeDisabled());
    fireEvent.click(open);

    fireEvent.change(await screen.findByPlaceholderText("Search mods…"), {
      target: { value: "sodium" },
    });
    fireEvent.click(await screen.findByText("Sodium"));

    expect(await screen.findByText("No compatible files.")).toBeInTheDocument();
  });


  it("still renders the file-based list for a template with no idList (no regression)", async () => {
    route({ mods: [{ name: "sodium.jar", size: 1024 }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(await screen.findByText("sodium.jar")).toBeInTheDocument();
    expect(screen.queryByText(/selected$/)).not.toBeInTheDocument();
  });

  it("respects selected access that excludes this server namespace", async () => {
    // The selected server's access response resolves a write grant in test-ns
    // to no control permission for this server in gameplane-games.
    setControl(false);
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("/mods")) {
        return Promise.resolve(jsonRes([]));
      }
      return Promise.resolve(jsonRes({}));
    });
    // Render in gameplane-games namespace (no permission there).
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />, { target: { cluster: "remote", namespace: "gameplane-games", name: "s1" } });

    expect(await screen.findByText("0 installed")).toBeInTheDocument();

    expect(screen.queryByRole("button", { name: /install mod/i })).toBeNull();
  });

  it("allows mods operations when selected access includes this server namespace", async () => {
    // The selected server's access response includes servers:write for its
    // gameplane-games namespace. The component consumes that resolved access.
    setControl(true);
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("/mods/registry/providers")) {
        return Promise.resolve(jsonRes([{ provider: "modrinth", available: true, modpacks: false }]));
      }
      if (url.includes("/mods")) {
        return Promise.resolve(jsonRes([]));
      }
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withBrowse)} ns="gameplane-games" />, { target: { cluster: "remote", namespace: "gameplane-games", name: "s1" } });

    expect(await screen.findByText("0 installed")).toBeInTheDocument();

    // The selected permission result enables installing into this namespace.
    const installBtn = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(installBtn).not.toBeDisabled());
    fireEvent.click(installBtn);

    // withBrowse declares a registry, so the install page defaults to
    // browse mode and shows its "Browse registry" toggle.
    const browseBtn = await screen.findByRole("button", { name: /browse registry/i });
    expect(browseBtn).toBeInTheDocument();
  });
});
