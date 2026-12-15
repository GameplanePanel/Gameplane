import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { FakeXHR } from "@/test/fakeXHR";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { makeRestore, makeServer } from "@/test/factories";
import { fixtureActions } from "@/test/serverActions";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import type { Restore, RestoreUploadStatus } from "@/types";
import { BackupsTab } from "./Backups";

const ALL = ["backups:read", "backups:restore", "schedules:read", "destinations:read"];

function renderTab() {
  const ui: ReactElement = (
    <ResourceTargetProvider
      target={{ cluster: "local", name: "alpha", namespace: "games", uid: "local/games/alpha" }}
      access={{ availableActions: fixtureActions(key => ALL.includes(key), false), canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: true, isCollaborator: false, permissions: ALL }}
    >
      <BackupsTab name="alpha" ns="games" />
    </ResourceTargetProvider>
  );
  return baseRenderWithQuery(ui);
}

// A checked plain archive waiting for the user, with the given upload status.
function reviewOf(upload: RestoreUploadStatus): Restore {
  return makeRestore({
    accessTarget: { name: "alpha", uid: "local/games/alpha" },
    metadata: { name: "restore-up-1", namespace: "games", generation: 4,uid:"uid-restore-1" },
    spec: { serverRef: { name: "alpha" }, upload: { fileName: "world.zip", format: "zip", declaredBytes: 10, confirmedTemplate: "minecraft-vanilla" } },
    status: { phase: "AwaitingConfirmation", upload },
  });
}

let current: Restore;
let confirmed: unknown;

beforeEach(() => {
  FakeXHR.instances = [];
  vi.stubGlobal("XMLHttpRequest", FakeXHR);
  confirmed = undefined;
  server.use(
    http.get("/servers/alpha", () => HttpResponse.json(makeServer({ metadata: { name: "alpha", namespace: "games", uid: "local/games/alpha" } }))),
    http.get("/restores/restore-up-1", () => HttpResponse.json(current)),
    http.post(/\/restores\/[^/]+:confirm(\?.*)?$/, async ({ request }) => {
      confirmed = await request.json();
      return new HttpResponse(null, { status: 204 });
    }),
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
});

// Walks the first two steps and answers the upload so the restore is polled.
async function sendFile() {
  const u = userEvent.setup({ applyAccept: false });
  await u.click(await screen.findByRole("button", { name: /^upload backup$/i }));
  const dialog = await screen.findByRole("dialog");
  await u.upload(screen.getByTestId("backup-archive-input"), new File([new Uint8Array(10)], "world.zip"));
  await u.click(within(dialog).getByRole("button", { name: /^next$/i }));
  await act(async () => { FakeXHR.instances[0].finish(202, JSON.stringify({ restore: "restore-up-1", restoreUid: "uid-restore-1" })); });
  return { u, dialog };
}

describe("BackupsTab upload backup: top folder choice", () => {
  it("names the top folder and offers both choices with none selected", async () => {
    current = reviewOf({ kind: "plain", topFolder: "world" });
    renderTab();
    const { dialog } = await sendFile();
    expect(await within(dialog).findByText('Every file is inside one folder, "world". Where should the files go?')).toBeInTheDocument();
    const keep = within(dialog).getByRole("radio", { name: /^keep the folder/i });
    const drop = within(dialog).getByRole("radio", { name: /^use the folder's contents/i });
    expect(keep).not.toBeChecked();
    expect(drop).not.toBeChecked();
    expect(dialog).toHaveTextContent("Files go into world/ on the data volume.");
    expect(dialog).toHaveTextContent("Files go to the top of the data volume.");
  });

  it("keeps Confirm restore disabled until a choice is made", async () => {
    current = reviewOf({ kind: "plain", topFolder: "world" });
    renderTab();
    const { u, dialog } = await sendFile();
    const confirm = await within(dialog).findByRole("button", { name: /^confirm restore$/i });
    expect(confirm).toBeDisabled();
    await u.click(within(dialog).getByRole("radio", { name: /^keep the folder/i }));
    await waitFor(() => expect(confirm).toBeEnabled());
  });

  it("requires a fresh choice when a poll returns another folder or generation", async () => {
    current = reviewOf({ kind: "plain", topFolder: "world" });
    const { client: queryClient } = renderTab();
    const { u, dialog } = await sendFile();
    const confirm = await within(dialog).findByRole("button", { name: /^confirm restore$/i });
    await u.click(within(dialog).getByRole("radio", { name: /^keep the folder/i }));
    await waitFor(() => expect(confirm).toBeEnabled());
    current = reviewOf({ kind: "plain", topFolder: "other" });
    current.metadata.generation = 5;
    await act(async () => { await queryClient.invalidateQueries({ queryKey: ["resource","local","games","upload-restore"] }); });
    expect(await within(dialog).findByText("Files go into other/ on the data volume.")).toBeInTheDocument();
    expect(within(dialog).getByRole("radio", { name: /^keep the folder/i })).not.toBeChecked();
    expect(confirm).toBeDisabled();
    expect(confirmed).toBeUndefined();
  });

  it("sends dropTopFolder false when the folder is kept", async () => {
    current = reviewOf({ kind: "plain", topFolder: "world" });
    renderTab();
    const { u, dialog } = await sendFile();
    await u.click(await within(dialog).findByRole("radio", { name: /^keep the folder/i }));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: /^confirm restore$/i })).toBeEnabled());
    await u.click(within(dialog).getByRole("button", { name: /^confirm restore$/i }));
    await waitFor(() => expect(confirmed).toEqual({ generation: 4,uid:"uid-restore-1", dropTopFolder: false }));
  });

  it("sends dropTopFolder true when only the contents are used", async () => {
    current = reviewOf({ kind: "plain", topFolder: "world" });
    renderTab();
    const { u, dialog } = await sendFile();
    await u.click(await within(dialog).findByRole("radio", { name: /^use the folder's contents/i }));
    expect(within(dialog).getByRole("radio", { name: /^use the folder's contents/i })).toBeChecked();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: /^confirm restore$/i })).toBeEnabled());
    await u.click(within(dialog).getByRole("button", { name: /^confirm restore$/i }));
    await waitFor(() => expect(confirmed).toEqual({ generation: 4,uid:"uid-restore-1", dropTopFolder: true }));
  });

  it("asks nothing and sends no choice for a plain archive without a top folder", async () => {
    current = reviewOf({ kind: "plain" });
    renderTab();
    const { u, dialog } = await sendFile();
    const confirm = await within(dialog).findByRole("button", { name: /^confirm restore$/i });
    expect(within(dialog).queryByRole("radio")).not.toBeInTheDocument();
    await waitFor(() => expect(confirm).toBeEnabled());
    await u.click(confirm);
    await waitFor(() => expect(confirmed).toEqual({ generation: 4,uid:"uid-restore-1" }));
  });

  it("refuses an inconsistent Gameplane folder projection which cannot be confirmed", async () => {
    current = reviewOf({ kind: "gameplane", topFolder: "world", manifest: { serverName: "alpha", templateName: "minecraft-vanilla" } });
    renderTab();
    const { dialog } = await sendFile();
    expect(await within(dialog).findByText("This replaces all data on alpha")).toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: /^confirm restore$/i })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("radio")).not.toBeInTheDocument();
  });
});
