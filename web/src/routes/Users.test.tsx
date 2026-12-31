import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { UsersPage } from "./Users";
import { APIError } from "@/lib/api";
import type { ExtendedUser } from "@/types";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";

// The page calls Users.* and Roles.* from `@/lib/endpoints`. Stub the
// whole module so we can assert the right calls were made without
// spinning up a fetch mock.
const list = vi.fn();
const update = vi.fn();
const remove = vi.fn();
const resetPassword = vi.fn();
const create = vi.fn();
const bindings = vi.fn();
const addBinding = vi.fn();
const removeBinding = vi.fn();
const rolesList = vi.fn();
const clustersList = vi.fn();
const catalog = vi.fn();
const rolesCreate = vi.fn();
const rolesUpdate = vi.fn();
const rolesRemove = vi.fn();
vi.mock("@/lib/endpoints", () => ({
  Users: {
    list: () => list(),
    update: (id: number, body: unknown) => update(id, body),
    remove: (id: number) => remove(id),
    resetPassword: (id: number, pw: string) => resetPassword(id, pw),
    create: (body: unknown) => create(body),
    bindings: (id: number) => bindings(id),
    addBinding: (id: number, body: unknown) => addBinding(id, body),
    removeBinding: (id: number, r: string, ns: string, cluster: string) => removeBinding(id, r, ns, cluster),
  },
  Clusters: { list: () => clustersList() },
  Roles: {
    list: () => rolesList(),
    catalog: () => catalog(),
    create: (body: unknown) => rolesCreate(body),
    update: (name: string, body: unknown) => rolesUpdate(name, body),
    remove: (name: string) => rolesRemove(name),
  },
}));

const useMeMock = vi.fn();
// Keep the real can(); only stub useMe.
vi.mock("@/lib/auth", async (orig) => ({
  ...(await orig<typeof import("@/lib/auth")>()),
  useMe: () => useMeMock(),
}));

const ROLE_DEFS = [
  { name: "admin", description: "Full access.", builtin: true, permissions: ["*"], transferable: true },
  { name: "operator", description: "Manage servers.", builtin: true, permissions: ["servers:read", "servers:write"], editable:true, transferable:true },
  { name: "viewer", description: "Read-only.", builtin: true, permissions: ["servers:read"], editable:true, transferable:true },
];
const CATALOG = {
  grantableKeys: ["servers:read","servers:write"],
  groups: [
    {
      resource: "servers",
      label: "Game servers",
      permissions: [
        { key: "servers:read", label: "View", namespaced: true },
        { key: "servers:write", label: "Manage", namespaced: true },
      ],
    },
  ],
};

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...rest }: { children: ReactNode } & Record<string, unknown>) => (
    <a {...rest}>{children}</a>
  ),
}));

const ALICE: ExtendedUser = {
  id: 2,
  editable: true,
  username: "alice",
  displayName: "Alice",
  email: "alice@example.com",
  role: "operator",
  provider: "local",
  createdAt: "2026-01-01T00:00:00Z",
};
const ME: ExtendedUser = {
  id: 1,
  editable: true,
  username: "root",
  displayName: "Root",
  email: "root@example.com",
  role: "admin",
  provider: "local",
  createdAt: "2026-01-01T00:00:00Z",
  permissions: { "*": ["*"] },
};

function renderPage() {
  return renderWithQuery(<UsersPage />);
}

beforeEach(() => {
  list.mockResolvedValue([ME, ALICE]);
  rolesList.mockResolvedValue(ROLE_DEFS);
  catalog.mockResolvedValue(CATALOG);
  bindings.mockResolvedValue([]);
  clustersList.mockResolvedValue({ items: [
    { name: "local", displayName: "Local", phase: "Healthy", canViewInventory: true },
    { name: "remote-1", displayName: "Chicago 2", phase: "Healthy", canViewInventory: false },
  ] });
  useMeMock.mockReturnValue({ data: ME, error: null, isLoading: false });
});

afterEach(() => {
  vi.resetAllMocks();
});

describe("UsersPage", () => {
  it.each(["roles:create", "roles:edit", "roles:delete"])("exposes only the panel authoring operation granted by %s", async (duty) => {
    useMeMock.mockReturnValue({data: {...ME, role:"role-author",permissions:{"*":["roles:read",duty,"servers:read"]}}});
    rolesList.mockResolvedValue([...ROLE_DEFS, {name:"ordinary",description:"",builtin:false,permissions:["servers:read"],transferable:true,editable:true,deletable:true}]);
    catalog.mockResolvedValue({...CATALOG,grantableKeys:["servers:read"]});
    const user=userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("tab", {name:/^Panel Roles/}));
    expect(await screen.findByText("ordinary")).toBeInTheDocument();
    await screen.findByRole("button",{name: duty==="roles:create" ? "New role" : duty==="roles:edit" ? "Edit" : "Delete"});
    for (const [permission,label] of [["roles:create","New role"],["roles:edit","Edit"],["roles:delete","Delete"]]) {
      const buttons=screen.queryAllByRole("button",{name:label});
      expect(buttons).toHaveLength(permission===duty ? 1 : 0);
    }
    if(duty==="roles:create") {
      await user.click(screen.getByRole("button",{name:"New role"}));
      expect(await screen.findByText("servers:read")).toBeInTheDocument();
      expect(screen.queryByText("servers:write")).toBeNull();
    }
  });
  it("renders the row for each user", async () => {
    renderPage();
    expect(await screen.findByText("alice")).toBeInTheDocument();
    expect(screen.getByText("root")).toBeInTheDocument();
    // Provider renders as a normalized badge (local → "Local").
    expect(screen.getAllByText("Local").length).toBeGreaterThan(0);
  });

  it("shows the email under the display name without duplicating it", async () => {
    const bob: ExtendedUser = {
      id: 3,
      username: "bob",
      displayName: "",
      email: "bob@example.com",
      role: "viewer",
      provider: "local",
      createdAt: "2026-01-01T00:00:00Z",
    };
    list.mockResolvedValue([ME, ALICE, bob]);
    renderPage();
    // Alice has a display name, so her email renders as a subline.
    expect(await screen.findByText("alice@example.com")).toBeInTheDocument();
    // Bob has no display name — his email already IS the name line, so it
    // must not repeat as a subline.
    expect(screen.getAllByText("bob@example.com").length).toBe(1);
  });

  it("opens the action menu for a row", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    expect(await screen.findByText("Edit user")).toBeInTheDocument();
    expect(screen.getByText("Reset password")).toBeInTheDocument();
    expect(screen.getByText("Delete user")).toBeInTheDocument();
  });

  it("submits an edit via PATCH", async () => {
    const user = userEvent.setup();
    update.mockResolvedValue({ ...ALICE, role: "admin" });
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));

    // HeroUI v3 Select doesn't expose displayValue; find by label and click to open
    const dialog = await screen.findByRole("dialog");
    const select = within(dialog).getByLabelText(/Primary role/);
    await user.click(select);
    // Click the "admin" option in the opened popover
    const adminOption = await screen.findByRole("option", { name: "admin" });
    await user.click(adminOption);

    await user.click(screen.getByRole("button", { name: /Save changes/i }));

    await waitFor(() => expect(update).toHaveBeenCalledWith(2, { role: "admin" }));
  });

  it("submits a password reset", async () => {
    const user = userEvent.setup();
    resetPassword.mockResolvedValue(undefined);
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Reset password"));

    const pw = await screen.findByPlaceholderText(/At least 12 bytes in UTF-8/i);
    await user.type(pw, "brand-new-password-1");
    await user.click(screen.getByRole("button", { name: "Set new password" }));

    await waitFor(() =>
      expect(resetPassword).toHaveBeenCalledWith(2, "brand-new-password-1"),
    );
  });

  it("blocks self-delete via the menu", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for root"));
    const deleteItem = await screen.findByRole("menuitem", { name: /Delete user/i });
    expect(deleteItem).toHaveAttribute("aria-disabled", "true");
    // Clicking a disabled menu item is a no-op; assert the
    // underlying mutation never fires.
    await user.click(deleteItem);
    expect(remove).not.toHaveBeenCalled();
  });

  it("confirms before deleting another user", async () => {
    const user = userEvent.setup();
    remove.mockResolvedValue(undefined);
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Delete user"));

    expect(await screen.findByText("Delete alice?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete user" }));
    await waitFor(() => expect(remove).toHaveBeenCalledWith(2));
  });
});

