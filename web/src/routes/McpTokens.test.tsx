import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { APIError } from "@/lib/api";
import { bindBrowserSession } from "@/lib/browserSession";
import { QueryClientProvider } from "@tanstack/react-query";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

const listMcpTokens = vi.fn();
const createMcpToken = vi.fn();
const revokeMcpToken = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/api")>()),
  listMcpTokens: () => listMcpTokens(),
  createMcpToken: (name: string, days: number) => createMcpToken(name, days),
  revokeMcpToken: (id: number) => revokeMcpToken(id),
}));

const canMock = vi.fn(() => false);
let currentUser = makeUser({ id:1,username:"root",role:"viewer" });
vi.mock("@/lib/auth", async (orig) => ({
  ...(await orig<typeof import("@/lib/auth")>()),
  useMe: () => ({ data: currentUser, error: null, isLoading: false }),
  can: (...args: unknown[]) => canMock(...(args as [])),
}));

import { McpTokensPage } from "./McpTokens";

const FUTURE = "2099-01-01T00:00:00Z";
const PAST = "2000-01-01T00:00:00Z";
const SECRET = "gpmcp_Zm9vYmFyYmF6cXV4SECRETTAILtoken9";
const tokenList = { queryKey: ["mcp-tokens", 1, "root"], exact: true };

const activeToken = {
  id: 1,
  name: "claude-desktop",
  prefix: "gpmcp_a1b2",
  createdAt: "2026-11-02T10:00:00Z",
  expiresAt: FUTURE,
  lastUsedAt: "2026-11-22T10:00:00Z",
  revokedAt: null,
};
const expiredToken = { ...activeToken, id: 2, name: "old-token", prefix: "gpmcp_7d0e", expiresAt: PAST, lastUsedAt: null };
const revokedToken = { ...activeToken, id: 3, name: "test", prefix: "gpmcp_c4b2", revokedAt: "2026-11-10T10:00:00Z" };

function issuedRow(name: string) {
  return { ...activeToken, lastUsedAt: null, id: 9, name, prefix: SECRET.slice(0, 10) };
}

function pendingTokenList() {
  type Result = { items: ReturnType<typeof issuedRow>[] };
  let complete!: (result: Result) => void;
  const promise = new Promise<Result>(resolve => { complete = resolve; });
  return { promise, complete };
}

