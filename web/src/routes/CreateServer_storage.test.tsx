import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { QueryClient } from "@tanstack/react-query";
import { makeUser } from "@/test/factories";
import { makeClient, renderWithQuery } from "@/test/render";
import type { GameTemplate, StorageClassesResponse, User } from "@/types";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  useSearch: () => ({}),
}));

import { CreateServerWizard } from "./CreateServer";

const fetchMock = vi.fn();
beforeEach(() => void vi.stubGlobal("fetch", fetchMock));
afterEach(() => {
  fetchMock.mockReset();
  navigate.mockReset();
  vi.unstubAllGlobals();
});

const classes: StorageClassesResponse = {
  available: true, defaultName: "ssd", defaultSource: "cluster",
  items: [
    { name: "hdd", provisioner: "local.csi.openebs.io", clusterDefault: false },
    { name: "ssd", provisioner: "local.csi.openebs.io", clusterDefault: true },
  ],
};

const json = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));

/** Opens the wizard on its Configure step with a valid server name. */
async function configure({ list = () => json(classes), templateClass, user = makeUser(), me = () => json(user), clusters = ["local"], client = makeClient() }: {
  list?: (url: string) => Promise<Response>; templateClass?: string; user?: User; me?: () => Promise<Response>; clusters?: string[]; client?: QueryClient;
} = {}) {
  const template: GameTemplate = {
    metadata: { name: "minecraft-java" },
    spec: { displayName: "Minecraft Java", game: "minecraft", version: "1.21", image: "example/image", ...(templateClass ? { storage: { storageClassName: templateClass } } : {}) },
  };
  fetchMock.mockImplementation((url: string, init?: { method?: string }) => {
    if (url.includes("/storage-classes")) return list(url);
    if (url.includes("/users/me")) return me();
    if (init?.method === "POST") return json({ metadata: { name: "mc", namespace: "gameplane-games", uid: "new" } }, 201);
    if (url.includes("/fleet/placements")) return json({ items: clusters.map((cluster) => ({ cluster, namespace: "gameplane-games", templatesLimited: false, templates: [template] })), partial: false, issues: [], totalReturned: clusters.length });
    return json({ nodes: [] });
  });
  renderWithQuery(<CreateServerWizard />, { client });
  await openConfigure();
  return userEvent.setup();
}

async function openConfigure() {
  fireEvent.click(await screen.findByRole("button", { name: /Minecraft Java/i }));
  fireEvent.click(screen.getByRole("button", { name: /Continue to Configure/i }));
  fireEvent.change(screen.getByPlaceholderText("mc-hardcore"), { target: { value: "mc" } });
}

const dropdown = () => screen.findByRole("button", { name: /Storage class/ });
const textBox = () => screen.findByRole("textbox", { name: "Storage class" });
const next = () => screen.getByRole("button", { name: /Continue to Network/i });

async function create() {
  fireEvent.click(next());
  fireEvent.click(screen.getByRole("button", { name: /Continue to Review/i }));
  fireEvent.click(screen.getByRole("button", { name: /Create server/i }));
  await waitFor(() => expect(navigate).toHaveBeenCalled());
  const post = fetchMock.mock.calls.find((call) => (call[1] as { method?: string } | undefined)?.method === "POST")!;
  return (JSON.parse((post[1] as { body: string }).body) as { spec: { storage: unknown } }).spec.storage;
}