describe("UsersPage roles tab", () => {
  async function openRolesTab() {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("tab", { name: /Roles/i }));
    return user;
  }

  it("lists roles with a built-in badge", async () => {
    await openRolesTab();
    expect(await screen.findByText("operator")).toBeInTheDocument();
    expect(screen.getAllByText("built-in").length).toBeGreaterThan(0);
  });

  it("creates a custom role with selected permissions", async () => {
    rolesCreate.mockResolvedValue({
      name: "support",
      description: "",
      builtin: false,
      permissions: ["servers:read"],
    });
    const user = await openRolesTab();
    await user.click(await screen.findByRole("button", { name: /New role/i }));
    await user.type(await screen.findByPlaceholderText("support"), "support");
    await user.click(await screen.findByLabelText(/servers:read/));
    await user.click(screen.getByRole("button", { name: /Create role/i }));
    await waitFor(() =>
      expect(rolesCreate).toHaveBeenCalledWith(
        expect.objectContaining({ name: "support", permissions: ["servers:read"] }),
      ),
    );
  });

  it("does not offer to delete a built-in role", async () => {
    await openRolesTab();
    // operator is built-in: it can be edited but not deleted.
    await screen.findByText("operator");
    expect(screen.queryByLabelText("Remove operator in")).toBeNull();
    // The admin card offers neither edit nor delete.
    const cards = screen.getAllByText(/^built-in$/);
    expect(cards.length).toBe(3);
  });
});

describe("UsersPage audit quick-link", () => {
  it("shows an Audit log link for users with audit:read", async () => {
    renderPage();
    const link = await screen.findByText("Audit log");
    expect(link.closest("a")).toHaveAttribute("to", "/admin/audit");
  });

  it("hides the Audit log link from users without audit:read", async () => {
    useMeMock.mockReturnValue({
      data: { ...ME, permissions: { "*": ["users:manage","users:lookup"] } },
      error: null,
      isLoading: false,
    });
    renderPage();
    await screen.findByText("Invite user");
    expect(screen.queryByText("Audit log")).toBeNull();
  });
});

describe("UsersPage error handling", () => {
  it("displays error when users list fails to load", async () => {
    // The page's error banner only renders `error instanceof APIError`
    // (see UsersPage) — a plain Error, unlike what Users.list() actually
    // throws on a real failure, never renders it, so the page hung waiting
    // for text that would never appear.
    const error = new APIError(500, "");
    list.mockRejectedValue(error);
    renderPage();
    await screen.findByText(/Failed to load users/i);
  });
});

describe("UsersPage search/filter", () => {
  it("filters users by username", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.type(await screen.findByLabelText("Search users"), "alice");
    expect(await screen.findByText("alice")).toBeInTheDocument();
    expect(screen.queryByText("root")).not.toBeInTheDocument();
  });

  it("filters users by email", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.type(await screen.findByLabelText("Search users"), "alice@");
    expect(await screen.findByText("alice")).toBeInTheDocument();
  });

  it("shows all users when search is cleared", async () => {
    const user = userEvent.setup();
    renderPage();
    const search = await screen.findByLabelText("Search users");
    await user.type(search, "alice");
    expect(screen.queryByText("root")).not.toBeInTheDocument();
    await user.clear(search);
    expect(await screen.findByText("root")).toBeInTheDocument();
  });

  it("shows no results message when filter matches nothing", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.type(await screen.findByLabelText("Search users"), "nonexistent");
    expect(await screen.findByText("No entries.")).toBeInTheDocument();
  });
});

describe("UsersPage user row display", () => {
  it("shows role badge with correct styling for known roles", async () => {
    renderPage();
    const badge = await screen.findByText("operator");
    expect(badge).toHaveClass("bg-violet/15", "text-violet");
  });

  it("shows 'you' badge next to current user", async () => {
    renderPage();
    await screen.findByText("root");
    expect(screen.getByText("you")).toBeInTheDocument();
  });

  it("displays OIDC provider badge for OIDC users", async () => {
    const oidcUser: ExtendedUser = {
      id: 3,
      username: "oidc-user",
      displayName: "OIDC User",
      email: "oidc@example.com",
      role: "viewer",
      provider: "oidc",
      createdAt: "2026-01-01T00:00:00Z",
    };
    list.mockResolvedValue([ME, oidcUser]);
    renderPage();
    expect(await screen.findByText("OIDC")).toBeInTheDocument();
  });

  it("displays Pending provider badge for pending users", async () => {
    const pendingUser: ExtendedUser = {
      id: 4,
      username: "pending-user",
      displayName: "",
      email: "pending@example.com",
      role: "viewer",
      provider: "pending",
      createdAt: "2026-01-01T00:00:00Z",
    };
    list.mockResolvedValue([ME, pendingUser]);
    renderPage();
    expect(await screen.findByText("Pending")).toBeInTheDocument();
  });

  it("disables reset password for OIDC users", async () => {
    const user = userEvent.setup();
    const oidcUser: ExtendedUser = {
      editable: true,
      id: 3,
      username: "oidc-user",
      displayName: "OIDC User",
      email: "oidc@example.com",
      role: "viewer",
      provider: "oidc",
      createdAt: "2026-01-01T00:00:00Z",
    };
    list.mockResolvedValue([ME, oidcUser]);
    renderPage();
    await user.click(await screen.findByLabelText("Actions for oidc-user"));
    const resetItem = await screen.findByRole("menuitem", { name: /Reset password/i });
    expect(resetItem).toHaveAttribute("aria-disabled", "true");
    expect(resetItem).toHaveAttribute("aria-label", expect.stringContaining("OIDC-managed"));
  });
});

