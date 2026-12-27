import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { selectedVersion } from "@/lib/customVersion";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { ModpacksTab } from "./Modpacks";
import type { GameServer, GameTemplate, ModpackView, RegistryProject, RegistryVersion } from "@/types";

// Spec 050 on the Modpacks tab: a pack version that only a custom version can
// run reads "(custom)" in the picker and the warning, and the install body
// carries customVersion instead of serverVersion.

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

// No catalog entry runs Minecraft 1.7.10; the template's custom rule does.
const customVersion: RegistryVersion = {
  id: "3.1.0",
  name: "FTB Infinity Evolved · 3.1.0",
  versionNumber: "3.1.0",
  gameVersions: ["1.7.10"],
  loaders: ["forge"],
  releaseType: "release",
  serverVersionName: "1.7.10 · Forge",
  customVersion: { version: "1.7.10", loader: "forge" },
  files: [],
};

const pack: RegistryProject = {
  id: "23", slug: "ftb-infinity-evolved", title: "FTB Infinity Evolved", author: "FTB Team", downloads: 300000, provider: "ftb" as "modrinth",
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
  backupAvailable: true,
  backupDestination: "daily",
  backupDestinationUid: "destination-uid",
};

const posts: unknown[] = [];
const previews: { expectedUid: string; requests: { action: string; value: Record<string, unknown> }[] }[] = [];

function route(serverSpec: Pick<GameServer["spec"], "version" | "customVersion">, denied = false) {
  previews.length = 0;
  posts.length = 0;
  fetchMock.mockImplementation((url: string, init?: { method?: string; body?: string }) => {
    const method = init?.method ?? "GET";
    if (url.includes("/access/preview")) {
      const body = JSON.parse(init?.body ?? "{}") as (typeof previews)[number];
      previews.push(body);
      return Promise.resolve(jsonRes(body.requests.map(() => ({ status: denied ? "blocked" : "permitted" }))));
    }
    if (url.endsWith("/users/me")) return Promise.resolve(jsonRes(operator));
    if (url.includes("/mods/registry/providers")) {
      return Promise.resolve(jsonRes([{ provider: "ftb", available: true, modpacks: true }]));
    }
    if (url.includes("/mods/registry/search")) return Promise.resolve(jsonRes([pack]));
    if (url.includes("/versions?")) return Promise.resolve(jsonRes([customVersion]));
    if (url.includes("/servers/s1/settings/version?")) {
      const { versions, customVersion } = tmpl().spec;
      return Promise.resolve(jsonRes({
        uid: "server-uid", resourceVersion: "7", fields: { version: selectedVersion(serverSpec) || null },
        controls: { version: { kind: "string", editable: true, versionChoices: {
          versions, customVersion: {
            selectionOnly: true, pattern: customVersion?.pattern, loaders: customVersion?.loaders,
            images: [{ below: "1.17", runtimeTag: "java8" }, { runtimeTag: "java21" }],
          },
        } } },
      }));
    }
    if (url.includes("/servers/s1/modpack") && method === "POST") {
      posts.push(JSON.parse(init?.body ?? "{}"));
      return Promise.resolve(jsonRes({ ...baseView, phase: "BackingUp" }, 202));
    }
    if (url.includes("/servers/s1/modpack")) return Promise.resolve(jsonRes(baseView));
    return Promise.resolve(jsonRes({}));
  });
}

function tmpl(): GameTemplate {
  return {
    metadata: { name: "t" },
    spec: {
      displayName: "T", game: "g", version: "1", image: "img",
      versions: [
        { id: "latest-fabric", displayName: "Latest · Fabric", loader: "fabric", gameVersion: "1.21.1", default: true },
      ],
      customVersion: {
        pattern: "^1\\.[0-9]{1,2}(\\.[0-9]{1,2})?$",
        versionEnv: "VERSION",
        loaders: [{ loader: "forge", displayName: "Forge" }, { loader: "fabric", displayName: "Fabric" }],
        images: [{ below: "1.17", image: "java8" }, { image: "java21" }],
      },
      capabilities: {
        mods: {
          loaders: { fabric: { path: "mods" }, forge: { path: "mods" } },
          registry: { providers: [{ provider: "ftb" as "modrinth", modpacks: { refEnv: "FTB_MODPACK" } }] },
        },
      },
    },
  };
}

