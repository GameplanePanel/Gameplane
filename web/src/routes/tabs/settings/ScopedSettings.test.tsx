import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";

import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import { renderWithQuery } from "@/test/render";
import { SettingsTab } from "../Settings";

const target = { cluster: "eu", namespace: "games", name: "arena", uid: "reviewed-uid" };
const access = {
  fullSettings: false,
  availableActions: ["settings.networking.view", "settings.networking.edit"],
  canWrite: false,
  canControl: false,
  canDelete: false,
  canConsole: false,
  isOwner: false,
  isCollaborator: false,
};

function mount(returnedUID: string = target.uid, conflict = false, version = false) {
  const live = { uid: returnedUID, editable: true, tag: "java17" };
  const writes: Record<string, unknown>[] = [];
  const previews: {
    expectedUid: string;
    requests: { action: string; selector: { field: string }; value: unknown }[];
  }[] = [];
  const reads: string[] = [];
  const fetcher = vi.fn(async (path: string, init: RequestInit) => {
    const url = new URL(path, "http://panel");
    if (
      url.searchParams.get("cluster") !== target.cluster ||
      url.searchParams.get("namespace") !== target.namespace
    )
      throw new Error("wrong settings scope");
    if (url.pathname === "/servers/arena/access/preview") {
      const request = JSON.parse(String(init.body));
      previews.push(request);
      return Response.json(
        request.requests.map((r: { value: unknown }) => ({
          status: !live.editable || request.expectedUid !== live.uid || r.value === "denied.example" ? "denied" : "permitted",
        })),
      );
    }
    if (
      url.pathname !== "/servers/arena/settings/" + (version ? "version" : "networking") ||
      url.searchParams.get("expectedUid") !== target.uid
    )
      throw new Error("unexpected request " + url.pathname);
    if (init.method === "PUT") {
      writes.push(JSON.parse(String(init.body)));
      if (conflict) return new Response("server changed", { status: 409 });
    } else {
      reads.push(url.pathname);
    }
    if (version) return Response.json({
      uid: live.uid, resourceVersion: "23",
      fields: { version: "stable" },
      controls: { version: { kind: "string", editable: true, versionChoices: {
        versions: [{ id: "stable", displayName: "Stable", default: true }],
        customVersion: {
          selectionOnly: true, pattern: "^[0-9.]+$", images: [{ runtimeTag: live.tag }],
          loaders: [{ loader: "forge", displayName: "Forge" }, { loader: "fabric", displayName: "Fabric" }],
        },
      } } },
    });
    return Response.json({
      uid: live.uid,
      resourceVersion: "23",
      fields: { hostname: "current.example", address: "10.0.0.2" },
      controls: {
        hostname: { kind: "string", editable: true },
        address: { kind: "string", editable: false },
      },
    });
  });
  vi.stubGlobal("fetch", fetcher);
  const onDirtyChange = vi.fn();
  const {client, unmount} = renderWithQuery(
    <ResourceTargetProvider target={target} access={version ? {
      ...access, availableActions: ["settings.version.view", "settings.version.edit"],
    } : access}>
      <SettingsTab name={target.name} ns={target.namespace} onDirtyChange={onDirtyChange} />
    </ResourceTargetProvider>,
  );
  return { writes, previews, reads, live, client, onDirtyChange, unmount };
}

afterEach(() => vi.unstubAllGlobals());

it("resumes server refreshes after leaving a dirty settings tab", async () => {
  const {onDirtyChange, unmount} = mount();
  fireEvent.change(await screen.findByRole("textbox", {name:"Hostname"}), {target:{value:"unsaved.example"}});
  await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(true));
  unmount();
  expect(onDirtyChange).toHaveBeenLastCalledWith(false);
});

it("edits only the permitted field using the proposed value, selected UID and original version", async () => {
  const { writes, previews } = mount();
  const hostname = await screen.findByRole("textbox", { name: "Hostname" });
  expect(screen.getByRole("textbox", { name: "Address" })).toBeDisabled();
  expect(screen.queryByRole("tab", { name: "Security" })).not.toBeInTheDocument();
  const save = screen.getByRole("button", { name: "Save changes" });
  fireEvent.change(hostname, { target: { value: "denied.example" } });
  await waitFor(() => expect(previews.at(-1)?.requests[0]?.value).toBe("denied.example"));
  expect(save).toBeDisabled();
  fireEvent.change(hostname, { target: { value: "reviewed.example" } });
  await waitFor(() => expect(save).toBeEnabled());
  expect(previews.at(-1)).toMatchObject({
    expectedUid: target.uid,
    requests: [
      { action: "settings.networking.edit", selector: { field: "hostname" }, value: "reviewed.example" },
    ],
  });
  fireEvent.click(save);
  await waitFor(() =>
    expect(writes).toEqual([
      { uid: target.uid, resourceVersion: "23", fields: { hostname: "reviewed.example" } },
    ]),
  );
});