describe("account setup renewal", () => {
  it("creates a pending user without delivery and allows private setup only once it is available", async () => {
    const user = userEvent.setup();
    const person = {...ALICE, id: 7, username: "new-player", email: "", provider: "pending"};
    create.mockImplementation(() => {
      list.mockResolvedValue([ME, person]);
      return Promise.resolve({id: person.id, account: {status: "pending", userId: person.id}});
    });
    const issue = vi.fn();
    const setupUrl = "https://panel.test/login#invite=after-enabling";
    server.use(
      http.get("/users/invitations/options", () => HttpResponse.json({setupLinks: false, emailInvites: false})),
      http.post("/users/7/invitation", () => {
        issue();
        return HttpResponse.json({userId: person.id, status: "manual", setupUrl});
      }),
    );
    const {client} = renderPage();
    await user.click(await screen.findByRole("button", {name: "Invite user"}));
    const dialog = within(await screen.findByRole("dialog"));
    await user.type(dialog.getByLabelText("Username"), person.username);
    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option", {name: "Assigned servers only"}));
    const email = dialog.getByLabelText("Email");
    await user.type(email, "new-player@example.test");
    expect(await dialog.findByText(/Email delivery is unavailable/)).toBeVisible();
    expect(dialog.getByRole("button", {name: "Send invitation"})).toBeDisabled();
    await user.clear(email);
    expect(dialog.getByText(/No setup link will be sent/)).toBeVisible();
    await user.click(dialog.getByRole("button", {name: "Create pending account"}));
    const receipt = within(await screen.findByRole("dialog", {name: "Account setup"}));
    expect(receipt.getByText(/account is awaiting setup/)).toBeVisible();
    expect(receipt.queryByLabelText("Private setup link")).toBeNull();
    await user.click(receipt.getByRole("button", {name: "Done"}));
    await user.click(await screen.findByLabelText("Actions for new-player"));
    await screen.findByRole("menuitem", {name: "Edit user"});
    expect(screen.queryByRole("menuitem", {name: "Account setup"})).toBeNull();
    expect(screen.queryByRole("menuitem", {name: "Reset password"})).toBeNull();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(issue).not.toHaveBeenCalled();
    list.mockResolvedValue([ME, {...person, enrollment: "manual"}]);
    await act(async () => { await client.invalidateQueries({queryKey: ["users"]}); });
    await user.click(await screen.findByLabelText("Actions for new-player"));
    await user.click(await screen.findByRole("menuitem", {name: "Account setup"}));
    await user.click(await screen.findByRole("button", {name: "Create setup link"}));
    expect(await screen.findByLabelText("Private setup link")).toHaveValue(setupUrl);
    expect(issue).toHaveBeenCalledOnce();
    expect(create).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      username: person.username, role: "@assigned-servers-only", password: undefined, email: undefined,
    }));
  });

  it("forgets an open setup link after the renewal decision is withdrawn", async () => {
    const user = userEvent.setup();
    const eligible = {...ALICE, provider: "pending", enrollment: "manual"};
    list.mockResolvedValue([eligible]);
    server.use(http.post("/users/2/invitation", () => HttpResponse.json({
      userId: 2, status: "manual", setupUrl: "https://panel.test/login#invite=secret",
    })));
    const {client} = renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByRole("menuitem", {name: "Account setup"}));
    await user.click(await screen.findByRole("button", {name: "Create setup link"}));
    await screen.findByLabelText("Private setup link");
    list.mockResolvedValue([{...eligible, enrollment: undefined}]);
    await act(async () => { await client.invalidateQueries({queryKey: ["users"]}); });
    await waitFor(() => expect(screen.queryByRole("dialog", {name: "Account setup"})).toBeNull());
    list.mockResolvedValue([eligible]);
    await act(async () => { await client.invalidateQueries({queryKey: ["users"]}); });
    expect(screen.queryByDisplayValue(/invite=secret/)).toBeNull();
  });
  it.each(["manual", "email"] as const)("confirms the %s renewal and shows only its new receipt", async enrollment => {
    const user = userEvent.setup();
    list.mockResolvedValue([{...ALICE, provider: "pending", enrollment}]);
    const issue = vi.fn();
    server.use(http.post("/users/2/invitation", async ({request}) => {
      issue(await request.text());
      return HttpResponse.json(enrollment === "manual"
        ? {userId: 2, status: "manual", setupUrl: "https://panel.test/login#invite=new"}
        : {userId: 2, status: "emailed"});
    }));
    renderPage();
    await user.click(await screen.findByRole("button", {name: "Actions for alice"}));
    expect(screen.queryByRole("menuitem", {name: "Reset password"})).toBeNull();
    await user.click(await screen.findByRole("menuitem", {name: "Account setup"}));
    const dialog = within(await screen.findByRole("dialog", {name: "Account setup"}));
    expect(dialog.getByText(/previous link will stop working/i)).toBeVisible();
    expect(dialog.getByText(/Review alice’s current access/)).toBeVisible();
    expect(issue).not.toHaveBeenCalled();
    await user.click(dialog.getByRole("button", {name: enrollment === "manual" ? "Create setup link" : "Resend invitation"}));
    if (enrollment === "manual") expect(await dialog.findByLabelText("Private setup link")).toHaveValue("https://panel.test/login#invite=new");
    else expect(await dialog.findByText(/was emailed/)).toBeVisible();
    expect(issue).toHaveBeenCalledExactlyOnceWith("");
    expect(resetPassword).not.toHaveBeenCalled();
    await user.click(dialog.getByRole("button", {name: "Done"}));
    await waitFor(() => expect(screen.queryByRole("dialog", {name: "Account setup"})).toBeNull());
  });

  it("omits both credential operations on a pending user when no renewal hint is present", async () => {
    list.mockResolvedValue([{...ALICE, provider: "pending"}]);
    renderPage();
    await userEvent.click(await screen.findByRole("button", {name: "Actions for alice"}));
    await screen.findByRole("menuitem", {name: "Edit user"});
    expect(screen.queryByRole("menuitem", {name: "Reset password"})).toBeNull();
    expect(screen.queryByRole("menuitem", {name: "Account setup"})).toBeNull();
  });
});

