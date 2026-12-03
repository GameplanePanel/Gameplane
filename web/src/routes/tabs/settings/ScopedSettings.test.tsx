import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { ResourceTargetProvider } from "@/lib/resourceTarget";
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

function mount(returnedUID: string = target.uid, conflict = false) {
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
          status: r.value === "denied.example" ? "denied" : "permitted",
        })),
      );
    }
    if (
      url.pathname !== "/servers/arena/settings/networking" ||
      url.searchParams.get("expectedUid") !== target.uid
    )
      throw new Error("unexpected request " + url.pathname);
    if (init.method === "PUT") {
      writes.push(JSON.parse(String(init.body)));
      if (conflict) return new Response("server changed", { status: 409 });
    } else {
      reads.push(url.pathname);
    }
    return Response.json({
      uid: returnedUID,
      resourceVersion: "23",
      fields: { hostname: "current.example", address: "10.0.0.2" },
      controls: {
        hostname: { kind: "string", editable: true },
        address: { kind: "string", editable: false },
      },
    });
  });
  vi.stubGlobal("fetch", fetcher);
  renderWithQuery(
    <ResourceTargetProvider target={target} access={access}>
      <SettingsTab name={target.name} ns={target.namespace} />
    </ResourceTargetProvider>,
  );
  return { writes, previews, reads };
}

afterEach(() => vi.unstubAllGlobals());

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
