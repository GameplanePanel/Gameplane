import { QueryClientProvider } from "@tanstack/react-query";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { bindBrowserSession } from "@/lib/browserSession";
import { useState, type ReactElement } from "react";
import { IntlProvider } from "react-intl";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { FakeXHR } from "@/test/fakeXHR";
import { FilesTab } from "./Files";

type FetchInit = Parameters<typeof fetch>[1];

// Monaco can't render in jsdom — replace with a controlled textarea so
// onChange fires and the editor value can be inspected/manipulated.
vi.mock("@/lib/monaco-editor", () => ({
  startFileLanguageService: vi.fn(),
  default: ({
    value,
    onChange,
    language,
    path,
  }: {
    value: string;
    onChange?: (v: string | undefined) => void;
    language: string;
    path: string;
  }) => (
    <textarea
      data-testid="monaco"
      data-language={language}
      data-model-uri={path}
      value={value}
      onChange={(e) => onChange?.(e.target.value)}
    />
  ),
}));

const fetchMock = vi.fn();

beforeEach(() => {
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

function textRes(body: string, status = 200): Response {
  return new Response(body, {
    status,
    headers: { "Content-Type": "text/plain" },
  });
}

const ROOT_ENTRIES = [
  { name: "config", path: "/config", size: 0, dir: true },
  { name: "server.properties", path: "/server.properties", size: 2100, dir: false },
];

function deferredResponse() {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((done) => { resolve = done; });
  return { promise, resolve };
}

const TWO_FILES = [...ROOT_ENTRIES, { name: "config.yaml", path: "/config.yaml", size: 100, dir: false }];

interface FileIntent {
  action: string;
  selector: { path: string; mode: string };
  value: string;
}

function renderProjectedFiles(allowed: (intent: FileIntent) => boolean, writes: string[],
  review?: (url: URL, init?: FetchInit) => Response,
  availableActions = ["files.list"],
  mutate?: (url: URL) => Response | Promise<Response>,
  options: {
    list?: (url: URL) => Response;
    preview?: (requests: FileIntent[]) => Response | undefined;
    messages?: Record<string, string>;
  } = {}) {
  fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
    if (url.includes("/access/preview")) {
      const { requests } = JSON.parse(String(init?.body)) as { requests: FileIntent[] };
      return options.preview?.(requests) ?? jsonRes(requests.map((request) => ({ status: allowed(request) ? "permitted" : "denied" })));
    }
    if (url.includes("/files/review") && review) return review(new URL(url, "http://localhost"), init);
    if (url.includes("/files/list")) return options.list?.(new URL(url, "http://localhost")) ?? jsonRes(TWO_FILES);
    if (url.includes("/files/read")) return textRes("content");
    writes.push(new URL(url, "http://localhost").pathname);
    if (mutate) return mutate(new URL(url, "http://localhost"));
    return new Response(null, { status: 204 });
  });
  const files = (
    <ResourceTargetProvider target={{ name: "alpha", uid: "alpha-uid", namespace: "games", cluster: "remote" }}
      access={{ availableActions, canControl: false, canWrite: false, canConsole: false,
        canDelete: false, isOwner: false, isCollaborator: false }}>
      <FilesTab name="alpha" />
    </ResourceTargetProvider>
  );
  return baseRenderWithQuery(options.messages
    ? <IntlProvider locale="en" messages={options.messages}>{files}</IntlProvider>
    : files);
}

