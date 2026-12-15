import { http, HttpResponse } from "msw";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { resourceKey, ResourceTargetProvider } from "@/lib/resourceTarget";
import { makeTemplate } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { ModsTab } from "./Mods";

const target = { cluster: "west", namespace: "games", name: "example", uid: "server-uid" };
const list = "/servers/example/mods/ids";
const preview = "/servers/example/access/preview";
const registry = { providers: [{ provider: "modrinth" as const }] };
const read = ["content.view", "content.browse"];
const edit = [...read, "content.install", "content.remove"];

function tab(availableActions?: string[], ids = true) {
  const mods = ids ? { idList: { env: "IDS" }, registry } : { path: "mods", registry };
  return <ResourceTargetProvider target={target}
    access={{ availableActions, canWrite: true, canControl: true, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false }}>
    <ModsTab name={target.name} ns={target.namespace} tmpl={makeTemplate({ spec: { capabilities: { mods } } })} />
  </ResourceTargetProvider>;
}

function selection(id: string, tag?: string) {
  return HttpResponse.json([{ id }], { headers: tag ? { ETag: tag } : {} });
}

function allowEdits() {
  return http.post(preview, async ({ request }) => {
    const body = await request.json() as { expectedUid: string; requests: { action: string }[] };
    expect(body.expectedUid).toBe(target.uid);
    return HttpResponse.json(body.requests.map(() => ({ status: "permitted" })));
  });
}

async function addDraft() {
  fireEvent.change(await screen.findByPlaceholderText(/paste a .*mod id/i), { target: { value: "draft" } });
  fireEvent.click(screen.getByRole("button", { name: "Add" }));
  const save = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(save).toBeEnabled());
  return save;
}