describe("CreateServerWizard storage class", () => {
  it("names the default and sends no class when it is kept", async () => {
    await configure();
    await waitFor(async () => expect(await dropdown()).toHaveTextContent("Default (ssd)"));
    expect(await create()).toEqual({ size: "20Gi" });
  });

  it("sends the chosen class and shows it in the preview and the review", async () => {
    const user = await configure();
    await waitFor(async () => expect(await dropdown()).toBeEnabled());
    await user.click(await dropdown());
    expect(screen.getByRole("option", { name: /ssd.*Cluster default/ })).toBeInTheDocument();
    await user.click(screen.getByRole("option", { name: /hdd/ }));
    expect(screen.getByText(/ {2}storage:\n {4}size: 20Gi\n {4}storageClassName: "hdd"/, { normalizer: (text) => text })).toBeInTheDocument();
    fireEvent.click(next());
    fireEvent.click(screen.getByRole("button", { name: /Continue to Review/i }));
    expect(screen.getByText("hdd")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /^Back/i }));
    fireEvent.click(screen.getByRole("button", { name: /^Back/i }));
    expect(await create()).toEqual({ size: "20Gi", storageClassName: "hdd" });
  });

  it("names the template's class before the cluster's default", async () => {
    await configure({ templateClass: "hdd" });
    await waitFor(async () => expect(await dropdown()).toHaveTextContent("Default (hdd)"));
  });

  it("warns without blocking when the cluster has no default", async () => {
    await configure({ list: () => json({ ...classes, defaultName: "", defaultSource: "none" }) });
    expect(await screen.findByText(/This cluster has no default storage/)).toBeInTheDocument();
    expect(next()).toBeEnabled();
  });

  it("accepts a typed name that is not listed, with a warning, and refuses an impossible one", async () => {
    const user = await configure();
    await waitFor(async () => expect(await dropdown()).toBeEnabled());
    await user.click(await dropdown());
    await user.click(screen.getByRole("option", { name: "Type a name" }));
    await user.type(await textBox(), "cold-hdd");
    expect(screen.getByText(/cold-hdd is not in this cluster/)).toBeInTheDocument();
    expect(next()).toBeEnabled();
    await user.type(await textBox(), "_X");
    expect(next()).toBeDisabled();
    expect(screen.getByTestId("step-reason")).toHaveTextContent("Storage class must use lowercase letters");
    await user.clear(await textBox());
    await user.type(await textBox(), "cold-hdd");
    expect(await create()).toEqual({ size: "20Gi", storageClassName: "cold-hdd" });
  });

  it.each([
    ["the cluster refuses the list", () => json({ available: false, defaultName: "", defaultSource: "unknown", items: [] })],
    ["the request fails", () => json({}, 500)],
  ])("creates a server on the default when %s", async (_, list) => {
    await configure({ list });
    expect(await textBox()).toHaveAttribute("placeholder", "Default");
    expect(screen.getByRole("button", { name: "Retry: Storage class" })).toBeInTheDocument();
    expect(await create()).toEqual({ size: "20Gi" });
  });

  it("names the installation's default even when the cluster refuses the list", async () => {
    await configure({ list: () => json({ available: false, defaultName: "games", defaultSource: "install", items: [] }) });
    expect(await textBox()).toHaveAttribute("placeholder", "Default (games)");
  });

  it("keeps the choice when the user's permissions cannot be refreshed for a moment", async () => {
    const client = makeClient();
    client.setQueryDefaults(["me"], { retryDelay: 0 });
    let down = false;
    const user = await configure({ client, me: () => down ? json({}, 500) : json(makeUser()) });
    await waitFor(async () => expect(await dropdown()).toBeEnabled());
    await user.click(await dropdown());
    await user.click(screen.getByRole("option", { name: /hdd/ }));
    down = true;
    await act(() => client.refetchQueries({ queryKey: ["me"] }));
    await waitFor(() => expect(screen.queryByRole("button", { name: /Storage class/ })).not.toBeInTheDocument());
    down = false;
    await act(() => client.refetchQueries({ queryKey: ["me"] }));
    await waitFor(async () => expect(await dropdown()).toHaveTextContent("hdd"));
    expect(await create()).toEqual({ size: "20Gi", storageClassName: "hdd" });
  });

  it("asks the chosen cluster and forgets the choice when the cluster changes", async () => {
    const user = await configure({ clusters: ["local", "remote"] });
    await waitFor(async () => expect(await dropdown()).toBeEnabled());
    await user.click(await dropdown());
    await user.click(screen.getByRole("option", { name: /hdd/ }));
    await user.click(screen.getByRole("button", { name: /Cluster \/ namespace/ }));
    await user.click(screen.getByRole("option", { name: "remote / gameplane-games" }));
    await openConfigure();
    await waitFor(async () => expect(await dropdown()).toHaveTextContent("Default (ssd)"));
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes("/storage-classes") && String(url).includes("cluster=remote"))).toBe(true);
  });

  it("hides the field from a user who may only provision servers", async () => {
    await configure({ user: makeUser({ role: "provisioner", permissions: { "gameplane-games": ["servers:create", "servers:read", "templates:read"] } }) });
    expect(screen.getByLabelText("Persistent storage value")).toBeInTheDocument();
    expect(screen.queryByText("Storage class")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes("/storage-classes"))).toBe(false);
  });
});
