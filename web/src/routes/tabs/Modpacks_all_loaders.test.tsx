import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { ModpacksTab } from "./Modpacks";
import type { GameTemplate, ModpackView, RegistryProject, RegistryVersion } from "@/types";

// All loaders on the Modpacks tab: the toggle reaches the search and picker
// requests, a pack version that needs another server version shows the
// warning, and the install body carries serverVersion only then.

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

const operator = {
  id: 1, username: "u", displayName: "U", email: "", role: "operator",
  permissions: { "*": ["servers:read", "servers:write"] },
};

const pack: RegistryProject = {
  id: "135", slug: "ftb-evolution-2", title: "FTB Evolution 2", author: "FTB Team", downloads: 1200000, provider: "ftb" as "modrinth",
};

// Runs on a NeoForge entry, not on the server's own Fabric entry.
const neoforgeVersion: RegistryVersion = {
  id: "1.11.0",
  name: "FTB Evolution 2 · 1.11.0",
  versionNumber: "1.11.0",
  gameVersions: ["26.1.2"],
  loaders: ["neoforge"],
  releaseType: "release",
  serverVersion: "neoforge-26",
  serverVersionName: "26.1.2 · NeoForge",
  files: [],
};

const baseView: ModpackView = {
  active: null,
  phase: "",
  message: "",
  backupName: "",
  keyShared: true,
  missingFiles: [],
  missingFilesUnknown: false,
  downloadsPath: "/data/mods-downloads",
  backupAvailable: true, backupDestination: "daily", backupDestinationUid: "daily-uid",
};

const posts: unknown[] = [];
const allLoadersSeen: (string | null)[] = [];

const target = { cluster: "local", name: "s1", namespace: "games", uid: "server-uid" };

function route(game: "edit" | "view" | "hidden" = "edit") {
  const live = { game };
  fetchMock.mockImplementation((url: string, init?: { method?: string; body?: string }) => {
    const method = init?.method ?? "GET";
    if (url.includes("/access/preview")) return Promise.resolve(jsonRes([{ status: "permitted" }, { status: "permitted" }]));
    if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
    if (url.includes("/mods/registry/providers")) {
      return Promise.resolve(jsonRes([{ provider: "ftb", available: true, modpacks: true }]));
    }
    if (url.includes("/mods/registry/search")) return Promise.resolve(jsonRes([pack]));
    if (url.includes("/versions?")) {
      allLoadersSeen.push(new URL(url, "http://x").searchParams.get("allLoaders"));
      return Promise.resolve(jsonRes([neoforgeVersion]));
    }
    if (url.includes("/servers/s1/settings/version?") && new URL(url, "http://x").searchParams.get("expectedUid") === target.uid) {
      return Promise.resolve(jsonRes({
        uid: target.uid, resourceVersion: "7",
        fields: { templateRollout: null, ...(live.game !== "hidden" && { version: null }) },
        controls: {
          templateRollout: { kind: "json", editable: true },
          ...(live.game !== "hidden" && { version: {
            kind: "string", editable: live.game === "edit", versionChoices: { versions: fabricTmpl().spec.versions },
          } }),
        },
      }));
    }
    if (url.includes("/servers/s1/modpack") && method === "POST") {
      posts.push(JSON.parse(init?.body ?? "{}"));
      return Promise.resolve(jsonRes({ ...baseView, phase: "BackingUp" }, 202));
    }
    if (url.includes("/servers/s1/modpack")) return Promise.resolve(jsonRes(baseView));
    return Promise.resolve(jsonRes({}));
  });
  return live;
}

// The server runs its template default, a Fabric entry.
function fabricTmpl(): GameTemplate {
  return {
    metadata: { name: "t" },
    spec: {
      displayName: "Minecraft (Java Edition)", game: "g", version: "1", image: "img",
      versions: [
        { id: "latest-fabric", displayName: "Latest · Fabric", loader: "fabric", gameVersion: "1.21.1", default: true },
      ],
      capabilities: {
        mods: {
          loaders: { fabric: { path: "mods" } },
          registry: { providers: [{ provider: "ftb", modpacks: { refEnv: "FTB_MODPACK" } }] },
        },
      },
    },
  };
}

