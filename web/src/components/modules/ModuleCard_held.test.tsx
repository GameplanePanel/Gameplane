import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { makeCatalog } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import type { CatalogEntry } from "@/types";
import { ModuleCard } from "./ModuleCard";

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));

const update = {
  installed: true, moduleName: "valheim", phase: "Ready", installedVersion: "1.0.0", latestVersion: "2.0.0",
  installedFrom: "upstream", updateVersion: "2.0.0", updateImportant: true, changelogState: "Available",
} as const satisfies Partial<CatalogEntry>;

function show(over: Partial<CatalogEntry>) {
  const handlers = { onUpgrade: vi.fn(), onReleaseNotes: vi.fn() };
  renderWithQuery(<ModuleCard entry={makeCatalog(over)} {...handlers} />);
  return handlers;
}

describe("ModuleCard release notes", () => {
  it("shows a waiting update, its version and reason, and opens it for review", async () => {
    const { onUpgrade } = show({ ...update, heldUpdate: { version: "2.0.0", reason: "ImportantNotes" } });
    expect(screen.getByText("Update to v2.0.0 waits. It has important notes to confirm first.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Upgrade" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Review update" }));
    expect(onUpgrade).toHaveBeenCalledOnce();
  });

  it("says when an update waits because its notes cannot be read", () => {
    show({ ...update, changelogState: "Invalid", heldUpdate: { version: "2.0.0", reason: "NotesInvalid" } });
    expect(screen.getByText("Update to v2.0.0 waits. Its release notes cannot be read.")).toBeVisible();
  });

  it("marks an important update of a module with a fixed version", () => {
    show(update);
    expect(screen.getByText("v2.0.0 has important notes.")).toBeVisible();
    expect(screen.getByRole("button", { name: "Upgrade" })).toBeVisible();
  });

  it("does not call unreadable notes important", () => {
    show({ ...update, changelogState: "Unverified" });
    expect(screen.getByText("The release notes of v2.0.0 cannot be read.")).toBeVisible();
  });

  it("adds nothing to an ordinary update", () => {
    show({ ...update, updateImportant: undefined });
    expect(screen.queryByText(/important notes/)).toBeNull();
  });

  it("opens the history from its link", async () => {
    const { onReleaseNotes } = show({ changelogState: "Available" });
    await userEvent.click(screen.getByRole("button", { name: /^Release notes/ }));
    expect(onReleaseNotes).toHaveBeenCalledOnce();
  });

  it.each<[string, Partial<CatalogEntry>, boolean]>([
    ["no notes", { ...update, changelogState: "None" }, false],
    ["an operator without notes support", { ...update, changelogState: undefined }, false],
    ["a removed source", { ...update, changelogState: undefined, sources: [] }, true],
  ])("shows the link with %s only when it can lead somewhere", (_, over, shown) => {
    show(over);
    expect(screen.queryAllByRole("button", { name: /^Release notes/ })).toHaveLength(shown ? 1 : 0);
  });
});
