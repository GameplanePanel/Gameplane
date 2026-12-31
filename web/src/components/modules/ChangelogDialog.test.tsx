import { describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { makeCatalog } from "@/test/factories";
import { makeModuleUpdate } from "@/test/moduleNotes";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import type { ChangelogState } from "@/types";
import { ChangelogDialog } from "./ChangelogDialog";

const installed = makeCatalog({ name: "valheim", displayName: "Valheim", moduleName: "valheim-copy", installed: true, installedVersion: "2.0.0" });

function answer(changelogState: ChangelogState) {
  const releases = changelogState === "Available" ? makeModuleUpdate().releases : [];
  return HttpResponse.json({ module: "valheim", version: "2.0.0", changelogState, releases });
}

describe("ChangelogDialog", () => {
  it("shows every note of an installed module", async () => {
    const onClose = vi.fn();
    server.use(http.get("/modules/valheim-copy/changelog", () => answer("Available")));
    renderWithQuery(<ChangelogDialog entry={installed} onClose={onClose} />);
    expect(await screen.findByText("Up to the installed version, 2.0.0")).toBeVisible();
    expect(screen.getAllByRole("article").map((a) => a.getAttribute("aria-label"))).toEqual(["2.0.0", "1.1.0", "1.0.2", "1.0.1"]);
    await userEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalled();
  });

  it("reads an offered module from the source that would install it", async () => {
    let source: string | null = null;
    server.use(http.get("/modules/catalog/valheim/changelog", ({ request }) => {
      source = new URL(request.url).searchParams.get("source");
      return answer("Available");
    }));
    renderWithQuery(<ChangelogDialog onClose={vi.fn()} entry={makeCatalog({
      name: "valheim", sources: [{ name: "empty", type: "oci", versions: [] }, { name: "full", type: "oci", versions: ["2.0.0"], latestVersion: "2.0.0" }],
    })} />);
    expect(await screen.findByText("Up to the offered version, 2.0.0")).toBeVisible();
    expect(source).toBe("full");
  });

  it.each([
    ["None", "This module has no release notes"],
    ["Invalid", "The release notes cannot be read"],
    ["Unverified", "The release notes cannot be read"],
  ] as const)("says it when the notes are %s", async (state, text) => {
    server.use(http.get("/modules/valheim-copy/changelog", () => answer(state)));
    renderWithQuery(<ChangelogDialog entry={installed} onClose={vi.fn()} />);
    expect(await screen.findByText(text)).toBeVisible();
    expect(screen.queryByRole("article")).toBeNull();
  });

  it("offers a retry after a failure", async () => {
    server.use(http.get("/modules/valheim-copy/changelog", () => new HttpResponse(null, { status: 503 })));
    renderWithQuery(<ChangelogDialog entry={installed} onClose={vi.fn()} />);
    await screen.findByText("Failed to load the release notes.");
    server.use(http.get("/modules/valheim-copy/changelog", () => answer("None")));
    await userEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(await screen.findByText("This module has no release notes")).toBeVisible();
  });
});
