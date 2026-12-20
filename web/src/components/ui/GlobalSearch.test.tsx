import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, fireEvent } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { createDashboardQueryClient } from "@/lib/queryClient";
import { GlobalSearch } from "./GlobalSearch";
import type { GameServer } from "@/types";

// Mock the router navigation
const navigateMock = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigateMock,
}));

describe("GlobalSearch", () => {
  beforeEach(() => {
    navigateMock.mockReset();
  afterEach(() => { vi.unstubAllEnvs(); });
  });

  it("renders a search input with placeholder", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [] })
      )
    );

    renderWithQuery(<GlobalSearch />);

    const input = screen.getByTestId("search-input");
    expect(input).toBeInTheDocument();
    expect(input).toHaveAttribute("placeholder", "Search servers…");
    expect(input).toHaveAttribute("aria-label", "Search servers");
  });

  it("displays matching servers in a dropdown", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-creative", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "mc");

    await waitFor(() => {
      expect(screen.getByTestId(searchId("mc-survival"))).toBeInTheDocument();
      expect(screen.getByTestId(searchId("mc-creative"))).toBeInTheDocument();
    });
  });

  it("filters servers by name", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-creative", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "rust-server", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "creative");

    await waitFor(() => {
      expect(screen.getByTestId(searchId("mc-creative"))).toBeInTheDocument();
      expect(screen.queryByTestId(searchId("mc-survival"))).not.toBeInTheDocument();
      expect(screen.queryByTestId(searchId("rust-server"))).not.toBeInTheDocument();
    });
  });

  it("shows 'No servers match.' when no results", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({
          items: [
            {
              metadata: { name: "mc-survival", namespace: "default" },
            } as GameServer,
          ],
        })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "nonexistent");

    await waitFor(() => {
      expect(screen.getByText("No servers match.")).toBeInTheDocument();
    });
  });

  it("limits results to 6 servers", async () => {
    const servers: GameServer[] = Array.from({ length: 10 }, (_, i) => ({
      metadata: { name: `server-${i}`, namespace: "default" },
    } as GameServer));

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "server");

    await waitFor(() => {
      const results = screen.getAllByRole("option");
      expect(results).toHaveLength(6);
    });
  });

  it.each([403, 404])("withdraws old search matches on the first denied refresh (%i)", async (status) => {
    const target = { cluster: "west", namespace: "games", name: "survival", uid: "private" };
    server.use(http.get("/fleet/servers", () => HttpResponse.json({
      items: [{ target, permissions: [], resource: { metadata: target } }],
      totalReturned: 1, partial: false, issues: [],
    })));
    const client = createDashboardQueryClient();
    renderWithQuery(<GlobalSearch />, { client });
    const input = screen.getByTestId("search-input");
    await userEvent.type(input, "survival");
    await screen.findByText("west / games");
    const denied = vi.fn(() => new HttpResponse(null, { status }));
    server.use(http.get("/fleet/servers", denied));
    await act(async () => { await client.invalidateQueries({ queryKey: ["fleet", "servers"] }); });
    expect(await screen.findByText("Search is unavailable.")).toBeInTheDocument();
    expect(denied).toHaveBeenCalledOnce();
    expect(screen.queryByText("west / games")).toBeNull();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it.each([false, true])("tracks keyboard selection through a fleet refresh (replacement: %s)", async (replace) => {
    const selected = { cluster: "west", namespace: "games", name: "survival", uid: "original" };
    const sibling = { ...selected, cluster: "east", uid: "other" };
    const updated = replace ? { ...selected, uid: "replacement" } : selected;
    let targets = [selected, sibling];
    server.use(http.get("/fleet/servers", () => HttpResponse.json({
      items: targets.map(target => ({ target, permissions: [], resource: { metadata: target } })),
      totalReturned: targets.length, partial: false, issues: [],
    })));
    const {client} = renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");
    await userEvent.type(input, "survival");
    await screen.findByText("west / games");
    await userEvent.keyboard("{ArrowDown}");
    expect(screen.getByText("west / games").closest("[role=option]")).toHaveAttribute("aria-selected", "true");
    targets = [sibling, updated];
    await act(async () => { await client.invalidateQueries({ queryKey: ["fleet", "servers"] }); });
    await waitFor(() => expect(screen.getAllByRole("option")[0]).toHaveTextContent("east / games"));
    expect(screen.getByText("east / games").closest("[role=option]")).toHaveAttribute("aria-selected", "false");
    expect(screen.getByText("west / games").closest("[role=option]")).toHaveAttribute("aria-selected", String(!replace));
    await userEvent.keyboard("{Enter}");
    if (replace) {
      expect(navigateMock).not.toHaveBeenCalled();
      await userEvent.keyboard("{ArrowDown}{ArrowDown}{Enter}");
    }
    expect(navigateMock).toHaveBeenCalledExactlyOnceWith({
      to: "/servers/$name", params: { name: updated.name },
      search: { cluster: updated.cluster, ns: updated.namespace, uid: updated.uid },
    });
  });

  it("navigates to server on Enter key with first match", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-creative", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input") as HTMLInputElement;

    await userEvent.type(input, "mc");
    await screen.findByTestId(searchId("mc-survival"));
    fireEvent.keyDown(input, { key: "Enter" });

    await waitFor(() => {
      expect(navigateMock).toHaveBeenCalledWith({
        to: "/servers/$name",
        params: { name: "mc-survival" },
        search: { cluster: "local", ns: "default", uid: "local/default/mc-survival" },
      });
    });
  });

  it("navigates to selected server on Enter after arrow navigation", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-creative", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input") as HTMLInputElement;

    await userEvent.type(input, "mc");

    await waitFor(() => {
      expect(screen.getByTestId(searchId("mc-survival"))).toBeInTheDocument();
    });

    // Arrow down to move selection from -1 → 0 (mc-survival) → 1 (mc-creative)
    await userEvent.keyboard("{ArrowDown}{ArrowDown}");

    // Verify mc-creative is highlighted via aria-selected
    const mcCreativeOption = screen.getByTestId(searchId("mc-creative"));
    await waitFor(() => {
      expect(mcCreativeOption).toHaveAttribute("aria-selected", "true");
    });

    // Enter should navigate to mc-creative
    await userEvent.keyboard("{Enter}");

    await waitFor(() => {
      expect(navigateMock).toHaveBeenCalledWith({
        to: "/servers/$name",
        params: { name: "mc-creative" },
        search: { cluster: "local", ns: "default", uid: "local/default/mc-creative" },
      });
    });
  });

  it("closes dropdown on Escape key", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input") as HTMLInputElement;

    await userEvent.type(input, "mc");

    await waitFor(() => {
      expect(screen.getByTestId(searchId("mc-survival"))).toBeInTheDocument();
    });

    fireEvent.keyDown(input, { key: "Escape" });

    await waitFor(() => {
      expect(screen.queryByTestId(searchId("mc-survival"))).not.toBeInTheDocument();
    });
  });

  it.each(["/", "/demo/"])("links and navigates to the same UID under %s", async (base) => {
    vi.stubEnv("BASE_URL", base);
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "mc");

    const result = await screen.findByTestId(searchId("mc-survival"));
    const link = result.querySelector("a")!;
    const url = new URL(link.href);
    expect(url.pathname).toBe(base + "servers/mc-survival");
    expect(Object.fromEntries(url.searchParams)).toEqual({
      cluster: "local", ns: "default", uid: "local/default/mc-survival",
    });
    await userEvent.click(link);

    await waitFor(() => {
      expect(navigateMock).toHaveBeenCalledWith({
        to: "/servers/$name",
        params: { name: "mc-survival" },
        search: { cluster: "local", ns: "default", uid: "local/default/mc-survival" },
      });
    });
  });

  it("clears search and closes dropdown on successful navigation", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input") as HTMLInputElement;

    await userEvent.type(input, "mc");

    const result = await screen.findByTestId(searchId("mc-survival"));
    await userEvent.click(result.querySelector("a")!);

    await waitFor(() => {
      expect(input.value).toBe("");
    });
  });

  it("supports ArrowUp and ArrowDown navigation", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-creative", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-adventure", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input") as HTMLInputElement;

    await userEvent.type(input, "mc");

    await waitFor(() => {
      expect(screen.getByTestId(searchId("mc-survival"))).toBeInTheDocument();
    });

    // Arrow down and up should not throw errors
    await userEvent.keyboard("{ArrowDown}");
    await userEvent.keyboard("{ArrowDown}");
    await userEvent.keyboard("{ArrowUp}");

    // Results should still be visible
    expect(screen.getByTestId(searchId("mc-survival"))).toBeInTheDocument();
    expect(screen.getByTestId(searchId("mc-creative"))).toBeInTheDocument();
    expect(screen.getByTestId(searchId("mc-adventure"))).toBeInTheDocument();
  });

  it("highlights results on mouse enter", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
      {
        metadata: { name: "mc-creative", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "mc");

    const survival = await screen.findByTestId(searchId("mc-survival"));
    const creative = screen.getByTestId(searchId("mc-creative"));

    // Mouse enter should not throw error
    fireEvent.mouseEnter(creative);

    // Both items should still be in the document
    expect(survival).toBeInTheDocument();
    expect(creative).toBeInTheDocument();
  });

  it("does not show dropdown when query is empty", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({
          items: [
            {
              metadata: { name: "mc-survival", namespace: "default" },
            } as GameServer,
          ],
        })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    // Focus without typing
    await userEvent.click(input);

    // Dropdown should not be visible for empty query
    expect(screen.queryByText("No servers match.")).not.toBeInTheDocument();
    expect(screen.queryByTestId(searchId("mc-survival"))).not.toBeInTheDocument();
  });

  it("opens dropdown on focus if query is not empty", async () => {
    const servers: GameServer[] = [
      {
        metadata: { name: "mc-survival", namespace: "default" },
      } as GameServer,
    ];

    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: servers })
      )
    );

    renderWithQuery(<GlobalSearch />);
    const input = screen.getByTestId("search-input");

    await userEvent.type(input, "mc");
    await screen.findByTestId(searchId("mc-survival"));
    vi.useFakeTimers();
    try {
      act(() => { input.blur(); });
      act(() => { input.focus(); });
      act(() => { vi.advanceTimersByTime(150); });
      expect(input).toHaveFocus();
      expect(input).toHaveAttribute("aria-expanded", "true");
      expect(screen.getByTestId(searchId("mc-survival"))).toBeVisible();
    } finally {
      vi.useRealTimers();
    }
  });
});

function searchId(name: string): string {
  return `search-result-${JSON.stringify(["local", "default", name, `local/default/${name}`])}`;
}
