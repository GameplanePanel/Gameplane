import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { UsersPage } from "./Users";

const list = vi.fn();
const create = vi.fn();
vi.mock("@/lib/endpoints", () => ({
  Roles: { list: vi.fn(async () => []) },
  Users: {
    list: () => list(),
    create: (body: unknown) => create(body),
    update: vi.fn(),
    remove: vi.fn(),
    resetPassword: vi.fn(),
  },
}));
// Spread the real module so can() stays available — UsersPage now calls it
// at the top level (audit quick-link gate); only useMe is stubbed.
vi.mock("@/lib/auth", async (orig) => ({
  ...(await orig<typeof import("@/lib/auth")>()),
  useMe: () => ({
    data: { id: 1, username: "inviter", role: "inviter", permissions: { "*": ["users:lookup","users:create","users:invite"] } },
    error: null,
    isLoading: false,
  }),
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...rest }: { children: ReactNode } & Record<string, unknown>) => (
    <a {...rest}>{children}</a>
  ),
}));

function renderPage() {
  return renderWithQuery(<UsersPage />);
}

beforeEach(() => {
  list.mockResolvedValue([]);
});

afterEach(() => {
  vi.resetAllMocks();
});

describe("UsersPage Invite dialog", () => {
  it("opens on Invite click and disables sending until the username and panel access are set", async () => {
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: /Invite user/i }));
    expect(await screen.findByRole("heading", { name: /Invite user/i })).toBeInTheDocument();
    const dialog = screen.getByRole("dialog");
    const submit = await within(dialog).findByRole("button", { name: "Send invitation" });
    expect(submit).toBeDisabled();
    expect(await within(dialog).findByText(/link expires in one hour/i)).toBeVisible();
  });

  it("validates password length", async () => {
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: /Invite user/i }));
    const dialog = await screen.findByRole("dialog");
    const usernameInput = within(dialog).getByPlaceholderText("alice") as HTMLInputElement;
    await userEvent.type(usernameInput, "newuser");
    const pwInput = within(dialog).getByPlaceholderText(/At least 12 bytes in UTF-8/);
    await userEvent.type(pwInput, "short");
    // The dialog preemptively disables the submit button rather than
    // showing an inline message before the user attempts to submit.
    expect(within(dialog).getByRole("button", { name: "Create user" })).toBeDisabled();
    expect(within(dialog).getByText(/At least 12 bytes in UTF-8\./)).toBeInTheDocument();
  });

  it("keeps a private setup link only until Done and never puts it in the user cache", async () => {
    const setupUrl = "https://panel.test/login#invite=only-once";
    create.mockResolvedValue({ id: 99, account: {userId: 99, status: "manual", setupUrl} });
    const {client} = renderPage();
    await userEvent.click(screen.getByRole("button", { name: /Invite user/i }));
    const dialog = await screen.findByRole("dialog");
    const usernameInput = within(dialog).getByPlaceholderText("alice") as HTMLInputElement;
    await userEvent.type(usernameInput, "newuser");
    expect(within(dialog).getByRole("button", { name: "Send invitation" })).toBeDisabled();
    await userEvent.click(document.getElementById("invite-role")!);
    await userEvent.click(await screen.findByRole("option",{name:"Assigned servers only"}));
    await userEvent.click(within(dialog).getByRole("button", { name: "Send invitation" }));
    await waitFor(() => expect(create).toHaveBeenCalled());
    const args = create.mock.calls[0][0];
    expect(args).toEqual(expect.objectContaining({username:"newuser",role:"@assigned-servers-only"}));
    expect(args.password).toBeUndefined();
    const receipt = await screen.findByRole("dialog", {name: "Account setup"});
    expect(within(receipt).getByLabelText("Private setup link")).toHaveValue(setupUrl);
    expect(within(receipt).getByText(/expires in one hour/)).toBeVisible();
    expect(JSON.stringify(client.getQueriesData({queryKey: ["users"]}))).not.toContain("only-once");
    await userEvent.click(within(receipt).getByRole("button", {name: "Done"}));
    await waitFor(() => expect(screen.queryByDisplayValue(setupUrl)).toBeNull());
    expect(create).toHaveBeenCalledTimes(1);
  });

  it("retries failed delivery to the original account without submitting another creation", async () => {
    const user = userEvent.setup();
    const renew = vi.fn();
    create.mockResolvedValue({id: 99, account: {userId: 99, status: "emailFailed"}});
    server.use(http.post("/users/99/invitation", async ({request}) => {
      renew(await request.text());
      return HttpResponse.json({userId: 99, status: "emailed"});
    }));
    renderPage();
    await user.click(screen.getByRole("button", {name: "Invite user"}));
    await user.type(await screen.findByLabelText("Username"), "pat");
    await user.type(screen.getByLabelText("Email"), "pat@example.test");
    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option", {name: "Assigned servers only"}));
    await user.click(screen.getByRole("button", {name: "Send invitation"}));
    expect(await screen.findByText(/could not be delivered/)).toBeVisible();
    await user.click(screen.getByRole("button", {name: "Retry invitation email"}));
    expect(await screen.findByText(/was emailed/)).toBeVisible();
    expect(create).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({username: "pat", email: "pat@example.test"}));
    expect(renew).toHaveBeenCalledExactlyOnceWith("");
    expect(screen.queryByLabelText("Private setup link")).toBeNull();
  });

  it("does not trust an unexpected receipt or reveal a response for a different account", async () => {
    const user = userEvent.setup();
    create.mockResolvedValue({id: 99, account: {userId: 100, status: "manual", setupUrl: "https://panel.test/login#invite=other"}});
    renderPage();
    await user.click(screen.getByRole("button", {name: "Invite user"}));
    await user.type(await screen.findByLabelText("Username"), "pat");
    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option", {name: "Assigned servers only"}));
    await user.click(screen.getByRole("button", {name: "Send invitation"}));
    const receipt = await screen.findByRole("dialog", {name: "Account setup"});
    expect(within(receipt).getByRole("alert")).toBeVisible();
    expect(screen.queryByLabelText("Private setup link")).toBeNull();
    expect(screen.queryByRole("button", {name: "Send invitation"})).toBeNull();
  });

  it("withdraws the email path on an options refresh while keeping a valid initial password path", async () => {
    let enabled = true;
    server.use(http.get("/users/invitations/options", () => HttpResponse.json({setupLinks: true, emailInvites: enabled})));
    const user = userEvent.setup();
    const {client} = renderPage();
    await user.click(screen.getByRole("button", {name: "Invite user"}));
    await user.type(await screen.findByLabelText("Username"), "pat");
    await user.type(screen.getByLabelText("Email"), "pat@example.test");
    await user.click(document.getElementById("invite-role")!);
    await user.click(await screen.findByRole("option", {name: "Assigned servers only"}));
    const send = screen.getByRole("button", {name: "Send invitation"});
    expect(send).toBeEnabled();
    enabled = false;
    await act(async () => { await client.invalidateQueries({queryKey: ["users", "invitation-options"]}); });
    await waitFor(() => expect(send).toBeDisabled());
    expect(screen.getByLabelText("Email")).toHaveValue("pat@example.test");
    await user.type(screen.getByLabelText("Initial password"), "valid-passphrase");
    expect(screen.getByRole("button", {name: "Create user"})).toBeEnabled();
    expect(create).not.toHaveBeenCalled();
  });

  it("Cancel closes the dialog", async () => {
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: /Invite user/i }));
    await screen.findByRole("heading", { name: /Invite user/i });
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByRole("heading", { name: /Invite user/i })).not.toBeInTheDocument(),
    );
  });
});