describe("Mod permissions and revision checks", () => {
  it.each([true, false])("keeps browse-only access separate from installed content (ID list %s)", async (ids) => {
    const installed = vi.fn();
    server.use(
      http.get(list, () => { installed(); return selection("private"); }),
      http.get("/servers/example/mods", () => { installed(); return HttpResponse.json([]); }),
      http.get("/servers/example/mods/registry/providers", () => HttpResponse.json([{ provider: "modrinth", available: true }])),
      http.get("/servers/example/mods/registry/search", () => HttpResponse.json([{ id: "public", title: "Public mod", provider: "modrinth" }])),
    );
    renderWithQuery(tab(["content.browse"], ids));
    expect(await screen.findByText("Public mod")).toBeVisible();
    expect(installed).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: /install|save changes|remove|^add$/i })).toBeNull();
  });

  it.each([true, false])("withdraws installed data when the action projection disappears (ID list %s)", async (ids) => {
    server.use(
      http.get(list, () => selection("existing", '"v1"')),
      http.get("/servers/example/mods", () => HttpResponse.json([{ name: "existing", size: 1 }])),
    );
    const { client, rerender } = renderWithQuery(tab(edit, ids));
    expect(await screen.findByText("existing")).toBeVisible();
    rerender(<QueryClientProvider client={client}>{tab(undefined, ids)}</QueryClientProvider>);
    expect(screen.queryByText("existing")).toBeNull();
    expect(screen.queryByRole("button", { name: /save changes|remove|^add$|install/i })).toBeNull();
  });

  it("removes installed file names from both the list and an open dialog on a denied refresh", async () => {
    let denied = false;
    server.use(http.get("/servers/example/mods", () => denied
      ? new HttpResponse(null, { status: 403 }) : HttpResponse.json([{ name: "restricted.jar", size: 1 }])));
    const { client } = renderWithQuery(tab(edit, false));
    fireEvent.click(await screen.findByRole("button", { name: "Remove restricted.jar" }));
    const confirmation = await screen.findByRole("alertdialog");
    expect(confirmation).toHaveTextContent("restricted.jar");
    denied = true;
    await act(async () => { await client.refetchQueries({ queryKey: resourceKey(target, "mods") }); });
    await screen.findByText("Couldn’t load mods");
    await waitFor(() => expect(confirmation).not.toBeInTheDocument());
    expect(screen.queryByText(/restricted\.jar/)).toBeNull();
    expect(screen.queryByRole("button", { name: /remove|check updates|install/i })).toBeNull();
  });

  it.each([undefined, "*", 'W/"weak"'])("requires a strong revision before editing an ID list (%s)", async (tag) => {
    server.use(http.get(list, () => selection("existing", tag)), allowEdits());
    renderWithQuery(tab(edit));
    expect(await screen.findByText("existing")).toBeVisible();
    expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
  });

  it("retains only the current draft on a refresh and discards to the newer list", async () => {
    let revised = false;
    server.use(http.get(list, () => revised ? selection("newer", '"v2"') : selection("existing", '"v1"')), allowEdits());
    const { client } = renderWithQuery(tab(edit));
    await screen.findByText("existing");
    const save = await addDraft();
    const refresh = () => client.refetchQueries({ queryKey: resourceKey(target, "mod-ids") });
    await act(refresh);
    expect(screen.getByText("draft")).toBeInTheDocument();
    expect(save).toBeEnabled();
    revised = true;
    await act(refresh);
    expect(await screen.findByText(/mod list changed/i)).toBeVisible();
    expect(save).toBeDisabled();
    expect(screen.getByText("draft")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    expect(screen.getByText("newer")).toBeVisible();
    expect(screen.queryByText("existing")).toBeNull();
    expect(screen.queryByText("draft")).toBeNull();
  });

  it("submits the reviewed revision and keeps local edits after a precondition failure", async () => {
    const writes: string[][] = [];
    server.use(
      http.get(list, () => writes.length ? selection("replacement", '"v2"') : selection("existing", '"v1"')),
      allowEdits(),
      http.put(list, ({ request }) => {
        writes.push(["If-Match", "X-Gameplane-Server-UID"].map(key => request.headers.get(key) ?? ""));
        return new HttpResponse(null, { status: 412 });
      }),
    );
    renderWithQuery(tab(edit));
    await screen.findByText("existing");
    const save = await addDraft();
    fireEvent.click(save);
    await screen.findByText(/mod list changed/i);
    expect(writes).toEqual([['"v1"', target.uid]]);
    expect(screen.getByText("draft")).toBeInTheDocument();
    expect(save).toBeDisabled();
    const discard = screen.getByRole("button", { name: "Discard" });
    await waitFor(() => expect(discard).toBeEnabled());
    fireEvent.click(discard);
    expect(await screen.findByText("replacement")).toBeVisible();
  });

  it("blocks an added ID without browse but still allows removing an existing one", async () => {
    server.use(http.get(list, () => selection("existing", '"v1"')), allowEdits());
    const { client, rerender } = renderWithQuery(tab(edit));
    await screen.findByText("existing");
    const save = await addDraft();
    rerender(<QueryClientProvider client={client}>{tab(["content.view", "content.install", "content.remove"])}</QueryClientProvider>);
    expect(save).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(save).toBeEnabled());
  });

  it("withdraws a retained draft and cached IDs after a denied read", async () => {
    let denied = false;
    server.use(http.get(list, () => denied ? new HttpResponse(null, { status: 403 }) : selection("private", '"v1"')), allowEdits());
    const { client } = renderWithQuery(tab(edit));
    await screen.findByText("private");
    await addDraft();
    denied = true;
    await act(async () => { await client.refetchQueries({ queryKey: resourceKey(target, "mod-ids") }); });
    await screen.findByText("Couldn’t load mods");
    expect(screen.queryByText("private")).toBeNull();
    expect(screen.queryByText("draft")).toBeNull();
  });

  it("previews the whole proposed ID list for each changed operation and refuses a partial grant", async () => {
    const requests: object[] = [];
    server.use(
      http.get(list, () => selection("existing", '"v1"')),
      http.post(preview, async ({ request }) => {
        const body = await request.json() as { requests: { action: string; value: unknown }[] };
        requests.push(...body.requests);
        return HttpResponse.json(body.requests.map(r => ({ status: r.action === "content.remove" ? "denied" : "permitted" })));
      }),
    );
    renderWithQuery(tab(edit));
    await screen.findByText("existing");
    const save = await addDraft();
    fireEvent.click(screen.getAllByRole("button", { name: "Remove" })[0]);
    await waitFor(() => expect(requests).toEqual(expect.arrayContaining([
      expect.objectContaining({ action: "content.install", value: [{ id: "draft" }] }),
      expect.objectContaining({ action: "content.remove", value: [{ id: "draft" }] }),
    ])));
    expect(save).toBeDisabled();
  });
});