it("preserves an unsaved change on conflict and never retries it against a new version", async () => {
  const { writes, reads } = mount(target.uid, true);
  fireEvent.change(await screen.findByRole("textbox", { name: "Hostname" }), {
    target: { value: "changed.example" },
  });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  expect(await screen.findByRole("alert")).toHaveTextContent("This server changed");
  expect(screen.getByRole("textbox", { name: "Hostname" })).toHaveValue("changed.example");
  fireEvent.click(screen.getByRole("button", { name: "Discard" }));
  await waitFor(() => expect(reads.length).toBeGreaterThan(1));
  expect(writes).toHaveLength(1);
  expect(screen.getByRole("textbox", { name: "Hostname" })).toHaveValue("current.example");
});

it("hides field values when the selected workload has been replaced", async () => {
  const { writes, previews } = mount("replacement-uid");
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  expect(previews).toHaveLength(0);
  expect(writes).toHaveLength(0);
});

it("rechecks the same hostname draft after revocation and recovery and discards its editor when the target UID changes",async()=>{
  const {client,live,previews,writes}=mount();
  const hostname=await screen.findByRole("textbox",{name:"Hostname"});
  fireEvent.change(hostname,{target:{value:"staging.example"}});
  const save=screen.getByRole("button",{name:"Save changes"});
  await waitFor(()=>expect(save).toBeEnabled());
  live.editable=false;
  const refreshDecisions=()=>act(async()=>{
    await client.invalidateQueries({queryKey:resourceKey(target,"decisions")});
  });
  await refreshDecisions();
  await waitFor(()=>expect(save).toBeDisabled());
  expect(hostname).toHaveValue("staging.example");
  fireEvent.click(save);
  expect(writes).toHaveLength(0);
  live.editable=true;
  await refreshDecisions();
  await waitFor(()=>expect(save).toBeEnabled());
  expect(previews.at(-1)).toMatchObject({expectedUid:target.uid,requests:[{selector:{field:"hostname"},value:"staging.example"}]});
  live.uid="replacement-server";
  await act(async()=>{
    await client.invalidateQueries({queryKey:resourceKey(target,"typed-settings","networking")});
  });
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("textbox",{name:"Hostname"})).toBeNull();
  expect(screen.queryByRole("button",{name:"Save changes"})).toBeNull();
  expect(writes).toHaveLength(0);
});

it("previews and saves the combined custom version and loader on the selected server", async () => {
  const { client, writes, previews, live } = mount(target.uid, false, true);
  expect(await screen.findByRole("radio", { name: /Stable/ })).toBeChecked();
  const save = screen.getByRole("button", { name: "Save changes" });
  await userEvent.click(screen.getByRole("radio", { name: /Custom version/ }));
  expect(save).toBeDisabled();
  const version = screen.getByLabelText("Version");
  fireEvent.change(version, { target: { value: "invalid" } });
  expect(save).toBeDisabled();
  expect(previews).toHaveLength(0);
  fireEvent.change(version, { target: { value: "1.19" } });
  fireEvent.change(screen.getByLabelText("Loader"), { target: { value: "fabric" } });
  expect(screen.getByText(/on image java17/)).toBeVisible();
  await waitFor(() => expect(save).toBeEnabled());
  expect(previews.at(-1)).toMatchObject({ expectedUid: target.uid, requests: [{
    action: "settings.version.edit", selector: { field: "version" }, value: "1.19+fabric",
  }] });
  const refresh = () => act(async () => {
    await client.invalidateQueries({ queryKey: resourceKey(target, "decisions") });
  });
  live.editable = false;
  await refresh();
  await waitFor(() => expect(save).toBeDisabled());
  expect(version).toHaveValue("1.19");
  expect(writes).toHaveLength(0);
  live.editable = true;
  await refresh();
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  // The current version is not comparable, so the change must be confirmed.
  // This user cannot create backups, so the dialog asks for the acknowledgement.
  const dialog = await screen.findByRole("dialog");
  expect(writes).toHaveLength(0);
  await userEvent.click(within(dialog).getByRole("checkbox", { name: "I understand this can break the world" }));
  await userEvent.click(within(dialog).getByRole("button", { name: "Change without a backup" }));
  await waitFor(() => expect(writes).toEqual([
    { uid: target.uid, resourceVersion: "23", fields: { version: "1.19+fabric" } },
  ]));
});

it("does not reinterpret a version draft when the template changes its runtime", async () => {
  const { client, writes, live } = mount(target.uid, false, true);
  await userEvent.click(await screen.findByRole("radio", { name: /Custom version/ }));
  fireEvent.change(screen.getByLabelText("Version"), { target: { value: "1.19" } });
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  live.tag = "java21";
  await act(async () => {
    await client.invalidateQueries({ queryKey: resourceKey(target, "typed-settings", "version") });
  });
  expect(await screen.findByRole("alert")).toHaveTextContent("Discard your edits");
  expect(save).toBeDisabled();
  fireEvent.click(save);
  expect(writes).toHaveLength(0);
});
