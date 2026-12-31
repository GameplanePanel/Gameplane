import { describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { makeCatalog } from "@/test/factories";
import { makeModuleUpdate } from "@/test/moduleNotes";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import type { CatalogEntry, ModuleUpdate } from "@/types";
import { UpdateDialog } from "./UpdateDialog";

const entry = makeCatalog({
  name: "valheim", displayName: "Valheim", moduleName: "valheim-copy", installed: true,
  installedVersion: "1.0.0", latestVersion: "2.0.0", phase: "Ready",
});

function open(update: ModuleUpdate | (() => Response), over: Partial<CatalogEntry> = {}) {
  const sent: unknown[] = [];
  const answers: (() => Response)[] = [];
  server.use(
    http.get("/modules/valheim-copy/update", () => typeof update === "function" ? update() : HttpResponse.json(update)),
    http.post("/modules/valheim-copy/update", async ({ request }) => {
      sent.push(await request.json());
      return answers.shift()?.() ?? HttpResponse.json({});
    }),
  );
  const onUpdated = vi.fn();
  const onClose = vi.fn();
  renderWithQuery(<UpdateDialog entry={{ ...entry, ...over }} onClose={onClose} onUpdated={onUpdated} />);
  return { sent, answers, onUpdated, onClose, user: userEvent.setup() };
}

const button = () => screen.getByRole("button", { name: "Update" });
const versions = () => screen.getAllByRole("article").map((a) => a.getAttribute("aria-label"));
const upToDate = () => HttpResponse.json({ code: "module_up_to_date", message: "none" }, { status: 409 });

describe("UpdateDialog", () => {
  it("shows important notes first and updates only after the confirmation", async () => {
    const base = makeModuleUpdate();
    // The important note is not the newest one here.
    const { sent, user, onUpdated } = open({ ...base, releases: [{ version: "2.0.1", notes: "Small fix." }, ...base.releases], targetVersion: "2.0.1" });
    expect(await screen.findByRole("heading", { name: "Read this first" })).toBeVisible();
    expect(versions()).toEqual(["2.0.0", "2.0.1"]);
    expect(within(screen.getByRole("article", { name: "2.0.0" })).getByText("Important")).toBeVisible();
    expect(button()).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: "I have read the important notes" }));
    await user.click(button());
    await waitFor(() => expect(onUpdated).toHaveBeenCalledOnce());
    expect(sent).toEqual([{ version: "2.0.1", confirm: { version: "2.0.1", notesFingerprint: "sha256:first" } }]);
  });

  it("folds the older ordinary notes and lists the servers", async () => {
    const { user } = open(makeModuleUpdate());
    await user.click(await screen.findByRole("button", { name: "Show 2 older versions" }));
    expect(versions()).toEqual(["2.0.0", "1.1.0", "1.0.2", "1.0.1"]);
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual(expect.arrayContaining([
      "my-serverRestarts now", "weekendTakes it at the next start", "roleplayWaits until someone applies it",
    ]));
    expect(screen.getByText("And 1 server you cannot see.")).toBeVisible();
  });

  it("needs no confirmation without an important note, and names versions without a note", async () => {
    const { sent, user } = open(makeModuleUpdate({
      requiresConfirmation: false, targetVersion: "1.1.0", missingVersions: ["1.0.5", "1.0.4"],
      releases: [{ version: "1.1.0", notes: "Better." }], servers: { items: [], hidden: 0 },
    }));
    expect(await screen.findByRole("heading", { name: "Changes" })).toBeVisible();
    expect(screen.getByText("The author wrote no note for 1.0.5 and 1.0.4.")).toBeVisible();
    expect(screen.getByText("No server uses this module.")).toBeVisible();
    expect(screen.queryByRole("checkbox")).toBeNull();
    await user.click(button());
    await waitFor(() => expect(sent).toEqual([{ version: "1.1.0" }]));
  });

  it("keeps a module following its source", async () => {
    const { sent, user } = open(makeModuleUpdate({ follows: true, held: true }));
    await user.click(await screen.findByRole("checkbox"));
    await user.click(button());
    await waitFor(() => expect(sent).toEqual([{ confirm: { version: "2.0.0", notesFingerprint: "sha256:first" } }]));
  });

  it("says that there are no notes, and links only an https home page", async () => {
    open(makeModuleUpdate({ changelogState: "None", requiresConfirmation: false, releases: [], homepage: "https://valheim.example/" }));
    expect(await screen.findByText("This module has no release notes")).toBeVisible();
    expect(screen.getByRole("link", { name: /valheim\.example/ })).toHaveAttribute("href", "https://valheim.example/");
    expect(button()).toBeEnabled();
  });

  it.each(["Invalid", "Unverified", ""] as const)("asks before an update with notes in the state '%s'", async (changelogState) => {
    const { user } = open(makeModuleUpdate({ changelogState, releases: [], homepage: "javascript:alert(1)" }));
    expect(await screen.findByText("The release notes cannot be read")).toBeVisible();
    expect(screen.queryByRole("link")).toBeNull();
    expect(button()).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: "Update without the notes" }));
    expect(button()).toBeEnabled();
  });

  it("shows changed notes again and clears the confirmation", async () => {
    const { answers, sent, user, onUpdated } = open(makeModuleUpdate());
    const newer = makeModuleUpdate({ targetVersion: "3.0.0", notesFingerprint: "sha256:second", releases: [{ version: "3.0.0", important: true, notes: "Read again." }] });
    answers.push(() => HttpResponse.json({ code: "module_notes_changed", message: "changed", update: newer }, { status: 409 }));
    await user.click(await screen.findByRole("checkbox"));
    await user.click(button());
    expect(await screen.findByText(/A newer version came out/)).toBeVisible();
    expect(screen.getByText("Read again.")).toBeVisible();
    expect(screen.getByRole("checkbox")).not.toBeChecked();
    expect(button()).toBeDisabled();
    expect(onUpdated).not.toHaveBeenCalled();
    await user.click(screen.getByRole("checkbox"));
    await user.click(button());
    await waitFor(() => expect(onUpdated).toHaveBeenCalledOnce());
    expect(sent[1]).toEqual({ version: "3.0.0", confirm: { version: "3.0.0", notesFingerprint: "sha256:second" } });
  });

  it("stays open with the reason when the update fails", async () => {
    const { answers, user, onUpdated } = open(makeModuleUpdate({ requiresConfirmation: false }));
    answers.push(() => new HttpResponse("permission denied", { status: 403 }));
    await screen.findByRole("article", { name: "2.0.0" });
    await user.click(button());
    expect(await screen.findByText(/permission denied/)).toBeVisible();
    expect(onUpdated).not.toHaveBeenCalled();
  });

  it("closes when the module was updated by someone else", async () => {
    const { answers, user, onUpdated } = open(makeModuleUpdate({ requiresConfirmation: false }));
    answers.push(upToDate);
    await screen.findByRole("article", { name: "2.0.0" });
    await user.click(button());
    await waitFor(() => expect(onUpdated).toHaveBeenCalledOnce());
  });

  it("can still replace a version that left the catalog by an older one", async () => {
    const { sent, user } = open(upToDate, { phase: "Failed", installedVersion: "2.1.0", latestVersion: "2.0.0" });
    expect(await screen.findByText("The offered version is not newer than the installed one.")).toBeVisible();
    await user.click(button());
    await waitFor(() => expect(sent).toEqual([{ version: "2.0.0" }]));
  });

  it("offers no update when the module is up to date", async () => {
    open(upToDate, { installedVersion: "2.0.0" });
    expect(await screen.findByText("This module is up to date")).toBeVisible();
    expect(button()).toBeDisabled();
  });

  it("offers a retry when the notes cannot be loaded", async () => {
    let calls = 0;
    const { user } = open(() => ++calls === 1 ? new HttpResponse("down", { status: 503 }) : HttpResponse.json(makeModuleUpdate()));
    await user.click(await screen.findByRole("button", { name: /retry/i }));
    expect(await screen.findByRole("article", { name: "2.0.0" })).toBeVisible();
  });

  it("closes without an update", async () => {
    const { sent, user, onClose } = open(makeModuleUpdate());
    await user.click(await screen.findByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledOnce();
    expect(sent).toEqual([]);
  });
});