describe("UsersPage tabs", () => {
  it("switches to roles tab", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("tab", { name: /Roles/i }));
    expect(await screen.findByText("operator")).toBeInTheDocument();
    expect(screen.queryByText("alice")).not.toBeInTheDocument();
  });

  it("switches to service accounts tab", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("tab", { name: /Service accounts/i }));
    expect(await screen.findByText(/tracked for v1.1/i)).toBeInTheDocument();
  });

  it("switches to identity providers tab", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("tab", { name: /Identity providers/i }));
    expect(await screen.findByText(/configured in Admin Settings → Authentication/)).toBeInTheDocument();
  });
});

describe("InviteModal", () => {
  it("creates a user with all fields", async () => {
    const user = userEvent.setup();
    create.mockResolvedValue(ALICE);
    renderPage();
    await user.click(await screen.findByRole("button", { name: /Invite user/i }));

    // The dialog's submit button is also labelled "Invite user" (matching
    // the page's own trigger button, which stays in the DOM behind the
    // overlay) — scope button queries to the dialog to disambiguate.
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByPlaceholderText("alice"), "newuser");
    await user.type(within(dialog).getByPlaceholderText("Alice Operator"), "New User");
    await user.type(within(dialog).getByPlaceholderText("alice@example.com"), "new@example.com");
    await user.type(within(dialog).getByPlaceholderText(/At least 12 bytes in UTF-8/), "password-1234");

    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option",{name:"viewer"}));
    await user.click(within(dialog).getByRole("button", { name: "Create user" }));

    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({
          username: "newuser",
          displayName: "New User",
          email: "new@example.com",
          password: "password-1234",
        }),
      ),
    );
  });

  it("allows creating without a password by explicit panel role choice", async () => {
    const user = userEvent.setup();
    create.mockResolvedValue(ALICE);
    renderPage();
    await user.click(await screen.findByRole("button", { name: /Invite user/i }));

    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByPlaceholderText("alice"), "oidc-user");
    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option",{name:"viewer"}));
    await user.click(within(dialog).getByRole("button", { name: "Send invitation" }));

    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({
          username: "oidc-user",
          password: undefined,
        }),
      ),
    );
  });

  it("disables create button when password is too short", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: /Invite user/i }));

    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByPlaceholderText("alice"), "newuser");
    await user.type(within(dialog).getByPlaceholderText(/At least 12 bytes in UTF-8/), "short");

    const button = within(dialog).getByRole("button", { name: "Create user" });
    expect(button).toBeDisabled();
    expect(within(dialog).getByText(/At least 12 bytes in UTF-8\./)).toBeInTheDocument();
  });

  it("displays error from API", async () => {
    const user = userEvent.setup();
    create.mockRejectedValue(new Error("User already exists"));
    renderPage();
    await user.click(await screen.findByRole("button", { name: /Invite user/i }));

    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByPlaceholderText("alice"), "duplicate");
    await user.type(within(dialog).getByPlaceholderText(/At least 12 bytes in UTF-8/), "password-1234");
    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option",{name:"viewer"}));
    await user.click(within(dialog).getByRole("button", { name: "Create user" }));

    expect(await screen.findByText("User already exists")).toBeInTheDocument();
  });

  it("closes modal on cancel", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: /Invite user/i }));
    // The page's own "Invite user" button stays in the DOM behind the
    // overlay, so an unscoped findByText("Invite user") matches both it and
    // the dialog title — scope to the dialog itself.
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Invite user")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: /Cancel/i }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

describe("EditUserModal", () => {
  it("updates display name only", async () => {
    const user = userEvent.setup();
    update.mockResolvedValue({ ...ALICE, displayName: "Alice Updated" });
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));

    const displayInput = await screen.findByDisplayValue("Alice");
    await user.clear(displayInput);
    await user.type(displayInput, "Alice Updated");
    await user.click(screen.getByRole("button", { name: /Save changes/i }));

    await waitFor(() =>
      expect(update).toHaveBeenCalledWith(2, { displayName: "Alice Updated" }),
    );
  });

  it("disables save when no changes are made", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));

    const button = await screen.findByRole("button", { name: /Save changes/i });
    expect(button).toBeDisabled();
  });

  it("blocks self-demotion from user management role", async () => {
    const user = userEvent.setup();
    // useMe() and the users list must agree on root’s role: EditUserModal
    // seeds its role <select> from the clicked row’s own `user.role` (from
    // `list`), not from useMe(), so leaving `list` on the base ME (role
    // "admin") meant the "operator" <select> the test looked for never
    // rendered.
    const meAsOperator = {
      ...ME,
      role: "operator",
      permissions: { "*": ["users:manage","users:read","roles:read","servers:read"] },
    };
    useMeMock.mockReturnValue({
      data: meAsOperator,
      error: null,
      isLoading: false,
    });
    list.mockResolvedValue([meAsOperator, ALICE]);
    renderPage();
    await user.click(await screen.findByLabelText("Actions for root"));
    await user.click(await screen.findByText("Edit user"));

    // HeroUI v3 Select doesn’t expose displayValue; find by label and click to open
    const dialog = await screen.findByRole("dialog");
    const select = within(dialog).getByLabelText(/Primary role/);
    await user.click(select);
    // Click the "viewer" option in the opened popover
    const viewerOption = await screen.findByRole("option", { name: "viewer" });
    await user.click(viewerOption);

    // The component renders a typographic apostrophe ("can’t", U+2019), not
    // a straight one — match on the surrounding text instead of the
    // apostrophe-adjacent word so this doesn’t depend on which quote glyph
    // the copy uses.
    expect(
      await screen.findByText(/remove your own ability to manage users/i),
    ).toBeInTheDocument();
    const button = screen.getByRole("button", { name: /Save changes/i });
    expect(button).toBeDisabled();
  });

  it("displays error from API", async () => {
    const user = userEvent.setup();
    update.mockRejectedValue(new Error("Permission denied"));
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));

    const displayInput = await screen.findByDisplayValue("Alice");
    await user.clear(displayInput);
    await user.type(displayInput, "Alice New");
    await user.click(screen.getByRole("button", { name: /Save changes/i }));

    expect(await screen.findByText("Permission denied")).toBeInTheDocument();
  });

  it("closes modal on cancel", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));

    // "alice" also still renders in the table row behind the overlay, so
    // scope to the dialog to get a unique match.
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("alice")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: /Cancel/i }));

    expect(screen.queryByDisplayValue("Alice")).not.toBeInTheDocument();
  });
});

