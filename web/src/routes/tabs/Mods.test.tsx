import { ResourceTargetProvider, resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { ModsTab } from "./Mods";
import type {
  GameServer,
  GameTemplate,
  InstalledMod,
  ModID,
  ModUpdatesResponse,
  ModsCapability,
  RegistryProject,
  RegistryVersion,
} from "@/types";

const fetchMock = vi.fn();

beforeEach(() => {
  scopedControl = true;
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

function jsonRes(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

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
  scopedControl = r.role !== "viewer";
  const role = r.role ?? "operator";
  // Mods management is gated on servers:write; mirror that in the mocked
  // permission set so the role still drives what the UI offers.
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
    const open=screen.getByRole("button",{name:/install mod/i});
    await waitFor(()=>expect(open).toBeEnabled());
    fireEvent.click(open);
    fireEvent.click(await screen.findByText("Chosen mod"));
    expect(screen.queryByRole("button",{name:"From URL"})).toBeNull();
    expect(screen.queryByRole("button",{name:"Upload file"})).toBeNull();
    const install=await screen.findByRole("button",{name:"Install"});
    await waitFor(()=>expect(install).toBeEnabled());
    fireEvent.click(install);
    await waitFor(()=>expect(installs).toHaveLength(1));
    expect(choices).toContainEqual({provider:"modrinth",project:"chosen",version:"v2"});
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
    const open = screen.getByRole("button", { name: /install mod/i });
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
  });

  it("disables management for viewers", async () => {
    route({ role: "viewer", mods: [{ name: "x.jar", size: 1 }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    const install = await screen.findByRole("button", { name: /install mod/i });
    await waitFor(() => expect(install).toBeDisabled());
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
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);

    // The row gains an update pill + Update button.
    expect(await screen.findByText("0.6.13 available")).toBeInTheDocument();
    expect(await screen.findByText(/1 update available/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Update" }));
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
      mods: [managedSodium, { ...managedSodium, name: "lithium-0.12.jar" }],
      updates: { checkedAt: new Date().toISOString(), updates: [sodiumUpdate, secondUpdate] },
      onInstall: (b) => installs.push(b as { replaces?: string }),
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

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
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    const checkBtn = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(checkBtn).toBeDisabled());
  });

  it("shows version in the header when updates have been checked", async () => {
    route({
      mods: [managedSodium],
      updates: { checkedAt: new Date(2024, 0, 15).toISOString(), updates: [] },
    });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

    // The update check is on-demand (useQuery enabled: false) — mocking
    // the /mods/updates route isn't enough, the button must be clicked
    // for updates.data to populate and the "checked …" text to appear.
    const check = await screen.findByRole("button", { name: /check updates/i });
    await waitFor(() => expect(check).not.toBeDisabled());
    fireEvent.click(check);

    expect(await screen.findByTestId("mods-active")).toHaveTextContent("checked");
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
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);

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
});

// ---------------------------------------------------------------------
// Id-managed mods (spec.capabilities.mods.idList): games whose server
// downloads its own mods given a list of ids (ARK's CurseForge ids,
// Project Zomboid's MOD_IDS, Steam Workshop lists). The template's idList
// declaration is the signal to render this editor instead of the
// file-based list/install/upload flow exercised above.
describe("ModsTab — id-managed mods (capabilities.mods.idList)", () => {
  function idTmpl(opts: { registry?: boolean } = {}): GameTemplate {
    return {
      metadata: { name: "ark-survival-ascended" },
      spec: {
        displayName: "ARK: Survival Ascended",
        game: "ark-survival-ascended",
        version: "1",
        image: "img",
        capabilities: {
          mods: {
            idList: { env: "ASA_START_PARAMS", separator: ",", format: " -mods={{ids}}", mode: "append" },
            ...(opts.registry ? { registry: { providers: [{ provider: "curseforge" as const }] } } : {}),
          },
        },
      },
    };
  }

  function routeIds(opts: {
    ids?: ModID[];
    onPut?: (body: ModID[]) => void;
    providers?: { provider: string; available: boolean; modpacks: boolean }[];
    search?: RegistryProject[];
  } = {}) {
    const ids = opts.ids ?? [];
    fetchMock.mockImplementation((url: string, o?: { method?: string; body?: string }) => {
      const method = o?.method ?? "GET";
      if (url.endsWith("/users/me")) {
        return Promise.resolve(
          jsonRes({
            id: 1,
            username: "u",
            displayName: "U",
            email: "",
            role: "operator",
            permissions: { "*": ["servers:read", "servers:write"] },
          }),
        );
      }
      if (url.endsWith("/users/me/servers")) {
        return Promise.resolve(jsonRes({ items: [] }));
      }
      if (url.includes("/mods/registry/providers")) {
        return Promise.resolve(
          jsonRes(opts.providers ?? [{ provider: "curseforge", available: true, modpacks: false }]),
        );
      }
      if (url.includes("/mods/registry/search")) {
        return Promise.resolve(jsonRes(opts.search ?? []));
      }
      if (url.includes("/mods/ids") && method === "PUT") {
        const body = JSON.parse(o?.body ?? "[]") as ModID[];
        opts.onPut?.(body);
        return Promise.resolve(jsonRes(body));
      }
      if (url.includes("/mods/ids")) {
        return Promise.resolve(jsonRes(ids));
      }
      return Promise.resolve(jsonRes({}));
    });
  }

  it("renders the id editor, not the file list, for an id-managed template", async () => {
    routeIds({ ids: [{ id: "889745", name: "Structures Plus (S+)" }] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    expect(await screen.findByText("Structures Plus (S+)")).toBeInTheDocument();
    // The file-based UI never mounts: no "Install mod" button, no
    // installed-file empty state, no per-mod file size/mtime line.
    expect(screen.queryByRole("button", { name: /install mod/i })).not.toBeInTheDocument();
    expect(screen.queryByText("No mods installed.")).not.toBeInTheDocument();
  });

  it("adds a mod by id and saves exactly one PUT with the full list", async () => {
    const puts: ModID[][] = [];
    routeIds({ ids: [{ id: "889745", name: "Structures Plus (S+)" }], onPut: (b) => puts.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("Structures Plus (S+)");
    fireEvent.change(screen.getByPlaceholderText(/paste a.*mod id/i), { target: { value: "895711" } });
    const addBtn = screen.getByRole("button", { name: "Add" });
    expect(addBtn).not.toBeDisabled();
    fireEvent.click(addBtn);

    // The new row shows the "Added" pending chip immediately, before Save.
    expect(await screen.findByText("895711")).toBeInTheDocument();
    expect(screen.getByText("Added")).toBeInTheDocument();

    const saveBtn = screen.getByRole("button", { name: "Save changes" });
    expect(saveBtn).not.toBeDisabled();
    fireEvent.click(saveBtn);

    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual([{ id: "889745", name: "Structures Plus (S+)" }, { id: "895711" }]);
  });

  it("locks ID-list editing and registry browsing until a pending save finishes", async () => {
    let finishPut!: (response: Response) => void;
    const pending = new Promise<Response>((resolve) => { finishPut = resolve; });
    routeIds({ ids: [{ id: "889745", name: "Existing mod" }] });
    const original = fetchMock.getMockImplementation()!;
    let submitted: ModID[] | undefined;
    fetchMock.mockImplementation((url: string, options?: { method?: string; body?: string }) => {
      if (url.includes("/mods/ids") && options?.method === "PUT") {
        submitted = JSON.parse(options.body ?? "[]") as ModID[];
        return pending;
      }
      if (url.includes("/mods/ids") && submitted) return Promise.resolve(jsonRes(submitted));
      return original(url, options);
    });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl({ registry: true })} />);
    await screen.findByText("Existing mod");
    fireEvent.change(screen.getByPlaceholderText(/paste a.*mod id/i), { target: { value: "895711" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(submitted).toBeDefined());
    expect(screen.getByPlaceholderText(/paste a.*mod id/i)).toBeDisabled();
    expect(screen.getByRole("button", { name: /browse curseforge/i })).toBeDisabled();
    for (const button of screen.getAllByRole("button", { name: "Remove" })) expect(button).toBeDisabled();
    await act(async () => finishPut(jsonRes(submitted)));
    await waitFor(() => expect(screen.getByPlaceholderText(/paste a.*mod id/i)).toBeEnabled());
    expect(screen.getByText("895711")).toBeInTheDocument();
  });

  it("marks a removal as pending and only applies it on save", async () => {
    const puts: ModID[][] = [];
    routeIds({ ids: [{ id: "889745", name: "Structures Plus (S+)" }], onPut: (b) => puts.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("Structures Plus (S+)");
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));

    // Still listed (dimmed, with Undo) — not actually dropped until Save.
    expect(await screen.findByText("Marked for removal")).toBeInTheDocument();
    expect(screen.getByText("Structures Plus (S+)")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Undo" })).toBeInTheDocument();
    expect(puts).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(puts).toEqual([[]]));
  });

  it("discard reverts pending edits without saving", async () => {
    const puts: ModID[][] = [];
    routeIds({ ids: [{ id: "889745", name: "Structures Plus (S+)" }], onPut: (b) => puts.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("Structures Plus (S+)");
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    expect(await screen.findByText("Marked for removal")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() => expect(screen.queryByText("Marked for removal")).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(puts).toHaveLength(0);
  });

  it("disables Save changes and Discard when there are no pending edits", async () => {
    routeIds({ ids: [{ id: "889745", name: "Structures Plus (S+)" }] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("Structures Plus (S+)");
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Discard" })).toBeDisabled();
  });

  it("adds a mod from registry browse instead of installing a file", async () => {
    routeIds({
      ids: [],
      search: [{ id: "889745", title: "Structures Plus (S+)", provider: "curseforge", author: "orionsun" }],
    });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl({ registry: true })} />);

    await screen.findByText("0 selected");
    fireEvent.click(await screen.findByRole("button", { name: /browse curseforge/i }));

    // The card's Add button adds to the pending list; it never calls an
    // install endpoint (there is none to call in id-managed mode).
    const cardAdd = await screen.findByRole("button", { name: "Add" });
    fireEvent.click(cardAdd);
    expect(await screen.findByText("Added")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /selected mods/i }));
    expect(await screen.findByText("Structures Plus (S+)")).toBeInTheDocument();
    expect(screen.getByText("Added")).toBeInTheDocument();
  });

  it("still offers Add-by-ID when no registry provider is declared", async () => {
    routeIds({ ids: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("0 selected");
    expect(screen.queryByRole("button", { name: /browse/i })).not.toBeInTheDocument();
    expect(screen.getByPlaceholderText(/paste a mod id/i)).toBeInTheDocument();
  });

  it("still renders the file-based list for a template with no idList (no regression)", async () => {
    route({ mods: [{ name: "sodium.jar", size: 1024 }] });
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />);
    expect(await screen.findByText("sodium.jar")).toBeInTheDocument();
    expect(screen.queryByText(/selected$/)).not.toBeInTheDocument();
  });

  it("rejects invalid mod IDs with immediate pattern check", async () => {
    routeIds({ ids: [{ id: "valid-id" }] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("valid-id");
    const input = screen.getByPlaceholderText(/paste a.*mod id/i) as HTMLInputElement;
    const addBtn = screen.getByRole("button", { name: "Add" });

    // Invalid: too long
    fireEvent.change(input, { target: { value: "a".repeat(65) } });
    expect(addBtn).toBeDisabled();

    // Invalid: special chars
    fireEvent.change(input, { target: { value: "mod@id" } });
    expect(addBtn).toBeDisabled();

    // Valid: dashes and underscores OK
    fireEvent.change(input, { target: { value: "mod-id_123" } });
    expect(addBtn).not.toBeDisabled();
  });

  it("allows re-adding a removed mod ID before save (undo)", async () => {
    const puts: ModID[][] = [];
    routeIds({ ids: [{ id: "889745", name: "S+" }], onPut: (b) => puts.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("S+");
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));

    // Row is marked for removal
    expect(await screen.findByText("Marked for removal")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Undo" }));

    // Row is back to normal state (no chip)
    await waitFor(() => expect(screen.queryByText("Marked for removal")).not.toBeInTheDocument());
    expect(screen.queryByText("Added")).not.toBeInTheDocument();

    // The undo alone reverts the row to exactly its saved state — there is
    // nothing dirty to save, so Save changes is correctly disabled (same
    // gating covered by "disables Save changes and Discard when there are
    // no pending edits"). Clicking a disabled button doesn't fire onClick
    // at all, so asserting a PUT here without a real subsequent edit could
    // never pass.
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(puts).toHaveLength(0);

    // A genuine follow-up edit makes the list dirty again; saving must
    // still include the undone row alongside the new one — proving undo
    // didn't silently drop it from the save payload.
    fireEvent.change(screen.getByPlaceholderText(/paste a mod id/i), { target: { value: "new-id" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() =>
      expect(puts).toEqual([[{ id: "889745", name: "S+" }, { id: "new-id" }]]),
    );
  });

  it("clears input after successfully adding a mod ID", async () => {
    routeIds({ ids: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("0 selected");
    const input = screen.getByPlaceholderText(/paste a mod id/i) as HTMLInputElement;
    const addBtn = screen.getByRole("button", { name: "Add" });

    fireEvent.change(input, { target: { value: "new-id" } });
    fireEvent.click(addBtn);

    expect(await screen.findByText("new-id")).toBeInTheDocument();
    expect(input.value).toBe("");
  });

  it("does not add duplicate mod IDs", async () => {
    routeIds({ ids: [{ id: "889745" }] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("889745");
    const input = screen.getByPlaceholderText(/paste a mod id/i);

    fireEvent.change(input, { target: { value: "889745" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));

    // Should not add a duplicate
    expect(screen.getAllByText("889745")).toHaveLength(1);
  });

  it("shows error when saving mod IDs fails", async () => {
    const operatorRole = {
      id: 1, username: "u", displayName: "U", email: "", role: "operator",
      permissions: { "*": ["servers:read", "servers:write"] },
    };
    fetchMock.mockImplementation((url: string, o?: { method?: string; body?: string }) => {
      const method = o?.method ?? "GET";
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operatorRole));
      if (url.includes("/mods/ids") && method === "PUT")
        return Promise.resolve(jsonRes({ error: "could not update" }, 500));
      if (url.includes("/mods/ids")) return Promise.resolve(jsonRes([{ id: "existing" }]));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("existing");
    fireEvent.change(screen.getByPlaceholderText(/paste a mod id/i), { target: { value: "new-id" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));

    expect(await screen.findByText("Added")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(await screen.findByText("could not update")).toBeInTheDocument();
  });

  it("background refetch does not clobber unsaved edits", async () => {
    const operatorRole = {
      id: 1, username: "u", displayName: "U", email: "", role: "operator",
      permissions: { "*": ["servers:read", "servers:write"] },
    };

    fetchMock.mockImplementation((url: string, o?: { method?: string }) => {
      const method = o?.method ?? "GET";
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operatorRole));
      if (url.includes("/mods/ids") && method === "PUT")
        return Promise.resolve(jsonRes([]));
      if (url.includes("/mods/ids")) {
        // Simulate a background refetch by returning the same data
        return Promise.resolve(jsonRes([{ id: "original" }]));
      }
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("original");
    // Make a local edit (add a new mod)
    fireEvent.change(screen.getByPlaceholderText(/paste a mod id/i), { target: { value: "new-id" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("new-id")).toBeInTheDocument();

    // Simulate background refetch (would normally happen due to a query update)
    // The edit should not be clobbered
    expect(screen.getByText("new-id")).toBeInTheDocument();
  });

  it("browse button is gated on both canBrowse and canManage", async () => {
    routeIds({ ids: [] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("0 selected");
    // No browse button when template has no registry
    expect(screen.queryByRole("button", { name: /browse/i })).not.toBeInTheDocument();
  });

  it("dismisses banner in id-managed mode", async () => {
    const puts: ModID[][] = [];
    routeIds({ ids: [], onPut: (b) => puts.push(b) });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("0 selected");
    fireEvent.change(screen.getByPlaceholderText(/paste a mod id/i), { target: { value: "new-id" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));

    expect(await screen.findByText("Added")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(await screen.findByText(/Saved/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "dismiss" }));

    await waitFor(() => expect(screen.queryByText(/Saved/)).not.toBeInTheDocument());
  });

  it("shows error when loading mod IDs fails", async () => {
    const operatorRole = {
      id: 1, username: "u", displayName: "U", email: "", role: "operator",
      permissions: { "*": ["servers:read", "servers:write"] },
    };
    fetchMock.mockImplementation((url: string) => {
      if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operatorRole));
      if (url.endsWith("/users/me/servers")) return Promise.resolve(jsonRes({ items: [] }));
      if (url.includes("/mods/ids")) return Promise.resolve(jsonRes({ error: "boom" }, 502));
      return Promise.resolve(jsonRes({}));
    });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    // The API's error text appears next to a retry button. The error text and
    // the retry button are siblings inside the same element ("{errMsg} ·
    // {retryButton}"), so the element's own text is "boom ·", not "boom"
    // alone — match as a substring instead of exact text.
    expect(await screen.findByText(/boom/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "retry" })).toBeInTheDocument();
    expect(screen.getByPlaceholderText(/paste a mod id/i)).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(screen.queryByText("No mods selected.")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(fetchMock.mock.calls.some(([, options]) => options?.method === "PUT")).toBe(false);
  });

  it("loads and saves a remote ID list without touching a local namesake", async () => {
    const target: ResourceTarget = { cluster: "remote", namespace: "other-games", name: "s1", uid: "remote-s1" };
    let saved: ModID[] = [{ id: "remote-existing", name: "Remote mod" }];
    const requests: { url: URL; method: string; body?: ModID[] }[] = [];
    fetchMock.mockImplementation((path: string, options?: { method?: string; body?: string }) => {
      const url = new URL(path, "http://localhost");
      const method = options?.method ?? "GET";
      if (url.pathname !== "/servers/s1/mods/ids") return Promise.resolve(jsonRes({}, 404));
      const body = options?.body ? JSON.parse(options.body) as ModID[] : undefined;
      requests.push({ url, method, body });
      if (method === "PUT") saved = body!;
      return Promise.resolve(jsonRes(saved));
    });
    renderWithQuery(<ModsTab name="s1" ns="other-games" tmpl={idTmpl()} />, { target });
    expect(await screen.findByText("Remote mod")).toBeInTheDocument();
    fireEvent.change(screen.getByPlaceholderText(/paste a mod id/i), { target: { value: "remote-new" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1));
    expect(requests.find((request) => request.method === "PUT")?.body).toEqual([
      { id: "remote-existing", name: "Remote mod" }, { id: "remote-new" },
    ]);
    expect(await screen.findByText(/Saved — the server will restart/i)).toBeInTheDocument();
    for (const request of requests) {
      expect(request.url.searchParams.get("cluster")).toBe("remote");
      expect(request.url.searchParams.get("namespace")).toBe("other-games");
    }
  });

  it("retains remote drafts but blocks Add and Save after a failed refetch", async () => {
    const target: ResourceTarget = { cluster: "remote", namespace: "gameplane-games", name: "s1", uid: "remote-s1" };
    let unavailable = false;
    const puts = vi.fn();
    fetchMock.mockImplementation((_path: string, options?: { method?: string }) => {
      if (options?.method === "PUT") puts();
      return Promise.resolve(unavailable ? jsonRes({ error: "Remote list unavailable" }, 503) : jsonRes([{ id: "existing" }]));
    });
    const { client } = renderWithQuery(<ModsTab name="s1" ns="gameplane-games" tmpl={idTmpl()} />, { target });
    await screen.findByText("existing");
    fireEvent.change(screen.getByPlaceholderText(/paste a mod id/i), { target: { value: "draft" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByRole("button", { name: "Save changes" })).not.toBeDisabled();
    unavailable = true;
    await act(async () => { await client.refetchQueries({ queryKey: resourceKey(target, "mod-ids", "s1", "gameplane-games") }); });
    expect(await screen.findByText(/Remote list unavailable/)).toBeInTheDocument();
    expect(screen.getByText("draft")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(puts).not.toHaveBeenCalled();
  });

  it("closes remote registry editing when the saved ID list becomes unavailable", async () => {
    const target: ResourceTarget = { cluster: "remote", namespace: "gameplane-games", name: "s1", uid: "remote-s1" };
    routeIds({ search: [{ id: "registry-mod", title: "Registry mod", provider: "curseforge" }] });
    const originalFetch = fetchMock.getMockImplementation()!;
    let unavailable = false;
    fetchMock.mockImplementation((path: string, options?: { method?: string; body?: string }) => {
      if (unavailable && path.includes("/mods/ids")) return Promise.resolve(jsonRes({ error: "List unavailable" }, 503));
      return originalFetch(path, options);
    });
    const { client } = renderWithQuery(<ModsTab name="s1" ns="gameplane-games" tmpl={idTmpl({ registry: true })} />, { target });
    fireEvent.click(await screen.findByRole("button", { name: /browse curseforge/i }));
    expect(await screen.findByText("Registry mod")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).not.toBeDisabled();
    unavailable = true;
    await act(async () => { await client.refetchQueries({ queryKey: resourceKey(target, "mod-ids", "s1", "gameplane-games") }); });
    expect(await screen.findByText(/List unavailable/)).toBeInTheDocument();
    expect(screen.queryByText("Registry mod")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
  });

  it("header shows selected count excludes removed rows", async () => {
    routeIds({ ids: [{ id: "a" }, { id: "b" }, { id: "c" }] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    await screen.findByText("3 selected");

    // Mark two for removal
    const removeButtons = screen.getAllByRole("button", { name: "Remove" });
    fireEvent.click(removeButtons[0]);
    fireEvent.click(removeButtons[1]);

    // Count should exclude marked rows
    expect(screen.getByText("1 selected")).toBeInTheDocument();
  });

  it("displays mod ID and name in rows correctly", async () => {
    routeIds({ ids: [{ id: "mod-id", name: "Mod Display Name" }] });
    renderWithQuery(<ModsTab name="s1" tmpl={idTmpl()} />);

    expect(await screen.findByText("Mod Display Name")).toBeInTheDocument();
    expect(await screen.findByText("ID mod-id")).toBeInTheDocument();
  });

  it("respects selected access that excludes this server namespace", async () => {
    // The selected server's access response resolves a write grant in test-ns
    // to no control permission for this server in gameplane-games.
    scopedControl = false;
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("/mods")) {
        return Promise.resolve(jsonRes([]));
      }
      return Promise.resolve(jsonRes({}));
    });
    // Render in gameplane-games namespace (no permission there).
    renderWithQuery(<ModsTab name="s1" tmpl={tmpl(withInstall)} />, { target: { cluster: "remote", namespace: "gameplane-games", name: "s1" } });

    expect(await screen.findByText("0 installed")).toBeInTheDocument();

    // "Install mod" stays visible but is disabled because the user's
    // servers:write grant doesn't cover this server's namespace.
    const installBtn = screen.getByRole("button", { name: /install mod/i });
    expect(installBtn).toBeDisabled();
  });

  it("allows mods operations when selected access includes this server namespace", async () => {
    // The selected server's access response includes servers:write for its
    // gameplane-games namespace. The component consumes that resolved access.
    scopedControl = true;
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
    const installBtn = screen.getByRole("button", { name: /install mod/i });
    await waitFor(() => expect(installBtn).not.toBeDisabled());
    fireEvent.click(installBtn);

    // withBrowse declares a registry, so the install page defaults to
    // browse mode and shows its "Browse registry" toggle.
    const browseBtn = await screen.findByRole("button", { name: /browse registry/i });
    expect(browseBtn).toBeInTheDocument();
  });
});

let scopedControl = true;
function renderWithQuery(ui: ReactElement, options?: Parameters<typeof baseRenderWithQuery>[1] & { target?: ResourceTarget }) {
  const props = ui.props as { name?: string; ns?: string };
  const { target = { cluster: "local", name: props.name ?? "s1", namespace: props.ns }, ...renderOptions } = options ?? {};
  return baseRenderWithQuery(<ResourceTargetProvider target={target} access={{ canWrite: scopedControl, canControl: scopedControl, canConsole: scopedControl, canDelete: false, isOwner: false, isCollaborator: false, permissions: scopedControl ? ["servers:read", "servers:write"] : ["servers:read"] }}>{ui}</ResourceTargetProvider>, renderOptions);
}
