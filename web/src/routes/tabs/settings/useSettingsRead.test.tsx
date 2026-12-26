import { QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { createDashboardQueryClient } from "@/lib/queryClient";
import { resourceKey, ResourceTargetProvider } from "@/lib/resourceTarget";
import { renderWithQuery } from "@/test/render";
import { SettingsTab } from "../Settings";
import { useTunnelPresence } from "./useTunnelPresence";
import { useTypedSettings } from "./useTypedSettings";

const target = { cluster: "eu", namespace: "games", name: "arena", uid: "server-uid" };
const networking = resourceKey(target, "typed-settings", "networking");
const field = { kind: "string", editable: true };
const section = {
  uid: target.uid, resourceVersion: "12",
  fields: { hostname: "internal.example", address: "192.0.2.1" },
  controls: { hostname: field, address: field },
};

function pause() {
  let resume!: () => void;
  const pending = new Promise<void>(resolve => { resume = resolve; });
  return { pending, resume };
}

afterEach(() => vi.unstubAllGlobals());

it("keeps drafts through a poll but waits for the new field projection when reopening a section", async () => {
  const client = createDashboardQueryClient();
  const poll = pause();
  const reopen = pause();
  const previews: string[] = [];
  let reads = 0;
  vi.stubGlobal("fetch", vi.fn(async (input: string, init: RequestInit) => {
    const path = new URL(input, "http://panel").pathname;
    if (path.endsWith("/access/preview")) {
      previews.push(String(init.body));
      return Response.json(JSON.parse(String(init.body)).requests.map(() => ({ status: "permitted" })));
    }
    if (path.endsWith("/settings/lifecycle")) {
      return Response.json({ uid: target.uid, resourceVersion: "12", fields: { suspend: false } });
    }
    if (!path.endsWith("/settings/networking") || init.method !== "GET") throw new Error("Unexpected request");
    reads++;
    if (reads === 2) await poll.pending;
    if (reads <= 2) return Response.json(section);
    await reopen.pending;
    return Response.json({ ...section, fields: { address: "192.0.2.1" }, controls: { address: field } });
  }));
  renderWithQuery(
    <ResourceTargetProvider target={target} access={{
      availableActions: ["settings.networking.view", "settings.networking.edit", "settings.lifecycle.view"],
      fullSettings: false, canWrite: false, canControl: false, canDelete: false,
      canConsole: false, isOwner: false, isCollaborator: false,
    }}>
      <SettingsTab name={target.name} ns={target.namespace} />
    </ResourceTargetProvider>,
    { client },
  );

  const hostname = await screen.findByRole("textbox", { name: "Hostname" });
  const address = screen.getByRole("textbox", { name: "Address" });
  fireEvent.change(hostname, { target: { value: "draft.example" } });
  fireEvent.change(address, { target: { value: "192.0.2.2" } });
  await waitFor(() => expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled());
  let refreshing!: Promise<void>;
  act(() => { refreshing = client.invalidateQueries({ queryKey: networking }); });
  await waitFor(() => expect(reads).toBe(2));
  expect(hostname).toBeVisible();
  expect(hostname).toHaveValue("draft.example");
  await act(async () => { poll.resume(); await refreshing; });
  expect(address).toHaveValue("192.0.2.2");

  await userEvent.click(screen.getByRole("tab", { name: "Lifecycle" }));
  // Another observer can keep a fresh-looking projection in the shared cache.
  client.setQueryData(networking, section);
  previews.length = 0;
  await userEvent.click(screen.getByRole("tab", { name: "Networking" }));
  await waitFor(() => expect(reads).toBe(3));
  expect(screen.queryByRole("textbox", { name: "Hostname" })).toBeNull();
  expect(screen.queryByDisplayValue("192.0.2.2")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  await act(async () => { reopen.resume(); });
  expect(await screen.findByRole("textbox", { name: "Address" })).toHaveValue("192.0.2.2");
  expect(screen.queryByRole("textbox", { name: "Hostname" })).toBeNull();
  expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
  await waitFor(() => expect(previews.join()).toContain("192.0.2.2"));
  expect(previews.join()).not.toContain("draft.example");
});

it("rechecks fields and credential controls on re-enable, including a target change while disabled", async () => {
  const client = createDashboardQueryClient();
  const other = { ...target, cluster: "us", uid: "other-uid" };
  const previous = { configured: true, canRemove: true, canReplace: true };
  const denied = { configured: false, canRemove: false, canReplace: false };
  let gate = pause();
  let reads = 0;
  const fetcher = vi.fn(async (input: string) => {
    const url = new URL(input, "http://panel");
    const uid = url.searchParams.get("expectedUid");
    const initial = ++reads <= 2;
    if (!initial) await gate.pending;
    if (url.pathname.endsWith(":tunnel-credentials")) return Response.json(initial ? previous : denied);
    return Response.json({ ...section, uid, fields: initial ? section.fields : { address: "192.0.2.3" } });
  });
  vi.stubGlobal("fetch", fetcher);
  const { result, rerender } = renderHook(({ server, enabled }) => ({
    settings: useTypedSettings(server, "networking", enabled),
    tunnel: useTunnelPresence(server, enabled),
  }), {
    initialProps: { server: target, enabled: true },
    wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
  await waitFor(() => expect(result.current.tunnel.status).toEqual(previous));
  await waitFor(() => expect(result.current.settings.data?.fields).toEqual(section.fields));
  for (const server of [target, other]) {
    const before = fetcher.mock.calls.length;
    rerender({ server: target, enabled: false });
    rerender({ server, enabled: false });
    client.setQueryData(resourceKey(server, "typed-settings", "networking"), { ...section, uid: server.uid });
    client.setQueryData(resourceKey(server, "tunnel-credential-presence"), previous);
    expect(fetcher).toHaveBeenCalledTimes(before);
    gate = pause();
    rerender({ server, enabled: true });
    expect(result.current.settings).toMatchObject({ loading: true, data: undefined });
    expect(result.current.tunnel).toMatchObject({ loading: true, status: undefined });
    await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(before + 2));
    for (const [input] of fetcher.mock.calls.slice(before)) {
      const url = new URL(input, "http://panel");
      expect(url.searchParams.get("expectedUid")).toBe(server.uid);
      expect(url.searchParams.get("cluster")).toBe(server.cluster);
    }
    await act(async () => { gate.resume(); });
    await waitFor(() => expect(result.current.tunnel.status).toEqual(denied));
    await waitFor(() => expect(result.current.settings.data?.fields).toEqual({ address: "192.0.2.3" }));
  }
});