describe("EditUserModal stale save error", () => {
  it("does not show a previous user's failed save in the next user's edit dialog", async () => {
    const user = userEvent.setup();
    const bob = { ...ALICE, id: 3, username: "bob", displayName: "Bob" };
    list.mockResolvedValue([ME, ALICE, bob]);
    update.mockRejectedValueOnce(new APIError(400, "Update rejected by test"));
    const { client } = renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));
    const displayInput = await screen.findByDisplayValue("Alice");
    await user.clear(displayInput);
    await user.type(displayInput, "Alice Updated");
    await user.click(screen.getByRole("button", { name: /Save changes/i }));
    expect(await screen.findByText("Update rejected by test")).toBeVisible();

    // The refetch changes alice's role, so the page closes her dialog without a reset.
    list.mockResolvedValue([ME, { ...ALICE, role: "viewer" }, bob]);
    await act(async () => { await client.invalidateQueries({ queryKey: ["users"] }); });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(await screen.findByLabelText("Actions for bob"));
    await user.click(await screen.findByText("Edit user"));
    const bobDialog = await screen.findByRole("dialog");
    expect(within(bobDialog).getByDisplayValue("Bob")).toBeInTheDocument();
    expect(screen.queryByText("Update rejected by test")).toBeNull();
    expect(within(bobDialog).queryByRole("alert")).toBeNull();
  });

  it("does not show a previous user's failed return to SSO in the next user's confirmation", async () => {
    const user = userEvent.setup();
    const carol = { ...ALICE, id: 4, username: "carol", displayName: "Carol", provider: "oidc", roleSource: "manual" as const };
    const dave = { ...carol, id: 5, username: "dave", displayName: "Dave" };
    list.mockResolvedValue([ME, carol, dave]);
    update.mockRejectedValueOnce(new APIError(400, "Return rejected by test"));
    const { client } = renderPage();
    await user.click(await screen.findByLabelText("Actions for carol"));
    await user.click(await screen.findByRole("menuitem", { name: /Return to SSO control/ }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Return to SSO control" }));
    expect(await screen.findByText("Return rejected by test")).toBeVisible();

    // The refetch changes carol's role, so the page closes the confirmation without a reset.
    list.mockResolvedValue([ME, { ...carol, role: "viewer" }, dave]);
    await act(async () => { await client.invalidateQueries({ queryKey: ["users"] }); });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

    await user.click(await screen.findByLabelText("Actions for dave"));
    await user.click(await screen.findByRole("menuitem", { name: /Return to SSO control/ }));
    const daveDialog = await screen.findByRole("alertdialog");
    expect(screen.queryByText("Return rejected by test")).toBeNull();
    expect(within(daveDialog).queryByRole("alert")).toBeNull();
  });
});

describe("ResetPasswordModal", () => {
  it.each(["earlier error", "late error", "late success"])(
    "isolates a withdrawn target's %s and password from the next account", async (outcome) => {
      const user = userEvent.setup();
      const bob = { ...ALICE, id: 3, username: "bob", displayName: "Bob" };
      list.mockResolvedValue([ALICE, bob]);
      let finish!: () => void;
      resetPassword.mockReturnValueOnce(new Promise<void>((resolve, reject) => {
        finish = () => outcome === "late success" ? resolve() : reject(new Error("Alice-specific failure"));
      }));
      const { client } = renderPage();
      const open = async (username: string) => {
        await user.click(await screen.findByLabelText("Actions for " + username));
        await user.click(await screen.findByRole("menuitem", { name: "Reset password" }));
        return screen.findByLabelText("New password");
      };
      const cachedVariables = () => client.getMutationCache().getAll().map(m => m.state.variables);
      await user.type(await open("alice"), "alice-secret-123");
      await user.click(screen.getByRole("button", { name: "Set new password" }));
      expect(resetPassword).toHaveBeenCalledExactlyOnceWith(ALICE.id, "alice-secret-123");
      expect(JSON.stringify(cachedVariables())).not.toContain("alice-secret-123");
      if (outcome === "earlier error") {
        await act(async () => { finish(); });
        expect(await screen.findByText("Alice-specific failure")).toBeVisible();
      }
      list.mockResolvedValue([{ ...ALICE, editable: false }, bob]);
      await act(async () => { await client.invalidateQueries({ queryKey: ["users"] }); });
      await waitFor(() => expect(screen.queryByLabelText("New password")).toBeNull());
      const next = await open("bob");
      expect(next).toHaveValue("");
      expect(next).toBeEnabled();
      await user.type(next, "bob-secret-456");
      if (outcome !== "earlier error") await act(async () => { finish(); });
      expect(screen.getByLabelText("New password")).toHaveValue("bob-secret-456");
      expect(screen.queryByText("Alice-specific failure")).toBeNull();
      expect(JSON.stringify(cachedVariables())).not.toContain("alice-secret-123");
      await user.click(screen.getByRole("button", { name: "Set new password" }));
      expect(resetPassword).toHaveBeenNthCalledWith(2, bob.id, "bob-secret-456");
      await waitFor(() => expect(screen.queryByLabelText("New password")).toBeNull());
    },
  );

  it.each(["directory", "profile"])(
    "pauses a draft on a transient %s failure but discards it on withdrawal", async (source) => {
      const user = userEvent.setup();
      let status = 200;
      let username = ALICE.username;
      if (source === "profile") {
        useMeMock.mockReturnValue({ data: { ...ME, role: "help-desk", permissions: {
          "*": ["users:profile:read", "users:resetPassword"],
        } } });
        server.use(http.get("/users/2/profile", () => status === 200
          ? HttpResponse.json({ ...ALICE, username, localCredential: true, suspended: false })
          : new HttpResponse(null, { status })));
      } else {
        list.mockImplementation(async () => {
          if (status !== 200) throw new APIError(status, "");
          return [{ ...ALICE, username }];
        });
      }
      const { client } = renderPage();
      const refresh = async (code: number) => {
        status = code;
        await act(async () => { await client.refetchQueries({ queryKey: ["users"] }); });
      };
      if (source === "profile") {
        await user.type(await screen.findByRole("spinbutton", { name: "Account ID" }), "2");
        await user.click(screen.getByRole("button", { name: "Find account" }));
      }
      const open = async () => {
        if (source === "directory") await user.click(await screen.findByLabelText("Actions for alice"));
        await user.click(await screen.findByText("Reset password"));
        return screen.findByLabelText("New password");
      };
      await user.type(await open(), "in-progress-password");
      const submit = screen.getByRole("button", { name: "Set new password" });
      expect(submit).toBeEnabled();
      await refresh(503);
      expect(await screen.findByText("Access details are unavailable.")).toBeVisible();
      expect(screen.getByLabelText("New password")).toHaveValue("in-progress-password");
      expect(submit).toBeDisabled();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled();
      await user.click(submit);
      expect(resetPassword).not.toHaveBeenCalled();
      await refresh(200);
      await waitFor(() => expect(submit).toBeEnabled());
      expect(screen.getByLabelText("New password")).toHaveValue("in-progress-password");
      await refresh(403);
      await waitFor(() => expect(screen.queryByLabelText("New password")).toBeNull());
      await refresh(200);
      const reopened = await open();
      expect(reopened).toHaveValue("");
      await user.type(reopened, "reopened-draft");
      username = "different-account";
      await refresh(200);
      await waitFor(() => expect(screen.queryByLabelText("New password")).toBeNull());
      expect(resetPassword).not.toHaveBeenCalled();
      if (source === "profile") expect(list).not.toHaveBeenCalled();
    },
  );

  it("disables button when password is too short", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Reset password"));

    const pw = await screen.findByPlaceholderText(/At least 12 bytes in UTF-8/i);
    await user.type(pw, "short");

    // The dialog preemptively disables the submit button rather than
    // showing an inline message before the user attempts to submit.
    const button = screen.getByRole("button", { name: "Set new password" });
    expect(button).toBeDisabled();
    expect(screen.getByText(/At least 12 bytes in UTF-8\./)).toBeInTheDocument();
  });

  it("displays error from API", async () => {
    const user = userEvent.setup();
    resetPassword.mockRejectedValue(new Error("Cannot reset password"));
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Reset password"));

    const pw = await screen.findByPlaceholderText(/At least 12 bytes in UTF-8/i);
    await user.type(pw, "brand-new-password-1");
    await user.click(screen.getByRole("button", { name: "Set new password" }));

    expect(await screen.findByText("Cannot reset password")).toBeInTheDocument();
  });

  it("closes modal on cancel", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Reset password"));

    const pw = await screen.findByPlaceholderText(/At least 12 bytes in UTF-8/i);
    await user.type(pw, "password-1234");
    await user.click(screen.getByRole("button", { name: /Cancel/i }));

    expect(screen.queryByPlaceholderText(/At least 12 bytes in UTF-8/i)).not.toBeInTheDocument();
  });
});