beforeEach(() => {
  currentUser = makeUser({ id:1,username:"root",role:"viewer" });
  listMcpTokens.mockResolvedValue({ items: [activeToken, expiredToken, revokedToken] });
  createMcpToken.mockImplementation(async (name: string) => {
    const row = issuedRow(name);
    listMcpTokens.mockResolvedValue({ items: [row, activeToken, expiredToken, revokedToken] });
    return { ...row, token: SECRET };
  });
  revokeMcpToken.mockResolvedValue(undefined);
  canMock.mockReturnValue(false);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("McpTokensPage list", () => {
  it("shows active rows with Revoke and expired or revoked rows with badges and no Revoke", async () => {
    renderWithQuery(<McpTokensPage />);
    expect(await screen.findByText("claude-desktop")).toBeInTheDocument();
    expect(screen.getByText("Expired")).toBeInTheDocument();
    expect(screen.getByText("Revoked")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /^Revoke token / })).toHaveLength(1);
    expect(screen.getByText("Never")).toBeInTheDocument();
  });

  it("shows the empty state when the user has no tokens", async () => {
    listMcpTokens.mockResolvedValue({ items: [] });
    renderWithQuery(<McpTokensPage />);
    expect(await screen.findByText("No MCP tokens yet")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("shows the load error", async () => {
    listMcpTokens.mockRejectedValue(new Error("tokens unavailable"));
    renderWithQuery(<McpTokensPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent("tokens unavailable");
    expect(screen.queryByText("No MCP tokens yet")).not.toBeInTheDocument();
  });

  it("renders the settings nav with MCP tokens active and admin sections hidden without config:manage", async () => {
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    const current = screen.getByRole("link", { current: "page" });
    expect(current).toHaveTextContent("MCP tokens");
    expect(screen.queryByRole("button", { name: "General" })).not.toBeInTheDocument();
  });

  it("withdraws a confirmation if the token was revoked while the dialog was open", async () => {
    const {client} = renderWithQuery(<McpTokensPage />);
    await userEvent.click(await screen.findByRole("button",{name:"Revoke token claude-desktop"}));
    await screen.findByRole("alertdialog");
    listMcpTokens.mockResolvedValue({items:[{...activeToken, revokedAt:"2026-12-14T00:00:00Z"}]});
    await act(async () => { await client.refetchQueries({queryKey:["mcp-tokens"]}); });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.getByText("Revoked")).toBeVisible();
    expect(revokeMcpToken).not.toHaveBeenCalled();
  });
});

describe("McpTokensPage create flow", () => {
  it("shows only a newly listed token and never publishes the secret to either cache", async () => {
    const { client } = renderWithQuery(<McpTokensPage />);
    const user = userEvent.setup();
    const snapshots: string[] = [];
    const stop = client.getMutationCache().subscribe(event => {
      if (event.mutation) snapshots.push(JSON.stringify(event.mutation.state));
    });
    const metadata = issuedRow("fresh");
    const earlier = pendingTokenList();
    const listing = pendingTokenList();
    try {
      await screen.findByText(activeToken.name);
      listMcpTokens.mockReturnValueOnce(earlier.promise).mockReturnValueOnce(listing.promise);
      await act(async () => { void client.refetchQueries(tokenList); });
      expect(listMcpTokens).toHaveBeenCalledTimes(2);
      await user.click(screen.getByRole("button", { name: "Create token" }));
      await user.type(screen.getByLabelText("Name"), "fresh");
      await user.click(screen.getByRole("button", { name: "Create" }));
      await waitFor(() => expect(listMcpTokens).toHaveBeenCalledTimes(3));
      // A matching response from the pre-creation GET cannot confirm the issue.
      await act(async () => { earlier.complete({ items: [metadata] }); });
      expect(document.body.textContent).not.toContain(SECRET);
      expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
      listing.complete({ items: [metadata] });
      expect(await screen.findByRole("dialog", { name: "Token created" })).toBeVisible();
      expect(document.body.textContent).toContain(SECRET);
      expect(snapshots.length).toBeGreaterThan(0);
      expect(snapshots.join("")).not.toContain(SECRET);
      expect(JSON.stringify(client.getQueryCache().getAll().map(q => q.state))).not.toContain(SECRET);
    } finally {
      earlier.complete({ items: [] });
      listing.complete({ items: [] });
      stop();
    }
  });

  it("cannot confirm issuance from a replacement list with the same account key", async () => {
    const user = userEvent.setup();
    const { client, rerender } = renderWithQuery(<McpTokensPage />);
    await screen.findByText(activeToken.name);
    const listing = pendingTokenList();
    listMcpTokens.mockReturnValueOnce(listing.promise);
    try {
      await user.click(screen.getByRole("button", { name: "Create token" }));
      await user.type(screen.getByLabelText("Name"), "fresh");
      await user.click(screen.getByRole("button", { name: "Create" }));
      await waitFor(() => expect(client.isFetching(tokenList)).toBe(1));
      const restored = { items: [issuedRow("fresh")] };
      await act(async () => {
        client.removeQueries(tokenList);
        // Give the replacement a higher update count than the original.
        client.setQueryData(tokenList.queryKey, { items: [] });
        client.setQueryData(tokenList.queryKey, restored);
        listing.complete(restored);
      });
      // Reattach the page's observer to the replacement cache entry.
      rerender(<QueryClientProvider client={client}><McpTokensPage /></QueryClientProvider>);
      expect(await screen.findByRole("alert")).toHaveTextContent("Could not confirm the new token");
      expect(await screen.findByRole("button", { name: "Revoke token fresh" })).toBeVisible();
      expect(document.body.textContent).not.toContain(SECRET);
      expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
    } finally {
      listing.complete({ items: [] });
    }
  });

  it.each(["missing", "prefix", "expired", "revoked"])("withholds the secret when the new row is %s", async reason => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await screen.findByText(activeToken.name);
    const issued = issuedRow("fresh");
    const row = { ...issued, revokedAt: reason === "revoked" ? PAST : null };
    if (reason === "prefix") row.prefix = activeToken.prefix;
    if (reason === "expired") {
      row.expiresAt = PAST;
      createMcpToken.mockResolvedValueOnce({ ...row, token: SECRET });
    }
    listMcpTokens.mockResolvedValueOnce({ items: reason === "missing" ? [] : [row] });
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "fresh");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not confirm the new token");
    expect(document.body.textContent).not.toContain(SECRET);
    expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
  });

  it("drops the configuration and token after revocation, even if a later list restores the row", async () => {
    const user = userEvent.setup();
    const { client } = renderWithQuery(<McpTokensPage />);
    await screen.findByText(activeToken.name);
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "fresh");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(await screen.findByRole("dialog", { name: "Token created" })).toHaveTextContent(SECRET);
    await waitFor(() => expect(client.isFetching(tokenList)).toBe(0));
    const refresh = () => act(async () => { await client.refetchQueries(tokenList); });
    listMcpTokens.mockResolvedValue({ items: [{ ...issuedRow("fresh"), revokedAt: PAST }] });
    await refresh();
    await waitFor(() => expect(document.body.textContent).not.toContain(SECRET));
    await waitFor(() => expect(screen.queryByText(activeToken.name)).toBeNull());
    expect(screen.getByText("fresh")).toBeVisible();
    expect(screen.getByText("Revoked")).toBeVisible();
    listMcpTokens.mockResolvedValue({ items: [issuedRow("fresh")] });
    await refresh();
    expect(await screen.findByRole("button", { name: "Revoke token fresh" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it.each(["revoked", "missing", "removed", "denied"])(
    "forgets a %s token even when the same row returns before React renders",
    async reason => {
      const user = userEvent.setup();
      const writeText = vi.fn().mockResolvedValue(undefined);
      Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
      const { client, rerender } = renderWithQuery(<McpTokensPage />);
      await screen.findByText(activeToken.name);
      await user.click(screen.getByRole("button", { name: "Create token" }));
      await user.type(screen.getByLabelText("Name"), "fresh");
      await user.click(screen.getByRole("button", { name: "Create" }));
      const dialog = await screen.findByRole("dialog", { name: "Token created" });
      expect(dialog).toHaveTextContent(SECRET);
      const copies = within(dialog).getAllByRole("button", { name: "Copy" });
      expect(copies).toHaveLength(2);
      await waitFor(() => expect(client.isFetching(tokenList)).toBe(0));
      const row = issuedRow("fresh");
      await act(async () => {
        if (reason === "denied") {
          listMcpTokens.mockRejectedValueOnce(new APIError(403, "forbidden"));
          await client.refetchQueries(tokenList);
          expect(client.getQueryState(tokenList.queryKey)?.status).toBe("error");
        } else if (reason === "removed") {
          client.removeQueries(tokenList);
        } else {
          client.setQueryData(tokenList.queryKey, { items: reason === "missing" ? [] : [{ ...row, revokedAt: PAST }] });
        }
        client.setQueryData(tokenList.queryKey, { items: [row] });
        // Exercise both still-mounted handlers after removal. The others
        // must withdraw the dialog without any interaction.
        if (reason === "removed") {
          for (const button of copies) button.click();
        }
      });
      expect(writeText).not.toHaveBeenCalled();
      if (reason === "removed") {
        rerender(<QueryClientProvider client={client}><McpTokensPage /></QueryClientProvider>);
      }
      expect(await screen.findByRole("button", { name: "Revoke token fresh" })).toBeVisible();
      expect(screen.queryByRole("dialog", { name: "Token created" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
      expect(document.body.textContent).not.toContain(SECRET);
    },
  );

  it("refuses a clipboard action after a browser session change", async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderWithQuery(<McpTokensPage />);
    await user.click(await screen.findByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "fresh");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await screen.findByRole("heading", { name: "Token created" });
    bindBrowserSession();
    try {
      document.cookie = "gameplane_csrf=other-session; path=/";
      await user.click(screen.getAllByRole("button", { name: "Copy" })[1]);
      expect(writeText).not.toHaveBeenCalled();
      await waitFor(() => expect(document.body.textContent).not.toContain(SECRET));
    } finally {
      document.cookie = "gameplane_csrf=; max-age=0; path=/";
      bindBrowserSession();
    }
  });

  it.each(["denied","account"])("drops the one-time token on %s change and never shows it on recovery", async (reason) => {
    const user = userEvent.setup();
    const {client,rerender} = renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    await user.click(screen.getByRole("button", {name:"Create token"}));
    await user.type(screen.getByLabelText("Name"),"new-token");
    await user.click(screen.getByRole("button", {name:"Create"}));
    await screen.findByRole("heading",{name:"Token created"});
    expect(document.body.textContent).toContain(SECRET);
    await waitFor(() => expect(client.isFetching({queryKey:["mcp-tokens"]})).toBe(0));
    const actor = currentUser;
    if (reason === "denied") {
      listMcpTokens.mockRejectedValue(new APIError(403,"forbidden"));
      await act(async () => { await client.refetchQueries({queryKey:["mcp-tokens"]}); });
      await waitFor(() => expect(document.body.textContent).not.toContain(SECRET));
      await screen.findByRole("alert");
      expect(screen.queryByRole("button",{name:"Create token"})).toBeNull();
    } else {
      currentUser = makeUser({id:2,username:"other",role:"viewer"});
      listMcpTokens.mockResolvedValue({items:[]});
      rerender(<QueryClientProvider client={client}><McpTokensPage /></QueryClientProvider>);
      await screen.findByText("No MCP tokens yet");
    }
    expect(screen.queryByText("claude-desktop")).toBeNull();
    expect(document.body.textContent).not.toContain(SECRET);
    currentUser = actor;
    listMcpTokens.mockResolvedValue({items:[activeToken]});
    rerender(<QueryClientProvider client={client}><McpTokensPage /></QueryClientProvider>);
    await act(async () => { await client.refetchQueries({queryKey:["mcp-tokens"]}); });
    await screen.findByText("claude-desktop");
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it("creates a token, shows the secret once and drops it on Done", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");

    await user.click(screen.getByRole("button", { name: "Create token" }));
    const create = screen.getByRole("button", { name: "Create" });
    expect(create).toBeDisabled();
    await user.type(screen.getByLabelText("Name"), "  claude-desktop  ");
    expect(create).toBeEnabled();
    await user.click(create);

    expect(await screen.findByRole("heading", { name: "Token created" })).toBeInTheDocument();
    expect(createMcpToken).toHaveBeenCalledWith("claude-desktop", 30);
    expect(screen.getByText("Copy this token now. It will not be shown again.")).toBeInTheDocument();
    expect(document.querySelector("pre")?.textContent).toContain(SECRET);
    expect(document.querySelector("pre")?.textContent).toContain('"GAMEPLANE_MCP_TOKEN"');

    await user.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("heading", { name: "Token created" })).not.toBeInTheDocument());
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it("copies the full token and the client configuration to the clipboard", async () => {
    // userEvent.setup() installs its own clipboard stub, so mock after it.
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");

    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "claude-desktop");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await screen.findByRole("heading", { name: "Token created" });

    const copies = screen.getAllByRole("button", { name: "Copy" });
    expect(copies).toHaveLength(2);
    await user.click(copies[0]);
    expect(writeText).toHaveBeenLastCalledWith(SECRET);
    await user.click(copies[1]);
    expect(writeText).toHaveBeenLastCalledWith(expect.stringContaining(SECRET));
  });

  it("does not throw when the clipboard is refused", async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockRejectedValue(new Error("denied"));
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "x");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await screen.findByRole("heading", { name: "Token created" });
    await user.click(screen.getAllByRole("button", { name: "Copy" })[0]);
    expect(writeText).toHaveBeenCalled();
    expect(await screen.findByText("Copying failed. Select the text and copy it by hand.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Token created" })).toBeInTheDocument();
  });

  it("shows the create error and keeps the dialog open", async () => {
    createMcpToken.mockRejectedValue(new Error("name already used"));
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "dup");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(await screen.findByText("name already used")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Token created" })).not.toBeInTheDocument();
  });

  it("closes the create dialog on Cancel without creating a token", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Cancel" })).not.toBeInTheDocument());
    expect(createMcpToken).not.toHaveBeenCalled();
  });
});

describe("McpTokensPage revoke", () => {
  it("asks for confirmation and revokes the token", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await user.click(await screen.findByRole("button", { name: "Revoke token claude-desktop" }));

    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Revoke token claude-desktop?")).toBeInTheDocument();
    expect(within(dialog).getByText("Any MCP client using it stops working at once.")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Revoke" }));

    await waitFor(() => expect(revokeMcpToken).toHaveBeenCalledWith(1));
  });

  it("closes the revoke confirmation on Cancel without revoking", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await user.click(await screen.findByRole("button", { name: "Revoke token claude-desktop" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    expect(revokeMcpToken).not.toHaveBeenCalled();
  });

  it("shows the revoke error inside the confirmation and clears it when the dialog closes", async () => {
    revokeMcpToken.mockRejectedValue(new Error("revoke refused"));
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await user.click(await screen.findByRole("button", { name: "Revoke token claude-desktop" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Revoke" }));
    expect(await within(dialog).findByText("revoke refused")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());

    await user.click(await screen.findByRole("button", { name: "Revoke token claude-desktop" }));
    const reopened = await screen.findByRole("alertdialog");
    expect(within(reopened).queryByText("revoke refused")).not.toBeInTheDocument();
  });

  it("closes the confirmation and refetches the list after a successful revoke", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await user.click(await screen.findByRole("button", { name: "Revoke token claude-desktop" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Revoke" }));

    await waitFor(() => expect(revokeMcpToken).toHaveBeenCalledWith(1));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    await waitFor(() => expect(listMcpTokens.mock.calls.length).toBeGreaterThan(1));
  });
});

describe("McpTokensPage create options and dismissal", () => {
  it("creates the token with the lifetime picked in the select", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.click(screen.getByRole("button", { name: /Expires in/ }));
    await user.click(await screen.findByRole("option", { name: "90 days" }));
    await user.type(screen.getByLabelText("Name"), "long-lived");
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() => expect(createMcpToken).toHaveBeenCalledWith("long-lived", 90));
  });

  it("dismisses the create dialog with Escape without creating a token", async () => {
    const user = userEvent.setup();
    renderWithQuery(<McpTokensPage />);
    await screen.findByText("claude-desktop");
    await user.click(screen.getByRole("button", { name: "Create token" }));
    await user.type(screen.getByLabelText("Name"), "discard me");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("button", { name: "Cancel" })).not.toBeInTheDocument());
    expect(createMcpToken).not.toHaveBeenCalled();
  });
});
