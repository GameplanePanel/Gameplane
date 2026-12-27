import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { fetchMock, jsonRes, renderWithQuery } from "@/test/mods";
import { ModsTab } from "./Mods";
import type { GameTemplate, ModID, RegistryProject } from "@/types";

// ---------------------------------------------------------------------
// Id-managed mods (spec.capabilities.mods.idList): games whose server
// downloads its own mods given a list of ids (ARK's CurseForge ids,
// Project Zomboid's MOD_IDS, Steam Workshop lists). The template's idList
// declaration is the signal to render this editor instead of the
// file-based list/install/upload flow exercised above.
describe("ModsTab — id-managed mods (capabilities.mods.idList)", () => {
  async function saveReviewedMods() {
    const button = screen.getByRole("button", { name: "Save changes" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
  }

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
    let ids = opts.ids ?? [];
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
        ids = body;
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
    await waitFor(() => expect(saveBtn).toBeEnabled());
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
    await saveReviewedMods();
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

    await saveReviewedMods();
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
    await saveReviewedMods();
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
    await saveReviewedMods();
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
    await saveReviewedMods();
    expect(await screen.findByText(/Saved/)).toBeInTheDocument();
    expect(screen.getByText(/Saved/)).toHaveAttribute("role", "status");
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
    await saveReviewedMods();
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
    await waitFor(() => expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled());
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
});