describe("DeleteUserDialog", () => {
  // PRODUCT GAP: DeleteUserDialog has an `isMe` branch (Users.tsx, in
  // DeleteUserDialog) that renders "You can't delete your own account.",
  // but it can never be reached through the UI: UserRow disables the
  // "Delete user" menu item for the current user (disabled={isMe}), and a
  // disabled Radix DropdownMenu.Item's onSelect never fires — see "blocks
  // self-delete via the menu" above, which asserts exactly that no-op (the
  // menu click is a no-op, so `deleting` state, and thus this dialog, is
  // never set). A test that clicks through expecting the dialog to open
  // hangs forever. Deleting rather than weakening per instructions: fixing
  // this needs a product decision (drop the dead isMe branch, or stop
  // disabling the menu item and make the dialog the enforcement point
  // instead), not a test change.

  it("displays error from API for other users", async () => {
    const user = userEvent.setup();
    remove.mockRejectedValue(new Error("Cannot delete admin user"));
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Delete user"));

    await user.click(await screen.findByRole("button", { name: "Delete user" }));

    expect(await screen.findByText("Cannot delete admin user")).toBeInTheDocument();
  });

  it("closes modal on cancel", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Delete user"));

    expect(await screen.findByText("Delete alice?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Cancel/i }));

    expect(screen.queryByText("Delete alice?")).not.toBeInTheDocument();
  });
});

describe("UsersPage roles tab extended", () => {
  async function openRolesTab() {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("tab", { name: /Roles/i }));
    return user;
  }

  it("avoids the roles tab and its requests on an unauthorized deep link", async () => {
    useMeMock.mockReturnValue({
      data: { ...ME, permissions: { "*": ["users:read"] } },
      error: null,
      isLoading: false,
    });
    renderWithQuery(<UsersPage location={{tab: "roles"}} />);
    await screen.findByLabelText("Actions for alice");
    expect(screen.queryByRole("tab", {name:/^Panel Roles/})).toBeNull();
    expect(catalog).not.toHaveBeenCalled();
    expect(rolesList).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: /New role/i })).toBeNull();
  });

  it("shows role description when available", async () => {
    await openRolesTab();
    expect(await screen.findByText("Full access.")).toBeInTheDocument();
    expect(screen.getByText("Manage servers.")).toBeInTheDocument();
  });

  it("shows permission count for non-wildcard roles", async () => {
    await openRolesTab();
    expect(await screen.findByText(/2 permissions/)).toBeInTheDocument();
  });

  it("shows 'all permissions' badge for admin role", async () => {
    await openRolesTab();
    expect(await screen.findByText("all permissions")).toBeInTheDocument();
  });

  it("allows editing role description", async () => {
    const user = await openRolesTab();
    rolesUpdate.mockResolvedValue({
      name: "operator",
      description: "Updated description",
      builtin: true,
      permissions: ["servers:read", "servers:write"],
    });

    // Both non-admin roles (operator, viewer) render an "Edit" button, so
    // an unscoped findByRole match is ambiguous — scope to the operator
    // card specifically. HeroUI v3's Card uses data-slot="card", not Tailwind classes.
    const operatorCard = (await screen.findByText("operator")).closest('[data-slot="card"]');
    const editBtn = await within(operatorCard as HTMLElement).findByRole("button", { name: /Edit/ });
    await user.click(editBtn);
    const descInput = await screen.findByDisplayValue("Manage servers.");
    await user.clear(descInput);
    await user.type(descInput, "Updated description");
    await user.click(screen.getByRole("button", { name: /Save role/i }));

    await waitFor(() =>
      expect(rolesUpdate).toHaveBeenCalledWith(
        "operator",
        expect.objectContaining({ description: "Updated description" }),
      ),
    );
  });

  it("closes role editor on cancel", async () => {
    const user = await openRolesTab();
    // Both non-admin roles render an "Edit" button; which one opens is
    // immaterial here, so just take the first instead of an ambiguous
    // findByRole match.
    const editBtn = (await screen.findAllByRole("button", { name: /Edit/ }))[0];
    await user.click(editBtn);

    expect(await screen.findByText(/Edit role/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Cancel/i }));

    expect(screen.queryByText(/Edit role/i)).not.toBeInTheDocument();
  });
});