function renderTab() {
  return baseRenderWithQuery(
    <ResourceTargetProvider
      target={{ cluster: "local", name: "s1", namespace: "games", uid: "server-uid" }}
      access={{
        availableActions: ["content.view", "content.browse", "content.packInstall", "settings.version.view", "settings.version.edit"],
        canWrite: true, canControl: true, canConsole: true, canDelete: false,
        isOwner: false, isCollaborator: false,
        permissions: ["servers:read", "servers:write"],
      }}
    >
      <ModpacksTab name="s1" tmpl={tmpl()} />
    </ResourceTargetProvider>,
  );
}

async function openConfirm() {
  fireEvent.click(await screen.findByRole("switch", { name: "All loaders" }));
  fireEvent.click(await screen.findByRole("button", { name: "Install…" }));
  expect(await screen.findByText("Runs on 1.7.10 · Forge (custom)")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Continue" }));
  expect(await screen.findByText("The server version changes")).toBeInTheDocument();
}

async function confirmInstall() {
  const button = await screen.findByRole("button", { name: "Install and restart" });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
  await waitFor(() => expect(posts).toHaveLength(1));
  const preview = previews.at(-1);
  expect(preview?.expectedUid).toBe("server-uid");
  expect(preview?.requests.map(request => request.action)).toEqual(["content.packInstall", "content.packInstall"]);
  expect(preview?.requests.map(request => request.value)).toContainEqual(posts[0]);
}

describe("Modpacks custom version target", () => {
  it("installs on a custom version and sends customVersion, not serverVersion", async () => {
    route({});
    renderTab();
    await openConfirm();
    expect(screen.getByText("The server version changes from Latest · Fabric to 1.7.10 · Forge (custom).")).toBeInTheDocument();

    await confirmInstall();
    await waitFor(() =>
      expect(posts).toEqual([
        {
          provider: "ftb",
          project: "23",
          version: "3.1.0",
          title: "FTB Infinity Evolved",
          versionName: "FTB Infinity Evolved · 3.1.0",
          backupFirst: true,
          customVersion: { version: "1.7.10", loader: "forge" },
        },
      ]),
    );
  });

  it("keeps installation disabled when review rejects the custom version", async () => {
    route({}, true);
    renderTab();
    await openConfirm();
    expect(await screen.findByText(/This modpack change is unavailable/)).toBeVisible();
    expect(screen.getByRole("button", { name: "Install and restart" })).toBeDisabled();
    expect(previews[0].requests.map(request => request.value.customVersion)).toEqual([
      customVersion.customVersion, customVersion.customVersion,
    ]);
    expect(previews[0].requests.every(request => !("serverVersion" in request.value))).toBe(true);
    expect(posts).toEqual([]);
  });

  it("names a server already on another custom version as the custom from version", async () => {
    route({ customVersion: { version: "1.12.2", loader: "forge" } });
    renderTab();
    await openConfirm();
    expect(screen.getByText("The server version changes from 1.12.2 · Forge (custom) to 1.7.10 · Forge (custom).")).toBeInTheDocument();
  });

  it("asks no switch when the server already runs that custom version", async () => {
    route({ customVersion: { version: "1.7.10", loader: "forge" } });
    renderTab();
    fireEvent.click(await screen.findByRole("switch", { name: "All loaders" }));
    fireEvent.click(await screen.findByRole("button", { name: "Install…" }));
    expect(await screen.findByText("FTB Infinity Evolved · 3.1.0")).toBeInTheDocument();
    expect(screen.queryByText(/^Runs on /)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await confirmInstall();
    expect(posts[0]).not.toHaveProperty("customVersion");
    expect(posts[0]).not.toHaveProperty("serverVersion");
  });
});