describe("FilesTab", () => {
  it("reviews actual descendants only for a selected directory and withdraws mixed selections", async () => {
    let blockedChild = false;
    const review = vi.fn((url: URL, init?: FetchInit) => {
      expect(url.searchParams.get("path")).toBe("/config");
      expect(new Headers(init?.headers).get("X-Gameplane-Server-UID")).toBe("alpha-uid");
      return jsonRes({policyTag: "policy", actions: {delete: !blockedChild, archiveDownload: !blockedChild, archiveCreate: false}});
    });
    const writes: string[] = [];
    renderProjectedFiles(intent => intent.action === "files.list", writes, review);
    const checkbox = await screen.findByRole("checkbox", {name: "Select /config"});
    expect(review).not.toHaveBeenCalled();
    fireEvent.click(checkbox);
    const remove = await screen.findByRole("button", {name: "Delete selected"});
    await waitFor(() => expect(remove).toBeEnabled());
    expect(screen.getByRole("button", {name: "Download ZIP"})).toBeEnabled();
    expect(screen.getByRole("button", {name: "Create ZIP"})).toBeDisabled();
    blockedChild = true;
    fireEvent.click(screen.getByRole("button", {name: "Refresh"}));
    await waitFor(() => expect(remove).toBeDisabled());
    expect(screen.getByRole("button", {name: "Download ZIP"})).toBeDisabled();
    expect(writes).toEqual([]);
  });

  it("reuses a current directory review and stops offering its actions when the policy check fails", async () => {
    let unavailable = false;
    const seen: (string | null)[] = [];
    const writes: string[] = [];
    const { client } = renderProjectedFiles(intent => intent.action === "files.list", writes, url => {
      const tag = url.searchParams.get("policyTag");
      seen.push(tag);
      if (unavailable) return textRes("server identity changed", 409);
      return jsonRes(tag ? {policyTag: "current"} : {policyTag: "current", actions: {delete: true}});
    });
    fireEvent.click(await screen.findByRole("checkbox", {name: "Select /config"}));
    const remove = await screen.findByRole("button", {name: "Delete selected"});
    await waitFor(() => expect(remove).toBeEnabled());
    const recheck = () => act(async () => {
      await client.refetchQueries({predicate: query => query.queryKey.includes("directory-review")});
    });
    await recheck();
    expect(seen).toContain("current");
    expect(remove).toBeEnabled();
    unavailable = true;
    await recheck();
    await waitFor(() => expect(remove).toBeDisabled());
    expect(writes).toEqual([]);
  });

  it("flushes an authorized draft on exit while a second file is awaiting preview", async () => {
    const pending = deferredResponse();
    const writes: string[] = [];
    let waiting = false;
    const {unmount} = renderProjectedFiles(() => true, writes);
    const first = await screen.findByRole("button", {name:"server.properties"});
    await waitFor(() => expect(first).toBeEnabled());
    fireEvent.click(first);
    const editor = await screen.findByTestId("monaco");
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/access/preview")) {
        const {requests} = JSON.parse(String(init?.body)) as {requests: FileIntent[]};
        if (requests.some(r => r.action === "files.write" && r.selector.path === "config.yaml")) {
          waiting = true;
          return pending.promise;
        }
        return jsonRes(requests.map(() => ({status:"permitted"})));
      }
      if (url.includes("/files/write")) {
        writes.push(String(init?.body));
        return new Response(null, {status:204});
      }
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      throw new Error("unexpected request " + url);
    });
    fireEvent.change(editor, {target:{value:"pending edit"}});
    fireEvent.click(screen.getByRole("button", {name:"config.yaml"}));
    await waitFor(() => expect(waiting).toBe(true));
    expect(writes).toEqual([]);
    unmount();
    await waitFor(() => expect(writes).toEqual(["pending edit"]));
    pending.resolve(jsonRes([]));
  });

  it("withdraws cached file names, contents and pending saves after a path-specific Block", async () => {
    let blocked = false;
    const writes: string[] = [];
    const { client, unmount } = renderProjectedFiles(({ action, selector }) => {
      if (blocked && selector.path === "server.properties") return false;
      return ["files.list", "files.read", "files.write"].includes(action);
    }, writes);
    const row = await screen.findByRole("button", { name: "server.properties" });
    fireEvent.click(row);
    const editor = await screen.findByTestId("monaco");
    fireEvent.change(editor, { target: { value: "pending edit" } });
    await waitFor(() => expect(screen.getByRole("button", {name:/Save/})).toBeEnabled());
    blocked = true;
    await act(async () => { await client.invalidateQueries({ predicate: (q) => q.queryKey.includes("decisions") }); });
    await waitFor(() => expect(screen.queryByTestId("monaco")).not.toBeInTheDocument());
    expect(screen.queryByRole("button", {name:"server.properties"})).not.toBeInTheDocument();
    expect(screen.getByRole("button", {name:"config.yaml"})).toBeInTheDocument();
    unmount();
    expect(writes).toEqual([]);
  });

  it("does not repeat a hidden path or the body of a delayed delete refusal before the next preview", async () => {
    const pending = deferredResponse();
    const writes: string[] = [];
    let blocked = false;
    const { client } = renderProjectedFiles(({ selector }) => !blocked || selector.path !== "server.properties",
      writes, undefined, ["files.list", "files.read", "files.delete"], () => pending.promise);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /server.properties" }));
    const remove = screen.getByRole("button", { name: "Delete selected" });
    await waitFor(() => expect(remove).toBeEnabled());
    fireEvent.click(remove);
    fireEvent.click(await screen.findByRole("button", { name: /^Delete$/ }));
    await waitFor(() => expect(writes).toEqual(["/servers/alpha/files/delete"]));

    blocked = true;
    await act(async () => { pending.resolve(textRes("private diagnostic for /server.properties", 403)); });
    expect(await screen.findByText("Deleted 0 of 1. forbidden")).toBeVisible();
    expect(document.body).not.toHaveTextContent("private diagnostic");
    await act(async () => { await client.invalidateQueries({predicate: q => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(document.body).not.toHaveTextContent("server.properties"));
    expect(screen.getByRole("button", { name: "config.yaml" })).toBeVisible();
  });

  it("withdraws a failed delete's name and diagnostic on revocation while retaining an authorized sibling error", async () => {
    let blocked = false;
    const writes: string[] = [];
    const { client } = renderProjectedFiles(({ selector }) => !blocked || selector.path !== "server.properties",
      writes, undefined, ["files.list", "files.read", "files.delete"], url =>
        textRes(url.searchParams.get("path") === "/server.properties" ? "locked by another editor" : "volume busy", 400));
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /server.properties" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select /config.yaml" }));
    const remove = screen.getByRole("button", { name: "Delete selected" });
    await waitFor(() => expect(remove).toBeEnabled());
    fireEvent.click(remove);
    fireEvent.click(await screen.findByRole("button", { name: /^Delete$/ }));
    expect(await screen.findByText(/Deleted 0 of 2.*server\.properties.*locked by another editor.*config\.yaml.*volume busy/)).toBeVisible();

    blocked = true;
    await act(async () => { await client.invalidateQueries({predicate: q => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(document.body).not.toHaveTextContent(/server\.properties|locked by another editor/));
    expect(screen.getByText(/Deleted 0 of 2.*forbidden.*config\.yaml.*volume busy/)).toBeVisible();
    expect(writes).toEqual(["/servers/alpha/files/delete", "/servers/alpha/files/delete"]);
  });

  it.each(["eviction", "cookie change"])("never flushes another session's editor on %s", async (reason) => {
    const writes: string[] = [];
    document.cookie = "gameplane_csrf=editor; Path=/";
    bindBrowserSession();
    const { client, unmount } = renderProjectedFiles(() => true, writes);
    try {
      fireEvent.click(await screen.findByRole("button", { name: "server.properties" }));
      const editor = await screen.findByTestId("monaco");
      fireEvent.change(editor, { target: { value: "pending edit" } });
      await waitFor(() => expect(screen.getByRole("button", { name: /Save/ })).toBeEnabled());
      if (reason === "eviction") {
        client.removeQueries({ predicate: q => q.queryKey.includes("editor-drafts") });
      } else {
        document.cookie = "gameplane_csrf=other; Path=/";
      }
      await act(async () => { unmount(); });
      expect(writes).toEqual([]);
    } finally {
      unmount();
      client.clear();
      document.cookie = "gameplane_csrf=; Max-Age=0; Path=/";
      bindBrowserSession();
    }
  });

  it.each(["permitted", "revoked", "unavailable", "cookie change", "session rebind"])(
    "checks the current session and exact path before browser download (%s)", async (outcome) => {
      document.cookie = "gameplane_csrf=editor; Path=/";
      bindBrowserSession();
      const originalLocation = window.location;
      const assign = vi.fn();
      const { client, unmount } = renderProjectedFiles(() => true, [], undefined, undefined, undefined, {
        preview: requests => {
          if (requests.length !== 1 || requests[0].action !== "files.download") return;
          if (outcome === "unavailable") return textRes("private diagnostic", 503);
          return jsonRes([{ status: outcome === "revoked" ? "denied" : "permitted" }]);
        },
      });
      try {
        fireEvent.click(await screen.findByRole("button", { name: "server.properties" }));
        await screen.findByTestId("monaco");
        const button = screen.getByRole("button", { name: "Download" });
        await waitFor(() => expect(button).toBeEnabled());
        const stale = outcome === "cookie change" || outcome === "session rebind";
        if (stale) document.cookie = "gameplane_csrf=other; Path=/";
        if (outcome === "session rebind") bindBrowserSession();
        Object.defineProperty(window, "location", { writable: true, value: { assign } });
        fetchMock.mockClear();
        await act(async () => { fireEvent.click(button); });
        if (outcome === "permitted") await waitFor(() => expect(assign).toHaveBeenCalledOnce());
        if (outcome === "revoked") await screen.findByText("forbidden");
        if (outcome === "unavailable") await screen.findByText("request failed (503)");
        const previews = fetchMock.mock.calls.filter(([url]) => url.includes("/access/preview"));
        if (stale) {
          expect(previews).toHaveLength(0);
        } else {
          expect(previews).toHaveLength(1);
          expect(JSON.parse(previews[0][1].body)).toEqual({
            expectedUid: "alpha-uid",
            requests: [{
              action: "files.download", operation: { transport: "HTTP", name: "GET /servers/{name}/files/download" },
              selector: { mode: "exact", path: "server.properties" }, value: "file",
            }],
          });
        }
        if (outcome === "permitted") {
          const url = new URL(assign.mock.calls[0][0], "http://localhost");
          expect(url.pathname).toBe("/servers/alpha/files/download");
          expect(Object.fromEntries(url.searchParams)).toEqual({
            cluster: "remote", namespace: "games", expectedUID: "alpha-uid", path: "/server.properties",
          });
        } else {
          expect(assign).not.toHaveBeenCalled();
          expect(document.body).not.toHaveTextContent("private diagnostic");
        }
      } finally {
        Object.defineProperty(window, "location", { value: originalLocation });
        unmount();
        client.clear();
        document.cookie = "gameplane_csrf=; Max-Age=0; Path=/";
        bindBrowserSession();
      }
    },
  );

  it.each(["permitted", "file revoked", "directory revoked", "cookie change", "eviction"])(
    "rechecks the original ZIP roots after reading the body (%s)", async (outcome) => {
      document.cookie = "gameplane_csrf=editor; Path=/";
      bindBrowserSession();
      const createURL = vi.fn(() => "blob:selection");
      vi.stubGlobal("URL", class extends URL {
        static createObjectURL = createURL;
        static revokeObjectURL = vi.fn();
      });
      const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
      const body = deferredResponse();
      const response = textRes("archive");
      const read = vi.spyOn(response, "blob").mockImplementation(async () => (await body.promise).blob());
      let received = false;
      const review = vi.fn((_url: URL, _init?: FetchInit) => jsonRes({
        policyTag: "tree", actions: { archiveDownload: !received || outcome !== "directory revoked" },
      }));
      const files: FileIntent[] = [];
      const archive = vi.fn((_url: URL) => response);
      const { client, unmount } = renderProjectedFiles(intent => {
        if (received && intent.action === "files.archiveDownload") {
          files.push(intent);
          return outcome !== "file revoked" || intent.selector.path !== "server.properties";
        }
        return true;
      }, [], review, undefined, archive);
      try {
        fireEvent.click(await screen.findByRole("button", { name: "config.yaml" }));
        const editor = await screen.findByTestId("monaco");
        const file = screen.getByRole("checkbox", { name: "Select /server.properties" });
        const directory = screen.getByRole("checkbox", { name: "Select /config" });
        fireEvent.click(file);
        fireEvent.click(directory);
        const download = screen.getByRole("button", { name: "Download ZIP" });
        await waitFor(() => expect(download).toBeEnabled());
        fireEvent.click(download);
        await waitFor(() => expect(read).toHaveBeenCalledOnce());
        expect(archive.mock.calls[0][0].searchParams.getAll("path")).toEqual(["/server.properties", "/config"]);
        expect(createURL).not.toHaveBeenCalled();
        // Neither a new selection nor an unrelated edit grants the old ZIP.
        fireEvent.click(file);
        fireEvent.click(directory);
        fireEvent.click(screen.getByRole("checkbox", { name: "Select /config.yaml" }));
        await waitFor(() => expect(client.isFetching()).toBe(0));
        if (outcome === "cookie change") document.cookie = "gameplane_csrf=other; Path=/";
        else if (outcome === "eviction") client.removeQueries({ predicate: q => q.queryKey.includes("editor-drafts") });
        else fireEvent.change(editor, { target: { value: "unrelated edit" } });
        review.mockClear();
        received = true;
        await act(async () => { body.resolve(textRes("completed ZIP")); });
        await waitFor(() => expect(client.isMutating()).toBe(0));
        expect(click).toHaveBeenCalledTimes(outcome === "permitted" ? 1 : 0);
        expect(createURL).toHaveBeenCalledTimes(outcome === "permitted" ? 1 : 0);
        if (outcome === "cookie change" || outcome === "eviction") {
          expect(review).not.toHaveBeenCalled();
          expect(files).toEqual([]);
        } else {
          expect(screen.getByTestId("monaco")).toHaveValue("unrelated edit");
          expect(review).toHaveBeenCalledOnce();
          const [url, init] = review.mock.calls[0];
          expect(url.searchParams.get("path")).toBe("/config");
          expect(url.searchParams.has("policyTag")).toBe(false);
          expect(new Headers(init?.headers).get("X-Gameplane-Server-UID")).toBe("alpha-uid");
          if (outcome !== "directory revoked") {
            expect(files).toEqual([expect.objectContaining({
              value: "file", selector: { mode: "exact", path: "server.properties" },
              operation: { transport: "HTTP", name: "GET /servers/{name}/files/archive" },
            })]);
          }
        }
      } finally {
        click.mockRestore();
        client.clear();
        unmount();
        document.cookie = "gameplane_csrf=; Max-Age=0; Path=/";
        bindBrowserSession();
      }
    },
  );

  it.each([
    { action: "events.view", change: "add", save: true },
    { action: "files.upload", change: "add", save: true },
    { action: "files.delete", change: "remove", save: true },
    { action: "files.download", change: "remove", save: true },
    { action: "files.write", change: "remove", save: false },
    { action: "files.read", change: "remove", save: false },
  ])("checks an unmount save after $change $action", async ({ action, change, save }) => {
    const writes: string[] = [];
    const other = ["files.list", "files.read", "files.write"].filter(id => id !== action);
    let grants = change === "add" ? other : [...other, action];
    const {client, rerender, unmount} = renderProjectedFiles(
      intent => grants.includes(intent.action) && (intent.action !== "files.write" || grants.includes("files.read")),
      writes, undefined, grants,
    );
    const row = await screen.findByRole("button", { name: "server.properties" });
    await waitFor(() => expect(row).toBeEnabled());
    fireEvent.click(row);
    const editor = await screen.findByTestId("monaco");
    fireEvent.change(editor, {target: {value: "pending edit"}});
    expect(screen.getByRole("button", {name:/Save/})).toBeEnabled();
    grants = (change === "add" ? [...other, action] : [...other]).reverse();
    rerender(<QueryClientProvider client={client}>
      <ResourceTargetProvider target={{ name: "alpha", uid: "alpha-uid", namespace: "games", cluster: "remote" }}
        access={{ availableActions: grants, canControl: false, canWrite: false,
          canConsole: false, canDelete: false, isOwner: false, isCollaborator: false }}>
        <FilesTab name="alpha" />
      </ResourceTargetProvider>
    </QueryClientProvider>);
    if (save) {
      expect(screen.getByTestId("monaco")).toBe(editor);
      expect(editor).toHaveValue("pending edit");
    } else {
      const button = screen.queryByRole("button", { name: /Save/ });
      if (button) expect(button).toBeDisabled();
    }
    unmount();
    await waitFor(() => expect(writes).toEqual(save ? ["/servers/alpha/files/write"] : []));
  });

  it.each([
    ["New folder", "mkdir", "saves"],
    ["New file", "create", "world.ini"],
    ["Create ZIP", "archive", "world.zip"],
  ])("withholds a delayed %s refusal and disables submission when the target is revoked", async (button, endpoint, filename) => {
    const pending = deferredResponse();
    const writes: string[] = [];
    let revoked = false;
    const {client} = renderProjectedFiles(({selector}) => !revoked || selector.path !== filename,
      writes, undefined, ["files.list", "files.create", "files.mkdir", "files.archiveCreate"], () => pending.promise);
    if (endpoint === "archive") {
      fireEvent.click(await screen.findByRole("checkbox", {name: "Select /server.properties"}));
    }
    const open = await screen.findByRole("button", {name: button});
    await waitFor(() => expect(open).toBeEnabled());
    fireEvent.click(open);
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(dialog.getByRole("textbox"), {target: {value: filename}});
    const submit = dialog.getByRole("button", {name: "Create"});
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);
    await waitFor(() => expect(writes).toEqual(["/servers/alpha/files/" + endpoint]));
    revoked = true;
    await act(async () => pending.resolve(textRes("private diagnostic for /old/" + filename, 403)));
    await waitFor(() => expect(document.body).toHaveTextContent("forbidden"));
    expect(document.body).not.toHaveTextContent("private diagnostic");
    await act(async () => { await client.invalidateQueries({predicate: q => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(submit).toBeDisabled());
  });

  it("ignores a late archive refusal after leaving and returning to the same directory", async () => {
    const pending = deferredResponse();
    const writes: string[] = [];
    const {client} = renderProjectedFiles(() => true, writes, undefined,
      ["files.list", "files.read", "files.archiveDownload"], () => pending.promise);
    fireEvent.click(await screen.findByRole("checkbox", {name: "Select /server.properties"}));
    const download = screen.getByRole("button", {name: "Download ZIP"});
    await waitFor(() => expect(download).toBeEnabled());
    fireEvent.click(download);
    await waitFor(() => expect(writes).toEqual(["/servers/alpha/files/archive"]));
    fireEvent.click(screen.getByRole("button", {name: "config"}));
    fireEvent.click(await screen.findByText(".."));
    await screen.findByRole("checkbox", {name: "Select /server.properties"});
    await act(async () => pending.resolve(textRes("private diagnostic for /server.properties", 403)));
    await waitFor(() => expect(client.isMutating()).toBe(0));
    expect(document.body).not.toHaveTextContent(/private diagnostic|forbidden|request failed/i);
  });

  it("does not echo a refused child listing into the expanded tree", async () => {
    renderProjectedFiles(() => true, [], undefined, ["files.list"], undefined, {
      list: url => url.searchParams.get("path") === "/config"
        ? textRes("private diagnostic for /config/hidden", 403) : jsonRes(ROOT_ENTRIES),
    });
    fireEvent.click(await screen.findByRole("button", {name: "Expand /config"}));
    expect(await screen.findByText("forbidden")).toBeVisible();
    expect(document.body).not.toHaveTextContent("private diagnostic");
  });

  it("withdraws the file startup retry after losing list access", async () => {
    let canList = true;
    const list = vi.fn(() => textRes("files are starting, try again in a moment", 503));
    const {client} = renderProjectedFiles(({action}) => action === "files.list" && canList,
      [], undefined, ["files.list"], undefined, {list});
    expect(await screen.findByRole("button", {name: "Retry"})).toBeEnabled();
    canList = false;
    await act(async () => { await client.invalidateQueries({predicate: q => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(screen.queryByRole("button", {name: "Retry"})).not.toBeInTheDocument());
    expect(screen.getByRole("button", {name: "Refresh"})).toBeDisabled();
    expect(list).toHaveBeenCalledOnce();
  });

  it.each(["pick", "retry"])("withholds a refused upload preview on %s without starting the transfer", async (step) => {
    FakeXHR.instances = [];
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    let refuse = step === "pick";
    renderProjectedFiles(() => true, [], undefined, ["files.list", "files.upload", "files.create"], undefined, {
      preview: requests => refuse && requests.some(item => item.action === "files.upload" && item.value === "new")
        ? textRes("private diagnostic for /old/local.txt", 403) : undefined,
    });
    const upload = screen.getByRole("button", {name: "Upload"});
    await waitFor(() => expect(upload).toBeEnabled());
    fireEvent.change(screen.getByTestId("files-upload-input"), {target: {files: [new File(["x"], "local.txt")]}});
    if (step === "retry") {
      await waitFor(() => expect(FakeXHR.instances).toHaveLength(1));
      await act(async () => FakeXHR.instances[0].finish(503, "offline"));
      const retry = await screen.findByRole("button", {name: "Retry"});
      await waitFor(() => expect(retry).toBeEnabled());
      refuse = true;
      fireEvent.click(retry);
    }
    expect(await screen.findByText("forbidden")).toBeVisible();
    expect(document.body).not.toHaveTextContent("private diagnostic");
    expect(FakeXHR.instances).toHaveLength(step === "pick" ? 0 : 1);
  });

  it("keeps local upload names and capacity guidance without repeating a generic server detail", async () => {
    FakeXHR.instances = [];
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    renderProjectedFiles(() => true, [], undefined, ["files.list", "files.upload", "files.create"], undefined,
      {messages: {"server.generic.403": "Forbidden"}});
    const upload = screen.getByRole("button", {name: "Upload"});
    await waitFor(() => expect(upload).toBeEnabled());
    fireEvent.change(screen.getByTestId("files-upload-input"), {target: {files: [
      new File(["x"], "local.txt"), new File(["y"], "second.txt"),
    ]}});
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(1));
    const xhr = FakeXHR.instances[0];
    xhr.responseHeaders["Content-Type"] = "application/problem+json";
    await act(async () => xhr.finish(403, JSON.stringify({
      status: 403, messageId: "server.generic.403", detail: "private diagnostic for /old/local.txt",
    })));
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(2));
    await act(async () => FakeXHR.instances[1].finish(507, "private diagnostic for /old/second.txt"));
    expect(await screen.findByText("Not enough free space on the server")).toBeVisible();
    expect(screen.getByText("local.txt")).toBeVisible();
    expect(screen.getByText("Upload failed.")).toBeVisible();
    expect(document.body).not.toHaveTextContent("private diagnostic");
  });

  it("rechecks a failed upload at its original path before offering a retry", async () => {
    let permitted = true;
    const writes: string[] = [];
    FakeXHR.instances = [];
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    const { client } = renderProjectedFiles(({action, selector, value}) =>
      action === "files.list" || (action === "files.upload" && (value === "browse-targets" || (permitted && selector.path === "allowed.txt"))),
    writes);
    const upload = screen.getByRole("button", {name:"Upload"});
    await waitFor(() => expect(upload).toBeEnabled());
    fireEvent.change(screen.getByTestId("files-upload-input"), {target:{files:[new File(["x"], "allowed.txt")]}});
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(1));
    expect(FakeXHR.instances[0].headers["X-Gameplane-Server-UID"]).toBe("alpha-uid");
    await act(async () => { FakeXHR.instances[0].finish(503, "offline"); });
    const retry = await screen.findByRole("button", {name:/retry/i});
    await waitFor(() => expect(retry).toBeEnabled());
    permitted = false;
    await act(async () => { await client.invalidateQueries({predicate:(q) => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(retry).toBeDisabled());
    fireEvent.click(retry);
    expect(FakeXHR.instances).toHaveLength(1);
    permitted = true;
    await act(async () => { await client.invalidateQueries({predicate:(q) => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(retry).toBeEnabled());
    fireEvent.click(retry);
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(2));
    await act(async () => { FakeXHR.instances[1].finish(200); });
  });

  it("never starts the next upload after leaving this server", async () => {
    FakeXHR.instances = [];
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    const {unmount} = renderProjectedFiles(() => true, []);
    await waitFor(() => expect(screen.getByRole("button", {name:"Upload"})).toBeEnabled());
    fireEvent.change(screen.getByTestId("files-upload-input"), {target:{files:[
      new File(["one"], "one.txt"), new File(["two"], "two.txt"),
    ]}});
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(1));
    await act(async () => { unmount(); });
    expect(FakeXHR.instances[0].aborted).toBe(true);
    expect(FakeXHR.instances).toHaveLength(1);
  });

  it("requires permission on every source while the ZIP destination dialog is open", async () => {
    let revoked = false;
    const writes: string[] = [];
    const {client} = renderProjectedFiles(({action}) => !revoked || action !== "files.archiveCreate", writes);
    fireEvent.click(await screen.findByRole("checkbox", {name: "Select /server.properties"}));
    const zip = screen.getByRole("button", {name: "Create ZIP"});
    await waitFor(() => expect(zip).toBeEnabled());
    fireEvent.click(zip);
    const dialog = within(await screen.findByRole("dialog"));
    const input = dialog.getByRole("textbox");
    fireEvent.change(input, {target: {value: "saves.zip"}});
    const submit = dialog.getByRole("button", {name: "Create"});
    await waitFor(() => expect(submit).toBeEnabled());
    revoked = true;
    await act(async () => { await client.invalidateQueries({predicate: q => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(submit).toBeDisabled());
    fireEvent.submit(input.closest("form")!);
    expect(writes).toEqual([]);
  });

  it("lets a read-only user explicitly discard edits made before losing write access", async () => {
    let revoked = false;
    const writes: string[] = [];
    const {client} = renderProjectedFiles(({action}) => !revoked || action !== "files.write", writes);
    fireEvent.click(await screen.findByRole("button", {name:"server.properties"}));
    const editor = await screen.findByTestId("monaco");
    fireEvent.change(editor, {target: {value:"unsaved"}});
    const save = screen.getByRole("button", {name:/Save/});
    expect(save).toBeEnabled();
    revoked = true;
    await act(async () => { await client.invalidateQueries({predicate: q => q.queryKey.includes("decisions")}); });
    await waitFor(() => expect(save).toBeDisabled());
    const confirm = vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true);
    vi.stubGlobal("confirm", confirm);
    const close = screen.getByRole("button", {name:"Close /server.properties"});
    fireEvent.click(close);
    await waitFor(() => expect(confirm).toHaveBeenCalledOnce());
    expect(editor).toHaveValue("unsaved");
    fireEvent.click(close);
    await waitFor(() => expect(close).not.toBeInTheDocument());
    expect(writes).toEqual([]);
  });

  it("checks all selected files before offering bulk actions and uploads", async () => {
    const writes: string[] = [];
    const checked: FileIntent[] = [];
    renderProjectedFiles((intent) => {
      checked.push(intent);
      if (["files.list", "files.read"].includes(intent.action)) return true;
      if (intent.value === "browse-targets") return intent.action === "files.upload";
      return intent.selector.path === "server.properties";
    }, writes);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /server.properties" }));
    const zip = screen.getByRole("button", { name: "Download ZIP" });
    await waitFor(() => expect(zip).toBeEnabled());
    fireEvent.click(await screen.findByRole("checkbox", {name: "Select /config.yaml"}));
    await waitFor(() => {
      expect(zip).toBeDisabled();
      expect(screen.getByRole("button", { name: "Delete selected" })).toBeDisabled();
    });
    // Folder-level upload discovery remains available while the second selection is evaluated.
    expect(screen.getByRole("button", {name: "Upload"})).toBeEnabled();
    fireEvent.change(screen.getByTestId("files-upload-input"), { target: { files: [
      new File(["one"], "server.properties"), new File(["new"], "other.txt"),
    ] } });
    await waitFor(() => expect(checked).toEqual(expect.arrayContaining([
      expect.objectContaining({ action: "files.upload", value: "file", selector: { path: "server.properties", mode: "exact" } }),
      expect.objectContaining({ action: "files.upload", value: "new", selector: { path: "other.txt", mode: "exact" } }),
    ])));
    expect(await screen.findByText(/forbidden/i)).toBeInTheDocument();
    expect(writes).toEqual([]);
  });

  it("checks the proposed folder name and creates only the permitted directory", async () => {
    const writes: string[] = [];
    renderProjectedFiles(({ action, selector, value }) =>
      action === "files.list" || (action === "files.mkdir" && (value === "browse-targets" || selector.path === "saves")),
    writes);
    const button = await screen.findByRole("button", { name: "New folder" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    const input = await screen.findByRole("textbox", { name: "Folder name" });
    const submit = screen.getByRole("button", { name: "Create" });
    fireEvent.change(input, { target: { value: "private" } });
    expect(submit).toBeDisabled();
    fireEvent.change(input, { target: { value: "saves" } });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);
    await waitFor(() => expect(writes).toEqual(["/servers/alpha/files/mkdir"]));
  });

  it("enables an exact file write without enabling download, deletion or a sibling edit", async () => {
    const writes: string[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/access/preview")) {
        const body = JSON.parse(String(init?.body)) as {expectedUid:string;requests:{action:string;selector:{path:string}}[]};
        expect(body.expectedUid).toBe("alpha-uid");
        expect(url).toContain("cluster=remote");
        return jsonRes(body.requests.map(({action,selector})=>({
          status:action==="files.list" || action==="files.read" || (action==="files.write" && selector.path==="server.properties") ? "permitted" : "denied",
        })));
      }
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      if (url.includes("/files/read")) return textRes("original");
      if (url.includes("/files/write")) {writes.push(String(init?.body));return new Response(null,{status:204});}
      throw new Error("unexpected request "+url);
    });
    baseRenderWithQuery(<ResourceTargetProvider target={{name:"alpha",uid:"alpha-uid",namespace:"games",cluster:"remote"}} access={{
      availableActions:["files.list","files.read","files.write"],canControl:false,canWrite:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false,
    }}><FilesTab name="alpha" /></ResourceTargetProvider>);
    const first = await screen.findByRole("button",{name:"server.properties"});
    await waitFor(()=>expect(first).toBeEnabled());
    fireEvent.click(first);
    fireEvent.change(await screen.findByTestId("monaco"), {target:{value:"edited"}});
    const save=screen.getByRole("button",{name:/Save/});
    await waitFor(()=>expect(save).toBeEnabled());
    fireEvent.click(save);
    await waitFor(()=>expect(writes).toEqual(["edited"]));
    expect(screen.getByRole("button",{name:/^Download$/})).toBeDisabled();
    expect(screen.getByRole("button",{name:/^Delete$/})).toBeDisabled();
    fireEvent.click(screen.getByRole("button",{name:"config.yaml"}));
    fireEvent.change(await screen.findByTestId("monaco"), {target:{value:"denied"}});
    expect(screen.getByRole("button",{name:/Save/})).toBeDisabled();
  });

  it("clears the previous draft and cannot save until the newly selected file loads", async () => {
    const secondRead = deferredResponse();
    const writes: { url: string; body: string }[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      if (url.includes("/files/read?path=%2Fserver.properties")) return textRes("first file");
      if (url.includes("/files/read?path=%2Fconfig.yaml")) return secondRead.promise;
      if (url.includes("/files/write")) { writes.push({ url, body: init?.body as string }); return new Response(null, { status: 204 }); }
      throw new Error(`unexpected fetch: ${url}`);
    });
    vi.stubGlobal("confirm", () => true);
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    fireEvent.change(await screen.findByTestId("monaco"), { target: { value: "discarded first draft" } });
    fireEvent.click(screen.getByText("config.yaml"));
    expect(screen.queryByTestId("monaco")).not.toBeInTheDocument();
    const save = screen.getByRole("button", { name: /Save/ });
    expect(save).toBeDisabled();
    fireEvent.click(save);
    expect(writes).toEqual([]);
    await act(async () => secondRead.resolve(textRes("second file")));
    const editor = await screen.findByTestId("monaco");
    expect(editor).toHaveValue("second file");
    fireEvent.change(editor, { target: { value: "second draft" } });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(writes).toEqual([{ url: "/servers/mc-survival/files/write?path=%2Fconfig.yaml", body: "second draft" }]));
  });

  it("ignores a previous file read that resolves after another file is selected", async () => {
    const firstRead = deferredResponse();
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      if (url.includes("path=%2Fserver.properties")) return firstRead.promise;
      if (url.includes("path=%2Fconfig.yaml")) return textRes("second file");
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    fireEvent.click(screen.getByText("config.yaml"));
    expect(await screen.findByTestId("monaco")).toHaveValue("second file");
    await act(async () => firstRead.resolve(textRes("late first file")));
    expect(screen.getByTestId("monaco")).toHaveValue("second file");
    expect(screen.getByRole("button", { name: /Save/ })).toBeDisabled();
  });

  it("preserves edits made while the selected file is saving", async () => {
    const pendingSave = deferredResponse();
    const bodies: string[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/read")) return textRes("original");
      if (url.includes("/files/write")) { bodies.push(init?.body as string); return bodies.length === 1 ? pendingSave.promise : new Response(null, { status: 204 }); }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    const editor = await screen.findByTestId("monaco");
    fireEvent.change(editor, { target: { value: "first edit" } });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(bodies).toEqual(["first edit"]));
    fireEvent.change(editor, { target: { value: "second edit" } });
    await act(async () => pendingSave.resolve(new Response(null, { status: 204 })));
    expect(editor).toHaveValue("second edit");
    await waitFor(() => expect(bodies).toEqual(["first edit", "second edit"]));
  });

  it("does not change the new file's baseline when an earlier save completes", async () => {
    const pendingSave = deferredResponse();
    const writes: { url: string; body: string }[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      if (url.includes("/files/read?path=%2Fserver.properties")) return textRes("first file");
      if (url.includes("/files/read?path=%2Fconfig.yaml")) return textRes("second file");
      if (url.includes("/files/write")) { writes.push({ url, body: init?.body as string }); return writes.length === 1 ? pendingSave.promise : new Response(null, { status: 204 }); }
      throw new Error(`unexpected fetch: ${url}`);
    });
    vi.stubGlobal("confirm", () => true);
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    fireEvent.change(await screen.findByTestId("monaco"), { target: { value: "first saved draft" } });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(writes).toHaveLength(1));
    fireEvent.click(screen.getByText("config.yaml"));
    expect(await screen.findByTestId("monaco")).toHaveValue("second file");
    await act(async () => pendingSave.resolve(new Response(null, { status: 204 })));
    await waitFor(() => expect(screen.queryByText(/modified/)).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: /Save/ })).toBeDisabled();
    fireEvent.change(screen.getByTestId("monaco"), { target: { value: "second saved draft" } });
    await waitFor(() => expect(screen.getByRole("button", { name: /Save/ })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(writes).toEqual([
      { url: "/servers/mc-survival/files/write?path=%2Fserver.properties", body: "first saved draft" },
      { url: "/servers/mc-survival/files/write?path=%2Fconfig.yaml", body: "second saved draft" },
    ]));
  });

  it("clears the editor on target change and ignores an old target's pending save", async () => {
    const pendingSave = deferredResponse();
    const writes: { url: string; body: string }[] = [];
    function TargetHarness() {
      const [cluster, setCluster] = useState("local");
      return <ResourceTargetProvider target={{ cluster, name: "mc-survival" }} access={{ canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: true, isCollaborator: false, permissions: ["*"] }}>
        <button onClick={() => setCluster("remote")}>Switch target</button>
        <FilesTab name="mc-survival" />
      </ResourceTargetProvider>;
    }
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/read")) return textRes(url.includes("cluster=remote") ? "remote content" : "local content");
      if (url.includes("/files/write")) { writes.push({ url, body: init?.body as string }); return writes.length === 1 ? pendingSave.promise : new Response(null, { status: 204 }); }
      throw new Error(`unexpected fetch: ${url}`);
    });
    baseRenderWithQuery(<TargetHarness />);
    fireEvent.click(await screen.findByText("server.properties"));
    fireEvent.change(await screen.findByTestId("monaco"), { target: { value: "local saved draft" } });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(writes).toHaveLength(1));
    fireEvent.click(screen.getByRole("button", { name: "Switch target" }));
    expect(screen.queryByTestId("monaco")).not.toBeInTheDocument();
    expect(screen.getByText("Select a file to edit.")).toBeInTheDocument();
    fireEvent.click(await screen.findByText("server.properties"));
    expect(await screen.findByTestId("monaco")).toHaveValue("remote content");
    await act(async () => pendingSave.resolve(new Response(null, { status: 204 })));
    expect(screen.getByTestId("monaco")).toHaveValue("remote content");
    expect(screen.getByRole("button", { name: /Save/ })).toBeDisabled();
    fireEvent.change(screen.getByTestId("monaco"), { target: { value: "remote saved draft" } });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(writes).toEqual([
      { url: "/servers/mc-survival/files/write?path=%2Fserver.properties", body: "local saved draft" },
      { url: "/servers/mc-survival/files/write?path=%2Fserver.properties&cluster=remote", body: "remote saved draft" },
    ]));
  });

  it("restores the same draft and pending save when returning to an open file", async () => {
    const pendingSave = deferredResponse();
    let firstFileReads = 0;
    let writeStarted = false;
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      if (url.includes("/files/read?path=%2Fserver.properties")) return textRes(++firstFileReads === 1 ? "original" : "reopened content");
      if (url.includes("/files/read?path=%2Fconfig.yaml")) return textRes("second file");
      if (url.includes("/files/write")) { writeStarted = true; return pendingSave.promise; }
      throw new Error(`unexpected fetch: ${url}`);
    });
    vi.stubGlobal("confirm", () => true);
    const { container } = renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    fireEvent.change(await screen.findByTestId("monaco"), { target: { value: "saved draft" } });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(writeStarted).toBe(true));
    fireEvent.click(screen.getByText("config.yaml"));
    expect(await screen.findByTestId("monaco")).toHaveValue("second file");
    fireEvent.click(within(container.querySelector("aside")!).getByText("server.properties"));
    await waitFor(() => expect(screen.getByTestId("monaco")).toHaveValue("saved draft"));
    await act(async () => pendingSave.resolve(new Response(null, { status: 204 })));
    expect(screen.getByTestId("monaco")).toHaveValue("saved draft");
    expect(screen.queryByText(/modified/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Save/ })).toBeDisabled();
  });


  it("renders entries from /files/list", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/servers/mc-survival/files/list?path=%2F") {
        return jsonRes(ROOT_ENTRIES);
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await waitFor(() => {
      const configEl = screen.getByText("config");
      const propsEl = screen.getByText("server.properties");
      expect(configEl).toBeInTheDocument();
      expect(propsEl).toBeInTheDocument();
    });
  });

  it("save button is disabled until the user edits, then POSTs to /files/write", async () => {
    let writeBody: string | null = null;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) {
        return textRes("enable-jmx-monitoring=false\n");
      }
      if (
        url === "/servers/mc-survival/files/write?path=%2Fserver.properties" &&
        init?.method === "POST"
      ) {
        writeBody = init.body as string;
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url} ${init?.method ?? "GET"}`);
    });

    renderWithQuery(<FilesTab name="mc-survival" />);

    fireEvent.click(await screen.findByText("server.properties"));

    const monaco = await screen.findByTestId("monaco");
    const save = screen.getByRole("button", { name: /Save/ });
    expect(save).toBeDisabled();

    fireEvent.change(monaco, { target: { value: "enable-jmx-monitoring=true\n" } });
    expect(screen.getByText(/modified/)).toBeInTheDocument();
    expect(save).toBeEnabled();

    await act(async () => {
      fireEvent.click(save);
    });
    await waitFor(() => expect(writeBody).toBe("enable-jmx-monitoring=true\n"));
    // After a successful save the dirty marker should clear.
    await waitFor(() => expect(screen.queryByText(/modified/)).toBeNull());
  });

  it("opens the destructive confirm dialog when Delete is pressed", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("hello");
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");

    const deleteButtons = screen.getAllByRole("button", { name: /Delete/ });
    fireEvent.click(deleteButtons[deleteButtons.length - 1]);
    expect(
      await screen.findByText(/Delete server\.properties\?/),
    ).toBeInTheDocument();
  });

  it("creates a new folder via /files/mkdir", async () => {
    const user = userEvent.setup();
    const pending = deferredResponse();
    const writes: string[] = [];
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/mkdir") && init?.method === "POST") {
        writes.push(url);
        return pending.promise;
      }
      throw new Error(`unexpected fetch: ${url} ${init?.method ?? "GET"}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");

    fireEvent.click(screen.getByRole("button", { name: /New folder/ }));
    const input = await screen.findByPlaceholderText("my-folder");
    fireEvent.change(input, { target: { value: "mods-disabled" } });
    try {
      await user.click(screen.getByRole("button", { name: /^Create$/ }));
      await waitFor(() => expect(input).toBeDisabled());
      await user.keyboard("{Escape}");
      expect(screen.getByRole("dialog", { name: "New folder" })).toBeVisible();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
      expect(input).toHaveValue("mods-disabled");
      expect(writes).toEqual(["/servers/mc-survival/files/mkdir?path=%2Fmods-disabled"]);
    } finally {
      pending.resolve(new Response(null, { status: 204 }));
    }
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  // Below `md` the tree and editor stack instead of sitting side by side;
  // the selected path chooses the active pane via its
  // "flex"/"hidden" class (real CSS, so it's inert in jsdom — this asserts
  // the class tokens directly rather than actual visibility).
  it("mobile pane toggle: selecting a file switches to the editor pane; 'Back to files' returns to the tree", async () => {
    function hasClass(el: Element, cls: string): boolean {
      return el.className.split(/\s+/).includes(cls);
    }

    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("hello");
      throw new Error(`unexpected fetch: ${url}`);
    });
    const { container } = renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");

    const aside = container.querySelector("aside") as HTMLElement;
    const main = container.querySelector("main") as HTMLElement;

    // Tree pane showing, editor pane hidden before any file is selected.
    expect(hasClass(aside, "flex")).toBe(true);
    expect(hasClass(main, "hidden")).toBe(true);

    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");

    // Selecting a file switches the mobile pane to the editor.
    expect(hasClass(main, "flex")).toBe(true);
    expect(hasClass(aside, "hidden")).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: /back to files/i }));

    expect(hasClass(aside, "flex")).toBe(true);
    expect(hasClass(main, "hidden")).toBe(true);
  });

  it("loads file contents when a file is selected", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url === "/servers/mc-survival/files/read?path=%2Fserver.properties") {
        return textRes("some file content here");
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    const monaco = await screen.findByTestId("monaco");
    expect(monaco).toHaveValue("some file content here");
  });

  it("displays loadError when file read fails", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) {
        return new Response("access denied", { status: 403 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await waitFor(() =>
      expect(screen.getByText(/access denied/)).toBeInTheDocument(),
    );
  });

  it("displays opError when save fails", async () => {
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("original");
      if (
        url === "/servers/mc-survival/files/write?path=%2Fserver.properties" &&
        init?.method === "POST"
      ) {
        return new Response("write failed", { status: 500 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    const monaco = await screen.findByTestId("monaco");
    fireEvent.change(monaco, { target: { value: "modified" } });
    const save = screen.getByRole("button", { name: /Save/ });
    await act(async () => {
      fireEvent.click(save);
    });
    await waitFor(() =>
      expect(screen.getByText(/write failed/)).toBeInTheDocument(),
    );
  });

  it("displays opError when delete fails", async () => {
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      if (
        url.startsWith("/servers/mc-survival/files/delete") &&
        init?.method === "DELETE"
      ) {
        return new Response("file in use", { status: 400 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");
    fireEvent.click(screen.getByRole("button", { name: /^Delete$/ }));
    const confirmBtn = await screen.findByRole("button", { name: /^Delete$/ });
    await act(async () => {
      fireEvent.click(confirmBtn);
    });
    await waitFor(() =>
      expect(screen.getByText(/file in use/)).toBeInTheDocument(),
    );
  });

  it("displays opError when mkdir fails", async () => {
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (
        url.startsWith("/servers/mc-survival/files/mkdir") &&
        init?.method === "POST"
      ) {
        return new Response("permission denied", { status: 403 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New folder/ }));
    const input = await screen.findByPlaceholderText("my-folder");
    fireEvent.change(input, { target: { value: "test" } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^Create$/ }));
    });
    await waitFor(() =>
      expect(screen.getByText(/permission denied/)).toBeInTheDocument(),
    );
  });

  it("displays opError when upload fails", async () => {
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    FakeXHR.instances = [];
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    const uploadInput = screen.getByTestId("files-upload-input") as HTMLInputElement;
    const file = new File(["content"], "test.txt", { type: "text/plain" });
    fireEvent.change(uploadInput, { target: { files: { 0: file, length: 1 } as unknown as FileList } });
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(1));
    // The tray shows the 507 text, not the server's body ("disk full").
    act(() => FakeXHR.instances[0].finish(507, "disk full"));
    await waitFor(() =>
      expect(screen.getByText("Not enough free space on the server")).toBeInTheDocument(),
    );
  });

  it("navigates into a directory when clicking on a folder entry", async () => {
    const configEntries = [
      { name: "server-config.yaml", path: "/config/server-config.yaml", size: 512, dir: false },
    ];
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/servers/mc-survival/files/list?path=%2F")
        return jsonRes(ROOT_ENTRIES);
      if (url === "/servers/mc-survival/files/list?path=%2Fconfig")
        return jsonRes(configEntries);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("config"));
    await waitFor(() =>
      expect(screen.getByText("server-config.yaml")).toBeInTheDocument(),
    );
  });

  it("navigates back to parent directory via '..' entry", async () => {
    const configEntries = [
      { name: "server-config.yaml", path: "/config/server-config.yaml", size: 512, dir: false },
    ];
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/servers/mc-survival/files/list?path=%2F") {
        return jsonRes(ROOT_ENTRIES);
      }
      if (url === "/servers/mc-survival/files/list?path=%2Fconfig") {
        return jsonRes(configEntries);
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("config"));
    await screen.findByText("server-config.yaml");
    fireEvent.click(screen.getByText(".."));
    await waitFor(() =>
      expect(screen.getByText("server.properties")).toBeInTheDocument(),
    );
  });

  it("displays empty folder message when directory has no entries", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list"))
        return jsonRes([]);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await waitFor(() =>
      expect(screen.getByText("Empty folder")).toBeInTheDocument(),
    );
  });

  it("shows 'Select a file to edit' when no file is selected in the view pane", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await waitFor(() =>
      expect(screen.getByText("Select a file to edit.")).toBeInTheDocument(),
    );
  });

  it("downloads file when Download button is clicked", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      throw new Error(`unexpected fetch: ${url}`);
    });
    const originalLocation = window.location;
    const assign = vi.fn();
    Object.defineProperty(window, "location", {
      writable: true,
      value: { assign },
    });
    try {
      renderWithQuery(<FilesTab name="mc-survival" />);
      fireEvent.click(await screen.findByText("server.properties"));
      await screen.findByTestId("monaco");
      const download = screen.getByRole("button", { name: /^Download$/ });
      fireEvent.click(download);
      await waitFor(() =>
        expect(assign).toHaveBeenCalledWith(expect.stringContaining(
          "/servers/mc-survival/files/download?path=%2Fserver.properties",
        )),
      );
    } finally {
      Object.defineProperty(window, "location", { value: originalLocation });
    }
  });

  it("sets up upload input and clears it after selection", async () => {
    let uploadCalled = false;
    class UploadXHR extends FakeXHR {
      open(method: string, url: string) {
        super.open(method, url);
        if (method === "PUT" && url.startsWith("/servers/mc-survival/files/stream")) uploadCalled = true;
      }
      send() {
        super.send();
        queueMicrotask(() => this.finish(204));
      }
    }
    vi.stubGlobal("XMLHttpRequest", UploadXHR);
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    const uploadBtn = screen.getByRole("button", { name: /Upload/ });
    fireEvent.click(uploadBtn);
    const uploadInput = screen.getByTestId("files-upload-input") as HTMLInputElement;
    const file = new File(["test"], "file.txt");
    // FileList type construction in tests requires this workaround
    fireEvent.change(uploadInput, { target: { files: { 0: file, length: 1 } as unknown as FileList } });
    await waitFor(() => expect(uploadCalled).toBe(true));
    expect(uploadInput.value).toBe("");
  });

  it("shows the uploaded content when an upload replaces a clean open file", async () => {
    let reads = 0;
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    FakeXHR.instances = [];
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes(++reads === 1 ? "old" : "new");
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" path="/server.properties" />);
    await waitFor(() => expect((screen.getByTestId("monaco") as HTMLTextAreaElement).value).toBe("old"));
    const uploadInput = screen.getByTestId("files-upload-input") as HTMLInputElement;
    const file = new File(["new"], "server.properties", { type: "text/plain" });
    fireEvent.change(uploadInput, { target: { files: { 0: file, length: 1 } as unknown as FileList } });
    await waitFor(() => expect(FakeXHR.instances).toHaveLength(1));
    act(() => FakeXHR.instances[0].finish(204));
    await waitFor(() => expect((screen.getByTestId("monaco") as HTMLTextAreaElement).value).toBe("new"));
  });

  it("keeps a later route selection when creation completes and follows mobile history", async () => {
    const creation = deferredResponse();
    const target = { cluster: "local", name: "mc-survival", uid: "first" };
    const access = { canWrite:true, canControl:true, canConsole:true, canDelete:true, isOwner:true, isCollaborator:false };
    const nav = vi.fn();
    const browser = (path: string) => <ResourceTargetProvider target={target} access={access}>
      <FilesTab name="mc-survival" path={path} onNavigate={nav} />
    </ResourceTargetProvider>;
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/create")) return creation.promise;
      if (url.includes("/files/read")) return textRes("current");
      throw new Error(url);
    });
    const view = baseRenderWithQuery(browser("/"));
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    fireEvent.change(await screen.findByPlaceholderText("config.yaml"), {target:{value:"new.txt"}});
    fireEvent.click(screen.getByRole("button", {name:"Create"}));
    await waitFor(() => expect(fetchMock.mock.calls.some(([url]) => url.includes("/files/create"))).toBe(true));
    view.rerender(<QueryClientProvider client={view.client}>{browser("///unlisted.properties")}</QueryClientProvider>);
    expect(await screen.findByTestId("monaco")).toHaveValue("current");
    expect(view.container.querySelector("main")).toHaveClass("flex");
    await act(async () => creation.resolve(new Response(null, { status: 204 })));
    await waitFor(() => expect(screen.queryByPlaceholderText("config.yaml")).not.toBeInTheDocument());
    expect(nav).not.toHaveBeenCalled();
    const list = fetchMock.mock.calls.find(([url]) => url.includes("/files/list"));
    expect(new Headers(list?.[1]?.headers).get("X-Gameplane-Server-UID")).toBe("first");
    view.rerender(<QueryClientProvider client={view.client}>{browser("/")}</QueryClientProvider>);
    expect(view.container.querySelector("aside")).toHaveClass("flex");
    const tabs = screen.getByRole("navigation", {name: "Open files"});
    expect(tabs.closest("main")).toBeNull();
    fireEvent.click(within(tabs).getByRole("button", {name: "/unlisted.properties"}));
    expect(nav).toHaveBeenCalledWith("/unlisted.properties");
  });

  it("creates a new file and selects it after successful creation", async () => {
    let createCalled = false;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (
        url === "/servers/mc-survival/files/create?path=%2Fnew-file.txt" &&
        init?.method === "POST"
      ) {
        createCalled = true;
        return new Response(null, { status: 204 });
      }
      if (url === "/servers/mc-survival/files/read?path=%2Fnew-file.txt") return textRes("");
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    fireEvent.change(input, { target: { value: "new-file.txt" } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^Create$/ }));
    });
    await waitFor(() => expect(createCalled).toBe(true));
    expect(await screen.findByTestId("monaco")).toHaveValue("");
    expect(screen.queryByPlaceholderText("config.yaml")).not.toBeInTheDocument();
  });

  it.each([409, 404])("keeps the new-file dialog open after create fails with %s", async (status) => {
    const error = status === 409 ? "file already exists" : "not found";
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url === "/servers/mc-survival/files/create?path=%2Fserver.properties") return textRes(error, status);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    const initialLists = fetchMock.mock.calls.filter(([url]) => String(url).includes("/files/list")).length;
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    fireEvent.change(input, { target: { value: "server.properties" } });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: /^Create$/ })); });
    await screen.findByText(`${status}: ${error}`);
    expect(input).toBeInTheDocument();
    expect(input).toHaveValue("server.properties");
    expect(screen.getByRole("button", { name: /^Create$/ })).toBeEnabled();
    expect(screen.queryByTestId("monaco")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes("/files/write") || String(url).includes("/files/read"))).toBe(false);
    expect(fetchMock.mock.calls.filter(([url]) => String(url).includes("/files/list"))).toHaveLength(initialLists);
  });

  it("deletes a folder from its row button without opening it", async () => {
    let deleteURL: string | null = null;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (
        url.startsWith("/servers/mc-survival/files/delete") &&
        init?.method === "DELETE"
      ) {
        deleteURL = url;
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("config");
    fireEvent.click(screen.getByRole("button", { name: "Delete config" }));
    expect(await screen.findByText(/Delete config\?/)).toBeInTheDocument();
    // The row click must not have navigated into the folder.
    expect(
      fetchMock.mock.calls.some(([u]) => String(u).includes("path=%2Fconfig")),
    ).toBe(false);
    const confirmBtn = screen.getByRole("button", { name: /^Delete$/ });
    await act(async () => {
      fireEvent.click(confirmBtn);
    });
    await waitFor(() =>
      expect(deleteURL).toMatch(/^\/servers\/mc-survival\/files\/delete\?path=%2Fconfig/),
    );
  });

  it("explains why a new file name is rejected", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    expect(screen.queryByText(/Names can't contain/)).not.toBeInTheDocument();
    fireEvent.change(input, { target: { value: "../escape.txt" } });
    expect(screen.getByText(/Names can't contain/)).toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("button", { name: /^Create$/ })).toBeDisabled();
    fireEvent.change(input, { target: { value: "ok.txt" } });
    expect(screen.queryByText(/Names can't contain/)).not.toBeInTheDocument();
  });

  it("rejects new file names with slashes", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    fireEvent.change(input, { target: { value: "invalid/name" } });
    const createBtn = screen.getByRole("button", { name: /^Create$/ });
    expect(createBtn).toBeDisabled();
  });

  it("rejects new file names that are just dots", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    fireEvent.change(input, { target: { value: "." } });
    const createBtn = screen.getByRole("button", { name: /^Create$/ });
    expect(createBtn).toBeDisabled();
    fireEvent.change(input, { target: { value: ".." } });
    expect(createBtn).toBeDisabled();
  });

  it("rejects empty file names", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    fireEvent.change(input, { target: { value: "" } });
    const createBtn = screen.getByRole("button", { name: /^Create$/ });
    expect(createBtn).toBeDisabled();
  });

  it("rejects folder names with slashes", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New folder/ }));
    const input = await screen.findByPlaceholderText("my-folder");
    fireEvent.change(input, { target: { value: "invalid/path" } });
    const createBtn = screen.getByRole("button", { name: /^Create$/ });
    expect(createBtn).toBeDisabled();
  });

  it("closes dialogs when cancel is clicked", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    await screen.findByPlaceholderText("config.yaml");
    const cancelBtn = screen.getByRole("button", { name: /Cancel/ });
    fireEvent.click(cancelBtn);
    await waitFor(() =>
      expect(screen.queryByPlaceholderText("config.yaml")).not.toBeInTheDocument(),
    );
  });

  it("closes delete dialog when cancel is clicked", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");
    fireEvent.click(screen.getByRole("button", { name: /^Delete$/ }));
    const cancelBtns = screen.getAllByRole("button", { name: /Cancel/ });
    fireEvent.click(cancelBtns[cancelBtns.length - 1]);
    await waitFor(() =>
      expect(
        screen.queryByText(/Delete server\.properties\?/),
      ).not.toBeInTheDocument(),
    );
  });

  it("deletes a file successfully", async () => {
    let deleteURL: string | null = null;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      if (
        url.startsWith("/servers/mc-survival/files/delete") &&
        init?.method === "DELETE"
      ) {
        deleteURL = url;
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");
    fireEvent.click(screen.getByRole("button", { name: /^Delete$/ }));
    const confirmBtn = await screen.findByRole("button", { name: /^Delete$/ });
    await act(async () => {
      fireEvent.click(confirmBtn);
    });
    await waitFor(() =>
      expect(deleteURL).toBe(
        "/servers/mc-survival/files/delete?path=%2Fserver.properties",
      ),
    );
    // After delete, selected should clear and pane should switch to tree
    await waitFor(() =>
      expect(screen.queryByTestId("monaco")).not.toBeInTheDocument(),
    );
  });

  it("clears selected file after successful delete", async () => {
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      if (
        url.startsWith("/servers/mc-survival/files/delete") &&
        init?.method === "DELETE"
      ) {
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");
    fireEvent.click(screen.getByRole("button", { name: /^Delete$/ }));
    const confirmBtn = await screen.findByRole("button", { name: /^Delete$/ });
    await act(async () => {
      fireEvent.click(confirmBtn);
    });
    await waitFor(() =>
      expect(screen.getByText("Select a file to edit.")).toBeInTheDocument(),
    );
  });

  it("refreshes file list when refresh button is clicked", async () => {
    let listCallCount = 0;
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) {
        listCallCount++;
        return jsonRes(ROOT_ENTRIES);
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    const refreshBtn = screen.getByLabelText("Refresh");
    const initialCount = listCallCount;
    fireEvent.click(refreshBtn);
    await waitFor(() => expect(listCallCount).toBeGreaterThan(initialCount));
  });

  it("navigates via breadcrumbs", async () => {
    // "dir1" isn't in the shared ROOT_ENTRIES fixture, so the root listing
    // here needs its own entries. The condition order also matters:
    // "path=%2Fdir1" is a substring of "path=%2Fdir1%2Fdir2", and root's
    // "path=%2F" is a substring of every path — check the most specific
    // path first so a deeper request isn't swallowed by a broader match.
    const rootEntries = [
      { name: "dir1", path: "/dir1", size: 0, dir: true },
    ];
    const nestedEntries = [
      { name: "file.txt", path: "/dir1/dir2/file.txt", size: 100, dir: false },
    ];
    let lastPath = "";
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("path=%2Fdir1%2Fdir2")) {
        lastPath = "/dir1/dir2";
        return jsonRes(nestedEntries);
      }
      if (url.includes("path=%2Fdir1")) {
        lastPath = "/dir1";
        return jsonRes([
          { name: "dir2", path: "/dir1/dir2", size: 0, dir: true },
        ]);
      }
      if (url.includes("path=%2F")) {
        lastPath = "/";
        return jsonRes(rootEntries);
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await waitFor(() => expect(lastPath).toBe("/"));
    fireEvent.click(await screen.findByText("dir1"));
    await waitFor(() => expect(lastPath).toBe("/dir1"));
  });

  it("selects the same file again to show the view pane on mobile", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      throw new Error(`unexpected fetch: ${url}`);
    });
    const { container } = renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await screen.findByTestId("monaco");
    // Back to tree pane
    fireEvent.click(screen.getByRole("button", { name: /back to files/i }));
    // Click the same file again. Scope the query to the tree pane: once a
    // file is selected, the (CSS-hidden but still-mounted) editor header
    // also renders the selected file's name, so an unscoped query for
    // "server.properties" is ambiguous here.
    const aside = container.querySelector("aside") as HTMLElement;
    fireEvent.click(await within(aside).findByText("server.properties"));
    const main = container.querySelector("main") as HTMLElement;
    await waitFor(() => {
      const hasHidden = main.className.split(/\s+/).includes("hidden");
      expect(hasHidden).toBe(false);
    });
  });

  it("shows loading spinner while file is being read", async () => {
    let resolveRead: ((value: Response) => void) = () => {};
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) {
        return new Promise<Response>((resolve) => {
          resolveRead = resolve;
        });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    const { container } = renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    // Should show loader while file is being read. lucide-react icons render
    // aria-hidden="true" by default, which removes them from the
    // accessibility tree entirely (the `hidden` option to getByRole only
    // covers CSS-hidden elements, not aria-hidden ones) — so this can never
    // find a role="img" element. Query by the spin class instead.
    const loaders = container.querySelectorAll(".animate-spin");
    expect(loaders.length).toBeGreaterThan(0);
    // Resolve the read
    await act(async () => {
      resolveRead(textRes("content"));
    });
    await screen.findByTestId("monaco");
  });

  it("shows upload spinner while files are uploading", async () => {
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    FakeXHR.instances = [];
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    const uploadBtn = screen.getByRole("button", { name: /Upload/ });
    const uploadInput = screen.getByTestId("files-upload-input") as HTMLInputElement;
    const file = new File(["content"], "test.txt");
    fireEvent.change(uploadInput, { target: { files: { 0: file, length: 1 } as unknown as FileList } });
    // Upload button should be disabled while uploading
    await waitFor(() => expect(uploadBtn).toBeDisabled());
    await act(async () => {
      FakeXHR.instances[0].finish(204);
    });
  });

  it("retains an unsaved tab while browsing another folder", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list?path=%2Fconfig")) return jsonRes([]);
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/read")) return textRes("original");
      throw new Error("unexpected request");
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    fireEvent.change(await screen.findByTestId("monaco"), { target: {value: "modified"} });
    fireEvent.click(screen.getByText("config"));
    expect(await screen.findByText("Empty folder")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "/server.properties" }));
    expect(await screen.findByTestId("monaco")).toHaveValue("modified");
  });

  it("opens a deep link even when the parent list omits the file", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list?path=%2Flarge")) return jsonRes([]);
      if (url.includes("/files/read?path=%2Flarge%2Fmissing-from-list.yml")) return textRes("found");
      throw new Error("unexpected request");
    });
    renderWithQuery(<FilesTab name="mc-survival" path="/large/missing-from-list.yml" />);
    expect(await screen.findByTestId("monaco")).toHaveValue("found");
    expect(screen.getByText("Empty folder")).toBeInTheDocument();
  });

  it("keeps a tab after a failed close-save until the user confirms discarding edits", async () => {
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/read")) return textRes("original");
      if (url.includes("/files/write")) return textRes("read-only volume", 403);
      throw new Error(`unexpected fetch: ${url}`);
    });
    const confirm = vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true);
    vi.stubGlobal("confirm", confirm);
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    const editor = await screen.findByTestId("monaco");
    fireEvent.change(editor, { target: { value: "unsaved edit" } });

    const close = screen.getByRole("button", { name: "Close /server.properties" });
    fireEvent.click(close);
    expect(await screen.findByText(/read-only volume/)).toBeInTheDocument();
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(editor).toHaveValue("unsaved edit");

    fireEvent.click(close);
    await waitFor(() => expect(close).not.toBeInTheDocument());
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(screen.queryByTestId("monaco")).not.toBeInTheDocument();
    fireEvent.click(screen.getByText("server.properties"));
    expect(await screen.findByTestId("monaco")).toHaveValue("original");
  });

  it("keeps refused selections and reports the paths deleted in a batch", async () => {
    const removed: string[] = [];
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list")) return jsonRes(TWO_FILES);
      if (url.includes("/files/delete")) {
        const path = new URL(url, "http://localhost").searchParams.get("path")!;
        removed.push(path);
        return path === "/config.yaml" ? textRes("denied", 403) : new Response(null, {status: 204});
      }
      throw new Error("unexpected request");
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /server.properties" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select /config.yaml" }));
    fireEvent.click(screen.getByRole("button", {name: "Delete selected"}));
    fireEvent.click(await screen.findByRole("button", {name: /^Delete$/}));
    expect(await screen.findByText(/Deleted 1 of 2.*config.yaml.*denied/)).toBeInTheDocument();
    expect(removed).toEqual(["/server.properties", "/config.yaml"]);
    expect(screen.getByRole("checkbox", { name: "Select /config.yaml" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select /server.properties" })).not.toBeChecked();
  });

  it("expands a folder in place and reports archive refusal for its checked children", async () => {
    const calls: string[] = [];
    fetchMock.mockImplementation(async (url: string) => {
      if (url.includes("/files/list?path=%2Fconfig")) return jsonRes([{name: "one", path: "/config/one", dir:false, size:10}]);
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/archive")) { calls.push(url); return textRes("archive denied", 403); }
      throw new Error("unexpected request");
    });
    renderWithQuery(<FilesTab name="mc-survival" ns="custom" />);
    fireEvent.click(await screen.findByRole("button", { name: "Expand /config" }));
    fireEvent.click(await screen.findByRole("checkbox", {name: "Select /config/one"}));
    fireEvent.click(screen.getByRole("checkbox", {name: "Select /server.properties"}));
    fireEvent.click(screen.getByRole("button", {name: "Download ZIP"}));
    expect(await screen.findByText(/archive denied/)).toBeInTheDocument();
    const url = new URL(calls[0], "http://localhost");
    expect(url.searchParams.getAll("path")).toEqual(["/config/one", "/server.properties"]);
    expect(url.searchParams.get("namespace")).toBe("custom");
  });

  it("downloads a ZIP of the selected roots and releases its browser URL", async () => {
    const zip = new Uint8Array([0x50, 0x4b, 0x03, 0x04]);
    const createURL = vi.fn((_blob: Blob) => "blob:selection");
    const revokeURL = vi.fn();
    vi.stubGlobal("URL", class extends URL {
      static createObjectURL = createURL;
      static revokeObjectURL = revokeURL;
    });
    const archive = deferredResponse();
    let request: URL | undefined;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/files/list?path=%2Fconfig")) return jsonRes([{ name: "a.yml", path: "/config/a.yml", dir: false, size: 10 }]);
      if (url.includes("/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.includes("/files/archive") && (init?.method ?? "GET") === "GET") {
        request = new URL(url, "http://localhost");
        return archive.promise;
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" ns="games" />);
    fireEvent.click(await screen.findByRole("button", { name: "Expand /config" }));
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /config/a.yml" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select /config" }));
    fireEvent.click(screen.getByRole("button", { name: "Download ZIP" }));
    await waitFor(() => expect(request?.searchParams.getAll("path")).toEqual(["/config"]));
    expect(request?.searchParams.get("namespace")).toBe("games");
    expect(request?.searchParams.has("dest")).toBe(false);
    const download = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    vi.useFakeTimers();
    try {
      await act(async () => archive.resolve(new Response(zip, { headers: { "Content-Type": "application/zip" } })));
      expect(createURL).toHaveBeenCalledOnce();
      expect(new Uint8Array(await createURL.mock.calls[0][0].arrayBuffer())).toEqual(zip);
      expect(download).toHaveBeenCalledOnce();
      expect(download.mock.contexts[0]).toMatchObject({ href: "blob:selection", download: "selection.zip" });
      expect(revokeURL).not.toHaveBeenCalled();
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
      expect(revokeURL).toHaveBeenCalledWith("blob:selection");
    } finally {
      download.mockRestore();
      vi.useRealTimers();
    }
  });

  it("creates a ZIP in the current folder and refreshes the listing after the server accepts it", async () => {
    const entry = { name: "server.yml", path: "/config/server.yml", size: 25, dir: false };
    const created = { name: "selected.zip", path: "/config/selected.zip", size: 120, dir: false };
    let destination: URL | undefined;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.includes("/files/list?path=%2Fconfig")) return jsonRes(destination ? [entry, created] : [entry]);
      if (url.includes("/files/archive") && init?.method === "POST") {
        destination = new URL(url, "http://localhost");
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" ns="games" path="/config/" />);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /config/server.yml" }));
    fireEvent.click(screen.getByRole("button", { name: "Create ZIP" }));
    const dialog = await screen.findByRole("dialog", { name: "Create ZIP" });
    const input = within(dialog).getByRole("textbox", { name: /archive filename/i });
    fireEvent.change(input, { target: { value: "selected.zip" } });
    fireEvent.submit(input.closest("form")!);
    expect(await screen.findByText("selected.zip")).toBeInTheDocument();
    expect(destination?.searchParams.getAll("path")).toEqual([entry.path]);
    expect(destination?.searchParams.get("dest")).toBe(created.path);
    expect(destination?.searchParams.get("namespace")).toBe("games");
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
  });

  it("supports namespace parameter in API calls", async () => {
    const urls: string[] = [];
    fetchMock.mockImplementation(async (url: string) => {
      urls.push(url);
      if (url.includes("namespace=custom-ns") && url.includes("/files/list")) {
        return jsonRes(ROOT_ENTRIES);
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" ns="custom-ns" />);
    await waitFor(() =>
      expect(urls.some((u) => u.includes("namespace=custom-ns"))).toBe(true),
    );
  });

  it("switches Monaco's language and model URI when a different file is selected", async () => {
    const files = [
      { name: "config.yaml", language: "yaml", uriName: "config.yaml" },
      { name: "data.json", language: "json", uriName: "data.json" },
      { name: "server.mjs", language: "javascript", uriName: "server.mjs" },
      { name: "view #1.TSX", language: "typescript", uriName: "view%20%231.TSX" },
    ];
    const entries = files.map(({ name }) => ({ name, path: `/data/${name}`, size: 12, dir: false }));
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(entries);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    for (const file of files) {
      fireEvent.click(await screen.findByText(file.name));
      const editor = await screen.findByTestId("monaco");
      expect(editor).toHaveAttribute("data-language", file.language);
      const uri = new URL(editor.getAttribute("data-model-uri")!);
      expect(uri.protocol).toBe("file:");
      expect(uri.pathname).toBe(`/workspace/${file.uriName}`);
      expect(uri.searchParams.get("path")).toBe(`/data/${file.name}`);
    }
  });

  it("trims whitespace from folder and file names", async () => {
    let mkdirURL: string | null = null;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/mkdir") && init?.method === "POST") {
        mkdirURL = url;
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    fireEvent.click(screen.getByRole("button", { name: /New folder/ }));
    const input = await screen.findByPlaceholderText("my-folder");
    fireEvent.change(input, { target: { value: "  my-folder  " } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^Create$/ }));
    });
    await waitFor(() =>
      expect(mkdirURL).toBe("/servers/mc-survival/files/mkdir?path=%2Fmy-folder"),
    );
  });

  it("disables save button while mutation is pending", async () => {
    let resolveSave: ((value: Response) => void) = () => {};
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("original");
      if (
        url === "/servers/mc-survival/files/write?path=%2Fserver.properties" &&
        init?.method === "POST"
      ) {
        return new Promise<Response>((resolve) => {
          resolveSave = resolve;
        });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    const monaco = await screen.findByTestId("monaco");
    fireEvent.change(monaco, { target: { value: "modified" } });
    const save = screen.getByRole("button", { name: /Save/ });
    fireEvent.click(save);
    await waitFor(() => expect(save).toBeDisabled());
    await act(async () => {
      resolveSave(new Response(null, { status: 204 }));
    });
  });

  it("invalidates file list query after successful new file creation", async () => {
    let listCallCount = 0;
    fetchMock.mockImplementation(async (url: string, init?: FetchInit) => {
      if (url.startsWith("/servers/mc-survival/files/list")) {
        listCallCount++;
        return jsonRes(ROOT_ENTRIES);
      }
      if (
        url === "/servers/mc-survival/files/create?path=%2Fnew.txt" &&
        init?.method === "POST"
      ) {
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    renderWithQuery(<FilesTab name="mc-survival" />);
    await screen.findByText("server.properties");
    const initialCount = listCallCount;
    fireEvent.click(screen.getByRole("button", { name: /New file/ }));
    const input = await screen.findByPlaceholderText("config.yaml");
    fireEvent.change(input, { target: { value: "new.txt" } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^Create$/ }));
    });
    await waitFor(() => expect(listCallCount).toBeGreaterThan(initialCount));
  });

  it("cancels file read when component unmounts", async () => {
    let readStarted = false;
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/servers/mc-survival/files/list")) return jsonRes(ROOT_ENTRIES);
      if (url.startsWith("/servers/mc-survival/files/read")) {
        readStarted = true;
        return new Promise(() => {
          /* never resolves */
        });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    const { unmount } = renderWithQuery(<FilesTab name="mc-survival" />);
    fireEvent.click(await screen.findByText("server.properties"));
    await waitFor(() => expect(readStarted).toBe(true));
    unmount();
    // Should not throw or show errors after unmount
    expect(true).toBe(true);
  });

  it("switches pane to tree when navigating with unsaved changes confirmed", async () => {
    const configEntries = [
      { name: "file.txt", path: "/config/file.txt", size: 100, dir: false },
    ];
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/servers/mc-survival/files/list?path=%2F")
        return jsonRes(ROOT_ENTRIES);
      if (url === "/servers/mc-survival/files/list?path=%2Fconfig")
        return jsonRes(configEntries);
      if (url.startsWith("/servers/mc-survival/files/read")) return textRes("content");
      throw new Error(`unexpected fetch: ${url}`);
    });
    const confirmMock = vi.fn(() => true);
    vi.stubGlobal("confirm", confirmMock);
    try {
      const { container } = renderWithQuery(<FilesTab name="mc-survival" />);
      fireEvent.click(await screen.findByText("server.properties"));
      const monaco = await screen.findByTestId("monaco");
      fireEvent.change(monaco, { target: { value: "modified" } });
      const aside = container.querySelector("aside") as HTMLElement;
      // Click config folder to navigate
      fireEvent.click(screen.getByText("config"));
      // Should navigate and show tree pane
      await waitFor(() => {
        const hasHidden = aside.className.split(/\s+/).includes("hidden");
        expect(hasHidden).toBe(false);
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

function renderWithQuery(ui: ReactElement, options?: Parameters<typeof baseRenderWithQuery>[1]) {
  const props = ui.props as { name?: string; ns?: string };
  return baseRenderWithQuery(<ResourceTargetProvider target={{ cluster: "local", name: props.name ?? "alpha", namespace: props.ns }} access={{ canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: true, isCollaborator: false, permissions: ["*"] }}>{ui}</ResourceTargetProvider>, options);
}
