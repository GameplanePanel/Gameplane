import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { bindBrowserSession } from "@/lib/browserSession";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

import { ProfileSftpPage } from "./ProfileSftp";

const endpoint = {
  address: "sftp.gameplane.example",
  port: 2222,
  hostKeyFingerprint: "SHA256:4mQ2xR7vK9pL0wZ3sB8nT1cY6hJ5gF2dA0eU",
};

const laptopKey = {
  id: 7,
  name: "laptop",
  publicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIN7d laptop",
  fingerprint: "SHA256:9dK1vT7qLm2Xr8ZcW4bN0eH6sJ3yU5pA1fG",
  createdAt: "2026-10-03T10:00:00Z",
  lastUsedAt: null,
};

const passwordSet = { length: 32, createdAt: "2026-10-03T10:00:00Z", lastUsedAt: null };

function selfBody(over: Partial<{ loginName: string; customLoginName: boolean; endpoint: unknown; keys: unknown[]; password: unknown }> = {}) {
  return {
    username: "alice",
    loginName: "alice",
    customLoginName: false,
    endpoint,
    keys: [laptopKey],
    password: passwordSet,
    ...over,
  };
}

function mockSftpSelf(body: ReturnType<typeof selfBody>) {
  server.use(http.get("/users/me/sftp", () => HttpResponse.json(body)));
}

const issuedAt = "2026-10-03T10:00:01.123456789Z";
function issuePassword(password: string, length = 32, createdAt = issuedAt) {
  mockSftpSelf(selfBody({password: {length, createdAt, lastUsedAt:null}}));
  return HttpResponse.json({length, createdAt, password});
}

beforeEach(() => {
  navigate.mockReset();
  server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ role: "viewer", username:"alice" }))));
});

afterEach(() => {
  server.resetHandlers();
});