describe("delegated workload assignments",()=>{
  function mockScope(){
    const scope={cluster:"remote-1",namespace:"games",registrationUid:"registered",namespaceUid:"games-uid"};
    const role={assignable:true,name:"inventory",description:"",permissions:["servers:inventory"],serverRoles:[]};
    clustersList.mockResolvedValue({ items: [
      { name: "local", displayName: "Local", accessScopes: ["*"] },
      { name: "remote-1", displayName: "Remote 1", accessScopes: ["*", "games"] },
    ] });
    server.use(http.get("/admin/installation",()=>HttpResponse.json({standalone:true,localCluster:false})),
      http.get("/access/review",()=>HttpResponse.json({items:[],people:0,servers:0,scopes:0,unknown:0,observations:0})),
      http.get("/scope-roles",()=>HttpResponse.json([role])),
      http.get("/scope-roles/options",()=>HttpResponse.json({permissions:["servers:inventory"],serverRoles:[]})),
      http.get("/scope-bindings",()=>HttpResponse.json([])));
    return {scope,role};
  }
  async function openEditor(){
    const user=userEvent.setup();
    renderPage();
    await user.click(await screen.findByLabelText("Actions for alice"));
    await user.click(await screen.findByText("Edit user"));
    const picker=await screen.findByRole("button",{name:/Grant cluster/});
    expect(picker).toHaveTextContent("Select a workload cluster");
    await user.click(picker);
    expect(screen.queryByRole("option",{name:/local/i})).not.toBeInTheDocument();
    await user.click(await screen.findByRole("option",{name:/remote-1/i}));
    return user;
  }
  async function selectScope(user: ReturnType<typeof userEvent.setup>, name: string) {
    await user.click(await screen.findByRole("button", {name: /Access scope/}));
    await user.click(await screen.findByRole("option", {name}));
  }
  async function selectRole(user: ReturnType<typeof userEvent.setup>, name: string) {
    await user.click(await screen.findByRole("button", {name: "Assign role"}));
    await user.click(screen.getByRole("button", {name: /Role name/}));
    await user.click(await screen.findByRole("option", {name}));
  }
  it("offers assignment on an empty scope without a second per-namespace empty state", async () => {
    mockScope();
    const user = await openEditor();
    await selectScope(user, "games");
    expect(await screen.findByText("No role assignments in this scope.")).toBeVisible();
    expect(screen.queryByText(/No per-namespace grants/i)).toBeNull();
    expect(await screen.findByRole("button", {name: "Assign role"})).toBeEnabled();
  });
  it.each([
    {name: "module-admin", permissions: ["modules:read", "modules:manage", "templates:read", "templates:write"]},
    {name: "cluster-reader", permissions: ["cluster:read"]},
  ])("assigns the existing $name role to all namespaces on the selected remote cluster", async ({name, permissions}) => {
    const {role} = mockScope();
    const scope = {cluster: "remote-1", namespace: "*", registrationUid: "registered"};
    const grant = {...role, name, permissions, scope};
    const preview = vi.fn(), save = vi.fn();
    server.use(
      http.get("/scope-roles", ({request}) => {
        const query = new URL(request.url).searchParams;
        return HttpResponse.json(query.get("cluster") === scope.cluster && query.get("namespace") === "*" ? [grant] : []);
      }),
      http.post("/users/2/bindings/preview", async ({request}) => {
        preview(await request.json());
        return HttpResponse.json({subjectId: 2, scope, add: grant, preview: "cluster-impact"});
      }),
      http.post("/users/2/bindings", async ({request}) => {
        save(await request.json());
        return HttpResponse.json({});
      }),
    );
    const user = await openEditor();
    await selectScope(user, "games");
    await selectScope(user, "Whole cluster");
    await selectRole(user, name);
    await user.click(screen.getByRole("button", {name: "Preview impact"}));
    const confirm = await screen.findByRole("button", {name: "Confirm change"});
    const assignment = {cluster: "remote-1", namespace: "*", roleName: name, kind: "workload", operation: "assign"};
    expect(preview).toHaveBeenCalledWith(assignment);
    expect(screen.getByText(permissions.join(", "), {exact: false})).toBeInTheDocument();
    expect(save).not.toHaveBeenCalled();
    await user.click(confirm);
    await waitFor(() => expect(save).toHaveBeenCalledWith({...assignment, preview: "cluster-impact"}));
    expect(rolesCreate).not.toHaveBeenCalled();
    expect(update).not.toHaveBeenCalled();
  });
  it("revokes a remote whole-cluster workload grant while preserving primary and legacy wildcard panel roles", async () => {
    const {role} = mockScope();
    const scope = {cluster: "remote-1", namespace: "*", registrationUid: "registered"};
    const grant = {...role, name: "cluster-reader", permissions: ["cluster:read"], scope};
    const preview = vi.fn(), revoke = vi.fn();
    server.use(
      http.get("/scope-roles", () => HttpResponse.json([grant])),
      http.get("/access/people/2", () => HttpResponse.json({
        primary: {role: "operator", source: "manual"}, memberships: [],
        bindings: [
          // Even stale action flags cannot make a panel role a workload binding.
          {kind: "legacy", roleName: "admin", ...scope, active: true, revocable: true},
          {kind: "workload", roleName: grant.name, ...scope, active: true, revocable: true},
        ],
      })),
      http.post("/users/2/bindings/preview", async ({request}) => {
        preview(await request.json());
        return HttpResponse.json({subjectId: 2, scope, priorScope: scope, remove: grant, preview: "revoke-workload"});
      }),
      http.delete("/users/2/bindings/:role/:namespace", ({params, request}) => {
        revoke(params.role, params.namespace, Object.fromEntries(new URL(request.url).searchParams));
        return new HttpResponse(null, {status: 204});
      }),
    );
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", {name: "alice"}));
    const row = within(await screen.findByRole("listitem", {name: "cluster-reader"}));
    expect(row.getByText("remote-1 / Whole cluster")).toBeVisible();
    const remove = await row.findByRole("button", {name: "Remove"});
    expect(within(screen.getByRole("listitem", {name: "operator"})).queryByRole("button")).toBeNull();
    expect(screen.queryByRole("listitem", {name: "admin"})).toBeNull();
    expect(screen.getAllByRole("button", {name: "Remove"})).toHaveLength(1);
    await user.click(remove);
    await user.click(screen.getByRole("button", {name: "Preview impact"}));
    const confirm = await screen.findByRole("button", {name: "Confirm change"});
    expect(preview).toHaveBeenCalledTimes(1);
    expect(preview).toHaveBeenCalledWith({
      cluster: "remote-1", namespace: "*", roleName: "cluster-reader", kind: "workload", operation: "revoke",
    });
    expect(revoke).not.toHaveBeenCalled();
    await user.click(confirm);
    await waitFor(() => expect(revoke).toHaveBeenCalledWith("cluster-reader", "*", {
      cluster: "remote-1", kind: "workload", preview: "revoke-workload",
    }));
    expect(revoke).toHaveBeenCalledTimes(1);
    expect(removeBinding).not.toHaveBeenCalled();
    expect(update).not.toHaveBeenCalled();
  });
  it("offers only a readable remote namespace and drops the editor if the registry removes it",async()=>{
    mockScope();
    useMeMock.mockReturnValue({data:{...ME,role:"desk",permissionsByCluster:{
      local:{"*":["users:read","users:edit"]},
      "remote-1":{games:["bindings:read","scopeRoles:read","bindings:assign"]},
    }}});
    const {client}=renderPage();
    await userEvent.click(await screen.findByLabelText("Actions for alice"));
    await userEvent.click(await screen.findByText("Edit user"));
    await userEvent.click(await screen.findByRole("button",{name:/Grant cluster/}));
    await userEvent.click(await screen.findByRole("option",{name:/remote-1/}));
    expect(await screen.findByRole("button",{name:/Access scope/})).toHaveTextContent("games");
    clustersList.mockResolvedValue({items:[{name:"remote-1",accessScopes:[]}]});
    await act(async()=>{await client.invalidateQueries({queryKey:["clusters"]});});
    await waitFor(()=>expect(screen.queryByRole("button",{name:/Access scope|Grant cluster/})).toBeNull());
  });
  it("requires an explicit cluster, namespace and role before preview or confirmation",async()=>{
    const {scope,role}=mockScope();
    const preview=vi.fn(),save=vi.fn();
    server.use(http.post("/users/2/bindings/preview",async({request})=>{preview(await request.json());return HttpResponse.json({subjectId:2,scope,add:role,preview:"impact"});}),
      http.post("/users/2/bindings",async({request})=>{save(await request.json());return HttpResponse.json({});}));
    const user=await openEditor();
    await selectScope(user, "games");
    await user.click(await screen.findByRole("button",{name:"Assign role"}));
    expect(screen.getByRole("button",{name:"Preview impact"})).toBeDisabled();
    await user.click(screen.getByRole("button", {name: /Role name/}));
    await user.click(await screen.findByRole("option", {name: "inventory"}));
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    expect(await screen.findByText(/registered \/ games-uid/)).toBeInTheDocument();
    expect(preview).toHaveBeenCalledWith(expect.objectContaining({cluster:"remote-1",namespace:"games",roleName:"inventory"}));
    expect(save).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button",{name:"Confirm change"}));
    await waitFor(()=>expect(save).toHaveBeenCalledWith(expect.objectContaining({preview:"impact",cluster:"remote-1",namespace:"games"})));
  });
  it("revokes only the selected row's exact namespace after confirmation",async()=>{
    const {scope,role}=mockScope(),del=vi.fn();
    server.use(http.get("/scope-bindings",()=>HttpResponse.json([{...scope,userId:2,username:"alice",roleName:"inventory",active:true,revocable:true}])),
      http.post("/users/2/bindings/preview",()=>HttpResponse.json({subjectId:2,scope,priorScope:scope,remove:role,preview:"revocation"})),
      http.delete("/users/2/bindings/inventory/games",({request})=>{del(new URL(request.url).searchParams.get("cluster"));return new HttpResponse(null,{status:204});}));
    const user=await openEditor();
    const row = within(await screen.findByRole("listitem", {name: "alice"}));
    expect(row.getByText("inventory")).toBeVisible();
    expect(row.getByText("games")).toBeVisible();
    expect(screen.queryByText("No role assignments in this scope.")).toBeNull();
    await user.click(await row.findByRole("button", {name: "Remove"}));
    expect(del).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    await user.click(await screen.findByRole("button",{name:"Confirm change"}));
    await waitFor(()=>expect(del).toHaveBeenCalledWith("remote-1"));
  });
  it.each(["assign", "revoke"])("shows a failed %s after a successful preview and requires a fresh preview", async (operation) => {
    const {scope, role} = mockScope();
    const revoke = operation === "revoke";
    const save = vi.fn();
    const error = revoke ? "Removal denied" : "Assignment no longer allowed";
    server.use(
      http.get("/scope-bindings", () => HttpResponse.json(revoke ? [
        {...scope, userId: 2, username: "alice", roleName: role.name, active: true, revocable: true},
      ] : [])),
      http.post("/users/2/bindings/preview", () => HttpResponse.json({
        subjectId: 2, scope, preview: "approved-impact",
        ...(revoke ? {priorScope: scope, remove: role} : {add: role}),
      })),
      http.delete("/users/2/bindings/inventory/games", ({request}) => {
        save("DELETE", Object.fromEntries(new URL(request.url).searchParams));
        return new HttpResponse(error, {status: 403});
      }),
      http.post("/users/2/bindings", async ({request}) => {
        save("POST", await request.json());
        return new HttpResponse(error, {status: 409});
      }),
    );
    const user = await openEditor();
    await selectScope(user, "games");
    if (revoke) await user.click(await screen.findByRole("button", {name: "Remove"}));
    else await selectRole(user, role.name);
    await user.click(screen.getByRole("button", {name: "Preview impact"}));
    const confirm = await screen.findByRole("button", {name: "Confirm change"});
    expect(save).not.toHaveBeenCalled();
    await user.click(confirm);
    await waitFor(() => expect(screen.getAllByRole("alert").some(el => el.textContent?.includes(error))).toBe(true));
    const verified = {kind: "workload", cluster: "remote-1", preview: "approved-impact"};
    expect(save).toHaveBeenCalledTimes(1);
    if (revoke) expect(save).toHaveBeenCalledWith("DELETE", verified);
    else expect(save).toHaveBeenCalledWith("POST", {...verified, roleName: "inventory", namespace: "games", operation});
    expect(screen.queryByRole("button", {name: "Confirm change"})).toBeNull();
    expect(screen.getByRole("button", {name: "Preview impact"})).toBeEnabled();
  });
  it("shows a stale preview failure without saving an assignment",async()=>{
    mockScope();const save=vi.fn();
    server.use(http.post("/users/2/bindings/preview",()=>new HttpResponse("Scope changed",{status:409})),http.post("/users/2/bindings",()=>{save();return HttpResponse.json({})}));
    const user=await openEditor();
    await selectRole(user, "inventory");
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    await waitFor(()=>expect(screen.getAllByRole("alert").some(e=>e.textContent?.includes("Scope changed"))).toBe(true));
    expect(save).not.toHaveBeenCalled();
  });
});
