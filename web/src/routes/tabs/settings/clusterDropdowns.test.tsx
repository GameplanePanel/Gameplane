import { afterEach, describe, expect, it, vi } from "vitest";
import { useState } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AddressPoolState, ServerSecretState } from "@/lib/clusterChoices";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { makeServer } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import type { AddressPoolChoices, EnvVar, GameServer, GameServerNetworking } from "@/types";
import { SettingsTab } from "../Settings";
import { EnvVarsSection } from "./EnvVars";
import { NetworkingSection } from "./Networking";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: string }) => <a href="/">{children}</a>,
  useNavigate: () => vi.fn(),
}));

afterEach(() => vi.unstubAllGlobals());

const list = <T extends { items: { name: string }[] }>(data: T) =>
  ({ status: data.items.length > 0 ? "list" : "empty", partial: false, items: data.items, data, retry: vi.fn() });
const pools = (manager: AddressPoolChoices["manager"], ...names: string[]) =>
  list({ manager, available: true, partial: false, items: names.map((name) => ({ name })) }) as AddressPoolState;
const secrets = list({ available: true, items: [
  { name: "arena-bot", hint: "token, url", keys: ["token", "url"] },
  { name: "arena-extra", hint: "password", keys: ["password"] },
] }) as ServerSecretState;

describe("address pool in the Networking settings", () => {
  function mount(networking: GameServerNetworking, choices: AddressPoolState) {
    const onChange = vi.fn<(next: GameServer) => void>();
    const draft = makeServer();
    renderWithQuery(<NetworkingSection draft={{ ...draft, spec: { ...draft.spec, networking } }} onChange={onChange} poolChoices={choices} />);
    return { user: userEvent.setup(), saved: () => onChange.mock.calls.at(-1)?.[0].spec.networking };
  }

  it("replaces the pool with one from the list", async () => {
    const { user, saved } = mount({ expose: "LoadBalancer", addressPool: "old-pool" }, pools("metallb", "lan", "public"));
    await user.click(screen.getByRole("button", { name: /Address pool/ }));
    expect(screen.getByRole("option", { name: /old-pool/ })).toHaveTextContent("Not found in the cluster");
    await user.click(screen.getByRole("option", { name: "public" }));
    expect(saved()).toEqual({ expose: "LoadBalancer", addressPool: "public" });
  });

  it("removes the pool when the address manager is to choose", async () => {
    const { user, saved } = mount({ expose: "LoadBalancer", addressPool: "lan" }, pools("cilium", "lan"));
    await user.click(screen.getByRole("button", { name: /Address pool/ }));
    await user.click(screen.getByRole("option", { name: "Let the address manager choose" }));
    expect(saved()).toEqual({ expose: "LoadBalancer" });
  });

  it("keeps a text box and says why when the cluster has no address manager", () => {
    const { saved } = mount({ expose: "LoadBalancer" }, pools("none"));
    expect(screen.getByText("No address manager configured")).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Address pool" }), { target: { value: "later" } });
    expect(saved()).toEqual({ expose: "LoadBalancer", addressPool: "later" });
  });
});

