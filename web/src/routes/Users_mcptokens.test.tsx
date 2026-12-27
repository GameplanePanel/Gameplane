import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { UsersPage } from "./Users";

const usersList = vi.fn();
let identityError: Error | null = null;
vi.mock("@/lib/endpoints", () => ({
  Users: {
    list: () => usersList(),
    create: vi.fn(),
    update: vi.fn(),
    remove: vi.fn(),
    resetPassword: vi.fn(),
  },
  Roles: { list: vi.fn(async () => []) },
  Clusters: { list: vi.fn(async () => []) },
}));

const listUserMcpTokens = vi.fn();
const revokeUserMcpToken = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/api")>()),
  listUserMcpTokens: (id: number) => listUserMcpTokens(id),
  revokeUserMcpToken: (userId: number, tokenId: number) => revokeUserMcpToken(userId, tokenId),
}));

const tokenReader = (_me: unknown, perm: string) => ["users:read","userTokens:read"].includes(perm);
const canMock = vi.fn(tokenReader);
vi.mock("@/lib/auth", async (orig) => ({
  ...(await orig<typeof import("@/lib/auth")>()),
  useMe: () => ({
    data: { id: 1, username: "root", displayName: "Root", email: "r@x", role: "admin" },
    error: identityError,
    isLoading: false,
  }),
  can: (me: unknown, perm: string) => canMock(me, perm),
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...rest }: { children: ReactNode } & Record<string, unknown>) => <a {...rest}>{children}</a>,
}));

const collaborator = {
  id: 2,
  username: "smoke-collab",
  displayName: "",
  email: "",
  role: "viewer",
  provider: "local",
  createdAt: "2026-11-18T10:00:00Z",
  roleSource: "manual",
};

const tokens = [
  {
    id: 11,
    name: "collab-cli",
    prefix: "gpmcp_b7e2",
    createdAt: "2026-11-01T10:00:00Z",
    expiresAt: "2099-01-15T00:00:00Z",
    lastUsedAt: "2026-11-19T10:00:00Z",
    revokedAt: null,
  },
  {
    id: 12,
    name: "laptop",
    prefix: "gpmcp_5e1a",
    createdAt: "2026-11-02T10:00:00Z",
    expiresAt: "2000-12-12T00:00:00Z",
    lastUsedAt: null,
    revokedAt: null,
  },
  {
    id: 13,
    name: "retired",
    prefix: "gpmcp_0000",
    createdAt: "2026-11-02T10:00:00Z",
    expiresAt: "2099-12-12T00:00:00Z",
    lastUsedAt: null,
    revokedAt: "2026-11-05T10:00:00Z",
  },
];

async function openTokensDialog() {
  const user = userEvent.setup();
  renderWithQuery(<UsersPage />);
  await user.click(await screen.findByRole("button", { name: "Actions for smoke-collab" }));
  await user.click(await screen.findByRole("menuitem", { name: /MCP tokens/ }));
  return user;
}

beforeEach(() => {
  usersList.mockResolvedValue([collaborator]);
  listUserMcpTokens.mockResolvedValue({ items: tokens, editable: true });
  revokeUserMcpToken.mockResolvedValue(undefined);
  canMock.mockImplementation(tokenReader);
});

afterEach(() => {
  identityError = null;
  vi.clearAllMocks();
});