function renderTab(versions = ["settings.version.view", "settings.version.edit"]) {
  return baseRenderWithQuery(
    <ResourceTargetProvider
      target={target}
      access={{
        availableActions: ["content.view", "content.browse", "content.packInstall", ...versions],
        canWrite: true, canControl: true, canConsole: true, canDelete: false,
        isOwner: false, isCollaborator: false,
        permissions: ["servers:read", "servers:write"],
      }}
    >
      <ModpacksTab name="s1" tmpl={fabricTmpl()} />
    </ResourceTargetProvider>,
  );
}

describe("Modpacks All loaders", () => {
  it.each(["view", "hidden"] as const)("keeps ordinary browsing when only template rollout is editable (%s)", async game => {
    allLoadersSeen.length = 0;
    route(game);
    renderTab();
    const install = await screen.findByRole("button", { name: "Install…" });
    expect(screen.queryByRole("switch", { name: "All loaders" })).not.toBeInTheDocument();
    fireEvent.click(install);
    expect(await screen.findByText(game === "hidden" ? "No compatible versions of this pack are available." :
      "No versions of this pack match Minecraft 1.21.1 · Fabric.")).toBeVisible();
    expect(allLoadersSeen).toEqual([null]);
    expect(screen.queryByText(/Runs on 26.1.2/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
    expect(screen.getByText(game === "hidden" ? "Showing compatible versions, newest first." :
      "Showing versions for Minecraft 1.21.1 · Fabric, newest first.")).toBeVisible();
  });

  it("closes a pending version switch when the game-version grant is revoked independently of rollout", async () => {
    const live = route();
    const { client } = renderTab();
    fireEvent.click(await screen.findByRole("switch", { name: "All loaders" }));
    fireEvent.click(await screen.findByRole("button", { name: "Install…" }));
    expect(await screen.findByText("Runs on 26.1.2 · NeoForge")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByText("The server version changes")).toBeVisible();
    live.game = "view";
    await act(async () => {
      await client.invalidateQueries({ queryKey: resourceKey(target, "typed-settings", "version") });
    });
    await waitFor(() => expect(screen.queryByText("The server version changes")).not.toBeInTheDocument());
    expect(screen.queryByRole("switch", { name: "All loaders" })).not.toBeInTheDocument();
  });

  it.each([[], ["settings.version.view"]].map(versions => ({versions})))(
    "keeps pack browsing without a version switch when allowed $versions", async ({versions}) => {
      route();
      renderTab(versions);
      expect(await screen.findByRole("button", { name: "Install…" })).toBeEnabled();
      expect(screen.queryByRole("switch", { name: "All loaders" })).toBeNull();
      expect(screen.queryByText(/Minecraft 1.21.1/)).toBeNull();
    },
  );
  it("installs a pack version that needs another server version, after the warning", async () => {
    posts.length = 0;
    allLoadersSeen.length = 0;
    route();
    renderTab();

    fireEvent.click(await screen.findByRole("switch", { name: "All loaders" }));
    fireEvent.click(await screen.findByRole("button", { name: "Install…" }));

    expect(await screen.findByText("Showing every version this server can run, newest first.")).toBeInTheDocument();
    expect(await screen.findByText("Runs on 26.1.2 · NeoForge")).toBeInTheDocument();
    expect(allLoadersSeen).toContain("true");

    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByText("The server version changes")).toBeInTheDocument();
    expect(screen.getByText("The server version changes from Latest · Fabric to 26.1.2 · NeoForge.")).toBeInTheDocument();

    await waitFor(() => expect(screen.getByRole("button", { name: "Install and restart" })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Install and restart" }));
    await waitFor(() =>
      expect(posts).toEqual([
        {
          provider: "ftb",
          project: "135",
          version: "1.11.0",
          title: "FTB Evolution 2",
          versionName: "FTB Evolution 2 · 1.11.0",
          backupFirst: true,
          serverVersion: "neoforge-26",
        },
      ]),
    );
  });
});