describe("ProfileSftpPage", () => {
  it("opens an authorized server section from the settings navigation", async () => {
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ username:"alice" }))));
    mockSftpSelf(selfBody());
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button",{name:"Authentication"}));
    expect(navigate).toHaveBeenCalledWith({to:"/admin",search:{section:"auth"}});
  });

  it.each(["account","denied"])("drops a one-time password and prior keys on %s change", async (reason) => {
    const user = userEvent.setup();
    mockSftpSelf(selfBody());
    server.use(http.post("/users/me/sftp/password", () => issuePassword("alice-secret")));
    const {client} = renderWithQuery(<ProfileSftpPage />);
    await user.click(await screen.findByRole("button", {name:"Regenerate"}));
    await user.click(within(await screen.findByRole("dialog")).getByRole("button",{name:"Generate"}));
    await screen.findByText("alice-secret");
    await waitFor(() => expect(client.isFetching({queryKey:["users","me","sftp"]})).toBe(0));
    if (reason === "account") {
      // An out-of-order response can still describe the previous account.
      await act(() => client.setQueryData(["me"],makeUser({id:2,role:"viewer",username:"bob"})));
    } else {
      server.use(http.get("/users/me/sftp", () => new HttpResponse("forbidden",{status:403})));
      await act(async () => { await client.refetchQueries({queryKey:["users","me","sftp"]}); });
    }
    await waitFor(() => expect(screen.queryByTestId("sftp-password-value")).toBeNull());
    await screen.findByRole("alert");
    expect(screen.queryByText("laptop")).toBeNull();
    expect(screen.queryByRole("button",{name:"Revoke"})).toBeNull();
    mockSftpSelf(selfBody());
    await act(async () => {
      client.setQueryData(["me"],makeUser({role:"viewer",username:"alice"}));
      await client.refetchQueries({queryKey:["users","me","sftp"]});
    });
    await screen.findByText("laptop");
    expect(screen.queryByText("alice-secret")).toBeNull();
  });

  it.each(["revoked", "replaced", "session"])("closes an issued password when %s", async reason => {
    const user = userEvent.setup();
    const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    mockSftpSelf(selfBody());
    server.use(http.post("/users/me/sftp/password", () => issuePassword("visible-once")));
    const {client} = renderWithQuery(<ProfileSftpPage />);
    await user.click(await screen.findByRole("button", {name: "Regenerate"}));
    await user.click(within(await screen.findByRole("dialog")).getByRole("button", {name: "Generate"}));
    await screen.findByText("visible-once");
    expect(JSON.stringify(client.getQueryCache().getAll().map(q => q.state))).not.toContain("visible-once");
    if (reason === "session") {
      bindBrowserSession();
      try {
        document.cookie = "gameplane_csrf=other-session; path=/";
        await user.click(screen.getByRole("button", {name: "Copy"}));
        expect(copy).not.toHaveBeenCalled();
      } finally {
        document.cookie = "gameplane_csrf=; max-age=0; path=/";
        bindBrowserSession();
      }
    } else {
      const replacement = { ...passwordSet, createdAt: "2026-10-03T10:00:01.123456790Z" };
      mockSftpSelf(selfBody({password: reason === "revoked" ? null : replacement}));
      await act(async () => { await client.refetchQueries({queryKey:["users","me","sftp"]}); });
    }
    await waitFor(() => expect(screen.queryByText("visible-once")).toBeNull());
    mockSftpSelf(selfBody({password: { ...passwordSet, createdAt: issuedAt }}));
    await act(async () => { await client.refetchQueries({queryKey:["users","me","sftp"]}); });
    expect(screen.queryByText("visible-once")).toBeNull();
  });

  it.each([undefined, issuedAt])("withholds a password when the current profile cannot confirm its issuance (%s)", async createdAt => {
    mockSftpSelf(selfBody());
    server.use(http.post("/users/me/sftp/password", () =>
      HttpResponse.json({password:"unconfirmed-secret", length:32, createdAt})));
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", {name:"Regenerate"}));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", {name:"Generate"}));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not confirm the new SFTP password");
    expect(screen.queryByText("unconfirmed-secret")).toBeNull();
  });

  it("discards a pending revocation if another password replaces the reviewed one", async () => {
    mockSftpSelf(selfBody());
    const {client} = renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button",{name:"Revoke"}));
    await screen.findByRole("alertdialog");
    mockSftpSelf(selfBody({password:{...passwordSet,createdAt:"2026-11-01T12:21:00Z"}}));
    await act(async () => { await client.refetchQueries({queryKey:["users","me","sftp"]}); });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.getByRole("button",{name:"Revoke"})).toBeEnabled();
  });

  it("discards an unsaved key and registers only the reviewed public key and name", async () => {
    const user = userEvent.setup();
    let keys: (typeof laptopKey)[] = [];
    const requests: unknown[] = [];
    server.use(
      http.get("/users/me/sftp", () => HttpResponse.json(selfBody({ keys }))),
      http.post("/users/me/sftp/keys", async ({ request }) => {
        requests.push(await request.json());
        keys = [{ ...laptopKey, name: "reviewed key" }];
        return HttpResponse.json(keys[0], { status: 201 });
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    const open = async () => {
      await user.click(await screen.findByRole("button", { name: /Add key/ }));
      return within(await screen.findByRole("dialog"));
    };
    const first = await open();
    fireEvent.change(first.getByLabelText("Name"), { target: { value: "discarded" } });
    await user.click(first.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const second = await open();
    expect(second.getByLabelText("Name")).toHaveValue("");
    fireEvent.change(second.getByLabelText("Name"), { target: { value: " reviewed key " } });
    fireEvent.change(second.getByLabelText("Public key"), {
      target: { value: " ssh-ed25519 fixture-public " },
    });
    await user.click(second.getByRole("button", { name: "Add key" }));
    expect(await screen.findByText("reviewed key")).toBeVisible();
    expect(requests).toEqual([{ name: "reviewed key", publicKey: "ssh-ed25519 fixture-public" }]);
  });

  it("copies connection details and keeps a regenerated password only until Done", async () => {
    const user = userEvent.setup();
    const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    mockSftpSelf(selfBody());
    let attempts = 0;
    server.use(
      http.post("/users/me/sftp/password", async ({ request }) => {
        attempts++;
        expect(await request.json()).toEqual({ length: 40 });
        if (attempts === 1)
          return HttpResponse.json(
            { detail: "Temporarily unavailable" },
            { status: 503, headers: { "Content-Type": "application/problem+json" } },
          );
        return issuePassword("example-generated-once", 40);
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    await user.click(await screen.findByRole("button", { name: "Copy host" }));
    await user.click(screen.getByRole("button", { name: "Copy host key" }));
    expect(copy).toHaveBeenCalledTimes(2);
    await user.click(screen.getByRole("button", { name: /Regenerate/ }));
    let dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(dialog.getByRole("slider"), { target: { value: "40" } });
    await user.click(dialog.getByRole("button", { name: "Generate" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("Temporarily unavailable");
    await user.click(dialog.getByRole("button", { name: "Generate" }));
    expect(await screen.findByTestId("sftp-password-value")).toHaveTextContent("example-generated-once");
    dialog = within(screen.getByRole("dialog", { name: "Your SFTP password" }));
    await user.click(dialog.getByRole("button", { name: "Copy" }));
    expect(await dialog.findByRole("button", { name: "Copied" })).toBeVisible();
    expect(copy).toHaveBeenLastCalledWith("example-generated-once");
    await user.click(dialog.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByText("example-generated-once")).toBeNull());
    // A new reveal must not imply that its password was already copied.
    server.use(http.post("/users/me/sftp/password", () => issuePassword("next-generated-value", 32, "2026-10-03T10:00:02Z")));
    await user.click(screen.getByRole("button",{name:"Regenerate"}));
    await user.click(within(await screen.findByRole("dialog")).getByRole("button",{name:"Generate"}));
    await screen.findByText("next-generated-value");
    expect(screen.getByRole("button",{name:"Copy"})).toBeEnabled();
    expect(screen.queryByRole("button",{name:"Copied"})).toBeNull();
    expect(copy).toHaveBeenLastCalledWith("example-generated-once");
  });

  it("keeps the existing password when generation or revocation is cancelled", async () => {
    mockSftpSelf(selfBody());
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Regenerate/ }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await userEvent.click(screen.getByRole("button", { name: /Revoke/ }));
    await userEvent.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }),
    );
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.getByRole("button", { name: /Regenerate/ })).toBeVisible();
  });
  it("shows the address, the username forms, the keys and the password state", async () => {
    mockSftpSelf(selfBody());
    renderWithQuery(<ProfileSftpPage />);
    await screen.findByRole("heading", { name: "SFTP access" });
    expect(await screen.findByText("sftp.gameplane.example")).toBeInTheDocument();
    expect(screen.getByText("2222")).toBeInTheDocument();
    expect(screen.getByText("alice+<server>")).toBeInTheDocument();
    expect(screen.getByText("One folder per server you can access over SFTP")).toBeVisible();
    expect(screen.getByText("laptop")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Regenerate/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Revoke/ })).toBeInTheDocument();
  });

  it("shows the not-enabled note and no address rows when the cluster has no endpoint", async () => {
    mockSftpSelf(selfBody({ endpoint: null }));
    renderWithQuery(<ProfileSftpPage />);
    expect(await screen.findByText(/SFTP is not enabled on this cluster/)).toBeInTheDocument();
    expect(screen.queryByText("sftp.gameplane.example")).not.toBeInTheDocument();
  });

  it("offers Generate password when none is set", async () => {
    mockSftpSelf(selfBody({ password: null, keys: [] }));
    renderWithQuery(<ProfileSftpPage />);
    expect(await screen.findByRole("button", { name: /Generate password/ })).toBeInTheDocument();
    expect(screen.getByText("No SSH keys yet.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Revoke/ })).not.toBeInTheDocument();
  });

  it("shows the inline server error when a key is refused", async () => {
    mockSftpSelf(selfBody({ password: null, keys: [] }));
    server.use(
      http.post("/users/me/sftp/keys", () =>
        HttpResponse.json(
          { detail: "This is not a valid OpenSSH public key." },
          { status: 400, headers: { "Content-Type": "application/problem+json" } },
        ),
      ),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Add key/ }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Name"), "laptop");
    await userEvent.type(within(dialog).getByLabelText("Public key"), "not a key");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add key" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("This is not a valid OpenSSH public key.");
  });

  it("generates a password with the default length of 32 and shows it once", async () => {
    mockSftpSelf(selfBody({ password: null, keys: [] }));
    let requestedLength: number | undefined;
    server.use(
      http.post("/users/me/sftp/password", async ({ request }) => {
        const body = (await request.json()) as { length: number };
        requestedLength = body.length;
        return issuePassword("k7#Qp2vR9xW4mT8nL1zF5dH0bY3sC6g", body.length);
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Generate password/ }));
    const gen = await screen.findByRole("dialog");
    expect(within(gen).getByText("32 characters")).toBeInTheDocument();
    await userEvent.click(within(gen).getByRole("button", { name: "Generate" }));
    await waitFor(() => expect(requestedLength).toBe(32));
    expect(await screen.findByTestId("sftp-password-value")).toHaveTextContent("k7#Qp2vR9xW4mT8nL1zF5dH0bY3sC6g");
    expect(screen.getByText(/You will not see this again/)).toBeInTheDocument();
  });

  it("confirms before revoking the password", async () => {
    mockSftpSelf(selfBody());
    let revoked = false;
    server.use(
      http.delete("/users/me/sftp/password", () => {
        revoked = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Revoke/ }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Revoke SFTP password?")).toBeInTheDocument();
    expect(revoked).toBe(false);
    await userEvent.click(within(dialog).getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(revoked).toBe(true));
  });

  it("confirms before removing a key", async () => {
    mockSftpSelf(selfBody());
    let removedId: string | undefined;
    server.use(
      http.delete("/users/me/sftp/keys/:id", ({ params }) => {
        removedId = String(params.id);
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Remove/ }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(removedId).toBe("7"));
  });

  it("shows why removing a key failed and keeps the dialog open", async () => {
    mockSftpSelf(selfBody());
    server.use(
      http.delete("/users/me/sftp/keys/:id", () => new HttpResponse(null, { status: 500 })),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Remove/ }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    expect(await within(dialog).findByRole("alert")).toBeInTheDocument();
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  });

  it("shows why revoking the password failed and keeps the dialog open", async () => {
    mockSftpSelf(selfBody());
    server.use(
      http.delete("/users/me/sftp/password", () => new HttpResponse(null, { status: 500 })),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: /Revoke/ }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Revoke" }));
    expect(await within(dialog).findByRole("alert")).toBeInTheDocument();
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  });

  it("shows the SFTP username row with the Default tag and builds the forms from loginName", async () => {
    mockSftpSelf(selfBody({ loginName: "Alice Smith".replace(" ", "_") }));
    renderWithQuery(<ProfileSftpPage />);
    expect(await screen.findByText("Default")).toBeInTheDocument();
    expect(screen.getAllByText("Alice_Smith").length).toBeGreaterThan(0);
    expect(screen.getByText("Alice_Smith+<server>")).toBeInTheDocument();
    expect(screen.getByText("Alice_Smith+mods/<server>")).toBeInTheDocument();
    expect(screen.getByText(/Your panel username \(alice\) always works too\./)).toBeInTheDocument();
  });

  it("shows the Custom tag when the user chose the username", async () => {
    mockSftpSelf(selfBody({ loginName: "ally", customLoginName: true }));
    renderWithQuery(<ProfileSftpPage />);
    expect(await screen.findByText("Custom")).toBeInTheDocument();
  });

  it("saves a new SFTP username from the Change dialog", async () => {
    mockSftpSelf(selfBody());
    let sent: unknown;
    server.use(
      http.put("/users/me/sftp/login-name", async ({ request }) => {
        sent = await request.json();
        return HttpResponse.json({ loginName: "ally", customLoginName: true });
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Change" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Change SFTP username")).toBeInTheDocument();
    const input = within(dialog).getByLabelText("SFTP username");
    expect(input).toHaveValue("alice");
    await userEvent.clear(input);
    await userEvent.type(input, "ally");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toEqual({ loginName: "ally" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("sends an empty name when Reset to default is pressed", async () => {
    mockSftpSelf(selfBody({ loginName: "ally", customLoginName: true }));
    let sent: unknown;
    server.use(
      http.put("/users/me/sftp/login-name", async ({ request }) => {
        sent = await request.json();
        return HttpResponse.json({ loginName: "alice", customLoginName: false });
      }),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Change" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(sent).toEqual({ loginName: "" }));
  });

  it("shows a taken-name refusal under the input", async () => {
    mockSftpSelf(selfBody());
    server.use(
      http.put("/users/me/sftp/login-name", () =>
        HttpResponse.json(
          { detail: "That SFTP username is taken." },
          { status: 409, headers: { "Content-Type": "application/problem+json" } },
        ),
      ),
    );
    renderWithQuery(<ProfileSftpPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Change" }));
    const dialog = await screen.findByRole("dialog");
    const input = within(dialog).getByLabelText("SFTP username");
    await userEvent.clear(input);
    await userEvent.type(input, "bob");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("That SFTP username is taken.");
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});
