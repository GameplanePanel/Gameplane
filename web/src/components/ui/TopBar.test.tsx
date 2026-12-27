import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { TopBar, type TopBarProps } from "./TopBar";
import type { User } from "@/types";
import { ASSIGNED_SERVERS_ONLY } from "@/lib/panelRole";

const navigate = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => navigate }));

const mockUser: User = {
  id: 1,
  username: "alice",
  displayName: "Alice Developer",
  email: "alice@example.com",
  role: "admin",
  createdAt: "2024-01-01T00:00:00Z",
};

const menuProps: Pick<TopBarProps, "onLogout" | "theme" | "onThemeChange"> = {
  onLogout: vi.fn(),
  theme: "light",
  onThemeChange: vi.fn(),
};

function renderUserMenu(props: Partial<TopBarProps> = {}) {
  return renderWithQuery(
    <TopBar
      breadcrumbs={<div>Breadcrumbs</div>}
      clusterSelector={<div>Cluster</div>}
      search={<div>Search</div>}
      notifications={<div>Notifications</div>}
      user={mockUser}
      onMenuClick={() => {}}
      {...menuProps}
      {...props}
    />
  );
}

describe("TopBar", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("renders all four slots", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs Content</div>}
        clusterSelector={<div>Cluster Content</div>}
        search={<div>Search Content</div>}
        notifications={<div>Notifications Content</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    expect(screen.getByText("Breadcrumbs Content")).toBeInTheDocument();
    expect(screen.getByText("Cluster Content")).toBeInTheDocument();
    expect(screen.getByText("Search Content")).toBeInTheDocument();
    expect(screen.getByText("Notifications Content")).toBeInTheDocument();
  });

  it("renders header with border-b", () => {
    const { container } = renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const header = container.querySelector("header");
    expect(header).toHaveClass("border-b");
  });

  it("renders hamburger button for mobile navigation", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const hamburger = screen.getByRole("button", { name: /open navigation/i });
    expect(hamburger).toBeInTheDocument();
    expect(hamburger).toHaveClass("lg:hidden");
  });

  it("calls onMenuClick when hamburger button is clicked", async () => {
    const handleMenuClick = vi.fn();
    const user = userEvent.setup();

    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        onMenuClick={handleMenuClick}
        {...menuProps}
      />
    );

    const hamburger = screen.getByRole("button", { name: /open navigation/i });
    await user.click(hamburger);

    expect(handleMenuClick).toHaveBeenCalledOnce();
  });

  it("renders user avatar with initials when user is provided", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    expect(avatar).toBeInTheDocument();
  });

  it("renders avatar fallback with accent background color", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    // Find the avatar fallback element by its content (initials "AL" from "Alice Developer" — first 2 chars)
    const avatarFallback = screen.getByText("AL");
    expect(avatarFallback).toBeInTheDocument();
    expect(avatarFallback).toHaveClass("bg-accent");
    expect(avatarFallback).toHaveClass("text-accent-foreground");
  });

  it("renders user avatar with 'guest' when user is not provided", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    expect(avatar).toBeInTheDocument();
  });

  it("keeps the user menu closed until the avatar is clicked", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    // The menu (and its items) must not be present until the avatar trigger
    // is pressed — regression guard for the menu rendering inline/permanently
    // visible instead of inside a popover.
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(screen.queryByText("Sign out")).not.toBeInTheDocument();
    expect(screen.queryByText("Alice Developer")).not.toBeInTheDocument();
  });

  it("renders user menu with user name and role when avatar is clicked", async () => {
    const user = userEvent.setup();

    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    await user.click(avatar);

    expect(screen.getByText("Alice Developer")).toBeInTheDocument();
    expect(screen.getByText("admin")).toBeInTheDocument();
  });

  it.each([
    ["MCP tokens", "/settings/mcp-tokens"],
    ["All theme settings", "/settings/theme"],
  ])("opens personal %s without a panel role", async (label, to) => {
    const user = userEvent.setup();
    renderUserMenu({ user: { ...mockUser, role: ASSIGNED_SERVERS_ONLY } });
    await user.click(screen.getByRole("button", { name: /user menu/i }));
    expect(screen.getByText("Assigned servers only")).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /theme sources/i })).not.toBeInTheDocument();
    await user.click(screen.getByRole("menuitem", { name: label }));
    expect(navigate).toHaveBeenCalledExactlyOnceWith({ to });
  });

  it("renders logout button in user menu", async () => {
    const user = userEvent.setup();

    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    await user.click(avatar);

    const logoutButton = screen.getByRole("menuitem", { name: /sign out/i });
    expect(logoutButton).toBeInTheDocument();
  });

  it("calls onLogout when Sign out is chosen", async () => {
    const user = userEvent.setup();
    const onLogout = vi.fn();
    renderUserMenu({ onLogout });

    await user.click(screen.getByRole("button", { name: /user menu/i }));
    await user.click(screen.getByRole("menuitem", { name: /sign out/i }));

    expect(onLogout).toHaveBeenCalledOnce();
  });

  it("shows the theme choices in the user menu", async () => {
    const user = userEvent.setup();
    renderUserMenu({ theme: "dark" });
    expect(screen.queryByRole("group", { name: "Theme" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /user menu/i }));

    const theme = within(screen.getByRole("group", { name: "Theme" }));
    expect(theme.getByRole("menuitemradio", { name: "Light" })).toHaveAttribute("aria-checked", "false");
    expect(theme.getByRole("menuitemradio", { name: "Dark" })).toHaveAttribute("aria-checked", "true");
    expect(theme.getByRole("menuitemradio", { name: "System" })).toHaveAttribute("aria-checked", "false");
  });

  it("lists MCP tokens and sign out before the theme choices", async () => {
    const user = userEvent.setup();
    renderUserMenu();

    await user.click(screen.getByRole("button", { name: /user menu/i }));

    expect(screen.getByRole("menu")).toHaveTextContent(
      /^MCP tokens\s*Sign out\s*Theme\s*Light\s*Dark\s*System\s*All theme settings$/,
    );
  });

  it("changes the theme without closing the user menu", async () => {
    const user = userEvent.setup();
    const onThemeChange = vi.fn();
    renderUserMenu({ onThemeChange });

    await user.click(screen.getByRole("button", { name: /user menu/i }));
    await user.click(screen.getByRole("menuitemradio", { name: "Dark" }));

    expect(onThemeChange).toHaveBeenCalledWith("dark");
    expect(screen.getByRole("menu")).toBeInTheDocument();
  });

  it("disables the theme choices while custom colors are active", async () => {
    const user = userEvent.setup();
    const onThemeChange = vi.fn();
    renderUserMenu({ onThemeChange, isCustomColorsActive: true });

    await user.click(screen.getByRole("button", { name: /user menu/i }));

    const dark = screen.getByRole("menuitemradio", { name: "Dark" });
    expect(dark).toHaveAttribute("aria-disabled", "true");
    await user.click(dark);
    expect(onThemeChange).not.toHaveBeenCalled();
  });

  it("renders with all sections in correct layout order (left: breadcrumbs, right: controls)", () => {
    const { container } = renderWithQuery(
      <TopBar
        breadcrumbs={<div data-testid="breadcrumbs-slot">Breadcrumbs</div>}
        clusterSelector={<div data-testid="cluster-slot">Cluster</div>}
        search={<div data-testid="search-slot">Search</div>}
        notifications={<div data-testid="notifications-slot">Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const header = container.querySelector("header");
    expect(header).toHaveClass("flex", "justify-between");

    // Left side should contain breadcrumbs
    const leftDiv = header?.querySelector<HTMLElement>(".gap-2");
    expect(leftDiv).not.toBeNull();
    expect(within(leftDiv!).getByTestId("breadcrumbs-slot")).toBeInTheDocument();

    // Right side should contain cluster, search, notifications, and avatar
    const rightDiv = header?.querySelector<HTMLElement>(".flex.shrink-0");
    expect(rightDiv).not.toBeNull();
    expect(within(rightDiv!).getByTestId("cluster-slot")).toBeInTheDocument();
    expect(within(rightDiv!).getByTestId("search-slot")).toBeInTheDocument();
    expect(within(rightDiv!).getByTestId("notifications-slot")).toBeInTheDocument();
    expect(within(rightDiv!).getByRole("button", { name: /user menu/i })).toBeInTheDocument();
  });

  it("renders user name from displayName when available", async () => {
    const user = userEvent.setup();

    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    await user.click(avatar);

    // displayName is "Alice Developer", so it should be shown
    expect(screen.getByText("Alice Developer")).toBeInTheDocument();
  });

  it("falls back to username when displayName is not available", async () => {
    const user = userEvent.setup();
    const userWithoutDisplay: User = {
      id: 2,
      username: "bob",
      displayName: "",
      email: "bob@example.com",
      role: "operator",
      createdAt: "2024-01-01T00:00:00Z",
    };

    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={userWithoutDisplay}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    await user.click(avatar);

    expect(screen.getByText("bob")).toBeInTheDocument();
  });

  it("displays user with operator role", async () => {
    const user = userEvent.setup();
    const operatorUser: User = {
      id: 3,
      username: "charlie",
      displayName: "Charlie",
      email: "charlie@example.com",
      role: "operator",
      createdAt: "2024-01-01T00:00:00Z",
    };

    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        user={operatorUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    const avatar = screen.getByRole("button", { name: /user menu/i });
    await user.click(avatar);

    expect(screen.getByText("Charlie")).toBeInTheDocument();
    expect(screen.getByText("operator")).toBeInTheDocument();
  });

  it("renders mobile title when provided", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div>Breadcrumbs</div>}
        clusterSelector={<div>Cluster</div>}
        search={<div>Search</div>}
        notifications={<div>Notifications</div>}
        mobileTitle="Servers"
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    expect(screen.getByText("Servers")).toBeInTheDocument();
  });

  it("keeps cluster selection visible while hiding secondary controls below lg", () => {
    renderWithQuery(
      <TopBar
        breadcrumbs={<div data-testid="breadcrumbs-slot">Breadcrumbs</div>}
        clusterSelector={<div data-testid="cluster-slot">Cluster</div>}
        search={<div data-testid="search-slot">Search</div>}
        notifications={<div data-testid="notifications-slot">Notifications</div>}
        mobileTitle="Servers"
        user={mockUser}
        onMenuClick={() => {}}
        {...menuProps}
      />
    );

    // Verify mobile title is shown
    expect(screen.getByText("Servers")).toBeInTheDocument();

    // Verify breadcrumbs have lg:hidden applied
    const breadcrumbsDiv = screen.getByTestId("breadcrumbs-slot").parentElement;
    expect(breadcrumbsDiv).toHaveClass("hidden");
    expect(breadcrumbsDiv).toHaveClass("lg:block");

    // Cluster selection is a primary control at every viewport width.
    const clusterDiv = screen.getByTestId("cluster-slot").parentElement;
    expect(clusterDiv).toHaveClass("flex");
    expect(clusterDiv).not.toHaveClass("hidden");

    const searchDiv = screen.getByTestId("search-slot").parentElement;
    expect(searchDiv).toHaveClass("hidden");
    expect(searchDiv).toHaveClass("lg:flex");

    const notificationsDiv = screen.getByTestId("notifications-slot").parentElement;
    expect(notificationsDiv).toHaveClass("hidden");
    expect(notificationsDiv).toHaveClass("lg:flex");
  });
});
