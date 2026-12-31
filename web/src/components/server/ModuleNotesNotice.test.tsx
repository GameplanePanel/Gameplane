import { describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { importantNote, makeServerModuleNotes } from "@/test/moduleNotes";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import type { ServerModuleNotes } from "@/types";
import { ModuleNotesNotice } from "./ModuleNotesNotice";

const target = { cluster: "local", namespace: "games", name: "alpha", uid: "alpha-uid" };
const note = { version: "2.0.0", important: true, notes: importantNote };
const done = { runsVersion: "2.0.0", installedVersion: "2.0.0", offeredVersion: "2.0.0", done: [note] };

function show(notes: Partial<ServerModuleNotes>, { onRequest = false, editor = true } = {}) {
  let current = makeServerModuleNotes(notes);
  const reads: string[] = [];
  server.use(http.get("/servers/alpha/module-notes", ({ request }) => {
    reads.push(new URL(request.url).search);
    return HttpResponse.json(current);
  }));
  const access = {
    canWrite: editor, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false,
    availableActions: ["server.view", ...(editor ? ["settings.general.edit"] : [])],
  };
  const { container } = renderWithQuery(
    <ResourceTargetProvider target={target} access={access}>
      <ModuleNotesNotice name="alpha" ns="games" onRequest={onRequest} />
    </ResourceTargetProvider>,
  );
  return { reads, container, set: (next: Partial<ServerModuleNotes>) => { current = makeServerModuleNotes(next); } };
}

describe("ModuleNotesNotice", () => {
  it("shows the note of an offered version, shortened, without a way to dismiss it", async () => {
    show({ offeredVersion: "2.0.0", ahead: [note] });
    expect(await screen.findByText("This server runs 1.0.0. Version 2.0.0 is not installed yet.")).toBeVisible();
    expect(screen.queryByText(/kubectl/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Show the whole note" }));
    expect(screen.getByText(/kubectl/)).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Show less" }));
    expect(screen.queryByText(/kubectl/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  });

  it.each([
    [true, /still runs 1\.0\.0\. It takes the new version when someone applies it\./],
    [false, /still runs 1\.0\.0\. It takes the new version at its next start\./],
  ])("says which version the server really runs (on request: %s)", async (onRequest, text) => {
    show({ installedVersion: "2.0.0", offeredVersion: "2.0.0", ahead: [note] }, { onRequest });
    expect(await screen.findByText(text)).toBeVisible();
  });

  it("dismisses the notes of the version that the server runs", async () => {
    let sent: unknown;
    const page = show(done);
    server.use(http.post("/servers/alpha/module-notes/dismiss", async ({ request }) => {
      sent = await request.json();
      page.set({});
      return new HttpResponse(null, { status: 204 });
    }));
    expect(await screen.findByText("This server runs 2.0.0 since the last update.")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(screen.queryByText(/since the last update/)).toBeNull());
    expect(sent).toEqual({ version: "2.0.0" });
  });

  it("shows the notice to a viewer without the button", async () => {
    show(done, { editor: false });
    expect(await screen.findByText("This server runs 2.0.0 since the last update.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  });

  it("reads again when the server moved on, and reports other failures", async () => {
    const page = show(done);
    let status = 409;
    server.use(http.post("/servers/alpha/module-notes/dismiss", () => new HttpResponse("no luck", { status })));
    await userEvent.click(await screen.findByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(page.reads).toHaveLength(2));
    expect(screen.queryByText("no luck")).toBeNull();
    status = 500;
    await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(await screen.findByText("no luck")).toBeVisible();
  });

  it.each<[string, Partial<ServerModuleNotes>, RegExp, boolean]>([
    ["offered", { offeredVersion: "2.0.0" }, /^This server runs 1\.0\.0\. Version 2\.0\.0 is not installed yet, and its release notes cannot be read/, false],
    ["installed", { installedVersion: "2.0.0", offeredVersion: "2.0.0" }, /installed version 2\.0\.0 cannot be read/, false],
    ["running", { ...done, done: [] }, /since the last update, and its release notes cannot be read/, true],
  ])("warns about unreadable notes of the %s version", async (_, notes, text, dismissable) => {
    show({ ...notes, notesUnreadable: true });
    expect(await screen.findByText(text)).toBeVisible();
    expect(screen.queryAllByRole("button", { name: "Dismiss" })).toHaveLength(dismissable ? 1 : 0);
  });

  it("shows nothing without notes, and nothing when the API does not know them", async () => {
    const page = show({});
    await waitFor(() => expect(page.reads).toHaveLength(1));
    expect(screen.queryByRole("region")).toBeNull();
    server.use(http.get("/servers/alpha/module-notes", () => new HttpResponse(null, { status: 404 })));
    show({});
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