describe("Secret of an environment variable", () => {
  const variable = (name: string, key: string): EnvVar => ({ name: "TOKEN", valueFrom: { secretKeyRef: { name, key } } });

  function mount(row: EnvVar, props: Partial<Parameters<typeof EnvVarsSection>[0]> = {}) {
    let env: EnvVar[] | undefined;
    function Form() {
      const base = makeServer();
      const [draft, setDraft] = useState<GameServer>({ ...base, spec: { ...base.spec, env: [row] } });
      return <EnvVarsSection draft={draft} secrets={secrets} {...props} onChange={(next) => { env = next.spec.env; setDraft(next); }} />;
    }
    renderWithQuery(<Form />);
    return { user: userEvent.setup(), saved: () => env?.[0].valueFrom?.secretKeyRef };
  }
  const nameField = () => screen.getByRole("button", { name: /Secret name/ });
  const keyField = () => screen.getByRole("button", { name: /Secret key/ });

  it("offers the server's Secrets, then the keys of the chosen one", async () => {
    const { user, saved } = mount(variable("", ""));
    await user.click(nameField());
    expect(screen.getByRole("option", { name: /arena-bot/ })).toHaveTextContent("token, url");
    await user.click(screen.getByRole("option", { name: /arena-bot/ }));
    await user.click(keyField());
    await user.click(screen.getByRole("option", { name: "url" }));
    expect(saved()).toEqual({ name: "arena-bot", key: "url" });
  });

  it("clears a key that the new Secret does not have", async () => {
    const { user, saved } = mount(variable("arena-bot", "token"));
    await user.click(nameField());
    await user.click(screen.getByRole("option", { name: /arena-extra/ }));
    expect(saved()).toEqual({ name: "arena-extra", key: "" });
  });

  it("keeps the key of a typed Secret and lets it be typed too", async () => {
    const { user, saved } = mount(variable("arena-bot", "token"));
    await user.click(nameField());
    await user.click(screen.getByRole("option", { name: "Type a name" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Secret name" }), { target: { value: "later" } });
    expect(saved()).toEqual({ name: "later", key: "token" });
    fireEvent.change(screen.getByRole("textbox", { name: "Secret key" }), { target: { value: "other" } });
    expect(saved()).toEqual({ name: "later", key: "other" });
  });

  it("marks a reserved Secret and keeps a saved reference to one unchanged", () => {
    const row = variable("arena-agent", "token");
    const reserved = new Set(["arena-agent"]);
    const { unmount } = renderWithQuery(<EnvVarsSection draft={makeServer({ spec: { templateRef: { name: "x" }, env: [row] } })} onChange={vi.fn()} secrets={secrets} reserved={reserved} />);
    expect(screen.getByText("This Secret is reserved.")).toBeInTheDocument();
    unmount();
    mount(row, { reserved, stored: [row] });
    expect(nameField()).toBeDisabled();
    expect(nameField()).toHaveTextContent("arena-agent");
    expect(keyField()).toBeDisabled();
    expect(screen.queryByText("This Secret is reserved.")).not.toBeInTheDocument();
  });
});

describe("requests of the settings page", () => {
  const target = { cluster: "eu", namespace: "games", name: "arena", uid: "reviewed-uid" };

  function mount(answers: Record<string, unknown>, access: { fullSettings: boolean; availableActions: string[] }, server?: GameServer) {
    const reads: string[] = [];
    const writes: unknown[] = [];
    vi.stubGlobal("fetch", vi.fn(async (path: string, init?: RequestInit) => {
      const url = new URL(path, "http://panel");
      if (init?.method === "PUT") {
        writes.push(JSON.parse(String(init.body)));
        return Response.json({});
      }
      if (url.pathname.endsWith("/access/preview")) {
        const { requests } = JSON.parse(String(init?.body)) as { requests: unknown[] };
        return Response.json(requests.map(() => ({ status: "permitted" })));
      }
      reads.push(`${url.pathname} ${url.searchParams.get("cluster")} ${url.searchParams.get("namespace")}`);
      const answer = answers[url.pathname];
      return answer ? Response.json(answer) : new Response("not found", { status: 404 });
    }));
    const full = access.fullSettings;
    renderWithQuery(
      <ResourceTargetProvider target={target} access={{ ...access, canWrite: full, canControl: full, canDelete: full, canConsole: full, isOwner: false, isCollaborator: false, permissions: full ? ["*"] : [] }}>
        <SettingsTab gs={server} name={target.name} ns={target.namespace} />
      </ResourceTargetProvider>,
    );
    return { user: userEvent.setup(), reads, writes };
  }

  it("asks for the Secrets once for all variables, and only when Environment is open", async () => {
    const env = ["A", "B"].map((name): EnvVar => ({ name, valueFrom: { secretKeyRef: { name: "arena-bot", key: "token" } } }));
    const server = makeServer({ metadata: { name: "arena", namespace: "games", uid: target.uid }, spec: { templateRef: { name: "minecraft" }, env } });
    const { user, reads } = mount({
      "/servers/arena/template": { metadata: { name: "minecraft" }, spec: { image: "image" } },
      "/servers/arena/secrets": { available: true, partial: false, items: [{ name: "arena-bot", keys: ["token"] }] },
    }, { fullSettings: true, availableActions: ["settings.environment.view"] }, server);
    const tab = await screen.findByRole("tab", { name: "Environment" });
    const asked = () => reads.filter((read) => read === "/servers/arena/secrets eu games");
    expect(asked()).toHaveLength(0);
    await user.click(tab);
    await waitFor(() => expect(screen.getAllByRole("button", { name: /Secret name/ })).toHaveLength(2));
    await waitFor(() => expect(screen.getAllByRole("button", { name: /Secret name/ })[0]).toBeEnabled());
    expect(asked()).toHaveLength(1);
  });

  it("offers the pools to someone who may only change some settings", async () => {
    const { user, writes } = mount({
      "/servers/arena/settings/networking": {
        uid: target.uid, resourceVersion: "23", fields: { addressPool: "lan" },
        controls: { addressPool: { kind: "string", editable: true } },
      },
      "/servers/arena/address-pools": { manager: "metallb", available: true, partial: false, items: [{ name: "lan" }, { name: "public" }] },
    }, { fullSettings: false, availableActions: ["settings.networking.view", "settings.networking.edit"] });
    await waitFor(() => expect(screen.getByRole("button", { name: /Address pool/ })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: /Address pool/ }));
    await user.click(screen.getByRole("option", { name: "public" }));
    const save = screen.getByRole("button", { name: "Save changes" });
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    await waitFor(() => expect(writes).toEqual([{ uid: target.uid, resourceVersion: "23", fields: { addressPool: "public" } }]));
  });

  it("does not ask for the pools when the pool may not be changed", async () => {
    const { reads } = mount({
      "/servers/arena/settings/networking": {
        uid: target.uid, resourceVersion: "23", fields: { addressPool: "lan" },
        controls: { addressPool: { kind: "string", editable: false } },
      },
    }, { fullSettings: false, availableActions: ["settings.networking.view"] });
    expect(await screen.findByRole("textbox", { name: "Address pool" })).toBeDisabled();
    expect(reads.some((read) => read.includes("address-pools"))).toBe(false);
  });
});