describe("UsersPage MCP tokens dialog", () => {
  it("lists the user's tokens with their state", async () => {
    await openTokensDialog();
    const dialog = await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" });
    expect(listUserMcpTokens).toHaveBeenCalledWith(2);
    expect(within(dialog).getByText("collab-cli")).toBeInTheDocument();
    expect(within(dialog).getByText("gpmcp_b7e2…")).toBeInTheDocument();
    expect(within(dialog).getByText("Expired")).toBeInTheDocument();
    expect(within(dialog).getByText("Revoked")).toBeInTheDocument();
    // Tokens 12 and 13 were never used, so the text appears twice.
    expect(within(dialog).getAllByText("Last used never")).toHaveLength(2);
  });

  it("hides Revoke from a token metadata reader", async () => {
    await openTokensDialog();
    const dialog = await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" });
    await within(dialog).findByText("collab-cli");
    expect(within(dialog).queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
  });

  it.each([undefined, false])("hides Revoke without a live per-account permission (%s)", async editable => {
    canMock.mockImplementation(() => true);
    listUserMcpTokens.mockResolvedValue({items: tokens, editable});
    await openTokensDialog();
    const dialog = within(await screen.findByRole("dialog", {name: "MCP tokens for smoke-collab"}));
    await dialog.findByText("collab-cli");
    expect(dialog.queryByRole("button", {name: "Revoke"})).toBeNull();
  });

  it("withdraws token revocation if the operator identity cannot refresh", async () => {
    canMock.mockImplementation(() => true);
    const view = renderWithQuery(<UsersPage />);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Actions for smoke-collab" }));
    await user.click(await screen.findByRole("menuitem", { name: /MCP tokens/ }));
    const drawer = within(await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" }));
    expect(await drawer.findByRole("button", { name: "Revoke" })).toBeEnabled();
    identityError = new TypeError("temporarily unavailable");
    view.rerender(<QueryClientProvider client={view.client}><UsersPage /></QueryClientProvider>);
    expect(drawer.getByRole("button", { name: "Close" })).toBeVisible();
    expect(drawer.queryByRole("button", { name: "Revoke" })).toBeNull();
    identityError = null;
    view.rerender(<QueryClientProvider client={view.client}><UsersPage /></QueryClientProvider>);
    expect(drawer.getByRole("button", { name: "Revoke" })).toBeEnabled();
    expect(revokeUserMcpToken).not.toHaveBeenCalled();
  });

  it("revokes an active token with users:manage and refreshes the list", async () => {
    canMock.mockImplementation(() => true);
    const user = await openTokensDialog();
    const dialog = await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" });
    const revokeButtons = await within(dialog).findAllByRole("button", { name: "Revoke" });
    expect(revokeButtons).toHaveLength(1);
    await user.click(revokeButtons[0]);
    await waitFor(() => expect(revokeUserMcpToken).toHaveBeenCalledWith(2, 11));
    await waitFor(() => expect(listUserMcpTokens.mock.calls.length).toBeGreaterThan(1));
  });

  it("locks revocations through the refresh and restores keyboard dismissal", async () => {
    canMock.mockImplementation(() => true);
    let finish!: () => void;
    const refreshing = new Promise<void>(resolve => { finish = resolve; });
    listUserMcpTokens.mockResolvedValueOnce({ items: tokens, editable: true })
      .mockImplementationOnce(async () => {
        await refreshing;
        return { items: tokens.slice(1), editable: false };
      });
    const user = await openTokensDialog();
    const dialog = await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" });
    const drawer = within(dialog);
    const revoke = await drawer.findByRole("button", { name: "Revoke" });
    const close = drawer.getByRole("button", { name: "Close" });
    try {
      await user.click(revoke);
      await waitFor(() => expect(listUserMcpTokens).toHaveBeenCalledTimes(2));
      await waitFor(() => expect(drawer.getByRole("heading", { name: "MCP tokens for smoke-collab" })).toHaveFocus());
      expect(close).toBeDisabled();
      expect(revoke).toBeDisabled();
      await user.keyboard("{Escape}");
      expect(dialog).toBeVisible();
      expect(revokeUserMcpToken).toHaveBeenCalledOnce();
    } finally {
      finish();
    }
    await waitFor(() => expect(close).toHaveFocus());
    expect(close).toBeEnabled();
    expect(drawer.queryByText("collab-cli")).toBeNull();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
  });

  it("shows the revoke error", async () => {
    canMock.mockImplementation(() => true);
    revokeUserMcpToken.mockRejectedValue(new Error("not allowed"));
    const user = await openTokensDialog();
    const dialog = await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" });
    await user.click(await within(dialog).findByRole("button", { name: "Revoke" }));
    expect(await within(dialog).findByText("not allowed")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Close" })).toHaveFocus();
    expect(listUserMcpTokens).toHaveBeenCalledTimes(2);
  });

  it("shows the empty text when the user has no tokens and closes", async () => {
    listUserMcpTokens.mockResolvedValue({ items: [] });
    const user = await openTokensDialog();
    const dialog = await screen.findByRole("dialog", { name: "MCP tokens for smoke-collab" });
    expect(await within(dialog).findByText("No MCP tokens.")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "MCP tokens for smoke-collab" })).not.toBeInTheDocument());
  });
});
